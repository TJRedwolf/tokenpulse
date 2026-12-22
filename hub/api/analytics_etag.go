package api

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

func ensureVaryHeader(h http.Header, value string) {
	var merged []string
	for _, existing := range h.Values("Vary") {
		for _, part := range strings.Split(existing, ",") {
			trimmed := strings.TrimSpace(part)
			if trimmed == "" {
				continue
			}
			if strings.EqualFold(trimmed, value) {
				return
			}
			merged = append(merged, trimmed)
		}
	}
	merged = append(merged, value)
	h.Set("Vary", strings.Join(merged, ", "))
}

func truncateRFC3339ToHour(ts string) string {
	if len(ts) >= 13 {
		return ts[:13]
	}
	return ts
}

// computeAnalyticsWeakETag computes a weak ETag W/"<16-hex-sha256>" over the semantically
// significant analytics payload, normalizing sub-hour rolling wall-clock boundaries and
// clock-derived burn rate so silent 30s polls on rolling ranges return 304 Not Modified
// when underlying usage and device state have not changed.
func computeAnalyticsWeakETag(resp protocol.AnalyticsResponse) (string, error) {
	normalized := resp
	normalized.Period.From = truncateRFC3339ToHour(normalized.Period.From)
	normalized.Period.To = truncateRFC3339ToHour(normalized.Period.To)
	normalized.KPI.BurnRateTokensPerHour = 0
	if normalized.Previous != nil {
		prev := *normalized.Previous
		prev.Period.From = truncateRFC3339ToHour(prev.Period.From)
		prev.Period.To = truncateRFC3339ToHour(prev.Period.To)
		prev.KPI.BurnRateTokensPerHour = 0
		normalized.Previous = &prev
	}
	hasher := sha256.New()
	if err := json.NewEncoder(hasher).Encode(normalized); err != nil {
		return "", err
	}
	var sum [sha256.Size]byte
	hasher.Sum(sum[:0])
	return fmt.Sprintf(`W/"%x"`, sum[:8]), nil
}

func stripWeakETagPrefix(tag string) (string, bool) {
	tag = strings.TrimSpace(tag)
	if strings.HasPrefix(tag, "W/") {
		tag = tag[2:]
	}
	if len(tag) >= 2 && tag[0] == '"' && tag[len(tag)-1] == '"' {
		return tag, true
	}
	return "", false
}

func matchesIfNoneMatch(headerVal, currentETag string) bool {
	headerVal = strings.TrimSpace(headerVal)
	if headerVal == "" || currentETag == "" {
		return false
	}
	targetOpaque, ok := stripWeakETagPrefix(currentETag)
	if !ok {
		return false
	}
	inQuote := false
	start := 0
	for i := 0; i <= len(headerVal); i++ {
		if i < len(headerVal) {
			if headerVal[i] == '"' {
				inQuote = !inQuote
				continue
			}
			if headerVal[i] != ',' || inQuote {
				continue
			}
		}
		token := strings.TrimSpace(headerVal[start:i])
		start = i + 1
		if token == "*" {
			return true
		}
		if opaque, valid := stripWeakETagPrefix(token); valid && opaque == targetOpaque {
			return true
		}
	}
	return false
}
