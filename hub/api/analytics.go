package api

import (
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/TJRedwolf/tokenpulse/hub/auth"
	"github.com/TJRedwolf/tokenpulse/hub/pricing"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

func handleAnalytics(pricingSvc *pricing.Service) func(*core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		q := e.Request.URL.Query()
		rangeParam := strings.TrimSpace(q.Get("range"))
		fromParam := strings.TrimSpace(q.Get("from"))
		toParam := strings.TrimSpace(q.Get("to"))
		groupFilter := strings.TrimSpace(q.Get("group"))
		ownerFilter := strings.TrimSpace(q.Get("owner"))
		deviceFilter := strings.TrimSpace(q.Get("device"))
		toolFilter := strings.TrimSpace(q.Get("tool"))
		modelFilter := strings.TrimSpace(q.Get("model"))

		now := time.Now().UTC()
		fromTime, toTime, err := resolveTimeWindow(rangeParam, fromParam, toParam, now)
		if err != nil {
			return e.BadRequestError("Invalid time range parameters.", err)
		}

		visibleOwners, isAll, err := auth.VisibleOwnerIDs(e.App, e)
		if err != nil {
			return e.UnauthorizedError("Authentication required.", err)
		}

		// Load visible users for owner metadata & group matching.
		var users []*core.Record
		if isAll {
			users, err = e.App.FindAllRecords("users")
		} else if len(visibleOwners) > 0 {
			users, err = e.App.FindAllRecords("users", dbx.In("id", toAnySlice(visibleOwners)...))
		}
		if err != nil {
			return e.InternalServerError("Failed to load users.", err)
		}
		userByID := make(map[string]*core.Record, len(users))
		for _, u := range users {
			userByID[u.Id] = u
		}

		// Load visible devices.
		devices, err := findVisibleDevices(e)
		if err != nil {
			return e.InternalServerError("Failed to load devices.", err)
		}
		deviceByID := make(map[string]*core.Record, len(devices))
		for _, d := range devices {
			deviceByID[d.Id] = d
		}

		// Load usage records within visibility scope and widest needed window
		// (at least 365 days for heatmap, or fromTime if earlier / "all").
		heatmapStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, -364)
		queryStart := heatmapStart
		if fromTime.IsZero() {
			queryStart = time.Time{} // "all" range
		} else if fromTime.Before(queryStart) {
			queryStart = fromTime
		}

		var exprs []dbx.Expression
		if !isAll {
			if len(visibleOwners) == 0 {
				return e.JSON(http.StatusOK, emptyAnalyticsResponse())
			}
			exprs = append(exprs, dbx.In("owner", toAnySlice(visibleOwners)...))
		}
		if !queryStart.IsZero() {
			exprs = append(exprs, dbx.NewExp("recorded_at >= {:start}", dbx.Params{"start": queryStart.Format("2006-01-02 15:04:05")}))
		}

		records, err := e.App.FindAllRecords("usage_records", exprs...)
		if err != nil {
			return e.InternalServerError("Failed to query usage records.", err)
		}

		useHourly := !fromTime.IsZero() && toTime.Sub(fromTime) <= 48*time.Hour
		todayDate := now.Format("2006-01-02")

		// Precompute FilterOptions across all visible data.
		toolSet := make(map[string]struct{})
		modelSet := make(map[string]struct{})
		groupSet := make(map[string]struct{})

		for _, d := range devices {
			if g := strings.TrimSpace(d.GetString("group_name")); g != "" {
				groupSet[g] = struct{}{}
			}
		}
		for _, u := range users {
			if g := strings.TrimSpace(u.GetString("team_group")); g != "" {
				groupSet[g] = struct{}{}
			}
		}

		// Aggregation accumulators.
		var kpi protocol.KPISummary
		tsMap := make(map[string]*protocol.TimeseriesPoint)
		toolMap := make(map[string]*protocol.BreakdownItem)
		modelMap := make(map[string]*protocol.BreakdownItem)
		heatmapMap := make(map[string]*protocol.HeatmapDay)

		type devAgg struct {
			totalTokens int64
			costUSD     float64
			todayTokens int64
			todayCost   float64
		}
		devAggMap := make(map[string]*devAgg, len(devices))
		for _, d := range devices {
			devAggMap[d.Id] = &devAgg{}
		}

		var earliestInRange time.Time

		for _, rec := range records {
			recTool := rec.GetString("tool")
			recModel := rec.GetString("model")
			recDeviceID := rec.GetString("device")
			recOwnerID := rec.GetString("owner")
			if recTool != "" {
				toolSet[recTool] = struct{}{}
			}
			if recModel != "" {
				modelSet[recModel] = struct{}{}
			}

			// Dimension filters (apply to both range analytics and heatmap).
			if ownerFilter != "" && recOwnerID != ownerFilter {
				continue
			}
			if deviceFilter != "" && recDeviceID != deviceFilter {
				continue
			}
			if toolFilter != "" && recTool != toolFilter {
				continue
			}
			if modelFilter != "" && recModel != modelFilter {
				continue
			}
			if groupFilter != "" && !matchesGroup(deviceByID[recDeviceID], userByID[recOwnerID], groupFilter) {
				continue
			}

			recAt := rec.GetDateTime("recorded_at").Time().UTC()
			inTokens := int64(rec.GetInt("input_tokens"))
			outTokens := int64(rec.GetInt("output_tokens"))
			cacheRead := int64(rec.GetInt("cache_read_tokens"))
			cacheWrite := int64(rec.GetInt("cache_write_tokens"))
			totalTokens := inTokens + outTokens + cacheRead + cacheWrite
			costUSD := rec.GetFloat("cost_usd")
			if costUSD <= 0 && pricingSvc != nil {
				costUSD = pricingSvc.CalculateCost(recModel, inTokens, outTokens, cacheRead, cacheWrite)
			}

			// Today's per-device stats (independent of range filter, but respects dimension filters).
			recDay := recAt.Format("2006-01-02")
			if recDay == todayDate {
				if da, ok := devAggMap[recDeviceID]; ok {
					da.todayTokens += totalTokens
					da.todayCost += costUSD
				}
			}

			// 365-day heatmap bucket.
			if !recAt.Before(heatmapStart) && !recAt.After(now) {
				hd, ok := heatmapMap[recDay]
				if !ok {
					hd = &protocol.HeatmapDay{Date: recDay}
					heatmapMap[recDay] = hd
				}
				hd.TotalTokens += totalTokens
				hd.CostUSD += costUSD
				hd.RecordCount++
			}

			// Time range filter for KPI, Timeseries, ByTool, ByModel, ByDevice range totals.
			if !fromTime.IsZero() && recAt.Before(fromTime) {
				continue
			}
			if !toTime.IsZero() && recAt.After(toTime) {
				continue
			}

			if earliestInRange.IsZero() || recAt.Before(earliestInRange) {
				earliestInRange = recAt
			}

			kpi.InputTokens += inTokens
			kpi.OutputTokens += outTokens
			kpi.CacheReadTokens += cacheRead
			kpi.CacheWriteTokens += cacheWrite
			kpi.TotalTokens += totalTokens
			kpi.TotalCostUSD += costUSD
			kpi.RecordCount++
			if pricingSvc != nil && cacheRead > 0 {
				kpi.CacheSavingsUSD += pricingSvc.CalculateCacheSavings(recModel, cacheRead)
			}

			if da, ok := devAggMap[recDeviceID]; ok {
				da.totalTokens += totalTokens
				da.costUSD += costUSD
			}

			bucketKey := recAt.Format("2006-01-02")
			if useHourly {
				bucketKey = recAt.Format("2006-01-02T15:00Z")
			}
			ts, ok := tsMap[bucketKey]
			if !ok {
				ts = &protocol.TimeseriesPoint{Timestamp: bucketKey}
				tsMap[bucketKey] = ts
			}
			ts.InputTokens += inTokens
			ts.OutputTokens += outTokens
			ts.CacheReadTokens += cacheRead
			ts.CacheWriteTokens += cacheWrite
			ts.TotalTokens += totalTokens
			ts.CostUSD += costUSD

			addBreakdown(toolMap, recTool, inTokens, outTokens, cacheRead, cacheWrite, totalTokens, costUSD)
			addBreakdown(modelMap, recModel, inTokens, outTokens, cacheRead, cacheWrite, totalTokens, costUSD)
		}

		// Cache hit rate & burn rate.
		if denom := kpi.InputTokens + kpi.CacheReadTokens; denom > 0 {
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
			ownerName := ""
			if ownerRec != nil {
				ownerName = ownerRec.GetString("name")
				if ownerName == "" {
					ownerName = ownerRec.GetString("email")
				}
			}
			lastSeen := d.GetDateTime("last_seen").Time().UTC()
			var lastSeenPtr *time.Time
			if !lastSeen.IsZero() {
				lastSeenPtr = &lastSeen
			}
			online := !lastSeen.IsZero() && now.Sub(lastSeen) <= onlineThreshold
			da := devAggMap[d.Id]

			summary := protocol.DeviceSummary{
				DeviceID:     d.Id,
				DeviceName:   d.GetString("name"),
				OS:           d.GetString("os"),
				Arch:         d.GetString("arch"),
				AgentVersion: d.GetString("agent_version"),
				LastSeenAt:   lastSeenPtr,
				Online:       online,
				TotalTokens:  da.totalTokens,
				CostUSD:      da.costUSD,
				TodayTokens:  da.todayTokens,
				TodayCostUSD: da.todayCost,
				GroupName:    d.GetString("group_name"),
				Tags:         decodeStringSlice(d.Get("tags")),
				Owner:        d.GetString("owner"),
				OwnerName:    ownerName,
				ActiveTools:  decodeStringSlice(d.Get("active_tools")),
			}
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
			if online {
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

		timeseries := make([]protocol.TimeseriesPoint, 0, len(tsMap))
		for _, pt := range tsMap {
			timeseries = append(timeseries, *pt)
		}
		sort.Slice(timeseries, func(i, j int) bool {
			return timeseries[i].Timestamp < timeseries[j].Timestamp
		})

		heatmap := make([]protocol.HeatmapDay, 0, len(heatmapMap))
		for _, hd := range heatmapMap {
			heatmap = append(heatmap, *hd)
		}
		sort.Slice(heatmap, func(i, j int) bool {
			return heatmap[i].Date < heatmap[j].Date
		})

		ownerOptions := make([]protocol.OwnerFilterOption, 0, len(users))
		for _, u := range users {
			ownerOptions = append(ownerOptions, protocol.OwnerFilterOption{
				ID:        u.Id,
				Name:      u.GetString("name"),
				Email:     u.GetString("email"),
				TeamGroup: u.GetString("team_group"),
			})
		}
		sort.Slice(ownerOptions, func(i, j int) bool {
			return ownerOptions[i].Email < ownerOptions[j].Email
		})

		return e.JSON(http.StatusOK, protocol.AnalyticsResponse{
			KPI:        kpi,
			Timeseries: timeseries,
			ByTool:     sortedBreakdown(toolMap),
			ByModel:    sortedBreakdown(modelMap),
			ByDevice:   byDevice,
			Heatmap:    heatmap,
			Filters: protocol.FilterOptions{
				Tools:   sortedKeys(toolSet),
				Models:  sortedKeys(modelSet),
				Devices: allFilterDevices,
				Groups:  sortedKeys(groupSet),
				Owners:  ownerOptions,
			},
		})
	}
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

func addBreakdown(m map[string]*protocol.BreakdownItem, key string, in, out, cacheRead, cacheWrite, total int64, cost float64) {
	if key == "" {
		key = "unknown"
	}
	item, ok := m[key]
	if !ok {
		item = &protocol.BreakdownItem{Key: key, Label: key}
		m[key] = item
	}
	item.InputTokens += in
	item.OutputTokens += out
	item.CacheReadTokens += cacheRead
	item.CacheWriteTokens += cacheWrite
	item.TotalTokens += total
	item.CostUSD += cost
	item.RecordCount++
}

func sortedBreakdown(m map[string]*protocol.BreakdownItem) []protocol.BreakdownItem {
	out := make([]protocol.BreakdownItem, 0, len(m))
	for _, item := range m {
		out = append(out, *item)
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
