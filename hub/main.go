package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/TJRedwolf/tokenpulse/hub/api"
	"github.com/TJRedwolf/tokenpulse/hub/migrations"
	"github.com/TJRedwolf/tokenpulse/hub/pricing"
	"github.com/TJRedwolf/tokenpulse/hub/updates"
	"github.com/pocketbase/pocketbase"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
)

var version = "dev"

func main() {
	updates.WaitForPreviousProcess()
	updates.CleanupOldBinary()

	app := pocketbase.New()
	if err := setupApp(app); err != nil {
		log.Fatal(err)
	}
	if err := app.Start(); err != nil {
		log.Fatal(err)
	}
}

func setupApp(app core.App) error {
	migrations.Register(app)

	pricingSvc := pricing.NewService(app)
	updatesSvc := updates.NewService(version)
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)

	app.OnTerminate().BindFunc(func(e *core.TerminateEvent) error {
		cancel()
		return e.Next()
	})

	app.OnServe().BindFunc(func(se *core.ServeEvent) error {
		pricingSvc.StartSyncLoop(ctx)
		updatesSvc.StartCheckLoop(ctx)

		api.Register(se.Router, pricingSvc, updatesSvc)

		se.Router.GET("/install.sh", func(e *core.RequestEvent) error {
			data, err := readFirstExisting("/scripts/install.sh", "scripts/install.sh")
			if err != nil {
				return e.NotFoundError("install.sh not found.", nil)
			}
			return e.Blob(http.StatusOK, "text/x-shellscript; charset=utf-8", data)
		})

		se.Router.GET("/install.ps1", func(e *core.RequestEvent) error {
			data, err := readFirstExisting("/scripts/install.ps1", "scripts/install.ps1")
			if err != nil {
				return e.NotFoundError("install.ps1 not found.", nil)
			}
			return e.Blob(http.StatusOK, "text/plain; charset=utf-8", data)
		})

		se.Router.GET("/downloads/{file}", func(e *core.RequestEvent) error {
			name := e.Request.PathValue("file")
			if name == "" || name == "." || name == ".." || filepath.Base(name) != name || strings.ContainsAny(name, `/\`) {
				return e.NotFoundError("file not found.", nil)
			}
			filePath, ok := findFirstExistingFile(filepath.Join("/downloads", name), filepath.Join("downloads", name))
			if !ok {
				return e.NotFoundError("file not found.", nil)
			}
			switch {
			case name == "checksums.txt":
				e.Response.Header().Set("Content-Type", "text/plain; charset=utf-8")
			case strings.HasSuffix(name, ".tar.gz"):
				e.Response.Header().Set("Content-Type", "application/gzip")
			case strings.HasSuffix(name, ".zip"):
				e.Response.Header().Set("Content-Type", "application/zip")
			}
			http.ServeFile(e.Response, e.Request, filePath)
			return nil
		})

		if fsys := webFS(); fsys != nil {
			se.Router.GET("/{path...}", apis.Static(fsys, true))
		}

		return se.Next()
	})

	return nil
}

func findFirstExistingFile(paths ...string) (string, bool) {
	for _, p := range paths {
		info, err := os.Stat(p)
		if err == nil && !info.IsDir() {
			return p, true
		}
	}
	return "", false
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
