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
		row.CostUSD, row.Quoted = scope.pricing.CalculateCostQuoted(row.Model, row.InputTokens, row.OutputTokens, row.CacheReadTokens, row.CacheWriteTokens)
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
