package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

func TestClientHeartbeatAndIngestWithRetry(t *testing.T) {
	var ingestAttempts atomic.Int32
	var gotAuth string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		switch r.URL.Path {
		case "/api/tokenpulse/heartbeat":
			_ = json.NewEncoder(w).Encode(protocol.HeartbeatResponse{OK: true, ServerTime: time.Now().UTC()})
		case "/api/tokenpulse/ingest":
			if ingestAttempts.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			var req protocol.IngestBatchRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(protocol.IngestBatchResponse{Accepted: len(req.Records)})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli := New(srv.URL, "secret-device-token")
	cli.baseDelay = 5 * time.Millisecond

	hb, err := cli.Heartbeat(context.Background(), protocol.HeartbeatRequest{
		DeviceID:   "dev-1",
		DeviceName: "laptop",
		Timestamp:  time.Now().UTC(),
	})
	if err != nil || !hb.OK {
		t.Fatalf("Heartbeat failed: %v, resp=%+v", err, hb)
	}
	if gotAuth != "Bearer secret-device-token" {
		t.Fatalf("expected Bearer auth header, got %q", gotAuth)
	}

	resp, err := cli.Ingest(context.Background(), "dev-1", []protocol.UsageRecordDTO{
		{
			DedupKey:    protocol.MakeDedupKey("dev-1", "claude-code", "s1", "m1"),
			Tool:        "claude-code",
			Model:       "claude-sonnet-4",
			InputTokens: 10,
			RecordedAt:  time.Now().UTC(),
		},
	})
	if err != nil {
		t.Fatalf("Ingest failed: %v", err)
	}
	if resp.Accepted != 1 || ingestAttempts.Load() != 2 {
		t.Fatalf("unexpected ingest outcome: resp=%+v attempts=%d", resp, ingestAttempts.Load())
	}
}
