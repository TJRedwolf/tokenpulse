package api

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/TJRedwolf/tokenpulse/hub/auth"
	"github.com/TJRedwolf/tokenpulse/hub/pricing"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/pocketbase/core"
)

func handleHeartbeat(e *core.RequestEvent) error {
	device := auth.DeviceFromEvent(e)
	if device == nil {
		return e.UnauthorizedError("Missing device context.", nil)
	}

	var req protocol.HeartbeatRequest
	if err := e.BindBody(&req); err != nil {
		return e.BadRequestError("Invalid heartbeat payload.", err)
	}

	now := time.Now().UTC()
	device.Set("last_seen", now)
	device.Set("offline", req.Offline)
	if strings.TrimSpace(req.OS) != "" {
		device.Set("os", strings.TrimSpace(req.OS))
	}
	if strings.TrimSpace(req.Arch) != "" {
		device.Set("arch", strings.TrimSpace(req.Arch))
	}
	if strings.TrimSpace(req.AgentVersion) != "" {
		device.Set("agent_version", strings.TrimSpace(req.AgentVersion))
	}
	if req.ActiveTools != nil {
		device.Set("active_tools", req.ActiveTools)
	}
	// Never overwrite user-customized device name.

	if err := e.App.Save(device); err != nil {
		return e.InternalServerError("Failed to update device heartbeat.", err)
	}

	return e.JSON(http.StatusOK, protocol.HeartbeatResponse{
		OK:         true,
		ServerTime: now,
	})
}

func handleIngest(pricingSvc *pricing.Service) func(*core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		device := auth.DeviceFromEvent(e)
		if device == nil {
			return e.UnauthorizedError("Missing device context.", nil)
		}

		var req protocol.IngestBatchRequest
		if err := e.BindBody(&req); err != nil {
			return e.BadRequestError("Invalid ingest payload.", err)
		}

		col, err := e.App.FindCollectionByNameOrId("usage_records")
		if err != nil {
			return e.InternalServerError("usage_records collection not found.", err)
		}

		ownerID := device.GetString("owner")
		resp := protocol.IngestBatchResponse{}

		for i, item := range req.Records {
			if err := protocol.ValidateUsageRecord(item); err != nil {
				resp.Rejected++
				if len(resp.Errors) < 20 {
					resp.Errors = append(resp.Errors, fmt.Sprintf("record[%d]: %v", i, err))
				}
				continue
			}

			existing, err := e.App.FindFirstRecordByData("usage_records", "dedup_key", item.DedupKey)
			if err == nil && existing != nil {
				resp.Duplicates++
				continue
			}

			costUSD := 0.0
			if item.CostUSD != nil {
				costUSD = *item.CostUSD
			} else if pricingSvc != nil {
				costUSD = pricingSvc.CalculateCost(
					item.Model,
					item.InputTokens,
					item.OutputTokens,
					item.CacheReadTokens,
					item.CacheWriteTokens,
				)
			}

			rec := core.NewRecord(col)
			rec.Set("dedup_key", item.DedupKey)
			rec.Set("device", device.Id)
			rec.Set("owner", ownerID)
			rec.Set("tool", strings.TrimSpace(item.Tool))
			rec.Set("model", strings.TrimSpace(item.Model))
			rec.Set("input_tokens", item.InputTokens)
			rec.Set("output_tokens", item.OutputTokens)
			rec.Set("cache_read_tokens", item.CacheReadTokens)
			rec.Set("cache_write_tokens", item.CacheWriteTokens)
			rec.Set("project_hash", item.ProjectHash)
			rec.Set("session_hash", item.SessionHash)
			rec.Set("cost_usd", costUSD)
			rec.Set("recorded_at", item.RecordedAt.UTC())

			if err := e.App.Save(rec); err != nil {
				if isUniqueConstraintErr(err) {
					resp.Duplicates++
					continue
				}
				resp.Rejected++
				if len(resp.Errors) < 20 {
					resp.Errors = append(resp.Errors, fmt.Sprintf("record[%d]: save failed: %v", i, err))
				}
				continue
			}

			resp.Accepted++
		}

		// Touch device last_seen on successful ingest if it has no recent heartbeat.
		if resp.Accepted > 0 {
			device.Set("last_seen", time.Now().UTC())
			device.Set("offline", false)
			_ = e.App.Save(device)
		}

		return e.JSON(http.StatusOK, resp)
	}
}

func isUniqueConstraintErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique")
}
