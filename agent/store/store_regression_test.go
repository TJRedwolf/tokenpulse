package store

import (
	"fmt"
	"testing"
	"time"
)

func TestOTLPFullLegacyQuotaSurvivesScopeMigration(t *testing.T) {
	begin := NewMemoryCheckpoints("fixture")
	legacy := begin("otlp", ToolRoots)
	key := func(i int) string { return fmt.Sprintf("otlp:%016x", i) }
	for i := range maxPersistedOTLPWatermarks {
		legacy.SetWatermark(key(i), TokenWatermark{Total: int64(i + 1), SampleUnixNano: 10})
	}
	legacy.Commit(nil)
	checkLegacy := func() {
		t.Helper()
		for i := range maxPersistedOTLPWatermarks {
			wm, ok := legacy.store.GetWatermark(key(i))
			if !ok || wm.Total != int64(i+1) || wm.SampleUnixNano != 10 {
				t.Fatalf("legacy baseline %d was lost or changed", i)
			}
		}
	}
	first := begin("otlp", ToolRoots)
	first.SetWatermark(key(0)+"#scope", TokenWatermark{Total: 5, SampleUnixNano: 20})
	first.Commit(nil)
	checkLegacy()
	if _, ok := legacy.store.GetWatermark(key(0) + "#scope"); !ok {
		t.Fatal("first migrated scope was not retained")
	}

	// Empty scopes also consume the active quota, never the legacy quota.
	active := begin("otlp", ToolRoots)
	for i := range maxPersistedOTLPWatermarks {
		active.SetWatermark(key(i)+"#", TokenWatermark{Total: 8, SampleUnixNano: 30})
	}
	active.Commit(nil)
	checkLegacy()
	if n := len(legacy.store.state.Watermarks) - maxPersistedOTLPWatermarks; n <= 0 || n > maxPersistedOTLPWatermarks {
		t.Fatalf("active scope count outside quota: %d", n)
	}
}

func TestCommitSweepsOrphanFingerprintsAfterFileBatch(t *testing.T) {
	batch := NewMemoryCheckpoints("fixture")("reader", SharedRoots)
	st := batch.store
	st.state.FileFingerprints = map[string]string{"orphan": "stale"}
	// Offset writes and new claims both read the clock. The orphan must
	// survive all of them, so this detects per-item sweeps without timing.
	st.nowFn = func() time.Time {
		if _, ok := st.state.FileFingerprints["orphan"]; !ok {
			t.Fatal("orphan fingerprint swept during the batch")
		}
		return time.Unix(1, 0)
	}
	const files = 64
	for i := range files {
		path := fmt.Sprintf("file-%d", i)
		batch.SetOffset(path, 1)
		batch.SetFileFingerprint(path, "live")
		batch.ClaimFile(path)
	}
	batch.Commit(nil)
	if _, ok := st.state.FileFingerprints["orphan"]; ok || len(st.state.FileFingerprints) != files {
		t.Fatal("batch did not remove exactly the orphan fingerprint")
	}
	for i := range files {
		path := fmt.Sprintf("file-%d", i)
		if st.state.Offsets[path].Reader != "reader" || st.GetFileFingerprint("reader\x00"+path) != "live" {
			t.Fatalf("lost ownership or fingerprint for %s", path)
		}
	}
}

func TestClaimBatchPrunesOnlyOrphanFingerprints(t *testing.T) {
	for _, keepTracked := range []bool{true, false} {
		t.Run(fmt.Sprintf("tracked=%t", keepTracked), func(t *testing.T) {
			batch := NewMemoryCheckpoints("fixture")("reader", SharedRoots)
			st := batch.store
			st.state.FileFingerprints = map[string]string{"missing-a": "stale", "missing-b": "stale"}
			if keepTracked {
				// An existing zero offset is valid even when this batch never touches it.
				st.SetOffset("tracked", 0)
				st.SetFileFingerprint("tracked", "live")
			}
			batch.ClaimFile("first")
			batch.ClaimFile("second")
			batch.Commit(nil)

			if keepTracked {
				if len(st.state.FileFingerprints) != 1 || st.GetFileFingerprint("tracked") != "live" {
					t.Fatal("claim batch must retain only the tracked fingerprint")
				}
			} else if st.state.FileFingerprints != nil {
				t.Fatal("empty fingerprint map was retained after removing all orphans")
			}
		})
	}
}
