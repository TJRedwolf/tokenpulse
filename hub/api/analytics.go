package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/TJRedwolf/tokenpulse/hub/auth"
	"github.com/TJRedwolf/tokenpulse/hub/pricing"
	"github.com/TJRedwolf/tokenpulse/hub/updates"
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

func handleAnalytics(pricingSvc *pricing.Service, updatesSvc *updates.Service) func(*core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		resp, statusCode, errMsg, err := computeAnalytics(e, pricingSvc, updatesSvc, false)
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

const (
	maxDimensionFilterItems   = 16
	maxDimensionFilterItemLen = 128
)

func parseMultiDimensionFilter(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	return validateDimensionValues(strings.SplitN(raw, ",", maxDimensionFilterItems*2+1))
}

func validateDimensionValues(parts []string) ([]string, error) {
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
		// Old links encode both CSV separators and literal commas as %2C.
		// An empty first group opts into one whole name per subsequent value.
		if key == "group" && q[key][0] == "" {
			return validateDimensionValues(q[key][1:])
		}
		return nil, fmt.Errorf("duplicate %s filter parameter", key)
	}
	if !q.Has(key) {
		return nil, nil
	}
	return parseMultiDimensionFilter(q.Get(key))
}

func computeAnalytics(e *core.RequestEvent, pricingSvc *pricing.Service, updatesSvc *updates.Service, export bool) (protocol.AnalyticsResponse, int, string, error) {
	e.Response.Header().Set("Cache-Control", "no-store")
	latestVer := latestReleaseVersion(updatesSvc)
	q := e.Request.URL.Query()
	isGuest := auth.IsGuest(e)
	if isGuest && (calendarRange(strings.TrimSpace(q.Get("range"))) || q.Get("compare") != "" || q.Has("project") || q.Has("session") || q.Has("owner")) {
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
	toolSelections, err := parseDimensionQueryParam(q, "tool")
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
	if export && e.Auth != nil {
		if u, ok := userByID[e.Auth.Id]; ok {
			e.Set("tp_export_user", u)
		}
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
	includeExportJSON := !export || strings.EqualFold(strings.TrimSpace(q.Get("format")), "json")

	// Load FilterOptions across all visible data (cached with 60s TTL & write invalidation).
	// CSV exports only need distinct values to expand tool or model selections.
	toolFilters := toolSelections
	var (
		tools          = []string{}
		rawModels      []string
		models         []string
		canonicalToRaw map[string][]string
	)
	if includeExportJSON || len(toolSelections) > 0 || len(modelSelections) > 0 {
		var rawTools []string
		rawTools, rawModels, err = loadAnalyticsFilterOptionsCached(ctx, e.App, isAll, visibleOwners, visWhere, visParams, hasArchive)
		if err != nil {
			return protocol.AnalyticsResponse{}, http.StatusInternalServerError, "Failed to query filter options.", err
		}
		toolSet := make(map[string]struct{}, len(rawTools))
		for _, raw := range rawTools {
			name := canonicalToolName(raw)
			toolSet[name] = struct{}{}
			// Selections are already trimmed and unique. Only add distinct raw aliases.
			if raw != name && slices.Contains(toolSelections, name) {
				toolFilters = append(toolFilters, raw)
			}
		}
		tools = sortedKeys(toolSet)
	}
	if includeExportJSON || len(modelSelections) > 0 {
		canonicalToRaw = make(map[string][]string, len(rawModels))
		models = make([]string, 0, len(rawModels))
		for _, raw := range rawModels {
			canon := canonicalModelName(raw)
			if _, exists := canonicalToRaw[canon]; !exists {
				models = append(models, canon)
			}
			canonicalToRaw[canon] = append(canonicalToRaw[canon], raw)
		}
		sort.Strings(models)
	} else {
		models = []string{}
	}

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

	// Pre-decode device tags once to avoid repeated JSON decoding across filter loops.
	deviceTags := make(map[string][]string, len(devices))
	deviceOwnerSet := make(map[string]struct{}, len(devices))
	groupSet := make(map[string]struct{})
	tagSet := make(map[string]struct{})
	for _, d := range devices {
		if oid := d.GetString("owner"); oid != "" {
			deviceOwnerSet[oid] = struct{}{}
		}
		if g := strings.TrimSpace(d.GetString("group_name")); g != "" {
			groupSet[g] = struct{}{}
		}
		tags := decodeStringSlice(d.Get("tags"))
		deviceTags[d.Id] = tags
		for _, tag := range tags {
			if t := strings.TrimSpace(tag); t != "" {
				tagSet[t] = struct{}{}
			}
		}
	}
	// Guests must never learn account-level team_group values: the group filter options
	// and ?group= matching are restricted to device group_name for them.
	if !isGuest {
		for _, u := range users {
			if g := strings.TrimSpace(u.GetString("team_group")); g != "" {
				groupSet[g] = struct{}{}
			}
		}
	}
	// groupOwner returns the owner record used for group matching; nil for guests so that
	// ?group= cannot isolate a single member via their team_group.
	groupOwner := func(u *core.Record) *core.Record {
		if isGuest {
			return nil
		}
		return u
	}

	emptyWithFilters := func() protocol.AnalyticsResponse {
		allFilterDevices := make([]protocol.DeviceSummary, 0, len(devices))
		for _, d := range devices {
			allFilterDevices = append(allFilterDevices, buildDeviceSummary(d, userByID[d.GetString("owner")], now, isGuest, latestVer, deviceAggRow{}, deviceAggRow{}))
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
			Owners:  buildOwnerFilterOptions(users, isGuest, deviceOwnerSet),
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
		if !isGuest {
			for _, u := range users {
				if matchesAnyGroup(nil, u, groupFilters) {
					groupOwnerIDs = append(groupOwnerIDs, u.Id)
				}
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
			if matchesAnyTagSlice(deviceTags[d.Id], tagFilters) {
				tagDeviceIDs = append(tagDeviceIDs, d.Id)
			}
		}
		if len(tagDeviceIDs) == 0 {
			return emptyWithFilters(), http.StatusOK, "", nil
		}
	}

	// Build dimension WHERE clause (visibility + owner/device/tool/model/group/tag filters).
	dimWhere, dimParams := buildDimensionWhere(visWhere, visParams, ownerFilters, deviceFilters, toolFilters, modelFilters, groupDeviceIDs, groupOwnerIDs, tagDeviceIDs)

	baseScope := analyticsScope{app: e.App, pricing: pricingSvc, where: dimWhere, params: dimParams, archived: hasArchive, rollupsReady: rollupsReady, now: now}
	scope := baseScope
	scope.rankings = !isGuest
	scope.rhythm = includeExportJSON
	if drilldown.active() {
		scope = drilldown.retainedScope(scope)
		scope.rollupsReady = false
	}
	// Explicit date-range queries from guests are restricted to retained raw records across
	// every response section (KPI, period, heatmap); normal rolling presets still use hourly
	// rollups so public stats stay complete with retention enabled.
	guestRetainedOnly := isGuest && (strings.TrimSpace(q.Get("from")) != "" || strings.TrimSpace(q.Get("to")) != "")
	today := calendarDay(now.In(current.location))
	todayStart := localTimeOn(today, today, current.location)
	heatStart := today.AddDate(0, 0, -364)
	heatWindow := analyticsWindow{location: current.location, from: localTimeOn(heatStart, heatStart, current.location), to: now}
	if export {
		if guestRetainedOnly {
			scope.archived = false
			scope.rollupsReady = false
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
	periodScope := scope
	if guestRetainedOnly {
		periodScope.archived = false
		periodScope.rollupsReady = false
	}

	// Execute independent read-only analytics sections concurrently on WAL ConcurrentDB.
	qCtx, cancelQueries := context.WithCancel(ctx)
	defer cancelQueries()
	var (
		qWG              sync.WaitGroup
		qErrMu           sync.Mutex
		qErr             error
		qErrMsg          string
		heatmap          []protocol.HeatmapDay
		todayByDev       map[string]deviceAggRow
		selected         periodStats
		previous         *protocol.AnalyticsPrevious
		deviceSparklines map[string][]int64
	)
	setQueryErr := func(msg string, e error) {
		if e == nil {
			return
		}
		qErrMu.Lock()
		if qErr == nil {
			qErr = e
			qErrMsg = msg
			cancelQueries()
		}
		qErrMu.Unlock()
	}

	if includeExportJSON {
		qWG.Add(1)
		go func(s analyticsScope) {
			defer qWG.Done()
			hm, tbd, e := s.queryActivity(qCtx, heatWindow, todayStart)
			if e != nil {
				setQueryErr("Failed to query activity.", e)
				return
			}
			heatmap = hm
			todayByDev = tbd
		}(periodScope)
	} else {
		heatmap = []protocol.HeatmapDay{}
	}

	qWG.Add(1)
	go func(s analyticsScope) {
		defer qWG.Done()
		res, e := s.queryPeriod(qCtx, current, true)
		if e != nil {
			setQueryErr("Failed to query usage period.", e)
			return
		}
		selected = res
	}(periodScope)

	if prior != nil {
		qWG.Add(1)
		go func(s analyticsScope, pWin analyticsWindow) {
			defer qWG.Done()
			baseline, e := s.queryPeriod(qCtx, pWin, false)
			if e != nil {
				setQueryErr("Failed to query previous period.", e)
				return
			}
			previous = &protocol.AnalyticsPrevious{Period: baseline.period, KPI: baseline.kpi, Timeseries: baseline.timeseries, Available: baseline.kpi.RecordCount > 0}
		}(periodScope, *prior)
	}

	if !export {
		qWG.Add(1)
		go func(s analyticsScope) {
			defer qWG.Done()
			sp, e := s.queryDeviceSparkline24h(qCtx, now)
			if e != nil {
				setQueryErr("Failed to query device activity.", e)
				return
			}
			deviceSparklines = sp
		}(periodScope)
	}

	qWG.Wait()
	if qErr != nil {
		return protocol.AnalyticsResponse{}, http.StatusInternalServerError, qErrMsg, qErr
	}
	scope = periodScope

	callerIsAdmin := !isGuest && auth.IsAdmin(e)
	callerID := ""
	if !isGuest && e.Auth != nil {
		callerID = e.Auth.Id
	}

	// Build device summaries (both filtered ByDevice and FilterOptions.Devices).
	byDevice := make([]protocol.DeviceSummary, 0, len(devices))
	allFilterDevices := make([]protocol.DeviceSummary, 0, len(devices))
	devsByOwner := make(map[string]ownerDeviceCounts, len(users))
	for _, d := range devices {
		ownerID := d.GetString("owner")
		ownerRec := userByID[ownerID]
		summary := buildDeviceSummary(d, ownerRec, now, isGuest, latestVer, selected.byDevice[d.Id], todayByDev[d.Id])
		allFilterDevices = append(allFilterDevices, summary)

		if len(ownerFilters) > 0 && !containsString(ownerFilters, ownerID) {
			continue
		}
		if len(deviceFilters) > 0 && !containsString(deviceFilters, d.Id) {
			continue
		}
		if len(groupFilters) > 0 && !matchesAnyGroup(d, groupOwner(ownerRec), groupFilters) {
			continue
		}
		if len(tagFilters) > 0 && !matchesAnyTagSlice(deviceTags[d.Id], tagFilters) {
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
		if !export {
			if spark, ok := deviceSparklines[d.Id]; ok {
				summary.Sparkline24h = spark
			}
			if !isGuest && (callerIsAdmin || (callerID != "" && callerID == ownerID)) {
				summary.HealthSummary = summarizeDeviceHealth(d, now)
			}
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

	activeOwnerSet := make(map[string]struct{}, len(deviceOwnerSet)+len(selected.byOwner))
	for oid := range deviceOwnerSet {
		activeOwnerSet[oid] = struct{}{}
	}
	for _, item := range selected.byOwner {
		if item.TotalTokens > 0 || item.RecordCount > 0 {
			activeOwnerSet[item.Key] = struct{}{}
		}
	}
	ownerOptions := buildOwnerFilterOptions(users, isGuest, activeOwnerSet)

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
		ByModel:         aggregateModelBreakdown(selected.byModel, export),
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
	if !export {
		// Both rankings are sorted by descending total tokens. Trim only the dashboard view.
		toolCount := sort.Search(len(response.ByTool), func(i int) bool {
			return response.ByTool[i].TotalTokens <= 0
		})
		pairCount := sort.Search(len(response.ByToolModel), func(i int) bool {
			return response.ByToolModel[i].TotalTokens <= 0
		})
		response.ByTool = response.ByTool[:toolCount:toolCount]
		response.ByToolModel = response.ByToolModel[:pairCount:pairCount]
	}
	return response, http.StatusOK, "", nil
}

func matchesAnyTagSlice(tags []string, filters []string) bool {
	if len(tags) == 0 || len(filters) == 0 {
		return false
	}
	for _, t := range tags {
		trimmed := strings.TrimSpace(t)
		if trimmed == "" {
			continue
		}
		for _, f := range filters {
			if strings.EqualFold(trimmed, f) {
				return true
			}
		}
	}
	return false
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

func buildDeviceSummary(d, ownerRec *core.Record, now time.Time, isGuest bool, latestVersion string, rangeAgg, todayAgg deviceAggRow) protocol.DeviceSummary {
	ownerName := ""
	if ownerRec != nil {
		ownerName = ownerRec.GetString("name")
		if isGuest {
			if strings.Contains(ownerName, "@") {
				ownerName = ""
			}
		} else if ownerName == "" {
			ownerName = ownerRec.GetString("email")
		}
	}
	lastSeen := d.GetDateTime("last_seen").Time().UTC()
	var lastSeenPtr *time.Time
	if !lastSeen.IsZero() {
		lastSeenPtr = &lastSeen
	}
	agentVer := d.GetString("agent_version")
	updateError := d.GetString("update_error")
	summary := protocol.DeviceSummary{
		DeviceID:             d.Id,
		DeviceName:           d.GetString("name"),
		OS:                   d.GetString("os"),
		OSDistro:             d.GetString("os_distro"),
		Arch:                 d.GetString("arch"),
		AgentVersion:         agentVer,
		LastSeenAt:           lastSeenPtr,
		Online:               isDeviceOnline(d, now),
		Disabled:             d.GetBool("disabled"),
		TotalTokens:          rangeAgg.TotalTokens,
		CostUSD:              rangeAgg.CostUSD,
		CostUnavailable:      rangeAgg.CostUnavailable,
		PartialCost:          rangeAgg.PartialCost,
		TodayTokens:          todayAgg.TotalTokens,
		TodayCostUSD:         todayAgg.CostUSD,
		TodayCostUnavailable: todayAgg.CostUnavailable,
		TodayPartialCost:     todayAgg.PartialCost,
		GroupName:            d.GetString("group_name"),
		Tags:                 decodeStringSlice(d.Get("tags")),
		Owner:                d.GetString("owner"),
		OwnerName:            ownerName,
		ActiveTools:          decodeStringSlice(d.Get("active_tools")),
		DeployMode:           d.GetString("deploy_mode"),
		CanSelfUpdate:        d.GetBool("can_self_update"),
		DesiredVersion:       d.GetString("desired_version"),
		UpdateStatus:         effectiveDeviceUpdateStatus(d.GetString("update_status"), agentVer, latestVersion),
		UpdateError:          updateError,
	}
	if isGuest {
		summary.OS = ""
		summary.OSDistro = ""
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

func buildOwnerFilterOptions(users []*core.Record, isGuest bool, activeOwnerIDs map[string]struct{}) []protocol.OwnerFilterOption {
	ownerOptions := make([]protocol.OwnerFilterOption, 0, len(users))
	for _, u := range users {
		if isGuest {
			if _, ok := activeOwnerIDs[u.Id]; !ok {
				continue
			}
		}
		email := u.GetString("email")
		name := u.GetString("name")
		teamGroup := u.GetString("team_group")
		if isGuest {
			email = ""
			teamGroup = ""
			if strings.Contains(name, "@") {
				name = ""
			}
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
			TeamGroup: teamGroup,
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

func sortedKeys(m map[string]struct{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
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
		groupOwner := u
		if isGuest {
			groupOwner = nil
		}
		if len(groupFilters) > 0 && !matchesAnyGroup(nil, groupOwner, groupFilters) && !hasUsage && dc.total == 0 {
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
		teamGroup := u.GetString("team_group")
		if isGuest {
			email = ""
			teamGroup = ""
			if strings.Contains(name, "@") {
				name = ""
			}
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
			TeamGroup:        teamGroup,
			DeviceCount:      dc.total,
			OnlineDevices:    dc.online,
			InputTokens:      usage.InputTokens,
			OutputTokens:     usage.OutputTokens,
			CacheReadTokens:  usage.CacheReadTokens,
			CacheWriteTokens: usage.CacheWriteTokens,
			TotalTokens:      usage.TotalTokens,
			CostUSD:          usage.CostUSD,
			CostUnavailable:  usage.CostUnavailable,
			PartialCost:      usage.PartialCost,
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
			PartialCost:      usage.PartialCost,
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
