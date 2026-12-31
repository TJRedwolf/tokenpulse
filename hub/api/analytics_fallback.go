package api

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/TJRedwolf/tokenpulse/hub/pricing"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

func canonicalModelName(raw string) string {
	// A nested provider prefix can survive one pass. Display names must round-trip as filters.
	for {
		norm := pricing.NormalizeDisplayModel(raw)
		if norm == "" {
			return "unknown"
		}
		if norm == raw {
			return norm
		}
		raw = norm
	}
}

func canonicalToolName(raw string) string {
	if name := strings.TrimSpace(raw); name != "" {
		return name
	}
	return "unknown"
}

func mergeModelBreakdown(items []protocol.BreakdownItem) []protocol.BreakdownItem {
	return aggregateModelBreakdown(items, false)
}

// Exports retain all record counts. Rankings exclude inactive models only after merging aliases.
func aggregateModelBreakdown(items []protocol.BreakdownItem, includeInactive bool) []protocol.BreakdownItem {
	grouped := make(map[string]protocol.BreakdownItem, len(items))
	for _, item := range items {
		key := canonicalModelName(item.Key)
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
		hasMissing := acc.CostUnavailable || acc.PartialCost || item.CostUnavailable || item.PartialCost
		acc.CostUSD += item.CostUSD
		acc.CostUnavailable = acc.CostUSD == 0 && hasMissing
		acc.PartialCost = acc.CostUSD > 0 && hasMissing
		acc.CacheSavingsUSD += item.CacheSavingsUSD
		acc.RecordCount += item.RecordCount
		grouped[key] = acc
	}

	out := make([]protocol.BreakdownItem, 0, len(grouped))
	for _, item := range grouped {
		if includeInactive || item.TotalTokens > 0 {
			out = append(out, item)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].TotalTokens != out[j].TotalTokens {
			return out[i].TotalTokens > out[j].TotalTokens
		}
		return out[i].Key < out[j].Key
	})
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
	Quoted           bool    `db:"-"`
	CostUSD          float64 `db:"-"`

	ArchivedFreeTokens int64 `db:"archived_free_tokens"`
	ArchivedUnpriced   bool  `db:"archived_unpriced"`
}

type costQuoter interface {
	CalculateCostQuoted(model string, in, out, cacheRead, cacheWrite int64) (float64, bool)
}

func (scope analyticsScope) fallbackCosts(ctx context.Context, window analyticsWindow, bucketExpr, slotExpr string, groupProjects bool) ([]fallbackCost, error) {
	var rates costQuoter
	if scope.pricing != nil {
		rates = scope.pricing
	}
	return scope.fallbackCostsWithRates(ctx, window, bucketExpr, slotExpr, groupProjects, rates)
}

func (scope analyticsScope) fallbackCostsWithRates(ctx context.Context, window analyticsWindow, bucketExpr, slotExpr string, groupProjects bool, rates costQuoter) ([]fallbackCost, error) {
	if rates == nil && !scope.archived {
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
	query := fmt.Sprintf(`SELECT
		CASE WHEN model = '' THEN 'unknown' ELSE model END AS model,
		tool,
		CASE WHEN owner = '' THEN 'unknown' ELSE owner END AS owner,
		device AS device_id,
		%s AS bucket,
		%s AS project_key,
		%s AS slot,
		COALESCE(SUM(input_tokens), 0) AS input_tokens,
		COALESCE(SUM(output_tokens), 0) AS output_tokens,
		COALESCE(SUM(cache_read_tokens), 0) AS cache_read_tokens,
		COALESCE(SUM(cache_write_tokens), 0) AS cache_write_tokens,
		0 AS archived_free_tokens, 0 AS archived_unpriced
	FROM usage_records
	WHERE %s AND cost_usd <= 0
	GROUP BY model, tool, owner, device_id, bucket, project_key, slot`, bucketExpr, projectExpr, rhythmSelect, where)
	if scope.archived {
		// Read both sources in one snapshot. Rollups already contributed to the
		// totals, so only project the pricing evidence at the archived UTC hour.
		first, end := window.enclosingHours()
		params["first_hour"] = first.Format(rollupHourLayout)
		params["end_hour"] = end.Format(rollupHourLayout)
		archive := fmt.Sprintf(`SELECT
			CASE WHEN model = '' THEN 'unknown' ELSE model END AS model,
			tool, CASE WHEN owner = '' THEN 'unknown' ELSE owner END AS owner,
			device AS device_id, %s AS bucket, '' AS project_key, %s AS slot,
			0 AS input_tokens, 0 AS output_tokens, 0 AS cache_read_tokens, 0 AS cache_write_tokens,
			SUM(archived_free_tokens) AS archived_free_tokens, MAX(archived_unpriced_tokens) > 0 AS archived_unpriced
		FROM (
			SELECT substr(bucket_hour, 1, 19) || '.000Z' AS recorded_at, owner, device, tool, model,
				archived_free_tokens, archived_unpriced_tokens
			FROM usage_hourly_rollups
			WHERE bucket_hour >= {:first_hour} AND bucket_hour < {:end_hour}
				AND (archived_free_tokens > 0 OR archived_unpriced_tokens > 0)
		) WHERE %s
		GROUP BY model, tool, owner, device_id, bucket, slot`, bucketExpr, rhythmSelect, where)
		if rates == nil {
			query = archive
		} else {
			query += " UNION ALL " + archive
		}
	}
	var rows []fallbackCost
	if err := scope.app.DB().NewQuery(query).WithContext(ctx).Bind(params).All(&rows); err != nil {
		return nil, err
	}
	for index := range rows {
		row := &rows[index]
		row.Tool = canonicalToolName(row.Tool)
		if row.ArchivedUnpriced || row.ArchivedFreeTokens > 0 {
			continue
		}
		row.CostUSD, row.Quoted = rates.CalculateCostQuoted(row.Model, row.InputTokens, row.OutputTokens, row.CacheReadTokens, row.CacheWriteTokens)
	}
	return rows, nil
}

func (scope analyticsScope) applyZeroCostFallback(ctx context.Context, window analyticsWindow, bucketExpr, slotExpr string, stats *periodStats) error {
	rows, err := scope.fallbackCosts(ctx, window, bucketExpr, slotExpr, len(stats.byProject) > 0)
	if err != nil {
		return err
	}
	scope.applyFallbackCostRows(rows, slotExpr, stats)
	return nil
}

func (scope analyticsScope) applyFallbackCostRows(rows []fallbackCost, slotExpr string, stats *periodStats) {
	if len(rows) == 0 && !scope.archived {
		return
	}
	models, tools, owners, projects := costAdjustments{}, costAdjustments{}, costAdjustments{}, costAdjustments{}
	devices, points, rhythmSlots := costAdjustments{}, costAdjustments{}, costAdjustments{}
	toolSeriesAdj, modelSeriesAdj, toolModelAdj := costAdjustments{}, costAdjustments{}, costAdjustments{}
	for _, row := range rows {
		tool := canonicalToolName(row.Tool)
		models.add(row.Model, row)
		points.add(row.Bucket, row)
		if len(stats.byTool) > 0 {
			tools.add(tool, row)
			devices.add(row.DeviceID, row)
		}
		if len(stats.byToolModel) > 0 {
			toolModelAdj.add(tool+"\x00"+canonicalModelName(row.Model), row)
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
			tKey := resolveSeriesKey(tool, false, stats.topTools, stats.hasOtherTool)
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
		point.CostUSD, point.CostUnavailable, _ = points[point.Timestamp].apply(point.CostUSD, point.TotalTokens, scope.archived)
	}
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
			toolModelSavings[r.tool+"\x00"+canonicalModelName(r.model)] += s
		}
	}
	return toolSavings, ownerSavings, toolModelSavings
}
