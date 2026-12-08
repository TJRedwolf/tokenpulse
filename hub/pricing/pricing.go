package pricing

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/pocketbase/core"
)

// DefaultLiteLLMURL is the upstream LiteLLM model pricing manifest.
const DefaultLiteLLMURL = "https://raw.githubusercontent.com/BerriAI/litellm/main/model_prices_and_context_window.json"

// ModelRate holds per-token USD pricing for a single model.
type ModelRate struct {
	Model                  string
	InputCostPerToken      float64
	OutputCostPerToken     float64
	CacheReadCostPerToken  float64
	CacheWriteCostPerToken float64
	Source                 string
	IsOverride             bool
	UpdatedAt              time.Time
}

type litellmEntry struct {
	InputCostPerToken           float64 `json:"input_cost_per_token"`
	OutputCostPerToken          float64 `json:"output_cost_per_token"`
	CacheReadInputTokenCost     float64 `json:"cache_read_input_token_cost"`
	CacheCreationInputTokenCost float64 `json:"cache_creation_input_token_cost"`
	Mode                        string  `json:"mode"`
}

// Service manages model pricing synchronization, persistence, and cost calculations.
type Service struct {
	app        core.App
	httpClient *http.Client
	sourceURL  string

	mu    sync.RWMutex
	rates map[string]ModelRate
}

// NewService constructs a pricing Service pre-populated with built-in fallback rates.
func NewService(app core.App) *Service {
	s := &Service{
		app:        app,
		httpClient: &http.Client{Timeout: 15 * time.Second},
		sourceURL:  DefaultLiteLLMURL,
		rates:      make(map[string]ModelRate),
	}
	for _, r := range FallbackRates() {
		s.rates[r.Model] = r
	}
	return s
}

// SetSourceURL overrides the LiteLLM JSON URL (useful for testing).
func (s *Service) SetSourceURL(url string) {
	s.sourceURL = url
}

// FallbackRates returns sensible built-in per-token USD rates for Claude, GPT, and Gemini models.
func FallbackRates() []ModelRate {
	const perM = 1e-6
	return []ModelRate{
		// Anthropic Claude
		{Model: "claude-sonnet-4-20250514", InputCostPerToken: 3.0 * perM, OutputCostPerToken: 15.0 * perM, CacheReadCostPerToken: 0.30 * perM, CacheWriteCostPerToken: 3.75 * perM, Source: "litellm"},
		{Model: "claude-3-7-sonnet-20250219", InputCostPerToken: 3.0 * perM, OutputCostPerToken: 15.0 * perM, CacheReadCostPerToken: 0.30 * perM, CacheWriteCostPerToken: 3.75 * perM, Source: "litellm"},
		{Model: "claude-3-5-sonnet-20241022", InputCostPerToken: 3.0 * perM, OutputCostPerToken: 15.0 * perM, CacheReadCostPerToken: 0.30 * perM, CacheWriteCostPerToken: 3.75 * perM, Source: "litellm"},
		{Model: "claude-opus-4-20250514", InputCostPerToken: 15.0 * perM, OutputCostPerToken: 75.0 * perM, CacheReadCostPerToken: 1.50 * perM, CacheWriteCostPerToken: 18.75 * perM, Source: "litellm"},
		{Model: "claude-3-opus-20240229", InputCostPerToken: 15.0 * perM, OutputCostPerToken: 75.0 * perM, CacheReadCostPerToken: 1.50 * perM, CacheWriteCostPerToken: 18.75 * perM, Source: "litellm"},
		{Model: "claude-3-5-haiku-20241022", InputCostPerToken: 0.80 * perM, OutputCostPerToken: 4.0 * perM, CacheReadCostPerToken: 0.08 * perM, CacheWriteCostPerToken: 1.00 * perM, Source: "litellm"},
		// OpenAI GPT & o-series
		{Model: "gpt-4o", InputCostPerToken: 2.50 * perM, OutputCostPerToken: 10.0 * perM, CacheReadCostPerToken: 1.25 * perM, Source: "litellm"},
		{Model: "gpt-4o-mini", InputCostPerToken: 0.15 * perM, OutputCostPerToken: 0.60 * perM, CacheReadCostPerToken: 0.075 * perM, Source: "litellm"},
		{Model: "gpt-4.1", InputCostPerToken: 2.00 * perM, OutputCostPerToken: 8.00 * perM, CacheReadCostPerToken: 0.50 * perM, Source: "litellm"},
		{Model: "gpt-4.1-mini", InputCostPerToken: 0.40 * perM, OutputCostPerToken: 1.60 * perM, CacheReadCostPerToken: 0.10 * perM, Source: "litellm"},
		{Model: "o3", InputCostPerToken: 2.00 * perM, OutputCostPerToken: 8.00 * perM, CacheReadCostPerToken: 0.50 * perM, Source: "litellm"},
		{Model: "o3-mini", InputCostPerToken: 1.10 * perM, OutputCostPerToken: 4.40 * perM, CacheReadCostPerToken: 0.55 * perM, Source: "litellm"},
		{Model: "o1", InputCostPerToken: 15.0 * perM, OutputCostPerToken: 60.0 * perM, CacheReadCostPerToken: 7.50 * perM, Source: "litellm"},
		// Google Gemini
		{Model: "gemini-2.5-pro", InputCostPerToken: 1.25 * perM, OutputCostPerToken: 10.0 * perM, CacheReadCostPerToken: 0.3125 * perM, Source: "litellm"},
		{Model: "gemini-2.5-flash", InputCostPerToken: 0.15 * perM, OutputCostPerToken: 0.60 * perM, CacheReadCostPerToken: 0.0375 * perM, Source: "litellm"},
		{Model: "gemini-2.0-flash", InputCostPerToken: 0.10 * perM, OutputCostPerToken: 0.40 * perM, CacheReadCostPerToken: 0.025 * perM, Source: "litellm"},
	}
}

// SeedDefaults inserts built-in fallback prices into model_prices if they do not already exist.
func (s *Service) SeedDefaults() error {
	col, err := s.app.FindCollectionByNameOrId("model_prices")
	if err != nil {
		return fmt.Errorf("find model_prices collection: %w", err)
	}

	now := time.Now().UTC()
	for _, r := range FallbackRates() {
		existing, err := s.app.FindFirstRecordByData("model_prices", "model", r.Model)
		if err == nil && existing != nil {
			continue
		}
		rec := core.NewRecord(col)
		rec.Set("model", r.Model)
		rec.Set("input_cost_per_token", r.InputCostPerToken)
		rec.Set("output_cost_per_token", r.OutputCostPerToken)
		rec.Set("cache_read_cost_per_token", r.CacheReadCostPerToken)
		rec.Set("cache_write_cost_per_token", r.CacheWriteCostPerToken)
		rec.Set("source", "litellm")
		rec.Set("is_override", false)
		rec.Set("updated_at", now)
		if err := s.app.Save(rec); err != nil {
			return fmt.Errorf("seed default price for %s: %w", r.Model, err)
		}
	}
	return nil
}

// LoadFromDB refreshes the in-memory pricing cache from the model_prices collection.
func (s *Service) LoadFromDB() error {
	records, err := s.app.FindAllRecords("model_prices")
	if err != nil {
		return fmt.Errorf("load model_prices: %w", err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	for _, rec := range records {
		model := rec.GetString("model")
		if model == "" {
			continue
		}
		s.rates[model] = recordToRate(rec)
	}
	return nil
}

// SyncFromLiteLLM fetches model pricing from LiteLLM and upserts non-overridden records.
func (s *Service) SyncFromLiteLLM(ctx context.Context) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.sourceURL, nil)
	if err != nil {
		return 0, fmt.Errorf("build litellm request: %w", err)
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return 0, fmt.Errorf("fetch litellm prices: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("litellm returned status %d", resp.StatusCode)
	}

	var raw map[string]litellmEntry
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return 0, fmt.Errorf("decode litellm json: %w", err)
	}

	col, err := s.app.FindCollectionByNameOrId("model_prices")
	if err != nil {
		return 0, fmt.Errorf("find model_prices collection: %w", err)
	}

	// Build a lookup of existing records in one pass to avoid N+1 queries.
	existingRecords, err := s.app.FindAllRecords("model_prices")
	if err != nil {
		return 0, fmt.Errorf("list existing model_prices: %w", err)
	}
	existingByModel := make(map[string]*core.Record, len(existingRecords))
	for _, rec := range existingRecords {
		existingByModel[rec.GetString("model")] = rec
	}

	now := time.Now().UTC()
	updated := 0
	syncedRates := make(map[string]ModelRate)

	for modelName, entry := range raw {
		if modelName == "" || modelName == "sample_spec" {
			continue
		}
		if entry.Mode != "" && entry.Mode != "chat" && entry.Mode != "completion" && entry.Mode != "responses" {
			continue
		}
		if entry.InputCostPerToken <= 0 && entry.OutputCostPerToken <= 0 {
			continue
		}

		rec, exists := existingByModel[modelName]
		if exists && rec.GetBool("is_override") {
			continue
		}
		if !exists {
			rec = core.NewRecord(col)
			rec.Set("model", modelName)
		}

		rec.Set("input_cost_per_token", entry.InputCostPerToken)
		rec.Set("output_cost_per_token", entry.OutputCostPerToken)
		rec.Set("cache_read_cost_per_token", entry.CacheReadInputTokenCost)
		rec.Set("cache_write_cost_per_token", entry.CacheCreationInputTokenCost)
		rec.Set("source", "litellm")
		rec.Set("is_override", false)
		rec.Set("updated_at", now)

		if err := s.app.Save(rec); err != nil {
			continue
		}
		syncedRates[modelName] = recordToRate(rec)
		updated++
	}

	s.mu.Lock()
	for k, v := range syncedRates {
		if cur, ok := s.rates[k]; ok && cur.IsOverride {
			continue
		}
		s.rates[k] = v
	}
	s.mu.Unlock()

	return updated, nil
}

// StartSyncLoop seeds defaults, loads DB rates, and runs non-blocking LiteLLM sync on startup and every 24h.
func (s *Service) StartSyncLoop(ctx context.Context) {
	if err := s.SeedDefaults(); err != nil {
		log.Printf("[pricing] seed defaults failed: %v", err)
	}
	if err := s.LoadFromDB(); err != nil {
		log.Printf("[pricing] load from db failed: %v", err)
	}

	go func() {
		syncOnce := func() {
			syncCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			if count, err := s.SyncFromLiteLLM(syncCtx); err != nil {
				log.Printf("[pricing] litellm sync skipped/offline: %v", err)
			} else {
				log.Printf("[pricing] synced %d model prices from LiteLLM", count)
			}
		}

		syncOnce()

		ticker := time.NewTicker(24 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				syncOnce()
			}
		}
	}()
}

// LookupRate finds the best matching rate for a model name.
func (s *Service) LookupRate(model string) (ModelRate, bool) {
	norm := strings.ToLower(strings.TrimSpace(model))
	if norm == "" {
		return ModelRate{}, false
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	if r, ok := s.rates[norm]; ok {
		return r, true
	}
	if r, ok := s.rates[model]; ok {
		return r, true
	}

	// Strip provider prefix (e.g. "anthropic/claude-sonnet-4-20250514" -> "claude-sonnet-4-20250514").
	if idx := strings.LastIndex(norm, "/"); idx >= 0 && idx+1 < len(norm) {
		trimmed := norm[idx+1:]
		if r, ok := s.rates[trimmed]; ok {
			return r, true
		}
		norm = trimmed
	}

	// Longest prefix match against known rates (handles dated/preview variants).
	var bestKey string
	var bestRate ModelRate
	for k, r := range s.rates {
		lk := strings.ToLower(k)
		if strings.HasPrefix(norm, lk) || strings.HasPrefix(lk, norm) {
			if len(lk) > len(bestKey) {
				bestKey = lk
				bestRate = r
			}
		}
	}
	if bestKey != "" {
		return bestRate, true
	}

	return ModelRate{}, false
}

// CalculateCost computes the USD cost for the given token counts using the model's rate.
func (s *Service) CalculateCost(model string, inputTokens, outputTokens, cacheReadTokens, cacheWriteTokens int64) float64 {
	rate, ok := s.LookupRate(model)
	if !ok {
		return 0
	}
	cost := float64(inputTokens)*rate.InputCostPerToken +
		float64(outputTokens)*rate.OutputCostPerToken +
		float64(cacheReadTokens)*rate.CacheReadCostPerToken +
		float64(cacheWriteTokens)*rate.CacheWriteCostPerToken
	if cost < 0 {
		return 0
	}
	return cost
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
	diff := rate.InputCostPerToken - rate.CacheReadCostPerToken
	if diff <= 0 {
		return 0
	}
	return float64(cacheReadTokens) * diff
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
	rec.Set("cache_write_cost_per_token", req.CacheWriteCostPerToken)
	rec.Set("source", "manual")
	rec.Set("is_override", isOverride)
	rec.Set("updated_at", now)

	if err := s.app.Save(rec); err != nil {
		return protocol.ModelPriceDTO{}, fmt.Errorf("save model price: %w", err)
	}

	rate := recordToRate(rec)
	s.mu.Lock()
	s.rates[model] = rate
	s.mu.Unlock()

	return rateToDTO(rate), nil
}

// ListPrices returns all stored model prices sorted alphabetically by model name.
func (s *Service) ListPrices() ([]protocol.ModelPriceDTO, error) {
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
	return out, nil
}

func recordToRate(rec *core.Record) ModelRate {
	return ModelRate{
		Model:                  rec.GetString("model"),
		InputCostPerToken:      rec.GetFloat("input_cost_per_token"),
		OutputCostPerToken:     rec.GetFloat("output_cost_per_token"),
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
		CacheWriteCostPerToken: r.CacheWriteCostPerToken,
		Source:                 r.Source,
		IsOverride:             r.IsOverride,
		UpdatedAt:              r.UpdatedAt,
	}
}
