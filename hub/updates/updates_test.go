package updates_test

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
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TJRedwolf/tokenpulse/hub/updates"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

func TestCheckNow_ReleasesETagAndChangelog(t *testing.T) {
	var hits atomic.Int32
	var gotIfNoneMatch string
	var gotAuth string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		gotIfNoneMatch = r.Header.Get("If-None-Match")
		gotAuth = r.Header.Get("Authorization")
		if gotIfNoneMatch == `"etag-v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"etag-v1"`)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[
			{"tag_name":"v0.5.0-rc.1","name":"RC","prerelease":true,"draft":false,"published_at":"2026-04-05T00:00:00Z"},
			{"tag_name":"v0.5.0","name":"Draft","prerelease":false,"draft":true,"published_at":"2026-04-05T00:00:00Z"},
			{"tag_name":"v0.1.0","name":"v0.1.0","body":"init","html_url":"https://example.com/0.1.0","published_at":"2026-01-01T00:00:00Z"},
			{"tag_name":"v0.2.0","name":"v0.2.0","body":"two","html_url":"https://example.com/0.2.0","published_at":"2026-02-01T00:00:00Z"},
			{"tag_name":"v0.3.0","name":"v0.3.0","body":"three","html_url":"https://example.com/0.3.0","published_at":"2026-03-01T00:00:00Z"},
			{"tag_name":"v0.4.0","name":"v0.4.0","body":"four","html_url":"https://example.com/0.4.0","published_at":"2026-04-01T00:00:00Z"}
		]`))
	}))
	defer srv.Close()

	t.Setenv("TOKENPULSE_GITHUB_TOKEN", "ghp_test123")
	svc := updates.NewService("0.2.0")
	svc.SetAPIBaseURL(srv.URL)

	if err := svc.CheckNow(context.Background(), false); err != nil {
		t.Fatalf("CheckNow #1: %v", err)
	}
	if gotAuth != "Bearer ghp_test123" {
		t.Fatalf("expected Bearer token header, got %q", gotAuth)
	}

	resp := svc.GetUpdates(2)
	if !resp.Hub.UpdateAvailable || resp.Hub.LatestVersion != "0.4.0" {
		t.Fatalf("expected UpdateAvailable=true LatestVersion=0.4.0, got %+v", resp.Hub)
	}
	if resp.OutdatedDevices != 2 {
		t.Fatalf("expected OutdatedDevices=2, got %d", resp.OutdatedDevices)
	}
	if len(resp.Changelog) != 2 || resp.Changelog[0].Version != "0.4.0" || resp.Changelog[1].Version != "0.3.0" {
		t.Fatalf("unexpected changelog for (0.2.0, 0.4.0]: %+v", resp.Changelog)
	}

	// Second non-manual check should send If-None-Match and handle 304 Not Modified.
	if err := svc.CheckNow(context.Background(), false); err != nil {
		t.Fatalf("CheckNow #2 (304): %v", err)
	}
	if gotIfNoneMatch != `"etag-v1"` {
		t.Fatalf("expected If-None-Match=\"etag-v1\", got %q", gotIfNoneMatch)
	}
	if hits.Load() != 2 {
		t.Fatalf("expected 2 server hits, got %d", hits.Load())
	}

	// Manual check within 1m cooldown should be skipped without hitting server.
	if err := svc.CheckNow(context.Background(), true); err != nil {
		t.Fatalf("CheckNow manual cooldown: %v", err)
	}
	if hits.Load() != 2 {
		t.Fatalf("expected manual check within cooldown not to hit server, got %d hits", hits.Load())
	}

	// Up-to-date service should return latest 3 releases in Changelog.
	upToDate := updates.NewService("0.4.0")
	upToDate.SetAPIBaseURL(srv.URL)
	if err := upToDate.CheckNow(context.Background(), false); err != nil {
		t.Fatalf("upToDate CheckNow: %v", err)
	}
	upResp := upToDate.GetUpdates(0)
	if upResp.Hub.UpdateAvailable {
		t.Fatalf("expected UpdateAvailable=false for 0.4.0")
	}
	if len(upResp.Changelog) != 3 || upResp.Changelog[0].Version != "0.4.0" || upResp.Changelog[2].Version != "0.2.0" {
		t.Fatalf("expected latest 3 releases when up-to-date, got %+v", upResp.Changelog)
	}
}

func TestResolveAgentDownload(t *testing.T) {
	dlDir := t.TempDir()
	archiveName := "tokenpulse-agent_linux_amd64.tar.gz"
	if err := os.WriteFile(filepath.Join(dlDir, archiveName), []byte("archive-bytes"), 0o644); err != nil {
		t.Fatalf("write archive: %v", err)
	}
	expectedSHA := strings.Repeat("a", 64)
	checksumContent := fmt.Sprintf("%s  %s\n", expectedSHA, archiveName)
	if err := os.WriteFile(filepath.Join(dlDir, "checksums.txt"), []byte(checksumContent), 0o644); err != nil {
		t.Fatalf("write checksums: %v", err)
	}

	svc := updates.NewService("v0.2.0")
	svc.SetDownloadsDirs([]string{dlDir})

	// Matching Hub version & local file present -> versioned Hub /downloads URL + SHA256.
	cmd, err := svc.ResolveAgentDownload("https://hub.example.com/", "0.2.0", "linux", "amd64")
	if err != nil {
		t.Fatalf("ResolveAgentDownload local: %v", err)
	}
	wantLocalDL := "https://hub.example.com/downloads/v0.2.0/" + archiveName + "?sha=aaaaaaaaaaaa"
	if cmd.DownloadURL != wantLocalDL {
		t.Fatalf("unexpected DownloadURL: got %s, want %s", cmd.DownloadURL, wantLocalDL)
	}
	wantLocalChecksum := "https://hub.example.com/downloads/v0.2.0/checksums.txt"
	if cmd.ChecksumURL != wantLocalChecksum {
		t.Fatalf("unexpected ChecksumURL: got %s, want %s", cmd.ChecksumURL, wantLocalChecksum)
	}
	if cmd.SHA256 != expectedSHA {
		t.Fatalf("expected SHA256=%s, got %s", expectedSHA, cmd.SHA256)
	}

	// Different target version -> GitHub Releases URL.
	cmdGH, err := svc.ResolveAgentDownload("https://hub.example.com", "0.3.0", "windows", "arm64")
	if err != nil {
		t.Fatalf("ResolveAgentDownload github: %v", err)
	}
	wantDL := "https://github.com/TJRedwolf/tokenpulse/releases/download/v0.3.0/tokenpulse-agent_windows_arm64.zip"
	if cmdGH.DownloadURL != wantDL {
		t.Fatalf("expected %s, got %s", wantDL, cmdGH.DownloadURL)
	}
	if cmdGH.ChecksumURL != "https://github.com/TJRedwolf/tokenpulse/releases/download/v0.3.0/checksums.txt" {
		t.Fatalf("unexpected github ChecksumURL: %s", cmdGH.ChecksumURL)
	}
}

func TestTriggerHubUpdate_DockerWebhook(t *testing.T) {
	var gotAuth string
	var gotBody map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", r.Method)
		}
		gotAuth = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()

	svc := updates.NewService("0.2.0")
	svc.SetDeployInfo(protocol.DeployModeDocker, false)

	if _, err := svc.TriggerHubUpdate(context.Background(), "0.3.0"); err == nil {
		t.Fatalf("expected error when docker webhook is not configured")
	}

	svc.SetWebhook(srv.URL, "wh-secret")
	if !svc.WebhookEnabled() {
		t.Fatalf("expected WebhookEnabled=true")
	}

	resp, err := svc.TriggerHubUpdate(context.Background(), "v0.3.0")
	if err != nil {
		t.Fatalf("TriggerHubUpdate webhook: %v", err)
	}
	if !resp.OK || resp.TargetVersion != "0.3.0" || resp.Triggered != 1 || resp.Status != updates.UpdateStatusRestarting {
		t.Fatalf("unexpected response: %+v", resp)
	}
	if gotAuth != "Bearer wh-secret" {
		t.Fatalf("expected Bearer wh-secret, got %q", gotAuth)
	}
	if gotBody["target_version"] != "0.3.0" || gotBody["component"] != "hub" {
		t.Fatalf("unexpected webhook payload: %+v", gotBody)
	}
}

func TestTriggerHubSelfUpdate_BinarySuccess(t *testing.T) {
	tmpDir := t.TempDir()
	binName := "tokenpulse-hub"
	ext := ".tar.gz"
	if runtime.GOOS == "windows" {
		binName = "tokenpulse-hub.exe"
		ext = ".zip"
	}
	execPath := filepath.Join(tmpDir, binName)
	if err := os.WriteFile(execPath, []byte("old-binary"), 0o755); err != nil {
		t.Fatalf("write old binary: %v", err)
	}

	newContent := []byte("new-hub-binary-v0.3.0")
	archiveName := fmt.Sprintf("tokenpulse-hub_%s_%s%s", runtime.GOOS, runtime.GOARCH, ext)
	archiveBytes := buildTestArchive(t, archiveName, binName, newContent)
	sum := sha256.Sum256(archiveBytes)
	checksums := fmt.Sprintf("%s  %s\n", hex.EncodeToString(sum[:]), archiveName)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v0.3.0/checksums.txt":
			_, _ = w.Write([]byte(checksums))
		case "/v0.3.0/" + archiveName:
			_, _ = w.Write(archiveBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	exited := make(chan struct{}, 1)
	svc := updates.NewService("0.2.0")
	svc.SetDeployInfo(protocol.DeployModeBinary, true)
	svc.SetReleaseDownloadBaseURL(srv.URL)
	svc.SetExecPathFunc(func() (string, error) { return execPath, nil })
	svc.SetExitFunc(func() { exited <- struct{}{} })
	svc.SetRestartDelay(0)

	if err := svc.TriggerHubSelfUpdate(context.Background(), "v0.3.0"); err != nil {
		t.Fatalf("TriggerHubSelfUpdate: %v", err)
	}

	select {
	case <-exited:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for exitFunc")
	}

	gotBytes, err := os.ReadFile(execPath)
	if err != nil {
		t.Fatalf("read replaced binary: %v", err)
	}
	if !bytes.Equal(gotBytes, newContent) {
		t.Fatalf("expected replaced binary %q, got %q", newContent, gotBytes)
	}
	status := svc.GetUpdates(0).Hub
	if status.UpdateStatus != updates.UpdateStatusRestarting || status.UpdateError != "" {
		t.Fatalf("expected restarting status without error, got %+v", status)
	}
}

func TestTriggerHubSelfUpdate_SHA256Mismatch(t *testing.T) {
	tmpDir := t.TempDir()
	binName := "tokenpulse-hub"
	ext := ".tar.gz"
	if runtime.GOOS == "windows" {
		binName = "tokenpulse-hub.exe"
		ext = ".zip"
	}
	execPath := filepath.Join(tmpDir, binName)
	if err := os.WriteFile(execPath, []byte("old-binary"), 0o755); err != nil {
		t.Fatalf("write old binary: %v", err)
	}

	archiveName := fmt.Sprintf("tokenpulse-hub_%s_%s%s", runtime.GOOS, runtime.GOARCH, ext)
	archiveBytes := buildTestArchive(t, archiveName, binName, []byte("tampered"))
	wrongChecksums := fmt.Sprintf("%s  %s\n", strings.Repeat("0", 64), archiveName)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v0.3.0/checksums.txt":
			_, _ = w.Write([]byte(wrongChecksums))
		case "/v0.3.0/" + archiveName:
			_, _ = w.Write(archiveBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	var exited atomic.Bool
	svc := updates.NewService("0.2.0")
	svc.SetDeployInfo(protocol.DeployModeBinary, true)
	svc.SetReleaseDownloadBaseURL(srv.URL)
	svc.SetExecPathFunc(func() (string, error) { return execPath, nil })
	svc.SetExitFunc(func() { exited.Store(true) })

	if err := svc.TriggerHubSelfUpdate(context.Background(), "0.3.0"); err != nil {
		t.Fatalf("TriggerHubSelfUpdate: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if svc.GetUpdates(0).Hub.UpdateStatus == protocol.UpdateStatusFailed {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	if exited.Load() {
		t.Fatalf("exitFunc must not be called on sha256 mismatch")
	}
	gotBytes, _ := os.ReadFile(execPath)
	if string(gotBytes) != "old-binary" {
		t.Fatalf("binary must remain untouched on mismatch, got %q", gotBytes)
	}
	status := svc.GetUpdates(0).Hub
	if status.UpdateStatus != protocol.UpdateStatusFailed || !strings.Contains(status.UpdateError, "sha256 mismatch") {
		t.Fatalf("expected failed status with sha256 mismatch, got %+v", status)
	}
}

func buildTestArchive(t *testing.T, archiveName, binName string, content []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	if strings.HasSuffix(archiveName, ".zip") {
		zw := zip.NewWriter(&buf)
		fw, err := zw.Create(binName)
		if err != nil {
			t.Fatalf("zip create: %v", err)
		}
		if _, err := fw.Write(content); err != nil {
			t.Fatalf("zip write: %v", err)
		}
		if err := zw.Close(); err != nil {
			t.Fatalf("zip close: %v", err)
		}
		return buf.Bytes()
	}

	gzw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gzw)
	hdr := &tar.Header{
		Name: binName,
		Mode: 0o755,
		Size: int64(len(content)),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatalf("tar header: %v", err)
	}
	if _, err := tw.Write(content); err != nil {
		t.Fatalf("tar write: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar close: %v", err)
	}
	if err := gzw.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buf.Bytes()
}

func TestValidationSemVerAndPlatformTokens(t *testing.T) {
	validVersions := []string{"0.3.0", "v1.2.3", "1.2.3-rc.1", "1.2.3+build.42", "1.2.3-beta.1+exp.sha"}
	for _, v := range validVersions {
		if !updates.IsValidSemVer(v) {
			t.Fatalf("expected %q to be valid SemVer", v)
		}
	}

	invalidVersions := []string{"", "dev", "1.2", "../1.2.3", "1.2.3/foo", "1.2.3?x=1", "1.2.3-a..b", "v1.2.3 "}
	for _, v := range invalidVersions {
		if v == "v1.2.3 " {
			// NormalizeVersion trims whitespace; verify invalid cases without trailing space
			continue
		}
		if updates.IsValidSemVer(v) {
			t.Fatalf("expected %q to be rejected as invalid SemVer", v)
		}
	}

	svc := updates.NewService("0.2.0")
	svc.SetDeployInfo(protocol.DeployModeBinary, true)

	if _, err := svc.TriggerHubUpdate(context.Background(), "not-a-semver"); err == nil {
		t.Fatalf("expected TriggerHubUpdate to reject non-semver target")
	}
	if _, err := svc.ResolveAgentDownload("https://hub.example.com", "1.2", "linux", "amd64"); err == nil {
		t.Fatalf("expected ResolveAgentDownload to reject non-semver target")
	}
	if _, err := svc.ResolveAgentDownload("https://hub.example.com", "0.3.0", "../linux", "amd64"); err == nil {
		t.Fatalf("expected ResolveAgentDownload to reject invalid goos")
	}
	if _, err := svc.ResolveAgentDownload("https://hub.example.com", "0.3.0", "linux", "amd64/evil"); err == nil {
		t.Fatalf("expected ResolveAgentDownload to reject invalid goarch")
	}
}

func TestCheckNow_PerPage30FailedRetryAndDevVersion(t *testing.T) {
	var hits atomic.Int32
	var gotPerPage string
	failNext := atomic.Bool{}
	failNext.Store(true)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		gotPerPage = r.URL.Query().Get("per_page")
		if failNext.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("boom"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[
			{"tag_name":"v0.4.0","name":"v0.4.0","body":"four","html_url":"https://example.com/0.4.0","published_at":"2026-04-01T00:00:00Z"}
		]`))
	}))
	defer srv.Close()

	svc := updates.NewService("dev")
	svc.SetAPIBaseURL(srv.URL)

	// Failed manual check must still start cooldown to avoid hammering GitHub.
	if err := svc.CheckNow(context.Background(), true); err == nil {
		t.Fatalf("expected error on 500 response")
	}
	if gotPerPage != "30" {
		t.Fatalf("expected per_page=30, got %q", gotPerPage)
	}
	if err := svc.CheckNow(context.Background(), true); err != nil {
		t.Fatalf("expected cooldown skip to return nil, got %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected failed manual check to start cooldown, got %d hits", hits.Load())
	}

	// Non-manual retry (or a later manual retry) must still be able to hit the server.
	failNext.Store(false)
	if err := svc.CheckNow(context.Background(), false); err != nil {
		t.Fatalf("expected non-manual retry to succeed, got %v", err)
	}
	if hits.Load() != 2 {
		t.Fatalf("expected 2 server hits after non-manual retry, got %d", hits.Load())
	}

	// dev version must report UpdateAvailable=false while still populating LatestVersion & Changelog.
	resp := svc.GetUpdates(0)
	if resp.Hub.UpdateAvailable {
		t.Fatalf("expected UpdateAvailable=false for dev version")
	}
	if resp.Hub.LatestVersion != "0.4.0" || len(resp.Changelog) != 1 {
		t.Fatalf("expected LatestVersion=0.4.0 and 1 changelog entry, got latest=%q changelog=%d", resp.Hub.LatestVersion, len(resp.Changelog))
	}

	// Case-insensitive "DEV" should also report UpdateAvailable=false.
	svcUpper := updates.NewService("DEV")
	svcUpper.SetAPIBaseURL(srv.URL)
	if err := svcUpper.CheckNow(context.Background(), false); err != nil {
		t.Fatalf("CheckNow DEV: %v", err)
	}
	if svcUpper.GetUpdates(0).Hub.UpdateAvailable {
		t.Fatalf("expected UpdateAvailable=false for DEV version")
	}
}

func TestTriggerHubUpdate_DockerWebhookAsyncAndLock(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	svc := updates.NewService("0.2.0")
	svc.SetDeployInfo(protocol.DeployModeDocker, false)
	svc.SetWebhook(srv.URL, "secret")
	svc.SetWebhookGraceWindow(25 * time.Millisecond)

	// Exceeds grace window -> returns applying and holds lock until webhook finishes.
	resp, err := svc.TriggerHubUpdate(context.Background(), "0.3.0")
	if err != nil {
		t.Fatalf("TriggerHubUpdate slow webhook: %v", err)
	}
	if resp.Status != protocol.UpdateStatusApplying {
		t.Fatalf("expected status %q after grace window, got %q", protocol.UpdateStatusApplying, resp.Status)
	}

	// Concurrent trigger while in-flight must return ErrUpdateInProgress.
	if _, err := svc.TriggerHubUpdate(context.Background(), "0.3.0"); !errors.Is(err, updates.ErrUpdateInProgress) {
		t.Fatalf("expected ErrUpdateInProgress, got %v", err)
	}

	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if svc.GetUpdates(0).Hub.UpdateStatus == updates.UpdateStatusRestarting {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := svc.GetUpdates(0).Hub.UpdateStatus; got != updates.UpdateStatusRestarting {
		t.Fatalf("expected status %q after webhook completion, got %q", updates.UpdateStatusRestarting, got)
	}
}

func TestTriggerHubUpdate_DockerWebhookFastFailureClearsLock(t *testing.T) {
	var fail atomic.Bool
	fail.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("bad gateway"))
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	svc := updates.NewService("0.2.0")
	svc.SetDeployInfo(protocol.DeployModeDocker, false)
	svc.SetWebhook(srv.URL, "")

	if _, err := svc.TriggerHubUpdate(context.Background(), "0.3.0"); err == nil {
		t.Fatalf("expected error on 502 webhook response")
	}
	status := svc.GetUpdates(0).Hub
	if status.UpdateStatus != protocol.UpdateStatusFailed || status.UpdateError == "" {
		t.Fatalf("expected failed status with error, got %+v", status)
	}

	// Lock must be cleared so a retry succeeds.
	fail.Store(false)
	resp, err := svc.TriggerHubUpdate(context.Background(), "0.3.0")
	if err != nil {
		t.Fatalf("expected retry after failure to succeed, got %v", err)
	}
	if resp.Status != updates.UpdateStatusRestarting {
		t.Fatalf("expected status %q, got %q", updates.UpdateStatusRestarting, resp.Status)
	}
}

func TestTriggerHubSelfUpdate_ExecAndRollback(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix exec rollback test")
	}
	t.Setenv("INVOCATION_ID", "")
	t.Setenv("XPC_SERVICE_NAME", "")

	const binName = "tokenpulse-hub"
	runScenario := func(t *testing.T, execPath, expectedExecPath string) {
		t.Helper()

		newContent := []byte("new-hub-binary-v0.3.0")
		archiveName := fmt.Sprintf("tokenpulse-hub_%s_%s.tar.gz", runtime.GOOS, runtime.GOARCH)
		archiveBytes := buildTestArchive(t, archiveName, binName, newContent)
		sum := sha256.Sum256(archiveBytes)
		checksums := fmt.Sprintf("# comment line\n%s  %s\n", hex.EncodeToString(sum[:]), archiveName)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v0.3.0/checksums.txt":
				_, _ = w.Write([]byte(checksums))
			case "/v0.3.0/" + archiveName:
				_, _ = w.Write(archiveBytes)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		execCalled := make(chan string, 1)
		svc := updates.NewService("0.2.0")
		svc.SetDeployInfo(protocol.DeployModeBinary, true)
		svc.SetReleaseDownloadBaseURL(srv.URL)
		svc.SetExecPathFunc(func() (string, error) { return execPath, nil })
		svc.SetRestartDelay(0)
		svc.SetExecFunc(func(argv0 string, argv []string, envv []string) error {
			execCalled <- argv0
			return errors.New("simulated exec failure")
		})

		if err := svc.TriggerHubSelfUpdate(context.Background(), "0.3.0"); err != nil {
			t.Fatalf("TriggerHubSelfUpdate: %v", err)
		}

		select {
		case got := <-execCalled:
			if got != expectedExecPath {
				t.Fatalf("expected execFunc called with %q, got %q", expectedExecPath, got)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for execFunc")
		}

		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if svc.GetUpdates(0).Hub.UpdateStatus == protocol.UpdateStatusFailed {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if status := svc.GetUpdates(0).Hub.UpdateStatus; status != protocol.UpdateStatusFailed {
			t.Fatalf("expected failed update status after exec failure, got %v", status)
		}

		for _, path := range []struct {
			name string
			path string
		}{
			{name: "execPath", path: execPath},
			{name: "expectedExecPath", path: expectedExecPath},
		} {
			gotBytes, err := os.ReadFile(path.path)
			if err != nil {
				t.Fatalf("read rolled-back binary through %s: %v", path.name, err)
			}
			if string(gotBytes) != "old-binary" {
				t.Fatalf("expected old-binary through %s, got %q", path.name, gotBytes)
			}
		}
	}

	t.Run("DirectTempDir", func(t *testing.T) {
		execPath := filepath.Join(t.TempDir(), binName)
		if err := os.WriteFile(execPath, []byte("old-binary"), 0o755); err != nil {
			t.Fatalf("write old binary: %v", err)
		}
		expectedExecPath, err := filepath.EvalSymlinks(execPath)
		if err != nil {
			t.Fatalf("resolve expected exec path: %v", err)
		}
		runScenario(t, execPath, expectedExecPath)
	})

	t.Run("SymlinkDir", func(t *testing.T) {
		tmpDir := t.TempDir()
		realDir := filepath.Join(tmpDir, "real")
		linkDir := filepath.Join(tmpDir, "link")
		if err := os.Mkdir(realDir, 0o755); err != nil {
			t.Fatalf("mkdir real directory: %v", err)
		}
		if err := os.Symlink(realDir, linkDir); err != nil {
			t.Fatalf("symlink directory: %v", err)
		}

		execPath := filepath.Join(linkDir, binName)
		if err := os.WriteFile(execPath, []byte("old-binary"), 0o755); err != nil {
			t.Fatalf("write old binary: %v", err)
		}
		expectedExecPath, err := filepath.EvalSymlinks(execPath)
		if err != nil {
			t.Fatalf("resolve expected exec path: %v", err)
		}
		if expectedExecPath == execPath {
			t.Fatalf("expected symlinked executable path to resolve: %q", execPath)
		}
		runScenario(t, execPath, expectedExecPath)
	})
}

func TestSecurity_RedirectWhitelistAndURLAndChecksumValidation(t *testing.T) {
	// Untrusted redirect must be blocked.
	untrustedTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[]`))
	}))
	defer untrustedTarget.Close()

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, untrustedTarget.URL+"/evil", http.StatusFound)
	}))
	defer apiSrv.Close()

	svc := updates.NewService("0.2.0")
	svc.SetAPIBaseURL(apiSrv.URL)
	if err := svc.CheckNow(context.Background(), false); err == nil || !strings.Contains(err.Error(), "untrusted") {
		t.Fatalf("expected untrusted redirect error, got %v", err)
	}

	// isHTTPURL requires valid scheme and non-empty host.
	for _, bad := range []string{"", "http://", "https:///path", "ftp://example.com/hook"} {
		svc.SetWebhook(bad, "")
		if svc.WebhookEnabled() {
			t.Fatalf("expected WebhookEnabled=false for %q", bad)
		}
	}
	svc.SetWebhook("https://watchtower.local:8080/v1/update", "")
	if !svc.WebhookEnabled() {
		t.Fatalf("expected WebhookEnabled=true for valid https URL")
	}

	// parseChecksumForFile must skip # comments and reject non-hex 64-char strings.
	dlDir := t.TempDir()
	archiveName := "tokenpulse-agent_linux_amd64.tar.gz"
	if err := os.WriteFile(filepath.Join(dlDir, archiveName), []byte("archive"), 0o644); err != nil {
		t.Fatal(err)
	}
	badHex := strings.Repeat("z", 64)
	if err := os.WriteFile(filepath.Join(dlDir, "checksums.txt"), []byte("# header\n"+badHex+"  "+archiveName+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	svc.SetDownloadsDirs([]string{dlDir})
	cmd, err := svc.ResolveAgentDownload("https://hub.example.com", "0.2.0", "linux", "amd64")
	if err != nil {
		t.Fatalf("ResolveAgentDownload: %v", err)
	}
	if cmd.SHA256 != "" {
		t.Fatalf("expected non-hex checksum to be rejected, got %q", cmd.SHA256)
	}
	if cmd.DownloadURL != "https://hub.example.com/downloads/v0.2.0/"+archiveName {
		t.Fatalf("expected versioned DownloadURL without ?sha= when checksum rejected, got %s", cmd.DownloadURL)
	}
}

func TestWebhookClientAllowsNonGitHubRedirectsAndStripsCrossOriginAuth(t *testing.T) {
	var targetAuth string
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}))
	defer targetSrv.Close()

	var sameHostAuth string
	redirectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/same-origin":
			http.Redirect(w, r, "/final", http.StatusTemporaryRedirect)
		case "/final":
			sameHostAuth = r.Header.Get("Authorization")
			w.WriteHeader(http.StatusOK)
		case "/cross-origin":
			http.Redirect(w, r, targetSrv.URL+"/hook", http.StatusTemporaryRedirect)
		}
	}))
	defer redirectSrv.Close()

	// Use updates.NewService directly (without overriding webhookClient) so default checkWebhookRedirect runs.
	svc := updates.NewService("0.3.3")
	svc.SetDeployInfo(protocol.DeployModeDocker, false)

	svc.SetWebhook(redirectSrv.URL+"/same-origin", "secret-token")
	if _, err := svc.TriggerHubUpdate(context.Background(), "0.3.4"); err != nil {
		t.Fatalf("same-origin webhook redirect should succeed, got: %v", err)
	}
	if sameHostAuth != "Bearer secret-token" {
		t.Fatalf("expected same-origin redirect to preserve Authorization, got %q", sameHostAuth)
	}

	svc.SetWebhook(redirectSrv.URL+"/cross-origin", "secret-token")
	if _, err := svc.TriggerHubUpdate(context.Background(), "0.3.4"); err != nil {
		t.Fatalf("cross-origin webhook redirect should succeed, got: %v", err)
	}
	if targetAuth != "" {
		t.Fatalf("expected cross-origin redirect to strip Authorization, got %q", targetAuth)
	}
}

func TestTriggerHubUpdate_RejectsDowngradeSameVersionAndPrerelease(t *testing.T) {
	svc := updates.NewService("0.3.0")
	svc.SetDeployInfo(protocol.DeployModeBinary, true)

	for _, bad := range []string{"0.2.0", "0.3.0", "v0.3.0", "0.4.0-rc.1", "0.4.0-alpha.2"} {
		if _, err := svc.TriggerHubUpdate(context.Background(), bad); !errors.Is(err, updates.ErrInvalidTargetVer) {
			t.Errorf("TriggerHubUpdate(%q) = %v, want ErrInvalidTargetVer", bad, err)
		}
		if err := svc.TriggerHubSelfUpdate(context.Background(), bad); !errors.Is(err, updates.ErrInvalidTargetVer) {
			t.Errorf("TriggerHubSelfUpdate(%q) = %v, want ErrInvalidTargetVer", bad, err)
		}
	}

	// Dev builds must still reject prerelease targets.
	devSvc := updates.NewService("dev")
	devSvc.SetDeployInfo(protocol.DeployModeBinary, true)
	if _, err := devSvc.TriggerHubUpdate(context.Background(), "0.4.0-beta.1"); !errors.Is(err, updates.ErrInvalidTargetVer) {
		t.Fatalf("dev TriggerHubUpdate(prerelease) = %v, want ErrInvalidTargetVer", err)
	}
}

func TestExtractBinaryToTempFile_ZipRejectsSymlinkAndAcceptsRegular(t *testing.T) {
	dir := t.TempDir()

	// Build a zip containing only a symlink entry named tokenpulse-hub.exe.
	symlinkZipPath := filepath.Join(dir, "symlink.zip")
	var symBuf bytes.Buffer
	zw := zip.NewWriter(&symBuf)
	fh := &zip.FileHeader{Name: "tokenpulse-hub.exe", Method: zip.Deflate}
	fh.SetMode(os.ModeSymlink | 0o777)
	fw, err := zw.CreateHeader(fh)
	if err != nil {
		t.Fatalf("CreateHeader: %v", err)
	}
	_, _ = fw.Write([]byte("/etc/passwd"))
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	if err := os.WriteFile(symlinkZipPath, symBuf.Bytes(), 0o600); err != nil {
		t.Fatalf("write symlink zip: %v", err)
	}

	if _, err := updates.ExtractBinaryToTempFile("tokenpulse-hub_windows_amd64.zip", symlinkZipPath, dir, "tokenpulse-hub.exe"); err == nil {
		t.Fatal("expected symlink entry in zip archive to be rejected")
	}

	// Regular zip entry created via zip.Writer.Create must still extract cleanly.
	regZipPath := filepath.Join(dir, "regular.zip")
	regBytes := buildTestArchive(t, "tokenpulse-hub_windows_amd64.zip", "tokenpulse-hub.exe", []byte("valid-binary"))
	if err := os.WriteFile(regZipPath, regBytes, 0o600); err != nil {
		t.Fatalf("write regular zip: %v", err)
	}
	outPath, err := updates.ExtractBinaryToTempFile("tokenpulse-hub_windows_amd64.zip", regZipPath, dir, "tokenpulse-hub.exe")
	if err != nil {
		t.Fatalf("expected regular zip entry to extract: %v", err)
	}
	defer os.Remove(outPath)
	got, _ := os.ReadFile(outPath)
	if string(got) != "valid-binary" {
		t.Fatalf("extracted content = %q, want valid-binary", got)
	}
}

func TestCheckRedirectStripsAuthAcrossHostsAndSanitizesUpdateError(t *testing.T) {
	var targetAuth string
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"tag_name":"v0.4.0","name":"v0.4.0","published_at":"2026-04-01T00:00:00Z"}]`))
	}))
	defer targetSrv.Close()

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, targetSrv.URL+"/releases", http.StatusFound)
	}))
	defer apiSrv.Close()

	t.Setenv("TOKENPULSE_GITHUB_TOKEN", "ghp_super_secret")
	svc := updates.NewService("0.2.0")
	svc.SetAPIBaseURL(apiSrv.URL)
	// Allow targetSrv host in redirect allowlist via releaseDownloadBaseURL.
	svc.SetReleaseDownloadBaseURL(targetSrv.URL)

	if err := svc.CheckNow(context.Background(), false); err != nil {
		t.Fatalf("CheckNow cross-host redirect failed: %v", err)
	}
	if targetAuth != "" {
		t.Fatalf("expected Authorization header stripped on cross-host redirect, got %q", targetAuth)
	}

	// Verify updateError redacts URLs, secrets, and filesystem paths.
	closedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	closedURL := closedSrv.URL + "/internal-updater?key=top-secret-token"
	closedSrv.Close()

	svc.SetDeployInfo(protocol.DeployModeDocker, false)
	svc.SetWebhook(closedURL, "wh-bearer-secret")
	if _, err := svc.TriggerHubUpdate(context.Background(), "0.3.0"); err == nil {
		t.Fatal("expected closed webhook to fail")
	}
	updErr := svc.GetUpdates(0).Hub.UpdateError
	if updErr == "" {
		t.Fatal("expected non-empty sanitized UpdateError")
	}
	for _, leaked := range []string{"internal-updater", "top-secret-token", "wh-bearer-secret", "http://"} {
		if strings.Contains(updErr, leaked) {
			t.Fatalf("UpdateError leaked %q: %q", leaked, updErr)
		}
	}
}

func TestTriggerHubUpdateSyncErrorAndCheckErrorSanitized(t *testing.T) {
	// 1. Synchronous error returned by TriggerHubUpdate within grace window must be sanitized.
	whSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`upstream failed at http://10.0.0.9:9000/internal?token=wh-secret-99 /etc/tokenpulse/secret.env`))
	}))
	defer whSrv.Close()

	svc := updates.NewService("0.2.0")
	svc.SetDeployInfo(protocol.DeployModeDocker, false)
	svc.SetWebhook(whSrv.URL+"/hook?key=wh-secret-99", "wh-bearer-99")
	svc.SetWebhookGraceWindow(2 * time.Second)

	_, err := svc.TriggerHubUpdate(context.Background(), "0.3.0")
	if err == nil {
		t.Fatal("expected synchronous TriggerHubUpdate error")
	}
	for _, leaked := range []string{"10.0.0.9", "wh-secret-99", "wh-bearer-99", "/etc/tokenpulse", "http://"} {
		if strings.Contains(err.Error(), leaked) {
			t.Fatalf("synchronous TriggerHubUpdate error leaked %q: %q", leaked, err.Error())
		}
	}

	// 2. CheckNow failure (recordCheckError) must sanitize CheckError.
	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`proxy error talking to https://internal.corp/api Bearer gh_secret_tok /var/run/secrets/tok`))
	}))
	defer ghSrv.Close()

	svc.SetAPIBaseURL(ghSrv.URL)
	svc.SetCheckEnabled(true)
	_ = svc.CheckNow(context.Background(), true)
	checkErr := svc.GetUpdates(0).CheckError
	if checkErr == "" {
		t.Fatal("expected non-empty CheckError")
	}
	for _, leaked := range []string{"internal.corp", "gh_secret_tok", "/var/run/secrets", "https://"} {
		if strings.Contains(checkErr, leaked) {
			t.Fatalf("CheckError leaked %q: %q", leaked, checkErr)
		}
	}
}

func TestParseChecksumForFileStrict(t *testing.T) {
	digest := sha256.Sum256([]byte("binary"))
	want := hex.EncodeToString(digest[:])
	valid := []byte(fmt.Sprintf("%s  *tokenpulse-hub\n", want))

	got, ok := updates.ParseChecksumForFile(valid, "tokenpulse-hub")
	if !ok || got != want {
		t.Fatalf("ParseChecksumForFile() = %q, %v, want %q, true", got, ok, want)
	}
	commented := []byte("# tokenpulse-hub\n#tokenpulse-hub\n\n" + string(valid))
	if got, ok := updates.ParseChecksumForFile(commented, "tokenpulse-hub"); !ok || got != want {
		t.Fatalf("ParseChecksumForFile() with comments = %q, %v, want %q, true", got, ok, want)
	}

	cases := []struct {
		name     string
		data     []byte
		filename string
	}{
		{
			name:     "duplicate entry",
			data:     []byte(fmt.Sprintf("%s  tokenpulse-hub\n%s  *tokenpulse-hub\n", want, want)),
			filename: "tokenpulse-hub",
		},
		{
			name:     "extra fields",
			data:     []byte(fmt.Sprintf("%s  tokenpulse-hub unexpected\n", want)),
			filename: "tokenpulse-hub",
		},
		{
			name:     "invalid digest",
			data:     []byte(strings.Repeat("z", sha256.Size*2) + "  tokenpulse-hub\n"),
			filename: "tokenpulse-hub",
		},
		{
			name:     "path filename",
			data:     []byte(fmt.Sprintf("%s  bin/tokenpulse-hub\n", want)),
			filename: "bin/tokenpulse-hub",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got, ok := updates.ParseChecksumForFile(tc.data, tc.filename); ok || got != "" {
				t.Fatalf("ParseChecksumForFile() = %q, %v, want empty, false", got, ok)
			}
		})
	}
}

func TestExtractBinaryToTempFileRejectsUnsafeAndEmptyEntries(t *testing.T) {
	writeZip := func(t *testing.T, entryName string, content []byte) string {
		t.Helper()
		var archive bytes.Buffer
		zw := zip.NewWriter(&archive)
		entry, err := zw.Create(entryName)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write(content); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		archivePath := filepath.Join(t.TempDir(), "archive.zip")
		if err := os.WriteFile(archivePath, archive.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
		return archivePath
	}

	unsafePath := writeZip(t, "../tokenpulse", []byte("binary"))
	unsafeDest := filepath.Dir(unsafePath)
	if _, err := updates.ExtractBinaryToTempFile("archive.zip", unsafePath, unsafeDest, "tokenpulse"); err == nil || (!strings.Contains(err.Error(), "unsafe zip entry") && !errors.Is(err, zip.ErrInsecurePath) && !strings.Contains(err.Error(), "insecure file path")) {
		t.Fatalf("unsafe archive entry error = %v", err)
	}

	emptyPath := writeZip(t, "tokenpulse", nil)
	emptyDest := filepath.Dir(emptyPath)
	if _, err := updates.ExtractBinaryToTempFile("archive.zip", emptyPath, emptyDest, "tokenpulse"); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("empty binary error = %v", err)
	}
	matches, err := filepath.Glob(filepath.Join(emptyDest, ".tokenpulse-hub-update-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 0 {
		t.Fatalf("empty binary left temporary files: %v", matches)
	}
}

func TestExtractBinaryToTempFileRejectsWindowsDrivePaths(t *testing.T) {
	for _, archiveName := range []string{"archive.zip", "archive.tar.gz"} {
		t.Run(archiveName, func(t *testing.T) {
			dir := t.TempDir()
			archivePath := filepath.Join(dir, archiveName)
			archive := buildTestArchive(t, archiveName, "C:/tokenpulse-hub", []byte("binary"))
			if err := os.WriteFile(archivePath, archive, 0o600); err != nil {
				t.Fatal(err)
			}

			if _, err := updates.ExtractBinaryToTempFile(archiveName, archivePath, dir, "tokenpulse-hub"); err == nil || !strings.Contains(err.Error(), "unsafe ") {
				t.Fatalf("Windows drive path error = %v", err)
			}
		})
	}
}

func TestExtractBinaryToTempFileInvalidTarGzipReturnsError(t *testing.T) {
	dir := t.TempDir()
	archivePath := filepath.Join(dir, "archive.tar.gz")
	var archive bytes.Buffer
	gzw := gzip.NewWriter(&archive)
	if _, err := gzw.Write([]byte("invalid tar data")); err != nil {
		t.Fatal(err)
	}
	if err := gzw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(archivePath, archive.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	var err error
	func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				t.Fatalf("invalid tar.gz extraction panicked: %v", recovered)
			}
		}()
		_, err = updates.ExtractBinaryToTempFile("archive.tar.gz", archivePath, dir, "tokenpulse-hub")
	}()
	if err == nil {
		t.Fatal("expected invalid tar.gz extraction to return an error")
	}
}

func TestIsTrustedReleaseURLBoundaries(t *testing.T) {
	githubBase := "https://github.com/TJRedwolf/tokenpulse/releases/download"
	exampleBase := "https://example.com/releases"
	cases := []struct {
		name  string
		raw   string
		base  string
		trust bool
	}{
		{name: "github child", raw: githubBase + "/v1.0.0/tokenpulse-hub", base: githubBase, trust: true},
		{name: "github base", raw: githubBase, base: githubBase, trust: false},
		{name: "github sibling", raw: githubBase + "-mirror/file", base: githubBase, trust: false},
		{name: "github traversal", raw: githubBase + "/v1/../escape", base: githubBase, trust: false},
		{name: "github encoded slash", raw: githubBase + "/v1%2Ffile", base: githubBase, trust: false},
		{name: "github encoded backslash", raw: githubBase + "/v1%5Cfile", base: githubBase, trust: false},
		{name: "github query", raw: githubBase + "/v1/file?download=1", base: githubBase, trust: false},
		{name: "github userinfo", raw: "https://user@github.com/TJRedwolf/tokenpulse/releases/download/v1/file", base: githubBase, trust: false},
		{name: "example child", raw: exampleBase + "/v1/file", base: exampleBase, trust: true},
		{name: "example root child", raw: "https://example.com/file", base: "https://example.com", trust: true},
		{name: "example base", raw: exampleBase, base: exampleBase, trust: false},
		{name: "example sibling", raw: exampleBase + "-mirror/file", base: exampleBase, trust: false},
		{name: "example query", raw: exampleBase + "/v1/file?download=1", base: exampleBase, trust: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := updates.IsTrustedReleaseURL(tc.raw, tc.base); got != tc.trust {
				t.Fatalf("IsTrustedReleaseURL(%q, %q) = %v, want %v", tc.raw, tc.base, got, tc.trust)
			}
		})
	}
}
