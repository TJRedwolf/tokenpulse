package pricing

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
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

func (s *Service) lockSync(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case s.syncMu <- struct{}{}:
		// Cancellation and a released slot can become ready together.
		if err := ctx.Err(); err != nil {
			<-s.syncMu
			return err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// SyncFromLiteLLM fetches model pricing from LiteLLM and upserts non-overridden records.
func (s *Service) SyncFromLiteLLM(ctx context.Context) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := s.lockSync(ctx); err != nil {
		return 0, err
	}
	defer func() { <-s.syncMu }()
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
	return s.syncAndRecalculate(ctx, false)
}

func (s *Service) syncAndRecalculate(ctx context.Context, background bool) (int, int, error) {
	if err := s.lockSync(ctx); err != nil {
		return 0, 0, err
	}
	defer func() { <-s.syncMu }()
	var synced int
	var changedModels []string
	var syncErr error
	localOnly := background && !s.syncEnabled
	if localOnly {
		if err := s.ensurePendingRecalculationTable(); err != nil {
			return 0, 0, err
		}
	} else if background {
		fetchCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		synced, changedModels, syncErr = s.syncFromLiteLLM(fetchCtx)
		cancel()
	} else {
		synced, changedModels, syncErr = s.syncFromLiteLLM(ctx)
	}
	if ctx.Err() != nil {
		return synced, 0, errors.Join(syncErr, ctx.Err())
	}
	if background {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
	}
	recalculated, recalcErr := s.resumePendingRecalculations(ctx, changedModels)
	var fillErr error
	if !localOnly && ctx.Err() == nil {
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
	limit := s.maxBodyBytes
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
	err = decoder.Decode(&trailing)
	if lr.N == 0 {
		return 0, nil, fmt.Errorf("litellm response exceeds %d bytes limit", limit)
	}
	if err != io.EOF {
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
	interrupted := func(err error) (int, []string, error) {
		if updated > 0 {
			s.mu.Lock()
			s.etag = ""
			s.dbRatesStale = true
			s.mu.Unlock()
		}
		return updated, changedModels, err
	}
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
			// A new quote also invalidates the old cursor of each linked variant.
			parents := make([]any, 0, len(names))
			for _, rec := range chunk {
				if model := rec.GetString("model"); !slices.Contains(overrides, model) {
					parents = append(parents, model)
				}
			}
			if len(parents) > 0 {
				_, err := txApp.DB().Update(pendingRecalculationTable, dbx.Params{"version": syncVersion, "last_row_id": 0},
					dbx.And(dbx.In("parent_model", parents...), dbx.NewExp("version = (SELECT p.version FROM "+
						pendingRecalculationTable+" p WHERE p.model = "+pendingRecalculationTable+".parent_model)"))).Execute()
				if err != nil {
					return fmt.Errorf("restart pending variants: %w", err)
				}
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
				marker := pendingRecalculation{Model: rec.GetString("model"), Version: syncVersion}
				if err := markPendingRecalculation(txApp, marker, false); err != nil {
					return err
				}
				saved = append(saved, rec)
			}
			return nil
		})
		if err != nil {
			return interrupted(err)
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
				return interrupted(ctx.Err())
			case <-time.After(5 * time.Millisecond):
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return interrupted(err)
	}

	s.mu.Lock()
	// Each committed save bumps the revision once. A concurrent edit may have
	// invalidated the ETag or refreshed the cache while the chunks were running.
	if s.modelPricesRevision == syncStartRevision+uint64(updated) {
		s.etag = respETag
		// Snapshots may still be using the previous exact-match map.
		s.rates = maps.Clone(s.rates)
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
		s.etag = ""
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
	_, err := s.app.DB().NewQuery("CREATE TABLE IF NOT EXISTS " + pendingRecalculationTable + ` (
		model TEXT PRIMARY KEY NOT NULL, version TEXT NOT NULL DEFAULT '',
		parent_model TEXT NOT NULL DEFAULT '', reset_target INTEGER NOT NULL DEFAULT 0,
		last_row_id INTEGER NOT NULL DEFAULT 0)`).Execute()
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
	for name, definition := range map[string]string{
		"version":      "TEXT NOT NULL DEFAULT ''",
		"parent_model": "TEXT NOT NULL DEFAULT ''",
		"reset_target": "INTEGER NOT NULL DEFAULT 0",
		"last_row_id":  "INTEGER NOT NULL DEFAULT 0",
	} {
		if slices.ContainsFunc(columns, func(c columnInfo) bool { return c.Name == name }) {
			continue
		}
		if _, err := s.app.DB().NewQuery("ALTER TABLE " + pendingRecalculationTable + " ADD COLUMN " + name + " " + definition).Execute(); err != nil {
			return fmt.Errorf("add pending recalculation %s: %w", name, err)
		}
	}
	return nil
}

type pendingRecalculation struct {
	Model       string `db:"model"`
	Version     string `db:"version"`
	ParentModel string `db:"parent_model"`
	LastRowID   int64  `db:"last_row_id"`
}

func (s *Service) nextPendingVersion() string {
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	s.pendingVersion = max(s.pendingVersion+1, time.Now().UTC().UnixNano())
	return fmt.Sprintf("%d", s.pendingVersion)
}

func markPendingRecalculation(tx core.App, marker pendingRecalculation, resetTarget bool) error {
	// A deleted price can become another price's variant. Rewind its costs
	// but keep the deletion's identity and links to its original variants.
	if _, err := tx.DB().NewQuery(
		"INSERT INTO " + pendingRecalculationTable + ` (model, version, parent_model, reset_target)
		VALUES ({:model}, {:version}, {:parent}, {:reset}) ON CONFLICT(model) DO UPDATE SET
		version = CASE WHEN reset_target = 1 AND excluded.parent_model != '' THEN version ELSE excluded.version END,
		parent_model = CASE WHEN reset_target = 1 THEN '' ELSE excluded.parent_model END,
		reset_target = CASE WHEN excluded.parent_model != '' THEN reset_target ELSE excluded.reset_target END,
		last_row_id = CASE WHEN version = excluded.version AND parent_model = excluded.parent_model THEN last_row_id ELSE 0 END`,
	).Bind(dbx.Params{"model": marker.Model, "version": marker.Version, "parent": marker.ParentModel, "reset": resetTarget}).Execute(); err != nil {
		return fmt.Errorf("mark pending recalculation for %s: %w", marker.Model, err)
	}
	return nil
}

// pendingReset recovers the deleted model and its pre-reset variants as one job.
func pendingReset(tx core.App, model string) ([]pendingRecalculation, error) {
	var pending []pendingRecalculation
	if err := tx.DB().NewQuery("SELECT model, version, parent_model, last_row_id FROM " + pendingRecalculationTable +
		" WHERE (model = {:model} OR parent_model = {:model}) AND version = (SELECT version FROM " + pendingRecalculationTable +
		" WHERE model = {:model} AND reset_target = 1 AND version != '')").
		Bind(dbx.Params{"model": model}).All(&pending); err != nil {
		return nil, fmt.Errorf("load pending reset: %w", err)
	}
	if len(pending) == 0 {
		return nil, fmt.Errorf("model price not found: %w", sql.ErrNoRows)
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
	markers := make(map[string]*pendingRecalculation, len(pending))
	for _, marker := range pending {
		models = append(models, marker.Model)
		markers[marker.Model] = &marker
	}
	resolved, err := s.resolveRecalculateTargetsBatch(ctx, mergeModelNames(changed, models...))
	if err != nil {
		return 0, err
	}
	targets := make([]string, 0, len(resolved))
	for _, target := range resolved {
		targets = append(targets, target.model)
		source := markers[target.source]
		if target.model == target.source || source == nil {
			continue
		}
		parent := source.Model
		if source.ParentModel != "" {
			parent = source.ParentModel
		}
		// Only attach a variant while the source job is still current. When
		// switching quotes, also check that we still own the old cursor.
		params := dbx.Params{"model": target.model, "parent": parent, "source": source.Model, "version": source.Version}
		query := "INSERT INTO " + pendingRecalculationTable +
			" (model, version, parent_model) SELECT {:model}, version, {:parent} FROM " + pendingRecalculationTable +
			" WHERE model = {:source} AND version = {:version} ON CONFLICT(model) DO NOTHING"
		if old := markers[target.model]; old != nil {
			if old.ParentModel == parent && old.Version == source.Version {
				continue
			}
			if old.ParentModel == "" {
				// A pending deletion remains an independent job.
				old.LastRowID = 0
				continue
			}
			params["oldVersion"], params["oldParent"] = old.Version, old.ParentModel
			query = "UPDATE " + pendingRecalculationTable +
				" SET parent_model = {:parent}, version = {:version}, last_row_id = 0" +
				" WHERE model = {:model} AND version = {:oldVersion} AND parent_model = {:oldParent}" +
				" AND EXISTS (SELECT 1 FROM " + pendingRecalculationTable + " WHERE model = {:source} AND version = {:version})"
		}
		res, err := s.app.DB().NewQuery(query).WithContext(ctx).Bind(params).Execute()
		if err != nil {
			return 0, fmt.Errorf("mark pending variant: %w", err)
		}
		if n, err := res.RowsAffected(); err != nil {
			return 0, err
		} else if n == 0 {
			delete(markers, target.model)
		} else {
			markers[target.model] = &pendingRecalculation{Model: target.model, Version: source.Version, ParentModel: parent}
		}
	}
	n, err := s.recalculateTargetModels(ctx, targets, markers)
	if err != nil {
		return n, err
	}
	pending = pending[:0]
	for _, marker := range markers {
		pending = append(pending, *marker)
	}
	return n, s.clearPendingRecalculations(ctx, pending)
}

func (s *Service) pendingRecalculationModels(ctx context.Context) ([]pendingRecalculation, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var models []pendingRecalculation
	if err := s.app.DB().NewQuery("SELECT model, version, parent_model, last_row_id FROM " + pendingRecalculationTable + " ORDER BY model").WithContext(ctx).All(&models); err != nil {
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

// StartSyncLoop backfills on startup, then runs daily sync or local-only recovery.
func (s *Service) StartSyncLoop(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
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

		for ctx.Err() == nil {
			count, updated, err := s.syncAndRecalculate(ctx, true)
			if ctx.Err() != nil {
				return
			}
			nextInterval := 24 * time.Hour
			if err != nil {
				log.Printf("[pricing] price sync or recalculation failed: %v", err)
				nextInterval = 30 * time.Minute
			} else if s.syncEnabled {
				log.Printf("[pricing] synced %d model prices from LiteLLM", count)
			}
			if updated > 0 {
				log.Printf("[pricing] recalculated cost_usd for %d usage records", updated)
			}
			if !s.syncEnabled {
				// Retry failed manual edits even when upstream requests are disabled.
				nextInterval = 5 * time.Minute
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(nextInterval):
			}
		}
	}()
}
