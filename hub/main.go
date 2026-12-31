package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/TJRedwolf/tokenpulse/hub/api"
	"github.com/TJRedwolf/tokenpulse/hub/fx"
	"github.com/TJRedwolf/tokenpulse/hub/migrations"
	"github.com/TJRedwolf/tokenpulse/hub/pricing"
	"github.com/TJRedwolf/tokenpulse/hub/updates"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/pocketbase"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/router"
)

var version = "dev"

var cleanupOldBinary = updates.CleanupOldBinary

func main() {
	if len(os.Args) >= 2 && os.Args[1] == "healthcheck" {
		os.Exit(runHealthcheck(os.Args[2:]))
	}

	updates.WaitForPreviousProcess()

	app := pocketbase.New()
	if err := setupApp(app); err != nil {
		log.Fatal(err)
	}
	if err := app.Start(); err != nil {
		log.Fatal(err)
	}
}

func runHealthcheck(args []string) int {
	targetURL := "http://127.0.0.1:8090/api/health"
	for i := 0; i < len(args); i++ {
		if args[i] == "--url" && i+1 < len(args) {
			targetURL = strings.TrimSpace(args[i+1])
			i++
		} else if strings.HasPrefix(args[i], "--url=") {
			targetURL = strings.TrimSpace(strings.TrimPrefix(args[i], "--url="))
		}
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(targetURL)
	if err != nil {
		return 1
	}
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		return 0
	}
	return 1
}

func setupApp(app core.App) error {
	migrations.Register(app)
	var cleanupOldBinaryOnce sync.Once

	pricingSvc := pricing.NewService(app)
	updatesSvc := updates.NewService(version)
	fxSvc := fx.NewService()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)

	var (
		bgWaitMu      sync.Mutex
		waitRetention func()
		waitNotify    func()
	)

	app.OnTerminate().BindFunc(func(e *core.TerminateEvent) error {
		cancel()
		bgWaitMu.Lock()
		wr := waitRetention
		wn := waitNotify
		bgWaitMu.Unlock()

		done := make(chan struct{})
		go func() {
			defer close(done)
			pricingSvc.WaitSyncLoop()
			if wr != nil {
				wr()
			}
			if wn != nil {
				wn()
			}
		}()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			app.Logger().Warn("timed out waiting for background loops to stop")
		}
		return e.Next()
	})

	app.OnServe().BindFunc(func(se *core.ServeEvent) error {
		pricingSvc.SetOnPricingChanged(func() {
			api.InvalidateProfileCachesApp(app)
		})
		pricingSvc.StartSyncLoop(ctx)
		updatesSvc.StartCheckLoop(ctx)
		fxSvc.StartSyncLoop(ctx)
		wr := migrations.StartRetentionLoop(ctx, app, pricingSvc)
		wn := api.StartNotificationLoop(ctx, app, pricingSvc)
		bgWaitMu.Lock()
		waitRetention = wr
		waitNotify = wn
		bgWaitMu.Unlock()

		api.Register(se.Router, pricingSvc, updatesSvc, fxSvc)

		registerDownloadAndScriptRoutes(
			se.Router,
			updatesSvc.CurrentVersion,
			[]string{"/scripts", "scripts"},
			[]string{"/downloads", "downloads"},
		)

		if fsys := webFS(); fsys != nil {
			registerSPAStaticRoutes(se.Router, fsys)
		}

		if err := se.Next(); err != nil {
			return err
		}

		cleanupOldBinaryOnce.Do(func() {
			cleanupOldBinary()
		})
		return nil
	})

	return nil
}

var inlineScriptRE = regexp.MustCompile(`(?is)<script([^>]*)>(.*?)</script>`)

// buildAppCSP builds a strict CSP for the embedded SPA, hashing inline scripts in index.html
// (such as the early theme initializer) so no unsafe-inline script allowance is needed.
func buildAppCSP(fsys fs.FS) string {
	scriptSrc := []string{"'self'"}
	if data, err := fs.ReadFile(fsys, "index.html"); err == nil {
		for _, match := range inlineScriptRE.FindAllSubmatch(data, -1) {
			if strings.Contains(strings.ToLower(string(match[1])), "src=") {
				continue
			}
			sum := sha256.Sum256(match[2])
			scriptSrc = append(scriptSrc, "'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'")
		}
	}
	return "default-src 'self'; script-src " + strings.Join(scriptSrc, " ") +
		"; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data:" +
		"; connect-src 'self'; worker-src 'self' blob:; object-src 'none'; base-uri 'none'" +
		"; form-action 'self'; frame-ancestors 'self'"
}

// registerSPAStaticRoutes serves the embedded SPA with CSP, referrer policy, and cache headers.
func registerSPAStaticRoutes(r *router.Router[*core.RequestEvent], fsys fs.FS) {
	staticHandler := apis.Static(fsys, true)
	csp := buildAppCSP(fsys)
	r.GET("/{path...}", func(e *core.RequestEvent) error {
		headers := e.Response.Header()
		headers.Set("Content-Security-Policy", csp)
		headers.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		if strings.HasPrefix(e.Request.URL.Path, "/assets/") {
			headers.Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			headers.Set("Cache-Control", "no-cache")
		}
		return staticHandler(e)
	}).Bind(apis.GzipWithConfig(apis.GzipConfig{MinLength: 1024}))
}

func setNoCacheHeaders(h http.Header) {
	h.Set("Cache-Control", "no-store, no-cache, must-revalidate")
	h.Set("CDN-Cache-Control", "no-store")
	h.Set("Cloudflare-CDN-Cache-Control", "no-store")
	h.Set("Pragma", "no-cache")
}

func registerDownloadAndScriptRoutes(
	r *router.Router[*core.RequestEvent],
	currentVersionFn func() string,
	scriptsDirs []string,
	downloadsDirs []string,
) {
	dlLimit := api.RateLimitByIP("tp_rl_downloads", 5, 30)

	r.GET("/install.sh", func(e *core.RequestEvent) error {
		setNoCacheHeaders(e.Response.Header())
		paths := make([]string, 0, len(scriptsDirs))
		for _, dir := range scriptsDirs {
			paths = append(paths, filepath.Join(dir, "install.sh"))
		}
		data, err := readFirstExisting(paths...)
		if err != nil {
			return e.NotFoundError("install.sh not found.", nil)
		}
		return e.Blob(http.StatusOK, "text/x-shellscript; charset=utf-8", data)
	}).Bind(dlLimit)

	r.GET("/install.ps1", func(e *core.RequestEvent) error {
		setNoCacheHeaders(e.Response.Header())
		paths := make([]string, 0, len(scriptsDirs))
		for _, dir := range scriptsDirs {
			paths = append(paths, filepath.Join(dir, "install.ps1"))
		}
		data, err := readFirstExisting(paths...)
		if err != nil {
			return e.NotFoundError("install.ps1 not found.", nil)
		}
		return e.Blob(http.StatusOK, "text/plain; charset=utf-8", data)
	}).Bind(dlLimit)

	r.GET("/downloads/{file}", func(e *core.RequestEvent) error {
		return serveDownloadFile(e, e.Request.PathValue("file"), downloadsDirs)
	}).Bind(dlLimit)

	r.GET("/downloads/{version}/{file}", func(e *core.RequestEvent) error {
		setNoCacheHeaders(e.Response.Header())
		e.Response.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
		reqVer := protocol.NormalizeVersion(e.Request.PathValue("version"))
		curVer := ""
		if currentVersionFn != nil {
			curVer = protocol.NormalizeVersion(currentVersionFn())
		}
		if reqVer == "" || curVer == "" || reqVer != curVer {
			return e.NotFoundError("file not found.", nil)
		}
		return serveDownloadFile(e, e.Request.PathValue("file"), downloadsDirs)
	}).Bind(dlLimit)

	r.GET("/downloads/{path...}", func(e *core.RequestEvent) error {
		setNoCacheHeaders(e.Response.Header())
		e.Response.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
		return e.NotFoundError("file not found.", nil)
	})
}

var downloadArchiveRE = regexp.MustCompile(`^tokenpulse-[a-z0-9._-]+\.(tar\.gz|zip)$`)

func isAllowedDownloadFile(name string) bool {
	return name == "checksums.txt" || downloadArchiveRE.MatchString(name)
}

func serveDownloadFile(e *core.RequestEvent, name string, dirs []string) error {
	h := e.Response.Header()
	setNoCacheHeaders(h)
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	if name == "" || name == "." || name == ".." || filepath.Base(name) != name || strings.ContainsAny(name, `/\`) || !isAllowedDownloadFile(name) {
		return e.NotFoundError("file not found.", nil)
	}
	f, err := openFirstFileInRoots(name, dirs)
	if err != nil {
		return e.NotFoundError("file not found.", nil)
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil || info.IsDir() {
		return e.NotFoundError("file not found.", nil)
	}

	switch {
	case name == "checksums.txt":
		h.Set("Content-Type", "text/plain; charset=utf-8")
	case strings.HasSuffix(name, ".tar.gz"):
		h.Set("Content-Type", "application/gzip")
		h.Set("Content-Disposition", `attachment; filename="`+name+`"`)
	case strings.HasSuffix(name, ".zip"):
		h.Set("Content-Type", "application/zip")
		h.Set("Content-Disposition", `attachment; filename="`+name+`"`)
	}
	// Pass a zero modtime so http.ServeContent omits Last-Modified and prevents heuristic proxy caching or stale 304s.
	http.ServeContent(e.Response, e.Request, name, time.Time{}, f)
	return nil
}

func openFirstFileInRoots(name string, dirs []string) (*os.File, error) {
	var lastErr error = os.ErrNotExist
	for _, dir := range dirs {
		root, err := os.OpenRoot(dir)
		if err != nil {
			lastErr = err
			continue
		}
		f, err := root.Open(name)
		_ = root.Close()
		if err != nil {
			lastErr = err
			continue
		}
		info, statErr := f.Stat()
		if statErr != nil || info.IsDir() {
			_ = f.Close()
			lastErr = os.ErrNotExist
			continue
		}
		return f, nil
	}
	return nil, lastErr
}

func readFirstExisting(paths ...string) ([]byte, error) {
	var lastErr error
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err == nil {
			return data, nil
		}
		lastErr = err
	}
	return nil, lastErr
}
