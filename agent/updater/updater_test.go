package updater

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

type fakeFileInfo struct {
	os.FileInfo
}

func TestDetectDeployMode(t *testing.T) {
	noEnv := func(string) string { return "" }
	noStat := func(string) (os.FileInfo, error) { return nil, os.ErrNotExist }
	noRead := func(string) ([]byte, error) { return nil, os.ErrNotExist }

	tests := []struct {
		name     string
		getenv   func(string) string
		stat     func(string) (os.FileInfo, error)
		readFile func(string) ([]byte, error)
		want     string
	}{
		{
			name:     "env docker",
			getenv:   func(k string) string { return " DOCKER " },
			stat:     noStat,
			readFile: noRead,
			want:     protocol.DeployModeDocker,
		},
		{
			name:   "env binary overrides dockerenv",
			getenv: func(k string) string { return "binary" },
			stat: func(p string) (os.FileInfo, error) {
				if p == "/.dockerenv" {
					return fakeFileInfo{}, nil
				}
				return nil, os.ErrNotExist
			},
			readFile: noRead,
			want:     protocol.DeployModeBinary,
		},
		{
			name:   "dockerenv file",
			getenv: noEnv,
			stat: func(p string) (os.FileInfo, error) {
				if p == "/.dockerenv" {
					return fakeFileInfo{}, nil
				}
				return nil, os.ErrNotExist
			},
			readFile: noRead,
			want:     protocol.DeployModeDocker,
		},
		{
			name:   "podman containerenv file",
			getenv: noEnv,
			stat: func(p string) (os.FileInfo, error) {
				if p == "/run/.containerenv" {
					return fakeFileInfo{}, nil
				}
				return nil, os.ErrNotExist
			},
			readFile: noRead,
			want:     protocol.DeployModeDocker,
		},
		{
			name:   "cgroup containerd",
			getenv: noEnv,
			stat:   noStat,
			readFile: func(p string) ([]byte, error) {
				if p == "/proc/1/cgroup" {
					return []byte("0::/system.slice/containerd.service\n"), nil
				}
				return nil, os.ErrNotExist
			},
			want: protocol.DeployModeDocker,
		},
		{
			name:   "cgroup kubepods",
			getenv: noEnv,
			stat:   noStat,
			readFile: func(p string) ([]byte, error) {
				return []byte("12:pids:/kubepods/burstable/pod123\n"), nil
			},
			want: protocol.DeployModeDocker,
		},
		{
			name:     "default binary",
			getenv:   noEnv,
			stat:     noStat,
			readFile: noRead,
			want:     protocol.DeployModeBinary,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := detectDeployModeWith(tc.getenv, tc.stat, tc.readFile)
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestCanSelfUpdateForPath(t *testing.T) {
	dir := t.TempDir()
	exePath := filepath.Join(dir, "tokenpulse-agent")

	if canSelfUpdateForPath(protocol.DeployModeDocker, exePath) {
		t.Fatal("expected docker mode to disallow self-update")
	}
	if !canSelfUpdateForPath(protocol.DeployModeBinary, exePath) {
		t.Fatal("expected writable binary dir to allow self-update")
	}
	if canSelfUpdateForPath(protocol.DeployModeBinary, filepath.Join(dir, "missing", "tokenpulse-agent")) {
		t.Fatal("expected non-existent dir to disallow self-update")
	}
}

func TestValidateDownloadURL(t *testing.T) {
	for _, tc := range []struct {
		hub string
		ok  bool
	}{
		{"http://example.invalid", false}, {"https://example.invalid", true}, {"http://127.0.0.1:8090", true}, {"http://[::1]:8090", true},
	} {
		if TrustedUpdateHub(tc.hub) != tc.ok {
			t.Errorf("unexpected update capability for %s", tc.hub)
		}
		if err := ValidateDownloadURL(tc.hub+"/downloads/package", tc.hub); (err == nil) != tc.ok {
			t.Errorf("download origin %s: %v", tc.hub, err)
		}
	}
	hub := "https://hub.example.com:8443"

	allowed := []string{
		"https://hub.example.com:8443/downloads/tokenpulse-agent_linux_amd64.tar.gz",
		"https://github.com/TJRedwolf/tokenpulse/releases/download/v1.2.3/tokenpulse-agent_linux_amd64.tar.gz",
	}
	for _, u := range allowed {
		if err := ValidateDownloadURL(u, hub); err != nil {
			t.Errorf("expected %q to be allowed, got error: %v", u, err)
		}
	}

	rejected := []string{
		"",
		"http://github.com/TJRedwolf/tokenpulse/releases/download/v1.2.3/a.tar.gz",
		"https://github.com/other/repo/releases/download/v1.2.3/a.tar.gz",
		"https://evil.com/downloads/a.tar.gz",
		"https://hub.example.com:8443/api/tokenpulse/updates",
		"https://hub.example.com:8443/downloads/",
		"https://hub.example.com:8443/downloads/../secret.tar.gz",
		"file:///tmp/a.tar.gz",
	}
	for _, u := range rejected {
		if err := ValidateDownloadURL(u, hub); err == nil {
			t.Errorf("expected %q to be rejected", u)
		}
	}
}

func TestValidateRedirectURL(t *testing.T) {
	hub := "https://hub.example.com"

	allowed := []string{
		"https://hub.example.com/downloads/file.tar.gz",
		"https://github.com/TJRedwolf/tokenpulse/releases/download/v1.0.0/file.tar.gz",
		"https://objects.githubusercontent.com/github-production-release-asset-2e65be/file.tar.gz",
		"https://release-assets.githubusercontent.com/some/asset",
		"https://github-releases.githubusercontent.com/some/asset",
	}
	for _, raw := range allowed {
		u, _ := url.Parse(raw)
		if err := validateRedirectURL(u, hub); err != nil {
			t.Errorf("expected redirect %q to be allowed, got: %v", raw, err)
		}
	}

	rejected := []string{
		"http://objects.githubusercontent.com/file.tar.gz",
		"https://evil.example.com/file.tar.gz",
	}
	for _, raw := range rejected {
		u, _ := url.Parse(raw)
		if err := validateRedirectURL(u, hub); err == nil {
			t.Errorf("expected redirect %q to be rejected", raw)
		}
	}
}

func buildTarGz(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gzw)
	for name, content := range files {
		hdr := &tar.Header{
			Name: name,
			Mode: 0o755,
			Size: int64(len(content)),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("tar header: %v", err)
		}
		if _, err := tw.Write(content); err != nil {
			t.Fatalf("tar write: %v", err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar close: %v", err)
	}
	if err := gzw.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buf.Bytes()
}

func buildZip(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create: %v", err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatalf("zip write: %v", err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestPrepareTarGzAndChecksumURL(t *testing.T) {
	payload := []byte("#!/bin/sh\necho updated\n")
	archiveBytes := buildTarGz(t, map[string][]byte{
		"tokenpulse-agent_1.0.0/tokenpulse-agent": payload,
	})
	archiveSum := sha256Hex(archiveBytes)
	archiveName := "tokenpulse-agent_linux_amd64.tar.gz"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/downloads/" + archiveName:
			_, _ = w.Write(archiveBytes)
		case "/downloads/checksums.txt":
			_, _ = fmt.Fprintf(w, "0000000000000000000000000000000000000000000000000000000000000000  other.tar.gz\n%s  %s\n", archiveSum, archiveName)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	exePath := filepath.Join(dir, "tokenpulse-agent")

	u := New(srv.URL)
	u.exePath = exePath
	u.binaryName = "tokenpulse-agent"

	staged, err := u.Prepare(context.Background(), protocol.AgentUpdateCommand{
		TargetVersion: "v1.0.0",
		DownloadURL:   srv.URL + "/downloads/" + archiveName,
		ChecksumURL:   srv.URL + "/downloads/checksums.txt",
	})
	if err != nil {
		t.Fatalf("Prepare failed: %v", err)
	}
	defer staged.Cleanup()

	got, err := os.ReadFile(staged.TmpPath)
	if err != nil {
		t.Fatalf("read staged binary: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("extracted payload mismatch: got %q, want %q", got, payload)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(staged.TmpPath)
		if err != nil {
			t.Fatalf("stat staged: %v", err)
		}
		if info.Mode().Perm()&0o111 == 0 {
			t.Fatalf("expected executable permissions, got %v", info.Mode().Perm())
		}
	}
}

func TestPrepareZipAndDirectSHA256(t *testing.T) {
	payload := []byte("MZ-fake-windows-binary")
	archiveBytes := buildZip(t, map[string][]byte{
		"tokenpulse-agent.exe": payload,
	})
	archiveSum := sha256Hex(archiveBytes)
	archiveName := "tokenpulse-agent_windows_amd64.zip"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/downloads/"+archiveName {
			_, _ = w.Write(archiveBytes)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	dir := t.TempDir()
	u := New(srv.URL)
	u.exePath = filepath.Join(dir, "tokenpulse-agent.exe")
	u.binaryName = "tokenpulse-agent.exe"

	staged, err := u.Prepare(context.Background(), protocol.AgentUpdateCommand{
		TargetVersion: "v1.0.0",
		DownloadURL:   srv.URL + "/downloads/" + archiveName,
		SHA256:        strings.ToUpper(archiveSum),
	})
	if err != nil {
		t.Fatalf("Prepare zip failed: %v", err)
	}
	defer staged.Cleanup()

	got, err := os.ReadFile(staged.TmpPath)
	if err != nil {
		t.Fatalf("read staged: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("zip payload mismatch")
	}
}

func TestPrepareSHA256MismatchAborts(t *testing.T) {
	archiveBytes := buildTarGz(t, map[string][]byte{
		"tokenpulse-agent": []byte("tampered"),
	})
	archiveName := "tokenpulse-agent_linux_amd64.tar.gz"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(archiveBytes)
	}))
	defer srv.Close()

	dir := t.TempDir()
	u := New(srv.URL)
	u.exePath = filepath.Join(dir, "tokenpulse-agent")
	u.binaryName = "tokenpulse-agent"

	_, err := u.Prepare(context.Background(), protocol.AgentUpdateCommand{
		TargetVersion: "v1.0.0",
		DownloadURL:   srv.URL + "/downloads/" + archiveName,
		SHA256:        strings.Repeat("a", 64),
	})
	if err == nil || !strings.Contains(err.Error(), "sha256 mismatch") {
		t.Fatalf("expected sha256 mismatch error, got: %v", err)
	}
}

func TestPrepareRejectsDisallowedRedirect(t *testing.T) {
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("evil"))
	}))
	defer evil.Close()

	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, evil.URL+"/payload.tar.gz", http.StatusFound)
	}))
	defer hub.Close()

	u := New(hub.URL)
	u.exePath = filepath.Join(t.TempDir(), "tokenpulse-agent")
	u.binaryName = "tokenpulse-agent"

	_, err := u.Prepare(context.Background(), protocol.AgentUpdateCommand{
		TargetVersion: "v1.0.0",
		DownloadURL:   hub.URL + "/downloads/tokenpulse-agent_linux_amd64.tar.gz",
		SHA256:        strings.Repeat("a", 64),
	})
	if err == nil || !strings.Contains(err.Error(), "rejected") {
		t.Fatalf("expected redirect rejection error, got: %v", err)
	}
}

func TestAtomicReplaceServiceManager(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix service-manager exit path test")
	}
	t.Setenv("INVOCATION_ID", "unit-test-invocation")

	dir := t.TempDir()
	exePath := filepath.Join(dir, "tokenpulse-agent")
	if err := os.WriteFile(exePath, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	tmpPath := filepath.Join(dir, ".tokenpulse-agent-new-123")
	if err := os.WriteFile(tmpPath, []byte("new-binary"), 0o755); err != nil {
		t.Fatal(err)
	}

	staged := &StagedUpdate{
		TmpPath: tmpPath,
		ExePath: exePath,
	}
	res, err := staged.ApplyAndRestart()
	if err != nil {
		t.Fatalf("ApplyAndRestart failed: %v", err)
	}
	if !res.RestartViaExit {
		t.Fatal("expected RestartViaExit=true when INVOCATION_ID is set")
	}

	got, err := os.ReadFile(exePath)
	if err != nil {
		t.Fatalf("read replaced exe: %v", err)
	}
	if string(got) != "new-binary" {
		t.Fatalf("got %q, want %q", got, "new-binary")
	}
	if _, err := os.Stat(tmpPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected tmpPath to be renamed away, stat err=%v", err)
	}
}

func TestExtractFromZipSkipsNonRegularFiles(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	symHdr := &zip.FileHeader{Name: "tokenpulse-agent"}
	symHdr.SetMode(os.ModeSymlink | 0o777)
	w, err := zw.CreateHeader(symHdr)
	if err != nil {
		t.Fatalf("CreateHeader symlink: %v", err)
	}
	if _, err := w.Write([]byte("/etc/passwd")); err != nil {
		t.Fatalf("write symlink target: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}

	dir := t.TempDir()
	zipPath := filepath.Join(dir, "symlink.zip")
	if err := os.WriteFile(zipPath, buf.Bytes(), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	if _, err := extractFromZip(zipPath, "tokenpulse-agent", dir); err == nil {
		t.Fatal("expected extractFromZip to skip symlink entry and return not found")
	}
}

func TestApplyAndRestartUnixRestoresBackupOnExecFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix exec rollback test")
	}
	t.Setenv("INVOCATION_ID", "")
	t.Setenv("XPC_SERVICE_NAME", "")

	origExec := execFunc
	execFunc = func(argv0 string, argv []string, envv []string) error {
		return errors.New("simulated exec failure")
	}
	t.Cleanup(func() { execFunc = origExec })

	dir := t.TempDir()
	exePath := filepath.Join(dir, "tokenpulse-agent")
	if err := os.WriteFile(exePath, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	tmpPath := filepath.Join(dir, ".tokenpulse-agent-new-456")
	if err := os.WriteFile(tmpPath, []byte("bad-new-binary"), 0o755); err != nil {
		t.Fatal(err)
	}

	staged := &StagedUpdate{
		TmpPath: tmpPath,
		ExePath: exePath,
	}
	if _, err := staged.ApplyAndRestart(); err == nil {
		t.Fatal("expected error when exec fails")
	}

	got, err := os.ReadFile(exePath)
	if err != nil {
		t.Fatalf("read restored exe: %v", err)
	}
	if string(got) != "old-binary" {
		t.Fatalf("expected original binary to be restored, got %q", got)
	}
}

func TestDockerCanSelfUpdateAndTriggerWebhookUpdate(t *testing.T) {
	t.Setenv("TOKENPULSE_UPDATER_WEBHOOK_URL", "")
	t.Setenv("TOKENPULSE_UPDATER_WEBHOOK_TOKEN", "")
	if CanSelfUpdate(protocol.DeployModeDocker) {
		t.Fatal("expected CanSelfUpdate(docker)=false when webhook URL is unset")
	}
	if err := TriggerWebhookUpdate(context.Background(), "0.2.0", "0.3.0"); err == nil {
		t.Fatal("expected error when webhook URL is unset")
	}

	var gotAuth string
	var gotBody map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", r.Method)
		}
		gotAuth = r.Header.Get("Authorization")
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &gotBody)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	t.Setenv("TOKENPULSE_UPDATER_WEBHOOK_URL", srv.URL+"/v1/update")
	t.Setenv("TOKENPULSE_UPDATER_WEBHOOK_TOKEN", "secret-hook-token")

	if !CanSelfUpdate(protocol.DeployModeDocker) {
		t.Fatal("expected CanSelfUpdate(docker)=true when webhook URL is set")
	}
	if err := TriggerWebhookUpdate(context.Background(), "0.2.0", "0.3.0"); err != nil {
		t.Fatalf("TriggerWebhookUpdate failed: %v", err)
	}
	if gotAuth != "Bearer secret-hook-token" {
		t.Fatalf("got auth %q, want %q", gotAuth, "Bearer secret-hook-token")
	}
	if gotBody["component"] != "agent" || gotBody["current_version"] != "0.2.0" || gotBody["target_version"] != "0.3.0" {
		t.Fatalf("unexpected webhook payload: %+v", gotBody)
	}

	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("upstream down"))
	}))
	defer failSrv.Close()
	t.Setenv("TOKENPULSE_UPDATER_WEBHOOK_URL", failSrv.URL)
	if err := TriggerWebhookUpdate(context.Background(), "0.2.0", "0.3.0"); err == nil || !strings.Contains(err.Error(), "HTTP 502") {
		t.Fatalf("expected HTTP 502 error, got %v", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestTriggerWebhookUpdateTimeoutAndCancel(t *testing.T) {
	if webhookTimeout != 3*time.Minute {
		t.Fatalf("webhookTimeout = %v, want 3m", webhookTimeout)
	}

	t.Setenv("TOKENPULSE_UPDATER_WEBHOOK_URL", "http://watchtower.local/v1/update")
	t.Setenv("TOKENPULSE_UPDATER_WEBHOOK_TOKEN", "tok")

	var gotRemaining time.Duration
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			deadline, ok := r.Context().Deadline()
			if !ok {
				t.Fatal("expected request context to have a deadline")
			}
			gotRemaining = time.Until(deadline)
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader("")),
				Header:     make(http.Header),
			}, nil
		}),
	}
	if err := triggerWebhookUpdateWithClient(context.Background(), client, "0.2.0", "0.3.0"); err != nil {
		t.Fatalf("triggerWebhookUpdateWithClient failed: %v", err)
	}
	if gotRemaining < 2*time.Minute+50*time.Second || gotRemaining > 3*time.Minute+5*time.Second {
		t.Fatalf("expected request deadline ~3m from now, got %v", gotRemaining)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer srv.Close()
	t.Setenv("TOKENPULSE_UPDATER_WEBHOOK_URL", srv.URL)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := TriggerWebhookUpdate(ctx, "0.2.0", "0.3.0"); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestIsLoopbackHost(t *testing.T) {
	tests := []struct {
		host string
		want bool
	}{
		{host: "localhost", want: true},
		{host: "LOCALHOST", want: true},
		{host: "127.0.0.1", want: true},
		{host: "127.0.1.1", want: true},
		{host: "::1", want: true},
		{host: "192.168.1.10", want: false},
		{host: "hub.example.com", want: false},
		{host: "watchtower.local", want: false},
		{host: "", want: false},
	}

	for _, tc := range tests {
		if got := isLoopbackHost(tc.host); got != tc.want {
			t.Errorf("isLoopbackHost(%q) = %v, want %v", tc.host, got, tc.want)
		}
	}
}

func TestPrepareVersionedHubZipAndNoCacheHeaders(t *testing.T) {
	payload := []byte("MZ-versioned-windows-binary")
	archiveBytes := buildZip(t, map[string][]byte{
		"tokenpulse-agent.exe": payload,
	})
	archiveSum := sha256Hex(archiveBytes)
	archiveName := "tokenpulse-agent_windows_amd64.zip"

	var sawChecksumHeaders bool
	var sawArchiveHeaders bool
	var sawSHAQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/downloads/v0.2.9/checksums.txt":
			sawChecksumHeaders = r.Header.Get("Cache-Control") == "no-cache" && r.Header.Get("Pragma") == "no-cache"
			_, _ = fmt.Fprintf(w, "%s  *%s\n", archiveSum, archiveName)
		case "/downloads/v0.2.9/" + archiveName:
			sawArchiveHeaders = r.Header.Get("Cache-Control") == "no-cache" && r.Header.Get("Pragma") == "no-cache"
			sawSHAQuery = r.URL.Query().Get("sha")
			_, _ = w.Write(archiveBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dlURL := srv.URL + "/downloads/v0.2.9/" + archiveName + "?sha=" + archiveSum[:12]
	u := New(srv.URL)
	if err := ValidateDownloadURL(dlURL, srv.URL); err != nil {
		t.Fatalf("ValidateDownloadURL failed for versioned URL: %v", err)
	}
	u.exePath = filepath.Join(t.TempDir(), "tokenpulse-agent.exe")
	u.binaryName = "tokenpulse-agent.exe"

	staged, err := u.Prepare(context.Background(), protocol.AgentUpdateCommand{
		TargetVersion: "0.2.9",
		DownloadURL:   dlURL,
		ChecksumURL:   srv.URL + "/downloads/v0.2.9/checksums.txt",
	})
	if err != nil {
		t.Fatalf("Prepare failed: %v", err)
	}
	defer staged.Cleanup()

	if !sawChecksumHeaders {
		t.Fatal("expected Cache-Control: no-cache and Pragma: no-cache on checksums request")
	}
	if !sawArchiveHeaders {
		t.Fatal("expected Cache-Control: no-cache and Pragma: no-cache on archive request")
	}
	if sawSHAQuery != archiveSum[:12] {
		t.Fatalf("expected sha query %q, got %q", archiveSum[:12], sawSHAQuery)
	}

	got, err := os.ReadFile(staged.TmpPath)
	if err != nil {
		t.Fatalf("read staged binary: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("extracted payload mismatch")
	}
}

func TestPrepareRetriesWithCacheBusterOnStaleHubArchive(t *testing.T) {
	staleZip := buildZip(t, map[string][]byte{
		"tokenpulse-agent.exe": []byte("stale-old-binary"),
	})
	freshPayload := []byte("MZ-fresh-windows-binary")
	freshZip := buildZip(t, map[string][]byte{
		"tokenpulse-agent.exe": freshPayload,
	})
	freshSum := sha256Hex(freshZip)
	archiveName := "tokenpulse-agent_windows_amd64.zip"

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/downloads/"+archiveName {
			http.NotFound(w, r)
			return
		}
		hits.Add(1)
		if r.URL.Query().Get("_cb") == "" {
			_, _ = w.Write(staleZip)
			return
		}
		_, _ = w.Write(freshZip)
	}))
	defer srv.Close()

	u := New(srv.URL)
	u.exePath = filepath.Join(t.TempDir(), "tokenpulse-agent.exe")
	u.binaryName = "tokenpulse-agent.exe"

	staged, err := u.Prepare(context.Background(), protocol.AgentUpdateCommand{
		TargetVersion: "0.2.9",
		DownloadURL:   srv.URL + "/downloads/" + archiveName,
		SHA256:        freshSum,
	})
	if err != nil {
		t.Fatalf("Prepare should succeed on cache-busted retry, got: %v", err)
	}
	defer staged.Cleanup()

	if hits.Load() != 2 {
		t.Fatalf("expected 2 download attempts, got %d", hits.Load())
	}
	got, err := os.ReadFile(staged.TmpPath)
	if err != nil {
		t.Fatalf("read staged binary: %v", err)
	}
	if !bytes.Equal(got, freshPayload) {
		t.Fatalf("expected fresh payload after retry")
	}
}

func TestWebhookCheckRedirectPolicy(t *testing.T) {
	origHTTPS, _ := http.NewRequest(http.MethodPost, "https://updater.internal/v1/update", nil)
	origHTTPS.Header.Set("Authorization", "Bearer secret-webhook-token")

	// 1. HTTPS -> HTTP downgrade rejected.
	downgradeReq, _ := http.NewRequest(http.MethodPost, "http://updater.internal/v1/update", nil)
	if err := webhookCheckRedirect(downgradeReq, []*http.Request{origHTTPS}); err == nil {
		t.Fatal("expected HTTPS->HTTP downgrade redirect to be rejected")
	}

	// 2. Non-HTTP(S) scheme rejected.
	fileReq, _ := http.NewRequest(http.MethodPost, "file:///etc/passwd", nil)
	if err := webhookCheckRedirect(fileReq, []*http.Request{origHTTPS}); err == nil {
		t.Fatal("expected non-HTTP(S) redirect scheme to be rejected")
	}

	// 3. Cross-host redirect strips Authorization header.
	crossHostReq, _ := http.NewRequest(http.MethodPost, "https://other.internal/v1/update", nil)
	crossHostReq.Header.Set("Authorization", "Bearer secret-webhook-token")
	if err := webhookCheckRedirect(crossHostReq, []*http.Request{origHTTPS}); err != nil {
		t.Fatalf("unexpected error on HTTPS cross-host redirect: %v", err)
	}
	if crossHostReq.Header.Get("Authorization") != "" {
		t.Fatalf("expected Authorization header stripped on cross-host redirect, got %q", crossHostReq.Header.Get("Authorization"))
	}

	// 4. Same-host redirect preserves Authorization header.
	sameHostReq, _ := http.NewRequest(http.MethodPost, "https://updater.internal/v2/update", nil)
	sameHostReq.Header.Set("Authorization", "Bearer secret-webhook-token")
	if err := webhookCheckRedirect(sameHostReq, []*http.Request{origHTTPS}); err != nil {
		t.Fatalf("unexpected error on same-host redirect: %v", err)
	}
	if sameHostReq.Header.Get("Authorization") != "Bearer secret-webhook-token" {
		t.Fatalf("expected Authorization preserved on same-host redirect, got %q", sameHostReq.Header.Get("Authorization"))
	}

	// 5. Exceeding 5 redirects is rejected.
	sixVia := []*http.Request{origHTTPS, origHTTPS, origHTTPS, origHTTPS, origHTTPS, origHTTPS}
	if err := webhookCheckRedirect(sameHostReq, sixVia); err == nil {
		t.Fatal("expected > 5 redirects to be rejected")
	}

	// 6. End-to-end: cross-host redirect via TriggerWebhookUpdate strips Authorization.
	var gotTargetAuth string
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotTargetAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}))
	defer targetSrv.Close()

	redirSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, targetSrv.URL+"/final", http.StatusTemporaryRedirect)
	}))
	defer redirSrv.Close()

	t.Setenv("TOKENPULSE_UPDATER_WEBHOOK_URL", redirSrv.URL+"/start")
	t.Setenv("TOKENPULSE_UPDATER_WEBHOOK_TOKEN", "top-secret-tok")
	if err := TriggerWebhookUpdate(context.Background(), "0.2.0", "0.3.0"); err != nil {
		t.Fatalf("TriggerWebhookUpdate across redirect failed: %v", err)
	}
	if gotTargetAuth != "" {
		t.Fatalf("expected Authorization stripped across redirect, got %q", gotTargetAuth)
	}
}

func TestNewWithOptionsAndWebhookHonorTLSCAAndProxy(t *testing.T) {
	// Invalid options are rejected.
	if _, err := NewWithOptions("https://hub.example.com", HTTPOptions{ProxyURL: "not-a-url"}); err == nil {
		t.Fatal("expected error for invalid proxy_url")
	}
	if _, err := NewWithOptions("https://hub.example.com", HTTPOptions{TLSCAFile: filepath.Join(t.TempDir(), "missing.pem")}); err == nil {
		t.Fatal("expected error for missing tls_ca_file")
	}

	// Custom TLS CA server: both updater download and webhook POST succeed when CA is configured.
	archive := buildTarGz(t, map[string][]byte{"tokenpulse-agent": []byte("new-binary")})
	sum := sha256Hex(archive)

	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/downloads/agent.tar.gz":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(archive)
		case "/webhook/ok":
			w.WriteHeader(http.StatusOK)
		case "/webhook/fail":
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("secret-upstream-token=xyz /var/lib/private/key"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer tlsSrv.Close()

	caPath := filepath.Join(t.TempDir(), "ca.pem")
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: tlsSrv.Certificate().Raw})
	if err := os.WriteFile(caPath, caPEM, 0o600); err != nil {
		t.Fatal(err)
	}

	u, err := NewWithOptions(tlsSrv.URL, HTTPOptions{TLSCAFile: caPath})
	if err != nil {
		t.Fatalf("NewWithOptions(TLSCAFile): %v", err)
	}
	u.exePath = filepath.Join(t.TempDir(), "tokenpulse-agent")
	u.binaryName = "tokenpulse-agent"
	staged, err := u.Prepare(context.Background(), protocol.AgentUpdateCommand{
		TargetVersion: "0.9.0",
		DownloadURL:   tlsSrv.URL + "/downloads/agent.tar.gz",
		SHA256:        sum,
	})
	if err != nil {
		t.Fatalf("Prepare with custom TLS CA failed: %v", err)
	}
	staged.Cleanup()

	t.Setenv("TOKENPULSE_UPDATER_WEBHOOK_URL", tlsSrv.URL+"/webhook/ok")
	t.Setenv("TOKENPULSE_UPDATER_WEBHOOK_TOKEN", "hook-tok")
	if err := TriggerWebhookUpdateWithOptions(context.Background(), HTTPOptions{TLSCAFile: caPath}, "0.8.0", "0.9.0"); err != nil {
		t.Fatalf("TriggerWebhookUpdateWithOptions with custom TLS CA failed: %v", err)
	}

	// Non-2xx webhook response must not leak upstream response body.
	t.Setenv("TOKENPULSE_UPDATER_WEBHOOK_URL", tlsSrv.URL+"/webhook/fail")
	err = TriggerWebhookUpdateWithOptions(context.Background(), HTTPOptions{TLSCAFile: caPath}, "0.8.0", "0.9.0")
	if err == nil || !strings.Contains(err.Error(), "HTTP 502") {
		t.Fatalf("expected HTTP 502 error, got %v", err)
	}
	if strings.Contains(err.Error(), "secret-upstream-token") || strings.Contains(err.Error(), "/var/lib/private") {
		t.Fatalf("webhook error leaked upstream response body: %v", err)
	}

	// ProxyURL is routed through the configured HTTP proxy.
	var proxied atomic.Bool
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxied.Store(true)
		w.WriteHeader(http.StatusOK)
	}))
	defer proxySrv.Close()

	t.Setenv("TOKENPULSE_UPDATER_WEBHOOK_URL", "http://updater.invalid/v1/update")
	if err := TriggerWebhookUpdateWithOptions(context.Background(), HTTPOptions{ProxyURL: proxySrv.URL}, "0.8.0", "0.9.0"); err != nil {
		t.Fatalf("TriggerWebhookUpdateWithOptions via proxy failed: %v", err)
	}
	if !proxied.Load() {
		t.Fatal("expected webhook request to be sent through configured ProxyURL")
	}
}

func TestSanitizeErrorStripsSecretsAndPaths(t *testing.T) {
	if got := SanitizeError(nil); got != "" {
		t.Fatalf("SanitizeError(nil) = %q, want empty", got)
	}

	raw := errors.New(`Post "https://admin:s3cr3t@hook.internal:8443/v1/update?token=abc#frag": open /Users/alice/.config/tokenpulse/state.json: permission denied (also C:\Users\bob\AppData\state.json)` + "\r\n\x00")
	got := SanitizeError(raw)
	for _, forbidden := range []string{"admin", "s3cr3t", "token=abc", "#frag", "/Users/alice", `C:\Users\bob`, "\r", "\n", "\x00"} {
		if strings.Contains(got, forbidden) {
			t.Fatalf("SanitizeError leaked %q in %q", forbidden, got)
		}
	}
	if !strings.Contains(got, "https://hook.internal:8443/v1/update") {
		t.Fatalf("SanitizeError dropped safe URL origin/path: %q", got)
	}
	if !strings.Contains(got, "<path>") {
		t.Fatalf("SanitizeError did not replace local paths with <path>: %q", got)
	}

	longErr := errors.New(strings.Repeat("a", maxSanitizedErrorRunes+50))
	if got := SanitizeError(longErr); len(got) != maxSanitizedErrorRunes {
		t.Fatalf("SanitizeError length = %d, want %d", len(got), maxSanitizedErrorRunes)
	}
}

func TestUpdaterBoundaryChecksums(t *testing.T) {
	sum := strings.Repeat("aB", 32)
	for _, name := range []string{"agent.zip", "*./dist/agent.zip", `dist\agent.zip`} {
		got, err := parseChecksums([]byte(sum+"  "+name+"\r\n"), "agent.zip")
		if err != nil || got != strings.ToLower(sum) {
			t.Fatalf("valid entry %q: got %q, %v", name, got, err)
		}
	}
	for _, name := range []string{"../agent.zip", `dist\..\agent.zip`, "/agent.zip", `C:\agent.zip`, "agent.zip/", "agent.zip extra"} {
		if _, err := parseChecksums([]byte(sum+"  "+name), "agent.zip"); err == nil {
			t.Errorf("accepted entry %q", name)
		}
	}
	for _, invalid := range []string{sum[1:], "g" + sum[1:], sum + "0"} {
		if _, err := parseChecksums([]byte(invalid+"  agent.zip"), "agent.zip"); err == nil {
			t.Error("accepted invalid digest")
		}
	}
}

type boundaryTransport func(*http.Request) (*http.Response, error)

func (f boundaryTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestPrepareTruncatedArchive(t *testing.T) {
	const base = "https://example.org"
	archive := buildZip(t, map[string][]byte{"agent": []byte("verified")})
	cmd := protocol.AgentUpdateCommand{DownloadURL: base + "/downloads/agent.zip", SHA256: sha256Hex(archive)}
	for _, tc := range []struct {
		name      string
		readErr   error
		recover   bool
		wantCalls int
	}{
		{"early EOF then complete", io.ErrUnexpectedEOF, true, 2},
		{"short body then complete", nil, true, 2},
		{"repeated early EOF", fmt.Errorf("read: %w", io.ErrUnexpectedEOF), false, 2},
		{"wrapped EOF before declared length", fmt.Errorf("read: %w", io.EOF), false, 2},
		{"repeated short body", nil, false, 2},
		{"timeout", context.DeadlineExceeded, false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("TMPDIR", dir)
			t.Setenv("TMP", dir)
			u := New(base)
			u.exePath = filepath.Join(dir, "agent")
			u.binaryName = "agent"
			calls := 0
			u.httpClient.Transport = boundaryTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if (r.URL.Query().Get("_cb") != "") != (calls == 2) {
					t.Errorf("unexpected cache bypass on attempt %d", calls)
				}
				// Even a valid ZIP with a matching digest cannot override a short response.
				var body io.Reader = bytes.NewReader(archive)
				length := int64(len(archive))
				if calls == 1 || !tc.recover {
					length++
					if tc.readErr != nil {
						body = io.MultiReader(body, iotest.ErrReader(tc.readErr))
					}
				}
				return &http.Response{StatusCode: http.StatusOK, ContentLength: length, Body: io.NopCloser(body)}, nil
			})
			staged, err := u.Prepare(t.Context(), cmd)
			if calls != tc.wantCalls {
				t.Fatalf("got %d downloads, want %d, err=%v", calls, tc.wantCalls, err)
			}
			if tc.recover {
				if err != nil || staged == nil {
					t.Fatalf("retry failed: %v", err)
				}
				if got, err := os.ReadFile(staged.TmpPath); err != nil || string(got) != "verified" {
					t.Fatalf("unexpected staged file: %q, %v", got, err)
				}
				staged.Cleanup()
			} else {
				if staged != nil || errors.Is(err, errIncompleteArchive) != (tc.wantCalls == 2) ||
					(tc.readErr != nil && !errors.Is(err, tc.readErr)) {
					t.Fatalf("unexpected download result: staged=%v, err=%v", staged != nil, err)
				}
			}
			if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
				t.Fatalf("temporary files remaining: %d, %v", len(entries), err)
			}
		})
	}
}

func TestUpdaterBoundaryHTTP(t *testing.T) {
	const base = "https://example.org"
	cmd := protocol.AgentUpdateCommand{ChecksumURL: base + "/downloads/checksums?view=compact"}
	client := &http.Client{}
	u := Updater{hubBaseURL: base, httpClient: client}
	for _, size := range []int{maxChecksumSize, maxChecksumSize + 1} {
		line := strings.Repeat("a", 64) + "  agent.zip\n#"
		body := line + strings.Repeat("x", size-len(line))
		client.Transport = boundaryTransport(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), ContentLength: -1}, nil
		})
		_, err := u.resolveExpectedSHA256(t.Context(), cmd, "agent.zip")
		if (err == nil) != (size == maxChecksumSize) {
			t.Errorf("checksum body of %d bytes: %v", size, err)
		}
	}

	client.Transport = boundaryTransport(func(*http.Request) (*http.Response, error) {
		return nil, context.DeadlineExceeded
	})
	_, checksumErr := u.resolveExpectedSHA256(t.Context(), cmd, "agent.zip")
	_, _, archiveErr := u.downloadArchive(t.Context(), base+"/downloads/agent.zip?view=compact")
	for _, err := range []error{checksumErr, archiveErr} {
		if !errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "compact") {
			t.Errorf("expected timeout without request query, got %v", err)
		}
	}

	client.Transport = boundaryTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusBadGateway, Body: io.NopCloser(strings.NewReader("upstream detail"))}, nil
	})
	_, _, err := u.downloadArchive(t.Context(), base+"/downloads/agent.zip")
	if err == nil || !strings.Contains(err.Error(), "502") || strings.Contains(err.Error(), "upstream detail") {
		t.Errorf("expected only the upstream status, got %v", err)
	}
}

func TestUpdaterBoundaryArchives(t *testing.T) {
	for _, format := range []string{"tar.gz", "zip"} {
		t.Run(format, func(t *testing.T) {
			var buf bytes.Buffer
			names := []string{"../agent", "/agent", "dist/agent"}
			extract := extractFromTarGz
			if format == "zip" {
				extract = extractFromZip
				zw := zip.NewWriter(&buf)
				for _, name := range names {
					w, err := zw.Create(name)
					if err != nil {
						t.Fatal(err)
					}
					if _, err := io.WriteString(w, name); err != nil {
						t.Fatal(err)
					}
				}
				if err := zw.Close(); err != nil {
					t.Fatal(err)
				}
			} else {
				tgz := gzip.NewWriter(&buf)
				tw := tar.NewWriter(tgz)
				for _, name := range names {
					if err := tw.WriteHeader(&tar.Header{Name: name, Size: int64(len(name))}); err != nil {
						t.Fatal(err)
					}
					if _, err := io.WriteString(tw, name); err != nil {
						t.Fatal(err)
					}
				}
				if err := errors.Join(tw.Close(), tgz.Close()); err != nil {
					t.Fatal(err)
				}
			}
			dir := t.TempDir()
			archive := filepath.Join(dir, "update."+format)
			if err := os.WriteFile(archive, buf.Bytes(), 0o600); err != nil {
				t.Fatal(err)
			}
			tmp, err := extract(archive, "agent", dir)
			// Strict Go archive readers reject the entire archive before extraction.
			if tmp == "" && (errors.Is(err, tar.ErrInsecurePath) || errors.Is(err, zip.ErrInsecurePath)) {
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got, err := os.ReadFile(tmp); err != nil || string(got) != "dist/agent" {
				t.Fatalf("wrong binary: %q, %v", got, err)
			}
		})
	}
}

func TestUpdaterBoundaryTarSize(t *testing.T) {
	// A header alone should be enough to reject an oversized binary.
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "agent", Size: maxArchiveSize + 1}); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	archive := filepath.Join(dir, "update.tar.gz")
	if err := os.WriteFile(archive, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := extractFromTarGz(archive, "agent", dir); err == nil || !strings.Contains(err.Error(), "byte limit") {
		t.Fatalf("expected size limit error, got %v", err)
	}
}

func TestUpdaterBoundaryCleanup(t *testing.T) {
	dir := t.TempDir()
	partial := io.MultiReader(strings.NewReader("partial"), iotest.ErrReader(io.ErrUnexpectedEOF))
	for _, r := range []io.Reader{strings.NewReader(""), partial} {
		if _, err := writeTempBinary(dir, r); err == nil {
			t.Error("accepted empty or incomplete binary")
		}
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
			t.Fatalf("temporary files remaining: %d, %v", len(entries), err)
		}
	}
}

func TestBackupFailurePreservesExecutable(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, platformBinaryName)
	staged := filepath.Join(dir, "staged")
	if err := os.WriteFile(exe, []byte("current"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staged, []byte("next"), 0o750); err != nil {
		t.Fatal(err)
	}
	// A directory blocks publication of the backup on both platforms.
	if err := os.Mkdir(exe+".old", 0o700); err != nil {
		t.Fatal(err)
	}
	_, err := installAndRestart(staged, exe, os.Rename, func(string) (ApplyResult, error) {
		t.Fatal("restart attempted without a backup")
		return ApplyResult{}, nil
	})
	if err == nil || !strings.Contains(err.Error(), "backup executable") {
		t.Fatalf("expected backup failure, got %v", err)
	}
	if got, err := os.ReadFile(exe); err != nil || string(got) != "current" {
		t.Fatalf("original executable changed: %q, %v", got, err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 3 {
		t.Fatalf("unexpected files after failed backup: %v, %v", entries, err)
	}
}

func TestInstallAndRestartRecovery(t *testing.T) {
	installErr := errors.New("installation interrupted")
	restartErr := errors.New("restart interrupted")
	rollbackErr := errors.New("restore interrupted")
	for _, tc := range []struct {
		name      string
		primary   error
		secondary error
		message   string
	}{
		{"install failed", installErr, nil, "executable unchanged"},
		{"backup cleanup failed", installErr, os.ErrNotExist, "backup cleanup failed"},
		{"restart failed", restartErr, nil, "original executable restored"},
		{"rollback failed", restartErr, rollbackErr, "rollback failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			exe := filepath.Join(dir, platformBinaryName)
			backup := exe + ".old"
			staged := filepath.Join(dir, "staged")
			for path, version := range map[string]string{exe: "current", staged: "next", backup: "stale"} {
				if err := os.WriteFile(path, []byte(version), 0o750); err != nil {
					t.Fatal(err)
				}
			}
			check := func(path, want string) {
				t.Helper()
				if got, err := os.ReadFile(path); err != nil || string(got) != want {
					t.Fatalf("%s: got %q, want %q, err=%v", filepath.Base(path), got, want, err)
				}
			}
			replace := func(from, to string) error {
				if to != exe {
					t.Fatal("replacement moved the live executable away")
				}
				check(backup, "current")
				if from == staged {
					check(exe, "current")
					if runtime.GOOS != "windows" {
						original, err := os.Stat(exe)
						if err != nil {
							t.Fatal(err)
						}
						if copyInfo, err := os.Stat(backup); err != nil || copyInfo.Mode().Perm() != original.Mode().Perm() {
							t.Fatal("backup did not preserve executable permissions")
						}
					}
					if tc.primary == installErr {
						if tc.secondary != nil {
							if err := os.Remove(backup); err != nil {
								t.Fatal(err)
							}
						}
						return installErr
					}
				} else {
					check(exe, "next")
					if tc.secondary != nil {
						return rollbackErr
					}
				}
				return os.Rename(from, to)
			}
			result, err := installAndRestart(staged, exe, replace, func(path string) (ApplyResult, error) {
				check(path, "next")
				return ApplyResult{}, restartErr
			})
			if result.RestartViaExit || !errors.Is(err, tc.primary) || !strings.Contains(err.Error(), tc.message) ||
				(tc.secondary != nil && !errors.Is(err, tc.secondary)) {
				t.Fatalf("unexpected recovery result: %+v, %v", result, err)
			}
			if tc.secondary == rollbackErr {
				check(backup, "current")
				check(exe, "next")
			} else {
				check(exe, "current")
				if _, err := os.Stat(backup); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("expected backup to be consumed, got %v", err)
				}
			}
		})
	}
}

func TestUpdaterBoundaryRollback(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "agent")
	for _, original := range []string{exe, exe + ".old"} {
		if err := os.WriteFile(original, []byte("original"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := applyAndRestart(filepath.Join(dir, "missing"), exe); err == nil {
			t.Fatal("replacement with missing file succeeded")
		}
		if got, err := os.ReadFile(original); err != nil || string(got) != "original" {
			t.Fatalf("lost original binary: %v", err)
		}
		if err := os.Remove(original); err != nil {
			t.Fatal(err)
		}
	}
}

func TestUpdaterBoundaryExistingBackup(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, platformBinaryName)
	backup := exe + ".old"
	staged := filepath.Join(dir, "staged")
	write := func(path, version string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(version), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(path, want string) {
		t.Helper()
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Fatalf("%s: got %q, want %q, err=%v", filepath.Base(path), got, want, err)
		}
	}

	write(backup, "v1")
	write(exe, "v2")
	current := "v2"
	// Only Unix can complete a successful update without launching a process.
	if runtime.GOOS != "windows" {
		t.Setenv("INVOCATION_ID", "1")
		write(staged, "v3")
		result, err := applyAndRestart(staged, exe)
		if err != nil || !result.RestartViaExit {
			t.Fatalf("replace with existing backup: result=%+v, err=%v", result, err)
		}
		check(backup, "v2")
		current = "v3"
		check(exe, current)
	}

	// An install failure leaves the executable in place.
	if _, err := applyAndRestart(staged, exe); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected missing staged file, got %v", err)
	}
	check(exe, current)
	if runtime.GOOS == "windows" {
		// Windows pre-validates the staged binary before moving the running executable,
		// so a pre-existing backup file is left untouched when the staged file is missing.
		check(backup, "v1")
	} else if _, err := os.Stat(backup); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected backup cleanup after failed install, got %v", err)
	}
}
