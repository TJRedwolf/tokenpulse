package api

import (
	"context"
	"slices"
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

type deviceAggRow struct {
	DeviceID        string  `db:"device_id"`
	TotalTokens     int64   `db:"total_tokens"`
	CostUSD         float64 `db:"cost_usd"`
	CostUnavailable bool    `db:"-"`
	PartialCost     bool    `db:"-"`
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
			if item.TotalTokens > 0 {
				toolKeys = append(toolKeys, item.Key)
			}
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
	savingsModels := make(map[string]bool)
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
				if breakdowns {
					savingsModels[model.Key] = true
				}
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
		// Match KPI eligibility before merging raw models into display names.
		rows := slices.DeleteFunc(multi.cacheReadRows, func(row cacheReadAggRow) bool {
			return !savingsModels[row.model]
		})
		toolSavings, ownerSavings, toolModelSavings := computeCacheReadSavings(scope.pricing, rows)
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
