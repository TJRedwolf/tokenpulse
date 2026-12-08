package protocol

import (
	"strings"
	"testing"
	"time"
)

func TestHashOneWay(t *testing.T) {
	if got := HashOneWay(""); got != "" {
		t.Fatalf("HashOneWay(\"\") = %q, want empty string", got)
	}

	h1 := HashOneWay("/home/user/secret-project")
	h2 := HashOneWay("/home/user/secret-project")
	h3 := HashOneWay("/home/user/other-project")

	if len(h1) != 16 {
		t.Fatalf("len(HashOneWay) = %d, want 16", len(h1))
	}
	if h1 != strings.ToLower(h1) {
		t.Fatalf("HashOneWay = %q, want lowercase hex", h1)
	}
	if h1 != h2 {
		t.Fatalf("HashOneWay not deterministic: %q != %q", h1, h2)
	}
	if h1 == h3 {
		t.Fatalf("HashOneWay collision for distinct inputs: %q", h1)
	}
}

func TestMakeDedupKey(t *testing.T) {
	k1 := MakeDedupKey("dev-1", ToolClaudeCode, "sess-1", "msg-1")
	k2 := MakeDedupKey("dev-1", ToolClaudeCode, "sess-1", "msg-1")
	k3 := MakeDedupKey("dev-1", ToolClaudeCode, "sess-1", "msg-2")
	k4 := MakeDedupKey("ab", "c", "sess-1", "msg-1")
	k5 := MakeDedupKey("a", "bc", "sess-1", "msg-1")

	if len(k1) != 64 {
		t.Fatalf("len(MakeDedupKey) = %d, want 64", len(k1))
	}
	if k1 != strings.ToLower(k1) {
		t.Fatalf("MakeDedupKey = %q, want lowercase hex", k1)
	}
	if k1 != k2 {
		t.Fatalf("MakeDedupKey not deterministic: %q != %q", k1, k2)
	}
	if k1 == k3 {
		t.Fatalf("MakeDedupKey did not differentiate msgID")
	}
	if k4 == k5 {
		t.Fatalf("MakeDedupKey collided on boundary-shifted inputs")
	}
}

func TestValidateUsageRecord(t *testing.T) {
	now := time.Now().UTC()
	validCost := 0.0125
	negCost := -0.5

	valid := func() UsageRecordDTO {
		return UsageRecordDTO{
			DedupKey:         MakeDedupKey("dev-1", ToolClaudeCode, "sess-1", "msg-1"),
			Tool:             ToolClaudeCode,
			Model:            "claude-sonnet-4-20250514",
			InputTokens:      100,
			OutputTokens:     50,
			CacheReadTokens:  20,
			CacheWriteTokens: 10,
			ProjectHash:      HashOneWay("/repo"),
			SessionHash:      HashOneWay("sess-1"),
			RecordedAt:       now,
			CostUSD:          &validCost,
		}
	}

	if err := ValidateUsageRecord(valid()); err != nil {
		t.Fatalf("expected valid record to pass, got: %v", err)
	}

	tests := []struct {
		name   string
		mutate func(*UsageRecordDTO)
	}{
		{"empty dedup_key", func(r *UsageRecordDTO) { r.DedupKey = "" }},
		{"oversized dedup_key", func(r *UsageRecordDTO) { r.DedupKey = strings.Repeat("a", MaxDedupKeyLen+1) }},
		{"empty tool", func(r *UsageRecordDTO) { r.Tool = "   " }},
		{"oversized tool", func(r *UsageRecordDTO) { r.Tool = strings.Repeat("t", MaxToolLen+1) }},
		{"empty model", func(r *UsageRecordDTO) { r.Model = "" }},
		{"oversized model", func(r *UsageRecordDTO) { r.Model = strings.Repeat("m", MaxModelLen+1) }},
		{"oversized project_hash", func(r *UsageRecordDTO) { r.ProjectHash = strings.Repeat("p", MaxHashLen+1) }},
		{"oversized session_hash", func(r *UsageRecordDTO) { r.SessionHash = strings.Repeat("s", MaxHashLen+1) }},
		{"negative input_tokens", func(r *UsageRecordDTO) { r.InputTokens = -1 }},
		{"negative output_tokens", func(r *UsageRecordDTO) { r.OutputTokens = -1 }},
		{"negative cache_read_tokens", func(r *UsageRecordDTO) { r.CacheReadTokens = -1 }},
		{"negative cache_write_tokens", func(r *UsageRecordDTO) { r.CacheWriteTokens = -1 }},
		{"negative cost_usd", func(r *UsageRecordDTO) { r.CostUSD = &negCost }},
		{"zero recorded_at", func(r *UsageRecordDTO) { r.RecordedAt = time.Time{} }},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := valid()
			tc.mutate(&rec)
			if err := ValidateUsageRecord(rec); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}
