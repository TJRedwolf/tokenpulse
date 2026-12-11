package receiver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/TJRedwolf/tokenpulse/agent/store"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

func TestHookEndpointAndPrivacy(t *testing.T) {
	var got []protocol.UsageRecordDTO
	recv := New("127.0.0.1:0", "dev-1", func(recs []protocol.UsageRecordDTO) {
		got = append(got, recs...)
	})

	body := `{
		"tool": "claude-code",
		"model": "claude-sonnet-4",
		"input_tokens": 150,
		"output_tokens": 40,
		"cache_read_tokens": 20,
		"cache_write_tokens": 5,
		"session_id": "secret-raw-session",
		"message_id": "msg-99",
		"project_path": "/Users/alice/secret-repo",
		"recorded_at": "2026-12-01T12:00:00Z"
	}`
	req := httptest.NewRequest(http.MethodPost, "/hook", strings.NewReader(body))
	w := httptest.NewRecorder()
	recv.Handler().ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if len(got) != 1 {
		t.Fatalf("expected 1 record, got %d", len(got))
	}
	raw, _ := json.Marshal(got)
	if strings.Contains(string(raw), "/Users/alice/secret-repo") || strings.Contains(string(raw), "secret-raw-session") {
		t.Fatalf("raw path or session leaked: %s", string(raw))
	}
	if got[0].ProjectHash != protocol.HashOneWay("/Users/alice/secret-repo") {
		t.Fatalf("expected hashed project path, got %s", got[0].ProjectHash)
	}
	if err := protocol.ValidateUsageRecord(got[0]); err != nil {
		t.Fatalf("ValidateUsageRecord failed: %v", err)
	}
}

func TestCumulativeWatermarkSurvivesRestartAndExporterReset(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	for _, sample := range []struct{ start, end, count int64 }{{1, 2, 100}, {1, 3, 130}, {1, 3, 130}, {1, 2, 100}, {4, 5, 140}} {
		st, err := store.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		body := fmt.Sprintf(`{"resourceMetrics":[{"scopeMetrics":[{"metrics":[{"name":"fixture.token.usage","sum":{"aggregationTemporality":2,"dataPoints":[{"startTimeUnixNano":"%d","timeUnixNano":"%d","asInt":"%d","attributes":[{"key":"session.id","value":{"stringValue":"private-session-fixture"}},{"key":"model","value":{"stringValue":"fixture"}}]}]}}]}]}]}`, sample.start, sample.end, sample.count)
		r := httptest.NewRequest(http.MethodPost, "/v1/metrics", strings.NewReader(body))
		w := httptest.NewRecorder()
		NewPersistent("", st, nil).Handler().ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatal(w.Code)
		}
	}
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	batch := st.PeekBatch(10)
	if len(batch) != 3 || batch[0].InputTokens != 100 || batch[1].InputTokens != 30 || batch[2].InputTokens != 140 {
		t.Fatalf("persisted deltas: %+v", batch)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte("private-session-fixture")) {
		t.Fatal("raw stream identity in state")
	}
}

func TestOTLPMetricsEndpoint(t *testing.T) {
	var got []protocol.UsageRecordDTO
	recv := New("127.0.0.1:0", "dev-1", func(recs []protocol.UsageRecordDTO) {
		got = append(got, recs...)
	})

	otlp := `{
		"resourceMetrics": [{
			"resource": {
				"attributes": [
					{"key": "service.name", "value": {"stringValue": "codex"}},
					{"key": "api.key", "value": {"stringValue": "sk-live-secret-api-key-99999"}}
				]
			},
			"scopeMetrics": [{
				"metrics": [{
					"name": "gen_ai.client.token.usage",
					"sum": {
						"dataPoints": [
							{
								"timeUnixNano": "1733054400000000000",
								"asInt": "250",
								"attributes": [
									{"key": "gen_ai.request.model", "value": {"stringValue": "o3"}},
									{"key": "gen_ai.token.type", "value": {"stringValue": "input"}},
									{"key": "session.id", "value": {"stringValue": "secret-raw-session"}},
									{"key": "gen_ai.prompt", "value": {"stringValue": "SECRET_PROMPT_DO_NOT_LEAK"}}
								]
							},
							{
								"timeUnixNano": "1733054400000000000",
								"asInt": "75",
								"attributes": [
									{"key": "gen_ai.request.model", "value": {"stringValue": "o3"}},
									{"key": "gen_ai.token.type", "value": {"stringValue": "output"}},
									{"key": "session.id", "value": {"stringValue": "secret-raw-session"}}
								]
							}
						]
					}
				}]
			}]
		}]
	}`

	req := httptest.NewRequest(http.MethodPost, "/v1/metrics", bytes.NewBufferString(otlp))
	w := httptest.NewRecorder()
	recv.Handler().ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if len(got) != 1 {
		t.Fatalf("expected 1 aggregated OTLP record, got %d", len(got))
	}
	if got[0].Tool != "codex" || got[0].Model != "o3" || got[0].InputTokens != 250 || got[0].OutputTokens != 75 {
		t.Fatalf("unexpected OTLP record: %+v", got[0])
	}
	raw, _ := json.Marshal(got)
	if strings.Contains(string(raw), "SECRET_PROMPT_DO_NOT_LEAK") || strings.Contains(string(raw), "sk-live-secret-api-key-99999") {
		t.Fatalf("OTLP leaked sensitive attribute: %s", string(raw))
	}
}

func TestHookRejectsZeroTokens(t *testing.T) {
	called := false
	recv := New("127.0.0.1:0", "dev-1", func(recs []protocol.UsageRecordDTO) {
		called = true
	})

	body := `{"tool":"claude-code","model":"claude-sonnet-4","input_tokens":0,"output_tokens":0,"cache_read_tokens":0,"cache_write_tokens":0}`
	req := httptest.NewRequest(http.MethodPost, "/hook", strings.NewReader(body))
	w := httptest.NewRecorder()
	recv.Handler().ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for all-zero tokens, got %d: %s", w.Code, w.Body.String())
	}
	if called {
		t.Fatal("onRecords should not be called for all-zero tokens")
	}
}

func TestClampUTF8Bytes(t *testing.T) {
	cases := []struct {
		name     string
		in       string
		maxBytes int
		want     string
	}{
		{"empty", "", 5, ""},
		{"zero_max", "abc", 0, ""},
		{"negative_max", "abc", -1, ""},
		{"fits", "hello", 5, "hello"},
		{"ascii_cut", "abcdef", 3, "abc"},
		{"cjk_boundary_exact", "ab中c", 5, "ab中"},
		{"cjk_boundary_split", "ab中c", 4, "ab"},
		{"cjk_smaller_than_rune", "中", 2, ""},
		{"emoji_split", "a🚀b", 3, "a"},
		{"emoji_exact", "a🚀b", 5, "a🚀"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := clampUTF8Bytes(tc.in, tc.maxBytes)
			if got != tc.want {
				t.Fatalf("clampUTF8Bytes(%q, %d) = %q, want %q", tc.in, tc.maxBytes, got, tc.want)
			}
			if tc.maxBytes >= 0 && len(got) > tc.maxBytes {
				t.Fatalf("len(%q) = %d > %d", got, len(got), tc.maxBytes)
			}
			if !utf8.ValidString(got) {
				t.Fatalf("output %q is not valid UTF-8", got)
			}
		})
	}

	// Verify hook endpoint clamps multi-byte model names safely.
	var got []protocol.UsageRecordDTO
	recv := New("127.0.0.1:0", "dev-1", func(recs []protocol.UsageRecordDTO) {
		got = append(got, recs...)
	})
	longModel := strings.Repeat("中", 50) // 150 bytes > MaxModelLen (128)
	payload, _ := json.Marshal(map[string]any{
		"tool":         "claude-code",
		"model":        longModel,
		"input_tokens": 10,
	})
	req := httptest.NewRequest(http.MethodPost, "/hook", bytes.NewReader(payload))
	w := httptest.NewRecorder()
	recv.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if len(got) != 1 {
		t.Fatalf("expected 1 record, got %d", len(got))
	}
	if len(got[0].Model) > protocol.MaxModelLen || !utf8.ValidString(got[0].Model) {
		t.Fatalf("invalid clamped model: len=%d valid=%v", len(got[0].Model), utf8.ValidString(got[0].Model))
	}
	if err := protocol.ValidateUsageRecord(got[0]); err != nil {
		t.Fatalf("ValidateUsageRecord failed: %v", err)
	}
}

func TestRequestEntityTooLarge(t *testing.T) {
	recv := New("127.0.0.1:0", "dev-1", nil)
	oversized := bytes.Repeat([]byte("a"), maxBodyBytes+1)

	for _, path := range []string{"/hook", "/v1/metrics"} {
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(oversized))
		w := httptest.NewRecorder()
		recv.Handler().ServeHTTP(w, req)
		if w.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("%s: expected 413, got %d: %s", path, w.Code, w.Body.String())
		}
	}
}

func TestOTLP64BitPrecisionAndDeterministicDedup(t *testing.T) {
	var got []protocol.UsageRecordDTO
	recv := New("127.0.0.1:0", "dev-1", func(recs []protocol.UsageRecordDTO) {
		got = append(got, recs...)
	})

	// 1733054400123456789 and 9007199254740993 (2^53 + 1) cannot be represented
	// exactly in float64; json.Decoder.UseNumber() preserves full int64 precision.
	otlp := `{
		"resourceMetrics": [{
			"resource": {"attributes": [{"key": "service.name", "value": {"stringValue": "codex"}}]},
			"scopeMetrics": [{
				"metrics": [{
					"name": "gen_ai.client.token.usage",
					"sum": {
						"aggregationTemporality": 1,
						"dataPoints": [{
							"timeUnixNano": 1733054400123456789,
							"asInt": 9007199254740993,
							"attributes": [
								{"key": "gen_ai.request.model", "value": {"stringValue": "o3"}},
								{"key": "gen_ai.token.type", "value": {"stringValue": "input"}},
								{"key": "session.id", "value": {"stringValue": "sess-1"}}
							]
						}]
					}
				}]
			}]
		}]
	}`

	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodPost, "/v1/metrics", strings.NewReader(otlp))
		w := httptest.NewRecorder()
		recv.Handler().ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("attempt %d: expected 200, got %d", i, w.Code)
		}
	}

	if len(got) != 2 {
		t.Fatalf("expected 2 records, got %d", len(got))
	}
	if got[0].InputTokens != 9007199254740993 {
		t.Fatalf("expected exact 64-bit token count 9007199254740993, got %d", got[0].InputTokens)
	}
	if got[0].RecordedAt.UnixNano() != 1733054400123456789 {
		t.Fatalf("expected exact nano timestamp 1733054400123456789, got %d", got[0].RecordedAt.UnixNano())
	}
	if got[0].DedupKey != got[1].DedupKey {
		t.Fatalf("expected deterministic DedupKey on OTLP retry, got %s vs %s", got[0].DedupKey, got[1].DedupKey)
	}

	// When tsNano == 0, DedupKey must differ across requests.
	got = nil
	otlpNoTS := `{
		"resourceMetrics": [{
			"resource": {"attributes": [{"key": "service.name", "value": {"stringValue": "codex"}}]},
			"scopeMetrics": [{
				"metrics": [{
					"name": "gen_ai.client.token.usage",
					"sum": {
						"aggregationTemporality": 0,
						"dataPoints": [{
							"asInt": 42,
							"attributes": [
								{"key": "gen_ai.request.model", "value": {"stringValue": "o3"}},
								{"key": "session.id", "value": {"stringValue": "sess-1"}}
							]
						}]
					}
				}]
			}]
		}]
	}`
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodPost, "/v1/metrics", strings.NewReader(otlpNoTS))
		w := httptest.NewRecorder()
		recv.Handler().ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("no-ts attempt %d: expected 200, got %d", i, w.Code)
		}
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 no-ts records, got %d", len(got))
	}
	if got[0].DedupKey == got[1].DedupKey {
		t.Fatalf("expected distinct DedupKey when tsNano == 0, got %s", got[0].DedupKey)
	}
}

func TestOTLPCumulativeTemporalityAndReset(t *testing.T) {
	var got []protocol.UsageRecordDTO
	recv := New("127.0.0.1:0", "dev-1", func(recs []protocol.UsageRecordDTO) {
		got = append(got, recs...)
	})

	sendCumulative := func(val int64, ts int64) {
		payload := map[string]any{
			"resourceMetrics": []any{
				map[string]any{
					"resource": map[string]any{
						"attributes": []any{
							map[string]any{"key": "service.name", "value": map[string]any{"stringValue": "claude-code"}},
						},
					},
					"scopeMetrics": []any{
						map[string]any{
							"metrics": []any{
								map[string]any{
									"name": "gen_ai.client.token.usage",
									"sum": map[string]any{
										"aggregationTemporality": 2,
										"dataPoints": []any{
											map[string]any{
												"timeUnixNano": ts,
												"asInt":        val,
												"attributes": []any{
													map[string]any{"key": "gen_ai.request.model", "value": map[string]any{"stringValue": "claude-sonnet-4"}},
													map[string]any{"key": "gen_ai.token.type", "value": map[string]any{"stringValue": "input"}},
													map[string]any{"key": "session.id", "value": map[string]any{"stringValue": "sess-cum"}},
												},
											},
										},
									},
								},
							},
						},
					},
				},
			},
		}
		raw, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, "/v1/metrics", bytes.NewReader(raw))
		w := httptest.NewRecorder()
		recv.Handler().ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
		}
	}

	sendCumulative(100, 1733054400000000001) // first: delta = 100
	sendCumulative(160, 1733054400000000002) // increase: delta = 60
	sendCumulative(160, 1733054400000000003) // unchanged: delta = 0 (skipped)
	sendCumulative(30, 1733054400000000004)  // counter reset (30 < 160): delta = 30
	sendCumulative(50, 1733054400000000005)  // increase after reset: delta = 20

	want := []int64{100, 60, 30, 20}
	if len(got) != len(want) {
		t.Fatalf("expected %d records, got %d: %+v", len(want), len(got), got)
	}
	for i, w := range want {
		if got[i].InputTokens != w {
			t.Fatalf("record[%d].InputTokens = %d, want %d", i, got[i].InputTokens, w)
		}
		if err := protocol.ValidateUsageRecord(got[i]); err != nil {
			t.Fatalf("record[%d] failed ValidateUsageRecord: %v", i, err)
		}
	}
}

func TestStartShutdown(t *testing.T) {
	recv := New("127.0.0.1:0", "dev-1", nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := recv.Start(ctx); err != nil {
		t.Fatalf("Start with cancelled context returned error: %v", err)
	}
	_ = time.Second
}

func TestOTLPDedupKeyDistinctAcrossModelsAndProjects(t *testing.T) {
	var got []protocol.UsageRecordDTO
	recv := New("127.0.0.1:0", "dev-1", func(recs []protocol.UsageRecordDTO) {
		got = append(got, recs...)
	})

	send := func(model, project string) {
		payload := map[string]any{
			"resourceMetrics": []any{
				map[string]any{
					"resource": map[string]any{
						"attributes": []any{
							map[string]any{"key": "service.name", "value": map[string]any{"stringValue": "codex"}},
						},
					},
					"scopeMetrics": []any{
						map[string]any{
							"metrics": []any{
								map[string]any{
									"name": "gen_ai.client.token.usage",
									"sum": map[string]any{
										"aggregationTemporality": 1,
										"dataPoints": []any{
											map[string]any{
												"timeUnixNano": "1733054400123456789",
												"asInt":        "100",
												"attributes": []any{
													map[string]any{"key": "gen_ai.request.model", "value": map[string]any{"stringValue": model}},
													map[string]any{"key": "gen_ai.token.type", "value": map[string]any{"stringValue": "input"}},
													map[string]any{"key": "session.id", "value": map[string]any{"stringValue": "sess-shared"}},
													map[string]any{"key": "project.path", "value": map[string]any{"stringValue": project}},
												},
											},
										},
									},
								},
							},
						},
					},
				},
			},
		}
		raw, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, "/v1/metrics", bytes.NewReader(raw))
		w := httptest.NewRecorder()
		recv.Handler().ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
		}
	}

	// Separate requests with the exact same tsNano and session.id but different model/project.
	send("o3", "/proj/a")
	send("gpt-5", "/proj/a")
	send("o3", "/proj/b")
	send("o3", "/proj/a") // retry of the first

	if len(got) != 4 {
		t.Fatalf("expected 4 records, got %d", len(got))
	}
	if got[0].DedupKey == got[1].DedupKey {
		t.Fatalf("different models collided on DedupKey: %s", got[0].DedupKey)
	}
	if got[0].DedupKey == got[2].DedupKey {
		t.Fatalf("different projects collided on DedupKey: %s", got[0].DedupKey)
	}
	if got[1].DedupKey == got[2].DedupKey {
		t.Fatalf("different model+project collided on DedupKey: %s", got[1].DedupKey)
	}
	if got[0].DedupKey != got[3].DedupKey {
		t.Fatalf("retry of identical OTLP record changed DedupKey: %s vs %s", got[0].DedupKey, got[3].DedupKey)
	}
}

func TestIsLoopbackListenAddr(t *testing.T) {
	loopback := []string{"127.0.0.1:4318", "127.0.0.1:0", "[::1]:4318", "localhost:4318", "LOCALHOST:4318"}
	for _, addr := range loopback {
		if !isLoopbackListenAddr(addr) {
			t.Errorf("expected %q to be loopback", addr)
		}
	}
	nonLoopback := []string{"0.0.0.0:4318", ":4318", "[::]:4318", "192.168.1.10:4318", "example.com:4318", "invalid"}
	for _, addr := range nonLoopback {
		if isLoopbackListenAddr(addr) {
			t.Errorf("expected %q to be non-loopback", addr)
		}
	}
}
