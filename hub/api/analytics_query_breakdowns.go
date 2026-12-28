package api

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/TJRedwolf/tokenpulse/hub/pricing"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

func (scope analyticsScope) queryActivity(ctx context.Context, window analyticsWindow, todayStart time.Time) ([]protocol.HeatmapDay, map[string]deviceAggRow, error) {
	if !window.from.Before(window.to) {
		return []protocol.HeatmapDay{}, nil, nil
	}
	heatArchived, err := scope.hasArchiveIn(ctx, window)
	if err != nil {
		return nil, nil, err
	}
	heatScope := scope
	heatScope.archived = heatArchived

	var todayByDev map[string]deviceAggRow
	if todayStart.Before(window.to) {
		today := window
		today.from = todayStart
		todayArchived, err := scope.hasArchiveIn(ctx, today)
		if err != nil {
			return nil, nil, err
		}
		todayScope := scope
		todayScope.archived = todayArchived
		where, params := buildRangeWhere(todayScope.where, todayScope.params, today.from, today.to)
		source := rawUsage
		if todayArchived || today.to.Sub(today.from) > 24*time.Hour {
			source = todayScope.usageSource(today, params)
		}
		todayByDev, err = queryDeviceAgg(ctx, todayScope.app, source, where, params)
		if err != nil {
			return nil, nil, err
		}
		todayFallback, err := todayScope.fallbackCosts(ctx, today, `''`, "", false)
		if err != nil {
			return nil, nil, err
		}
		byDevice := costAdjustments{}
		for _, extra := range todayFallback {
			byDevice.add(extra.DeviceID, extra)
		}
		byDevice.applyDevices(todayByDev, todayArchived)
	}

	type row struct {
		Date        string  `db:"date"`
		TotalTokens int64   `db:"total_tokens"`
		CostUSD     float64 `db:"cost_usd"`
		RecordCount int64   `db:"record_count"`
	}
	var rows []row

	where, params := buildRangeWhere(heatScope.where, heatScope.params, window.from, window.to)
	dateExpr, wholeHours := window.bucketSQL()
	source := heatScope.periodSource(window, params, heatScope.rollupsReady && wholeHours)
	q := fmt.Sprintf(`SELECT
		%s AS date,
		COALESCE(SUM(COALESCE(input_tokens, 0) + COALESCE(output_tokens, 0) + COALESCE(cache_read_tokens, 0) + COALESCE(cache_write_tokens, 0)), 0) AS total_tokens,
		COALESCE(SUM(cost_usd), 0) AS cost_usd,
		SUM(record_count) AS record_count
	FROM %s
	WHERE %s
	GROUP BY date
	ORDER BY date ASC`, dateExpr, source, where)
	if err := heatScope.app.DB().NewQuery(q).WithContext(ctx).Bind(params).All(&rows); err != nil {
		return nil, nil, err
	}
	fallback, err := heatScope.fallbackCosts(ctx, window, dateExpr, "", false)
	if err != nil {
		return nil, nil, err
	}
	byDate := costAdjustments{}
	for _, extra := range fallback {
		byDate.add(extra.Bucket, extra)
	}
	out := make([]protocol.HeatmapDay, 0, len(rows))
	for _, r := range rows {
		amount, unavailable, _ := byDate[r.Date].apply(r.CostUSD, r.TotalTokens, heatArchived)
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

// queryDeviceSparkline24h aggregates hourly token totals per device over the last 24 aligned UTC hours
// (index 0 = 23h ago, index 23 = current UTC hour). Devices with zero activity in the window are omitted.
func (scope analyticsScope) queryDeviceSparkline24h(ctx context.Context, now time.Time) (map[string][]int64, error) {
	endHour := now.UTC().Truncate(time.Hour)
	startHour := endHour.Add(-23 * time.Hour)
	win := analyticsWindow{
		location: time.UTC,
		from:     startHour,
		to:       now.UTC(),
	}
	where, params := buildRangeWhere(scope.where, scope.params, win.from, win.to)
	source := rawUsage
	if scope.rollupsReady || scope.archived {
		source = scope.periodSource(win, params, true)
	}
	type row struct {
		DeviceID    string `db:"device_id"`
		BucketHour  string `db:"bucket_hour"`
		TotalTokens int64  `db:"total_tokens"`
	}
	var rows []row
	q := fmt.Sprintf(`SELECT
		device AS device_id,
		substr(recorded_at, 1, 13) AS bucket_hour,
		COALESCE(SUM(COALESCE(input_tokens, 0) + COALESCE(output_tokens, 0) + COALESCE(cache_read_tokens, 0) + COALESCE(cache_write_tokens, 0)), 0) AS total_tokens
	FROM %s
	WHERE %s
	GROUP BY device_id, bucket_hour`, source, where)
	if err := scope.app.DB().NewQuery(q).WithContext(ctx).Bind(params).All(&rows); err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	bucketIndex := make(map[string]int, 24)
	for i := 0; i < 24; i++ {
		bucketIndex[startHour.Add(time.Duration(i)*time.Hour).Format("2006-01-02 15")] = i
	}
	out := make(map[string][]int64)
	for _, r := range rows {
		if r.DeviceID == "" || r.TotalTokens <= 0 {
			continue
		}
		idx, ok := bucketIndex[r.BucketHour]
		if !ok {
			continue
		}
		series, exists := out[r.DeviceID]
		if !exists {
			series = make([]int64, 24)
			out[r.DeviceID] = series
		}
		series[idx] += r.TotalTokens
	}
	return out, nil
}

// SQLite TRIM handles ordinary spaces. Finish grouping Unicode whitespace with canonicalToolName in Go.
const toolKeySQL = "COALESCE(NULLIF(TRIM(tool), ''), 'unknown')"

func queryBreakdown(ctx context.Context, app core.App, source, field, rangeWhere string, rangeParams dbx.Params) ([]protocol.BreakdownItem, error) {
	var keyExpr string
	order := "total_tokens DESC, key ASC"
	switch field {
	case "tool":
		keyExpr = toolKeySQL
	case "model", "owner":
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
	if field == "tool" {
		tools := make(map[string]protocol.BreakdownItem, len(rows))
		for _, r := range rows {
			addBreakdownRow(tools, canonicalToolName(r.Key), r.InputTokens, r.OutputTokens, r.CacheReadTokens, r.CacheWriteTokens, r.TotalTokens, r.CostUSD, r.RecordCount)
		}
		return breakdownMapToSortedSlice(tools), nil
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

func populateToolModelCostBreakdown(items []protocol.ToolModelBreakdown, rawRows []toolModelRawRow, fallbackRows []fallbackCost, pricingSvc *pricing.Service, archived bool) {
	if pricingSvc == nil || len(items) == 0 || len(rawRows) == 0 {
		return
	}
	fbAdj := costAdjustments{}
	for _, row := range fallbackRows {
		fbAdj.add(row.Tool+"\x00"+row.Model, row)
	}
	byKey := make(map[string]*protocol.ToolModelBreakdown, len(items))
	for i := range items {
		byKey[items[i].Tool+"\x00"+items[i].Model] = &items[i]
	}
	for _, r := range rawRows {
		canon := canonicalModelName(r.model)
		if canon == "" {
			canon = "unknown"
		}
		acc := byKey[r.tool+"\x00"+canon]
		if acc == nil {
			continue
		}
		effectiveCost, unavailable, _ := fbAdj[r.tool+"\x00"+r.model].apply(r.cost, r.total, archived)
		if cb, ok := pricingSvc.CalculateCostBreakdown(r.model, r.in, r.out, r.cr, r.cw); ok {
			rec := pricing.ReconcileCostBreakdown(cb, true, effectiveCost, unavailable)
			acc.InputCostUSD += rec.InputUSD
			acc.OutputCostUSD += rec.OutputUSD
			acc.CacheReadCostUSD += rec.CacheReadUSD
			acc.CacheWriteCostUSD += rec.CacheWriteUSD
		}
	}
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

type toolModelRawRow struct {
	tool  string
	model string
	in    int64
	out   int64
	cr    int64
	cw    int64
	total int64
	cost  float64
}

type multiBreakdownResult struct {
	byModel       []protocol.BreakdownItem
	byTool        []protocol.BreakdownItem
	byToolModel   []protocol.ToolModelBreakdown
	toolModelRaw  []toolModelRawRow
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
		%s AS tool_key,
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
	ORDER BY owner_key ASC, device_id ASC, tool_key ASC, model_key ASC`, toolKeySQL, source, rangeWhere)
	if err := app.DB().NewQuery(q).WithContext(ctx).Bind(rangeParams).All(&rows); err != nil {
		return multiBreakdownResult{}, err
	}

	modelMap := make(map[string]protocol.BreakdownItem)
	toolMap := make(map[string]protocol.BreakdownItem)
	var ownerMap map[string]protocol.BreakdownItem
	var toolModelMap map[string]protocol.ToolModelBreakdown
	var toolModelRawMap map[string]*toolModelRawRow
	if includeOwner {
		ownerMap = make(map[string]protocol.BreakdownItem)
		toolModelMap = make(map[string]protocol.ToolModelBreakdown)
		toolModelRawMap = make(map[string]*toolModelRawRow)
	}
	deviceMap := make(map[string]deviceAggRow)
	cacheReadMap := make(map[cacheReadAggKey]int64)

	for _, r := range rows {
		r.ToolKey = canonicalToolName(r.ToolKey)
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

			rawKey := r.ToolKey + "\x00" + r.ModelKey
			rawAcc := toolModelRawMap[rawKey]
			if rawAcc == nil {
				rawAcc = &toolModelRawRow{tool: r.ToolKey, model: r.ModelKey}
				toolModelRawMap[rawKey] = rawAcc
			}
			rawAcc.in += r.InputTokens
			rawAcc.out += r.OutputTokens
			rawAcc.cr += r.CacheReadTokens
			rawAcc.cw += r.CacheWriteTokens
			rawAcc.total += r.TotalTokens
			rawAcc.cost += r.CostUSD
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
		res.toolModelRaw = make([]toolModelRawRow, 0, len(toolModelRawMap))
		for _, item := range toolModelRawMap {
			res.toolModelRaw = append(res.toolModelRaw, *item)
		}
		sort.Slice(res.toolModelRaw, func(i, j int) bool {
			if res.toolModelRaw[i].tool != res.toolModelRaw[j].tool {
				return res.toolModelRaw[i].tool < res.toolModelRaw[j].tool
			}
			return res.toolModelRaw[i].model < res.toolModelRaw[j].model
		})
	}
	return res, nil
}
