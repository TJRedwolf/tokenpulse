package api

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/TJRedwolf/tokenpulse/hub/auth"
	"github.com/TJRedwolf/tokenpulse/hub/pricing"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

func parseTZOffsetMinutes(raw string) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	mins, err := strconv.Atoi(raw)
	if err != nil || mins < -720 || mins > 840 {
		return 0
	}
	return mins
}

func sqliteTimeShiftExpr(col string, tzOffsetMin int) string {
	if tzOffsetMin == 0 {
		return col
	}
	return fmt.Sprintf("datetime(%s, '%+d minutes')", col, tzOffsetMin)
}

func handleAnalytics(pricingSvc *pricing.Service) func(*core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		resp, statusCode, errMsg, err := computeAnalytics(e, pricingSvc)
		if err != nil {
			switch statusCode {
			case http.StatusBadRequest:
				return e.BadRequestError(errMsg, err)
			case http.StatusUnauthorized:
				return e.UnauthorizedError(errMsg, err)
			default:
				return e.InternalServerError(errMsg, err)
			}
		}
		return e.JSON(http.StatusOK, resp)
	}
}

func computeAnalytics(e *core.RequestEvent, pricingSvc *pricing.Service) (protocol.AnalyticsResponse, int, string, error) {
	q := e.Request.URL.Query()
	rangeParam := strings.TrimSpace(q.Get("range"))
	fromParam := strings.TrimSpace(q.Get("from"))
	toParam := strings.TrimSpace(q.Get("to"))
	groupFilter := strings.TrimSpace(q.Get("group"))
	tagFilter := strings.TrimSpace(q.Get("tag"))
	ownerFilter := strings.TrimSpace(q.Get("owner"))
	deviceFilter := strings.TrimSpace(q.Get("device"))
	toolFilter := strings.TrimSpace(q.Get("tool"))
	modelFilter := strings.TrimSpace(q.Get("model"))
	tzOffsetMin := parseTZOffsetMinutes(q.Get("tz_offset"))

	now := time.Now().UTC()
	fromTime, toTime, err := resolveTimeWindow(rangeParam, fromParam, toParam, now)
	if err != nil {
		return protocol.AnalyticsResponse{}, http.StatusBadRequest, "Invalid time range parameters.", err
	}

	visibleOwners, isAll, err := auth.VisibleOwnerIDs(e.App, e)
	if err != nil {
		return protocol.AnalyticsResponse{}, http.StatusUnauthorized, "Authentication required.", err
	}
	isGuest := auth.IsGuest(e)

	// Load visible users for owner metadata & group matching.
	var users []*core.Record
	if isAll {
		users, err = e.App.FindAllRecords("users")
	} else if len(visibleOwners) > 0 {
		users, err = e.App.FindAllRecords("users", dbx.In("id", toAnySlice(visibleOwners)...))
	}
	if err != nil {
		return protocol.AnalyticsResponse{}, http.StatusInternalServerError, "Failed to load users.", err
	}
	userByID := make(map[string]*core.Record, len(users))
	for _, u := range users {
		userByID[u.Id] = u
	}

	// Load visible devices (reusing already-computed visibleOwners/isAll).
	devices, err := findDevicesByOwners(e.App, visibleOwners, isAll)
	if err != nil {
		return protocol.AnalyticsResponse{}, http.StatusInternalServerError, "Failed to load devices.", err
	}

	if !isAll && len(visibleOwners) == 0 {
		return emptyAnalyticsResponse(), http.StatusOK, "", nil
	}

	ctx := e.Request.Context()
	rollupsReady, hasArchive, err := rollupCoverage(ctx, e.App)
	if err != nil {
		return protocol.AnalyticsResponse{}, http.StatusInternalServerError, "Failed to check usage history.", err
	}
	rangeSource := rawUsage
	if hasArchive && rangeParam == "all" && fromParam == "" && toParam == "" {
		rangeSource = historicalUsage
	}

	// Build visibility WHERE clause (shared by FilterOptions and dimension queries).
	visWhere, visParams := buildVisibilityWhere(isAll, visibleOwners)

	// Precompute FilterOptions across all visible data via SQL DISTINCT.
	tools, err := queryDistinctField(ctx, e.App, "tool", visWhere, visParams, hasArchive)
	if err != nil {
		return protocol.AnalyticsResponse{}, http.StatusInternalServerError, "Failed to query distinct tools.", err
	}
	rawModels, err := queryDistinctField(ctx, e.App, "model", visWhere, visParams, hasArchive)
	if err != nil {
		return protocol.AnalyticsResponse{}, http.StatusInternalServerError, "Failed to query distinct models.", err
	}
	canonicalToRaw := make(map[string][]string, len(rawModels))
	canonicalSet := make(map[string]struct{}, len(rawModels))
	for _, raw := range rawModels {
		canon := canonicalModelName(raw)
		if canon == "" {
			continue
		}
		canonicalSet[canon] = struct{}{}
		canonicalToRaw[canon] = append(canonicalToRaw[canon], raw)
	}
	models := sortedKeys(canonicalSet)

	var modelFilters []string
	if modelFilter != "" {
		canonFilter := canonicalModelName(modelFilter)
		if rawList, ok := canonicalToRaw[canonFilter]; ok && len(rawList) > 0 {
			modelFilters = rawList
		} else {
			modelFilters = []string{modelFilter}
		}
	}

	groupSet := make(map[string]struct{})
	tagSet := make(map[string]struct{})
	for _, d := range devices {
		if g := strings.TrimSpace(d.GetString("group_name")); g != "" {
			groupSet[g] = struct{}{}
		}
		for _, tag := range decodeStringSlice(d.Get("tags")) {
			if t := strings.TrimSpace(tag); t != "" {
				tagSet[t] = struct{}{}
			}
		}
	}
	for _, u := range users {
		if g := strings.TrimSpace(u.GetString("team_group")); g != "" {
			groupSet[g] = struct{}{}
		}
	}

	emptyWithFilters := func() protocol.AnalyticsResponse {
		allFilterDevices := make([]protocol.DeviceSummary, 0, len(devices))
		for _, d := range devices {
			allFilterDevices = append(allFilterDevices, buildDeviceSummary(d, userByID[d.GetString("owner")], now, isGuest, deviceAggRow{}, deviceAggRow{}))
		}
		sort.Slice(allFilterDevices, func(i, j int) bool {
			return allFilterDevices[i].DeviceName < allFilterDevices[j].DeviceName
		})
		resp := emptyAnalyticsResponse()
		resp.Filters = protocol.FilterOptions{
			Tools:   tools,
			Models:  models,
			Devices: allFilterDevices,
			Groups:  sortedKeys(groupSet),
			Tags:    sortedKeys(tagSet),
			Owners:  buildOwnerFilterOptions(users, isGuest),
		}
		return resp
	}

	// Resolve groupFilter against loaded devices and users (case-insensitive).
	var groupDeviceIDs, groupOwnerIDs []string
	if groupFilter != "" {
		for _, d := range devices {
			if strings.EqualFold(strings.TrimSpace(d.GetString("group_name")), groupFilter) {
				groupDeviceIDs = append(groupDeviceIDs, d.Id)
			}
		}
		for _, u := range users {
			if strings.EqualFold(strings.TrimSpace(u.GetString("team_group")), groupFilter) {
				groupOwnerIDs = append(groupOwnerIDs, u.Id)
			}
		}
		if len(groupDeviceIDs) == 0 && len(groupOwnerIDs) == 0 {
			return emptyWithFilters(), http.StatusOK, "", nil
		}
	}

	// Resolve tagFilter against loaded devices (case-insensitive).
	var tagDeviceIDs []string
	if tagFilter != "" {
		for _, d := range devices {
			if matchesTag(d, tagFilter) {
				tagDeviceIDs = append(tagDeviceIDs, d.Id)
			}
		}
		if len(tagDeviceIDs) == 0 {
			return emptyWithFilters(), http.StatusOK, "", nil
		}
	}

	// Build dimension WHERE clause (visibility + owner/device/tool/model/group/tag filters).
	dimWhere, dimParams := buildDimensionWhere(visWhere, visParams, ownerFilter, deviceFilter, toolFilter, modelFilters, groupDeviceIDs, groupOwnerIDs, tagDeviceIDs)

	tzDelta := time.Duration(tzOffsetMin) * time.Minute
	localNow := now.Add(tzDelta)
	todayStart := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, time.UTC).Add(-tzDelta)
	heatmapStart := todayStart.AddDate(0, 0, -364)

	// 1. 365-day heatmap SQL aggregation (uses pre-aggregated usage_hourly_rollups when in sync).
	heatSource := rawUsage
	if rollupsReady && tzOffsetMin%60 == 0 {
		heatSource = historicalUsage
	} else if hasArchive {
		heatSource = usageWithRetainedTimes(dimWhere)
	}
	heatmap, err := queryHeatmap(ctx, e.App, heatSource, dimWhere, dimParams, heatmapStart, now, tzOffsetMin)
	if err != nil {
		return protocol.AnalyticsResponse{}, http.StatusInternalServerError, "Failed to query heatmap.", err
	}

	// 2. Today's per-device stats SQL aggregation.
	todayWhere, todayParams := buildRangeWhere(dimWhere, dimParams, todayStart, now)
	todayByDev, err := queryDeviceAgg(ctx, e.App, rawUsage, todayWhere, todayParams)
	if err != nil {
		return protocol.AnalyticsResponse{}, http.StatusInternalServerError, "Failed to query today device stats.", err
	}

	// Build range WHERE clause (dimension filters + fromTime/toTime).
	rangeWhere, rangeParams := buildRangeWhere(dimWhere, dimParams, fromTime, toTime)
	if rangeSource == historicalUsage {
		rangeParams["current_hour"] = now.Truncate(time.Hour).Format(sqliteTimeLayout)
	}

	// 3. Range stats: by_model, by_tool, by_project, by_device, timeseries, and MIN(recorded_at).
	rawByModel, err := queryBreakdown(ctx, e.App, rangeSource, "model", rangeWhere, rangeParams)
	if err != nil {
		return protocol.AnalyticsResponse{}, http.StatusInternalServerError, "Failed to query model breakdown.", err
	}

	var kpi protocol.KPISummary
	for i := range rawByModel {
		m := &rawByModel[i]
		if pricingSvc != nil && m.CacheReadTokens > 0 {
			kpi.CacheSavingsUSD += pricingSvc.CalculateCacheSavings(m.Key, m.CacheReadTokens)
		}
		kpi.InputTokens += m.InputTokens
		kpi.OutputTokens += m.OutputTokens
		kpi.CacheReadTokens += m.CacheReadTokens
		kpi.CacheWriteTokens += m.CacheWriteTokens
		kpi.TotalTokens += m.TotalTokens
		kpi.TotalCostUSD += m.CostUSD
		kpi.RecordCount += m.RecordCount
	}

	byTool, err := queryBreakdown(ctx, e.App, rangeSource, "tool", rangeWhere, rangeParams)
	if err != nil {
		return protocol.AnalyticsResponse{}, http.StatusInternalServerError, "Failed to query tool breakdown.", err
	}

	byProject, err := queryTopProjects(ctx, e.App, rangeWhere, rangeParams, 10)
	if err != nil {
		return protocol.AnalyticsResponse{}, http.StatusInternalServerError, "Failed to query project breakdown.", err
	}

	rangeByDev, err := queryDeviceAgg(ctx, e.App, rangeSource, rangeWhere, rangeParams)
	if err != nil {
		return protocol.AnalyticsResponse{}, http.StatusInternalServerError, "Failed to query range device stats.", err
	}

	useHourly := !fromTime.IsZero() && toTime.Sub(fromTime) <= 48*time.Hour
	seriesSource := rawUsage
	if rangeSource == historicalUsage {
		seriesSource = heatSource
	}
	timeseries, err := queryTimeseries(ctx, e.App, seriesSource, rangeWhere, rangeParams, useHourly, tzOffsetMin)
	if err != nil {
		return protocol.AnalyticsResponse{}, http.StatusInternalServerError, "Failed to query timeseries.", err
	}

	if pricingSvc != nil {
		window, params := buildRangeWhere("1=1", dimParams, fromTime, toTime)
		params["heat_start"] = heatmapStart.Format(sqliteTimeLayout)
		params["today_start"] = todayStart.Format(sqliteTimeLayout)
		params["now"] = now.Format(sqliteTimeLayout)
		if err := applyZeroCostFallback(ctx, e.App, pricingSvc, dimWhere, window, params, useHourly, tzOffsetMin, &kpi, rawByModel, byTool, rangeByDev, timeseries, heatmap, todayByDev); err != nil {
			return protocol.AnalyticsResponse{}, http.StatusInternalServerError, "Failed to compute fallback pricing.", err
		}
	}
	byModel := mergeModelBreakdown(rawByModel)

	var earliestInRange time.Time
	if fromTime.IsZero() {
		firstSource := rawUsage
		if rangeSource == historicalUsage {
			firstSource = usageWithRetainedTimes(dimWhere)
		}
		earliestInRange, err = queryEarliestRecordedAt(ctx, e.App, firstSource, rangeWhere, rangeParams)
		if err != nil {
			return protocol.AnalyticsResponse{}, http.StatusInternalServerError, "Failed to query earliest record time.", err
		}
	}

	// Cache hit rate & burn rate.
	if denom := kpi.InputTokens + kpi.CacheReadTokens + kpi.CacheWriteTokens; denom > 0 {
		kpi.CacheHitRate = float64(kpi.CacheReadTokens) / float64(denom)
	}
	windowHours := computeWindowHours(fromTime, toTime, earliestInRange, now)
	if windowHours > 0 {
		kpi.BurnRateTokensPerHour = float64(kpi.TotalTokens) / windowHours
	}

	// Build device summaries (both filtered ByDevice and FilterOptions.Devices).
	byDevice := make([]protocol.DeviceSummary, 0, len(devices))
	allFilterDevices := make([]protocol.DeviceSummary, 0, len(devices))
	for _, d := range devices {
		ownerRec := userByID[d.GetString("owner")]
		summary := buildDeviceSummary(d, ownerRec, now, isGuest, rangeByDev[d.Id], todayByDev[d.Id])
		allFilterDevices = append(allFilterDevices, summary)

		if ownerFilter != "" && d.GetString("owner") != ownerFilter {
			continue
		}
		if deviceFilter != "" && d.Id != deviceFilter {
			continue
		}
		if groupFilter != "" && !matchesGroup(d, ownerRec, groupFilter) {
			continue
		}
		if tagFilter != "" && !matchesTag(d, tagFilter) {
			continue
		}
		if summary.Online {
			kpi.ActiveDevices++
		}
		byDevice = append(byDevice, summary)
	}

	sort.Slice(byDevice, func(i, j int) bool {
		if byDevice[i].TotalTokens != byDevice[j].TotalTokens {
			return byDevice[i].TotalTokens > byDevice[j].TotalTokens
		}
		return byDevice[i].DeviceName < byDevice[j].DeviceName
	})
	sort.Slice(allFilterDevices, func(i, j int) bool {
		return allFilterDevices[i].DeviceName < allFilterDevices[j].DeviceName
	})

	ownerOptions := buildOwnerFilterOptions(users, isGuest)

	return protocol.AnalyticsResponse{
		KPI:        kpi,
		Timeseries: timeseries,
		ByTool:     byTool,
		ByModel:    byModel,
		ByProject:  byProject,
		ByDevice:   byDevice,
		Heatmap:    heatmap,
		Filters: protocol.FilterOptions{
			Tools:   tools,
			Models:  models,
			Devices: allFilterDevices,
			Groups:  sortedKeys(groupSet),
			Tags:    sortedKeys(tagSet),
			Owners:  ownerOptions,
		},
	}, http.StatusOK, "", nil
}

func matchesTag(d *core.Record, tagFilter string) bool {
	if d == nil || tagFilter == "" {
		return false
	}
	for _, t := range decodeStringSlice(d.Get("tags")) {
		if strings.EqualFold(strings.TrimSpace(t), tagFilter) {
			return true
		}
	}
	return false
}

func buildDeviceSummary(d, ownerRec *core.Record, now time.Time, isGuest bool, rangeAgg, todayAgg deviceAggRow) protocol.DeviceSummary {
	ownerName := ""
	if ownerRec != nil {
		ownerName = ownerRec.GetString("name")
		if ownerName == "" && !isGuest {
			ownerName = ownerRec.GetString("email")
		}
	}
	lastSeen := d.GetDateTime("last_seen").Time().UTC()
	var lastSeenPtr *time.Time
	if !lastSeen.IsZero() {
		lastSeenPtr = &lastSeen
	}
	updateError := d.GetString("update_error")
	summary := protocol.DeviceSummary{
		DeviceID:       d.Id,
		DeviceName:     d.GetString("name"),
		OS:             d.GetString("os"),
		Arch:           d.GetString("arch"),
		AgentVersion:   d.GetString("agent_version"),
		LastSeenAt:     lastSeenPtr,
		Online:         isDeviceOnline(d, now),
		Disabled:       d.GetBool("disabled"),
		TotalTokens:    rangeAgg.TotalTokens,
		CostUSD:        rangeAgg.CostUSD,
		TodayTokens:    todayAgg.TotalTokens,
		TodayCostUSD:   todayAgg.CostUSD,
		GroupName:      d.GetString("group_name"),
		Tags:           decodeStringSlice(d.Get("tags")),
		Owner:          d.GetString("owner"),
		OwnerName:      ownerName,
		ActiveTools:    decodeStringSlice(d.Get("active_tools")),
		DeployMode:     d.GetString("deploy_mode"),
		CanSelfUpdate:  d.GetBool("can_self_update"),
		DesiredVersion: d.GetString("desired_version"),
		UpdateStatus:   d.GetString("update_status"),
		UpdateError:    updateError,
	}
	if isGuest {
		summary.OS = ""
		summary.Arch = ""
		summary.AgentVersion = ""
		summary.Owner = ""
		summary.DeployMode = ""
		summary.CanSelfUpdate = false
		summary.DesiredVersion = ""
		summary.UpdateStatus = ""
		summary.UpdateError = ""
	}
	return summary
}

func buildOwnerFilterOptions(users []*core.Record, isGuest bool) []protocol.OwnerFilterOption {
	ownerOptions := make([]protocol.OwnerFilterOption, 0, len(users))
	for _, u := range users {
		email := u.GetString("email")
		name := u.GetString("name")
		if isGuest {
			email = ""
			if name == "" {
				if uname := strings.TrimSpace(u.GetString("username")); uname != "" && !strings.Contains(uname, "@") {
					name = uname
				}
			}
		}
		ownerOptions = append(ownerOptions, protocol.OwnerFilterOption{
			ID:        u.Id,
			Name:      name,
			Email:     email,
			TeamGroup: u.GetString("team_group"),
		})
	}
	sort.Slice(ownerOptions, func(i, j int) bool {
		if ownerOptions[i].Email != ownerOptions[j].Email {
			return ownerOptions[i].Email < ownerOptions[j].Email
		}
		if ownerOptions[i].Name != ownerOptions[j].Name {
			return ownerOptions[i].Name < ownerOptions[j].Name
		}
		return ownerOptions[i].ID < ownerOptions[j].ID
	})
	return ownerOptions
}

func emptyAnalyticsResponse() protocol.AnalyticsResponse {
	return protocol.AnalyticsResponse{
		Timeseries: []protocol.TimeseriesPoint{},
		ByTool:     []protocol.BreakdownItem{},
		ByModel:    []protocol.BreakdownItem{},
		ByDevice:   []protocol.DeviceSummary{},
		Heatmap:    []protocol.HeatmapDay{},
		Filters: protocol.FilterOptions{
			Tools:   []string{},
			Models:  []string{},
			Devices: []protocol.DeviceSummary{},
			Groups:  []string{},
			Owners:  []protocol.OwnerFilterOption{},
		},
	}
}

func resolveTimeWindow(rangeParam, fromParam, toParam string, now time.Time) (time.Time, time.Time, error) {
	if fromParam != "" || toParam != "" {
		var fromTime, toTime time.Time
		if fromParam != "" {
			t, err := parseFlexibleTime(fromParam, false)
			if err != nil {
				return time.Time{}, time.Time{}, err
			}
			fromTime = t
		}
		if toParam != "" {
			t, err := parseFlexibleTime(toParam, true)
			if err != nil {
				return time.Time{}, time.Time{}, err
			}
			toTime = t
		} else {
			toTime = now
		}
		if !fromTime.IsZero() && !toTime.IsZero() && fromTime.After(toTime) {
			return time.Time{}, time.Time{}, fmt.Errorf("from must not be after to")
		}
		return fromTime, toTime, nil
	}

	switch rangeParam {
	case "", "30d":
		return now.Add(-30 * 24 * time.Hour), now, nil
	case "24h":
		return now.Add(-24 * time.Hour), now, nil
	case "7d":
		return now.Add(-7 * 24 * time.Hour), now, nil
	case "90d":
		return now.Add(-90 * 24 * time.Hour), now, nil
	case "365d":
		return now.Add(-365 * 24 * time.Hour), now, nil
	case "all":
		return time.Time{}, now, nil
	default:
		return now.Add(-30 * 24 * time.Hour), now, nil
	}
}

func parseFlexibleTime(raw string, endOfDay bool) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.UTC(), nil
	}
	t, err := time.Parse("2006-01-02", raw)
	if err != nil {
		return time.Time{}, err
	}
	if endOfDay {
		return time.Date(t.Year(), t.Month(), t.Day(), 23, 59, 59, 999999999, time.UTC), nil
	}
	return t.UTC(), nil
}

func matchesGroup(device, owner *core.Record, group string) bool {
	if device != nil && strings.EqualFold(strings.TrimSpace(device.GetString("group_name")), group) {
		return true
	}
	if owner != nil && strings.EqualFold(strings.TrimSpace(owner.GetString("team_group")), group) {
		return true
	}
	return false
}

func computeWindowHours(fromTime, toTime, earliestInRange, now time.Time) float64 {
	end := toTime
	if end.IsZero() {
		end = now
	}
	start := fromTime
	if start.IsZero() {
		start = earliestInRange
	}
	if start.IsZero() || !end.After(start) {
		return 1.0
	}
	hours := end.Sub(start).Hours()
	if hours < 1.0 {
		return 1.0
	}
	return hours
}

type deviceAggRow struct {
	DeviceID    string  `db:"device_id"`
	TotalTokens int64   `db:"total_tokens"`
	CostUSD     float64 `db:"cost_usd"`
}

func cloneParams(src dbx.Params) dbx.Params {
	dst := make(dbx.Params, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func buildInClause(col string, ids []string, prefix string, params dbx.Params) string {
	if len(ids) == 0 {
		return "1=0"
	}
	placeholders := make([]string, len(ids))
	for i, id := range ids {
		key := fmt.Sprintf("%s_%d", prefix, i)
		placeholders[i] = "{:" + key + "}"
		params[key] = id
	}
	return fmt.Sprintf("%s IN (%s)", col, strings.Join(placeholders, ", "))
}

func buildVisibilityWhere(isAll bool, visibleOwners []string) (string, dbx.Params) {
	params := dbx.Params{}
	if isAll {
		return "1=1", params
	}
	return buildInClause("owner", visibleOwners, "vis_owner", params), params
}

func buildDimensionWhere(visWhere string, visParams dbx.Params, ownerFilter, deviceFilter, toolFilter string, modelFilters, groupDeviceIDs, groupOwnerIDs, tagDeviceIDs []string) (string, dbx.Params) {
	params := cloneParams(visParams)
	clauses := []string{visWhere}
	if ownerFilter != "" {
		clauses = append(clauses, "owner = {:owner_filter}")
		params["owner_filter"] = ownerFilter
	}
	if deviceFilter != "" {
		clauses = append(clauses, "device = {:device_filter}")
		params["device_filter"] = deviceFilter
	}
	if toolFilter != "" {
		clauses = append(clauses, "tool = {:tool_filter}")
		params["tool_filter"] = toolFilter
	}
	if len(modelFilters) == 1 {
		clauses = append(clauses, "model = {:model_filter}")
		params["model_filter"] = modelFilters[0]
	} else if len(modelFilters) > 1 {
		clauses = append(clauses, buildInClause("model", modelFilters, "model_filter", params))
	}
	if len(groupDeviceIDs) > 0 && len(groupOwnerIDs) > 0 {
		devIn := buildInClause("device", groupDeviceIDs, "grp_dev", params)
		ownIn := buildInClause("owner", groupOwnerIDs, "grp_own", params)
		clauses = append(clauses, fmt.Sprintf("(%s OR %s)", devIn, ownIn))
	} else if len(groupDeviceIDs) > 0 {
		clauses = append(clauses, buildInClause("device", groupDeviceIDs, "grp_dev", params))
	} else if len(groupOwnerIDs) > 0 {
		clauses = append(clauses, buildInClause("owner", groupOwnerIDs, "grp_own", params))
	}
	if len(tagDeviceIDs) > 0 {
		clauses = append(clauses, buildInClause("device", tagDeviceIDs, "tag_dev", params))
	}
	return strings.Join(clauses, " AND "), params
}

const sqliteTimeLayout = "2006-01-02 15:04:05.000Z"

func buildRangeWhere(dimWhere string, dimParams dbx.Params, fromTime, toTime time.Time) (string, dbx.Params) {
	params := cloneParams(dimParams)
	clauses := []string{dimWhere}
	if !fromTime.IsZero() {
		clauses = append(clauses, "recorded_at >= {:from_time}")
		params["from_time"] = fromTime.UTC().Format(sqliteTimeLayout)
	}
	if !toTime.IsZero() {
		clauses = append(clauses, "recorded_at <= {:to_time}")
		params["to_time"] = toTime.UTC().Format(sqliteTimeLayout)
	}
	return strings.Join(clauses, " AND "), params
}

func queryDistinctField(ctx context.Context, app core.App, field, where string, params dbx.Params, hasArchive bool) ([]string, error) {
	switch field {
	case "tool", "model":
	default:
		return nil, fmt.Errorf("unsupported distinct field %q", field)
	}
	type row struct {
		Val string `db:"val"`
	}
	var rows []row
	source := "usage_records"
	if hasArchive {
		source = "usage_hourly_rollups"
	}
	q := fmt.Sprintf("SELECT DISTINCT %s AS val FROM %s WHERE %s AND %s != '' ORDER BY %s ASC", field, source, where, field, field)
	if err := app.DB().NewQuery(q).WithContext(ctx).Bind(params).All(&rows); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		if r.Val != "" {
			out = append(out, r.Val)
		}
	}
	return out, nil
}

const rawUsage = `(SELECT *, 1 AS record_count FROM usage_records)`

const historicalUsage = `(
	SELECT bucket_hour AS recorded_at, owner, device, tool, model, input_tokens, output_tokens,
		cache_read_tokens, cache_write_tokens, cost_usd, record_count
	FROM usage_hourly_rollups WHERE bucket_hour < {:current_hour}
	UNION ALL
	SELECT recorded_at, owner, device, tool, model, input_tokens, output_tokens,
		cache_read_tokens, cache_write_tokens, cost_usd, 1
	FROM usage_records WHERE recorded_at >= {:current_hour}
)`

func usageWithRetainedTimes(dimWhere string) string {
	return `(
		WITH retained AS (
			SELECT substr(recorded_at, 1, 13) || ':00:00Z' AS bucket_hour, owner, device, tool, model,
				SUM(input_tokens) AS input_tokens, SUM(output_tokens) AS output_tokens,
				SUM(cache_read_tokens) AS cache_read_tokens, SUM(cache_write_tokens) AS cache_write_tokens,
				SUM(cost_usd) AS cost_usd, COUNT(*) AS record_count
			FROM usage_records WHERE ` + dimWhere + `
			GROUP BY bucket_hour, owner, device, tool, model
		)
		SELECT recorded_at, owner, device, tool, model, input_tokens, output_tokens,
			cache_read_tokens, cache_write_tokens, cost_usd, 1 AS record_count
		FROM usage_records
		UNION ALL
		SELECT bucket_hour, owner, device, tool, model,
			totals.input_tokens - COALESCE(retained.input_tokens, 0),
			totals.output_tokens - COALESCE(retained.output_tokens, 0),
			totals.cache_read_tokens - COALESCE(retained.cache_read_tokens, 0),
			totals.cache_write_tokens - COALESCE(retained.cache_write_tokens, 0),
			MAX(0, totals.cost_usd - COALESCE(retained.cost_usd, 0)),
			totals.record_count - COALESCE(retained.record_count, 0)
		FROM usage_hourly_rollups AS totals LEFT JOIN retained USING (bucket_hour, owner, device, tool, model)
		WHERE totals.record_count > COALESCE(retained.record_count, 0)
	)`
}

func rollupCoverage(ctx context.Context, app core.App) (ready, archived bool, err error) {
	var countDelta int64
	var costDelta float64
	err = app.DB().NewQuery(`SELECT rollups.total - raw.total, rollups.cost - raw.cost FROM
		(SELECT COALESCE(SUM(record_count), 0) AS total, COALESCE(SUM(cost_usd), 0) AS cost FROM usage_hourly_rollups) AS rollups,
		(SELECT COUNT(*) AS total, COALESCE(SUM(cost_usd), 0) AS cost FROM usage_records) AS raw`).
		WithContext(ctx).Row(&countDelta, &costDelta)
	if err != nil {
		return false, false, err
	}
	return countDelta > 0 || (countDelta == 0 && math.Abs(costDelta) < 1e-6), countDelta > 0, nil
}

func queryHeatmap(ctx context.Context, app core.App, source, dimWhere string, dimParams dbx.Params, start, end time.Time, tzOffsetMin int) ([]protocol.HeatmapDay, error) {
	type row struct {
		Date        string  `db:"date"`
		TotalTokens int64   `db:"total_tokens"`
		CostUSD     float64 `db:"cost_usd"`
		RecordCount int64   `db:"record_count"`
	}
	var rows []row

	where, params := buildRangeWhere(dimWhere, dimParams, start, end)
	if source == historicalUsage {
		params["current_hour"] = end.Truncate(time.Hour).Format(sqliteTimeLayout)
	}
	dateExpr := fmt.Sprintf("substr(%s, 1, 10)", sqliteTimeShiftExpr("recorded_at", tzOffsetMin))
	q := fmt.Sprintf(`SELECT
		%s AS date,
		COALESCE(SUM(COALESCE(input_tokens, 0) + COALESCE(output_tokens, 0) + COALESCE(cache_read_tokens, 0) + COALESCE(cache_write_tokens, 0)), 0) AS total_tokens,
		COALESCE(SUM(cost_usd), 0) AS cost_usd,
		SUM(record_count) AS record_count
	FROM %s
	WHERE %s
	GROUP BY %s
	ORDER BY date ASC`, dateExpr, source, where, dateExpr)
	if err := app.DB().NewQuery(q).WithContext(ctx).Bind(params).All(&rows); err != nil {
		return nil, err
	}
	out := make([]protocol.HeatmapDay, 0, len(rows))
	for _, r := range rows {
		out = append(out, protocol.HeatmapDay{
			Date:        r.Date,
			TotalTokens: r.TotalTokens,
			CostUSD:     r.CostUSD,
			RecordCount: r.RecordCount,
		})
	}
	return out, nil
}

func queryDeviceAgg(ctx context.Context, app core.App, source, where string, params dbx.Params) (map[string]deviceAggRow, error) {
	var rows []deviceAggRow
	q := fmt.Sprintf(`SELECT
		device AS device_id,
		COALESCE(SUM(COALESCE(input_tokens, 0) + COALESCE(output_tokens, 0) + COALESCE(cache_read_tokens, 0) + COALESCE(cache_write_tokens, 0)), 0) AS total_tokens,
		COALESCE(SUM(cost_usd), 0) AS cost_usd
	FROM %s
	WHERE %s
	GROUP BY device`, source, where)
	if err := app.DB().NewQuery(q).WithContext(ctx).Bind(params).All(&rows); err != nil {
		return nil, err
	}
	out := make(map[string]deviceAggRow, len(rows))
	for _, r := range rows {
		out[r.DeviceID] = r
	}
	return out, nil
}

func queryBreakdown(ctx context.Context, app core.App, source, field, rangeWhere string, rangeParams dbx.Params) ([]protocol.BreakdownItem, error) {
	switch field {
	case "tool", "model":
	default:
		return nil, fmt.Errorf("unsupported breakdown field %q", field)
	}
	type row struct {
		Key              string  `db:"key"`
		InputTokens      int64   `db:"input_tokens"`
		OutputTokens     int64   `db:"output_tokens"`
		CacheReadTokens  int64   `db:"cache_read_tokens"`
		CacheWriteTokens int64   `db:"cache_write_tokens"`
		TotalTokens      int64   `db:"total_tokens"`
		CostUSD          float64 `db:"cost_usd"`
		RecordCount      int64   `db:"record_count"`
	}
	var rows []row
	q := fmt.Sprintf(`SELECT
		CASE WHEN %s = '' THEN 'unknown' ELSE %s END AS key,
		COALESCE(SUM(input_tokens), 0) AS input_tokens,
		COALESCE(SUM(output_tokens), 0) AS output_tokens,
		COALESCE(SUM(cache_read_tokens), 0) AS cache_read_tokens,
		COALESCE(SUM(cache_write_tokens), 0) AS cache_write_tokens,
		COALESCE(SUM(COALESCE(input_tokens, 0) + COALESCE(output_tokens, 0) + COALESCE(cache_read_tokens, 0) + COALESCE(cache_write_tokens, 0)), 0) AS total_tokens,
		COALESCE(SUM(cost_usd), 0) AS cost_usd,
		SUM(record_count) AS record_count
	FROM %s
	WHERE %s
	GROUP BY key
	ORDER BY total_tokens DESC, key ASC`, field, field, source, rangeWhere)
	if err := app.DB().NewQuery(q).WithContext(ctx).Bind(rangeParams).All(&rows); err != nil {
		return nil, err
	}
	out := make([]protocol.BreakdownItem, 0, len(rows))
	for _, r := range rows {
		out = append(out, protocol.BreakdownItem{
			Key:              r.Key,
			Label:            r.Key,
			InputTokens:      r.InputTokens,
			OutputTokens:     r.OutputTokens,
			CacheReadTokens:  r.CacheReadTokens,
			CacheWriteTokens: r.CacheWriteTokens,
			TotalTokens:      r.TotalTokens,
			CostUSD:          r.CostUSD,
			RecordCount:      r.RecordCount,
		})
	}
	return out, nil
}

func queryTopProjects(ctx context.Context, app core.App, rangeWhere string, rangeParams dbx.Params, limit int) ([]protocol.BreakdownItem, error) {
	if limit <= 0 {
		limit = 10
	}
	type row struct {
		Key              string  `db:"key"`
		InputTokens      int64   `db:"input_tokens"`
		OutputTokens     int64   `db:"output_tokens"`
		CacheReadTokens  int64   `db:"cache_read_tokens"`
		CacheWriteTokens int64   `db:"cache_write_tokens"`
		TotalTokens      int64   `db:"total_tokens"`
		CostUSD          float64 `db:"cost_usd"`
		RecordCount      int64   `db:"record_count"`
	}
	var rows []row
	params := cloneParams(rangeParams)
	params["proj_limit"] = limit
	q := fmt.Sprintf(`SELECT
		project_hash AS key,
		COALESCE(SUM(input_tokens), 0) AS input_tokens,
		COALESCE(SUM(output_tokens), 0) AS output_tokens,
		COALESCE(SUM(cache_read_tokens), 0) AS cache_read_tokens,
		COALESCE(SUM(cache_write_tokens), 0) AS cache_write_tokens,
		COALESCE(SUM(COALESCE(input_tokens, 0) + COALESCE(output_tokens, 0) + COALESCE(cache_read_tokens, 0) + COALESCE(cache_write_tokens, 0)), 0) AS total_tokens,
		COALESCE(SUM(cost_usd), 0) AS cost_usd,
		COUNT(*) AS record_count
	FROM usage_records
	WHERE %s AND COALESCE(project_hash, '') != ''
	GROUP BY project_hash
	ORDER BY total_tokens DESC, key ASC
	LIMIT {:proj_limit}`, rangeWhere)
	if err := app.DB().NewQuery(q).WithContext(ctx).Bind(params).All(&rows); err != nil {
		return nil, err
	}
	out := make([]protocol.BreakdownItem, 0, len(rows))
	for _, r := range rows {
		label := r.Key
		if len(label) > 8 {
			label = label[:8]
		}
		out = append(out, protocol.BreakdownItem{
			Key:              r.Key,
			Label:            "proj:" + label,
			InputTokens:      r.InputTokens,
			OutputTokens:     r.OutputTokens,
			CacheReadTokens:  r.CacheReadTokens,
			CacheWriteTokens: r.CacheWriteTokens,
			TotalTokens:      r.TotalTokens,
			CostUSD:          r.CostUSD,
			RecordCount:      r.RecordCount,
		})
	}
	return out, nil
}

func queryTimeseries(ctx context.Context, app core.App, source, rangeWhere string, rangeParams dbx.Params, useHourly bool, tzOffsetMin int) ([]protocol.TimeseriesPoint, error) {
	shifted := sqliteTimeShiftExpr("recorded_at", tzOffsetMin)
	bucketExpr := fmt.Sprintf("substr(%s, 1, 10)", shifted)
	if useHourly {
		bucketExpr = "replace(substr(recorded_at, 1, 13), ' ', 'T') || ':00Z'"
	}
	type row struct {
		Timestamp        string  `db:"timestamp"`
		InputTokens      int64   `db:"input_tokens"`
		OutputTokens     int64   `db:"output_tokens"`
		CacheReadTokens  int64   `db:"cache_read_tokens"`
		CacheWriteTokens int64   `db:"cache_write_tokens"`
		TotalTokens      int64   `db:"total_tokens"`
		CostUSD          float64 `db:"cost_usd"`
	}
	var rows []row
	q := fmt.Sprintf(`SELECT
		%s AS timestamp,
		COALESCE(SUM(input_tokens), 0) AS input_tokens,
		COALESCE(SUM(output_tokens), 0) AS output_tokens,
		COALESCE(SUM(cache_read_tokens), 0) AS cache_read_tokens,
		COALESCE(SUM(cache_write_tokens), 0) AS cache_write_tokens,
		COALESCE(SUM(COALESCE(input_tokens, 0) + COALESCE(output_tokens, 0) + COALESCE(cache_read_tokens, 0) + COALESCE(cache_write_tokens, 0)), 0) AS total_tokens,
		COALESCE(SUM(cost_usd), 0) AS cost_usd
	FROM %s
	WHERE %s
	GROUP BY timestamp
	ORDER BY timestamp ASC`, bucketExpr, source, rangeWhere)
	if err := app.DB().NewQuery(q).WithContext(ctx).Bind(rangeParams).All(&rows); err != nil {
		return nil, err
	}
	out := make([]protocol.TimeseriesPoint, 0, len(rows))
	for _, r := range rows {
		out = append(out, protocol.TimeseriesPoint{
			Timestamp:        r.Timestamp,
			InputTokens:      r.InputTokens,
			OutputTokens:     r.OutputTokens,
			CacheReadTokens:  r.CacheReadTokens,
			CacheWriteTokens: r.CacheWriteTokens,
			TotalTokens:      r.TotalTokens,
			CostUSD:          r.CostUSD,
		})
	}
	return out, nil
}

func queryEarliestRecordedAt(ctx context.Context, app core.App, source, rangeWhere string, rangeParams dbx.Params) (time.Time, error) {
	var row struct {
		MinAt sql.NullString `db:"min_at"`
	}
	q := fmt.Sprintf("SELECT MIN(recorded_at) AS min_at FROM %s WHERE %s", source, rangeWhere)
	if err := app.DB().NewQuery(q).WithContext(ctx).Bind(rangeParams).One(&row); err != nil {
		return time.Time{}, err
	}
	if !row.MinAt.Valid || row.MinAt.String == "" {
		return time.Time{}, nil
	}
	return parseSQLiteTime(row.MinAt.String)
}

func parseSQLiteTime(raw string) (time.Time, error) {
	formats := []string{
		"2006-01-02 15:04:05.000Z",
		"2006-01-02 15:04:05Z",
		"2006-01-02 15:04:05",
		time.RFC3339Nano,
		time.RFC3339,
	}
	for _, layout := range formats {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("unrecognized recorded_at timestamp: %q", raw)
}

func canonicalModelName(raw string) string {
	if norm := pricing.NormalizeDisplayModel(raw); norm != "" {
		return norm
	}
	return strings.TrimSpace(raw)
}

func mergeModelBreakdown(items []protocol.BreakdownItem) []protocol.BreakdownItem {
	grouped := make(map[string]protocol.BreakdownItem, len(items))
	for _, item := range items {
		key := canonicalModelName(item.Key)
		if key == "" {
			key = "unknown"
		}
		acc, ok := grouped[key]
		if !ok {
			acc = protocol.BreakdownItem{
				Key:   key,
				Label: key,
			}
		}
		acc.InputTokens += item.InputTokens
		acc.OutputTokens += item.OutputTokens
		acc.CacheReadTokens += item.CacheReadTokens
		acc.CacheWriteTokens += item.CacheWriteTokens
		acc.TotalTokens += item.TotalTokens
		acc.CostUSD += item.CostUSD
		acc.RecordCount += item.RecordCount
		grouped[key] = acc
	}

	out := make([]protocol.BreakdownItem, 0, len(grouped))
	for _, item := range grouped {
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].TotalTokens != out[j].TotalTokens {
			return out[i].TotalTokens > out[j].TotalTokens
		}
		return out[i].Key < out[j].Key
	})
	return out
}

func sortedKeys(m map[string]struct{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func applyZeroCostFallback(
	ctx context.Context,
	app core.App,
	pricingSvc *pricing.Service,
	dimWhere, window string,
	params dbx.Params,
	useHourly bool,
	tzOffsetMin int,
	kpi *protocol.KPISummary,
	byModel []protocol.BreakdownItem,
	byTool []protocol.BreakdownItem,
	rangeByDev map[string]deviceAggRow,
	timeseries []protocol.TimeseriesPoint,
	heatmap []protocol.HeatmapDay,
	todayByDev map[string]deviceAggRow,
) error {
	shifted := sqliteTimeShiftExpr("recorded_at", tzOffsetMin)
	heatDayExpr := fmt.Sprintf("substr(%s, 1, 10)", shifted)
	bucketExpr := heatDayExpr
	if useHourly {
		bucketExpr = "replace(substr(recorded_at, 1, 13), ' ', 'T') || ':00Z'"
	}
	type zeroRow struct {
		InRange          bool   `db:"in_range"`
		InHeatmap        bool   `db:"in_heatmap"`
		IsToday          bool   `db:"is_today"`
		Model            string `db:"model"`
		Tool             string `db:"tool"`
		DeviceID         string `db:"device_id"`
		Bucket           string `db:"bucket"`
		HeatDay          string `db:"heat_day"`
		InputTokens      int64  `db:"input_tokens"`
		OutputTokens     int64  `db:"output_tokens"`
		CacheReadTokens  int64  `db:"cache_read_tokens"`
		CacheWriteTokens int64  `db:"cache_write_tokens"`
	}
	var rows []zeroRow
	q := fmt.Sprintf(`SELECT
		CASE WHEN model = '' THEN 'unknown' ELSE model END AS model,
		CASE WHEN tool = '' THEN 'unknown' ELSE tool END AS tool,
		device AS device_id,
		%s AS bucket,
		%s AS heat_day,
		(%s) AS in_range,
		recorded_at BETWEEN {:heat_start} AND {:now} AS in_heatmap,
		recorded_at >= {:today_start} AS is_today,
		COALESCE(SUM(input_tokens), 0) AS input_tokens,
		COALESCE(SUM(output_tokens), 0) AS output_tokens,
		COALESCE(SUM(cache_read_tokens), 0) AS cache_read_tokens,
		COALESCE(SUM(cache_write_tokens), 0) AS cache_write_tokens
	FROM usage_records
	WHERE (%s) AND cost_usd <= 0 AND cost_reported = FALSE
	  AND recorded_at <= {:now}
	  AND ((%s) OR recorded_at >= {:heat_start})
	GROUP BY model, tool, device_id, bucket, heat_day, in_range, in_heatmap, is_today`, bucketExpr, heatDayExpr, window, dimWhere, window)
	if err := app.DB().NewQuery(q).WithContext(ctx).Bind(params).All(&rows); err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}

	modelIdx := make(map[string]int, len(byModel))
	for i := range byModel {
		modelIdx[byModel[i].Key] = i
	}
	toolIdx := make(map[string]int, len(byTool))
	for i := range byTool {
		toolIdx[byTool[i].Key] = i
	}
	tsIdx := make(map[string]int, len(timeseries))
	for i := range timeseries {
		tsIdx[timeseries[i].Timestamp] = i
	}

	heatIdx := make(map[string]int, len(heatmap))
	for i := range heatmap {
		heatIdx[heatmap[i].Date] = i
	}

	for _, r := range rows {
		cost := pricingSvc.CalculateCost(r.Model, r.InputTokens, r.OutputTokens, r.CacheReadTokens, r.CacheWriteTokens)
		if cost <= 0 {
			continue
		}
		if r.InHeatmap {
			if index, ok := heatIdx[r.HeatDay]; ok {
				heatmap[index].CostUSD += cost
			}
		}
		if r.IsToday {
			dev := todayByDev[r.DeviceID]
			dev.CostUSD += cost
			todayByDev[r.DeviceID] = dev
		}
		if !r.InRange {
			continue
		}
		kpi.TotalCostUSD += cost
		if idx, ok := modelIdx[r.Model]; ok {
			byModel[idx].CostUSD += cost
		}
		if idx, ok := toolIdx[r.Tool]; ok {
			byTool[idx].CostUSD += cost
		}
		if dev, ok := rangeByDev[r.DeviceID]; ok {
			dev.CostUSD += cost
			rangeByDev[r.DeviceID] = dev
		}
		if idx, ok := tsIdx[r.Bucket]; ok {
			timeseries[idx].CostUSD += cost
		}
	}
	return nil
}
