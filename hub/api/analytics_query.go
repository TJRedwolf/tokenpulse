package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/TJRedwolf/tokenpulse/hub/pricing"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

type analyticsScope struct {
	app            core.App
	pricing        *pricing.Service
	where          string
	params         dbx.Params
	archived       bool
	rollupsReady   bool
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
	baseArchived := scope.archived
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
	useRollups := wholeHours && (archived || (scope.rollupsReady && !baseArchived))
	source := scope.periodSource(window, params, useRollups)

	var rhythmExpr string
	if breakdowns && scope.rhythm {
		rhythmExpr, _ = bucketWindow.rhythmSlotSQL()
	}
	fallbackBucketExpr := bucketExpr
	if scope.skipTimeseries {
		fallbackBucketExpr = `''`
	}

	// Execute independent read queries concurrently on PocketBase's WAL ConcurrentDB pool.
	qCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		wg       sync.WaitGroup
		errMu    sync.Mutex
		firstErr error
	)
	setErr := func(e error) {
		if e == nil {
			return
		}
		errMu.Lock()
		if firstErr == nil {
			firstErr = e
			cancel()
		}
		errMu.Unlock()
	}

	var multi multiBreakdownResult
	var tsModelRows []timeseriesModelRow
	var fallbackRows []fallbackCost

	if breakdowns {
		wg.Add(1)
		go func(p dbx.Params) {
			defer wg.Done()
			res, e := queryMultiBreakdown(qCtx, scope.app, source, where, p, scope.rhythm)
			if e != nil {
				setErr(e)
				return
			}
			multi = res
		}(cloneParams(params))

		if scope.rankings {
			wg.Add(1)
			go func(p dbx.Params) {
				defer wg.Done()
				res, e := queryBreakdown(qCtx, scope.app, rawUsage, "project_hash", where, p)
				if e != nil {
					setErr(e)
					return
				}
				stats.byProject = res
			}(cloneParams(params))
		}
		if scope.rhythm {
			wg.Add(1)
			go func(p dbx.Params) {
				defer wg.Done()
				res, e := queryActivityRhythm(qCtx, scope.app, source, where, p, rhythmExpr)
				if e != nil {
					setErr(e)
					return
				}
				stats.activityRhythm = res
			}(cloneParams(params))
		}
	} else {
		wg.Add(1)
		go func(p dbx.Params) {
			defer wg.Done()
			res, e := queryBreakdown(qCtx, scope.app, source, "model", where, p)
			if e != nil {
				setErr(e)
				return
			}
			stats.byModel = res
		}(cloneParams(params))
	}

	if !scope.skipTimeseries && !(breakdowns && scope.rhythm) {
		wg.Add(1)
		go func(p dbx.Params) {
			defer wg.Done()
			pts, mRows, e := queryTimeseries(qCtx, scope.app, source, where, p, bucketExpr)
			if e != nil {
				setErr(e)
				return
			}
			stats.timeseries = pts
			tsModelRows = mRows
		}(cloneParams(params))
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		rows, e := scope.fallbackCosts(qCtx, window, fallbackBucketExpr, rhythmExpr, breakdowns && scope.rankings)
		if e != nil {
			setErr(e)
			return
		}
		fallbackRows = rows
	}()

	wg.Wait()
	if firstErr != nil {
		return stats, firstErr
	}

	if breakdowns {
		stats.byModel = multi.byModel
		stats.byTool = multi.byTool
		stats.byDevice = multi.byDevice
		if scope.rhythm {
			stats.byOwner = multi.byOwner
			stats.byToolModel = multi.byToolModel
		}
	}
	if breakdowns && scope.rhythm {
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
			stats.timeseries, tsModelRows, stats.toolTimeseries, stats.modelTimeseries, err = queryCombinedTimeseries(
				ctx, scope.app, source, where, params, bucketExpr,
				toolKeys, stats.topTools, stats.hasOtherTool,
				modelKeys, stats.topModels, stats.hasOtherModel,
			)
			if err != nil {
				return stats, err
			}
		} else {
			tsCtx, tsCancel := context.WithCancel(ctx)
			defer tsCancel()
			var tsWG sync.WaitGroup
			var tsErrMu sync.Mutex
			var tsErr error
			setTSErr := func(e error) {
				if e == nil {
					return
				}
				tsErrMu.Lock()
				if tsErr == nil {
					tsErr = e
					tsCancel()
				}
				tsErrMu.Unlock()
			}
			tsWG.Add(2)
			go func(p dbx.Params) {
				defer tsWG.Done()
				res, e := queryDimensionTimeseries(tsCtx, scope.app, source, "tool", where, p, bucketExpr, toolKeys, stats.topTools, stats.hasOtherTool, false)
				if e != nil {
					setTSErr(e)
					return
				}
				stats.toolTimeseries = res
			}(cloneParams(params))
			go func(p dbx.Params) {
				defer tsWG.Done()
				res, e := queryDimensionTimeseries(tsCtx, scope.app, source, "model", where, p, bucketExpr, modelKeys, stats.topModels, stats.hasOtherModel, true)
				if e != nil {
					setTSErr(e)
					return
				}
				stats.modelTimeseries = res
			}(cloneParams(params))
			tsWG.Wait()
			if tsErr != nil {
				return stats, tsErr
			}
		}
	}
	scope.applyFallbackCostRows(fallbackRows, rhythmExpr, &stats)
	if len(tsModelRows) > 0 && scope.pricing != nil {
		populateTimeseriesCostBreakdown(stats.timeseries, tsModelRows, fallbackRows, scope.pricing, scope.archived)
	}
	if len(multi.toolModelRaw) > 0 && len(stats.byToolModel) > 0 && scope.pricing != nil {
		populateToolModelCostBreakdown(stats.byToolModel, multi.toolModelRaw, fallbackRows, scope.pricing, scope.archived)
	}
	kpi := &stats.kpi
	hasAnyMissingCost := false
	for index := range stats.byModel {
		model := &stats.byModel[index]
		if model.CostUnavailable || model.PartialCost {
			hasAnyMissingCost = true
		}
		if scope.pricing != nil {
			if model.CacheReadTokens > 0 && !model.CostUnavailable {
				savings := scope.pricing.CalculateCacheSavings(model.Key, model.CacheReadTokens)
				model.CacheSavingsUSD = savings
				kpi.CacheSavingsUSD += savings
			}
			if cb, ok := scope.pricing.CalculateCostBreakdown(model.Key, model.InputTokens, model.OutputTokens, model.CacheReadTokens, model.CacheWriteTokens); ok {
				rec := pricing.ReconcileCostBreakdown(cb, true, model.CostUSD, model.CostUnavailable)
				kpi.InputCostUSD += rec.InputUSD
				kpi.OutputCostUSD += rec.OutputUSD
				kpi.CacheReadCostUSD += rec.CacheReadUSD
				kpi.CacheWriteCostUSD += rec.CacheWriteUSD
			}
		}
		kpi.InputTokens += model.InputTokens
		kpi.OutputTokens += model.OutputTokens
		kpi.CacheReadTokens += model.CacheReadTokens
		kpi.CacheWriteTokens += model.CacheWriteTokens
		kpi.TotalTokens += model.TotalTokens
		kpi.TotalCostUSD += model.CostUSD
		kpi.RecordCount += model.RecordCount
	}
	kpi.CostUnavailable = kpi.TotalCostUSD == 0 && hasAnyMissingCost
	kpi.PartialCost = kpi.TotalCostUSD > 0 && hasAnyMissingCost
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

type deviceAggRow struct {
	DeviceID        string  `db:"device_id"`
	TotalTokens     int64   `db:"total_tokens"`
	CostUSD         float64 `db:"cost_usd"`
	CostUnavailable bool    `db:"-"`
	PartialCost     bool    `db:"-"`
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

const historicalUsageSpliced = `(
	SELECT recorded_at, owner, device, tool, model, input_tokens, output_tokens,
		cache_read_tokens, cache_write_tokens, cost_usd, 1 AS record_count
	FROM usage_records WHERE recorded_at >= {:splice_from} AND recorded_at < {:first_hour_ts}
	UNION ALL
	SELECT substr(bucket_hour, 1, 19) || '.000Z' AS recorded_at, owner, device, tool, model, input_tokens, output_tokens,
		cache_read_tokens, cache_write_tokens, cost_usd, record_count
	FROM usage_hourly_rollups WHERE bucket_hour >= {:first_hour} AND bucket_hour < substr({:current_hour}, 1, 19) || 'Z'
	UNION ALL
	SELECT recorded_at, owner, device, tool, model, input_tokens, output_tokens,
		cache_read_tokens, cache_write_tokens, cost_usd, 1 AS record_count
	FROM usage_records WHERE recorded_at >= substr({:current_hour}, 1, 19) || '.000Z'
)`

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
	if useRollups && window.from.IsZero() && (window.to.Equal(endHour) || window.to.Equal(scope.now)) {
		params["current_hour"] = endHour.Format(sqliteTimeLayout)
		return historicalUsage
	}
	if useRollups && !window.from.IsZero() {
		fromUTC := window.from.UTC()
		firstHour := fromUTC.Truncate(time.Hour)
		if fromUTC.Equal(firstHour) {
			if window.to.Equal(endHour) || window.to.Equal(scope.now) || !scope.archived {
				if firstHour.Before(endHour) {
					params["current_hour"] = endHour.Format(sqliteTimeLayout)
					params["first_hour"] = firstHour.Format(rollupHourLayout)
					return historicalUsageSince
				}
			}
		} else if !scope.archived {
			// Splice non-hour-aligned rolling windows: partial leading hour (raw) + interior complete hours (rollups) + trailing hour (raw).
			nextHour := firstHour.Add(time.Hour)
			if nextHour.Before(endHour) {
				params["splice_from"] = fromUTC.Format(sqliteTimeLayout)
				params["first_hour_ts"] = nextHour.Format(sqliteTimeLayout)
				params["first_hour"] = nextHour.Format(rollupHourLayout)
				params["current_hour"] = endHour.Format(sqliteTimeLayout)
				return historicalUsageSpliced
			}
		}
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
	source := heatScope.periodSource(window, params, rollupsReady && wholeHours)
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
	var toolModelRawMap map[string]*toolModelRawRow
	if includeOwner {
		ownerMap = make(map[string]protocol.BreakdownItem)
		toolModelMap = make(map[string]protocol.ToolModelBreakdown)
		toolModelRawMap = make(map[string]*toolModelRawRow)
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
