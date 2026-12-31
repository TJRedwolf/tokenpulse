package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/TJRedwolf/tokenpulse/agent/adapters"
	"github.com/TJRedwolf/tokenpulse/agent/client"
	"github.com/TJRedwolf/tokenpulse/agent/config"
	"github.com/TJRedwolf/tokenpulse/agent/store"
	"github.com/TJRedwolf/tokenpulse/agent/updater"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/fsnotify/fsnotify"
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

func TestCollectionMonitor(test *testing.T) {
	list := append(adapters.DefaultAdapters(), adapters.NewCustomRulesAdapter(nil))
	if all := newCollectionMonitor(list, time.Minute).snapshot(0); all == nil || len(all.Tools) != len(list) {
		test.Fatal("expected a unique allowed identifier for each registered adapter")
	}
	monitor := newCollectionMonitor([]adapters.AgentAdapter{&adapters.ClaudeCodeAdapter{}}, 30*time.Second)
	check := func(status string) protocol.ToolHealth {
		test.Helper()
		snapshot := monitor.snapshot(5)
		if snapshot == nil || len(snapshot.Tools) != 1 || snapshot.PendingRecords != 5 || snapshot.HeartbeatIntervalMS != 30000 {
			test.Fatalf("invalid snapshot: %+v", snapshot)
		}
		if snapshot.Tools[0].Status != status {
			test.Fatalf("expected %s, got %+v", status, snapshot.Tools[0])
		}
		return snapshot.Tools[0]
	}
	check(protocol.HealthUnknown)
	const name = protocol.ToolClaudeCode
	roots := config.ScanRootsConfig{}
	monitor.detected([]adapters.DetectResult{{Tool: name}}, roots)
	check(protocol.HealthNotFound)
	monitor.detected([]adapters.DetectResult{{Tool: name, Detected: true, Paths: []string{"excluded-path"}, Error: "excluded-error"}}, roots)
	if unreadable := check(protocol.HealthReadError); unreadable.Readable || unreadable.ReadErrors != 1 {
		test.Fatalf("incorrect detection failure: %+v", unreadable)
	}
	encoded, err := json.Marshal(monitor.snapshot(0))
	if err != nil || strings.Contains(string(encoded), "excluded-") {
		test.Fatal("unexpected raw diagnostic data")
	}
	monitor.detected([]adapters.DetectResult{{Tool: name, Detected: true, Readable: true}}, roots)
	check(protocol.HealthUnknown)
	clean := adapters.ScanDiagnostics{ParseErrors: new(int)}
	monitor.scanned(name, clean, false)
	idle := check(protocol.HealthIdle)
	if idle.LastScanAt == nil || idle.LastCollectedAt != nil || idle.ParseErrors == nil || *idle.ParseErrors != 0 {
		test.Fatalf("unexpected idle scan: %+v", idle)
	}
	invalid := adapters.ScanDiagnostics{ParseErrors: new(1)}
	monitor.scanned(name, invalid, false)
	check(protocol.HealthUnknown)
	monitor.scanned(name, invalid, false)
	check(protocol.HealthParseError)
	monitor.scanned(name, clean, false)
	check(protocol.HealthParseError)
	monitor.scanned(name, clean, true)
	success := check(protocol.HealthOK)
	if success.LastCollectedAt == nil || *success.ParseErrors != 2 || *idle.ParseErrors != 0 {
		test.Fatal("expected a successful collection without changing an earlier snapshot")
	}
	monitor.scanned(name, adapters.ScanDiagnostics{ReadErrors: 1}, false)
	if failed := check(protocol.HealthReadError); failed.ReadErrors != 2 || !failed.LastCollectedAt.Equal(*success.LastCollectedAt) {
		test.Fatal("read errors must not replace the last successful collection")
	}
	monitor.scanned(name, clean, false)
	check(protocol.HealthIdle)
}

func TestCollectionSharedRootFailure(test *testing.T) {
	list := []adapters.AgentAdapter{&adapters.ClaudeCodeAdapter{}, &adapters.CodexAdapter{}, adapters.NewKimiAdapter()}
	monitor := newCollectionMonitor(list, time.Minute)
	const root = "invalid\x00root"
	cfg := &config.Config{ScanRoots: config.ScanRootsConfig{Global: []string{root}, ByTool: map[string][]string{protocol.ToolKimi: {root}}}}
	results, _ := detectActiveTools(cfg, list)
	monitor.detected(results, cfg.ScanRoots)
	for _, adapter := range list {
		monitor.scanned(adapter.Name(), adapters.ScanDiagnostics{}, false)
	}
	snapshot := monitor.snapshot(0)
	if !snapshot.SharedRootError {
		test.Fatal("missing shared root issue")
	}
	for _, tool := range snapshot.Tools {
		if tool.Tool == protocol.ToolKimi {
			if tool.Status != protocol.HealthReadError || tool.ReadErrors != 1 {
				test.Fatal("explicit overrides must still report their own failures")
			}
		} else if tool.Status == protocol.HealthReadError || tool.ReadErrors != 0 {
			test.Fatalf("shared root error charged to %s", tool.Tool)
		}
	}
	cfg.ScanRoots.Global = []string{test.TempDir()}
	results, _ = detectActiveTools(cfg, list)
	monitor.detected(results, cfg.ScanRoots)
	if monitor.snapshot(0).SharedRootError {
		test.Fatal("shared root error not cleared on recovery")
	}
}

func TestDiagnoseSharedRoots(t *testing.T) {
	for _, tc := range []struct{ tool, log string }{
		{protocol.ToolCodex, `{"type":"token_usage_record","model":"fixture","payload":{"id":"private-id","usage":{"input_tokens":31}}}`},
		{protocol.ToolClaudeCode, `{"type":"assistant","sessionId":"private-id","message":{"id":"one","model":"fixture","usage":{"input_tokens":31}}}`},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			root, home := t.TempDir(), t.TempDir()
			path := filepath.Join(home, "state.json")
			t.Setenv("AGENT_HOST_HOME", home)
			t.Setenv("AGENT_SCAN_ROOTS", root)
			t.Setenv("TOKENPULSE_STATE_PATH", path)
			t.Setenv("TOKENPULSE_DISABLED_TOOLS", "")
			t.Setenv("TOKENPULSE_TOKEN_FILE", "")
			t.Setenv("TOKENPULSE_TOKEN", "")
			server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
				t.Error("diagnosis contacted Hub")
			}))
			defer server.Close()
			t.Setenv("TOKENPULSE_URL", server.URL)
			if err := os.WriteFile(filepath.Join(root, "fixture.jsonl"), []byte(tc.log+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			for _, tool := range []string{"", tc.tool} {
				args := []string{"--config", filepath.Join(home, "agent.yaml"), "--dry-run"}
				if tool != "" {
					args = append(args, "--tool", tool)
				}
				out, err := os.CreateTemp(t.TempDir(), "stdout")
				if err != nil {
					t.Fatal(err)
				}
				func() {
					prev := os.Stdout
					os.Stdout = out
					defer func() { os.Stdout = prev; out.Close() }()
					if err := diagnoseCmd(args); err != nil {
						t.Fatal(err)
					}
				}()
				data, err := os.ReadFile(out.Name())
				if err != nil {
					t.Fatal(err)
				}
				output := string(data)
				if !strings.HasSuffix(output, "Total dry-run records extracted: 1\n") || !strings.Contains(output, "sample[0]: tool="+tc.tool+" model=fixture in=31 ") {
					_, total, _ := strings.Cut(output, "Total dry-run records extracted: ")
					t.Errorf("filter %q: expected one %s record, got %s", tool, tc.tool, strings.TrimSpace(total))
				}
				if strings.Contains(output, "private-id") || strings.Contains(output, root) {
					t.Errorf("filter %q: raw identifier or path in summary", tool)
				}
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatal("diagnosis wrote state")
			}
			st, err := store.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			roots := config.ScanRootsConfig{Global: []string{root}}
			for _, a := range adapters.DefaultAdapters() {
				cp := st.BeginCollection(a.Name(), scanScope(roots, a.Name()))
				recs, _, err := adapters.CollectWithDiagnostics(t.Context(), a, roots.RootsFor(a.Name()), cp)
				if err != nil {
					t.Fatal(err)
				}
				enqueueCollected(t.Context(), st, cp, false, nil, nil, recs)
			}
			if got := st.PeekBatch(10); len(got) != 1 || got[0].Tool != tc.tool || got[0].InputTokens != 31 {
				t.Errorf("unexpected regular collection: %+v", got)
			}
		})
	}
}

func TestFlushQueueHealth(test *testing.T) {
	state, err := store.Open(filepath.Join(test.TempDir(), "state.json"))
	if err != nil {
		test.Fatal(err)
	}
	monitor := newCollectionMonitor(nil, time.Minute)
	flush := func(count int, status int, response string, pending, failures int) *time.Time {
		test.Helper()
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			writer.WriteHeader(status)
			fmt.Fprint(writer, response)
		}))
		defer server.Close()
		state.Enqueue(makeTestUsageRecords(count))
		flushQueue(test.Context(), client.New(server.URL, "fixture"), state, monitor)
		snapshot := monitor.snapshot(state.QueueLen())
		if snapshot.PendingRecords != pending || snapshot.UploadFailures != failures {
			test.Fatalf("expected %d pending, %d failures, got %+v", pending, failures, snapshot)
		}
		return snapshot.LastUploadAt
	}
	if flush(1, http.StatusUnauthorized, "", 1, 1) != nil || flush(0, http.StatusOK, `{"rejected":1}`, 0, 2) != nil {
		test.Fatal("failed deliveries cannot set last_upload_at")
	}
	confirmed := flush(1, http.StatusOK, `{"duplicates":1}`, 0, 0)
	if confirmed == nil || flush(1, http.StatusBadRequest, "", 0, 1) != confirmed || flush(1, http.StatusOK, `{"rejected":1}`, 0, 2) != confirmed {
		test.Fatal("duplicate confirms delivery; all-rejected batches must not change it")
	}
	if latest := flush(2, http.StatusOK, `{"accepted":1,"rejected":1}`, 0, 0); latest == nil || latest == confirmed {
		test.Fatal("partial acceptance should confirm delivery")
	}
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
		var request protocol.HeartbeatRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		fmt.Fprint(w, `{}`)
		health := request.CollectionHealth
		if !request.Offline && uploads.Load() >= 2 && health != nil && health.LastUploadAt != nil && health.PendingRecords == 0 {
			if health.HeartbeatIntervalMS != 50 || health.UploadFailures != 0 || protocol.ValidateCollectionHealth(health) != nil {
				t.Error("invalid health on regular heartbeat after restored upload")
			}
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

func TestCustomArrayUploadDedup(t *testing.T) {
	const first = `{"model":"fixture","in":31}`
	const second = `{"model":"fixture","in":52}`
	for _, order := range []string{"prepend", "append"} {
		t.Run(order, func(t *testing.T) {
			dir := t.TempDir()
			st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
			if err != nil {
				t.Fatal(err)
			}
			a := adapters.NewCustomRulesAdapter([]config.CustomRule{{
				Name: "local-array", Glob: "events.json", Format: "json",
				Fields: config.CustomRuleFields{Model: "model", InputTokens: "in"},
			}})
			// Apply the Hub's ON CONFLICT(device, dedup_key) DO NOTHING to the upload batches.
			seen := make(map[[2]string]bool)
			var total int64
			ingest := func(_ context.Context, device string, batch []protocol.UsageRecordDTO) (*protocol.IngestBatchResponse, error) {
				resp := &protocol.IngestBatchResponse{}
				for _, rec := range batch {
					if err := protocol.ValidateUsageRecord(rec); err != nil {
						t.Fatal(err)
					}
					key := [2]string{device, rec.DedupKey}
					if seen[key] {
						resp.Duplicates++
						continue
					}
					seen[key] = true
					resp.Accepted++
					total += rec.InputTokens
				}
				return resp, nil
			}
			send := func(want int, items ...string) {
				t.Helper()
				data := "[" + strings.Join(items, ",") + "]"
				if err := os.WriteFile(filepath.Join(dir, "events.json"), []byte(data), 0o600); err != nil {
					t.Fatal(err)
				}
				cp := st.BeginCollection(a.Name(), store.ToolRoots)
				recs, _, err := adapters.CollectWithDiagnostics(t.Context(), a, []string{dir}, cp)
				if err != nil || len(recs) != want {
					t.Fatalf("collected %d records, want %d, err=%v", len(recs), want, err)
				}
				enqueueCollected(t.Context(), st, cp, false, nil, nil, recs)
				flushBatches(t.Context(), st, ingest, func(bool) {})
			}
			send(1, first)
			if order == "prepend" {
				send(1, second, first)
			} else {
				send(1, first, second)
			}
			send(0, first, second)
			send(0, second, first)
			if total != 83 || len(seen) != 2 {
				t.Fatalf("after device dedup: %d tokens, %d keys; want 83, 2", total, len(seen))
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

func TestVerifyTargetFirstContactRequiresOK(t *testing.T) {
	for _, tc := range []struct {
		name    string
		body    string
		wantErr bool
	}{
		{name: "non-ok empty json rejected", body: `{}`, wantErr: true},
		{name: "explicit ok false rejected", body: `{"ok":false}`, wantErr: true},
		{name: "legacy hub ok true accepted", body: `{"ok":true}`, wantErr: false},
		{name: "modern hub ok true with device_id accepted", body: `{"ok":true,"device_id":"dev-1"}`, wantErr: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, tc.body)
			}))
			defer srv.Close()

			st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
			if err != nil {
				t.Fatal(err)
			}
			cli := client.New(srv.URL, "fixture")
			targetHash := protocol.HashOneWay(srv.URL + "|fixture")
			st.BindTarget(targetHash)
			err = verifyTarget(context.Background(), cli, st, targetHash, 50*time.Millisecond, true)
			if (err != nil) != tc.wantErr {
				t.Fatalf("verifyTarget(%s) err=%v, wantErr=%v", tc.body, err, tc.wantErr)
			}
		})
	}
}

func TestRunAgentMidRunDeviceMismatchSkipsOfflineHeartbeat(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	t.Setenv("AGENT_HOST_HOME", dir)
	t.Setenv("AGENT_SCAN_ROOTS", t.TempDir())
	t.Setenv("TOKENPULSE_STATE_PATH", path)
	t.Setenv("TOKENPULSE_LISTEN", "")

	var offlineCount atomic.Int32
	var hbCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/tokenpulse/heartbeat" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var req protocol.HeartbeatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		if req.Offline {
			offlineCount.Add(1)
		}
		hbCount.Add(1)
		_ = json.NewEncoder(w).Encode(protocol.HeartbeatResponse{OK: true, DeviceID: "mismatched-device"})
	}))
	defer srv.Close()

	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	targetHash := protocol.HashOneWay(srv.URL + "|tok-1")
	st.BindTarget(targetHash)
	if err := confirmHubDevice(st, srv.URL, targetHash, &protocol.HeartbeatResponse{OK: true, DeviceID: "original-device"}); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	runErr := runAgent(ctx, []string{"--config", filepath.Join(dir, "agent.yaml"), "--url", srv.URL, "--token", "tok-1", "--interval", "50ms"})
	if runErr == nil {
		t.Fatal("expected non-nil error from runAgent on mid-run device mismatch")
	}
	if ctx.Err() != nil {
		t.Fatalf("expected runAgent to stop on mismatch rather than timeout: ctx.Err()=%v", ctx.Err())
	}
	if hbCount.Load() == 0 {
		t.Fatal("expected at least one periodic heartbeat")
	}
	if offlineCount.Load() != 0 {
		t.Fatalf("expected offline heartbeat to be skipped on device mismatch, got %d", offlineCount.Load())
	}
}

func TestCollectionMonitorScannedIgnoresUnknownTool(t *testing.T) {
	monitor := newCollectionMonitor([]adapters.AgentAdapter{&adapters.ClaudeCodeAdapter{}}, time.Minute)
	monitor.scanned("unknown-tool", adapters.ScanDiagnostics{ReadErrors: 3}, true)
	snap := monitor.snapshot(0)
	if snap == nil || len(snap.Tools) != 1 || snap.Tools[0].Tool != protocol.ToolClaudeCode || snap.Tools[0].ReadErrors != 0 {
		t.Fatalf("unexpected snapshot after unknown tool scan: %+v", snap)
	}
}

func TestRedactSchemaValueRedactsSensitiveKeysAndMergesCollisions(t *testing.T) {
	raw := map[string]any{
		"safe_key.v1-ok": "hello",
		"/Users/alice/secret-project": map[string]any{
			"input_tokens": float64(10),
		},
		`C:\Users\bob\repo`: map[string]any{
			"output_tokens": float64(20),
		},
		"alice@example.com":     "secret-email",
		"key with spaces":       "secret-space",
		strings.Repeat("a", 49): "too-long-key",
		"nested":                map[string]any{"user/path": "val"},
	}
	redacted := redactSchemaValue(raw, 0).(map[string]any)
	encoded, _ := json.Marshal(redacted)
	s := string(encoded)
	for _, leaked := range []string{"alice", "bob", "secret-project", "example.com", "key with spaces", strings.Repeat("a", 49), "user/path"} {
		if strings.Contains(s, leaked) {
			t.Fatalf("redacted schema leaked sensitive key %q: %s", leaked, s)
		}
	}
	if redacted["safe_key.v1-ok"] != "<string:len=5>" {
		t.Fatalf("expected safe key preserved, got %v", redacted["safe_key.v1-ok"])
	}
	merged, ok := redacted["<redacted-key>"].(map[string]any)
	if !ok {
		t.Fatalf("expected merged redacted map at <redacted-key>, got %T: %#v", redacted["<redacted-key>"], redacted["<redacted-key>"])
	}
	if merged["input_tokens"] != "<number>" || merged["output_tokens"] != "<number>" {
		t.Fatalf("expected collided redacted schemas to merge cleanly, got %#v", merged)
	}
}

func TestPrintRedactedSampleRejectsNonRegularFile(t *testing.T) {
	dir := t.TempDir()
	if err := printRedactedSample(dir, 5); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("expected non-regular file error for directory, got %v", err)
	}
}

func TestRedactURLAndTokenFileFlag(t *testing.T) {
	if got := redactURL("https://alice:supersecret@hub.example.com:8090/path"); strings.Contains(got, "supersecret") || !strings.Contains(got, "hub.example.com:8090") {
		t.Fatalf("redactURL failed to redact password: %q", got)
	}
	if got := redactURL(""); got != "" {
		t.Fatalf("redactURL('') = %q, want empty", got)
	}

	tokFile := filepath.Join(t.TempDir(), "tok")
	if err := os.WriteFile(tokFile, []byte("tp_dev_from_file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	opts, err := parseCommonFlags("test", []string{"--token-file", tokFile})
	if err != nil {
		t.Fatalf("parseCommonFlags(--token-file): %v", err)
	}
	if opts.TokenFile != tokFile {
		t.Fatalf("opts.TokenFile = %q, want %q", opts.TokenFile, tokFile)
	}
}

func TestApplyStagedUpdateResetsUpdatingOnInitialSaveFailure(t *testing.T) {
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state-dir")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(stateDir, "state.json")
	st, err := store.Open(statePath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	// Replace the state directory with a regular file after open so st.Save() fails.
	if err := os.RemoveAll(stateDir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stateDir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	var reportedErr atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req protocol.HeartbeatRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.UpdateError != "" {
			reportedErr.Store(req.UpdateError)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	cfg := &config.Config{HubURL: srv.URL, Token: "tp_dev_test", DeviceName: "dev-1"}
	cli := client.New(srv.URL, cfg.Token)
	_, cancel := context.WithCancel(context.Background())
	defer cancel()

	rc := newRuntimeCoordinator(cfg, st, cli, "hash", protocol.DeployModeBinary, true, nil, newCollectionMonitor(nil, time.Minute), nil, cancel)
	rc.updating.Store(true)

	stagedTmp := filepath.Join(dir, "staged.bin")
	if err := os.WriteFile(stagedTmp, []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	done, applyErr := rc.applyStagedUpdate(
		pendingSelfUpdate{
			cmd:    protocol.AgentUpdateCommand{TargetVersion: "9.9.9"},
			staged: &updater.StagedUpdate{TmpPath: stagedTmp, ExePath: filepath.Join(dir, "agent")},
		},
		func() {},
		func() {},
		&wg,
		time.Second,
	)
	if done || applyErr != nil {
		t.Fatalf("expected (false, nil) on initial save failure, got (%v, %v)", done, applyErr)
	}
	if rc.updating.Load() {
		t.Fatal("expected rc.updating to be reset to false after initial save failure")
	}
	if _, statErr := os.Stat(stagedTmp); !os.IsNotExist(statErr) {
		t.Fatalf("expected staged binary to be cleaned up, stat err=%v", statErr)
	}
	gotErr, _ := reportedErr.Load().(string)
	if gotErr == "" {
		t.Fatal("expected update failure heartbeat to be reported")
	}
	if strings.Contains(gotErr, dir) {
		t.Fatalf("reported UpdateError leaked local directory path %q: %q", dir, gotErr)
	}
}

type heartbeatAdapter struct {
	adapters.AgentAdapter
	result adapters.DetectResult
}

func (a heartbeatAdapter) Name() string                          { return a.result.Tool }
func (a heartbeatAdapter) Detect([]string) adapters.DetectResult { return a.result }

type heartbeatRecorder struct {
	req protocol.HeartbeatRequest
}

func (*heartbeatRecorder) BaseURL() string { return "https://example.invalid" }

func (r *heartbeatRecorder) Heartbeat(_ context.Context, req protocol.HeartbeatRequest) (*protocol.HeartbeatResponse, error) {
	r.req = req
	return nil, nil
}

func checkActiveToolsJSON(t *testing.T, req protocol.HeartbeatRequest, want string) {
	t.Helper()
	data, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	if got := string(fields["active_tools"]); got != want {
		t.Errorf("active_tools JSON = %q, want %q", got, want)
	}
}

func TestDetectActiveToolsRuntimeAndStatusHeartbeats(t *testing.T) {
	for _, tc := range []struct {
		name     string
		scanErr  string
		detected bool
		wantJSON string
	}{
		{"failed empty scan", "root unreadable", false, ""},
		{"successful empty scan", "", false, "[]"},
		{"partial success", "root unreadable", true, `["codex"]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cli := &heartbeatRecorder{}
			cfg := &config.Config{HubURL: cli.BaseURL()}
			cfg.ScanRoots.Global = []string{"logs"}
			list := []adapters.AgentAdapter{
				heartbeatAdapter{result: adapters.DetectResult{Tool: protocol.ToolClaudeCode, Error: tc.scanErr}},
				heartbeatAdapter{result: adapters.DetectResult{Tool: protocol.ToolCodex, Detected: tc.detected, Readable: tc.detected}},
			}
			monitor := newCollectionMonitor(list, time.Minute)
			rc := newRuntimeCoordinator(cfg, &store.Store{}, cli, "", protocol.DeployModeDocker, false, list, monitor, nil, nil)
			rc.setCachedActiveTools([]string{protocol.ToolClaudeCode})
			rc.sendHeartbeat(t.Context())
			checkActiveToolsJSON(t, cli.req, tc.wantJSON)
			if health := cli.req.CollectionHealth; health == nil || health.SharedRootError != (tc.scanErr != "") {
				t.Error("heartbeat did not preserve shared root health")
			}
			checkActiveToolsJSON(t, detectStatusHeartbeat(cfg, list, ""), tc.wantJSON)
		})
	}
}

func TestActiveToolsHeartbeatRecovery(t *testing.T) {
	cli := &heartbeatRecorder{}
	cfg := &config.Config{HubURL: cli.BaseURL()}
	cfg.ScanRoots.Global = []string{"logs"}
	adapter := &heartbeatAdapter{result: adapters.DetectResult{Tool: protocol.ToolCodex}}
	list := []adapters.AgentAdapter{adapter}
	monitor := newCollectionMonitor(list, time.Minute)
	rc := newRuntimeCoordinator(cfg, &store.Store{}, cli, "", protocol.DeployModeDocker, false, list, monitor, nil, nil)

	for _, step := range []struct {
		name      string
		detected  bool
		scanErr   string
		wantCache []string
		wantJSON  string
	}{
		{"detected", true, "", []string{protocol.ToolCodex}, `["codex"]`},
		{"temporary root error", false, "root unreadable", nil, ""},
		{"recovered empty", false, "", []string{}, "[]"},
	} {
		t.Run(step.name, func(t *testing.T) {
			adapter.result.Detected = step.detected
			adapter.result.Readable = step.detected
			adapter.result.Error = step.scanErr
			rc.refreshDetectedTools()
			rc.sendHeartbeat(t.Context())
			cached := rc.getCachedActiveTools()
			if (cached == nil) != (step.wantCache == nil) || !slices.Equal(cached, step.wantCache) {
				t.Errorf("cached active tools=%#v, want %#v", cached, step.wantCache)
			}
			if health := cli.req.CollectionHealth; health == nil || health.SharedRootError != (step.scanErr != "") {
				t.Error("shared root health did not follow the scan result")
			}
			checkActiveToolsJSON(t, cli.req, step.wantJSON)
			offline := rc.buildHeartbeatReq(true, cached)
			if cli.req.Offline || !offline.Offline {
				t.Error("incorrect online or offline heartbeat flag")
			}
			checkActiveToolsJSON(t, offline, step.wantJSON)
		})
	}
}

func TestReportUpdateStatusOmitsActiveTools(t *testing.T) {
	cli := &heartbeatRecorder{}
	cfg := &config.Config{HubURL: cli.BaseURL()}
	rc := newRuntimeCoordinator(cfg, &store.Store{}, cli, "", protocol.DeployModeDocker, true, nil, newCollectionMonitor(nil, time.Minute), nil, nil)
	for _, tools := range [][]string{nil, {}, {protocol.ToolCodex}} {
		rc.setCachedActiveTools(tools)
		for _, status := range []string{protocol.UpdateStatusDownloading, protocol.UpdateStatusApplying, protocol.UpdateStatusFailed} {
			rc.reportUpdateStatus(status, "", "1.0.0")
			if cli.req.UpdateStatus != status || cli.req.UpdateTargetVersion != "1.0.0" {
				t.Fatalf("missing update heartbeat for %s", status)
			}
			checkActiveToolsJSON(t, cli.req, "")
			if got := rc.getCachedActiveTools(); (got == nil) != (tools == nil) || !slices.Equal(got, tools) {
				t.Errorf("%s changed the active tools cache from %#v to %#v", status, tools, got)
			}
		}
	}
}

func TestRuntimeCoordinatorActiveToolsHeartbeat(t *testing.T) {
	root, empty := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "fixture.jsonl"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	requests := make(chan protocol.HeartbeatRequest, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req protocol.HeartbeatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		requests <- req
		fmt.Fprint(w, `{"ok":true}`)
	}))
	defer srv.Close()
	cfg := &config.Config{HubURL: srv.URL}
	list := []adapters.AgentAdapter{&adapters.CodexAdapter{}}
	cli := client.New(srv.URL, "fixture")
	monitor := newCollectionMonitor(list, time.Minute)
	rc := newRuntimeCoordinator(cfg, st, cli, "", protocol.DeployModeDocker, false, list, monitor, nil, nil)
	check := func(wantCache, wantSent []string, offline bool, status string) {
		t.Helper()
		select {
		case req := <-requests:
			if req.Offline != offline || req.UpdateStatus != status {
				t.Errorf("unexpected heartbeat offline=%v update_status=%q", req.Offline, req.UpdateStatus)
			}
			if got := rc.getCachedActiveTools(); (got == nil) != (wantCache == nil) || !slices.Equal(got, wantCache) {
				t.Errorf("cached active tools=%#v, want %#v", got, wantCache)
			}
			if got := req.ActiveTools; (got == nil) != (wantSent == nil) || !slices.Equal(got, wantSent) {
				t.Errorf("heartbeat active tools=%#v, want %#v", got, wantSent)
			}
		default:
			t.Fatal("missing heartbeat")
		}
	}
	refresh := func(dir string, want []string) {
		t.Helper()
		cfg.ScanRoots.Global = []string{dir}
		rc.refreshDetectedTools()
		rc.sendHeartbeat(t.Context())
		check(want, want, false, "")
	}

	rc.reportUpdateStatus(protocol.UpdateStatusDownloading, "", "1.0.0")
	check(nil, nil, false, protocol.UpdateStatusDownloading)
	refresh(root, []string{protocol.ToolCodex})
	refresh(empty, []string{})
	rc.reportUpdateStatus(protocol.UpdateStatusApplying, "", "1.0.0")
	check([]string{}, nil, false, protocol.UpdateStatusApplying)
	refresh(root, []string{protocol.ToolCodex})

	rc.setCachedActiveTools(nil)
	if err := rc.shutdown(&sync.WaitGroup{}, func() {}, time.Second); err != nil {
		t.Fatal(err)
	}
	check(nil, nil, true, "")
}

func TestRuntimeCoordinatorCachedActiveToolsConcurrentAccess(t *testing.T) {
	rc := &runtimeCoordinator{}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			rc.setCachedActiveTools([]string{"codex", "claude-code"})
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			got := rc.getCachedActiveTools()
			if len(got) > 0 {
				got[0] = "mutated"
			}
		}
	}()
	wg.Wait()
	got := rc.getCachedActiveTools()
	if len(got) != 2 || got[0] != "codex" || got[1] != "claude-code" {
		t.Fatalf("unexpected cached active tools: %v", got)
	}
}

func TestCleanPathUnderAndSidecarWindowsSemantics(t *testing.T) {
	// Windows case-insensitive + drive root C:\.
	if !cleanPathUnder(`c:\Users\Alice\AppData\db.sqlite`, `C:\`, '\\', true) {
		t.Fatal("expected file under Windows drive root C:\\ to match")
	}
	if !cleanPathUnder(`c:\users\alice\logs\a.jsonl`, `C:\Users\Alice`, '\\', true) {
		t.Fatal("expected case-insensitive Windows subpath match")
	}
	if cleanPathUnder(`C:\Users\Alice2\a.jsonl`, `C:\Users\Alice`, '\\', true) {
		t.Fatal("expected sibling prefix not to match on Windows")
	}
	if !cleanPathIsSidecar(`c:\users\alice\state.db-WAL`, `C:\Users\Alice\state.db`, true) {
		t.Fatal("expected case-insensitive Windows SQLite sidecar match")
	}

	// POSIX case-sensitive + root /.
	if !cleanPathUnder("/var/log/a.jsonl", "/", '/', false) {
		t.Fatal("expected file under POSIX root / to match")
	}
	if cleanPathUnder("/Home/Alice/a.jsonl", "/home/alice", '/', false) {
		t.Fatal("expected POSIX path matching to remain case-sensitive")
	}
	if cleanPathIsSidecar("/tmp/state.db-WAL", "/tmp/state.db", false) {
		t.Fatal("expected POSIX SQLite sidecar matching to remain case-sensitive")
	}
}

func TestWatchPathLimit(t *testing.T) {
	paths := make(map[string]struct{})
	for i := range maxDebouncedPaths {
		if addWatchPath(paths, fmt.Sprint(i)) {
			t.Fatalf("early overflow at %d", i)
		}
	}
	for range 1000 {
		if addWatchPath(paths, "0") || len(paths) != maxDebouncedPaths {
			t.Fatal("duplicate at capacity triggered a full scan")
		}
	}
	if !addWatchPath(paths, "new") || len(paths) != 0 {
		t.Fatal("new path beyond capacity must clear the set and request a full scan")
	}
}

func TestWatchRootsMerge(t *testing.T) {
	byTool, roots := watchRoots([]adapters.DetectResult{
		{Tool: "a", Paths: []string{"logs", "./logs"}},
		{Tool: "b", Paths: []string{"logs"}},
		{Tool: "a", Paths: []string{"more", "logs"}},
	})
	want := []string{"logs", "more"}
	if !slices.Equal(roots, want) || !slices.Equal(byTool["a"], want) || !slices.Equal(byTool["b"], []string{"logs"}) {
		t.Fatalf("watch roots %v, per tool %v", roots, byTool)
	}
}

func TestWatchChannelsClose(t *testing.T) {
	w := &fsnotify.Watcher{Events: make(chan fsnotify.Event), Errors: make(chan error)}
	dw := &dirWatcher{watcher: w}
	if events, errs := dw.channels(); events != w.Events || errs != w.Errors {
		t.Fatal("missing live channels")
	}
	var wg sync.WaitGroup
	wg.Go(func() {
		for range 1000 {
			events, errs := dw.channels()
			if (events == nil) != (errs == nil) {
				t.Error("inconsistent channel snapshot")
				return
			}
		}
	})
	// Simulate close's pointer update without opening an OS watcher.
	dw.mu.Lock()
	dw.watcher = nil
	dw.mu.Unlock()
	wg.Wait()
	if events, errs := dw.channels(); events != nil || errs != nil {
		t.Fatal("closed watcher still selectable")
	}
}

func TestWatchTimerCleanup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var timers watchTimers
		timers.reset()
		debounce, maxWait := timers.debounceCh, timers.maxWaitCh
		time.Sleep(time.Second)
		timers.reset()
		if debounce == nil || maxWait == nil || debounce != timers.debounceCh || maxWait != timers.maxWaitCh {
			t.Fatal("reset replaced active timers")
		}
		timers.stop()
		timers.stop()
		if timers != (watchTimers{}) {
			t.Fatal("stopped timers still referenced")
		}
		time.Sleep(11 * time.Second)
		select {
		case <-debounce:
			t.Fatal("debounce fired after stop")
		case <-maxWait:
			t.Fatal("max wait fired after stop")
		default:
		}
	})
}

type flushTestQueue struct {
	records []protocol.UsageRecordDTO
	sent    int
	head    uint64
}

func newFlushTestQueue() *flushTestQueue {
	return &flushTestQueue{records: []protocol.UsageRecordDTO{
		{DedupKey: "first", Tool: "demo", Model: "demo", RecordedAt: time.Unix(1, 0)},
		{DedupKey: "second", Tool: "demo", Model: "demo", RecordedAt: time.Unix(2, 0)},
	}}
}

func (q *flushTestQueue) DeviceID() string { return "" }
func (q *flushTestQueue) QueueLen() int    { return len(q.records) }
func (q *flushTestQueue) RecordSent(n int) { q.sent += n }
func (q *flushTestQueue) PeekBatchWithToken(n int) ([]protocol.UsageRecordDTO, uint64) {
	return q.records[:min(n, len(q.records))], q.head
}
func (q *flushTestQueue) AckBatchToken(head uint64, n int) {
	if head == q.head {
		q.records = q.records[n:]
		q.head += uint64(n)
	}
}

func TestFlushBatchesRejections(t *testing.T) {
	for _, tc := range []struct {
		name    string
		resp    protocol.IngestBatchResponse
		healthy bool
		cancel  bool
	}{
		{"all", protocol.IngestBatchResponse{Rejected: 2}, false, false},
		{"partial", protocol.IngestBatchResponse{Accepted: 1, Rejected: 1}, true, false},
		{"duplicate", protocol.IngestBatchResponse{Duplicates: 1, Rejected: 1}, true, false},
		{"accepted_during_cancel", protocol.IngestBatchResponse{Accepted: 2}, true, true},
		{"duplicates_during_cancel", protocol.IngestBatchResponse{Duplicates: 2}, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			st := newFlushTestQueue()
			var health []bool
			flushBatches(ctx, st, func(_ context.Context, _ string, batch []protocol.UsageRecordDTO) (*protocol.IngestBatchResponse, error) {
				if len(batch) != 2 || len(health) != 0 {
					t.Fatal("unexpected batch or retry")
				}
				if tc.cancel {
					cancel()
				}
				return &tc.resp, nil
			}, func(ok bool) { health = append(health, ok) })
			if st.QueueLen() != 0 || st.sent != tc.resp.Accepted || !slices.Equal(health, []bool{tc.healthy}) {
				t.Fatalf("queued=%d sent=%d health=%v", st.QueueLen(), st.sent, health)
			}
		})
	}
}

func TestFlushBatchesSplitCancellation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cancel bool
		resp   *protocol.IngestBatchResponse
	}{
		{"active", false, nil},
		{"cancel_status", true, nil},
		{"cancel_rejected", true, &protocol.IngestBatchResponse{Rejected: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			st := newFlushTestQueue()
			var health []bool
			var sizes []int
			flushBatches(ctx, st, func(ctx context.Context, _ string, batch []protocol.UsageRecordDTO) (*protocol.IngestBatchResponse, error) {
				sizes = append(sizes, len(batch))
				switch len(sizes) {
				case 1:
					return nil, &client.HTTPStatusError{StatusCode: http.StatusRequestEntityTooLarge}
				case 2:
					if tc.cancel {
						go cancel()
						<-ctx.Done()
					}
					if tc.resp != nil {
						return tc.resp, nil
					}
					return nil, &client.HTTPStatusError{StatusCode: http.StatusUnprocessableEntity}
				default:
					if len(sizes) != 3 || batch[0].DedupKey != "second" {
						t.Fatal("unexpected retry after single rejection")
					}
					return &protocol.IngestBatchResponse{Accepted: 1}, nil
				}
			}, func(ok bool) { health = append(health, ok) })
			if tc.cancel {
				left, _ := st.PeekBatchWithToken(2)
				if len(left) != 2 || left[0].DedupKey != "first" || st.sent != 0 || len(health) != 0 || !slices.Equal(sizes, []int{2, 1}) {
					t.Fatalf("canceled: queued=%d sent=%d health=%v batches=%v", len(left), st.sent, health, sizes)
				}
			} else if st.QueueLen() != 0 || st.sent != 1 || !slices.Equal(health, []bool{false, true}) || !slices.Equal(sizes, []int{2, 1, 1}) {
				t.Fatalf("queued=%d sent=%d health=%v batches=%v", st.QueueLen(), st.sent, health, sizes)
			}
		})
	}
}

func TestDetectOSDistro(t *testing.T) {
	ubuntuRelease := []byte("NAME=\"Ubuntu\"\nID=ubuntu\nID_LIKE=debian\n")
	tumbleweedRelease := []byte("ID=\"opensuse-tumbleweed\"\nID_LIKE=\"opensuse suse\"\n")
	idLikeOnly := []byte("# comment\nID_LIKE=\"debian ubuntu\"\n")

	readMap := func(files map[string][]byte) func(string) ([]byte, error) {
		return func(p string) ([]byte, error) {
			if data, ok := files[p]; ok {
				return data, nil
			}
			return nil, os.ErrNotExist
		}
	}

	if got := detectOSDistroWith("linux", protocol.DeployModeBinary, readMap(map[string][]byte{"/etc/os-release": ubuntuRelease})); got != "ubuntu" {
		t.Fatalf("ubuntu binary: got %q, want ubuntu", got)
	}
	if got := detectOSDistroWith("linux", protocol.DeployModeBinary, readMap(map[string][]byte{"/usr/lib/os-release": tumbleweedRelease})); got != "opensuse-tumbleweed" {
		t.Fatalf("tumbleweed fallback: got %q, want opensuse-tumbleweed", got)
	}
	if got := detectOSDistroWith("linux", protocol.DeployModeBinary, readMap(map[string][]byte{"/etc/os-release": idLikeOnly})); got != "debian" {
		t.Fatalf("id_like fallback: got %q, want debian", got)
	}
	if got := detectOSDistroWith("linux", protocol.DeployModeDocker, readMap(map[string][]byte{"/etc/os-release": ubuntuRelease})); got != "" {
		t.Fatalf("docker container must not report container os-release, got %q", got)
	}
	if got := detectOSDistroWith("darwin", protocol.DeployModeBinary, readMap(map[string][]byte{"/etc/os-release": ubuntuRelease})); got != "" {
		t.Fatalf("non-linux must return empty distro, got %q", got)
	}
}
