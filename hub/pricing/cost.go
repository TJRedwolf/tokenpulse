package pricing

import (
	"context"
	"fmt"
	"log"
	"math"
	"strings"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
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

// bindCostRates also binds zero rates for a deleted price without a fallback.
func (s *Service) bindCostRates(model string, params dbx.Params) bool {
	rate, _ := s.LookupRate(model)
	in := sanitizeCostRate(rate.InputCostPerToken)
	out := sanitizeCostRate(rate.OutputCostPerToken)
	read := effectiveCacheReadRate(rate)
	write := sanitizeCostRate(rate.CacheWriteCostPerToken)
	params["inRate"], params["outRate"] = in, out
	params["cacheReadRate"], params["cacheWriteRate"] = read, write
	return in > 0 || out > 0 || read > 0 || write > 0
}

func (s *Service) updateModelCostsBatched(ctx context.Context, model string, onlyZeroCost bool, marker *pendingRecalculation) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	selParams := dbx.Params{"model": model, "limit": costUpdateBatchSize}
	whereClause := "model = {:model}"
	if onlyZeroCost {
		if !s.bindCostRates(model, selParams) {
			return 0, nil
		}
		whereClause += ` AND cost_usd <= 0 AND (
			CAST(COALESCE(input_tokens, 0) AS REAL) * {:inRate} +
			CAST(COALESCE(output_tokens, 0) AS REAL) * {:outRate} +
			CAST(COALESCE(cache_read_tokens, 0) AS REAL) * {:cacheReadRate} +
			CAST(COALESCE(cache_write_tokens, 0) AS REAL) * {:cacheWriteRate}
		) > 0`
	}

	var totalAffected int
	var lastRowID int64
	if marker != nil {
		lastRowID = marker.LastRowID
	}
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
		if lastRowID > 0 {
			selSQL += " AND rowid > {:last_rowid}"
			selParams["last_rowid"] = lastRowID
		}
		// The rowid cursor keeps the scan stable when another writer prices selected rows.
		selSQL += " ORDER BY rowid ASC LIMIT {:limit}"

		if err := s.app.DB().NewQuery(selSQL).WithContext(ctx).Bind(selParams).All(&rows); err != nil {
			return totalAffected, fmt.Errorf("select batch for model %s: %w", model, err)
		}
		if len(rows) == 0 {
			break
		}
		lastRowID = rows[len(rows)-1].RowID

		placeholders := make([]string, len(rows))
		updParams := make(dbx.Params, len(rows)+4)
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
		// A newer edit can finish while this job selects IDs or yields between
		// batches. Bind the current rates for each write, including old jobs.
		var affected int64
		err := s.RunPricedTransaction(ctx, s.app, func() {
			s.bindCostRates(model, updParams)
		}, func(tx core.App) error {
			res, err := tx.DB().NewQuery(updateSQL).WithContext(ctx).Bind(updParams).Execute()
			if err != nil {
				return err
			}
			affected, err = res.RowsAffected()
			if err == nil && marker != nil {
				// Commit the scan position with the costs. A stale worker must
				// neither advance a replacement job nor rewind another worker.
				_, err = tx.DB().NewQuery("UPDATE " + pendingRecalculationTable +
					" SET last_row_id = MAX(last_row_id, {:last}) WHERE model = {:model} AND version = {:version}").
					WithContext(ctx).Bind(dbx.Params{"model": model, "version": marker.Version, "last": lastRowID}).Execute()
			}
			return err
		})
		if err != nil {
			return totalAffected, fmt.Errorf("update cost batch for model %s: %w", model, err)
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
		affected, err := s.updateModelCostsBatched(ctx, model, true, nil)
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

type recalculationTarget struct {
	model, source string
}

func (s *Service) resolveRecalculateTargetsBatch(ctx context.Context, models []string) ([]recalculationTarget, error) {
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
	normalized := make(map[string]string, len(models))
	for _, m := range models {
		trimmed := strings.TrimSpace(m)
		if trimmed == "" {
			continue
		}
		exactSet[trimmed] = struct{}{}
		if norm := stripProviderPrefix(strings.ToLower(trimmed)); norm != "" {
			normalized[norm] = trimmed
		}
	}

	sourceFor := func(name string) string {
		if _, ok := exactSet[name]; ok {
			return name
		}
		return normalized[stripProviderPrefix(strings.ToLower(strings.TrimSpace(name)))]
	}
	targets := make([]recalculationTarget, 0, len(distinctRows))
	for _, row := range distinctRows {
		source := sourceFor(row.Model)
		// An exact pending name may just be a variant's old cursor. Prefer
		// the actual quote when it has a job, including after a restart.
		if rate, ok := s.LookupRate(row.Model); ok {
			if _, pending := exactSet[rate.Model]; pending {
				source = rate.Model
			} else if source == "" {
				source = sourceFor(rate.Model)
			}
		}
		if source != "" {
			targets = append(targets, recalculationTarget{model: row.Model, source: source})
		}
	}
	return targets, nil
}

// priorUsageModels runs before the price mutation on the same SQLite writer.
// Seek to the next distinct key in idx_usage_records_model instead of scanning
// every retained record while other writers wait.
func (s *Service) priorUsageModels(tx core.App, model string) ([]string, error) {
	var names []string
	if err := tx.DB().NewQuery(`WITH RECURSIVE names(model) AS (
		SELECT MIN(model) FROM usage_records WHERE model > ''
		UNION ALL
		SELECT (SELECT MIN(model) FROM usage_records WHERE model > names.model)
		FROM names WHERE names.model IS NOT NULL
	) SELECT model FROM names WHERE model IS NOT NULL`).Column(&names); err != nil {
		return nil, fmt.Errorf("query usage models before price change: %w", err)
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.dbRatesStale {
		return nil, errStalePriceIndex
	}
	models := []string{model}
	for _, name := range names {
		raw := strings.TrimSpace(name)
		if _, exact := s.rates[raw]; exact {
			continue // the changed model is already included, other exact matches cannot lose it
		}
		if rate, ok := s.lookupRateSlowLocked(raw); ok && rate.Model == model {
			models = append(models, raw)
		}
	}
	return models, nil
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

func (s *Service) recalculateTargetModels(ctx context.Context, targets []string, markers map[string]*pendingRecalculation) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var totalAffected int
	for _, targetModel := range targets {
		if ctx.Err() != nil {
			return totalAffected, ctx.Err()
		}
		affected, err := s.updateModelCostsBatched(ctx, targetModel, false, markers[targetModel])
		totalAffected += affected
		if err != nil {
			return totalAffected, fmt.Errorf("recalculate usage_records for model %s: %w", targetModel, err)
		}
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
	return s.recalculateTargetModels(ctx, targets, nil)
}
