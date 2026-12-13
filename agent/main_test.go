package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TJRedwolf/tokenpulse/agent/adapters"
	"github.com/TJRedwolf/tokenpulse/agent/config"
	"github.com/TJRedwolf/tokenpulse/agent/store"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

func makeTestUsageRecords(n int) []protocol.UsageRecordDTO {
	recs := make([]protocol.UsageRecordDTO, n)
	now := time.Now().UTC()
	for i := 0; i < n; i++ {
		recs[i] = protocol.UsageRecordDTO{
			DedupKey:    protocol.MakeDedupKey("dev-test", "claude-code", "sess-1", fmt.Sprintf("msg-%d", i)),
			Tool:        "claude-code",
			Model:       "claude-sonnet-4",
			InputTokens: int64(i + 1),
			RecordedAt:  now,
		}
	}
	return recs
}

func TestIdleAgentRetriesRestoredQueue(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	st.Enqueue(makeTestUsageRecords(1))
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_HOST_HOME", dir)
	t.Setenv("AGENT_SCAN_ROOTS", t.TempDir())
	t.Setenv("TOKENPULSE_STATE_PATH", path)
	t.Setenv("TOKENPULSE_LISTEN", "")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var uploads atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/tokenpulse/ingest" {
			if uploads.Add(1) == 1 {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			fmt.Fprint(w, `{"accepted":1}`)
			return
		}
		fmt.Fprint(w, `{}`)
		if uploads.Load() >= 2 {
			if saved, err := store.Open(path); err == nil && saved.QueueLen() == 0 {
				cancel()
			}
		}
	}))
	defer srv.Close()
	if err := runAgent(ctx, []string{"--config", filepath.Join(dir, "agent.yaml"), "--url", srv.URL, "--token", "fixture", "--interval", "50ms"}); err != nil {
		t.Fatal(err)
	}
	if ctx.Err() != context.Canceled || uploads.Load() != 2 {
		t.Fatalf("idle upload attempts %d, exit %v", uploads.Load(), ctx.Err())
	}
}

func TestAgentCorrectsFirstRejectedToken(test *testing.T) {
	dir := test.TempDir()
	path := filepath.Join(dir, "state.json")
	test.Setenv("AGENT_HOST_HOME", dir)
	test.Setenv("AGENT_SCAN_ROOTS", test.TempDir())
	test.Setenv("TOKENPULSE_STATE_PATH", path)
	test.Setenv("TOKENPULSE_LISTEN", "")
	ctx, cancel := context.WithTimeout(test.Context(), 5*time.Second)
	defer cancel()
	var rejections, started atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get("Authorization") == "Bearer incorrect" {
			rejections.Add(1)
			writer.WriteHeader(http.StatusUnauthorized)
			return
		}
		var heartbeat protocol.HeartbeatRequest
		if request.URL.Path != "/api/tokenpulse/heartbeat" || json.NewDecoder(request.Body).Decode(&heartbeat) != nil {
			test.Error("expected heartbeat before starting collection")
			return
		}
		_ = json.NewEncoder(writer).Encode(protocol.HeartbeatResponse{OK: true, DeviceID: "fixture"})
		if heartbeat.DeviceID != "" && !heartbeat.Offline {
			started.Add(1)
			cancel()
		}
	}))
	defer server.Close()
	run := func(token string) error {
		return runAgent(ctx, []string{"--config", filepath.Join(dir, "agent.yaml"), "--url", server.URL, "--token", token})
	}
	if err := run("incorrect"); err == nil || rejections.Load() != 1 {
		test.Fatalf("expected an initial 401 before startup: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		test.Fatalf("first rejected token must not create a persistent binding: %v", err)
	}
	legacy, err := store.Open(path)
	if err != nil {
		test.Fatal(err)
	}
	legacy.BindTarget(protocol.HashOneWay(server.URL + "|incorrect"))
	if err := legacy.Save(); err != nil {
		test.Fatal(err)
	}
	if err := run("corrected"); err != nil || started.Load() != 1 {
		test.Fatalf("correcting credentials did not start the agent: %v", err)
	}
	saved, err := store.Open(path)
	if err != nil {
		test.Fatal(err)
	}
	if saved.CanInitializeTarget() || saved.BindTarget(protocol.HashOneWay(server.URL+"|corrected")) || saved.DeviceID() != legacy.DeviceID() {
		test.Fatal("corrected device binding was not persisted")
	}
}

func TestAgentConfirmsRotationBeforeUpload(test *testing.T) {
	for _, scenario := range []struct {
		name      string
		deviceID  string
		legacy    bool
		denied    bool
		cancel    bool
		canResume bool
	}{
		{name: "rotation", deviceID: "original", canResume: true},
		{name: "another device", deviceID: "different"},
		{name: "old Hub"},
		{name: "unverified legacy binding", deviceID: "original", legacy: true},
		{name: "invalid credentials", denied: true},
		{name: "interrupted confirmation", cancel: true},
	} {
		test.Run(scenario.name, func(test *testing.T) {
			dir := test.TempDir()
			path := filepath.Join(dir, "state.json")
			test.Setenv("AGENT_HOST_HOME", dir)
			test.Setenv("AGENT_SCAN_ROOTS", test.TempDir())
			test.Setenv("TOKENPULSE_STATE_PATH", path)
			test.Setenv("TOKENPULSE_LISTEN", "")
			state, err := store.Open(path)
			if err != nil {
				test.Fatal(err)
			}
			localID := state.DeviceID()
			ctx, cancel := context.WithTimeout(test.Context(), 5*time.Second)
			defer cancel()
			var confirmed atomic.Bool
			var uploads atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				switch request.URL.Path {
				case "/api/tokenpulse/heartbeat":
					if scenario.denied {
						writer.WriteHeader(http.StatusUnauthorized)
						return
					}
					if scenario.cancel {
						cancel()
						return
					}
					confirmed.Store(scenario.canResume)
					_ = json.NewEncoder(writer).Encode(protocol.HeartbeatResponse{OK: true, DeviceID: scenario.deviceID})
					if uploads.Load() > 0 {
						if saved, err := store.Open(path); err == nil && saved.QueueLen() == 0 {
							cancel()
						}
					}
				case "/api/tokenpulse/ingest":
					uploads.Add(1)
					var batch protocol.IngestBatchRequest
					if !confirmed.Load() || json.NewDecoder(request.Body).Decode(&batch) != nil || batch.DeviceID != localID || len(batch.Records) != 1 {
						test.Error("upload before confirmation or incorrect local identity/queue")
					}
					fmt.Fprint(writer, `{"accepted":1}`)
				}
			}))
			defer server.Close()
			priorHash := protocol.HashOneWay(server.URL + "|prior")
			state.BindTarget(priorHash)
			if !scenario.legacy {
				if err := confirmHubDevice(state, server.URL, priorHash, &protocol.HeartbeatResponse{OK: true, DeviceID: "original"}); err != nil {
					test.Fatal(err)
				}
			}
			state.Enqueue(makeTestUsageRecords(1))
			if err := state.Save(); err != nil {
				test.Fatal(err)
			}
			err = runAgent(ctx, []string{"--config", filepath.Join(dir, "agent.yaml"), "--url", server.URL, "--token", "replacement", "--interval", "50ms"})
			if ctx.Err() == context.DeadlineExceeded || (err == nil) != (scenario.canResume || scenario.cancel) {
				test.Fatalf("unexpected exit: %v, context %v", err, ctx.Err())
			}
			saved, err := store.Open(path)
			if err != nil {
				test.Fatal(err)
			}
			if saved.DeviceID() != localID || saved.BindTarget(priorHash) != scenario.canResume {
				test.Fatal("unexpected local identity or target change")
			}
			if scenario.canResume {
				if uploads.Load() != 1 || saved.QueueLen() != 0 || saved.BindTarget(protocol.HashOneWay(server.URL+"|replacement")) {
					test.Fatal("same device must resume and flush once")
				}
			} else if uploads.Load() != 0 || saved.QueueLen() != 1 {
				test.Fatal("unconfirmed rotation lost or sent queued usage")
			}
		})
	}
}

func TestEnqueueCollectedStreamsLargeBackfillWithoutDrops(t *testing.T) {
	st, err := store.OpenWithMaxQueue(filepath.Join(t.TempDir(), "state.json"), 10)
	if err != nil {
		t.Fatalf("OpenWithMaxQueue: %v", err)
	}

	recs := makeTestUsageRecords(35)
	var uploaded []int64
	drain := func(context.Context) {
		for {
			batch, tok := st.PeekBatchWithToken(5)
			if len(batch) == 0 {
				return
			}
			for _, item := range batch {
				uploaded = append(uploaded, item.InputTokens)
			}
			st.AckBatchToken(tok, len(batch))
		}
	}

	triggerCalled := false
	enqueueCollected(context.Background(), st, st.BeginCollection("fixture", store.ToolRoots), true, drain, func() {
		triggerCalled = true
		drain(context.Background())
	}, recs)

	if !triggerCalled {
		t.Fatal("expected triggerFlush to be called")
	}
	if st.QueueLen() != 0 {
		t.Fatalf("expected empty queue after streaming flush, got %d", st.QueueLen())
	}
	if len(uploaded) != len(recs) {
		t.Fatalf("expected %d uploaded records without drops, got %d", len(recs), len(uploaded))
	}
	for i, got := range uploaded {
		want := int64(i + 1)
		if got != want {
			t.Fatalf("uploaded[%d] = %d, want %d", i, got, want)
		}
	}
}

func TestEnqueueCollectedStopsFlushingWhenHubUnreachable(t *testing.T) {
	st, err := store.OpenWithMaxQueue(filepath.Join(t.TempDir(), "state.json"), 10)
	if err != nil {
		t.Fatalf("OpenWithMaxQueue: %v", err)
	}

	recs := makeTestUsageRecords(35)
	flushCalls := 0
	noopFlush := func(context.Context) {
		flushCalls++
	}

	enqueueCollected(context.Background(), st, st.BeginCollection("fixture", store.ToolRoots), true, noopFlush, func() {}, recs)

	if flushCalls > 1 {
		t.Fatalf("expected flushFn to be called at most once when unreachable, got %d", flushCalls)
	}
	if st.QueueLen() != 10 {
		t.Fatalf("expected bounded queue length 10, got %d", st.QueueLen())
	}
	rem := st.PeekBatch(10)
	if len(rem) != 10 || rem[0].InputTokens != 26 || rem[9].InputTokens != 35 {
		t.Fatalf("expected last 10 records [26..35], got first=%d last=%d len=%d", rem[0].InputTokens, rem[len(rem)-1].InputTokens, len(rem))
	}
}

func TestDirWatcherHandlesFileRootsAndSQLiteSidecars(t *testing.T) {
	dir := t.TempDir()
	dbFile := filepath.Join(dir, "state.vscdb")
	if err := os.WriteFile(dbFile, []byte("sqlite"), 0o600); err != nil {
		t.Fatal(err)
	}

	dw, err := newDirWatcher(16)
	if err != nil {
		t.Fatalf("newDirWatcher: %v", err)
	}
	defer dw.close()

	dw.refresh([]adapters.DetectResult{
		{
			Tool:     protocol.ToolCursor,
			Detected: true,
			Readable: true,
			Paths:    []string{dbFile},
		},
	})

	dw.mu.Lock()
	_, watchingParent := dw.watched[filepath.Clean(dir)]
	dw.mu.Unlock()
	if !watchingParent {
		t.Fatalf("expected parent dir %s to be watched for file-level root %s", dir, dbFile)
	}

	all := []adapters.AgentAdapter{&adapters.CursorAdapter{}, &adapters.ClaudeCodeAdapter{}}
	matchedDirect := dw.matchingAdapters([]string{dbFile}, all)
	if len(matchedDirect) != 1 || matchedDirect[0].Name() != protocol.ToolCursor {
		t.Fatalf("expected cursor adapter matched on direct file event, got %+v", matchedDirect)
	}
	matchedWal := dw.matchingAdapters([]string{dbFile + "-wal"}, all)
	if len(matchedWal) != 1 || matchedWal[0].Name() != protocol.ToolCursor {
		t.Fatalf("expected cursor adapter matched on -wal sidecar event, got %+v", matchedWal)
	}
}

func TestBuildAdaptersDisabledToolsAndRedactSchemaValue(t *testing.T) {
	cfg := &config.Config{
		DisabledTools: []string{protocol.ToolCursor, protocol.ToolZed},
	}
	list := buildAdapters(cfg)
	for _, a := range list {
		if a.Name() == protocol.ToolCursor || a.Name() == protocol.ToolZed {
			t.Fatalf("expected disabled tool %q to be excluded", a.Name())
		}
	}

	raw := map[string]any{
		"prompt": "super secret user prompt and sk-123456",
		"usage": map[string]any{
			"input_tokens": float64(42),
		},
		"items": []any{"secret1", "secret2"},
	}
	redacted := redactSchemaValue(raw, 0).(map[string]any)
	if redacted["prompt"] != "<string:len=38>" {
		t.Fatalf("expected prompt string to be strictly redacted, got %v", redacted["prompt"])
	}
	items := redacted["items"].([]any)
	if len(items) != 2 || items[0] != "<array:len=2>" || items[1] != "<string:len=7>" {
		t.Fatalf("unexpected redacted array: %+v", items)
	}
}
