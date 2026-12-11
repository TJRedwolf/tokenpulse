package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/TJRedwolf/tokenpulse/hub/auth"
	"github.com/TJRedwolf/tokenpulse/hub/pricing"
	"github.com/TJRedwolf/tokenpulse/hub/updates"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/security"
)

const (
	maxIngestBatchSize      = 1000
	maxHeartbeatShortLen    = 32
	maxHeartbeatVersionLen  = 64
	maxHeartbeatErrorLen    = 512
	maxHeartbeatActiveTools = 64
)

func clampUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || s == "" {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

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
		setClauses := []string{
			"last_seen = {:last_seen}",
			"offline = {:offline}",
		}
		params := dbx.Params{
			"id":        device.Id,
			"last_seen": now.Format(sqliteTimeLayout),
			"offline":   req.Offline,
		}

		osVal := device.GetString("os")
		if v := clampUTF8Bytes(strings.TrimSpace(req.OS), maxHeartbeatShortLen); v != "" {
			osVal = v
			setClauses = append(setClauses, "os = {:os}")
			params["os"] = v
		}
		archVal := device.GetString("arch")
		if v := clampUTF8Bytes(strings.TrimSpace(req.Arch), maxHeartbeatShortLen); v != "" {
			archVal = v
			setClauses = append(setClauses, "arch = {:arch}")
			params["arch"] = v
		}
		prevAgentVer := strings.TrimSpace(device.GetString("agent_version"))
		reqAgentVer := clampUTF8Bytes(strings.TrimSpace(req.AgentVersion), maxHeartbeatVersionLen)
		if reqAgentVer != "" {
			setClauses = append(setClauses, "agent_version = {:agent_version}")
			params["agent_version"] = reqAgentVer
		}
		if req.ActiveTools != nil {
			n := len(req.ActiveTools)
			if n > maxHeartbeatActiveTools {
				n = maxHeartbeatActiveTools
			}
			tools := make([]string, 0, n)
			for i := 0; i < n; i++ {
				if trimmed := clampUTF8Bytes(strings.TrimSpace(req.ActiveTools[i]), maxHeartbeatShortLen); trimmed != "" {
					tools = append(tools, trimmed)
				}
			}
			toolsJSON, err := json.Marshal(tools)
			if err != nil {
				return e.BadRequestError("Invalid active_tools payload.", err)
			}
			setClauses = append(setClauses, "active_tools = {:active_tools}")
			params["active_tools"] = string(toolsJSON)
		}
		dm := device.GetString("deploy_mode")
		if v := clampUTF8Bytes(strings.TrimSpace(req.DeployMode), maxHeartbeatShortLen); v != "" {
			dm = v
			setClauses = append(setClauses, "deploy_mode = {:deploy_mode}")
			params["deploy_mode"] = v
		}
		canSelfUpdate := device.GetBool("can_self_update")
		if req.CanSelfUpdate != nil {
			canSelfUpdate = *req.CanSelfUpdate
			setClauses = append(setClauses, "can_self_update = {:can_self_update}")
			params["can_self_update"] = canSelfUpdate
		}
		// Never overwrite user-customized device name.

		desired := strings.TrimSpace(device.GetString("desired_version"))
		curStatus := strings.TrimSpace(device.GetString("update_status"))
		if desired != "" {
			normDesired := protocol.NormalizeVersion(desired)
			transitioned := false
			nextStatus := curStatus
			nextError := device.GetString("update_error")
			nextDesired := desired
			nextStartedAt := ""
			updateStartedAtSet := false

			if reqAgentVer != "" && ((updates.IsValidSemVer(reqAgentVer) && protocol.CompareVersions(reqAgentVer, normDesired) >= 0) || protocol.NormalizeVersion(reqAgentVer) == normDesired) {
				nextStatus = protocol.UpdateStatusSucceeded
				nextError = ""
				nextDesired = ""
				nextStartedAt = ""
				updateStartedAtSet = true
				transitioned = true
			} else if status := strings.TrimSpace(req.UpdateStatus); status != "" {
				reqTarget := protocol.NormalizeVersion(req.UpdateTargetVersion)
				if reqTarget == "" || reqTarget == normDesired {
					switch status {
					case protocol.UpdateStatusDownloading, protocol.UpdateStatusApplying:
						nextStatus = status
						nextError = ""
						nextStartedAt = now.Format(sqliteTimeLayout)
						updateStartedAtSet = true
						transitioned = true
					case protocol.UpdateStatusFailed:
						nextStatus = protocol.UpdateStatusFailed
						nextError = clampUTF8Bytes(strings.TrimSpace(req.UpdateError), maxHeartbeatErrorLen)
						nextDesired = ""
						nextStartedAt = ""
						updateStartedAtSet = true
						transitioned = true
					}
				}
			}

			if !transitioned && (curStatus == protocol.UpdateStatusPending || curStatus == protocol.UpdateStatusDownloading || curStatus == protocol.UpdateStatusApplying) {
				startedAt := device.GetDateTime("update_started_at").Time().UTC()
				if !startedAt.IsZero() && now.Sub(startedAt) > deviceUpdateTimeout {
					nextStatus = protocol.UpdateStatusFailed
					nextError = "Update timed out without completion"
					nextDesired = ""
					nextStartedAt = ""
					updateStartedAtSet = true
					transitioned = true
				}
			}

			if transitioned {
				setClauses = append(setClauses,
					"desired_version = {:desired_version}",
					"update_status = {:update_status}",
					"update_error = {:update_error}",
				)
				params["desired_version"] = nextDesired
				params["update_status"] = nextStatus
				params["update_error"] = nextError
				if updateStartedAtSet {
					setClauses = append(setClauses, "update_started_at = {:update_started_at}")
					params["update_started_at"] = nextStartedAt
				}
				desired = nextDesired
				curStatus = nextStatus
			}
		} else if curStatus == protocol.UpdateStatusFailed {
			if reqAgentVer != "" && prevAgentVer != "" &&
				!strings.EqualFold(reqAgentVer, "dev") &&
				!strings.EqualFold(prevAgentVer, "dev") &&
				protocol.IsNewerVersion(reqAgentVer, prevAgentVer) {
				setClauses = append(setClauses,
					"update_status = {:update_status}",
					"update_error = {:update_error}",
					"update_started_at = {:update_started_at}",
				)
				params["update_status"] = protocol.UpdateStatusSucceeded
				params["update_error"] = ""
				params["update_started_at"] = ""
				curStatus = protocol.UpdateStatusSucceeded
			}
		}

		query := "UPDATE devices SET " + strings.Join(setClauses, ", ") + " WHERE id = {:id}"
		if _, err := e.App.DB().NewQuery(query).Bind(params).Execute(); err != nil {
			return e.InternalServerError("Failed to update device heartbeat.", err)
		}

		resp := protocol.HeartbeatResponse{
			OK:         true,
			ServerTime: now,
		}
		if desired != "" &&
			curStatus != protocol.UpdateStatusDownloading &&
			curStatus != protocol.UpdateStatusApplying {
			switch dm {
			case protocol.DeployModeBinary:
				if updatesSvc != nil {
					hubBaseURL := resolveRequestBaseURL(e)
					if cmd, err := updatesSvc.ResolveAgentDownload(hubBaseURL, desired, osVal, archVal); err == nil {
						resp.UpdateCommand = cmd
					} else {
						_, _ = e.App.DB().
							NewQuery("UPDATE devices SET desired_version = '', update_status = {:status}, update_error = {:err}, update_started_at = '' WHERE id = {:id}").
							Bind(dbx.Params{
								"status": protocol.UpdateStatusFailed,
								"err":    clampUTF8Bytes(err.Error(), maxHeartbeatErrorLen),
								"id":     device.Id,
							}).
							Execute()
					}
				}
			case protocol.DeployModeDocker:
				if canSelfUpdate {
					resp.UpdateCommand = &protocol.AgentUpdateCommand{
						TargetVersion: desired,
					}
				}
			}
		}

		return e.JSON(http.StatusOK, resp)
	}
}

func resolveRequestBaseURL(e *core.RequestEvent) string {
	if e == nil || e.Request == nil {
		return ""
	}
	scheme := "http"
	if e.Request.TLS != nil {
		scheme = "https"
	}
	// Only trust X-Forwarded-Proto when PocketBase TrustedProxy is enabled.
	if e.App != nil && e.App.Settings() != nil && len(e.App.Settings().TrustedProxy.Headers) > 0 {
		if proto := strings.TrimSpace(e.Request.Header.Get("X-Forwarded-Proto")); proto != "" {
			first := strings.ToLower(strings.TrimSpace(strings.Split(proto, ",")[0]))
			if first == "http" || first == "https" {
				scheme = first
			}
		}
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
		if len(req.Records) > maxIngestBatchSize {
			return e.BadRequestError(fmt.Sprintf("Batch size exceeds maximum of %d records.", maxIngestBatchSize), nil)
		}

		resp := protocol.IngestBatchResponse{}
		if len(req.Records) == 0 {
			return e.JSON(http.StatusOK, resp)
		}

		ownerID := device.GetString("owner")
		if _, err := e.App.FindCollectionByNameOrId("usage_records"); err != nil {
			return e.InternalServerError("usage_records collection not found.", err)
		}

		const insertSQL = `INSERT INTO usage_records
			(id, dedup_key, device, owner, tool, model, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, project_hash, session_hash, cost_usd, cost_reported, recorded_at)
			VALUES ({:id}, {:dedup_key}, {:device}, {:owner}, {:tool}, {:model}, {:input_tokens}, {:output_tokens}, {:cache_read_tokens}, {:cache_write_tokens}, {:project_hash}, {:session_hash}, {:cost_usd}, {:cost_reported}, {:recorded_at})
			ON CONFLICT(device, dedup_key) DO NOTHING`

		if err := e.App.RunInTransaction(func(txApp core.App) error {
			for i, item := range req.Records {
				if err := protocol.ValidateUsageRecord(item); err != nil {
					resp.Rejected++
					if len(resp.Errors) < 20 {
						resp.Errors = append(resp.Errors, fmt.Sprintf("record[%d]: %v", i, err))
					}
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

				res, err := txApp.DB().NewQuery(insertSQL).Bind(dbx.Params{
					"id":                 security.RandomString(15),
					"dedup_key":          item.DedupKey,
					"device":             device.Id,
					"owner":              ownerID,
					"tool":               strings.TrimSpace(item.Tool),
					"model":              strings.TrimSpace(item.Model),
					"input_tokens":       item.InputTokens,
					"output_tokens":      item.OutputTokens,
					"cache_read_tokens":  item.CacheReadTokens,
					"cache_write_tokens": item.CacheWriteTokens,
					"project_hash":       item.ProjectHash,
					"session_hash":       item.SessionHash,
					"cost_usd":           costUSD,
					"cost_reported":      item.CostUSD != nil,
					"recorded_at":        item.RecordedAt.UTC().Format(sqliteTimeLayout),
				}).Execute()
				if err != nil {
					return fmt.Errorf("insert usage record %d: %w", i, err)
				}
				rowsAffected, err := res.RowsAffected()
				if err != nil {
					return err
				}
				if rowsAffected == 0 {
					resp.Duplicates++
					continue
				}
				resp.Accepted++
			}
			return nil
		}); err != nil {
			return e.InternalServerError("Failed to ingest usage records.", err)
		}

		// Touch device last_seen on successful ingest via targeted UPDATE to avoid clobbering concurrent changes.
		if resp.Accepted > 0 {
			_, _ = e.App.DB().
				NewQuery("UPDATE devices SET last_seen = {:last_seen}, offline = {:offline} WHERE id = {:id}").
				Bind(dbx.Params{
					"last_seen": time.Now().UTC().Format(sqliteTimeLayout),
					"offline":   false,
					"id":        device.Id,
				}).
				Execute()
		}

		return e.JSON(http.StatusOK, resp)
	}
}
