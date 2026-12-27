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
	pending, pendingErr := s.pendingRecalculationModels(ctx)
	if pendingErr != nil {
		syncErr = errors.Join(syncErr, pendingErr)
	} else {
		models := make([]string, 0, len(pending))
		for _, marker := range pending {
			models = append(models, marker.Model)
		}
		changedModels = mergeModelNames(changedModels, models...)
	}
	if ctx.Err() != nil {
		return synced, 0, errors.Join(syncErr, ctx.Err())
	}
	recalculated := 0
	var recalcErr error
	if len(changedModels) > 0 {
		targets, err := s.resolveRecalculateTargetsBatch(ctx, changedModels)
		if err != nil {
			recalcErr = err
		} else if ctx.Err() != nil {
			recalcErr = ctx.Err()
		} else {
			if len(targets) > 0 {
				n, err := s.recalculateTargetModels(ctx, targets)
				recalculated += n
				if err != nil {
					recalcErr = err
				}
			}
			if recalcErr == nil {
				if err := s.clearPendingRecalculations(ctx, pending); err != nil {
					recalcErr = err
				}
			}
		}
	}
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

	s.mu.RLock()
	syncStartRevision := s.modelPricesRevision
	staleBeforeSync := s.dbRatesStale
	s.mu.RUnlock()

	updated := 0
	changedModels := make([]string, 0, len(toSave))
	syncVersion := ""
	if len(toSave) > 0 {
		s.pendingVersion++
		if now := time.Now().UTC().UnixNano(); now > s.pendingVersion {
			s.pendingVersion = now
		}
		syncVersion = fmt.Sprintf("%d", s.pendingVersion)
	}
	for start := 0; start < len(toSave); start += syncTxBatchSize {
		end := start + syncTxBatchSize
		if end > len(toSave) {
			end = len(toSave)
		}
		chunk := toSave[start:end]
		err = s.app.RunInTransaction(func(txApp core.App) error {
			for _, rec := range chunk {
				if err := txApp.Save(rec); err != nil {
					modelName := rec.GetString("model")
					log.Printf("[pricing] save synced price for %s failed: %v", modelName, err)
					return fmt.Errorf("save synced price for %s: %w", modelName, err)
				}
				if _, err := txApp.DB().NewQuery(
					"INSERT INTO " + pendingRecalculationTable + " (model, version) VALUES ({:model}, {:version}) ON CONFLICT(model) DO UPDATE SET version = excluded.version",
				).Bind(dbx.Params{"model": rec.GetString("model"), "version": syncVersion}).Execute(); err != nil {
					return fmt.Errorf("mark pending recalculation for %s: %w", rec.GetString("model"), err)
				}
			}
			return nil
		})
		if err != nil {
			return updated, changedModels, err
		}
		for _, rec := range chunk {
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
	// Each successful save bumps modelPricesRevision exactly once via the model_prices hook.
	// Clear the stale flag only when every bump came from this sync; any concurrent admin
	// create/update/delete adds another revision and must keep lazy DB reload enabled.
	if !staleBeforeSync && s.modelPricesRevision == syncStartRevision+uint64(len(toSave)) {
		s.dbRatesStale = false
	}
	s.mu.Unlock()

	return updated, changedModels, nil
}

func (s *Service) ensurePendingRecalculationTable() error {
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
