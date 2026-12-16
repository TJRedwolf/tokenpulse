package api

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/TJRedwolf/tokenpulse/hub/notify"
	"github.com/TJRedwolf/tokenpulse/hub/pricing"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

const (
	defaultNotifyInterval = 5 * time.Minute
	minNotifyInterval     = 1 * time.Minute
	maxNotifyInterval     = 60 * time.Minute
)

func notificationInterval() time.Duration {
	raw := strings.TrimSpace(os.Getenv("TOKENPULSE_NOTIFY_INTERVAL"))
	if raw == "" {
		return defaultNotifyInterval
	}
	var d time.Duration
	if parsed, err := time.ParseDuration(raw); err == nil {
		d = parsed
	} else if mins, err := strconv.Atoi(raw); err == nil && mins > 0 {
		d = time.Duration(mins) * time.Minute
	} else {
		return defaultNotifyInterval
	}
	if d < minNotifyInterval {
		return minNotifyInterval
	}
	if d > maxNotifyInterval {
		return maxNotifyInterval
	}
	return d
}

// StartNotificationLoop launches the background budget evaluation and scheduled report loop.
func StartNotificationLoop(ctx context.Context, app core.App, pricingSvc *pricing.Service) {
	if app == nil {
		return
	}
	n := newNotifier(app, pricingSvc)
	interval := notificationInterval()

	go func() {
		initTimer := time.NewTimer(1 * time.Minute)
		select {
		case <-ctx.Done():
			initTimer.Stop()
			return
		case <-initTimer.C:
			n.runOnce(ctx)
		}

		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				n.runOnce(ctx)
			}
		}
	}()
}

type notifier struct {
	app     core.App
	pricing *pricing.Service
	sender  *notify.Sender
	now     func() time.Time
	mu      sync.Mutex
}

func newNotifier(app core.App, pricingSvc *pricing.Service) *notifier {
	return newNotifierWithSender(app, pricingSvc, notify.NewSender(notify.AllowPrivateFromEnv()))
}

func newNotifierWithSender(app core.App, pricingSvc *pricing.Service, sender *notify.Sender) *notifier {
	return &notifier{
		app:     app,
		pricing: pricingSvc,
		sender:  sender,
		now:     func() time.Time { return time.Now().UTC() },
	}
}

func updateBudgetEvaluationState(app core.App, id, alertPeriod string, alertLevel int, lastErr string, evaluatedAt time.Time) error {
	_, err := app.DB().NewQuery(`
		UPDATE budgets
		SET alert_period = {:alert_period},
			alert_level = {:alert_level},
			last_error = {:last_error},
			last_evaluated_at = {:last_evaluated_at}
		WHERE id = {:id}
	`).Bind(dbx.Params{
		"id":                id,
		"alert_period":      alertPeriod,
		"alert_level":       alertLevel,
		"last_error":        lastErr,
		"last_evaluated_at": evaluatedAt.UTC().Format(sqliteTimeLayout),
	}).Execute()
	return err
}

func updateBudgetEvaluationError(app core.App, id, lastErr string, evaluatedAt time.Time) error {
	_, err := app.DB().NewQuery(`
		UPDATE budgets
		SET last_error = {:last_error},
			last_evaluated_at = {:last_evaluated_at}
		WHERE id = {:id}
	`).Bind(dbx.Params{
		"id":                id,
		"last_error":        lastErr,
		"last_evaluated_at": evaluatedAt.UTC().Format(sqliteTimeLayout),
	}).Execute()
	return err
}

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

func updateChannelDeliveryStatus(app core.App, id string, ok bool, lastErr string, sentAt time.Time) error {
	if ok {
		_, err := app.DB().NewQuery(`
			UPDATE notification_channels
			SET last_status = 'ok',
				last_error = '',
				last_sent_at = {:last_sent_at}
			WHERE id = {:id}
		`).Bind(dbx.Params{
			"id":           id,
			"last_sent_at": sentAt.UTC().Format(sqliteTimeLayout),
		}).Execute()
		return err
	}
	_, err := app.DB().NewQuery(`
		UPDATE notification_channels
		SET last_status = 'error',
			last_error = {:last_error}
		WHERE id = {:id}
	`).Bind(dbx.Params{
		"id":         id,
		"last_error": lastErr,
	}).Execute()
	return err
}

func (n *notifier) runOnce(ctx context.Context) {
	n.mu.Lock()
	defer n.mu.Unlock()

	if ctx.Err() != nil {
		return
	}
	budgets, err := n.app.FindRecordsByFilter("budgets", "enabled = true", "", 0, 0)
	if err != nil {
		n.app.Logger().Warn("load enabled budgets failed", "error", err)
	} else {
		for _, rec := range budgets {
			if ctx.Err() != nil {
				return
			}
			if err := n.evaluateBudget(ctx, rec); err != nil {
				n.app.Logger().Warn("evaluate budget failed", "budget_id", rec.Id, "error", err)
			}
		}
	}

	reports, err := n.app.FindRecordsByFilter("report_schedules", "enabled = true", "", 0, 0)
	if err != nil {
		n.app.Logger().Warn("load enabled report schedules failed", "error", err)
	} else {
		for _, rec := range reports {
			if ctx.Err() != nil {
				return
			}
			if err := n.evaluateReport(ctx, rec); err != nil {
				n.app.Logger().Warn("evaluate report schedule failed", "report_id", rec.Id, "error", err)
			}
		}
	}

	alerts, err := n.app.FindRecordsByFilter("device_alerts", "enabled = true", "", 0, 0)
	if err != nil {
		n.app.Logger().Warn("load enabled device alerts failed", "error", err)
	} else {
		for _, rec := range alerts {
			if ctx.Err() != nil {
				return
			}
			if err := n.evaluateDeviceAlert(ctx, rec); err != nil {
				n.app.Logger().Warn("evaluate device alert failed", "alert_id", rec.Id, "error", err)
			}
		}
	}
}

func (n *notifier) scopeOwners(ownerID, scope, teamGroup string) ([]string, bool, error) {
	ownerRec, err := n.app.FindRecordById("users", ownerID)
	if err != nil || ownerRec == nil {
		return nil, false, fmt.Errorf("owner account not found")
	}
	isAdmin := strings.EqualFold(ownerRec.GetString("role"), "admin")

	switch scope {
	case protocol.NotifyScopePersonal:
		return []string{ownerRec.Id}, false, nil
	case protocol.NotifyScopeGlobal:
		if !isAdmin {
			return nil, false, fmt.Errorf("global scope requires admin role")
		}
		return nil, true, nil
	case protocol.NotifyScopeTeam:
		tg := strings.TrimSpace(teamGroup)
		if tg == "" {
			return nil, false, fmt.Errorf("team_group is required")
		}
		if !isAdmin {
			ownerGroup := strings.TrimSpace(ownerRec.GetString("team_group"))
			if !ownerRec.GetBool("share_team_view") || ownerGroup == "" || ownerGroup != tg {
				return nil, false, fmt.Errorf("team scope requires active team view sharing")
			}
		}
		peers, err := n.app.FindRecordsByFilter(
			"users",
			"team_group = {:team_group} && share_team_view = true",
			"",
			0,
			0,
			map[string]any{"team_group": tg},
		)
		if err != nil {
			return nil, false, fmt.Errorf("load team members: %w", err)
		}
		ids := make([]string, 0, len(peers))
		for _, p := range peers {
			ids = append(ids, p.Id)
		}
		return ids, false, nil
	default:
		return nil, false, fmt.Errorf("invalid scope %q", scope)
	}
}

func budgetPeriodWindow(period string, loc *time.Location, now time.Time) (analyticsWindow, string, time.Time, error) {
	nowQuery := now.UTC().Truncate(time.Millisecond).Add(time.Millisecond)
	nowLocal := nowQuery.In(loc)
	today := calendarDay(nowLocal)

	switch period {
	case protocol.BudgetPeriodDay:
		win, _, err := calendarWindows("today", "", "", nowLocal)
		if err != nil {
			return analyticsWindow{}, "", time.Time{}, err
		}
		fullEnd := localTimeOn(today.AddDate(0, 0, 1), today, loc)
		return win, "day:" + today.Format(time.DateOnly), fullEnd, nil
	case protocol.BudgetPeriodWeek:
		win, _, err := calendarWindows("this_week", "", "", nowLocal)
		if err != nil {
			return analyticsWindow{}, "", time.Time{}, err
		}
		weekStart := today.AddDate(0, 0, -(int(today.Weekday())+6)%7)
		fullEnd := localTimeOn(weekStart.AddDate(0, 0, 7), weekStart, loc)
		return win, "week:" + weekStart.Format(time.DateOnly), fullEnd, nil
	case protocol.BudgetPeriodMonth:
		win, _, err := calendarWindows("this_month", "", "", nowLocal)
		if err != nil {
			return analyticsWindow{}, "", time.Time{}, err
		}
		monthStart := today.AddDate(0, 0, 1-today.Day())
		fullEnd := localTimeOn(monthStart.AddDate(0, 1, 0), monthStart, loc)
		return win, "month:" + monthStart.Format("2006-01"), fullEnd, nil
	default:
		return analyticsWindow{}, "", time.Time{}, fmt.Errorf("invalid budget period %q", period)
	}
}

func (n *notifier) computeBudgetUsage(ctx context.Context, rec *core.Record, now time.Time) (used float64, periodKey string, start time.Time, fullEnd time.Time, approximate bool, err error) {
	loc, err := protocol.ValidateTimeZone(rec.GetString("tz"))
	if err != nil {
		return 0, "", time.Time{}, time.Time{}, false, err
	}
	win, pKey, pEnd, err := budgetPeriodWindow(rec.GetString("period"), loc, now)
	if err != nil {
		return 0, "", time.Time{}, time.Time{}, false, err
	}
	owners, isAll, err := n.scopeOwners(rec.GetString("owner"), rec.GetString("scope"), rec.GetString("team_group"))
	if err != nil {
		return 0, pKey, win.from, pEnd, false, err
	}
	if !isAll && len(owners) == 0 {
		return 0, pKey, win.from, pEnd, false, nil
	}
	_, hasArchive, err := rollupCoverage(ctx, n.app)
	if err != nil {
		return 0, pKey, win.from, pEnd, false, err
	}
	visWhere, visParams := buildVisibilityWhere(isAll, owners)
	scope := analyticsScope{
		app:            n.app,
		pricing:        n.pricing,
		where:          visWhere,
		params:         visParams,
		archived:       hasArchive,
		skipTimeseries: true,
		now:            now.UTC().Truncate(time.Millisecond).Add(time.Millisecond),
	}
	stats, err := scope.queryPeriod(ctx, win, false)
	if err != nil {
		return 0, pKey, win.from, pEnd, false, err
	}
	switch rec.GetString("metric") {
	case protocol.BudgetMetricTokens:
		used = float64(stats.kpi.TotalTokens)
	case protocol.BudgetMetricCost:
		used = stats.kpi.TotalCostUSD
	default:
		return 0, pKey, win.from, pEnd, false, fmt.Errorf("invalid budget metric")
	}
	return used, pKey, win.from, pEnd, stats.period.Approximate, nil
}

func (n *notifier) evaluateBudget(ctx context.Context, rec *core.Record) error {
	now := n.now().UTC()
	used, periodKey, _, _, approximate, err := n.computeBudgetUsage(ctx, rec, now)
	if err != nil {
		_ = updateBudgetEvaluationError(n.app, rec.Id, notify.SanitizeError(err), now)
		return nil
	}

	limit := rec.GetFloat("limit_value")
	if limit <= 0 || math.IsNaN(limit) || math.IsInf(limit, 0) {
		return nil
	}

	alertPeriod := rec.GetString("alert_period")
	alertLevel := rec.GetInt("alert_level")
	if alertPeriod != periodKey {
		alertPeriod = periodKey
		alertLevel = 0
	}

	thresholds := decodeIntSlice(rec.Get("thresholds"))
	sort.Ints(thresholds)
	ratio := used / limit
	pct := ratio * 100

	highestTriggered := 0
	for _, th := range thresholds {
		if pct >= float64(th) && th > alertLevel {
			highestTriggered = th
		}
	}

	lastErr := ""
	if highestTriggered > alertLevel {
		channelIDs := rec.GetStringSlice("channels")
		if len(channelIDs) > 0 {
			msg := n.buildBudgetMessage(rec, used, limit, ratio, periodKey, highestTriggered, approximate)
			attempted, succeeded, firstErr := n.dispatchToChannels(ctx, rec.GetString("owner"), channelIDs, msg)
			if succeeded > 0 {
				alertLevel = highestTriggered
			} else if attempted == 0 {
				lastErr = "no enabled notification channels linked"
			} else {
				lastErr = firstErr
			}
		}
	}

	return updateBudgetEvaluationState(n.app, rec.Id, alertPeriod, alertLevel, lastErr, now)
}

func (n *notifier) buildBudgetMessage(rec *core.Record, used, limit, ratio float64, periodKey string, threshold int, approximate bool) notify.Message {
	metric := rec.GetString("metric")
	period := rec.GetString("period")
	name := rec.GetString("name")
	tz := rec.GetString("tz")
	scope := rec.GetString("scope")
	locale := rec.GetString("locale")
	if locale != "en" {
		locale = "zh"
	}

	usedFmt := formatMetricValue(metric, used)
	limitFmt := formatMetricValue(metric, limit)
	periodLabel := formatBudgetPeriodLabel(period, periodKey, locale)
	pct := ratio * 100
	severity := "warn"
	if pct >= 100 || threshold >= 100 {
		severity = "critical"
	}

	var title, cardTitle, subtitle, progressSub, note string
	var lines []string
	var fields []notify.MessageField
	scopeLabel := formatScopeLabel(scope, rec.GetString("team_group"), locale)

	diff := limit - used
	if locale == "en" {
		title = fmt.Sprintf("[TokenPulse] Budget %q reached %.0f%% (%s / %s)", name, pct, usedFmt, limitFmt)
		if severity == "critical" {
			cardTitle = fmt.Sprintf("Budget Exceeded: %s", name)
		} else {
			cardTitle = fmt.Sprintf("Budget Alert: %s", name)
		}
		subtitle = fmt.Sprintf("%s · %s (%s)", scopeLabel, periodLabel, tz)
		progressSub = fmt.Sprintf("%d%% threshold reached", threshold)
		deltaLabel, deltaValue := "Remaining", formatMetricValue(metric, max(0, diff))
		if diff < 0 {
			deltaLabel, deltaValue = "Over Budget", "+"+formatMetricValue(metric, -diff)
		}
		fields = []notify.MessageField{
			{Label: "Current Usage", Value: fmt.Sprintf("%s / %s", usedFmt, limitFmt), Code: true, Short: true},
			{Label: deltaLabel, Value: deltaValue, Code: true, Short: true},
		}
		lines = []string{
			fmt.Sprintf("Threshold reached: %d%% (current %.1f%%)", threshold, pct),
			fmt.Sprintf("Current usage: %s / %s", usedFmt, limitFmt),
			fmt.Sprintf("Period: %s (%s)", periodLabel, tz),
			fmt.Sprintf("Scope: %s", scopeLabel),
		}
		if approximate {
			note = "Note: includes hourly rollup history."
			lines = append(lines, note)
		}
	} else {
		title = fmt.Sprintf("[TokenPulse] 预算「%s」已达 %.0f%%（%s / %s）", name, pct, usedFmt, limitFmt)
		if severity == "critical" {
			cardTitle = fmt.Sprintf("预算超额：%s", name)
		} else {
			cardTitle = fmt.Sprintf("预算预警：%s", name)
		}
		subtitle = fmt.Sprintf("%s · %s（%s）", scopeLabel, periodLabel, tz)
		progressSub = fmt.Sprintf("已达 %d%% 阈值", threshold)
		deltaLabel, deltaValue := "剩余额度", formatMetricValue(metric, max(0, diff))
		if diff < 0 {
			deltaLabel, deltaValue = "超出额度", "+"+formatMetricValue(metric, -diff)
		}
		fields = []notify.MessageField{
			{Label: "当前消耗", Value: fmt.Sprintf("%s / %s", usedFmt, limitFmt), Code: true, Short: true},
			{Label: deltaLabel, Value: deltaValue, Code: true, Short: true},
		}
		lines = []string{
			fmt.Sprintf("已达告警阈值：%d%%（当前 %.1f%%）", threshold, pct),
			fmt.Sprintf("当前消耗：%s / %s", usedFmt, limitFmt),
			fmt.Sprintf("统计周期：%s（%s）", periodLabel, tz),
			fmt.Sprintf("统计范围：%s", scopeLabel),
		}
		if approximate {
			note = "注：包含按小时归档历史数据。"
			lines = append(lines, note)
		}
	}

	return notify.Message{
		Event:       "budget.threshold",
		Locale:      locale,
		Severity:    severity,
		Title:       title,
		CardTitle:   cardTitle,
		Subtitle:    subtitle,
		ProgressPct: &pct,
		ProgressSub: progressSub,
		Fields:      fields,
		Note:        note,
		Lines:       lines,
		Link:        n.dashboardLink(),
		Payload: map[string]any{
			"budget_id":   rec.Id,
			"budget_name": name,
			"scope":       scope,
			"metric":      metric,
			"period":      period,
			"period_key":  periodKey,
			"threshold":   threshold,
			"used":        used,
			"limit":       limit,
			"ratio":       ratio,
			"tz":          tz,
			"approximate": approximate,
		},
	}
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
		_, hasArchive, err := rollupCoverage(ctx, n.app)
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
			skipTimeseries: true,
			now:            now.UTC(),
		}
		curStats, err = scope.queryPeriod(ctx, curWin, true)
		if err != nil {
			return notify.Message{}, err
		}
		priorStats, err = scope.queryPeriod(ctx, priorWin, false)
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

	mergedModels := mergeModelBreakdown(curStats.byModel)
	topTools := curStats.byTool
	if len(topTools) > 3 {
		topTools = topTools[:3]
	}
	topModels := mergedModels
	if len(topModels) > 3 {
		topModels = topModels[:3]
	}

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

	curCostUnavailable := isPeriodCostUnavailable(curStats)
	priorCostUnavailable := isPeriodCostUnavailable(priorStats)
	if includeCost {
		var costDisplay string
		if curCostUnavailable {
			costDisplay = "暂无定价"
			if locale == "en" {
				costDisplay = "N/A (unpriced)"
			}
		} else {
			costDelta := ""
			if !priorCostUnavailable {
				costDelta = formatDeltaPct(curStats.kpi.TotalCostUSD, priorStats.kpi.TotalCostUSD)
			}
			costDisplay = formatUSD(curStats.kpi.TotalCostUSD) + costDelta
		}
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

	topToolsPayload := make([]map[string]any, 0, len(topTools))
	for _, item := range topTools {
		entry := map[string]any{"tool": item.Key, "total_tokens": item.TotalTokens}
		if includeCost {
			entry["cost_usd"] = item.CostUSD
		}
		topToolsPayload = append(topToolsPayload, entry)
	}
	topModelsPayload := make([]map[string]any, 0, len(topModels))
	for _, item := range topModels {
		entry := map[string]any{"model": item.Key, "total_tokens": item.TotalTokens}
		if includeCost {
			entry["cost_usd"] = item.CostUSD
		}
		topModelsPayload = append(topModelsPayload, entry)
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
		"top_tools":         topToolsPayload,
		"top_models":        topModelsPayload,
	}
	if includeCost {
		data["total_cost_usd"] = curStats.kpi.TotalCostUSD
		data["prev_total_cost_usd"] = priorStats.kpi.TotalCostUSD
		if curCostUnavailable {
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

func (n *notifier) dispatchToChannels(ctx context.Context, ownerID string, channelIDs []string, msg notify.Message) (attempted, succeeded int, firstErr string) {
	now := n.now().UTC()
	seen := make(map[string]struct{}, len(channelIDs))
	for _, id := range channelIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}

		chRec, err := n.app.FindRecordById("notification_channels", id)
		if err != nil || chRec == nil || chRec.GetString("owner") != ownerID || !chRec.GetBool("enabled") {
			continue
		}
		attempted++
		ch := channelRecordToNotify(chRec)
		sendErr := n.sender.Send(ctx, ch, msg)
		if sendErr != nil {
			errMsg := notify.SanitizeError(sendErr, ch.Secret, ch.URL)
			if firstErr == "" {
				firstErr = errMsg
			}
			_ = updateChannelDeliveryStatus(n.app, chRec.Id, false, errMsg, now)
			continue
		}
		succeeded++
		_ = updateChannelDeliveryStatus(n.app, chRec.Id, true, "", now)
	}
	return attempted, succeeded, firstErr
}

func (n *notifier) dashboardLink() string {
	if n.app == nil || n.app.Settings() == nil {
		return ""
	}
	return notify.SanitizeDashboardLink(n.app.Settings().Meta.AppURL)
}

func channelRecordToNotify(rec *core.Record) notify.Channel {
	return notify.Channel{
		Type:   rec.GetString("type"),
		URL:    rec.GetString("url"),
		ChatID: rec.GetString("chat_id"),
		Secret: rec.GetString("secret"),
	}
}

func decodeIntSlice(raw any) []int {
	if raw == nil {
		return nil
	}
	switch v := raw.(type) {
	case []int:
		return append([]int(nil), v...)
	case []any:
		out := make([]int, 0, len(v))
		for _, item := range v {
			switch num := item.(type) {
			case float64:
				out = append(out, int(num))
			case int:
				out = append(out, num)
			}
		}
		return out
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return nil
		}
		var out []int
		if err := json.Unmarshal(b, &out); err != nil {
			return nil
		}
		return out
	}
}

func formatTokensCompact(n int64) string {
	switch {
	case n >= 1_000_000_000:
		return fmt.Sprintf("%.2fB", float64(n)/1e9)
	case n >= 1_000_000:
		return fmt.Sprintf("%.2fM", float64(n)/1e6)
	case n >= 1_000:
		return fmt.Sprintf("%.1fK", float64(n)/1e3)
	default:
		return strconv.FormatInt(n, 10)
	}
}

func formatUSD(v float64) string {
	return fmt.Sprintf("$%.2f", v)
}

func formatMetricValue(metric string, v float64) string {
	if metric == protocol.BudgetMetricCost {
		return formatUSD(v)
	}
	return formatTokensCompact(int64(math.Round(v)))
}

func formatBudgetPeriodLabel(period, periodKey, locale string) string {
	_, suffix, _ := strings.Cut(periodKey, ":")
	if locale == "en" {
		switch period {
		case protocol.BudgetPeriodDay:
			return suffix
		case protocol.BudgetPeriodWeek:
			return "Week of " + suffix
		case protocol.BudgetPeriodMonth:
			return suffix
		default:
			return periodKey
		}
	}
	switch period {
	case protocol.BudgetPeriodDay:
		return suffix + " 日"
	case protocol.BudgetPeriodWeek:
		return suffix + " 周"
	case protocol.BudgetPeriodMonth:
		return suffix + " 月"
	default:
		return periodKey
	}
}

func formatScopeLabel(scope, teamGroup, locale string) string {
	if locale == "en" {
		switch scope {
		case protocol.NotifyScopeGlobal:
			return "Global"
		case protocol.NotifyScopeTeam:
			return "Team (" + teamGroup + ")"
		default:
			return "Personal"
		}
	}
	switch scope {
	case protocol.NotifyScopeGlobal:
		return "全站"
	case protocol.NotifyScopeTeam:
		return "团队（" + teamGroup + "）"
	default:
		return "个人"
	}
}

func formatDeltaPct(cur, prev float64) string {
	if prev <= 0 {
		return ""
	}
	pct := ((cur - prev) / prev) * 100
	sign := "+"
	if pct < 0 {
		sign = ""
	}
	return fmt.Sprintf(" (%s%.1f%%)", sign, pct)
}

func notifyLabel(locale, key string) string {
	if locale == "en" {
		switch key {
		case "scope":
			return "Scope"
		case "tokens":
			return "Total Tokens"
		case "cost":
			return "Estimated Cost"
		case "records":
			return "Records"
		case "cache":
			return "Cache Hit Rate"
		case "top_tools":
			return "Top Tools"
		case "top_models":
			return "Top Models"
		}
		return key
	}
	switch key {
	case "scope":
		return "统计范围"
	case "tokens":
		return "Token 总量"
	case "cost":
		return "估算费用"
	case "records":
		return "记录数"
	case "cache":
		return "缓存命中率"
	case "top_tools":
		return "常用工具"
	case "top_models":
		return "常用模型"
	}
	return key
}

func notifyLine(locale, key, val string) string {
	label := notifyLabel(locale, key)
	if label == key {
		return val
	}
	if locale == "en" {
		return label + ": " + val
	}
	return label + "：" + val
}

func isPeriodCostUnavailable(stats periodStats) bool {
	if stats.kpi.TotalCostUSD > 0 || stats.kpi.TotalTokens == 0 {
		return false
	}
	for _, item := range stats.byModel {
		if item.CostUnavailable {
			return true
		}
	}
	return false
}

// --- Device Health Alert Evaluation ---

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
