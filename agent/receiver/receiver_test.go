package receiver

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
