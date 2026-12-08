package store

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

func TestStoreOffsetsQueueAndCounters(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")

	st, err := OpenWithMaxQueue(statePath, 3)
	if err != nil {
		t.Fatalf("OpenWithMaxQueue failed: %v", err)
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

	info, err := os.Stat(statePath)
	if err != nil {
		t.Fatalf("Stat failed: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 permissions, got %o", info.Mode().Perm())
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
