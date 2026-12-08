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
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

const (
	maxHubArchiveBytes int64 = 256 << 20 // 256 MiB
	selfUpdateTimeout        = 5 * time.Minute
)

// TriggerHubUpdate initiates a Hub update via Docker webhook or binary self-update
// depending on the detected deployment mode.
func (s *Service) TriggerHubUpdate(ctx context.Context, targetVersion string) (protocol.TriggerUpdateResponse, error) {
	normTarget := protocol.NormalizeVersion(targetVersion)
	if !isSafeVersionString(normTarget) {
		return protocol.TriggerUpdateResponse{}, ErrInvalidTargetVer
	}

	mode := s.DeployMode()
	switch mode {
	case protocol.DeployModeDocker:
		if !s.WebhookEnabled() {
			return protocol.TriggerUpdateResponse{}, ErrSelfUpdateDisabled
		}
		if err := s.triggerWebhookUpdate(ctx, normTarget); err != nil {
			return protocol.TriggerUpdateResponse{}, err
		}
		return protocol.TriggerUpdateResponse{
			OK:            true,
			TargetVersion: normTarget,
			Status:        protocol.UpdateStatusPending,
			Message:       "Updater webhook triggered.",
			Triggered:     1,
		}, nil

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

	reqCtx, cancel := context.WithTimeout(ctx, apiRequestTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, webhookURL, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("build webhook request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "tokenpulse-hub/"+s.currentVersion)
	if webhookToken != "" {
		req.Header.Set("Authorization", "Bearer "+webhookToken)
	}

	resp, err := s.httpClient.Do(req)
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
	if !isSafeVersionString(normTarget) {
		return ErrInvalidTargetVer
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
	s.selfMu.Lock()
	defer s.selfMu.Unlock()
	s.updating = false
	s.updateStatus = protocol.UpdateStatusFailed
	s.updateError = err.Error()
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
	dlBase := strings.TrimRight(s.releaseDownloadBaseURL, "/")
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

	archiveData, err := s.downloadBytes(ctx, archiveURL, maxHubArchiveBytes)
	if err != nil {
		s.setSelfUpdateFailed(fmt.Errorf("download archive %s: %w", archiveName, err))
		return
	}

	actualSum := sha256.Sum256(archiveData)
	actualSHA := hex.EncodeToString(actualSum[:])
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

	tmpPath, err := extractBinaryToTempFile(archiveName, archiveData, filepath.Dir(execPath), binName)
	if err != nil {
		s.setSelfUpdateFailed(fmt.Errorf("extract binary: %w", err))
		return
	}

	if err := replaceBinaryAtomically(tmpPath, execPath, runtime.GOOS == "windows"); err != nil {
		_ = os.Remove(tmpPath)
		s.setSelfUpdateFailed(fmt.Errorf("replace binary: %w", err))
		return
	}

	s.setSelfUpdateStatus(UpdateStatusRestarting)
	time.Sleep(500 * time.Millisecond)

	if s.exitFunc != nil {
		s.exitFunc()
	}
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
		return nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, rawURL)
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

func extractBinaryToTempFile(archiveName string, archiveData []byte, destDir, binName string) (string, error) {
	var binReader io.Reader
	var closer io.Closer

	if strings.HasSuffix(archiveName, ".zip") {
		zr, err := zip.NewReader(bytes.NewReader(archiveData), int64(len(archiveData)))
		if err != nil {
			return "", fmt.Errorf("open zip: %w", err)
		}
		var found *zip.File
		for _, f := range zr.File {
			if !f.FileInfo().IsDir() && filepath.Base(f.Name) == binName {
				found = f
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
		gzr, err := gzip.NewReader(bytes.NewReader(archiveData))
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
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("close temp binary: %w", err)
	}
	return tmpPath, nil
}

func replaceBinaryAtomically(tmpPath, execPath string, isWindows bool) error {
	if isWindows {
		oldPath := execPath + ".old"
		_ = os.Remove(oldPath)
		if _, err := os.Stat(execPath); err == nil {
			if err := os.Rename(execPath, oldPath); err != nil {
				return err
			}
		}
		if err := os.Rename(tmpPath, execPath); err != nil {
			_ = os.Rename(oldPath, execPath)
			return err
		}
		return nil
	}
	return os.Rename(tmpPath, execPath)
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
