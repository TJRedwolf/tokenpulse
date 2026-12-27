package updater

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

const (
	maxArchiveSize  = 100 << 20 // 100 MiB
	maxChecksumSize = 1 << 20   // 1 MiB
	githubReleases  = "/TJRedwolf/tokenpulse/releases/"
	webhookTimeout  = 3 * time.Minute
)

var (
	execFunc             func(argv0 string, argv []string, envv []string) error
	errIncompleteArchive = errors.New("incomplete archive download")

	allowedGitHubRedirectHosts = map[string]struct{}{
		"github.com":                            {},
		"objects.githubusercontent.com":         {},
		"release-assets.githubusercontent.com":  {},
		"github-releases.githubusercontent.com": {},
	}
)

// ApplyResult describes how the caller should proceed after ApplyAndRestart.
type ApplyResult struct {
	RestartViaExit bool
}

// StagedUpdate holds a verified, extracted binary ready to replace the running executable.
type StagedUpdate struct {
	TmpPath string
	ExePath string
}

// Cleanup removes the staged temporary binary if it has not been moved into place.
func (s *StagedUpdate) Cleanup() {
	if s != nil && s.TmpPath != "" {
		_ = os.Remove(s.TmpPath)
	}
}

// ApplyAndRestart atomically replaces the executable and restarts the process.
func (s *StagedUpdate) ApplyAndRestart() (ApplyResult, error) {
	if s == nil || s.TmpPath == "" || s.ExePath == "" {
		return ApplyResult{}, errors.New("invalid staged update")
	}
	return applyAndRestart(s.TmpPath, s.ExePath)
}

// Publish a complete backup without moving the running executable or writing
// through an existing .old link. CleanupOldBinary removes it on the next start.
func backupExecutable(exePath, oldPath string, info os.FileInfo) error {
	if !info.Mode().IsRegular() {
		return errors.New("executable is not a regular file")
	}
	src, err := os.Open(exePath)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(exePath), ".tokenpulse-agent-old-*")
	if err != nil {
		return errors.Join(err, src.Close())
	}
	n, err := io.Copy(tmp, src)
	if err == nil && n != info.Size() {
		err = errors.New("incomplete executable backup")
	}
	if err == nil {
		err = tmp.Chmod(info.Mode().Perm())
	}
	if err == nil {
		err = tmp.Sync()
	}
	if err = errors.Join(err, src.Close(), tmp.Close()); err == nil {
		err = os.Rename(tmp.Name(), oldPath)
	}
	if err != nil {
		return errors.Join(err, os.Remove(tmp.Name()))
	}
	return nil
}

// Both installation and rollback replace the destination in one operation.
// A failed replacement must leave the current executable in place.
func installAndRestart(tmpPath, exePath string, replace func(string, string) error, restart func(string) (ApplyResult, error)) (ApplyResult, error) {
	oldPath := exePath + ".old"
	info, err := os.Lstat(exePath)
	hadOld := err == nil
	if hadOld {
		if err := backupExecutable(exePath, oldPath, info); err != nil {
			return ApplyResult{}, fmt.Errorf("backup executable: %w", err)
		}
	} else if runtime.GOOS == "windows" || !errors.Is(err, os.ErrNotExist) {
		return ApplyResult{}, fmt.Errorf("inspect executable: %w", err)
	}

	if err := replace(tmpPath, exePath); err != nil {
		installErr := fmt.Errorf("install failed, executable unchanged: %w", err)
		if hadOld {
			if cleanupErr := os.Remove(oldPath); cleanupErr != nil {
				return ApplyResult{}, errors.Join(installErr, fmt.Errorf("backup cleanup failed: %w", cleanupErr))
			}
		}
		return ApplyResult{}, installErr
	}

	result, err := restart(exePath)
	if err == nil || !hadOld {
		return result, err
	}
	if rollbackErr := replace(oldPath, exePath); rollbackErr != nil {
		return ApplyResult{}, errors.Join(fmt.Errorf("restart failed: %w", err), fmt.Errorf("rollback failed: %w", rollbackErr))
	}
	return ApplyResult{}, fmt.Errorf("restart failed, original executable restored: %w", err)
}

// Updater downloads, verifies, and applies agent self-updates.
type Updater struct {
	hubBaseURL string
	httpClient *http.Client
	exePath    string
	binaryName string
}

// HTTPOptions configures the optional TLS trust anchor and proxy shared with the Hub API client.
type HTTPOptions struct {
	TLSCAFile string
	ProxyURL  string
}

// New creates an Updater configured with the Hub base URL for same-origin /downloads/ validation.
func New(hubBaseURL string) *Updater {
	u, _ := NewWithOptions(hubBaseURL, HTTPOptions{})
	return u
}

// NewWithOptions creates an Updater whose download client honors a custom CA bundle and proxy.
func NewWithOptions(hubBaseURL string, opts HTTPOptions) (*Updater, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(hubBaseURL), "/")
	transport, err := newTransport(opts)
	if err != nil {
		return nil, err
	}
	httpClient := newSafeHTTPClient(trimmed, 5*time.Minute)
	httpClient.Transport = transport
	return &Updater{
		hubBaseURL: trimmed,
		httpClient: httpClient,
		binaryName: platformBinaryName,
	}, nil
}

// newTransport clones the default transport and applies the optional proxy and extra CA bundle,
// mirroring agent/client so self-updates work wherever the Hub API client does.
func newTransport(opts HTTPOptions) (*http.Transport, error) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if proxyRaw := strings.TrimSpace(opts.ProxyURL); proxyRaw != "" {
		proxyURL, err := url.Parse(proxyRaw)
		if err != nil || proxyURL.Scheme == "" || proxyURL.Host == "" {
			return nil, errors.New("invalid proxy_url: must include scheme and host")
		}
		transport.Proxy = http.ProxyURL(proxyURL)
	}
	if caFile := strings.TrimSpace(opts.TLSCAFile); caFile != "" {
		pemBytes, err := os.ReadFile(caFile)
		if err != nil {
			return nil, fmt.Errorf("read tls_ca_file %q: %w", caFile, err)
		}
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(pemBytes) {
			return nil, fmt.Errorf("no valid PEM certificates found in tls_ca_file %q", caFile)
		}
		transport.TLSClientConfig = &tls.Config{
			MinVersion: tls.VersionTLS12,
			RootCAs:    pool,
		}
	}
	return transport, nil
}

func newSafeHTTPClient(hubBaseURL string, timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("too many redirects")
			}
			return validateRedirectURL(req.URL, hubBaseURL)
		},
	}
}

// ValidateDownloadURL checks that rawURL is either a same-origin /downloads/ URL on hubBaseURL
// or an official HTTPS GitHub release URL for TJRedwolf/tokenpulse.
func ValidateDownloadURL(rawURL, hubBaseURL string) error {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return errors.New("download url is empty")
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return errors.New("invalid download url")
	}
	if u.Scheme == "" || u.Host == "" {
		return errors.New("download url must include scheme and host")
	}
	if !trustedUpdateURL(u) {
		return errors.New("agent updates require HTTPS or loopback HTTP")
	}
	if hasDotDotSegment(u.Path) {
		return errors.New("download url path must not contain '..'")
	}

	if strings.EqualFold(u.Scheme, "https") &&
		strings.EqualFold(u.Host, "github.com") &&
		strings.HasPrefix(u.Path, githubReleases) &&
		len(u.Path) > len(githubReleases) {
		return nil
	}

	hubBaseURL = strings.TrimSpace(hubBaseURL)
	if hubBaseURL != "" {
		hubU, hubErr := url.Parse(hubBaseURL)
		if hubErr == nil && hubU.Host != "" &&
			(strings.EqualFold(hubU.Scheme, "http") || strings.EqualFold(hubU.Scheme, "https")) {
			basePrefix := strings.TrimRight(hubU.Path, "/") + "/downloads/"
			if strings.EqualFold(u.Scheme, hubU.Scheme) &&
				strings.EqualFold(u.Host, hubU.Host) &&
				strings.HasPrefix(u.Path, basePrefix) &&
				len(u.Path) > len(basePrefix) {
				return nil
			}
		}
	}

	return errors.New("disallowed download url")
}

func validateRedirectURL(u *url.URL, hubBaseURL string) error {
	if !trustedUpdateURL(u) {
		return errors.New("invalid redirect url")
	}
	if hubBaseURL != "" {
		if hubU, err := url.Parse(strings.TrimSpace(hubBaseURL)); err == nil && hubU.Host != "" {
			if strings.EqualFold(u.Scheme, hubU.Scheme) && strings.EqualFold(u.Host, hubU.Host) {
				return nil
			}
		}
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return errors.New("redirect to non-https url rejected")
	}
	if _, ok := allowedGitHubRedirectHosts[strings.ToLower(u.Host)]; !ok {
		return fmt.Errorf("redirect to untrusted host %q rejected", u.Host)
	}
	return nil
}

func trustedUpdateURL(u *url.URL) bool {
	return u != nil && u.Hostname() != "" && (u.Scheme == "https" || (u.Scheme == "http" && isLoopbackHost(u.Hostname())))
}

// TrustedUpdateHub checks the origin supplying update commands and expected checksums.
func TrustedUpdateHub(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && trustedUpdateURL(u)
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func hasDotDotSegment(p string) bool {
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

// Prepare downloads the update archive, verifies its SHA-256 checksum, and extracts the binary
// into a temporary file in the executable's directory.
func (u *Updater) Prepare(ctx context.Context, cmd protocol.AgentUpdateCommand) (*StagedUpdate, error) {
	if !TrustedUpdateHub(u.hubBaseURL) {
		return nil, errors.New("update commands require an HTTPS or loopback Hub")
	}
	if err := ValidateDownloadURL(cmd.DownloadURL, u.hubBaseURL); err != nil {
		return nil, err
	}

	exePath := u.exePath
	if exePath == "" {
		var err error
		exePath, err = ResolvedExecutable()
		if err != nil {
			return nil, fmt.Errorf("resolve executable: %w", err)
		}
	}

	dlURL, err := url.Parse(strings.TrimSpace(cmd.DownloadURL))
	if err != nil {
		return nil, fmt.Errorf("parse download url: %w", err)
	}
	archiveName := path.Base(dlURL.Path)

	expectedSHA, err := u.resolveExpectedSHA256(ctx, cmd, archiveName)
	if err != nil {
		return nil, err
	}

	dlPath, err := u.downloadAndVerifyArchive(ctx, cmd.DownloadURL, archiveName, expectedSHA)
	if err != nil {
		return nil, err
	}
	defer os.Remove(dlPath)

	binName := u.binaryName
	if binName == "" {
		binName = platformBinaryName
	}

	destDir := filepath.Dir(exePath)
	var tmpPath string
	lowerPath := strings.ToLower(dlURL.Path)
	switch {
	case strings.HasSuffix(lowerPath, ".tar.gz"), strings.HasSuffix(lowerPath, ".tgz"):
		tmpPath, err = extractFromTarGz(dlPath, binName, destDir)
	case strings.HasSuffix(lowerPath, ".zip"):
		tmpPath, err = extractFromZip(dlPath, binName, destDir)
	default:
		return nil, fmt.Errorf("unsupported archive format: %s", archiveName)
	}
	if err != nil {
		return nil, err
	}

	return &StagedUpdate{
		TmpPath: tmpPath,
		ExePath: exePath,
	}, nil
}

func (u *Updater) resolveExpectedSHA256(ctx context.Context, cmd protocol.AgentUpdateCommand, archiveName string) (string, error) {
	if raw := strings.ToLower(strings.TrimSpace(cmd.SHA256)); raw != "" {
		if !isHexSHA256(raw) {
			return "", errors.New("invalid sha256 value")
		}
		return raw, nil
	}

	checksumURL := strings.TrimSpace(cmd.ChecksumURL)
	if checksumURL == "" {
		return "", errors.New("missing expected sha256 or checksum_url")
	}
	if err := ValidateDownloadURL(checksumURL, u.hubBaseURL); err != nil {
		return "", fmt.Errorf("invalid checksum url: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, checksumURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Cache-Control", "no-cache")
	req.Header.Set("Pragma", "no-cache")
	resp, err := u.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("fetch checksums: %w", sanitizedHTTPError{err})
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("fetch checksums returned status %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxChecksumSize+1))
	if err != nil {
		return "", fmt.Errorf("read checksums: %w", err)
	}
	if len(body) > maxChecksumSize {
		return "", fmt.Errorf("checksums exceed %d byte limit", maxChecksumSize)
	}
	return parseChecksums(body, archiveName)
}

// Check the full relative path before matching a release file by basename.
func matchesArchiveEntry(name, target string) bool {
	name = strings.TrimPrefix(strings.ReplaceAll(name, "\\", "/"), "./")
	return fs.ValidPath(name) && !strings.ContainsAny(name, ":\x00") && path.Base(name) == target
}

func parseChecksums(data []byte, archiveName string) (string, error) {
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		sum := strings.ToLower(fields[0])
		if !isHexSHA256(sum) {
			continue
		}
		if matchesArchiveEntry(strings.TrimPrefix(fields[1], "*"), archiveName) {
			return sum, nil
		}
	}
	return "", fmt.Errorf("checksum not found for %s", archiveName)
}

func isHexSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func (u *Updater) downloadAndVerifyArchive(ctx context.Context, rawURL, archiveName, expectedSHA string) (string, error) {
	dlPath, actualSHA, err := u.downloadArchive(ctx, rawURL)
	if err == nil && strings.EqualFold(actualSHA, expectedSHA) {
		return dlPath, nil
	}
	if err == nil {
		_ = os.Remove(dlPath)
		log.Printf("WARNING: sha256 mismatch on first download of %s (got %s, want %s); retrying with cache bypass", archiveName, actualSHA, expectedSHA)
	} else if errors.Is(err, errIncompleteArchive) {
		log.Printf("WARNING: %v for %s; retrying once", err, archiveName)
	} else {
		return "", err
	}

	retryURL := rawURL
	if isSameOriginHubURL(rawURL, u.hubBaseURL) {
		busted, bustErr := withCacheBuster(rawURL, strconv.FormatInt(time.Now().UnixNano(), 10))
		if bustErr != nil {
			return "", bustErr
		}
		if err := ValidateDownloadURL(busted, u.hubBaseURL); err != nil {
			return "", err
		}
		retryURL = busted
	}

	dlPath, actualSHA, err = u.downloadArchive(ctx, retryURL)
	if err != nil {
		return "", err
	}
	if !strings.EqualFold(actualSHA, expectedSHA) {
		_ = os.Remove(dlPath)
		return "", fmt.Errorf("sha256 mismatch for %s: got %s, want %s", archiveName, actualSHA, expectedSHA)
	}
	return dlPath, nil
}

func isSameOriginHubURL(rawURL, hubBaseURL string) bool {
	hubBaseURL = strings.TrimSpace(hubBaseURL)
	if hubBaseURL == "" {
		return false
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return false
	}
	hubU, err := url.Parse(hubBaseURL)
	if err != nil || hubU.Scheme == "" || hubU.Host == "" {
		return false
	}
	return strings.EqualFold(u.Scheme, hubU.Scheme) && strings.EqualFold(u.Host, hubU.Host)
}

func withCacheBuster(rawURL, token string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set("_cb", token)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func (u *Updater) downloadArchive(ctx context.Context, rawURL string) (string, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Cache-Control", "no-cache")
	req.Header.Set("Pragma", "no-cache")
	resp, err := u.httpClient.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("download archive: %w", sanitizedHTTPError{err})
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", "", fmt.Errorf("download archive returned status %d", resp.StatusCode)
	}

	tmpFile, err := os.CreateTemp("", "tokenpulse-agent-dl-*")
	if err != nil {
		return "", "", err
	}
	tmpPath := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = tmpFile.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	hasher := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmpFile, hasher), io.LimitReader(resp.Body, maxArchiveSize+1))
	if n > maxArchiveSize {
		return "", "", fmt.Errorf("archive exceeds %d byte limit", maxArchiveSize)
	}
	hasLength := !resp.Uncompressed && resp.ContentLength >= 0
	// io.Copy consumes a bare EOF but propagates a wrapped EOF.
	if errors.Is(err, io.ErrUnexpectedEOF) || (hasLength && n < resp.ContentLength && errors.Is(err, io.EOF)) {
		return "", "", fmt.Errorf("%w: got %d bytes: %w", errIncompleteArchive, n, err)
	}
	if err != nil {
		return "", "", fmt.Errorf("write archive: %w", err)
	}
	if hasLength && n != resp.ContentLength {
		return "", "", fmt.Errorf("%w: got %d bytes, want %d", errIncompleteArchive, n, resp.ContentLength)
	}
	if err := tmpFile.Close(); err != nil {
		return "", "", err
	}

	cleanup = false
	return tmpPath, hex.EncodeToString(hasher.Sum(nil)), nil
}

func extractFromTarGz(archivePath, targetName, destDir string) (string, error) {
	f, err := os.Open(archivePath)
	if err != nil {
		return "", err
	}
	defer f.Close()

	gzr, err := gzip.NewReader(f)
	if err != nil {
		return "", fmt.Errorf("open gzip: %w", err)
	}
	defer gzr.Close()

	// Bound decompression while Next skips entries preceding the binary.
	scan := &io.LimitedReader{R: gzr, N: maxArchiveSize}
	tr := tar.NewReader(scan)
	for {
		hdr, err := tr.Next()
		if err != nil && scan.N == 0 {
			return "", fmt.Errorf("tar scan exceeds %d byte limit", maxArchiveSize)
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", fmt.Errorf("read tar: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg || !matchesArchiveEntry(hdr.Name, targetName) {
			continue
		}
		if hdr.Size > maxArchiveSize {
			return "", fmt.Errorf("extracted binary exceeds %d byte limit", maxArchiveSize)
		}
		scan.N = hdr.Size
		return writeTempBinary(destDir, tr)
	}
	return "", fmt.Errorf("binary %q not found in tar.gz archive", targetName)
}

func extractFromZip(archivePath, targetName, destDir string) (string, error) {
	zr, err := zip.OpenReader(archivePath)
	if zr != nil {
		defer zr.Close() // OpenReader can return a reader alongside ErrInsecurePath.
	}
	if err != nil {
		return "", fmt.Errorf("open zip: %w", err)
	}

	for _, zf := range zr.File {
		if !zf.Mode().IsRegular() || !matchesArchiveEntry(zf.Name, targetName) {
			continue
		}
		if zf.UncompressedSize64 > maxArchiveSize {
			return "", fmt.Errorf("extracted binary exceeds %d byte limit", maxArchiveSize)
		}
		rc, err := zf.Open()
		if err != nil {
			return "", fmt.Errorf("open zip entry: %w", err)
		}
		tmpPath, writeErr := writeTempBinary(destDir, rc)
		_ = rc.Close()
		return tmpPath, writeErr
	}
	return "", fmt.Errorf("binary %q not found in zip archive", targetName)
}

func writeTempBinary(destDir string, r io.Reader) (string, error) {
	tmpFile, err := os.CreateTemp(destDir, ".tokenpulse-agent-new-*")
	if err != nil {
		return "", err
	}
	tmpPath := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = tmpFile.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	n, err := io.Copy(tmpFile, io.LimitReader(r, maxArchiveSize+1))
	if err != nil {
		return "", fmt.Errorf("extract binary: %w", err)
	}
	if n == 0 {
		return "", errors.New("extracted binary is empty")
	}
	if n > maxArchiveSize {
		return "", fmt.Errorf("extracted binary exceeds %d byte limit", maxArchiveSize)
	}
	if err := tmpFile.Chmod(0o755); err != nil {
		return "", fmt.Errorf("chmod binary: %w", err)
	}
	if err := tmpFile.Sync(); err != nil {
		return "", fmt.Errorf("sync binary: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return "", err
	}

	cleanup = false
	return tmpPath, nil
}

func newWebhookHTTPClient(opts HTTPOptions) (*http.Client, error) {
	transport, err := newTransport(opts)
	if err != nil {
		return nil, err
	}
	return &http.Client{
		Timeout:       webhookTimeout,
		Transport:     transport,
		CheckRedirect: webhookCheckRedirect,
	}, nil
}

func webhookCheckRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > 5 {
		return errors.New("too many redirects")
	}
	scheme := strings.ToLower(req.URL.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("redirect to disallowed scheme %q rejected", req.URL.Scheme)
	}
	if len(via) > 0 {
		orig := via[0].URL
		prev := via[len(via)-1].URL
		if (strings.EqualFold(orig.Scheme, "https") || strings.EqualFold(prev.Scheme, "https")) && scheme != "https" {
			return errors.New("redirect HTTPS to HTTP downgrade rejected")
		}
		if !strings.EqualFold(req.URL.Host, orig.Host) {
			req.Header.Del("Authorization")
		}
	}
	return nil
}

// TriggerWebhookUpdate sends an HTTP POST notification to the configured Docker updater webhook.
func TriggerWebhookUpdate(ctx context.Context, currentVersion, targetVersion string) error {
	return TriggerWebhookUpdateWithOptions(ctx, HTTPOptions{}, currentVersion, targetVersion)
}

// TriggerWebhookUpdateWithOptions is TriggerWebhookUpdate with a custom CA bundle and proxy.
func TriggerWebhookUpdateWithOptions(ctx context.Context, opts HTTPOptions, currentVersion, targetVersion string) error {
	httpClient, err := newWebhookHTTPClient(opts)
	if err != nil {
		return err
	}
	return triggerWebhookUpdateWithClient(ctx, httpClient, currentVersion, targetVersion)
}

func triggerWebhookUpdateWithClient(ctx context.Context, httpClient *http.Client, currentVersion, targetVersion string) error {
	webhookURL, webhookToken := UpdaterWebhookConfig()
	if webhookURL == "" {
		return errors.New("updater webhook URL is not configured")
	}

	payload, err := json.Marshal(map[string]string{
		"component":       "agent",
		"current_version": currentVersion,
		"target_version":  targetVersion,
	})
	if err != nil {
		return fmt.Errorf("marshal webhook payload: %w", err)
	}

	reqCtx, cancel := context.WithTimeout(ctx, webhookTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, webhookURL, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("build webhook request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "tokenpulse-agent/"+currentVersion)
	if webhookToken != "" {
		req.Header.Set("Authorization", "Bearer "+webhookToken)
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("webhook request failed: %w", sanitizedHTTPError{err})
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// The upstream response body is deliberately not propagated: the error is reported to the Hub.
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("webhook returned HTTP %d", resp.StatusCode)
	}
	return nil
}

// Keep errors.Is/As working without printing the request's query or user info.
type sanitizedHTTPError struct{ error }

func (e sanitizedHTTPError) Error() string { return SanitizeError(e.error) }
func (e sanitizedHTTPError) Unwrap() error { return e.error }

const maxSanitizedErrorRunes = 256

var (
	sanitizeURLRe     = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.\-]*://[^\s"'<>]+`)
	sanitizeWinPathRe = regexp.MustCompile(`(^|[\s"'(=\[])(?:[A-Za-z]:[\\/]|\\\\)[^\s"'<>)\];,]*`)
	sanitizeUnixPath  = regexp.MustCompile(`(^|[\s"'(=\[])(/[^\s"'<>)\]:;,]+)`)
)

// SanitizeError renders err for reporting to the Hub: URLs lose their user info, query and
// fragment, local filesystem paths are replaced by a placeholder, control characters are dropped
// and the result is length-limited. The full error should only be logged locally.
func SanitizeError(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	var urls []string
	msg = sanitizeURLRe.ReplaceAllStringFunc(msg, func(raw string) string {
		trailing := ""
		for len(raw) > 0 && strings.ContainsRune(".,;:)]}", rune(raw[len(raw)-1])) {
			trailing = string(raw[len(raw)-1]) + trailing
			raw = raw[:len(raw)-1]
		}
		var sanitized string
		u, perr := url.Parse(raw)
		if perr != nil || u.Host == "" {
			sanitized = "<url>"
		} else {
			u.User = nil
			u.RawQuery = ""
			u.ForceQuery = false
			u.Fragment = ""
			u.RawFragment = ""
			sanitized = u.String()
		}
		idx := len(urls)
		urls = append(urls, sanitized)
		return "\x00" + strconv.Itoa(idx) + "\x00" + trailing
	})
	msg = sanitizeWinPathRe.ReplaceAllString(msg, "${1}<path>")
	msg = sanitizeUnixPath.ReplaceAllString(msg, "${1}<path>")
	for i, raw := range urls {
		msg = strings.Replace(msg, "\x00"+strconv.Itoa(i)+"\x00", raw, 1)
	}

	var b strings.Builder
	n := 0
	for _, r := range msg {
		if r < 0x20 || r == 0x7f {
			continue
		}
		if n >= maxSanitizedErrorRunes {
			break
		}
		b.WriteRune(r)
		n++
	}
	return strings.TrimSpace(b.String())
}
