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
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

// DefaultLiteLLMURL is the upstream LiteLLM model pricing manifest.
const DefaultLiteLLMURL = "https://raw.githubusercontent.com/BerriAI/litellm/main/model_prices_and_context_window.json"

const maxLiteLLMBodyBytes = 32 << 20 // 32 MiB

// ModelRate holds per-token USD pricing for a single model.
type ModelRate struct {
	Model                  string
	InputCostPerToken      float64
	OutputCostPerToken     float64
	CacheReadCostPerToken  float64
	CacheReadPriceSet      bool
	CacheWriteCostPerToken float64
	Source                 string
	IsOverride             bool
	UpdatedAt              time.Time
}

type litellmEntry struct {
	InputCostPerToken           float64  `json:"input_cost_per_token"`
	OutputCostPerToken          float64  `json:"output_cost_per_token"`
	CacheReadInputTokenCost     *float64 `json:"cache_read_input_token_cost"`
	CacheCreationInputTokenCost float64  `json:"cache_creation_input_token_cost"`
	Mode                        string   `json:"mode"`
}

type prefixEntry struct {
	key  string
	rate ModelRate
}

type lookupCacheEntry struct {
	rate ModelRate
	ok   bool
}

const (
	maxLookupCacheEntries = 4096
	syncTxBatchSize       = 250
)

// Service manages model pricing synchronization, persistence, and cost calculations.
type Service struct {
	app          core.App
	httpClient   *http.Client
	sourceURL    string
	syncEnabled  bool
	maxBodyBytes int64

	mu                  sync.RWMutex
	etag                string
	rates               map[string]ModelRate
	normIndex           map[string]ModelRate
	strippedIndex       map[string]ModelRate
	prefixEntries       []prefixEntry
	indexGen            uint64
	dbPrices            []protocol.ModelPriceDTO
	dbPricesValid       bool
	dbRatesStale        bool
	modelPricesRevision uint64
	reloadMu            sync.Mutex
	beforeApplyRates    func()
	onPricingChanged    func()

	lookupMu    sync.RWMutex
	lookupGen   uint64
	lookupCache map[string]lookupCacheEntry

	loopWG sync.WaitGroup
}

// NewService constructs a pricing Service pre-populated with built-in fallback rates.
func NewService(app core.App) *Service {
	srcURL := strings.TrimSpace(os.Getenv("TOKENPULSE_PRICING_URL"))
	if srcURL == "" {
		srcURL = DefaultLiteLLMURL
	}
	syncEnabled := true
	if raw := strings.TrimSpace(strings.ToLower(os.Getenv("TOKENPULSE_PRICING_SYNC"))); raw == "false" || raw == "0" || raw == "no" {
		syncEnabled = false
	}

	s := &Service{
		app:          app,
		httpClient:   &http.Client{Timeout: 15 * time.Second},
		sourceURL:    srcURL,
		syncEnabled:  syncEnabled,
		maxBodyBytes: maxLiteLLMBodyBytes,
		rates:        make(map[string]ModelRate),
		lookupCache:  make(map[string]lookupCacheEntry),
	}
	for _, r := range FallbackRates() {
		s.rates[r.Model] = r
	}
	s.rebuildIndexLocked()
	if app != nil {
		invalidate := func(e *core.RecordEvent) error {
			s.markModelPricesChanged()
			return e.Next()
		}
		app.OnRecordAfterCreateSuccess("model_prices").BindFunc(invalidate)
		app.OnRecordAfterUpdateSuccess("model_prices").BindFunc(invalidate)
		app.OnRecordAfterDeleteSuccess("model_prices").BindFunc(invalidate)
	}
	return s
}

func (s *Service) markModelPricesChanged() {
	s.mu.Lock()
	s.dbPricesValid = false
	s.dbRatesStale = true
	s.modelPricesRevision++
	s.mu.Unlock()
}

// ensureDBRatesFresh lazily reloads rates after direct PocketBase admin edits of model_prices.
func (s *Service) ensureDBRatesFresh() {
	if s.app == nil {
		return
	}
	s.mu.RLock()
	stale := s.dbRatesStale
	s.mu.RUnlock()
	if !stale {
		return
	}
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()
	s.mu.RLock()
	stale = s.dbRatesStale
	s.mu.RUnlock()
	if !stale {
		return
	}
	if err := s.loadFromDBLocked(); err != nil {
		log.Printf("[pricing] reload model_prices failed: %v", err)
	}
}

// SetOnPricingChanged registers a callback invoked whenever pricing rates or recalculated costs change.
func (s *Service) SetOnPricingChanged(fn func()) {
	s.mu.Lock()
	s.onPricingChanged = fn
	s.mu.Unlock()
}

func (s *Service) notifyPricingChanged() {
	s.mu.RLock()
	fn := s.onPricingChanged
	s.mu.RUnlock()
	if fn != nil {
		fn()
	}
}

// SetSourceURL overrides the LiteLLM JSON URL (useful for testing).
func (s *Service) SetSourceURL(url string) {
	s.mu.Lock()
	s.sourceURL = url
	s.etag = ""
	s.mu.Unlock()
}

// SetMaxBodyBytes overrides the LiteLLM response size cap when positive (useful for testing).
func (s *Service) SetMaxBodyBytes(limit int64) {
	if limit > 0 {
		s.maxBodyBytes = limit
	}
}

// FallbackRates returns sensible built-in per-token USD rates for Claude, GPT, and Gemini models.
func FallbackRates() []ModelRate {
	const perM = 1e-6
	return []ModelRate{
		// Anthropic Claude
		{Model: "claude-sonnet-4-5-20250929", InputCostPerToken: 3.0 * perM, OutputCostPerToken: 15.0 * perM, CacheReadCostPerToken: 0.30 * perM, CacheReadPriceSet: true, CacheWriteCostPerToken: 3.75 * perM, Source: "litellm"},
		{Model: "claude-opus-4-5-20251101", InputCostPerToken: 5.0 * perM, OutputCostPerToken: 25.0 * perM, CacheReadCostPerToken: 0.50 * perM, CacheReadPriceSet: true, CacheWriteCostPerToken: 6.25 * perM, Source: "litellm"},
		{Model: "claude-sonnet-4-20250514", InputCostPerToken: 3.0 * perM, OutputCostPerToken: 15.0 * perM, CacheReadCostPerToken: 0.30 * perM, CacheReadPriceSet: true, CacheWriteCostPerToken: 3.75 * perM, Source: "litellm"},
		{Model: "claude-3-7-sonnet-20250219", InputCostPerToken: 3.0 * perM, OutputCostPerToken: 15.0 * perM, CacheReadCostPerToken: 0.30 * perM, CacheReadPriceSet: true, CacheWriteCostPerToken: 3.75 * perM, Source: "litellm"},
		{Model: "claude-3-5-sonnet-20241022", InputCostPerToken: 3.0 * perM, OutputCostPerToken: 15.0 * perM, CacheReadCostPerToken: 0.30 * perM, CacheReadPriceSet: true, CacheWriteCostPerToken: 3.75 * perM, Source: "litellm"},
		{Model: "claude-opus-4-20250514", InputCostPerToken: 15.0 * perM, OutputCostPerToken: 75.0 * perM, CacheReadCostPerToken: 1.50 * perM, CacheReadPriceSet: true, CacheWriteCostPerToken: 18.75 * perM, Source: "litellm"},
		{Model: "claude-3-opus-20240229", InputCostPerToken: 15.0 * perM, OutputCostPerToken: 75.0 * perM, CacheReadCostPerToken: 1.50 * perM, CacheReadPriceSet: true, CacheWriteCostPerToken: 18.75 * perM, Source: "litellm"},
		{Model: "claude-3-5-haiku-20241022", InputCostPerToken: 0.80 * perM, OutputCostPerToken: 4.0 * perM, CacheReadCostPerToken: 0.08 * perM, CacheReadPriceSet: true, CacheWriteCostPerToken: 1.00 * perM, Source: "litellm"},
		// OpenAI GPT & o-series
		{Model: "gpt-4o", InputCostPerToken: 2.50 * perM, OutputCostPerToken: 10.0 * perM, CacheReadCostPerToken: 1.25 * perM, CacheReadPriceSet: true, Source: "litellm"},
		{Model: "gpt-4o-mini", InputCostPerToken: 0.15 * perM, OutputCostPerToken: 0.60 * perM, CacheReadCostPerToken: 0.075 * perM, CacheReadPriceSet: true, Source: "litellm"},
		{Model: "gpt-4.1", InputCostPerToken: 2.00 * perM, OutputCostPerToken: 8.00 * perM, CacheReadCostPerToken: 0.50 * perM, CacheReadPriceSet: true, Source: "litellm"},
		{Model: "gpt-4.1-mini", InputCostPerToken: 0.40 * perM, OutputCostPerToken: 1.60 * perM, CacheReadCostPerToken: 0.10 * perM, CacheReadPriceSet: true, Source: "litellm"},
		{Model: "o3", InputCostPerToken: 2.00 * perM, OutputCostPerToken: 8.00 * perM, CacheReadCostPerToken: 0.50 * perM, CacheReadPriceSet: true, Source: "litellm"},
		{Model: "o3-mini", InputCostPerToken: 1.10 * perM, OutputCostPerToken: 4.40 * perM, CacheReadCostPerToken: 0.55 * perM, CacheReadPriceSet: true, Source: "litellm"},
		{Model: "o1", InputCostPerToken: 15.0 * perM, OutputCostPerToken: 60.0 * perM, CacheReadCostPerToken: 7.50 * perM, CacheReadPriceSet: true, Source: "litellm"},
		// Google Gemini
		{Model: "gemini-2.5-pro", InputCostPerToken: 1.25 * perM, OutputCostPerToken: 10.0 * perM, CacheReadCostPerToken: 0.3125 * perM, CacheReadPriceSet: true, Source: "litellm"},
		{Model: "gemini-2.5-flash", InputCostPerToken: 0.30 * perM, OutputCostPerToken: 2.50 * perM, CacheReadCostPerToken: 0.075 * perM, CacheReadPriceSet: true, Source: "litellm"},
		{Model: "gemini-2.0-flash", InputCostPerToken: 0.10 * perM, OutputCostPerToken: 0.40 * perM, CacheReadCostPerToken: 0.025 * perM, CacheReadPriceSet: true, Source: "litellm"},
		// DeepSeek / Kimi / Qwen / GLM
		{Model: "deepseek-chat", InputCostPerToken: 0.27 * perM, OutputCostPerToken: 1.10 * perM, CacheReadCostPerToken: 0.07 * perM, CacheReadPriceSet: true, Source: "litellm"},
		{Model: "deepseek-reasoner", InputCostPerToken: 0.55 * perM, OutputCostPerToken: 2.19 * perM, CacheReadCostPerToken: 0.14 * perM, CacheReadPriceSet: true, Source: "litellm"},
		{Model: "kimi-k2", InputCostPerToken: 0.60 * perM, OutputCostPerToken: 2.50 * perM, CacheReadCostPerToken: 0.15 * perM, CacheReadPriceSet: true, Source: "litellm"},
		{Model: "qwen3-coder", InputCostPerToken: 0.30 * perM, OutputCostPerToken: 1.20 * perM, CacheReadCostPerToken: 0.075 * perM, CacheReadPriceSet: true, Source: "litellm"},
		{Model: "glm-4.5", InputCostPerToken: 0.60 * perM, OutputCostPerToken: 2.20 * perM, CacheReadCostPerToken: 0.11 * perM, CacheReadPriceSet: true, Source: "litellm"},
	}
}

// SeedDefaults inserts built-in fallback prices into model_prices if they do not already exist.
func (s *Service) SeedDefaults() error {
	col, err := s.app.FindCollectionByNameOrId("model_prices")
	if err != nil {
		return fmt.Errorf("find model_prices collection: %w", err)
	}

	now := time.Now().UTC()
	return s.app.RunInTransaction(func(txApp core.App) error {
		for _, r := range FallbackRates() {
			existing, err := txApp.FindFirstRecordByData("model_prices", "model", r.Model)
			if err == nil && existing != nil {
				continue
			}
			rec := core.NewRecord(col)
			rec.Set("model", r.Model)
			rec.Set("input_cost_per_token", r.InputCostPerToken)
			rec.Set("output_cost_per_token", r.OutputCostPerToken)
			rec.Set("cache_read_cost_per_token", r.CacheReadCostPerToken)
			rec.Set("cache_read_price_set", r.CacheReadPriceSet)
			rec.Set("cache_write_cost_per_token", r.CacheWriteCostPerToken)
			rec.Set("source", "litellm")
			rec.Set("is_override", false)
			rec.Set("updated_at", now)
			if err := txApp.Save(rec); err != nil {
				return fmt.Errorf("seed default price for %s: %w", r.Model, err)
			}
		}
		return nil
	})
}

// LoadFromDB refreshes the in-memory pricing cache from the model_prices collection.
func (s *Service) LoadFromDB() error {
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()
	return s.loadFromDBLocked()
}

// loadFromDBLocked reloads rates while the caller holds s.reloadMu. It retries if a
// concurrent model_prices mutation bumps the revision during the DB query so a stale
// snapshot can never clear a newer invalidation signal.
func (s *Service) loadFromDBLocked() error {
	if s.app == nil {
		return errors.New("pricing app is not configured")
	}
	for attempt := 0; attempt < 3; attempt++ {
		s.mu.RLock()
		revision := s.modelPricesRevision
		s.mu.RUnlock()

		records, err := s.app.FindAllRecords("model_prices")
		if err != nil {
			return fmt.Errorf("load model_prices: %w", err)
		}
		rates := make(map[string]ModelRate, len(records)+len(FallbackRates()))
		for _, r := range FallbackRates() {
			rates[r.Model] = r
		}
		for _, rec := range records {
			model := rec.GetString("model")
			if model == "" {
				continue
			}
			rates[model] = recordToRate(rec)
		}

		s.mu.RLock()
		beforeApply := s.beforeApplyRates
		s.mu.RUnlock()
		if beforeApply != nil {
			beforeApply()
		}

		s.mu.Lock()
		if s.modelPricesRevision != revision {
			s.mu.Unlock()
			continue
		}
		s.rates = rates
		s.rebuildIndexLocked()
		s.dbRatesStale = false
		s.mu.Unlock()
		return nil
	}
	s.mu.Lock()
	s.dbRatesStale = true
	s.mu.Unlock()
	return errors.New("model_prices changed concurrently during reload")
}

// SyncFromLiteLLM fetches model pricing from LiteLLM and upserts non-overridden records.
func (s *Service) SyncFromLiteLLM(ctx context.Context) (int, error) {
	updated, _, err := s.syncFromLiteLLM(ctx)
	if updated > 0 {
		s.notifyPricingChanged()
	}
	return updated, err
}

// SyncAndRecalculate fetches LiteLLM pricing, recalculates retained usage_records whose model
// pricing was added or updated in this sync, and backfills any remaining zero-cost records.
func (s *Service) SyncAndRecalculate(ctx context.Context) (int, int, error) {
	synced, changedModels, syncErr := s.syncFromLiteLLM(ctx)
	if ctx.Err() != nil {
		return synced, 0, errors.Join(syncErr, ctx.Err())
	}
	recalculated := 0
	var recalcErr error
	if len(changedModels) > 0 {
		targets, err := s.resolveRecalculateTargetsBatch(changedModels)
		if err != nil {
			recalcErr = err
		} else if len(targets) > 0 && ctx.Err() == nil {
			n, err := s.recalculateTargetModels(targets)
			recalculated += n
			if err != nil {
				recalcErr = err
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
	s.mu.RUnlock()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, sourceURL, nil)
	if err != nil {
		return 0, nil, fmt.Errorf("build litellm request: %w", err)
	}
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}

	resp, err := s.httpClient.Do(req)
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
	if err := json.NewDecoder(lr).Decode(&raw); err != nil {
		if lr.N == 0 {
			return 0, nil, fmt.Errorf("litellm response exceeds %d bytes limit", limit)
		}
		return 0, nil, fmt.Errorf("decode litellm json: %w", err)
	}
	if lr.N == 0 {
		return 0, nil, fmt.Errorf("litellm response exceeds %d bytes limit", limit)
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
		existingByModel[rec.GetString("model")] = rec
	}

	now := time.Now().UTC()
	syncedRates := make(map[string]ModelRate, len(raw))
	toSave := make([]*core.Record, 0)
	for modelName, entry := range raw {
		if modelName == "" || modelName == "sample_spec" {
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
			rec.Set("model", modelName)
		}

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

func isAllASCIIByteDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return len(s) > 0
}

// stripTrailingDate strips trailing [-@](YYYYMMDD|YYYY-MM-DD) without regexp allocations.
func stripTrailingDate(s string) string {
	n := len(s)
	// Match [-@]YYYY-MM-DD (11 bytes)
	if n > 11 && (s[n-11] == '-' || s[n-11] == '@') &&
		s[n-6] == '-' && s[n-3] == '-' &&
		isAllASCIIByteDigits(s[n-10:n-6]) &&
		isAllASCIIByteDigits(s[n-5:n-3]) &&
		isAllASCIIByteDigits(s[n-2:n]) {
		return s[:n-11]
	}
	// Match [-@]YYYYMMDD (9 bytes)
	if n > 9 && (s[n-9] == '-' || s[n-9] == '@') && isAllASCIIByteDigits(s[n-8:n]) {
		return s[:n-9]
	}
	return s
}

var displayVariantSuffixes = []string{
	"-xhigh", "-high", "-medium", "-low", "-minimal",
	"-tiered", "-thinking", ":thinking",
	"-latest", ":latest",
	"-free", ":free",
}

var pricingVariantSuffixes = append(
	append([]string(nil), displayVariantSuffixes...),
	"-preview", "-exp",
)

var dotProviderPrefixes = []string{
	"global.anthropic.", "us.anthropic.", "eu.anthropic.", "apac.anthropic.",
	"global.openai.", "us.openai.", "eu.openai.",
	"global.google.", "us.google.", "eu.google.",
	"global.deepseek.", "us.deepseek.", "eu.deepseek.",
	"global.meta.", "us.meta.", "eu.meta.",
	"anthropic.", "openai.", "google.", "deepseek.", "meta.",
	"mistral.", "cohere.", "amazon.", "bedrock.", "vertex.",
}

func stripProviderPrefix(s string) string {
	if idx := strings.LastIndex(s, "/"); idx >= 0 && idx+1 < len(s) {
		s = s[idx+1:]
	}
	for _, p := range dotProviderPrefixes {
		if strings.HasPrefix(s, p) && len(s) > len(p) {
			s = s[len(p):]
			break
		}
	}
	return s
}

func stripSuffixes(s string, suffixes []string) string {
	for {
		prev := s
		if next := stripTrailingDate(s); next != "" {
			s = next
		}
		for _, suf := range suffixes {
			if strings.HasSuffix(s, suf) && len(s) > len(suf) {
				s = s[:len(s)-len(suf)]
			}
		}
		if s == prev {
			return s
		}
	}
}

func stripVariantSuffixes(s string) string {
	return stripSuffixes(s, pricingVariantSuffixes)
}

// NormalizeDisplayModel canonicalizes a raw model identifier for dashboard display and filtering.
// It lowercases, strips provider prefixes, and removes date, reasoning effort, latest, and free
// suffixes while preserving preview/experimental release tags (e.g. -preview, -exp).
func NormalizeDisplayModel(model string) string {
	s := strings.ToLower(strings.TrimSpace(model))
	if s == "" {
		return ""
	}
	s = stripProviderPrefix(s)
	s = stripSuffixes(s, displayVariantSuffixes)
	return s
}

func familyFallbackCandidates(norm string) []string {
	switch {
	case strings.HasPrefix(norm, "gemini-4-neon"),
		strings.HasPrefix(norm, "gemini-4-argon"),
		strings.HasPrefix(norm, "gemini-pro"):
		return []string{"gemini-3-pro", "gemini-3.1-pro", "gemini-2.5-pro"}
	case strings.HasPrefix(norm, "gemini-4-hydrogen"),
		strings.HasPrefix(norm, "gemini-flash"):
		return []string{"gemini-2.5-flash", "gemini-2.0-flash"}
	case strings.Contains(norm, "gemini") && strings.Contains(norm, "flash"):
		return []string{"gemini-2.5-flash", "gemini-2.0-flash"}
	case strings.Contains(norm, "gemini"):
		return []string{"gemini-3-pro", "gemini-2.5-pro"}
	case strings.HasPrefix(norm, "codex"):
		return []string{"gpt-5.2", "gpt-5", "gpt-4.1", "o3"}
	case strings.Contains(norm, "gpt-") && strings.Contains(norm, "mini"):
		return []string{"gpt-4.1-mini", "gpt-4o-mini"}
	case strings.HasPrefix(norm, "gpt-"):
		return []string{"gpt-5.4", "gpt-5.2", "gpt-5", "gpt-4.1", "gpt-4o"}
	case strings.Contains(norm, "claude") && strings.Contains(norm, "opus"):
		return []string{"claude-opus-4-20250514", "claude-3-opus-20240229"}
	case strings.Contains(norm, "claude") && strings.Contains(norm, "sonnet"):
		return []string{"claude-sonnet-4-20250514", "claude-3-7-sonnet-20250219", "claude-3-5-sonnet-20241022"}
	case strings.Contains(norm, "claude") && strings.Contains(norm, "haiku"):
		return []string{"claude-3-5-haiku-20241022"}
	case strings.Contains(norm, "deepseek") && (strings.Contains(norm, "reasoner") || strings.Contains(norm, "r1")):
		return []string{"deepseek-reasoner", "deepseek-chat"}
	case strings.Contains(norm, "deepseek"):
		return []string{"deepseek-chat"}
	default:
		return nil
	}
}

type indexedCandidate struct {
	rate       ModelRate
	exactLower bool
}

func betterCandidate(a, b indexedCandidate) bool {
	if a.rate.IsOverride != b.rate.IsOverride {
		return a.rate.IsOverride
	}
	if a.exactLower != b.exactLower {
		return a.exactLower
	}
	return a.rate.Model < b.rate.Model
}

// rebuildIndexLocked rebuilds the pre-normalized lookup indexes from s.rates.
// Caller must hold s.mu.Lock() (or be initializing s before concurrent access).
func (s *Service) rebuildIndexLocked() {
	normBest := make(map[string]indexedCandidate, len(s.rates)*2)
	strippedBest := make(map[string]indexedCandidate, len(s.rates))

	insert := func(m map[string]indexedCandidate, key string, cand indexedCandidate) {
		if cur, ok := m[key]; !ok || betterCandidate(cand, cur) {
			m[key] = cand
		}
	}

	for k, r := range s.rates {
		lk := strings.ToLower(k)
		if lk == "" {
			continue
		}
		stripped := stripProviderPrefix(lk)

		insert(normBest, lk, indexedCandidate{rate: r, exactLower: true})
		if stripped != lk && stripped != "" {
			insert(normBest, stripped, indexedCandidate{rate: r, exactLower: false})
		}

		if len(stripped) >= 5 {
			insert(strippedBest, stripped, indexedCandidate{rate: r, exactLower: lk == stripped})
		}
	}

	s.normIndex = make(map[string]ModelRate, len(normBest))
	for k, c := range normBest {
		s.normIndex[k] = c.rate
	}

	s.strippedIndex = make(map[string]ModelRate, len(strippedBest))
	entries := make([]prefixEntry, 0, len(strippedBest))
	for k, c := range strippedBest {
		s.strippedIndex[k] = c.rate
		entries = append(entries, prefixEntry{key: k, rate: c.rate})
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].key < entries[j].key
	})
	s.prefixEntries = entries
	s.indexGen++
	s.dbPricesValid = false
}

// LookupRate finds the best matching rate for a model name using exact match,
// provider/suffix normalization, longest prefix match, and family-tier fallback.
func (s *Service) LookupRate(model string) (ModelRate, bool) {
	raw := strings.TrimSpace(model)
	if raw == "" {
		return ModelRate{}, false
	}
	s.ensureDBRatesFresh()

	s.mu.RLock()
	gen := s.indexGen
	// 1. Fast exact match on raw key.
	if r, ok := s.rates[raw]; ok {
		s.mu.RUnlock()
		return r, true
	}

	// Check memoized lookup cache for non-exact keys under current catalog generation.
	s.lookupMu.RLock()
	if s.lookupGen == gen {
		if entry, ok := s.lookupCache[raw]; ok {
			s.lookupMu.RUnlock()
			s.mu.RUnlock()
			return entry.rate, entry.ok
		}
	}
	s.lookupMu.RUnlock()

	rate, ok := s.lookupRateSlowLocked(raw)
	s.mu.RUnlock()

	s.lookupMu.Lock()
	if s.lookupGen != gen {
		clear(s.lookupCache)
		s.lookupGen = gen
	}
	if len(s.lookupCache) >= maxLookupCacheEntries {
		clear(s.lookupCache)
	}
	s.lookupCache[raw] = lookupCacheEntry{rate: rate, ok: ok}
	s.lookupMu.Unlock()
	return rate, ok
}

func (s *Service) lookupRateSlowLocked(raw string) (ModelRate, bool) {
	norm := strings.ToLower(raw)
	if norm == "" {
		return ModelRate{}, false
	}
	if r, ok := s.rates[norm]; ok {
		return r, true
	}

	findNormalized := func(target string) (ModelRate, bool) {
		if r, ok := s.rates[target]; ok {
			return r, true
		}
		if r, ok := s.normIndex[target]; ok {
			return r, true
		}
		return ModelRate{}, false
	}

	// 2. Strip provider prefix (e.g. "anthropic/claude-sonnet-4-20250514", "replicate/google/gemini-3-pro").
	stripped := stripProviderPrefix(norm)
	if r, ok := findNormalized(stripped); ok {
		return r, true
	}

	// 3. Strip reasoning effort / tier / preview / date suffixes (e.g. "-xhigh", "-medium", "-tiered").
	base := stripVariantSuffixes(stripped)
	if base != "" && base != stripped {
		if r, ok := findNormalized(base); ok {
			return r, true
		}
	}

	// 4. Longest prefix match against known rates (minimum length 5 to avoid accidental short matches).
	if len(stripped) >= 5 {
		// 4a. Known rate key has stripped as a prefix: prefer manual overrides, then the shortest
		// matching key (closest to the base model name rather than lexicographically earlier variants like -32k).
		idx := sort.Search(len(s.prefixEntries), func(i int) bool {
			return s.prefixEntries[i].key >= stripped
		})
		if idx < len(s.prefixEntries) && strings.HasPrefix(s.prefixEntries[idx].key, stripped) {
			bestEntry := s.prefixEntries[idx]
			for j := idx + 1; j < len(s.prefixEntries) && strings.HasPrefix(s.prefixEntries[j].key, stripped); j++ {
				cand := s.prefixEntries[j]
				if cand.rate.IsOverride && !bestEntry.rate.IsOverride {
					bestEntry = cand
				} else if cand.rate.IsOverride == bestEntry.rate.IsOverride && len(cand.key) < len(bestEntry.key) {
					bestEntry = cand
				}
			}
			return bestEntry.rate, true
		}

		// 4b. stripped has a known rate key as a prefix: check from longest prefix down to length 5.
		for l := len(stripped) - 1; l >= 5; l-- {
			if r, ok := s.strippedIndex[stripped[:l]]; ok {
				return r, true
			}
		}
	}

	// 5. Family-tier intelligent fallback for internal/router model names
	// (e.g. gemini-4-neon-high, gemini-4-hydrogen-medium, codex-auto-review).
	for _, cand := range familyFallbackCandidates(stripped) {
		if r, ok := findNormalized(cand); ok {
			return r, true
		}
	}

	return ModelRate{}, false
}

func effectiveCacheReadRate(rate ModelRate) float64 {
	if rate.CacheReadPriceSet || rate.CacheReadCostPerToken > 0 {
		return rate.CacheReadCostPerToken
	}
	if rate.InputCostPerToken > 0 {
		return rate.InputCostPerToken * 0.25
	}
	return 0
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

// CalculateCostBreakdown computes per-category estimated USD costs using the model's rate.
func (s *Service) CalculateCostBreakdown(model string, inputTokens, outputTokens, cacheReadTokens, cacheWriteTokens int64) (CostBreakdown, bool) {
	rate, ok := s.LookupRate(model)
	if !ok {
		return CostBreakdown{}, false
	}
	cacheReadRate := effectiveCacheReadRate(rate)
	return CostBreakdown{
		InputUSD:      clampNonNegativeCost(float64(inputTokens) * rate.InputCostPerToken),
		OutputUSD:     clampNonNegativeCost(float64(outputTokens) * rate.OutputCostPerToken),
		CacheReadUSD:  clampNonNegativeCost(float64(cacheReadTokens) * cacheReadRate),
		CacheWriteUSD: clampNonNegativeCost(float64(cacheWriteTokens) * rate.CacheWriteCostPerToken),
	}, true
}

// ReconcileCostBreakdown scales a rate-derived breakdown to match actualCostUSD so that
// component costs sum strictly to the authoritative cost (e.g. for archived historical rates).
func ReconcileCostBreakdown(cb CostBreakdown, hasRate bool, actualCostUSD float64, costUnavailable bool) CostBreakdown {
	if !hasRate || costUnavailable || actualCostUSD <= 0 || math.IsNaN(actualCostUSD) || math.IsInf(actualCostUSD, 0) {
		return CostBreakdown{}
	}
	base := cb.InputUSD + cb.OutputUSD + cb.CacheReadUSD + cb.CacheWriteUSD
	if base <= 0 {
		return CostBreakdown{}
	}
	if math.Abs(base-actualCostUSD) <= 1e-12 {
		return cb
	}
	scale := actualCostUSD / base
	return CostBreakdown{
		InputUSD:      clampNonNegativeCost(cb.InputUSD * scale),
		OutputUSD:     clampNonNegativeCost(cb.OutputUSD * scale),
		CacheReadUSD:  clampNonNegativeCost(cb.CacheReadUSD * scale),
		CacheWriteUSD: clampNonNegativeCost(cb.CacheWriteUSD * scale),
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
	return cb.InputUSD + cb.OutputUSD + cb.CacheReadUSD + cb.CacheWriteUSD, true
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
	diff := rate.InputCostPerToken - effectiveCacheReadRate(rate)
	if diff <= 0 {
		return 0
	}
	return float64(cacheReadTokens) * diff
}

const costUpdateBatchSize = 2000

func (s *Service) updateModelCostsBatched(model string, inRate, outRate, cacheReadRate, cacheWriteRate float64, onlyZeroCost bool) (int, error) {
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
			// Updated rows leave cost_usd <= 0 immediately; walk idx_usage_records_zero_cost without temp B-tree sort.
			selSQL += " LIMIT {:limit}"
		} else {
			if lastRowID > 0 {
				selSQL += " AND rowid > {:last_rowid}"
				selParams["last_rowid"] = lastRowID
			}
			// idx_usage_records_model stores (model, rowid) in ascending rowid order, avoiding temp B-tree sort.
			selSQL += " ORDER BY rowid ASC LIMIT {:limit}"
		}

		if err := s.app.DB().NewQuery(selSQL).Bind(selParams).All(&rows); err != nil {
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

		res, err := s.app.DB().NewQuery(`
			UPDATE usage_records
			SET cost_usd = MAX(0.0,
				CAST(COALESCE(input_tokens, 0) AS REAL) * {:inRate} +
				CAST(COALESCE(output_tokens, 0) AS REAL) * {:outRate} +
				CAST(COALESCE(cache_read_tokens, 0) AS REAL) * {:cacheReadRate} +
				CAST(COALESCE(cache_write_tokens, 0) AS REAL) * {:cacheWriteRate}
			)
			WHERE id IN (` + strings.Join(placeholders, ", ") + `)
		`).Bind(updParams).Execute()
		if err != nil {
			return totalAffected, fmt.Errorf("update cost batch for model %s: %w", model, err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return totalAffected, fmt.Errorf("rows affected for model %s: %w", model, err)
		}
		totalAffected += int(affected)
		if affected == 0 || len(rows) < costUpdateBatchSize {
			break
		}
	}

	return totalAffected, nil
}

// BackfillZeroCosts recomputes cost_usd for stored usage_records that currently have cost_usd <= 0.
func (s *Service) BackfillZeroCosts() (int, error) {
	return s.backfillZeroCosts(context.Background(), true)
}

func (s *Service) backfillZeroCosts(ctx context.Context, notify bool) (int, error) {
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	var models []string
	if err := s.app.DB().
		NewQuery("SELECT DISTINCT model FROM usage_records WHERE cost_usd <= 0").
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
		if rate.InputCostPerToken <= 0 &&
			rate.OutputCostPerToken <= 0 &&
			cacheReadRate <= 0 &&
			rate.CacheWriteCostPerToken <= 0 {
			continue
		}
		affected, err := s.updateModelCostsBatched(model, rate.InputCostPerToken, rate.OutputCostPerToken, cacheReadRate, rate.CacheWriteCostPerToken, true)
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

func (s *Service) resolveRecalculateTargetsBatch(models []string) ([]string, error) {
	if len(models) == 0 {
		return nil, nil
	}
	type modelRow struct {
		Model string `db:"model"`
	}
	var distinctRows []modelRow
	if err := s.app.DB().NewQuery(`SELECT DISTINCT model FROM usage_records WHERE model != ''`).All(&distinctRows); err != nil {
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

func (s *Service) resolveRecalculateTargets(model string) ([]string, error) {
	type modelRow struct {
		Model string `db:"model"`
	}
	var distinctRows []modelRow
	if err := s.app.DB().NewQuery(`SELECT DISTINCT model FROM usage_records WHERE model != ''`).All(&distinctRows); err != nil {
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

func (s *Service) recalculateTargetModels(targets []string) (int, error) {
	var totalAffected int
	for _, targetModel := range targets {
		var inRate, outRate, cacheReadRate, cacheWriteRate float64
		if rate, ok := s.LookupRate(targetModel); ok {
			inRate = rate.InputCostPerToken
			outRate = rate.OutputCostPerToken
			cacheReadRate = effectiveCacheReadRate(rate)
			cacheWriteRate = rate.CacheWriteCostPerToken
		}

		affected, err := s.updateModelCostsBatched(targetModel, inRate, outRate, cacheReadRate, cacheWriteRate, false)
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
	targets, err := s.resolveRecalculateTargets(model)
	if err != nil {
		return 0, err
	}
	return s.recalculateTargetModels(targets)
}

func isValidCost(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0
}

// UpsertManualPrice creates or updates a manual model price override.
func (s *Service) UpsertManualPrice(req protocol.UpdateModelPriceRequest) (protocol.ModelPriceDTO, error) {
	model := strings.TrimSpace(req.Model)
	if model == "" {
		return protocol.ModelPriceDTO{}, fmt.Errorf("model must not be empty")
	}

	col, err := s.app.FindCollectionByNameOrId("model_prices")
	if err != nil {
		return protocol.ModelPriceDTO{}, fmt.Errorf("find model_prices collection: %w", err)
	}

	rec, err := s.app.FindFirstRecordByData("model_prices", "model", model)
	if err != nil || rec == nil {
		rec = core.NewRecord(col)
		rec.Set("model", model)
	}

	isOverride := true
	if req.IsOverride != nil {
		isOverride = *req.IsOverride
	}

	now := time.Now().UTC()
	rec.Set("input_cost_per_token", req.InputCostPerToken)
	rec.Set("output_cost_per_token", req.OutputCostPerToken)
	rec.Set("cache_read_cost_per_token", req.CacheReadCostPerToken)
	rec.Set("cache_read_price_set", req.CacheReadPriceSet || req.CacheReadCostPerToken > 0)
	rec.Set("cache_write_cost_per_token", req.CacheWriteCostPerToken)
	rec.Set("source", "manual")
	rec.Set("is_override", isOverride)
	rec.Set("updated_at", now)

	if err := s.app.Save(rec); err != nil {
		return protocol.ModelPriceDTO{}, fmt.Errorf("save model price: %w", err)
	}

	rate := recordToRate(rec)
	s.mu.Lock()
	if !isOverride {
		s.etag = ""
	}
	s.rates[model] = rate
	s.rebuildIndexLocked()
	s.mu.Unlock()

	if _, err := s.RecalculateModelCosts(model); err != nil {
		return protocol.ModelPriceDTO{}, fmt.Errorf("recalculate costs for %s: %w", model, err)
	}
	s.notifyPricingChanged()

	return rateToDTO(rate), nil
}

// ResetManualOverride deletes a manual price override (restoring the built-in fallback rate if one exists)
// and recalculates stored costs for the affected model.
func (s *Service) ResetManualOverride(model string) error {
	model = strings.TrimSpace(model)
	if model == "" {
		return fmt.Errorf("model must not be empty")
	}

	rec, err := s.app.FindFirstRecordByData("model_prices", "model", model)
	if err != nil || rec == nil {
		return fmt.Errorf("model price not found")
	}

	preTargets, err := s.resolveRecalculateTargets(model)
	if err != nil {
		return fmt.Errorf("resolve affected models before reset for %s: %w", model, err)
	}

	var fallback *ModelRate
	for _, fr := range FallbackRates() {
		if fr.Model == model {
			cp := fr
			fallback = &cp
			break
		}
	}

	if fallback != nil {
		now := time.Now().UTC()
		rec.Set("input_cost_per_token", fallback.InputCostPerToken)
		rec.Set("output_cost_per_token", fallback.OutputCostPerToken)
		rec.Set("cache_read_cost_per_token", fallback.CacheReadCostPerToken)
		rec.Set("cache_read_price_set", fallback.CacheReadPriceSet)
		rec.Set("cache_write_cost_per_token", fallback.CacheWriteCostPerToken)
		rec.Set("source", "litellm")
		rec.Set("is_override", false)
		rec.Set("updated_at", now)
		if err := s.app.Save(rec); err != nil {
			return fmt.Errorf("restore fallback price: %w", err)
		}
		rate := recordToRate(rec)
		s.mu.Lock()
		s.etag = ""
		s.rates[model] = rate
		s.rebuildIndexLocked()
		s.mu.Unlock()
	} else {
		if err := s.app.Delete(rec); err != nil {
			return fmt.Errorf("delete manual price: %w", err)
		}
		s.mu.Lock()
		s.etag = ""
		delete(s.rates, model)
		s.rebuildIndexLocked()
		s.mu.Unlock()
	}

	postTargets, err := s.resolveRecalculateTargets(model)
	if err != nil {
		return fmt.Errorf("resolve affected models after reset for %s: %w", model, err)
	}
	seen := make(map[string]struct{}, len(preTargets)+len(postTargets))
	targets := make([]string, 0, len(preTargets)+len(postTargets))
	for _, list := range [][]string{preTargets, postTargets} {
		for _, m := range list {
			if _, ok := seen[m]; !ok {
				seen[m] = struct{}{}
				targets = append(targets, m)
			}
		}
	}
	if _, err := s.recalculateTargetModels(targets); err != nil {
		return fmt.Errorf("recalculate costs after reset for %s: %w", model, err)
	}
	s.notifyPricingChanged()
	return nil
}

// ListPrices returns all stored model prices sorted alphabetically by model name.
// Results are served from an in-memory sorted snapshot invalidated on any model_prices change.
func (s *Service) ListPrices() ([]protocol.ModelPriceDTO, error) {
	s.mu.RLock()
	if s.dbPricesValid {
		out := slices.Clone(s.dbPrices)
		s.mu.RUnlock()
		return out, nil
	}
	s.mu.RUnlock()

	records, err := s.app.FindAllRecords("model_prices")
	if err != nil {
		return nil, fmt.Errorf("list model_prices: %w", err)
	}

	out := make([]protocol.ModelPriceDTO, 0, len(records))
	for _, rec := range records {
		out = append(out, rateToDTO(recordToRate(rec)))
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Model < out[j].Model
	})

	s.mu.Lock()
	s.dbPrices = out
	s.dbPricesValid = true
	s.mu.Unlock()

	return slices.Clone(out), nil
}

func recordToRate(rec *core.Record) ModelRate {
	return ModelRate{
		Model:                  rec.GetString("model"),
		InputCostPerToken:      rec.GetFloat("input_cost_per_token"),
		OutputCostPerToken:     rec.GetFloat("output_cost_per_token"),
		CacheReadPriceSet:      rec.GetBool("cache_read_price_set"),
		CacheReadCostPerToken:  rec.GetFloat("cache_read_cost_per_token"),
		CacheWriteCostPerToken: rec.GetFloat("cache_write_cost_per_token"),
		Source:                 rec.GetString("source"),
		IsOverride:             rec.GetBool("is_override"),
		UpdatedAt:              rec.GetDateTime("updated_at").Time(),
	}
}

func rateToDTO(r ModelRate) protocol.ModelPriceDTO {
	return protocol.ModelPriceDTO{
		Model:                  r.Model,
		InputCostPerToken:      r.InputCostPerToken,
		OutputCostPerToken:     r.OutputCostPerToken,
		CacheReadCostPerToken:  r.CacheReadCostPerToken,
		CacheReadPriceSet:      r.CacheReadPriceSet || r.CacheReadCostPerToken > 0,
		CacheWriteCostPerToken: r.CacheWriteCostPerToken,
		Source:                 r.Source,
		IsOverride:             r.IsOverride,
		UpdatedAt:              r.UpdatedAt,
	}
}
