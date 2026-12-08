package api

import (
	"github.com/TJRedwolf/tokenpulse/hub/auth"
	"github.com/TJRedwolf/tokenpulse/hub/pricing"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/router"
)

// Register mounts all TokenPulse agent and web API endpoints on the PocketBase router.
func Register(r *router.Router[*core.RequestEvent], pricingSvc *pricing.Service) {
	// Agent endpoints authenticated via per-device Bearer token.
	agentGroup := r.Group("/api/tokenpulse")
	agentGroup.Bind(auth.RequireDeviceToken())
	agentGroup.POST("/heartbeat", handleHeartbeat)
	agentGroup.POST("/ingest", handleIngest(pricingSvc))

	// Web dashboard endpoints authenticated via PocketBase user auth.
	webGroup := r.Group("/api/tokenpulse")
	webGroup.Bind(apis.RequireAuth())
	webGroup.GET("/analytics", handleAnalytics(pricingSvc))
	webGroup.GET("/devices", handleListDevices)
	webGroup.POST("/devices", handleCreateDevice)
	webGroup.PATCH("/devices/{id}", handleUpdateDevice)
	webGroup.DELETE("/devices/{id}", handleDeleteDevice)
	webGroup.GET("/pricing", handleListPricing(pricingSvc))
	webGroup.PUT("/pricing", handleUpdatePricing(pricingSvc))
}
