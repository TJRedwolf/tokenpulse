package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/TJRedwolf/tokenpulse/hub/api"
	"github.com/TJRedwolf/tokenpulse/hub/migrations"
	"github.com/TJRedwolf/tokenpulse/hub/pricing"
	"github.com/pocketbase/pocketbase"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
)

func main() {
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
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)

	app.OnTerminate().BindFunc(func(e *core.TerminateEvent) error {
		cancel()
		return e.Next()
	})

	app.OnServe().BindFunc(func(se *core.ServeEvent) error {
		pricingSvc.StartSyncLoop(ctx)

		api.Register(se.Router, pricingSvc)

		se.Router.GET("/install.sh", func(e *core.RequestEvent) error {
			data, err := os.ReadFile("scripts/install.sh")
			if err != nil {
				return e.NotFoundError("install.sh not found.", nil)
			}
			return e.Blob(http.StatusOK, "text/x-shellscript; charset=utf-8", data)
		})

		if fsys := webFS(); fsys != nil {
			se.Router.GET("/{path...}", apis.Static(fsys, true))
		}

		return se.Next()
	})

	return nil
}
