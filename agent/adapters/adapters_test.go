package adapters

import (
	"bufio"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/TJRedwolf/tokenpulse/agent/config"
	"github.com/TJRedwolf/tokenpulse/agent/store"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/klauspost/compress/zstd"
	_ "modernc.org/sqlite"
)

type memOffsetStore struct {
	deviceID string
	offsets  map[string]int64
}

func TestCustomRulesValidationBoundaries(t *testing.T) {
	ruleYAML := func(name, glob, format, model string) []byte {
		return []byte(fmt.Sprintf("custom_rules:\n  - name: %s\n    glob: %s\n    format: %s\n    fields:\n      model: %s\n", name, glob, format, model))
	}

	parsed, err := ParseCustomRules(ruleYAML("my-tool", "logs/*.jsonl", "", "metadata.model"))
	if err != nil {
		t.Fatalf("valid custom rules: %v", err)
	}
	if len(parsed) != 1 || parsed[0].Format != "jsonl" {
		t.Fatalf("parsed rules = %#v, want one jsonl rule", parsed)
	}

	for _, tc := range []struct {
		name string
		data []byte
	}{
		{name: "reserved tool", data: ruleYAML(protocol.ToolCodex, "logs/*.jsonl", "jsonl", "model")},
		{name: "invalid tool", data: ruleYAML("bad name", "logs/*.jsonl", "jsonl", "model")},
		{name: "duplicate tool", data: []byte("custom_rules:\n  - name: my-tool\n    glob: a.jsonl\n    fields:\n      model: model\n  - name: my-tool\n    glob: b.jsonl\n    fields:\n      model: model\n")},
		{name: "invalid glob", data: ruleYAML("my-tool", "logs/[.jsonl", "jsonl", "model")},
		{name: "invalid field path", data: ruleYAML("my-tool", "logs/*.jsonl", "jsonl", "metadata..model")},
		{name: "sqlite format", data: ruleYAML("my-tool", "logs/*.db", "sqlite", "model")},
	} {
		if _, err := ParseCustomRules(tc.data); err == nil {
			t.Errorf("%s: ParseCustomRules unexpectedly succeeded", tc.name)
		}
	}

	if _, err := ParseCustomRules([]byte(strings.Repeat("x", maxCustomRulesFileBytes+1))); err == nil {
		t.Fatal("oversized custom rules file unexpectedly succeeded")
	}
}

func TestNewCustomRulesAdapterFiltersInvalidRules(t *testing.T) {
	fields := config.CustomRuleFields{Model: "model", InputTokens: "input"}
	adapter := NewCustomRulesAdapter([]config.CustomRule{
		{Name: "my-tool", Glob: "*.jsonl", Fields: fields},
		{Name: "my-tool", Glob: "other.jsonl", Fields: fields},
		{Name: protocol.ToolCustom, Glob: "custom.jsonl", Fields: fields},
		{Name: "bad/name", Glob: "bad.jsonl", Fields: fields},
		{Name: "broken-path", Glob: "broken.jsonl", Fields: config.CustomRuleFields{Model: "model..name"}},
	})
	if len(adapter.Rules) != 1 || adapter.Rules[0].Name != "my-tool" {
		t.Fatalf("filtered rules = %#v, want only my-tool", adapter.Rules)
	}
}

func TestCustomRulesNumericAndFieldPathBoundaries(t *testing.T) {
	if got := compileDotPath("metadata..model"); got != nil {
		t.Fatalf("invalid dot path compiled as %#v", got)
	}
	if got := compileDotPath(" metadata.model "); len(got) != 2 || got[0] != "metadata" || got[1] != "model" {
		t.Fatalf("valid dot path compiled as %#v", got)
	}

	fields := compileCustomFields(config.CustomRuleFields{
		Model: "model", InputTokens: "input", OutputTokens: "output",
		CacheReadTokens: "cache_read", CacheWriteTokens: "cache_write",
	})
	rec, ok := extractCustomRecord("device", "my-tool", "session.jsonl", "message", fields, map[string]any{
		"model":       "model-a",
		"input":       math.NaN(),
		"output":      math.Inf(1),
		"cache_read":  -1,
		"cache_write": 3,
	})
	if !ok {
		t.Fatal("numeric boundary record was rejected")
	}
	if rec.InputTokens != 0 || rec.OutputTokens != 0 || rec.CacheReadTokens != 0 || rec.CacheWriteTokens != 3 {
		t.Fatalf("numeric values = %#v, want invalid values zero and cache_write 3", rec)
	}
}

func TestCustomRulesCollectsJSONLFromTemporaryRoot(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "events.jsonl")
	if err := os.WriteFile(path, []byte(`{"model":"model-a","input":4,"output":2}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	adapter := NewCustomRulesAdapter([]config.CustomRule{{
		Name: "my-tool", Glob: "*.jsonl", Format: "jsonl",
		Fields: config.CustomRuleFields{Model: "model", InputTokens: "input", OutputTokens: "output"},
	}})
	records, err := adapter.Collect(context.Background(), []string{dir}, nil)
	if err != nil {
		t.Fatalf("collect custom JSONL: %v", err)
	}
	if len(records) != 1 || records[0].Tool != "my-tool" || records[0].InputTokens != 4 || records[0].OutputTokens != 2 {
		t.Fatalf("collected records = %#v, want one my-tool record", records)
	}
}

func newMemStore() *memOffsetStore {
	return &memOffsetStore{
		deviceID: "test-device-1",
		offsets:  make(map[string]int64),
	}
}

func (m *memOffsetStore) GetOffset(path string) int64      { return m.offsets[path] }
func (m *memOffsetStore) SetOffset(path string, off int64) { m.offsets[path] = off }
func (m *memOffsetStore) DeviceID() string                 { return m.deviceID }

func assertNoSecretLeak(t *testing.T, recs []protocol.UsageRecordDTO) {
	t.Helper()
	raw, err := json.Marshal(recs)
	if err != nil {
		t.Fatalf("marshal records failed: %v", err)
	}
	s := string(raw)
	for _, forbidden := range []string{
		"SECRET_PROMPT_DO_NOT_LEAK",
		"SECRET_RESPONSE_DO_NOT_LEAK",
		"sk-live-secret-api-key-99999",
		"/Users/alice/secret-repo",
		"secret-raw-session-id",
	} {
		if strings.Contains(s, forbidden) {
			t.Fatalf("privacy violation: serialized records leaked %q", forbidden)
		}
	}
	for _, r := range recs {
		if err := protocol.ValidateUsageRecord(r); err != nil {
			t.Fatalf("invalid UsageRecordDTO %+v: %v", r, err)
		}
	}
}

func writeFixture(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
}

func writeZstdFixture(t *testing.T, path, content string) {
	t.Helper()
	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatalf("zstd.NewWriter: %v", err)
	}
	compressed := enc.EncodeAll([]byte(content), nil)
	_ = enc.Close()
	writeFixture(t, path, string(compressed))
}

func seedSQLite(t *testing.T, dbPath, query string, args ...any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("sql.Open %s: %v", dbPath, err)
	}
	defer db.Close()
	if _, err := db.Exec(query, args...); err != nil {
		t.Fatalf("seed sqlite %s: %v", dbPath, err)
	}
}

func TestCollectWithDiagnostics(test *testing.T) {
	for _, sample := range []struct {
		adapter AgentAdapter
		prefix  string
		suffix  string
	}{
		{&ClaudeCodeAdapter{}, `{"message":{"model":"fixture","usage":{"input_tokens":`, `}}}`},
		{&CodexAdapter{}, `{"payload":{"info":{"last_token_usage":{"input_tokens":`, `}}}}`},
		{NewKimiAdapter(), `{"model":"fixture","usage":{"input_tokens":`, `}}`},
	} {
		test.Run(sample.adapter.Name(), func(test *testing.T) {
			dir := test.TempDir()
			path := filepath.Join(dir, "wire.jsonl")
			state := newMemStore()
			check := func(wantRecords, wantErrors int) {
				test.Helper()
				records, stats, err := CollectWithDiagnostics(test.Context(), sample.adapter, []string{dir}, state)
				if err != nil || len(records) != wantRecords || stats.ReadErrors != 0 || stats.ParseErrors == nil || *stats.ParseErrors != wantErrors {
					test.Fatalf("records %d, diagnostics %+v, err %v", len(records), stats, err)
				}
			}
			complete := strings.Join([]string{
				`{"type":"user","message":"usage"}`,
				`{"type":"user","message":"usage","model":false,"usage":null}`,
				`{"event":"token","model":`,
				`{"type":"token_count","payload":{"info":null}}`,
				sample.prefix + "0" + sample.suffix,
				sample.prefix + `"bad"` + sample.suffix,
				sample.prefix,
				"",
			}, "\n")
			writeFixture(test, path, complete+sample.prefix)
			check(0, 2)
			if state.GetOffset(path) != int64(len(complete)) {
				test.Fatal("pending line must not advance the checkpoint")
			}
			check(0, 0)
			writeFixture(test, path, complete+sample.prefix+"7"+sample.suffix+"\n")
			check(1, 0)
		})
	}
	_, stats, err := CollectWithDiagnostics(test.Context(), &CursorAdapter{}, []string{test.TempDir()}, newMemStore())
	if err != nil || stats.ParseErrors != nil || stats.ReadErrors != 0 {
		test.Fatalf("basic adapter reported unsupported parser diagnostics: %+v, %v", stats, err)
	}
}

func TestDiagnosticsSharedRoot(test *testing.T) {
	dir := test.TempDir()
	path := filepath.Join(dir, "log.jsonl")
	state, err := store.Open(filepath.Join(test.TempDir(), "state.json"))
	if err != nil {
		test.Fatal(err)
	}
	check := func(adapter AgentAdapter, wantRecords, wantErrors int) {
		test.Helper()
		checkpoint := state.BeginCollection(adapter.Name(), store.SharedRoots)
		records, stats, err := CollectWithDiagnostics(test.Context(), adapter, []string{dir}, checkpoint)
		if err != nil || len(records) != wantRecords || stats.ParseErrors == nil || *stats.ParseErrors != wantErrors {
			test.Fatalf("%s records %d, diagnostics %+v, err %v", adapter.Name(), len(records), stats, err)
		}
		checkpoint.Commit(records)
	}
	invalid := `{"model":"fixture","usage":{"input_tokens":"bad"}}` + "\n"
	valid := `{"model":"fixture","usage":{"input_tokens":15}}` + "\n"
	writeFixture(test, path, invalid)
	check(NewOMPAdapter(), 0, 0)
	writeFixture(test, path, invalid+valid)
	check(NewOMPAdapter(), 1, 0)
	writeFixture(test, path, invalid+valid+invalid)
	check(&CodexAdapter{}, 0, 0)
	check(NewOMPAdapter(), 0, 1)
	encoder, err := zstd.NewWriter(nil)
	if err != nil {
		test.Fatal(err)
	}
	defer encoder.Close()
	archive := filepath.Join(dir, "session.jsonl.zst")
	writeFixture(test, archive, string(encoder.EncodeAll([]byte(valid), nil)))
	check(&CodexAdapter{}, 1, 0)
	writeFixture(test, archive, string(encoder.EncodeAll([]byte(invalid+invalid), nil)))
	check(&CodexAdapter{}, 0, 2)
	check(&CodexAdapter{}, 0, 0)
}

func TestDiagnosticsCodexArchive(test *testing.T) {
	path := filepath.Join(test.TempDir(), "session.jsonl.zst")
	state := newMemStore()
	check := func(wantRead, wantParse int) {
		test.Helper()
		_, stats, err := CollectWithDiagnostics(test.Context(), &CodexAdapter{}, []string{path}, state)
		if err != nil || stats.ReadErrors != wantRead || stats.ParseErrors == nil || *stats.ParseErrors != wantParse {
			test.Fatalf("archive diagnostics %+v, err %v", stats, err)
		}
	}
	writeFixture(test, path, "broken")
	check(1, 0)
	encoder, err := zstd.NewWriter(nil)
	if err != nil {
		test.Fatal(err)
	}
	defer encoder.Close()
	malformed := `{"usage":{"input_tokens":"bad"}}` + "\n"
	partial := `{"usage":{"input_tokens":`
	writeFixture(test, path, string(encoder.EncodeAll([]byte(malformed+malformed+partial), nil)))
	if err := scanCodexZstd(test.Context(), path, state, int64(len(malformed)), func([]byte, int64, bool) error { return nil }); err != nil {
		test.Fatal(err)
	}
	check(0, 1)
	check(0, 0)
}

func TestClaudeCodeAdapterAndIncrementalResume(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "proj-a", "session-1.jsonl")
	line1 := `{"type":"user","sessionId":"secret-raw-session-id","cwd":"/Users/alice/secret-repo","timestamp":"2026-12-01T10:00:00Z","message":{"content":"SECRET_PROMPT_DO_NOT_LEAK","apiKey":"sk-live-secret-api-key-99999"}}` + "\n"
	line2 := `{"type":"assistant","sessionId":"secret-raw-session-id","cwd":"/Users/alice/secret-repo","timestamp":"2026-12-01T10:00:05Z","uuid":"u1","message":{"id":"msg-1","model":"claude-sonnet-4-20250514","content":[{"type":"text","text":"SECRET_RESPONSE_DO_NOT_LEAK"}],"usage":{"input_tokens":120,"output_tokens":45,"cache_read_input_tokens":300,"cache_creation_input_tokens":50}}}` + "\n"
	writeFixture(t, logPath, line1+line2)

	adapter := &ClaudeCodeAdapter{}
	det := adapter.Detect([]string{dir})
	if !det.Detected || !det.Readable || det.FileCount != 1 {
		t.Fatalf("unexpected DetectResult: %+v", det)
	}

	st := newMemStore()
	recs, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil {
		t.Fatalf("Collect failed: %v", err)
	}
	if len(recs) != 1 {
		t.Fatalf("expected 1 record, got %d", len(recs))
	}
	assertNoSecretLeak(t, recs)

	r := recs[0]
	if r.Tool != protocol.ToolClaudeCode || r.Model != "claude-sonnet-4-20250514" ||
		r.InputTokens != 120 || r.OutputTokens != 45 || r.CacheReadTokens != 300 || r.CacheWriteTokens != 50 {
		t.Fatalf("unexpected record values: %+v", r)
	}
	if r.ProjectHash != protocol.HashOneWay("/Users/alice/secret-repo") ||
		r.SessionHash != protocol.HashOneWay("secret-raw-session-id") {
		t.Fatalf("unexpected hashes: %+v", r)
	}

	// Second collect with no new data returns 0 records.
	recs2, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil {
		t.Fatalf("second Collect failed: %v", err)
	}
	if len(recs2) != 0 {
		t.Fatalf("expected 0 records on unchanged file, got %d", len(recs2))
	}

	// Append a new line -> incremental resume collects only the new line.
	line3 := `{"type":"assistant","sessionId":"secret-raw-session-id","cwd":"/Users/alice/secret-repo","timestamp":"2026-12-01T10:01:00Z","uuid":"u2","message":{"id":"msg-2","model":"claude-sonnet-4-20250514","usage":{"input_tokens":10,"output_tokens":20}}}` + "\n"
	f, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatalf("OpenFile failed: %v", err)
	}
	_, _ = f.WriteString(line3)
	_ = f.Close()

	recs3, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil {
		t.Fatalf("third Collect failed: %v", err)
	}
	if len(recs3) != 1 || recs3[0].OutputTokens != 20 {
		t.Fatalf("expected 1 incremental record, got %+v", recs3)
	}
}

func TestJSONLTruncateAndRefill(test *testing.T) {
	for _, adapter := range []AgentAdapter{&ClaudeCodeAdapter{}, &CodexAdapter{}} {
		test.Run(adapter.Name(), func(test *testing.T) {
			parent := test.TempDir()
			path := filepath.Join(parent, "session.jsonl")
			state, err := store.Open(filepath.Join(test.TempDir(), "state.json"))
			if err != nil {
				test.Fatal(err)
			}
			collect := func(content string) []protocol.UsageRecordDTO {
				test.Helper()
				writeFixture(test, path, content)
				checkpoint := state.BeginCollection(adapter.Name(), store.ToolRoots)
				records, err := adapter.Collect(test.Context(), []string{parent}, checkpoint)
				if err != nil {
					test.Fatal(err)
				}
				checkpoint.Commit(records)
				if offset := state.BeginCollection(adapter.Name(), store.ToolRoots).GetOffset(path); offset != int64(len(content)) {
					test.Fatalf("offset = %d after reading %d bytes", offset, len(content))
				}
				return records
			}
			fixture := `{"sessionId":"session-a","message":{"id":"msg-1","model":"fixture","usage":{"input_tokens":10}}}` + "\n"
			if adapter.Name() == protocol.ToolCodex {
				fixture = `{"type":"session_meta","payload":{"id":"session-a","model":"fixture"}}` + "\n" +
					`{"type":"event_msg","payload":{"info":{"last_token_usage":{"input_tokens":10},"total_token_usage":{"input_tokens":10}}}}` + "\n"
			}
			if initial := collect(fixture); len(initial) != 1 {
				test.Fatalf("initial records = %d", len(initial))
			}
			if empty := collect(""); len(empty) != 0 {
				test.Fatalf("empty file returned %d records", len(empty))
			}
			if codex, ok := adapter.(*CodexAdapter); ok {
				if _, cached := codex.metaCache[path]; cached {
					test.Fatal("truncated session still cached")
				}
			}
			refill := strings.ReplaceAll(fixture, "session-a", "session-b")
			if records := collect(refill); len(records) != 1 || records[0].SessionHash != protocol.HashOneWay("session-b") {
				test.Fatalf("unexpected records after refill: %+v", records)
			}
		})
	}
}

// Replacements sharing the entire legacy prefix must still be detected.
const fileFingerprintBytes = 4096

func TestJSONLSessionAdaptersVerifyReadPrefix(t *testing.T) {
	for _, tc := range []struct {
		newAdapter func() AgentAdapter
		file, log  string
	}{
		{func() AgentAdapter { return &CodexAdapter{} }, "rollout.jsonl",
			`{"type":"session_meta","payload":{"id":"%s","model":"fixture"}}
{"id":"one","usage":{"input_tokens":%d}}
`},
		{func() AgentAdapter { return &CopilotAdapter{} }, "events.jsonl",
			`{"name":"chat","traceId":"trace","spanId":"one","attributes":{"gen_ai.conversation.id":"%s","gen_ai.usage.input_tokens":%d}}
`},
		{func() AgentAdapter { return &PiAdapter{} }, "session.jsonl",
			`{"type":"session","id":"%s","timestamp":1700000000}
{"type":"usage","id":"one","timestamp":1700000001,"model":"fixture","usage":{"input":%d}}
`},
		{func() AgentAdapter { return &GrokAdapter{} }, "updates.jsonl",
			`{"method":"session/update","params":{"sessionId":"%s","totalTokens":%d}}
`},
		{func() AgentAdapter { return &LiveAgentAdapter{} }, "session.jsonl",
			`{"type":"session_meta","payload":{"id":"%s","model":"fixture","fork_seq":1}}
{"type":"message","payload":{"seq":2,"message":{"id":"one","usage":{"input_tokens":%d}}}}
`},
	} {
		for _, scenario := range []string{"append", "equal", "longer", "truncate", "restart"} {
			t.Run(tc.newAdapter().Name()+"/"+scenario, func(t *testing.T) {
				dir := t.TempDir()
				path := filepath.Join(dir, tc.file)
				statePath := filepath.Join(t.TempDir(), "state.json")
				st, err := store.Open(statePath)
				if err != nil {
					t.Fatal(err)
				}
				a := tc.newAdapter()
				collect := func(session string, tokens int64) string {
					t.Helper()
					cp := st.BeginCollection(a.Name(), store.ToolRoots)
					recs, err := a.Collect(t.Context(), []string{dir}, cp)
					if err != nil {
						t.Fatal(err)
					}
					cp.Commit(recs)
					if tokens == 0 && len(recs) == 0 {
						return ""
					}
					if len(recs) != 1 || recs[0].InputTokens != tokens || recs[0].SessionHash != protocol.HashOneWay(session) {
						t.Fatalf("want %d tokens for %s, got %+v", tokens, session, recs)
					}
					assertNoSecretLeak(t, recs)
					return recs[0].DedupKey
				}
				prefix := strings.Repeat(" ", fileFingerprintBytes) + "\n"
				original := prefix + fmt.Sprintf(tc.log, "session-a", 71)
				writeFixture(t, path, original)
				first := collect("session-a", 71)
				collect("", 0)
				// Stale Copilot coverage, Pi start time or LiveAgent fork sequence would hide the new usage.
				replacement := strings.NewReplacer("chat", "span", "1700000000", "null      ", "1700000001", "1600000001",
					`"fork_seq":1`, `"fork_seq":0`, `"seq":2`, `"seq":1`).Replace(prefix + fmt.Sprintf(tc.log, "session-b", 31))
				if len(original) != len(replacement) {
					t.Fatal("replacement must preserve file size")
				}
				switch scenario {
				case "append":
					f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
					if err != nil {
						t.Fatal(err)
					}
					_, err = f.WriteString(strings.ReplaceAll(fmt.Sprintf(tc.log, "session-a", 82), "one", "two"))
					if closeErr := f.Close(); err != nil || closeErr != nil {
						t.Fatalf("append: %v, close: %v", err, closeErr)
					}
					want := int64(82)
					if a.Name() == protocol.ToolGrok {
						want -= 71
					}
					collect("session-a", want)
					collect("", 0)
					return
				case "longer":
					replacement += "\n"
				case "truncate":
					writeFixture(t, path, "")
					collect("", 0)
					if got := st.BeginCollection(a.Name(), store.ToolRoots).GetOffset(path); got != 0 {
						t.Fatalf("offset after truncation = %d", got)
					}
				case "restart":
					if err := st.Save(); err != nil {
						t.Fatal(err)
					}
					st, err = store.Open(statePath)
					if err != nil {
						t.Fatal(err)
					}
					a = tc.newAdapter()
					collect("", 0)
				}
				writeFixture(t, path+".new", replacement)
				if err := os.Rename(path+".new", path); err != nil {
					t.Fatal(err)
				}
				if next := collect("session-b", 31); next == first {
					t.Fatal("replacement reused previous dedup key")
				}
				collect("", 0)
			})
		}
	}
}

func TestCodexAdapter(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "2026", "12", "01", "rollout-1.jsonl")
	content := strings.Join([]string{
		`{"timestamp":"2026-12-01T11:00:00Z","type":"session_meta","payload":{"id":"secret-raw-session-id","cwd":"/Users/alice/secret-repo","model":"o3"}}`,
		`{"timestamp":"2026-12-01T11:00:02Z","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":200,"cached_input_tokens":80,"output_tokens":60}},"text":"SECRET_PROMPT_DO_NOT_LEAK"}}`,
	}, "\n") + "\n"
	writeFixture(t, logPath, content)

	adapter := &CodexAdapter{}
	st := newMemStore()
	recs, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil {
		t.Fatalf("Collect failed: %v", err)
	}
	if len(recs) != 1 {
		t.Fatalf("expected 1 codex record, got %d", len(recs))
	}
	assertNoSecretLeak(t, recs)
	if recs[0].Tool != protocol.ToolCodex || recs[0].Model != "o3" ||
		recs[0].InputTokens != 120 || recs[0].CacheReadTokens != 80 || recs[0].OutputTokens != 60 {
		t.Fatalf("unexpected codex record: %+v", recs[0])
	}
}

func TestGeminiCLIAdapter(t *testing.T) {
	dir := t.TempDir()
	chatPath := filepath.Join(dir, "projhash1", "chats", "session-2026.json")
	content := `{
		"sessionId": "secret-raw-session-id",
		"projectHash": "/Users/alice/secret-repo",
		"messages": [
			{"id":"m1","timestamp":"2026-12-01T12:00:00Z","type":"user","content":"SECRET_PROMPT_DO_NOT_LEAK"},
			{"id":"m2","timestamp":"2026-12-01T12:00:03Z","type":"gemini","model":"gemini-2.5-pro","content":"SECRET_RESPONSE_DO_NOT_LEAK","tokens":{"input":500,"output":120,"cached":100}},
			{"id":"m3","timestamp":"2026-12-01T12:01:00Z","type":"gemini","model":"gemini-2.5-flash","usageMetadata":{"promptTokenCount":50,"candidatesTokenCount":25,"cachedContentTokenCount":10}}
		]
	}`
	writeFixture(t, chatPath, content)

	adapter := &GeminiCLIAdapter{}
	st := newMemStore()
	recs, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil {
		t.Fatalf("Collect failed: %v", err)
	}
	if len(recs) != 2 {
		t.Fatalf("expected 2 gemini records, got %d", len(recs))
	}
	assertNoSecretLeak(t, recs)
	if recs[0].Model != "gemini-2.5-pro" || recs[0].InputTokens != 400 || recs[0].CacheReadTokens != 100 {
		t.Fatalf("unexpected first gemini record: %+v", recs[0])
	}
	if recs[1].Model != "gemini-2.5-flash" || recs[1].InputTokens != 40 || recs[1].CacheReadTokens != 10 || recs[1].OutputTokens != 25 {
		t.Fatalf("unexpected second gemini record: %+v", recs[1])
	}
}

func TestOpenCodeAdapter(t *testing.T) {
	dir := t.TempDir()
	msgPath := filepath.Join(dir, "storage", "message", "sess-1", "msg-1.json")
	content := `{
		"id": "msg-oc-1",
		"sessionID": "secret-raw-session-id",
		"modelID": "claude-3-7-sonnet",
		"path": {"cwd": "/Users/alice/secret-repo"},
		"time": {"created": 1733054400000, "completed": 1733054405000},
		"tokens": {"input": 310, "output": 90, "cache": {"read": 40, "write": 15}},
		"parts": [{"text": "SECRET_PROMPT_DO_NOT_LEAK"}]
	}`
	writeFixture(t, msgPath, content)

	adapter := &OpenCodeAdapter{}
	st := newMemStore()
	recs, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil {
		t.Fatalf("Collect failed: %v", err)
	}
	if len(recs) != 1 {
		t.Fatalf("expected 1 opencode record, got %d", len(recs))
	}
	assertNoSecretLeak(t, recs)
	if recs[0].Tool != protocol.ToolOpenCode || recs[0].Model != "claude-3-7-sonnet" ||
		recs[0].InputTokens != 310 || recs[0].OutputTokens != 90 ||
		recs[0].CacheReadTokens != 40 || recs[0].CacheWriteTokens != 15 {
		t.Fatalf("unexpected opencode record: %+v", recs[0])
	}
}

func TestClineAndRooCodeAdapter(t *testing.T) {
	dir := t.TempDir()
	clineUI := filepath.Join(dir, "saoudrizwan.claude-dev", "tasks", "task-1", "ui_messages.json")
	rooMeta := filepath.Join(dir, "rooveterinaryinc.roo-code", "tasks", "task-2", "task_metadata.json")
	rooClineUI := filepath.Join(dir, "rooveterinaryinc.roo-cline", "tasks", "task-42", "ui_messages.json")

	writeFixture(t, clineUI, `[
		{"ts":1733054400000,"type":"say","say":"text","text":"SECRET_PROMPT_DO_NOT_LEAK"},
		{"ts":1733054405000,"type":"say","say":"api_req_started","text":"{\"model\":\"claude-sonnet-4\",\"tokensIn\":400,\"tokensOut\":110,\"cacheReads\":25,\"cacheWrites\":10}"}
	]`)
	writeFixture(t, rooMeta, `{
		"model_usage": [
			{"model_id":"deepseek-r1","total_tokens_in":800,"total_tokens_out":220,"total_cache_reads":50,"total_cache_writes":0}
		]
	}`)
	writeFixture(t, rooClineUI, `[{"ts":1764580000000,"type":"say","say":"api_req_started","text":"{\"model\":\"claude-sonnet-4\",\"tokensIn\":100,\"tokensOut\":25,\"cacheReads\":10,\"cacheWrites\":5}"}]`)

	adapter := &ClineAdapter{}
	st := newMemStore()
	recs, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil {
		t.Fatalf("Collect failed: %v", err)
	}
	if len(recs) != 3 {
		t.Fatalf("expected 3 cline/roo records, got %d", len(recs))
	}
	assertNoSecretLeak(t, recs)

	var foundCline, foundRooMeta, foundRooCline bool
	for _, r := range recs {
		if r.Tool == protocol.ToolCline && r.Model == "claude-sonnet-4" && r.InputTokens == 400 {
			foundCline = true
		}
		if r.Tool == protocol.ToolRooCode && r.Model == "deepseek-r1" && r.InputTokens == 800 {
			foundRooMeta = true
		}
		if r.Tool == protocol.ToolRooCode && r.Model == "claude-sonnet-4" && r.InputTokens == 100 && r.OutputTokens == 25 {
			foundRooCline = true
		}
	}
	if !foundCline || !foundRooMeta || !foundRooCline {
		t.Fatalf("missing expected cline, roo-code, or roo-cline record: %+v", recs)
	}
}

func TestClineMetadataInPlaceAndRestart(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "task", "task_metadata.json")
	statePath := filepath.Join(t.TempDir(), "state.json")
	var keys []string
	for _, step := range []struct{ total, want int64 }{{10, 10}, {15, 5}, {100, 85}, {100, 0}} {
		writeFixture(t, path, fmt.Sprintf(`{"model_usage":[{"model_id":"fixture","total_tokens_in":%d}]}`, step.total))
		st, err := store.Open(statePath)
		if err != nil {
			t.Fatal(err)
		}
		c := st.BeginCollection("cline", store.ToolRoots)
		recs, err := (&ClineAdapter{}).Collect(context.Background(), []string{dir}, c)
		if err != nil {
			t.Fatal(err)
		}
		if step.want == 0 {
			if len(recs) != 0 {
				t.Fatal("unchanged totals emitted twice")
			}
		} else {
			if len(recs) != 1 || recs[0].InputTokens != step.want {
				t.Fatalf("total %d: %+v", step.total, recs)
			}
			for _, key := range keys {
				if recs[0].DedupKey == key {
					t.Fatal("delta reused previous identity")
				}
			}
			keys = append(keys, recs[0].DedupKey)
		}
		c.Commit(recs)
		if err := st.Save(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestUnchangedDeepSeekStreamStillCoversCache(t *testing.T) {
	dir := t.TempDir()
	stream := filepath.Join(dir, "session-folder", "session.jsonl")
	writeFixture(t, stream, `{"type":"session","id":"fixture","version":1}`+"\n"+`{"type":"assistant/message","seq":1,"data":{"model":"fixture","usage":{"inputTokens":100}}}`+"\n")
	writeFixture(t, filepath.Join(dir, "fixture.json"), `{"record":{"rows":{"tokenUsage":{"val":{"totals":{"uncachedInputTokens":100}}}}}}`)
	st := newMemStore()
	adapter := &DeepSeekHarnessAdapter{}
	for i, reader := range []*DeepSeekHarnessAdapter{adapter, adapter, {}} {
		recs, err := reader.Collect(context.Background(), []string{dir}, st)
		if err != nil || (i == 0 && (len(recs) != 1 || recs[0].InputTokens != 100)) || (i > 0 && len(recs) != 0) {
			t.Fatalf("scan %d: %+v, %v", i, recs, err)
		}
	}
}

func TestSharedRootSelectsOneParserPerLog(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("AGENT_HOST_HOME", dir)
	writeFixture(t, filepath.Join(dir, "rollout.jsonl"), `{"type":"token_usage_record","model":"fixture","payload":{"id":"one","usage":{"input_tokens":25}}}`+"\n")
	writeFixture(t, filepath.Join(dir, "claude.jsonl"), `{"type":"assistant","sessionId":"fixture-session","message":{"id":"one","model":"fixture","usage":{"input_tokens":25}}}`+"\n")
	statePath := filepath.Join(t.TempDir(), "state.json")
	for range 2 {
		st, err := store.Open(statePath)
		if err != nil {
			t.Fatal(err)
		}
		for _, adapter := range DefaultAdapters() {
			c := st.BeginCollection(adapter.Name(), store.SharedRoots)
			recs, err := adapter.Collect(context.Background(), []string{dir}, c)
			if err != nil {
				t.Fatal(err)
			}
			c.Commit(recs)
		}
		batch := st.PeekBatch(100)
		if len(batch) != 2 || batch[0].Tool != protocol.ToolClaudeCode || batch[1].Tool != protocol.ToolCodex || batch[0].InputTokens != 25 || batch[1].InputTokens != 25 {
			t.Fatalf("shared root: %+v", batch)
		}
		if err := st.Save(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCodexZstdBudgetResumesAcrossPartialLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl.zst")
	raw := "first\nsecond-line\nthird-line" // The final record has no newline.
	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	data := enc.EncodeAll([]byte(raw), nil)
	enc.Close()
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	for _, budget := range []int64{4, 6, int64(len(raw))} {
		st := newMemStore()
		var lines []string
		for range len(raw) + 1 {
			err := scanCodexZstd(context.Background(), path, st, budget, func(line []byte, off int64, emit bool) error {
				if emit {
					lines = append(lines, fmt.Sprintf("%d:%s", off, line))
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		}
		if got := strings.Join(lines, ","); got != "0:first,6:second-line,18:third-line" {
			t.Fatalf("budget %d emitted %q", budget, got)
		}
	}
}

func TestCustomRulesAdapter(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "sub", "custom.jsonl")
	writeFixture(t, logPath, `{"meta":{"model":"qwen-coder","session":"secret-raw-session-id","cwd":"/Users/alice/secret-repo"},"usage":{"in":77,"out":33},"prompt":"SECRET_PROMPT_DO_NOT_LEAK","ts":"2026-12-01T15:00:00Z"}`+"\n")

	rules := []config.CustomRule{
		{
			Name:   "my-custom-ai",
			Glob:   filepath.Join(dir, "**", "*.jsonl"),
			Format: "jsonl",
			Fields: config.CustomRuleFields{
				Model:        "meta.model",
				InputTokens:  "usage.in",
				OutputTokens: "usage.out",
				SessionID:    "meta.session",
				ProjectPath:  "meta.cwd",
				Timestamp:    "ts",
			},
		},
	}

	adapter := NewCustomRulesAdapter(rules)
	st := newMemStore()
	recs, err := adapter.Collect(context.Background(), nil, st)
	if err != nil {
		t.Fatalf("Collect failed: %v", err)
	}
	if len(recs) != 1 {
		t.Fatalf("expected 1 custom record, got %d", len(recs))
	}
	assertNoSecretLeak(t, recs)
	if recs[0].Tool != "my-custom-ai" || recs[0].Model != "qwen-coder" || recs[0].InputTokens != 77 || recs[0].OutputTokens != 33 {
		t.Fatalf("unexpected custom record: %+v", recs[0])
	}
}

func TestAntigravityAdapterAndPrivacy(t *testing.T) {
	dir := t.TempDir()
	logsDir := filepath.Join(dir, "conv-uuid-1234", ".system_generated", "logs")
	if err := os.MkdirAll(logsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	transcriptPath := filepath.Join(logsDir, "transcript.jsonl")
	fullPath := filepath.Join(logsDir, "transcript_full.jsonl")

	line1 := `{"step_index":0,"type":"USER_INPUT","content":"SECRET_PROMPT_DO_NOT_LEAK","created_at":"2026-12-08T02:23:00Z"}` + "\n"
	line2 := `{"step_index":1,"type":"PLANNER_RESPONSE","model":"gemini-4-neon-medium","input_tokens":17958,"output_tokens":341,"cache_read_tokens":15901,"content":"SECRET_RESPONSE_DO_NOT_LEAK","thinking":"sk-live-secret-api-key-99999","created_at":"2026-12-08T02:23:04Z"}` + "\n"
	if err := os.WriteFile(transcriptPath, []byte(line1+line2), 0o644); err != nil {
		t.Fatal(err)
	}
	// transcript_full.jsonl must be ignored to avoid duplicate counting.
	if err := os.WriteFile(fullPath, []byte(line2), 0o644); err != nil {
		t.Fatal(err)
	}

	adapter := &AntigravityAdapter{}
	det := adapter.Detect([]string{dir})
	if !det.Detected || !det.Readable || det.FileCount != 1 {
		t.Fatalf("expected 1 transcript.jsonl detected, got %+v", det)
	}

	st := newMemStore()
	recs, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil {
		t.Fatalf("Collect failed: %v", err)
	}
	if len(recs) != 1 {
		t.Fatalf("expected 1 antigravity record, got %d", len(recs))
	}
	assertNoSecretLeak(t, recs)

	r := recs[0]
	if r.Tool != protocol.ToolAntigravity || r.Model != "gemini-4-neon-medium" ||
		r.InputTokens != 17958 || r.OutputTokens != 341 || r.CacheReadTokens != 15901 {
		t.Fatalf("unexpected antigravity record: %+v", r)
	}
	if r.SessionHash != protocol.HashOneWay("conv-uuid-1234") {
		t.Fatalf("unexpected session hash: %s", r.SessionHash)
	}

	// Append a new step and verify incremental offset resume.
	f, err := os.OpenFile(transcriptPath, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"step_index":3,"type":"PLANNER_RESPONSE","model":"gemini-4-hydrogen-medium","input_tokens":2653,"output_tokens":900,"cache_read_tokens":15901,"created_at":"2026-12-08T02:23:11Z"}` + "\n")
	_ = f.Close()

	recs2, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil {
		t.Fatalf("second Collect failed: %v", err)
	}
	if len(recs2) != 1 || recs2[0].Model != "gemini-4-hydrogen-medium" || recs2[0].OutputTokens != 900 {
		t.Fatalf("expected 1 incremental antigravity record, got %+v", recs2)
	}
}

func TestPiAdapterAndPrivacy(t *testing.T) {
	dir := t.TempDir()
	sessDir := filepath.Join(dir, "--home-user--")
	if err := os.MkdirAll(sessDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sessFile := filepath.Join(sessDir, "2026-11-12T07-27-27_sess1.jsonl")
	line1 := `{"type":"message","id":"u1","timestamp":"2026-11-12T07:29:00.000Z","message":{"role":"user","content":"SECRET_PROMPT_DO_NOT_LEAK"}}` + "\n"
	line2 := `{"type":"message","id":"a1","timestamp":"2026-11-12T07:29:04.546Z","message":{"role":"assistant","model":"deepseek-v4.1-flash","content":"SECRET_RESPONSE_DO_NOT_LEAK","usage":{"input":1314,"output":22,"cacheRead":256,"cacheWrite":10,"reasoning":8,"cost":{"total":0.000211}}}}` + "\n"
	if err := os.WriteFile(sessFile, []byte(line1+line2), 0o644); err != nil {
		t.Fatal(err)
	}

	adapter := &PiAdapter{}
	det := adapter.Detect([]string{dir})
	if !det.Detected || !det.Readable || det.FileCount != 1 {
		t.Fatalf("expected 1 pi session file, got %+v", det)
	}

	st := newMemStore()
	recs, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil {
		t.Fatalf("Collect failed: %v", err)
	}
	if len(recs) != 1 {
		t.Fatalf("expected 1 pi record, got %d", len(recs))
	}
	assertNoSecretLeak(t, recs)
	if recs[0].Tool != protocol.ToolPi || recs[0].Model != "deepseek-v4.1-flash" ||
		recs[0].InputTokens != 1314 || recs[0].OutputTokens != 22 || recs[0].CacheReadTokens != 256 || recs[0].CacheWriteTokens != 10 {
		t.Fatalf("unexpected pi record: %+v", recs[0])
	}
	if recs[0].CostUSD == nil || *recs[0].CostUSD <= 0 {
		t.Fatalf("expected positive cost on pi record, got %v", recs[0].CostUSD)
	}
}

func TestOpenCodeSQLiteAdapterAndPrivacy(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "opencode.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	_, err = db.Exec(`CREATE TABLE session_message (
		id TEXT PRIMARY KEY,
		session_id TEXT NOT NULL,
		type TEXT NOT NULL,
		seq INTEGER NOT NULL,
		time_created INTEGER NOT NULL,
		time_updated INTEGER NOT NULL,
		data TEXT NOT NULL
	);`)
	if err != nil {
		t.Fatalf("create table: %v", err)
	}
	payload1 := `{"content":"SECRET_PROMPT_DO_NOT_LEAK","model":{"id":"deepseek-v4.1-flash-free","providerID":"opencode"},"tokens":{"input":3440,"output":23,"reasoning":38,"cache":{"read":1792,"write":0}},"cost":0,"time":{"created":1792055728394}}`
	if _, err := db.Exec(`INSERT INTO session_message VALUES ('msg_1','ses_1','assistant',1,1792055728394,1792055732619,?)`, payload1); err != nil {
		t.Fatalf("insert 1: %v", err)
	}
	_ = db.Close()

	adapter := &OpenCodeAdapter{}
	det := adapter.Detect([]string{dir})
	if !det.Detected || !det.Readable || det.FileCount != 1 {
		t.Fatalf("expected opencode.db detected, got %+v", det)
	}

	st := newMemStore()
	recs, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil {
		t.Fatalf("Collect failed: %v", err)
	}
	if len(recs) != 1 {
		t.Fatalf("expected 1 opencode sqlite record, got %d", len(recs))
	}
	assertNoSecretLeak(t, recs)
	if recs[0].Tool != protocol.ToolOpenCode || recs[0].Model != "deepseek-v4.1-flash-free" ||
		recs[0].InputTokens != 3440 || recs[0].OutputTokens != 61 || recs[0].CacheReadTokens != 1792 {
		t.Fatalf("unexpected opencode record: %+v", recs[0])
	}

	// Second run with no new rows should yield 0 records.
	recs2, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil || len(recs2) != 0 {
		t.Fatalf("expected 0 incremental records, got %d (err=%v)", len(recs2), err)
	}
}

func TestHermesAdapterAndPrivacy(t *testing.T) {
	dir := t.TempDir()
	cronDir := filepath.Join(dir, "cron")
	if err := os.MkdirAll(cronDir, 0o755); err != nil {
		t.Fatal(err)
	}
	auditPath := filepath.Join(cronDir, "usage_audit.jsonl")
	line1 := `{"ts":"2026-12-08T04:00:00Z","job_id":"j1","fire_id":"f1","prompt_tokens":null,"completion_tokens":null,"model":"gemini-4-hydrogen","error":"SECRET_RESPONSE_DO_NOT_LEAK"}` + "\n"
	line2 := `{"ts":"2026-12-08T04:05:00Z","job_id":"j1","fire_id":"f2","prompt_tokens":1200,"completion_tokens":300,"cache_read_tokens":400,"model":"gemini-4-hydrogen","deliver_target":"SECRET_PROMPT_DO_NOT_LEAK"}` + "\n"
	if err := os.WriteFile(auditPath, []byte(line1+line2), 0o644); err != nil {
		t.Fatal(err)
	}

	adapter := &HermesAdapter{}
	det := adapter.Detect([]string{dir})
	if !det.Detected || !det.Readable || det.FileCount != 1 {
		t.Fatalf("expected 1 hermes audit file, got %+v", det)
	}

	st := newMemStore()
	recs, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil {
		t.Fatalf("Collect failed: %v", err)
	}
	if len(recs) != 1 {
		t.Fatalf("expected 1 hermes record (null-token line skipped), got %d", len(recs))
	}
	assertNoSecretLeak(t, recs)
	if recs[0].Tool != protocol.ToolHermes || recs[0].Model != "gemini-4-hydrogen" ||
		recs[0].InputTokens != 1200 || recs[0].OutputTokens != 300 || recs[0].CacheReadTokens != 400 {
		t.Fatalf("unexpected hermes record: %+v", recs[0])
	}
}

func TestCodexZstdAdapter(t *testing.T) {
	dir := t.TempDir()
	zstPath := filepath.Join(dir, "rollout-2026-10-01.jsonl.zst")

	payload := strings.Join([]string{
		`{"timestamp":"2026-10-01T08:00:00Z","type":"session_meta","payload":{"id":"codex-zst-sess-1","cwd":"/Users/alice/secret-repo","model":"gpt-5.2-codex"}}`,
		`{"timestamp":"2026-10-01T08:01:00Z","type":"event_msg","id":"evt-zst-1","payload":{"type":"token_count","info":{"model":"gpt-5.2-codex","last_token_usage":{"input_tokens":5000,"cached_input_tokens":3200,"output_tokens":450}}}}`,
	}, "\n") + "\n"
	writeZstdFixture(t, zstPath, payload)

	adapter := &CodexAdapter{}
	det := adapter.Detect([]string{dir})
	if !det.Detected || !det.Readable || det.FileCount != 1 {
		t.Fatalf("expected 1 .jsonl.zst detected, got %+v", det)
	}

	st := newMemStore()
	recs, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil {
		t.Fatalf("Collect failed: %v", err)
	}
	if len(recs) != 1 {
		t.Fatalf("expected 1 record from .jsonl.zst, got %d", len(recs))
	}
	assertNoSecretLeak(t, recs)
	if recs[0].Tool != protocol.ToolCodex || recs[0].Model != "gpt-5.2-codex" ||
		recs[0].InputTokens != 1800 || recs[0].CacheReadTokens != 3200 || recs[0].OutputTokens != 450 {
		t.Fatalf("unexpected codex zstd record: %+v", recs[0])
	}

	// Second run on unchanged archive should skip and return 0 records.
	recs2, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil || len(recs2) != 0 {
		t.Fatalf("expected 0 records on second run, got %d (err=%v)", len(recs2), err)
	}
}

func TestAgentHostHomeResolution(t *testing.T) {
	hostHome := t.TempDir()
	t.Setenv("AGENT_HOST_HOME", hostHome)

	transcriptPath := filepath.Join(hostHome, ".gemini", "antigravity-cli", "brain", "conv-1", ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(transcriptPath), 0o755); err != nil {
		t.Fatalf("mkdir transcript dir: %v", err)
	}
	line := `{"step_index":1,"type":"assistant","model":"gemini-2.5-pro","input_tokens":120,"output_tokens":45,"cache_read_tokens":10,"cache_write_tokens":0,"created_at":"2026-12-08T06:00:00Z"}` + "\n"
	if err := os.WriteFile(transcriptPath, []byte(line), 0o600); err != nil {
		t.Fatalf("write transcript: %v", err)
	}

	adapter := &AntigravityAdapter{}
	det := adapter.Detect(nil)
	if !det.Detected || !det.Readable || det.FileCount != 1 {
		t.Fatalf("unexpected Detect result: %+v", det)
	}

	state := newMemStore()
	recs, err := adapter.Collect(context.Background(), nil, state)
	if err != nil {
		t.Fatalf("Collect error: %v", err)
	}
	if len(recs) != 1 {
		t.Fatalf("expected 1 record, got %d", len(recs))
	}
	if recs[0].Model != "gemini-2.5-pro" || recs[0].InputTokens != 120 || recs[0].OutputTokens != 45 || recs[0].CacheReadTokens != 10 {
		t.Fatalf("unexpected record: %+v", recs[0])
	}
}

func TestBuildRecordClampUTF8AndFilteredScan(t *testing.T) {
	// 42 * 3 = 126 bytes, plus one 3-byte rune = 129 bytes (> MaxModelLen=128).
	longModel := strings.Repeat("中", 43)
	rec, ok := buildRecord("dev1", "tool-测试-中文-前缀-超过限制-1234567890", longModel, "s1", "m1", "", 10, 5, 0, 0, time.Now().UTC())
	if !ok {
		t.Fatal("expected buildRecord to succeed")
	}
	if len(rec.Model) > protocol.MaxModelLen || !utf8.ValidString(rec.Model) {
		t.Fatalf("invalid clamped model: len=%d valid=%v", len(rec.Model), utf8.ValidString(rec.Model))
	}
	if len(rec.Tool) > protocol.MaxToolLen || !utf8.ValidString(rec.Tool) {
		t.Fatalf("invalid clamped tool: len=%d valid=%v", len(rec.Tool), utf8.ValidString(rec.Tool))
	}

	dir := t.TempDir()
	p := filepath.Join(dir, "filtered.jsonl")
	content := "{\"type\":\"skip\"}\n{\"type\":\"keep\",\"v\":1}\n{\"type\":\"skip2\"}\n"
	writeFixture(t, p, content)

	st := newMemStore()
	var kept []string
	var records []protocol.UsageRecordDTO
	err := scanJSONLIncrementalFiltered(context.Background(), p, st, &records, func(line []byte) bool {
		return strings.Contains(string(line), `"keep"`)
	}, func(line []byte, _ int64) error {
		kept = append(kept, string(line))
		return nil
	})
	if err != nil {
		t.Fatalf("scanJSONLIncrementalFiltered failed: %v", err)
	}
	if len(kept) != 1 || !strings.Contains(kept[0], `"keep"`) {
		t.Fatalf("expected 1 kept line, got %v", kept)
	}
	if st.GetOffset(p) != int64(len(content)) {
		t.Fatalf("expected offset %d, got %d", len(content), st.GetOffset(p))
	}
}

func TestClaudeCodeDeduplicatesBatchKeepingLast(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "proj", "sess.jsonl")
	lines := strings.Join([]string{
		`{"type":"assistant","sessionId":"s1","timestamp":"2026-12-01T10:00:00Z","message":{"id":"msg-1","model":"claude-sonnet-4-20250514","usage":{"input_tokens":100,"output_tokens":5}}}`,
		`{"type":"assistant","sessionId":"s1","timestamp":"2026-12-01T10:00:01Z","message":{"id":"msg-1","model":"claude-sonnet-4-20250514","usage":{"input_tokens":100,"output_tokens":42}}}`,
	}, "\n") + "\n"
	writeFixture(t, logPath, lines)

	adapter := &ClaudeCodeAdapter{}
	recs, err := adapter.Collect(context.Background(), []string{dir}, newMemStore())
	if err != nil {
		t.Fatalf("Collect failed: %v", err)
	}
	if len(recs) != 1 {
		t.Fatalf("expected 1 deduplicated record, got %d", len(recs))
	}
	if recs[0].OutputTokens != 42 {
		t.Fatalf("expected last chunk output_tokens=42, got %d", recs[0].OutputTokens)
	}
}

func TestCodexPeekMetaBeyondLine5(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "rollout-1.jsonl")
	prefixLines := []string{
		`{"timestamp":"2026-12-01T11:00:00Z","type":"session_meta","payload":{"id":"codex-sess-99","cwd":"/repo/init"}}`,
		`{"timestamp":"2026-12-01T11:00:01Z","type":"event","payload":{"note":"pad1"}}`,
		`{"timestamp":"2026-12-01T11:00:02Z","type":"event","payload":{"note":"pad2"}}`,
		`{"timestamp":"2026-12-01T11:00:03Z","type":"event","payload":{"note":"pad3"}}`,
		`{"timestamp":"2026-12-01T11:00:04Z","type":"event","payload":{"note":"pad4"}}`,
		`{"timestamp":"2026-12-01T11:00:05Z","type":"turn_context","payload":{"cwd":"/repo/updated","model":"gpt-5.2-codex"}}`,
	}
	prefix := strings.Join(prefixLines, "\n") + "\n"
	tail := `{"timestamp":"2026-12-01T11:00:06Z","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":50,"output_tokens":12}}}}` + "\n"
	writeFixture(t, logPath, prefix+tail)

	st := newMemStore()
	st.SetOffset(logPath, int64(len(prefix)))

	adapter := &CodexAdapter{}
	recs, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil {
		t.Fatalf("Collect failed: %v", err)
	}
	if len(recs) != 1 {
		t.Fatalf("expected 1 record, got %d", len(recs))
	}
	if recs[0].Model != "gpt-5.2-codex" {
		t.Fatalf("expected model gpt-5.2-codex from turn_context beyond line 5, got %q", recs[0].Model)
	}
	if recs[0].SessionHash != protocol.HashOneWay("codex-sess-99") {
		t.Fatalf("expected session hash for codex-sess-99, got %s", recs[0].SessionHash)
	}
	if recs[0].ProjectHash != protocol.HashOneWay("/repo/updated") {
		t.Fatalf("expected project hash for /repo/updated, got %s", recs[0].ProjectHash)
	}
}

func TestAntigravityMatchFileAndCanceledCtx(t *testing.T) {
	dir := t.TempDir()
	// Outside .system_generated/logs — must be ignored.
	writeFixture(t, filepath.Join(dir, "other", "transcript.jsonl"), `{"step_index":1,"model":"m1","input_tokens":10,"output_tokens":5}`+"\n")
	// Valid path.
	valid1 := filepath.Join(dir, "a-conv", ".system_generated", "logs", "transcript.jsonl")
	valid2 := filepath.Join(dir, "b-conv", ".system_generated", "logs", "transcript.jsonl")
	writeFixture(t, valid1, `{"step_index":1,"model":"m1","input_tokens":10,"output_tokens":5,"created_at":"2026-12-08T02:23:04Z"}`+"\n")
	writeFixture(t, valid2, `{"step_index":1,"model":"m2","input_tokens":20,"output_tokens":6,"created_at":"2026-12-08T02:23:05Z"}`+"\n")

	adapter := &AntigravityAdapter{}
	det := adapter.Detect([]string{dir})
	if !det.Detected || det.FileCount != 2 {
		t.Fatalf("expected 2 valid transcript.jsonl files, got %+v", det)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	recs, err := adapter.Collect(ctx, []string{dir}, newMemStore())
	if err != nil {
		t.Fatalf("expected nil error on canceled context, got %v", err)
	}
	if len(recs) != 0 {
		t.Fatalf("expected 0 records on pre-canceled context, got %d", len(recs))
	}
}

func TestCustomRulesDetectPathsGlobSuffixAndInvalidJSON(t *testing.T) {
	dir := t.TempDir()
	matchFile := filepath.Join(dir, "a", "logs", "usage.jsonl")
	skipFile := filepath.Join(dir, "a", "other", "usage.jsonl")
	writeFixture(t, matchFile, `{"model":"m1","in":10,"out":2}`+"\n")
	writeFixture(t, skipFile, `{"model":"m2","in":99,"out":9}`+"\n")

	jsonFile := filepath.Join(dir, "single.json")
	writeFixture(t, jsonFile, `{"model":"m3","in":`) // invalid/incomplete JSON

	rules := []config.CustomRule{
		{
			Name:   "glob-test",
			Glob:   filepath.Join(dir, "**", "logs", "*.jsonl"),
			Format: "jsonl",
			Fields: config.CustomRuleFields{Model: "model", InputTokens: "in", OutputTokens: "out"},
		},
		{
			Name:   "json-test",
			Glob:   jsonFile,
			Format: "json",
			Fields: config.CustomRuleFields{Model: "model", InputTokens: "in", OutputTokens: "out"},
		},
	}

	adapter := NewCustomRulesAdapter(rules)
	det := adapter.Detect(nil)
	if !det.Detected || det.FileCount != 2 || len(det.Paths) == 0 {
		t.Fatalf("expected detected=true, file_count=2, non-empty Paths; got %+v", det)
	}

	st := newMemStore()
	recs, err := adapter.Collect(context.Background(), nil, st)
	if err != nil {
		t.Fatalf("Collect failed: %v", err)
	}
	if len(recs) != 1 || recs[0].Model != "m1" {
		t.Fatalf("expected only m1 from logs/*.jsonl, got %+v", recs)
	}
	if st.GetOffset(jsonFile) != 0 {
		t.Fatalf("expected offset 0 for invalid JSON file, got %d", st.GetOffset(jsonFile))
	}

	// Complete the JSON file and collect again.
	writeFixture(t, jsonFile, `{"model":"m3","in":30,"out":4}`)
	recs2, err := adapter.Collect(context.Background(), nil, st)
	if err != nil {
		t.Fatalf("second Collect failed: %v", err)
	}
	if len(recs2) != 1 || recs2[0].Model != "m3" {
		t.Fatalf("expected m3 after JSON became valid, got %+v", recs2)
	}
	if st.GetOffset(jsonFile) == 0 {
		t.Fatal("expected non-zero offset after valid JSON collect")
	}
}

func TestOpenCodeFilterInvalidJSONAndSameMsSQLite(t *testing.T) {
	dir := t.TempDir()
	for _, skip := range []string{"auth.json", "package.json", "package-lock.json", "config.json", "opencode.json", "settings.json", "tsconfig.json"} {
		writeFixture(t, filepath.Join(dir, skip), `{"tokens":{"input":10,"output":5}}`)
	}

	msgPath := filepath.Join(dir, "storage", "message", "sess-1", "msg-1.json")
	writeFixture(t, msgPath, `{"id":"msg-oc-bad","tokens":`) // invalid JSON

	dbPath := filepath.Join(dir, "opencode.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	if _, err := db.Exec(`CREATE TABLE session_message (id TEXT PRIMARY KEY, session_id TEXT NOT NULL, type TEXT NOT NULL, seq INTEGER NOT NULL, time_created INTEGER NOT NULL, time_updated INTEGER NOT NULL, data TEXT NOT NULL);`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	payload1 := `{"model":{"id":"gpt-5"},"tokens":{"input":100,"output":20}}`
	if _, err := db.Exec(`INSERT INTO session_message VALUES ('msg_1','ses_1','assistant',1,1792055728394,1792055732619,?)`, payload1); err != nil {
		t.Fatalf("insert 1: %v", err)
	}

	adapter := &OpenCodeAdapter{}
	det := adapter.Detect([]string{dir})
	if !det.Detected || det.FileCount != 2 {
		t.Fatalf("expected 2 matched files (opencode.db + msg-1.json), got %+v", det)
	}

	st := newMemStore()
	recs, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil {
		t.Fatalf("Collect 1: %v", err)
	}
	if len(recs) != 1 || recs[0].InputTokens != 100 {
		t.Fatalf("expected 1 sqlite record, got %+v", recs)
	}
	if st.GetOffset(msgPath) != 0 {
		t.Fatalf("expected offset 0 for invalid json, got %d", st.GetOffset(msgPath))
	}

	// Fix msg-1.json and insert a same-ms row in SQLite.
	writeFixture(t, msgPath, `{"id":"msg-oc-good","sessionID":"s1","modelID":"claude-3-7-sonnet","tokens":{"input":30,"output":10}}`)
	oldTime := time.Now().Add(-5 * time.Second).Truncate(time.Second)
	if err := os.Chtimes(msgPath, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	payload2 := `{"model":{"id":"gpt-5"},"tokens":{"input":200,"output":40}}`
	if _, err := db.Exec(`INSERT INTO session_message VALUES ('msg_2','ses_1','assistant',2,1792055732619,1792055732619,?)`, payload2); err != nil {
		t.Fatalf("insert 2: %v", err)
	}
	_ = db.Close()
	if err := os.Chtimes(dbPath, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	recs2, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil {
		t.Fatalf("Collect 2: %v", err)
	}
	if len(recs2) != 2 {
		t.Fatalf("expected 2 records (same-ms msg_2 + fixed msg-1.json), got %d: %+v", len(recs2), recs2)
	}
	if st.GetOffset(msgPath) == 0 {
		t.Fatal("expected non-zero offset after valid json")
	}

	recs3, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil || len(recs3) != 0 {
		t.Fatalf("expected 0 records on unchanged third collect, got %d (err=%v)", len(recs3), err)
	}
}

func TestHermesStateDBWALAndSessionTracking(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "state.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if _, err := db.Exec(`PRAGMA journal_mode=WAL;`); err != nil {
		t.Fatalf("enable wal: %v", err)
	}
	if _, err := db.Exec(`CREATE TABLE sessions (id TEXT PRIMARY KEY, model TEXT, input_tokens INTEGER, output_tokens INTEGER, started_at INTEGER)`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO sessions VALUES ('s1', 'gpt-4o', 100, 50, 1700000000)`); err != nil {
		t.Fatalf("insert s1: %v", err)
	}

	adapter := &HermesAdapter{}
	st := newMemStore()
	recs1, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil || len(recs1) != 1 {
		t.Fatalf("expected 1 record on first collect, got %d (err=%v)", len(recs1), err)
	}
	// Unchanged DB returns 0 records.
	if recsUnchanged, err := adapter.Collect(context.Background(), []string{dir}, st); err != nil || len(recsUnchanged) != 0 {
		t.Fatalf("expected 0 records on unchanged collect, got %d (err=%v)", len(recsUnchanged), err)
	}

	// Insert s2 in WAL mode while writer connection remains open (uncheckpointed WAL).
	if _, err := db.Exec(`INSERT INTO sessions VALUES ('s2', 'gpt-4o', 200, 80, 1700000010)`); err != nil {
		t.Fatalf("insert s2: %v", err)
	}
	recs2, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil || len(recs2) != 1 || recs2[0].InputTokens != 200 {
		t.Fatalf("expected only new session s2, got %+v (err=%v)", recs2, err)
	}

	// Update s1 tokens; only positive delta for s1 should be emitted with a new DedupKey.
	if _, err := db.Exec(`UPDATE sessions SET output_tokens = 90 WHERE id = 's1'`); err != nil {
		t.Fatalf("update s1: %v", err)
	}
	_ = db.Close()

	recs3, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil || len(recs3) != 1 || recs3[0].InputTokens != 0 || recs3[0].OutputTokens != 40 {
		t.Fatalf("expected positive delta (0 in, 40 out) for s1, got %+v (err=%v)", recs3, err)
	}
	if recs3[0].DedupKey == recs1[0].DedupKey {
		t.Fatalf("expected delta emission to have distinct DedupKey, got identical %s", recs3[0].DedupKey)
	}

	// Delete state.db and collect again; stale seen entry should be pruned.
	if err := os.Remove(dbPath); err != nil {
		t.Fatalf("remove db: %v", err)
	}
	_ = os.Remove(dbPath + "-wal")
	_ = os.Remove(dbPath + "-shm")
	if _, err := adapter.Collect(context.Background(), []string{dir}, st); err != nil {
		t.Fatalf("Collect after delete: %v", err)
	}
	adapter.mu.Lock()
	remaining := len(adapter.seen)
	adapter.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("expected stale seen entries to be pruned, got %d", remaining)
	}
}

func TestClineWindowsRootsAndIncrementalUI(t *testing.T) {
	t.Setenv("APPDATA", `C:\Users\alice\AppData\Roaming`)
	roots := clineDefaultRoots()
	var hasWinCode, hasWinCursor bool
	for _, r := range roots {
		if strings.Contains(r, "AppData") && strings.Contains(r, "Code") {
			hasWinCode = true
		}
		if strings.Contains(r, "AppData") && strings.Contains(r, "Cursor") {
			hasWinCursor = true
		}
	}
	if !hasWinCode || !hasWinCursor {
		t.Fatalf("expected Windows APPDATA Code and Cursor roots, got %v", roots)
	}

	dir := t.TempDir()
	uiPath := filepath.Join(dir, "saoudrizwan.claude-dev", "tasks", "task-1", "ui_messages.json")
	writeFixture(t, uiPath, `[{"ts":1733054400000,`) // invalid JSON

	adapter := &ClineAdapter{}
	st := newMemStore()
	recs0, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil || len(recs0) != 0 {
		t.Fatalf("expected 0 records on invalid json, got %d (err=%v)", len(recs0), err)
	}
	if st.GetOffset(uiPath) != 0 {
		t.Fatalf("expected offset 0 for invalid json, got %d", st.GetOffset(uiPath))
	}

	writeFixture(t, uiPath, `[
		{"ts":1733054400000,"type":"say","say":"text","text":"SECRET_PROMPT_DO_NOT_LEAK"},
		{"ts":1733054405000,"type":"say","say":"api_req_started","text":"{\"model\":\"claude-sonnet-4\",\"tokensIn\":100,\"tokensOut\":20}"}
	]`)
	recs1, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil || len(recs1) != 1 || recs1[0].InputTokens != 100 {
		t.Fatalf("expected 1 record, got %+v (err=%v)", recs1, err)
	}

	// Grow ui_messages.json with a second api_req_started; only the new message should be emitted.
	writeFixture(t, uiPath, `[
		{"ts":1733054400000,"type":"say","say":"text","text":"SECRET_PROMPT_DO_NOT_LEAK"},
		{"ts":1733054405000,"type":"say","say":"api_req_started","text":"{\"model\":\"claude-sonnet-4\",\"tokensIn\":100,\"tokensOut\":20}"},
		{"ts":1733054410000,"type":"say","say":"api_req_started","text":"{\"model\":\"claude-sonnet-4\",\"tokensIn\":300,\"tokensOut\":40}"}
	]`)
	recs2, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil || len(recs2) != 1 || recs2[0].InputTokens != 300 {
		t.Fatalf("expected only newly appended message, got %+v (err=%v)", recs2, err)
	}

	// Reset/truncate ui_messages.json (len(msgs) < prevCount) -> resets index.
	writeFixture(t, uiPath, `[
		{"ts":1733054420000,"type":"say","say":"api_req_started","text":"{\"model\":\"claude-sonnet-4\",\"tokensIn\":55,\"tokensOut\":15}"}
	]`)
	recs3, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil || len(recs3) != 1 || recs3[0].InputTokens != 55 {
		t.Fatalf("expected 1 record after truncate reset, got %+v (err=%v)", recs3, err)
	}
}

func TestGeminiCLIInvalidJSONAndIncrementalMessages(t *testing.T) {
	dir := t.TempDir()
	chatPath := filepath.Join(dir, "projhash1", "chats", "session-1.json")
	writeFixture(t, chatPath, `{"sessionId":"s1","messages":[`) // invalid JSON

	adapter := &GeminiCLIAdapter{}
	st := newMemStore()
	recs0, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil || len(recs0) != 0 {
		t.Fatalf("expected 0 records on invalid json, got %d (err=%v)", len(recs0), err)
	}
	if st.GetOffset(chatPath) != 0 {
		t.Fatalf("expected offset 0 for invalid json, got %d", st.GetOffset(chatPath))
	}

	writeFixture(t, chatPath, `{
		"sessionId": "s1",
		"messages": [
			{"id":"m1","timestamp":"2026-12-01T12:00:00Z","type":"user"},
			{"id":"m2","timestamp":"2026-12-01T12:00:03Z","type":"gemini","model":"gemini-2.5-pro","tokens":{"input":100,"output":25,"cached":10}}
		]
	}`)
	recs1, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil || len(recs1) != 1 || recs1[0].InputTokens != 90 || recs1[0].CacheReadTokens != 10 {
		t.Fatalf("expected 1 record, got %+v (err=%v)", recs1, err)
	}

	// Append a second usage message; only the new message should be emitted.
	writeFixture(t, chatPath, `{
		"sessionId": "s1",
		"messages": [
			{"id":"m1","timestamp":"2026-12-01T12:00:00Z","type":"user"},
			{"id":"m2","timestamp":"2026-12-01T12:00:03Z","type":"gemini","model":"gemini-2.5-pro","tokens":{"input":100,"output":25,"cached":10}},
			{"id":"m3","timestamp":"2026-12-01T12:01:00Z","type":"gemini","model":"gemini-2.5-flash","tokens":{"input":220,"output":55,"cached":0}}
		]
	}`)
	recs2, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil || len(recs2) != 1 || recs2[0].InputTokens != 220 {
		t.Fatalf("expected only newly appended message, got %+v (err=%v)", recs2, err)
	}

	// Reset/truncate chat file -> resets index.
	writeFixture(t, chatPath, `{
		"sessionId": "s1",
		"messages": [
			{"id":"m4","timestamp":"2026-12-01T12:02:00Z","type":"gemini","model":"gemini-2.5-pro","tokens":{"input":70,"output":12,"cached":0}}
		]
	}`)
	recs3, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil || len(recs3) != 1 || recs3[0].InputTokens != 70 {
		t.Fatalf("expected 1 record after truncate reset, got %+v (err=%v)", recs3, err)
	}
}

func TestClineInPlaceUpdateNoFallbackDoubleCountAndPrune(t *testing.T) {
	dir := t.TempDir()
	taskDir := filepath.Join(dir, "saoudrizwan.claude-dev", "tasks", "task-inplace")
	uiPath := filepath.Join(taskDir, "ui_messages.json")
	metaPath := filepath.Join(taskDir, "task_metadata.json")

	// Both ui_messages.json (0 tokens so far) and task_metadata.json exist.
	// Must NOT fall back to task_metadata.json when ui_messages.json exists.
	writeFixture(t, uiPath, `[
		{"ts":1733054400000,"type":"say","say":"text","text":"SECRET_PROMPT_DO_NOT_LEAK"},
		{"ts":1733054405000,"type":"say","say":"api_req_started","text":"{\"model\":\"claude-sonnet-4\",\"tokensIn\":0,\"tokensOut\":0}"}
	]`)
	writeFixture(t, metaPath, `{
		"model_usage": [
			{"model_id":"claude-sonnet-4","total_tokens_in":250,"total_tokens_out":60}
		]
	}`)

	adapter := &ClineAdapter{}
	st := newMemStore()
	recs1, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil {
		t.Fatalf("Collect 1: %v", err)
	}
	if len(recs1) != 0 {
		t.Fatalf("expected 0 records when ui_messages.json exists with 0-token entry (no fallback to task_metadata.json), got %+v", recs1)
	}

	// Update index 1 in-place (len(msgs) stays 2) with non-zero tokens.
	writeFixture(t, uiPath, `[
		{"ts":1733054400000,"type":"say","say":"text","text":"SECRET_PROMPT_DO_NOT_LEAK"},
		{"ts":1733054405000,"type":"say","say":"api_req_started","text":"{\"model\":\"claude-sonnet-4\",\"tokensIn\":250,\"tokensOut\":60}"}
	]`)
	recs2, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil {
		t.Fatalf("Collect 2: %v", err)
	}
	if len(recs2) != 1 || recs2[0].InputTokens != 250 || recs2[0].OutputTokens != 60 {
		t.Fatalf("expected 1 in-place updated record, got %+v", recs2)
	}
	assertNoSecretLeak(t, recs2)

	// Delete ui_messages.json and verify uiStates map is pruned.
	if err := os.Remove(uiPath); err != nil {
		t.Fatalf("remove ui_messages.json: %v", err)
	}
	if err := os.Remove(metaPath); err != nil {
		t.Fatalf("remove task_metadata.json: %v", err)
	}
	if _, err := adapter.Collect(context.Background(), []string{dir}, st); err != nil {
		t.Fatalf("Collect 3: %v", err)
	}
	adapter.mu.Lock()
	remaining := len(adapter.uiStates)
	adapter.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("expected uiStates to be pruned after file deletion, got %d", remaining)
	}
}

func TestGeminiCLIInPlaceUpdateAndPrune(t *testing.T) {
	dir := t.TempDir()
	chatPath := filepath.Join(dir, "projhash1", "chats", "session-inplace.json")
	writeFixture(t, chatPath, `{
		"sessionId": "s-inplace",
		"messages": [
			{"id":"m1","timestamp":"2026-12-01T12:00:00Z","type":"user"},
			{"id":"m2","timestamp":"2026-12-01T12:00:03Z","type":"gemini","model":"gemini-2.5-pro","tokens":{"input":0,"output":0,"cached":0}}
		]
	}`)

	adapter := &GeminiCLIAdapter{}
	st := newMemStore()
	recs1, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil || len(recs1) != 0 {
		t.Fatalf("expected 0 records on 0-token message, got %+v (err=%v)", recs1, err)
	}

	// In-place token update at index 1 while len(messages) remains 2.
	writeFixture(t, chatPath, `{
		"sessionId": "s-inplace",
		"messages": [
			{"id":"m1","timestamp":"2026-12-01T12:00:00Z","type":"user"},
			{"id":"m2","timestamp":"2026-12-01T12:00:03Z","type":"gemini","model":"gemini-2.5-pro","tokens":{"input":150,"output":30,"cached":20}}
		]
	}`)
	recs2, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil {
		t.Fatalf("Collect 2: %v", err)
	}
	if len(recs2) != 1 || recs2[0].InputTokens != 130 || recs2[0].OutputTokens != 30 || recs2[0].CacheReadTokens != 20 {
		t.Fatalf("expected 1 in-place updated gemini record, got %+v", recs2)
	}

	// Delete file and verify msgStates map is pruned.
	if err := os.Remove(chatPath); err != nil {
		t.Fatalf("remove chat file: %v", err)
	}
	if _, err := adapter.Collect(context.Background(), []string{dir}, st); err != nil {
		t.Fatalf("Collect 3: %v", err)
	}
	adapter.mu.Lock()
	remaining := len(adapter.msgStates)
	adapter.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("expected msgStates to be pruned after file deletion, got %d", remaining)
	}
}

func TestClaudeCodeDefersStreamingUntilStopReason(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "proj", "stream.jsonl")
	partial1 := `{"type":"assistant","sessionId":"s-stream","timestamp":"2026-12-01T10:00:00Z","message":{"id":"msg-stream-1","model":"claude-sonnet-4-20250514","stop_reason":null,"usage":{"input_tokens":100,"output_tokens":3}}}` + "\n"
	partial2 := `{"type":"assistant","sessionId":"s-stream","timestamp":"2026-12-01T10:00:01Z","message":{"id":"msg-stream-1","model":"claude-sonnet-4-20250514","stop_reason":"","usage":{"input_tokens":100,"output_tokens":12}}}` + "\n"
	writeFixture(t, logPath, partial1+partial2)

	adapter := &ClaudeCodeAdapter{}
	st := newMemStore()
	recs1, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil {
		t.Fatalf("Collect 1: %v", err)
	}
	if len(recs1) != 0 {
		t.Fatalf("expected 0 records while stop_reason is null/empty, got %+v", recs1)
	}

	// Append terminal streaming chunk with stop_reason="end_turn".
	terminal := `{"type":"assistant","sessionId":"s-stream","timestamp":"2026-12-01T10:00:02Z","message":{"id":"msg-stream-1","model":"claude-sonnet-4-20250514","stop_reason":"end_turn","usage":{"input_tokens":100,"output_tokens":85}}}` + "\n"
	f, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatalf("OpenFile: %v", err)
	}
	_, _ = f.WriteString(terminal)
	_ = f.Close()

	recs2, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil {
		t.Fatalf("Collect 2: %v", err)
	}
	if len(recs2) != 1 || recs2[0].OutputTokens != 85 {
		t.Fatalf("expected 1 terminal record with output_tokens=85, got %+v", recs2)
	}
	assertNoSecretLeak(t, recs2)
}

func TestCodexModelPrefilterPeekAndMetaCache(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "rollout-cache.jsonl")
	prefix := strings.Join([]string{
		`{"timestamp":"2026-12-01T11:00:00Z","type":"session_meta","payload":{"id":"sess-cache-1","cwd":"/repo/a"}}`,
		`{"timestamp":"2026-12-01T11:00:01Z","type":"model_switch","model":"gpt-5.3-codex"}`,
	}, "\n") + "\n"
	tail1 := `{"timestamp":"2026-12-01T11:00:02Z","type":"event_msg","id":"e1","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":100,"output_tokens":20}}}}` + "\n"
	writeFixture(t, logPath, prefix+tail1)

	// Cold resume from len(prefix): peekCodexSessionMeta must pick up top-level entry.Model.
	st := newMemStore()
	st.SetOffset(logPath, int64(len(prefix)))

	adapter := &CodexAdapter{}
	recs1, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil || len(recs1) != 1 || recs1[0].Model != "gpt-5.3-codex" {
		t.Fatalf("expected model gpt-5.3-codex from peekCodexSessionMeta, got %+v (err=%v)", recs1, err)
	}

	// Verify metaCache was populated.
	adapter.mu.Lock()
	cached, ok := adapter.metaCache[logPath]
	adapter.mu.Unlock()
	if !ok || cached.model != "gpt-5.3-codex" || cached.sessionID != "sess-cache-1" || cached.cwd != "/repo/a" {
		t.Fatalf("unexpected metaCache entry: %+v (ok=%v)", cached, ok)
	}

	// Append a Payload.Info.Model update and another token_count; incremental collect uses cache + updates it.
	tail2 := strings.Join([]string{
		`{"timestamp":"2026-12-01T11:00:03Z","type":"event_msg","payload":{"info":{"model":"gpt-5.4-codex"}}}`,
		`{"timestamp":"2026-12-01T11:00:04Z","type":"event_msg","id":"e2","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":50,"output_tokens":10}}}}`,
	}, "\n") + "\n"
	f, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatalf("OpenFile: %v", err)
	}
	_, _ = f.WriteString(tail2)
	_ = f.Close()

	recs2, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil || len(recs2) != 1 || recs2[0].Model != "gpt-5.4-codex" {
		t.Fatalf("expected updated model gpt-5.4-codex via codexPrefilter, got %+v (err=%v)", recs2, err)
	}

	// Resetting offset to 0 must invalidate cache and re-read from start.
	writeFixture(t, logPath, strings.Join([]string{
		`{"timestamp":"2026-12-01T12:00:00Z","type":"session_meta","payload":{"id":"sess-new","cwd":"/repo/b","model":"o4-mini"}}`,
		`{"timestamp":"2026-12-01T12:00:01Z","type":"event_msg","id":"e3","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":10,"output_tokens":5}}}}`,
	}, "\n")+"\n")
	st.SetOffset(logPath, 0)

	recs3, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil || len(recs3) != 1 || recs3[0].Model != "o4-mini" || recs3[0].SessionHash != protocol.HashOneWay("sess-new") {
		t.Fatalf("expected fresh metadata after offset=0 invalidation, got %+v (err=%v)", recs3, err)
	}
}

func TestOpenCodeSQLiteZeroNullTimestampAndSigCache(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "opencode.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	if _, err := db.Exec(`CREATE TABLE session_message (id TEXT PRIMARY KEY, session_id TEXT NOT NULL, time_created INTEGER, time_updated INTEGER, data TEXT NOT NULL);`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	payload := `{"model":{"id":"gpt-5"},"tokens":{"input":50,"output":10}}`
	if _, err := db.Exec(`INSERT INTO session_message VALUES ('msg_zero','ses_0',0,0,?)`, payload); err != nil {
		t.Fatalf("insert zero: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO session_message VALUES ('msg_null','ses_0',NULL,NULL,?)`, payload); err != nil {
		t.Fatalf("insert null: %v", err)
	}
	_ = db.Close()

	adapter := &OpenCodeAdapter{}
	st := newMemStore()
	recs, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil {
		t.Fatalf("Collect 1: %v", err)
	}
	if len(recs) != 2 {
		t.Fatalf("expected 2 records for 0/NULL time_updated, got %d: %+v", len(recs), recs)
	}
	assertNoSecretLeak(t, recs)

	// Unchanged DB returns 0 (both stat cache and seen-at-0 dedup protect against re-emission).
	recs2, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil || len(recs2) != 0 {
		t.Fatalf("expected 0 records on second collect, got %d (err=%v)", len(recs2), err)
	}
}

func TestSQLiteReadOnlyDSNEscapingAndBounds(t *testing.T) {
	dsn := sqliteReadOnlyDSN("/tmp/100%?a#b/state.db")
	want := "file:/tmp/100%25%3Fa%23b/state.db?mode=ro&_pragma=busy_timeout(3000)&_pragma=query_only(1)&_pragma=trusted_schema(0)"
	if dsn != want {
		t.Fatalf("sqliteReadOnlyDSN = %q, want %q", dsn, want)
	}

	// Oversized JSONL line skipped while advancing offset.
	dir := t.TempDir()
	jsonlPath := filepath.Join(dir, "bounds.jsonl")
	line1 := `{"id":"1"}` + "\n"
	oversized := `{"big":"` + strings.Repeat("x", 200) + `"}` + "\n"
	line3 := `{"id":"3"}` + "\n"
	content := line1 + oversized + line3
	writeFixture(t, jsonlPath, content)

	st := newMemStore()
	var got []string
	err := scanJSONLIncrementalFilteredWithLimit(context.Background(), jsonlPath, st, 64, nil, func(line []byte, _ int64) error {
		got = append(got, string(line))
		return nil
	})
	if err != nil {
		t.Fatalf("scanJSONLIncrementalFilteredWithLimit: %v", err)
	}
	if len(got) != 2 || got[0] != `{"id":"1"}` || got[1] != `{"id":"3"}` {
		t.Fatalf("expected lines 1 and 3 (skipping oversized line 2), got %v", got)
	}
	if st.GetOffset(jsonlPath) != int64(len(content)) {
		t.Fatalf("expected offset %d, got %d", len(content), st.GetOffset(jsonlPath))
	}

	// readFileBounded rejects files over the cap.
	bigPath := filepath.Join(dir, "big.json")
	writeFixture(t, bigPath, strings.Repeat("a", 128))
	if _, err := readFileBounded(context.Background(), nil, bigPath, 64); err != errFileTooLarge {
		t.Fatalf("expected errFileTooLarge, got %v", err)
	}
	if data, err := readFileBounded(context.Background(), nil, bigPath, 128); err != nil || len(data) != 128 {
		t.Fatalf("expected exact-limit read to succeed, got len=%d err=%v", len(data), err)
	}

	// CustomRules JSON array with leading whitespace sets offset to len(data).
	arrPath := filepath.Join(dir, "array.json")
	arrContent := "  \n  [{\"model\":\"m-arr\",\"in\":11,\"out\":22}]"
	writeFixture(t, arrPath, arrContent)
	custom := NewCustomRulesAdapter([]config.CustomRule{{
		Name:   "arr-test",
		Glob:   arrPath,
		Format: "json",
		Fields: config.CustomRuleFields{Model: "model", InputTokens: "in", OutputTokens: "out"},
	}})
	recs, err := custom.Collect(context.Background(), nil, st)
	if err != nil || len(recs) != 1 || recs[0].Model != "m-arr" || recs[0].InputTokens != 11 {
		t.Fatalf("expected 1 record from JSON array, got %+v (err=%v)", recs, err)
	}
	if st.GetOffset(arrPath) != int64(len(arrContent)) {
		t.Fatalf("expected offset %d, got %d", len(arrContent), st.GetOffset(arrPath))
	}
}

func TestDefaultAdaptersUniqueAndComplete(t *testing.T) {
	all := DefaultAdapters()
	if len(all) != 36 {
		t.Fatalf("expected 36 default adapters, got %d", len(all))
	}
	seen := make(map[string]struct{}, len(all))
	for _, a := range all {
		name := a.Name()
		if name == "" {
			t.Fatal("adapter returned empty name")
		}
		if _, dup := seen[name]; dup {
			t.Fatalf("duplicate adapter name %q", name)
		}
		seen[name] = struct{}{}
	}
}

func TestGenericJSONLAdapters(t *testing.T) {
	cases := []struct {
		name    string
		adapter AgentAdapter
		relPath string
		line    string
		wantIn  int64
		wantOut int64
		wantCR  int64
	}{
		{
			name:    protocol.ToolKimi,
			adapter: NewKimiAdapter(),
			relPath: filepath.Join("sess-1", "wire.jsonl"),
			line:    `{"id":"k1","model":"kimi-k2","timestamp":"2026-12-01T10:00:00Z","message":{"content":"SECRET_PROMPT_DO_NOT_LEAK","usage":{"prompt_tokens":150,"completion_tokens":40,"prompt_tokens_details":{"cached_tokens":50}}}}` + "\n",
			wantIn:  100,
			wantOut: 40,
			wantCR:  50,
		},
		{
			name:    protocol.ToolOMP,
			adapter: NewOMPAdapter(),
			relPath: "omp-1.jsonl",
			line:    `{"id":"o1","model":"gpt-5","timestamp":1764580000,"usage":{"input_tokens":80,"output_tokens":20,"cache_read_input_tokens":10}}` + "\n",
			wantIn:  70 + 10, // no prompt_tokens_details so input_tokens is net
			wantOut: 20,
			wantCR:  10,
		},
		{
			name:    protocol.ToolCraft,
			adapter: NewCraftAdapter(),
			relPath: "craft-1.jsonl",
			line:    `{"id":"c1","model":"claude-sonnet-4","timestamp":"2026-12-01T10:00:00Z","usage":{"input":60,"output":30,"cacheRead":15}}` + "\n",
			wantIn:  60,
			wantOut: 30,
			wantCR:  15,
		},
		{
			name:    protocol.ToolDroid,
			adapter: &DroidAdapter{},
			relPath: "droid-1.jsonl",
			line:    `{"id":"d1","model":"claude-opus-4","timestamp":"2026-12-01T10:00:00Z","data":{"usage":{"input_tokens":90,"output_tokens":35}}}` + "\n",
			wantIn:  90,
			wantOut: 35,
			wantCR:  0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFixture(t, filepath.Join(dir, tc.relPath), tc.line)
			st := newMemStore()
			recs, err := tc.adapter.Collect(context.Background(), []string{dir}, st)
			if err != nil {
				t.Fatalf("Collect failed: %v", err)
			}
			if len(recs) != 1 {
				t.Fatalf("expected 1 record, got %d", len(recs))
			}
			assertNoSecretLeak(t, recs)
			r := recs[0]
			if r.Tool != tc.name || r.InputTokens != tc.wantIn || r.OutputTokens != tc.wantOut || r.CacheReadTokens != tc.wantCR {
				t.Fatalf("unexpected record: %+v", r)
			}
			// Incremental re-run yields 0.
			recs2, err := tc.adapter.Collect(context.Background(), []string{dir}, st)
			if err != nil || len(recs2) != 0 {
				t.Fatalf("expected 0 on rerun, got %d (%v)", len(recs2), err)
			}
		})
	}
}

func TestOpenClawAdapter(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, filepath.Join(dir, "agent1", "sessions", "s1.jsonl"),
		`{"id":"oc1","message":{"role":"assistant","model":"claude-sonnet-4","content":"SECRET_RESPONSE_DO_NOT_LEAK","timestamp":1764580000000,"usage":{"input":110,"output":45,"cacheRead":20,"cacheWrite":5,"cost":{"total":0.012}}}}`+"\n")
	writeFixture(t, filepath.Join(dir, "agent1", "sessions", "s1.checkpoint.jsonl"),
		`{"id":"oc-chk","message":{"model":"claude-sonnet-4","usage":{"input":999,"output":999}}}`+"\n")

	adapter := &OpenClawAdapter{}
	recs, err := adapter.Collect(context.Background(), []string{dir}, newMemStore())
	if err != nil {
		t.Fatalf("Collect failed: %v", err)
	}
	if len(recs) != 1 {
		t.Fatalf("expected 1 record (checkpoint skipped), got %d", len(recs))
	}
	assertNoSecretLeak(t, recs)
	if recs[0].CostUSD == nil || *recs[0].CostUSD != 0.012 {
		t.Fatalf("expected CostUSD 0.012, got %v", recs[0].CostUSD)
	}
}

func TestCopilotAdapter(t *testing.T) {
	dir := t.TempDir()
	// ChatSpan should win over fallback log for the same traceId.
	content := strings.Join([]string{
		`{"name":"chat","traceId":"t1","spanId":"sp1","startTimeUnixNano":1764580000000000000,"attributes":{"gen_ai.operation.name":"chat","gen_ai.response.model":"gpt-4.1","gen_ai.response.id":"r1","gen_ai.conversation.id":"conv1","gen_ai.usage.input_tokens":150,"gen_ai.usage.output_tokens":40,"gen_ai.usage.cache_read.input_tokens":50,"gen_ai.usage.reasoning.output_tokens":10}}`,
		`{"name":"inference","traceId":"t1","spanId":"sp2","startTimeUnixNano":1764580001000000000,"attributes":{"gen_ai.response.model":"gpt-4.1","gen_ai.response.id":"r1","gen_ai.usage.input_tokens":150,"gen_ai.usage.output_tokens":40}}`,
	}, "\n") + "\n"
	writeFixture(t, filepath.Join(dir, "otel.jsonl"), content)

	adapter := &CopilotAdapter{}
	st := newMemStore()
	recs, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil {
		t.Fatalf("Collect failed: %v", err)
	}
	if len(recs) != 1 {
		t.Fatalf("expected 1 deduplicated record, got %d", len(recs))
	}
	assertNoSecretLeak(t, recs)
	if recs[0].InputTokens != 100 || recs[0].OutputTokens != 50 || recs[0].CacheReadTokens != 50 {
		t.Fatalf("unexpected copilot tokens: %+v", recs[0])
	}

	// Verify ~/.copilot/session-state/*/events.jsonl (session.usage_record).
	sessionDir := t.TempDir()
	eventsPath := filepath.Join(sessionDir, "sess-1", "events.jsonl")
	eventsContent := strings.Join([]string{
		`{"type":"user.message","id":"u1","timestamp":"2026-12-10T08:40:00Z","data":{"content":"SECRET_PROMPT_DO_NOT_LEAK"}}`,
		`{"type":"session.usage_record","id":"ev-1","timestamp":"2026-12-10T08:40:07.129Z","data":{"usage":{"model":"mai-code-2-flash","inputTokens":37522,"outputTokens":28,"cacheReadTokens":37376,"cacheWriteTokens":0,"reasoningTokens":20,"cost":1.0,"serviceRequestId":"req-copilot-1","accounting":{"sourceSessionId":"sess-1","sequence":2}}}}`,
	}, "\n") + "\n"
	writeFixture(t, eventsPath, eventsContent)

	stSess := newMemStore()
	sessRecs, err := adapter.Collect(context.Background(), []string{sessionDir}, stSess)
	if err != nil {
		t.Fatalf("Collect session-state failed: %v", err)
	}
	if len(sessRecs) != 1 {
		t.Fatalf("expected 1 session-state record, got %d", len(sessRecs))
	}
	assertNoSecretLeak(t, sessRecs)
	if sessRecs[0].Model != "mai-code-2-flash" ||
		sessRecs[0].InputTokens != 146 ||
		sessRecs[0].OutputTokens != 28 ||
		sessRecs[0].CacheReadTokens != 37376 ||
		sessRecs[0].CostUSD != nil {
		t.Fatalf("unexpected copilot session-state record: %+v", sessRecs[0])
	}

	// Second Collect on unchanged file must return 0 records.
	sessRecs2, err := adapter.Collect(context.Background(), []string{sessionDir}, stSess)
	if err != nil || len(sessRecs2) != 0 {
		t.Fatalf("expected 0 records on second Collect, got %d (err=%v)", len(sessRecs2), err)
	}
}

func TestGrokAdapter(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "proj", "sess-grok", "updates.jsonl")
	lines := strings.Join([]string{
		`{"method":"session/update","params":{"sessionId":"sg1","update":{"sessionUpdate":"user_message_chunk","_meta":{"modelId":"grok-4","agentTimestampMs":1764580000000}}}}`,
		`{"method":"session/update","params":{"sessionId":"sg1","_meta":{"totalTokens":120,"agentTimestampMs":1764580001000}}}`,
		`{"method":"session/update","params":{"sessionId":"sg1","update":{"sessionUpdate":"user_message_chunk"}}}`,
		`{"method":"session/update","params":{"sessionId":"sg1","_meta":{"totalTokens":200,"agentTimestampMs":1764580002000}}}`,
	}, "\n") + "\n"
	writeFixture(t, path, lines)

	adapter := &GrokAdapter{}
	recs, err := adapter.Collect(context.Background(), []string{dir}, newMemStore())
	if err != nil {
		t.Fatalf("Collect failed: %v", err)
	}
	if len(recs) != 2 {
		t.Fatalf("expected 2 turn records, got %d", len(recs))
	}
	assertNoSecretLeak(t, recs)
	if recs[0].InputTokens != 120 || recs[1].InputTokens != 80 {
		t.Fatalf("unexpected grok turn deltas: %+v, %+v", recs[0], recs[1])
	}
}

func TestCodeBuddyAdapterCLIAndIDE(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, filepath.Join(dir, "cli", "s1.jsonl"),
		`{"id":"cb1","model":"glm-5","timestamp":1764580000,"providerData":{"rawUsage":{"prompt_cache_hit_tokens":30,"prompt_cache_miss_tokens":70,"completion_tokens":25,"completion_thinking_tokens":10,"prompt_cache_write_tokens":5}}}`+"\n")
	writeFixture(t, filepath.Join(dir, "ide", "conv1", "messages", "m1.json"),
		`{"role":"user","message":"SECRET_PROMPT_DO_NOT_LEAK","createdAt":"2026-12-01T10:00:00Z"}`)
	writeFixture(t, filepath.Join(dir, "ide", "conv1", "messages", "m2.json"),
		`{"role":"assistant","message":"SECRET_RESPONSE_DO_NOT_LEAK","createdAt":"2026-12-01T10:00:05Z","extra":"{\"statsSnapshot\":{\"model\":\"deepseek-v3\",\"cachedInputTokens\":40,\"cacheMissTokens\":60,\"lastOutputTokens\":35,\"thinkingTokens\":12}}"}`)

	adapter := &CodeBuddyAdapter{}
	st := newMemStore()
	recs, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil {
		t.Fatalf("Collect failed: %v", err)
	}
	if len(recs) != 2 {
		t.Fatalf("expected 2 records (CLI + IDE), got %d", len(recs))
	}
	assertNoSecretLeak(t, recs)
	for _, r := range recs {
		if r.Model == "glm-5" && r.OutputTokens != 25 {
			t.Fatalf("codebuddy CLI must not double-count completion_thinking_tokens: got OutputTokens=%d, want 25", r.OutputTokens)
		}
		if r.Model == "deepseek-v3" && r.OutputTokens != 35 {
			t.Fatalf("codebuddy IDE must not double-count thinkingTokens: got OutputTokens=%d, want 35", r.OutputTokens)
		}
	}
}

func TestCodeFuseAdapter(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, filepath.Join(dir, "cf.jsonl"), strings.Join([]string{
		`{"id":"cf1","model":"qwen3-coder","timestamp":1764580000,"usage":{"promptTokens":100,"completionTokens":30,"cachedTokens":20}}`,
		`{"id":"cf2","timestamp":1764580001,"message":{"id":"m2","model":"claude-sonnet-4","usage":{"input_tokens":50,"output_tokens":15,"cache_read_input_tokens":10}}}`,
		`{"id":"cf3","timestamp":1764580002,"payload":{"model":"gpt-5-codex","last_token_usage":{"input_tokens":90,"cached_input_tokens":30,"output_tokens":25,"reasoning_output_tokens":5}}}`,
	}, "\n")+"\n")

	adapter := &CodeFuseAdapter{}
	recs, err := adapter.Collect(context.Background(), []string{dir}, newMemStore())
	if err != nil {
		t.Fatalf("Collect failed: %v", err)
	}
	if len(recs) != 3 {
		t.Fatalf("expected 3 records, got %d", len(recs))
	}
	assertNoSecretLeak(t, recs)
	if recs[0].InputTokens != 80 || recs[1].InputTokens != 50 || recs[2].InputTokens != 60 || recs[2].OutputTokens != 30 {
		t.Fatalf("unexpected codefuse records: %+v", recs)
	}
}

func TestQoderAdapterJSONLAndSQLite(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, filepath.Join(dir, "sess1", "segments", "seg1.jsonl"),
		`{"type":"model.response.completed","ts":"2026-12-01T10:00:00Z","data":{"model":"qwen-max","input_tokens":80,"output_tokens":20,"cache_read_input_tokens":10}}`+"\n")

	seedSQLite(t, filepath.Join(dir, "qoder.db"), `
		CREATE TABLE chat_record (request_id TEXT PRIMARY KEY, extra TEXT);
		CREATE TABLE chat_message (id TEXT PRIMARY KEY, session_id TEXT, request_id TEXT, role TEXT, gmt_create INTEGER, token_info TEXT);
		INSERT INTO chat_record VALUES ('req1', '{"modelConfig":{"key":"qoder-pro"}}');
		INSERT INTO chat_message VALUES ('msg1', 'sess-db', 'req1', 'assistant', 1764580000000, '{"prompt_tokens":120,"completion_tokens":30,"cached_tokens":20}');
	`)

	adapter := &QoderAdapter{}
	recs, err := adapter.Collect(context.Background(), []string{dir}, newMemStore())
	if err != nil {
		t.Fatalf("Collect failed: %v", err)
	}
	if len(recs) != 2 {
		t.Fatalf("expected 2 records (JSONL + DB), got %d", len(recs))
	}
	assertNoSecretLeak(t, recs)
}

func TestKiloCodeAdapterJSONAndSQLite(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, filepath.Join(dir, "tasks", "t1", "ui_messages.json"),
		`[{"ts":1764580000000,"type":"say","say":"api_req_started","text":"{\"model\":\"claude-sonnet-4\",\"tokensIn\":40,\"tokensOut\":10}"}]`)

	seedSQLite(t, filepath.Join(dir, "kilo.db"), `
		CREATE TABLE message (id TEXT PRIMARY KEY, session_id TEXT, time_created INTEGER, data TEXT);
		INSERT INTO message VALUES ('km1', 'ks1', 1764580000000, '{"role":"assistant","modelID":"gpt-5","cost":0.005,"tokens":{"input":70,"output":20,"cache":{"read":15,"write":5}}}');
	`)

	adapter := &KiloCodeAdapter{}
	recs, err := adapter.Collect(context.Background(), []string{dir}, newMemStore())
	if err != nil {
		t.Fatalf("Collect failed: %v", err)
	}
	if len(recs) != 2 {
		t.Fatalf("expected 2 records, got %d", len(recs))
	}
	assertNoSecretLeak(t, recs)
}

func TestCursorAdapterSQLiteDelta(t *testing.T) {
	dir := t.TempDir()
	composerVal := `{"createdAt":1764580000000,"modelConfig":{"modelName":"claude-sonnet-4"},"usageData":{"default":{"costInCents":12.5}},"padding":"0000000000000000000000000000000000000000"}`
	seedSQLite(t, filepath.Join(dir, "state.vscdb"), `
		CREATE TABLE cursorDiskKV (key TEXT PRIMARY KEY, value BLOB);
		INSERT INTO cursorDiskKV VALUES ('composerData:comp1', ?);
		INSERT INTO cursorDiskKV VALUES ('bubbleId:comp1:b1', '{"type":2,"text":"SECRET_RESPONSE_DO_NOT_LEAK","tokenCount":{"inputTokens":100,"outputTokens":40}}');
	`, composerVal)

	adapter := &CursorAdapter{}
	st := newMemStore()
	recs, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil || len(recs) != 1 {
		t.Fatalf("expected 1 record, got %d (%v)", len(recs), err)
	}
	assertNoSecretLeak(t, recs)
	if recs[0].InputTokens != 100 || recs[0].OutputTokens != 40 || recs[0].CostUSD == nil || *recs[0].CostUSD != 0.125 {
		t.Fatalf("unexpected cursor record: %+v", recs[0])
	}
}

func TestCursorAdapterBubbleQueryFailureDoesNotCommitState(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "state.vscdb")
	composerVal := `{"createdAt":1764580000000,"modelConfig":{"modelName":"claude-sonnet-4"},"padding":"0000000000000000000000000000000000000000"}`
	seedSQLite(t, dbPath, `
		CREATE TABLE cursorDiskKV (key TEXT PRIMARY KEY, value BLOB);
		INSERT INTO cursorDiskKV VALUES ('composerData:comp1', ?);
		INSERT INTO cursorDiskKV VALUES ('bubbleId:comp1:b1', '{"type":2,"text":"SECRET_RESPONSE_DO_NOT_LEAK","tokenCount":{"inputTokens":100,"outputTokens":40}}');
	`, composerVal)
	oldTime := time.Now().Add(-5 * time.Second).Truncate(time.Second)
	if err := os.Chtimes(dbPath, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	adapter := &CursorAdapter{}
	st := newMemStore()
	recs, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil || len(recs) != 1 || recs[0].InputTokens != 100 || recs[0].OutputTokens != 40 {
		t.Fatalf("first cursor collect failed: recs=%+v err=%v", recs, err)
	}
	initialOffset := st.GetOffset(dbPath)
	if initialOffset == 0 {
		t.Fatal("expected initial cursor offset to be committed")
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO cursorDiskKV VALUES ('bubbleId:comp1:b2', '{"tokenCount":{"inputTokens":60,"outputTokens":20}}')`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	adapter.scanBubbleRowsFn = func(_ context.Context, _ *sql.DB, fn func(cursorBubbleRow)) error {
		// Simulate a mid-stream rows.Err(): emit a new bubble first, then fail the query.
		fn(cursorBubbleRow{key: "bubbleId:comp1:b2", valLen: 5, cid: "comp1"})
		return errors.New("simulated bubble query failure")
	}
	recs, err = adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil || len(recs) != 0 {
		t.Fatalf("failed bubble query must not emit records: recs=%+v err=%v", recs, err)
	}
	if got := st.GetOffset(dbPath); got != initialOffset {
		t.Fatalf("failed bubble query must not advance offset: got %d, want %d", got, initialOffset)
	}
	adapter.mu.Lock()
	seenTotals := adapter.seen[dbPath]["comp1"]
	adapter.mu.Unlock()
	if seenTotals.input != 100 || seenTotals.output != 40 {
		t.Fatalf("failed bubble query overwrote seen totals: %+v", seenTotals)
	}

	adapter.scanBubbleRowsFn = nil
	recs, err = adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil || len(recs) != 1 || recs[0].InputTokens != 60 || recs[0].OutputTokens != 20 {
		t.Fatalf("recovery collect must emit only the new bubble delta (60/20), got %+v err=%v", recs, err)
	}
}

func TestCursorBubbleCacheLimit(t *testing.T) {
	if got := cursorBubbleCacheLimit(0); got != maxCursorBubbleCachePerDB {
		t.Fatalf("empty other caches: limit=%d, want %d", got, maxCursorBubbleCachePerDB)
	}
	if got := cursorBubbleCacheLimit(120000); got != maxCursorBubbleCacheEntries-120000 {
		t.Fatalf("other caches 120k: limit=%d, want %d", got, maxCursorBubbleCacheEntries-120000)
	}
	if got := cursorBubbleCacheLimit(maxCursorBubbleCacheEntries + 1); got != 0 {
		t.Fatalf("oversubscribed other caches: limit=%d, want 0", got)
	}
}

func TestFetchCursorBubbleEntriesRequiresCoverage(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "state.vscdb")
	seedSQLite(t, dbPath, `
		CREATE TABLE cursorDiskKV (key TEXT PRIMARY KEY, value BLOB);
		INSERT INTO cursorDiskKV VALUES ('bubbleId:comp1:b1', '{"tokenCount":{"inputTokens":100,"outputTokens":40}}');
	`)
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	entries, err := fetchCursorBubbleEntries(context.Background(), db, []string{"bubbleId:comp1:b1"})
	if err != nil || entries["bubbleId:comp1:b1"].input != 100 || entries["bubbleId:comp1:b1"].output != 40 {
		t.Fatalf("unexpected fetched bubble entries: entries=%+v err=%v", entries, err)
	}
	if entries, err := fetchCursorBubbleEntries(context.Background(), db, []string{"bubbleId:comp1:b1", "bubbleId:comp1:missing"}); err == nil || entries != nil {
		t.Fatalf("missing key must fail coverage check: entries=%+v err=%v", entries, err)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if entries, err := fetchCursorBubbleEntries(cancelled, db, []string{"bubbleId:comp1:b1"}); err == nil || entries != nil {
		t.Fatalf("canceled context must return an error: entries=%+v err=%v", entries, err)
	}
}

func TestZedAdapterZstdAndJSONDelta(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "threads.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite failed: %v", err)
	}

	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatalf("zstd writer failed: %v", err)
	}
	zstdPayload := enc.EncodeAll([]byte(`{"imported":false,"model":{"model":"claude-sonnet-4"},"cumulative_token_usage":{"input_tokens":120,"output_tokens":30,"cache_read_input_tokens":20}}`), nil)
	_ = enc.Close()

	_, err = db.Exec(`
		CREATE TABLE threads (id TEXT PRIMARY KEY, updated_at TEXT, created_at TEXT, data_type TEXT, data BLOB);
		INSERT INTO threads VALUES ('th1', '2026-12-01T10:00:05Z', '2026-12-01T10:00:00Z', 'zstd', ?);
		INSERT INTO threads VALUES ('th2', '2026-12-01T10:01:05Z', '2026-12-01T10:01:00Z', 'json', '{"imported":false,"model":{"model":"gpt-5"},"request_token_usage":[{"input_tokens":50,"output_tokens":15}]}');
		INSERT INTO threads VALUES ('th3', '2026-12-01T10:02:05Z', '2026-12-01T10:02:00Z', 'json', '{"imported":true,"model":{"model":"gpt-5"},"cumulative_token_usage":{"input_tokens":999,"output_tokens":999}}');
	`, zstdPayload)
	_ = db.Close()
	if err != nil {
		t.Fatalf("seed zed db failed: %v", err)
	}

	adapter := &ZedAdapter{}
	recs, err := adapter.Collect(context.Background(), []string{dir}, newMemStore())
	if err != nil {
		t.Fatalf("Collect failed: %v", err)
	}
	if len(recs) != 2 {
		t.Fatalf("expected 2 records (imported skipped), got %d", len(recs))
	}
	assertNoSecretLeak(t, recs)
}

func TestGooseZCodeKiroSQLiteAdapters(t *testing.T) {
	// Goose
	gooseDir := t.TempDir()
	seedSQLite(t, filepath.Join(gooseDir, "sessions.db"), `
		CREATE TABLE sessions (id TEXT PRIMARY KEY, model_config_json TEXT, created_at TEXT, total_tokens INTEGER, input_tokens INTEGER, output_tokens INTEGER, accumulated_total_tokens INTEGER, accumulated_input_tokens INTEGER, accumulated_output_tokens INTEGER);
		INSERT INTO sessions VALUES ('gs1', '{"model_name":"claude-sonnet-4"}', '2026-12-01 10:00:00', 100, 80, 20, 150, 110, 40);
	`)
	grecs, err := (&GooseAdapter{}).Collect(context.Background(), []string{gooseDir}, newMemStore())
	if err != nil || len(grecs) != 1 || grecs[0].InputTokens != 110 || grecs[0].OutputTokens != 40 {
		t.Fatalf("unexpected goose records: %+v (%v)", grecs, err)
	}
	assertNoSecretLeak(t, grecs)

	// ZCode
	zcodeDir := t.TempDir()
	seedSQLite(t, filepath.Join(zcodeDir, "db.sqlite"), `
		CREATE TABLE session (id TEXT PRIMARY KEY, directory TEXT);
		CREATE TABLE model_usage (id TEXT PRIMARY KEY, session_id TEXT, model_id TEXT, status TEXT, started_at INTEGER, input_tokens INTEGER, output_tokens INTEGER, reasoning_tokens INTEGER, cache_read_input_tokens INTEGER, cache_creation_input_tokens INTEGER);
		INSERT INTO session VALUES ('zs1', '/Users/alice/secret-repo');
		INSERT INTO model_usage VALUES ('zm1', 'zs1', 'GLM-5', 'completed', 1764580000000, 90, 20, 10, 15, 5);
	`)
	zrecs, err := (&ZCodeAdapter{}).Collect(context.Background(), []string{zcodeDir}, newMemStore())
	if err != nil || len(zrecs) != 1 || zrecs[0].Model != "glm-5" ||
		zrecs[0].InputTokens != 75 || zrecs[0].OutputTokens != 30 ||
		zrecs[0].CacheReadTokens != 15 || zrecs[0].CacheWriteTokens != 5 {
		t.Fatalf("unexpected zcode records: %+v (%v)", zrecs, err)
	}
	assertNoSecretLeak(t, zrecs)

	// Kiro
	kiroDir := t.TempDir()
	seedSQLite(t, filepath.Join(kiroDir, "devdata.sqlite"), `
		CREATE TABLE tokens_generated (id INTEGER PRIMARY KEY, model TEXT, provider TEXT, tokens_prompt INTEGER, tokens_generated INTEGER, timestamp INTEGER);
		INSERT INTO tokens_generated VALUES (1, 'anthropic.claude_sonnet_4-20250514-v1:0', 'bedrock', 120, 35, 1764580000);
	`)
	writeFixture(t, filepath.Join(kiroDir, "tokens_generated.jsonl"),
		`{"id":"kj1","model":"claude-haiku-4","tokens_prompt":50,"tokens_generated":15,"timestamp":"2026-12-01T10:00:00Z"}`+"\n")
	krecs, err := (&KiroAdapter{}).Collect(context.Background(), []string{kiroDir}, newMemStore())
	if err != nil || len(krecs) != 2 {
		t.Fatalf("unexpected kiro records: %+v (%v)", krecs, err)
	}
	assertNoSecretLeak(t, krecs)
}

func TestQoderCNProjectsJSONLAndPrivacy(t *testing.T) {
	dir := t.TempDir()
	projFile := filepath.Join(dir, "projects", "proj-a", "sess-qoder-cn.jsonl")
	writeFixture(t, projFile,
		`{"type":"assistant","uuid":"u1","sessionId":"sess-qoder-cn","cwd":"/tmp/SECRET_PROMPT_DO_NOT_LEAK","timestamp":"2026-12-01T10:00:00Z","message":{"id":"msg-q1","model":"qwen3-coder","stop_reason":"end_turn","usage":{"input_tokens":120,"output_tokens":45,"cache_read_input_tokens":80,"cache_creation_input_tokens":15}}}`+"\n"+
			`{"type":"assistant","uuid":"u2","sessionId":"sess-qoder-cn","timestamp":"2026-12-01T10:01:00Z","message":{"id":"msg-q2","model":"qwen3-coder","stop_reason":null,"usage":{"input_tokens":10,"output_tokens":1}}}`+"\n")

	adapter := &QoderAdapter{}
	det := adapter.Detect([]string{dir})
	if !det.Detected || !det.Readable || det.FileCount != 1 {
		t.Fatalf("expected qoder-cn projects jsonl detected, got %+v", det)
	}
	st := newMemStore()
	recs, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil || len(recs) != 1 {
		t.Fatalf("expected 1 qoder-cn record, got %d (err=%v)", len(recs), err)
	}
	assertNoSecretLeak(t, recs)
	if recs[0].Tool != protocol.ToolQoder || recs[0].Model != "qwen3-coder" ||
		recs[0].InputTokens != 40 || recs[0].OutputTokens != 45 ||
		recs[0].CacheReadTokens != 80 || recs[0].CacheWriteTokens != 15 {
		t.Fatalf("unexpected qoder-cn record: %+v", recs[0])
	}
}

func TestWorkBuddyAdapterAndPrivacy(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "projects", "proj-wb", "sess-wb-1.jsonl")
	writeFixture(t, logFile,
		`{"id":"wb-1","sessionId":"sess-wb-1","cwd":"/tmp/SECRET_PROMPT_DO_NOT_LEAK","timestamp":1764580000000,"type":"message","role":"assistant","providerData":{"model":"claude-sonnet-4-5","rawUsage":{"prompt_tokens":200,"completion_tokens":60,"prompt_cache_hit_tokens":50,"prompt_cache_write_tokens":25,"completion_thinking_tokens":10}}}`+"\n"+
			`{"id":"wb-2","sessionId":"sess-wb-1","timestamp":1764580005000,"type":"message","role":"assistant","providerData":{"requestModelId":"glm-5"},"message":{"usage":{"input_tokens":90,"output_tokens":30,"cache_read_input_tokens":20}}}`+"\n"+
			`{"id":"wb-3","sessionId":"sess-wb-1","timestamp":1764580010000,"type":"message","role":"assistant","providerData":{"model":"claude-sonnet-4-5","rawUsage":{"prompt_tokens":100,"completion_tokens":0,"completion_thinking_tokens":15}}}`+"\n"+
			`{"id":"wb-4","sessionId":"sess-wb-1","timestamp":1764580015000,"type":"message","role":"assistant","providerData":{"requestModelId":"glm-5"},"message":{"usage":{"input_tokens":50,"output_tokens":10,"cache_read_input_tokens":50}}}`+"\n")

	adapter := &WorkBuddyAdapter{}
	det := adapter.Detect([]string{dir})
	if !det.Detected || !det.Readable || det.FileCount != 1 {
		t.Fatalf("expected workbuddy jsonl detected, got %+v", det)
	}
	st := newMemStore()
	recs, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil || len(recs) != 4 {
		t.Fatalf("expected 4 workbuddy records, got %d (err=%v)", len(recs), err)
	}
	assertNoSecretLeak(t, recs)
	if recs[0].Tool != protocol.ToolWorkBuddy || recs[0].Model != "claude-sonnet-4-5" ||
		recs[0].InputTokens != 150 || recs[0].OutputTokens != 60 ||
		recs[0].CacheReadTokens != 50 || recs[0].CacheWriteTokens != 25 {
		t.Fatalf("unexpected workbuddy record[0]: %+v", recs[0])
	}
	if recs[1].Model != "glm-5" || recs[1].InputTokens != 70 || recs[1].OutputTokens != 30 || recs[1].CacheReadTokens != 20 {
		t.Fatalf("unexpected workbuddy record[1]: %+v", recs[1])
	}
	if recs[2].InputTokens != 100 || recs[2].OutputTokens != 15 {
		t.Fatalf("unexpected workbuddy record[2] fallback: %+v", recs[2])
	}
	if recs[3].InputTokens != 0 || recs[3].CacheReadTokens != 50 || recs[3].OutputTokens != 10 {
		t.Fatalf("workbuddy 100%% cache hit must subtract full cache_read from input_tokens, got %+v", recs[3])
	}
}

func TestDeepSeekHarnessAdapterAndPrivacy(t *testing.T) {
	dir := t.TempDir()
	sessFile := filepath.Join(dir, "session-dsh-1.json")
	writeFixture(t, sessFile, `{
  "version": 1,
  "record": {
    "identity": { "createdAt": 1764580000000, "cwd": "/tmp/SECRET_PROMPT_DO_NOT_LEAK" },
    "rows": {
      "tokenUsage": { "ver": 1, "seq": 1, "val": { "totals": { "uncachedInputTokens": 300, "outputTokens": 80, "cacheReadTokens": 120, "cacheWriteTokens": 40 } } },
      "modelSelection": { "ver": 1, "seq": 1, "val": { "lastUsed": { "model": "deepseek-reasoner" } } },
      "sessionListMetadata": { "ver": 1, "seq": 1, "val": { "blank": false, "lastPromptAt": 1764580010000 } }
    }
  }
}`)

	adapter := &DeepSeekHarnessAdapter{}
	det := adapter.Detect([]string{dir})
	if !det.Detected || !det.Readable || det.FileCount != 1 {
		t.Fatalf("expected deepseek-harness json detected, got %+v", det)
	}
	st := newMemStore()
	recs, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil || len(recs) != 1 {
		t.Fatalf("expected 1 deepseek-harness record, got %d (err=%v)", len(recs), err)
	}
	assertNoSecretLeak(t, recs)
	if recs[0].Tool != protocol.ToolDeepSeekHarness || recs[0].Model != "deepseek-reasoner" ||
		recs[0].InputTokens != 300 || recs[0].OutputTokens != 80 ||
		recs[0].CacheReadTokens != 120 || recs[0].CacheWriteTokens != 40 {
		t.Fatalf("unexpected deepseek-harness record: %+v", recs[0])
	}

	// Second run on unchanged file should yield 0 records.
	recs2, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil || len(recs2) != 0 {
		t.Fatalf("expected 0 records on unchanged file, got %d (err=%v)", len(recs2), err)
	}

	// Update cumulative totals and ensure delta is emitted.
	writeFixture(t, sessFile, `{
  "version": 1,
  "record": {
    "identity": { "createdAt": 1764580000000, "cwd": "/tmp/SECRET_PROMPT_DO_NOT_LEAK" },
    "rows": {
      "tokenUsage": { "ver": 1, "seq": 2, "val": { "totals": { "uncachedInputTokens": 450, "outputTokens": 110, "cacheReadTokens": 120, "cacheWriteTokens": 40 } } },
      "modelSelection": { "ver": 1, "seq": 1, "val": { "lastUsed": { "model": "deepseek-reasoner" } } },
      "sessionListMetadata": { "ver": 1, "seq": 2, "val": { "blank": false, "lastPromptAt": 1764580020000 } }
    }
  }
}`)
	recs3, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil || len(recs3) != 1 || recs3[0].InputTokens != 150 || recs3[0].OutputTokens != 30 {
		t.Fatalf("expected delta record (150 in, 30 out), got %+v (err=%v)", recs3, err)
	}
}

func TestDroidSettingsAdapterAndDelta(t *testing.T) {
	emptyHome := t.TempDir()
	t.Setenv("AGENT_HOST_HOME", "")
	t.Setenv("HOME", emptyHome)
	t.Setenv("USERPROFILE", emptyHome)

	home := t.TempDir()
	t.Setenv("FACTORY_HOME_OVERRIDE", home)
	settingsPath := filepath.Join(home, ".factory", "sessions", "proj-a", "sess-droid-1.settings.json")
	stamp := time.Now()
	writeSettings := func(input, output int) {
		t.Helper()
		writeFixture(t, settingsPath, fmt.Sprintf(`{"model":"claude-sonnet-4-5","tokenUsage":{"inputTokens":%d,"outputTokens":%d,"cacheReadTokens":120,"cacheCreationTokens":30}}`, input, output))
		if err := os.Chtimes(settingsPath, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	writeSettings(200, 50)

	adapter := &DroidAdapter{}
	det := adapter.Detect(nil)
	if !det.Detected || !det.Readable || det.FileCount != 1 {
		t.Fatalf("expected droid settings.json detected via FACTORY_HOME_OVERRIDE, got %+v", det)
	}

	st := newMemStore()
	recs, err := adapter.Collect(context.Background(), nil, st)
	if err != nil || len(recs) != 1 {
		t.Fatalf("expected 1 droid record, got %d (err=%v)", len(recs), err)
	}
	assertNoSecretLeak(t, recs)
	if recs[0].Tool != protocol.ToolDroid || recs[0].Model != "claude-sonnet-4-5" ||
		recs[0].InputTokens != 200 || recs[0].OutputTokens != 50 ||
		recs[0].CacheReadTokens != 120 || recs[0].CacheWriteTokens != 30 {
		t.Fatalf("unexpected droid record: %+v", recs[0])
	}

	// Unchanged file yields 0 records.
	recs2, err := adapter.Collect(context.Background(), nil, st)
	if err != nil || len(recs2) != 0 {
		t.Fatalf("expected 0 records on unchanged settings, got %d (err=%v)", len(recs2), err)
	}

	// Cumulative update yields delta only.
	writeSettings(310, 85)
	recs3, err := adapter.Collect(context.Background(), nil, st)
	if err != nil || len(recs3) != 1 || recs3[0].InputTokens != 110 || recs3[0].OutputTokens != 35 {
		t.Fatalf("expected delta (110 in, 35 out), got %+v (err=%v)", recs3, err)
	}
	if repeated, err := adapter.Collect(t.Context(), nil, st); err != nil || len(repeated) != 0 {
		t.Fatalf("unexpected records after re-reading the same totals: %+v (err=%v)", repeated, err)
	}

	// Verify watermark persists across store reload and fresh adapter instance.
	statePath := filepath.Join(t.TempDir(), "state.json")
	st1, err := store.Open(statePath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	recsPersist1, err := (&DroidAdapter{}).Collect(context.Background(), nil, st1)
	if err != nil || len(recsPersist1) != 1 || recsPersist1[0].InputTokens != 310 || recsPersist1[0].OutputTokens != 85 {
		t.Fatalf("first persistent collect unexpected: %+v (err=%v)", recsPersist1, err)
	}
	if err := st1.Save(); err != nil {
		t.Fatalf("st1.Save: %v", err)
	}

	writeSettings(340, 100)
	st2, err := store.Open(statePath)
	if err != nil {
		t.Fatalf("store.Open reload: %v", err)
	}
	recsPersist2, err := (&DroidAdapter{}).Collect(context.Background(), nil, st2)
	if err != nil || len(recsPersist2) != 1 || recsPersist2[0].InputTokens != 30 || recsPersist2[0].OutputTokens != 15 ||
		recsPersist2[0].CacheReadTokens != 0 || recsPersist2[0].CacheWriteTokens != 0 {
		t.Fatalf("expected delta (30,15,0,0) after restart, got %+v (err=%v)", recsPersist2, err)
	}
}

func TestPiAdapterForkAndUsageEvents(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "2026-12-10_fork.jsonl")
	content := strings.Join([]string{
		`{"type":"session","id":"pi-fork-1","timestamp":"2026-12-10T10:00:00Z"}`,
		`{"type":"message","id":"old-parent","timestamp":"2026-12-10T09:50:00Z","message":{"role":"assistant","model":"claude-sonnet-4","usage":{"input":999,"output":999}}}`,
		`{"type":"message","id":"m1","timestamp":"2026-12-10T10:01:00Z","message":{"role":"assistant","model":"deepseek-v4","usage":{"input":120,"output":40,"cacheRead":20,"reasoning":15}}}`,
		`{"type":"compaction","id":"c1","timestamp":"2026-12-10T10:02:00Z","usage":{"input":30,"output":10}}`,
		`{"type":"model_usage","id":"u1","timestamp":"2026-12-10T10:03:00Z","model":"gpt-5","usage":{"input":50,"output":0,"reasoning":12}}`,
	}, "\n") + "\n"
	writeFixture(t, path, content)

	adapter := &PiAdapter{}
	recs, err := adapter.Collect(context.Background(), []string{dir}, newMemStore())
	if err != nil || len(recs) != 3 {
		t.Fatalf("expected 3 pi records (fork skipped), got %d (err=%v)", len(recs), err)
	}
	assertNoSecretLeak(t, recs)
	if recs[0].OutputTokens != 40 || recs[1].Model != "deepseek-v4" || recs[2].Model != "gpt-5" || recs[2].OutputTokens != 12 {
		t.Fatalf("unexpected pi records: %+v", recs)
	}
}

func TestDeepSeekHarnessZstdSessionAndSeed(t *testing.T) {
	dir := t.TempDir()
	sessDir := filepath.Join(dir, "sessions", "proj-1", "session-dsh-z1")
	zstdPath := filepath.Join(sessDir, "session.v4.jsonl.zstd")
	rawLines := strings.Join([]string{
		`{"type":"session","id":"dsh-z1","cwd":"/tmp/SECRET_PROMPT_DO_NOT_LEAK","version":4,"isSeeded":true}`,
		`{"type":"assistant/message","seq":1,"time":1764580000000,"data":{"model":"deepseek-chat","usage":{"inputTokens":999,"outputTokens":99,"cacheReadTokens":0}}}`,
		`{"type":"session/end-seed","seq":2,"time":1764580001000,"data":{"inherited":true}}`,
		`{"type":"assistant/message","seq":3,"time":1764580005000,"data":{"model":"deepseek-reasoner","usage":{"inputTokens":400,"outputTokens":90,"cacheReadTokens":1200,"reasoningTokens":40}}}`,
	}, "\n") + "\n"
	writeZstdFixture(t, zstdPath, rawLines)

	// Matching projcache file for the same session must be skipped to prevent double counting.
	writeFixture(t, filepath.Join(dir, "storages", "session_projcache", "sessions", "session-dsh-z1.json"),
		`{"version":1,"record":{"rows":{"tokenUsage":{"val":{"totals":{"uncachedInputTokens":400,"outputTokens":90,"cacheReadTokens":1200}}}}}}`)

	adapter := &DeepSeekHarnessAdapter{}
	st := newMemStore()
	recs, err := adapter.Collect(context.Background(), []string{filepath.Join(dir, "sessions"), filepath.Join(dir, "storages", "session_projcache", "sessions")}, st)
	if err != nil || len(recs) != 1 {
		t.Fatalf("expected 1 dsh zstd record (seed skipped, projcache deduplicated), got %d (err=%v)", len(recs), err)
	}
	assertNoSecretLeak(t, recs)
	if recs[0].Model != "deepseek-reasoner" || recs[0].InputTokens != 400 || recs[0].OutputTokens != 90 || recs[0].CacheReadTokens != 1200 {
		t.Fatalf("unexpected dsh zstd record: %+v", recs[0])
	}

	// Second run on unchanged file yields 0.
	recs2, err := adapter.Collect(context.Background(), []string{filepath.Join(dir, "sessions"), filepath.Join(dir, "storages", "session_projcache", "sessions")}, st)
	if err != nil || len(recs2) != 0 {
		t.Fatalf("expected 0 records on second dsh run, got %d (err=%v)", len(recs2), err)
	}
}

func TestGeminiCLISessionJSONLAndEnv(t *testing.T) {
	emptyHome := t.TempDir()
	t.Setenv("AGENT_HOST_HOME", "")
	t.Setenv("HOME", emptyHome)
	t.Setenv("USERPROFILE", emptyHome)

	home := t.TempDir()
	t.Setenv("GEMINI_CLI_HOME", home)
	chatFile := filepath.Join(home, ".gemini", "tmp", "proj-g", "chats", "session-1.jsonl")
	writeFixture(t, chatFile,
		`{"id":"gm1","sessionId":"s-g1","timestamp":"2026-12-10T10:00:00Z","model":"gemini-2.5-pro","tokens":{"input":300,"output":45,"cached":100}}`+"\n")

	adapter := &GeminiCLIAdapter{}
	det := adapter.Detect(nil)
	if !det.Detected || !det.Readable || det.FileCount != 1 {
		t.Fatalf("expected gemini jsonl detected via GEMINI_CLI_HOME, got %+v", det)
	}
	st := newMemStore()
	recs, err := adapter.Collect(context.Background(), nil, st)
	if err != nil || len(recs) != 1 {
		t.Fatalf("expected 1 gemini jsonl record, got %d (err=%v)", len(recs), err)
	}
	assertNoSecretLeak(t, recs)
	if recs[0].InputTokens != 200 || recs[0].OutputTokens != 45 || recs[0].CacheReadTokens != 100 {
		t.Fatalf("unexpected gemini jsonl record: %+v", recs[0])
	}
}

func TestClineCLI3MessagesAndEnv(t *testing.T) {
	emptyHome := t.TempDir()
	t.Setenv("AGENT_HOST_HOME", "")
	t.Setenv("HOME", emptyHome)
	t.Setenv("USERPROFILE", emptyHome)

	sessDir := t.TempDir()
	t.Setenv("CLINE_SESSION_DATA_DIR", sessDir)
	msgFile := filepath.Join(sessDir, "cli3-sess-1", "cli3-sess-1.messages.json")
	writeFixture(t, msgFile, `[
		{"ts":1764580000000,"role":"user","content":"SECRET_PROMPT_DO_NOT_LEAK"},
		{"ts":1764580005000,"role":"assistant","modelInfo":{"id":"claude-sonnet-4"},"metrics":{"inputTokens":250,"outputTokens":40,"cacheReadTokens":150,"cacheWriteTokens":20}}
	]`)

	adapter := &ClineAdapter{}
	det := adapter.Detect(nil)
	if !det.Detected || !det.Readable || det.FileCount != 1 {
		t.Fatalf("expected cline CLI 3 messages.json detected, got %+v", det)
	}
	st := newMemStore()
	recs, err := adapter.Collect(context.Background(), nil, st)
	if err != nil || len(recs) != 1 {
		t.Fatalf("expected 1 cline CLI 3 record, got %d (err=%v)", len(recs), err)
	}
	assertNoSecretLeak(t, recs)
	if recs[0].Model != "claude-sonnet-4" || recs[0].InputTokens != 100 || recs[0].OutputTokens != 40 ||
		recs[0].CacheReadTokens != 150 || recs[0].CacheWriteTokens != 20 {
		t.Fatalf("unexpected cline CLI 3 record: %+v", recs[0])
	}
}

func TestQoderEnvRoots(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cfgDir := filepath.Join(home, "custom-qoder")
	t.Setenv("QODER_CONFIG_DIR", cfgDir)
	segFile := filepath.Join(cfgDir, "logs", "sessions", "sess-env-1", "segments", "seg-1.jsonl")
	writeFixture(t, segFile, `{"type":"model.response.completed","ts":1764580000000,"data":{"model":"qwen3-coder","input_tokens":80,"output_tokens":20}}`+"\n")

	adapter := &QoderAdapter{}
	det := adapter.Detect(nil)
	if !det.Detected || !det.Readable || det.FileCount != 1 {
		t.Fatalf("expected qoder detected via QODER_CONFIG_DIR, got %+v", det)
	}
	recs, err := adapter.Collect(context.Background(), nil, newMemStore())
	if err != nil || len(recs) != 1 || recs[0].InputTokens != 80 || recs[0].OutputTokens != 20 {
		t.Fatalf("unexpected qoder env records: %+v (err=%v)", recs, err)
	}
}

func TestPiEcosystemAdaptersRaftCindyStepCode(t *testing.T) {
	line := `{"type":"message","id":"m1","timestamp":"2026-12-10T10:00:00Z","message":{"role":"assistant","model":"deepseek-v4","content":"SECRET_PROMPT_DO_NOT_LEAK","usage":{"input":100,"output":25,"cacheRead":50,"cacheWrite":5,"reasoning":10}}}` + "\n"

	// Raft
	raftDir := t.TempDir()
	writeFixture(t, filepath.Join(raftDir, "agents", "ag1", ".pi-sessions", "s1.jsonl"), line)
	raftRecs, err := NewRaftAdapter().Collect(context.Background(), []string{filepath.Join(raftDir, "agents")}, newMemStore())
	if err != nil || len(raftRecs) != 1 || raftRecs[0].Tool != protocol.ToolRaft || raftRecs[0].OutputTokens != 25 {
		t.Fatalf("unexpected raft records: %+v (%v)", raftRecs, err)
	}
	assertNoSecretLeak(t, raftRecs)

	// Cindy
	cindyDir := t.TempDir()
	writeFixture(t, filepath.Join(cindyDir, "s1.jsonl"), line)
	cindyRecs, err := NewCindyAdapter().Collect(context.Background(), []string{cindyDir}, newMemStore())
	if err != nil || len(cindyRecs) != 1 || cindyRecs[0].Tool != protocol.ToolCindy || cindyRecs[0].InputTokens != 100 {
		t.Fatalf("unexpected cindy records: %+v (%v)", cindyRecs, err)
	}
	assertNoSecretLeak(t, cindyRecs)

	// Step Code
	stepDir := t.TempDir()
	writeFixture(t, filepath.Join(stepDir, "--cwd--", "s1.jsonl"), line)
	stepRecs, err := NewStepCodeAdapter().Collect(context.Background(), []string{stepDir}, newMemStore())
	if err != nil || len(stepRecs) != 1 || stepRecs[0].Tool != protocol.ToolStepCode || stepRecs[0].CacheReadTokens != 50 {
		t.Fatalf("unexpected stepcode records: %+v (%v)", stepRecs, err)
	}
	assertNoSecretLeak(t, stepRecs)
}

func TestMiniMaxAndOpenMausBotAndLiveAgentAdapters(t *testing.T) {
	// MiniMax Code
	mmDir := t.TempDir()
	writeFixture(t, filepath.Join(mmDir, "2026", "12", "10", "sess-mm", "messages.jsonl"), strings.Join([]string{
		`{"message_id":"mm1","message":{"role":"assistant","model":"m2","content":"SECRET_PROMPT_DO_NOT_LEAK","timestamp":1764580000000,"usage":{"input":123,"output":17,"cacheRead":50,"cacheWrite":20,"reasoning":5}}}`,
		`{"message_id":"mm1","message":{"role":"assistant","model":"m2","timestamp":1764580000000,"usage":{"input":123,"output":17,"cacheRead":50,"cacheWrite":20}}}`,
	}, "\n")+"\n")
	mmRecs, err := (&MiniMaxCodeAdapter{}).Collect(context.Background(), []string{mmDir}, newMemStore())
	if err != nil || len(mmRecs) != 1 || mmRecs[0].Tool != protocol.ToolMiniMaxCode || mmRecs[0].InputTokens != 123 || mmRecs[0].OutputTokens != 17 {
		t.Fatalf("unexpected minimax records: %+v (%v)", mmRecs, err)
	}
	assertNoSecretLeak(t, mmRecs)

	// OpenMausBot
	ombDir := t.TempDir()
	writeFixture(t, filepath.Join(ombDir, "2026-12.jsonl"), strings.Join([]string{
		`{"threadId":"t1","driverKind":"grok","model":"grok-4","input":200,"cachedInput":120,"cacheWrite":10,"output":30,"at":1764580000000}`,
		`{"threadId":"t2","driverKind":"claude","model":"claude-sonnet-4","input":999,"cachedInput":0,"cacheWrite":0,"output":99,"at":1764580001000}`,
	}, "\n")+"\n")
	ombRecs, err := (&OpenMausBotAdapter{}).Collect(context.Background(), []string{ombDir}, newMemStore())
	if err != nil || len(ombRecs) != 1 || ombRecs[0].Tool != protocol.ToolOpenMausBot || ombRecs[0].InputTokens != 70 || ombRecs[0].OutputTokens != 30 {
		t.Fatalf("unexpected openmausbot records: %+v (%v)", ombRecs, err)
	}
	assertNoSecretLeak(t, ombRecs)

	// LiveAgent
	laDir := t.TempDir()
	writeFixture(t, filepath.Join(laDir, "proj", "s1", "session.jsonl"), strings.Join([]string{
		`{"type":"session_meta","payload":{"id":"la-1","cwd":"/tmp/SECRET_PROMPT_DO_NOT_LEAK","model":"gpt-5 @ openai","fork_seq":2}}`,
		`{"type":"message","payload":{"seq":2,"message":{"id":"old","role":"assistant","usage":{"input_tokens":999,"output_tokens":99}}}}`,
		`{"type":"message","payload":{"seq":3,"sent_at":"2026-12-10T10:00:00Z","message":{"id":"m3","role":"assistant","content":"SECRET_RESPONSE_DO_NOT_LEAK","usage":{"input_tokens":150,"output_tokens":40,"cache_read_input_tokens":50}}}}`,
	}, "\n")+"\n")
	laRecs, err := (&LiveAgentAdapter{}).Collect(context.Background(), []string{laDir}, newMemStore())
	if err != nil || len(laRecs) != 1 || laRecs[0].Tool != protocol.ToolLiveAgent || laRecs[0].Model != "gpt-5" || laRecs[0].InputTokens != 150 {
		t.Fatalf("unexpected liveagent records: %+v (%v)", laRecs, err)
	}
	assertNoSecretLeak(t, laRecs)
}

func TestDevinAlmaCatPawDimSQLiteAdapters(t *testing.T) {
	// Devin (SQLite + request_id dedup)
	devinDir := t.TempDir()
	seedSQLite(t, filepath.Join(devinDir, "sessions.db"), `
		CREATE TABLE message_nodes (session_id TEXT, chat_message TEXT);
		INSERT INTO message_nodes VALUES ('dv1', '{"message_id":"m1","role":"assistant","content":"SECRET_PROMPT_DO_NOT_LEAK","metadata":{"request_id":"req-1","generation_model":"swe-2-high","created_at":"2026-12-10T10:00:00Z","metrics":{"input_tokens":180,"output_tokens":45,"cache_read_tokens":60,"cache_creation_tokens":15}}}');
		INSERT INTO message_nodes VALUES ('dv1', '{"message_id":"m2","role":"assistant","metadata":{"request_id":"req-1","generation_model":"swe-2-high","created_at":"2026-12-10T10:00:00Z","metrics":{"input_tokens":180,"output_tokens":45,"cache_read_tokens":60,"cache_creation_tokens":15}}}');
	`)
	stDevin := newMemStore()
	dRecs, err := (&DevinAdapter{}).Collect(context.Background(), []string{devinDir}, stDevin)
	if err != nil || len(dRecs) != 1 || dRecs[0].Tool != protocol.ToolDevin || dRecs[0].InputTokens != 180 || dRecs[0].OutputTokens != 45 {
		t.Fatalf("unexpected devin records: %+v (%v)", dRecs, err)
	}
	assertNoSecretLeak(t, dRecs)

	// Alma
	almaDir := t.TempDir()
	seedSQLite(t, filepath.Join(almaDir, "chat_threads.db"), `
		CREATE TABLE usage_records (thread_id TEXT, model TEXT, input_tokens INTEGER, output_tokens INTEGER, cached_input_tokens INTEGER, cache_write_input_tokens INTEGER, timestamp TEXT);
		INSERT INTO usage_records VALUES ('th1', 'claude-sonnet-4', 300, 60, 150, 50, '2026-12-10T10:00:00Z');
	`)
	aRecs, err := (&AlmaAdapter{}).Collect(context.Background(), []string{almaDir}, newMemStore())
	if err != nil || len(aRecs) != 1 || aRecs[0].Tool != protocol.ToolAlma || aRecs[0].InputTokens != 100 || aRecs[0].CacheReadTokens != 150 || aRecs[0].CacheWriteTokens != 50 {
		t.Fatalf("unexpected alma records: %+v (%v)", aRecs, err)
	}
	assertNoSecretLeak(t, aRecs)

	// CatPaw
	cpDir := t.TempDir()
	seedSQLite(t, filepath.Join(cpDir, "globalCache.sqlite"), `
		CREATE TABLE t_ui_messages (message_id TEXT, conversation_id TEXT, create_time INTEGER, content TEXT);
		INSERT INTO t_ui_messages VALUES ('cm1', 'conv1', 1764580000000, '{"responseId":"r1","actualUseModelName":"deepseek-v4","content":"SECRET_PROMPT_DO_NOT_LEAK","tokenUsage":{"prompt_tokens":200,"completion_tokens":40,"prompt_tokens_details":{"cached_tokens":120}}}');
		INSERT INTO t_ui_messages VALUES ('cm2', 'conv1', 1764580001000, '{"responseId":"r1","actualUseModelName":"deepseek-v4","tokenUsage":{"prompt_tokens":200,"completion_tokens":40,"prompt_tokens_details":{"cached_tokens":120}}}');
	`)
	cpRecs, err := (&CatPawAdapter{}).Collect(context.Background(), []string{cpDir}, newMemStore())
	if err != nil || len(cpRecs) != 1 || cpRecs[0].Tool != protocol.ToolCatPaw || cpRecs[0].InputTokens != 80 || cpRecs[0].CacheReadTokens != 120 {
		t.Fatalf("unexpected catpaw records: %+v (%v)", cpRecs, err)
	}
	assertNoSecretLeak(t, cpRecs)

	// Dim
	dimDir := t.TempDir()
	seedSQLite(t, filepath.Join(dimDir, "dimcode.sqlite"), `
		CREATE TABLE timeline_events (branch_id TEXT, kind TEXT, body TEXT);
		INSERT INTO timeline_events VALUES ('b1', 'model/usage', '{"encoding":"event","record":{"event":{"id":"e1","create_at":1764580000000,"data":{"request_id":"dr1","model":"glm-5","usage":{"promptTokens":250,"completionTokens":55,"cacheReadTokens":100,"cacheWriteTokens":20}}}}}');
	`)
	dimRecs, err := (&DimAdapter{}).Collect(context.Background(), []string{dimDir}, newMemStore())
	if err != nil || len(dimRecs) != 1 || dimRecs[0].Tool != protocol.ToolDim || dimRecs[0].InputTokens != 130 || dimRecs[0].OutputTokens != 55 {
		t.Fatalf("unexpected dim records: %+v (%v)", dimRecs, err)
	}
	assertNoSecretLeak(t, dimRecs)
}

func TestNewAdaptersRegressions(t *testing.T) {
	// 1. AlmaAdapter preserves dbSigs across Collect calls.
	almaDir := t.TempDir()
	almaDBPath := filepath.Join(almaDir, "chat_threads.db")
	adb, err := sql.Open("sqlite", almaDBPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = adb.Exec(`
		CREATE TABLE usage_records (thread_id TEXT, model TEXT, input_tokens INTEGER, output_tokens INTEGER, cached_input_tokens INTEGER, cache_write_input_tokens INTEGER, timestamp TEXT);
		CREATE TABLE aux_usage_records (thread_id TEXT, model TEXT, input_tokens INTEGER, output_tokens INTEGER, cached_input_tokens INTEGER, cache_write_input_tokens INTEGER, timestamp TEXT);
		INSERT INTO usage_records VALUES ('t1', 'claude-sonnet-4', 100, 20, 40, 0, '2026-12-10T10:00:00Z');
	`)
	_ = adb.Close()
	if err != nil {
		t.Fatal(err)
	}
	oldAlmaTime := time.Now().Add(-5 * time.Second).Truncate(time.Second)
	if err := os.Chtimes(almaDBPath, oldAlmaTime, oldAlmaTime); err != nil {
		t.Fatal(err)
	}
	alma := &AlmaAdapter{}
	almaState := newMemStore()
	r1, err := alma.Collect(context.Background(), []string{almaDir}, almaState)
	if err != nil || len(r1) != 1 {
		t.Fatalf("alma first collect failed: %+v (%v)", r1, err)
	}
	alma.mu.Lock()
	sigCount := len(alma.dbSigs)
	alma.mu.Unlock()
	if sigCount != 2 {
		t.Fatalf("expected 2 preserved dbSigs entries for Alma, got %d", sigCount)
	}

	// 2. LiveAgentAdapter handles seq=0 without dedup collision and preserves session_meta on incremental append across restarts.
	laDir := t.TempDir()
	laFile := filepath.Join(laDir, "dir-fallback", "session.jsonl")
	writeFixture(t, laFile, strings.Join([]string{
		`{"type":"session_meta","payload":{"id":"meta-sess-1","cwd":"/repo/proj","model":"kimi-k2","fork_seq":0}}`,
		`{"type":"message","payload":{"seq":0,"sent_at":1764580000000,"message":{"role":"assistant","usage":{"input_tokens":10,"output_tokens":5}}}}`,
		`{"type":"message","payload":{"seq":0,"sent_at":1764580001000,"message":{"role":"assistant","usage":{"input_tokens":20,"output_tokens":8}}}}`,
	}, "\n")+"\n")

	laState := newMemStore()
	la1 := &LiveAgentAdapter{}
	laRecs1, err := la1.Collect(context.Background(), []string{laDir}, laState)
	if err != nil || len(laRecs1) != 2 {
		t.Fatalf("expected 2 liveagent records (no seq=0 collision), got %d (%v)", len(laRecs1), err)
	}
	if laRecs1[0].DedupKey == laRecs1[1].DedupKey {
		t.Fatal("expected distinct DedupKeys for seq=0 messages at different offsets")
	}

	// Append a new message and collect with a fresh LiveAgentAdapter instance (simulating restart).
	f, err := os.OpenFile(laFile, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"type":"message","payload":{"seq":1,"sent_at":1764580002000,"message":{"role":"assistant","usage":{"input_tokens":30,"output_tokens":12}}}}` + "\n")
	_ = f.Close()

	la2 := &LiveAgentAdapter{}
	laRecs2, err := la2.Collect(context.Background(), []string{laDir}, laState)
	if err != nil || len(laRecs2) != 1 {
		t.Fatalf("expected 1 liveagent record on incremental append, got %d (%v)", len(laRecs2), err)
	}
	if laRecs2[0].Model != "kimi-k2" || laRecs2[0].SessionHash != laRecs1[0].SessionHash || laRecs2[0].ProjectHash != laRecs1[0].ProjectHash {
		t.Fatalf("expected session_meta preserved on incremental append, got %+v vs %+v", laRecs2[0], laRecs1[0])
	}

	// 3. NewStepCodeAdapter respects absolute STEPCODE_CONFIG_DIR.
	scCfg := t.TempDir()
	t.Setenv("STEPCODE_CONFIG_DIR", scCfg)
	scFile := filepath.Join(scCfg, "agent", "sessions", "s1.jsonl")
	writeFixture(t, scFile, `{"type":"message","timestamp":"2026-12-10T10:00:00Z","message":{"role":"assistant","model":"step-3.5","usage":{"input":50,"output":10}}}`+"\n")
	scRecs, err := NewStepCodeAdapter().Collect(context.Background(), nil, newMemStore())
	if err != nil || len(scRecs) != 1 || scRecs[0].Tool != protocol.ToolStepCode || scRecs[0].InputTokens != 50 {
		t.Fatalf("expected stepcode record via absolute STEPCODE_CONFIG_DIR, got %+v (%v)", scRecs, err)
	}
}

func TestCodexDedupTokenUsageRecordAndDuplicateSnapshots(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "2026", "10", "10", "rollout-child.jsonl")

	// Include:
	// 1. First session_meta (child) + second session_meta (parent) -> first ID must win.
	// 2. Paired token_usage_record + event_msg/token_count -> counted once.
	// 3. Duplicate event_msg/token_count with unchanged total_token_usage -> skipped.
	// 4. Forked initial total_token_usage carrying parent history -> only last_token_usage counted.
	// 5. Standalone token_usage_record (e.g. compaction) without matching token_count -> counted.
	part1Lines := []string{
		`{"timestamp":"2026-10-10T10:00:00Z","type":"session_meta","payload":{"id":"child-sess-1","cwd":"/repo/app","model":"gpt-5.3-codex"}}`,
		`{"timestamp":"2026-10-10T10:00:00Z","type":"session_meta","payload":{"id":"parent-sess-999","cwd":"/repo/parent"}}`,
		`{"timestamp":"2026-10-10T10:00:05Z","type":"token_usage_record","payload":{"response_id":"resp-1","usage":{"input_tokens":1000,"cached_input_tokens":400,"output_tokens":50}}}`,
		`{"timestamp":"2026-10-10T10:00:06Z","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":1000,"cached_input_tokens":400,"output_tokens":50},"total_token_usage":{"input_tokens":50000,"cached_input_tokens":40000,"output_tokens":2000}}}}`,
		`{"timestamp":"2026-10-10T10:00:07Z","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":1000,"cached_input_tokens":400,"output_tokens":50},"total_token_usage":{"input_tokens":50000,"cached_input_tokens":40000,"output_tokens":2000}}}}`,
		`{"timestamp":"2026-10-10T10:00:10Z","type":"token_usage_record","payload":{"response_id":"resp-compact","usage":{"input_tokens":500,"cached_input_tokens":100,"output_tokens":25}}}`,
	}
	part1 := strings.Join(part1Lines, "\n") + "\n"
	writeFixture(t, logPath, part1)

	st := newMemStore()
	adapter := &CodexAdapter{}
	recs1, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil {
		t.Fatalf("first Collect failed: %v", err)
	}
	if len(recs1) != 2 {
		t.Fatalf("expected 2 deduplicated records in part1, got %d: %+v", len(recs1), recs1)
	}
	assertNoSecretLeak(t, recs1)
	if recs1[0].SessionHash != protocol.HashOneWay("child-sess-1") || recs1[1].SessionHash != protocol.HashOneWay("child-sess-1") {
		t.Fatalf("expected first session_meta ID child-sess-1 to be preserved, got %+v", recs1)
	}
	if recs1[0].InputTokens != 600 || recs1[0].CacheReadTokens != 400 || recs1[0].OutputTokens != 50 {
		t.Fatalf("unexpected first record: %+v", recs1[0])
	}
	if recs1[1].InputTokens != 400 || recs1[1].CacheReadTokens != 100 || recs1[1].OutputTokens != 25 {
		t.Fatalf("unexpected standalone compaction record: %+v", recs1[1])
	}

	// Append paired turn + standalone token_count across restart (fresh CodexAdapter -> peekCodexSessionMeta),
	// plus thread_settings_applied model switch before a subsequent token_count.
	part2Lines := []string{
		`{"timestamp":"2026-10-10T10:00:20Z","type":"token_usage_record","payload":{"response_id":"resp-2","usage":{"input_tokens":200,"cached_input_tokens":50,"output_tokens":10}}}`,
		`{"timestamp":"2026-10-10T10:00:21Z","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":200,"cached_input_tokens":50,"output_tokens":10},"total_token_usage":{"input_tokens":50200,"cached_input_tokens":40050,"output_tokens":2010}}}}`,
		`{"timestamp":"2026-10-10T10:00:22Z","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":200,"cached_input_tokens":50,"output_tokens":10},"total_token_usage":{"input_tokens":50200,"cached_input_tokens":40050,"output_tokens":2010}}}}`,
		`{"timestamp":"2026-10-10T10:00:25Z","type":"event_msg","payload":{"type":"thread_settings_applied","thread_settings":{"model":"gpt-5.5","collaboration_mode":{"settings":{"model":"gpt-5.5"}}}}}`,
		`{"timestamp":"2026-10-10T10:00:30Z","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":300,"cached_input_tokens":100,"output_tokens":15},"total_token_usage":{"input_tokens":50500,"cached_input_tokens":40150,"output_tokens":2025}}}}`,
	}
	f, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(strings.Join(part2Lines, "\n") + "\n")
	_ = f.Close()

	adapterRestart := &CodexAdapter{}
	recs2, err := adapterRestart.Collect(context.Background(), []string{dir}, st)
	if err != nil {
		t.Fatalf("second Collect after restart failed: %v", err)
	}
	if len(recs2) != 2 {
		t.Fatalf("expected 2 records in part2, got %d: %+v", len(recs2), recs2)
	}
	if recs2[0].SessionHash != protocol.HashOneWay("child-sess-1") || recs2[0].Model != "gpt-5.3-codex" {
		t.Fatalf("expected peeked session/model preserved on restart, got %+v", recs2[0])
	}
	if recs2[1].Model != "gpt-5.5" {
		t.Fatalf("expected thread_settings_applied model switch to gpt-5.5, got %+v", recs2[1])
	}
	if recs2[0].InputTokens != 150 || recs2[0].OutputTokens != 10 || recs2[1].InputTokens != 200 || recs2[1].OutputTokens != 15 {
		t.Fatalf("unexpected part2 token values: %+v", recs2)
	}

	// Verify peekCodexSessionMeta picks up collaboration_mode.settings.model on cold restart.
	f2, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f2.WriteString(`{"timestamp":"2026-10-10T10:00:35Z","type":"event_msg","payload":{"type":"thread_settings_applied","thread_settings":{"collaboration_mode":{"settings":{"model":"gpt-5.6-sol"}}}}}` + "\n")
	_ = f2.Close()
	log, err := os.Open(logPath)
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	if peeked := peekCodexSessionMeta(context.Background(), log); peeked.model != "gpt-5.6-sol" {
		t.Fatalf("expected peekCodexSessionMeta to pick up collaboration_mode model gpt-5.6-sol, got %q", peeked.model)
	}
}

func TestDeepSeekHarnessRequestContextModelAndIncremental(t *testing.T) {
	dir := t.TempDir()

	// 1. Zstd session where assistant/message omits data.model and relies on request/context.
	zstPath := filepath.Join(dir, "sessions", "proj-1", "session-dsh-ctx1", "session.jsonl.zstd")
	zstLines := strings.Join([]string{
		`{"type":"session","id":"dsh-ctx1","cwd":"/tmp/dsh-repo","version":1}`,
		`{"type":"request/context","seq":2,"time":1764580000000,"data":{"model":"deepseek-v4-pro"}}`,
		`{"type":"assistant/message","seq":3,"time":1764580005000,"data":{"usage":{"inputTokens":250,"outputTokens":60,"cacheReadTokens":100}}}`,
	}, "\n") + "\n"
	writeZstdFixture(t, zstPath, zstLines)

	// 2. Uncompressed incremental JSONL session across restart.
	jsonlDir := filepath.Join(dir, "sessions", "proj-1", "session-dsh-ctx2")
	jsonlPath := filepath.Join(jsonlDir, "session.jsonl")
	writeFixture(t, jsonlPath, strings.Join([]string{
		`{"type":"session","id":"dsh-ctx2","cwd":"/tmp/dsh-repo2","version":1}`,
		`{"type":"request/context","seq":1,"time":1764580010000,"data":{"model":"deepseek-flash"}}`,
		`{"type":"assistant/message","seq":2,"time":1764580012000,"data":{"usage":{"inputTokens":100,"outputTokens":20,"cacheReadTokens":0}}}`,
	}, "\n")+"\n")

	st := newMemStore()
	roots := []string{filepath.Join(dir, "sessions")}
	recs1, err := (&DeepSeekHarnessAdapter{}).Collect(context.Background(), roots, st)
	if err != nil || len(recs1) != 2 {
		t.Fatalf("expected 2 dsh records, got %d (err=%v): %+v", len(recs1), err, recs1)
	}
	models1 := map[string]bool{}
	for _, r := range recs1 {
		models1[r.Model] = true
	}
	if !models1["deepseek-v4-pro"] || !models1["deepseek-flash"] {
		t.Fatalf("expected models from request/context, got %+v", recs1)
	}

	// Append another assistant/message without repeating request/context; restart adapter should still know deepseek-flash.
	f, err := os.OpenFile(jsonlPath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"type":"assistant/message","seq":3,"time":1764580020000,"data":{"usage":{"inputTokens":50,"outputTokens":10}}}` + "\n")
	_ = f.Close()

	recs2, err := (&DeepSeekHarnessAdapter{}).Collect(context.Background(), roots, st)
	if err != nil || len(recs2) != 1 || recs2[0].Model != "deepseek-flash" || recs2[0].InputTokens != 50 {
		t.Fatalf("expected 1 incremental dsh record with model deepseek-flash, got %+v (err=%v)", recs2, err)
	}

	// 3. Streaming-only zstd session (no assistant/message) passes request/context model to projcache fallback.
	streamPath := filepath.Join(dir, "sessions", "proj-1", "session-dsh-stream", "session.jsonl.zstd")
	writeZstdFixture(t, streamPath, strings.Join([]string{
		`{"type":"session","id":"session-dsh-stream","cwd":"/tmp/dsh-stream","version":0}`,
		`{"type":"request/context","seq":2,"time":1764580030000,"data":{"model":"kimi-k3-1"}}`,
	}, "\n")+"\n")

	pcPath := filepath.Join(dir, "storages", "session_projcache", "sessions", "session-dsh-stream.json")
	writeFixture(t, pcPath, `{"version":1,"record":{"rows":{"tokenUsage":{"val":{"totals":{"uncachedInputTokens":80,"outputTokens":25,"cacheReadTokens":0}}},"modelSelection":null}}}`)

	recs3, err := (&DeepSeekHarnessAdapter{}).Collect(context.Background(), []string{filepath.Join(dir, "sessions"), filepath.Join(dir, "storages", "session_projcache", "sessions")}, st)
	if err != nil || len(recs3) != 1 || recs3[0].Model != "kimi-k3-1" || recs3[0].InputTokens != 80 {
		t.Fatalf("expected projcache fallback to inherit stream model kimi-k3-1, got %+v (err=%v)", recs3, err)
	}
}

func protoFieldBytes(fieldNum uint64, val []byte) []byte {
	var out []byte
	out = binary.AppendUvarint(out, (fieldNum<<3)|2)
	out = binary.AppendUvarint(out, uint64(len(val)))
	return append(out, val...)
}

func protoFieldVarint(fieldNum uint64, val uint64) []byte {
	var out []byte
	out = binary.AppendUvarint(out, (fieldNum<<3)|0)
	out = binary.AppendUvarint(out, val)
	return out
}

func buildTestAntigravityGenMeta(model, respID string, in, out, cw, cr uint64) []byte {
	var usage []byte
	usage = append(usage, protoFieldVarint(2, in)...)
	usage = append(usage, protoFieldVarint(3, out)...)
	if cw > 0 {
		usage = append(usage, protoFieldVarint(4, cw)...)
	}
	if cr > 0 {
		usage = append(usage, protoFieldVarint(5, cr)...)
	}
	usage = append(usage, protoFieldBytes(7, []byte(respID))...)

	var inner []byte
	inner = append(inner, protoFieldBytes(4, usage)...)
	inner = append(inner, protoFieldBytes(19, []byte(model))...)
	return protoFieldBytes(1, inner)
}

func buildTestAntigravityStepMeta(tsSec uint64, respID string) []byte {
	tsMsg := protoFieldVarint(1, tsSec)
	var out []byte
	out = append(out, protoFieldBytes(1, tsMsg)...)
	out = append(out, protoFieldBytes(35, []byte(respID))...)
	return out
}

func TestAntigravityConversationDBAndTranscriptDedup(t *testing.T) {
	dir := t.TempDir()
	convID := "conv-db-1"
	dbPath := filepath.Join(dir, "conversations", convID+".db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		t.Fatal(err)
	}

	// Create conversations/<id>.db with 2 gen_metadata rows (first truncated from transcript.jsonl, second present in both).
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`
		CREATE TABLE steps (idx INTEGER PRIMARY KEY, metadata BLOB);
		CREATE TABLE gen_metadata (idx INTEGER PRIMARY KEY, data BLOB);
	`)
	if err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	gen0 := buildTestAntigravityGenMeta("gemini-4-neon", "resp-a", 1000, 120, 0, 500)
	gen1 := buildTestAntigravityGenMeta("gemini-4-hydrogen", "resp-b", 2000, 240, 0, 1500)
	step1 := buildTestAntigravityStepMeta(1765160584, "resp-a")
	step5 := buildTestAntigravityStepMeta(1765160600, "resp-b")
	if _, err := db.Exec(`INSERT INTO steps (idx, metadata) VALUES (?, ?), (?, ?)`, 1, step1, 5, step5); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO gen_metadata (idx, data) VALUES (?, ?), (?, ?)`, 0, gen0, 1, gen1); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	_ = db.Close()

	// Also create a truncated transcript.jsonl containing step 5 (must NOT double-count when DB is valid).
	tpPath := filepath.Join(dir, "brain", convID, ".system_generated", "logs", "transcript.jsonl")
	writeFixture(t, tpPath, `{"step_index":5,"type":"PLANNER_RESPONSE","model":"gemini-4-hydrogen-high","input_tokens":2000,"output_tokens":240,"cache_read_tokens":1500,"created_at":"2026-12-08T02:23:20Z"}`+"\n")

	roots := []string{filepath.Join(dir, "conversations"), filepath.Join(dir, "brain")}
	adapter := &AntigravityAdapter{}
	det := adapter.Detect(roots)
	if !det.Detected || !det.Readable || det.FileCount != 2 {
		t.Fatalf("expected 2 antigravity files (db + transcript), got %+v", det)
	}

	st := newMemStore()
	recs, err := adapter.Collect(context.Background(), roots, st)
	if err != nil {
		t.Fatalf("Collect failed: %v", err)
	}
	if len(recs) != 2 {
		t.Fatalf("expected 2 records from conversation DB without transcript duplicate, got %d: %+v", len(recs), recs)
	}
	assertNoSecretLeak(t, recs)
	if recs[0].Model != "gemini-4-neon" || recs[0].InputTokens != 1000 || recs[0].OutputTokens != 120 || recs[0].CacheReadTokens != 500 {
		t.Fatalf("unexpected record[0]: %+v", recs[0])
	}
	if recs[0].RecordedAt.Unix() != 1765160584 {
		t.Fatalf("expected step timestamp 1765160584, got %d", recs[0].RecordedAt.Unix())
	}
	if recs[1].DedupKey != protocol.MakeDedupKey("test-device-1", protocol.ToolAntigravity, convID, "step-5") {
		t.Fatalf("expected step-5 dedup key parity with transcript.jsonl, got %s", recs[1].DedupKey)
	}

	// Second Collect with unchanged DB should skip both DB and transcript -> 0 records.
	recs2, err := adapter.Collect(context.Background(), roots, st)
	if err != nil || len(recs2) != 0 {
		t.Fatalf("expected 0 records on unchanged second Collect, got %+v (err=%v)", recs2, err)
	}

	// Append gen_metadata idx=2 and verify incremental DB collection.
	db2, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	gen2 := buildTestAntigravityGenMeta("gemini-4-neon", "resp-c", 300, 40, 0, 800)
	step8 := buildTestAntigravityStepMeta(1765160700, "resp-c")
	_, _ = db2.Exec(`INSERT INTO steps (idx, metadata) VALUES (?, ?)`, 8, step8)
	_, _ = db2.Exec(`INSERT INTO gen_metadata (idx, data) VALUES (?, ?)`, 2, gen2)
	_ = db2.Close()

	recs3, err := adapter.Collect(context.Background(), roots, st)
	if err != nil || len(recs3) != 1 || recs3[0].InputTokens != 300 || recs3[0].OutputTokens != 40 || recs3[0].CacheReadTokens != 800 {
		t.Fatalf("expected 1 incremental DB record, got %+v (err=%v)", recs3, err)
	}
}

func TestAlmaOffsetSurvivesPruneAndLegacyMigration(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "chat_threads.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`
		CREATE TABLE usage_records (thread_id TEXT, model TEXT, input_tokens INTEGER, output_tokens INTEGER, cached_input_tokens INTEGER, cache_write_input_tokens INTEGER, timestamp TEXT);
		INSERT INTO usage_records VALUES ('t1', 'claude-sonnet-4', 100, 20, 0, 0, '2026-12-10T10:00:00Z');
	`)
	_ = db.Close()
	if err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	st.SetDeviceID("dev-alma")

	alma := &AlmaAdapter{}
	recs, err := alma.Collect(context.Background(), []string{dir}, st)
	if err != nil || len(recs) != 1 {
		t.Fatalf("alma collect failed: %+v (%v)", recs, err)
	}

	// PruneMissingOffsets must NOT remove the existing DB offset.
	if pruned := st.PruneMissingOffsets(); pruned != 0 {
		t.Fatalf("expected 0 pruned offsets for existing alma.db, got %d", pruned)
	}
	if off := st.GetOffset("usage_records\x00" + dbPath); off != 1 {
		t.Fatalf("expected offset 1 preserved under \\x00 key, got %d", off)
	}

	// Verify legacy "<dbPath>#<tableName>" key migrates seamlessly without re-emitting row 1.
	legacyStore := newMemStore()
	legacyStore.SetOffset(dbPath+"#usage_records", 1)
	alma2 := &AlmaAdapter{}
	recs2, err := alma2.Collect(context.Background(), []string{dir}, legacyStore)
	if err != nil || len(recs2) != 0 {
		t.Fatalf("expected 0 records after migrating legacy alma offset, got %+v (%v)", recs2, err)
	}
	if off := legacyStore.GetOffset("usage_records\x00" + dbPath); off != 1 {
		t.Fatalf("expected migrated offset=1, got %d", off)
	}
}

func TestZedAndKiroPruneStaleCacheEntries(t *testing.T) {
	// Zed: deleted threads.db should clear seen.
	zedDir := t.TempDir()
	zedDB := filepath.Join(zedDir, "threads.db")
	zed := &ZedAdapter{
		seen: map[string]map[string]sessionTokenWatermark{zedDB: {}},
	}
	if _, err := zed.Collect(context.Background(), []string{zedDir}, newMemStore()); err != nil {
		t.Fatalf("zed collect: %v", err)
	}
	zed.mu.Lock()
	zedSeenLen := len(zed.seen)
	zed.mu.Unlock()
	if zedSeenLen != 0 {
		t.Fatalf("expected zed caches pruned, got seen=%d", zedSeenLen)
	}

	// Kiro: deleted devdata.sqlite should clear dbSigs.
	kiroDir := t.TempDir()
	kiroDB := filepath.Join(kiroDir, "devdata.sqlite")
	kiro := &KiroAdapter{
		dbSigs: map[string]sqliteSigCacheEntry{kiroDB: {watermark: 12345}},
	}
	if _, err := kiro.Collect(context.Background(), []string{kiroDir}, newMemStore()); err != nil {
		t.Fatalf("kiro collect: %v", err)
	}
	kiro.mu.Lock()
	kiroSigsLen := len(kiro.dbSigs)
	kiro.mu.Unlock()
	if kiroSigsLen != 0 {
		t.Fatalf("expected kiro dbSigs pruned, got %d", kiroSigsLen)
	}
}

func TestGrokAndLiveAgentTruncationResetsCaches(t *testing.T) {
	// 1. GrokAdapter: truncating/rewriting updates.jsonl resets both in-memory state and persisted watermark.
	grokDir := t.TempDir()
	grokPath := filepath.Join(grokDir, "sess-1", "updates.jsonl")
	initialGrok := strings.Join([]string{
		`{"method":"session/update","params":{"sessionId":"sess-1","update":{"sessionUpdate":"user_message_chunk","_meta":{"modelId":"grok-3","totalTokens":400,"agentTimestampMs":1765000001000}}}}`,
		`{"method":"session/update","params":{"sessionId":"sess-1","update":{"sessionUpdate":"agent_message_chunk","_meta":{"modelId":"grok-3","totalTokens":1000,"agentTimestampMs":1765000002000}}}}`,
	}, "\n") + "\n"
	writeFixture(t, grokPath, initialGrok)

	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	grok := &GrokAdapter{}
	recs, err := grok.Collect(context.Background(), []string{grokDir}, st)
	if err != nil || len(recs) != 1 || recs[0].InputTokens != 1000 {
		t.Fatalf("grok initial collect: recs=%+v err=%v", recs, err)
	}
	if wm, ok := st.GetWatermark("grok:" + grokPath); !ok || wm.Total != 1000 {
		t.Fatalf("expected persisted grok watermark 1000, got %+v (ok=%v)", wm, ok)
	}

	// Truncate and rewrite with fewer bytes and lower cumulative token count.
	rewrittenGrok := `{"method":"session/update","params":{"sessionId":"sess-1","update":{"sessionUpdate":"agent_message_chunk","_meta":{"modelId":"grok-4","totalTokens":120,"agentTimestampMs":1765000003000}}}}` + "\n"
	writeFixture(t, grokPath, rewrittenGrok)
	recs, err = grok.Collect(context.Background(), []string{grokDir}, st)
	if err != nil || len(recs) != 1 || recs[0].InputTokens != 120 || recs[0].Model != "grok-4" {
		t.Fatalf("grok post-truncation collect: recs=%+v err=%v", recs, err)
	}
	if wm, ok := st.GetWatermark("grok:" + grokPath); !ok || wm.Total != 120 {
		t.Fatalf("expected persisted grok watermark reset to 120, got %+v (ok=%v)", wm, ok)
	}

	// Truncate to 0 bytes: persisted watermark must reset to 0 even before new lines arrive.
	writeFixture(t, grokPath, "")
	if recs, err := grok.Collect(context.Background(), []string{grokDir}, st); err != nil || len(recs) != 0 {
		t.Fatalf("grok empty truncation collect: recs=%+v err=%v", recs, err)
	}
	if wm, ok := st.GetWatermark("grok:" + grokPath); !ok || wm.Total != 0 {
		t.Fatalf("expected persisted grok watermark reset to 0 on empty truncation, got %+v (ok=%v)", wm, ok)
	}

	// 2. LiveAgentAdapter: truncating/rewriting session.jsonl clears stale forkSeq/meta cache.
	liveDir := t.TempDir()
	livePath := filepath.Join(liveDir, "sess-live", "session.jsonl")
	initialLive := strings.Join([]string{
		`{"type":"session_meta","payload":{"id":"old-session","cwd":"/proj/old","model":"old-model","fork_seq":10}}`,
		`{"type":"message","payload":{"seq":11,"sent_at":"2026-12-01T10:00:00Z","message":{"id":"m-11","role":"assistant","usage":{"input_tokens":100,"output_tokens":20}}}}`,
		`{"type":"message","payload":{"seq":12,"sent_at":"2026-12-01T10:01:00Z","message":{"id":"m-12","role":"assistant","usage":{"input_tokens":50,"output_tokens":10}}}}`,
	}, "\n") + "\n"
	writeFixture(t, livePath, initialLive)

	liveSt := newMemStore()
	live := &LiveAgentAdapter{}
	recs, err = live.Collect(context.Background(), []string{liveDir}, liveSt)
	if err != nil || len(recs) != 2 {
		t.Fatalf("liveagent initial collect: recs=%+v err=%v", recs, err)
	}

	// Truncate and rewrite with no fork_seq and seq=1 (<= old fork_seq 10).
	rewrittenLive := strings.Join([]string{
		`{"type":"session_meta","payload":{"id":"new-session","cwd":"/proj/new","model":"new-model"}}`,
		`{"type":"message","payload":{"seq":1,"sent_at":"2026-12-01T11:00:00Z","message":{"id":"m-1","role":"assistant","usage":{"input_tokens":42,"output_tokens":8}}}}`,
	}, "\n") + "\n"
	writeFixture(t, livePath, rewrittenLive)
	recs, err = live.Collect(context.Background(), []string{liveDir}, liveSt)
	if err != nil || len(recs) != 1 || recs[0].InputTokens != 42 || recs[0].Model != "new-model" {
		t.Fatalf("liveagent post-truncation collect dropped seq<=old fork_seq: recs=%+v err=%v", recs, err)
	}
}

func TestDeepSeekHarnessSessionFileRacyMtimeGuard(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session-racy.json")
	mkDoc := func(inTok int) string {
		return fmt.Sprintf(`{"record":{"identity":{"createdAt":"2026-12-01T10:00:00Z","cwd":"/proj/dsh"},"rows":{"modelSelection":{"val":{"lastUsed":{"model":"deepseek-chat"}}},"tokenUsage":{"val":{"totals":{"uncachedInputTokens":%03d,"outputTokens":10,"cacheReadTokens":0,"cacheWriteTokens":0}}}}}}`, inTok)
	}

	doc1 := mkDoc(100)
	doc2 := mkDoc(250)
	if len(doc1) != len(doc2) {
		t.Fatalf("expected equal-size fixtures: %d vs %d", len(doc1), len(doc2))
	}
	writeFixture(t, path, doc1)
	recent := time.Now().Truncate(time.Second)
	if err := os.Chtimes(path, recent, recent); err != nil {
		t.Fatal(err)
	}

	st := newMemStore()
	adapter := &DeepSeekHarnessAdapter{}
	recs, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil || len(recs) != 1 || recs[0].InputTokens != 100 {
		t.Fatalf("initial collect: recs=%+v err=%v", recs, err)
	}

	// Same size + same recent mtime (<2s old) must NOT be skipped by signature cache.
	writeFixture(t, path, doc2)
	if err := os.Chtimes(path, recent, recent); err != nil {
		t.Fatal(err)
	}
	recs, err = adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil || len(recs) != 1 || recs[0].InputTokens != 150 {
		t.Fatalf("expected racy-mtime update to emit delta 150, got recs=%+v err=%v", recs, err)
	}

	// Once mtime is >=2s old, signature caching kicks in.
	oldTime := time.Now().Add(-5 * time.Second).Truncate(time.Second)
	if err := os.Chtimes(path, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	if recs, err := adapter.Collect(context.Background(), []string{dir}, st); err != nil || len(recs) != 0 {
		t.Fatalf("expected 0 records on unchanged old file, got recs=%+v err=%v", recs, err)
	}
	writeFixture(t, path, mkDoc(400))
	if err := os.Chtimes(path, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	if recs, err := adapter.Collect(context.Background(), []string{dir}, st); err != nil || len(recs) != 0 {
		t.Fatalf("expected cached old signature to skip re-read, got recs=%+v err=%v", recs, err)
	}
}

func TestSQLiteAndJSONReadFailuresSurfaceInDiagnostics(t *testing.T) {
	// 1. Corrupt SQLite database reports ReadErrors=1 in ToolRoots, 0 when unclaimed in SharedRoots.
	corruptDir := t.TempDir()
	corruptDB := filepath.Join(corruptDir, "state.vscdb")
	writeFixture(t, corruptDB, "not-a-valid-sqlite-database")

	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	_, stats, err := CollectWithDiagnostics(context.Background(), &CursorAdapter{}, []string{corruptDir}, st.BeginCollection(protocol.ToolCursor, store.ToolRoots))
	if err != nil || stats.ReadErrors != 1 {
		t.Fatalf("expected ReadErrors=1 for corrupt sqlite db, got stats=%+v err=%v", stats, err)
	}
	_, sharedStats, err := CollectWithDiagnostics(context.Background(), &CursorAdapter{}, []string{corruptDir}, st.BeginCollection(protocol.ToolCursor, store.SharedRoots))
	if err != nil || sharedStats.ReadErrors != 0 {
		t.Fatalf("expected ReadErrors=0 for unclaimed shared-root sqlite db, got stats=%+v err=%v", sharedStats, err)
	}

	// 2. Read-only directory (:ro simulation) with WAL-mode SQLite DB and non-empty -wal without -shm.
	// POSIX directory chmod does not block sidecar creation on Windows or for root.
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		roDir := t.TempDir()
		roDB := filepath.Join(roDir, "state.vscdb")
		db, err := sql.Open("sqlite", roDB)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`PRAGMA journal_mode=WAL; CREATE TABLE cursorDiskKV (key TEXT PRIMARY KEY, value BLOB); INSERT INTO cursorDiskKV VALUES ('composerData:1', '{}');`); err != nil {
			_ = db.Close()
			t.Fatal(err)
		}
		// Keep a non-empty WAL snapshot while closing writer via copying DB+WAL before checkpoint, or open a reader to prevent checkpoint.
		reader, err := sql.Open("sqlite", sqliteReadOnlyDSN(roDB))
		if err != nil {
			_ = db.Close()
			t.Fatal(err)
		}
		tx, err := reader.Begin()
		if err != nil {
			_ = reader.Close()
			_ = db.Close()
			t.Fatal(err)
		}
		var cnt int
		_ = tx.QueryRow(`SELECT COUNT(*) FROM cursorDiskKV`).Scan(&cnt)
		if _, err := db.Exec(`INSERT INTO cursorDiskKV VALUES ('composerData:2', '{}')`); err != nil {
			_ = tx.Rollback()
			_ = reader.Close()
			_ = db.Close()
			t.Fatal(err)
		}
		// Copy db and -wal to a separate read-only directory without -shm.
		roMount := t.TempDir()
		t.Cleanup(func() { _ = os.Chmod(roMount, 0o700) })
		dbBytes, err := os.ReadFile(roDB)
		if err != nil {
			t.Fatal(err)
		}
		walBytes, err := os.ReadFile(roDB + "-wal")
		if err != nil || len(walBytes) == 0 {
			t.Fatalf("expected non-empty -wal sidecar, len=%d err=%v", len(walBytes), err)
		}
		_ = tx.Rollback()
		_ = reader.Close()
		_ = db.Close()

		mountDB := filepath.Join(roMount, "state.vscdb")
		if err := os.WriteFile(mountDB, dbBytes, 0o444); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(mountDB+"-wal", walBytes, 0o444); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(roMount, 0o555); err != nil {
			t.Fatal(err)
		}

		_, walStats, err := CollectWithDiagnostics(context.Background(), &CursorAdapter{}, []string{roMount}, st.BeginCollection(protocol.ToolCursor, store.ToolRoots))
		if err != nil || walStats.ReadErrors != 1 {
			t.Fatalf("expected ReadErrors=1 for :ro WAL sqlite db with non-empty -wal, got stats=%+v err=%v", walStats, err)
		}
		_, walSharedStats, err := CollectWithDiagnostics(context.Background(), &CursorAdapter{}, []string{roMount}, st.BeginCollection(protocol.ToolCursor, store.SharedRoots))
		if err != nil || walSharedStats.ReadErrors != 0 {
			t.Fatalf("expected ReadErrors=0 for unclaimed shared-root :ro WAL db, got stats=%+v err=%v", walSharedStats, err)
		}
	}

	// 3. Unreadable JSON file reports ReadErrors=1 in ToolRoots, 0 when unclaimed in SharedRoots.
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		jsonDir := t.TempDir()
		unreadable := filepath.Join(jsonDir, "chats", "session-1.json")
		writeFixture(t, unreadable, `{"sessionId":"s1","messages":[]}`)
		if err := os.Chmod(unreadable, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(unreadable, 0o600) })

		_, jsonStats, err := CollectWithDiagnostics(context.Background(), &GeminiCLIAdapter{}, []string{jsonDir}, st.BeginCollection(protocol.ToolGeminiCLI, store.ToolRoots))
		if err != nil || jsonStats.ReadErrors != 1 {
			t.Fatalf("expected ReadErrors=1 for unreadable json file, got stats=%+v err=%v", jsonStats, err)
		}
		_, jsonSharedStats, err := CollectWithDiagnostics(context.Background(), &GeminiCLIAdapter{}, []string{jsonDir}, st.BeginCollection(protocol.ToolGeminiCLI, store.SharedRoots))
		if err != nil || jsonSharedStats.ReadErrors != 0 {
			t.Fatalf("expected ReadErrors=0 for unclaimed shared-root json file, got stats=%+v err=%v", jsonSharedStats, err)
		}
	}

	// 4. Cross-platform readFileBounded failure (oversized file) reports ReadErrors=1 in ToolRoots, 0 when unclaimed in SharedRoots.
	oversizedPath := filepath.Join(t.TempDir(), "session-oversized.json")
	writeFixture(t, oversizedPath, strings.Repeat("a", 128))
	var toolDiag ScanDiagnostics
	toolCtx := context.WithValue(context.Background(), scanDiagnosticsKey{}, &toolDiag)
	if _, err := readFileBounded(toolCtx, st.BeginCollection(protocol.ToolGeminiCLI, store.ToolRoots), oversizedPath, 64); err != errFileTooLarge {
		t.Fatalf("expected errFileTooLarge, got %v", err)
	}
	if toolDiag.ReadErrors != 1 {
		t.Fatalf("expected ReadErrors=1 for oversized json file in ToolRoots, got %+v", toolDiag)
	}
	var sharedDiag ScanDiagnostics
	sharedCtx := context.WithValue(context.Background(), scanDiagnosticsKey{}, &sharedDiag)
	if _, err := readFileBounded(sharedCtx, st.BeginCollection(protocol.ToolGeminiCLI, store.SharedRoots), oversizedPath, 64); err != errFileTooLarge {
		t.Fatalf("expected errFileTooLarge in SharedRoots, got %v", err)
	}
	if sharedDiag.ReadErrors != 0 {
		t.Fatalf("expected ReadErrors=0 for unclaimed oversized json file in SharedRoots, got %+v", sharedDiag)
	}
}

func TestHermesSessionModelUsageAndUpgradeMigration(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "state.db")

	startTS := time.Date(2026, 12, 13, 2, 18, 47, 0, time.UTC)
	day1TS := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	day2TS := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	day3TS := time.Date(2026, 12, 19, 15, 30, 0, 0, time.UTC)

	seedSQLite(t, dbPath, fmt.Sprintf(`
		CREATE TABLE sessions (
			id TEXT PRIMARY KEY,
			model TEXT,
			input_tokens INTEGER,
			output_tokens INTEGER,
			cache_read_tokens INTEGER,
			cache_write_tokens INTEGER,
			started_at REAL,
			ended_at REAL
		);
		CREATE TABLE session_model_usage (
			session_id TEXT,
			model TEXT,
			billing_provider TEXT,
			billing_base_url TEXT,
			billing_mode TEXT,
			task TEXT,
			api_call_count INTEGER,
			input_tokens INTEGER,
			output_tokens INTEGER,
			cache_read_tokens INTEGER,
			cache_write_tokens INTEGER,
			reasoning_tokens INTEGER,
			estimated_cost_usd REAL,
			actual_cost_usd REAL,
			first_seen REAL,
			last_seen REAL,
			PRIMARY KEY (session_id, model, billing_provider, billing_base_url, billing_mode, task)
		);
		INSERT INTO sessions VALUES ('s-long', 'claude-opus-4', 1000, 300, 5000, 200, %d.0, NULL);
		INSERT INTO session_model_usage VALUES ('s-long', 'claude-opus-4', 'anthropic', 'https://api.a', 'direct', '', 10, 600, 180, 3000, 120, 0, 0, 0, %d.0, %d.0);
		INSERT INTO session_model_usage VALUES ('s-long', 'claude-opus-4', 'openrouter', 'https://api.b', 'proxy', '', 5, 400, 120, 2000, 80, 0, 0, 0, %d.0, %d.0);
		INSERT INTO session_model_usage VALUES ('s-long', 'claude-opus-4', 'anthropic', 'https://api.a', 'direct', 'background_review', 20, 617, 209, 4000, 0, 0, 0, 0, %d.0, %d.0);
		INSERT INTO session_model_usage VALUES ('s-long', 'claude-haiku-4', 'anthropic', 'https://api.a', 'direct', 'approval', 12, 60, 38, 800, 0, 0, 0, 0, %d.0, %d.0);
		INSERT INTO sessions VALUES ('s-legacy-only', 'gpt-4o', 150, 50, 0, 0, %d.0, NULL);
	`,
		startTS.Unix(),
		startTS.Unix(), day1TS.Unix(),
		startTS.Unix(), day2TS.Unix(),
		startTS.Unix(), day1TS.Unix(),
		startTS.Unix(), day2TS.Unix(),
		startTS.Unix(),
	))

	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	adapter := &HermesAdapter{}

	// Pass 1: fresh collect captures all (session, model, task) buckets + legacy-only fallback.
	cp1 := st.BeginCollection(protocol.ToolHermes, store.ToolRoots)
	recs1, err := adapter.Collect(context.Background(), []string{dir}, cp1)
	if err != nil {
		t.Fatalf("Collect pass 1 failed: %v", err)
	}
	cp1.Commit(recs1)

	if len(recs1) != 4 {
		t.Fatalf("expected 4 records (3 session_model_usage buckets + 1 sessions fallback), got %d: %+v", len(recs1), recs1)
	}

	sLongHash := protocol.HashOneWay("s-long")
	sLegacyHash := protocol.HashOneWay("s-legacy-only")
	var sumIn, sumOut, sumCR, sumCW int64
	foundLegacy := false
	for _, r := range recs1 {
		switch r.SessionHash {
		case sLongHash:
			sumIn += r.InputTokens
			sumOut += r.OutputTokens
			sumCR += r.CacheReadTokens
			sumCW += r.CacheWriteTokens
			if !r.RecordedAt.Equal(day1TS) && !r.RecordedAt.Equal(day2TS) {
				t.Fatalf("expected s-long record timestamp to use last_seen (%v or %v), got %v", day1TS, day2TS, r.RecordedAt)
			}
		case sLegacyHash:
			foundLegacy = true
			if r.InputTokens != 150 || r.OutputTokens != 50 || !r.RecordedAt.Equal(startTS) {
				t.Fatalf("unexpected legacy fallback record: %+v", r)
			}
		default:
			t.Fatalf("unexpected session hash: %+v", r)
		}
	}
	if !foundLegacy {
		t.Fatalf("expected s-legacy-only fallback record")
	}
	if sumIn != 1677 || sumOut != 547 || sumCR != 9800 || sumCW != 200 {
		t.Fatalf("unexpected s-long totals: in=%d out=%d cr=%d cw=%d", sumIn, sumOut, sumCR, sumCW)
	}

	// Pass 2: update ongoing session in both tables; verify deltas use new last_seen (and fallback doesn't pile onto started_at).
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if _, err := db.Exec(`UPDATE session_model_usage SET input_tokens = 850, output_tokens = 280, last_seen = ? WHERE session_id = 's-long' AND task = '' AND billing_provider = 'anthropic'`, float64(day3TS.Unix())); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE session_model_usage SET input_tokens = 717, output_tokens = 259, last_seen = ? WHERE session_id = 's-long' AND task = 'background_review'`, float64(day3TS.Unix())); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE sessions SET input_tokens = 200, output_tokens = 80 WHERE id = 's-legacy-only'`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	cp2 := st.BeginCollection(protocol.ToolHermes, store.ToolRoots)
	recs2, err := adapter.Collect(context.Background(), []string{dir}, cp2)
	if err != nil {
		t.Fatalf("Collect pass 2 failed: %v", err)
	}
	cp2.Commit(recs2)
	if len(recs2) != 3 {
		t.Fatalf("expected 3 delta records on pass 2, got %d: %+v", len(recs2), recs2)
	}

	var deltaLongIn, deltaLongOut int64
	for _, r := range recs2 {
		if r.SessionHash == sLongHash {
			deltaLongIn += r.InputTokens
			deltaLongOut += r.OutputTokens
			if !r.RecordedAt.Equal(day3TS) {
				t.Fatalf("expected s-long delta to use updated last_seen %v, got %v", day3TS, r.RecordedAt)
			}
		} else if r.SessionHash == sLegacyHash {
			if r.InputTokens != 50 || r.OutputTokens != 30 {
				t.Fatalf("unexpected s-legacy-only delta: %+v", r)
			}
			if r.RecordedAt.Equal(startTS) {
				t.Fatalf("expected ongoing sessions-fallback delta not to pile onto started_at %v", startTS)
			}
		}
	}
	if deltaLongIn != 350 || deltaLongOut != 150 {
		t.Fatalf("unexpected s-long deltas: in=%d out=%d", deltaLongIn, deltaLongOut)
	}

	// Pass 3: simulate upgrading an existing agent that already reported sessions-table watermarks.
	upgradeDir := t.TempDir()
	upgradeDB := filepath.Join(upgradeDir, "state.db")
	seedSQLite(t, upgradeDB, fmt.Sprintf(`
		CREATE TABLE sessions (
			id TEXT PRIMARY KEY,
			model TEXT,
			input_tokens INTEGER,
			output_tokens INTEGER,
			cache_read_tokens INTEGER,
			cache_write_tokens INTEGER,
			started_at REAL,
			ended_at REAL
		);
		CREATE TABLE session_model_usage (
			session_id TEXT,
			model TEXT,
			billing_provider TEXT,
			billing_base_url TEXT,
			billing_mode TEXT,
			task TEXT,
			api_call_count INTEGER,
			input_tokens INTEGER,
			output_tokens INTEGER,
			cache_read_tokens INTEGER,
			cache_write_tokens INTEGER,
			reasoning_tokens INTEGER,
			first_seen REAL,
			last_seen REAL,
			PRIMARY KEY (session_id, model, billing_provider, billing_base_url, billing_mode, task)
		);
		INSERT INTO sessions VALUES ('s-up', 'claude-opus-4', 1089854, 364618, 137350136, 0, %d.0, NULL);
		INSERT INTO session_model_usage VALUES ('s-up', 'claude-opus-4', 'anthropic', '', '', '', 717, 1089854, 364618, 137350136, 0, 0, %d.0, %d.0);
		INSERT INTO session_model_usage VALUES ('s-up', 'claude-opus-4', 'anthropic', '', '', 'background_review', 209, 617474, 209601, 40000000, 0, 0, %d.0, %d.0);
		INSERT INTO session_model_usage VALUES ('s-up', 'claude-haiku-4', 'anthropic', '', '', 'approval', 127, 60787, 381, 8804736, 0, 0, %d.0, %d.0);
		INSERT INTO sessions VALUES ('s-done', 'claude-opus-4', 500, 100, 0, 0, %d.0, %d.0);
		INSERT INTO session_model_usage VALUES ('s-done', 'claude-opus-4', 'anthropic', '', '', '', 2, 500, 100, 0, 0, 0, %d.0, %d.0);
	`,
		startTS.Unix(),
		startTS.Unix(), day3TS.Unix(),
		startTS.Unix(), day2TS.Unix(),
		startTS.Unix(), day3TS.Unix(),
		startTS.Unix(), day1TS.Unix(),
		startTS.Unix(), day1TS.Unix(),
	))

	upStore, err := store.Open(filepath.Join(t.TempDir(), "upgrade-state.json"))
	if err != nil {
		t.Fatalf("open upgrade store: %v", err)
	}
	// Pre-populate legacy offset (same file sig!) and legacy sessions watermarks.
	upStore.SetOffset(protocol.ToolHermes+"\x00"+upgradeDB, sqliteSigHash(upgradeDB))
	upStore.SetWatermark("hermes:"+upgradeDB+":s-up", store.TokenWatermark{
		Input:     1088637,
		Output:    362527,
		CacheRead: 137350136,
	})
	upStore.SetWatermark("hermes:"+upgradeDB+":s-done", store.TokenWatermark{
		Input:  500,
		Output: 100,
	})

	upAdapter := &HermesAdapter{}
	cpUp1 := upStore.BeginCollection(protocol.ToolHermes, store.ToolRoots)
	upRecs1, err := upAdapter.Collect(context.Background(), []string{upgradeDir}, cpUp1)
	if err != nil {
		t.Fatalf("upgrade Collect failed: %v", err)
	}
	cpUp1.Commit(upRecs1)

	if len(upRecs1) != 3 {
		t.Fatalf("expected 3 backfilled records (main delta + background_review + approval, 0 for s-done), got %d: %+v", len(upRecs1), upRecs1)
	}
	sUpHash := protocol.HashOneWay("s-up")
	var upIn, upOut, upCR int64
	for _, r := range upRecs1 {
		if r.SessionHash != sUpHash {
			t.Fatalf("expected no duplicate emission for finished session s-done, got %+v", r)
		}
		upIn += r.InputTokens
		upOut += r.OutputTokens
		upCR += r.CacheReadTokens
	}
	wantIn := int64((1089854 - 1088637) + 617474 + 60787)
	wantOut := int64((364618 - 362527) + 209601 + 381)
	wantCR := int64(40000000 + 8804736)
	if upIn != wantIn || upOut != wantOut || upCR != wantCR {
		t.Fatalf("unexpected upgrade backfill totals: got (%d,%d,%d), want (%d,%d,%d)", upIn, upOut, upCR, wantIn, wantOut, wantCR)
	}

	// Simulate restart with a fresh adapter: must emit 0 records (watermarks persisted).
	cpUp2 := upStore.BeginCollection(protocol.ToolHermes, store.ToolRoots)
	upRecs2, err := (&HermesAdapter{}).Collect(context.Background(), []string{upgradeDir}, cpUp2)
	if err != nil || len(upRecs2) != 0 {
		t.Fatalf("expected 0 records after restart, got %d (err=%v)", len(upRecs2), err)
	}

	// Deleting state.db should let Store.PruneMissingOffsets clean up both hermes-v2 offset and smu-* watermarks.
	if err := os.Remove(upgradeDB); err != nil {
		t.Fatal(err)
	}
	if pruned := upStore.PruneMissingOffsets(); pruned < 5 {
		t.Fatalf("expected >=5 pruned entries (offsets + smu watermarks) after removing state.db, got %d", pruned)
	}
}

func TestOngoingSessionDeltaTimestamps(t *testing.T) {
	createdTS := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	updated1TS := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	updated2TS := time.Date(2026, 12, 15, 14, 0, 0, 0, time.UTC)

	// 1. Zed: must prefer updated_at over created_at for both initial and incremental deltas.
	zedDir := t.TempDir()
	zedDBPath := filepath.Join(zedDir, "threads.db")
	seedSQLite(t, zedDBPath, `
		CREATE TABLE threads (id TEXT PRIMARY KEY, updated_at TEXT, created_at TEXT, data_type TEXT, data BLOB);
		INSERT INTO threads VALUES ('th-long', ?, ?, 'json', '{"imported":false,"model":{"model":"claude-sonnet-4"},"cumulative_token_usage":{"input_tokens":100,"output_tokens":30}}');
	`, updated1TS.Format(time.RFC3339), createdTS.Format(time.RFC3339))

	zedAdapter := &ZedAdapter{}
	zedStore := newMemStore()
	zRecs1, err := zedAdapter.Collect(context.Background(), []string{zedDir}, zedStore)
	if err != nil || len(zRecs1) != 1 || !zRecs1[0].RecordedAt.Equal(updated1TS) {
		t.Fatalf("expected zed pass 1 at updated_at %v, got %+v (err=%v)", updated1TS, zRecs1, err)
	}
	zdb, err := sql.Open("sqlite", zedDBPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := zdb.Exec(`UPDATE threads SET updated_at = ?, data = '{"imported":false,"model":{"model":"claude-sonnet-4"},"cumulative_token_usage":{"input_tokens":250,"output_tokens":80}}' WHERE id = 'th-long'`, updated2TS.Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	_ = zdb.Close()
	zRecs2, err := zedAdapter.Collect(context.Background(), []string{zedDir}, zedStore)
	if err != nil || len(zRecs2) != 1 || zRecs2[0].InputTokens != 150 || !zRecs2[0].RecordedAt.Equal(updated2TS) {
		t.Fatalf("expected zed delta at updated_at %v, got %+v (err=%v)", updated2TS, zRecs2, err)
	}

	// 2. Goose: prefer updated_at when column exists; fallback to now (not created_at) for ongoing delta without updated_at.
	gooseDir := t.TempDir()
	gooseDBPath := filepath.Join(gooseDir, "sessions.db")
	seedSQLite(t, gooseDBPath, `
		CREATE TABLE sessions (id TEXT PRIMARY KEY, model_config_json TEXT, created_at TEXT, updated_at TEXT, accumulated_input_tokens INTEGER, accumulated_output_tokens INTEGER);
		INSERT INTO sessions VALUES ('gs-long', '{"model_name":"claude-sonnet-4"}', ?, ?, 100, 40);
	`, createdTS.Format("2006-01-02 15:04:05"), updated1TS.Format("2006-01-02 15:04:05"))

	gooseAdapter := &GooseAdapter{}
	gooseStore := newMemStore()
	gRecs1, err := gooseAdapter.Collect(context.Background(), []string{gooseDir}, gooseStore)
	if err != nil || len(gRecs1) != 1 || !gRecs1[0].RecordedAt.Equal(updated1TS) {
		t.Fatalf("expected goose pass 1 at updated_at %v, got %+v (err=%v)", updated1TS, gRecs1, err)
	}
	gdb, err := sql.Open("sqlite", gooseDBPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gdb.Exec(`UPDATE sessions SET updated_at = ?, accumulated_input_tokens = 220, accumulated_output_tokens = 90 WHERE id = 'gs-long'`, updated2TS.Format("2006-01-02 15:04:05")); err != nil {
		t.Fatal(err)
	}
	_ = gdb.Close()
	gRecs2, err := gooseAdapter.Collect(context.Background(), []string{gooseDir}, gooseStore)
	if err != nil || len(gRecs2) != 1 || gRecs2[0].InputTokens != 120 || !gRecs2[0].RecordedAt.Equal(updated2TS) {
		t.Fatalf("expected goose delta at updated_at %v, got %+v (err=%v)", updated2TS, gRecs2, err)
	}

	// Goose without updated_at column: ongoing delta must not stay pinned to created_at.
	gooseLegacyDir := t.TempDir()
	gooseLegacyDB := filepath.Join(gooseLegacyDir, "sessions.db")
	seedSQLite(t, gooseLegacyDB, `
		CREATE TABLE sessions (id TEXT PRIMARY KEY, model_config_json TEXT, created_at TEXT, accumulated_input_tokens INTEGER, accumulated_output_tokens INTEGER);
		INSERT INTO sessions VALUES ('gs-old', '{"model_name":"claude-sonnet-4"}', ?, 100, 40);
	`, createdTS.Format("2006-01-02 15:04:05"))
	gooseLegacyAdapter := &GooseAdapter{}
	gooseLegacyStore := newMemStore()
	glRecs1, err := gooseLegacyAdapter.Collect(context.Background(), []string{gooseLegacyDir}, gooseLegacyStore)
	if err != nil || len(glRecs1) != 1 || !glRecs1[0].RecordedAt.Equal(createdTS) {
		t.Fatalf("expected legacy goose pass 1 at created_at %v, got %+v (err=%v)", createdTS, glRecs1, err)
	}
	gldb, err := sql.Open("sqlite", gooseLegacyDB)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gldb.Exec(`UPDATE sessions SET accumulated_input_tokens = 180 WHERE id = 'gs-old'`); err != nil {
		t.Fatal(err)
	}
	_ = gldb.Close()
	glRecs2, err := gooseLegacyAdapter.Collect(context.Background(), []string{gooseLegacyDir}, gooseLegacyStore)
	if err != nil || len(glRecs2) != 1 || glRecs2[0].InputTokens != 80 || glRecs2[0].RecordedAt.Equal(createdTS) {
		t.Fatalf("expected legacy goose delta not pinned to created_at %v, got %+v (err=%v)", createdTS, glRecs2, err)
	}

	// 3. Cursor: prefer lastUpdatedAt / latest bubble timestamp over composer createdAt.
	cursorDir := t.TempDir()
	cursorDBPath := filepath.Join(cursorDir, "state.vscdb")
	compVal1 := fmt.Sprintf(`{"createdAt":%d,"lastUpdatedAt":%d,"modelConfig":{"modelName":"claude-sonnet-4"},"padding":"0000000000000000000000000000000000000000"}`, createdTS.UnixMilli(), updated1TS.UnixMilli())
	bubbleVal1 := fmt.Sprintf(`{"createdAt":%d,"tokenCount":{"inputTokens":100,"outputTokens":40}}`, updated1TS.UnixMilli())
	seedSQLite(t, cursorDBPath, fmt.Sprintf(`
		CREATE TABLE cursorDiskKV (key TEXT PRIMARY KEY, value BLOB);
		INSERT INTO cursorDiskKV VALUES ('composerData:c-long', '%s');
		INSERT INTO cursorDiskKV VALUES ('bubbleId:c-long:b1', '%s');
	`, compVal1, bubbleVal1))

	cursorAdapter := &CursorAdapter{}
	cursorStore := newMemStore()
	cRecs1, err := cursorAdapter.Collect(context.Background(), []string{cursorDir}, cursorStore)
	if err != nil || len(cRecs1) != 1 || !cRecs1[0].RecordedAt.Equal(updated1TS) {
		t.Fatalf("expected cursor pass 1 at %v, got %+v (err=%v)", updated1TS, cRecs1, err)
	}
	cdb, err := sql.Open("sqlite", cursorDBPath)
	if err != nil {
		t.Fatal(err)
	}
	// Even if composerData.lastUpdatedAt lags, a newer bubble timestamp advances RecordedAt.
	if _, err := cdb.Exec(`INSERT INTO cursorDiskKV VALUES ('bubbleId:c-long:b2', ?)`, fmt.Sprintf(`{"createdAt":%d,"tokenCount":{"inputTokens":60,"outputTokens":20}}`, updated2TS.UnixMilli())); err != nil {
		t.Fatal(err)
	}
	_ = cdb.Close()
	cRecs2, err := cursorAdapter.Collect(context.Background(), []string{cursorDir}, cursorStore)
	if err != nil || len(cRecs2) != 1 || cRecs2[0].InputTokens != 60 || !cRecs2[0].RecordedAt.Equal(updated2TS) {
		t.Fatalf("expected cursor delta at bubble timestamp %v, got %+v (err=%v)", updated2TS, cRecs2, err)
	}

	// 4. KiloCode: out-of-order token backfill captured via time_updated watermark.
	kiloDir := t.TempDir()
	kiloDBPath := filepath.Join(kiloDir, "kilo.db")
	seedSQLite(t, kiloDBPath, fmt.Sprintf(`
		CREATE TABLE message (id TEXT PRIMARY KEY, session_id TEXT, time_created INTEGER, time_updated INTEGER, data TEXT);
		INSERT INTO message VALUES ('m1', 'ks1', %d, %d, '{"role":"assistant","modelID":"claude-sonnet-4"}');
		INSERT INTO message VALUES ('m2', 'ks1', %d, %d, '{"role":"assistant","modelID":"claude-sonnet-4","tokens":{"input":80,"output":20}}');
	`, createdTS.UnixMilli(), createdTS.UnixMilli(), updated1TS.UnixMilli(), updated1TS.UnixMilli()))

	kiloAdapter := &KiloCodeAdapter{}
	kiloStore := newMemStore()
	kRecs1, err := kiloAdapter.Collect(context.Background(), []string{kiloDir}, kiloStore)
	if err != nil || len(kRecs1) != 1 || kRecs1[0].InputTokens != 80 {
		t.Fatalf("expected kilo pass 1 to collect m2, got %+v (err=%v)", kRecs1, err)
	}
	kdb, err := sql.Open("sqlite", kiloDBPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := kdb.Exec(`UPDATE message SET time_updated = ?, data = '{"role":"assistant","modelID":"claude-sonnet-4","tokens":{"input":120,"output":40}}' WHERE id = 'm1'`, updated2TS.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	_ = kdb.Close()
	kRecs2, err := kiloAdapter.Collect(context.Background(), []string{kiloDir}, kiloStore)
	if err != nil || len(kRecs2) != 1 || kRecs2[0].InputTokens != 120 || !kRecs2[0].RecordedAt.Equal(updated2TS) {
		t.Fatalf("expected kilo pass 2 to catch backfilled m1 at %v, got %+v (err=%v)", updated2TS, kRecs2, err)
	}

	// 5. ZCode: out-of-order completion captured via completed_at watermark.
	zcodeDir := t.TempDir()
	zcodeDBPath := filepath.Join(zcodeDir, "db.sqlite")
	seedSQLite(t, zcodeDBPath, fmt.Sprintf(`
		CREATE TABLE model_usage (id TEXT PRIMARY KEY, session_id TEXT, model_id TEXT, status TEXT, started_at INTEGER, completed_at INTEGER, input_tokens INTEGER, output_tokens INTEGER, reasoning_tokens INTEGER, cache_read_input_tokens INTEGER, cache_creation_input_tokens INTEGER);
		INSERT INTO model_usage VALUES ('zm1', 'zs1', 'GLM-5', 'running', %d, NULL, 0, 0, 0, 0, 0);
		INSERT INTO model_usage VALUES ('zm2', 'zs1', 'GLM-5', 'completed', %d, %d, 50, 10, 0, 0, 0);
	`, createdTS.UnixMilli(), updated1TS.UnixMilli(), updated1TS.UnixMilli()))

	zcodeAdapter := &ZCodeAdapter{}
	zcodeStore := newMemStore()
	zcRecs1, err := zcodeAdapter.Collect(context.Background(), []string{zcodeDir}, zcodeStore)
	if err != nil || len(zcRecs1) != 1 || zcRecs1[0].InputTokens != 50 {
		t.Fatalf("expected zcode pass 1 to collect zm2, got %+v (err=%v)", zcRecs1, err)
	}
	zcdb, err := sql.Open("sqlite", zcodeDBPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := zcdb.Exec(`UPDATE model_usage SET status = 'completed', completed_at = ?, input_tokens = 90, output_tokens = 30 WHERE id = 'zm1'`, updated2TS.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	_ = zcdb.Close()
	zcRecs2, err := zcodeAdapter.Collect(context.Background(), []string{zcodeDir}, zcodeStore)
	if err != nil || len(zcRecs2) != 1 || zcRecs2[0].InputTokens != 90 || !zcRecs2[0].RecordedAt.Equal(updated2TS) {
		t.Fatalf("expected zcode pass 2 to collect late-completed zm1 at %v, got %+v (err=%v)", updated2TS, zcRecs2, err)
	}
}

func TestCodexCacheWriteTokensAndCodeBuddyXDGRoot(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "rollout-cache-write.jsonl")
	payload := strings.Join([]string{
		`{"timestamp":"2026-12-10T21:56:02Z","type":"session_meta","payload":{"id":"codex-cw-sess","cwd":"/tmp/demo","model":"agentrouter/gpt-6.2-astra"}}`,
		`{"timestamp":"2026-12-10T21:56:05Z","type":"token_usage_record","payload":{"response_id":"resp-cw-1","model":"agentrouter/gpt-6.2-astra","usage":{"input_tokens":13983,"cached_input_tokens":4187,"cache_write_input_tokens":9310,"output_tokens":420,"total_tokens":14403}}}`,
		// Paired token_count event with identical usage (including cache_write_input_tokens) must be deduplicated.
		`{"timestamp":"2026-12-10T21:56:06Z","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":13983,"cached_input_tokens":4187,"cache_write_input_tokens":9310,"output_tokens":420},"total_token_usage":{"input_tokens":13983,"cached_input_tokens":4187,"cache_write_input_tokens":9310,"output_tokens":420}}}}`,
		// Standalone event_msg with cache_write_input_tokens and no preceding token_usage_record.
		`{"timestamp":"2026-12-10T21:56:20Z","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":18133,"cached_input_tokens":13497,"cache_write_input_tokens":3452,"output_tokens":1171},"total_token_usage":{"input_tokens":32116,"cached_input_tokens":17684,"cache_write_input_tokens":12762,"output_tokens":1591}}}}`,
	}, "\n") + "\n"
	writeFixture(t, logPath, payload)

	adapter := &CodexAdapter{}
	recs, err := adapter.Collect(context.Background(), []string{dir}, newMemStore())
	if err != nil {
		t.Fatalf("Codex Collect failed: %v", err)
	}
	if len(recs) != 2 {
		t.Fatalf("expected 2 deduplicated codex records, got %d: %+v", len(recs), recs)
	}
	if recs[0].InputTokens != 486 || recs[0].OutputTokens != 420 || recs[0].CacheReadTokens != 4187 || recs[0].CacheWriteTokens != 9310 {
		t.Fatalf("unexpected codex record[0] cache_write split: %+v", recs[0])
	}
	if recs[1].InputTokens != 1184 || recs[1].OutputTokens != 1171 || recs[1].CacheReadTokens != 13497 || recs[1].CacheWriteTokens != 3452 {
		t.Fatalf("unexpected codex record[1] cache_write split: %+v", recs[1])
	}

	// CodeBuddy Linux XDG data root must include CodeBuddyExtension/Data.
	xdgDir := filepath.Join(t.TempDir(), "xdg-data")
	t.Setenv("AGENT_HOST_HOME", "")
	t.Setenv("XDG_DATA_HOME", xdgDir)
	cbRoots := codeBuddyDefaultRoots()
	wantRoot := filepath.Join(xdgDir, "CodeBuddyExtension", "Data")
	found := false
	for _, r := range cbRoots {
		if r == wantRoot {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected CodeBuddy roots to include %s, got %v", wantRoot, cbRoots)
	}
}

func TestDeepSeekHarnessAssistantAttemptAndSeededDiscard(t *testing.T) {
	dir := t.TempDir()
	sessionsRoot := filepath.Join(dir, "sessions")

	// 1. model/selection + assistant/attempt (including zero-usage skip and multi-chunk picking last non-zero).
	zstPath := filepath.Join(sessionsRoot, "proj-1", "session-dsh-attempt", "session.jsonl.zstd")
	writeZstdFixture(t, zstPath, strings.Join([]string{
		`{"type":"session","id":"dsh-attempt-1","cwd":"/tmp/dsh-retry","version":2}`,
		`{"type":"model/selection","seq":3,"time":1764580000000,"data":{"model":"deepseek-v4.1-flash"}}`,
		`{"type":"assistant/attempt","seq":10,"time":1764580001000,"data":{"stream":[{"type":"chunk","chunk":{"type":"usage","usage":{"inputTokens":0,"outputTokens":0,"totalTokens":0}}}]}}`,
		`{"type":"assistant/attempt","seq":18,"time":1764580002000,"data":{"stream":[{"type":"chunk","chunk":{"type":"usage","usage":{"inputTokens":17343,"outputTokens":0,"totalTokens":17343}}}]}}`,
		`{"type":"assistant/attempt","seq":21,"time":1764580003000,"data":{"stream":[{"type":"chunk","chunk":{"type":"usage","usage":{"inputTokens":1000,"outputTokens":0}}},{"type":"chunk","chunk":{"type":"usage","usage":{"inputTokens":25378,"outputTokens":12,"cacheReadTokens":128}}}]}}`,
		`{"type":"assistant/message","seq":24,"time":1764580004000,"data":{"usage":{"inputTokens":20,"outputTokens":30,"cacheReadTokens":15744}}}`,
	}, "\n")+"\n")

	// 2. Seeded inherited session: assistant/attempt before session/end-seed must be discarded along with seeded assistant/message.
	seededPath := filepath.Join(sessionsRoot, "proj-1", "session-dsh-seeded-attempt", "session.jsonl.zstd")
	writeZstdFixture(t, seededPath, strings.Join([]string{
		`{"type":"session","id":"dsh-seeded-1","cwd":"/tmp/dsh-seeded","version":2,"isSeeded":true}`,
		`{"type":"request/context","seq":2,"time":1764580010000,"data":{"model":"deepseek-flash"}}`,
		`{"type":"assistant/attempt","seq":3,"time":1764580011000,"data":{"stream":[{"type":"chunk","chunk":{"type":"usage","usage":{"inputTokens":9999,"outputTokens":0}}}]}}`,
		`{"type":"assistant/message","seq":4,"time":1764580012000,"data":{"usage":{"inputTokens":8888,"outputTokens":50}}}`,
		`{"type":"session/end-seed","seq":5,"time":1764580013000,"data":{"inherited":true}}`,
		`{"type":"assistant/attempt","seq":6,"time":1764580014000,"data":{"stream":[{"type":"chunk","chunk":{"type":"usage","usage":{"inputTokens":500,"outputTokens":0}}}]}}`,
		`{"type":"assistant/message","seq":7,"time":1764580015000,"data":{"usage":{"inputTokens":120,"outputTokens":40}}}`,
	}, "\n")+"\n")

	recs, err := (&DeepSeekHarnessAdapter{}).Collect(context.Background(), []string{sessionsRoot}, newMemStore())
	if err != nil {
		t.Fatalf("DeepSeekHarness Collect failed: %v", err)
	}
	if len(recs) != 5 {
		t.Fatalf("expected 5 records (3 from attempt session + 2 post-seed), got %d: %+v", len(recs), recs)
	}
	assertNoSecretLeak(t, recs)

	byIn := make(map[int64]protocol.UsageRecordDTO, len(recs))
	dedups := make(map[string]struct{}, len(recs))
	for _, r := range recs {
		byIn[r.InputTokens] = r
		if _, dup := dedups[r.DedupKey]; dup {
			t.Fatalf("duplicate DedupKey %s", r.DedupKey)
		}
		dedups[r.DedupKey] = struct{}{}
	}
	if r, ok := byIn[17343]; !ok || r.Model != "deepseek-v4.1-flash" || r.OutputTokens != 0 {
		t.Fatalf("expected first retry attempt (in=17343) with model/selection model, got %+v (ok=%v)", r, ok)
	}
	if r, ok := byIn[25378]; !ok || r.OutputTokens != 12 || r.CacheReadTokens != 128 {
		t.Fatalf("expected multi-chunk attempt to pick last non-zero usage (in=25378), got %+v (ok=%v)", r, ok)
	}
	if _, leaked := byIn[9999]; leaked {
		t.Fatalf("seeded assistant/attempt before session/end-seed should be discarded")
	}
	if _, leaked := byIn[8888]; leaked {
		t.Fatalf("seeded assistant/message before session/end-seed should be discarded")
	}
	if r, ok := byIn[500]; !ok || r.Model != "deepseek-flash" {
		t.Fatalf("expected post-seed attempt (in=500), got %+v (ok=%v)", r, ok)
	}
}

func TestCodexMidSessionDeltaRecoveryAndResetFallback(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "rollout-mid-delta.jsonl")

	// 1. First event carries inherited parent total_token_usage -> only last_token_usage counted.
	// 2. Mid-session event where delta(total_token_usage) = 828632 > last_token_usage = 408188 -> recovers 828632.
	part1 := strings.Join([]string{
		`{"timestamp":"2026-10-10T10:00:00Z","type":"session_meta","payload":{"id":"codex-delta-sess","cwd":"/tmp/demo","model":"gpt-5.2"}}`,
		`{"timestamp":"2026-10-10T10:00:05Z","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":1000,"cached_input_tokens":200,"output_tokens":50},"total_token_usage":{"input_tokens":1544757,"cached_input_tokens":1403136,"output_tokens":17935}}}}`,
		`{"timestamp":"2026-10-10T10:00:10Z","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":408188,"cached_input_tokens":0,"output_tokens":0},"total_token_usage":{"input_tokens":2373389,"cached_input_tokens":1403136,"output_tokens":17935}}}}`,
	}, "\n") + "\n"
	writeFixture(t, logPath, part1)

	st := newMemStore()
	recs1, err := (&CodexAdapter{}).Collect(context.Background(), []string{dir}, st)
	if err != nil {
		t.Fatalf("Codex first Collect failed: %v", err)
	}
	if len(recs1) != 2 {
		t.Fatalf("expected 2 records in part1, got %d: %+v", len(recs1), recs1)
	}
	if recs1[0].InputTokens != 800 || recs1[0].CacheReadTokens != 200 || recs1[0].OutputTokens != 50 {
		t.Fatalf("expected first event to use last_token_usage only, got %+v", recs1[0])
	}
	if recs1[1].InputTokens != 828632 || recs1[1].OutputTokens != 0 || recs1[1].CacheReadTokens != 0 {
		t.Fatalf("expected mid-session delta recovery to emit 828632 input tokens, got %+v", recs1[1])
	}

	// Cold restart: fresh CodexAdapter restores prevTCTot via peekCodexSessionMeta,
	// recovers another mid-session delta jump, and falls back to last_token_usage on counter reset.
	f, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(strings.Join([]string{
		`{"timestamp":"2026-10-10T10:00:20Z","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":404099,"cached_input_tokens":0,"output_tokens":0},"total_token_usage":{"input_tokens":3000000,"cached_input_tokens":1403136,"output_tokens":17935}}}}`,
		`{"timestamp":"2026-10-10T10:00:30Z","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":300,"cached_input_tokens":100,"output_tokens":25},"total_token_usage":{"input_tokens":300,"cached_input_tokens":100,"output_tokens":25}}}}`,
	}, "\n") + "\n")
	_ = f.Close()

	recs2, err := (&CodexAdapter{}).Collect(context.Background(), []string{dir}, st)
	if err != nil {
		t.Fatalf("Codex cold-restart Collect failed: %v", err)
	}
	if len(recs2) != 2 {
		t.Fatalf("expected 2 records after cold restart, got %d: %+v", len(recs2), recs2)
	}
	if recs2[0].InputTokens != 626611 || recs2[0].OutputTokens != 0 {
		t.Fatalf("expected cold-restart delta recovery (626611), got %+v", recs2[0])
	}
	if recs2[1].InputTokens != 200 || recs2[1].CacheReadTokens != 100 || recs2[1].OutputTokens != 25 {
		t.Fatalf("expected counter reset to fall back to last_token_usage, got %+v", recs2[1])
	}
}

func BenchmarkReadLineBounded(b *testing.B) {
	line := strings.Repeat(`{"type":"assistant","model":"claude-sonnet-4-5","usage":{"input":100,"output":25}}`+"\n", 1000)
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		r := acquireJSONLReader(strings.NewReader(line))
		for {
			_, _, _, _, err := readLineBounded(r, maxJSONLLineBytes)
			if err == io.EOF {
				break
			}
			if err != nil {
				b.Fatal(err)
			}
		}
		releaseJSONLReader(r)
	}
}

func BenchmarkScanJSONLUnchanged(b *testing.B) {
	dir := b.TempDir()
	path := filepath.Join(dir, "session.jsonl")
	content := `{"type":"assistant","usage":{"input_tokens":10,"output_tokens":5}}` + "\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		b.Fatal(err)
	}
	st := newMemStore()
	st.SetOffset(path, int64(len(content)))

	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if err := scanJSONLIncrementalFilteredWithLimit(context.Background(), path, st, maxJSONLLineBytes, nil, func([]byte, int64) error { return nil }); err != nil {
			b.Fatal(err)
		}
	}
}

func TestSecurityOpenRegularAndWalkRejectSymlink(t *testing.T) {
	outsideDir := t.TempDir()
	rootDir := t.TempDir()

	secretLog := filepath.Join(outsideDir, "secret.jsonl")
	line := `{"type":"assistant","sessionId":"s1","timestamp":"2026-12-01T10:00:00Z","message":{"id":"m1","model":"claude-sonnet-4","usage":{"input_tokens":10,"output_tokens":5}}}` + "\n"
	writeFixture(t, secretLog, line)

	linkLog := filepath.Join(rootDir, "proj", "link.jsonl")
	if err := os.MkdirAll(filepath.Dir(linkLog), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secretLog, linkLog); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	if f, _, err := openRegularReadOnly(linkLog); !errors.Is(err, errNotRegularFile) {
		if f != nil {
			_ = f.Close()
		}
		t.Fatalf("openRegularReadOnly(symlink) = %v, want errNotRegularFile", err)
	}
	if _, err := readFileBounded(context.Background(), nil, linkLog, 1024); !errors.Is(err, errNotRegularFile) {
		t.Fatalf("readFileBounded(symlink) = %v, want errNotRegularFile", err)
	}

	// Directory is also rejected by openRegularReadOnly.
	if f, _, err := openRegularReadOnly(rootDir); !errors.Is(err, errNotRegularFile) {
		if f != nil {
			_ = f.Close()
		}
		t.Fatalf("openRegularReadOnly(dir) = %v, want errNotRegularFile", err)
	}

	// collectMatchingFiles skips symlinks inside a directory and when passed directly.
	files, _, err := collectMatchingFiles([]string{rootDir, linkLog}, isJSONLFile)
	if err != nil {
		t.Fatalf("collectMatchingFiles: %v", err)
	}
	if len(files) != 0 {
		t.Fatalf("expected symlinks to be skipped, got %v", files)
	}

	// SQLite open rejects symlinked DB and symlinked -wal sidecar.
	realDB := filepath.Join(outsideDir, "real.db")
	db, err := sql.Open("sqlite", realDB)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE t (id INT)`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	linkDB := filepath.Join(rootDir, "link.db")
	if err := os.Symlink(realDB, linkDB); err != nil {
		t.Fatal(err)
	}
	if gotDB, err := openSQLiteReadOnly(context.Background(), nil, linkDB); !errors.Is(err, errNotRegularFile) {
		if gotDB != nil {
			_ = gotDB.Close()
		}
		t.Fatalf("openSQLiteReadOnly(symlink db) = %v, want errNotRegularFile", err)
	}

	regularDB := filepath.Join(rootDir, "regular.db")
	rawDB, err := os.ReadFile(realDB)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(regularDB, rawDB, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secretLog, regularDB+"-wal"); err != nil {
		t.Fatal(err)
	}
	if gotDB, err := openSQLiteReadOnly(context.Background(), nil, regularDB); !errors.Is(err, errNotRegularFile) {
		if gotDB != nil {
			_ = gotDB.Close()
		}
		t.Fatalf("openSQLiteReadOnly(symlink wal) = %v, want errNotRegularFile", err)
	}
}

func TestSecurityFIFOAndNonRegularRejection(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX FIFOs not applicable on Windows")
	}
	mkfifoPath, err := exec.LookPath("mkfifo")
	if err != nil {
		t.Skip("mkfifo not available")
	}
	dir := t.TempDir()
	fifoPath := filepath.Join(dir, "hang.jsonl")
	if out, err := exec.Command(mkfifoPath, fifoPath).CombinedOutput(); err != nil {
		t.Fatalf("mkfifo failed: %v (%s)", err, out)
	}

	done := make(chan error, 1)
	go func() {
		f, _, err := openRegularReadOnly(fifoPath)
		if f != nil {
			_ = f.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, errNotRegularFile) {
			t.Fatalf("openRegularReadOnly(fifo) = %v, want errNotRegularFile", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("openRegularReadOnly blocked on FIFO")
	}

	files, _, err := collectMatchingFiles([]string{dir, fifoPath}, isJSONLFile)
	if err != nil {
		t.Fatalf("collectMatchingFiles(fifo): %v", err)
	}
	if len(files) != 0 {
		t.Fatalf("expected FIFO to be skipped, got %v", files)
	}

	var recs []protocol.UsageRecordDTO
	if err := scanJSONLIncremental(context.Background(), fifoPath, newMemStore(), &recs, func([]byte, int64) error { return nil }); !errors.Is(err, errNotRegularFile) {
		t.Fatalf("scanJSONLIncremental(fifo) = %v, want errNotRegularFile", err)
	}
}

func TestSecurityCodexZstdDecompressionCeiling(t *testing.T) {
	if got := codexZstdMaxAllowed(100); got != minCodexZstdRatioFloor {
		t.Fatalf("codexZstdMaxAllowed(100) = %d, want %d", got, minCodexZstdRatioFloor)
	}
	if got := codexZstdMaxAllowed(1 << 20); got != 100<<20 {
		t.Fatalf("codexZstdMaxAllowed(1MiB) = %d, want %d", got, 100<<20)
	}
	if got := codexZstdMaxAllowed(100 << 20); got != maxCodexZstdTotalBytes {
		t.Fatalf("codexZstdMaxAllowed(100MiB) = %d, want %d", got, maxCodexZstdTotalBytes)
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "bomb.jsonl.zst")
	var sb strings.Builder
	for i := 0; i < 200; i++ {
		fmt.Fprintf(&sb, "{\"idx\":%03d,\"pad\":\"%s\"}\n", i, strings.Repeat("a", 40))
	}
	writeZstdFixture(t, path, sb.String())
	info, err := statRegularFile(path)
	if err != nil {
		t.Fatal(err)
	}

	st := newMemStore()
	emitted := 0
	cb := func(_ []byte, _ int64, emit bool) error {
		if emit {
			emitted++
		}
		return nil
	}

	// Budget 1024, ceiling 2500 on a ~11 KiB payload:
	// Pass 1 (1024) -> nil; Pass 2 (2048) -> nil; Pass 3 (2500 ceiling) -> errCodexZstdLimitExceeded.
	if err := scanCodexZstdWithCeiling(context.Background(), path, info, st, 1024, 2500, cb); err != nil {
		t.Fatalf("pass 1 unexpected error: %v", err)
	}
	if err := scanCodexZstdWithCeiling(context.Background(), path, info, st, 1024, 2500, cb); err != nil {
		t.Fatalf("pass 2 unexpected error: %v", err)
	}
	if err := scanCodexZstdWithCeiling(context.Background(), path, info, st, 1024, 2500, cb); !errors.Is(err, errCodexZstdLimitExceeded) {
		t.Fatalf("pass 3 = %v, want errCodexZstdLimitExceeded", err)
	}
	if emitted == 0 {
		t.Fatal("expected lines within ceiling to be emitted before aborting")
	}

	// Pass 4 must NOT re-scan or loop because progressKey was reset to 0 on ceiling.
	before := emitted
	if err := scanCodexZstdWithCeiling(context.Background(), path, info, st, 1024, 2500, cb); err != nil {
		t.Fatalf("pass 4 unexpected error: %v", err)
	}
	if emitted != before {
		t.Fatalf("pass 4 re-emitted records (%d -> %d)", before, emitted)
	}
}

func TestSecurityReadLineBoundedDrainAndCancel(t *testing.T) {
	// Oversized line without newline must stop after maxDrainBytes.
	huge := strings.Repeat("x", 256*1024)
	r := bufio.NewReaderSize(strings.NewReader(huge), 4096)
	_, n, oversized, hasNL, err := readLineBoundedCtx(context.Background(), r, 1024, 4096)
	if !errors.Is(err, errLineDrainExceeded) {
		t.Fatalf("err = %v, want errLineDrainExceeded", err)
	}
	if !oversized || hasNL || n >= int64(len(huge)) {
		t.Fatalf("unexpected result: n=%d oversized=%v hasNL=%v", n, oversized, hasNL)
	}
	// Cross the size limit after buffering a full fragment, then stop mid-drain.
	r.Reset(strings.NewReader(huge))
	digest := sha256.New()
	_, n, _, _, err = readLineBoundedWithDigest(t.Context(), r, 5*1024, 4096, digest)
	if !errors.Is(err, errLineDrainExceeded) || n <= 5*1024 || n >= int64(len(huge)) {
		t.Fatalf("unexpected drain length %d, err=%v", n, err)
	}
	if fmt.Sprintf("%x", digest.Sum(nil)) != fmt.Sprintf("%x", sha256.Sum256([]byte(huge[:n]))) {
		t.Fatal("digest must cover both the buffered prefix and the drained fragments")
	}

	// Pre-canceled context returns context.Canceled immediately.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r2 := bufio.NewReaderSize(strings.NewReader("hello\n"), 4096)
	if _, _, _, _, err := readLineBoundedCtx(ctx, r2, 1024, 4096); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled ctx err = %v, want context.Canceled", err)
	}
}

func TestSecurityCustomRulesGlobHardening(t *testing.T) {
	// 1. Pathological multi-** glob finishes immediately via DP (would explode exponentially with recursion).
	relParts := make([]string, 40)
	for i := range relParts {
		relParts[i] = "a"
	}
	patParts := []string{"**", "a", "**", "a", "**", "a", "**", "a", "**", "a", "**", "a", "**", "a", "**", "a", "**", "b"}
	start := time.Now()
	if matchGlobSegments(relParts, patParts) {
		t.Fatal("expected pathological glob not to match")
	}
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Fatalf("matchGlobSegments took too long: %v", elapsed)
	}
	// Verify positive match with collapsed adjacent **.
	if !matchGlobSegments([]string{"x", "y", "logs", "a.jsonl"}, []string{"**", "**", "logs", "*.jsonl"}) {
		t.Fatal("expected valid multi-** glob to match")
	}

	// 2. Path traversal and root confinement.
	parent := t.TempDir()
	allowedDir := filepath.Join(parent, "allowed")
	outsideDir := filepath.Join(parent, "outside")
	allowedFile := filepath.Join(allowedDir, "sub", "ok.jsonl")
	outsideFile := filepath.Join(outsideDir, "secret.jsonl")
	writeFixture(t, allowedFile, `{"model":"m1","in":5,"out":5}`+"\n")
	writeFixture(t, outsideFile, `{"model":"m2","in":9,"out":9}`+"\n")

	// Reject .. traversal.
	if matches := matchRuleGlob(context.Background(), "../outside/*.jsonl", []string{allowedDir}); len(matches) != 0 {
		t.Fatalf("expected .. traversal to be rejected, got %v", matches)
	}
	if matches := matchRuleGlob(context.Background(), filepath.Join(allowedDir, "..", "outside", "*.jsonl"), []string{allowedDir}); len(matches) != 0 {
		t.Fatalf("expected absolute .. traversal to be rejected, got %v", matches)
	}
	// Reject absolute pattern outside roots when roots is non-empty.
	if matches := matchRuleGlob(context.Background(), filepath.Join(outsideDir, "*.jsonl"), []string{allowedDir}); len(matches) != 0 {
		t.Fatalf("expected absolute path outside roots to be rejected, got %v", matches)
	}
	// Reject bare ** patterns when roots is empty.
	for _, bare := range []string{"**/*.jsonl", "./**/*.jsonl", "/**/*.jsonl", "**"} {
		if matches := matchRuleGlob(context.Background(), bare, nil); len(matches) != 0 {
			t.Fatalf("expected bare pattern %q with empty roots to be rejected, got %v", bare, matches)
		}
	}
	// Allow confined relative and in-root absolute patterns.
	if matches := matchRuleGlob(context.Background(), "sub/**/*.jsonl", []string{allowedDir}); len(matches) != 1 || matches[0] != allowedFile {
		t.Fatalf("expected confined relative match [%s], got %v", allowedFile, matches)
	}
	if matches := matchRuleGlob(context.Background(), filepath.Join(allowedDir, "**", "*.jsonl"), []string{allowedDir}); len(matches) != 1 || matches[0] != allowedFile {
		t.Fatalf("expected confined absolute match [%s], got %v", allowedFile, matches)
	}
}

func TestSecuritySQLiteTableColumnsValidation(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "ident.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE threads (id TEXT, data BLOB)`); err != nil {
		t.Fatal(err)
	}

	cols := sqliteTableColumns(context.Background(), db, "threads")
	if !cols["id"] || !cols["data"] {
		t.Fatalf("expected valid table columns, got %v", cols)
	}
	for _, bad := range []string{
		"",
		"123bad",
		"threads; DROP TABLE threads",
		"threads); SELECT 1; --",
		"a-b",
		"threads\n",
	} {
		if got := sqliteTableColumns(context.Background(), db, bad); len(got) != 0 {
			t.Fatalf("expected empty columns for invalid identifier %q, got %v", bad, got)
		}
	}
}

func TestSecurityBuildRecordSanitizeAndSaturation(t *testing.T) {
	ts := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	// Control characters and invalid UTF-8 bytes are stripped cleanly.
	rec, ok := buildRecord("dev1", "claude\x00code\n", "gpt-5\r\t\x1b\x7f\xff-pro", "s1", "m1", "", 10, 20, 0, 0, ts)
	if !ok {
		t.Fatal("expected sanitized record to succeed")
	}
	if rec.Tool != "claudecode" || rec.Model != "gpt-5-pro" {
		t.Fatalf("unexpected sanitized fields: tool=%q model=%q", rec.Tool, rec.Model)
	}
	if err := protocol.ValidateUsageRecord(rec); err != nil {
		t.Fatalf("sanitized record failed ValidateUsageRecord: %v", err)
	}

	// Only control characters -> empty -> rejected.
	if _, ok := buildRecord("dev1", "\x00\n\r\t", "gpt-5", "s1", "m1", "", 10, 0, 0, 0, ts); ok {
		t.Fatal("expected control-char-only tool to be rejected")
	}
	if _, ok := buildRecord("dev1", "codex", "\x00\x1f\x7f", "s1", "m1", "", 10, 0, 0, 0, ts); ok {
		t.Fatal("expected control-char-only model to be rejected")
	}

	// Out-of-range timestamps rejected by early ValidateUsageRecord.
	if _, ok := buildRecord("dev1", "codex", "gpt-5", "s1", "m1", "", 10, 0, 0, 0, time.Date(1969, 1, 1, 0, 0, 0, 0, time.UTC)); ok {
		t.Fatal("expected pre-1970 timestamp to be rejected")
	}
	if _, ok := buildRecord("dev1", "codex", "gpt-5", "s1", "m1", "", 10, 0, 0, 0, time.Date(2300, 1, 1, 0, 0, 0, 0, time.UTC)); ok {
		t.Fatal("expected post-2200 timestamp to be rejected")
	}

	// Saturating token math.
	if got := satAddTokens(math.MaxInt64, math.MaxInt64); got != protocol.MaxTokenCount {
		t.Fatalf("satAddTokens(MaxInt64, MaxInt64) = %d, want %d", got, protocol.MaxTokenCount)
	}
	if got := satAddTokens(-50, 25); got != 25 {
		t.Fatalf("satAddTokens(-50, 25) = %d, want 25", got)
	}
	if got := satAddTokens(protocol.MaxTokenCount, 1); got != protocol.MaxTokenCount {
		t.Fatalf("satAddTokens(MaxTokenCount, 1) = %d, want %d", got, protocol.MaxTokenCount)
	}
	for _, badFloat := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), -10.5, 0} {
		if got := safeFloatToTokens(badFloat); got != 0 {
			t.Fatalf("safeFloatToTokens(%v) = %d, want 0", badFloat, got)
		}
	}
	if got := safeFloatToTokens(1e30); got != protocol.MaxTokenCount {
		t.Fatalf("safeFloatToTokens(1e30) = %d, want %d", got, protocol.MaxTokenCount)
	}
}

func TestSecurityClineUIMessagesSparseIndices(t *testing.T) {
	dir := t.TempDir()
	uiPath := filepath.Join(dir, "tasks", "task-sparse", "ui_messages.json")
	payload := `[
		{"say":"text","ts":1700000000000,"text":"noise 0"},
		{"say":"text","ts":1700000001000,"text":"noise 1"},
		{"say":"api_req_started","ts":1700000002000,"text":"{\"model\":\"claude-sonnet-4\",\"tokensIn\":100,\"tokensOut\":50}"},
		{"say":"text","ts":1700000003000,"text":"noise 3"},
		{"say":"api_req_started","ts":1700000004000,"text":"{\"model\":\"claude-sonnet-4\",\"tokensIn\":200,\"tokensOut\":80}"}
	]`
	writeFixture(t, uiPath, payload)

	msgs, totalCount, _, err := readClineUIMessages(context.Background(), nil, uiPath)
	if err != nil {
		t.Fatalf("readClineUIMessages: %v", err)
	}
	if totalCount != 5 || len(msgs) != 2 {
		t.Fatalf("expected totalCount=5 len(msgs)=2, got totalCount=%d len=%d", totalCount, len(msgs))
	}
	if msgs[0].Index != 2 || msgs[1].Index != 4 {
		t.Fatalf("expected original indices [2, 4], got [%d, %d]", msgs[0].Index, msgs[1].Index)
	}

	st := newMemStore()
	adapter := &ClineAdapter{}
	recs, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil {
		t.Fatalf("Cline Collect: %v", err)
	}
	if len(recs) != 2 {
		t.Fatalf("expected 2 records, got %d", len(recs))
	}
	wantKey0 := protocol.MakeDedupKey(st.DeviceID(), protocol.ToolCline, "task-sparse", "ui-2")
	wantKey1 := protocol.MakeDedupKey(st.DeviceID(), protocol.ToolCline, "task-sparse", "ui-4")
	if recs[0].DedupKey != wantKey0 || recs[1].DedupKey != wantKey1 {
		t.Fatalf("dedup keys changed: got [%s, %s], want [%s, %s]", recs[0].DedupKey, recs[1].DedupKey, wantKey0, wantKey1)
	}
}

func TestAuditFixesRegressions(t *testing.T) {
	appendFixture := func(t *testing.T, path, content string) {
		t.Helper()
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.WriteString(content); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("PiIncrementalAndColdRestartPreserveMeta", func(t *testing.T) {
		dir := t.TempDir()
		p := filepath.Join(dir, "file-name.jsonl")
		writeFixture(t, p, strings.Join([]string{
			`{"type":"session","id":"sess-pi-real","timestamp":"2026-12-10T10:00:00Z"}`,
			`{"type":"message","id":"m1","timestamp":"2026-12-10T10:00:05Z","message":{"role":"assistant","model":"claude-sonnet-4","usage":{"input":10,"output":5}}}`,
		}, "\n")+"\n")

		st := newMemStore()
		a := &PiAdapter{}
		r1, err := a.Collect(context.Background(), []string{dir}, st)
		if err != nil || len(r1) != 1 {
			t.Fatalf("poll 1: recs=%+v err=%v", r1, err)
		}
		if r1[0].SessionHash != protocol.HashOneWay("sess-pi-real") {
			t.Fatalf("poll 1 session hash mismatch")
		}

		// Append entry without model and one inherited entry before sessionStart.
		appendFixture(t, p, strings.Join([]string{
			`{"type":"message","id":"m-fork","timestamp":"2026-12-10T09:59:00Z","message":{"role":"assistant","usage":{"input":99,"output":99}}}`,
			`{"type":"message","id":"m2","timestamp":"2026-12-10T10:01:00Z","message":{"role":"assistant","usage":{"input":20,"output":8}}}`,
		}, "\n")+"\n")
		r2, err := a.Collect(context.Background(), []string{dir}, st)
		if err != nil || len(r2) != 1 || r2[0].Model != "claude-sonnet-4" || r2[0].SessionHash != protocol.HashOneWay("sess-pi-real") {
			t.Fatalf("poll 2 (cached): recs=%+v err=%v", r2, err)
		}

		// Cold restart with fresh PiAdapter instance must recover header meta + lastModel.
		appendFixture(t, p, `{"type":"message","id":"m3","timestamp":"2026-12-10T10:02:00Z","message":{"role":"assistant","usage":{"input":30,"output":9}}}`+"\n")
		r3, err := (&PiAdapter{}).Collect(context.Background(), []string{dir}, st)
		if err != nil || len(r3) != 1 || r3[0].Model != "claude-sonnet-4" || r3[0].SessionHash != protocol.HashOneWay("sess-pi-real") {
			t.Fatalf("poll 3 (cold restart): recs=%+v err=%v", r3, err)
		}
	})

	t.Run("DeepSeekHarnessV1SeedUsesPhysicalLineIndex", func(t *testing.T) {
		dir := t.TempDir()
		p := filepath.Join(dir, "sessions", "proj", "s1", "session.jsonl")
		writeFixture(t, p, strings.Join([]string{
			`{"type":"session","id":"dsh-v1-seed","version":1,"isSeeded":true,"seedLength":3}`,
			`{"type":"user/message","text":"filler-1"}`,
			`{"type":"user/message","text":"filler-2"}`,
			`{"type":"assistant/message","seq":4,"time":"2026-12-10T10:00:00Z","data":{"model":"deepseek-chat","usage":{"inputTokens":123,"outputTokens":45}}}`,
		}, "\n")+"\n")
		recs, err := (&DeepSeekHarnessAdapter{}).Collect(context.Background(), []string{dir}, newMemStore())
		if err != nil || len(recs) != 1 || recs[0].InputTokens != 123 || recs[0].OutputTokens != 45 {
			t.Fatalf("expected v1 seeded record after physical line 3, got recs=%+v err=%v", recs, err)
		}
	})

	t.Run("CopilotOTelCoveredTracesAcrossPolls", func(t *testing.T) {
		dir := t.TempDir()
		p := filepath.Join(dir, "otel.jsonl")
		writeFixture(t, p, `{"name":"chat gpt-4o","traceId":"tr-1","spanId":"sp-child","attributes":{"gen_ai.operation.name":"chat","gen_ai.response.model":"gpt-4o","gen_ai.usage.input_tokens":50,"gen_ai.usage.output_tokens":10}}`+"\n")
		st := newMemStore()
		a := &CopilotAdapter{}
		r1, err := a.Collect(context.Background(), []string{dir}, st)
		if err != nil || len(r1) != 1 {
			t.Fatalf("poll 1: recs=%+v err=%v", r1, err)
		}
		appendFixture(t, p, `{"name":"invoke_agent","traceId":"tr-1","spanId":"sp-parent","attributes":{"gen_ai.operation.name":"invoke_agent","gen_ai.request.model":"gpt-4o","gen_ai.usage.input_tokens":50,"gen_ai.usage.output_tokens":10}}`+"\n")
		r2, err := a.Collect(context.Background(), []string{dir}, st)
		if err != nil || len(r2) != 0 {
			t.Fatalf("expected parent span suppressed by cross-poll coveredTraces, got recs=%+v err=%v", r2, err)
		}
	})

	t.Run("AntigravityUsedStepsAcrossPollsAndTransientDBNoFallback", func(t *testing.T) {
		root := t.TempDir()
		convID := "conv-ag-1"
		dbPath := filepath.Join(root, "conversations", convID+".db")
		txPath := filepath.Join(root, "brain", convID, ".system_generated", "logs", "transcript.jsonl")
		writeFixture(t, txPath, `{"step_index":0,"model":"gemini-2.5-pro","input_tokens":999,"output_tokens":999,"created_at":"2026-12-10T10:00:00Z"}`+"\n")

		// Corrupt DB must NOT fall back to transcript.jsonl.
		writeFixture(t, dbPath, "not-a-sqlite-db")
		st := newMemStore()
		a := &AntigravityAdapter{}
		rBad, err := a.Collect(context.Background(), []string{root}, st)
		if err != nil || len(rBad) != 0 {
			t.Fatalf("corrupt db must not fall back to transcript, got recs=%+v err=%v", rBad, err)
		}

		// Valid DB without gen_metadata DOES fall back to transcript.jsonl.
		_ = os.Remove(dbPath)
		seedSQLite(t, dbPath, `CREATE TABLE unrelated (id INTEGER PRIMARY KEY);`)
		rMissing, err := (&AntigravityAdapter{}).Collect(context.Background(), []string{root}, newMemStore())
		if err != nil || len(rMissing) != 1 || rMissing[0].InputTokens != 999 {
			t.Fatalf("missing gen_metadata table should fall back to transcript, got recs=%+v err=%v", rMissing, err)
		}

		// Same stepIdx across two polls preserves step-<N> on first and gen-<idx> on second.
		stepRoot := t.TempDir()
		stepDBPath := filepath.Join(stepRoot, "conversations", convID+".db")
		encodeVarint := func(v uint64) []byte {
			var b [10]byte
			return b[:binary.PutUvarint(b[:], v)]
		}
		encodeBytes := func(fn uint64, val []byte) []byte {
			var out []byte
			out = append(out, encodeVarint((fn<<3)|2)...)
			out = append(out, encodeVarint(uint64(len(val)))...)
			return append(out, val...)
		}
		encodeUint := func(fn, v uint64) []byte {
			var out []byte
			out = append(out, encodeVarint((fn<<3)|0)...)
			return append(out, encodeVarint(v)...)
		}
		mkStep := func(respID string, ts uint64) []byte {
			var tsMsg []byte
			tsMsg = append(tsMsg, encodeUint(1, ts)...)
			var meta []byte
			meta = append(meta, encodeBytes(1, tsMsg)...)
			meta = append(meta, encodeBytes(35, []byte(respID))...)
			return meta
		}
		mkGen := func(respID, model string, in, out uint64) []byte {
			var usage []byte
			usage = append(usage, encodeUint(2, in)...)
			usage = append(usage, encodeUint(3, out)...)
			usage = append(usage, encodeBytes(7, []byte(respID))...)
			var inner []byte
			inner = append(inner, encodeBytes(4, usage)...)
			inner = append(inner, encodeBytes(19, []byte(model))...)
			return encodeBytes(1, inner)
		}
		if err := os.MkdirAll(filepath.Dir(stepDBPath), 0o755); err != nil {
			t.Fatal(err)
		}
		sdb, err := sql.Open("sqlite", stepDBPath)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := sdb.Exec(`CREATE TABLE steps (idx INTEGER PRIMARY KEY, metadata BLOB); CREATE TABLE gen_metadata (idx INTEGER PRIMARY KEY, data BLOB);`); err != nil {
			t.Fatal(err)
		}
		if _, err := sdb.Exec(`INSERT INTO steps VALUES (5, ?)`, mkStep("resp-shared", 1765360800)); err != nil {
			t.Fatal(err)
		}
		if _, err := sdb.Exec(`INSERT INTO gen_metadata VALUES (0, ?)`, mkGen("resp-shared", "gemini-2.5-pro", 10, 2)); err != nil {
			t.Fatal(err)
		}
		_ = sdb.Close()
		st2 := newMemStore()
		ag2 := &AntigravityAdapter{}
		r1, err := ag2.Collect(context.Background(), []string{stepRoot}, st2)
		if err != nil || len(r1) != 1 {
			t.Fatalf("ag poll 1: recs=%+v err=%v", r1, err)
		}
		wantFirst := protocol.MakeDedupKey(st2.DeviceID(), protocol.ToolAntigravity, convID, "step-5")
		if r1[0].DedupKey != wantFirst {
			t.Fatalf("expected first gen to keep step-5 key, got %s", r1[0].DedupKey)
		}
		db, err := sql.Open("sqlite", stepDBPath)
		if err != nil {
			t.Fatal(err)
		}
		_, err = db.Exec(`INSERT INTO gen_metadata VALUES (1, ?)`, mkGen("resp-shared", "gemini-2.5-pro", 20, 4))
		_ = db.Close()
		if err != nil {
			t.Fatal(err)
		}
		r2, err := ag2.Collect(context.Background(), []string{stepRoot}, st2)
		if err != nil || len(r2) != 1 {
			t.Fatalf("ag poll 2: recs=%+v err=%v", r2, err)
		}
		wantSecond := protocol.MakeDedupKey(st2.DeviceID(), protocol.ToolAntigravity, convID, "gen-1")
		if r2[0].DedupKey != wantSecond {
			t.Fatalf("expected second gen on same step to use gen-1 key, got %s", r2[0].DedupKey)
		}
	})

	t.Run("ZedCorruptZstdDoesNotCommitSigAndParseTimestampFormats", func(t *testing.T) {
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "threads.db")
		seedSQLite(t, dbPath, `
			CREATE TABLE threads (id TEXT PRIMARY KEY, updated_at TEXT, created_at TEXT, data_type TEXT, data BLOB);
			INSERT INTO threads VALUES ('th-bad', '2026-12-10T10:00:00Z', '2026-12-10T09:00:00Z', 'zstd', X'DEADBEEF');
		`)
		old := time.Now().Add(-5 * time.Second).Truncate(time.Second)
		_ = os.Chtimes(dbPath, old, old)
		st := newMemStore()
		_, _ = (&ZedAdapter{}).Collect(context.Background(), []string{dir}, st)
		if off := st.GetOffset(dbPath); off != 0 {
			t.Fatalf("corrupt zstd row must not commit db sig offset, got %d", off)
		}

		// parseTimestamp handles space-separated fractional/timezone formats and time.Time.
		for _, in := range []any{
			"2026-12-10 10:00:00.123456Z",
			"2026-12-10 10:00:00.123 +0800",
			"2026-12-10 10:00:00.123+08:00",
			time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC),
		} {
			if parseTimestamp(in).IsZero() {
				t.Fatalf("parseTimestamp(%v) returned zero time", in)
			}
		}
		if !parseTimestamp(float64(1e30)).IsZero() {
			t.Fatalf("out-of-range float timestamp must return zero time")
		}
	})

	t.Run("SQLiteSigHashNoSymmetricCancelAndReadDirPermission", func(t *testing.T) {
		sigA := sqliteFileSig{dbSize: 100, dbMtime: 500, walExist: true, walSize: 100, walMtime: 500}
		sigB := sqliteFileSig{dbSize: 200, dbMtime: 500, walExist: true, walSize: 200, walMtime: 500}
		if hashSQLiteSig(sigA) == hashSQLiteSig(sigB) {
			t.Fatalf("hashSQLiteSig collided for symmetric db/wal sigs")
		}

		// ideAppGlobalStorageFile respects XDG_CONFIG_HOME and hides APPDATA under AGENT_HOST_HOME.
		t.Setenv("AGENT_HOST_HOME", "")
		t.Setenv("XDG_CONFIG_HOME", "/custom/xdg")
		t.Setenv("XDG_DATA_HOME", "/custom/data")
		t.Setenv("APPDATA", "/fake/appdata")
		got := ideAppGlobalStorageFile([]string{"Code"}, "state.vscdb")
		normalizePath := func(p string) string {
			return filepath.ToSlash(filepath.Clean(p))
		}
		hasPath := func(paths []string, want string) bool {
			want = normalizePath(want)
			for _, p := range paths {
				if normalizePath(p) == want {
					return true
				}
			}
			return false
		}
		expectedXDG := filepath.Join("/custom/xdg", "Code", "state.vscdb")
		expectedAPPDATA := filepath.Join("/fake/appdata", "Code", "state.vscdb")
		if !hasPath(got, expectedXDG) {
			t.Fatalf("expected XDG_CONFIG_HOME path %q, got %v", normalizePath(expectedXDG), got)
		}
		if !hasPath(got, expectedAPPDATA) {
			t.Fatalf("expected APPDATA path %q, got %v", normalizePath(expectedAPPDATA), got)
		}
		expectedData := filepath.Join("/custom/data", "demo")
		if normalized := normalizePath(xdgDataDir("demo")); normalized != normalizePath(expectedData) {
			t.Fatalf("expected XDG_DATA_HOME path %q, got %q", normalizePath(expectedData), normalized)
		}
		t.Setenv("AGENT_HOST_HOME", "/host/home")
		gotHost := ideAppGlobalStorageFile([]string{"Code"}, "state.vscdb")
		expectedDefault := filepath.Join("~/.config", "Code", "state.vscdb")
		if !hasPath(gotHost, expectedDefault) {
			t.Fatalf("expected default config path %q, got %v", normalizePath(expectedDefault), gotHost)
		}
		xdgPath := normalizePath(expectedXDG)
		appDataPath := normalizePath(expectedAPPDATA)
		xdgPrefix := normalizePath("/custom/xdg") + "/"
		appDataPrefix := normalizePath("/fake/appdata") + "/"
		for _, p := range gotHost {
			normalized := normalizePath(p)
			if normalized == xdgPath || normalized == appDataPath ||
				strings.HasPrefix(normalized, xdgPrefix) || strings.HasPrefix(normalized, appDataPrefix) {
				t.Fatalf("AGENT_HOST_HOME must suppress XDG_CONFIG_HOME and APPDATA, got %v", gotHost)
			}
		}
		expectedDataDefault := filepath.Join("~/.local/share", "demo")
		if normalized := normalizePath(xdgDataDir("demo")); normalized != normalizePath(expectedDataDefault) {
			t.Fatalf("expected default XDG data path %q, got %q", normalizePath(expectedDataDefault), normalized)
		}
	})

	t.Run("SharedRootToolHintsOMP_Craft_Droid", func(t *testing.T) {
		root := t.TempDir()
		writeFixture(t, filepath.Join(root, ".craft-agent", "s1.jsonl"), `{"model":"claude-sonnet-4","usage":{"input_tokens":10,"output_tokens":5}}`+"\n")
		writeFixture(t, filepath.Join(root, ".droid", "s2.jsonl"), `{"model":"claude-sonnet-4","usage":{"input_tokens":20,"output_tokens":5}}`+"\n")
		writeFixture(t, filepath.Join(root, ".omp", "s3.jsonl"), `{"model":"claude-sonnet-4","usage":{"input_tokens":30,"output_tokens":5}}`+"\n")
		st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
		if err != nil {
			t.Fatal(err)
		}
		ompRecs, _ := NewOMPAdapter().Collect(context.Background(), []string{root}, st.BeginCollection(protocol.ToolOMP, store.SharedRoots))
		craftRecs, _ := NewCraftAdapter().Collect(context.Background(), []string{root}, st.BeginCollection(protocol.ToolCraft, store.SharedRoots))
		droidRecs, _ := (&DroidAdapter{}).Collect(context.Background(), []string{root}, st.BeginCollection(protocol.ToolDroid, store.SharedRoots))
		if len(ompRecs) != 1 || ompRecs[0].InputTokens != 30 {
			t.Fatalf("OMP stole wrong file: %+v", ompRecs)
		}
		if len(craftRecs) != 1 || craftRecs[0].InputTokens != 10 {
			t.Fatalf("Craft missed its file: %+v", craftRecs)
		}
		if len(droidRecs) != 1 || droidRecs[0].InputTokens != 20 {
			t.Fatalf("Droid missed its file: %+v", droidRecs)
		}
	})

	t.Run("CodexThreadSettingsAndCodeFuseClaudeStreaming", func(t *testing.T) {
		dir := t.TempDir()
		codexFile := filepath.Join(dir, "rollout-ts.jsonl")
		writeFixture(t, codexFile, strings.Join([]string{
			`{"type":"session_meta","payload":{"id":"s-ts","thread_settings":{"model":"gpt-5.4"}}}`,
			`{"type":"event_msg","payload":{"info":{"last_token_usage":{"input_tokens":100,"output_tokens":10}}}}`,
		}, "\n")+"\n")
		crecs, err := (&CodexAdapter{}).Collect(context.Background(), []string{dir}, newMemStore())
		if err != nil || len(crecs) != 1 || crecs[0].Model != "gpt-5.4" {
			t.Fatalf("codex ThreadSettings model lost: recs=%+v err=%v", crecs, err)
		}

		cfDir := t.TempDir()
		cfFile := filepath.Join(cfDir, "stream.jsonl")
		writeFixture(t, cfFile, strings.Join([]string{
			`{"message":{"id":"cm1","model":"claude-sonnet-4","stop_reason":null,"usage":{"input_tokens":10,"output_tokens":2}}}`,
			`{"message":{"id":"cm1","model":"claude-sonnet-4","stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":25}}}`,
		}, "\n")+"\n")
		cfRecs, err := (&CodeFuseAdapter{}).Collect(context.Background(), []string{cfDir}, newMemStore())
		if err != nil || len(cfRecs) != 1 || cfRecs[0].OutputTokens != 25 {
			t.Fatalf("codefuse should keep final Claude frame only, got recs=%+v err=%v", cfRecs, err)
		}
	})

	t.Run("MiniMaxPerSessionAndKiroIDAndOpenClawTSAndCustomRules", func(t *testing.T) {
		mmDir := t.TempDir()
		writeFixture(t, filepath.Join(mmDir, "s1", "messages.jsonl"), `{"message_id":"m-dup","message":{"role":"assistant","model":"minimax-m1","usage":{"input":10,"output":2}}}`+"\n")
		writeFixture(t, filepath.Join(mmDir, "s2", "messages.jsonl"), `{"message_id":"m-dup","message":{"role":"assistant","model":"minimax-m1","usage":{"input":15,"output":3}}}`+"\n")
		mmRecs, err := (&MiniMaxCodeAdapter{}).Collect(context.Background(), []string{mmDir}, newMemStore())
		if err != nil || len(mmRecs) != 2 {
			t.Fatalf("minimax should dedup per session, got %d recs (%v)", len(mmRecs), err)
		}

		if got := formatKiroJSONLID(json.RawMessage(`1234567`)); got != "1234567" {
			t.Fatalf("kiro numeric ID formatted as %q, want 1234567", got)
		}
		if got := formatKiroJSONLID(json.RawMessage(`"  "`)); got != "" {
			t.Fatalf("kiro blank ID should be empty, got %q", got)
		}

		ocDir := t.TempDir()
		writeFixture(t, filepath.Join(ocDir, "s.jsonl"), `{"id":"oc1","timestamp":"2026-12-10T10:00:00Z","message":{"model":"claude-sonnet-4","timestamp":"","usage":{"input":5,"output":1}}}`+"\n")
		ocRecs, err := (&OpenClawAdapter{}).Collect(context.Background(), []string{ocDir}, newMemStore())
		if err != nil || len(ocRecs) != 1 || ocRecs[0].RecordedAt.Year() != 2026 {
			t.Fatalf("openclaw should fall back to outer timestamp, got recs=%+v err=%v", ocRecs, err)
		}

		crDir := t.TempDir()
		crFile := filepath.Join(crDir, "proj-a", "deep", "log.json")
		writeFixture(t, crFile, `[{"model":"m1","in":10,"out":2}]`)
		old := time.Now().Add(-5 * time.Second).Truncate(time.Second)
		_ = os.Chtimes(crFile, old, old)
		cr := NewCustomRulesAdapter([]config.CustomRule{{
			Name:   "mytool",
			Format: "json",
			Glob:   "proj-*/**/*.json",
			Fields: config.CustomRuleFields{Model: "model", InputTokens: "in", OutputTokens: "out"},
		}})
		crState := newMemStore()
		r1, err := cr.Collect(context.Background(), []string{crDir}, crState)
		if err != nil || len(r1) != 1 {
			t.Fatalf("custom_rules wildcard before ** failed: recs=%+v err=%v", r1, err)
		}
		writeFixture(t, crFile, `[{"model":"m1","in":10,"out":2},{"model":"m1","in":20,"out":4}]`)
		_ = os.Chtimes(crFile, old.Add(time.Second), old.Add(time.Second))
		r2, err := cr.Collect(context.Background(), []string{crDir}, crState)
		if err != nil || len(r2) != 1 || r2[0].InputTokens != 20 {
			t.Fatalf("custom_rules incremental array should emit only new item, got recs=%+v err=%v", r2, err)
		}
	})

	t.Run("AlmaVacuumWatermarkResetAndCatPawZeroCacheFallback", func(t *testing.T) {
		almaDir := t.TempDir()
		almaDB := filepath.Join(almaDir, "chat_threads.db")
		seedSQLite(t, almaDB, `
			CREATE TABLE usage_records (thread_id TEXT, model TEXT, input_tokens INTEGER, output_tokens INTEGER, cached_input_tokens INTEGER, cache_write_input_tokens INTEGER, timestamp TEXT);
			INSERT INTO usage_records VALUES ('t1', 'claude-sonnet-4', 50, 10, 0, 0, '2026-12-10T10:00:00Z');
		`)
		st := newMemStore()
		st.SetOffset("usage_records\x00"+almaDB, 999) // simulate watermark higher than rebuilt DB MAX(rowid)
		recs, err := (&AlmaAdapter{}).Collect(context.Background(), []string{almaDir}, st)
		if err != nil || len(recs) != 1 || recs[0].InputTokens != 50 {
			t.Fatalf("alma should reset watermark after DB rebuild, got recs=%+v err=%v", recs, err)
		}

		cpDir := t.TempDir()
		cpDB := filepath.Join(cpDir, "globalCache.sqlite")
		seedSQLite(t, cpDB, `
			CREATE TABLE t_ui_messages (message_id TEXT, conversation_id TEXT, create_time INTEGER, content TEXT);
			INSERT INTO t_ui_messages VALUES ('m1', 'c1', 1765360800000, '{"responseId":"r1","actualUseModelName":"gpt-4o","tokenUsage":{"prompt_tokens":100,"completion_tokens":10,"cache_read_tokens":0,"prompt_tokens_details":{"cached_tokens":40}}}');
		`)
		cpRecs, err := (&CatPawAdapter{}).Collect(context.Background(), []string{cpDir}, newMemStore())
		if err != nil || len(cpRecs) != 1 || cpRecs[0].CacheReadTokens != 40 || cpRecs[0].InputTokens != 60 {
			t.Fatalf("catpaw should fall back to cached_tokens when cache_read_tokens==0, got recs=%+v err=%v", cpRecs, err)
		}
	})
}

func TestScanJSONLIncrementalTracksFileFingerprints(t *testing.T) {
	scan := func(t *testing.T, path string, state OffsetStore) []string {
		t.Helper()
		var lines []string
		records := make([]protocol.UsageRecordDTO, 0)
		err := scanJSONLIncremental(context.Background(), path, state, &records, func(line []byte, _ int64) error {
			lines = append(lines, string(line))
			return nil
		})
		if err != nil {
			t.Fatalf("scanJSONLIncremental: %v", err)
		}
		return lines
	}

	newStore := func(t *testing.T) *store.Store {
		t.Helper()
		state, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
		if err != nil {
			t.Fatalf("store.Open: %v", err)
		}
		return state
	}

	t.Run("append reads only new lines", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "events.jsonl")
		initial := "{\"id\":\"one\"}\n"
		if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
			t.Fatal(err)
		}
		state := newStore(t)
		if got := scan(t, path, state); strings.Join(got, "\n") != `{"id":"one"}` {
			t.Fatalf("initial scan = %v", got)
		}
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString("{\"id\":\"two\"}\n"); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		got := scan(t, path, state)
		if len(got) != 1 || got[0] != `{"id":"two"}` {
			t.Fatalf("append scan = %v, want only new line", got)
		}
	})

	checkPrefix := func(t *testing.T, state interface {
		OffsetStore
		fileFingerprintStore
	}, path, prefix string) {
		t.Helper()
		want := fmt.Sprintf("%x", sha256.Sum256([]byte(prefix)))
		if got := state.GetOffset(path); got != int64(len(prefix)) {
			t.Errorf("offset = %d, want %d", got, len(prefix))
		}
		if got := state.GetFileFingerprint(path); got != want {
			t.Errorf("fingerprint does not match the %d consumed bytes", len(prefix))
		}
	}

	for _, change := range []string{"rename", "in-place rewrite"} {
		t.Run(change+" during scan survives restart", func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "events.jsonl")
			statePath := filepath.Join(t.TempDir(), "state.json")
			const first, second = "{\"id\":1}\n", "{\"id\":2}\n"
			writeFixture(t, path, first)
			st, err := store.Open(statePath)
			if err != nil {
				t.Fatal(err)
			}
			cp := st.BeginCollection(protocol.ToolCodex, store.ToolRoots)
			var records []protocol.UsageRecordDTO
			var lines []string
			err = scanJSONLIncremental(t.Context(), path, cp, &records, func(line []byte, _ int64) error {
				lines = append(lines, string(line))
				if change == "rename" {
					writeFixture(t, path+".new", second)
					return os.Rename(path+".new", path)
				}
				return os.WriteFile(path, []byte(second), 0o600)
			})
			if change == "rename" && runtime.GOOS == "windows" && os.IsPermission(err) {
				t.Skip("Windows denied replacing an open file")
			}
			if err != nil || len(lines) != 1 || lines[0] != `{"id":1}` {
				t.Fatalf("first scan = %v, err=%v", lines, err)
			}
			cp.Commit(records)
			if err := st.Save(); err != nil {
				t.Fatal(err)
			}
			st, err = store.Open(statePath)
			if err != nil {
				t.Fatal(err)
			}
			cp = st.BeginCollection(protocol.ToolCodex, store.ToolRoots)
			checkPrefix(t, cp, path, first)
			if got := scan(t, path, cp); len(got) != 1 || got[0] != `{"id":2}` {
				t.Fatalf("resumed scan = %v, want id 2", got)
			}
			checkPrefix(t, cp, path, second)
		})
	}

	t.Run("fingerprint excludes buffered lines after cancellation", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "events.jsonl")
		const first = " \t{\"id\":1}  \r\n"
		writeFixture(t, path, first+"{\"id\":2}\n")
		st := newStore(t)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var records []protocol.UsageRecordDTO
		if err := scanJSONLIncremental(ctx, path, st, &records, func([]byte, int64) error {
			cancel()
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		checkPrefix(t, st, path, first)
		if got := scan(t, path, st); len(got) != 1 || got[0] != `{"id":2}` {
			t.Fatalf("scan after cancellation = %v", got)
		}
	})

	t.Run("skipped bytes and incomplete tail across append and restart", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "events.jsonl")
		statePath := filepath.Join(t.TempDir(), "state.json")
		// Both single-buffer and multi-buffer oversized lines advance the cursor.
		prefix := " \r\n" + strings.Repeat("x", 128) + "\n" + strings.Repeat("y", 160<<10) + "\r\n" +
			"{\"skip\":true}\n  {\"id\":1}\t\r\n"
		const partial = "  {\"id\":"
		writeFixture(t, path, prefix+partial)
		check := func(wantLine, consumed string) {
			t.Helper()
			st, err := store.Open(statePath)
			if err != nil {
				t.Fatal(err)
			}
			cp := st.BeginCollection(protocol.ToolCodex, store.ToolRoots)
			var lines []string
			err = scanJSONLIncrementalFilteredWithLimit(t.Context(), path, cp, 64, func(line []byte) bool {
				return !strings.Contains(string(line), "skip")
			}, func(line []byte, _ int64) error {
				lines = append(lines, string(line))
				return nil
			})
			if err != nil || strings.Join(lines, ",") != wantLine {
				t.Fatalf("scan = %v, want %q, err=%v", lines, wantLine, err)
			}
			checkPrefix(t, cp, path, consumed)
			cp.Commit(nil)
			if err := st.Save(); err != nil {
				t.Fatal(err)
			}
		}
		check(`{"id":1}`, prefix)
		check("", prefix)
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, err = f.WriteString("2}")
		if closeErr := f.Close(); err != nil || closeErr != nil {
			t.Fatalf("append: %v, close: %v", err, closeErr)
		}
		check(`{"id":2}`, prefix+partial+"2}")
		check("", prefix+partial+"2}")
	})

	t.Run("equal length replacement is rescanned", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "events.jsonl")
		oldContent := "{\"id\":\"old-a\"}\n{\"id\":\"old-b\"}\n"
		newContent := "{\"id\":\"new-a\"}\n{\"id\":\"new-b\"}\n"
		if len(oldContent) != len(newContent) {
			t.Fatal("replacement fixtures must have equal length")
		}
		if err := os.WriteFile(path, []byte(oldContent), 0o600); err != nil {
			t.Fatal(err)
		}
		state := newStore(t)
		if got := scan(t, path, state); len(got) != 2 {
			t.Fatalf("initial scan = %v, want 2 lines", got)
		}
		if err := os.WriteFile(path, []byte(newContent), 0o600); err != nil {
			t.Fatal(err)
		}
		got := scan(t, path, state)
		if len(got) != 2 || got[0] != `{"id":"new-a"}` || got[1] != `{"id":"new-b"}` {
			t.Fatalf("replacement scan = %v, want both new lines", got)
		}
	})

	t.Run("shorter rewrite starts from zero", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "events.jsonl")
		oldContent := "{\"id\":\"long-a\"}\n{\"id\":\"long-b\"}\n"
		newContent := "{\"id\":\"short\"}\n"
		if err := os.WriteFile(path, []byte(oldContent), 0o600); err != nil {
			t.Fatal(err)
		}
		state := newStore(t)
		if got := scan(t, path, state); len(got) != 2 {
			t.Fatalf("initial scan = %v, want 2 lines", got)
		}
		if err := os.WriteFile(path, []byte(newContent), 0o600); err != nil {
			t.Fatal(err)
		}
		got := scan(t, path, state)
		if len(got) != 1 || got[0] != `{"id":"short"}` {
			t.Fatalf("shorter rewrite scan = %v, want one new line", got)
		}
	})

	t.Run("longer replacement is detected after restart", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "events.jsonl")
		statePath := filepath.Join(dir, "state.json")
		oldContent := "{\"id\":\"old\"}\n"
		newContent := "{\"id\":\"new-a\"}\n{\"id\":\"new-b\"}\n"
		if len(newContent) <= len(oldContent) {
			t.Fatal("replacement fixture must be longer than the old offset")
		}
		if err := os.WriteFile(path, []byte(oldContent), 0o600); err != nil {
			t.Fatal(err)
		}

		state, err := store.Open(statePath)
		if err != nil {
			t.Fatal(err)
		}
		checkpoint := state.BeginCollection("codex", store.ToolRoots)
		initialRecords := make([]protocol.UsageRecordDTO, 0)
		if err := scanJSONLIncremental(context.Background(), path, checkpoint, &initialRecords, func([]byte, int64) error { return nil }); err != nil {
			t.Fatalf("initial scan: %v", err)
		}
		checkpoint.Commit(initialRecords)
		if err := state.Save(); err != nil {
			t.Fatalf("save state: %v", err)
		}

		if err := os.WriteFile(path, []byte(newContent), 0o600); err != nil {
			t.Fatal(err)
		}
		restarted, err := store.Open(statePath)
		if err != nil {
			t.Fatal(err)
		}
		var lines []string
		restartedRecords := make([]protocol.UsageRecordDTO, 0)
		restartedCheckpoint := restarted.BeginCollection("codex", store.ToolRoots)
		if err := scanJSONLIncremental(context.Background(), path, restartedCheckpoint, &restartedRecords, func(line []byte, _ int64) error {
			lines = append(lines, string(line))
			return nil
		}); err != nil {
			t.Fatalf("restarted scan: %v", err)
		}
		if len(lines) != 2 || lines[0] != `{"id":"new-a"}` || lines[1] != `{"id":"new-b"}` {
			t.Fatalf("restarted replacement scan = %v, want both new lines", lines)
		}
	})
}

func TestCustomRulesValidation(t *testing.T) {
	for _, tc := range []struct {
		label, name, glob, format, model, input string
	}{
		{"empty name", " ", "*.jsonl", "", "model", "in"},
		{"uppercase", "MyTool", "*.jsonl", "", "model", "in"},
		{"leading dash", "-tool", "*.jsonl", "", "model", "in"},
		{"invalid separator", "my/tool", "*.jsonl", "", "model", "in"},
		{"long name", strings.Repeat("a", protocol.MaxToolLen+1), "*.jsonl", "", "model", "in"},
		{"reserved", " " + protocol.ToolCodex + " ", "*.jsonl", "", "model", "in"},
		{"empty glob", "demo", " ", "", "model", "in"},
		{"bad glob", "demo", "logs/**/[", "", "model", "in"},
		{"bad suffix", "demo", "file*[", "", "model", "in"},
		{"parent directory", "demo", "../*.jsonl", "", "model", "in"},
		{"unsupported format", "demo", "*.jsonl", "csv", "model", "in"},
		{"missing model", "demo", "*.jsonl", "", "", "in"},
		{"empty segment", "demo", "*.jsonl", "", "meta..model", "in"},
		{"blank segment", "demo", "*.jsonl", "", "model", "usage. .in"},
		{"long field", "demo", "*.jsonl", "", "model", strings.Repeat("x", maxCustomRuleFieldPathBytes+1)},
		{"deep field", "demo", "*.jsonl", "", "model", strings.Repeat("a.", maxCustomRuleFieldPathDepth) + "in"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			data := fmt.Sprintf(`[{"name":%q,"glob":%q,"format":%q,"fields":{"model":%q,"input_tokens":%q}}]`,
				tc.name, tc.glob, tc.format, tc.model, tc.input)
			if _, err := ParseCustomRules([]byte(data)); err == nil {
				t.Fatal("invalid rule accepted")
			}
		})
	}

	rule := config.CustomRule{Name: " demo_2 ", Glob: " *.jsonl ", Fields: config.CustomRuleFields{Model: "model", InputTokens: "in"}}
	duplicate := rule
	duplicate.Name, duplicate.Glob = "demo_2", "*.json"
	rules := []config.CustomRule{rule, duplicate}
	for _, adapter := range DefaultAdapters() {
		reserved := rule
		reserved.Name = adapter.Name()
		rules = append(rules, reserved)
	}
	for _, name := range []string{protocol.ToolRooCode, protocol.ToolCustom, protocol.ToolHook, protocol.ToolOTLP} {
		reserved := rule
		reserved.Name = name
		rules = append(rules, reserved)
	}
	got := NewCustomRulesAdapter(rules).Rules
	if len(got) != 1 || got[0].Name != "demo_2" || got[0].Glob != "*.jsonl" || got[0].Format != "jsonl" {
		t.Fatal("constructor must keep only the first normalized non-reserved rule")
	}
	if _, err := ParseCustomRules([]byte(`custom_rules:
  - {name: " demo_2 ", glob: "*.jsonl", fields: {model: model}}
  - {name: demo_2, glob: "*.json", fields: {model: model}}`)); err == nil {
		t.Fatal("duplicate normalized names accepted")
	}
}

func TestCustomRulesLimits(t *testing.T) {
	var rules []string
	for i := 0; i < maxCustomRules; i++ {
		rules = append(rules, fmt.Sprintf(`{"name":"demo%d","glob":"*.jsonl","fields":{"model":"model","input_tokens":"in"}}`, i))
	}
	data := "[" + strings.Join(rules, ",") + "]"
	data += strings.Repeat(" ", maxCustomRulesFileBytes-len(data))
	if parsed, err := ParseCustomRules([]byte(data)); err != nil || len(parsed) != maxCustomRules {
		t.Fatalf("rule or file limit rejected at boundary: count=%d err=%v", len(parsed), err)
	}
	if _, err := ParseCustomRules([]byte(data + " ")); err == nil {
		t.Fatal("oversized rules file accepted")
	}
	rules = append(rules, `{"name":"extra","glob":"*.jsonl","fields":{"model":"model","input_tokens":"in"}}`)
	if _, err := ParseCustomRules([]byte("[" + strings.Join(rules, ",") + "]")); err == nil {
		t.Fatal("too many rules accepted")
	}
}

func TestCustomRulesCollection(t *testing.T) {
	for _, format := range []string{"jsonl", "json"} {
		t.Run(format, func(t *testing.T) {
			dir := t.TempDir()
			data := fmt.Sprintf(`custom_rules:
  - name: " local-ai "
    glob: "events.%s"
    format: " %s "
    fields:
      model: meta.model
      input_tokens: usage.in
      output_tokens: usage.out
      cache_read_tokens: usage.read
      cache_write_tokens: usage.write
      session_id: meta.session
      project_path: meta.project
      timestamp: ts`, format, strings.ToUpper(format))
			rules, err := ParseCustomRules([]byte(data))
			if err != nil {
				t.Fatal(err)
			}
			rows := []string{
				`{"meta":{"model":"demo"},"usage":{"in":-1,"out":1.5}}`,
				`{"meta":{"model":"demo"},"usage":{"in":1.00000000000000001}}`,
				`{"meta":{"model":"demo"},"usage":{"in":true,"write":"9223372036854775808"}}`,
				`{"meta":{"model":"demo"},"usage":{"in":0}}`,
				fmt.Sprintf(`{"meta":{"model":"demo"},"usage":{"in":-1,"out":1,"read":%d,"write":"bad"}}`, protocol.MaxTokenCount+1),
				fmt.Sprintf(`{"meta":{"model":"demo","session":"run-a","project":"project-a"},"usage":{"in":%d,"out":"12","read":3},"ts":"2026-01-02T03:04:05Z"}`, protocol.MaxTokenCount),
			}
			content := strings.Join(rows, "\n") + "\n"
			if format == "json" {
				content = "[" + strings.Join(rows, ",") + "]"
			}
			path := filepath.Join(dir, "events."+format)
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			roots := []string{dir}
			reserved := rules[0]
			reserved.Name = protocol.ToolCodex
			direct := &CustomRulesAdapter{Rules: []config.CustomRule{reserved}}
			if direct.Detect(roots).Detected {
				t.Fatal("directly supplied reserved rule detected a file")
			}
			if got, err := direct.Collect(context.Background(), roots, newMemStore()); err != nil || len(got) != 0 {
				t.Fatal("directly supplied reserved rule was not skipped")
			}
			adapter := NewCustomRulesAdapter(rules)
			state := newMemStore()
			records, err := adapter.Collect(context.Background(), roots, state)
			if err != nil || len(records) != 2 {
				t.Fatalf("expected two records with usable counters, count=%d err=%v", len(records), err)
			}
			mixed := records[0]
			if mixed.InputTokens != 0 || mixed.OutputTokens != 1 || mixed.CacheReadTokens != protocol.MaxTokenCount || mixed.CacheWriteTokens != 0 {
				t.Fatal("invalid counters must not discard valid counters in the same record")
			}
			rec := records[1]
			if rec.Tool != "local-ai" || rec.Model != "demo" || rec.InputTokens != protocol.MaxTokenCount ||
				rec.OutputTokens != 12 || rec.CacheReadTokens != 3 || rec.CacheWriteTokens != 0 ||
				!rec.RecordedAt.Equal(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)) {
				t.Fatal("incorrect declarative field mapping")
			}
			if rec.SessionHash != protocol.HashOneWay("run-a") || rec.ProjectHash != protocol.HashOneWay("project-a") {
				t.Fatal("session and project must be hashed")
			}
			if err := protocol.ValidateUsageRecord(rec); err != nil {
				t.Fatal(err)
			}
			if again, err := adapter.Collect(context.Background(), roots, state); err != nil || len(again) != 0 {
				t.Fatalf("unchanged input was re-emitted, count=%d err=%v", len(again), err)
			}
			if after, err := os.ReadFile(path); err != nil || string(after) != content {
				t.Fatal("collection changed the input file")
			}
		})
	}
}

// Remove the second file after globbing, without depending on user permissions or timing.
type disappearingJSONL struct {
	*store.Checkpoint
	path string
}

func (s disappearingJSONL) GetOffset(path string) int64 {
	if path == s.path {
		_ = os.Remove(path)
	}
	return s.Checkpoint.GetOffset(path)
}

func TestCustomRulesCheckpointRetry(t *testing.T) {
	fields := config.CustomRuleFields{Model: "model", InputTokens: "in"}
	rules := []config.CustomRule{
		{Name: "array-log", Glob: "events.json", Format: "json", Fields: fields},
		{Name: "line-log", Glob: "events.jsonl", Format: "jsonl", Fields: fields},
	}
	for _, scenario := range []string{"read error", "cached signature", "restart before retry", "discard checkpoint", "failed save"} {
		t.Run(scenario, func(t *testing.T) {
			dir := t.TempDir()
			array, line := filepath.Join(dir, "events.json"), filepath.Join(dir, "events.jsonl")
			const row = `{"model":"fixture","in":52}` + "\n"
			writeFixture(t, array, `[{"model":"fixture","in":31}]`)
			writeFixture(t, line, row)
			if scenario == "cached signature" {
				old := time.Now().Add(-time.Hour)
				if err := os.Chtimes(array, old, old); err != nil {
					t.Fatal(err)
				}
			}
			statePath := filepath.Join(t.TempDir(), "state.json")
			var st *store.Store
			var a *CustomRulesAdapter
			restart := func() {
				t.Helper()
				var err error
				st, err = store.Open(statePath)
				if err != nil {
					t.Fatal(err)
				}
				a = NewCustomRulesAdapter(rules)
			}
			restart()
			next := func() *store.Checkpoint { return st.BeginCollection(a.Name(), store.ToolRoots) }
			collect := func() {
				t.Helper()
				cp := next()
				recs, err := a.Collect(t.Context(), []string{dir}, cp)
				if err != nil {
					t.Fatal(err)
				}
				cp.Commit(recs)
			}
			var originalOffset int64
			if scenario == "failed save" {
				// Simulate an upgrade from an offset-only array checkpoint.
				originalOffset = int64(len(`[{"model":"fixture","in":31}]`))
				cp := next()
				cp.SetOffset(array, originalOffset)
				cp.Commit(nil)
			}
			checkQueue := func() {
				t.Helper()
				batch := st.PeekBatch(10)
				assertNoSecretLeak(t, batch)
				if len(batch) != 2 || batch[0].InputTokens != 31 || batch[1].InputTokens != 52 || batch[0].DedupKey == batch[1].DedupKey {
					t.Errorf("want exactly 31 + 52, queued %+v", batch)
				} else if originalOffset > 0 && batch[0].DedupKey != protocol.MakeDedupKey(st.DeviceID(), "array-log", "events", "idx-0") {
					t.Error("failed migration changed the legacy upload key")
				}
			}
			if err := st.Save(); err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "failed save":
				collect()
				if err := os.Rename(statePath, statePath+".prev"); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(statePath, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := st.Save(); err == nil || !st.Dirty() {
					t.Fatal("a failed save must leave the queued snapshot pending")
				}
				collect()
				checkQueue()
				if err := os.Remove(statePath); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(statePath+".prev", statePath); err != nil {
					t.Fatal(err)
				}
				restart()
			case "discard checkpoint":
				if recs, err := a.Collect(t.Context(), []string{dir}, next()); err != nil || len(recs) != 2 {
					t.Fatalf("uncommitted collection: count=%d err=%v", len(recs), err)
				}
			default:
				recs, err := a.Collect(t.Context(), []string{dir}, disappearingJSONL{next(), line})
				if !errors.Is(err, os.ErrNotExist) || len(recs) != 1 || recs[0].InputTokens != 31 {
					t.Fatalf("expected partial read and missing file, count=%d err=%v", len(recs), err)
				}
				writeFixture(t, line, row)
				if scenario == "restart before retry" {
					restart()
				}
			}
			if st.QueueLen() != 0 || next().GetOffset(array) != originalOffset || next().GetOffset(line) != 0 || next().GetFileFingerprint(array) != "" {
				t.Fatal("uncommitted collection advanced state")
			}
			collect()
			collect()
			checkQueue()
			if err := st.Save(); err != nil {
				t.Fatal(err)
			}
			restart()
			collect()
			checkQueue()
		})
	}
}

func TestCustomJSONArrayCheckpoints(t *testing.T) {
	const first = `{"in":31,"model":"fixture"}`
	const second = `{"in":52,"model":"fixture"}`
	const ignored = `{"in":31,"model":"fixture","extra":"SECRET_PROMPT_DO_NOT_LEAK"}`
	const withID = `{"id":"stable","in":31,"model":"fixture","session":"session-a"}`
	rules := []config.CustomRule{{
		Name: "local-array", Glob: "events.json", Format: "json",
		Fields: config.CustomRuleFields{Model: "model", InputTokens: "in", MessageID: "id", SessionID: "session"},
	}}
	for _, scenario := range []string{"occurrences", "stable ID", "v1", "offset only", "offset with append"} {
		t.Run(scenario, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "events.json")
			statePath := filepath.Join(t.TempDir(), "state.json")
			var st *store.Store
			var a *CustomRulesAdapter
			restart := func() {
				t.Helper()
				if st != nil {
					if err := st.Save(); err != nil {
						t.Fatal(err)
					}
				}
				var err error
				st, err = store.Open(statePath)
				if err != nil {
					t.Fatal(err)
				}
				a = NewCustomRulesAdapter(rules)
			}
			restart()
			next := func() *store.Checkpoint { return st.BeginCollection(protocol.ToolCustom, store.ToolRoots) }
			collect := func(commit bool, rows []string, want ...int64) []protocol.UsageRecordDTO {
				t.Helper()
				writeFixture(t, path, "["+strings.Join(rows, ",")+"]")
				cp := next()
				recs, err := a.Collect(t.Context(), []string{dir}, cp)
				if err != nil || len(recs) != len(want) {
					t.Fatalf("got %d records, want %v, err=%v", len(recs), want, err)
				}
				assertNoSecretLeak(t, recs)
				for i, n := range want {
					if recs[i].InputTokens != n {
						t.Fatalf("record %d: got %d, want %d", i, recs[i].InputTokens, n)
					}
				}
				if commit {
					cp.Commit(recs)
				}
				return recs
			}
			oldKey := func(i int) string {
				return protocol.MakeDedupKey(st.DeviceID(), rules[0].Name, "events", fmt.Sprintf("idx-%d", i))
			}
			switch scenario {
			case "occurrences":
				initial := collect(true, []string{first, first}, 31, 31)
				if initial[0].DedupKey == initial[1].DedupKey || initial[0].DedupKey == oldKey(0) {
					t.Fatal("fresh array must distinguish repeated usage independently of array position")
				}
				restart()
				collect(true, []string{ignored, first})
				added := collect(true, []string{second, first, first, first}, 52, 31)
				if added[1].DedupKey == initial[0].DedupKey || added[1].DedupKey == initial[1].DedupKey {
					t.Fatal("third occurrence reused a key")
				}
				restart()
				collect(true, []string{first, second})
				collect(true, []string{first, first, second, first})
				// Replaying the same rows from scratch must give the same keys after reordering.
				a = NewCustomRulesAdapter(rules)
				fresh := newMemStore()
				fresh.deviceID = st.DeviceID()
				replay, err := a.Collect(t.Context(), []string{dir}, fresh)
				if err != nil || len(replay) != 4 {
					t.Fatalf("replayed %d records, err=%v", len(replay), err)
				}
				for i, rec := range []protocol.UsageRecordDTO{initial[0], initial[1], added[0], added[1]} {
					if replay[i].DedupKey != rec.DedupKey {
						t.Fatalf("reordered replay changed usage key %d", i)
					}
				}
			case "stable ID":
				got := collect(true, []string{withID, withID}, 31)
				if got[0].DedupKey != protocol.MakeDedupKey(st.DeviceID(), rules[0].Name, "session-a", "stable") {
					t.Fatal("explicit ID changed")
				}
				restart()
				collect(true, []string{strings.ReplaceAll(withID, "31", "52"), strings.ReplaceAll(withID, "session-a", "session-b")}, 31)
			case "v1":
				cp := next()
				cp.SetOffset(path, int64(len(first)+len(withID)+3))
				cp.SetFileFingerprint(path, "v1:body:"+protocol.HashOneWay(first)+",id:"+protocol.HashOneWay("session-a\x00stable"))
				cp.Commit(nil)
				restart()
				rows := []string{second, withID, first}
				for _, commit := range []bool{false, true} {
					got := collect(commit, rows, 52)
					if got[0].DedupKey == oldKey(0) {
						t.Error("new usage collided with an already uploaded v1 index")
					}
				}
				restart()
				collect(true, []string{withID, ignored, second})
				collect(true, []string{first, first, second, withID}, 31)
			default:
				cp := next()
				cp.SetOffset(path, int64(len(first)+2))
				cp.Commit(nil)
				restart()
				rows, want := []string{first}, []int64{31}
				if scenario == "offset with append" {
					rows, want = append(rows, second), append(want, 52)
				}
				for i := range 3 {
					if i == 2 {
						restart()
					}
					if next().GetFileFingerprint(path) != "" || st.QueueLen() != 0 {
						t.Fatal("migration published before commit")
					}
					for j, rec := range collect(i == 2, rows, want...) {
						if rec.DedupKey != oldKey(j) {
							t.Fatal("migration lost the legacy upload identity")
						}
					}
				}
				restart()
				collect(true, rows)
				if scenario == "offset only" {
					if added := collect(true, []string{second, first}, 52); added[0].DedupKey == oldKey(0) {
						t.Error("post-migration insertion reused an index")
					}
				}
				restart()
				collect(true, []string{first, second})
				if st.QueueLen() != 2 || next().GetFileFingerprint(path) == "" {
					t.Fatal("migration did not persist the two records and their checkpoint together")
				}
			}
		})
	}
}

func TestCustomJSONArrayV1PartialMigration(t *testing.T) {
	const a = `{"extra":"a","in":31,"model":"fixture"}`
	const b = `{"extra":"b","in":31,"model":"fixture"}`
	rules := []config.CustomRule{{
		Name: "local-array", Glob: "events.json", Format: "json",
		Fields: config.CustomRuleFields{Model: "model", InputTokens: "in"},
	}}
	dir := t.TempDir()
	path := filepath.Join(dir, "events.json")
	statePath := filepath.Join(t.TempDir(), "state.json")
	open := func() *store.Store {
		t.Helper()
		st, err := store.Open(statePath)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	st := open()
	cp := st.BeginCollection(protocol.ToolCustom, store.ToolRoots)
	cp.SetOffset(path, int64(len(a)+len(b)+3))
	cp.SetFileFingerprint(path, "v1:body:"+protocol.HashOneWay(a)+",body:"+protocol.HashOneWay(b))
	cp.Commit(nil)
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}

	// Each old body was sent once, but both map to the same usage metadata.
	collect := func(commit bool, rows ...string) []protocol.UsageRecordDTO {
		t.Helper()
		writeFixture(t, path, "["+strings.Join(rows, ",")+"]")
		st := open()
		cp := st.BeginCollection(protocol.ToolCustom, store.ToolRoots)
		recs, err := NewCustomRulesAdapter(rules).Collect(t.Context(), []string{dir}, cp)
		if err != nil {
			t.Fatal(err)
		}
		assertNoSecretLeak(t, recs)
		if commit {
			cp.Commit(recs)
		}
		if err := st.Save(); err != nil {
			t.Fatal(err)
		}
		return recs
	}
	// A discarded attempt with an extra occurrence at the front must choose the
	// same new key as a retry with that occurrence at the end.
	const extra = `{"in":31,"model":"fixture"}`
	attempt := collect(false, extra, a, b)
	var counts [4]int
	for i, rows := range [][]string{{b}, {a, b}, {b, a}, {a, b, a}} {
		counts[i] = len(collect(true, rows...))
	}
	if counts != [4]int{0, 0, 0, 1} {
		t.Errorf("new records across restarts = %v, want [0 0 0 1]", counts)
	}
	batch := open().PeekBatch(10)
	if len(attempt) != 1 || len(batch) != 1 || batch[0].InputTokens != 31 || batch[0].DedupKey != attempt[0].DedupKey {
		t.Fatal("expected one stable third occurrence across the discarded attempt and retry")
	}
}

func TestCustomAdapterRegressionCoverage(t *testing.T) {
	t.Run("fingerprint detects equal length replacement after prefix", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "events.jsonl")
		oldContent := strings.Repeat("a", fileFingerprintBytes+128) + "\n"
		newContent := oldContent[:fileFingerprintBytes] + strings.Repeat("b", 128) + "\n"
		if len(oldContent) != len(newContent) || oldContent[:fileFingerprintBytes] != newContent[:fileFingerprintBytes] {
			t.Fatal("fingerprint fixtures must preserve the prefix and length")
		}
		if err := os.WriteFile(path, []byte(oldContent), 0o600); err != nil {
			t.Fatal(err)
		}
		state, err := store.Open(filepath.Join(dir, "state.json"))
		if err != nil {
			t.Fatal(err)
		}
		scan := func() []string {
			var lines []string
			var records []protocol.UsageRecordDTO
			err := scanJSONLIncremental(context.Background(), path, state, &records, func(line []byte, _ int64) error {
				lines = append(lines, string(line))
				return nil
			})
			if err != nil {
				t.Fatalf("scanJSONLIncremental: %v", err)
			}
			return lines
		}
		if got := scan(); len(got) != 1 || got[0] != strings.TrimSuffix(oldContent, "\n") {
			t.Fatalf("initial scan returned %d lines", len(got))
		}
		if err := os.WriteFile(path, []byte(newContent), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := scan(); len(got) != 1 || got[0] != strings.TrimSuffix(newContent, "\n") {
			t.Fatalf("tail replacement scan returned %d lines", len(got))
		}
	})

	t.Run("fingerprint failure does not produce a false fast path", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "missing.jsonl")
		st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
		if err != nil {
			t.Fatal(err)
		}
		st.SetOffset(path, 1)
		if _, err := openJSONLScan(path, st); err == nil {
			t.Fatal("missing file fingerprint unexpectedly succeeded")
		}
	})

	t.Run("JSONL scan errors reach Collect", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "events.jsonl")
		if err := os.WriteFile(path, []byte(`{"model":"model-a","input":1}`+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		state := &removingOffsetStore{memOffsetStore: newMemStore(), removePath: path}
		adapter := NewCustomRulesAdapter([]config.CustomRule{{
			Name: "local-ai", Glob: "*.jsonl", Format: "jsonl",
			Fields: config.CustomRuleFields{Model: "model", InputTokens: "input"},
		}})
		if _, err := adapter.Collect(context.Background(), []string{dir}, state); err == nil {
			t.Fatal("Collect swallowed the JSONL scan error")
		} else if !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("Collect error = %v, want missing-file cause", err)
		}
	})

	t.Run("JSON array deduplicates replacement and reorder by message ID", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "events.json")
		adapter := NewCustomRulesAdapter([]config.CustomRule{{
			Name: "local-ai", Glob: "*.json", Format: "json",
			Fields: config.CustomRuleFields{Model: "model", InputTokens: "input", MessageID: "id"},
		}})
		state := newMemStore()
		write := func(content string) {
			t.Helper()
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		write(`[{"id":"a","model":"model-a","input":1},{"id":"b","model":"model-b","input":2}]`)
		first, err := adapter.Collect(context.Background(), []string{dir}, state)
		if err != nil || len(first) != 2 {
			t.Fatalf("initial JSON array collection = %d records, err=%v", len(first), err)
		}
		write(`[{"id":"c","model":"model-c","input":3},{"id":"b","model":"model-b","input":2}]`)
		replacement, err := adapter.Collect(context.Background(), []string{dir}, state)
		if err != nil || len(replacement) != 1 || replacement[0].Model != "model-c" {
			t.Fatalf("equal replacement collection = %#v, err=%v", replacement, err)
		}
		write(`[{"id":"b","model":"model-b","input":2},{"id":"c","model":"model-c","input":3}]`)
		reordered, err := adapter.Collect(context.Background(), []string{dir}, state)
		if err != nil || len(reordered) != 0 {
			t.Fatalf("reordered collection = %#v, err=%v", reordered, err)
		}
	})

	t.Run("JSON array content fingerprint survives restart", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "events.json")
		if err := os.WriteFile(path, []byte(`[{"model":"model-a","input":1},{"model":"model-b","input":2}]`), 0o600); err != nil {
			t.Fatal(err)
		}
		rules := []config.CustomRule{{
			Name: "local-ai", Glob: "*.json", Format: "json",
			Fields: config.CustomRuleFields{Model: "model", InputTokens: "input"},
		}}
		statePath := filepath.Join(dir, "state.json")
		state, err := store.Open(statePath)
		if err != nil {
			t.Fatal(err)
		}
		firstCheckpoint := state.BeginCollection(protocol.ToolCustom, store.ToolRoots)
		first, err := NewCustomRulesAdapter(rules).Collect(context.Background(), []string{dir}, firstCheckpoint)
		if err != nil || len(first) != 2 {
			t.Fatalf("initial restart fixture collection = %d records, err=%v", len(first), err)
		}
		firstCheckpoint.Commit(first)
		if err := state.Save(); err != nil {
			t.Fatal(err)
		}
		restarted, err := store.Open(statePath)
		if err != nil {
			t.Fatal(err)
		}
		second, err := NewCustomRulesAdapter(rules).Collect(context.Background(), []string{dir}, restarted.BeginCollection(protocol.ToolCustom, store.ToolRoots))
		if err != nil || len(second) != 0 {
			t.Fatalf("restarted JSON array collection = %#v, err=%v", second, err)
		}
	})
}

type removingOffsetStore struct {
	*memOffsetStore
	removePath string
	removed    bool
}

func (s *removingOffsetStore) GetOffset(path string) int64 {
	if path == s.removePath && !s.removed {
		s.removed = true
		_ = os.Remove(path)
	}
	return s.memOffsetStore.GetOffset(path)
}
