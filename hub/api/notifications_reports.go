package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/TJRedwolf/tokenpulse/hub/notify"
	"github.com/TJRedwolf/tokenpulse/hub/pricing"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

func reportRecordToDTO(rec *core.Record) protocol.ReportScheduleDTO {
	channelIDs := rec.GetStringSlice("channels")
	if channelIDs == nil {
		channelIDs = []string{}
	}
	monthDay := rec.GetInt("month_day")
	if rec.GetString("frequency") == protocol.ReportFrequencyMonthly && monthDay == 0 {
		monthDay = 1
	}
	dto := protocol.ReportScheduleDTO{
		ID:          rec.Id,
		Name:        rec.GetString("name"),
		Scope:       rec.GetString("scope"),
		TeamGroup:   rec.GetString("team_group"),
		Frequency:   rec.GetString("frequency"),
		Hour:        rec.GetInt("hour"),
		Weekday:     rec.GetInt("weekday"),
		MonthDay:    monthDay,
		TZ:          rec.GetString("tz"),
		IncludeCost: rec.GetBool("include_cost"),
		Locale:      rec.GetString("locale"),
		ChannelIDs:  channelIDs,
		Enabled:     rec.GetBool("enabled"),
		LastError:   rec.GetString("last_error"),
	}
	if ts := rec.GetDateTime("last_sent_at").Time().UTC(); !ts.IsZero() {
		dto.LastSentAt = &ts
	}
	return dto
}

func handleListReportSchedules(e *core.RequestEvent) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	user, err := requireUserAuth(e)
	if err != nil {
		return err
	}
	recs, err := e.App.FindRecordsByFilter("report_schedules", "owner = {:owner}", "name", 0, 0, map[string]any{"owner": user.Id})
	if err != nil {
		return e.InternalServerError("Failed to list report schedules.", err)
	}
	out := make([]protocol.ReportScheduleDTO, 0, len(recs))
	for _, r := range recs {
		out = append(out, reportRecordToDTO(r))
	}
	return e.JSON(http.StatusOK, out)
}

func handleCreateReportSchedule(e *core.RequestEvent) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	user, err := requireUserAuth(e)
	if err != nil {
		return err
	}
	cnt, err := countOwnedRecords(e.App, "report_schedules", user.Id)
	if err != nil {
		return e.InternalServerError("Failed to check report schedule quota.", err)
	}
	if cnt >= maxReportsPerUser {
		return e.BadRequestError(fmt.Sprintf("Report schedule limit reached (max %d).", maxReportsPerUser), nil)
	}

	var req protocol.UpsertReportScheduleRequest
	if err := e.BindBody(&req); err != nil {
		return e.BadRequestError("Invalid report schedule payload.", err)
	}

	dto := protocol.ReportScheduleDTO{
		Scope:       protocol.NotifyScopePersonal,
		Frequency:   protocol.ReportFrequencyDaily,
		Hour:        9,
		Weekday:     1,
		MonthDay:    1,
		TZ:          "UTC",
		IncludeCost: true,
		Locale:      "zh",
		Enabled:     true,
	}
	if req.Name != nil {
		dto.Name = strings.TrimSpace(*req.Name)
	}
	if req.Scope != nil {
		dto.Scope = strings.TrimSpace(*req.Scope)
	}
	if req.TeamGroup != nil {
		dto.TeamGroup = strings.TrimSpace(*req.TeamGroup)
	}
	if req.Frequency != nil {
		dto.Frequency = strings.TrimSpace(*req.Frequency)
	}
	if req.Hour != nil {
		dto.Hour = *req.Hour
	}
	if req.Weekday != nil {
		dto.Weekday = *req.Weekday
	}
	if req.MonthDay != nil {
		dto.MonthDay = *req.MonthDay
	}
	if req.TZ != nil {
		dto.TZ = strings.TrimSpace(*req.TZ)
	}
	if req.IncludeCost != nil {
		dto.IncludeCost = *req.IncludeCost
	}
	if req.Locale != nil {
		dto.Locale = strings.TrimSpace(*req.Locale)
	}
	if req.Enabled != nil {
		dto.Enabled = *req.Enabled
	}

	tg, forbidden, err := validateScopePermission(e, user, dto.Scope, dto.TeamGroup)
	if err != nil {
		return scopePermissionError(e, forbidden, err)
	}
	dto.TeamGroup = tg

	chIDs, err := validateOwnedChannels(e.App, user.Id, req.ChannelIDs)
	if err != nil {
		return e.BadRequestError(err.Error(), nil)
	}
	dto.ChannelIDs = chIDs

	if err := protocol.ValidateReportSchedule(dto); err != nil {
		return e.BadRequestError(err.Error(), nil)
	}

	col, err := e.App.FindCollectionByNameOrId("report_schedules")
	if err != nil {
		return e.InternalServerError("Report schedules collection not found.", err)
	}
	rec := core.NewRecord(col)
	rec.Set("owner", user.Id)
	rec.Set("name", dto.Name)
	rec.Set("scope", dto.Scope)
	rec.Set("team_group", dto.TeamGroup)
	rec.Set("frequency", dto.Frequency)
	rec.Set("hour", dto.Hour)
	rec.Set("weekday", dto.Weekday)
	rec.Set("month_day", dto.MonthDay)
	rec.Set("tz", dto.TZ)
	rec.Set("include_cost", dto.IncludeCost)
	rec.Set("locale", dto.Locale)
	rec.Set("channels", dto.ChannelIDs)
	rec.Set("enabled", dto.Enabled)

	if err := e.App.Save(rec); err != nil {
		return e.InternalServerError("Failed to create report schedule.", err)
	}
	return e.JSON(http.StatusCreated, reportRecordToDTO(rec))
}

func handleUpdateReportSchedule(e *core.RequestEvent) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	user, err := requireUserAuth(e)
	if err != nil {
		return err
	}
	rec, err := e.App.FindRecordById("report_schedules", e.Request.PathValue("id"))
	if err != nil || rec == nil || rec.GetString("owner") != user.Id {
		return e.NotFoundError("Report schedule not found.", nil)
	}

	var req protocol.UpsertReportScheduleRequest
	if err := e.BindBody(&req); err != nil {
		return e.BadRequestError("Invalid report schedule payload.", err)
	}

	dto := reportRecordToDTO(rec)
	resetSchedule := false
	clearErr := false
	if req.Name != nil {
		dto.Name = strings.TrimSpace(*req.Name)
	}
	if req.Scope != nil && strings.TrimSpace(*req.Scope) != dto.Scope {
		dto.Scope = strings.TrimSpace(*req.Scope)
		resetSchedule = true
	}
	if req.TeamGroup != nil && strings.TrimSpace(*req.TeamGroup) != dto.TeamGroup {
		dto.TeamGroup = strings.TrimSpace(*req.TeamGroup)
		resetSchedule = true
	}
	if req.Frequency != nil && strings.TrimSpace(*req.Frequency) != dto.Frequency {
		dto.Frequency = strings.TrimSpace(*req.Frequency)
		resetSchedule = true
	}
	if req.Hour != nil {
		dto.Hour = *req.Hour
	}
	if req.Weekday != nil {
		dto.Weekday = *req.Weekday
	}
	if req.MonthDay != nil {
		dto.MonthDay = *req.MonthDay
	}
	if dto.Frequency == protocol.ReportFrequencyMonthly && dto.MonthDay == 0 {
		dto.MonthDay = 1
	}
	if req.TZ != nil && strings.TrimSpace(*req.TZ) != dto.TZ {
		dto.TZ = strings.TrimSpace(*req.TZ)
		resetSchedule = true
	}
	if req.IncludeCost != nil {
		dto.IncludeCost = *req.IncludeCost
	}
	if req.Locale != nil {
		dto.Locale = strings.TrimSpace(*req.Locale)
	}
	if req.Enabled != nil {
		dto.Enabled = *req.Enabled
		clearErr = true
	}
	if req.ChannelIDs != nil {
		chIDs, err := validateOwnedChannels(e.App, user.Id, req.ChannelIDs)
		if err != nil {
			return e.BadRequestError(err.Error(), nil)
		}
		dto.ChannelIDs = chIDs
		clearErr = true
	}

	tg, forbidden, err := validateScopePermission(e, user, dto.Scope, dto.TeamGroup)
	if err != nil {
		return scopePermissionError(e, forbidden, err)
	}
	dto.TeamGroup = tg

	if err := protocol.ValidateReportSchedule(dto); err != nil {
		return e.BadRequestError(err.Error(), nil)
	}

	chIDsJSON, err := json.Marshal(nonNilStrings(dto.ChannelIDs))
	if err != nil {
		return e.InternalServerError("Failed to encode channels.", err)
	}

	// Column-level UPDATE avoids clobbering concurrent scheduler state
	// (last_period, last_sent_at, last_error) when not resetting.
	setClauses := []string{
		"name = {:name}",
		"scope = {:scope}",
		"team_group = {:team_group}",
		"frequency = {:frequency}",
		"hour = {:hour}",
		"weekday = {:weekday}",
		"month_day = {:month_day}",
		"tz = {:tz}",
		"include_cost = {:include_cost}",
		"locale = {:locale}",
		"channels = {:channels}",
		"enabled = {:enabled}",
	}
	params := dbx.Params{
		"id":           rec.Id,
		"name":         dto.Name,
		"scope":        dto.Scope,
		"team_group":   dto.TeamGroup,
		"frequency":    dto.Frequency,
		"hour":         dto.Hour,
		"weekday":      dto.Weekday,
		"month_day":    dto.MonthDay,
		"tz":           dto.TZ,
		"include_cost": dto.IncludeCost,
		"locale":       dto.Locale,
		"channels":     string(chIDsJSON),
		"enabled":      dto.Enabled,
	}
	if resetSchedule {
		setClauses = append(setClauses, "last_period = {:last_period}", "last_error = {:last_error}")
		params["last_period"] = ""
		params["last_error"] = ""
	} else if clearErr {
		setClauses = append(setClauses, "last_error = {:last_error}")
		params["last_error"] = ""
	}

	query := "UPDATE report_schedules SET " + strings.Join(setClauses, ", ") + " WHERE id = {:id}"
	if _, err := e.App.DB().NewQuery(query).Bind(params).Execute(); err != nil {
		return e.InternalServerError("Failed to update report schedule.", err)
	}
	if refreshed, err := e.App.FindRecordById("report_schedules", rec.Id); err == nil && refreshed != nil {
		rec = refreshed
	}
	return e.JSON(http.StatusOK, reportRecordToDTO(rec))
}

func handleDeleteReportSchedule(e *core.RequestEvent) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	user, err := requireUserAuth(e)
	if err != nil {
		return err
	}
	rec, err := e.App.FindRecordById("report_schedules", e.Request.PathValue("id"))
	if err != nil || rec == nil || rec.GetString("owner") != user.Id {
		return e.NotFoundError("Report schedule not found.", nil)
	}
	if err := e.App.Delete(rec); err != nil {
		return e.InternalServerError("Failed to delete report schedule.", err)
	}
	return e.NoContent(http.StatusNoContent)
}

func handleSendReportNow(pricingSvc *pricing.Service, sender *notify.Sender) func(*core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		e.Response.Header().Set("Cache-Control", "no-store")
		user, err := requireUserAuth(e)
		if err != nil {
			return err
		}
		rec, err := e.App.FindRecordById("report_schedules", e.Request.PathValue("id"))
		if err != nil || rec == nil || rec.GetString("owner") != user.Id {
			return e.NotFoundError("Report schedule not found.", nil)
		}

		n := newNotifierWithSender(e.App, pricingSvc, sender)
		now := time.Now().UTC()
		msg, err := n.buildReportMessage(e.Request.Context(), rec, now)
		if err != nil {
			return e.JSON(http.StatusOK, protocol.NotificationActionResponse{OK: false, Error: notify.SanitizeError(err)})
		}
		channelIDs := rec.GetStringSlice("channels")
		attempted, succeeded, firstErr := n.dispatchToChannels(e.Request.Context(), user.Id, channelIDs, msg)
		if attempted == 0 {
			return e.JSON(http.StatusOK, protocol.NotificationActionResponse{OK: false, Error: "no enabled notification channels linked"})
		}
		if succeeded == 0 {
			return e.JSON(http.StatusOK, protocol.NotificationActionResponse{OK: false, Error: firstErr})
		}
		return e.JSON(http.StatusOK, protocol.NotificationActionResponse{OK: true})
	}
}

// --- Device Health Alerts ---

func updateReportScheduleSent(app core.App, id, lastPeriod string, sentAt time.Time) error {
	_, err := app.DB().NewQuery(`
		UPDATE report_schedules
		SET last_period = {:last_period},
			last_sent_at = {:last_sent_at},
			last_error = ''
		WHERE id = {:id}
	`).Bind(dbx.Params{
		"id":           id,
		"last_period":  lastPeriod,
		"last_sent_at": sentAt.UTC().Format(sqliteTimeLayout),
	}).Execute()
	return err
}

func updateReportScheduleError(app core.App, id, lastErr string) error {
	_, err := app.DB().NewQuery(`
		UPDATE report_schedules
		SET last_error = {:last_error}
		WHERE id = {:id}
	`).Bind(dbx.Params{
		"id":         id,
		"last_error": lastErr,
	}).Execute()
	return err
}

func reportWindow(frequency string, loc *time.Location, now time.Time) (current analyticsWindow, prior analyticsWindow, periodKey string, label string, err error) {
	nowLocal := now.In(loc)
	today := calendarDay(nowLocal)

	switch frequency {
	case protocol.ReportFrequencyDaily:
		cur, prev, err := calendarWindows("yesterday", "", "", nowLocal)
		if err != nil {
			return analyticsWindow{}, analyticsWindow{}, "", "", err
		}
		targetDay := today.AddDate(0, 0, -1)
		dayStr := targetDay.Format(time.DateOnly)
		return cur, prev, "daily:" + dayStr, dayStr, nil
	case protocol.ReportFrequencyWeekly:
		cur, prev, err := calendarWindows("last_week", "", "", nowLocal)
		if err != nil {
			return analyticsWindow{}, analyticsWindow{}, "", "", err
		}
		thisMonday := today.AddDate(0, 0, -(int(today.Weekday())+6)%7)
		lastMonday := thisMonday.AddDate(0, 0, -7)
		lastSunday := thisMonday.AddDate(0, 0, -1)
		key := "weekly:" + lastMonday.Format(time.DateOnly)
		lbl := lastMonday.Format(time.DateOnly) + " ~ " + lastSunday.Format(time.DateOnly)
		return cur, prev, key, lbl, nil
	case protocol.ReportFrequencyMonthly:
		cur, prev, err := calendarWindows("last_month", "", "", nowLocal)
		if err != nil {
			return analyticsWindow{}, analyticsWindow{}, "", "", err
		}
		firstOfThisMonth := today.AddDate(0, 0, 1-today.Day())
		lastMonth := firstOfThisMonth.AddDate(0, -1, 0)
		ym := lastMonth.Format("2006-01")
		return cur, prev, "monthly:" + ym, ym, nil
	default:
		return analyticsWindow{}, analyticsWindow{}, "", "", fmt.Errorf("invalid report frequency %q", frequency)
	}
}

func isReportDue(frequency string, hour, weekday, monthDay int, loc *time.Location, now time.Time) bool {
	nowLocal := now.In(loc)
	switch frequency {
	case protocol.ReportFrequencyDaily:
		return nowLocal.Hour() >= hour
	case protocol.ReportFrequencyWeekly:
		curWeekday := (int(nowLocal.Weekday())+6)%7 + 1 // Monday=1 .. Sunday=7
		return curWeekday > weekday || (curWeekday == weekday && nowLocal.Hour() >= hour)
	case protocol.ReportFrequencyMonthly:
		if monthDay < protocol.MinReportMonthDay || monthDay > protocol.MaxReportMonthDay {
			monthDay = 1
		}
		return nowLocal.Day() > monthDay || (nowLocal.Day() == monthDay && nowLocal.Hour() >= hour)
	default:
		return false
	}
}

func (n *notifier) evaluateReport(ctx context.Context, rec *core.Record) error {
	now := n.now().UTC()
	loc, err := protocol.ValidateTimeZone(rec.GetString("tz"))
	if err != nil {
		_ = updateReportScheduleError(n.app, rec.Id, notify.SanitizeError(err))
		return nil
	}
	freq := rec.GetString("frequency")
	if !isReportDue(freq, rec.GetInt("hour"), rec.GetInt("weekday"), rec.GetInt("month_day"), loc, now) {
		return nil
	}
	_, _, periodKey, _, err := reportWindow(freq, loc, now)
	if err != nil {
		return err
	}
	if rec.GetString("last_period") == periodKey {
		return nil
	}

	msg, err := n.buildReportMessage(ctx, rec, now)
	if err != nil {
		_ = updateReportScheduleError(n.app, rec.Id, notify.SanitizeError(err))
		return nil
	}

	channelIDs := rec.GetStringSlice("channels")
	attempted, succeeded, firstErr := n.dispatchToChannels(ctx, rec.GetString("owner"), channelIDs, msg)
	if succeeded > 0 {
		return updateReportScheduleSent(n.app, rec.Id, periodKey, now)
	}
	if attempted == 0 {
		return updateReportScheduleError(n.app, rec.Id, "no enabled notification channels linked")
	}
	return updateReportScheduleError(n.app, rec.Id, firstErr)
}

func (n *notifier) buildReportMessage(ctx context.Context, rec *core.Record, now time.Time) (notify.Message, error) {
	loc, err := protocol.ValidateTimeZone(rec.GetString("tz"))
	if err != nil {
		return notify.Message{}, err
	}
	freq := rec.GetString("frequency")
	curWin, priorWin, periodKey, periodLabel, err := reportWindow(freq, loc, now)
	if err != nil {
		return notify.Message{}, err
	}
	owners, isAll, err := n.scopeOwners(rec.GetString("owner"), rec.GetString("scope"), rec.GetString("team_group"))
	if err != nil {
		return notify.Message{}, err
	}

	var curStats, priorStats periodStats
	if isAll || len(owners) > 0 {
		rollupsReady, hasArchive, err := rollupCoverage(ctx, n.app)
		if err != nil {
			return notify.Message{}, err
		}
		visWhere, visParams := buildVisibilityWhere(isAll, owners)
		scope := analyticsScope{
			app:            n.app,
			pricing:        n.pricing,
			where:          visWhere,
			params:         visParams,
			archived:       hasArchive,
			rollupsReady:   rollupsReady,
			skipTimeseries: true,
			now:            now.UTC(),
		}
		curStats, err = scope.queryPeriod(ctx, curWin, true)
		if err != nil {
			return notify.Message{}, err
		}
		priorStats, err = scope.queryPeriod(ctx, priorWin, true)
		if err != nil {
			return notify.Message{}, err
		}
	}

	locale := rec.GetString("locale")
	if locale != "en" {
		locale = "zh"
	}
	includeCost := rec.GetBool("include_cost")
	name := rec.GetString("name")
	scopeName := rec.GetString("scope")
	teamGroup := rec.GetString("team_group")

	topTools := reportTopThree(curStats.byTool)
	topModels := reportTopThree(mergeModelBreakdown(curStats.byModel))

	eventName := "report.daily"
	switch freq {
	case protocol.ReportFrequencyWeekly:
		eventName = "report.weekly"
	case protocol.ReportFrequencyMonthly:
		eventName = "report.monthly"
	}

	title := fmt.Sprintf("[TokenPulse] %s (%s)", name, periodLabel)
	scopeLabel := formatScopeLabel(scopeName, teamGroup, locale)
	cardTitle := fmt.Sprintf("%s · %s", name, periodLabel)
	subtitle := fmt.Sprintf("%s · %s", scopeLabel, rec.GetString("tz"))

	lines := make([]string, 0, 8)
	fields := make([]notify.MessageField, 0, 4)
	sections := make([]notify.MessageSection, 0, 2)
	lines = append(lines, notifyLine(locale, "scope", scopeLabel))

	tokDelta := formatDeltaPct(float64(curStats.kpi.TotalTokens), float64(priorStats.kpi.TotalTokens))
	tokDisplay := formatTokensCompact(curStats.kpi.TotalTokens) + tokDelta
	lines = append(lines, notifyLine(locale, "tokens", tokDisplay))
	fields = append(fields, notify.MessageField{
		Label: notifyLabel(locale, "tokens"),
		Value: tokDisplay,
		Code:  true,
		Short: true,
	})

	curCost := reportCost{
		usd:         curStats.kpi.TotalCostUSD,
		partial:     curStats.kpi.PartialCost,
		unavailable: isPeriodCostUnavailable(curStats),
	}
	priorCost := reportCost{
		usd:         priorStats.kpi.TotalCostUSD,
		partial:     priorStats.kpi.PartialCost,
		unavailable: isPeriodCostUnavailable(priorStats),
	}
	if includeCost {
		costDisplay := formatReportCost(locale, curCost, priorCost)
		lines = append(lines, notifyLine(locale, "cost", costDisplay))
		fields = append(fields, notify.MessageField{
			Label: notifyLabel(locale, "cost"),
			Value: costDisplay,
			Code:  true,
			Short: true,
		})
	}

	recordsDisplay := fmt.Sprintf("%d", curStats.kpi.RecordCount)
	cacheDisplay := fmt.Sprintf("%.1f%%", curStats.kpi.CacheHitRate*100)
	lines = append(lines, notifyLine(locale, "records", recordsDisplay))
	lines = append(lines, notifyLine(locale, "cache", cacheDisplay))
	fields = append(fields,
		notify.MessageField{Label: notifyLabel(locale, "records"), Value: recordsDisplay, Code: true, Short: true},
		notify.MessageField{Label: notifyLabel(locale, "cache"), Value: cacheDisplay, Code: true, Short: true},
	)

	if len(topTools) > 0 {
		parts := make([]string, 0, len(topTools))
		items := make([]notify.MessageSectionItem, 0, len(topTools))
		for _, item := range topTools {
			tok := formatTokensCompact(item.TotalTokens)
			parts = append(parts, fmt.Sprintf("%s (%s)", item.Key, tok))
			items = append(items, notify.MessageSectionItem{Name: item.Key, Value: tok})
		}
		lines = append(lines, notifyLine(locale, "top_tools", strings.Join(parts, ", ")))
		sections = append(sections, notify.MessageSection{
			Title: notifyLabel(locale, "top_tools"),
			Items: items,
		})
	}
	if len(topModels) > 0 {
		parts := make([]string, 0, len(topModels))
		items := make([]notify.MessageSectionItem, 0, len(topModels))
		for _, item := range topModels {
			tok := formatTokensCompact(item.TotalTokens)
			parts = append(parts, fmt.Sprintf("%s (%s)", item.Key, tok))
			items = append(items, notify.MessageSectionItem{Name: item.Key, Value: tok})
		}
		lines = append(lines, notifyLine(locale, "top_models", strings.Join(parts, ", ")))
		sections = append(sections, notify.MessageSection{
			Title: notifyLabel(locale, "top_models"),
			Items: items,
		})
	}

	data := map[string]any{
		"report_id":         rec.Id,
		"report_name":       name,
		"scope":             scopeName,
		"frequency":         freq,
		"period_key":        periodKey,
		"period_label":      periodLabel,
		"tz":                rec.GetString("tz"),
		"total_tokens":      curStats.kpi.TotalTokens,
		"prev_total_tokens": priorStats.kpi.TotalTokens,
		"record_count":      curStats.kpi.RecordCount,
		"cache_hit_rate":    curStats.kpi.CacheHitRate,
		"top_tools":         reportTopPayload("tool", topTools, includeCost),
		"top_models":        reportTopPayload("model", topModels, includeCost),
	}
	if includeCost {
		data["total_cost_usd"] = curCost.usd
		data["prev_total_cost_usd"] = priorCost.usd
		data["cost_partial"] = curCost.partial
		data["prior_cost_partial"] = priorCost.partial
		data["prior_cost_unavailable"] = priorCost.unavailable
		if curCost.unavailable {
			data["cost_unavailable"] = true
		}
	}

	return notify.Message{
		Event:     eventName,
		Locale:    locale,
		Severity:  "info",
		Title:     title,
		CardTitle: cardTitle,
		Subtitle:  subtitle,
		Fields:    fields,
		Sections:  sections,
		Lines:     lines,
		Link:      n.dashboardLink(),
		Payload:   data,
	}, nil
}

func reportTopThree(items []protocol.BreakdownItem) []protocol.BreakdownItem {
	const limit = 3
	top := make([]protocol.BreakdownItem, 0, limit)
	for _, item := range items {
		if item.TotalTokens <= 0 {
			continue
		}
		item.Key = strings.TrimSpace(item.Key)
		if item.Key == "" {
			item.Key = "unknown"
		}
		top = append(top, item)
		if len(top) == limit {
			break
		}
	}
	return top
}

func reportTopPayload(nameKey string, items []protocol.BreakdownItem, includeCost bool) []map[string]any {
	payload := make([]map[string]any, 0, len(items))
	for _, item := range items {
		entry := map[string]any{nameKey: item.Key, "total_tokens": item.TotalTokens}
		if includeCost {
			missing := item.CostUnavailable || item.PartialCost
			entry["cost_usd"] = item.CostUSD
			entry["cost_unavailable"] = missing && item.CostUSD == 0
			entry["cost_partial"] = missing && item.CostUSD > 0
		}
		payload = append(payload, entry)
	}
	return payload
}

type reportCost struct {
	usd         float64
	partial     bool
	unavailable bool
}

func formatReportCost(locale string, cur, prior reportCost) string {
	if cur.unavailable {
		if locale == "en" {
			return "N/A (unpriced)"
		}
		return "暂无定价"
	}
	amount := formatUSD(cur.usd)
	if cur.partial {
		if locale == "en" {
			return amount + " (partial pricing)"
		}
		return amount + "（部分计价）"
	}
	if prior.unavailable || prior.partial {
		return amount
	}
	return amount + formatDeltaPct(cur.usd, prior.usd)
}
