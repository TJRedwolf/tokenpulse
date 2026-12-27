package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/TJRedwolf/tokenpulse/hub/api"
	"github.com/TJRedwolf/tokenpulse/hub/migrations"
	"github.com/TJRedwolf/tokenpulse/hub/pricing"
	"github.com/TJRedwolf/tokenpulse/hub/updates"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"
)

const testPasswordHash = "$2a$10$.5Elh8fgxypNUWhpUUr/xOa2sZm0VIaE0qWuGGl9otUfobb46T1Pq"

var mainTemplateDir string

func TestMain(m *testing.M) {
	emptyDir, err := os.MkdirTemp("", "tokenpulse-main-tpl-*")
	if err != nil {
		panic(err)
	}
	app, err := tests.NewTestApp(emptyDir)
	_ = os.RemoveAll(emptyDir)
	if err != nil {
		panic(err)
	}
	if err := migrations.EnsureSchema(app); err != nil {
		app.Cleanup()
		panic(err)
	}
	mainTemplateDir = app.DataDir()
	_, _ = app.DB().NewQuery("PRAGMA wal_checkpoint(TRUNCATE)").Execute()
	_, _ = app.AuxDB().NewQuery("PRAGMA wal_checkpoint(TRUNCATE)").Execute()
	app.ClearBootstrap()

	code := m.Run()
	_ = os.RemoveAll(mainTemplateDir)
	os.Exit(code)
}

func TestDownloadAndScriptRoutes_NoCacheAndVersioning(t *testing.T) {
	app, err := tests.NewTestApp(mainTemplateDir)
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
	tgzBytes := []byte("GZIP-fake-tar-payload")
	if err := os.WriteFile(filepath.Join(downloadsDir, "tokenpulse-agent_windows_amd64.zip"), zipBytes, 0o644); err != nil {
		t.Fatalf("write zip: %v", err)
	}
	if err := os.WriteFile(filepath.Join(downloadsDir, "tokenpulse-agent_linux_amd64.tar.gz"), tgzBytes, 0o644); err != nil {
		t.Fatalf("write tar.gz: %v", err)
	}
	if err := os.WriteFile(filepath.Join(downloadsDir, "checksums.txt"), []byte("deadbeef  tokenpulse-agent_windows_amd64.zip\n"), 0o644); err != nil {
		t.Fatalf("write checksums: %v", err)
	}
	// Disallowed files placed in downloadsDir must be rejected by the allowlist.
	for _, disallowed := range []string{"evil.html", "notes.txt", "tokenpulse-agent.exe", "tokenpulse-UPPER.zip", "other-agent.tar.gz"} {
		if err := os.WriteFile(filepath.Join(downloadsDir, disallowed), []byte("<html>xss</html>"), 0o644); err != nil {
			t.Fatalf("write %s: %v", disallowed, err)
		}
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
	if got := rec.Header().Get("Content-Security-Policy"); got != "default-src 'none'; sandbox" {
		t.Fatalf("CSP = %q, want %q", got, "default-src 'none'; sandbox")
	}
	if got := rec.Header().Get("Content-Disposition"); !strings.HasPrefix(got, "attachment") {
		t.Fatalf("Content-Disposition = %q, want attachment", got)
	}
	if got := rec.Header().Get("Last-Modified"); got != "" {
		t.Fatalf("expected empty Last-Modified header, got %q", got)
	}
	if !bytes.Equal(rec.Body.Bytes(), zipBytes) {
		t.Fatalf("body mismatch: got %q, want %q", rec.Body.Bytes(), zipBytes)
	}

	// Unversioned .tar.gz and checksums.txt downloads carry sandbox CSP (and attachment for tar.gz).
	reqTgz := httptest.NewRequest(http.MethodGet, "/downloads/tokenpulse-agent_linux_amd64.tar.gz", nil)
	recTgz := httptest.NewRecorder()
	mux.ServeHTTP(recTgz, reqTgz)
	if recTgz.Code != http.StatusOK || recTgz.Header().Get("Content-Type") != "application/gzip" ||
		recTgz.Header().Get("Content-Security-Policy") != "default-src 'none'; sandbox" ||
		!strings.HasPrefix(recTgz.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("tar.gz response headers unexpected: status=%d headers=%v", recTgz.Code, recTgz.Header())
	}
	reqSum := httptest.NewRequest(http.MethodGet, "/downloads/checksums.txt", nil)
	recSum := httptest.NewRecorder()
	mux.ServeHTTP(recSum, reqSum)
	if recSum.Code != http.StatusOK || recSum.Header().Get("Content-Type") != "text/plain; charset=utf-8" ||
		recSum.Header().Get("Content-Security-Policy") != "default-src 'none'; sandbox" {
		t.Fatalf("checksums.txt response headers unexpected: status=%d headers=%v", recSum.Code, recSum.Header())
	}

	// Disallowed filenames must return 404 with sandbox CSP.
	for _, disallowed := range []string{"evil.html", "notes.txt", "tokenpulse-agent.exe", "tokenpulse-UPPER.zip", "other-agent.tar.gz"} {
		reqDis := httptest.NewRequest(http.MethodGet, "/downloads/"+disallowed, nil)
		recDis := httptest.NewRecorder()
		mux.ServeHTTP(recDis, reqDis)
		if recDis.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for disallowed download %q, got %d", disallowed, recDis.Code)
		}
		if got := recDis.Header().Get("Content-Security-Policy"); got != "default-src 'none'; sandbox" {
			t.Fatalf("disallowed %q missing sandbox CSP: %q", disallowed, got)
		}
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

	// Symlinks escaping the downloads root must be rejected (404), even with an allowlisted archive name.
	outsideFile := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("top-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, linkName := range []string{"escape.txt", "tokenpulse-agent_escape.zip"} {
		linkPath := filepath.Join(downloadsDir, linkName)
		if err := os.Symlink(outsideFile, linkPath); err == nil {
			reqEsc := httptest.NewRequest(http.MethodGet, "/downloads/"+linkName, nil)
			recEsc := httptest.NewRecorder()
			mux.ServeHTTP(recEsc, reqEsc)
			if recEsc.Code != http.StatusNotFound {
				t.Fatalf("expected 404 for symlink %q escaping downloads root, got %d body=%q", linkName, recEsc.Code, recEsc.Body.String())
			}
			if got := recEsc.Header().Get("Content-Security-Policy"); got != "default-src 'none'; sandbox" {
				t.Fatalf("symlink %q missing sandbox CSP: %q", linkName, got)
			}
		}
	}
}

func TestBuildAppCSPHashesInlineScripts(t *testing.T) {
	inline := `console.log("theme")`
	html := `<html><head><script>` + inline + `</script><script type="module" src="/assets/app.js"></script></head></html>`
	csp := buildAppCSP(fstest.MapFS{"index.html": {Data: []byte(html)}})
	sum := sha256.Sum256([]byte(inline))
	hash := "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
	if !strings.Contains(csp, "script-src 'self' "+hash) {
		t.Fatalf("CSP missing inline script hash %s: %q", hash, csp)
	}
	if strings.Contains(csp, "script-src 'self' 'unsafe-inline'") {
		t.Fatalf("CSP script-src must not allow unsafe-inline: %q", csp)
	}
	if !strings.Contains(csp, "style-src 'self' 'unsafe-inline'") || !strings.Contains(csp, "frame-ancestors 'self'") {
		t.Fatalf("CSP missing expected style/frame directives: %q", csp)
	}
	noInline := buildAppCSP(fstest.MapFS{"index.html": {Data: []byte("<html><body></body></html>")}})
	if !strings.Contains(noInline, "script-src 'self';") {
		t.Fatalf("CSP without inline scripts should stay script-src 'self': %q", noInline)
	}
}

func TestSPAStaticRoutesSecurityAndCacheHeaders(t *testing.T) {
	app, err := tests.NewTestApp(mainTemplateDir)
	if err != nil {
		t.Fatalf("NewTestApp: %v", err)
	}
	t.Cleanup(app.Cleanup)

	inlineOne := `console.log("one")`
	inlineTwo := `console.log("two")`
	html := `<html><head><script>` + inlineOne + `</script><script type="module" src="/assets/app.js"></script><script>` + inlineTwo + `</script></head><body>spa</body></html>`
	spaFS := fstest.MapFS{
		"index.html":    {Data: []byte(html)},
		"assets/app.js": {Data: []byte(`console.log("app")`)},
	}
	r, err := apis.NewRouter(app)
	if err != nil {
		t.Fatalf("NewRouter: %v", err)
	}
	registerSPAStaticRoutes(r, spaFS)
	mux, err := r.BuildMux()
	if err != nil {
		t.Fatalf("BuildMux: %v", err)
	}
	csp := buildAppCSP(spaFS)
	hashOf := func(text string) string {
		sum := sha256.Sum256([]byte(text))
		return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
	}
	for _, inline := range []string{inlineOne, inlineTwo} {
		if !strings.Contains(csp, hashOf(inline)) {
			t.Fatalf("CSP missing inline script hash %s: %q", hashOf(inline), csp)
		}
	}
	if count := strings.Count(csp, "'sha256-"); count != 2 {
		t.Fatalf("CSP must hash only the 2 inline scripts, got %d hashes: %q", count, csp)
	}

	serve := func(path string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	for _, path := range []string{"/", "/dashboard"} {
		rec := serve(path)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "spa") {
			t.Fatalf("GET %s status=%d body=%q", path, rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("Content-Security-Policy"); got != csp {
			t.Fatalf("GET %s CSP=%q, want %q", path, got, csp)
		}
		if got := rec.Header().Get("Referrer-Policy"); got != "strict-origin-when-cross-origin" {
			t.Fatalf("GET %s Referrer-Policy=%q", path, got)
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
			t.Fatalf("GET %s Cache-Control=%q, want no-cache", path, got)
		}
	}

	asset := serve("/assets/app.js")
	if asset.Code != http.StatusOK || !strings.Contains(asset.Body.String(), `console.log("app")`) {
		t.Fatalf("GET /assets/app.js status=%d body=%q", asset.Code, asset.Body.String())
	}
	if got := asset.Header().Get("Content-Security-Policy"); got != csp {
		t.Fatalf("GET /assets/app.js CSP=%q, want %q", got, csp)
	}
	if got := asset.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Fatalf("GET /assets/app.js Cache-Control=%q", got)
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

func setupProfileTestMux(t *testing.T, withSPA bool) (*tests.TestApp, http.Handler) {
	t.Helper()
	app, err := tests.NewTestApp(mainTemplateDir)
	if err != nil {
		t.Fatalf("NewTestApp: %v", err)
	}
	t.Cleanup(app.Cleanup)

	r, err := apis.NewRouter(app)
	if err != nil {
		t.Fatalf("NewRouter: %v", err)
	}
	api.Register(r, pricing.NewService(app), updates.NewService("0.2.9"))
	if withSPA {
		spaFS := fstest.MapFS{
			"index.html": {Data: []byte("<html>spa</html>")},
		}
		r.GET("/{path...}", apis.Static(spaFS, true))
	}

	mux, err := r.BuildMux()
	if err != nil {
		t.Fatalf("BuildMux: %v", err)
	}
	return app, mux
}

func createProfileTestUser(t *testing.T, app *tests.TestApp, id, email string) (*core.Record, string) {
	t.Helper()
	usersCol, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatalf("find users collection: %v", err)
	}
	user := core.NewRecord(usersCol)
	if id != "" {
		user.Id = id
	}
	user.SetEmail(email)
	user.SetRaw("password", &core.PasswordFieldValue{Hash: testPasswordHash})
	user.Set("role", "member")
	if err := app.Save(user); err != nil {
		t.Fatalf("save user: %v", err)
	}
	token, err := user.NewAuthToken()
	if err != nil {
		t.Fatalf("NewAuthToken: %v", err)
	}
	return user, token
}

func doMuxJSON(t *testing.T, mux http.Handler, method, target, token string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var payload *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal request: %v", err)
		}
		payload = bytes.NewReader(raw)
	} else {
		payload = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, target, payload)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func assertPublicProfileHeaders(t *testing.T, path string, h http.Header) {
	t.Helper()
	expected := map[string]string{
		"Cache-Control":                "no-store",
		"CDN-Cache-Control":            "no-store",
		"Cloudflare-CDN-Cache-Control": "no-store",
		"Pragma":                       "no-cache",
		"X-Content-Type-Options":       "nosniff",
		"X-Robots-Tag":                 "noindex, nofollow",
		"Referrer-Policy":              "no-referrer",
	}
	for key, want := range expected {
		if got := h.Get(key); got != want {
			t.Fatalf("%s: header %s = %q, want %q", path, key, got, want)
		}
	}
}

func TestPublicProfileRoutes_NoSPAFallbackAndHeaders(t *testing.T) {
	t.Setenv("TOKENPULSE_RATE_LIMIT", "false")
	app, mux := setupProfileTestMux(t, true)
	_, token := createProfileTestUser(t, app, "", "demo@example.invalid")

	page := protocol.ProfilePageSettings{
		Enabled:  true,
		Username: "demo",
		Nickname: "Demo",
		TimeZone: "UTC",
		Stats:    true,
		Heatmap:  true,
	}
	putRec := doMuxJSON(t, mux, http.MethodPut, "/api/tokenpulse/me/page", token, page)
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT /api/tokenpulse/me/page status = %d, body = %s", putRec.Code, putRec.Body.String())
	}

	// Published profile page and SVG card work normally with full security/no-store headers.
	for _, okPath := range []string{"/u/demo", "/u/demo/stats.svg"} {
		rec := doMuxJSON(t, mux, http.MethodGet, okPath, "", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, body = %s", okPath, rec.Code, rec.Body.String())
		}
		assertPublicProfileHeaders(t, okPath, rec.Header())
		if strings.Contains(rec.Body.String(), "<html>spa</html>") {
			t.Fatalf("GET %s unexpectedly served SPA fallback", okPath)
		}
	}

	// Unmatched /u paths and trailing slashes must return 404 with full headers and never serve SPA index.html.
	for _, badPath := range []string{"/u", "/u/", "/u/unknown", "/u/demo/", "/u/demo/extra"} {
		rec := doMuxJSON(t, mux, http.MethodGet, badPath, "", nil)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("GET %s status = %d, want 404 (body=%q)", badPath, rec.Code, rec.Body.String())
		}
		assertPublicProfileHeaders(t, badPath, rec.Header())
		if strings.Contains(rec.Body.String(), "<html>spa</html>") {
			t.Fatalf("GET %s leaked SPA index.html", badPath)
		}
	}

	// Non-/u frontend routes still fall back to SPA index.html.
	spaRec := doMuxJSON(t, mux, http.MethodGet, "/dashboard", "", nil)
	if spaRec.Code != http.StatusOK || !strings.Contains(spaRec.Body.String(), "<html>spa</html>") {
		t.Fatalf("GET /dashboard status = %d, body = %q, want SPA index.html", spaRec.Code, spaRec.Body.String())
	}

	// Verify /u, /u/, /u/unknown, and /u/unknown/stats.svg share public page rate limiting and PUT /api/tokenpulse/me/page is per-user rate limited.
	t.Setenv("TOKENPULSE_RATE_LIMIT", "true")
	_, rlMux := setupProfileTestMux(t, true)
	rlPaths := []string{"/u", "/u/", "/u/unknown", "/u/unknown/stats.svg"}
	hitPublic429 := false
	for i := range 30 {
		path := rlPaths[i%len(rlPaths)]
		rec := doMuxJSON(t, rlMux, http.MethodGet, path, "", nil)
		if rec.Code == http.StatusTooManyRequests {
			if rec.Header().Get("Retry-After") == "" {
				t.Fatalf("GET %s 429 missing Retry-After header", path)
			}
			hitPublic429 = true
			break
		}
		if rec.Code != http.StatusNotFound {
			t.Fatalf("GET %s status = %d, want 404 or 429", path, rec.Code)
		}
	}
	if !hitPublic429 {
		t.Fatal("expected GET /u and GET /u/ to enforce public profile rate limiting")
	}

	rlApp, rlUserMux := setupProfileTestMux(t, false)
	_, rlToken := createProfileTestUser(t, rlApp, "", "rl@example.invalid")
	hitPut429 := false
	for range 25 {
		rec := doMuxJSON(t, rlUserMux, http.MethodPut, "/api/tokenpulse/me/page", rlToken, page)
		if rec.Code == http.StatusTooManyRequests {
			if rec.Header().Get("Retry-After") == "" {
				t.Fatal("PUT /api/tokenpulse/me/page 429 missing Retry-After header")
			}
			hitPut429 = true
			break
		}
		if rec.Code != http.StatusOK {
			t.Fatalf("PUT /api/tokenpulse/me/page status = %d, want 200 or 429 (body=%s)", rec.Code, rec.Body.String())
		}
	}
	if !hitPut429 {
		t.Fatal("expected PUT /api/tokenpulse/me/page to enforce per-user rate limiting")
	}
}

func TestProfileCardCache_IsolationSingleflightAndUnpublish(t *testing.T) {
	t.Setenv("TOKENPULSE_RATE_LIMIT", "false")

	ingestTokens := func(t *testing.T, mux http.Handler, userToken, dedupKey string, tokens int64) string {
		t.Helper()
		devRec := doMuxJSON(t, mux, http.MethodPost, "/api/tokenpulse/devices", userToken, protocol.CreateDeviceRequest{Name: "dev-" + dedupKey})
		if devRec.Code != http.StatusCreated {
			t.Fatalf("create device status = %d, body = %s", devRec.Code, devRec.Body.String())
		}
		var dev protocol.CreateDeviceResponse
		if err := json.Unmarshal(devRec.Body.Bytes(), &dev); err != nil {
			t.Fatalf("decode device: %v", err)
		}
		ingestRec := doMuxJSON(t, mux, http.MethodPost, "/api/tokenpulse/ingest", dev.DeviceToken, protocol.IngestBatchRequest{
			Records: []protocol.UsageRecordDTO{{
				DedupKey:    dedupKey,
				Tool:        "fixture-tool",
				Model:       "fixture-model",
				InputTokens: tokens,
				RecordedAt:  time.Now().UTC(),
			}},
		})
		if ingestRec.Code != http.StatusOK {
			t.Fatalf("ingest status = %d, body = %s", ingestRec.Code, ingestRec.Body.String())
		}
		return dev.DeviceToken
	}

	page := protocol.ProfilePageSettings{
		Enabled:  true,
		Username: "demo",
		TimeZone: "UTC",
		Stats:    true,
		Heatmap:  true,
	}

	// App 1: publish profile with 500 tokens and hit concurrently (singleflight + cache fill).
	app1, mux1 := setupProfileTestMux(t, false)
	user1, token1 := createProfileTestUser(t, app1, "", "u1@example.invalid")
	ingestTokens(t, mux1, token1, "k1", 500)
	if rec := doMuxJSON(t, mux1, http.MethodPut, "/api/tokenpulse/me/page", token1, page); rec.Code != http.StatusOK {
		t.Fatalf("app1 publish status = %d, body = %s", rec.Code, rec.Body.String())
	}

	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan string, workers)
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			target := "/u/demo/stats.svg?locale=en&theme=light"
			if idx%2 == 1 {
				target = "/u/demo/heatmap.svg?locale=en&theme=light"
			}
			req := httptest.NewRequest(http.MethodGet, target, nil)
			rec := httptest.NewRecorder()
			mux1.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				errs <- "unexpected status on " + target
				return
			}
			if idx%2 == 0 && !strings.Contains(rec.Body.String(), ">500<") {
				errs <- "expected 500 tokens in stats card: " + rec.Body.String()
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for msg := range errs {
		t.Fatal(msg)
	}

	// Mutate DB directly bypassing /ingest to prove public card serves from TTL cache while /me/card.svg stays live.
	if _, err := app1.DB().NewQuery("UPDATE usage_records SET input_tokens = 750 WHERE owner = {:owner}").
		Bind(dbx.Params{"owner": user1.Id}).Execute(); err != nil {
		t.Fatalf("update usage_records: %v", err)
	}
	if _, err := app1.DB().NewQuery("UPDATE usage_hourly_rollups SET input_tokens = 750 WHERE owner = {:owner}").
		Bind(dbx.Params{"owner": user1.Id}).Execute(); err != nil {
		t.Fatalf("update usage_hourly_rollups: %v", err)
	}
	cachedRec := doMuxJSON(t, mux1, http.MethodGet, "/u/demo/stats.svg?locale=en&theme=light", "", nil)
	if cachedRec.Code != http.StatusOK || !strings.Contains(cachedRec.Body.String(), ">500<") {
		t.Fatalf("expected cached public stats card (500), got status=%d body=%s", cachedRec.Code, cachedRec.Body.String())
	}
	privateRec := doMuxJSON(t, mux1, http.MethodGet, "/api/tokenpulse/me/card.svg?kind=stats&locale=en&theme=light&tz=UTC", token1, nil)
	if privateRec.Code != http.StatusOK || !strings.Contains(privateRec.Body.String(), ">750<") {
		t.Fatalf("expected live private card (750), got status=%d body=%s", privateRec.Code, privateRec.Body.String())
	}

	// App 2: separate core.App with the EXACT same owner ID, username, and tz must NEVER see App 1's cached value.
	app2, mux2 := setupProfileTestMux(t, false)
	_, token2 := createProfileTestUser(t, app2, user1.Id, "u2@example.invalid")
	devTok2 := ingestTokens(t, mux2, token2, "k2", 999)
	if rec := doMuxJSON(t, mux2, http.MethodPut, "/api/tokenpulse/me/page", token2, page); rec.Code != http.StatusOK {
		t.Fatalf("app2 publish status = %d, body = %s", rec.Code, rec.Body.String())
	}
	app2Rec := doMuxJSON(t, mux2, http.MethodGet, "/u/demo/stats.svg?locale=en&theme=light", "", nil)
	if app2Rec.Code != http.StatusOK || !strings.Contains(app2Rec.Body.String(), ">999<") {
		t.Fatalf("app2 leaked cache from app1: status=%d body=%s", app2Rec.Code, app2Rec.Body.String())
	}

	// Ingesting on App 2 immediately invalidates App 2's cache entry for that owner.
	ingestRec := doMuxJSON(t, mux2, http.MethodPost, "/api/tokenpulse/ingest", devTok2, protocol.IngestBatchRequest{
		Records: []protocol.UsageRecordDTO{{
			DedupKey:    "k3",
			Tool:        "fixture-tool",
			Model:       "fixture-model",
			InputTokens: 1,
			RecordedAt:  time.Now().UTC(),
		}},
	})
	if ingestRec.Code != http.StatusOK {
		t.Fatalf("app2 second ingest status = %d, body = %s", ingestRec.Code, ingestRec.Body.String())
	}
	app2Updated := doMuxJSON(t, mux2, http.MethodGet, "/u/demo/stats.svg?locale=en&theme=light", "", nil)
	if app2Updated.Code != http.StatusOK || !strings.Contains(app2Updated.Body.String(), ">1,000<") {
		t.Fatalf("expected invalidated app2 card (1,000), got status=%d body=%s", app2Updated.Code, app2Updated.Body.String())
	}

	// Unpublishing App 1 must immediately return 404 (never serve cached card) and evict stale cache entry.
	if rec := doMuxJSON(t, mux1, http.MethodDelete, "/api/tokenpulse/me/page", token1, nil); rec.Code != http.StatusOK {
		t.Fatalf("app1 unpublish status = %d, body = %s", rec.Code, rec.Body.String())
	}
	for _, hiddenPath := range []string{"/u/demo", "/u/demo/stats.svg?locale=en&theme=light"} {
		rec := doMuxJSON(t, mux1, http.MethodGet, hiddenPath, "", nil)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("unpublished %s status = %d, want 404", hiddenPath, rec.Code)
		}
		assertPublicProfileHeaders(t, hiddenPath, rec.Header())
	}

	// Re-publishing App 1 picks up fresh DB value (750) instead of stale pre-unpublish cache (500).
	if rec := doMuxJSON(t, mux1, http.MethodPut, "/api/tokenpulse/me/page", token1, page); rec.Code != http.StatusOK {
		t.Fatalf("app1 republish status = %d, body = %s", rec.Code, rec.Body.String())
	}
	repubRec := doMuxJSON(t, mux1, http.MethodGet, "/u/demo/stats.svg?locale=en&theme=light", "", nil)
	if repubRec.Code != http.StatusOK || !strings.Contains(repubRec.Body.String(), ">750<") {
		t.Fatalf("expected refreshed card after republish (750), got status=%d body=%s", repubRec.Code, repubRec.Body.String())
	}
}

func TestSetupAppDoesNotCleanOldBinaryBeforeServe(t *testing.T) {
	called := make(chan struct{}, 1)
	previous := cleanupOldBinary
	cleanupOldBinary = func() { called <- struct{}{} }
	t.Cleanup(func() { cleanupOldBinary = previous })

	app, err := tests.NewTestApp(mainTemplateDir)
	if err != nil {
		t.Fatalf("NewTestApp: %v", err)
	}
	t.Cleanup(app.Cleanup)
	if err := setupApp(app); err != nil {
		t.Fatalf("setupApp: %v", err)
	}

	select {
	case <-called:
		t.Fatal("cleanup called before OnServe")
	case <-time.After(100 * time.Millisecond):
	}
}

func TestSetupAppCleansOldBinaryOnceOnServe(t *testing.T) {
	called := make(chan struct{}, 2)
	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	previous := cleanupOldBinary
	cleanupOldBinary = func() {
		close(started)
		<-release
		called <- struct{}{}
	}
	t.Cleanup(func() { cleanupOldBinary = previous })
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })

	app, err := tests.NewTestApp(mainTemplateDir)
	if err != nil {
		t.Fatalf("NewTestApp: %v", err)
	}
	t.Cleanup(app.Cleanup)
	t.Cleanup(func() {
		_ = app.OnTerminate().Trigger(&core.TerminateEvent{App: app})
	})
	if err := setupApp(app); err != nil {
		t.Fatalf("setupApp: %v", err)
	}
	r, err := apis.NewRouter(app)
	if err != nil {
		t.Fatalf("NewRouter: %v", err)
	}
	serve := func() error {
		return app.OnServe().Trigger(&core.ServeEvent{App: app, Router: r})
	}

	serveDone := make(chan error, 1)
	go func() { serveDone <- serve() }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("cleanup did not start after OnServe")
	}
	select {
	case err := <-serveDone:
		t.Fatalf("OnServe returned before cleanup completed: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	releaseOnce.Do(func() { close(release) })
	select {
	case err := <-serveDone:
		if err != nil {
			t.Fatalf("first OnServe: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("OnServe did not return after cleanup completed")
	}
	select {
	case <-called:
	case <-time.After(time.Second):
		t.Fatal("cleanup did not finish after OnServe returned")
	}

	if err := serve(); err != nil {
		t.Fatalf("second OnServe: %v", err)
	}
	select {
	case <-called:
		t.Fatal("cleanup called more than once")
	case <-time.After(100 * time.Millisecond):
	}
}

func TestSetupAppDoesNotCleanOldBinaryWhenOnServePreHookFails(t *testing.T) {
	called := make(chan struct{}, 1)
	previous := cleanupOldBinary
	cleanupOldBinary = func() { called <- struct{}{} }
	t.Cleanup(func() { cleanupOldBinary = previous })

	app, err := tests.NewTestApp(mainTemplateDir)
	if err != nil {
		t.Fatalf("NewTestApp: %v", err)
	}
	t.Cleanup(app.Cleanup)
	app.OnServe().BindFunc(func(*core.ServeEvent) error {
		return errors.New("serve setup failed")
	})
	if err := setupApp(app); err != nil {
		t.Fatalf("setupApp: %v", err)
	}

	err = app.OnServe().Trigger(&core.ServeEvent{App: app})
	if err == nil {
		t.Fatal("OnServe succeeded, want pre-hook error")
	}
	select {
	case <-called:
		t.Fatal("cleanup called after failed OnServe pre-hook")
	case <-time.After(100 * time.Millisecond):
	}
}

func TestSetupAppDoesNotCleanOldBinaryWhenOnServePostHookFails(t *testing.T) {
	called := make(chan struct{}, 1)
	previous := cleanupOldBinary
	cleanupOldBinary = func() { called <- struct{}{} }
	t.Cleanup(func() { cleanupOldBinary = previous })

	app, err := tests.NewTestApp(mainTemplateDir)
	if err != nil {
		t.Fatalf("NewTestApp: %v", err)
	}
	t.Cleanup(app.Cleanup)
	t.Cleanup(func() {
		_ = app.OnTerminate().Trigger(&core.TerminateEvent{App: app})
	})
	if err := setupApp(app); err != nil {
		t.Fatalf("setupApp: %v", err)
	}
	r, err := apis.NewRouter(app)
	if err != nil {
		t.Fatalf("NewRouter: %v", err)
	}
	app.OnServe().BindFunc(func(*core.ServeEvent) error {
		return errors.New("serve post-hook failed")
	})

	err = app.OnServe().Trigger(&core.ServeEvent{App: app, Router: r})
	if err == nil {
		t.Fatal("OnServe succeeded, want post-hook error")
	}
	select {
	case <-called:
		t.Fatal("cleanup called after failed OnServe post-hook")
	case <-time.After(100 * time.Millisecond):
	}
}
