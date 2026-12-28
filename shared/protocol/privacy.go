package protocol

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// Strict field length bounds to prevent smuggling prompts, code, or secrets.
	MaxDedupKeyLen = 64
	MaxToolLen     = 32
	MaxModelLen    = 128
	MaxHashLen     = 64
	MaxOSDistroLen = 32
	// MaxTokenCount bounds per-record token fields to a realistic upper ceiling
	// (1 billion tokens per single record) far below SQLite's 64-bit integer limit.
	MaxTokenCount int64 = 1_000_000_000
	// MaxBatchTokenTotal bounds the combined token count of one ingest batch
	// (10 billion tokens per batch) to prevent overflow across batch aggregation.
	MaxBatchTokenTotal int64 = 10_000_000_000

	// Bounds for user-defined project hash display aliases.
	MaxProjectAliases   = 128
	MaxProjectAliasLen  = 48
	MaxProjectsPerAlias = 32
)

// HashOneWay returns a 16-character lowercase SHA-256 hex prefix for non-reversible
// project or session hashing. An empty input returns an empty string.
func HashOneWay(s string) string {
	if s == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(s))
	var hexBuf [16]byte
	hex.Encode(hexBuf[:], sum[:8])
	return string(hexBuf[:])
}

// MakeDedupKey computes a deterministic 64-character lowercase SHA-256 hex key
// from the given record identity components.
func MakeDedupKey(deviceID, tool, sessionID, msgID string) string {
	totalLen := len(deviceID) + len(tool) + len(sessionID) + len(msgID) + 4
	var stackBuf [256]byte
	var buf []byte
	if totalLen <= len(stackBuf) {
		buf = stackBuf[:0]
	} else {
		buf = make([]byte, 0, totalLen)
	}
	buf = append(buf, deviceID...)
	buf = append(buf, 0)
	buf = append(buf, tool...)
	buf = append(buf, 0)
	buf = append(buf, sessionID...)
	buf = append(buf, 0)
	buf = append(buf, msgID...)
	buf = append(buf, 0)
	sum := sha256.Sum256(buf)
	var hexBuf [64]byte
	hex.Encode(hexBuf[:], sum[:])
	return string(hexBuf[:])
}

// ValidateUsageRecord verifies that a UsageRecordDTO contains required metadata,
// non-negative token counts, a non-zero timestamp, and adheres to strict length bounds.
func ValidateUsageRecord(r UsageRecordDTO) error {
	if strings.TrimSpace(r.DedupKey) == "" {
		return errors.New("dedup_key must not be empty")
	}
	if len(r.DedupKey) > MaxDedupKeyLen {
		return fmt.Errorf("dedup_key exceeds max length %d", MaxDedupKeyLen)
	}
	if hasControlOrInvalidUTF8(r.DedupKey) {
		return errors.New("dedup_key must be valid UTF-8 without control characters")
	}

	if strings.TrimSpace(r.Tool) == "" {
		return errors.New("tool must not be empty")
	}
	if len(r.Tool) > MaxToolLen {
		return fmt.Errorf("tool exceeds max length %d", MaxToolLen)
	}
	if hasControlOrInvalidUTF8(r.Tool) {
		return errors.New("tool must be valid UTF-8 without control characters")
	}

	if strings.TrimSpace(r.Model) == "" {
		return errors.New("model must not be empty")
	}
	if len(r.Model) > MaxModelLen {
		return fmt.Errorf("model exceeds max length %d", MaxModelLen)
	}
	if hasControlOrInvalidUTF8(r.Model) {
		return errors.New("model must be valid UTF-8 without control characters")
	}

	if len(r.ProjectHash) > MaxHashLen {
		return fmt.Errorf("project_hash exceeds max length %d", MaxHashLen)
	}
	if r.ProjectHash != "" && !IsValidProjectHash(r.ProjectHash) {
		return errors.New("project_hash must be 16 lowercase hex characters")
	}
	if len(r.SessionHash) > MaxHashLen {
		return fmt.Errorf("session_hash exceeds max length %d", MaxHashLen)
	}
	if r.SessionHash != "" && !IsValidProjectHash(r.SessionHash) {
		return errors.New("session_hash must be 16 lowercase hex characters")
	}

	if r.InputTokens < 0 || r.OutputTokens < 0 || r.CacheReadTokens < 0 || r.CacheWriteTokens < 0 {
		return errors.New("token counts must be non-negative")
	}
	if r.InputTokens > MaxTokenCount || r.OutputTokens > MaxTokenCount || r.CacheReadTokens > MaxTokenCount || r.CacheWriteTokens > MaxTokenCount {
		return fmt.Errorf("token count exceeds max bound %d", MaxTokenCount)
	}

	if r.CostUSD != nil {
		if math.IsNaN(*r.CostUSD) || math.IsInf(*r.CostUSD, 0) || *r.CostUSD < 0 {
			return errors.New("cost_usd must be a finite non-negative number")
		}
	}

	if r.RecordedAt.IsZero() {
		return errors.New("recorded_at must not be zero")
	}
	if year := r.RecordedAt.UTC().Year(); year < 1970 || year > 2200 {
		return errors.New("recorded_at is out of range")
	}

	return nil
}

func hasControlOrInvalidUTF8(s string) bool {
	if !utf8.ValidString(s) {
		return true
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

// IsValidProjectHash reports whether s is a 16-character lowercase hexadecimal project hash.
func IsValidProjectHash(s string) bool {
	if len(s) != 16 {
		return false
	}
	for i := 0; i < 16; i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

// ValidateProjectAliases validates and normalizes a map of 16-hex project hashes to human-readable aliases.
// Keys must match ^[0-9a-f]{16}$; values are trimmed first, empty values are omitted, Unicode
// control characters remaining after trimming and values longer than MaxProjectAliasLen runes are
// rejected, and total entries (<= MaxProjectAliases) and hashes sharing any single alias
// (<= MaxProjectsPerAlias) are bounded. strings.TrimSpace removes Unicode whitespace such as U+0085
// at the edges before control-character validation.
func ValidateProjectAliases(aliases map[string]string) (map[string]string, error) {
	if len(aliases) == 0 {
		return map[string]string{}, nil
	}
	out := make(map[string]string, len(aliases))
	aliasCounts := make(map[string]int)
	for hash, raw := range aliases {
		if !IsValidProjectHash(hash) {
			return nil, fmt.Errorf("invalid project hash %q", hash)
		}
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if !utf8.ValidString(trimmed) {
			return nil, fmt.Errorf("project alias for %q must be valid UTF-8", hash)
		}
		for _, r := range trimmed {
			if unicode.IsControl(r) {
				return nil, fmt.Errorf("project alias for %q contains control characters", hash)
			}
		}
		if utf8.RuneCountInString(trimmed) > MaxProjectAliasLen {
			return nil, fmt.Errorf("project alias for %q exceeds max length %d", hash, MaxProjectAliasLen)
		}
		aliasCounts[trimmed]++
		if aliasCounts[trimmed] > MaxProjectsPerAlias {
			return nil, fmt.Errorf("too many projects sharing alias %q (max %d)", trimmed, MaxProjectsPerAlias)
		}
		out[hash] = trimmed
		if len(out) > MaxProjectAliases {
			return nil, fmt.Errorf("too many project aliases (max %d)", MaxProjectAliases)
		}
	}
	return out, nil
}

// SanitizeOSDistro normalizes a Linux distribution identifier (e.g. from /etc/os-release ID=)
// to lowercase ASCII [a-z0-9._-] capped at MaxOSDistroLen bytes.
func SanitizeOSDistro(raw string) string {
	trimmed := strings.ToLower(strings.Trim(strings.TrimSpace(raw), `"'`))
	if trimmed == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(trimmed))
	for i := 0; i < len(trimmed) && b.Len() < MaxOSDistroLen; i++ {
		c := trimmed[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' {
			b.WriteByte(c)
		}
	}
	return strings.Trim(b.String(), "._-")
}
