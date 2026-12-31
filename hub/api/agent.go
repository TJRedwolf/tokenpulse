package api

import (
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/TJRedwolf/tokenpulse/hub/auth"
	"github.com/TJRedwolf/tokenpulse/hub/pricing"
	"github.com/TJRedwolf/tokenpulse/hub/updates"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/klauspost/compress/zstd"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/security"
)

const (
	maxIngestBatchSize         = 1000
	maxDecompressedIngestBytes = 8 << 20 // 8 MiB decompressed cap
	maxHeartbeatShortLen       = 32
	maxHeartbeatVersionLen     = 64
	maxHeartbeatErrorLen       = 512
	maxHeartbeatActiveTools    = 64
)

var errDeviceDeleted = errors.New("device deleted")

// maxFutureUsageSkew tolerates modest device clock drift while rejecting implausible
// future timestamps that would distort time-based reporting and rollups.
const maxFutureUsageSkew = 7 * 24 * time.Hour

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
		var setClauses []string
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
		sentAt := req.Timestamp.UTC()
		validTimestamp := !sentAt.IsZero() && sentAt.Year() >= 1970 && sentAt.Year() <= 2200
		lastSeen, offline := "{:last_seen}", "{:offline}"
		if req.Offline {
			// Keep diagnostics and the latest shutdown on the agent's clock. Legacy
			// shutdowns without a timestamp can only fence the last known sample.
			params["offline_at"] = nil
			if validTimestamp {
				params["offline_at"] = sentAt.UnixNano()
			}
			setClauses = append(setClauses, `collection_health = CASE
				WHEN json_valid(collection_health) AND collection_health != 'null'
				THEN json_set(collection_health, '$.offline', json('true'),
					'$.offline_at', max(COALESCE(json_extract(collection_health, '$.offline_at'), 0),
						COALESCE({:offline_at}, json_extract(collection_health, '$.sent_at'), 0)))
				WHEN {:offline_at} IS NOT NULL THEN json_object('offline', json('true'), 'offline_at', {:offline_at})
				ELSE NULLIF(collection_health, '') END`)
		} else if req.CollectionHealth != nil && protocol.ValidateCollectionHealth(req.CollectionHealth) == nil {
			if !validTimestamp {
				sentAt = now
			}
			snapshot := storedCollectionHealth{SentAt: sentAt.UnixNano(), ReceivedAt: now, Health: req.CollectionHealth}
			encoded, err := json.Marshal(snapshot)
			if err != nil {
				return e.BadRequestError("Invalid collection health payload.", nil)
			}
			// A late pre-shutdown sample cannot bring the device back online either.
			const late = `(CASE WHEN json_valid(collection_health) THEN json_extract(collection_health, '$.offline_at') END) >= {:health_sent}`
			lastSeen = "CASE WHEN " + late + " THEN last_seen ELSE {:last_seen} END"
			offline = "CASE WHEN " + late + " THEN offline ELSE {:offline} END"
			setClauses = append(setClauses, `collection_health = CASE
				WHEN NOT COALESCE(json_valid(collection_health), 0) THEN {:collection_health}
				WHEN json_extract(collection_health, '$.offline_at') >= {:health_sent} THEN collection_health
				WHEN json_extract(collection_health, '$.sent_at') = {:health_sent} THEN collection_health
				WHEN json_extract(collection_health, '$.sent_at') > {:health_sent}
					AND unixepoch(json_extract(collection_health, '$.received_at')) > {:health_cutoff} THEN collection_health
				ELSE {:collection_health} END`)
			params["health_sent"] = snapshot.SentAt
			params["health_cutoff"] = now.Add(-onlineThreshold).Unix()
			params["collection_health"] = string(encoded)
		}
		setClauses = append(setClauses, "last_seen = "+lastSeen, "offline = "+offline)
		dm := device.GetString("deploy_mode")
		if v := clampUTF8Bytes(strings.TrimSpace(req.DeployMode), maxHeartbeatShortLen); v != "" {
			dm = v
			setClauses = append(setClauses, "deploy_mode = {:deploy_mode}")
			params["deploy_mode"] = v
		}
		if dm == protocol.DeployModeDocker || (osVal != "" && !strings.EqualFold(osVal, "linux")) {
			if device.GetString("os_distro") != "" {
				setClauses = append(setClauses, "os_distro = ''")
			}
		} else if v := protocol.SanitizeOSDistro(req.OSDistro); v != "" {
			setClauses = append(setClauses, "os_distro = {:os_distro}")
			params["os_distro"] = v
		}
		canSelfUpdate := device.GetBool("can_self_update")
		if req.CanSelfUpdate != nil {
			canSelfUpdate = *req.CanSelfUpdate
			setClauses = append(setClauses, "can_self_update = {:can_self_update}")
			params["can_self_update"] = canSelfUpdate
		}
		// Never overwrite user-customized device name.

		latestVer := latestReleaseVersion(updatesSvc)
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
				nextStatus = effectiveDeviceUpdateStatus(protocol.UpdateStatusSucceeded, reqAgentVer, latestVer)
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
						nextError = clampUTF8Bytes(updates.SanitizeErrorText(req.UpdateError), maxHeartbeatErrorLen)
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
				nextStatus := effectiveDeviceUpdateStatus(protocol.UpdateStatusSucceeded, reqAgentVer, latestVer)
				setClauses = append(setClauses,
					"update_status = {:update_status}",
					"update_error = {:update_error}",
					"update_started_at = {:update_started_at}",
				)
				params["update_status"] = nextStatus
				params["update_error"] = ""
				params["update_started_at"] = ""
				curStatus = nextStatus
			}
		} else if curStatus == protocol.UpdateStatusSucceeded {
			effectiveVer := reqAgentVer
			if effectiveVer == "" {
				effectiveVer = prevAgentVer
			}
			if effectiveDeviceUpdateStatus(curStatus, effectiveVer, latestVer) == "" {
				setClauses = append(setClauses,
					"update_status = {:update_status}",
					"update_error = {:update_error}",
					"update_started_at = {:update_started_at}",
				)
				params["update_status"] = ""
				params["update_error"] = ""
				params["update_started_at"] = ""
				curStatus = ""
			}
		}

		query := "UPDATE devices SET " + strings.Join(setClauses, ", ") + " WHERE id = {:id} AND disabled = 0"
		res, err := e.App.DB().NewQuery(query).Bind(params).Execute()
		if err != nil {
			return e.InternalServerError("Failed to update device heartbeat.", err)
		}
		if rows, rowsErr := res.RowsAffected(); rowsErr == nil && rows == 0 {
			return e.ForbiddenError("Device is disabled or no longer exists.", nil)
		}

		resp := protocol.HeartbeatResponse{
			OK:         true,
			DeviceID:   device.Id,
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
							NewQuery("UPDATE devices SET desired_version = '', update_status = {:status}, update_error = {:err}, update_started_at = '' WHERE id = {:id} AND disabled = 0").
							Bind(dbx.Params{
								"status": protocol.UpdateStatusFailed,
								"err":    clampUTF8Bytes(updates.SanitizeErrorText(err.Error()), maxHeartbeatErrorLen),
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

var (
	ingestZstdDecoderPool = sync.Pool{
		New: func() any {
			dec, err := zstd.NewReader(nil, zstd.WithDecoderMaxMemory(16<<20))
			if err != nil {
				return nil
			}
			return dec
		},
	}
	ingestGzipReaderPool = sync.Pool{}
)

func decodeIngestBatch(e *core.RequestEvent, dst *protocol.IngestBatchRequest) error {
	enc := strings.ToLower(strings.TrimSpace(e.Request.Header.Get("Content-Encoding")))
	if enc == "" || enc == "identity" {
		return e.BindBody(dst)
	}
	var reader io.Reader
	switch enc {
	case "gzip":
		var gr *gzip.Reader
		if pooled := ingestGzipReaderPool.Get(); pooled != nil {
			gr = pooled.(*gzip.Reader)
			if err := gr.Reset(e.Request.Body); err != nil {
				ingestGzipReaderPool.Put(gr)
				return fmt.Errorf("invalid gzip payload: %w", err)
			}
		} else {
			var err error
			gr, err = gzip.NewReader(e.Request.Body)
			if err != nil {
				return fmt.Errorf("invalid gzip payload: %w", err)
			}
		}
		defer func() {
			_ = gr.Close()
			ingestGzipReaderPool.Put(gr)
		}()
		reader = gr
	case "zstd":
		var zr *zstd.Decoder
		if pooled := ingestZstdDecoderPool.Get(); pooled != nil {
			zr = pooled.(*zstd.Decoder)
			if err := zr.Reset(e.Request.Body); err != nil {
				_ = zr.Reset(nil)
				ingestZstdDecoderPool.Put(zr)
				return fmt.Errorf("invalid zstd payload: %w", err)
			}
		} else {
			var err error
			zr, err = zstd.NewReader(e.Request.Body, zstd.WithDecoderMaxMemory(16<<20))
			if err != nil {
				return fmt.Errorf("invalid zstd payload: %w", err)
			}
		}
		defer func() {
			_ = zr.Reset(nil)
			ingestZstdDecoderPool.Put(zr)
		}()
		reader = zr
	default:
		return fmt.Errorf("unsupported Content-Encoding %q", enc)
	}

	raw, err := io.ReadAll(io.LimitReader(reader, maxDecompressedIngestBytes+1))
	if err != nil {
		return fmt.Errorf("read compressed payload: %w", err)
	}
	if int64(len(raw)) > maxDecompressedIngestBytes {
		return fmt.Errorf("decompressed payload exceeds %d bytes", maxDecompressedIngestBytes)
	}
	return json.Unmarshal(raw, dst)
}

func handleIngest(pricingSvc *pricing.Service) func(*core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		device := auth.DeviceFromEvent(e)
		if device == nil {
			return e.UnauthorizedError("Missing device context.", nil)
		}

		var req protocol.IngestBatchRequest
		if err := decodeIngestBatch(e, &req); err != nil {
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
		now := time.Now().UTC()
		var batchTokenTotal int64

		type preparedRecord struct {
			id              string
			item            protocol.UsageRecordDTO
			tool            string
			model           string
			costUSD         float64
			reportedCostUSD float64
			recordedStr     string
			bucketHour      string
		}
		prepared := make([]preparedRecord, 0, len(req.Records))
		// Validate and generate IDs once, independently of any pricing retries.
		for i, item := range req.Records {
			if err := protocol.ValidateUsageRecord(item); err != nil {
				resp.Rejected++
				if len(resp.Errors) < 20 {
					resp.Errors = append(resp.Errors, fmt.Sprintf("record[%d]: %v", i, err))
				}
				continue
			}
			if item.RecordedAt.After(now.Add(maxFutureUsageSkew)) {
				resp.Rejected++
				if len(resp.Errors) < 20 {
					resp.Errors = append(resp.Errors, fmt.Sprintf("record[%d]: recorded_at is more than 7 days in the future", i))
				}
				continue
			}
			recordTokens := item.InputTokens + item.OutputTokens + item.CacheReadTokens + item.CacheWriteTokens
			if recordTokens > protocol.MaxBatchTokenTotal-batchTokenTotal {
				return e.BadRequestError(fmt.Sprintf("Batch token total exceeds maximum of %d.", protocol.MaxBatchTokenTotal), nil)
			}
			batchTokenTotal += recordTokens

			// Preserve device quotes separately from the Hub's billing cost.
			reportedCostUSD := 0.0
			if item.CostUSD != nil {
				reportedCostUSD = *item.CostUSD
			}

			utcTime := item.RecordedAt.UTC()
			recordedStr := utcTime.Format(sqliteTimeLayout)
			prepared = append(prepared, preparedRecord{
				id:              security.RandomString(15),
				item:            item,
				tool:            strings.TrimSpace(item.Tool),
				model:           strings.TrimSpace(item.Model),
				reportedCostUSD: reportedCostUSD,
				recordedStr:     recordedStr,
				bucketHour:      utcTime.Format("2006-01-02 15") + ":00:00Z",
			})
		}
		if len(prepared) == 0 {
			return e.JSON(http.StatusOK, resp)
		}

		const insertSQL = `INSERT INTO usage_records
			(id, dedup_key, device, owner, tool, model, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, project_hash, session_hash, cost_usd, reported_cost_usd, cost_reported, recorded_at)
			SELECT {:id}, {:dedup_key}, {:device}, {:owner}, {:tool}, {:model}, {:input_tokens}, {:output_tokens}, {:cache_read_tokens}, {:cache_write_tokens}, {:project_hash}, {:session_hash}, {:cost_usd}, {:reported_cost_usd}, {:cost_reported}, {:recorded_at}
			WHERE NOT EXISTS (SELECT 1 FROM usage_archived_keys WHERE device = {:device} AND dedup_key = {:dedup_key})
			ON CONFLICT(device, dedup_key) DO NOTHING`

		const upsertRollupSQL = `INSERT INTO usage_hourly_rollups
			(bucket_hour, device, owner, tool, model, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, cost_usd, record_count)
			VALUES ({:bucket_hour}, {:device}, {:owner}, {:tool}, {:model}, {:input_tokens}, {:output_tokens}, {:cache_read_tokens}, {:cache_write_tokens}, {:cost_usd}, {:record_count})
			ON CONFLICT(bucket_hour, device, owner, tool, model) DO UPDATE SET
				input_tokens = CASE WHEN input_tokens > 9223372036854775807 - excluded.input_tokens THEN 9223372036854775807 ELSE input_tokens + excluded.input_tokens END,
				output_tokens = CASE WHEN output_tokens > 9223372036854775807 - excluded.output_tokens THEN 9223372036854775807 ELSE output_tokens + excluded.output_tokens END,
				cache_read_tokens = CASE WHEN cache_read_tokens > 9223372036854775807 - excluded.cache_read_tokens THEN 9223372036854775807 ELSE cache_read_tokens + excluded.cache_read_tokens END,
				cache_write_tokens = CASE WHEN cache_write_tokens > 9223372036854775807 - excluded.cache_write_tokens THEN 9223372036854775807 ELSE cache_write_tokens + excluded.cache_write_tokens END,
				cost_usd = cost_usd + excluded.cost_usd,
				record_count = record_count + excluded.record_count`

		type rollupKey struct {
			bucketHour string
			tool       string
			model      string
		}
		type rollupDelta struct {
			in, out, cr, cw int64
			cost            float64
			count           int64
		}

		priceBatch := func() {
			for i := range prepared {
				p := &prepared[i]
				p.costUSD = pricingSvc.CalculateCost(p.model, p.item.InputTokens, p.item.OutputTokens, p.item.CacheReadTokens, p.item.CacheWriteTokens)
			}
		}
		if err := pricingSvc.RunPricedTransaction(e.Request.Context(), e.App, priceBatch, func(txApp core.App) error {
			var deviceExists int
			if err := txApp.DB().
				NewQuery("SELECT COUNT(*) FROM devices WHERE id = {:id} AND disabled = 0").
				Bind(dbx.Params{"id": device.Id}).
				Row(&deviceExists); err != nil {
				return fmt.Errorf("check device exists: %w", err)
			}
			if deviceExists == 0 {
				return errDeviceDeleted
			}

			insertQ := txApp.DB().NewQuery(insertSQL).Prepare()
			defer insertQ.Close()

			rollups := make(map[rollupKey]*rollupDelta)
			for i, p := range prepared {
				res, err := insertQ.Bind(dbx.Params{
					"id":                 p.id,
					"dedup_key":          p.item.DedupKey,
					"device":             device.Id,
					"owner":              ownerID,
					"tool":               p.tool,
					"model":              p.model,
					"input_tokens":       p.item.InputTokens,
					"output_tokens":      p.item.OutputTokens,
					"cache_read_tokens":  p.item.CacheReadTokens,
					"cache_write_tokens": p.item.CacheWriteTokens,
					"project_hash":       p.item.ProjectHash,
					"session_hash":       p.item.SessionHash,
					"cost_usd":           p.costUSD,
					"reported_cost_usd":  p.reportedCostUSD,
					"cost_reported":      p.item.CostUSD != nil,
					"recorded_at":        p.recordedStr,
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

				rk := rollupKey{bucketHour: p.bucketHour, tool: p.tool, model: p.model}
				rd := rollups[rk]
				if rd == nil {
					rd = &rollupDelta{}
					rollups[rk] = rd
				}
				rd.in += p.item.InputTokens
				rd.out += p.item.OutputTokens
				rd.cr += p.item.CacheReadTokens
				rd.cw += p.item.CacheWriteTokens
				rd.cost += p.costUSD
				rd.count++
			}

			if len(rollups) > 0 {
				rollupQ := txApp.DB().NewQuery(upsertRollupSQL).Prepare()
				defer rollupQ.Close()
				for rk, rd := range rollups {
					if _, err := rollupQ.Bind(dbx.Params{
						"bucket_hour":        rk.bucketHour,
						"device":             device.Id,
						"owner":              ownerID,
						"tool":               rk.tool,
						"model":              rk.model,
						"input_tokens":       rd.in,
						"output_tokens":      rd.out,
						"cache_read_tokens":  rd.cr,
						"cache_write_tokens": rd.cw,
						"cost_usd":           rd.cost,
						"record_count":       rd.count,
					}).Execute(); err != nil {
						return fmt.Errorf("upsert hourly rollup: %w", err)
					}
				}
			}

			// Touch device last_seen within the same transaction to avoid a second SQLite commit.
			if resp.Accepted > 0 {
				if _, err := txApp.DB().
					NewQuery("UPDATE devices SET last_seen = {:last_seen}, offline = {:offline} WHERE id = {:id} AND disabled = 0").
					Bind(dbx.Params{
						"last_seen": time.Now().UTC().Format(sqliteTimeLayout),
						"offline":   false,
						"id":        device.Id,
					}).
					Execute(); err != nil {
					return fmt.Errorf("touch device last_seen: %w", err)
				}
			}
			return nil
		}); err != nil {
			if errors.Is(err, errDeviceDeleted) {
				return e.UnauthorizedError("Device no longer exists.", nil)
			}
			return e.InternalServerError("Failed to ingest usage records.", err)
		}

		var acceptedTools, acceptedModels []string
		if resp.Accepted > 0 {
			seenTools := make(map[string]struct{}, 4)
			seenModels := make(map[string]struct{}, 8)
			for _, p := range prepared {
				if p.tool != "" {
					if _, ok := seenTools[p.tool]; !ok {
						seenTools[p.tool] = struct{}{}
						acceptedTools = append(acceptedTools, p.tool)
					}
				}
				if p.model != "" {
					if _, ok := seenModels[p.model]; !ok {
						seenModels[p.model] = struct{}{}
						acceptedModels = append(acceptedModels, p.model)
					}
				}
			}
			invalidateAnalyticsFilterCacheForIngest(e.App, ownerID, acceptedTools, acceptedModels)
			invalidateProfileCachesOwner(e.App, ownerID)
		}

		return e.JSON(http.StatusOK, resp)
	}
}
