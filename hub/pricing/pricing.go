package pricing

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/pocketbase/core"
)

// DefaultLiteLLMURL is the upstream LiteLLM model pricing manifest.
const DefaultLiteLLMURL = "https://raw.githubusercontent.com/BerriAI/litellm/main/model_prices_and_context_window.json"

const (
	maxLiteLLMBodyBytes = 32 << 20 // 32 MiB
	maxPricingRedirects = 3
)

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

type prefixEntry struct {
	key  string
	rate ModelRate
}

type lookupCacheEntry struct {
	rate ModelRate
	ok   bool
}

const maxLookupCacheEntries = 4096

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
	syncMu sync.Mutex

	pendingVersion int64

	beforeListPricesPublish func()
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
		app: app,
		httpClient: &http.Client{
			Timeout:       15 * time.Second,
			CheckRedirect: checkPricingRedirect,
		},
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

// SetHTTPTransport overrides the LiteLLM HTTP transport (useful for testing).
func (s *Service) SetHTTPTransport(transport http.RoundTripper) {
	if transport == nil {
		return
	}
	s.mu.Lock()
	client := *s.httpClient
	client.Transport = transport
	s.httpClient = &client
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
			model := strings.TrimSpace(rec.GetString("model"))
			if !isValidModelName(model) {
				continue
			}
			rate := recordToRate(rec)
			rate.Model = model
			rates[model] = rate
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

func checkPricingRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > maxPricingRedirects {
		return fmt.Errorf("stopped after %d redirects", maxPricingRedirects)
	}
	if req == nil || req.URL == nil {
		return errors.New("invalid redirect URL")
	}
	scheme := strings.ToLower(req.URL.Scheme)
	if scheme != "http" && scheme != "https" {
		return errors.New("redirect to non-HTTP URL blocked")
	}
	if len(via) > 0 && via[len(via)-1].URL != nil {
		if strings.EqualFold(via[len(via)-1].URL.Scheme, "https") && scheme != "https" {
			return errors.New("HTTPS downgrade redirect blocked")
		}
		if via[0].URL != nil && !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
			req.Header.Del("Authorization")
		}
	}
	return nil
}

// UpsertManualPrice creates or updates a manual model price override.
func (s *Service) UpsertManualPrice(req protocol.UpdateModelPriceRequest) (protocol.ModelPriceDTO, error) {
	model := strings.TrimSpace(req.Model)
	if !isValidModelName(model) {
		return protocol.ModelPriceDTO{}, fmt.Errorf("invalid model name")
	}
	if !isValidCost(req.InputCostPerToken) ||
		!isValidCost(req.OutputCostPerToken) ||
		!isValidCost(req.CacheReadCostPerToken) ||
		!isValidCost(req.CacheWriteCostPerToken) {
		return protocol.ModelPriceDTO{}, fmt.Errorf("cost per token must be finite and between 0 and %.2f USD", maxCostPerTokenUSD)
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

	preTargets, err := s.resolveRecalculateTargets(context.Background(), model)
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

	postTargets, err := s.resolveRecalculateTargets(context.Background(), model)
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
	if _, err := s.recalculateTargetModels(context.Background(), targets); err != nil {
		return fmt.Errorf("recalculate costs after reset for %s: %w", model, err)
	}
	s.notifyPricingChanged()
	return nil
}

// ListPrices returns all stored model prices sorted alphabetically by model name.
// Results are served from an in-memory sorted snapshot invalidated on any model_prices change.
func (s *Service) ListPrices() ([]protocol.ModelPriceDTO, error) {
	for attempt := 0; attempt < 3; attempt++ {
		s.mu.RLock()
		if s.dbPricesValid {
			out := slices.Clone(s.dbPrices)
			s.mu.RUnlock()
			return out, nil
		}
		revision := s.modelPricesRevision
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

		s.mu.RLock()
		beforePublish := s.beforeListPricesPublish
		s.mu.RUnlock()
		if beforePublish != nil {
			beforePublish()
		}

		s.mu.Lock()
		if s.modelPricesRevision != revision {
			s.mu.Unlock()
			continue
		}
		s.dbPrices = out
		s.dbPricesValid = true
		s.mu.Unlock()

		return slices.Clone(out), nil
	}
	return nil, errors.New("model_prices changed concurrently while listing prices")
}

// SetBeforeListPricesPublishHookForTest installs a test hook immediately before
// ListPrices publishes a database snapshot into its in-memory cache.
func (s *Service) SetBeforeListPricesPublishHookForTest(fn func()) {
	s.mu.Lock()
	s.beforeListPricesPublish = fn
	s.mu.Unlock()
}

func recordToRate(rec *core.Record) ModelRate {
	return ModelRate{
		Model:                  strings.TrimSpace(rec.GetString("model")),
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
