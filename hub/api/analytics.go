package api

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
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

func handleAnalytics(pricingSvc *pricing.Service) func(*core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		resp, statusCode, errMsg, err := computeAnalytics(e, pricingSvc, false)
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
		h := e.Response.Header()
		h.Set("Cache-Control", "no-store")
		ensureVaryHeader(h, "Authorization")
		etag, err := computeAnalyticsWeakETag(resp)
		if err != nil {
			return e.InternalServerError("Failed to encode analytics response.", err)
		}
		h.Set("ETag", etag)
		if matchesIfNoneMatch(e.Request.Header.Get("If-None-Match"), etag) {
			return e.NoContent(http.StatusNotModified)
		}
		payload, err := json.Marshal(resp)
		if err != nil {
			return e.InternalServerError("Failed to encode analytics response.", err)
		}
		return e.Blob(http.StatusOK, "application/json", payload)
	}
}

func ensureVaryHeader(h http.Header, value string) {
	for _, existing := range h.Values("Vary") {
		for _, part := range strings.Split(existing, ",") {
			if strings.EqualFold(strings.TrimSpace(part), value) {
				return
			}
		}
	}
	h.Add("Vary", value)
}

func truncateRFC3339ToHour(ts string) string {
	if len(ts) >= 13 {
		return ts[:13]
	}
	return ts
}

// computeAnalyticsWeakETag computes a weak ETag W/"<16-hex-sha256>" over the semantically
// significant analytics payload, normalizing sub-hour rolling wall-clock boundaries and
// clock-derived burn rate so silent 30s polls on rolling ranges return 304 Not Modified
// when underlying usage and device state have not changed.
func computeAnalyticsWeakETag(resp protocol.AnalyticsResponse) (string, error) {
	normalized := resp
	normalized.Period.From = truncateRFC3339ToHour(normalized.Period.From)
	normalized.Period.To = truncateRFC3339ToHour(normalized.Period.To)
	normalized.KPI.BurnRateTokensPerHour = 0
	if normalized.Previous != nil {
		prev := *normalized.Previous
		prev.Period.From = truncateRFC3339ToHour(prev.Period.From)
		prev.Period.To = truncateRFC3339ToHour(prev.Period.To)
		prev.KPI.BurnRateTokensPerHour = 0
		normalized.Previous = &prev
	}
	hasher := sha256.New()
	if err := json.NewEncoder(hasher).Encode(normalized); err != nil {
		return "", err
	}
	var sum [sha256.Size]byte
	hasher.Sum(sum[:0])
	return fmt.Sprintf(`W/"%x"`, sum[:8]), nil
}

func stripWeakETagPrefix(tag string) (string, bool) {
	tag = strings.TrimSpace(tag)
	if strings.HasPrefix(tag, "W/") {
		tag = tag[2:]
	}
	if len(tag) >= 2 && tag[0] == '"' && tag[len(tag)-1] == '"' {
		return tag, true
	}
	return "", false
}

func matchesIfNoneMatch(headerVal, currentETag string) bool {
	headerVal = strings.TrimSpace(headerVal)
	if headerVal == "" || currentETag == "" {
		return false
	}
	targetOpaque, ok := stripWeakETagPrefix(currentETag)
	if !ok {
		return false
	}
	inQuote := false
	start := 0
	for i := 0; i <= len(headerVal); i++ {
		if i < len(headerVal) {
			if headerVal[i] == '"' {
				inQuote = !inQuote
				continue
			}
			if headerVal[i] != ',' || inQuote {
				continue
			}
		}
		token := strings.TrimSpace(headerVal[start:i])
		start = i + 1
		if token == "*" {
			return true
		}
		if opaque, valid := stripWeakETagPrefix(token); valid && opaque == targetOpaque {
			return true
		}
	}
	return false
}

const (
	maxDimensionFilterItems   = 16
	maxDimensionFilterItemLen = 128
)

func parseMultiDimensionFilter(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	parts := strings.SplitN(raw, ",", maxDimensionFilterItems*2+1)
	if len(parts) > maxDimensionFilterItems*2 {
		return nil, fmt.Errorf("too many filter values (max %d)", maxDimensionFilterItems)
	}
	seen := make(map[string]struct{}, len(parts))
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		item := strings.TrimSpace(part)
		if item == "" {
			return nil, fmt.Errorf("empty filter value")
		}
		if len(item) > maxDimensionFilterItemLen {
			return nil, fmt.Errorf("filter value exceeds max length %d", maxDimensionFilterItemLen)
		}
		if _, dup := seen[item]; dup {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
		if len(out) > maxDimensionFilterItems {
			return nil, fmt.Errorf("too many filter values (max %d)", maxDimensionFilterItems)
		}
	}
	return out, nil
}

func parseDimensionQueryParam(q url.Values, key string) ([]string, error) {
	if len(q[key]) > 1 {
		return nil, fmt.Errorf("duplicate %s filter parameter", key)
	}
	if !q.Has(key) {
		return nil, nil
	}
	return parseMultiDimensionFilter(q.Get(key))
}

func computeAnalytics(e *core.RequestEvent, pricingSvc *pricing.Service, export bool) (protocol.AnalyticsResponse, int, string, error) {
	e.Response.Header().Set("Cache-Control", "no-store")
	q := e.Request.URL.Query()
	isGuest := auth.IsGuest(e)
	if isGuest && (calendarRange(strings.TrimSpace(q.Get("range"))) || q.Get("compare") != "" || q.Has("project") || q.Has("session")) {
		return protocol.AnalyticsResponse{}, http.StatusUnauthorized, "Authentication required.", fmt.Errorf("login required for these analytics filters")
	}
	drilldown, err := parseDetailFilter(q)
	if err != nil {
		return protocol.AnalyticsResponse{}, http.StatusBadRequest, "Invalid project or session filter.", err
	}
	groupFilters, err := parseDimensionQueryParam(q, "group")
	if err != nil {
		return protocol.AnalyticsResponse{}, http.StatusBadRequest, "Invalid group filter.", err
	}
	tagFilters, err := parseDimensionQueryParam(q, "tag")
	if err != nil {
		return protocol.AnalyticsResponse{}, http.StatusBadRequest, "Invalid tag filter.", err
	}
	ownerFilters, err := parseDimensionQueryParam(q, "owner")
	if err != nil {
		return protocol.AnalyticsResponse{}, http.StatusBadRequest, "Invalid owner filter.", err
	}
	deviceFilters, err := parseDimensionQueryParam(q, "device")
	if err != nil {
		return protocol.AnalyticsResponse{}, http.StatusBadRequest, "Invalid device filter.", err
	}
	toolFilters, err := parseDimensionQueryParam(q, "tool")
	if err != nil {
		return protocol.AnalyticsResponse{}, http.StatusBadRequest, "Invalid tool filter.", err
	}
	modelSelections, err := parseDimensionQueryParam(q, "model")
	if err != nil {
		return protocol.AnalyticsResponse{}, http.StatusBadRequest, "Invalid model filter.", err
	}

	now := time.Now().UTC().Truncate(time.Millisecond).Add(time.Millisecond)
	current, prior, err := resolveAnalyticsPeriods(q, now)
	if err != nil {
		return protocol.AnalyticsResponse{}, http.StatusBadRequest, "Invalid time range parameters.", err
	}
	if export {
		prior = nil
	}

	visibleOwners, isAll, err := auth.VisibleOwnerIDs(e.App, e)
	if err != nil {
		return protocol.AnalyticsResponse{}, http.StatusUnauthorized, "Authentication required.", err
	}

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
		return emptyAnalyticsResponse(current, prior, isGuest), http.StatusOK, "", nil
	}

	ctx := e.Request.Context()
	rollupsReady, hasArchive, err := rollupCoverage(ctx, e.App)
	if err != nil {
		return protocol.AnalyticsResponse{}, http.StatusInternalServerError, "Failed to check usage history.", err
	}

	// Build visibility WHERE clause (shared by FilterOptions and dimension queries).
	visWhere, visParams := buildVisibilityWhere(isAll, visibleOwners)

	// Load FilterOptions across all visible data (cached with 60s TTL & write invalidation).
	tools, rawModels, err := loadAnalyticsFilterOptionsCached(ctx, e.App, isAll, visibleOwners, visWhere, visParams, hasArchive)
	if err != nil {
		return protocol.AnalyticsResponse{}, http.StatusInternalServerError, "Failed to query filter options.", err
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
	if len(modelSelections) > 0 {
		seenRaw := make(map[string]struct{}, len(modelSelections))
		for _, sel := range modelSelections {
			canonFilter := canonicalModelName(sel)
			if rawList, ok := canonicalToRaw[canonFilter]; ok && len(rawList) > 0 {
				for _, raw := range rawList {
					if _, dup := seenRaw[raw]; !dup {
						seenRaw[raw] = struct{}{}
						modelFilters = append(modelFilters, raw)
					}
				}
			} else if _, dup := seenRaw[sel]; !dup {
				seenRaw[sel] = struct{}{}
				modelFilters = append(modelFilters, sel)
			}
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
		resp := emptyAnalyticsResponse(current, prior, isGuest)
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

	// Resolve groupFilters against loaded devices and users (case-insensitive union).
	var groupDeviceIDs, groupOwnerIDs []string
	if len(groupFilters) > 0 {
		for _, d := range devices {
			if matchesAnyGroup(d, nil, groupFilters) {
				groupDeviceIDs = append(groupDeviceIDs, d.Id)
			}
		}
		for _, u := range users {
			if matchesAnyGroup(nil, u, groupFilters) {
				groupOwnerIDs = append(groupOwnerIDs, u.Id)
			}
		}
		if len(groupDeviceIDs) == 0 && len(groupOwnerIDs) == 0 {
			return emptyWithFilters(), http.StatusOK, "", nil
		}
	}

	// Resolve tagFilters against loaded devices (case-insensitive union).
	var tagDeviceIDs []string
	if len(tagFilters) > 0 {
		for _, d := range devices {
			if matchesAnyTag(d, tagFilters) {
				tagDeviceIDs = append(tagDeviceIDs, d.Id)
			}
		}
		if len(tagDeviceIDs) == 0 {
			return emptyWithFilters(), http.StatusOK, "", nil
		}
	}

	// Build dimension WHERE clause (visibility + owner/device/tool/model/group/tag filters).
	dimWhere, dimParams := buildDimensionWhere(visWhere, visParams, ownerFilters, deviceFilters, toolFilters, modelFilters, groupDeviceIDs, groupOwnerIDs, tagDeviceIDs)

	baseScope := analyticsScope{app: e.App, pricing: pricingSvc, where: dimWhere, params: dimParams, archived: hasArchive, now: now}
	scope := baseScope
	includeExportJSON := !export || strings.EqualFold(strings.TrimSpace(q.Get("format")), "json")
	scope.rankings = !isGuest
	scope.rhythm = includeExportJSON
	if drilldown.active() {
		scope = drilldown.retainedScope(scope)
		rollupsReady = false
	}
	guestDetailsOnly := isGuest && (!current.from.IsZero() || q.Get("to") != "")
	today := calendarDay(now.In(current.location))
	todayStart := localTimeOn(today, today, current.location)
	heatStart := today.AddDate(0, 0, -364)
	heatWindow := analyticsWindow{location: current.location, from: localTimeOn(heatStart, heatStart, current.location), to: now}
	if export {
		if guestDetailsOnly {
			scope.archived = false
			rollupsReady = false
		}
		if current.from.After(heatWindow.from) {
			heatWindow.from = current.from
		}
		if current.to.Before(heatWindow.to) {
			heatWindow.to = current.to
		}
		if current.from.After(todayStart) {
			todayStart = current.from
		}
	}
	heatmap, todayByDev, err := scope.queryActivity(ctx, heatWindow, todayStart, rollupsReady)
	if err != nil {
		return protocol.AnalyticsResponse{}, http.StatusInternalServerError, "Failed to query activity.", err
	}
	if guestDetailsOnly {
		scope.archived = false
	}
	selected, err := scope.queryPeriod(ctx, current, true)
	if err != nil {
		return protocol.AnalyticsResponse{}, http.StatusInternalServerError, "Failed to query usage period.", err
	}
	var previous *protocol.AnalyticsPrevious
	if prior != nil {
		baseline, err := scope.queryPeriod(ctx, *prior, false)
		if err != nil {
			return protocol.AnalyticsResponse{}, http.StatusInternalServerError, "Failed to query previous period.", err
		}
		previous = &protocol.AnalyticsPrevious{Period: baseline.period, KPI: baseline.kpi, Timeseries: baseline.timeseries, Available: baseline.kpi.RecordCount > 0}
	}

	// Build device summaries (both filtered ByDevice and FilterOptions.Devices).
	byDevice := make([]protocol.DeviceSummary, 0, len(devices))
	allFilterDevices := make([]protocol.DeviceSummary, 0, len(devices))
	devsByOwner := make(map[string]ownerDeviceCounts, len(users))
	for _, d := range devices {
		ownerID := d.GetString("owner")
		ownerRec := userByID[ownerID]
		summary := buildDeviceSummary(d, ownerRec, now, isGuest, selected.byDevice[d.Id], todayByDev[d.Id])
		allFilterDevices = append(allFilterDevices, summary)

		if len(ownerFilters) > 0 && !containsString(ownerFilters, ownerID) {
			continue
		}
		if len(deviceFilters) > 0 && !containsString(deviceFilters, d.Id) {
			continue
		}
		if len(groupFilters) > 0 && !matchesAnyGroup(d, ownerRec, groupFilters) {
			continue
		}
		if len(tagFilters) > 0 && !matchesAnyTag(d, tagFilters) {
			continue
		}
		if summary.Online {
			selected.kpi.ActiveDevices++
		}
		if ownerID != "" {
			c := devsByOwner[ownerID]
			c.total++
			if summary.Online {
				c.online++
			}
			devsByOwner[ownerID] = c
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

	activityRhythm := selected.activityRhythm
	if activityRhythm == nil {
		activityRhythm = []protocol.ActivitySlot{}
	}
	var byOwner []protocol.OwnerSummary
	if includeExportJSON {
		byOwner = buildOwnerSummaries(users, devsByOwner, selected.byOwner, ownerFilters, groupFilters, tagFilters, deviceFilters, isGuest)
	}

	response := protocol.AnalyticsResponse{
		Period:          selected.period,
		Previous:        previous,
		KPI:             selected.kpi,
		Timeseries:      selected.timeseries,
		ToolTimeseries:  selected.toolTimeseries,
		ModelTimeseries: selected.modelTimeseries,
		ByTool:          selected.byTool,
		ByModel:         mergeModelBreakdown(selected.byModel),
		ByToolModel:     selected.byToolModel,
		ByOwner:         byOwner,
		ByProject:       selected.byProject,
		ByDevice:        byDevice,
		Heatmap:         heatmap,
		ActivityRhythm:  activityRhythm,
		Filters: protocol.FilterOptions{
			Tools:   tools,
			Models:  models,
			Devices: allFilterDevices,
			Groups:  sortedKeys(groupSet),
			Tags:    sortedKeys(tagSet),
			Owners:  ownerOptions,
		},
	}
	if !isGuest {
		if err := scope.addUsageDetails(ctx, baseScope, current, prior, &response); err != nil {
			return protocol.AnalyticsResponse{}, http.StatusInternalServerError, "Failed to query usage details.", err
		}
	}
	return response, http.StatusOK, "", nil
}

type analyticsScope struct {
	app            core.App
	pricing        *pricing.Service
	where          string
	params         dbx.Params
	archived       bool
	rankings       bool
	rhythm         bool
	skipTimeseries bool
	now            time.Time
}

type periodStats struct {
	period                              protocol.AnalyticsPeriod
	kpi                                 protocol.KPISummary
	timeseries                          []protocol.TimeseriesPoint
	toolTimeseries, modelTimeseries     []protocol.DimensionSeries
	topTools, topModels                 map[string]struct{}
	hasOtherTool, hasOtherModel         bool
	byTool, byModel, byOwner, byProject []protocol.BreakdownItem
	byToolModel                         []protocol.ToolModelBreakdown
	byDevice                            map[string]deviceAggRow
	activityRhythm                      []protocol.ActivitySlot
}

func (scope analyticsScope) queryPeriod(ctx context.Context, window analyticsWindow, breakdowns bool) (periodStats, error) {
	stats := periodStats{period: window.metadata()}
	where, params := buildRangeWhere(scope.where, scope.params, window.from, window.to)
	archived, err := scope.hasArchiveIn(ctx, window)
	if err != nil {
		return stats, err
	}
	scope.archived = archived
	stats.period.Approximate = archived
	var earliest time.Time
	if window.from.IsZero() {
		earliest, err = queryEarliestRecordedAt(ctx, scope.app, scope.usageSource(window, params), where, params)
		if err != nil {
			return stats, err
		}
	}
	bucketWindow := window
	if bucketWindow.from.IsZero() {
		if earliest.IsZero() {
			bucketWindow.from = bucketWindow.to
		} else {
			bucketWindow.from = earliest.UTC().Truncate(time.Hour)
		}
	}
	bucketExpr, wholeHours := bucketWindow.bucketSQL()
	source := scope.periodSource(window, params, archived && wholeHours)
	var multi multiBreakdownResult
	if breakdowns {
		multi, err = queryMultiBreakdown(ctx, scope.app, source, where, params, scope.rhythm)
		if err != nil {
			return stats, err
		}
		stats.byModel = multi.byModel
		stats.byTool = multi.byTool
		stats.byDevice = multi.byDevice
		if scope.rhythm {
			stats.byOwner = multi.byOwner
			stats.byToolModel = multi.byToolModel
		}
		if scope.rankings {
			stats.byProject, err = queryBreakdown(ctx, scope.app, rawUsage, "project_hash", where, params)
			if err != nil {
				return stats, err
			}
		}
	} else {
		stats.byModel, err = queryBreakdown(ctx, scope.app, source, "model", where, params)
		if err != nil {
			return stats, err
		}
	}
	var rhythmExpr string
	if breakdowns && scope.rhythm {
		rhythmExpr, _ = bucketWindow.rhythmSlotSQL()
		stats.activityRhythm, err = queryActivityRhythm(ctx, scope.app, source, where, params, rhythmExpr)
		if err != nil {
			return stats, err
		}
		toolKeys := make([]string, 0, len(stats.byTool))
		for _, item := range stats.byTool {
			toolKeys = append(toolKeys, item.Key)
		}
		stats.topTools, stats.hasOtherTool = selectTopSeriesKeys(toolKeys)
		mergedModels := mergeModelBreakdown(stats.byModel)
		modelKeys := make([]string, 0, len(mergedModels))
		for _, item := range mergedModels {
			modelKeys = append(modelKeys, item.Key)
		}
		stats.topModels, stats.hasOtherModel = selectTopSeriesKeys(modelKeys)
		if !scope.skipTimeseries {
			stats.timeseries, stats.toolTimeseries, stats.modelTimeseries, err = queryCombinedTimeseries(
				ctx, scope.app, source, where, params, bucketExpr,
				toolKeys, stats.topTools, stats.hasOtherTool,
				modelKeys, stats.topModels, stats.hasOtherModel,
			)
			if err != nil {
				return stats, err
			}
		} else {
			stats.toolTimeseries, err = queryDimensionTimeseries(ctx, scope.app, source, "tool", where, params, bucketExpr, toolKeys, stats.topTools, stats.hasOtherTool, false)
			if err != nil {
				return stats, err
			}
			stats.modelTimeseries, err = queryDimensionTimeseries(ctx, scope.app, source, "model", where, params, bucketExpr, modelKeys, stats.topModels, stats.hasOtherModel, true)
			if err != nil {
				return stats, err
			}
		}
	}
	fallbackBucketExpr := bucketExpr
	if scope.skipTimeseries {
		fallbackBucketExpr = `''`
	} else if !(breakdowns && scope.rhythm) {
		stats.timeseries, err = queryTimeseries(ctx, scope.app, source, where, params, bucketExpr)
		if err != nil {
			return stats, err
		}
	}
	if err := scope.applyZeroCostFallback(ctx, window, fallbackBucketExpr, rhythmExpr, &stats); err != nil {
		return stats, err
	}
	kpi := &stats.kpi
	for index := range stats.byModel {
		model := &stats.byModel[index]
		if scope.pricing != nil && model.CacheReadTokens > 0 {
			savings := scope.pricing.CalculateCacheSavings(model.Key, model.CacheReadTokens)
			model.CacheSavingsUSD = savings
			kpi.CacheSavingsUSD += savings
		}
		kpi.InputTokens += model.InputTokens
		kpi.OutputTokens += model.OutputTokens
		kpi.CacheReadTokens += model.CacheReadTokens
		kpi.CacheWriteTokens += model.CacheWriteTokens
		kpi.TotalTokens += model.TotalTokens
		kpi.TotalCostUSD += model.CostUSD
		kpi.RecordCount += model.RecordCount
	}
	if breakdowns && scope.pricing != nil && kpi.CacheReadTokens > 0 {
		toolSavings, ownerSavings, toolModelSavings := computeCacheReadSavings(scope.pricing, multi.cacheReadRows)
		for i := range stats.byTool {
			stats.byTool[i].CacheSavingsUSD = toolSavings[stats.byTool[i].Key]
		}
		for i := range stats.byOwner {
			stats.byOwner[i].CacheSavingsUSD = ownerSavings[stats.byOwner[i].Key]
		}
		for i := range stats.byToolModel {
			key := stats.byToolModel[i].Tool + "\x00" + stats.byToolModel[i].Model
			stats.byToolModel[i].CacheSavingsUSD = toolModelSavings[key]
		}
	}
	if denom := kpi.InputTokens + kpi.CacheReadTokens + kpi.CacheWriteTokens; denom > 0 {
		kpi.CacheHitRate = float64(kpi.CacheReadTokens) / float64(denom)
	}
	windowHours := computeWindowHours(window.from, window.to, earliest, scope.now)
	kpi.BurnRateTokensPerHour = float64(kpi.TotalTokens) / windowHours
	return stats, nil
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

func matchesAnyTag(d *core.Record, tagFilters []string) bool {
	for _, t := range tagFilters {
		if matchesTag(d, t) {
			return true
		}
	}
	return false
}

func containsString(list []string, target string) bool {
	for _, item := range list {
		if item == target {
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
		DeviceID:             d.Id,
		DeviceName:           d.GetString("name"),
		OS:                   d.GetString("os"),
		Arch:                 d.GetString("arch"),
		AgentVersion:         d.GetString("agent_version"),
		LastSeenAt:           lastSeenPtr,
		Online:               isDeviceOnline(d, now),
		Disabled:             d.GetBool("disabled"),
		TotalTokens:          rangeAgg.TotalTokens,
		CostUSD:              rangeAgg.CostUSD,
		CostUnavailable:      rangeAgg.CostUnavailable,
		TodayTokens:          todayAgg.TotalTokens,
		TodayCostUSD:         todayAgg.CostUSD,
		TodayCostUnavailable: todayAgg.CostUnavailable,
		GroupName:            d.GetString("group_name"),
		Tags:                 decodeStringSlice(d.Get("tags")),
		Owner:                d.GetString("owner"),
		OwnerName:            ownerName,
		ActiveTools:          decodeStringSlice(d.Get("active_tools")),
		DeployMode:           d.GetString("deploy_mode"),
		CanSelfUpdate:        d.GetBool("can_self_update"),
		DesiredVersion:       d.GetString("desired_version"),
		UpdateStatus:         d.GetString("update_status"),
		UpdateError:          updateError,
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

func emptyAnalyticsResponse(current analyticsWindow, prior *analyticsWindow, guest bool) protocol.AnalyticsResponse {
	resp := protocol.AnalyticsResponse{
		Period:         current.metadata(),
		Timeseries:     []protocol.TimeseriesPoint{},
		ByTool:         []protocol.BreakdownItem{},
		ByModel:        []protocol.BreakdownItem{},
		ByDevice:       []protocol.DeviceSummary{},
		Heatmap:        []protocol.HeatmapDay{},
		ActivityRhythm: []protocol.ActivitySlot{},
		Filters: protocol.FilterOptions{
			Tools:   []string{},
			Models:  []string{},
			Devices: []protocol.DeviceSummary{},
			Groups:  []string{},
			Owners:  []protocol.OwnerFilterOption{},
		},
	}
	if prior != nil {
		resp.Previous = &protocol.AnalyticsPrevious{Period: prior.metadata(), Timeseries: []protocol.TimeseriesPoint{}}
	}
	if !guest {
		resp.Detail = &protocol.UsageDetail{}
		resp.PricingCoverage = &protocol.PricingCoverage{UnpricedModels: []protocol.UnpricedModel{}}
		if resp.Previous != nil {
			resp.Previous.PricingCoverage = resp.PricingCoverage
		}
	}
	return resp
}

var minAnalyticsTime = time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC)

func resolveTimeWindow(rangeParam, fromParam, toParam string, now time.Time) (time.Time, time.Time, error) {
	if fromParam != "" || toParam != "" {
		maxTo := now.UTC().Add(24 * time.Hour)
		var fromTime, toTime time.Time
		if fromParam != "" {
			t, err := parseFlexibleTime(fromParam, false)
			if err != nil {
				return time.Time{}, time.Time{}, err
			}
			if t.Before(minAnalyticsTime) {
				return time.Time{}, time.Time{}, fmt.Errorf("from must not be before 1970-01-01")
			}
			fromTime = t
		}
		if toParam != "" {
			t, err := parseFlexibleTime(toParam, true)
			if err != nil {
				return time.Time{}, time.Time{}, err
			}
			if t.Before(minAnalyticsTime) {
				return time.Time{}, time.Time{}, fmt.Errorf("to must not be before 1970-01-01")
			}
			if t.After(maxTo) {
				return time.Time{}, time.Time{}, fmt.Errorf("to must not be more than 24 hours in the future")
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

func matchesAnyGroup(device, owner *core.Record, groups []string) bool {
	for _, g := range groups {
		if matchesGroup(device, owner, g) {
			return true
		}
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
	DeviceID        string  `db:"device_id"`
	TotalTokens     int64   `db:"total_tokens"`
	CostUSD         float64 `db:"cost_usd"`
	CostUnavailable bool    `db:"-"`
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

func addStringFilterClause(clauses []string, col string, values []string, paramPrefix string, params dbx.Params) []string {
	if len(values) == 1 {
		params[paramPrefix] = values[0]
		return append(clauses, fmt.Sprintf("%s = {:%s}", col, paramPrefix))
	}
	if len(values) > 1 {
		return append(clauses, buildInClause(col, values, paramPrefix, params))
	}
	return clauses
}

func buildDimensionWhere(visWhere string, visParams dbx.Params, ownerFilters, deviceFilters, toolFilters, modelFilters, groupDeviceIDs, groupOwnerIDs, tagDeviceIDs []string) (string, dbx.Params) {
	params := cloneParams(visParams)
	clauses := []string{visWhere}
	clauses = addStringFilterClause(clauses, "owner", ownerFilters, "owner_filter", params)
	clauses = addStringFilterClause(clauses, "device", deviceFilters, "device_filter", params)
	clauses = addStringFilterClause(clauses, "tool", toolFilters, "tool_filter", params)
	clauses = addStringFilterClause(clauses, "model", modelFilters, "model_filter", params)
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
const rollupHourLayout = "2006-01-02 15:04:05Z"

func buildRangeWhere(dimWhere string, dimParams dbx.Params, fromTime, toTime time.Time) (string, dbx.Params) {
	params := cloneParams(dimParams)
	clauses := []string{dimWhere}
	if !fromTime.IsZero() {
		clauses = append(clauses, "recorded_at >= {:from_time}")
		params["from_time"] = fromTime.UTC().Format(sqliteTimeLayout)
	}
	if !toTime.IsZero() {
		clauses = append(clauses, "recorded_at < {:to_time}")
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

const historicalRollups = `(
	SELECT substr(bucket_hour, 1, 19) || '.000Z' AS recorded_at, owner, device, tool, model, input_tokens, output_tokens,
		cache_read_tokens, cache_write_tokens, cost_usd, record_count
	FROM usage_hourly_rollups WHERE bucket_hour < substr({:current_hour}, 1, 19) || 'Z'`

const currentHourUsage = `
	UNION ALL
	SELECT recorded_at, owner, device, tool, model, input_tokens, output_tokens,
		cache_read_tokens, cache_write_tokens, cost_usd, 1
	FROM usage_records WHERE recorded_at >= substr({:current_hour}, 1, 19) || '.000Z'
)`

const historicalUsage = historicalRollups + currentHourUsage
const historicalUsageSince = historicalRollups + ` AND bucket_hour >= {:first_hour}` + currentHourUsage

func (scope analyticsScope) hasArchiveIn(ctx context.Context, window analyticsWindow) (bool, error) {
	if !scope.archived || !window.from.Before(window.to) {
		return false, nil
	}
	first, end := window.enclosingHours()
	where, params := buildRangeWhere(scope.where, scope.params, first, end)
	params["first_bucket"] = first.Format(rollupHourLayout)
	params["end_bucket"] = end.Format(rollupHourLayout)
	query := `SELECT (SELECT COALESCE(SUM(record_count), 0) FROM usage_hourly_rollups WHERE ` + scope.where + `
		AND bucket_hour >= {:first_bucket} AND bucket_hour < {:end_bucket})
		> (SELECT COUNT(*) FROM usage_records WHERE ` + where + `)`
	var found bool
	err := scope.app.DB().NewQuery(query).WithContext(ctx).Bind(params).Row(&found)
	return found, err
}

func (scope analyticsScope) periodSource(window analyticsWindow, params dbx.Params, useRollups bool) string {
	endHour := window.to.UTC().Truncate(time.Hour)
	if useRollups && window.from.Equal(window.from.Truncate(time.Hour)) && (window.to.Equal(endHour) || window.to.Equal(scope.now)) {
		params["current_hour"] = endHour.Format(sqliteTimeLayout)
		if window.from.IsZero() {
			return historicalUsage
		}
		params["first_hour"] = window.from.UTC().Format(rollupHourLayout)
		return historicalUsageSince
	}
	return scope.usageSource(window, params)
}

func (scope analyticsScope) usageSource(window analyticsWindow, params dbx.Params) string {
	if !scope.archived {
		return rawUsage
	}
	if window.from.IsZero() {
		return usageWithRetainedTimes(scope.where)
	}
	first, end := window.enclosingHours()
	params["first_hour"] = first.Format(rollupHourLayout)
	params["end_hour"] = end.Format(rollupHourLayout)
	return retainedUsageSQL(scope.where,
		` AND recorded_at >= substr({:first_hour}, 1, 19) || '.000Z' AND recorded_at < substr({:end_hour}, 1, 19) || '.000Z'`,
		` AND bucket_hour >= {:first_hour} AND bucket_hour < {:end_hour}`)
}

func usageWithRetainedTimes(dimWhere string) string {
	return retainedUsageSQL(dimWhere, "", "")
}

func retainedUsageSQL(dimWhere, recordWindow, rollupWindow string) string {
	return `(
		WITH retained AS (
			SELECT substr(recorded_at, 1, 13) || ':00:00Z' AS bucket_hour, owner, device, tool, model,
				SUM(input_tokens) AS input_tokens, SUM(output_tokens) AS output_tokens,
				SUM(cache_read_tokens) AS cache_read_tokens, SUM(cache_write_tokens) AS cache_write_tokens,
				SUM(cost_usd) AS cost_usd, COUNT(*) AS record_count
			FROM usage_records WHERE (` + dimWhere + `)` + recordWindow + `
			GROUP BY bucket_hour, owner, device, tool, model
		)
		SELECT recorded_at, owner, device, tool, model, input_tokens, output_tokens,
			cache_read_tokens, cache_write_tokens, cost_usd, 1 AS record_count
		FROM usage_records WHERE (` + dimWhere + `)` + recordWindow + `
		UNION ALL
		SELECT substr(bucket_hour, 1, 19) || '.000Z', owner, device, tool, model,
			totals.input_tokens - COALESCE(retained.input_tokens, 0),
			totals.output_tokens - COALESCE(retained.output_tokens, 0),
			totals.cache_read_tokens - COALESCE(retained.cache_read_tokens, 0),
			totals.cache_write_tokens - COALESCE(retained.cache_write_tokens, 0),
			MAX(0, totals.cost_usd - COALESCE(retained.cost_usd, 0)),
			totals.record_count - COALESCE(retained.record_count, 0)
		FROM (
			SELECT bucket_hour, owner, device, tool, model, input_tokens, output_tokens,
				cache_read_tokens, cache_write_tokens, cost_usd, record_count
			FROM usage_hourly_rollups WHERE (` + dimWhere + `)` + rollupWindow + `
		) AS totals LEFT JOIN retained USING (bucket_hour, owner, device, tool, model)
		WHERE totals.record_count > COALESCE(retained.record_count, 0)
	)`
}

func rollupCoverage(ctx context.Context, app core.App) (ready, archived bool, err error) {
	var countDelta int64
	var costDelta float64
	err = app.DB().NewQuery(`SELECT rollup_count - raw_count, rollup_cost_usd - raw_cost_usd
		FROM usage_table_stats WHERE id = 1`).
		WithContext(ctx).Row(&countDelta, &costDelta)
	if errors.Is(err, sql.ErrNoRows) {
		err = app.DB().NewQuery(`SELECT rollups.total - raw.total, rollups.cost - raw.cost FROM
			(SELECT COALESCE(SUM(record_count), 0) AS total, COALESCE(SUM(cost_usd), 0) AS cost FROM usage_hourly_rollups) AS rollups,
			(SELECT COUNT(*) AS total, COALESCE(SUM(cost_usd), 0) AS cost FROM usage_records) AS raw`).
			WithContext(ctx).Row(&countDelta, &costDelta)
	}
	if err != nil {
		return false, false, err
	}
	return countDelta > 0 || (countDelta == 0 && math.Abs(costDelta) < 1e-6), countDelta > 0, nil
}

func (scope analyticsScope) queryActivity(ctx context.Context, window analyticsWindow, todayStart time.Time, rollupsReady bool) ([]protocol.HeatmapDay, map[string]deviceAggRow, error) {
	if !window.from.Before(window.to) {
		return []protocol.HeatmapDay{}, nil, nil
	}
	var todayByDev map[string]deviceAggRow
	if todayStart.Before(window.to) {
		today := window
		today.from = todayStart
		where, params := buildRangeWhere(scope.where, scope.params, today.from, today.to)
		source := rawUsage
		if today.to.Sub(today.from) > 24*time.Hour {
			source = scope.usageSource(today, params)
		}
		var err error
		todayByDev, err = queryDeviceAgg(ctx, scope.app, source, where, params)
		if err != nil {
			return nil, nil, err
		}
	}

	type row struct {
		Date        string  `db:"date"`
		TotalTokens int64   `db:"total_tokens"`
		CostUSD     float64 `db:"cost_usd"`
		RecordCount int64   `db:"record_count"`
	}
	var rows []row

	where, params := buildRangeWhere(scope.where, scope.params, window.from, window.to)
	dateExpr, wholeHours := window.bucketSQL()
	source := scope.periodSource(window, params, rollupsReady && wholeHours)
	q := fmt.Sprintf(`SELECT
		%s AS date,
		COALESCE(SUM(COALESCE(input_tokens, 0) + COALESCE(output_tokens, 0) + COALESCE(cache_read_tokens, 0) + COALESCE(cache_write_tokens, 0)), 0) AS total_tokens,
		COALESCE(SUM(cost_usd), 0) AS cost_usd,
		SUM(record_count) AS record_count
	FROM %s
	WHERE %s
	GROUP BY date
	ORDER BY date ASC`, dateExpr, source, where)
	if err := scope.app.DB().NewQuery(q).WithContext(ctx).Bind(params).All(&rows); err != nil {
		return nil, nil, err
	}
	fallback, err := scope.fallbackCosts(ctx, window, dateExpr, "", false)
	if err != nil {
		return nil, nil, err
	}
	todayKey := todayStart.In(window.location).Format(time.DateOnly)
	byDate := costAdjustments{}
	byDevice := costAdjustments{}
	for _, extra := range fallback {
		byDate.add(extra.Bucket, extra)
		if extra.Bucket == todayKey {
			byDevice.add(extra.DeviceID, extra)
		}
	}
	byDevice.applyDevices(todayByDev, scope.archived)
	out := make([]protocol.HeatmapDay, 0, len(rows))
	for _, r := range rows {
		amount, unavailable := byDate[r.Date].apply(r.CostUSD, r.TotalTokens, scope.archived)
		out = append(out, protocol.HeatmapDay{
			Date:            r.Date,
			TotalTokens:     r.TotalTokens,
			CostUSD:         amount,
			CostUnavailable: unavailable,
			RecordCount:     r.RecordCount,
		})
	}
	return out, todayByDev, nil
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
	var keyExpr string
	order := "total_tokens DESC, key ASC"
	switch field {
	case "tool", "model", "owner":
		keyExpr = fmt.Sprintf("CASE WHEN %s = '' THEN 'unknown' ELSE %s END", field, field)
	case "project_hash":
		keyExpr = projectKeySQL
		order = fmt.Sprintf("(key = 'unknown') DESC, total_tokens DESC, key ASC LIMIT %d", projectLimit+2)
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
		%s AS key,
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
	ORDER BY %s`, keyExpr, source, rangeWhere, order)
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

func queryActivityRhythm(ctx context.Context, app core.App, source, rangeWhere string, rangeParams dbx.Params, slotExpr string) ([]protocol.ActivitySlot, error) {
	type row struct {
		Slot        int     `db:"slot"`
		TotalTokens int64   `db:"total_tokens"`
		CostUSD     float64 `db:"cost_usd"`
		RecordCount int64   `db:"record_count"`
	}
	var rows []row
	q := fmt.Sprintf(`SELECT
		%s AS slot,
		COALESCE(SUM(COALESCE(input_tokens, 0) + COALESCE(output_tokens, 0) + COALESCE(cache_read_tokens, 0) + COALESCE(cache_write_tokens, 0)), 0) AS total_tokens,
		COALESCE(SUM(cost_usd), 0) AS cost_usd,
		SUM(record_count) AS record_count
	FROM %s
	WHERE %s
	GROUP BY slot
	ORDER BY slot ASC`, slotExpr, source, rangeWhere)
	if err := app.DB().NewQuery(q).WithContext(ctx).Bind(rangeParams).All(&rows); err != nil {
		return nil, err
	}
	out := make([]protocol.ActivitySlot, 0, len(rows))
	for _, r := range rows {
		if r.Slot < 0 || r.Slot >= 168 {
			continue
		}
		out = append(out, protocol.ActivitySlot{
			Weekday:     r.Slot / 24,
			Hour:        r.Slot % 24,
			TotalTokens: r.TotalTokens,
			CostUSD:     r.CostUSD,
			RecordCount: r.RecordCount,
		})
	}
	return out, nil
}

func queryTimeseries(ctx context.Context, app core.App, source, rangeWhere string, rangeParams dbx.Params, bucketExpr string) ([]protocol.TimeseriesPoint, error) {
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
		acc.CostUnavailable = acc.CostUSD == 0 && (acc.CostUnavailable || item.CostUnavailable)
		acc.CacheSavingsUSD += item.CacheSavingsUSD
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

type fallbackCost struct {
	Project          string  `db:"project_key"`
	Model            string  `db:"model"`
	Tool             string  `db:"tool"`
	Owner            string  `db:"owner"`
	DeviceID         string  `db:"device_id"`
	Bucket           string  `db:"bucket"`
	Slot             int     `db:"slot"`
	InputTokens      int64   `db:"input_tokens"`
	OutputTokens     int64   `db:"output_tokens"`
	CacheReadTokens  int64   `db:"cache_read_tokens"`
	CacheWriteTokens int64   `db:"cache_write_tokens"`
	Reported         bool    `db:"cost_reported"`
	Quoted           bool    `db:"-"`
	CostUSD          float64 `db:"-"`
}

func (scope analyticsScope) fallbackCosts(ctx context.Context, window analyticsWindow, bucketExpr, slotExpr string, groupProjects bool) ([]fallbackCost, error) {
	if scope.pricing == nil {
		return nil, nil
	}
	where, params := buildRangeWhere(scope.where, scope.params, window.from, window.to)
	projectExpr := `''`
	if groupProjects {
		projectExpr = projectKeySQL
	}
	rhythmSelect := `-1`
	if slotExpr != "" {
		rhythmSelect = slotExpr
	}
	if !scope.archived {
		where += ` AND cost_reported = 0`
	}
	query := fmt.Sprintf(`SELECT
		CASE WHEN model = '' THEN 'unknown' ELSE model END AS model,
		CASE WHEN tool = '' THEN 'unknown' ELSE tool END AS tool,
		CASE WHEN owner = '' THEN 'unknown' ELSE owner END AS owner,
		device AS device_id,
		%s AS bucket,
		%s AS project_key,
		%s AS slot,
		cost_reported,
		COALESCE(SUM(input_tokens), 0) AS input_tokens,
		COALESCE(SUM(output_tokens), 0) AS output_tokens,
		COALESCE(SUM(cache_read_tokens), 0) AS cache_read_tokens,
		COALESCE(SUM(cache_write_tokens), 0) AS cache_write_tokens
	FROM usage_records
	WHERE %s AND cost_usd <= 0
	GROUP BY model, tool, owner, device_id, bucket, project_key, slot, cost_reported`, bucketExpr, projectExpr, rhythmSelect, where)
	var rows []fallbackCost
	if err := scope.app.DB().NewQuery(query).WithContext(ctx).Bind(params).All(&rows); err != nil {
		return nil, err
	}
	for index := range rows {
		row := &rows[index]
		if row.Reported {
			continue
		}
		row.CostUSD = scope.pricing.CalculateCost(row.Model, row.InputTokens, row.OutputTokens, row.CacheReadTokens, row.CacheWriteTokens)
		if row.CostUSD == 0 {
			_, row.Quoted = scope.pricing.LookupRate(row.Model)
		}
	}
	return rows, nil
}

func (scope analyticsScope) applyZeroCostFallback(ctx context.Context, window analyticsWindow, bucketExpr, slotExpr string, stats *periodStats) error {
	rows, err := scope.fallbackCosts(ctx, window, bucketExpr, slotExpr, len(stats.byProject) > 0)
	if err != nil || (len(rows) == 0 && !scope.archived) {
		return err
	}
	models, tools, owners, projects := costAdjustments{}, costAdjustments{}, costAdjustments{}, costAdjustments{}
	devices, points, rhythmSlots := costAdjustments{}, costAdjustments{}, costAdjustments{}
	toolSeriesAdj, modelSeriesAdj, toolModelAdj := costAdjustments{}, costAdjustments{}, costAdjustments{}
	for _, row := range rows {
		models.add(row.Model, row)
		points.add(row.Bucket, row)
		if len(stats.byTool) > 0 {
			tools.add(row.Tool, row)
			devices.add(row.DeviceID, row)
		}
		if len(stats.byToolModel) > 0 {
			canon := canonicalModelName(row.Model)
			if canon == "" {
				canon = "unknown"
			}
			toolModelAdj.add(row.Tool+"\x00"+canon, row)
		}
		if len(stats.byOwner) > 0 {
			owners.add(row.Owner, row)
		}
		if row.Project != "" {
			projects.add(row.Project, row)
		}
		if slotExpr != "" && row.Slot >= 0 {
			rhythmSlots.add(strconv.Itoa(row.Slot), row)
		}
		if len(stats.toolTimeseries) > 0 {
			tKey := resolveSeriesKey(row.Tool, false, stats.topTools, stats.hasOtherTool)
			toolSeriesAdj.add(tKey+"\x00"+row.Bucket, row)
		}
		if len(stats.modelTimeseries) > 0 {
			mKey := resolveSeriesKey(row.Model, true, stats.topModels, stats.hasOtherModel)
			modelSeriesAdj.add(mKey+"\x00"+row.Bucket, row)
		}
	}
	models.applyBreakdown(stats.byModel, scope.archived)
	tools.applyBreakdown(stats.byTool, scope.archived)
	owners.applyBreakdown(stats.byOwner, scope.archived)
	projects.applyBreakdown(stats.byProject, false)
	devices.applyDevices(stats.byDevice, scope.archived)
	if len(stats.byToolModel) > 0 {
		toolModelAdj.applyToolModel(stats.byToolModel, scope.archived)
	}
	if len(stats.activityRhythm) > 0 {
		rhythmSlots.applyActivityRhythm(stats.activityRhythm, scope.archived)
	}
	if len(stats.toolTimeseries) > 0 {
		toolSeriesAdj.applyDimensionSeries(stats.toolTimeseries, scope.archived)
	}
	if len(stats.modelTimeseries) > 0 {
		modelSeriesAdj.applyDimensionSeries(stats.modelTimeseries, scope.archived)
	}
	for index := range stats.timeseries {
		point := &stats.timeseries[index]
		point.CostUSD, point.CostUnavailable = points[point.Timestamp].apply(point.CostUSD, point.TotalTokens, scope.archived)
	}
	return nil
}

const (
	maxTrendSeries = 6
	otherSeriesKey = "__other__"
)

func selectTopSeriesKeys(ranked []string) (map[string]struct{}, bool) {
	if len(ranked) <= maxTrendSeries+1 {
		top := make(map[string]struct{}, len(ranked))
		for _, k := range ranked {
			top[k] = struct{}{}
		}
		return top, false
	}
	top := make(map[string]struct{}, maxTrendSeries)
	for _, k := range ranked[:maxTrendSeries] {
		top[k] = struct{}{}
	}
	return top, true
}

func resolveSeriesKey(raw string, canonicalize bool, top map[string]struct{}, hasOther bool) string {
	key := strings.TrimSpace(raw)
	if canonicalize {
		key = canonicalModelName(key)
	}
	if key == "" {
		key = "unknown"
	}
	if _, ok := top[key]; ok {
		return key
	}
	if hasOther {
		return otherSeriesKey
	}
	return key
}

func queryDimensionTimeseries(
	ctx context.Context,
	app core.App,
	source, field, rangeWhere string,
	rangeParams dbx.Params,
	bucketExpr string,
	ranked []string,
	top map[string]struct{},
	hasOther bool,
	canonicalize bool,
) ([]protocol.DimensionSeries, error) {
	if len(ranked) == 0 {
		return nil, nil
	}
	if field != "tool" && field != "model" {
		return nil, fmt.Errorf("unsupported timeseries dimension %q", field)
	}
	type row struct {
		Timestamp   string  `db:"timestamp"`
		Key         string  `db:"key"`
		TotalTokens int64   `db:"total_tokens"`
		CostUSD     float64 `db:"cost_usd"`
	}
	var rows []row
	q := fmt.Sprintf(`SELECT
		%s AS timestamp,
		CASE WHEN %s = '' THEN 'unknown' ELSE %s END AS key,
		COALESCE(SUM(COALESCE(input_tokens, 0) + COALESCE(output_tokens, 0) + COALESCE(cache_read_tokens, 0) + COALESCE(cache_write_tokens, 0)), 0) AS total_tokens,
		COALESCE(SUM(cost_usd), 0) AS cost_usd
	FROM %s
	WHERE %s
	GROUP BY timestamp, key
	ORDER BY timestamp ASC`, bucketExpr, field, field, source, rangeWhere)
	if err := app.DB().NewQuery(q).WithContext(ctx).Bind(rangeParams).All(&rows); err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}

	byKey := make(map[string]map[string]*protocol.SeriesPoint, len(top)+1)
	for _, r := range rows {
		sKey := resolveSeriesKey(r.Key, canonicalize, top, hasOther)
		accumulateSeriesPoint(byKey, sKey, r.Timestamp, r.TotalTokens, r.CostUSD)
	}
	return buildDimensionSeriesFromMap(byKey, ranked, top, hasOther), nil
}

func accumulateSeriesPoint(byKey map[string]map[string]*protocol.SeriesPoint, sKey, ts string, totalTokens int64, costUSD float64) {
	pts := byKey[sKey]
	if pts == nil {
		pts = make(map[string]*protocol.SeriesPoint)
		byKey[sKey] = pts
	}
	pt := pts[ts]
	if pt == nil {
		pt = &protocol.SeriesPoint{Timestamp: ts}
		pts[ts] = pt
	}
	pt.TotalTokens += totalTokens
	pt.CostUSD += costUSD
}

func buildDimensionSeriesFromMap(
	byKey map[string]map[string]*protocol.SeriesPoint,
	ranked []string,
	top map[string]struct{},
	hasOther bool,
) []protocol.DimensionSeries {
	orderedKeys := make([]string, 0, len(top)+1)
	for _, k := range ranked {
		if _, ok := top[k]; ok {
			if _, present := byKey[k]; present {
				orderedKeys = append(orderedKeys, k)
			}
		}
	}
	if hasOther {
		if _, present := byKey[otherSeriesKey]; present {
			orderedKeys = append(orderedKeys, otherSeriesKey)
		}
	}

	out := make([]protocol.DimensionSeries, 0, len(orderedKeys))
	for _, k := range orderedKeys {
		ptMap := byKey[k]
		pts := make([]protocol.SeriesPoint, 0, len(ptMap))
		for _, pt := range ptMap {
			pts = append(pts, *pt)
		}
		sort.Slice(pts, func(i, j int) bool {
			return pts[i].Timestamp < pts[j].Timestamp
		})
		label := k
		if k == otherSeriesKey {
			label = ""
		}
		out = append(out, protocol.DimensionSeries{
			Key:    k,
			Label:  label,
			Points: pts,
		})
	}
	return out
}

func queryCombinedTimeseries(
	ctx context.Context,
	app core.App,
	source, rangeWhere string,
	rangeParams dbx.Params,
	bucketExpr string,
	toolRanked []string,
	topTools map[string]struct{},
	hasOtherTool bool,
	modelRanked []string,
	topModels map[string]struct{},
	hasOtherModel bool,
) ([]protocol.TimeseriesPoint, []protocol.DimensionSeries, []protocol.DimensionSeries, error) {
	type row struct {
		Timestamp        string  `db:"timestamp"`
		ToolKey          string  `db:"tool_key"`
		ModelKey         string  `db:"model_key"`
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
		CASE WHEN tool = '' THEN 'unknown' ELSE tool END AS tool_key,
		CASE WHEN model = '' THEN 'unknown' ELSE model END AS model_key,
		COALESCE(SUM(input_tokens), 0) AS input_tokens,
		COALESCE(SUM(output_tokens), 0) AS output_tokens,
		COALESCE(SUM(cache_read_tokens), 0) AS cache_read_tokens,
		COALESCE(SUM(cache_write_tokens), 0) AS cache_write_tokens,
		COALESCE(SUM(COALESCE(input_tokens, 0) + COALESCE(output_tokens, 0) + COALESCE(cache_read_tokens, 0) + COALESCE(cache_write_tokens, 0)), 0) AS total_tokens,
		COALESCE(SUM(cost_usd), 0) AS cost_usd
	FROM %s
	WHERE %s
	GROUP BY timestamp, tool_key, model_key
	ORDER BY timestamp ASC, tool_key ASC, model_key ASC`, bucketExpr, source, rangeWhere)
	if err := app.DB().NewQuery(q).WithContext(ctx).Bind(rangeParams).All(&rows); err != nil {
		return nil, nil, nil, err
	}
	if len(rows) == 0 {
		return []protocol.TimeseriesPoint{}, nil, nil, nil
	}

	tsByBucket := make(map[string]*protocol.TimeseriesPoint)
	var tsOrder []string
	var toolByKey map[string]map[string]*protocol.SeriesPoint
	if len(toolRanked) > 0 {
		toolByKey = make(map[string]map[string]*protocol.SeriesPoint, len(topTools)+1)
	}
	var modelByKey map[string]map[string]*protocol.SeriesPoint
	if len(modelRanked) > 0 {
		modelByKey = make(map[string]map[string]*protocol.SeriesPoint, len(topModels)+1)
	}

	for _, r := range rows {
		pt := tsByBucket[r.Timestamp]
		if pt == nil {
			pt = &protocol.TimeseriesPoint{Timestamp: r.Timestamp}
			tsByBucket[r.Timestamp] = pt
			tsOrder = append(tsOrder, r.Timestamp)
		}
		pt.InputTokens += r.InputTokens
		pt.OutputTokens += r.OutputTokens
		pt.CacheReadTokens += r.CacheReadTokens
		pt.CacheWriteTokens += r.CacheWriteTokens
		pt.TotalTokens += r.TotalTokens
		pt.CostUSD += r.CostUSD

		if toolByKey != nil {
			tKey := resolveSeriesKey(r.ToolKey, false, topTools, hasOtherTool)
			accumulateSeriesPoint(toolByKey, tKey, r.Timestamp, r.TotalTokens, r.CostUSD)
		}
		if modelByKey != nil {
			mKey := resolveSeriesKey(r.ModelKey, true, topModels, hasOtherModel)
			accumulateSeriesPoint(modelByKey, mKey, r.Timestamp, r.TotalTokens, r.CostUSD)
		}
	}

	sort.Strings(tsOrder)
	timeseries := make([]protocol.TimeseriesPoint, 0, len(tsOrder))
	for _, ts := range tsOrder {
		timeseries = append(timeseries, *tsByBucket[ts])
	}

	var toolSeries []protocol.DimensionSeries
	if toolByKey != nil {
		toolSeries = buildDimensionSeriesFromMap(toolByKey, toolRanked, topTools, hasOtherTool)
	}
	var modelSeries []protocol.DimensionSeries
	if modelByKey != nil {
		modelSeries = buildDimensionSeriesFromMap(modelByKey, modelRanked, topModels, hasOtherModel)
	}
	return timeseries, toolSeries, modelSeries, nil
}

type cacheReadAggKey struct {
	tool  string
	owner string
	model string
}

type cacheReadAggRow struct {
	tool            string
	owner           string
	model           string
	cacheReadTokens int64
}

type multiBreakdownResult struct {
	byModel       []protocol.BreakdownItem
	byTool        []protocol.BreakdownItem
	byToolModel   []protocol.ToolModelBreakdown
	byOwner       []protocol.BreakdownItem
	byDevice      map[string]deviceAggRow
	cacheReadRows []cacheReadAggRow
}

func addBreakdownRow(dst map[string]protocol.BreakdownItem, key string, in, out, cr, cw, total int64, cost float64, count int64) {
	acc, ok := dst[key]
	if !ok {
		acc = protocol.BreakdownItem{Key: key, Label: key}
	}
	acc.InputTokens += in
	acc.OutputTokens += out
	acc.CacheReadTokens += cr
	acc.CacheWriteTokens += cw
	acc.TotalTokens += total
	acc.CostUSD += cost
	acc.RecordCount += count
	dst[key] = acc
}

func breakdownMapToSortedSlice(m map[string]protocol.BreakdownItem) []protocol.BreakdownItem {
	out := make([]protocol.BreakdownItem, 0, len(m))
	for _, item := range m {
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

func queryMultiBreakdown(
	ctx context.Context,
	app core.App,
	source, rangeWhere string,
	rangeParams dbx.Params,
	includeOwner bool,
) (multiBreakdownResult, error) {
	type row struct {
		OwnerKey         string  `db:"owner_key"`
		DeviceID         string  `db:"device_id"`
		ToolKey          string  `db:"tool_key"`
		ModelKey         string  `db:"model_key"`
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
		CASE WHEN owner = '' THEN 'unknown' ELSE owner END AS owner_key,
		device AS device_id,
		CASE WHEN tool = '' THEN 'unknown' ELSE tool END AS tool_key,
		CASE WHEN model = '' THEN 'unknown' ELSE model END AS model_key,
		COALESCE(SUM(input_tokens), 0) AS input_tokens,
		COALESCE(SUM(output_tokens), 0) AS output_tokens,
		COALESCE(SUM(cache_read_tokens), 0) AS cache_read_tokens,
		COALESCE(SUM(cache_write_tokens), 0) AS cache_write_tokens,
		COALESCE(SUM(COALESCE(input_tokens, 0) + COALESCE(output_tokens, 0) + COALESCE(cache_read_tokens, 0) + COALESCE(cache_write_tokens, 0)), 0) AS total_tokens,
		COALESCE(SUM(cost_usd), 0) AS cost_usd,
		SUM(record_count) AS record_count
	FROM %s
	WHERE %s
	GROUP BY owner_key, device_id, tool_key, model_key
	ORDER BY owner_key ASC, device_id ASC, tool_key ASC, model_key ASC`, source, rangeWhere)
	if err := app.DB().NewQuery(q).WithContext(ctx).Bind(rangeParams).All(&rows); err != nil {
		return multiBreakdownResult{}, err
	}

	modelMap := make(map[string]protocol.BreakdownItem)
	toolMap := make(map[string]protocol.BreakdownItem)
	var ownerMap map[string]protocol.BreakdownItem
	var toolModelMap map[string]protocol.ToolModelBreakdown
	if includeOwner {
		ownerMap = make(map[string]protocol.BreakdownItem)
		toolModelMap = make(map[string]protocol.ToolModelBreakdown)
	}
	deviceMap := make(map[string]deviceAggRow)
	cacheReadMap := make(map[cacheReadAggKey]int64)

	for _, r := range rows {
		addBreakdownRow(modelMap, r.ModelKey, r.InputTokens, r.OutputTokens, r.CacheReadTokens, r.CacheWriteTokens, r.TotalTokens, r.CostUSD, r.RecordCount)
		addBreakdownRow(toolMap, r.ToolKey, r.InputTokens, r.OutputTokens, r.CacheReadTokens, r.CacheWriteTokens, r.TotalTokens, r.CostUSD, r.RecordCount)
		if ownerMap != nil {
			addBreakdownRow(ownerMap, r.OwnerKey, r.InputTokens, r.OutputTokens, r.CacheReadTokens, r.CacheWriteTokens, r.TotalTokens, r.CostUSD, r.RecordCount)
		}
		if toolModelMap != nil {
			canon := canonicalModelName(r.ModelKey)
			if canon == "" {
				canon = "unknown"
			}
			tmKey := r.ToolKey + "\x00" + canon
			acc, ok := toolModelMap[tmKey]
			if !ok {
				acc = protocol.ToolModelBreakdown{Tool: r.ToolKey, Model: canon}
			}
			acc.InputTokens += r.InputTokens
			acc.OutputTokens += r.OutputTokens
			acc.CacheReadTokens += r.CacheReadTokens
			acc.CacheWriteTokens += r.CacheWriteTokens
			acc.TotalTokens += r.TotalTokens
			acc.CostUSD += r.CostUSD
			acc.RecordCount += r.RecordCount
			toolModelMap[tmKey] = acc
		}
		dev := deviceMap[r.DeviceID]
		dev.DeviceID = r.DeviceID
		dev.TotalTokens += r.TotalTokens
		dev.CostUSD += r.CostUSD
		deviceMap[r.DeviceID] = dev

		if r.CacheReadTokens > 0 {
			ck := cacheReadAggKey{tool: r.ToolKey, owner: r.OwnerKey, model: r.ModelKey}
			cacheReadMap[ck] += r.CacheReadTokens
		}
	}

	cacheReadRows := make([]cacheReadAggRow, 0, len(cacheReadMap))
	for ck, tokens := range cacheReadMap {
		cacheReadRows = append(cacheReadRows, cacheReadAggRow{
			tool:            ck.tool,
			owner:           ck.owner,
			model:           ck.model,
			cacheReadTokens: tokens,
		})
	}
	sort.Slice(cacheReadRows, func(i, j int) bool {
		if cacheReadRows[i].owner != cacheReadRows[j].owner {
			return cacheReadRows[i].owner < cacheReadRows[j].owner
		}
		if cacheReadRows[i].tool != cacheReadRows[j].tool {
			return cacheReadRows[i].tool < cacheReadRows[j].tool
		}
		return cacheReadRows[i].model < cacheReadRows[j].model
	})

	res := multiBreakdownResult{
		byModel:       breakdownMapToSortedSlice(modelMap),
		byTool:        breakdownMapToSortedSlice(toolMap),
		byDevice:      deviceMap,
		cacheReadRows: cacheReadRows,
	}
	if ownerMap != nil {
		res.byOwner = breakdownMapToSortedSlice(ownerMap)
	}
	if toolModelMap != nil {
		tmList := make([]protocol.ToolModelBreakdown, 0, len(toolModelMap))
		for _, item := range toolModelMap {
			tmList = append(tmList, item)
		}
		sort.Slice(tmList, func(i, j int) bool {
			if tmList[i].TotalTokens != tmList[j].TotalTokens {
				return tmList[i].TotalTokens > tmList[j].TotalTokens
			}
			if tmList[i].Tool != tmList[j].Tool {
				return tmList[i].Tool < tmList[j].Tool
			}
			return tmList[i].Model < tmList[j].Model
		})
		res.byToolModel = tmList
	}
	return res, nil
}

func computeCacheReadSavings(pricingSvc *pricing.Service, rows []cacheReadAggRow) (map[string]float64, map[string]float64, map[string]float64) {
	toolSavings := make(map[string]float64)
	ownerSavings := make(map[string]float64)
	toolModelSavings := make(map[string]float64)
	if pricingSvc == nil {
		return toolSavings, ownerSavings, toolModelSavings
	}
	for _, r := range rows {
		if r.cacheReadTokens <= 0 {
			continue
		}
		s := pricingSvc.CalculateCacheSavings(r.model, r.cacheReadTokens)
		if s > 0 {
			toolSavings[r.tool] += s
			ownerSavings[r.owner] += s
			canon := canonicalModelName(r.model)
			if canon == "" {
				canon = "unknown"
			}
			toolModelSavings[r.tool+"\x00"+canon] += s
		}
	}
	return toolSavings, ownerSavings, toolModelSavings
}

type ownerDeviceCounts struct {
	total  int
	online int
}

func buildOwnerSummaries(
	users []*core.Record,
	devsByOwner map[string]ownerDeviceCounts,
	ownerBreakdowns []protocol.BreakdownItem,
	ownerFilters, groupFilters, tagFilters, deviceFilters []string,
	isGuest bool,
) []protocol.OwnerSummary {
	usageByOwner := make(map[string]protocol.BreakdownItem, len(ownerBreakdowns))
	for _, item := range ownerBreakdowns {
		usageByOwner[item.Key] = item
	}

	out := make([]protocol.OwnerSummary, 0, len(users))
	seen := make(map[string]struct{}, len(users))
	hasDeviceScopedFilter := len(tagFilters) > 0 || len(deviceFilters) > 0

	for _, u := range users {
		if len(ownerFilters) > 0 && !containsString(ownerFilters, u.Id) {
			continue
		}
		usage, hasUsage := usageByOwner[u.Id]
		dc := devsByOwner[u.Id]
		if len(groupFilters) > 0 && !matchesAnyGroup(nil, u, groupFilters) && !hasUsage && dc.total == 0 {
			continue
		}
		if hasDeviceScopedFilter && !hasUsage && dc.total == 0 {
			continue
		}
		if !hasUsage && dc.total == 0 && len(users) > 1 && len(ownerFilters) == 0 {
			// Skip completely empty accounts with neither usage nor devices.
			continue
		}
		seen[u.Id] = struct{}{}

		email := u.GetString("email")
		name := strings.TrimSpace(u.GetString("name"))
		if isGuest {
			email = ""
			if name == "" {
				if uname := strings.TrimSpace(u.GetString("username")); uname != "" && !strings.Contains(uname, "@") {
					name = uname
				}
			}
			if name == "" {
				name = "Member"
			}
		} else if name == "" {
			name = email
			if name == "" {
				name = u.Id
			}
		}

		out = append(out, protocol.OwnerSummary{
			OwnerID:          u.Id,
			OwnerName:        name,
			Email:            email,
			TeamGroup:        u.GetString("team_group"),
			DeviceCount:      dc.total,
			OnlineDevices:    dc.online,
			InputTokens:      usage.InputTokens,
			OutputTokens:     usage.OutputTokens,
			CacheReadTokens:  usage.CacheReadTokens,
			CacheWriteTokens: usage.CacheWriteTokens,
			TotalTokens:      usage.TotalTokens,
			CostUSD:          usage.CostUSD,
			CostUnavailable:  usage.CostUnavailable,
			CacheSavingsUSD:  usage.CacheSavingsUSD,
			RecordCount:      usage.RecordCount,
		})
	}

	// Preserve any historical usage rows whose user record was removed.
	for ownerID, usage := range usageByOwner {
		if _, ok := seen[ownerID]; ok || usage.TotalTokens == 0 {
			continue
		}
		if len(ownerFilters) > 0 && !containsString(ownerFilters, ownerID) {
			continue
		}
		name := ownerID
		if isGuest {
			name = "Member"
		}
		out = append(out, protocol.OwnerSummary{
			OwnerID:          ownerID,
			OwnerName:        name,
			InputTokens:      usage.InputTokens,
			OutputTokens:     usage.OutputTokens,
			CacheReadTokens:  usage.CacheReadTokens,
			CacheWriteTokens: usage.CacheWriteTokens,
			TotalTokens:      usage.TotalTokens,
			CostUSD:          usage.CostUSD,
			CostUnavailable:  usage.CostUnavailable,
			CacheSavingsUSD:  usage.CacheSavingsUSD,
			RecordCount:      usage.RecordCount,
		})
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].TotalTokens != out[j].TotalTokens {
			return out[i].TotalTokens > out[j].TotalTokens
		}
		if out[i].OwnerName != out[j].OwnerName {
			return out[i].OwnerName < out[j].OwnerName
		}
		return out[i].OwnerID < out[j].OwnerID
	})
	return out
}
