package adapters

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TJRedwolf/tokenpulse/agent/config"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/klauspost/compress/zstd"
	_ "modernc.org/sqlite"
)

type memOffsetStore struct {
	deviceID string
	offsets  map[string]int64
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
		recs[0].InputTokens != 200 || recs[0].CacheReadTokens != 80 || recs[0].OutputTokens != 60 {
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
	if recs[0].Model != "gemini-2.5-pro" || recs[0].InputTokens != 500 || recs[0].CacheReadTokens != 100 {
		t.Fatalf("unexpected first gemini record: %+v", recs[0])
	}
	if recs[1].Model != "gemini-2.5-flash" || recs[1].InputTokens != 50 || recs[1].OutputTokens != 25 {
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

	writeFixture(t, clineUI, `[
		{"ts":1733054400000,"type":"say","say":"text","text":"SECRET_PROMPT_DO_NOT_LEAK"},
		{"ts":1733054405000,"type":"say","say":"api_req_started","text":"{\"model\":\"claude-sonnet-4\",\"tokensIn\":400,\"tokensOut\":110,\"cacheReads\":25,\"cacheWrites\":10}"}
	]`)
	writeFixture(t, rooMeta, `{
		"model_usage": [
			{"model_id":"deepseek-r1","total_tokens_in":800,"total_tokens_out":220,"total_cache_reads":50,"total_cache_writes":0}
		]
	}`)

	adapter := &ClineAdapter{}
	st := newMemStore()
	recs, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil {
		t.Fatalf("Collect failed: %v", err)
	}
	if len(recs) != 2 {
		t.Fatalf("expected 2 cline/roo records, got %d", len(recs))
	}
	assertNoSecretLeak(t, recs)

	var foundCline, foundRoo bool
	for _, r := range recs {
		if r.Tool == protocol.ToolCline && r.Model == "claude-sonnet-4" && r.InputTokens == 400 {
			foundCline = true
		}
		if r.Tool == protocol.ToolRooCode && r.Model == "deepseek-r1" && r.InputTokens == 800 {
			foundRoo = true
		}
	}
	if !foundCline || !foundRoo {
		t.Fatalf("missing expected cline or roo-code record: %+v", recs)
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
		recs[0].InputTokens != 1314 || recs[0].OutputTokens != 30 || recs[0].CacheReadTokens != 256 || recs[0].CacheWriteTokens != 10 {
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

	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	compressed := enc.EncodeAll([]byte(payload), nil)
	_ = enc.Close()

	if err := os.WriteFile(zstPath, compressed, 0o644); err != nil {
		t.Fatal(err)
	}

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
		recs[0].InputTokens != 5000 || recs[0].CacheReadTokens != 3200 || recs[0].OutputTokens != 450 {
		t.Fatalf("unexpected codex zstd record: %+v", recs[0])
	}

	// Second run on unchanged archive should skip and return 0 records.
	recs2, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil || len(recs2) != 0 {
		t.Fatalf("expected 0 records on second run, got %d (err=%v)", len(recs2), err)
	}
}

func TestCCSwitchAdapterAndPrivacy(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "cc-switch.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	_, err = db.Exec(`CREATE TABLE proxy_request_logs (
		request_id TEXT PRIMARY KEY,
		provider_id TEXT NOT NULL,
		app_type TEXT NOT NULL,
		model TEXT NOT NULL,
		input_tokens INTEGER NOT NULL DEFAULT 0,
		output_tokens INTEGER NOT NULL DEFAULT 0,
		cache_read_tokens INTEGER NOT NULL DEFAULT 0,
		cache_creation_tokens INTEGER NOT NULL DEFAULT 0,
		total_cost_usd TEXT NOT NULL DEFAULT '0',
		error_message TEXT,
		session_id TEXT,
		created_at INTEGER NOT NULL
	);`)
	if err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO proxy_request_logs VALUES ('req-1','p1','claude','claude-sonnet-4-5',1000,250,4000,300,'0.1234','SECRET_PROMPT_DO_NOT_LEAK','sess-cc-1',1789728100)`); err != nil {
		t.Fatalf("insert 1: %v", err)
	}
	_ = db.Close()

	adapter := &CCSwitchAdapter{}
	det := adapter.Detect([]string{dir})
	if !det.Detected || !det.Readable || det.FileCount != 1 {
		t.Fatalf("expected cc-switch.db detected, got %+v", det)
	}

	st := newMemStore()
	recs, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil {
		t.Fatalf("Collect failed: %v", err)
	}
	if len(recs) != 1 {
		t.Fatalf("expected 1 cc-switch record, got %d", len(recs))
	}
	assertNoSecretLeak(t, recs)
	if recs[0].Tool != protocol.ToolCCSwitch || recs[0].Model != "claude-sonnet-4-5" ||
		recs[0].InputTokens != 1000 || recs[0].OutputTokens != 250 ||
		recs[0].CacheReadTokens != 4000 || recs[0].CacheWriteTokens != 300 {
		t.Fatalf("unexpected cc-switch record: %+v", recs[0])
	}
	if recs[0].CostUSD == nil || *recs[0].CostUSD < 0.12 {
		t.Fatalf("expected cost 0.1234, got %v", recs[0].CostUSD)
	}

	// Second run with no new created_at rows should yield 0 records.
	recs2, err := adapter.Collect(context.Background(), []string{dir}, st)
	if err != nil || len(recs2) != 0 {
		t.Fatalf("expected 0 incremental records, got %d (err=%v)", len(recs2), err)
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

func TestHermesStateDBIncrementalSkip(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "state.db")

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if _, err := db.Exec(`CREATE TABLE sessions (
		id TEXT PRIMARY KEY,
		model TEXT,
		input_tokens INTEGER,
		output_tokens INTEGER,
		started_at INTEGER
	)`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO sessions (id, model, input_tokens, output_tokens, started_at) VALUES ('s1', 'gpt-4o', 100, 50, 1700000000)`); err != nil {
		t.Fatalf("insert session: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}

	adapter := &HermesAdapter{}
	state := newMemStore()

	recs1, err := adapter.Collect(context.Background(), []string{dir}, state)
	if err != nil {
		t.Fatalf("first Collect error: %v", err)
	}
	if len(recs1) != 1 {
		t.Fatalf("expected 1 record on first collect, got %d", len(recs1))
	}

	recs2, err := adapter.Collect(context.Background(), []string{dir}, state)
	if err != nil {
		t.Fatalf("second Collect error: %v", err)
	}
	if len(recs2) != 0 {
		t.Fatalf("expected 0 records on unchanged second collect, got %d", len(recs2))
	}
}
