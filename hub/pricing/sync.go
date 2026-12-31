package pricing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

type litellmEntry struct {
	InputCostPerToken           float64  `json:"input_cost_per_token"`
	OutputCostPerToken          float64  `json:"output_cost_per_token"`
	CacheReadInputTokenCost     *float64 `json:"cache_read_input_token_cost"`
	CacheCreationInputTokenCost float64  `json:"cache_creation_input_token_cost"`
	Mode                        string   `json:"mode"`
}

const (
	syncTxBatchSize           = 250
	maxCostPerTokenUSD        = 1.0
	pendingRecalculationTable = "pricing_pending_recalculations"
)

func isValidCost(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 && v <= maxCostPerTokenUSD
}

func isValidModelName(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > protocol.MaxModelLen {
		return false
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// SyncFromLiteLLM fetches model pricing from LiteLLM and upserts non-overridden records.
func (s *Service) SyncFromLiteLLM(ctx context.Context) (int, error) {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	updated, _, err := s.syncFromLiteLLM(ctx)
	if updated > 0 {
		s.notifyPricingChanged()
	}
	return updated, err
}

// SyncAndRecalculate fetches LiteLLM pricing, recalculates retained usage_records whose model
// pricing was added or updated in this sync, and backfills any remaining zero-cost records.
func (s *Service) SyncAndRecalculate(ctx context.Context) (int, int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	synced, changedModels, syncErr := s.syncFromLiteLLM(ctx)
	if ctx.Err() != nil {
		return synced, 0, errors.Join(syncErr, ctx.Err())
	}
	recalculated, recalcErr := s.resumePendingRecalculations(ctx, changedModels)
	var fillErr error
	if ctx.Err() == nil {
		filled, err := s.backfillZeroCosts(ctx, false)
		recalculated += filled
		fillErr = err
	}
	if synced > 0 || recalculated > 0 {
		s.notifyPricingChanged()
	}
	return synced, recalculated, errors.Join(syncErr, recalcErr, fillErr, ctx.Err())
}

func (s *Service) syncFromLiteLLM(ctx context.Context) (int, []string, error) {
	s.mu.RLock()
	sourceURL := s.sourceURL
	etag := s.etag
	httpClient := s.httpClient
	s.mu.RUnlock()
	if err := s.ensurePendingRecalculationTable(); err != nil {
		return 0, nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, sourceURL, nil)
	if err != nil {
		return 0, nil, fmt.Errorf("build litellm request: %w", err)
	}
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("fetch litellm prices: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified {
		return 0, nil, nil
	}
	if resp.StatusCode != http.StatusOK {
		return 0, nil, fmt.Errorf("litellm returned status %d", resp.StatusCode)
	}
	respETag := strings.TrimSpace(resp.Header.Get("ETag"))

	limit := s.maxBodyBytes
	if limit <= 0 {
		limit = maxLiteLLMBodyBytes
	}
	lr := &io.LimitedReader{R: resp.Body, N: limit + 1}
	var raw map[string]litellmEntry
	decoder := json.NewDecoder(lr)
	if err := decoder.Decode(&raw); err != nil {
		if lr.N == 0 {
			return 0, nil, fmt.Errorf("litellm response exceeds %d bytes limit", limit)
		}
		return 0, nil, fmt.Errorf("decode litellm json: %w", err)
	}
	if lr.N == 0 {
		return 0, nil, fmt.Errorf("litellm response exceeds %d bytes limit", limit)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return 0, nil, errors.New("decode litellm json: trailing JSON data")
		}
		return 0, nil, fmt.Errorf("decode trailing litellm json: %w", err)
	}

	col, err := s.app.FindCollectionByNameOrId("model_prices")
	if err != nil {
		return 0, nil, fmt.Errorf("find model_prices collection: %w", err)
	}

	// Build a lookup of existing records and compute diffs outside the SQLite write lock.
	s.mu.RLock()
	syncStartRevision := s.modelPricesRevision
	staleBeforeSync := s.dbRatesStale
	s.mu.RUnlock()
	existingRecords, err := s.app.FindAllRecords("model_prices")
	if err != nil {
		return 0, nil, fmt.Errorf("list existing model_prices: %w", err)
	}
	existingByModel := make(map[string]*core.Record, len(existingRecords))
	for _, rec := range existingRecords {
		existingByModel[strings.TrimSpace(rec.GetString("model"))] = rec
	}

	now := time.Now().UTC()
	syncedRates := make(map[string]ModelRate, len(raw))
	toSave := make([]*core.Record, 0)
	for rawModelName, entry := range raw {
		modelName := strings.TrimSpace(rawModelName)
		if !isValidModelName(modelName) || modelName == "sample_spec" {
			continue
		}
		if entry.Mode != "" && entry.Mode != "chat" && entry.Mode != "completion" && entry.Mode != "responses" {
			continue
		}
		var cacheRead float64
		if entry.CacheReadInputTokenCost != nil {
			cacheRead = *entry.CacheReadInputTokenCost
		}
		if !isValidCost(entry.InputCostPerToken) ||
			!isValidCost(entry.OutputCostPerToken) ||
			!isValidCost(cacheRead) ||
			!isValidCost(entry.CacheCreationInputTokenCost) {
			continue
		}
		if entry.InputCostPerToken <= 0 && entry.OutputCostPerToken <= 0 {
			continue
		}

		rec, exists := existingByModel[modelName]
		if exists && rec.GetBool("is_override") {
			continue
		}
		if exists &&
			rec.GetString("source") == "litellm" &&
			rec.GetFloat("input_cost_per_token") == entry.InputCostPerToken &&
			rec.GetFloat("output_cost_per_token") == entry.OutputCostPerToken &&
			rec.GetFloat("cache_read_cost_per_token") == cacheRead &&
			rec.GetBool("cache_read_price_set") == (entry.CacheReadInputTokenCost != nil) &&
			rec.GetFloat("cache_write_cost_per_token") == entry.CacheCreationInputTokenCost {
			syncedRates[modelName] = recordToRate(rec)
			continue
		}
		if !exists {
			rec = core.NewRecord(col)
		}
		rec.Set("model", modelName)

		rec.Set("input_cost_per_token", entry.InputCostPerToken)
		rec.Set("output_cost_per_token", entry.OutputCostPerToken)
		rec.Set("cache_read_cost_per_token", cacheRead)
		rec.Set("cache_read_price_set", entry.CacheReadInputTokenCost != nil)
		rec.Set("cache_write_cost_per_token", entry.CacheCreationInputTokenCost)
		rec.Set("source", "litellm")
		rec.Set("is_override", false)
		rec.Set("updated_at", now)
		toSave = append(toSave, rec)
	}

	updated := 0
	changedModels := make([]string, 0, len(toSave))
	syncVersion := ""
	if len(toSave) > 0 {
		syncVersion = s.nextPendingVersion()
	}
	for start := 0; start < len(toSave); start += syncTxBatchSize {
		end := start + syncTxBatchSize
		if end > len(toSave) {
			end = len(toSave)
		}
		chunk := toSave[start:end]
		names := make([]any, len(chunk))
		for i, rec := range chunk {
			names[i] = rec.GetString("model")
		}
		saved := make([]*core.Record, 0, len(chunk))
		err = s.app.RunInTransaction(func(txApp core.App) error {
			// An override may have been created or enabled since the initial snapshot.
			// Check all candidates together on the same writer connection as Save.
			var overrides []string
			if err := txApp.DB().Select("model").From("model_prices").Where(dbx.In("model", names...)).
				AndWhere(dbx.HashExp{"is_override": true}).Column(&overrides); err != nil {
				return fmt.Errorf("check model price overrides: %w", err)
			}
			for _, rec := range chunk {
				if slices.Contains(overrides, rec.GetString("model")) {
					continue
				}
				if err := txApp.Save(rec); err != nil {
					modelName := rec.GetString("model")
					log.Printf("[pricing] save synced price for %s failed: %v", modelName, err)
					return fmt.Errorf("save synced price for %s: %w", modelName, err)
				}
				if err := markPendingRecalculation(txApp, rec.GetString("model"), syncVersion); err != nil {
					return err
				}
				saved = append(saved, rec)
			}
			return nil
		})
		if err != nil {
			return updated, changedModels, err
		}
		for _, rec := range saved {
			modelName := rec.GetString("model")
			syncedRates[modelName] = recordToRate(rec)
			changedModels = append(changedModels, modelName)
			updated++
		}
		if end < len(toSave) {
			select {
			case <-ctx.Done():
				return updated, changedModels, ctx.Err()
			case <-time.After(5 * time.Millisecond):
			}
		}
	}

	s.mu.Lock()
	// Each committed save bumps the revision once. A concurrent edit may have
	// invalidated the ETag or refreshed the cache while the chunks were running.
	if s.modelPricesRevision == syncStartRevision+uint64(updated) {
		if respETag != "" {
			s.etag = respETag
		}
		for k, v := range syncedRates {
			if cur, ok := s.rates[k]; ok && cur.IsOverride {
				continue
			}
			s.rates[k] = v
		}
		s.rebuildIndexLocked()
		s.dbRatesStale = staleBeforeSync
	} else {
		s.dbRatesStale = true
	}
	s.mu.Unlock()

	return updated, changedModels, nil
}

func (s *Service) ensurePendingRecalculationTable() error {
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	if s.app == nil {
		return errors.New("pricing app is not configured")
	}
	_, err := s.app.DB().NewQuery("CREATE TABLE IF NOT EXISTS " + pendingRecalculationTable + " (model TEXT PRIMARY KEY NOT NULL, version TEXT NOT NULL DEFAULT '')").Execute()
	if err != nil {
		return fmt.Errorf("ensure pending recalculation table: %w", err)
	}
	type columnInfo struct {
		Name string `db:"name"`
	}
	var columns []columnInfo
	if err := s.app.DB().NewQuery("PRAGMA table_info(" + pendingRecalculationTable + ")").All(&columns); err != nil {
		return fmt.Errorf("inspect pending recalculation table: %w", err)
	}
	for _, column := range columns {
		if column.Name == "version" {
			return nil
		}
	}
	if _, err := s.app.DB().NewQuery("ALTER TABLE " + pendingRecalculationTable + " ADD COLUMN version TEXT NOT NULL DEFAULT ''").Execute(); err != nil {
		return fmt.Errorf("add pending recalculation version: %w", err)
	}
	return nil
}

type pendingRecalculation struct {
	Model   string `db:"model"`
	Version string `db:"version"`
}

func (s *Service) nextPendingVersion() string {
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	s.pendingVersion = max(s.pendingVersion+1, time.Now().UTC().UnixNano())
	return fmt.Sprintf("%d", s.pendingVersion)
}

func markPendingRecalculation(tx core.App, model, version string) error {
	if _, err := tx.DB().NewQuery(
		"INSERT INTO " + pendingRecalculationTable + " (model, version) VALUES ({:model}, {:version}) ON CONFLICT(model) DO UPDATE SET version = excluded.version",
	).Bind(dbx.Params{"model": model, "version": version}).Execute(); err != nil {
		return fmt.Errorf("mark pending recalculation for %s: %w", model, err)
	}
	return nil
}

// pendingReset recovers the deleted model and its pre-reset variants as one job.
func pendingReset(tx core.App, model string) ([]pendingRecalculation, error) {
	var pending []pendingRecalculation
	if err := tx.DB().NewQuery("SELECT model, version FROM " + pendingRecalculationTable +
		" WHERE version = (SELECT version FROM " + pendingRecalculationTable + " WHERE model = {:model} AND version != '')").
		Bind(dbx.Params{"model": model}).All(&pending); err != nil {
		return nil, fmt.Errorf("load pending reset: %w", err)
	}
	if len(pending) == 0 {
		return nil, errors.New("model price not found")
	}
	return pending, nil
}

func (s *Service) resumePendingRecalculations(ctx context.Context, changed []string) (int, error) {
	pending, loadErr := s.pendingRecalculationModels(ctx)
	// A restarted service may only have fallbacks, even after a 304 or a
	// manifest that omitted overrides. Resolve durable work against the DB.
	if len(pending) > 0 {
		if err := s.LoadFromDB(); err != nil {
			return 0, err
		}
	}
	n, err := s.recalculateAndClear(ctx, changed, pending)
	return n, errors.Join(loadErr, err)
}

func (s *Service) recalculateAndClear(ctx context.Context, changed []string, pending []pendingRecalculation) (int, error) {
	models := make([]string, 0, len(pending))
	for _, marker := range pending {
		models = append(models, marker.Model)
	}
	targets, err := s.resolveRecalculateTargetsBatch(ctx, mergeModelNames(changed, models...))
	if err != nil {
		return 0, err
	}
	n, err := s.recalculateTargetModels(ctx, targets)
	if err != nil {
		return n, err
	}
	return n, s.clearPendingRecalculations(ctx, pending)
}

func (s *Service) pendingRecalculationModels(ctx context.Context) ([]pendingRecalculation, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var models []pendingRecalculation
	if err := s.app.DB().NewQuery("SELECT model, version FROM " + pendingRecalculationTable + " ORDER BY model").WithContext(ctx).All(&models); err != nil {
		return nil, fmt.Errorf("load pending recalculations: %w", err)
	}
	return models, nil
}

func (s *Service) clearPendingRecalculations(ctx context.Context, markers []pendingRecalculation) error {
	if len(markers) == 0 {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	for start := 0; start < len(markers); start += syncTxBatchSize {
		end := start + syncTxBatchSize
		if end > len(markers) {
			end = len(markers)
		}
		chunk := markers[start:end]
		places := make([]string, len(chunk))
		params := dbx.Params{}
		for i, marker := range chunk {
			mk := fmt.Sprintf("model_%d", i)
			vk := fmt.Sprintf("version_%d", i)
			places[i] = "(model = {:" + mk + "} AND version = {:" + vk + "})"
			params[mk] = strings.TrimSpace(marker.Model)
			params[vk] = marker.Version
		}
		if _, err := s.app.DB().NewQuery("DELETE FROM " + pendingRecalculationTable + " WHERE " + strings.Join(places, " OR ")).WithContext(ctx).Bind(params).Execute(); err != nil {
			return fmt.Errorf("clear pending recalculations: %w", err)
		}
	}
	return nil
}

func mergeModelNames(models []string, more ...string) []string {
	seen := make(map[string]struct{}, len(models)+len(more))
	result := make([]string, 0, len(models)+len(more))
	for _, model := range append(models, more...) {
		model = strings.TrimSpace(model)
		if model == "" {
			continue
		}
		if _, ok := seen[model]; ok {
			continue
		}
		seen[model] = struct{}{}
		result = append(result, model)
	}
	return result
}

// WaitSyncLoop blocks until any background goroutine started by StartSyncLoop exits.
func (s *Service) WaitSyncLoop() {
	s.loopWG.Wait()
}

// StartSyncLoop seeds defaults, loads DB rates, and runs non-blocking backfill and LiteLLM sync on startup and every 24h.
func (s *Service) StartSyncLoop(ctx context.Context) {
	if err := s.SeedDefaults(); err != nil {
		log.Printf("[pricing] seed defaults failed: %v", err)
	}
	if err := s.LoadFromDB(); err != nil {
		log.Printf("[pricing] load from db failed: %v", err)
	}

	s.loopWG.Add(1)
	go func() {
		defer s.loopWG.Done()
		if ctx.Err() != nil {
			return
		}
		if filled, err := s.backfillZeroCosts(ctx, true); err != nil {
			if ctx.Err() == nil {
				log.Printf("[pricing] initial backfill failed: %v", err)
			}
		} else if filled > 0 {
			log.Printf("[pricing] backfilled cost_usd for %d usage records", filled)
		}

		syncOnce := func() bool {
			if ctx.Err() != nil {
				return false
			}
			syncCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			if count, updated, err := s.SyncAndRecalculate(syncCtx); err != nil {
				if ctx.Err() == nil {
					log.Printf("[pricing] litellm sync skipped/offline: %v", err)
				}
				return false
			} else {
				log.Printf("[pricing] synced %d model prices from LiteLLM", count)
				if updated > 0 {
					log.Printf("[pricing] post-sync recalculated cost_usd for %d usage records", updated)
				}
				return true
			}
		}

		if !s.syncEnabled {
			// Opting out of upstream requests must not disable local crash recovery.
			if err := s.ensurePendingRecalculationTable(); err != nil {
				log.Printf("[pricing] prepare local recalculation failed: %v", err)
			} else if n, err := s.resumePendingRecalculations(ctx, nil); err != nil {
				log.Printf("[pricing] local recalculation failed: %v", err)
			} else if n > 0 {
				s.notifyPricingChanged()
			}
			return
		}

		nextInterval := 24 * time.Hour
		if !syncOnce() {
			nextInterval = 30 * time.Minute
		}

		timer := time.NewTimer(nextInterval)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				if syncOnce() {
					timer.Reset(24 * time.Hour)
				} else {
					timer.Reset(30 * time.Minute)
				}
			}
		}
	}()
}
