package fx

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
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultPrimaryURL is a free, no-key daily FX endpoint covering all supported currencies including TWD.
	DefaultPrimaryURL = "https://open.er-api.com/v6/latest/USD"
	// DefaultFallbackURL is the European Central Bank daily FX endpoint via Frankfurter (covers CNY, EUR, JPY, GBP, HKD).
	DefaultFallbackURL = "https://api.frankfurter.dev/v1/latest?base=USD&symbols=CNY,EUR,JPY,GBP,HKD"

	defaultSyncInterval = 12 * time.Hour
	defaultSyncCooldown = 5 * time.Minute
	maxBodyBytes        = 1 << 20 // 1 MiB
	maxValidRate        = 1_000_000
	maxRedirects        = 3
)

// SupportedCodes lists all non-USD display currencies accepted by TokenPulse.
var SupportedCodes = map[string]struct{}{
	"CNY": {},
	"EUR": {},
	"JPY": {},
	"GBP": {},
	"HKD": {},
	"TWD": {},
}

// Snapshot represents the current resolved server-side FX rates and metadata.
type Snapshot struct {
	Rates       map[string]float64 `json:"fx_rates,omitempty"`
	Sources     map[string]string  `json:"fx_sources,omitempty"`
	UpdatedAt   string             `json:"fx_updated_at,omitempty"`
	SyncEnabled bool               `json:"fx_sync_enabled"`
}

type fxSyncCall struct {
	done chan struct{}
	err  error
}

// Service manages periodic synchronization of USD-based display exchange rates.
type Service struct {
	httpClient   *http.Client
	primaryURL   string
	fallbackURL  string
	syncEnabled  bool
	syncInterval time.Duration
	syncCooldown time.Duration

	mu        sync.RWMutex
	liveRates map[string]float64
	updatedAt time.Time

	syncMu       sync.Mutex
	inFlightSync *fxSyncCall
}

// NewService constructs an FX Service configured from environment variables:
//   - TOKENPULSE_FX_SYNC (default "true"; set "false"/"0"/"no" to disable outbound sync)
//   - TOKENPULSE_FX_URL (optional custom JSON endpoint returning {"rates": {...}})
func NewService() *Service {
	syncEnabled := true
	if raw := strings.TrimSpace(strings.ToLower(os.Getenv("TOKENPULSE_FX_SYNC"))); raw == "false" || raw == "0" || raw == "no" {
		syncEnabled = false
	}

	customURL := strings.TrimSpace(os.Getenv("TOKENPULSE_FX_URL"))
	primaryURL := DefaultPrimaryURL
	fallbackURL := DefaultFallbackURL
	if customURL != "" {
		primaryURL = customURL
		fallbackURL = ""
	}

	return &Service{
		httpClient: &http.Client{
			Timeout:       10 * time.Second,
			CheckRedirect: checkRedirect,
		},
		primaryURL:   primaryURL,
		fallbackURL:  fallbackURL,
		syncEnabled:  syncEnabled,
		syncInterval: defaultSyncInterval,
		syncCooldown: defaultSyncCooldown,
		liveRates:    make(map[string]float64),
	}
}

var errRedirectLimit = fmt.Errorf("stopped after %d redirects", maxRedirects)

func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > maxRedirects {
		return errRedirectLimit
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

// SetSyncCooldown overrides the minimum interval between successful outbound FX syncs (useful for unit tests).
func (s *Service) SetSyncCooldown(d time.Duration) {
	if d < 0 {
		d = 0
	}
	s.mu.Lock()
	s.syncCooldown = d
	s.mu.Unlock()
}

// SetURLs overrides the upstream FX URLs (useful for unit tests).
func (s *Service) SetURLs(primary, fallback string) {
	s.mu.Lock()
	s.primaryURL = strings.TrimSpace(primary)
	s.fallbackURL = strings.TrimSpace(fallback)
	s.mu.Unlock()
}

// SetSyncEnabled overrides whether outbound FX sync is permitted (useful for unit tests).
func (s *Service) SetSyncEnabled(enabled bool) {
	s.mu.Lock()
	s.syncEnabled = enabled
	s.mu.Unlock()
}

// SyncEnabled reports whether automatic/manual outbound FX sync is enabled.
func (s *Service) SyncEnabled() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.syncEnabled
}

// StartSyncLoop launches a background goroutine that refreshes FX rates on startup and every 12h.
func (s *Service) StartSyncLoop(ctx context.Context) {
	if !s.SyncEnabled() {
		return
	}
	go func() {
		runSync := func() {
			reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			if err := s.SyncNow(reqCtx); err != nil {
				log.Printf("[fx] sync skipped/failed (using fallback rates): %v", err)
			}
		}

		runSync()

		ticker := time.NewTicker(s.syncInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				runSync()
			}
		}
	}()
}

// SyncNow immediately fetches fresh FX rates from the configured upstream endpoint(s).
// Concurrent callers coalesce into a single in-flight request, and calls within the
// cooldown window after a recent successful sync return nil using cached rates.
func (s *Service) SyncNow(ctx context.Context) (err error) {
	s.mu.RLock()
	enabled := s.syncEnabled
	primary := s.primaryURL
	fallback := s.fallbackURL
	client := s.httpClient
	cooldown := s.syncCooldown
	updatedAt := s.updatedAt
	s.mu.RUnlock()

	if !enabled {
		return errors.New("fx sync is disabled")
	}
	if primary == "" {
		return errors.New("fx source url is not configured")
	}
	if cooldown > 0 && !updatedAt.IsZero() && time.Since(updatedAt) < cooldown {
		return nil
	}

	s.syncMu.Lock()
	s.mu.RLock()
	cooldown = s.syncCooldown
	updatedAt = s.updatedAt
	s.mu.RUnlock()
	if cooldown > 0 && !updatedAt.IsZero() && time.Since(updatedAt) < cooldown {
		s.syncMu.Unlock()
		return nil
	}
	if call := s.inFlightSync; call != nil {
		s.syncMu.Unlock()
		select {
		case <-call.done:
			return call.err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	call := &fxSyncCall{done: make(chan struct{})}
	s.inFlightSync = call
	s.syncMu.Unlock()

	defer func() {
		call.err = err
		s.syncMu.Lock()
		s.inFlightSync = nil
		s.syncMu.Unlock()
		close(call.done)
	}()

	rates, fetchErr := fetchRatesFromURL(ctx, client, primary)
	if fetchErr != nil && fallback != "" {
		if fbRates, fbErr := fetchRatesFromURL(ctx, client, fallback); fbErr == nil && len(fbRates) > 0 {
			rates = fbRates
			fetchErr = nil
		}
	}
	if fetchErr != nil {
		return fetchErr
	}
	if len(rates) == 0 {
		return errors.New("upstream returned no supported currency rates")
	}

	s.mu.Lock()
	for code, val := range rates {
		s.liveRates[code] = val
	}
	s.updatedAt = time.Now().UTC()
	s.mu.Unlock()
	return nil
}

// Snapshot merges live synced rates with optional TOKENPULSE_FX_RATES env overrides
// (environment overrides always take precedence over live synced rates).
func (s *Service) Snapshot(envRaw string) Snapshot {
	envRates := ParseEnvRates(envRaw)

	s.mu.RLock()
	syncEnabled := s.syncEnabled
	updatedAt := s.updatedAt
	rates := make(map[string]float64, len(s.liveRates)+len(envRates))
	sources := make(map[string]string, len(s.liveRates)+len(envRates))
	for code, val := range s.liveRates {
		rates[code] = val
		sources[code] = "live"
	}
	s.mu.RUnlock()

	for code, val := range envRates {
		rates[code] = val
		sources[code] = "env"
	}

	snap := Snapshot{
		SyncEnabled: syncEnabled,
	}
	if len(rates) > 0 {
		snap.Rates = rates
		snap.Sources = sources
	}
	if !updatedAt.IsZero() {
		snap.UpdatedAt = updatedAt.UTC().Format(time.RFC3339)
	}
	return snap
}

// ParseEnvRates parses an optional comma-separated TOKENPULSE_FX_RATES string
// such as "CNY=7.25,EUR=0.92,JPY=154". Supported rates must remain positive after rounding to four decimal places.
func ParseEnvRates(raw string) map[string]float64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	out := make(map[string]float64)
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		k, v, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		code := strings.ToUpper(strings.TrimSpace(k))
		if _, valid := SupportedCodes[code]; !valid {
			continue
		}
		rate, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil {
			continue
		}
		if rounded, ok := normalizeRate(rate); ok {
			out[code] = rounded
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func isValidRate(rate float64) bool {
	return !math.IsNaN(rate) && !math.IsInf(rate, 0) && rate > 0 && rate <= maxValidRate
}

func normalizeRate(rate float64) (float64, bool) {
	if !isValidRate(rate) {
		return 0, false
	}
	rounded := math.Round(rate*10000) / 10000
	return rounded, rounded > 0
}

type fxPayload struct {
	Rates           map[string]float64 `json:"rates"`
	ConversionRates map[string]float64 `json:"conversion_rates"`
}

// HTTP errors may contain the full source URL or upstream text. Only wrap known safe causes.
func upstreamError(message string, err error) error {
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded, errRedirectLimit} {
		if errors.Is(err, cause) {
			return fmt.Errorf("%s: %w", message, cause)
		}
	}
	return errors.New(message)
}

func fetchRatesFromURL(ctx context.Context, client *http.Client, targetURL string) (map[string]float64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, errors.New("invalid fx source URL")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "TokenPulse-Hub")

	resp, err := client.Do(req)
	if err != nil {
		return nil, upstreamError("request failed", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("upstream returned HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if err != nil {
		return nil, upstreamError("read response failed", err)
	}
	if int64(len(body)) > maxBodyBytes {
		return nil, errors.New("upstream response exceeded size limit")
	}

	var payload fxPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, errors.New("invalid upstream JSON")
	}
	rawRates := payload.Rates
	if len(rawRates) == 0 {
		rawRates = payload.ConversionRates
	}

	out := make(map[string]float64, len(SupportedCodes))
	for rawCode, val := range rawRates {
		code := strings.ToUpper(strings.TrimSpace(rawCode))
		if _, ok := SupportedCodes[code]; !ok {
			continue
		}
		if rounded, ok := normalizeRate(val); ok {
			out[code] = rounded
		}
	}
	if len(out) == 0 {
		return nil, errors.New("no supported rates found in payload")
	}
	return out, nil
}
