package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/TJRedwolf/tokenpulse/hub/auth"
	"github.com/TJRedwolf/tokenpulse/hub/notify"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

func validateDeviceAlertScope(e *core.RequestEvent, scope string) (bool, error) {
	switch scope {
	case protocol.NotifyScopePersonal:
		return false, nil
	case protocol.NotifyScopeGlobal:
		if !auth.IsAdmin(e) {
			return true, fmt.Errorf("only admins can create global device alerts")
		}
		return false, nil
	default:
		return false, fmt.Errorf("invalid device alert scope %q (must be personal or global)", scope)
	}
}

func validateTargetDeviceIDs(app core.App, ownerID, scope string, rawIDs []string) ([]string, error) {
	if len(rawIDs) > protocol.MaxDeviceAlertDevices {
		return nil, fmt.Errorf("at most %d devices can be targeted", protocol.MaxDeviceAlertDevices)
	}
	out := make([]string, 0, len(rawIDs))
	seen := make(map[string]struct{}, len(rawIDs))
	for _, raw := range rawIDs {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		dev, err := app.FindRecordById("devices", id)
		if err != nil || dev == nil {
			return nil, fmt.Errorf("device %q not found", id)
		}
		if scope == protocol.NotifyScopePersonal && dev.GetString("owner") != ownerID {
			return nil, fmt.Errorf("device %q not found", id)
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out, nil
}

func deviceAlertRecordToDTO(rec *core.Record) protocol.DeviceAlertDTO {
	deviceIDs := decodeStringSlice(rec.Get("device_ids"))
	if deviceIDs == nil {
		deviceIDs = []string{}
	}
	channelIDs := rec.GetStringSlice("channels")
	if channelIDs == nil {
		channelIDs = []string{}
	}
	locale := rec.GetString("locale")
	if locale != "en" {
		locale = "zh"
	}
	dto := protocol.DeviceAlertDTO{
		ID:                  rec.Id,
		Name:                rec.GetString("name"),
		Scope:               rec.GetString("scope"),
		DeviceIDs:           deviceIDs,
		OfflineMinutes:      rec.GetInt("offline_minutes"),
		NotifyRecovery:      rec.GetBool("notify_recovery"),
		IncludeHealthErrors: rec.GetBool("include_health_errors"),
		TZ:                  rec.GetString("tz"),
		Locale:              locale,
		ChannelIDs:          channelIDs,
		Enabled:             rec.GetBool("enabled"),
		LastError:           rec.GetString("last_error"),
	}
	if ts := rec.GetDateTime("last_triggered_at").Time().UTC(); !ts.IsZero() {
		dto.LastTriggeredAt = &ts
	}
	return dto
}

func handleListDeviceAlerts(e *core.RequestEvent) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	user, err := requireUserAuth(e)
	if err != nil {
		return err
	}
	recs, err := e.App.FindRecordsByFilter("device_alerts", "owner = {:owner}", "name", 0, 0, map[string]any{"owner": user.Id})
	if err != nil {
		return e.InternalServerError("Failed to list device alerts.", err)
	}
	out := make([]protocol.DeviceAlertDTO, 0, len(recs))
	for _, r := range recs {
		out = append(out, deviceAlertRecordToDTO(r))
	}
	return e.JSON(http.StatusOK, out)
}

func handleCreateDeviceAlert(e *core.RequestEvent) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	user, err := requireUserAuth(e)
	if err != nil {
		return err
	}
	cnt, err := countOwnedRecords(e.App, "device_alerts", user.Id)
	if err != nil {
		return e.InternalServerError("Failed to check device alert quota.", err)
	}
	if cnt >= maxDeviceAlertsPerUser {
		return e.BadRequestError(fmt.Sprintf("Device alert limit reached (max %d).", maxDeviceAlertsPerUser), nil)
	}

	var req protocol.UpsertDeviceAlertRequest
	if err := e.BindBody(&req); err != nil {
		return e.BadRequestError("Invalid device alert payload.", err)
	}

	dto := protocol.DeviceAlertDTO{
		Scope:               protocol.NotifyScopePersonal,
		DeviceIDs:           []string{},
		OfflineMinutes:      15,
		NotifyRecovery:      true,
		IncludeHealthErrors: true,
		TZ:                  "UTC",
		Locale:              "zh",
		ChannelIDs:          []string{},
		Enabled:             true,
	}
	if req.Name != nil {
		dto.Name = strings.TrimSpace(*req.Name)
	}
	if req.Scope != nil {
		dto.Scope = strings.TrimSpace(*req.Scope)
	}
	if req.OfflineMinutes != nil {
		dto.OfflineMinutes = *req.OfflineMinutes
	}
	if req.NotifyRecovery != nil {
		dto.NotifyRecovery = *req.NotifyRecovery
	}
	if req.IncludeHealthErrors != nil {
		dto.IncludeHealthErrors = *req.IncludeHealthErrors
	}
	if req.TZ != nil {
		dto.TZ = strings.TrimSpace(*req.TZ)
	}
	if req.Locale != nil {
		dto.Locale = strings.TrimSpace(*req.Locale)
	}
	if req.Enabled != nil {
		dto.Enabled = *req.Enabled
	}

	if forbidden, err := validateDeviceAlertScope(e, dto.Scope); err != nil {
		return scopePermissionError(e, forbidden, err)
	}
	devIDs, err := validateTargetDeviceIDs(e.App, user.Id, dto.Scope, req.DeviceIDs)
	if err != nil {
		return e.BadRequestError(err.Error(), nil)
	}
	dto.DeviceIDs = devIDs

	chIDs, err := validateOwnedChannels(e.App, user.Id, req.ChannelIDs)
	if err != nil {
		return e.BadRequestError(err.Error(), nil)
	}
	dto.ChannelIDs = chIDs

	if err := protocol.ValidateDeviceAlert(dto); err != nil {
		return e.BadRequestError(err.Error(), nil)
	}

	col, err := e.App.FindCollectionByNameOrId("device_alerts")
	if err != nil {
		return e.InternalServerError("Device alerts collection not found.", err)
	}
	rec := core.NewRecord(col)
	rec.Set("owner", user.Id)
	rec.Set("name", dto.Name)
	rec.Set("scope", dto.Scope)
	rec.Set("device_ids", dto.DeviceIDs)
	rec.Set("offline_minutes", dto.OfflineMinutes)
	rec.Set("notify_recovery", dto.NotifyRecovery)
	rec.Set("include_health_errors", dto.IncludeHealthErrors)
	rec.Set("tz", dto.TZ)
	rec.Set("locale", dto.Locale)
	rec.Set("channels", dto.ChannelIDs)
	rec.Set("enabled", dto.Enabled)

	if err := e.App.Save(rec); err != nil {
		return e.InternalServerError("Failed to create device alert.", err)
	}
	return e.JSON(http.StatusCreated, deviceAlertRecordToDTO(rec))
}

func handleUpdateDeviceAlert(e *core.RequestEvent) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	user, err := requireUserAuth(e)
	if err != nil {
		return err
	}
	rec, err := e.App.FindRecordById("device_alerts", e.Request.PathValue("id"))
	if err != nil || rec == nil || rec.GetString("owner") != user.Id {
		return e.NotFoundError("Device alert not found.", nil)
	}

	var req protocol.UpsertDeviceAlertRequest
	if err := e.BindBody(&req); err != nil {
		return e.BadRequestError("Invalid device alert payload.", err)
	}

	dto := deviceAlertRecordToDTO(rec)
	resetStates := false
	clearErr := false
	if req.Name != nil {
		dto.Name = strings.TrimSpace(*req.Name)
	}
	if req.Scope != nil && strings.TrimSpace(*req.Scope) != dto.Scope {
		dto.Scope = strings.TrimSpace(*req.Scope)
		resetStates = true
	}
	if req.OfflineMinutes != nil {
		dto.OfflineMinutes = *req.OfflineMinutes
	}
	if req.NotifyRecovery != nil {
		dto.NotifyRecovery = *req.NotifyRecovery
	}
	if req.IncludeHealthErrors != nil {
		dto.IncludeHealthErrors = *req.IncludeHealthErrors
	}
	if req.TZ != nil {
		dto.TZ = strings.TrimSpace(*req.TZ)
	}
	if req.Locale != nil {
		dto.Locale = strings.TrimSpace(*req.Locale)
	}
	if req.Enabled != nil {
		dto.Enabled = *req.Enabled
		clearErr = true
	}

	if forbidden, err := validateDeviceAlertScope(e, dto.Scope); err != nil {
		return scopePermissionError(e, forbidden, err)
	}
	if req.DeviceIDs != nil {
		devIDs, err := validateTargetDeviceIDs(e.App, user.Id, dto.Scope, req.DeviceIDs)
		if err != nil {
			return e.BadRequestError(err.Error(), nil)
		}
		dto.DeviceIDs = devIDs
	} else {
		// Re-validate existing targeted device_ids if scope narrowed from global -> personal.
		devIDs, err := validateTargetDeviceIDs(e.App, user.Id, dto.Scope, dto.DeviceIDs)
		if err != nil {
			return e.BadRequestError(err.Error(), nil)
		}
		dto.DeviceIDs = devIDs
	}
	if req.ChannelIDs != nil {
		chIDs, err := validateOwnedChannels(e.App, user.Id, req.ChannelIDs)
		if err != nil {
			return e.BadRequestError(err.Error(), nil)
		}
		dto.ChannelIDs = chIDs
		clearErr = true
	}

	if err := protocol.ValidateDeviceAlert(dto); err != nil {
		return e.BadRequestError(err.Error(), nil)
	}

	rec.Set("name", dto.Name)
	rec.Set("scope", dto.Scope)
	rec.Set("device_ids", dto.DeviceIDs)
	rec.Set("offline_minutes", dto.OfflineMinutes)
	rec.Set("notify_recovery", dto.NotifyRecovery)
	rec.Set("include_health_errors", dto.IncludeHealthErrors)
	rec.Set("tz", dto.TZ)
	rec.Set("locale", dto.Locale)
	rec.Set("channels", dto.ChannelIDs)
	rec.Set("enabled", dto.Enabled)
	if resetStates {
		rec.Set("device_states", map[string]any{})
		rec.Set("last_error", "")
	} else if clearErr {
		rec.Set("last_error", "")
	}

	if err := e.App.Save(rec); err != nil {
		return e.InternalServerError("Failed to update device alert.", err)
	}
	return e.JSON(http.StatusOK, deviceAlertRecordToDTO(rec))
}

func handleDeleteDeviceAlert(e *core.RequestEvent) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	user, err := requireUserAuth(e)
	if err != nil {
		return err
	}
	rec, err := e.App.FindRecordById("device_alerts", e.Request.PathValue("id"))
	if err != nil || rec == nil || rec.GetString("owner") != user.Id {
		return e.NotFoundError("Device alert not found.", nil)
	}
	if err := e.App.Delete(rec); err != nil {
		return e.InternalServerError("Failed to delete device alert.", err)
	}
	return e.NoContent(http.StatusNoContent)
}

type deviceAlertState struct {
	OfflineAlerted  bool   `json:"offline_alerted,omitempty"`
	OfflineSince    string `json:"offline_since,omitempty"`
	HealthSig       string `json:"health_sig,omitempty"`
	HealthSeenCount int    `json:"health_seen_count,omitempty"`
	HealthAlerted   bool   `json:"health_alerted,omitempty"`
}

func updateDeviceAlertState(app core.App, id string, states map[string]deviceAlertState, lastErr string, triggeredAt *time.Time) error {
	if states == nil {
		states = map[string]deviceAlertState{}
	}
	encoded, err := json.Marshal(states)
	if err != nil {
		return err
	}
	if triggeredAt != nil {
		_, err = app.DB().NewQuery(`
			UPDATE device_alerts
			SET device_states = {:states},
				last_error = {:last_error},
				last_triggered_at = {:triggered_at}
			WHERE id = {:id}
		`).Bind(dbx.Params{
			"id":           id,
			"states":       string(encoded),
			"last_error":   lastErr,
			"triggered_at": triggeredAt.UTC().Format(sqliteTimeLayout),
		}).Execute()
		return err
	}
	_, err = app.DB().NewQuery(`
		UPDATE device_alerts
		SET device_states = {:states},
			last_error = {:last_error}
		WHERE id = {:id}
	`).Bind(dbx.Params{
		"id":         id,
		"states":     string(encoded),
		"last_error": lastErr,
	}).Execute()
	return err
}

func updateDeviceAlertError(app core.App, id, lastErr string) error {
	_, err := app.DB().NewQuery(`
		UPDATE device_alerts
		SET last_error = {:last_error}
		WHERE id = {:id}
	`).Bind(dbx.Params{
		"id":         id,
		"last_error": lastErr,
	}).Execute()
	return err
}

func decodeDeviceAlertStates(rec *core.Record) map[string]deviceAlertState {
	out := make(map[string]deviceAlertState)
	if rec == nil {
		return out
	}
	_ = rec.UnmarshalJSONField("device_states", &out)
	if out == nil {
		return make(map[string]deviceAlertState)
	}
	return out
}

func formatDurationHuman(d time.Duration, locale string) string {
	if d < 0 {
		d = 0
	}
	totalMins := int(d / time.Minute)
	if totalMins < 1 {
		if locale == "en" {
			return "<1m"
		}
		return "不足 1 分钟"
	}
	days := totalMins / (60 * 24)
	hours := (totalMins % (60 * 24)) / 60
	mins := totalMins % 60
	if locale == "en" {
		switch {
		case days > 0 && hours > 0:
			return fmt.Sprintf("%dd %dh", days, hours)
		case days > 0:
			return fmt.Sprintf("%dd", days)
		case hours > 0 && mins > 0:
			return fmt.Sprintf("%dh %dm", hours, mins)
		case hours > 0:
			return fmt.Sprintf("%dh", hours)
		default:
			return fmt.Sprintf("%dm", mins)
		}
	}
	switch {
	case days > 0 && hours > 0:
		return fmt.Sprintf("%d 天 %d 小时", days, hours)
	case days > 0:
		return fmt.Sprintf("%d 天", days)
	case hours > 0 && mins > 0:
		return fmt.Sprintf("%d 小时 %d 分钟", hours, mins)
	case hours > 0:
		return fmt.Sprintf("%d 小时", hours)
	default:
		return fmt.Sprintf("%d 分钟", mins)
	}
}

type redactedHealthIssue struct {
	code           string
	labelZH        string
	labelEN        string
	uploadFailures int
}

// extractDeviceHealthAnomaly inspects a device's fresh collection_health snapshot and returns a
// deterministic redacted signature plus human-readable issue list (never paths or raw error strings).
func extractDeviceHealthAnomaly(d *core.Record, now time.Time) (string, []redactedHealthIssue) {
	if d == nil {
		return "", nil
	}
	var snapshot storedCollectionHealth
	if err := d.UnmarshalJSONField("collection_health", &snapshot); err != nil {
		return "", nil
	}
	if snapshot.ReceivedAt.IsZero() || snapshot.Health == nil || protocol.ValidateCollectionHealth(snapshot.Health) != nil {
		return "", nil
	}
	freshFor := 3 * 30 * time.Second
	if snapshot.Health.HeartbeatIntervalMS > 0 {
		freshFor = 3 * time.Duration(snapshot.Health.HeartbeatIntervalMS) * time.Millisecond
	}
	if now.Sub(snapshot.ReceivedAt) > freshFor {
		return "", nil
	}

	var sigParts []string
	var issues []redactedHealthIssue
	if snapshot.Health.SharedRootError {
		sigParts = append(sigParts, "shared_root_error")
		issues = append(issues, redactedHealthIssue{
			code:    "shared_root_error",
			labelZH: "共享扫描根目录不可访问 (shared_root_error)",
			labelEN: "Shared scan root error (shared_root_error)",
		})
	}
	if snapshot.Health.UploadFailures >= 3 {
		sigParts = append(sigParts, "upload_failures>=3")
		issues = append(issues, redactedHealthIssue{
			code:           "upload_failures",
			labelZH:        fmt.Sprintf("连续上报失败 %d 次 (upload_failures)", snapshot.Health.UploadFailures),
			labelEN:        fmt.Sprintf("%d consecutive upload failures (upload_failures)", snapshot.Health.UploadFailures),
			uploadFailures: snapshot.Health.UploadFailures,
		})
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
		sigParts = append(sigParts, "tool:"+ti.tool+":"+ti.status)
		issues = append(issues, redactedHealthIssue{
			code:    ti.tool + ":" + ti.status,
			labelZH: fmt.Sprintf("%s (%s)", ti.tool, ti.status),
			labelEN: fmt.Sprintf("%s (%s)", ti.tool, ti.status),
		})
	}
	if len(sigParts) == 0 {
		return "", nil
	}
	return strings.Join(sigParts, "|"), issues
}

func (n *notifier) evaluateDeviceAlert(ctx context.Context, rec *core.Record) error {
	now := n.now().UTC()
	ownerID := rec.GetString("owner")
	scope := rec.GetString("scope")
	if scope != protocol.NotifyScopePersonal && scope != protocol.NotifyScopeGlobal {
		_ = updateDeviceAlertError(n.app, rec.Id, "invalid device alert scope")
		return nil
	}
	owners, isAll, err := n.scopeOwners(ownerID, scope, "")
	if err != nil {
		_ = updateDeviceAlertError(n.app, rec.Id, notify.SanitizeError(err))
		return nil
	}
	loc, err := protocol.ValidateTimeZone(rec.GetString("tz"))
	if err != nil {
		_ = updateDeviceAlertError(n.app, rec.Id, notify.SanitizeError(err))
		return nil
	}

	devices, err := findDevicesByOwners(n.app, owners, isAll)
	if err != nil {
		_ = updateDeviceAlertError(n.app, rec.Id, notify.SanitizeError(err))
		return nil
	}

	targetIDs := decodeStringSlice(rec.Get("device_ids"))
	targetSet := make(map[string]struct{}, len(targetIDs))
	for _, id := range targetIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			targetSet[trimmed] = struct{}{}
		}
	}

	monitored := make([]*core.Record, 0, len(devices))
	monitoredIDs := make(map[string]struct{}, len(devices))
	for _, d := range devices {
		if len(targetSet) > 0 {
			if _, ok := targetSet[d.Id]; !ok {
				continue
			}
		}
		if d.GetBool("disabled") {
			continue
		}
		lastSeen := d.GetDateTime("last_seen").Time().UTC()
		if lastSeen.IsZero() {
			continue
		}
		monitored = append(monitored, d)
		monitoredIDs[d.Id] = struct{}{}
	}
	sort.Slice(monitored, func(i, j int) bool {
		return monitored[i].Id < monitored[j].Id
	})

	states := decodeDeviceAlertStates(rec)
	stateDirty := false
	for devID := range states {
		if _, ok := monitoredIDs[devID]; !ok {
			delete(states, devID)
			stateDirty = true
		}
	}

	offlineMinutes := rec.GetInt("offline_minutes")
	if offlineMinutes < protocol.MinOfflineMinutes {
		offlineMinutes = 15
	}
	offlineThreshold := time.Duration(offlineMinutes) * time.Minute
	notifyRecovery := rec.GetBool("notify_recovery")
	includeHealth := rec.GetBool("include_health_errors")
	channelIDs := rec.GetStringSlice("channels")

	var lastErr string
	var triggeredAt *time.Time
	markTriggered := func() {
		ts := now
		triggeredAt = &ts
	}

	for _, d := range monitored {
		st := states[d.Id]
		prev := st
		lastSeen := d.GetDateTime("last_seen").Time().UTC()
		online := isDeviceOnline(d, now)

		if !online {
			if now.Sub(lastSeen) >= offlineThreshold && !st.OfflineAlerted {
				if len(channelIDs) > 0 {
					msg := n.buildDeviceOfflineMessage(rec, d, lastSeen, now, loc)
					attempted, succeeded, firstErr := n.dispatchToChannels(ctx, ownerID, channelIDs, msg)
					if succeeded > 0 {
						st.OfflineAlerted = true
						st.OfflineSince = lastSeen.Format(time.RFC3339)
						markTriggered()
					} else if attempted == 0 {
						if lastErr == "" {
							lastErr = "no enabled notification channels linked"
						}
					} else if lastErr == "" {
						lastErr = firstErr
					}
				}
			}
		} else {
			if st.OfflineAlerted {
				if notifyRecovery && len(channelIDs) > 0 {
					var offlineSince time.Time
					if st.OfflineSince != "" {
						offlineSince, _ = time.Parse(time.RFC3339, st.OfflineSince)
					}
					msg := n.buildDeviceRecoveredMessage(rec, d, offlineSince, now, loc)
					attempted, succeeded, firstErr := n.dispatchToChannels(ctx, ownerID, channelIDs, msg)
					if succeeded > 0 {
						st.OfflineAlerted = false
						st.OfflineSince = ""
						markTriggered()
					} else if attempted == 0 {
						if lastErr == "" {
							lastErr = "no enabled notification channels linked"
						}
					} else if lastErr == "" {
						lastErr = firstErr
					}
				} else {
					st.OfflineAlerted = false
					st.OfflineSince = ""
				}
			}

			if includeHealth {
				sig, issues := extractDeviceHealthAnomaly(d, now)
				if sig != "" {
					if st.HealthSig == sig {
						st.HealthSeenCount++
					} else {
						st.HealthSig = sig
						st.HealthSeenCount = 1
						st.HealthAlerted = false
					}
					if st.HealthSeenCount >= 2 && !st.HealthAlerted && len(channelIDs) > 0 {
						msg := n.buildDeviceHealthErrorMessage(rec, d, issues, now, loc)
						attempted, succeeded, firstErr := n.dispatchToChannels(ctx, ownerID, channelIDs, msg)
						if succeeded > 0 {
							st.HealthAlerted = true
							markTriggered()
						} else if attempted == 0 {
							if lastErr == "" {
								lastErr = "no enabled notification channels linked"
							}
						} else if lastErr == "" {
							lastErr = firstErr
						}
					}
				} else if st.HealthAlerted {
					if notifyRecovery && len(channelIDs) > 0 {
						msg := n.buildDeviceHealthRecoveredMessage(rec, d, now, loc)
						attempted, succeeded, firstErr := n.dispatchToChannels(ctx, ownerID, channelIDs, msg)
						if succeeded > 0 {
							st.HealthSig = ""
							st.HealthSeenCount = 0
							st.HealthAlerted = false
							markTriggered()
						} else if attempted == 0 {
							if lastErr == "" {
								lastErr = "no enabled notification channels linked"
							}
						} else if lastErr == "" {
							lastErr = firstErr
						}
					} else {
						st.HealthSig = ""
						st.HealthSeenCount = 0
						st.HealthAlerted = false
					}
				} else if st.HealthSig != "" || st.HealthSeenCount != 0 {
					st.HealthSig = ""
					st.HealthSeenCount = 0
				}
			} else if st.HealthSig != "" || st.HealthSeenCount != 0 || st.HealthAlerted {
				st.HealthSig = ""
				st.HealthSeenCount = 0
				st.HealthAlerted = false
			}
		}

		if st != prev {
			stateDirty = true
			if st == (deviceAlertState{}) {
				delete(states, d.Id)
			} else {
				states[d.Id] = st
			}
		}
	}

	if stateDirty || triggeredAt != nil || lastErr != rec.GetString("last_error") {
		return updateDeviceAlertState(n.app, rec.Id, states, lastErr, triggeredAt)
	}
	return nil
}

func (n *notifier) buildDeviceOfflineMessage(rec, dev *core.Record, lastSeen, now time.Time, loc *time.Location) notify.Message {
	locale := rec.GetString("locale")
	if locale != "en" {
		locale = "zh"
	}
	ruleName := rec.GetString("name")
	deviceName := dev.GetString("name")
	scopeLabel := formatScopeLabel(rec.GetString("scope"), "", locale)
	tz := rec.GetString("tz")
	dur := formatDurationHuman(now.Sub(lastSeen), locale)
	lastSeenLocal := lastSeen.In(loc).Format("2006-01-02 15:04:05")

	var title, cardTitle, subtitle string
	var fields []notify.MessageField
	var lines []string
	if locale == "en" {
		title = fmt.Sprintf("[TokenPulse] Device Offline: %s (%s)", deviceName, dur)
		cardTitle = fmt.Sprintf("Device Offline: %s", deviceName)
		subtitle = fmt.Sprintf("%s · %s (%s)", ruleName, scopeLabel, tz)
		fields = []notify.MessageField{
			{Label: "Device", Value: deviceName, Code: true, Short: true},
			{Label: "Offline For", Value: dur, Code: true, Short: true},
			{Label: "Last Heartbeat", Value: lastSeenLocal, Code: true, Short: false},
		}
		lines = []string{
			fmt.Sprintf("Device: %s", deviceName),
			fmt.Sprintf("Offline duration: %s", dur),
			fmt.Sprintf("Last heartbeat: %s (%s)", lastSeenLocal, tz),
			fmt.Sprintf("Scope: %s", scopeLabel),
		}
	} else {
		title = fmt.Sprintf("[TokenPulse] 设备离线告警：%s（已离线 %s）", deviceName, dur)
		cardTitle = fmt.Sprintf("设备离线：%s", deviceName)
		subtitle = fmt.Sprintf("%s · %s（%s）", ruleName, scopeLabel, tz)
		fields = []notify.MessageField{
			{Label: "设备名称", Value: deviceName, Code: true, Short: true},
			{Label: "离线时长", Value: dur, Code: true, Short: true},
			{Label: "最后心跳", Value: lastSeenLocal, Code: true, Short: false},
		}
		lines = []string{
			fmt.Sprintf("设备名称：%s", deviceName),
			fmt.Sprintf("离线时长：%s", dur),
			fmt.Sprintf("最后心跳：%s（%s）", lastSeenLocal, tz),
			fmt.Sprintf("监控范围：%s", scopeLabel),
		}
	}

	return notify.Message{
		Event:     "device.offline",
		Locale:    locale,
		Severity:  "critical",
		Title:     title,
		CardTitle: cardTitle,
		Subtitle:  subtitle,
		Fields:    fields,
		Lines:     lines,
		Link:      n.dashboardLink(),
		Payload: map[string]any{
			"alert_id":        rec.Id,
			"alert_name":      ruleName,
			"scope":           rec.GetString("scope"),
			"device_name":     deviceName,
			"offline_seconds": int64(now.Sub(lastSeen).Seconds()),
			"last_seen_at":    lastSeen.UTC().Format(time.RFC3339),
			"tz":              tz,
		},
	}
}

func (n *notifier) buildDeviceRecoveredMessage(rec, dev *core.Record, offlineSince, now time.Time, loc *time.Location) notify.Message {
	locale := rec.GetString("locale")
	if locale != "en" {
		locale = "zh"
	}
	ruleName := rec.GetString("name")
	deviceName := dev.GetString("name")
	scopeLabel := formatScopeLabel(rec.GetString("scope"), "", locale)
	tz := rec.GetString("tz")
	recoveredLocal := now.In(loc).Format("2006-01-02 15:04:05")
	dur := ""
	if !offlineSince.IsZero() && now.After(offlineSince) {
		dur = formatDurationHuman(now.Sub(offlineSince), locale)
	}

	var title, cardTitle, subtitle string
	var fields []notify.MessageField
	var lines []string
	if locale == "en" {
		title = fmt.Sprintf("[TokenPulse] Device Back Online: %s", deviceName)
		cardTitle = fmt.Sprintf("Device Recovered: %s", deviceName)
		subtitle = fmt.Sprintf("%s · %s (%s)", ruleName, scopeLabel, tz)
		fields = []notify.MessageField{
			{Label: "Device", Value: deviceName, Code: true, Short: true},
			{Label: "Recovered At", Value: recoveredLocal, Code: true, Short: true},
		}
		lines = []string{
			fmt.Sprintf("Device: %s", deviceName),
			fmt.Sprintf("Recovered at: %s (%s)", recoveredLocal, tz),
		}
		if dur != "" {
			fields = append(fields, notify.MessageField{Label: "Downtime", Value: dur, Code: true, Short: true})
			lines = append(lines, fmt.Sprintf("Downtime: %s", dur))
		}
	} else {
		title = fmt.Sprintf("[TokenPulse] 设备恢复在线：%s", deviceName)
		cardTitle = fmt.Sprintf("设备已恢复在线：%s", deviceName)
		subtitle = fmt.Sprintf("%s · %s（%s）", ruleName, scopeLabel, tz)
		fields = []notify.MessageField{
			{Label: "设备名称", Value: deviceName, Code: true, Short: true},
			{Label: "恢复时间", Value: recoveredLocal, Code: true, Short: true},
		}
		lines = []string{
			fmt.Sprintf("设备名称：%s", deviceName),
			fmt.Sprintf("恢复时间：%s（%s）", recoveredLocal, tz),
		}
		if dur != "" {
			fields = append(fields, notify.MessageField{Label: "离线时长", Value: dur, Code: true, Short: true})
			lines = append(lines, fmt.Sprintf("离线时长：%s", dur))
		}
	}

	payload := map[string]any{
		"alert_id":     rec.Id,
		"alert_name":   ruleName,
		"scope":        rec.GetString("scope"),
		"device_name":  deviceName,
		"recovered_at": now.UTC().Format(time.RFC3339),
		"tz":           tz,
	}
	if !offlineSince.IsZero() && now.After(offlineSince) {
		payload["downtime_seconds"] = int64(now.Sub(offlineSince).Seconds())
	}

	return notify.Message{
		Event:     "device.recovered",
		Locale:    locale,
		Severity:  "ok",
		Title:     title,
		CardTitle: cardTitle,
		Subtitle:  subtitle,
		Fields:    fields,
		Lines:     lines,
		Link:      n.dashboardLink(),
		Payload:   payload,
	}
}

func (n *notifier) buildDeviceHealthErrorMessage(rec, dev *core.Record, issues []redactedHealthIssue, now time.Time, loc *time.Location) notify.Message {
	locale := rec.GetString("locale")
	if locale != "en" {
		locale = "zh"
	}
	ruleName := rec.GetString("name")
	deviceName := dev.GetString("name")
	scopeLabel := formatScopeLabel(rec.GetString("scope"), "", locale)
	tz := rec.GetString("tz")
	detectedLocal := now.In(loc).Format("2006-01-02 15:04:05")

	issueCodes := make([]string, 0, len(issues))
	secItems := make([]notify.MessageSectionItem, 0, len(issues))
	issueLines := make([]string, 0, len(issues))
	for _, iss := range issues {
		issueCodes = append(issueCodes, iss.code)
		lbl := iss.labelZH
		if locale == "en" {
			lbl = iss.labelEN
		}
		secItems = append(secItems, notify.MessageSectionItem{Name: lbl})
		issueLines = append(issueLines, lbl)
	}

	var title, cardTitle, subtitle, secTitle string
	var fields []notify.MessageField
	var lines []string
	if locale == "en" {
		title = fmt.Sprintf("[TokenPulse] Persistent Collection Error: %s", deviceName)
		cardTitle = fmt.Sprintf("Collection Health Warning: %s", deviceName)
		subtitle = fmt.Sprintf("%s · %s (%s)", ruleName, scopeLabel, tz)
		secTitle = "Detected Issues"
		fields = []notify.MessageField{
			{Label: "Device", Value: deviceName, Code: true, Short: true},
			{Label: "Detected At", Value: detectedLocal, Code: true, Short: true},
		}
		lines = []string{
			fmt.Sprintf("Device: %s", deviceName),
			fmt.Sprintf("Issues: %s", strings.Join(issueLines, ", ")),
			fmt.Sprintf("Detected at: %s (%s)", detectedLocal, tz),
		}
	} else {
		title = fmt.Sprintf("[TokenPulse] 采集异常告警：%s", deviceName)
		cardTitle = fmt.Sprintf("设备持续采集异常：%s", deviceName)
		subtitle = fmt.Sprintf("%s · %s（%s）", ruleName, scopeLabel, tz)
		secTitle = "异常详情"
		fields = []notify.MessageField{
			{Label: "设备名称", Value: deviceName, Code: true, Short: true},
			{Label: "检测时间", Value: detectedLocal, Code: true, Short: true},
		}
		lines = []string{
			fmt.Sprintf("设备名称：%s", deviceName),
			fmt.Sprintf("异常状态：%s", strings.Join(issueLines, "、")),
			fmt.Sprintf("检测时间：%s（%s）", detectedLocal, tz),
		}
	}

	return notify.Message{
		Event:     "device.health_error",
		Locale:    locale,
		Severity:  "warn",
		Title:     title,
		CardTitle: cardTitle,
		Subtitle:  subtitle,
		Fields:    fields,
		Sections:  []notify.MessageSection{{Title: secTitle, Items: secItems}},
		Lines:     lines,
		Link:      n.dashboardLink(),
		Payload: map[string]any{
			"alert_id":    rec.Id,
			"alert_name":  ruleName,
			"scope":       rec.GetString("scope"),
			"device_name": deviceName,
			"issues":      issueCodes,
			"detected_at": now.UTC().Format(time.RFC3339),
			"tz":          tz,
		},
	}
}

func (n *notifier) buildDeviceHealthRecoveredMessage(rec, dev *core.Record, now time.Time, loc *time.Location) notify.Message {
	locale := rec.GetString("locale")
	if locale != "en" {
		locale = "zh"
	}
	ruleName := rec.GetString("name")
	deviceName := dev.GetString("name")
	scopeLabel := formatScopeLabel(rec.GetString("scope"), "", locale)
	tz := rec.GetString("tz")
	recoveredLocal := now.In(loc).Format("2006-01-02 15:04:05")

	var title, cardTitle, subtitle string
	var fields []notify.MessageField
	var lines []string
	if locale == "en" {
		title = fmt.Sprintf("[TokenPulse] Collection Health Recovered: %s", deviceName)
		cardTitle = fmt.Sprintf("Collection Recovered: %s", deviceName)
		subtitle = fmt.Sprintf("%s · %s (%s)", ruleName, scopeLabel, tz)
		fields = []notify.MessageField{
			{Label: "Device", Value: deviceName, Code: true, Short: true},
			{Label: "Recovered At", Value: recoveredLocal, Code: true, Short: true},
		}
		lines = []string{
			fmt.Sprintf("Device: %s", deviceName),
			fmt.Sprintf("Collection health returned to normal at %s (%s)", recoveredLocal, tz),
		}
	} else {
		title = fmt.Sprintf("[TokenPulse] 采集健康恢复：%s", deviceName)
		cardTitle = fmt.Sprintf("设备采集已恢复正常：%s", deviceName)
		subtitle = fmt.Sprintf("%s · %s（%s）", ruleName, scopeLabel, tz)
		fields = []notify.MessageField{
			{Label: "设备名称", Value: deviceName, Code: true, Short: true},
			{Label: "恢复时间", Value: recoveredLocal, Code: true, Short: true},
		}
		lines = []string{
			fmt.Sprintf("设备名称：%s", deviceName),
			fmt.Sprintf("采集状态已于 %s（%s）恢复正常", recoveredLocal, tz),
		}
	}

	return notify.Message{
		Event:     "device.health_recovered",
		Locale:    locale,
		Severity:  "ok",
		Title:     title,
		CardTitle: cardTitle,
		Subtitle:  subtitle,
		Fields:    fields,
		Lines:     lines,
		Link:      n.dashboardLink(),
		Payload: map[string]any{
			"alert_id":     rec.Id,
			"alert_name":   ruleName,
			"scope":        rec.GetString("scope"),
			"device_name":  deviceName,
			"recovered_at": now.UTC().Format(time.RFC3339),
			"tz":           tz,
		},
	}
}
