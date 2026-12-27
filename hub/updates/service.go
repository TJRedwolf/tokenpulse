package updates

import (
	"bufio"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

const (
	defaultGitHubAPIBase             = "https://api.github.com"
	defaultReleaseDownloadBase       = "https://github.com/TJRedwolf/tokenpulse/releases/download"
	releaseRepoPath                  = "/repos/TJRedwolf/tokenpulse/releases?per_page=30"
	checkInterval                    = 6 * time.Hour
	manualCheckCooldown              = time.Minute
	apiRequestTimeout                = 30 * time.Second
	UpdateStatusRestarting           = "restarting"
	maxChecksumsBytes          int64 = 1 << 20 // 1 MiB
	maxReleasesResponseBytes   int64 = 4 << 20 // 4 MiB
)

var (
	semverRe        = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`)
	platformTokenRe = regexp.MustCompile(`^[a-z0-9]+$`)
)

// IsValidSemVer reports whether v (after normalization) is a strict SemVer string without path traversal.
func IsValidSemVer(v string) bool {
	norm := protocol.NormalizeVersion(v)
	return semverRe.MatchString(norm) && !strings.Contains(norm, "..")
}

var (
	ErrUpdateInProgress    = errors.New("hub update is already in progress")
	ErrSelfUpdateDisabled  = errors.New("hub self-update is not available in this deployment mode")
	ErrInvalidTargetVer    = errors.New("invalid target version")
	ErrUntrustedReleaseURL = errors.New("release download URL is not from trusted GitHub Releases")
)

type githubRelease struct {
	TagName     string    `json:"tag_name"`
	Name        string    `json:"name"`
	Body        string    `json:"body"`
	HTMLURL     string    `json:"html_url"`
	Draft       bool      `json:"draft"`
	Prerelease  bool      `json:"prerelease"`
	PublishedAt time.Time `json:"published_at"`
}

// Service checks GitHub Releases for TokenPulse updates, resolves agent download URLs,
// and coordinates Hub self-update or webhook-based Docker updates.
type Service struct {
	currentVersion string
	deployMode     string
	canSelfUpdate  bool

	httpClient             *http.Client
	webhookClient          *http.Client
	apiBaseURL             string
	releaseDownloadBaseURL string
	downloadsDirs          []string

	checkEnabled bool
	githubToken  string
	webhookURL   string
	webhookToken string

	execPathFunc       func() (string, error)
	exitFunc           func()
	exitFuncCustom     bool
	execFunc           func(argv0 string, argv []string, envv []string) error
	webhookGraceWindow time.Duration
	restartDelay       time.Duration

	checkMu          sync.Mutex
	mu               sync.RWMutex
	releases         []protocol.ReleaseNoteDTO
	latestRelease    *protocol.ReleaseNoteDTO
	changelog        []protocol.ReleaseNoteDTO
	etag             string
	checkedAt        *time.Time
	lastCheckAttempt time.Time
	checkError       string

	selfMu       sync.Mutex
	updating     bool
	updateStatus string
	updateError  string
}

// NewService constructs a Hub updates Service initialized from environment variables.
func NewService(currentVersion string) *Service {
	ver := strings.TrimSpace(currentVersion)
	if ver == "" {
		ver = "dev"
	}

	mode := detectDeployMode()
	canSelf := mode == protocol.DeployModeBinary && isExecutableDirWritable(os.Executable)

	checkEnabled := true
	if raw := strings.TrimSpace(strings.ToLower(os.Getenv("TOKENPULSE_UPDATE_CHECK"))); raw == "false" || raw == "0" || raw == "no" {
		checkEnabled = false
	}

	svc := &Service{
		currentVersion:         ver,
		deployMode:             mode,
		canSelfUpdate:          canSelf,
		apiBaseURL:             defaultGitHubAPIBase,
		releaseDownloadBaseURL: defaultReleaseDownloadBase,
		downloadsDirs:          []string{"/downloads", "downloads"},
		checkEnabled:           checkEnabled,
		githubToken:            strings.TrimSpace(os.Getenv("TOKENPULSE_GITHUB_TOKEN")),
		webhookURL:             strings.TrimSpace(os.Getenv("TOKENPULSE_UPDATER_WEBHOOK_URL")),
		webhookToken:           strings.TrimSpace(os.Getenv("TOKENPULSE_UPDATER_WEBHOOK_TOKEN")),
		execPathFunc:           os.Executable,
		exitFunc: func() {
			if p, err := os.FindProcess(os.Getpid()); err == nil {
				if err := p.Signal(syscall.SIGTERM); err == nil {
					return
				}
			}
			os.Exit(0)
		},
	}
	svc.webhookGraceWindow = webhookGraceWindow
	svc.restartDelay = defaultRestartDelay
	svc.httpClient = &http.Client{
		CheckRedirect: svc.checkRedirect,
	}
	svc.webhookClient = &http.Client{
		Timeout:       30 * time.Second,
		CheckRedirect: checkWebhookRedirect,
	}
	return svc
}

// SetHTTPClient overrides the HTTP client used for GitHub API, artifact downloads, and webhooks (for tests).
func (s *Service) SetHTTPClient(c *http.Client) {
	if c != nil {
		s.httpClient = c
		s.webhookClient = c
	}
}

// SetAPIBaseURL overrides the GitHub API base URL (for tests).
func (s *Service) SetAPIBaseURL(baseURL string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.apiBaseURL = strings.TrimRight(baseURL, "/")
}

// SetReleaseDownloadBaseURL overrides the GitHub Releases download base URL (for tests).
func (s *Service) SetReleaseDownloadBaseURL(baseURL string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.releaseDownloadBaseURL = strings.TrimRight(baseURL, "/")
}

// SetDownloadsDirs overrides the local downloads directories searched for bundled agent archives (for tests).
func (s *Service) SetDownloadsDirs(dirs []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.downloadsDirs = dirs
}

// SetDeployInfo overrides deployMode and canSelfUpdate (for tests).
func (s *Service) SetDeployInfo(mode string, canSelfUpdate bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deployMode = mode
	s.canSelfUpdate = canSelfUpdate
}

// SetExecPathFunc overrides os.Executable lookup (for tests).
func (s *Service) SetExecPathFunc(fn func() (string, error)) {
	s.execPathFunc = fn
}

// SetExitFunc overrides process termination after self-update (for tests).
func (s *Service) SetExitFunc(fn func()) {
	s.exitFunc = fn
	s.exitFuncCustom = true
}

// SetExecFunc overrides syscall.Exec after self-update on Unix (for tests).
func (s *Service) SetExecFunc(fn func(argv0 string, argv []string, envv []string) error) {
	s.execFunc = fn
}

// SetWebhookGraceWindow overrides the synchronous wait window for Docker webhook triggers (for tests).
func (s *Service) SetWebhookGraceWindow(d time.Duration) {
	if d > 0 {
		s.webhookGraceWindow = d
	}
}

// SetRestartDelay overrides the pre-restart flush delay during binary self-update (for tests).
func (s *Service) SetRestartDelay(d time.Duration) {
	if d >= 0 {
		s.restartDelay = d
	}
}

// CleanupOldBinary removes any leftover <exe>.old file from a previous self-update.
func CleanupOldBinary() {
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil && resolved != "" {
		exe = resolved
	}
	_ = os.Remove(exe + ".old")
}

// SetWebhook configures the Docker updater webhook URL and optional bearer token (for tests).
func (s *Service) SetWebhook(url, token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.webhookURL = strings.TrimSpace(url)
	s.webhookToken = strings.TrimSpace(token)
}

// SetCheckEnabled toggles update checks (for tests).
func (s *Service) SetCheckEnabled(enabled bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.checkEnabled = enabled
}

// CurrentVersion returns the running Hub version string.
func (s *Service) CurrentVersion() string {
	return s.currentVersion
}

// DeployMode returns the detected deployment mode ("binary", "docker", or "unknown").
func (s *Service) DeployMode() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.deployMode
}

// CanSelfUpdate reports whether the Hub can perform an in-place binary self-update.
func (s *Service) CanSelfUpdate() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.canSelfUpdate
}

// WebhookEnabled reports whether a valid http/https updater webhook URL is configured.
func (s *Service) WebhookEnabled() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return isHTTPURL(s.webhookURL)
}

// CheckEnabled reports whether periodic and manual GitHub update checks are enabled.
func (s *Service) CheckEnabled() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.checkEnabled
}

// LatestVersion returns the latest non-draft, non-prerelease version discovered, or empty string.
func (s *Service) LatestVersion() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.latestRelease == nil {
		return ""
	}
	return s.latestRelease.Version
}

// StartCheckLoop launches the background 6-hour release check loop if checks are enabled.
func (s *Service) StartCheckLoop(ctx context.Context) {
	if !s.CheckEnabled() {
		return
	}
	go func() {
		if err := s.CheckNow(ctx, false); err != nil {
			log.Printf("updates: initial release check failed: %v", err)
		}
		ticker := time.NewTicker(checkInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := s.CheckNow(ctx, false); err != nil {
					log.Printf("updates: periodic release check failed: %v", err)
				}
			}
		}
	}()
}

// CheckNow queries the GitHub Releases API for new versions, honoring ETag and manual cooldown.
func (s *Service) CheckNow(ctx context.Context, manual bool) error {
	s.checkMu.Lock()
	defer s.checkMu.Unlock()

	s.mu.Lock()
	if !s.checkEnabled {
		s.mu.Unlock()
		return nil
	}
	now := time.Now().UTC()
	if manual && !s.lastCheckAttempt.IsZero() && now.Sub(s.lastCheckAttempt) < manualCheckCooldown {
		s.mu.Unlock()
		return nil
	}
	etag := s.etag
	apiBase := s.apiBaseURL
	token := s.githubToken
	s.mu.Unlock()

	reqCtx, cancel := context.WithTimeout(ctx, apiRequestTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, apiBase+releaseRepoPath, nil)
	if err != nil {
		s.recordCheckError(now, fmt.Errorf("build github request: %w", err))
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "tokenpulse-hub/"+s.currentVersion)
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		s.recordCheckError(now, fmt.Errorf("github releases request failed: %w", err))
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified {
		s.mu.Lock()
		s.lastCheckAttempt = now
		s.checkedAt = &now
		s.checkError = ""
		s.mu.Unlock()
		return nil
	}

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		err := fmt.Errorf("github releases returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
		s.recordCheckError(now, err)
		return err
	}

	var rawReleases []githubRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxReleasesResponseBytes)).Decode(&rawReleases); err != nil {
		err = fmt.Errorf("decode github releases: %w", err)
		s.recordCheckError(now, err)
		return err
	}

	filtered := make([]protocol.ReleaseNoteDTO, 0, len(rawReleases))
	for _, r := range rawReleases {
		if r.Draft || r.Prerelease {
			continue
		}
		ver := protocol.NormalizeVersion(r.TagName)
		if ver == "" {
			continue
		}
		name := strings.TrimSpace(r.Name)
		if name == "" {
			name = r.TagName
		}
		filtered = append(filtered, protocol.ReleaseNoteDTO{
			Version:     ver,
			TagName:     r.TagName,
			Name:        name,
			Body:        r.Body,
			HTMLURL:     r.HTMLURL,
			PublishedAt: r.PublishedAt,
		})
	}

	sort.Slice(filtered, func(i, j int) bool {
		return protocol.CompareVersions(filtered[i].Version, filtered[j].Version) > 0
	})

	var latest *protocol.ReleaseNoteDTO
	if len(filtered) > 0 {
		l := filtered[0]
		latest = &l
	}

	changelog := buildChangelog(filtered, s.currentVersion, latest)
	newETag := strings.TrimSpace(resp.Header.Get("ETag"))

	s.mu.Lock()
	s.releases = filtered
	s.latestRelease = latest
	s.changelog = changelog
	if newETag != "" {
		s.etag = newETag
	}
	s.lastCheckAttempt = now
	s.checkedAt = &now
	s.checkError = ""
	s.mu.Unlock()

	return nil
}

func (s *Service) recordCheckError(now time.Time, err error) {
	// sanitizeUpdateError takes s.mu.RLock, so compute it before locking.
	msg := s.sanitizeUpdateError(err)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastCheckAttempt = now
	s.checkedAt = &now
	s.checkError = msg
}

func buildChangelog(sortedDesc []protocol.ReleaseNoteDTO, currentVersion string, latest *protocol.ReleaseNoteDTO) []protocol.ReleaseNoteDTO {
	if len(sortedDesc) == 0 {
		return nil
	}
	if latest != nil && protocol.IsNewerVersion(latest.Version, currentVersion) {
		var out []protocol.ReleaseNoteDTO
		for _, r := range sortedDesc {
			if protocol.CompareVersions(r.Version, currentVersion) > 0 &&
				protocol.CompareVersions(r.Version, latest.Version) <= 0 {
				out = append(out, r)
			}
		}
		return out
	}
	limit := 3
	if len(sortedDesc) < limit {
		limit = len(sortedDesc)
	}
	out := make([]protocol.ReleaseNoteDTO, limit)
	copy(out, sortedDesc[:limit])
	return out
}

// GetUpdates returns a snapshot of Hub update status, release notes, and outdated device count.
func (s *Service) GetUpdates(outdatedDevices int) protocol.UpdatesResponse {
	s.mu.RLock()
	deployMode := s.deployMode
	canSelf := s.canSelfUpdate
	webhookEnabled := isHTTPURL(s.webhookURL)
	checkEnabled := s.checkEnabled
	checkError := s.checkError
	var latestCopy *protocol.ReleaseNoteDTO
	if s.latestRelease != nil {
		c := *s.latestRelease
		latestCopy = &c
	}
	var changelogCopy []protocol.ReleaseNoteDTO
	if len(s.changelog) > 0 {
		changelogCopy = make([]protocol.ReleaseNoteDTO, len(s.changelog))
		copy(changelogCopy, s.changelog)
	}
	var checkedAtCopy *time.Time
	if s.checkedAt != nil {
		t := *s.checkedAt
		checkedAtCopy = &t
	}
	s.mu.RUnlock()

	s.selfMu.Lock()
	updateStatus := s.updateStatus
	updateError := s.updateError
	s.selfMu.Unlock()

	latestVer := ""
	updateAvail := false
	if latestCopy != nil {
		latestVer = latestCopy.Version
		if !strings.EqualFold(s.currentVersion, "dev") {
			updateAvail = protocol.IsNewerVersion(latestVer, s.currentVersion)
		}
	}

	return protocol.UpdatesResponse{
		Hub: protocol.HubUpdateInfo{
			CurrentVersion:  s.currentVersion,
			LatestVersion:   latestVer,
			UpdateAvailable: updateAvail,
			DeployMode:      deployMode,
			CanSelfUpdate:   canSelf,
			WebhookEnabled:  webhookEnabled,
			UpdateStatus:    updateStatus,
			UpdateError:     updateError,
		},
		LatestRelease:   latestCopy,
		Changelog:       changelogCopy,
		CheckedAt:       checkedAtCopy,
		CheckEnabled:    checkEnabled,
		CheckError:      checkError,
		OutdatedDevices: outdatedDevices,
	}
}

// ResolveAgentDownload determines whether an agent should download its update from
// the Hub's local /downloads directory (when Hub and target versions match and the archive exists)
// or directly from GitHub Releases.
func (s *Service) ResolveAgentDownload(hubBaseURL, targetVersion, goos, goarch string) (*protocol.AgentUpdateCommand, error) {
	normTarget := protocol.NormalizeVersion(targetVersion)
	if !IsValidSemVer(normTarget) {
		return nil, ErrInvalidTargetVer
	}
	goos = strings.ToLower(strings.TrimSpace(goos))
	goarch = strings.ToLower(strings.TrimSpace(goarch))
	if !platformTokenRe.MatchString(goos) || !platformTokenRe.MatchString(goarch) {
		return nil, fmt.Errorf("invalid agent os or arch")
	}

	archive := archiveFilename("tokenpulse-agent", goos, goarch)
	base := strings.TrimRight(strings.TrimSpace(hubBaseURL), "/")

	s.mu.RLock()
	currentVer := s.currentVersion
	downloadsDirs := append([]string(nil), s.downloadsDirs...)
	dlBase := strings.TrimRight(s.releaseDownloadBaseURL, "/")
	s.mu.RUnlock()

	if base != "" && protocol.NormalizeVersion(currentVer) == normTarget {
		for _, dir := range downloadsDirs {
			archivePath := filepath.Join(dir, archive)
			info, err := os.Stat(archivePath)
			if err == nil && !info.IsDir() {
				var sha string
				if data, err := os.ReadFile(filepath.Join(dir, "checksums.txt")); err == nil {
					sha, _ = parseChecksumForFile(data, archive)
				}
				versionSeg := url.PathEscape("v" + normTarget)
				downloadURL := fmt.Sprintf("%s/downloads/%s/%s", base, versionSeg, archive)
				if len(sha) >= 12 {
					downloadURL += "?sha=" + sha[:12]
				}
				return &protocol.AgentUpdateCommand{
					TargetVersion: normTarget,
					DownloadURL:   downloadURL,
					ChecksumURL:   fmt.Sprintf("%s/downloads/%s/checksums.txt", base, versionSeg),
					SHA256:        sha,
				}, nil
			}
		}
	}

	return &protocol.AgentUpdateCommand{
		TargetVersion: normTarget,
		DownloadURL:   fmt.Sprintf("%s/v%s/%s", dlBase, normTarget, archive),
		ChecksumURL:   fmt.Sprintf("%s/v%s/checksums.txt", dlBase, normTarget),
	}, nil
}

func archiveFilename(binaryName, goos, goarch string) string {
	ext := ".tar.gz"
	if strings.EqualFold(goos, "windows") {
		ext = ".zip"
	}
	return fmt.Sprintf("%s_%s_%s%s", binaryName, goos, goarch, ext)
}

func parseChecksumForFile(checksums []byte, filename string) (string, bool) {
	scanner := bufio.NewScanner(strings.NewReader(string(checksums)))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		sum := strings.TrimSpace(fields[0])
		name := strings.TrimPrefix(strings.TrimSpace(fields[1]), "*")
		if name == filename && len(sum) == 64 && isHexString(sum) {
			return strings.ToLower(sum), true
		}
	}
	return "", false
}

func isHexString(s string) bool {
	_, err := hex.DecodeString(s)
	return err == nil
}

func detectDeployMode() string {
	if env := strings.TrimSpace(strings.ToLower(os.Getenv("TOKENPULSE_DEPLOY_MODE"))); env != "" {
		switch env {
		case protocol.DeployModeDocker, protocol.DeployModeBinary:
			return env
		}
	}
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return protocol.DeployModeDocker
	}
	if _, err := os.Stat("/run/.containerenv"); err == nil {
		return protocol.DeployModeDocker
	}
	if data, err := os.ReadFile("/proc/1/cgroup"); err == nil {
		content := strings.ToLower(string(data))
		if strings.Contains(content, "docker") ||
			strings.Contains(content, "containerd") ||
			strings.Contains(content, "kubepods") ||
			strings.Contains(content, "podman") {
			return protocol.DeployModeDocker
		}
	}
	return protocol.DeployModeBinary
}

func isExecutableDirWritable(execFn func() (string, error)) bool {
	exe, err := execFn()
	if err != nil || exe == "" {
		return false
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil && resolved != "" {
		exe = resolved
	}
	dir := filepath.Dir(exe)
	f, err := os.CreateTemp(dir, ".tokenpulse-write-check-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

func isHTTPURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	return (scheme == "http" || scheme == "https") && u.Host != ""
}

func checkWebhookRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 5 {
		return errors.New("stopped after 5 redirects")
	}
	if req == nil || req.URL == nil || !isHTTPURL(req.URL.String()) {
		return errors.New("redirect to non-HTTP URL blocked")
	}
	if len(via) > 0 && via[0].URL != nil {
		prev := via[len(via)-1].URL
		if strings.EqualFold(prev.Scheme, "https") && !strings.EqualFold(req.URL.Scheme, "https") {
			return errors.New("HTTPS downgrade redirect blocked")
		}
		if !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
			req.Header.Del("Authorization")
		}
	}
	return nil
}

func (s *Service) checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if req == nil || req.URL == nil || !s.isAllowedRedirectURL(req.URL) {
		target := ""
		if req != nil && req.URL != nil {
			target = req.URL.String()
		}
		return fmt.Errorf("redirect to untrusted URL %q blocked", target)
	}
	if len(via) > 0 && via[0].URL != nil && !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
		req.Header.Del("Authorization")
	}
	return nil
}

func (s *Service) isAllowedRedirectURL(u *url.URL) bool {
	if u == nil || u.Host == "" {
		return false
	}
	if strings.EqualFold(u.Scheme, "https") {
		switch strings.ToLower(u.Host) {
		case "github.com",
			"objects.githubusercontent.com",
			"release-assets.githubusercontent.com",
			"github-releases.githubusercontent.com":
			return true
		}
	}
	s.mu.RLock()
	bases := []string{s.apiBaseURL, s.releaseDownloadBaseURL}
	s.mu.RUnlock()
	for _, rawBase := range bases {
		if rawBase == "" {
			continue
		}
		base, err := url.Parse(rawBase)
		if err != nil || base.Scheme == "" || base.Host == "" {
			continue
		}
		if strings.EqualFold(u.Scheme, base.Scheme) && strings.EqualFold(u.Host, base.Host) {
			return true
		}
	}
	return false
}
