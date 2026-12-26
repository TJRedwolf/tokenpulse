package api

import (
	"net/http"
	"os"

	"github.com/TJRedwolf/tokenpulse/hub/auth"
	"github.com/TJRedwolf/tokenpulse/hub/fx"
	"github.com/TJRedwolf/tokenpulse/hub/notify"
	"github.com/TJRedwolf/tokenpulse/hub/pricing"
	"github.com/TJRedwolf/tokenpulse/hub/updates"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/hook"
	"github.com/pocketbase/pocketbase/tools/router"
)

const (
	bodyLimitSmall  int64 = 64 << 10 // 64 KiB
	bodyLimitIngest int64 = 4 << 20  // 4 MiB
)

// Register mounts all TokenPulse agent and web API endpoints on the PocketBase router.
func Register(r *router.Router[*core.RequestEvent], pricingSvc *pricing.Service, updatesSvc *updates.Service, fxServices ...*fx.Service) {
	var fxSvc *fx.Service
	if len(fxServices) > 0 {
		fxSvc = fxServices[0]
	}

	// Public runtime capability flags for the Web UI.
	r.GET("/api/tokenpulse/public-config", func(e *core.RequestEvent) error {
		e.Response.Header().Set("Cache-Control", "no-store")
		hubVersion := ""
		if updatesSvc != nil {
			hubVersion = updatesSvc.CurrentVersion()
		}
		payload := map[string]any{
			"public_readonly":     auth.IsPublicReadOnly(),
			"hub_version":         hubVersion,
			"versioned_downloads": true,
		}
		if fxSvc != nil {
			snap := fxSvc.Snapshot(os.Getenv("TOKENPULSE_FX_RATES"))
			payload["fx_sync_enabled"] = snap.SyncEnabled
			if len(snap.Rates) > 0 {
				payload["fx_rates"] = snap.Rates
			}
			if len(snap.Sources) > 0 {
				payload["fx_sources"] = snap.Sources
			}
			if snap.UpdatedAt != "" {
				payload["fx_updated_at"] = snap.UpdatedAt
			}
		} else if fxRates := parseFXRatesEnv(os.Getenv("TOKENPULSE_FX_RATES")); len(fxRates) > 0 {
			payload["fx_rates"] = fxRates
			sources := make(map[string]string, len(fxRates))
			for code := range fxRates {
				sources[code] = "env"
			}
			payload["fx_sources"] = sources
		}
		return e.JSON(http.StatusOK, payload)
	}).Bind(RateLimitByIP("tp_rl_public_cfg", 10, 60))

	gzipResp := apis.GzipWithConfig(apis.GzipConfig{MinLength: 1024})

	pageLimit := RateLimitByIP("tp_rl_public_page", 2, 20)
	publicProfileHandler := handlePublicProfile(pricingSvc)
	r.GET("/u", publicProfileHandler).Bind(pageLimit, gzipResp)
	r.GET("/u/{$}", publicProfileHandler).Bind(pageLimit, gzipResp)
	r.GET("/u/{username}", publicProfileHandler).Bind(pageLimit, gzipResp)
	r.GET("/u/{username}/{card...}", publicProfileHandler).Bind(pageLimit, gzipResp)

	noStoreHeaders := func(id string) *hook.Handler[*core.RequestEvent] {
		return &hook.Handler[*core.RequestEvent]{
			Id: id,
			Func: func(e *core.RequestEvent) error {
				h := e.Response.Header()
				if h.Get("Cache-Control") == "" {
					h.Set("Cache-Control", "no-store")
				}
				ensureVaryHeader(h, "Authorization")
				return e.Next()
			},
		}
	}

	// Agent endpoints authenticated via per-device Bearer token.
	agentGroup := r.Group("/api/tokenpulse")
	agentGroup.Bind(RateLimitByIP("tp_rl_agent_ip", 30, 120))
	agentGroup.Bind(auth.RequireDeviceToken())
	agentGroup.POST("/heartbeat", handleHeartbeat(updatesSvc)).
		Bind(apis.BodyLimit(bodyLimitSmall)).
		Bind(rateLimitByDevice("tp_rl_heartbeat", 2, 30))
	agentGroup.POST("/ingest", handleIngest(pricingSvc)).
		Bind(apis.BodyLimit(bodyLimitIngest)).
		Bind(rateLimitByDevice("tp_rl_ingest", 10, 60))

	// Read-only dashboard endpoints (authenticated users, or guests when TOKENPULSE_PUBLIC_READONLY=true).
	readGroup := r.Group("/api/tokenpulse")
	readGroup.Bind(noStoreHeaders("tp_headers_read"))
	readGroup.Bind(auth.RequireAuthOrPublicReadOnly())
	readGroup.Bind(rateLimitGuestByIP("tp_rl_guest_read", 2, 20))
	readGroup.Bind(gzipResp)
	readGroup.GET("/analytics", handleAnalytics(pricingSvc, updatesSvc)).
		Bind(rateLimitByUser("tp_rl_analytics_user", 10, 30))
	readGroup.GET("/analytics/export", handleAnalyticsExport(pricingSvc, updatesSvc)).
		Bind(rateLimitByUser("tp_rl_analytics_export_user", 1, 5))
	readGroup.GET("/pricing", handleListPricing(pricingSvc))
	readGroup.GET("/updates", handleGetUpdates(updatesSvc))

	// Authenticated management endpoints (always require PocketBase user auth).
	webGroup := r.Group("/api/tokenpulse")
	webGroup.Bind(noStoreHeaders("tp_headers_web"))
	webGroup.Bind(apis.RequireAuth())
	webGroup.Bind(apis.BodyLimit(bodyLimitSmall))
	webGroup.GET("/me", handleGetProfile)
	webGroup.PATCH("/me", handleUpdateProfile)
	webGroup.GET("/me/page", handleProfilePageSettings).Bind(apis.RequireAuth("users"))
	webGroup.PUT("/me/page", handleProfilePageSettings).
		Bind(apis.RequireAuth("users")).
		Bind(rateLimitMiddleware("tp_rl_profile_page_put", 2, 15, func(event *core.RequestEvent) (string, bool) {
			if event.Auth == nil {
				return "", false
			}
			return event.Auth.Id, true
		}))
	webGroup.DELETE("/me/page", handleProfilePageSettings).Bind(apis.RequireAuth("users"))
	webGroup.GET("/me/card.svg", handleProfileCard(pricingSvc)).
		Bind(apis.RequireAuth("users")).
		Bind(rateLimitMiddleware("tp_rl_profile_card", 15, 50, func(event *core.RequestEvent) (string, bool) {
			return event.Auth.Id, true
		}))
	webGroup.GET("/devices", handleListDevices(updatesSvc))
	webGroup.GET("/devices/{id}/health", handleDeviceHealth)
	webGroup.POST("/devices", handleCreateDevice).
		Bind(rateLimitByUser("tp_rl_devices_create", 2, 10))
	webGroup.PATCH("/devices/{id}", handleUpdateDevice(updatesSvc))
	webGroup.DELETE("/devices/{id}", handleDeleteDevice).
		BindFunc(invalidateProfileCacheAfterDeviceDelete).
		BindFunc(invalidateAnalyticsFilterCacheAfterDeviceDelete)
	webGroup.POST("/devices/{id}/rotate-token", handleRotateDeviceToken)
	webGroup.POST("/devices/{id}/update", handleTriggerDeviceUpdate(updatesSvc))
	webGroup.PUT("/pricing", handleUpdatePricing(pricingSvc))
	webGroup.POST("/pricing/sync", handleSyncPricing(pricingSvc))
	webGroup.DELETE("/pricing", handleResetPricing(pricingSvc))
	webGroup.DELETE("/pricing/{model}", handleResetPricing(pricingSvc))
	webGroup.POST("/fx/sync", handleSyncFX(fxSvc)).Bind(rateLimitMiddleware("tp_rl_fx_sync", 0.2, 3, func(event *core.RequestEvent) (string, bool) {
		if event.Auth == nil {
			return "", false
		}
		return event.Auth.Id, true
	}))
	webGroup.POST("/updates/check", handleCheckUpdates(updatesSvc))
	webGroup.POST("/updates/hub", handleTriggerHubUpdate(updatesSvc))
	webGroup.POST("/updates/agents", handleTriggerAgentsUpdate(updatesSvc))

	// Notification channels, budget alerts, and scheduled reports (users only).
	notifySender := notify.NewSender(notify.AllowPrivateFromEnv())
	notifySendLimit := rateLimitMiddleware("tp_rl_notify_send", 0.1, 1, func(event *core.RequestEvent) (string, bool) {
		if event.Auth == nil {
			return "", false
		}
		return event.Auth.Id, true
	})
	notifyGroup := webGroup.Group("/notify")
	notifyGroup.Bind(apis.RequireAuth("users"))
	notifyGroup.GET("/channels", handleListNotificationChannels)
	notifyGroup.POST("/channels", handleCreateNotificationChannel)
	notifyGroup.PATCH("/channels/{id}", handleUpdateNotificationChannel)
	notifyGroup.DELETE("/channels/{id}", handleDeleteNotificationChannel)
	notifyGroup.POST("/channels/{id}/test", handleTestNotificationChannel(notifySender)).Bind(notifySendLimit)
	notifyGroup.GET("/budgets", handleListBudgets)
	notifyGroup.POST("/budgets", handleCreateBudget)
	notifyGroup.GET("/budgets/status", handleBudgetStatus(pricingSvc)).
		Bind(rateLimitByUser("tp_rl_budgets_status", 2, 10))
	notifyGroup.PATCH("/budgets/{id}", handleUpdateBudget)
	notifyGroup.DELETE("/budgets/{id}", handleDeleteBudget)
	notifyGroup.GET("/reports", handleListReportSchedules)
	notifyGroup.POST("/reports", handleCreateReportSchedule)
	notifyGroup.PATCH("/reports/{id}", handleUpdateReportSchedule)
	notifyGroup.DELETE("/reports/{id}", handleDeleteReportSchedule)
	notifyGroup.POST("/reports/{id}/send", handleSendReportNow(pricingSvc, notifySender)).Bind(notifySendLimit)
	notifyGroup.GET("/device-alerts", handleListDeviceAlerts)
	notifyGroup.POST("/device-alerts", handleCreateDeviceAlert)
	notifyGroup.PATCH("/device-alerts/{id}", handleUpdateDeviceAlert)
	notifyGroup.DELETE("/device-alerts/{id}", handleDeleteDeviceAlert)
}

func handleSyncFX(fxSvc *fx.Service) func(*core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		if fxSvc == nil || !fxSvc.SyncEnabled() {
			return e.BadRequestError("FX rate synchronization is disabled on this Hub.", nil)
		}
		if err := fxSvc.SyncNow(e.Request.Context()); err != nil {
			return e.JSON(http.StatusBadGateway, map[string]any{
				"message": "Failed to fetch live exchange rates from upstream.",
			})
		}
		snap := fxSvc.Snapshot(os.Getenv("TOKENPULSE_FX_RATES"))
		return e.JSON(http.StatusOK, snap)
	}
}

func parseFXRatesEnv(raw string) map[string]float64 {
	return fx.ParseEnvRates(raw)
}
