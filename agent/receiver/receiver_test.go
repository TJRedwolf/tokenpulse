package receiver

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/TJRedwolf/tokenpulse/agent/store"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

func newJSONPostRequest(path string, body io.Reader) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:4318"+path, body)
	req.Header.Set("Content-Type", "application/json")
	return req
}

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
	req := newJSONPostRequest("/hook", strings.NewReader(body))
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
		r := newJSONPostRequest("/v1/metrics", strings.NewReader(body))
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

	req := newJSONPostRequest("/v1/metrics", bytes.NewBufferString(otlp))
	w := httptest.NewRecorder()
	recv.Handler().ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if len(got) != 2 || got[0].InputTokens != 250 || got[1].OutputTokens != 75 || got[0].DedupKey == got[1].DedupKey {
		t.Fatalf("expected distinct input and output samples: %+v", got)
	}
	for _, record := range got {
		if record.Tool != "codex" || record.Model != "o3" || record.SessionHash != protocol.HashOneWay("secret-raw-session") {
			t.Fatalf("unexpected OTLP metadata: %+v", record)
		}
	}
	raw, _ := json.Marshal(got)
	if strings.Contains(string(raw), "SECRET_PROMPT_DO_NOT_LEAK") || strings.Contains(string(raw), "sk-live-secret-api-key-99999") {
		t.Fatalf("OTLP leaked sensitive attribute: %s", string(raw))
	}
}

func TestOTLPMetricRetryAcrossBatchBoundaries(test *testing.T) {
	const input = `{"timeUnixNano":"1733054400000000000","asInt":"250","attributes":[{"key":"model","value":{"stringValue":"o3"}},{"key":"gen_ai.token.type","value":{"stringValue":"input"}}]}`
	const output = `{"timeUnixNano":"1733054400000000000","asInt":"75","attributes":[{"key":"model","value":{"stringValue":"o3"}},{"key":"gen_ai.token.type","value":{"stringValue":"output"}}]}`
	for _, temporality := range []string{"DELTA", "CUMULATIVE"} {
		test.Run(temporality, func(test *testing.T) {
			var records []protocol.UsageRecordDTO
			newHandler := func() http.Handler {
				return New("", "fixture", func(batch []protocol.UsageRecordDTO) {
					records = append(records, batch...)
				}).Handler()
			}
			send := func(handler http.Handler, instance, metric string, points ...string) {
				test.Helper()
				payload := fmt.Sprintf(`{"resourceMetrics":[{"resource":{"attributes":[{"key":"service.instance.id","value":{"stringValue":%q}}]},"scopeMetrics":[{"metrics":[{"name":%q,"sum":{"aggregationTemporality":%q,"dataPoints":[%s]}}]}]}]}`, instance, metric, temporality, strings.Join(points, ","))
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, newJSONPostRequest("/v1/metrics", strings.NewReader(payload)))
				if response.Code != http.StatusOK {
					test.Fatal(response.Code)
				}
			}
			send(newHandler(), "first", "usage.tokens", input, output)
			split := newHandler()
			send(split, "first", "usage.tokens", output)
			send(split, "first", "usage.tokens", input)
			if len(records) != 4 || records[0].DedupKey != records[3].DedupKey || records[1].DedupKey != records[2].DedupKey {
				test.Fatalf("different keys on split retry: %+v", records)
			}
			send(split, "second", "usage.tokens", input)
			send(split, "first", "other.tokens", output)
			unique := make(map[string]bool)
			var total int64
			for _, record := range records {
				if !unique[record.DedupKey] {
					total += record.InputTokens + record.OutputTokens
					unique[record.DedupKey] = true
				}
			}
			if len(unique) != 4 || total != 650 {
				test.Fatalf("got %d streams, %d tokens; want 4 streams, 650 tokens", len(unique), total)
			}

			operationPoint := func(operation string, timestamp, value int64, ignored string) string {
				return fmt.Sprintf(`{"timeUnixNano":"%d","asInt":"%d","attributes":[{"key":"model","value":{"stringValue":"o3"}},{"key":"gen_ai.token.type","value":{"stringValue":"input"}},{"key":"gen_ai.operation.name","value":{"stringValue":%q}},{"key":"unrelated","value":{"stringValue":%q}}]}`, timestamp, value, operation, ignored)
			}
			chat := operationPoint("chat", 10, 100, "ignored-a")
			embeddings := operationPoint("embeddings", 10, 40, "ignored-a")
			records = nil
			send(newHandler(), "first", "usage.tokens", chat, embeddings)
			if len(records) != 2 || records[0].DedupKey == records[1].DedupKey || records[0].InputTokens+records[1].InputTokens != 140 {
				test.Fatalf("operations should produce distinct records totaling 140 tokens: %+v", records)
			}
			split = newHandler()
			send(split, "first", "usage.tokens", embeddings)
			send(split, "first", "usage.tokens", operationPoint("chat", 10, 100, "ignored-b"))
			if len(records) != 4 || records[0].DedupKey != records[3].DedupKey || records[1].DedupKey != records[2].DedupKey {
				test.Fatalf("operation keys must ignore unrelated attributes and batch order: %+v", records)
			}
			if temporality == "CUMULATIVE" {
				send(split, "first", "usage.tokens", chat, embeddings)
				send(split, "first", "usage.tokens", operationPoint("chat", 20, 130, "ignored-c"), operationPoint("embeddings", 20, 45, "ignored-c"))
				if len(records) != 6 || records[4].InputTokens != 30 || records[5].InputTokens != 5 {
					test.Fatalf("expected independent operation deltas of 30 and 5 after retry: %+v", records)
				}
			}
			encoded, err := json.Marshal(records)
			if err != nil || bytes.Contains(encoded, []byte("embeddings")) || bytes.Contains(encoded, []byte("ignored-")) {
				test.Fatal("metric attributes must not appear in outgoing usage records")
			}
		})
	}
}

func TestOTLPTraceAndLogCacheAccounting(test *testing.T) {
	for _, sample := range []struct {
		field string
		input string
		want  int64
	}{
		{"gen_ai.usage.input_tokens", "150", 100},
		{"gen_ai.usage.input_tokens", "20", 0},
		{"input_tokens", "150", 150},
	} {
		record, ok := New("", "fixture", nil).recordFromOTLPAttributes(nil, map[string]string{
			"model":                                "o3",
			sample.field:                           sample.input,
			"gen_ai.usage.output_tokens":           "40",
			"gen_ai.usage.cache_read.input_tokens": "30",
			"gen_ai.usage.cache_creation.input_tokens": "20",
		}, "sample", 1733054400000000000)
		if !ok || record.InputTokens != sample.want || record.OutputTokens != 40 || record.CacheReadTokens != 30 || record.CacheWriteTokens != 20 {
			test.Fatalf("%s=%s: unexpected usage: %+v", sample.field, sample.input, record)
		}
	}
}

func TestHookRejectsZeroTokens(t *testing.T) {
	called := false
	recv := New("127.0.0.1:0", "dev-1", func(recs []protocol.UsageRecordDTO) {
		called = true
	})

	body := `{"tool":"claude-code","model":"claude-sonnet-4","input_tokens":0,"output_tokens":0,"cache_read_tokens":0,"cache_write_tokens":0}`
	req := newJSONPostRequest("/hook", strings.NewReader(body))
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
	req := newJSONPostRequest("/hook", bytes.NewReader(payload))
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
		req := newJSONPostRequest(path, bytes.NewReader(oversized))
		w := httptest.NewRecorder()
		recv.Handler().ServeHTTP(w, req)
		if w.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("%s: expected 413, got %d: %s", path, w.Code, w.Body.String())
		}
	}
}

func TestOTLP64BitPrecisionAndDeterministicDedup(t *testing.T) {
	// Verify 64-bit integer precision (> 2^53) directly through json.Number decoding.
	var dp otlpDataPoint
	dec := json.NewDecoder(strings.NewReader(`{"timeUnixNano": 1733054400123456789, "asInt": 9007199254740993}`))
	dec.UseNumber()
	if err := dec.Decode(&dp); err != nil {
		t.Fatalf("decode datapoint: %v", err)
	}
	if gotVal := extractDataPointInt64(dp); gotVal != 9007199254740993 {
		t.Fatalf("extractDataPointInt64 = %d, want 9007199254740993", gotVal)
	}
	if gotTS := parseNano(dp.TimeUnixNano); gotTS != 1733054400123456789 {
		t.Fatalf("parseNano = %d, want 1733054400123456789", gotTS)
	}

	var got []protocol.UsageRecordDTO
	recv := New("127.0.0.1:0", "dev-1", func(recs []protocol.UsageRecordDTO) {
		got = append(got, recs...)
	})

	// 1733054400123456789 cannot be represented exactly in float64; json.Decoder.UseNumber()
	// preserves full int64 precision for timestamps while token counts stay within MaxTokenCount.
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
							"asInt": 123456789,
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
		req := newJSONPostRequest("/v1/metrics", strings.NewReader(otlp))
		w := httptest.NewRecorder()
		recv.Handler().ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("attempt %d: expected 200, got %d", i, w.Code)
		}
	}

	if len(got) != 2 {
		t.Fatalf("expected 2 records, got %d", len(got))
	}
	if got[0].InputTokens != 123456789 {
		t.Fatalf("expected exact token count 123456789, got %d", got[0].InputTokens)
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
		req := newJSONPostRequest("/v1/metrics", strings.NewReader(otlpNoTS))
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

func buildOTLPSumJSON(service string, temporality any, dp map[string]any) []byte {
	payload := map[string]any{
		"resourceMetrics": []any{
			map[string]any{
				"resource": map[string]any{
					"attributes": []any{
						map[string]any{"key": "service.name", "value": map[string]any{"stringValue": service}},
					},
				},
				"scopeMetrics": []any{
					map[string]any{
						"metrics": []any{
							map[string]any{
								"name": "gen_ai.client.token.usage",
								"sum": map[string]any{
									"aggregationTemporality": temporality,
									"dataPoints":             []any{dp},
								},
							},
						},
					},
				},
			},
		},
	}
	raw, _ := json.Marshal(payload)
	return raw
}

func TestOTLPCumulativeTemporalityAndReset(t *testing.T) {
	var got []protocol.UsageRecordDTO
	recv := New("127.0.0.1:0", "dev-1", func(recs []protocol.UsageRecordDTO) {
		got = append(got, recs...)
	})

	sendCumulative := func(val int64, ts int64) {
		raw := buildOTLPSumJSON("claude-code", 2, map[string]any{
			"timeUnixNano": ts,
			"asInt":        val,
			"attributes": []any{
				map[string]any{"key": "gen_ai.request.model", "value": map[string]any{"stringValue": "claude-sonnet-4"}},
				map[string]any{"key": "gen_ai.token.type", "value": map[string]any{"stringValue": "input"}},
				map[string]any{"key": "session.id", "value": map[string]any{"stringValue": "sess-cum"}},
			},
		})
		req := newJSONPostRequest("/v1/metrics", bytes.NewReader(raw))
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
}

func TestOTLPDedupKeyDistinctAcrossModelsAndProjects(t *testing.T) {
	var got []protocol.UsageRecordDTO
	recv := New("127.0.0.1:0", "dev-1", func(recs []protocol.UsageRecordDTO) {
		got = append(got, recs...)
	})

	send := func(model, project string) {
		raw := buildOTLPSumJSON("codex", 1, map[string]any{
			"timeUnixNano": "1733054400123456789",
			"asInt":        "100",
			"attributes": []any{
				map[string]any{"key": "gen_ai.request.model", "value": map[string]any{"stringValue": model}},
				map[string]any{"key": "gen_ai.token.type", "value": map[string]any{"stringValue": "input"}},
				map[string]any{"key": "session.id", "value": map[string]any{"stringValue": "sess-shared"}},
				map[string]any{"key": "project.path", "value": map[string]any{"stringValue": project}},
			},
		})
		req := newJSONPostRequest("/v1/metrics", bytes.NewReader(raw))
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

func appendProtoVarint(dst []byte, v uint64) []byte {
	var buf [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(buf[:], v)
	return append(dst, buf[:n]...)
}

func appendProtoBytes(dst []byte, fieldNum uint32, b []byte) []byte {
	dst = appendProtoVarint(dst, uint64(fieldNum<<3|wireBytes))
	dst = appendProtoVarint(dst, uint64(len(b)))
	return append(dst, b...)
}

func appendProtoFixed64(dst []byte, fieldNum uint32, v uint64) []byte {
	dst = appendProtoVarint(dst, uint64(fieldNum<<3|wireFixed64))
	var buf [8]byte
	binary.LittleEndian.PutUint64(buf[:], v)
	return append(dst, buf[:]...)
}

func encodeProtoKV(k, v string) []byte {
	anyVal := appendProtoBytes(nil, 1, []byte(v))
	kv := appendProtoBytes(nil, 1, []byte(k))
	return appendProtoBytes(kv, 2, anyVal)
}

type metricScopeSample struct {
	name, version    string
	start, ts, total int64
}

func scopedMetricsRequest(mediaType string, samples ...metricScopeSample) *http.Request {
	if mediaType == "application/json" {
		var scopes []string
		for _, s := range samples {
			scope := "" // Omit the scope in JSON and encode an empty message in Protobuf.
			if s.name != "" || s.version != "" {
				scope = fmt.Sprintf(`"scope":{"name":%q,"version":%q,"attributes":[{"key":"ignored","value":{"stringValue":"private-attribute"}}]},`, s.name, s.version)
			}
			scopes = append(scopes, fmt.Sprintf(`{%s"metrics":[{"name":"fixture.tokens","sum":{"aggregationTemporality":2,"dataPoints":[{
				"startTimeUnixNano":"%d","timeUnixNano":"%d","asInt":"%d","attributes":[{"key":"model","value":{"stringValue":"m"}},{"key":"type","value":{"stringValue":"input"}}]
			}]}}]}`, scope, s.start, s.ts, s.total))
		}
		payload := fmt.Sprintf(`{"resourceMetrics":[{"resource":{"attributes":[{"key":"service.instance.id","value":{"stringValue":"private-instance"}}]},"scopeMetrics":[%s]}]}`, strings.Join(scopes, ","))
		return newJSONPostRequest("/v1/metrics", strings.NewReader(payload))
	}
	resource := appendProtoBytes(nil, 1, encodeProtoKV("service.instance.id", "private-instance"))
	rm := appendProtoBytes(nil, 1, resource)
	for _, s := range samples {
		var scope []byte
		if s.name != "" || s.version != "" {
			scope = appendProtoBytes(scope, 1, []byte(s.name))
			scope = appendProtoBytes(scope, 2, []byte(s.version))
			scope = appendProtoBytes(scope, 3, encodeProtoKV("ignored", "private-other"))
		}
		point := appendProtoFixed64(nil, 2, uint64(s.start))
		point = appendProtoFixed64(point, 3, uint64(s.ts))
		point = appendProtoFixed64(point, 6, uint64(s.total))
		point = appendProtoBytes(point, 7, encodeProtoKV("model", "m"))
		point = appendProtoBytes(point, 7, encodeProtoKV("type", "input"))
		sum := appendProtoBytes(nil, 1, point)
		sum = appendProtoVarint(appendProtoVarint(sum, 2<<3|wireVarint), 2)
		metric := appendProtoBytes(nil, 1, []byte("fixture.tokens"))
		metric = appendProtoBytes(metric, 7, sum)
		sm := appendProtoBytes(nil, 1, scope)
		rm = appendProtoBytes(rm, 2, appendProtoBytes(sm, 2, metric))
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/metrics", bytes.NewReader(appendProtoBytes(nil, 1, rm)))
	req.Header.Set("Content-Type", mediaType)
	return req
}

func sendScopedMetrics(t *testing.T, h http.Handler, mediaType string, samples ...metricScopeSample) {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, scopedMetricsRequest(mediaType, samples...))
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != mediaType {
		t.Fatalf("metrics response: status %d, type %q", w.Code, w.Header().Get("Content-Type"))
	}
	if bytes.Contains(w.Body.Bytes(), []byte("private-")) || (mediaType != "application/json" && w.Body.Len() != 0) {
		t.Fatal("unexpected metrics response body")
	}
}

func openMetricStore(t *testing.T, path string) *store.Store {
	t.Helper()
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func checkMetricQueue(t *testing.T, st *store.Store, want ...int64) {
	t.Helper()
	seen := make(map[string]bool)
	var got []int64
	for _, record := range st.PeekBatch(st.QueueLen()) {
		if protocol.ValidateUsageRecord(record) != nil || seen[record.DedupKey] {
			t.Fatal("invalid or duplicate metric record")
		}
		seen[record.DedupKey] = true
		got = append(got, record.InputTokens)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("queued input tokens = %v, want %v", got, want)
	}
}

func TestOTLPMetricScopeStreams(t *testing.T) {
	for _, format := range []string{"application/json", "application/x-protobuf"} {
		for _, tc := range []struct {
			label string
			a, b  metricScopeSample
		}{
			{"name", metricScopeSample{"private-a", "private-v1", 1, 10, 100}, metricScopeSample{"private-b", "private-v1", 1, 10, 200}},
			{"version", metricScopeSample{"private-a", "private-v1", 1, 10, 100}, metricScopeSample{"private-a", "private-v2", 1, 10, 200}},
			{"different start", metricScopeSample{"private-a", "private-v1", 1, 10, 100}, metricScopeSample{"private-b", "private-v1", 2, 10, 200}},
			{"unnamed first", metricScopeSample{"", "", 1, 10, 100}, metricScopeSample{"private-b", "", 1, 10, 200}},
			{"unnamed last", metricScopeSample{"private-b", "", 1, 10, 100}, metricScopeSample{"", "", 1, 10, 200}},
			{"version only", metricScopeSample{"", "private-v1", 1, 10, 100}, metricScopeSample{"", "", 1, 10, 200}},
		} {
			t.Run(format+"/"+tc.label, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "state.json")
				st := openMetricStore(t, path)
				h := NewPersistent("", st, nil).Handler()
				a, b := tc.a, tc.b
				sendScopedMetrics(t, h, format, a, b)
				checkMetricQueue(t, st, 100, 200)
				sendScopedMetrics(t, h, format, a, b)
				checkMetricQueue(t, st, 100, 200)

				st = openMetricStore(t, path)
				h = NewPersistent("", st, nil).Handler()
				sendScopedMetrics(t, h, "application/json", b, a)
				sendScopedMetrics(t, h, "application/x-protobuf", a, b)
				checkMetricQueue(t, st, 100, 200)
				a.ts, a.total, b.ts, b.total = 20, 130, 20, 205
				sendScopedMetrics(t, h, "application/protobuf", b, a)
				sendScopedMetrics(t, h, "application/json", tc.a, tc.b) // stale after the increase
				a.ts, a.total, b.ts, b.total = 30, 7, 30, 215
				sendScopedMetrics(t, h, "application/json", a, b) // only the first counter reset
				checkMetricQueue(t, openMetricStore(t, path), 100, 200, 5, 30, 7, 10)
				data, err := os.ReadFile(path)
				if err != nil || bytes.Contains(data, []byte("private-")) {
					t.Fatal("could not verify private scope and attributes are absent from state")
				}
			})
		}
	}
}

// This is the pre-scope identity for the fixture with startTimeUnixNano=1.
var legacyMetricKey = "otlp:" + protocol.HashOneWay(`["private-instance","fixture.tokens","otlp","m","","","input","1"]`)

func TestOTLPMetricScopeDedupKeys(t *testing.T) {
	var keys []string
	send := func(format string, samples ...metricScopeSample) {
		h := New("", "fixture", func(records []protocol.UsageRecordDTO) {
			for _, record := range records {
				keys = append(keys, record.DedupKey)
			}
		}).Handler()
		sendScopedMetrics(t, h, format, samples...)
	}
	a := metricScopeSample{"private-a", "private-v1", 1, 10, 100}
	b := metricScopeSample{"private-a", "private-v2", 1, 10, 200}
	empty := metricScopeSample{"", "", 1, 10, 50}
	send("application/json", a, b, empty)
	send("application/x-protobuf", empty)
	send("application/x-protobuf", b)
	send("application/x-protobuf", a)
	old := protocol.MakeDedupKey("fixture", "otlp", "", legacyMetricKey+"|false|2|10")
	if len(keys) != 6 || keys[0] == keys[1] || keys[0] == old || keys[1] == old || keys[2] != old ||
		keys[0] != keys[5] || keys[1] != keys[4] || keys[2] != keys[3] {
		t.Fatal("scope keys must distinguish versions, match across encodings and preserve the unscoped key")
	}
}

func TestOTLPMetricScopeLegacyWatermark(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	st := openMetricStore(t, path)
	st.SetWatermark(legacyMetricKey, store.TokenWatermark{Total: 100, SampleUnixNano: 10})
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	st = openMetricStore(t, path)
	h := NewPersistent("", st, nil).Handler()
	// Samples without a newer timestamp or with an invalid total cannot establish the baseline.
	sendScopedMetrics(t, h, "application/json",
		metricScopeSample{"private-a", "", 1, 0, 10},
		metricScopeSample{"private-a", "", 1, 9, 40},
		metricScopeSample{"private-a", "", 1, 10, 100},
		metricScopeSample{"private-a", "", 1, 11, protocol.MaxTokenCount + 1})
	a := metricScopeSample{"private-a", "", 1, 20, 130}
	b := metricScopeSample{"", "private-v1", 1, 20, 200}
	sendScopedMetrics(t, h, "application/x-protobuf", a, b)
	checkMetricQueue(t, st)

	// Both baselines must survive a restart even though the queue was empty.
	st = openMetricStore(t, path)
	h = NewPersistent("", st, nil).Handler()
	sendScopedMetrics(t, h, "application/json", metricScopeSample{"private-a", "", 1, 15, 3},
		metricScopeSample{"private-a", "", 1, 30, 150},
		metricScopeSample{"", "private-v1", 1, 30, 205},
		metricScopeSample{"", "", 1, 30, 160},         // still resumes from 100
		metricScopeSample{"private-a", "", 2, 30, 90}) // different start, no migration
	sendScopedMetrics(t, h, "application/json", b, a)
	checkMetricQueue(t, openMetricStore(t, path), 20, 5, 60, 90)
}

func TestOTLPMetricScopeLegacyWatermarkMixedTimestamps(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	st := openMetricStore(t, path)
	st.SetWatermark(legacyMetricKey, store.TokenWatermark{Total: 100, SampleUnixNano: 10})
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	st = openMetricStore(t, path)
	h := NewPersistent("", st, nil).Handler()
	sendScopedMetrics(t, h, "application/json", metricScopeSample{"a", "", 1, 20, 130})
	checkMetricQueue(t, st) // ambiguous legacy total, establish the baseline only
	sendScopedMetrics(t, h, "application/x-protobuf", metricScopeSample{"a", "", 1, 0, 135})
	checkMetricQueue(t, st, 5)

	st = openMetricStore(t, path)
	h = NewPersistent("", st, nil).Handler()
	sendScopedMetrics(t, h, "application/json", metricScopeSample{"a", "", 1, 10, 100})
	sendScopedMetrics(t, h, "application/json", metricScopeSample{"a", "", 1, 30, 150})
	checkMetricQueue(t, openMetricStore(t, path), 5, 15)
}

func TestOTLPMetricScopeMixedTimestampsAndResets(t *testing.T) {
	st := openMetricStore(t, filepath.Join(t.TempDir(), "state.json"))
	h := NewPersistent("", st, nil).Handler()
	sendScopedMetrics(t, h, "application/json",
		metricScopeSample{"a", "", 1, 20, 100},
		metricScopeSample{"b", "", 1, 12, 50},
		metricScopeSample{"a", "", 2, 0, 40}) // new start, untimestamped stream
	sendScopedMetrics(t, h, "application/x-protobuf",
		metricScopeSample{"a", "", 1, 0, 105},
		metricScopeSample{"b", "", 1, 0, 55},
		metricScopeSample{"a", "", 2, 0, 45})
	checkMetricQueue(t, st, 100, 50, 40, 5, 5, 5)
	sendScopedMetrics(t, h, "application/json",
		metricScopeSample{"a", "", 1, 20, 100}, // same timestamp
		metricScopeSample{"b", "", 1, 11, 25},  // older timestamp
		metricScopeSample{"a", "", 2, 0, 45})   // untimestamped retry
	checkMetricQueue(t, st, 100, 50, 40, 5, 5, 5)
	sendScopedMetrics(t, h, "application/json",
		metricScopeSample{"a", "", 1, 30, 4}, // fresh reset
		metricScopeSample{"a", "", 1, 0, 6},
		metricScopeSample{"a", "", 1, 29, 110}, // stale before reset
		metricScopeSample{"a", "", 1, 31, 9},
		metricScopeSample{"b", "", 1, 14, 58}, // independent timestamp bound
		metricScopeSample{"a", "", 2, 0, 7},   // untimestamped reset
		metricScopeSample{"a", "", 2, 8, 11})
	checkMetricQueue(t, st, 100, 50, 40, 5, 5, 5, 4, 2, 3, 3, 7, 4)
}

func TestOTLPMetricScopeNewUnscopedWatermark(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	h := NewPersistent("", openMetricStore(t, path), nil).Handler()
	sendScopedMetrics(t, h, "application/json", metricScopeSample{"", "", 1, 10, 100})
	st := openMetricStore(t, path)
	h = NewPersistent("", st, nil).Handler()
	sendScopedMetrics(t, h, "application/x-protobuf", metricScopeSample{"private-a", "", 1, 10, 200}, metricScopeSample{"", "", 1, 20, 110})
	checkMetricQueue(t, st, 100, 200, 10)
}

func TestOTLPMetricScopeLimits(t *testing.T) {
	h := New("", "fixture", nil).Handler()
	check := func(req *http.Request, status int) {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != status {
			t.Errorf("scope status = %d, want %d", w.Code, status)
		}
	}
	protoRequest := func(scopes ...[]byte) *http.Request {
		var sm []byte
		for _, scope := range scopes {
			sm = appendProtoBytes(sm, 1, scope)
		}
		payload := appendProtoBytes(nil, 1, appendProtoBytes(nil, 2, sm))
		req := httptest.NewRequest(http.MethodPost, "/v1/metrics", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/x-protobuf")
		return req
	}
	attrs := strings.Repeat("{},", maxOTLPAttrsPerEntity) + "{}"
	body := fmt.Sprintf(`{"resourceMetrics":[{"scopeMetrics":[{"scope":{"attributes":[%s]}}]}]}`, attrs)
	check(newJSONPostRequest("/v1/metrics", strings.NewReader(body)), http.StatusRequestEntityTooLarge)
	attr := appendProtoBytes(nil, 3, nil)
	atLimit := bytes.Repeat(attr, maxOTLPAttrsPerEntity)
	check(protoRequest(atLimit), http.StatusOK)
	check(protoRequest(atLimit, attr), http.StatusRequestEntityTooLarge)
	check(protoRequest([]byte{0x0a, 0x02, 'a'}), http.StatusBadRequest) // truncated scope name
}

func TestOTLPMetricScopeConcurrentRetry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	h := NewPersistent("", openMetricStore(t, path), nil).Handler()
	a := metricScopeSample{"private-a", "", 1, 10, 100}
	b := metricScopeSample{"private-b", "", 1, 10, 200}
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			format := []string{"application/json", "application/x-protobuf"}[i%2]
			w := httptest.NewRecorder()
			h.ServeHTTP(w, scopedMetricsRequest(format, a, b))
			if w.Code != http.StatusOK {
				t.Errorf("concurrent retry status = %d", w.Code)
			}
		})
	}
	wg.Wait()
	checkMetricQueue(t, openMetricStore(t, path), 100, 200)
}

func TestOTLPMetricScopeSaveRetry(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	path := filepath.Join(dir, "state.json")
	st := openMetricStore(t, path)
	if err := os.WriteFile(dir, nil, 0o600); err != nil { // block the first save
		t.Fatal(err)
	}
	h := NewPersistent("", st, nil).Handler()
	a := metricScopeSample{"private-a", "", 1, 10, 100}
	b := metricScopeSample{"private-b", "", 1, 10, 200}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, scopedMetricsRequest("application/x-protobuf", a, b))
	if w.Code != http.StatusServiceUnavailable || !st.Dirty() {
		t.Fatalf("failed save returned %d, dirty = %t", w.Code, st.Dirty())
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	sendScopedMetrics(t, h, "application/protobuf", a, b)
	st = openMetricStore(t, path)
	sendScopedMetrics(t, NewPersistent("", st, nil).Handler(), "application/json", a, b)
	checkMetricQueue(t, st, 100, 200)
}

func TestOTLPMetricsProtobufSuccessResponse(t *testing.T) {
	for _, mediaType := range []string{"application/x-protobuf", "application/protobuf"} {
		t.Run(mediaType, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/v1/metrics", nil)
			req.Header.Set("Content-Type", mediaType)
			w := httptest.NewRecorder()
			New("", "fixture", nil).Handler().ServeHTTP(w, req)
			if w.Code != http.StatusOK || w.Header().Get("Content-Type") != mediaType || w.Body.Len() != 0 {
				t.Fatalf("expected empty protobuf success, got status %d, type %q, %d bytes", w.Code, w.Header().Get("Content-Type"), w.Body.Len())
			}
		})
	}
}

func TestReceiverAuthHealthzGzipProtobufTracesAndLogs(t *testing.T) {
	var mu sync.Mutex
	var got []protocol.UsageRecordDTO
	r := New("127.0.0.1:0", "dev-otlp", func(recs []protocol.UsageRecordDTO) {
		mu.Lock()
		got = append(got, recs...)
		mu.Unlock()
	})
	r.SetAuthToken("secret-recv-tok")
	h := r.Handler()

	// 1. /healthz works without auth.
	hz := httptest.NewRecorder()
	h.ServeHTTP(hz, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if hz.Code != http.StatusOK {
		t.Fatalf("/healthz status=%d", hz.Code)
	}

	// 2. Missing auth returns 401.
	unauth := httptest.NewRecorder()
	h.ServeHTTP(unauth, newJSONPostRequest("/hook", strings.NewReader(`{"model":"gpt-4o","input_tokens":10}`)))
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", unauth.Code)
	}

	// 3. Batch /hook array with gzip + cost_usd + Unix timestamp.
	var gzBuf bytes.Buffer
	gw := gzip.NewWriter(&gzBuf)
	_, _ = gw.Write([]byte(`[{"tool":"custom","model":"gpt-4o","input_tokens":100,"output_tokens":50,"cost_usd":0.12,"recorded_at":1765000000},{"model":"gpt-4o","input_tokens":20,"output_tokens":10}]`))
	_ = gw.Close()
	hookReq := newJSONPostRequest("/hook", bytes.NewReader(gzBuf.Bytes()))
	hookReq.Header.Set("Authorization", "Bearer secret-recv-tok")
	hookReq.Header.Set("Content-Encoding", "gzip")
	hookRec := httptest.NewRecorder()
	h.ServeHTTP(hookRec, hookReq)
	if hookRec.Code != http.StatusOK {
		t.Fatalf("batch gzip hook status=%d body=%s", hookRec.Code, hookRec.Body.String())
	}

	// 4. OTLP JSON with Proto3 string enum aggregationTemporality.
	strEnumJSON := `{"resourceMetrics":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"claude-code"}}]},"scopeMetrics":[{"metrics":[{"name":"gen_ai.client.token.usage","sum":{"aggregationTemporality":"AGGREGATION_TEMPORALITY_DELTA","dataPoints":[{"asInt":"250","timeUnixNano":"1765000001000000000","attributes":[{"key":"gen_ai.request.model","value":{"stringValue":"claude-sonnet-4"}},{"key":"gen_ai.token.type","value":{"stringValue":"input"}}]}]}}]}]}]}`
	enumReq := newJSONPostRequest("/v1/metrics", strings.NewReader(strEnumJSON))
	enumReq.Header.Set("X-TokenPulse-Token", "secret-recv-tok")
	enumRec := httptest.NewRecorder()
	h.ServeHTTP(enumRec, enumReq)
	if enumRec.Code != http.StatusOK {
		t.Fatalf("otlp string enum status=%d body=%s", enumRec.Code, enumRec.Body.String())
	}

	// 5. OTLP Protobuf binary payload on /v1/metrics.
	dp := appendProtoFixed64(nil, 3, 1765000002000000000)
	dp = appendProtoVarint(dp, uint64(6<<3|wireVarint))
	dp = appendProtoVarint(dp, 333)
	dp = appendProtoBytes(dp, 7, encodeProtoKV("gen_ai.response.model", "gemini-2.5-pro"))
	dp = appendProtoBytes(dp, 7, encodeProtoKV("gen_ai.token.type", "output"))
	sumMsg := appendProtoBytes(nil, 1, dp)
	sumMsg = appendProtoVarint(sumMsg, uint64(2<<3|wireVarint))
	sumMsg = appendProtoVarint(sumMsg, 1) // DELTA
	metricMsg := appendProtoBytes(nil, 1, []byte("gen_ai.client.token.usage"))
	metricMsg = appendProtoBytes(metricMsg, 7, sumMsg)
	smMsg := appendProtoBytes(nil, 2, metricMsg)
	resMsg := appendProtoBytes(nil, 1, encodeProtoKV("service.name", "codex"))
	rmMsg := appendProtoBytes(nil, 1, resMsg)
	rmMsg = appendProtoBytes(rmMsg, 2, smMsg)
	pbPayload := appendProtoBytes(nil, 1, rmMsg)

	pbReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:4318/v1/metrics", bytes.NewReader(pbPayload))
	pbReq.Header.Set("Authorization", "Bearer secret-recv-tok")
	pbReq.Header.Set("Content-Type", "application/x-protobuf")
	pbRec := httptest.NewRecorder()
	h.ServeHTTP(pbRec, pbReq)
	if pbRec.Code != http.StatusOK {
		t.Fatalf("otlp protobuf status=%d body=%s", pbRec.Code, pbRec.Body.String())
	}

	// 6. /v1/traces and /v1/logs with GenAI semantic attributes.
	tracesJSON := `{"resourceSpans":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"copilot"}}]},"scopeSpans":[{"spans":[{"spanId":"sp-1","endTimeUnixNano":"1765000003000000000","attributes":[{"key":"gen_ai.response.model","value":{"stringValue":"gpt-4.1"}},{"key":"gen_ai.usage.input_tokens","value":{"intValue":400}},{"key":"gen_ai.usage.output_tokens","value":{"intValue":80}}]}]}]}]}`
	trReq := newJSONPostRequest("/v1/traces", strings.NewReader(tracesJSON))
	trReq.Header.Set("Authorization", "Bearer secret-recv-tok")
	trRec := httptest.NewRecorder()
	h.ServeHTTP(trRec, trReq)
	if trRec.Code != http.StatusOK {
		t.Fatalf("otlp traces status=%d body=%s", trRec.Code, trRec.Body.String())
	}

	logsJSON := `{"resourceLogs":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"claude-code"}}]},"scopeLogs":[{"logRecords":[{"timeUnixNano":"1765000004000000000","attributes":[{"key":"model","value":{"stringValue":"claude-sonnet-4"}},{"key":"input_tokens","value":{"intValue":500}},{"key":"output_tokens","value":{"intValue":100}},{"key":"cache_read_tokens","value":{"intValue":200}}]}]}]}]}`
	lgReq := newJSONPostRequest("/v1/logs", strings.NewReader(logsJSON))
	lgReq.Header.Set("Authorization", "Bearer secret-recv-tok")
	lgRec := httptest.NewRecorder()
	h.ServeHTTP(lgRec, lgReq)
	if lgRec.Code != http.StatusOK {
		t.Fatalf("otlp logs status=%d body=%s", lgRec.Code, lgRec.Body.String())
	}

	mu.Lock()
	defer mu.Unlock()
	if len(got) != 6 {
		t.Fatalf("expected 6 total records across hook/json/proto/traces/logs, got %d: %+v", len(got), got)
	}
	if got[0].CostUSD == nil || *got[0].CostUSD != 0.12 || got[0].RecordedAt.Unix() != 1765000000 {
		t.Fatalf("unexpected hook[0]: %+v", got[0])
	}
	if got[3].Tool != "codex" || got[3].Model != "gemini-2.5-pro" || got[3].OutputTokens != 333 {
		t.Fatalf("unexpected protobuf record: %+v", got[3])
	}
	if got[4].Tool != "copilot" || got[4].InputTokens != 400 || got[4].OutputTokens != 80 {
		t.Fatalf("unexpected trace record: %+v", got[4])
	}
	if got[5].InputTokens != 500 || got[5].CacheReadTokens != 200 {
		t.Fatalf("unexpected log record: %+v", got[5])
	}
}

func TestNormalizeTokenBucket(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"input", "input"},
		{"tool", "input"},
		{"", "input"},
		{"output", "output"},
		{"completion", "output"},
		{"candidates", "output"},
		{"reasoning", "output"},
		{"thought", "output"},
		{"thoughts", "output"},
		{"cache_read", "cache_read"},
		{"cached", "cache_read"},
		{"cacheread", "cache_read"},
		{"cache_read_tokens", "cache_read"},
		{"cache_read_input_tokens", "cache_read"},
		{"cache_creation", "cache_write"},
		{"cache_write", "cache_write"},
		{"cachecreation", "cache_write"},
		{"cachewrite", "cache_write"},
		{"cache_creation_tokens", "cache_write"},
		{"cache_write_tokens", "cache_write"},
		{"cache_creation_input_tokens", "cache_write"},
	}
	for _, tc := range cases {
		if got := normalizeTokenBucket(tc.in); got != tc.want {
			t.Errorf("normalizeTokenBucket(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestOTLPDistinctTokenTypesDoNotCollide(t *testing.T) {
	for _, temporality := range []string{"DELTA", "CUMULATIVE"} {
		t.Run(temporality, func(t *testing.T) {
			var got []protocol.UsageRecordDTO
			recv := New("127.0.0.1:0", "dev-1", func(recs []protocol.UsageRecordDTO) {
				got = append(got, recs...)
			})

			point := func(tokenType string, ts, val int64) string {
				return fmt.Sprintf(`{"startTimeUnixNano":"100","timeUnixNano":"%d","asInt":"%d","attributes":[{"key":"gen_ai.request.model","value":{"stringValue":"claude-sonnet-4"}},{"key":"type","value":{"stringValue":%q}},{"key":"session.id","value":{"stringValue":"sess-1"}}]}`, ts, val, tokenType)
			}
			send := func(points ...string) {
				t.Helper()
				payload := fmt.Sprintf(`{"resourceMetrics":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"claude-code"}}]},"scopeMetrics":[{"metrics":[{"name":"claude_code.token.usage","sum":{"aggregationTemporality":%q,"dataPoints":[%s]}}]}]}]}`, temporality, strings.Join(points, ","))
				req := newJSONPostRequest("/v1/metrics", strings.NewReader(payload))
				w := httptest.NewRecorder()
				recv.Handler().ServeHTTP(w, req)
				if w.Code != http.StatusOK {
					t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
				}
			}

			send(
				point("input", 1000, 100),
				point("tool", 1000, 40),
				point("cacheRead", 1000, 200),
				point("cache_read", 1000, 25),
				point("cacheCreation", 1000, 50),
				point("cacheWrite", 1000, 15),
				point("output", 1000, 60),
				point("reasoning", 1000, 30),
				point("thoughts", 1000, 10),
			)

			if len(got) != 9 {
				t.Fatalf("expected 9 records, got %d: %+v", len(got), got)
			}
			seenKeys := make(map[string]int, len(got))
			for i, rec := range got {
				if prev, dup := seenKeys[rec.DedupKey]; dup {
					t.Fatalf("records[%d] and [%d] collided on DedupKey %s", prev, i, rec.DedupKey)
				}
				seenKeys[rec.DedupKey] = i
				if err := protocol.ValidateUsageRecord(rec); err != nil {
					t.Fatalf("record[%d] invalid: %v", i, err)
				}
			}
			if got[0].InputTokens != 100 || got[1].InputTokens != 40 ||
				got[2].CacheReadTokens != 200 || got[3].CacheReadTokens != 25 ||
				got[4].CacheWriteTokens != 50 || got[5].CacheWriteTokens != 15 ||
				got[6].OutputTokens != 60 || got[7].OutputTokens != 30 || got[8].OutputTokens != 10 {
				t.Fatalf("unexpected token bucket mapping: %+v", got)
			}

			if temporality == "CUMULATIVE" {
				got = nil
				send(
					point("input", 2000, 150),
					point("tool", 2000, 55),
					point("cacheRead", 2000, 260),
					point("output", 2000, 90),
					point("reasoning", 2000, 45),
				)
				if len(got) != 5 {
					t.Fatalf("expected 5 cumulative delta records, got %d: %+v", len(got), got)
				}
				if got[0].InputTokens != 50 || got[1].InputTokens != 15 || got[2].CacheReadTokens != 60 || got[3].OutputTokens != 30 || got[4].OutputTokens != 15 {
					t.Fatalf("cumulative streams collided on watermarks: %+v", got)
				}
			}
		})
	}
}

func TestReceiverCSRFHostAndContentTypeHardening(t *testing.T) {
	recv := New("127.0.0.1:4318", "dev-1", nil)
	h := recv.Handler()
	validHook := `{"model":"gpt-4o","input_tokens":10}`

	// Origin header rejected on all mutating endpoints.
	for _, path := range []string{"/hook", "/v1/metrics", "/v1/traces", "/v1/logs"} {
		req := newJSONPostRequest(path, strings.NewReader(validHook))
		req.Header.Set("Origin", "https://evil.example")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Fatalf("%s with Origin: expected 403, got %d", path, w.Code)
		}
	}

	// Sec-Fetch-Site rejected unless empty or "none".
	for _, sfs := range []string{"cross-site", "same-site", "same-origin", " "} {
		req := newJSONPostRequest("/hook", strings.NewReader(validHook))
		req.Header.Set("Sec-Fetch-Site", sfs)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Fatalf("Sec-Fetch-Site=%q: expected 403, got %d", sfs, w.Code)
		}
	}
	reqNone := newJSONPostRequest("/hook", strings.NewReader(validHook))
	reqNone.Header.Set("Sec-Fetch-Site", "none")
	wNone := httptest.NewRecorder()
	h.ServeHTTP(wNone, reqNone)
	if wNone.Code != http.StatusOK {
		t.Fatalf("Sec-Fetch-Site=none: expected 200, got %d", wNone.Code)
	}

	// DNS rebinding Host validation on loopback listener.
	for _, badHost := range []string{"evil.example.com:4318", "evil.example.com", "192.168.1.5:4318", "127.0.0.2:4318"} {
		req := newJSONPostRequest("/hook", strings.NewReader(validHook))
		req.Host = badHost
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Fatalf("Host=%q: expected 403, got %d", badHost, w.Code)
		}
	}
	for _, goodHost := range []string{"localhost:4318", "LOCALHOST", "127.0.0.1:4318", "127.0.0.1", "[::1]:4318", "[::1]", "::1"} {
		req := newJSONPostRequest("/hook", strings.NewReader(validHook))
		req.Host = goodHost
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("Host=%q: expected 200, got %d: %s", goodHost, w.Code, w.Body.String())
		}
	}

	// Content-Type allowlist enforcement.
	for _, tc := range []struct {
		path string
		ct   string
		want int
	}{
		{"/hook", "", http.StatusUnsupportedMediaType},
		{"/hook", "text/plain", http.StatusUnsupportedMediaType},
		{"/hook", "application/x-protobuf", http.StatusUnsupportedMediaType},
		{"/hook", "application/json; charset=utf-8", http.StatusOK},
		{"/v1/traces", "application/x-protobuf", http.StatusUnsupportedMediaType},
		{"/v1/logs", "text/plain", http.StatusUnsupportedMediaType},
		{"/v1/metrics", "text/plain", http.StatusUnsupportedMediaType},
		{"/v1/metrics", "", http.StatusUnsupportedMediaType},
	} {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:4318"+tc.path, strings.NewReader(validHook))
		if tc.ct != "" {
			req.Header.Set("Content-Type", tc.ct)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != tc.want {
			t.Fatalf("%s Content-Type=%q: got %d, want %d", tc.path, tc.ct, w.Code, tc.want)
		}
	}
}

func TestStartNonLoopbackFailClosed(t *testing.T) {
	t.Setenv("TOKENPULSE_RECEIVER_ALLOW_UNAUTHENTICATED", "")

	// Non-loopback without token must refuse to start.
	recv := New("0.0.0.0:0", "dev-1", nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := recv.Start(ctx); err == nil {
		t.Fatal("expected error when starting unauthenticated on non-loopback address")
	}

	// Non-loopback WITH token starts cleanly (and exits immediately on cancelled ctx).
	recv.SetAuthToken("strong-secret")
	if err := recv.Start(ctx); err != nil {
		t.Fatalf("expected non-loopback with token to start, got error: %v", err)
	}

	// Explicit opt-in override allows unauthenticated non-loopback.
	t.Setenv("TOKENPULSE_RECEIVER_ALLOW_UNAUTHENTICATED", "true")
	recvOverride := New("0.0.0.0:0", "dev-1", nil)
	if err := recvOverride.Start(ctx); err != nil {
		t.Fatalf("expected non-loopback with explicit override to start, got error: %v", err)
	}
}

func TestReadRequestBodyGzipLimitsAndMultistream(t *testing.T) {
	// 1. Compressed body exceeding maxBytes rejected before decompression finishes.
	var hugeCompressed bytes.Buffer
	gw := gzip.NewWriter(&hugeCompressed)
	// Write incompressible pseudo-random bytes so compressed size exceeds 256 bytes.
	raw := make([]byte, 1024)
	for i := range raw {
		raw[i] = byte((i*31 + 17) ^ (i >> 3))
	}
	_, _ = gw.Write(raw)
	_ = gw.Close()
	if hugeCompressed.Len() <= 128 {
		t.Fatalf("expected compressed len > 128, got %d", hugeCompressed.Len())
	}
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:4318/hook", bytes.NewReader(hugeCompressed.Bytes()))
	req.Header.Set("Content-Encoding", "gzip")
	if _, tooLarge, err := readRequestBody(req, 128); err != nil || !tooLarge {
		t.Fatalf("expected tooLarge=true for oversized compressed body, got tooLarge=%v err=%v", tooLarge, err)
	}

	// 2. Gzip bomb: small compressed payload expanding past maxBytes rejected.
	var bomb bytes.Buffer
	bw := gzip.NewWriter(&bomb)
	_, _ = bw.Write(bytes.Repeat([]byte("A"), 4096))
	_ = bw.Close()
	bombReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:4318/hook", bytes.NewReader(bomb.Bytes()))
	bombReq.Header.Set("Content-Encoding", "gzip")
	if _, tooLarge, err := readRequestBody(bombReq, 512); err != nil || !tooLarge {
		t.Fatalf("expected tooLarge=true for gzip bomb, got tooLarge=%v err=%v", tooLarge, err)
	}

	// 3. Multistream disabled: only first gzip member is read.
	var multi bytes.Buffer
	w1 := gzip.NewWriter(&multi)
	_, _ = w1.Write([]byte(`{"first":true}`))
	_ = w1.Close()
	w2 := gzip.NewWriter(&multi)
	_, _ = w2.Write([]byte(`{"second":true}`))
	_ = w2.Close()
	multiReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:4318/hook", bytes.NewReader(multi.Bytes()))
	multiReq.Header.Set("Content-Encoding", "gzip")
	gotBody, tooLarge, err := readRequestBody(multiReq, 4096)
	if err != nil || tooLarge {
		t.Fatalf("unexpected multistream read error: tooLarge=%v err=%v", tooLarge, err)
	}
	if string(gotBody) != `{"first":true}` {
		t.Fatalf("expected Multistream(false) to return only first member, got %q", string(gotBody))
	}
}

func TestOTLPCardinalityLimits(t *testing.T) {
	recv := New("127.0.0.1:4318", "dev-1", nil)
	h := recv.Handler()

	// 1. JSON > maxOTLPAttrsPerEntity on resource attributes -> 413.
	var attrs []string
	for i := 0; i <= maxOTLPAttrsPerEntity; i++ {
		attrs = append(attrs, fmt.Sprintf(`{"key":"k%d","value":{"stringValue":"v"}}`, i))
	}
	tooManyAttrsJSON := fmt.Sprintf(`{"resourceMetrics":[{"resource":{"attributes":[%s]},"scopeMetrics":[]}]}`, strings.Join(attrs, ","))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, newJSONPostRequest("/v1/metrics", strings.NewReader(tooManyAttrsJSON)))
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("too many JSON resource attrs: expected 413, got %d", w.Code)
	}

	// 2. JSON > maxOTLPRecordsPerRequest -> 413.
	var dps []string
	for i := 0; i <= maxOTLPRecordsPerRequest; i++ {
		dps = append(dps, fmt.Sprintf(`{"timeUnixNano":"%d","asInt":"1","attributes":[{"key":"model","value":{"stringValue":"gpt-4o"}}]}`, 1733054400000000000+int64(i)))
	}
	tooManyRecsJSON := fmt.Sprintf(`{"resourceMetrics":[{"scopeMetrics":[{"metrics":[{"name":"gen_ai.token.usage","sum":{"aggregationTemporality":1,"dataPoints":[%s]}}]}]}]}`, strings.Join(dps, ","))
	w = httptest.NewRecorder()
	h.ServeHTTP(w, newJSONPostRequest("/v1/metrics", strings.NewReader(tooManyRecsJSON)))
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("too many JSON records: expected 413, got %d", w.Code)
	}

	// 3. Protobuf > maxOTLPAttrsPerEntity -> 413.
	var resMsg []byte
	for i := 0; i <= maxOTLPAttrsPerEntity; i++ {
		resMsg = appendProtoBytes(resMsg, 1, encodeProtoKV(fmt.Sprintf("k%d", i), "v"))
	}
	rmMsg := appendProtoBytes(nil, 1, resMsg)
	pbPayload := appendProtoBytes(nil, 1, rmMsg)
	pbReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:4318/v1/metrics", bytes.NewReader(pbPayload))
	pbReq.Header.Set("Content-Type", "application/x-protobuf")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, pbReq)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("too many protobuf attrs: expected 413, got %d", w.Code)
	}

	// 4. Traces > maxOTLPAttrsPerEntity -> 413.
	tooManyTraceAttrs := fmt.Sprintf(`{"resourceSpans":[{"resource":{"attributes":[%s]},"scopeSpans":[]}]}`, strings.Join(attrs, ","))
	w = httptest.NewRecorder()
	h.ServeHTTP(w, newJSONPostRequest("/v1/traces", strings.NewReader(tooManyTraceAttrs)))
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("too many trace attrs: expected 413, got %d", w.Code)
	}

	// 5. Logs > maxOTLPAttrsPerEntity -> 413.
	tooManyLogAttrs := fmt.Sprintf(`{"resourceLogs":[{"resource":{"attributes":[%s]},"scopeLogs":[]}]}`, strings.Join(attrs, ","))
	w = httptest.NewRecorder()
	h.ServeHTTP(w, newJSONPostRequest("/v1/logs", strings.NewReader(tooManyLogAttrs)))
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("too many log attrs: expected 413, got %d", w.Code)
	}
}

func TestOTLPCumulativeWatermarkNotMutatedOnInvalidSamples(t *testing.T) {
	var got []protocol.UsageRecordDTO
	recv := New("127.0.0.1:4318", "dev-1", func(recs []protocol.UsageRecordDTO) {
		got = append(got, recs...)
	})

	send := func(val, ts int64) {
		raw := buildOTLPSumJSON("claude-code", 2, map[string]any{
			"timeUnixNano": ts,
			"asInt":        val,
			"attributes": []any{
				map[string]any{"key": "gen_ai.request.model", "value": map[string]any{"stringValue": "claude-sonnet-4"}},
				map[string]any{"key": "gen_ai.token.type", "value": map[string]any{"stringValue": "input"}},
				map[string]any{"key": "session.id", "value": map[string]any{"stringValue": "sess-wm-guard"}},
			},
		})
		w := httptest.NewRecorder()
		recv.Handler().ServeHTTP(w, newJSONPostRequest("/v1/metrics", bytes.NewReader(raw)))
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
		}
	}

	baseTS := time.Date(2025, 12, 1, 12, 0, 0, 0, time.UTC).UnixNano()
	send(100, baseTS) // valid baseline -> delta 100

	// Poison attempt 1: future timestamp (+48h) with huge cumulative value.
	futureTS := time.Now().UTC().Add(48 * time.Hour).UnixNano()
	send(500000, futureTS)

	// Poison attempt 2: token count exceeding MaxTokenCount.
	send(protocol.MaxTokenCount+1, baseTS+10)

	// Poison attempt 3: negative timestamp.
	send(999, -100)

	// Next valid sample should still compute delta against baseline 100, not poisoned watermark!
	send(150, baseTS+20)

	if len(got) != 2 || got[0].InputTokens != 100 || got[1].InputTokens != 50 {
		t.Fatalf("expected [100, 50] without watermark poisoning, got %+v", got)
	}
}

func TestReceiverHostAllowsOnlyActualBoundLoopbackIP(t *testing.T) {
	validHook := `{"model":"gpt-4o","input_tokens":10}`
	cases := []struct {
		listen string
		host   string
		want   int
	}{
		{"127.0.0.2:4318", "127.0.0.2:4318", http.StatusOK},
		{"127.0.0.2:4318", "127.0.0.2", http.StatusOK},
		{"127.0.0.2:4318", "localhost:4318", http.StatusOK},
		{"127.0.0.2:4318", "127.0.0.3:4318", http.StatusForbidden},
		{"127.0.0.2:4318", "evil.example.com:4318", http.StatusForbidden},
		{"127.0.0.1:4318", "127.0.0.2:4318", http.StatusForbidden},
		{"[::1]:4318", "[::1]:4318", http.StatusOK},
		{"[::1]:4318", "127.0.0.2:4318", http.StatusForbidden},
	}
	for _, tc := range cases {
		h := New(tc.listen, "dev-1", nil).Handler()
		req := newJSONPostRequest("/hook", strings.NewReader(validHook))
		req.Host = tc.host
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != tc.want {
			t.Fatalf("listen=%q Host=%q: expected %d, got %d: %s", tc.listen, tc.host, tc.want, w.Code, w.Body.String())
		}
	}
}

func TestReceiverRejectsMalformedGzipAndReusesReaderSafely(t *testing.T) {
	gzipMember := func(payload []byte) []byte {
		var compressed bytes.Buffer
		zw := gzip.NewWriter(&compressed)
		if _, err := zw.Write(payload); err != nil {
			t.Fatalf("gzip write: %v", err)
		}
		if err := zw.Close(); err != nil {
			t.Fatalf("gzip close: %v", err)
		}
		return compressed.Bytes()
	}

	payload := []byte(`{"model":"gpt-4o","input_tokens":1}`)
	h := New("127.0.0.1:4318", "dev-1", nil).Handler()

	malformed := gzipMember(payload)
	malformed = malformed[:len(malformed)-1]
	request := newJSONPostRequest("/hook", bytes.NewReader(malformed))
	request.Header.Set("Content-Encoding", "gzip")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, request)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("truncated gzip: expected 400, got %d: %s", w.Code, w.Body.String())
	}

	request = newJSONPostRequest("/hook", bytes.NewReader(gzipMember(payload)))
	request.Header.Set("Content-Encoding", "gzip")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, request)
	if w.Code != http.StatusOK {
		t.Fatalf("valid gzip after failures: expected 200, got %d: %s", w.Code, w.Body.String())
	}
}

func TestReceiverRejectsGzipAfterDecompressionLimit(t *testing.T) {
	var compressed bytes.Buffer
	zw := gzip.NewWriter(&compressed)
	if _, err := zw.Write(bytes.Repeat([]byte("x"), maxBodyBytes+1)); err != nil {
		t.Fatalf("gzip write: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}

	request := newJSONPostRequest("/hook", bytes.NewReader(compressed.Bytes()))
	request.Header.Set("Content-Encoding", "gzip")
	w := httptest.NewRecorder()
	New("127.0.0.1:4318", "dev-1", nil).Handler().ServeHTTP(w, request)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("decompressed body: expected 413, got %d: %s", w.Code, w.Body.String())
	}
}

func TestCumulativeWatermarkCapacityAndConcurrentAccess(t *testing.T) {
	recv := New("127.0.0.1:4318", "dev-1", nil)
	const workers = maxCumulativeEntries + 64
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			recv.cumMu.Lock()
			defer recv.cumMu.Unlock()
			_, wm, ok := recv.computeCumulativeDelta(nil, fmt.Sprintf("otlp:test-%d", i), 1, int64(i+1))
			if !ok {
				t.Errorf("watermark %d was unexpectedly rejected", i)
				return
			}
			recv.commitCumulativeWatermark(nil, fmt.Sprintf("otlp:test-%d", i), wm)
		}()
	}
	wg.Wait()

	recv.cumMu.Lock()
	got := len(recv.cumState)
	recv.cumMu.Unlock()
	if got > maxCumulativeEntries {
		t.Fatalf("cumulative watermark map exceeded cap: got %d, cap %d", got, maxCumulativeEntries)
	}

	recv.cumMu.Lock()
	_, wm, ok := recv.computeCumulativeDelta(nil, "otlp:rollback", 100, 1)
	if !ok {
		recv.cumMu.Unlock()
		t.Fatal("initial cumulative watermark was rejected")
	}
	recv.commitCumulativeWatermark(nil, "otlp:rollback", wm)
	delta, wm, ok := recv.computeCumulativeDelta(nil, "otlp:rollback", 25, 2)
	recv.commitCumulativeWatermark(nil, "otlp:rollback", wm)
	recv.cumMu.Unlock()
	if !ok || delta != 25 {
		t.Fatalf("counter rollback should reset watermark: delta=%d ok=%v", delta, ok)
	}
}

func TestReadRequestBodyGzipHeaderLimit(t *testing.T) {
	const gzipHeaderSize = 10
	const headerLimit = 512
	header := make([]byte, gzipHeaderSize+headerLimit+1+1)
	header[0] = 0x1f
	header[1] = 0x8b
	header[2] = 0x08
	header[3] = 0x10 // FCOMMENT
	header[9] = 0xff
	for i := gzipHeaderSize; i < len(header)-1; i++ {
		header[i] = 'a'
	}

	source := bytes.NewReader(header)
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:4318/hook", source)
	req.Header.Set("Content-Encoding", "gzip")
	body, tooLarge, err := readRequestBody(req, headerLimit)
	if err != nil {
		t.Fatalf("oversized gzip header: unexpected error: %v, remaining=%d", err, source.Len())
	}
	if !tooLarge || body != nil {
		t.Fatalf("oversized gzip header: body=%v tooLarge=%v, want nil and true", body, tooLarge)
	}
}

func TestOTLPParserRejectsInvalidTimestampsAndValues(t *testing.T) {
	zero := 0.0
	one := 1.0
	for name, value := range map[string]any{
		"overflow": json.Number("9223372036854775808"),
		"nan":      zero / zero,
		"infinity": one / zero,
		"fraction": json.Number("1.5"),
	} {
		t.Run(name, func(t *testing.T) {
			if got, ok := parseNanoValue(value); ok || got != 0 {
				t.Fatalf("parseNanoValue(%v) = (%d, %v), want (0, false)", value, got, ok)
			}
		})
	}

	if got := extractDataPointInt64(otlpDataPoint{AsInt: json.Number("9223372036854775807")}); got != 9223372036854775807 {
		t.Fatalf("large asInt lost precision: got %d", got)
	}
	if got := extractDataPointInt64(otlpDataPoint{AsInt: json.Number("-1")}); got != -1 {
		t.Fatalf("negative asInt = %d, want -1", got)
	}
	inf := one / zero
	if got := extractDataPointInt64(otlpDataPoint{AsDouble: &inf}); got != -1 {
		t.Fatalf("infinite asDouble = %d, want -1", got)
	}
}

func TestOTLPProtoRejectsMalformedTagsAndVarints(t *testing.T) {
	cases := [][]byte{
		{0},
		{0x80},
		bytes.Repeat([]byte{0x80}, 11),
	}
	for i, data := range cases {
		if _, err := decodeOTLPMetricsProto(data); err == nil {
			t.Fatalf("case %d: malformed protobuf was accepted", i)
		}
	}
}

func TestOTLPMetricsRejectsTooManyRecordsInMemory(t *testing.T) {
	points := make([]any, maxOTLPRecordsPerRequest+1)
	for i := range points {
		points[i] = map[string]any{
			"timeUnixNano": "0",
			"asInt":        "1",
			"attributes": []any{
				map[string]any{
					"key":   "gen_ai.request.model",
					"value": map[string]any{"stringValue": "model"},
				},
			},
		}
	}
	payload := map[string]any{
		"resourceMetrics": []any{
			map[string]any{
				"scopeMetrics": []any{
					map[string]any{
						"metrics": []any{
							map[string]any{
								"name":  "token_usage",
								"gauge": map[string]any{"dataPoints": points},
							},
						},
					},
				},
			},
		},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	req := newJSONPostRequest("/v1/metrics", bytes.NewReader(body))
	w := httptest.NewRecorder()
	New("127.0.0.1:4318", "dev-1", nil).Handler().ServeHTTP(w, req)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("too many records: got status %d, want %d", w.Code, http.StatusRequestEntityTooLarge)
	}
}

func TestOTLPProtoInt64VarintEndToEnd(t *testing.T) {
	var got []protocol.UsageRecordDTO
	recv := New("", "proto-varint", func(records []protocol.UsageRecordDTO) {
		got = append(got, records...)
	})

	dataPoint := appendProtoFixed64(nil, 3, 1765000005000000000)
	dataPoint = append(dataPoint, 0x30, 0xcd, 0x02) // Field 6, int64 varint 333.
	dataPoint = appendProtoBytes(dataPoint, 7, encodeProtoKV("gen_ai.request.model", "model-varint"))
	sum := appendProtoBytes(nil, 1, dataPoint)
	// Standard OTLP NumberDataPoint.as_int is sfixed64.
	fixed := appendProtoFixed64(nil, 3, 1765000005000000001)
	fixed = appendProtoFixed64(fixed, 6, 257)
	fixed = appendProtoBytes(fixed, 7, encodeProtoKV("model", "model-fixed"))
	sum = appendProtoBytes(sum, 1, fixed)
	sum = appendProtoVarint(sum, uint64(2<<3|wireVarint))
	sum = appendProtoVarint(sum, 1)
	metric := appendProtoBytes(nil, 1, []byte("gen_ai.client.token.usage"))
	metric = appendProtoBytes(metric, 7, sum)
	scope := appendProtoBytes(nil, 2, metric)
	resource := appendProtoBytes(nil, 1, encodeProtoKV("service.name", "service-varint"))
	resourceMetrics := appendProtoBytes(nil, 1, resource)
	resourceMetrics = appendProtoBytes(resourceMetrics, 2, scope)
	payload := appendProtoBytes(nil, 1, resourceMetrics)

	req := httptest.NewRequest(http.MethodPost, "/v1/metrics", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/x-protobuf")
	w := httptest.NewRecorder()
	recv.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("protobuf status=%d body=%s", w.Code, w.Body.String())
	}
	if len(got) != 2 || got[0].InputTokens != 333 || got[0].Model != "model-varint" ||
		got[1].InputTokens != 257 || got[1].Model != "model-fixed" {
		t.Fatalf("unexpected protobuf counts: %+v", got)
	}
	negative := appendProtoVarint([]byte{0x30}, ^uint64(0))
	if dp, err := decodeOTLPNumberDataPoint(negative); err != nil || dp.AsInt != int64(-1) {
		t.Fatalf("signed varint: got %v, err %v", dp.AsInt, err)
	}
	if _, err := decodeOTLPNumberDataPoint([]byte{0x30, 0x80}); err == nil {
		t.Fatal("accepted truncated as_int varint")
	}
}

func TestOTLPJSONRejectsNonIntegralAndMultipleValueMembers(t *testing.T) {
	fraction := 1.5
	integer := 2.0
	for name, point := range map[string]otlpDataPoint{
		"missing value":           {},
		"rounded fraction":        {AsInt: json.Number("1.00000000000000001")},
		"rounded string":          {AsInt: "1.00000000000000001"},
		"negative exponent":       {AsInt: json.Number("123e-2")},
		"underflow":               {AsInt: json.Number("1e-400")},
		"overflow":                {AsInt: json.Number("1e400")},
		"fractional asInt":        {AsInt: json.Number("1.5")},
		"fractional asInt string": {AsInt: "1.5"},
		"malformed asInt string":  {AsInt: "invalid"},
		"invalid asInt type":      {AsInt: true},
		"fractional asDouble":     {AsDouble: &fraction},
		"multiple members":        {AsInt: json.Number("2"), AsDouble: &integer},
	} {
		t.Run(name, func(t *testing.T) {
			if got := extractDataPointInt64(point); got != -1 {
				t.Fatalf("extractDataPointInt64 = %d, want rejected value -1", got)
			}
		})
	}

	var got []protocol.UsageRecordDTO
	recv := New("", "json-values", func(records []protocol.UsageRecordDTO) {
		got = append(got, records...)
	})
	send := func(timestamp int64, point map[string]any) {
		t.Helper()
		point["timeUnixNano"] = timestamp
		point["attributes"] = []any{
			map[string]any{"key": "gen_ai.request.model", "value": map[string]any{"stringValue": "model-values"}},
			map[string]any{"key": "gen_ai.token.type", "value": map[string]any{"stringValue": "input"}},
		}
		body := buildOTLPSumJSON("service-values", otlpTempCumulative, point)
		w := httptest.NewRecorder()
		recv.Handler().ServeHTTP(w, newJSONPostRequest("/v1/metrics", bytes.NewReader(body)))
		if w.Code != http.StatusOK {
			t.Fatalf("metrics status=%d body=%s", w.Code, w.Body.String())
		}
	}
	send(1, map[string]any{"asInt": json.Number("1.0e1")})
	send(2, map[string]any{"asInt": json.Number("1.5")})
	send(3, map[string]any{"asInt": 0, "asDouble": 2})
	send(4, map[string]any{"asDouble": 2.5})
	send(5, map[string]any{"asInt": "invalid"})
	send(6, map[string]any{})
	send(7, map[string]any{"asDouble": 12.0})
	send(8, map[string]any{"asInt": 0})
	// Above the old total, so ignoring the explicit zero would yield only 1.
	send(9, map[string]any{"asInt": json.Number("1300e-2")})
	if len(got) != 3 || got[0].InputTokens != 10 || got[1].InputTokens != 2 ||
		got[1].RecordedAt.UnixNano() != 7 || got[2].InputTokens != 13 {
		t.Fatalf("unexpected accepted JSON values: %+v", got)
	}
}

func TestOTLPCumulativeTimestampAndCounterRollbackIsIgnored(t *testing.T) {
	recv := New("", "watermark-reset", nil)
	const key = "otlp:rollback-test"
	recv.cumMu.Lock()
	defer recv.cumMu.Unlock()
	_, watermark, ok := recv.computeCumulativeDelta(nil, key, 100, 200)
	if !ok {
		t.Fatal("initial cumulative sample was rejected")
	}
	recv.commitCumulativeWatermark(nil, key, watermark)
	if _, _, ok := recv.computeCumulativeDelta(nil, key, 30, 100); ok {
		t.Fatal("timestamp and counter rollback should be ignored for the same stream")
	}
	if delta, _, ok := recv.computeCumulativeDelta(nil, key, 110, 201); !ok || delta != 10 {
		t.Fatalf("delta after stale sample = %d, accepted = %v", delta, ok)
	}
}

func TestReceiverAuthAcceptsExactTokenAndRejectsDifferentLengths(t *testing.T) {
	token := strings.Repeat("t", 48)
	recv := New("", "auth-length", nil)
	recv.SetAuthToken(token)
	h := recv.Handler()
	request := func(candidate string) int {
		req := newJSONPostRequest("/hook", strings.NewReader(`{"model":"model-auth","input_tokens":1}`))
		req.Header.Set("X-TokenPulse-Token", candidate)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code
	}
	if got := request(token); got != http.StatusOK {
		t.Fatalf("exact token status=%d, want %d", got, http.StatusOK)
	}
	if got := request(token[:len(token)-1]); got != http.StatusUnauthorized {
		t.Fatalf("short token status=%d, want %d", got, http.StatusUnauthorized)
	}
	if got := request(token + "x"); got != http.StatusUnauthorized {
		t.Fatalf("long token status=%d, want %d", got, http.StatusUnauthorized)
	}
	if got := request(token[1:] + "x"); got != http.StatusUnauthorized {
		t.Fatalf("same-length mismatch status=%d, want %d", got, http.StatusUnauthorized)
	}
	recv.SetAuthToken(" ")
	if got := request(""); got != http.StatusOK {
		t.Fatalf("disabled auth status=%d, want %d", got, http.StatusOK)
	}
}
