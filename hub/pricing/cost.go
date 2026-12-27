package pricing

import (
	"context"
	"fmt"
	"log"
	"math"
	"strings"
	"time"

	"github.com/pocketbase/dbx"
)

func effectiveCacheReadRate(rate ModelRate) float64 {
	if rate.CacheReadPriceSet {
		return sanitizeCostRate(rate.CacheReadCostPerToken)
	}
	if isValidCost(rate.CacheReadCostPerToken) && rate.CacheReadCostPerToken > 0 {
		return rate.CacheReadCostPerToken
	}
	return sanitizeCostRate(rate.InputCostPerToken) * 0.25
}

// CostBreakdown holds estimated USD costs split by token category for a model.
type CostBreakdown struct {
	InputUSD      float64
	OutputUSD     float64
	CacheReadUSD  float64
	CacheWriteUSD float64
}

func clampNonNegativeCost(v float64) float64 {
	if v <= 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}

func sanitizeCostRate(v float64) float64 {
	if !isValidCost(v) {
		return 0
	}
	return v
}

func sanitizeCostBreakdown(cb CostBreakdown) CostBreakdown {
	return CostBreakdown{
		InputUSD:      clampNonNegativeCost(cb.InputUSD),
		OutputUSD:     clampNonNegativeCost(cb.OutputUSD),
		CacheReadUSD:  clampNonNegativeCost(cb.CacheReadUSD),
		CacheWriteUSD: clampNonNegativeCost(cb.CacheWriteUSD),
	}
}

// CalculateCostBreakdown computes per-category estimated USD costs using the model's rate.
func (s *Service) CalculateCostBreakdown(model string, inputTokens, outputTokens, cacheReadTokens, cacheWriteTokens int64) (CostBreakdown, bool) {
	rate, ok := s.LookupRate(model)
	if !ok {
		return CostBreakdown{}, false
	}
	inputRate := sanitizeCostRate(rate.InputCostPerToken)
	outputRate := sanitizeCostRate(rate.OutputCostPerToken)
	cacheWriteRate := sanitizeCostRate(rate.CacheWriteCostPerToken)
	cacheReadRate := effectiveCacheReadRate(rate)
	return CostBreakdown{
		InputUSD:      clampNonNegativeCost(float64(inputTokens) * inputRate),
		OutputUSD:     clampNonNegativeCost(float64(outputTokens) * outputRate),
		CacheReadUSD:  clampNonNegativeCost(float64(cacheReadTokens) * cacheReadRate),
		CacheWriteUSD: clampNonNegativeCost(float64(cacheWriteTokens) * cacheWriteRate),
	}, true
}

// ReconcileCostBreakdown scales a rate-derived breakdown to match actualCostUSD so that
// component costs sum strictly to the authoritative cost (e.g. for archived historical rates).
func ReconcileCostBreakdown(cb CostBreakdown, hasRate bool, actualCostUSD float64, costUnavailable bool) CostBreakdown {
	if !hasRate || costUnavailable || actualCostUSD <= 0 || math.IsNaN(actualCostUSD) || math.IsInf(actualCostUSD, 0) {
		return CostBreakdown{}
	}
	cb = sanitizeCostBreakdown(cb)
	base := cb.InputUSD + cb.OutputUSD + cb.CacheReadUSD + cb.CacheWriteUSD
	if base <= 0 || math.IsNaN(base) || math.IsInf(base, 0) {
		return CostBreakdown{}
	}
	if math.Abs(base-actualCostUSD) <= 1e-12 {
		return cb
	}
	componentCost := func(component float64) float64 {
		share := component / base
		if share <= 0 || math.IsNaN(share) || math.IsInf(share, 0) {
			return 0
		}
		if share > 1 {
			share = 1
		}
		return clampNonNegativeCost(actualCostUSD * share)
	}
	return CostBreakdown{
		InputUSD:      componentCost(cb.InputUSD),
		OutputUSD:     componentCost(cb.OutputUSD),
		CacheReadUSD:  componentCost(cb.CacheReadUSD),
		CacheWriteUSD: componentCost(cb.CacheWriteUSD),
	}
}

// CalculateCost computes the USD cost for the given token counts using the model's rate.
func (s *Service) CalculateCost(model string, inputTokens, outputTokens, cacheReadTokens, cacheWriteTokens int64) float64 {
	cost, _ := s.CalculateCostQuoted(model, inputTokens, outputTokens, cacheReadTokens, cacheWriteTokens)
	return cost
}

// CalculateCostQuoted computes the USD cost and reports whether a matching rate existed.
func (s *Service) CalculateCostQuoted(model string, inputTokens, outputTokens, cacheReadTokens, cacheWriteTokens int64) (float64, bool) {
	cb, ok := s.CalculateCostBreakdown(model, inputTokens, outputTokens, cacheReadTokens, cacheWriteTokens)
	if !ok {
		return 0, false
	}
	return clampNonNegativeCost(cb.InputUSD + cb.OutputUSD + cb.CacheReadUSD + cb.CacheWriteUSD), true
}

// CalculateCacheSavings estimates the USD saved by reading cacheReadTokens at cache-read rate vs full input rate.
func (s *Service) CalculateCacheSavings(model string, cacheReadTokens int64) float64 {
	if cacheReadTokens <= 0 {
		return 0
	}
	rate, ok := s.LookupRate(model)
	if !ok {
		return 0
	}
	diff := sanitizeCostRate(rate.InputCostPerToken) - effectiveCacheReadRate(rate)
	if diff <= 0 {
		return 0
	}
	return clampNonNegativeCost(float64(cacheReadTokens) * diff)
}

const (
	costUpdateBatchSize  = 2000
	costUpdateBatchYield = 10 * time.Millisecond
)

func (s *Service) updateModelCostsBatched(ctx context.Context, model string, inRate, outRate, cacheReadRate, cacheWriteRate float64, onlyZeroCost bool) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	inRate = sanitizeCostRate(inRate)
	outRate = sanitizeCostRate(outRate)
	cacheReadRate = sanitizeCostRate(cacheReadRate)
	cacheWriteRate = sanitizeCostRate(cacheWriteRate)
	whereClause := "model = {:model}"
	if onlyZeroCost {
		whereClause += ` AND cost_usd <= 0 AND (
			CAST(COALESCE(input_tokens, 0) AS REAL) * {:inRate} +
			CAST(COALESCE(output_tokens, 0) AS REAL) * {:outRate} +
			CAST(COALESCE(cache_read_tokens, 0) AS REAL) * {:cacheReadRate} +
			CAST(COALESCE(cache_write_tokens, 0) AS REAL) * {:cacheWriteRate}
		) > 0`
	}

	var totalAffected int
	var lastRowID int64
	type batchRow struct {
		RowID int64  `db:"rowid"`
		ID    string `db:"id"`
	}
	for {
		if ctx.Err() != nil {
			return totalAffected, ctx.Err()
		}
		var rows []batchRow
		selSQL := "SELECT rowid, id FROM usage_records WHERE " + whereClause
		selParams := dbx.Params{
			"model":          model,
			"inRate":         inRate,
			"outRate":        outRate,
			"cacheReadRate":  cacheReadRate,
			"cacheWriteRate": cacheWriteRate,
			"limit":          costUpdateBatchSize,
		}
		if onlyZeroCost {
			if lastRowID > 0 {
				selSQL += " AND rowid > {:last_rowid}"
				selParams["last_rowid"] = lastRowID
			}
			// The rowid cursor keeps the scan stable when another writer prices selected rows.
			selSQL += " ORDER BY rowid ASC LIMIT {:limit}"
		} else {
			if lastRowID > 0 {
				selSQL += " AND rowid > {:last_rowid}"
				selParams["last_rowid"] = lastRowID
			}
			// idx_usage_records_model stores (model, rowid) in ascending rowid order, avoiding temp B-tree sort.
			selSQL += " ORDER BY rowid ASC LIMIT {:limit}"
		}

		if err := s.app.DB().NewQuery(selSQL).WithContext(ctx).Bind(selParams).All(&rows); err != nil {
			return totalAffected, fmt.Errorf("select batch for model %s: %w", model, err)
		}
		if len(rows) == 0 {
			break
		}
		lastRowID = rows[len(rows)-1].RowID

		placeholders := make([]string, len(rows))
		updParams := dbx.Params{
			"inRate":         inRate,
			"outRate":        outRate,
			"cacheReadRate":  cacheReadRate,
			"cacheWriteRate": cacheWriteRate,
		}
		for i, r := range rows {
			k := fmt.Sprintf("id_%d", i)
			placeholders[i] = "{:" + k + "}"
			updParams[k] = r.ID
		}

		updateSQL := `
			UPDATE usage_records
			SET cost_usd = MAX(0.0,
				CAST(COALESCE(input_tokens, 0) AS REAL) * {:inRate} +
				CAST(COALESCE(output_tokens, 0) AS REAL) * {:outRate} +
				CAST(COALESCE(cache_read_tokens, 0) AS REAL) * {:cacheReadRate} +
				CAST(COALESCE(cache_write_tokens, 0) AS REAL) * {:cacheWriteRate}
			)
			WHERE id IN (` + strings.Join(placeholders, ", ") + `)
		`
		if onlyZeroCost {
			// Another writer may have priced a row since the batch was selected.
			updateSQL += " AND cost_usd <= 0"
		}
		res, err := s.app.DB().NewQuery(updateSQL).WithContext(ctx).Bind(updParams).Execute()
		if err != nil {
			return totalAffected, fmt.Errorf("update cost batch for model %s: %w", model, err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return totalAffected, fmt.Errorf("rows affected for model %s: %w", model, err)
		}
		totalAffected += int(affected)
		if len(rows) < costUpdateBatchSize {
			break
		}
		select {
		case <-ctx.Done():
			return totalAffected, ctx.Err()
		case <-time.After(costUpdateBatchYield):
		}
	}

	return totalAffected, nil
}

// BackfillZeroCosts recomputes cost_usd for stored usage_records that currently have cost_usd <= 0.
func (s *Service) BackfillZeroCosts() (int, error) {
	return s.backfillZeroCosts(nil, true)
}

func (s *Service) backfillZeroCosts(ctx context.Context, notify bool) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	var models []string
	if err := s.app.DB().
		NewQuery("SELECT DISTINCT model FROM usage_records WHERE cost_usd <= 0").
		WithContext(ctx).
		Column(&models); err != nil {
		return 0, fmt.Errorf("query zero-cost models: %w", err)
	}
	if len(models) == 0 {
		return 0, nil
	}

	updated := 0
	for _, model := range models {
		if ctx.Err() != nil {
			return updated, ctx.Err()
		}
		rate, ok := s.LookupRate(model)
		if !ok {
			continue
		}
		cacheReadRate := effectiveCacheReadRate(rate)
		if sanitizeCostRate(rate.InputCostPerToken) <= 0 &&
			sanitizeCostRate(rate.OutputCostPerToken) <= 0 &&
			cacheReadRate <= 0 &&
			sanitizeCostRate(rate.CacheWriteCostPerToken) <= 0 {
			continue
		}
		affected, err := s.updateModelCostsBatched(ctx, model, rate.InputCostPerToken, rate.OutputCostPerToken, cacheReadRate, rate.CacheWriteCostPerToken, true)
		if err != nil {
			log.Printf("[pricing] backfill cost_usd for model %s failed: %v", model, err)
			return updated, err
		}
		updated += affected
	}
	if updated > 0 && notify {
		s.notifyPricingChanged()
	}
	return updated, nil
}

func (s *Service) resolveRecalculateTargetsBatch(ctx context.Context, models []string) ([]string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if len(models) == 0 {
		return nil, nil
	}
	type modelRow struct {
		Model string `db:"model"`
	}
	var distinctRows []modelRow
	if err := s.app.DB().NewQuery(`SELECT DISTINCT model FROM usage_records WHERE model != ''`).WithContext(ctx).All(&distinctRows); err != nil {
		return nil, fmt.Errorf("query usage models for recalculation: %w", err)
	}
	if len(distinctRows) == 0 {
		return nil, nil
	}

	exactSet := make(map[string]struct{}, len(models))
	normSet := make(map[string]struct{}, len(models))
	for _, m := range models {
		trimmed := strings.TrimSpace(m)
		if trimmed == "" {
			continue
		}
		exactSet[trimmed] = struct{}{}
		if norm := stripProviderPrefix(strings.ToLower(trimmed)); norm != "" {
			normSet[norm] = struct{}{}
		}
	}

	targets := make([]string, 0, len(distinctRows))
	seen := make(map[string]struct{}, len(distinctRows))
	for _, row := range distinctRows {
		if _, dup := seen[row.Model]; dup {
			continue
		}
		if _, ok := exactSet[row.Model]; ok {
			seen[row.Model] = struct{}{}
			targets = append(targets, row.Model)
			continue
		}
		rowNorm := stripProviderPrefix(strings.ToLower(strings.TrimSpace(row.Model)))
		if _, ok := normSet[rowNorm]; ok {
			seen[row.Model] = struct{}{}
			targets = append(targets, row.Model)
			continue
		}
		if rate, ok := s.LookupRate(row.Model); ok {
			if _, ok := exactSet[rate.Model]; ok {
				seen[row.Model] = struct{}{}
				targets = append(targets, row.Model)
				continue
			}
			rateNorm := stripProviderPrefix(strings.ToLower(strings.TrimSpace(rate.Model)))
			if _, ok := normSet[rateNorm]; ok {
				seen[row.Model] = struct{}{}
				targets = append(targets, row.Model)
			}
		}
	}
	return targets, nil
}

func (s *Service) resolveRecalculateTargets(ctx context.Context, model string) ([]string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	type modelRow struct {
		Model string `db:"model"`
	}
	var distinctRows []modelRow
	if err := s.app.DB().NewQuery(`SELECT DISTINCT model FROM usage_records WHERE model != ''`).WithContext(ctx).All(&distinctRows); err != nil {
		return nil, fmt.Errorf("query usage models for recalculation: %w", err)
	}

	targetNorm := stripProviderPrefix(strings.ToLower(strings.TrimSpace(model)))
	targets := make([]string, 0, len(distinctRows)+1)
	seen := make(map[string]struct{})
	addTarget := func(m string) {
		if m == "" {
			return
		}
		if _, ok := seen[m]; !ok {
			seen[m] = struct{}{}
			targets = append(targets, m)
		}
	}
	addTarget(model)
	for _, row := range distinctRows {
		if row.Model == model {
			addTarget(row.Model)
			continue
		}
		rowNorm := stripProviderPrefix(strings.ToLower(strings.TrimSpace(row.Model)))
		if rate, ok := s.LookupRate(row.Model); ok && (rate.Model == model || (targetNorm != "" && stripProviderPrefix(strings.ToLower(strings.TrimSpace(rate.Model))) == targetNorm)) {
			addTarget(row.Model)
		} else if targetNorm != "" && rowNorm == targetNorm {
			addTarget(row.Model)
		}
	}
	return targets, nil
}

func (s *Service) recalculateTargetModels(ctx context.Context, targets []string) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var totalAffected int
	for _, targetModel := range targets {
		if ctx.Err() != nil {
			return totalAffected, ctx.Err()
		}
		var inRate, outRate, cacheReadRate, cacheWriteRate float64
		if rate, ok := s.LookupRate(targetModel); ok {
			inRate = rate.InputCostPerToken
			outRate = rate.OutputCostPerToken
			cacheReadRate = effectiveCacheReadRate(rate)
			cacheWriteRate = rate.CacheWriteCostPerToken
		}

		affected, err := s.updateModelCostsBatched(ctx, targetModel, inRate, outRate, cacheReadRate, cacheWriteRate, false)
		if err != nil {
			return totalAffected, fmt.Errorf("recalculate usage_records for model %s: %w", targetModel, err)
		}
		totalAffected += affected
	}
	return totalAffected, nil
}

// RecalculateModelCosts recomputes stored usage_records for a specific model (and any stored variants
// whose normalized pricing lookup resolves to that model, e.g. after a manual price override).
func (s *Service) RecalculateModelCosts(model string) (int, error) {
	return s.RecalculateModelCostsContext(context.Background(), model)
}

// RecalculateModelCostsContext is the context-aware variant of RecalculateModelCosts.
func (s *Service) RecalculateModelCostsContext(ctx context.Context, model string) (int, error) {
	targets, err := s.resolveRecalculateTargets(ctx, model)
	if err != nil {
		return 0, err
	}
	return s.recalculateTargetModels(ctx, targets)
}
