package updates

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

const (
	maxHubArchiveBytes   int64 = 256 << 20 // 256 MiB
	selfUpdateTimeout          = 5 * time.Minute
	webhookUpdateTimeout       = 3 * time.Minute
	webhookGraceWindow         = 2 * time.Second
	defaultRestartDelay        = 500 * time.Millisecond
	maxUpdateErrRunes          = 256
)

var (
	updateURLRedactionRE      = regexp.MustCompile(`https?://[^\s"'<>]+`)
	updateWinPathRedactionRE  = regexp.MustCompile(`[A-Za-z]:\\[^\s"'<>]+`)
	updateUnixPathRedactionRE = regexp.MustCompile(`(^|[\s"'(:=])(/(?:[A-Za-z0-9._-]+/)+[A-Za-z0-9._-]*)`)
	updateBearerRedactionRE   = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]+`)
	updateDevTokenRedactionRE = regexp.MustCompile(`tp_dev_[A-Za-z0-9_-]+`)
	updateSecretKVRedactionRE = regexp.MustCompile(`(?i)\b(token|api[_-]?key|secret|password|authorization)\s*[:=]\s*[^\s"',;)]+`)
)

// SanitizeErrorText redacts URLs, credentials, tokens, local filesystem paths, and optional
// secret literals from an update error message, collapsing whitespace.
func SanitizeErrorText(raw string, secrets ...string) string {
	msg := strings.TrimSpace(raw)
	if msg == "" {
		return ""
	}
	for _, secret := range secrets {
		if trimmed := strings.TrimSpace(secret); trimmed != "" {
			msg = strings.ReplaceAll(msg, trimmed, "***")
		}
	}
	msg = updateURLRedactionRE.ReplaceAllString(msg, "***")
	msg = updateBearerRedactionRE.ReplaceAllString(msg, "${1} ***")
	msg = updateDevTokenRedactionRE.ReplaceAllString(msg, "***")
	msg = updateSecretKVRedactionRE.ReplaceAllString(msg, "${1}=***")
	msg = updateWinPathRedactionRE.ReplaceAllString(msg, "***")
	msg = updateUnixPathRedactionRE.ReplaceAllString(msg, "${1}***")
	return strings.Join(strings.Fields(msg), " ")
}

func (s *Service) validateTargetVersion(normTarget string) error {
	if !isSafeVersionString(normTarget) {
		return ErrInvalidTargetVer
	}
	if strings.Contains(normTarget, "-") {
		return ErrInvalidTargetVer
	}
	if !strings.EqualFold(s.currentVersion, "dev") && !protocol.IsNewerVersion(normTarget, s.currentVersion) {
		return ErrInvalidTargetVer
	}
	return nil
}

func (s *Service) sanitizeUpdateError(err error) string {
	if err == nil {
		return ""
	}
	var msg string
	var ue *url.Error
	if errors.As(err, &ue) && ue.Err != nil {
		msg = fmt.Sprintf("%s: %s", strings.ToLower(ue.Op), ue.Err.Error())
	} else {
		msg = err.Error()
	}

	s.mu.RLock()
	secrets := []string{s.webhookToken, s.githubToken, s.webhookURL}
	s.mu.RUnlock()
	msg = SanitizeErrorText(msg, secrets...)
	runes := []rune(msg)
	if len(runes) > maxUpdateErrRunes {
		msg = string(runes[:maxUpdateErrRunes])
	}
	return msg
}

// TriggerHubUpdate initiates a Hub update via Docker webhook or binary self-update
// depending on the detected deployment mode.
func (s *Service) TriggerHubUpdate(ctx context.Context, targetVersion string) (protocol.TriggerUpdateResponse, error) {
	normTarget := protocol.NormalizeVersion(targetVersion)
	if err := s.validateTargetVersion(normTarget); err != nil {
		return protocol.TriggerUpdateResponse{}, err
	}

	mode := s.DeployMode()
	switch mode {
	case protocol.DeployModeDocker:
		if !s.WebhookEnabled() {
			return protocol.TriggerUpdateResponse{}, ErrSelfUpdateDisabled
		}
		s.selfMu.Lock()
		if s.updating {
			s.selfMu.Unlock()
			return protocol.TriggerUpdateResponse{}, ErrUpdateInProgress
		}
		s.updating = true
		s.updateStatus = protocol.UpdateStatusApplying
		s.updateError = ""
		s.selfMu.Unlock()

		errCh := make(chan error, 1)
		go func() {
			whCtx, cancel := context.WithTimeout(context.Background(), webhookUpdateTimeout)
			defer cancel()

			err := s.triggerWebhookUpdate(whCtx, normTarget)
			if err != nil {
				// Never surface the raw webhook error synchronously: it may embed the
				// webhook URL, internal addresses or the upstream response body.
				err = errors.New(s.sanitizeUpdateError(err))
			}
			s.selfMu.Lock()
			s.updating = false
			if err != nil {
				s.updateStatus = protocol.UpdateStatusFailed
				s.updateError = err.Error()
			} else {
				s.updateStatus = UpdateStatusRestarting
				s.updateError = ""
			}
			s.selfMu.Unlock()
			errCh <- err
		}()

		grace := s.webhookGraceWindow
		if grace <= 0 {
			grace = webhookGraceWindow
		}
		timer := time.NewTimer(grace)
		defer timer.Stop()

		select {
		case err := <-errCh:
			if err != nil {
				return protocol.TriggerUpdateResponse{}, err
			}
			return protocol.TriggerUpdateResponse{
				OK:            true,
				TargetVersion: normTarget,
				Status:        UpdateStatusRestarting,
				Message:       "Updater webhook triggered.",
				Triggered:     1,
			}, nil
		case <-timer.C:
			return protocol.TriggerUpdateResponse{
				OK:            true,
				TargetVersion: normTarget,
				Status:        protocol.UpdateStatusApplying,
				Message:       "Updater webhook triggered.",
				Triggered:     1,
			}, nil
		}

	case protocol.DeployModeBinary:
		if !s.CanSelfUpdate() {
			return protocol.TriggerUpdateResponse{}, ErrSelfUpdateDisabled
		}
		if err := s.TriggerHubSelfUpdate(ctx, normTarget); err != nil {
			return protocol.TriggerUpdateResponse{}, err
		}
		return protocol.TriggerUpdateResponse{
			OK:            true,
			TargetVersion: normTarget,
			Status:        protocol.UpdateStatusDownloading,
			Message:       "Hub self-update started.",
			Triggered:     1,
		}, nil

	default:
		return protocol.TriggerUpdateResponse{}, ErrSelfUpdateDisabled
	}
}

func (s *Service) triggerWebhookUpdate(ctx context.Context, targetVersion string) error {
	s.mu.RLock()
	webhookURL := s.webhookURL
	webhookToken := s.webhookToken
	s.mu.RUnlock()

	if !isHTTPURL(webhookURL) {
		return ErrSelfUpdateDisabled
	}

	payload, err := json.Marshal(map[string]string{
		"component":       "hub",
		"current_version": s.currentVersion,
		"target_version":  targetVersion,
	})
	if err != nil {
		return fmt.Errorf("marshal webhook payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, webhookURL, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("build webhook request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "tokenpulse-hub/"+s.currentVersion)
	if webhookToken != "" {
		req.Header.Set("Authorization", "Bearer "+webhookToken)
	}

	client := s.webhookClient
	if client == nil {
		client = s.httpClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("webhook request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("webhook returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

// TriggerHubSelfUpdate starts an asynchronous in-place binary self-update for the Hub.
func (s *Service) TriggerHubSelfUpdate(_ context.Context, targetVersion string) error {
	normTarget := protocol.NormalizeVersion(targetVersion)
	if err := s.validateTargetVersion(normTarget); err != nil {
		return err
	}

	s.selfMu.Lock()
	if s.updating {
		s.selfMu.Unlock()
		return ErrUpdateInProgress
	}
	s.updating = true
	s.updateStatus = protocol.UpdateStatusDownloading
	s.updateError = ""
	s.selfMu.Unlock()

	go s.runBinarySelfUpdate(normTarget)
	return nil
}

func (s *Service) setSelfUpdateFailed(err error) {
	sanitized := s.sanitizeUpdateError(err)
	s.selfMu.Lock()
	defer s.selfMu.Unlock()
	s.updating = false
	s.updateStatus = protocol.UpdateStatusFailed
	s.updateError = sanitized
}

func (s *Service) setSelfUpdateStatus(status string) {
	s.selfMu.Lock()
	defer s.selfMu.Unlock()
	s.updateStatus = status
}

func (s *Service) runBinarySelfUpdate(normTarget string) {
	ctx, cancel := context.WithTimeout(context.Background(), selfUpdateTimeout)
	defer cancel()

	archiveName := archiveFilename("tokenpulse-hub", runtime.GOOS, runtime.GOARCH)
	s.mu.RLock()
	dlBase := strings.TrimRight(s.releaseDownloadBaseURL, "/")
	s.mu.RUnlock()
	checksumURL := fmt.Sprintf("%s/v%s/checksums.txt", dlBase, normTarget)
	archiveURL := fmt.Sprintf("%s/v%s/%s", dlBase, normTarget, archiveName)

	if !isTrustedReleaseURL(checksumURL, dlBase) || !isTrustedReleaseURL(archiveURL, dlBase) {
		s.setSelfUpdateFailed(ErrUntrustedReleaseURL)
		return
	}

	checksumData, err := s.downloadBytes(ctx, checksumURL, maxChecksumsBytes)
	if err != nil {
		s.setSelfUpdateFailed(fmt.Errorf("download checksums.txt: %w", err))
		return
	}
	expectedSHA, ok := parseChecksumForFile(checksumData, archiveName)
	if !ok {
		s.setSelfUpdateFailed(fmt.Errorf("checksum entry not found for %s", archiveName))
		return
	}

	dlPath, actualSHA, err := s.downloadToTempFile(ctx, archiveURL, maxHubArchiveBytes)
	if err != nil {
		s.setSelfUpdateFailed(fmt.Errorf("download archive %s: %w", archiveName, err))
		return
	}
	defer os.Remove(dlPath)

	if !strings.EqualFold(actualSHA, expectedSHA) {
		s.setSelfUpdateFailed(fmt.Errorf("sha256 mismatch for %s: expected %s, got %s", archiveName, expectedSHA, actualSHA))
		return
	}

	s.setSelfUpdateStatus(protocol.UpdateStatusApplying)

	execPath, err := s.execPathFunc()
	if err != nil || execPath == "" {
		s.setSelfUpdateFailed(fmt.Errorf("resolve executable path: %w", err))
		return
	}
	if resolved, err := filepath.EvalSymlinks(execPath); err == nil && resolved != "" {
		execPath = resolved
	}

	binName := "tokenpulse-hub"
	if runtime.GOOS == "windows" {
		binName = "tokenpulse-hub.exe"
	}

	tmpPath, err := extractBinaryToTempFile(archiveName, dlPath, filepath.Dir(execPath), binName)
	if err != nil {
		s.setSelfUpdateFailed(fmt.Errorf("extract binary: %w", err))
		return
	}

	hadOld, err := replaceBinaryWithBackup(tmpPath, execPath)
	if err != nil {
		_ = os.Remove(tmpPath)
		s.setSelfUpdateFailed(fmt.Errorf("replace binary: %w", err))
		return
	}

	s.setSelfUpdateStatus(UpdateStatusRestarting)
	if s.restartDelay > 0 {
		time.Sleep(s.restartDelay)
	}

	if err := s.restartProcess(execPath, hadOld); err != nil {
		s.setSelfUpdateFailed(fmt.Errorf("restart binary: %w", err))
		return
	}
}

func (s *Service) downloadToTempFile(ctx context.Context, rawURL string, limit int64) (string, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("User-Agent", "tokenpulse-hub/"+s.currentVersion)

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("download returned HTTP %d", resp.StatusCode)
	}

	tmpFile, err := os.CreateTemp("", "tokenpulse-hub-archive-*")
	if err != nil {
		return "", "", fmt.Errorf("create temp archive: %w", err)
	}
	tmpPath := tmpFile.Name()
	cleanup := func() {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
	}

	hasher := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmpFile, hasher), io.LimitReader(resp.Body, limit+1))
	if err != nil {
		cleanup()
		return "", "", err
	}
	if n > limit {
		cleanup()
		return "", "", fmt.Errorf("response exceeded size limit of %d bytes", limit)
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", "", fmt.Errorf("close temp archive: %w", err)
	}
	return tmpPath, hex.EncodeToString(hasher.Sum(nil)), nil
}

func (s *Service) downloadBytes(ctx context.Context, rawURL string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "tokenpulse-hub/"+s.currentVersion)

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download returned HTTP %d", resp.StatusCode)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("response exceeded size limit of %d bytes", limit)
	}
	return data, nil
}

// ExtractBinaryToTempFile extracts binName from a .zip or .tar.gz archive into a temporary file in destDir.
// Only regular file entries are accepted (directories, symlinks, and special files are ignored).
func ExtractBinaryToTempFile(archiveName, archivePath, destDir, binName string) (string, error) {
	return extractBinaryToTempFile(archiveName, archivePath, destDir, binName)
}

func extractBinaryToTempFile(archiveName, archivePath, destDir, binName string) (string, error) {
	f, err := os.Open(archivePath)
	if err != nil {
		return "", fmt.Errorf("open archive: %w", err)
	}
	defer f.Close()

	var binReader io.Reader
	var closer io.Closer

	if strings.HasSuffix(archiveName, ".zip") {
		info, err := f.Stat()
		if err != nil {
			return "", fmt.Errorf("stat zip: %w", err)
		}
		zr, err := zip.NewReader(f, info.Size())
		if err != nil {
			return "", fmt.Errorf("open zip: %w", err)
		}
		var found *zip.File
		for _, zf := range zr.File {
			if zf.Mode().IsRegular() && filepath.Base(zf.Name) == binName {
				found = zf
				break
			}
		}
		if found == nil {
			return "", fmt.Errorf("binary %s not found in zip archive", binName)
		}
		rc, err := found.Open()
		if err != nil {
			return "", fmt.Errorf("open zip entry: %w", err)
		}
		binReader = rc
		closer = rc
	} else {
		gzr, err := gzip.NewReader(f)
		if err != nil {
			return "", fmt.Errorf("open gzip: %w", err)
		}
		defer gzr.Close()
		tr := tar.NewReader(gzr)
		found := false
		for {
			hdr, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return "", fmt.Errorf("read tar: %w", err)
			}
			if hdr.Typeflag == tar.TypeReg && filepath.Base(hdr.Name) == binName {
				binReader = tr
				found = true
				break
			}
		}
		if !found {
			return "", fmt.Errorf("binary %s not found in tar.gz archive", binName)
		}
	}

	if closer != nil {
		defer closer.Close()
	}

	tmpFile, err := os.CreateTemp(destDir, ".tokenpulse-hub-update-*")
	if err != nil {
		return "", fmt.Errorf("create temp file: %w", err)
	}
	tmpPath := tmpFile.Name()

	cleanup := func() {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
	}

	n, err := io.Copy(tmpFile, io.LimitReader(binReader, maxHubArchiveBytes+1))
	if err != nil {
		cleanup()
		return "", fmt.Errorf("write temp binary: %w", err)
	}
	if n > maxHubArchiveBytes {
		cleanup()
		return "", fmt.Errorf("extracted binary exceeded size limit of %d bytes", maxHubArchiveBytes)
	}
	if err := tmpFile.Chmod(0o755); err != nil {
		cleanup()
		return "", fmt.Errorf("chmod temp binary: %w", err)
	}
	if err := tmpFile.Sync(); err != nil {
		cleanup()
		return "", fmt.Errorf("sync temp binary: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("close temp binary: %w", err)
	}
	return tmpPath, nil
}

func isSafeVersionString(v string) bool {
	return IsValidSemVer(v)
}

func isTrustedReleaseURL(rawURL, allowedBase string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	base, err := url.Parse(allowedBase)
	if err != nil {
		return false
	}
	if !strings.HasPrefix(rawURL, strings.TrimRight(allowedBase, "/")+"/") {
		return false
	}
	if allowedBase == defaultReleaseDownloadBase {
		return u.Scheme == "https" && strings.EqualFold(u.Host, "github.com")
	}
	return u.Scheme == base.Scheme && strings.EqualFold(u.Host, base.Host)
}
