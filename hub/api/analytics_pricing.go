package api

import (
	"context"
	"strconv"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

type costAdjustment struct {
	amount          float64
	knownZeroTokens int64
	unpriced        bool
}

type costAdjustments map[string]costAdjustment

func (adjustments costAdjustments) add(key string, row fallbackCost) {
	adjustment := adjustments[key]
	adjustment.amount += row.CostUSD
	adjustment.knownZeroTokens += row.ArchivedFreeTokens
	adjustment.unpriced = adjustment.unpriced || row.ArchivedUnpriced
	tokens := row.InputTokens + row.OutputTokens + row.CacheReadTokens + row.CacheWriteTokens
	if row.Quoted {
		adjustment.knownZeroTokens += tokens
	} else if row.CostUSD == 0 && tokens > 0 {
		adjustment.unpriced = true
	}
	adjustments[key] = adjustment
}

func (adjustment costAdjustment) apply(amount float64, tokens int64, archived bool) (float64, bool, bool) {
	amount += adjustment.amount
	// Legacy zero-cost archives lack provenance. Preserve their unavailable
	// display without treating them as confirmed gaps in a paid group.
	unknownArchived := archived && adjustment.knownZeroTokens < tokens
	unavailable := amount == 0 && (adjustment.unpriced || unknownArchived)
	partial := amount > 0 && adjustment.unpriced
	return amount, unavailable, partial
}

func (adjustments costAdjustments) applyBreakdown(items []protocol.BreakdownItem, archived bool) {
	for index := range items {
		item := &items[index]
		item.CostUSD, item.CostUnavailable, item.PartialCost = adjustments[item.Key].apply(item.CostUSD, item.TotalTokens, archived)
	}
}

func (adjustments costAdjustments) applyDevices(devices map[string]deviceAggRow, archived bool) {
	for key, device := range devices {
		device.CostUSD, device.CostUnavailable, device.PartialCost = adjustments[key].apply(device.CostUSD, device.TotalTokens, archived)
		devices[key] = device
	}
}

func (adjustments costAdjustments) applyActivityRhythm(slots []protocol.ActivitySlot, archived bool) {
	for index := range slots {
		slot := &slots[index]
		key := strconv.Itoa(slot.Weekday*24 + slot.Hour)
		slot.CostUSD, slot.CostUnavailable, _ = adjustments[key].apply(slot.CostUSD, slot.TotalTokens, archived)
	}
}

func (adjustments costAdjustments) applyDimensionSeries(series []protocol.DimensionSeries, archived bool) {
	for i := range series {
		s := &series[i]
		for j := range s.Points {
			pt := &s.Points[j]
			pt.CostUSD, pt.CostUnavailable, _ = adjustments[s.Key+"\x00"+pt.Timestamp].apply(pt.CostUSD, pt.TotalTokens, archived)
		}
	}
}

func (adjustments costAdjustments) applyToolModel(items []protocol.ToolModelBreakdown, archived bool) {
	for i := range items {
		item := &items[i]
		item.CostUSD, item.CostUnavailable, item.PartialCost = adjustments[item.Tool+"\x00"+item.Model].apply(item.CostUSD, item.TotalTokens, archived)
	}
}

func (scope analyticsScope) queryPricingCoverage(ctx context.Context, window analyticsWindow, totalTokens int64) (*protocol.PricingCoverage, error) {
	coverage := &protocol.PricingCoverage{UnpricedModels: []protocol.UnpricedModel{}}
	if totalTokens == 0 {
		return coverage, nil
	}
	where, params := buildRangeWhere(scope.where, scope.params, window.from, window.to)
	query := `SELECT model,
		CASE WHEN cost_usd > 0 THEN 'estimated' ELSE 'unresolved' END AS source,
		SUM(` + usageTokensSQL + `) AS total_tokens
	FROM usage_records WHERE ` + where + `
	GROUP BY model, source HAVING total_tokens > 0
	ORDER BY total_tokens DESC, model ASC`
	var rows []struct {
		Model       string `db:"model"`
		Source      string `db:"source"`
		TotalTokens int64  `db:"total_tokens"`
	}
	if err := scope.app.DB().NewQuery(query).WithContext(ctx).Bind(params).All(&rows); err != nil {
		return nil, err
	}
	for _, row := range rows {
		switch row.Source {
		case "estimated":
			coverage.EstimatedTokens += row.TotalTokens
		default:
			if scope.pricing != nil {
				if _, ok := scope.pricing.LookupRate(row.Model); ok {
					coverage.EstimatedTokens += row.TotalTokens
					continue
				}
			}
			coverage.UnpricedTokens += row.TotalTokens
			coverage.UnpricedModels = append(coverage.UnpricedModels, protocol.UnpricedModel{Model: row.Model, TotalTokens: row.TotalTokens})
		}
	}
	covered := coverage.ReportedTokens + coverage.EstimatedTokens
	retained := covered + coverage.UnpricedTokens
	if scope.archived && retained > totalTokens {
		return nil, nil
	}
	if scope.archived {
		coverage.ArchivedTokens = totalTokens - retained
	}
	if retained > 0 {
		rate := float64(covered) / float64(retained)
		coverage.CoverageRate = &rate
	}
	return coverage, nil
}
