package migrations

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

const (
	retentionBatchSize     = 1000
	retentionBatchYield    = 10 * time.Millisecond
	retentionCheckInterval = 6 * time.Hour
	retentionTimeLayout    = "2006-01-02 15:04:05.000Z"
)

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
// The first caller's context controls the loop. Repeated calls for the same app
// wait for that same loop to exit.
func StartRetentionLoop(ctx context.Context, app core.App) func() {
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

// PruneExpiredUsageRecords deletes raw usage_records older than retentionDays in bounded batches
// so SQLite write locks remain short. Pre-aggregated usage_hourly_rollups rows are kept intact.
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

	var totalDeleted int64
	for {
		if ctx.Err() != nil {
			return totalDeleted, ctx.Err()
		}
		var ids []string
		if err := app.DB().
			NewQuery("SELECT id FROM usage_records WHERE recorded_at < {:cutoff} ORDER BY recorded_at, id LIMIT {:limit}").
			WithContext(ctx).
			Bind(dbx.Params{"cutoff": cutoff, "limit": retentionBatchSize}).
			Column(&ids); err != nil {
			return totalDeleted, fmt.Errorf("select expired usage_records: %w", err)
		}
		if len(ids) == 0 {
			break
		}

		placeholders := make([]string, len(ids))
		params := make(dbx.Params, len(ids))
		for i, id := range ids {
			key := fmt.Sprintf("id_%d", i)
			placeholders[i] = "{:" + key + "}"
			params[key] = id
		}
		params["cutoff"] = cutoff
		filter := " WHERE recorded_at < {:cutoff} AND id IN (" + strings.Join(placeholders, ", ") + ")"
		var affected int64
		if err := app.RunInTransaction(func(txApp core.App) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if _, err := txApp.DB().NewQuery(`INSERT INTO usage_archived_keys (device, dedup_key)
				SELECT device, dedup_key FROM usage_records` + filter + ` ON CONFLICT(device, dedup_key) DO NOTHING`).
				WithContext(ctx).Bind(params).Execute(); err != nil {
				return fmt.Errorf("archive dedup keys: %w", err)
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
			return err
		}); err != nil {
			return totalDeleted, fmt.Errorf("prune expired usage_records batch: %w", err)
		}
		totalDeleted += affected
		if err := ctx.Err(); err != nil {
			return totalDeleted, err
		}
		if len(ids) < retentionBatchSize {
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
