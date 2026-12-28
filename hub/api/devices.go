package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/TJRedwolf/tokenpulse/hub/auth"
	"github.com/TJRedwolf/tokenpulse/hub/migrations"
	"github.com/TJRedwolf/tokenpulse/hub/pricing"
	"github.com/TJRedwolf/tokenpulse/hub/updates"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/types"
)

const onlineThreshold = 90 * time.Second

type storedCollectionHealth struct {
	SentAt     int64                      `json:"sent_at"`
	ReceivedAt time.Time                  `json:"received_at"`
	Health     *protocol.CollectionHealth `json:"health"`
}

func handleDeviceHealth(event *core.RequestEvent) error {
	event.Response.Header().Set("Cache-Control", "no-store")
	device, err := event.App.FindRecordById("devices", event.Request.PathValue("id"))
	if err != nil || device == nil {
		return event.NotFoundError("Device not found.", err)
	}
	if !auth.CanModifyDevice(event, device) {
		return event.ForbiddenError("You do not have permission to view this device's health.", nil)
	}

	now := time.Now().UTC()
	response := protocol.DeviceHealthResponse{
		Online:   isDeviceOnline(device, now),
		Disabled: device.GetBool("disabled"),
	}
	if lastSeen := device.GetDateTime("last_seen").Time().UTC(); !lastSeen.IsZero() {
		response.LastSeenAt = &lastSeen
	}
	var snapshot storedCollectionHealth
	if device.UnmarshalJSONField("collection_health", &snapshot) == nil && !snapshot.ReceivedAt.IsZero() &&
		snapshot.Health != nil && protocol.ValidateCollectionHealth(snapshot.Health) == nil {
		response.ReceivedAt = &snapshot.ReceivedAt
		response.CollectionHealth = snapshot.Health
		freshFor := 3 * 30 * time.Second
		if snapshot.Health.HeartbeatIntervalMS > 0 {
			freshFor = 3 * time.Duration(snapshot.Health.HeartbeatIntervalMS) * time.Millisecond
		}
		response.Historical = !response.Online || now.Sub(snapshot.ReceivedAt) > freshFor
	}
	return event.JSON(http.StatusOK, response)
}

// summarizeDeviceHealth derives a strictly redacted health summary from a device's stored
// collection_health snapshot. Callers MUST enforce owner/admin visibility before exposing it.
func summarizeDeviceHealth(d *core.Record, now time.Time) *protocol.DeviceHealthSummary {
	if d == nil {
		return nil
	}
	var snapshot storedCollectionHealth
	if d.UnmarshalJSONField("collection_health", &snapshot) != nil || snapshot.ReceivedAt.IsZero() ||
		snapshot.Health == nil || protocol.ValidateCollectionHealth(snapshot.Health) != nil {
		return &protocol.DeviceHealthSummary{Status: "unknown"}
	}
	online := isDeviceOnline(d, now)
	freshFor := 3 * 30 * time.Second
	if snapshot.Health.HeartbeatIntervalMS > 0 {
		freshFor = 3 * time.Duration(snapshot.Health.HeartbeatIntervalMS) * time.Millisecond
	}
	if !online || now.Sub(snapshot.ReceivedAt) > freshFor {
		return &protocol.DeviceHealthSummary{Status: "historical"}
	}

	summary := &protocol.DeviceHealthSummary{Status: "ok"}
	if snapshot.Health.SharedRootError {
		summary.SharedRootError = true
		summary.IssueCodes = append(summary.IssueCodes, "shared_root_error")
	}
	if snapshot.Health.UploadFailures >= 3 {
		summary.UploadFailures = snapshot.Health.UploadFailures
		summary.IssueCodes = append(summary.IssueCodes, "upload_failures")
	}

	type toolIssue struct {
		tool   string
		status string
	}
	var toolIssues []toolIssue
	for _, t := range snapshot.Health.Tools {
		if !t.Detected {
			continue
		}
		if t.Status == protocol.HealthReadError || t.Status == protocol.HealthParseError {
			toolIssues = append(toolIssues, toolIssue{tool: t.Tool, status: t.Status})
		}
	}
	sort.Slice(toolIssues, func(i, j int) bool {
		if toolIssues[i].tool != toolIssues[j].tool {
			return toolIssues[i].tool < toolIssues[j].tool
		}
		return toolIssues[i].status < toolIssues[j].status
	})
	for _, ti := range toolIssues {
		summary.ErrorTools = append(summary.ErrorTools, ti.tool)
		summary.IssueCodes = append(summary.IssueCodes, ti.tool+":"+ti.status)
	}

	summary.IssueCount = len(summary.IssueCodes)
	if summary.IssueCount > 0 {
		summary.Status = "error"
		return summary
	}
	if snapshot.Health.UploadFailures > 0 {
		summary.Status = "warning"
		summary.UploadFailures = snapshot.Health.UploadFailures
		return summary
	}
	if snapshot.Health.PendingRecords > 0 {
		summary.Status = "warning"
		return summary
	}
	return summary
}

func handleListDevices(updatesSvc *updates.Service) func(*core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		devices, err := findVisibleDevices(e)
		if err != nil {
			return e.InternalServerError("Failed to list devices.", err)
		}

		now := time.Now().UTC()
		latestVer := latestReleaseVersion(updatesSvc)
		out := make([]protocol.DeviceDTO, 0, len(devices))
		for _, d := range devices {
			out = append(out, deviceRecordToDTO(d, now, latestVer))
		}
		sort.Slice(out, func(i, j int) bool {
			return out[i].Name < out[j].Name
		})
		return e.JSON(http.StatusOK, out)
	}
}

const (
	maxDeviceNameLen        = 128
	maxDeviceGroupLen       = 64
	maxDeviceTags           = 32
	maxDeviceTagLen         = 64
	defaultMaxDevicesPerUsr = 100
	maxCostPerTokenUSD      = 1.0
)

func hasASCIIControlChars(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func validateDeviceJSONUTF8(body []byte) error {
	if !utf8.Valid(body) {
		return fmt.Errorf("device payload must be valid UTF-8")
	}
	return nil
}

func bindDeviceBody(e *core.RequestEvent, dst any) error {
	if e.Request.Body == nil {
		return e.BindBody(dst)
	}
	body, err := io.ReadAll(e.Request.Body)
	if err != nil {
		return err
	}
	_ = e.Request.Body.Close()
	e.Request.Body = io.NopCloser(bytes.NewReader(body))
	if err := validateDeviceJSONUTF8(body); err != nil {
		return err
	}
	return e.BindBody(dst)
}

func sanitizeDeviceText(raw, label string, maxLen int, emptyMessage string) (string, error) {
	if !utf8.ValidString(raw) {
		return "", fmt.Errorf("%s must be valid UTF-8.", label)
	}
	if hasASCIIControlChars(raw) {
		return "", fmt.Errorf("%s must not contain control characters.", label)
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		if emptyMessage != "" {
			return "", fmt.Errorf("%s", emptyMessage)
		}
		return "", nil
	}
	if len(trimmed) > maxLen {
		return "", fmt.Errorf("%s exceeds max length %d.", label, maxLen)
	}
	return trimmed, nil
}

func maxDevicesPerUser() int {
	raw := strings.TrimSpace(os.Getenv("TOKENPULSE_MAX_DEVICES_PER_USER"))
	if raw == "" {
		return defaultMaxDevicesPerUsr
	}
	if n, err := strconv.Atoi(raw); err == nil && n > 0 {
		return n
	}
	return defaultMaxDevicesPerUsr
}

func sanitizeDeviceTags(tags []string) ([]string, error) {
	out := make([]string, 0, min(len(tags), maxDeviceTags))
	for _, raw := range tags {
		t, err := sanitizeDeviceText(raw, "Tag", maxDeviceTagLen, "")
		if err != nil {
			return nil, err
		}
		if t == "" || slices.ContainsFunc(out, func(tag string) bool { return strings.EqualFold(tag, t) }) {
			continue
		}
		if len(out) == maxDeviceTags {
			return nil, fmt.Errorf("too many tags (max %d)", maxDeviceTags)
		}
		out = append(out, t)
	}
	return out, nil
}

func handleCreateDevice(e *core.RequestEvent) error {
	if e.Auth == nil {
		return e.UnauthorizedError("Authentication required.", nil)
	}
	if e.Auth.Collection() == nil || e.Auth.Collection().Name != "users" {
		return e.BadRequestError("Only user accounts can own devices.", nil)
	}

	var req protocol.CreateDeviceRequest
	if err := bindDeviceBody(e, &req); err != nil {
		return e.BadRequestError("Invalid device payload.", err)
	}

	name, err := sanitizeDeviceText(req.Name, "Device name", maxDeviceNameLen, "Device name is required.")
	if err != nil {
		return e.BadRequestError(err.Error(), nil)
	}
	groupName, err := sanitizeDeviceText(req.GroupName, "Group name", maxDeviceGroupLen, "")
	if err != nil {
		return e.BadRequestError(err.Error(), nil)
	}
	tags, err := sanitizeDeviceTags(req.Tags)
	if err != nil {
		return e.BadRequestError(err.Error(), nil)
	}

	if !auth.IsAdmin(e) {
		var countRow struct {
			Cnt int `db:"cnt"`
		}
		if err := e.App.DB().
			NewQuery("SELECT COUNT(*) AS cnt FROM devices WHERE owner = {:owner}").
			Bind(dbx.Params{"owner": e.Auth.Id}).
			One(&countRow); err != nil {
			return e.InternalServerError("Failed to check device quota.", err)
		}
		if limit := maxDevicesPerUser(); countRow.Cnt >= limit {
			return e.ForbiddenError(fmt.Sprintf("Device quota exceeded (max %d devices per user).", limit), nil)
		}
	}

	col, err := e.App.FindCollectionByNameOrId("devices")
	if err != nil {
		return e.InternalServerError("devices collection not found.", err)
	}

	plaintext, tokenHash, err := auth.GenerateDeviceToken()
	if err != nil {
		return e.InternalServerError("Failed to generate device token.", err)
	}

	rec := core.NewRecord(col)
	rec.Set("name", name)
	rec.Set("owner", e.Auth.Id)
	rec.Set("group_name", groupName)
	rec.Set("tags", tags)
	rec.Set("active_tools", []string{})
	rec.Set("token_hash", tokenHash)

	if err := e.App.Save(rec); err != nil {
		return e.InternalServerError("Failed to create device.", err)
	}

	return e.JSON(http.StatusCreated, protocol.CreateDeviceResponse{
		DeviceID:    rec.Id,
		DeviceToken: plaintext,
		Name:        rec.GetString("name"),
		GroupName:   rec.GetString("group_name"),
		Tags:        decodeStringSlice(rec.Get("tags")),
	})
}

func handleUpdateDevice(updatesSvc *updates.Service) func(*core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		id := e.Request.PathValue("id")
		device, err := e.App.FindRecordById("devices", id)
		if err != nil || device == nil {
			return e.NotFoundError("Device not found.", err)
		}
		if !auth.CanModifyDevice(e, device) {
			return e.ForbiddenError("You do not have permission to update this device.", nil)
		}

		var req protocol.UpdateDeviceRequest
		if err := bindDeviceBody(e, &req); err != nil {
			return e.BadRequestError("Invalid device update payload.", err)
		}

		setClauses := make([]string, 0, 4)
		params := dbx.Params{"id": device.Id}

		if req.Name != nil {
			trimmed, err := sanitizeDeviceText(*req.Name, "Device name", maxDeviceNameLen, "Device name must not be empty.")
			if err != nil {
				return e.BadRequestError(err.Error(), nil)
			}
			setClauses = append(setClauses, "name = {:name}")
			params["name"] = trimmed
		}
		if req.GroupName != nil {
			groupName, err := sanitizeDeviceText(*req.GroupName, "Group name", maxDeviceGroupLen, "")
			if err != nil {
				return e.BadRequestError(err.Error(), nil)
			}
			setClauses = append(setClauses, "group_name = {:group_name}")
			params["group_name"] = groupName
		}
		if req.Tags != nil {
			tags, err := sanitizeDeviceTags(req.Tags)
			if err != nil {
				return e.BadRequestError(err.Error(), nil)
			}
			tagsJSON, err := json.Marshal(tags)
			if err != nil {
				return e.BadRequestError("Invalid tags payload.", err)
			}
			setClauses = append(setClauses, "tags = {:tags}")
			params["tags"] = string(tagsJSON)
		}
		if req.Disabled != nil {
			setClauses = append(setClauses, "disabled = {:disabled}")
			params["disabled"] = *req.Disabled
			if *req.Disabled {
				setClauses = append(setClauses, "offline = {:offline}")
				params["offline"] = true
			}
		}

		// Targeted SQL UPDATE avoids clobbering concurrent heartbeat/update_status fields.
		if len(setClauses) > 0 {
			query := "UPDATE devices SET " + strings.Join(setClauses, ", ") + " WHERE id = {:id} AND token_hash <> ''"
			res, err := e.App.DB().NewQuery(query).Bind(params).Execute()
			if err != nil {
				return e.InternalServerError("Failed to update device.", err)
			}
			if rows, err := res.RowsAffected(); err != nil {
				return e.InternalServerError("Failed to update device.", err)
			} else if rows == 0 {
				return e.NotFoundError("Device not found.", nil)
			}
		}

		// An empty patch skips the guarded UPDATE, and deletion can start while reading the body.
		device, err = e.App.FindRecordById("devices", id)
		if err != nil || device == nil || device.GetString("token_hash") == "" {
			return e.NotFoundError("Device not found.", err)
		}
		return e.JSON(http.StatusOK, deviceRecordToDTO(device, time.Now().UTC(), latestReleaseVersion(updatesSvc)))
	}
}

func handleDeleteDevice(e *core.RequestEvent) error {
	id := e.Request.PathValue("id")
	device, err := e.App.FindRecordById("devices", id)
	if err != nil || device == nil {
		return e.NotFoundError("Device not found.", err)
	}
	if !auth.CanModifyDevice(e, device) {
		return e.ForbiddenError("You do not have permission to delete this device.", nil)
	}

	// Immediately revoke the device in a short transaction before out-of-transaction
	// batched deletion so concurrent heartbeats or usage uploads cannot slip in or
	// observe a half-deleted active device.
	if err := e.App.RunInTransaction(func(txApp core.App) error {
		_, err := txApp.DB().
			NewQuery("UPDATE devices SET disabled = 1, token_hash = '', offline = 1 WHERE id = {:id}").
			Bind(dbx.Params{"id": device.Id}).
			Execute()
		return err
	}); err != nil {
		return e.InternalServerError("Failed to revoke device before deletion.", err)
	}

	// Delete usage_records in bounded batches outside the final transaction to avoid long SQLite write locks.
	// Detach from HTTP request cancellation so a client disconnect cannot leave the device half-deleted.
	const (
		deleteBatchSize = 1000
		deleteTimeout   = 5 * time.Minute
	)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(e.Request.Context()), deleteTimeout)
	defer cancel()
	for {
		var ids []string
		if err := e.App.DB().
			NewQuery("SELECT id FROM usage_records WHERE device = {:device} LIMIT {:limit}").
			WithContext(ctx).
			Bind(dbx.Params{"device": device.Id, "limit": deleteBatchSize}).
			Column(&ids); err != nil {
			return e.InternalServerError("Failed to delete device usage records.", err)
		}
		if len(ids) == 0 {
			break
		}
		placeholders := make([]string, len(ids))
		params := make(dbx.Params, len(ids))
		for i, recID := range ids {
			key := fmt.Sprintf("id_%d", i)
			placeholders[i] = "{:" + key + "}"
			params[key] = recID
		}
		if _, err := e.App.DB().
			NewQuery("DELETE FROM usage_records WHERE id IN (" + strings.Join(placeholders, ", ") + ")").
			WithContext(ctx).
			Bind(params).
			Execute(); err != nil {
			return e.InternalServerError("Failed to delete device usage records.", err)
		}
		if len(ids) < deleteBatchSize {
			break
		}
		select {
		case <-ctx.Done():
			return e.InternalServerError("Failed to delete device usage records.", ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}

	err = e.App.RunInTransaction(func(txApp core.App) error {
		if _, err := txApp.DB().
			NewQuery("DELETE FROM usage_records WHERE device = {:device}").
			Bind(dbx.Params{"device": device.Id}).
			Execute(); err != nil {
			return err
		}
		for _, query := range []string{
			"DELETE FROM usage_hourly_rollups WHERE device = {:device}",
			"DELETE FROM usage_archived_keys WHERE device = {:device}",
		} {
			if _, err := txApp.DB().NewQuery(query).Bind(dbx.Params{"device": device.Id}).Execute(); err != nil {
				return err
			}
		}
		if err := migrations.RemoveDeletedDeviceFromAlerts(txApp, device.Id); err != nil {
			return err
		}
		return txApp.Delete(device)
	})
	if err != nil {
		return e.InternalServerError("Failed to delete device.", err)
	}

	return e.NoContent(http.StatusNoContent)
}

func handleRotateDeviceToken(e *core.RequestEvent) error {
	id := e.Request.PathValue("id")
	device, err := e.App.FindRecordById("devices", id)
	if err != nil || device == nil {
		return e.NotFoundError("Device not found.", err)
	}
	if !auth.CanModifyDevice(e, device) {
		return e.ForbiddenError("You do not have permission to rotate this device token.", nil)
	}

	plaintext, tokenHash, err := auth.GenerateDeviceToken()
	if err != nil {
		return e.InternalServerError("Failed to generate device token.", err)
	}

	res, err := e.App.DB().
		NewQuery("UPDATE devices SET token_hash = {:token_hash} WHERE id = {:id} AND token_hash <> ''").
		Bind(dbx.Params{"token_hash": tokenHash, "id": device.Id}).
		Execute()
	if err != nil {
		return e.InternalServerError("Failed to rotate device token.", err)
	}
	if rows, err := res.RowsAffected(); err != nil {
		return e.InternalServerError("Failed to rotate device token.", err)
	} else if rows == 0 {
		return e.NotFoundError("Device not found.", nil)
	}

	return e.JSON(http.StatusOK, protocol.RotateDeviceTokenResponse{
		DeviceID:    device.Id,
		DeviceToken: plaintext,
	})
}

func handleListPricing(pricingSvc *pricing.Service) func(*core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		prices, err := pricingSvc.ListPrices()
		if err != nil {
			return e.InternalServerError("Failed to list model prices.", err)
		}
		return e.JSON(http.StatusOK, prices)
	}
}

func handleUpdatePricing(pricingSvc *pricing.Service) func(*core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		if !auth.IsAdmin(e) {
			return e.ForbiddenError("Admin permission required to update pricing.", nil)
		}
		var req protocol.UpdateModelPriceRequest
		if err := e.BindBody(&req); err != nil {
			return e.BadRequestError("Invalid pricing payload.", err)
		}
		if hasASCIIControlChars(req.Model) {
			return e.BadRequestError("Model name must not contain control characters.", nil)
		}
		model := strings.TrimSpace(req.Model)
		if model == "" {
			return e.BadRequestError("Model name is required.", nil)
		}
		if len(model) > protocol.MaxModelLen {
			return e.BadRequestError(fmt.Sprintf("Model name exceeds max length %d.", protocol.MaxModelLen), nil)
		}
		for _, v := range []float64{
			req.InputCostPerToken,
			req.OutputCostPerToken,
			req.CacheReadCostPerToken,
			req.CacheWriteCostPerToken,
		} {
			if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > maxCostPerTokenUSD {
				return e.BadRequestError("Token costs must be finite and between 0 and 1.0 USD per token.", nil)
			}
		}

		updated, err := pricingSvc.UpsertManualPrice(req)
		if err != nil {
			return e.InternalServerError("Failed to update model price.", err)
		}
		invalidateProfileCachesApp(e.App)
		return e.JSON(http.StatusOK, updated)
	}
}

func handleSyncPricing(pricingSvc *pricing.Service) func(*core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		if !auth.IsAdmin(e) {
			return e.ForbiddenError("Admin permission required to sync pricing.", nil)
		}
		synced, backfilled, err := pricingSvc.SyncAndRecalculate(e.Request.Context())
		if err != nil {
			return e.InternalServerError("Failed to sync LiteLLM pricing.", err)
		}
		invalidateProfileCachesApp(e.App)
		return e.JSON(http.StatusOK, protocol.SyncPricingResponse{
			OK:         true,
			Synced:     synced,
			Backfilled: backfilled,
		})
	}
}

func handleResetPricing(pricingSvc *pricing.Service) func(*core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		if !auth.IsAdmin(e) {
			return e.ForbiddenError("Admin permission required to reset pricing.", nil)
		}
		model := strings.TrimSpace(e.Request.PathValue("model"))
		if model == "" {
			model = strings.TrimSpace(e.Request.URL.Query().Get("model"))
		}
		if model == "" {
			return e.BadRequestError("Model name is required.", nil)
		}
		if err := pricingSvc.ResetManualOverride(model); err != nil {
			if strings.Contains(err.Error(), "not found") {
				return e.NotFoundError("Model price not found.", err)
			}
			return e.InternalServerError("Failed to reset model price.", err)
		}
		invalidateProfileCachesApp(e.App)
		return e.NoContent(http.StatusNoContent)
	}
}

func findVisibleDevices(e *core.RequestEvent) ([]*core.Record, error) {
	ownerIDs, isAll, err := auth.VisibleOwnerIDs(e.App, e)
	if err != nil {
		return nil, err
	}
	return findDevicesByOwners(e.App, ownerIDs, isAll)
}

func findDevicesByOwners(app core.App, ownerIDs []string, isAll bool) ([]*core.Record, error) {
	if isAll {
		return app.FindAllRecords("devices")
	}
	if len(ownerIDs) == 0 {
		return nil, nil
	}
	return app.FindAllRecords("devices", dbx.In("owner", toAnySlice(ownerIDs)...))
}

func isDeviceOnline(rec *core.Record, now time.Time) bool {
	if rec == nil || rec.GetBool("offline") || rec.GetBool("disabled") {
		return false
	}
	lastSeen := rec.GetDateTime("last_seen").Time().UTC()
	return !lastSeen.IsZero() && now.Sub(lastSeen) <= onlineThreshold
}

func deviceRecordToDTO(rec *core.Record, now time.Time, latestVersion string) protocol.DeviceDTO {
	lastSeen := rec.GetDateTime("last_seen").Time()
	var lastSeenPtr *time.Time
	if !lastSeen.IsZero() {
		t := lastSeen.UTC()
		lastSeenPtr = &t
	}
	agentVer := rec.GetString("agent_version")
	return protocol.DeviceDTO{
		ID:             rec.Id,
		Name:           rec.GetString("name"),
		Owner:          rec.GetString("owner"),
		GroupName:      rec.GetString("group_name"),
		Tags:           decodeStringSlice(rec.Get("tags")),
		OS:             rec.GetString("os"),
		OSDistro:       rec.GetString("os_distro"),
		Arch:           rec.GetString("arch"),
		AgentVersion:   agentVer,
		ActiveTools:    decodeStringSlice(rec.Get("active_tools")),
		LastSeen:       lastSeenPtr,
		Online:         isDeviceOnline(rec, now),
		Disabled:       rec.GetBool("disabled"),
		DeployMode:     rec.GetString("deploy_mode"),
		CanSelfUpdate:  rec.GetBool("can_self_update"),
		DesiredVersion: rec.GetString("desired_version"),
		UpdateStatus:   effectiveDeviceUpdateStatus(rec.GetString("update_status"), agentVer, latestVersion),
		UpdateError:    rec.GetString("update_error"),
	}
}

func decodeStringSlice(raw any) []string {
	if raw == nil {
		return nil
	}
	switch v := raw.(type) {
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	case string:
		if v == "" || v == "null" {
			return nil
		}
		var out []string
		if err := json.Unmarshal([]byte(v), &out); err == nil {
			return out
		}
	case types.JSONRaw:
		if len(v) == 0 || string(v) == "null" {
			return nil
		}
		var out []string
		if err := json.Unmarshal(v, &out); err == nil {
			return out
		}
	case []byte:
		if len(v) == 0 {
			return nil
		}
		var out []string
		if err := json.Unmarshal(v, &out); err == nil {
			return out
		}
	default:
		b, err := json.Marshal(v)
		if err == nil {
			var out []string
			if err := json.Unmarshal(b, &out); err == nil {
				return out
			}
		}
	}
	return nil
}

func toAnySlice(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}
