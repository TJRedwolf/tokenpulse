package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/TJRedwolf/tokenpulse/hub/notify"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

type deviceAlertState struct {
	OfflineAlerted  bool   `json:"offline_alerted,omitempty"`
	OfflineSince    string `json:"offline_since,omitempty"`
	HealthSig       string `json:"health_sig,omitempty"`
	HealthSeenCount int    `json:"health_seen_count,omitempty"`
	HealthAlerted   bool   `json:"health_alerted,omitempty"`
}

// PATCH can reset a rule while a check is in flight. Match the inputs and
// original state in the UPDATE itself so stale results are discarded atomically.
func updateDeviceAlertIfCurrent(app core.App, rec *core.Record, changes dbx.Params) error {
	applied, err := tryUpdateDeviceAlert(app, rec, changes)
	if _, hasState := changes["device_states"]; err != nil || applied || !hasState {
		return err
	}
	// Delivery may have succeeded. Retry only the write, never the dispatch.
	return app.RunInTransaction(func(tx core.App) error {
		current, err := tx.FindRecordById("device_alerts", rec.Id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		// The raw state comparison includes the reset version. Treat an unset
		// target list and an empty one identically, as PATCH normalizes the former.
		if current.GetString("owner") != rec.GetString("owner") ||
			current.GetString("scope") != rec.GetString("scope") ||
			!slices.Equal(decodeStringSlice(current.Get("device_ids")), decodeStringSlice(rec.Get("device_ids"))) ||
			current.GetString("device_states") != rec.GetString("device_states") {
			return nil
		}
		if current.GetString("last_error") != rec.GetString("last_error") ||
			current.GetBool("enabled") != rec.GetBool("enabled") ||
			!slices.Equal(current.GetStringSlice("channels"), rec.GetStringSlice("channels")) {
			delete(changes, "last_error")
		}
		applied, err := tryUpdateDeviceAlert(tx, current, changes)
		if err != nil {
			return err
		}
		if !applied {
			return errors.New("device alert changed during state retry")
		}
		return nil
	})
}

func tryUpdateDeviceAlert(app core.App, rec *core.Record, changes dbx.Params) (bool, error) {
	channels, err := json.Marshal(nonNilStrings(rec.GetStringSlice("channels")))
	if err != nil {
		return false, err
	}
	result, err := app.DB().Update("device_alerts", changes, dbx.And(
		dbx.HashExp{
			"id":                    rec.Id,
			"owner":                 rec.GetString("owner"),
			"scope":                 rec.GetString("scope"),
			"enabled":               rec.GetBool("enabled"),
			"offline_minutes":       rec.GetInt("offline_minutes"),
			"notify_recovery":       rec.GetBool("notify_recovery"),
			"include_health_errors": rec.GetBool("include_health_errors"),
			"channels":              string(channels),
			"last_error":            rec.GetString("last_error"),
		},
		// PocketBase exposes unset JSON columns as the text "null".
		dbx.NewExp(`COALESCE(device_ids, 'null') = {:ids} AND COALESCE(device_states, 'null') = {:previous}`,
			dbx.Params{"ids": rec.GetString("device_ids"), "previous": rec.GetString("device_states")}),
	)).Execute()
	if err != nil {
		return false, err
	}
	rows, err := result.RowsAffected()
	return rows > 0, err
}

func updateDeviceAlertState(app core.App, rec *core.Record, states map[string]deviceAlertState, lastErr string, triggeredAt *time.Time) error {
	if states == nil {
		states = map[string]deviceAlertState{}
	}
	encoded, err := json.Marshal(states)
	if err != nil {
		return err
	}
	changes := dbx.Params{
		"device_states": dbx.NewExp(`CASE WHEN json_type(device_states, '$._reset') = 'object'
			THEN json_set({:states}, '$._reset', json_extract(device_states, '$._reset'))
			ELSE {:states} END`, dbx.Params{"states": string(encoded)}),
		"last_error": lastErr,
	}
	if triggeredAt != nil {
		changes["last_triggered_at"] = triggeredAt.UTC().Format(sqliteTimeLayout)
	}
	return updateDeviceAlertIfCurrent(app, rec, changes)
}

func updateDeviceAlertError(app core.App, rec *core.Record, lastErr string) error {
	return updateDeviceAlertIfCurrent(app, rec, dbx.Params{"last_error": lastErr})
}

func decodeDeviceAlertStates(rec *core.Record) map[string]deviceAlertState {
	out := make(map[string]deviceAlertState)
	if rec == nil {
		return out
	}
	_ = rec.UnmarshalJSONField("device_states", &out)
	delete(out, "_reset")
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

type deviceHealthStatus uint8

const (
	deviceHealthUnknown deviceHealthStatus = iota
	deviceHealthHealthy
	deviceHealthAnomalous
)

// Only a valid, fresh snapshot can confirm recovery. Anomalies also carry a
// deterministic redacted signature and issue list (never paths or raw errors).
func extractDeviceHealthAnomaly(d *core.Record, now time.Time) (deviceHealthStatus, string, []redactedHealthIssue) {
	if d == nil {
		return deviceHealthUnknown, "", nil
	}
	var snapshot struct {
		storedCollectionHealth
		Offline bool `json:"offline"`
	}
	if err := d.UnmarshalJSONField("collection_health", &snapshot); err != nil || snapshot.Offline {
		return deviceHealthUnknown, "", nil
	}
	if snapshot.ReceivedAt.IsZero() || snapshot.Health == nil || protocol.ValidateCollectionHealth(snapshot.Health) != nil {
		return deviceHealthUnknown, "", nil
	}
	freshFor := 3 * 30 * time.Second
	if snapshot.Health.HeartbeatIntervalMS > 0 {
		freshFor = 3 * time.Duration(snapshot.Health.HeartbeatIntervalMS) * time.Millisecond
	}
	if now.Sub(snapshot.ReceivedAt) > freshFor || snapshot.ReceivedAt.After(now.Add(maxFutureUsageSkew)) {
		return deviceHealthUnknown, "", nil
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
		return deviceHealthHealthy, "", nil
	}
	return deviceHealthAnomalous, strings.Join(sigParts, "|"), issues
}

func (n *notifier) evaluateDeviceAlert(ctx context.Context, rec *core.Record) error {
	return n.evaluateDeviceAlertWithDispatch(ctx, rec, n.dispatchToChannels)
}

func (n *notifier) evaluateDeviceAlertWithDispatch(
	ctx context.Context, rec *core.Record,
	dispatch func(context.Context, string, []string, notify.Message) (attempted, succeeded int, firstErr string),
) error {
	now := n.now().UTC()
	ownerID := rec.GetString("owner")
	scope := rec.GetString("scope")
	if scope != protocol.NotifyScopePersonal && scope != protocol.NotifyScopeGlobal {
		_ = updateDeviceAlertError(n.app, rec, "invalid device alert scope")
		return nil
	}
	owners, isAll, err := n.scopeOwners(ownerID, scope, "")
	if err != nil {
		_ = updateDeviceAlertError(n.app, rec, notify.SanitizeError(err))
		return nil
	}
	loc, err := protocol.ValidateTimeZone(rec.GetString("tz"))
	if err != nil {
		_ = updateDeviceAlertError(n.app, rec, notify.SanitizeError(err))
		return nil
	}

	devices, err := findDevicesByOwners(n.app, owners, isAll)
	if err != nil {
		_ = updateDeviceAlertError(n.app, rec, notify.SanitizeError(err))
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
		if ctx.Err() != nil {
			break
		}
		st := states[d.Id]
		prev := st
		lastSeen := d.GetDateTime("last_seen").Time().UTC()
		online := isDeviceOnline(d, now)

		if !online {
			// Going offline breaks a pending streak but cannot confirm recovery.
			if !st.HealthAlerted {
				st.HealthSig = ""
				st.HealthSeenCount = 0
			}
			if now.Sub(lastSeen) >= offlineThreshold && !st.OfflineAlerted {
				if len(channelIDs) > 0 {
					msg := n.buildDeviceOfflineMessage(rec, d, lastSeen, now, loc)
					attempted, succeeded, firstErr := dispatch(ctx, ownerID, channelIDs, msg)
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
					attempted, succeeded, firstErr := dispatch(ctx, ownerID, channelIDs, msg)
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
				status, sig, issues := extractDeviceHealthAnomaly(d, now)
				if status == deviceHealthAnomalous {
					if st.HealthSig == sig {
						st.HealthSeenCount++
					} else {
						st.HealthSig = sig
						st.HealthSeenCount = 1
					}
					if st.HealthSeenCount >= 2 && !st.HealthAlerted && len(channelIDs) > 0 {
						msg := n.buildDeviceHealthErrorMessage(rec, d, issues, now, loc)
						attempted, succeeded, firstErr := dispatch(ctx, ownerID, channelIDs, msg)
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
				} else if status == deviceHealthHealthy {
					if st.HealthAlerted {
						if notifyRecovery && len(channelIDs) > 0 {
							msg := n.buildDeviceHealthRecoveredMessage(rec, d, now, loc)
							attempted, succeeded, firstErr := dispatch(ctx, ownerID, channelIDs, msg)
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
				} else if !st.HealthAlerted && (st.HealthSig != "" || st.HealthSeenCount != 0) {
					// Unknown snapshots break a pending streak but leave active alerts intact.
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
		return updateDeviceAlertState(n.app, rec, states, lastErr, triggeredAt)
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
