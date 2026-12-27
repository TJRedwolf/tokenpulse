package store

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TJRedwolf/tokenpulse/agent/internal/fileperm"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

func TestStoreOffsetsQueueAndCounters(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")

	st, err := OpenWithMaxQueue(statePath, 3)
	if err != nil {
		t.Fatalf("OpenWithMaxQueue failed: %v", err)
	}
	if st.MaxQueueSize() != 3 {
		t.Fatalf("expected MaxQueueSize 3, got %d", st.MaxQueueSize())
	}
	defaultSt, err := Open(filepath.Join(dir, "default_state.json"))
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	if defaultSt.MaxQueueSize() != DefaultMaxQueueSize {
		t.Fatalf("expected default MaxQueueSize %d, got %d", DefaultMaxQueueSize, defaultSt.MaxQueueSize())
	}
	devID := st.DeviceID()
	if devID == "" {
		t.Fatal("expected generated DeviceID")
	}

	st.SetOffset("/tmp/a.jsonl", 128)
	if got := st.GetOffset("/tmp/a.jsonl"); got != 128 {
		t.Fatalf("expected offset 128, got %d", got)
	}

	// Bounded queue: enqueue 5 items with maxQueue=3 -> keeps last 3.
	var recs []protocol.UsageRecordDTO
	for i := 0; i < 5; i++ {
		recs = append(recs, protocol.UsageRecordDTO{
			DedupKey:    protocol.MakeDedupKey(devID, "claude-code", "s1", string(rune('a'+i))),
			Tool:        "claude-code",
			Model:       "claude-sonnet-4",
			InputTokens: int64(i + 1),
			RecordedAt:  time.Now().UTC(),
		})
	}
	st.Enqueue(recs)
	if st.QueueLen() != 3 {
		t.Fatalf("expected queue len 3, got %d", st.QueueLen())
	}

	batch := st.PeekBatch(2)
	if len(batch) != 2 || batch[0].InputTokens != 3 || batch[1].InputTokens != 4 {
		t.Fatalf("unexpected peek batch: %+v", batch)
	}
	st.AckBatch(2)
	if st.QueueLen() != 1 {
		t.Fatalf("expected queue len 1 after ack, got %d", st.QueueLen())
	}

	st.RecordSent(7)
	if st.TodaySent() != 7 {
		t.Fatalf("expected TodaySent=7, got %d", st.TodaySent())
	}

	if err := st.Save(); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	if err := fileperm.VerifyOwnerOnly(statePath); err != nil {
		t.Fatalf("VerifyOwnerOnly failed: %v", err)
	}

	reloaded, err := OpenWithMaxQueue(statePath, 3)
	if err != nil {
		t.Fatalf("reload failed: %v", err)
	}
	if reloaded.DeviceID() != devID {
		t.Fatalf("expected persisted DeviceID %s, got %s", devID, reloaded.DeviceID())
	}
	if reloaded.GetOffset("/tmp/a.jsonl") != 128 {
		t.Fatalf("expected persisted offset 128, got %d", reloaded.GetOffset("/tmp/a.jsonl"))
	}
	if reloaded.QueueLen() != 1 || reloaded.TodaySent() != 7 {
		t.Fatalf("unexpected reloaded state: queue=%d sent=%d", reloaded.QueueLen(), reloaded.TodaySent())
	}
}

func TestCollectionCheckpointIsolatesReadersAndCommitsWithQueue(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	logFile := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(logFile, nil, 0600); err != nil {
		t.Fatal(err)
	}
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	st.SetOffset(logFile, 9)
	for _, reader := range []struct {
		scope ScanScope
		want  int64
	}{{DefaultRoots, 9}, {SharedRoots, 0}} {
		if got := st.BeginCollection("codex", reader.scope).GetOffset(logFile); got != reader.want {
			t.Fatalf("legacy=%v: offset %d", reader.scope, got)
		}
	}
	c := st.BeginCollection("codex", ToolRoots)
	c.SetOffset(logFile, 24)
	c.SetWatermark("usage", TokenWatermark{Total: 12})
	check := func(offset int64, queued int) {
		t.Helper()
		if err := st.Save(); err != nil {
			t.Fatal(err)
		}
		saved, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		got := saved.BeginCollection("codex", ToolRoots).GetOffset(logFile)
		_, has := saved.GetWatermark("usage")
		if got != offset || saved.QueueLen() != queued || has != (queued > 0) {
			t.Fatalf("snapshot: offset %d, queue %d, watermark %v", got, saved.QueueLen(), has)
		}
	}
	check(0, 0)
	c.Commit([]protocol.UsageRecordDTO{{DedupKey: "fixture"}})
	check(24, 1)
	if st.BeginCollection("claude-code", ToolRoots).GetOffset(logFile) != 0 || st.PruneMissingOffsets() != 0 {
		t.Fatal("reader shared or pruned a live offset")
	}
	if err := os.Remove(logFile); err != nil {
		t.Fatal(err)
	}
	if got := st.PruneMissingOffsets(); got != 2 {
		t.Fatalf("pruned %d legacy and scoped offsets, want 2", got)
	}
}

func TestStoreDirtyTracking(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if !st.Dirty() {
		t.Fatalf("expected newly generated device id to mark store dirty")
	}
	if err := st.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if st.Dirty() {
		t.Fatalf("expected store clean after Save")
	}

	st.SetOffset("/tmp/a.jsonl", 42)
	if !st.Dirty() {
		t.Fatalf("expected SetOffset to mark store dirty")
	}
	if err := st.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	// Setting the same offset again should not mark store dirty.
	st.SetOffset("/tmp/a.jsonl", 42)
	if st.Dirty() {
		t.Fatalf("expected identical SetOffset to keep store clean")
	}
}

func TestStorePeekAckTokenWithOverflow(t *testing.T) {
	dir := t.TempDir()
	st, err := OpenWithMaxQueue(filepath.Join(dir, "state.json"), 3)
	if err != nil {
		t.Fatalf("OpenWithMaxQueue: %v", err)
	}
	makeRec := func(i int) protocol.UsageRecordDTO {
		return protocol.UsageRecordDTO{
			DedupKey:    protocol.MakeDedupKey("d1", "claude-code", "s1", string(rune('a'+i))),
			Tool:        "claude-code",
			Model:       "claude-sonnet-4",
			InputTokens: int64(i),
			RecordedAt:  time.Now().UTC(),
		}
	}

	// Enqueue 3 records: [0, 1, 2], headSeq=0.
	st.Enqueue([]protocol.UsageRecordDTO{makeRec(0), makeRec(1), makeRec(2)})
	batch, tok := st.PeekBatchWithToken(2)
	if len(batch) != 2 || batch[0].InputTokens != 0 || batch[1].InputTokens != 1 {
		t.Fatalf("unexpected peek: %+v", batch)
	}

	// Concurrent overflow drops 1 record (0) -> queue becomes [1, 2, 3], headSeq=1.
	st.Enqueue([]protocol.UsageRecordDTO{makeRec(3)})
	// Acking token with count=2 should only drop 1 remaining (record 1), keeping [2, 3].
	st.AckBatchToken(tok, len(batch))
	rem := st.PeekBatch(10)
	if len(rem) != 2 || rem[0].InputTokens != 2 || rem[1].InputTokens != 3 {
		t.Fatalf("expected [2, 3] after partial overlap ack, got %+v", rem)
	}

	// Peek [2, 3] at new token, then overflow drops both -> queue becomes [4, 5, 6].
	batch2, tok2 := st.PeekBatchWithToken(2)
	st.Enqueue([]protocol.UsageRecordDTO{makeRec(4), makeRec(5), makeRec(6)})
	st.AckBatchToken(tok2, len(batch2))
	rem2 := st.PeekBatch(10)
	if len(rem2) != 3 || rem2[0].InputTokens != 4 || rem2[2].InputTokens != 6 {
		t.Fatalf("expected [4, 5, 6] untouched after full overflow ack, got %+v", rem2)
	}
}

func TestStorePruneMissingOffsetsAndConcurrentSave(t *testing.T) {
	dir := t.TempDir()
	existing := filepath.Join(dir, "exists.jsonl")
	if err := os.WriteFile(existing, []byte("{}\n"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	missing := filepath.Join(dir, "missing.jsonl")

	st, err := Open(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	st.SetOffset(existing, 10)
	st.SetOffset(missing, 20)
	st.SetFileFingerprint(existing, "existing-fingerprint")
	st.SetFileFingerprint(missing, "missing-fingerprint")
	if err := st.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	pruned := st.PruneMissingOffsets()
	if pruned != 1 {
		t.Fatalf("expected 1 pruned offset, got %d", pruned)
	}
	if st.GetOffset(existing) != 10 || st.GetOffset(missing) != 0 {
		t.Fatalf("unexpected offsets after prune: existing=%d missing=%d", st.GetOffset(existing), st.GetOffset(missing))
	}
	if st.GetFileFingerprint(existing) != "existing-fingerprint" || st.GetFileFingerprint(missing) != "" {
		t.Fatalf("unexpected fingerprints after prune: existing=%q missing=%q", st.GetFileFingerprint(existing), st.GetFileFingerprint(missing))
	}
	if !st.Dirty() {
		t.Fatalf("expected store dirty after pruning")
	}

	// Exercise concurrent Enqueue + Save under -race.
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 50; i++ {
			st.Enqueue([]protocol.UsageRecordDTO{{
				DedupKey:    protocol.MakeDedupKey("d1", "codex", "s", string(rune('a'+i%26))),
				Tool:        "codex",
				Model:       "gpt-5",
				InputTokens: int64(i),
				RecordedAt:  time.Now().UTC(),
			}})
		}
	}()
	for i := 0; i < 10; i++ {
		if err := st.Save(); err != nil {
			t.Fatalf("concurrent Save: %v", err)
		}
	}
	<-done
	if err := st.Save(); err != nil {
		t.Fatalf("final Save: %v", err)
	}
}

func TestStoreCorruptedStateRecovery(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	corruptContent := []byte("{not valid json")
	if err := os.WriteFile(statePath, corruptContent, 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	st, err := OpenWithMaxQueue(statePath, 10)
	if err != nil {
		t.Fatalf("expected corrupted state recovery without error, got: %v", err)
	}
	if st.DeviceID() == "" {
		t.Fatal("expected freshly generated DeviceID after recovery")
	}
	if !st.Dirty() {
		t.Fatal("expected recovered store to be dirty")
	}
	if st.QueueLen() != 0 {
		t.Fatalf("expected empty queue, got %d", st.QueueLen())
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	var backupPath string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "state.json.corrupt.") {
			backupPath = filepath.Join(dir, e.Name())
			break
		}
	}
	if backupPath == "" {
		t.Fatalf("expected backup file matching state.json.corrupt.<ts>, entries=%v", entries)
	}
	gotBackup, err := os.ReadFile(backupPath)
	if err != nil {
		t.Fatalf("ReadFile backup: %v", err)
	}
	if string(gotBackup) != string(corruptContent) {
		t.Fatalf("backup content = %q, want %q", gotBackup, corruptContent)
	}

	// Saving fresh state should succeed and reload cleanly.
	if err := st.Save(); err != nil {
		t.Fatalf("Save after recovery: %v", err)
	}
	reloaded, err := OpenWithMaxQueue(statePath, 10)
	if err != nil {
		t.Fatalf("reload after recovery: %v", err)
	}
	if reloaded.DeviceID() != st.DeviceID() {
		t.Fatalf("reloaded DeviceID = %q, want %q", reloaded.DeviceID(), st.DeviceID())
	}
}

func TestStoreCorruptStateBackupFailurePreservesOriginal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("filename length handling differs on Windows")
	}
	dir := t.TempDir()
	statePath := filepath.Join(dir, strings.Repeat("s", 240))
	original := []byte("{invalid state")
	if err := os.WriteFile(statePath, original, 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if _, err := Open(statePath); err == nil {
		t.Fatal("Open succeeded after corrupted-state backup failure")
	}
	got, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("ReadFile original state: %v", err)
	}
	if string(got) != string(original) {
		t.Fatalf("original state changed to %q", got)
	}
}

func TestBindTargetPreservesStateThroughRotation(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")

	st, err := Open(statePath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	origDeviceID := st.DeviceID()
	st.SetOffset("/tmp/a.jsonl", 123)
	st.Enqueue([]protocol.UsageRecordDTO{{
		DedupKey:    protocol.MakeDedupKey(origDeviceID, "codex", "s1", "m1"),
		Tool:        "codex",
		Model:       "gpt-5",
		InputTokens: 100,
		RecordedAt:  time.Now().UTC(),
	}})
	st.RecordSent(1)
	st.SetWatermark("fixture", TokenWatermark{Total: 100})

	if st.BindTarget("hashA") {
		t.Fatal("expected first BindTarget on legacy state to return false")
	}
	if st.GetOffset("/tmp/a.jsonl") != 123 || st.QueueLen() != 1 || st.TodaySent() != 1 {
		t.Fatalf("expected legacy state preserved, got offset=%d queue=%d sent=%d", st.GetOffset("/tmp/a.jsonl"), st.QueueLen(), st.TodaySent())
	}

	if st.BindTarget("hashA") {
		t.Fatal("expected same TargetHash to return false")
	}
	if st.GetOffset("/tmp/a.jsonl") != 123 || st.QueueLen() != 1 {
		t.Fatalf("expected state preserved for same target")
	}

	if !st.BindTarget("hashB") {
		t.Fatal("new credentials require confirmation")
	}
	if changed, err := st.ConfirmTarget("hashB", "device1"); changed || err == nil {
		t.Fatal("cannot migrate unverified legacy credentials")
	}
	if changed, err := st.ConfirmTarget("hashA", "device1"); !changed || err != nil {
		t.Fatalf("migrating existing credentials: %v", err)
	}
	if changed, err := st.ConfirmTarget("hashB", "device2"); changed || err == nil {
		t.Fatal("different device must not inherit this state")
	}
	if changed, err := st.ConfirmTarget("hashB", "device1"); !changed || err != nil {
		t.Fatalf("confirming token rotation: %v", err)
	}

	if err := st.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	reloaded, err := Open(statePath)
	if err != nil {
		t.Fatalf("Open reload: %v", err)
	}
	if reloaded.BindTarget("hashB") {
		t.Fatal("expected reloaded store to remember hashB")
	}
	if changed, err := reloaded.ConfirmTarget("hashB", "device1"); changed || err != nil || reloaded.Dirty() {
		t.Fatalf("repeated heartbeat should not rewrite state: %v", err)
	}
	if reloaded.DeviceID() != origDeviceID || reloaded.GetOffset("/tmp/a.jsonl") != 123 || reloaded.TodaySent() != 1 {
		t.Fatal("rotation changed the local identity, cursor or upload count")
	}
	if watermark, ok := reloaded.GetWatermark("fixture"); !ok || watermark.Total != 100 {
		t.Fatal("rotation dropped a watermark")
	}
	if queue := reloaded.PeekBatch(1); len(queue) != 1 || queue[0].DedupKey != protocol.MakeDedupKey(reloaded.DeviceID(), "codex", "s1", "m1") {
		t.Fatal("rotation lost queued data or changed the deduplication identity")
	}
}

func TestStoreWatermarkPersistenceAndPruning(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")

	st, err := Open(statePath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	now := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	st.nowFn = func() time.Time { return now }

	st.SetWatermark("zed:sess-1", TokenWatermark{Input: 100, Output: 50, Total: 150})
	if err := st.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	reloaded, err := Open(statePath)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	wm, ok := reloaded.GetWatermark("zed:sess-1")
	if !ok || wm.Input != 100 || wm.Output != 50 || wm.Total != 150 {
		t.Fatalf("unexpected reloaded watermark: ok=%v wm=%+v", ok, wm)
	}

	// Capacity pruning keeps map bounded when exceeding maxPersistedWatermarks.
	for i := 0; i < maxPersistedWatermarks+50; i++ {
		now = now.Add(time.Second)
		reloaded.SetWatermark(fmt.Sprintf("k-%d", i), TokenWatermark{Total: int64(i)})
	}
	reloaded.mu.Lock()
	count := len(reloaded.state.Watermarks)
	reloaded.mu.Unlock()
	if count > maxPersistedWatermarks {
		t.Fatalf("watermarks count %d exceeds cap %d", count, maxPersistedWatermarks)
	}
	if _, ok := reloaded.GetWatermark(fmt.Sprintf("k-%d", maxPersistedWatermarks+49)); !ok {
		t.Fatal("expected newest watermark to be retained")
	}
}

func TestPruneMissingOffsetsAlsoPrunesStaleWatermarks(t *testing.T) {
	dir := t.TempDir()
	existingFile := filepath.Join(dir, "alive.db")
	if err := os.WriteFile(existingFile, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	missingFile := filepath.Join(dir, "deleted.db")

	now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	st, err := Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	st.nowFn = func() time.Time { return now }

	st.SetWatermark("zed\x00"+existingFile, TokenWatermark{Total: 10})
	st.SetWatermark("zed\x00"+missingFile, TokenWatermark{Total: 20})
	st.SetWatermark("otlp:old-stream", TokenWatermark{Total: 30})
	fileKeys := []string{
		"droid:" + existingFile, "dsh:" + existingFile, "grok:" + existingFile, "codebuddy-ide:" + dir,
		"cursor:" + existingFile + ":session:1", "goose:" + existingFile + ":session:2",
		"hermes:" + existingFile + ":session:3", "zed:" + existingFile + ":session:4",
		"cline-meta:" + protocol.MakeDedupKey("device", "cline", "task", "model"),
	}
	for _, key := range fileKeys {
		st.SetWatermark(key, TokenWatermark{Total: 100})
	}

	// Advance clock by 31 days and set a fresh anonymous stream.
	now = now.Add(31 * 24 * time.Hour)
	st.SetWatermark("otlp:fresh-stream", TokenWatermark{Total: 40})
	st.SetWatermark("hermes:"+missingFile+":gone", TokenWatermark{Total: 50})

	pruned := st.PruneMissingOffsets()
	if pruned != 3 {
		t.Fatalf("expected 3 pruned watermarks (deleted files + expired otlp), got %d", pruned)
	}
	for _, key := range fileKeys {
		if watermark, ok := st.GetWatermark(key); !ok || watermark.Total != 100 {
			t.Fatalf("lost file watermark after 31 days: %s", key)
		}
	}
	if _, ok := st.GetWatermark("hermes:" + missingFile + ":gone"); ok {
		t.Fatal("missing database watermark was retained")
	}
	if _, ok := st.GetWatermark("zed\x00" + existingFile); !ok {
		t.Fatal("expected existing file watermark to remain even after 31 days")
	}
	if _, ok := st.GetWatermark("otlp:fresh-stream"); !ok {
		t.Fatal("expected fresh anonymous watermark to remain")
	}
	if _, ok := st.GetWatermark("zed\x00" + missingFile); ok {
		t.Fatal("expected deleted file watermark to be pruned")
	}
	if _, ok := st.GetWatermark("otlp:old-stream"); ok {
		t.Fatal("expected expired anonymous watermark to be pruned")
	}
}

func TestStoreSaveGroupCommitConcurrent(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "state.json")
	st, err := Open(statePath)
	if err != nil {
		t.Fatal(err)
	}

	const workers = 16
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			st.Enqueue([]protocol.UsageRecordDTO{{
				DedupKey:    fmt.Sprintf("gc-%02d", idx),
				Tool:        protocol.ToolOTLP,
				Model:       "gpt-4o",
				InputTokens: int64(100 + idx),
				RecordedAt:  time.Date(2026, 12, 20, 10, 0, idx, 0, time.UTC),
			}})
			if err := st.Save(); err != nil {
				errCh <- err
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent Save error: %v", err)
	}

	// Reopen from disk and confirm all 16 records were durably persisted with owner-only permissions.
	if err := fileperm.VerifyOwnerOnly(statePath); err != nil {
		t.Fatalf("VerifyOwnerOnly failed: %v", err)
	}
	reopened, err := Open(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if got := reopened.QueueLen(); got != workers {
		t.Fatalf("expected %d durable queued records after concurrent group-commit Save, got %d", workers, got)
	}
}

func TestStoreOTLPWatermarkPartitionIsolationAndOffsetCap(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "nested", "state.json")
	st, err := Open(statePath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	st.nowFn = func() time.Time { return now }

	// Seed local adapter watermarks that must never be evicted by OTLP traffic.
	st.SetWatermark("cursor:/tmp/db:sess-1", TokenWatermark{Total: 111})
	st.SetWatermark("zed:/tmp/db:sess-2", TokenWatermark{Total: 222})

	// Flood OTLP watermarks beyond maxPersistedOTLPWatermarks.
	for i := 0; i < maxPersistedOTLPWatermarks+200; i++ {
		now = now.Add(time.Second)
		st.SetWatermark(fmt.Sprintf("otlp:stream-%d", i), TokenWatermark{Total: int64(i)})
	}

	st.mu.Lock()
	otlpCount := 0
	for k := range st.state.Watermarks {
		if strings.HasPrefix(k, "otlp:") {
			otlpCount++
		}
	}
	st.mu.Unlock()
	if otlpCount > maxPersistedOTLPWatermarks {
		t.Fatalf("otlp watermark count %d exceeds cap %d", otlpCount, maxPersistedOTLPWatermarks)
	}
	if wm, ok := st.GetWatermark("cursor:/tmp/db:sess-1"); !ok || wm.Total != 111 {
		t.Fatalf("local adapter watermark evicted by OTLP flood: ok=%v wm=%+v", ok, wm)
	}
	if wm, ok := st.GetWatermark("zed:/tmp/db:sess-2"); !ok || wm.Total != 222 {
		t.Fatalf("local adapter watermark evicted by OTLP flood: ok=%v wm=%+v", ok, wm)
	}

	// Verify offset map cap prunes oldest entries when exceeding maxPersistedOffsets.
	st.mu.Lock()
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < maxPersistedOffsets; i++ {
		st.state.Offsets[fmt.Sprintf("/tmp/old-%d.jsonl", i)] = FileOffset{
			Offset:    int64(i),
			UpdatedAt: base.Add(time.Duration(i) * time.Second),
		}
	}
	st.mu.Unlock()

	now = base.Add(time.Duration(maxPersistedOffsets+10) * time.Second)
	st.SetOffset("/tmp/newest.jsonl", 999)

	st.mu.Lock()
	offCount := len(st.state.Offsets)
	st.mu.Unlock()
	if offCount > maxPersistedOffsets {
		t.Fatalf("offsets count %d exceeds cap %d", offCount, maxPersistedOffsets)
	}
	if got := st.GetOffset("/tmp/newest.jsonl"); got != 999 {
		t.Fatalf("newest offset lost during cap prune: got %d", got)
	}
	if got := st.GetOffset("/tmp/old-0.jsonl"); got != 0 {
		t.Fatalf("oldest offset should have been evicted, got %d", got)
	}
}

func TestStoreOffsetFingerprintCapacityConsistency(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	st.mu.Lock()
	st.state.FileFingerprints = make(map[string]string)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < maxPersistedOffsets; i++ {
		key := fmt.Sprintf("/tmp/tracked-%d.jsonl", i)
		st.state.Offsets[key] = FileOffset{Offset: int64(i), UpdatedAt: base.Add(time.Duration(i) * time.Second)}
		st.state.FileFingerprints[key] = fmt.Sprintf("fingerprint-%d", i)
	}
	st.state.FileFingerprints["/tmp/orphan.jsonl"] = "orphan"
	st.mu.Unlock()
	st.SetOffset("/tmp/newest.jsonl", 1)
	st.SetFileFingerprint("/tmp/newest.jsonl", "newest")

	st.mu.Lock()
	defer st.mu.Unlock()
	if len(st.state.FileFingerprints) != len(st.state.Offsets) {
		t.Fatalf("offset count=%d, fingerprint count=%d", len(st.state.Offsets), len(st.state.FileFingerprints))
	}
	for key := range st.state.FileFingerprints {
		if _, ok := st.state.Offsets[key]; !ok {
			t.Fatalf("orphan fingerprint remains for %q", key)
		}
	}
	if _, ok := st.state.FileFingerprints["/tmp/tracked-0.jsonl"]; ok {
		t.Fatal("fingerprint for evicted offset remains")
	}
	if st.state.FileFingerprints["/tmp/newest.jsonl"] != "newest" {
		t.Fatal("fingerprint for newest offset was not retained")
	}
}

func TestStoreLoadedOrphanFingerprintsAreRemoved(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	state := persistedState{
		DeviceID: "device",
		Offsets: map[string]FileOffset{
			"/tmp/live.jsonl": {Offset: 3, UpdatedAt: time.Now().UTC()},
		},
		FileFingerprints: map[string]string{
			"/tmp/live.jsonl":   "live",
			"/tmp/orphan.jsonl": "orphan",
		},
		Watermarks: make(map[string]TokenWatermark),
		DailySent:  make(map[string]int64),
	}
	data, err := json.Marshal(state)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if err := os.WriteFile(statePath, data, 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	st, err := Open(statePath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if st.GetFileFingerprint("/tmp/live.jsonl") != "live" || st.GetFileFingerprint("/tmp/orphan.jsonl") != "" {
		t.Fatal("loaded fingerprints do not match loaded offsets")
	}
	if !st.Dirty() {
		t.Fatal("removing an orphan fingerprint did not mark the store dirty")
	}
	if err := st.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	reloaded, err := Open(statePath)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if reloaded.GetFileFingerprint("/tmp/orphan.jsonl") != "" {
		t.Fatal("orphan fingerprint was persisted")
	}
}

func BenchmarkStoreSaveConcurrent(b *testing.B) {
	statePath := filepath.Join(b.TempDir(), "state.json")
	st, err := Open(statePath)
	if err != nil {
		b.Fatal(err)
	}
	for i := 0; i < 500; i++ {
		st.SetOffset(fmt.Sprintf("/var/log/tool/session-%03d.jsonl", i), int64(i*4096))
	}
	if err := st.Save(); err != nil {
		b.Fatal(err)
	}

	b.ResetTimer()
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			i++
			st.SetOffset("/var/log/tool/active.jsonl", int64(i))
			if err := st.Save(); err != nil {
				b.Error(err)
			}
		}
	})
}

func TestStoreLargeBatchOverflowKeepsNewestRecords(t *testing.T) {
	st, err := OpenWithMaxQueue(filepath.Join(t.TempDir(), "state.json"), 3)
	if err != nil {
		t.Fatal(err)
	}
	records := make([]protocol.UsageRecordDTO, 8)
	for i := range records {
		records[i].InputTokens = int64(i)
	}

	st.Enqueue(records)
	batch, token := st.PeekBatchWithToken(10)
	if token != 5 || len(batch) != 3 {
		t.Fatalf("unexpected queue snapshot token=%d len=%d", token, len(batch))
	}
	for i, record := range batch {
		if record.InputTokens != int64(i+5) {
			t.Fatalf("batch[%d].InputTokens=%d, want %d", i, record.InputTokens, i+5)
		}
	}
	st.AckBatchToken(0, 3)
	if got := st.QueueLen(); got != 3 {
		t.Fatalf("stale token acknowledged records, queue len=%d", got)
	}
}

func TestStoreLoadedStateBoundsQueueAndWatermarks(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "state.json")
	records := make([]protocol.UsageRecordDTO, 5)
	for i := range records {
		records[i].InputTokens = int64(i)
	}
	watermarks := make(map[string]TokenWatermark, maxPersistedLocalWatermarks+10)
	for i := 0; i < maxPersistedLocalWatermarks+10; i++ {
		watermarks[fmt.Sprintf("loaded-%d", i)] = TokenWatermark{Total: int64(i)}
	}
	data, err := json.Marshal(persistedState{
		DeviceID:   "loaded-device",
		Queue:      records,
		Watermarks: watermarks,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statePath, data, 0o600); err != nil {
		t.Fatal(err)
	}

	st, err := OpenWithMaxQueue(statePath, 3)
	if err != nil {
		t.Fatal(err)
	}
	if got := st.QueueLen(); got != 3 {
		t.Fatalf("loaded queue len=%d, want 3", got)
	}
	if batch := st.PeekBatch(3); len(batch) != 3 || batch[0].InputTokens != 2 || batch[2].InputTokens != 4 {
		t.Fatalf("loaded queue did not retain newest records: %+v", batch)
	}
	st.mu.Lock()
	watermarkCount := len(st.state.Watermarks)
	st.mu.Unlock()
	if watermarkCount > maxPersistedLocalWatermarks {
		t.Fatalf("loaded watermarks=%d, want <=%d", watermarkCount, maxPersistedLocalWatermarks)
	}
	if !st.Dirty() {
		t.Fatal("expected bounded loaded state to be dirty for rewrite")
	}
}

func TestStoreDailySentPrunesInvalidAndOutOfRangeDays(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 27, 15, 0, 0, 0, time.UTC)
	st.nowFn = func() time.Time { return now }
	today := now.Format("2006-01-02")
	cutoff := now.AddDate(0, 0, -maxDailyHistoryDays).Format("2006-01-02")
	future := now.AddDate(0, 0, 1).Format("2006-01-02")
	st.mu.Lock()
	st.state.DailySent = map[string]int64{
		today:        4,
		cutoff:       2,
		"2026-01-01": 1,
		future:       9,
		"invalid":    7,
	}
	st.mu.Unlock()

	st.RecordSent(3)
	st.mu.Lock()
	_, hasToday := st.state.DailySent[today]
	_, hasCutoff := st.state.DailySent[cutoff]
	_, hasOld := st.state.DailySent["2026-01-01"]
	_, hasFuture := st.state.DailySent[future]
	_, hasInvalid := st.state.DailySent["invalid"]
	todaySent := st.state.DailySent[today]
	st.mu.Unlock()
	if !hasToday || !hasCutoff || hasOld || hasFuture || hasInvalid || todaySent != 7 {
		t.Fatalf("unexpected daily buckets: today=%v cutoff=%v old=%v future=%v invalid=%v total=%d", hasToday, hasCutoff, hasOld, hasFuture, hasInvalid, todaySent)
	}
}

func TestStoreConcurrentInMemoryUpdates(t *testing.T) {
	st, err := OpenWithMaxQueue(filepath.Join(t.TempDir(), "state.json"), 64)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)
	st.nowFn = func() time.Time { return now }

	const workers = 8
	const iterations = 200
	var wg sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				st.Enqueue([]protocol.UsageRecordDTO{{
					DedupKey:    fmt.Sprintf("memory-%d-%d", worker, i),
					InputTokens: int64(i),
				}})
				st.SetOffset(fmt.Sprintf("/memory/%d", worker), int64(i))
				st.SetWatermark(fmt.Sprintf("memory-%d-%d", worker, i), TokenWatermark{Total: int64(i)})
				st.RecordSent(1)
				batch, token := st.PeekBatchWithToken(2)
				if len(batch) > 0 {
					st.AckBatchToken(token, len(batch))
				}
			}
		}(worker)
	}
	wg.Wait()

	if got, want := st.TodaySent(), int64(workers*iterations); got != want {
		t.Fatalf("TodaySent=%d, want %d", got, want)
	}
	if got := st.QueueLen(); got > st.MaxQueueSize() {
		t.Fatalf("queue len=%d exceeds max=%d", got, st.MaxQueueSize())
	}
	st.mu.Lock()
	watermarkCount := len(st.state.Watermarks)
	offsetCount := len(st.state.Offsets)
	version := st.version
	st.mu.Unlock()
	if watermarkCount > maxPersistedLocalWatermarks || offsetCount > maxPersistedOffsets || version == 0 {
		t.Fatalf("unexpected in-memory state watermark=%d offset=%d version=%d", watermarkCount, offsetCount, version)
	}
}

func TestStoreSavePermissionsAndIdempotence(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "state.json")
	st, err := Open(statePath)
	if err != nil {
		t.Fatal(err)
	}
	st.SetOffset("/memory/save-check", 42)
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	if st.Dirty() {
		t.Fatal("store remained dirty after successful Save")
	}
	if err := fileperm.VerifyOwnerOnly(statePath); err != nil {
		t.Fatalf("saved state permissions: %v", err)
	}
	info, err := os.Stat(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		got := info.Mode().Perm()
		t.Fatalf("saved state mode=%#o, want 0600", got)
	}

	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	if st.Dirty() {
		t.Fatal("idempotent Save marked a clean store dirty")
	}
	reloaded, err := Open(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.GetOffset("/memory/save-check"); got != 42 {
		t.Fatalf("reloaded offset=%d, want 42", got)
	}
}
