package api

import (
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/TJRedwolf/tokenpulse/hub/auth"
	"github.com/TJRedwolf/tokenpulse/hub/pricing"
	"github.com/TJRedwolf/tokenpulse/hub/updates"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/pocketbase/core"
)

func handleHeartbeat(updatesSvc *updates.Service) func(*core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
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
		if dm := strings.TrimSpace(req.DeployMode); dm != "" {
			device.Set("deploy_mode", dm)
		}
		if req.CanSelfUpdate != nil {
			device.Set("can_self_update", *req.CanSelfUpdate)
		}
		// Never overwrite user-customized device name.

		desired := strings.TrimSpace(device.GetString("desired_version"))
		if desired != "" {
			normDesired := protocol.NormalizeVersion(desired)
			if strings.TrimSpace(req.AgentVersion) != "" && protocol.NormalizeVersion(req.AgentVersion) == normDesired {
				device.Set("update_status", protocol.UpdateStatusSucceeded)
				device.Set("update_error", "")
				device.Set("desired_version", "")
				desired = ""
			} else if status := strings.TrimSpace(req.UpdateStatus); status != "" {
				reqTarget := protocol.NormalizeVersion(req.UpdateTargetVersion)
				if reqTarget == "" || reqTarget == normDesired {
					switch status {
					case protocol.UpdateStatusDownloading, protocol.UpdateStatusApplying:
						device.Set("update_status", status)
						device.Set("update_error", "")
					case protocol.UpdateStatusFailed:
						device.Set("update_status", protocol.UpdateStatusFailed)
						device.Set("update_error", strings.TrimSpace(req.UpdateError))
						device.Set("desired_version", "")
						desired = ""
					}
				}
			}
		}

		if err := e.App.Save(device); err != nil {
			return e.InternalServerError("Failed to update device heartbeat.", err)
		}

		resp := protocol.HeartbeatResponse{
			OK:         true,
			ServerTime: now,
		}
		curStatus := device.GetString("update_status")
		if desired != "" &&
			device.GetString("deploy_mode") == protocol.DeployModeBinary &&
			curStatus != protocol.UpdateStatusDownloading &&
			curStatus != protocol.UpdateStatusApplying &&
			updatesSvc != nil {
			hubBaseURL := resolveHubBaseURL(e)
			if cmd, err := updatesSvc.ResolveAgentDownload(hubBaseURL, desired, device.GetString("os"), device.GetString("arch")); err == nil {
				resp.UpdateCommand = cmd
			}
		}

		return e.JSON(http.StatusOK, resp)
	}
}

func resolveHubBaseURL(e *core.RequestEvent) string {
	if u := strings.TrimSpace(os.Getenv("TOKENPULSE_PUBLIC_URL")); u != "" {
		return strings.TrimRight(u, "/")
	}
	scheme := "http"
	if proto := strings.TrimSpace(e.Request.Header.Get("X-Forwarded-Proto")); proto != "" {
		scheme = strings.TrimSpace(strings.Split(proto, ",")[0])
	} else if e.Request.TLS != nil {
		scheme = "https"
	}
	host := strings.TrimSpace(e.Request.Host)
	if host == "" {
		return ""
	}
	return scheme + "://" + host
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
