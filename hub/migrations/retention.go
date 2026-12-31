package migrations

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/TJRedwolf/tokenpulse/hub/pricing"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

const (
	retentionBatchSize     = 1000
	retentionBatchYield    = 10 * time.Millisecond
	retentionCheckInterval = 6 * time.Hour
	retentionTimeLayout    = "2006-01-02 15:04:05.000Z"
	retentionPricingKey    = "tokenpulse.retention.pricing"
	retentionPriceAttempts = 3
)

var errRetentionPricesChanged = errors.New("model prices changed during retention")

var retentionLoopState struct {
	sync.Mutex
	running map[core.App]chan struct{}
}

// RetentionDays returns the configured raw usage_records retention window in days (0 disables pruning).
func RetentionDays() int {
	raw := strings.TrimSpace(os.Getenv("TOKENPULSE_RETENTION_DAYS"))
	if raw == "" {
		return 0
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

// StartRetentionLoop launches a background job that prunes expired raw usage_records
// while preserving usage_hourly_rollups summaries whenever TOKENPULSE_RETENTION_DAYS > 0.
// The Hub supplies its pricing service to avoid registering duplicate catalog hooks.
// The first caller's context controls the loop. Repeated calls for the same app
// wait for that same loop to exit.
func StartRetentionLoop(ctx context.Context, app core.App, prices ...*pricing.Service) func() {
	retentionLoopState.Lock()
	if retentionLoopState.running == nil {
		retentionLoopState.running = make(map[core.App]chan struct{})
	}
	if done, exists := retentionLoopState.running[app]; exists {
		retentionLoopState.Unlock()
		return func() { <-done }
	}
	days := RetentionDays()
	if days <= 0 || app == nil || ctx == nil || ctx.Err() != nil {
		retentionLoopState.Unlock()
		return func() {}
	}
	done := make(chan struct{})
	retentionLoopState.running[app] = done
	retentionLoopState.Unlock()

	if len(prices) > 0 && prices[0] != nil {
		app.Store().Set(retentionPricingKey, prices[0])
	}
	go func() {
		defer func() {
			retentionLoopState.Lock()
			delete(retentionLoopState.running, app)
			close(done)
			retentionLoopState.Unlock()
		}()
		runOnce := func() {
			pruned, err := PruneExpiredUsageRecords(ctx, app, days)
			if err != nil && ctx.Err() == nil {
				app.Logger().Warn("retention prune failed", "error", err)
				return
			}
			if pruned > 0 {
				app.Logger().Info("pruned expired raw usage records", "deleted", pruned, "retention_days", days)
			}
		}
		// Delay initial prune briefly after startup.
		initTimer := time.NewTimer(1 * time.Minute)
		select {
		case <-ctx.Done():
			initTimer.Stop()
			return
		case <-initTimer.C:
			runOnce()
		}

		ticker := time.NewTicker(retentionCheckInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				runOnce()
			}
		}
	}()
	return func() { <-done }
}

type retentionRecord struct {
	ID               string  `db:"id"`
	RecordedAt       string  `db:"recorded_at"`
	Model            string  `db:"model"`
	CostUSD          float64 `db:"cost_usd"`
	InputTokens      int64   `db:"input_tokens"`
	OutputTokens     int64   `db:"output_tokens"`
	CacheReadTokens  int64   `db:"cache_read_tokens"`
	CacheWriteTokens int64   `db:"cache_write_tokens"`
}

// Pricing creates this table lazily and commits markers with the new rates.
// A single marker can affect aliases and variants of multiple usage models.
// Check the whole queue in the pruning transaction, even for paid rows.
func retentionPricingPending(ctx context.Context, txApp core.App) (bool, error) {
	var exists, pending bool
	err := txApp.DB().NewQuery(`SELECT EXISTS(SELECT 1 FROM sqlite_schema
		WHERE type = 'table' AND name = 'pricing_pending_recalculations')`).WithContext(ctx).Row(&exists)
	if err != nil || !exists {
		return false, err
	}
	err = txApp.DB().NewQuery(`SELECT EXISTS(SELECT 1 FROM pricing_pending_recalculations)`).WithContext(ctx).Row(&pending)
	return pending, err
}

type retentionPriceState struct {
	version int64
	catalog string
}

// Read the entire catalog (including aliases) and its revision in one SQLite snapshot.
// The revision also detects a temporary free override removed before we take the write lock.
func retentionPriceSnapshot(ctx context.Context, app core.App) (retentionPriceState, error) {
	var snapshot retentionPriceState
	err := app.DB().NewQuery(`SELECT version, (SELECT json_group_array(json_array(
		id, model, input_cost_per_token, output_cost_per_token, cache_read_cost_per_token,
		cache_read_price_set, cache_write_cost_per_token, is_override, updated_at
	) ORDER BY model) FROM model_prices) FROM model_prices_version WHERE id = 1`).
		WithContext(ctx).Row(&snapshot.version, &snapshot.catalog)
	return snapshot, err
}

func loadRetentionPrices(ctx context.Context, app core.App) (*pricing.Service, retentionPriceState, error) {
	snapshot, err := retentionPriceSnapshot(ctx, app)
	if err != nil {
		return nil, snapshot, err
	}
	// Standalone pruning has no loop to supply the Hub service. Cache the
	// local reader per app so its price hooks are installed only once.
	prices, _ := app.Store().GetOrSet(retentionPricingKey, func() any {
		return pricing.NewService(app)
	}).(*pricing.Service)
	if prices == nil {
		return nil, snapshot, errors.New("retention pricing is unavailable")
	}
	if err := prices.LoadFromDB(); err != nil {
		return nil, snapshot, err
	}
	return prices, snapshot, nil
}

// Only the selected rows still present and still at zero cost can contribute.
// The rollup already contains their usage and cost, including any late arrivals.
func addArchivedPricing(ctx context.Context, app core.App, column string, ids []string, params dbx.Params) error {
	if len(ids) == 0 {
		return nil
	}
	query := `UPDATE usage_hourly_rollups AS h SET ` + column + ` = MIN(9223372036854775807, h.` + column + ` + d.tokens)
		FROM (
			SELECT substr(recorded_at, 1, 13) || ':00:00Z' AS bucket_hour, device, owner, tool, model,
				SUM(input_tokens + output_tokens + cache_read_tokens + cache_write_tokens) AS tokens
			FROM usage_records WHERE cost_usd = 0 AND recorded_at < {:cutoff} AND id IN (` + strings.Join(ids, ", ") + `)
			GROUP BY bucket_hour, device, owner, tool, model
		) AS d
		WHERE h.bucket_hour = d.bucket_hour AND h.device = d.device AND h.owner = d.owner
			AND h.tool = d.tool AND h.model = d.model`
	_, err := app.DB().NewQuery(query).WithContext(ctx).Bind(params).Execute()
	return err
}

// PruneExpiredUsageRecords deletes raw usage_records older than retentionDays in bounded batches.
// Only price provenance changes on the rollups, never their amounts or usage totals.
// Pending price recalculations defer the remaining batches until the next run.
func PruneExpiredUsageRecords(ctx context.Context, app core.App, retentionDays int) (int64, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if retentionDays <= 0 || app == nil {
		return 0, nil
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -retentionDays).Format(retentionTimeLayout)

	var prices *pricing.Service
	var snapshot retentionPriceState
	var afterTime, afterID string
	var priceRetries int
	var totalDeleted int64
	for {
		if ctx.Err() != nil {
			return totalDeleted, ctx.Err()
		}
		var batch []retentionRecord
		if err := app.DB().
			NewQuery(`SELECT id, recorded_at, model, cost_usd, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens
				FROM usage_records WHERE recorded_at < {:cutoff} AND (recorded_at, id) > ({:afterTime}, {:afterID})
				ORDER BY recorded_at, id LIMIT {:limit}`).
			WithContext(ctx).
			Bind(dbx.Params{"cutoff": cutoff, "afterTime": afterTime, "afterID": afterID, "limit": retentionBatchSize}).
			All(&batch); err != nil {
			return totalDeleted, fmt.Errorf("select expired usage_records: %w", err)
		}
		if len(batch) == 0 {
			break
		}

		placeholders := make([]string, 0, len(batch))
		params := make(dbx.Params, len(batch)+1)
		var paid, unpriced, free []string
		for i, row := range batch {
			key := fmt.Sprintf("id_%d", i)
			placeholder := "{:" + key + "}"
			if row.CostUSD > 0 {
				paid = append(paid, placeholder)
			} else if row.InputTokens+row.OutputTokens+row.CacheReadTokens+row.CacheWriteTokens > 0 {
				// A lookup may refresh the catalog from SQLite. Resolve it before taking the write lock.
				if prices == nil {
					var err error
					prices, snapshot, err = loadRetentionPrices(ctx, app)
					if err != nil {
						return totalDeleted, fmt.Errorf("load retention prices: %w", err)
					}
				}
				cost, quoted := prices.CalculateCostQuoted(row.Model, row.InputTokens, row.OutputTokens, row.CacheReadTokens, row.CacheWriteTokens)
				if !quoted {
					unpriced = append(unpriced, placeholder)
				} else if cost == 0 {
					free = append(free, placeholder)
				} else {
					// Startup backfill still needs the raw row to adjust its hourly cost.
					continue
				}
			}
			placeholders = append(placeholders, placeholder)
			params[key] = row.ID
		}
		params["cutoff"] = cutoff
		filter := " WHERE recorded_at < {:cutoff} AND id IN (" + strings.Join(placeholders, ", ") + ")"
		// A paid row that became zero needs a fresh quote before it can be deleted.
		if len(paid) == len(placeholders) {
			filter += " AND cost_usd > 0"
		} else if len(paid) > 0 {
			filter += " AND (cost_usd > 0 OR id NOT IN (" + strings.Join(paid, ", ") + "))"
		}
		var affected int64
		var pending bool
		if err := app.RunInTransaction(func(txApp core.App) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			var err error
			pending, err = retentionPricingPending(ctx, txApp)
			if err != nil {
				return fmt.Errorf("check pending price recalculations: %w", err)
			}
			if pending {
				return nil
			}
			// A zero amount cannot tell us whether a free quote appeared or disappeared.
			if len(unpriced)+len(free) > 0 || len(placeholders) < len(batch) {
				current, err := retentionPriceSnapshot(ctx, txApp)
				if err != nil {
					return fmt.Errorf("verify retention prices: %w", err)
				}
				if current != snapshot {
					return errRetentionPricesChanged
				}
			}
			if len(placeholders) == 0 {
				return nil
			}
			if _, err := txApp.DB().NewQuery(`INSERT INTO usage_archived_keys (device, dedup_key)
				SELECT device, dedup_key FROM usage_records` + filter + ` ON CONFLICT(device, dedup_key) DO NOTHING`).
				WithContext(ctx).Bind(params).Execute(); err != nil {
				return fmt.Errorf("archive dedup keys: %w", err)
			}
			if err := addArchivedPricing(ctx, txApp, "archived_unpriced_tokens", unpriced, params); err != nil {
				return fmt.Errorf("archive unpriced tokens: %w", err)
			}
			if err := addArchivedPricing(ctx, txApp, "archived_free_tokens", free, params); err != nil {
				return fmt.Errorf("archive free tokens: %w", err)
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			result, err := txApp.DB().NewQuery("DELETE FROM usage_records" + filter).WithContext(ctx).Bind(params).Execute()
			if err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			affected, err = result.RowsAffected()
			if err == nil && affected != int64(len(placeholders)) {
				return errRetentionPricesChanged
			}
			return err
		}); err != nil {
			if errors.Is(err, errRetentionPricesChanged) && priceRetries+1 < retentionPriceAttempts {
				priceRetries++
				prices = nil
				continue
			}
			return totalDeleted, fmt.Errorf("prune expired usage_records batch: %w", err)
		}
		if pending {
			break
		}
		priceRetries = 0
		totalDeleted += affected
		// Advance past deferred rows only after a successful batch. Retries re-read the same page.
		last := batch[len(batch)-1]
		afterTime, afterID = last.RecordedAt, last.ID
		if err := ctx.Err(); err != nil {
			return totalDeleted, err
		}
		if len(batch) < retentionBatchSize {
			break
		}
		select {
		case <-ctx.Done():
			return totalDeleted, ctx.Err()
		case <-time.After(retentionBatchYield):
		}
	}

	if totalDeleted > 0 {
		if err := ctx.Err(); err != nil {
			return totalDeleted, err
		}
		_, _ = app.DB().NewQuery("PRAGMA optimize;").WithContext(ctx).Execute()
	}
	if err := ctx.Err(); err != nil {
		return totalDeleted, err
	}
	return totalDeleted, nil
}
