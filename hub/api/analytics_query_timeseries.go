package api

import (
	"context"
	"fmt"
	"sort"

	"github.com/TJRedwolf/tokenpulse/hub/pricing"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

type timeseriesModelRow struct {
	Timestamp        string  `db:"timestamp"`
	ModelKey         string  `db:"model_key"`
	InputTokens      int64   `db:"input_tokens"`
	OutputTokens     int64   `db:"output_tokens"`
	CacheReadTokens  int64   `db:"cache_read_tokens"`
	CacheWriteTokens int64   `db:"cache_write_tokens"`
	TotalTokens      int64   `db:"total_tokens"`
	CostUSD          float64 `db:"cost_usd"`
}

func queryTimeseries(ctx context.Context, app core.App, source, rangeWhere string, rangeParams dbx.Params, bucketExpr string) ([]protocol.TimeseriesPoint, []timeseriesModelRow, error) {
	var rows []timeseriesModelRow
	q := fmt.Sprintf(`SELECT
		%s AS timestamp,
		CASE WHEN model = '' THEN 'unknown' ELSE model END AS model_key,
		COALESCE(SUM(input_tokens), 0) AS input_tokens,
		COALESCE(SUM(output_tokens), 0) AS output_tokens,
		COALESCE(SUM(cache_read_tokens), 0) AS cache_read_tokens,
		COALESCE(SUM(cache_write_tokens), 0) AS cache_write_tokens,
		COALESCE(SUM(COALESCE(input_tokens, 0) + COALESCE(output_tokens, 0) + COALESCE(cache_read_tokens, 0) + COALESCE(cache_write_tokens, 0)), 0) AS total_tokens,
		COALESCE(SUM(cost_usd), 0) AS cost_usd
	FROM %s
	WHERE %s
	GROUP BY timestamp, model_key
	ORDER BY timestamp ASC, model_key ASC`, bucketExpr, source, rangeWhere)
	if err := app.DB().NewQuery(q).WithContext(ctx).Bind(rangeParams).All(&rows); err != nil {
		return nil, nil, err
	}
	tsByBucket := make(map[string]*protocol.TimeseriesPoint)
	order := make([]string, 0)
	for _, r := range rows {
		pt := tsByBucket[r.Timestamp]
		if pt == nil {
			pt = &protocol.TimeseriesPoint{Timestamp: r.Timestamp}
			tsByBucket[r.Timestamp] = pt
			order = append(order, r.Timestamp)
		}
		pt.InputTokens += r.InputTokens
		pt.OutputTokens += r.OutputTokens
		pt.CacheReadTokens += r.CacheReadTokens
		pt.CacheWriteTokens += r.CacheWriteTokens
		pt.TotalTokens += r.TotalTokens
		pt.CostUSD += r.CostUSD
	}
	sort.Strings(order)
	out := make([]protocol.TimeseriesPoint, 0, len(order))
	for _, ts := range order {
		out = append(out, *tsByBucket[ts])
	}
	return out, rows, nil
}

func populateTimeseriesCostBreakdown(points []protocol.TimeseriesPoint, modelRows []timeseriesModelRow, fallbackRows []fallbackCost, pricingSvc *pricing.Service, archived bool) {
	if pricingSvc == nil || len(points) == 0 || len(modelRows) == 0 {
		return
	}
	fbAdj := costAdjustments{}
	for _, row := range fallbackRows {
		fbAdj.add(row.Bucket+"\x00"+row.Model, row)
	}
	ptByTS := make(map[string]*protocol.TimeseriesPoint, len(points))
	for i := range points {
		ptByTS[points[i].Timestamp] = &points[i]
	}
	for _, r := range modelRows {
		pt := ptByTS[r.Timestamp]
		if pt == nil {
			continue
		}
		effectiveCost, unavailable, _ := fbAdj[r.Timestamp+"\x00"+r.ModelKey].apply(r.CostUSD, r.TotalTokens, archived)
		if cb, ok := pricingSvc.CalculateCostBreakdown(r.ModelKey, r.InputTokens, r.OutputTokens, r.CacheReadTokens, r.CacheWriteTokens); ok {
			rec := pricing.ReconcileCostBreakdown(cb, true, effectiveCost, unavailable)
			pt.InputCostUSD += rec.InputUSD
			pt.OutputCostUSD += rec.OutputUSD
			pt.CacheReadCostUSD += rec.CacheReadUSD
			pt.CacheWriteCostUSD += rec.CacheWriteUSD
		}
	}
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
	var key string
	if canonicalize {
		key = canonicalModelName(raw)
	} else {
		key = canonicalToolName(raw)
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
	var keyExpr string
	switch field {
	case "tool":
		keyExpr = toolKeySQL
	case "model":
		keyExpr = "CASE WHEN model = '' THEN 'unknown' ELSE model END"
	default:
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
		%s AS key,
		COALESCE(SUM(COALESCE(input_tokens, 0) + COALESCE(output_tokens, 0) + COALESCE(cache_read_tokens, 0) + COALESCE(cache_write_tokens, 0)), 0) AS total_tokens,
		COALESCE(SUM(cost_usd), 0) AS cost_usd
	FROM %s
	WHERE %s
	GROUP BY timestamp, key
	ORDER BY timestamp ASC`, bucketExpr, keyExpr, source, rangeWhere)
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
		if hasOther && k == otherSeriesKey {
			continue
		}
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
) ([]protocol.TimeseriesPoint, []timeseriesModelRow, []protocol.DimensionSeries, []protocol.DimensionSeries, error) {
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
		%s AS tool_key,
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
	ORDER BY timestamp ASC, tool_key ASC, model_key ASC`, bucketExpr, toolKeySQL, source, rangeWhere)
	if err := app.DB().NewQuery(q).WithContext(ctx).Bind(rangeParams).All(&rows); err != nil {
		return nil, nil, nil, nil, err
	}
	if len(rows) == 0 {
		return []protocol.TimeseriesPoint{}, nil, nil, nil, nil
	}

	tsByBucket := make(map[string]*protocol.TimeseriesPoint)
	tsModelByKey := make(map[string]*timeseriesModelRow)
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

		tmKey := r.Timestamp + "\x00" + r.ModelKey
		tmRow := tsModelByKey[tmKey]
		if tmRow == nil {
			tmRow = &timeseriesModelRow{Timestamp: r.Timestamp, ModelKey: r.ModelKey}
			tsModelByKey[tmKey] = tmRow
		}
		tmRow.InputTokens += r.InputTokens
		tmRow.OutputTokens += r.OutputTokens
		tmRow.CacheReadTokens += r.CacheReadTokens
		tmRow.CacheWriteTokens += r.CacheWriteTokens
		tmRow.TotalTokens += r.TotalTokens
		tmRow.CostUSD += r.CostUSD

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
	tsModelRows := make([]timeseriesModelRow, 0, len(tsModelByKey))
	for _, r := range tsModelByKey {
		tsModelRows = append(tsModelRows, *r)
	}
	sort.Slice(tsModelRows, func(i, j int) bool {
		if tsModelRows[i].Timestamp != tsModelRows[j].Timestamp {
			return tsModelRows[i].Timestamp < tsModelRows[j].Timestamp
		}
		return tsModelRows[i].ModelKey < tsModelRows[j].ModelKey
	})

	var toolSeries []protocol.DimensionSeries
	if toolByKey != nil {
		toolSeries = buildDimensionSeriesFromMap(toolByKey, toolRanked, topTools, hasOtherTool)
	}
	var modelSeries []protocol.DimensionSeries
	if modelByKey != nil {
		modelSeries = buildDimensionSeriesFromMap(modelByKey, modelRanked, topModels, hasOtherModel)
	}
	return timeseries, tsModelRows, toolSeries, modelSeries, nil
}
