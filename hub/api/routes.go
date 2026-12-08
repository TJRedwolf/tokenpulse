package api

import (
	"net/http"

	"github.com/TJRedwolf/tokenpulse/hub/auth"
	"github.com/TJRedwolf/tokenpulse/hub/pricing"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/router"
)

// Register mounts all TokenPulse agent and web API endpoints on the PocketBase router.
func Register(r *router.Router[*core.RequestEvent], pricingSvc *pricing.Service) {
	// Public runtime capability flags for the Web UI.
	r.GET("/api/tokenpulse/public-config", func(e *core.RequestEvent) error {
		return e.JSON(http.StatusOK, map[string]bool{
			"public_readonly": auth.IsPublicReadOnly(),
		})
	})

	// Agent endpoints authenticated via per-device Bearer token.
	agentGroup := r.Group("/api/tokenpulse")
	agentGroup.Bind(auth.RequireDeviceToken())
	agentGroup.POST("/heartbeat", handleHeartbeat)
	agentGroup.POST("/ingest", handleIngest(pricingSvc))

	// Read-only dashboard endpoints (authenticated users, or guests when TOKENPULSE_PUBLIC_READONLY=true).
	readGroup := r.Group("/api/tokenpulse")
	readGroup.Bind(auth.RequireAuthOrPublicReadOnly())
	readGroup.GET("/analytics", handleAnalytics(pricingSvc))
	readGroup.GET("/pricing", handleListPricing(pricingSvc))

	// Authenticated management endpoints (always require PocketBase user auth).
	webGroup := r.Group("/api/tokenpulse")
	webGroup.Bind(apis.RequireAuth())
	webGroup.GET("/devices", handleListDevices)
	webGroup.POST("/devices", handleCreateDevice)
	webGroup.PATCH("/devices/{id}", handleUpdateDevice)
	webGroup.DELETE("/devices/{id}", handleDeleteDevice)
	webGroup.PUT("/pricing", handleUpdatePricing(pricingSvc))
}
