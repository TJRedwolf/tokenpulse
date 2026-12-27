package pricing

import (
	"sort"
	"strings"
)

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
		model := strings.TrimSpace(k)
		if model == "" {
			continue
		}
		r.Model = model
		lk := strings.ToLower(model)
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
	norm := strings.ToLower(strings.TrimSpace(raw))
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
