package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/tests"
)

func TestDownloadAndScriptRoutes_NoCacheAndVersioning(t *testing.T) {
	app, err := tests.NewTestApp(t.TempDir())
	if err != nil {
		t.Fatalf("NewTestApp: %v", err)
	}
	t.Cleanup(app.Cleanup)

	scriptsDir := t.TempDir()
	downloadsDir := t.TempDir()

	if err := os.WriteFile(filepath.Join(scriptsDir, "install.sh"), []byte("#!/bin/sh\necho sh\n"), 0o644); err != nil {
		t.Fatalf("write install.sh: %v", err)
	}
	if err := os.WriteFile(filepath.Join(scriptsDir, "install.ps1"), []byte("Write-Host 'ps1'\n"), 0o644); err != nil {
		t.Fatalf("write install.ps1: %v", err)
	}

	zipBytes := []byte("PK-fake-zip-payload")
	if err := os.WriteFile(filepath.Join(downloadsDir, "tokenpulse-agent_windows_amd64.zip"), zipBytes, 0o644); err != nil {
		t.Fatalf("write zip: %v", err)
	}
	if err := os.WriteFile(filepath.Join(downloadsDir, "checksums.txt"), []byte("deadbeef  tokenpulse-agent_windows_amd64.zip\n"), 0o644); err != nil {
		t.Fatalf("write checksums: %v", err)
	}

	r, err := apis.NewRouter(app)
	if err != nil {
		t.Fatalf("NewRouter: %v", err)
	}
	registerDownloadAndScriptRoutes(
		r,
		func() string { return "0.2.9" },
		[]string{scriptsDir},
		[]string{downloadsDir},
	)
	spaFS := fstest.MapFS{
		"index.html": {Data: []byte("<html>spa</html>")},
	}
	r.GET("/{path...}", apis.Static(spaFS, true))

	mux, err := r.BuildMux()
	if err != nil {
		t.Fatalf("BuildMux: %v", err)
	}

	assertNoCacheHeaders := func(t *testing.T, h http.Header) {
		t.Helper()
		if got := h.Get("Cache-Control"); got != "no-store, no-cache, must-revalidate" {
			t.Fatalf("Cache-Control = %q, want %q", got, "no-store, no-cache, must-revalidate")
		}
		if got := h.Get("CDN-Cache-Control"); got != "no-store" {
			t.Fatalf("CDN-Cache-Control = %q, want no-store", got)
		}
		if got := h.Get("Cloudflare-CDN-Cache-Control"); got != "no-store" {
			t.Fatalf("Cloudflare-CDN-Cache-Control = %q, want no-store", got)
		}
		if got := h.Get("Pragma"); got != "no-cache" {
			t.Fatalf("Pragma = %q, want no-cache", got)
		}
	}

	// Unversioned archive download.
	req := httptest.NewRequest(http.MethodGet, "/downloads/tokenpulse-agent_windows_amd64.zip", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /downloads/zip status = %d, body = %s", rec.Code, rec.Body.String())
	}
	assertNoCacheHeaders(t, rec.Header())
	if got := rec.Header().Get("Content-Type"); got != "application/zip" {
		t.Fatalf("Content-Type = %q, want application/zip", got)
	}
	if got := rec.Header().Get("Last-Modified"); got != "" {
		t.Fatalf("expected empty Last-Modified header, got %q", got)
	}
	if !bytes.Equal(rec.Body.Bytes(), zipBytes) {
		t.Fatalf("body mismatch: got %q, want %q", rec.Body.Bytes(), zipBytes)
	}

	// Matching versioned archive download (with and without 'v' prefix).
	for _, verPath := range []string{"v0.2.9", "0.2.9"} {
		reqVer := httptest.NewRequest(http.MethodGet, "/downloads/"+verPath+"/tokenpulse-agent_windows_amd64.zip?sha=deadbeef", nil)
		recVer := httptest.NewRecorder()
		mux.ServeHTTP(recVer, reqVer)
		if recVer.Code != http.StatusOK {
			t.Fatalf("GET /downloads/%s/zip status = %d, body = %s", verPath, recVer.Code, recVer.Body.String())
		}
		assertNoCacheHeaders(t, recVer.Header())
		if got := recVer.Header().Get("Last-Modified"); got != "" {
			t.Fatalf("expected empty Last-Modified header for %s, got %q", verPath, got)
		}
		if !bytes.Equal(recVer.Body.Bytes(), zipBytes) {
			t.Fatalf("body mismatch for %s", verPath)
		}
	}

	// Mismatched version must return 404 (not stale file or SPA index.html).
	reqOld := httptest.NewRequest(http.MethodGet, "/downloads/v0.2.8/tokenpulse-agent_windows_amd64.zip", nil)
	recOld := httptest.NewRecorder()
	mux.ServeHTTP(recOld, reqOld)
	if recOld.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for mismatched version, got %d (body=%s)", recOld.Code, recOld.Body.String())
	}
	assertNoCacheHeaders(t, recOld.Header())

	// Nested unmatched /downloads path must return 404, not SPA index.html.
	reqNested := httptest.NewRequest(http.MethodGet, "/downloads/a/b/c", nil)
	recNested := httptest.NewRecorder()
	mux.ServeHTTP(recNested, reqNested)
	if recNested.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for nested unmatched /downloads path, got %d (body=%s)", recNested.Code, recNested.Body.String())
	}
	if stringsContainsHTML := bytes.Contains(recNested.Body.Bytes(), []byte("<html>")); stringsContainsHTML {
		t.Fatalf("unexpected SPA HTML fallback for /downloads/a/b/c")
	}

	// Path traversal attempts must not serve files or leak content (404 from handler, or 307 path-clean redirect from ServeMux).
	for _, badPath := range []string{"/downloads/%2e%2e", "/downloads/v0.2.9/%2e%2e", "/downloads/%2e%2e/checksums.txt"} {
		reqBad := httptest.NewRequest(http.MethodGet, badPath, nil)
		recBad := httptest.NewRecorder()
		mux.ServeHTTP(recBad, reqBad)
		if recBad.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for %q, got %d", badPath, recBad.Code)
		}
	}
	for _, dotDotPath := range []string{"/downloads/..", "/downloads/v0.2.9/.."} {
		reqBad := httptest.NewRequest(http.MethodGet, dotDotPath, nil)
		recBad := httptest.NewRecorder()
		mux.ServeHTTP(recBad, reqBad)
		if recBad.Code != http.StatusNotFound && recBad.Code != http.StatusTemporaryRedirect {
			t.Fatalf("expected 404 or 307 for %q, got %d", dotDotPath, recBad.Code)
		}
	}

	// Install scripts must carry no-cache headers.
	for _, scriptPath := range []string{"/install.sh", "/install.ps1"} {
		reqScript := httptest.NewRequest(http.MethodGet, scriptPath, nil)
		recScript := httptest.NewRecorder()
		mux.ServeHTTP(recScript, reqScript)
		if recScript.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d", scriptPath, recScript.Code)
		}
		assertNoCacheHeaders(t, recScript.Header())
	}

	// Symlinks escaping the downloads root must be rejected (404).
	outsideFile := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("top-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(downloadsDir, "escape.txt")
	if err := os.Symlink(outsideFile, linkPath); err == nil {
		reqEsc := httptest.NewRequest(http.MethodGet, "/downloads/escape.txt", nil)
		recEsc := httptest.NewRecorder()
		mux.ServeHTTP(recEsc, reqEsc)
		if recEsc.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for symlink escaping downloads root, got %d body=%q", recEsc.Code, recEsc.Body.String())
		}
	}
}

func TestRunHealthcheck(t *testing.T) {
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer okSrv.Close()
	if code := runHealthcheck([]string{"--url", okSrv.URL}); code != 0 {
		t.Fatalf("expected exit 0 for 200 health endpoint, got %d", code)
	}

	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer failSrv.Close()
	if code := runHealthcheck([]string{"--url=" + failSrv.URL}); code != 1 {
		t.Fatalf("expected exit 1 for 503 health endpoint, got %d", code)
	}
}
