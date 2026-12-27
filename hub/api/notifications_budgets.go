package api

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/TJRedwolf/tokenpulse/hub/auth"
	"github.com/TJRedwolf/tokenpulse/hub/notify"
	"github.com/TJRedwolf/tokenpulse/hub/pricing"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

func normalizedThresholds(raw []int) []int {
	out := append([]int(nil), raw...)
	sort.Ints(out)
	return slices.Compact(out)
}

func nonNilIntSlice(in []int) []int {
	if in == nil {
		return []int{}
	}
	return in
}

func budgetRecordToDTO(rec *core.Record) protocol.BudgetDTO {
	thresholds := decodeIntSlice(rec.Get("thresholds"))
	if thresholds == nil {
		thresholds = []int{}
	}
	channelIDs := rec.GetStringSlice("channels")
	if channelIDs == nil {
		channelIDs = []string{}
	}
	locale := rec.GetString("locale")
	if locale != "en" {
		locale = "zh"
	}
	return protocol.BudgetDTO{
		ID:         rec.Id,
		Name:       rec.GetString("name"),
		Scope:      rec.GetString("scope"),
		TeamGroup:  rec.GetString("team_group"),
		Metric:     rec.GetString("metric"),
		Period:     rec.GetString("period"),
		Limit:      rec.GetFloat("limit_value"),
		Thresholds: thresholds,
		TZ:         rec.GetString("tz"),
		Locale:     locale,
		ChannelIDs: channelIDs,
		Enabled:    rec.GetBool("enabled"),
		LastError:  rec.GetString("last_error"),
	}
}

func handleListBudgets(e *core.RequestEvent) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	user, err := requireUserAuth(e)
	if err != nil {
		return err
	}
	recs, err := e.App.FindRecordsByFilter("budgets", "owner = {:owner}", "name", 0, 0, map[string]any{"owner": user.Id})
	if err != nil {
		return e.InternalServerError("Failed to list budgets.", err)
	}
	out := make([]protocol.BudgetDTO, 0, len(recs))
	for _, r := range recs {
		out = append(out, budgetRecordToDTO(r))
	}
	return e.JSON(http.StatusOK, out)
}

func handleCreateBudget(e *core.RequestEvent) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	user, err := requireUserAuth(e)
	if err != nil {
		return err
	}
	cnt, err := countOwnedRecords(e.App, "budgets", user.Id)
	if err != nil {
		return e.InternalServerError("Failed to check budget quota.", err)
	}
	if cnt >= maxBudgetsPerUser {
		return e.BadRequestError(fmt.Sprintf("Budget limit reached (max %d).", maxBudgetsPerUser), nil)
	}

	var req protocol.UpsertBudgetRequest
	if err := e.BindBody(&req); err != nil {
		return e.BadRequestError("Invalid budget payload.", err)
	}

	dto := protocol.BudgetDTO{
		Scope:      protocol.NotifyScopePersonal,
		Metric:     protocol.BudgetMetricCost,
		Period:     protocol.BudgetPeriodMonth,
		Thresholds: []int{80, 100},
		TZ:         "UTC",
		Locale:     "zh",
		Enabled:    true,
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
	if req.Metric != nil {
		dto.Metric = strings.TrimSpace(*req.Metric)
	}
	if req.Period != nil {
		dto.Period = strings.TrimSpace(*req.Period)
	}
	if req.Limit != nil {
		dto.Limit = *req.Limit
	}
	if req.Thresholds != nil {
		dto.Thresholds = req.Thresholds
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

	if err := protocol.ValidateBudget(dto); err != nil {
		return e.BadRequestError(err.Error(), nil)
	}
	thresholds, err := protocol.NormalizeThresholds(dto.Thresholds)
	if err != nil {
		return e.BadRequestError(err.Error(), nil)
	}

	col, err := e.App.FindCollectionByNameOrId("budgets")
	if err != nil {
		return e.InternalServerError("Budgets collection not found.", err)
	}
	rec := core.NewRecord(col)
	rec.Set("owner", user.Id)
	rec.Set("name", dto.Name)
	rec.Set("scope", dto.Scope)
	rec.Set("team_group", dto.TeamGroup)
	rec.Set("metric", dto.Metric)
	rec.Set("period", dto.Period)
	rec.Set("limit_value", dto.Limit)
	rec.Set("thresholds", thresholds)
	rec.Set("tz", dto.TZ)
	rec.Set("locale", dto.Locale)
	rec.Set("channels", dto.ChannelIDs)
	rec.Set("enabled", dto.Enabled)

	if err := e.App.Save(rec); err != nil {
		return e.InternalServerError("Failed to create budget.", err)
	}
	return e.JSON(http.StatusCreated, budgetRecordToDTO(rec))
}

func handleUpdateBudget(e *core.RequestEvent) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	user, err := requireUserAuth(e)
	if err != nil {
		return err
	}
	rec, err := e.App.FindRecordById("budgets", e.Request.PathValue("id"))
	if err != nil || rec == nil || rec.GetString("owner") != user.Id {
		return e.NotFoundError("Budget not found.", nil)
	}

	var req protocol.UpsertBudgetRequest
	if err := e.BindBody(&req); err != nil {
		return e.BadRequestError("Invalid budget payload.", err)
	}

	dto := budgetRecordToDTO(rec)
	resetAlert := false
	if req.Name != nil {
		dto.Name = strings.TrimSpace(*req.Name)
	}
	if req.Scope != nil && strings.TrimSpace(*req.Scope) != dto.Scope {
		dto.Scope = strings.TrimSpace(*req.Scope)
		resetAlert = true
	}
	if req.TeamGroup != nil && strings.TrimSpace(*req.TeamGroup) != dto.TeamGroup {
		dto.TeamGroup = strings.TrimSpace(*req.TeamGroup)
		resetAlert = true
	}
	if req.Metric != nil && strings.TrimSpace(*req.Metric) != dto.Metric {
		dto.Metric = strings.TrimSpace(*req.Metric)
		resetAlert = true
	}
	if req.Period != nil && strings.TrimSpace(*req.Period) != dto.Period {
		dto.Period = strings.TrimSpace(*req.Period)
		resetAlert = true
	}
	if req.Limit != nil && *req.Limit != dto.Limit {
		dto.Limit = *req.Limit
		resetAlert = true
	}
	if req.Thresholds != nil {
		if !slices.Equal(normalizedThresholds(dto.Thresholds), normalizedThresholds(req.Thresholds)) {
			resetAlert = true
		}
		dto.Thresholds = req.Thresholds
	}
	if req.TZ != nil && strings.TrimSpace(*req.TZ) != dto.TZ {
		dto.TZ = strings.TrimSpace(*req.TZ)
		resetAlert = true
	}
	if req.Locale != nil {
		dto.Locale = strings.TrimSpace(*req.Locale)
	}
	clearErr := false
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

	if err := protocol.ValidateBudget(dto); err != nil {
		return e.BadRequestError(err.Error(), nil)
	}
	thresholds, err := protocol.NormalizeThresholds(dto.Thresholds)
	if err != nil {
		return e.BadRequestError(err.Error(), nil)
	}

	thresholdsJSON, err := json.Marshal(thresholds)
	if err != nil {
		return e.InternalServerError("Failed to encode budget thresholds.", err)
	}
	chIDsJSON, err := json.Marshal(nonNilStrings(dto.ChannelIDs))
	if err != nil {
		return e.InternalServerError("Failed to encode channels.", err)
	}

	// Column-level UPDATE avoids clobbering concurrent evaluator watermark/state
	// (alert_period, alert_level, last_evaluated_at, last_error) when not resetting.
	setClauses := []string{
		"name = {:name}",
		"scope = {:scope}",
		"team_group = {:team_group}",
		"metric = {:metric}",
		"period = {:period}",
		"limit_value = {:limit_value}",
		"thresholds = {:thresholds}",
		"tz = {:tz}",
		"locale = {:locale}",
		"channels = {:channels}",
		"enabled = {:enabled}",
	}
	params := dbx.Params{
		"id":          rec.Id,
		"name":        dto.Name,
		"scope":       dto.Scope,
		"team_group":  dto.TeamGroup,
		"metric":      dto.Metric,
		"period":      dto.Period,
		"limit_value": dto.Limit,
		"thresholds":  string(thresholdsJSON),
		"tz":          dto.TZ,
		"locale":      dto.Locale,
		"channels":    string(chIDsJSON),
		"enabled":     dto.Enabled,
	}
	if resetAlert {
		setClauses = append(setClauses, "alert_period = {:alert_period}", "alert_level = {:alert_level}", "last_error = {:last_error}")
		params["alert_period"] = ""
		params["alert_level"] = 0
		params["last_error"] = ""
	} else if clearErr {
		setClauses = append(setClauses, "last_error = {:last_error}")
		params["last_error"] = ""
	}

	query := "UPDATE budgets SET " + strings.Join(setClauses, ", ") + " WHERE id = {:id}"
	if _, err := e.App.DB().NewQuery(query).Bind(params).Execute(); err != nil {
		return e.InternalServerError("Failed to update budget.", err)
	}
	if refreshed, err := e.App.FindRecordById("budgets", rec.Id); err == nil && refreshed != nil {
		rec = refreshed
	}
	return e.JSON(http.StatusOK, budgetRecordToDTO(rec))
}

func handleDeleteBudget(e *core.RequestEvent) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	user, err := requireUserAuth(e)
	if err != nil {
		return err
	}
	rec, err := e.App.FindRecordById("budgets", e.Request.PathValue("id"))
	if err != nil || rec == nil || rec.GetString("owner") != user.Id {
		return e.NotFoundError("Budget not found.", nil)
	}
	if err := e.App.Delete(rec); err != nil {
		return e.InternalServerError("Failed to delete budget.", err)
	}
	return e.NoContent(http.StatusNoContent)
}

func canUserViewBudget(e *core.RequestEvent, user *core.Record, rec *core.Record) bool {
	if rec.GetString("owner") == user.Id {
		return true
	}
	isAdmin := auth.IsAdmin(e)
	switch rec.GetString("scope") {
	case protocol.NotifyScopeGlobal:
		return isAdmin
	case protocol.NotifyScopeTeam:
		if isAdmin {
			return true
		}
		tg := strings.TrimSpace(user.GetString("team_group"))
		return user.GetBool("share_team_view") && tg != "" && tg == strings.TrimSpace(rec.GetString("team_group"))
	default:
		return false
	}
}

func handleBudgetStatus(pricingSvc *pricing.Service) func(*core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		e.Response.Header().Set("Cache-Control", "no-store")
		user, err := requireUserAuth(e)
		if err != nil {
			return err
		}
		recs, err := e.App.FindRecordsByFilter("budgets", "enabled = true", "", 0, 0)
		if err != nil {
			return e.InternalServerError("Failed to list enabled budgets.", err)
		}

		n := newNotifierWithSender(e.App, pricingSvc, nil)
		now := time.Now().UTC()
		out := make([]protocol.BudgetStatus, 0, len(recs))
		for _, rec := range recs {
			if !canUserViewBudget(e, user, rec) {
				continue
			}
			limit := rec.GetFloat("limit_value")
			if limit <= 0 {
				continue
			}
			used, _, start, fullEnd, approx, costUnavailable, partialCost, err := n.computeBudgetUsage(e.Request.Context(), rec, now)
			if err != nil {
				continue
			}
			out = append(out, protocol.BudgetStatus{
				BudgetID:        rec.Id,
				Name:            rec.GetString("name"),
				Scope:           rec.GetString("scope"),
				TeamGroup:       rec.GetString("team_group"),
				Metric:          rec.GetString("metric"),
				Period:          rec.GetString("period"),
				Limit:           limit,
				Used:            used,
				Ratio:           used / limit,
				PeriodStart:     start.UTC().Format(time.RFC3339),
				PeriodEnd:       fullEnd.UTC().Format(time.RFC3339),
				Approximate:     approx,
				CostUnavailable: costUnavailable,
				PartialCost:     partialCost,
			})
		}

		sort.Slice(out, func(i, j int) bool {
			if out[i].Ratio != out[j].Ratio {
				return out[i].Ratio > out[j].Ratio
			}
			return out[i].Name < out[j].Name
		})
		return e.JSON(http.StatusOK, out)
	}
}

// --- Report Schedules ---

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

type budgetEvaluationConfig struct {
	scope      string
	teamGroup  string
	metric     string
	period     string
	limit      float64
	thresholds string
	tz         string
	locale     string
	channels   string
}

func budgetEvaluationConfigFromRecord(rec *core.Record) budgetEvaluationConfig {
	thresholds, _ := json.Marshal(nonNilIntSlice(decodeIntSlice(rec.Get("thresholds"))))
	channels, _ := json.Marshal(nonNilStrings(rec.GetStringSlice("channels")))
	return budgetEvaluationConfig{
		scope:      rec.GetString("scope"),
		teamGroup:  rec.GetString("team_group"),
		metric:     rec.GetString("metric"),
		period:     rec.GetString("period"),
		limit:      rec.GetFloat("limit_value"),
		thresholds: string(thresholds),
		tz:         rec.GetString("tz"),
		locale:     rec.GetString("locale"),
		channels:   string(channels),
	}
}

func (c budgetEvaluationConfig) bind(params dbx.Params) {
	params["scope"] = c.scope
	params["team_group"] = c.teamGroup
	params["metric"] = c.metric
	params["period"] = c.period
	params["limit_value"] = c.limit
	params["thresholds"] = c.thresholds
	params["tz"] = c.tz
	params["locale"] = c.locale
	params["channels"] = c.channels
}

const budgetEvaluationConfigWhere = `
		AND scope = {:scope}
		AND team_group = {:team_group}
		AND metric = {:metric}
		AND period = {:period}
		AND limit_value = {:limit_value}
		AND thresholds = {:thresholds}
		AND tz = {:tz}
		AND locale = {:locale}
		AND channels = {:channels}`

func updateBudgetEvaluationStateIfCurrent(app core.App, id, alertPeriod string, alertLevel int, lastErr string, evaluatedAt time.Time, config budgetEvaluationConfig) (bool, error) {
	params := dbx.Params{
		"id":                id,
		"alert_period":      alertPeriod,
		"alert_level":       alertLevel,
		"last_error":        lastErr,
		"last_evaluated_at": evaluatedAt.UTC().Format(sqliteTimeLayout),
	}
	config.bind(params)
	result, err := app.DB().NewQuery(`
		UPDATE budgets
		SET alert_period = {:alert_period},
			alert_level = {:alert_level},
			last_error = {:last_error},
			last_evaluated_at = {:last_evaluated_at}
		WHERE id = {:id}` + budgetEvaluationConfigWhere).Bind(params).Execute()
	if err != nil {
		return false, err
	}
	rows, err := result.RowsAffected()
	return rows > 0, err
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

func updateBudgetEvaluationErrorIfCurrent(app core.App, id, lastErr string, evaluatedAt time.Time, config budgetEvaluationConfig) (bool, error) {
	params := dbx.Params{
		"id":                id,
		"last_error":        lastErr,
		"last_evaluated_at": evaluatedAt.UTC().Format(sqliteTimeLayout),
	}
	config.bind(params)
	result, err := app.DB().NewQuery(`
		UPDATE budgets
		SET last_error = {:last_error},
			last_evaluated_at = {:last_evaluated_at}
		WHERE id = {:id}` + budgetEvaluationConfigWhere).Bind(params).Execute()
	if err != nil {
		return false, err
	}
	rows, err := result.RowsAffected()
	return rows > 0, err
}

func budgetPeriodWindow(period string, loc *time.Location, now time.Time) (analyticsWindow, string, time.Time, error) {
	nowLocal := now.UTC().In(loc)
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

type budgetUsage struct {
	used            float64
	tokens          int64
	periodKey       string
	start           time.Time
	fullEnd         time.Time
	approximate     bool
	costUnavailable bool
	partialCost     bool
}

func (n *notifier) computeBudgetUsageDetails(ctx context.Context, rec *core.Record, now time.Time) (budgetUsage, error) {
	loc, err := protocol.ValidateTimeZone(rec.GetString("tz"))
	if err != nil {
		return budgetUsage{}, err
	}
	win, pKey, pEnd, err := budgetPeriodWindow(rec.GetString("period"), loc, now)
	if err != nil {
		return budgetUsage{}, err
	}
	owners, isAll, err := n.scopeOwners(rec.GetString("owner"), rec.GetString("scope"), rec.GetString("team_group"))
	if err != nil {
		return budgetUsage{periodKey: pKey, start: win.from, fullEnd: pEnd}, err
	}
	if !isAll && len(owners) == 0 {
		return budgetUsage{periodKey: pKey, start: win.from, fullEnd: pEnd}, nil
	}
	rollupsReady, hasArchive, err := rollupCoverage(ctx, n.app)
	if err != nil {
		return budgetUsage{periodKey: pKey, start: win.from, fullEnd: pEnd}, err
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
		now:            now.UTC().Truncate(time.Millisecond).Add(time.Millisecond),
	}
	stats, err := scope.queryPeriod(ctx, win, false)
	if err != nil {
		return budgetUsage{periodKey: pKey, start: win.from, fullEnd: pEnd}, err
	}
	usage := budgetUsage{
		periodKey:   pKey,
		start:       win.from,
		fullEnd:     pEnd,
		approximate: stats.period.Approximate,
		tokens:      stats.kpi.TotalTokens,
	}
	switch rec.GetString("metric") {
	case protocol.BudgetMetricTokens:
		usage.used = float64(stats.kpi.TotalTokens)
	case protocol.BudgetMetricCost:
		usage.used = stats.kpi.TotalCostUSD
		usage.costUnavailable = stats.kpi.CostUnavailable
		usage.partialCost = stats.kpi.PartialCost
	default:
		return usage, fmt.Errorf("invalid budget metric")
	}
	return usage, nil
}

func (n *notifier) computeBudgetUsage(ctx context.Context, rec *core.Record, now time.Time) (used float64, periodKey string, start time.Time, fullEnd time.Time, approximate bool, costUnavailable bool, partialCost bool, err error) {
	usage, err := n.computeBudgetUsageDetails(ctx, rec, now)
	return usage.used, usage.periodKey, usage.start, usage.fullEnd, usage.approximate, usage.costUnavailable, usage.partialCost, err
}

func (n *notifier) evaluateBudget(ctx context.Context, rec *core.Record) error {
	return n.evaluateBudgetWithDispatch(ctx, rec, n.dispatchToChannels)
}

func (n *notifier) evaluateBudgetWithDispatch(
	ctx context.Context,
	rec *core.Record,
	dispatch func(context.Context, string, []string, notify.Message) (attempted, succeeded int, firstErr string),
) error {
	now := n.now().UTC()
	config := budgetEvaluationConfigFromRecord(rec)
	usage, err := n.computeBudgetUsageDetails(ctx, rec, now)
	if err != nil {
		_, _ = updateBudgetEvaluationErrorIfCurrent(n.app, rec.Id, notify.SanitizeError(err), now, config)
		return nil
	}
	used := usage.used
	periodKey := usage.periodKey
	approximate := usage.approximate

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

	highestTriggered := 0
	for _, th := range thresholds {
		reached := budgetThresholdReached(rec.GetString("metric"), used, limit, th)
		if rec.GetString("metric") == protocol.BudgetMetricTokens {
			reached = budgetThresholdReachedExactTokens(usage.tokens, limit, th)
		}
		if reached && th > alertLevel {
			highestTriggered = th
		}
	}

	lastErr := ""
	if highestTriggered > alertLevel {
		channelIDs := rec.GetStringSlice("channels")
		if len(channelIDs) > 0 {
			msg := n.buildBudgetMessage(rec, used, limit, ratio, periodKey, highestTriggered, approximate)
			attempted, succeeded, firstErr := dispatch(ctx, rec.GetString("owner"), channelIDs, msg)
			if succeeded > 0 {
				alertLevel = highestTriggered
			} else if attempted == 0 {
				lastErr = "no enabled notification channels linked"
			} else {
				lastErr = firstErr
			}
		}
	}

	if alertPeriod == rec.GetString("alert_period") &&
		alertLevel == rec.GetInt("alert_level") &&
		lastErr == rec.GetString("last_error") &&
		!rec.GetDateTime("last_evaluated_at").IsZero() {
		return nil
	}

	_, err = updateBudgetEvaluationStateIfCurrent(n.app, rec.Id, alertPeriod, alertLevel, lastErr, now, config)
	return err
}

func budgetThresholdReachedExactTokens(used int64, limit float64, thresholdPct int) bool {
	if thresholdPct <= 0 || used < 0 || limit <= 0 || math.IsNaN(limit) || math.IsInf(limit, 0) {
		return false
	}
	limitRat, ok := new(big.Rat).SetString(strconv.FormatFloat(limit, 'f', -1, 64))
	if !ok {
		return false
	}
	usedPct := new(big.Rat).Mul(new(big.Rat).SetInt64(used), big.NewRat(100, 1))
	limitThreshold := new(big.Rat).Mul(limitRat, big.NewRat(int64(thresholdPct), 1))
	return usedPct.Cmp(limitThreshold) >= 0
}

func budgetThresholdReached(metric string, used, limit float64, thresholdPct int) bool {
	if thresholdPct <= 0 || used < 0 || limit <= 0 ||
		math.IsNaN(used) || math.IsInf(used, 0) || math.IsNaN(limit) || math.IsInf(limit, 0) {
		return false
	}

	var usedRat, limitRat *big.Rat
	if metric == protocol.BudgetMetricCost {
		var ok bool
		usedRat, ok = new(big.Rat).SetString(strconv.FormatFloat(used, 'f', -1, 64))
		if !ok {
			return false
		}
		limitRat, ok = new(big.Rat).SetString(strconv.FormatFloat(limit, 'f', -1, 64))
		if !ok {
			return false
		}
	} else if metric == protocol.BudgetMetricTokens {
		usedRat = new(big.Rat).SetFloat64(used)
		limitRat = new(big.Rat).SetFloat64(limit)
		if usedRat == nil || limitRat == nil {
			return false
		}
	} else {
		return false
	}

	usedPct := new(big.Rat).Mul(usedRat, big.NewRat(100, 1))
	limitThreshold := new(big.Rat).Mul(limitRat, big.NewRat(int64(thresholdPct), 1))
	return usedPct.Cmp(limitThreshold) >= 0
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
