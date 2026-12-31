package adapters

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TJRedwolf/tokenpulse/agent/config"
	"github.com/TJRedwolf/tokenpulse/agent/store"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

type customRegressionStore struct {
	*memOffsetStore
	fingerprints map[string]string
	claimed      string
	blocked      bool
}

func newCustomRegressionStore() *customRegressionStore {
	return &customRegressionStore{memOffsetStore: newMemStore(), fingerprints: make(map[string]string)}
}

func (s *customRegressionStore) GetFileFingerprint(path string) string { return s.fingerprints[path] }
func (s *customRegressionStore) SetFileFingerprint(path, value string) { s.fingerprints[path] = value }
func (s *customRegressionStore) CanReadFile(string) bool               { return !s.blocked }
func (s *customRegressionStore) ClaimFile(path string)                 { s.claimed = path }
func (s *customRegressionStore) CanDiagnoseFile(path string) bool      { return path == s.claimed }

func TestCustomRuleLegacyArrayRecovery(t *testing.T) {
	const path = "logs/events.json"
	const first = `{"extra":"a","in":1,"model":"m"}`
	const changed = `{"extra":"b","in":1,"model":"m"}`
	const second = `{"in":2,"model":"m"}`
	fields := compileCustomFields(config.CustomRuleFields{Model: "model", InputTokens: "in"})
	for _, scenario := range []string{"offset only", "changed body", "matched body", "fresh"} {
		t.Run(scenario, func(t *testing.T) {
			state := newCustomRegressionStore()
			if scenario != "fresh" {
				state.SetOffset(path, int64(len(first)+2))
			}
			if scenario == "changed body" || scenario == "matched body" {
				state.SetFileFingerprint(path, "v1:body:"+protocol.HashOneWay(first))
			}
			collect := func(rows string, commit bool) []protocol.UsageRecordDTO {
				t.Helper()
				data := []byte("[" + rows + "]")
				prev, legacy, backup := customJSONHistory(state, path, nil)
				got, valid, next := extractCustomJSONIncremental(state.DeviceID(), "array-log", path, fields, data, prev, legacy)
				if !valid {
					t.Fatal("invalid array")
				}
				if commit {
					saveCustomJSONCheckpoint(state, path, backup, int64(len(data)), next)
				}
				return got
			}
			row := changed
			if scenario == "matched body" {
				row = first
			}
			old := protocol.MakeDedupKey(state.DeviceID(), "array-log", "events", "idx-0")
			for _, commit := range []bool{false, true} {
				got := collect(row, commit)
				if scenario == "matched body" {
					if len(got) != 0 {
						t.Fatal("replayed an exact legacy match")
					}
				} else if len(got) != 1 || (got[0].DedupKey == old) != (scenario != "fresh") {
					t.Fatal("unexpected upload identity")
				}
			}
			if got := collect(changed, true); len(got) != 0 {
				t.Fatal("repeated metadata-only change")
			}
			// Simulate pruning both file entries, then starting a new adapter.
			delete(state.offsets, path)
			delete(state.fingerprints, path)
			if scenario == "fresh" {
				if len(state.offsets) != 0 || len(state.fingerprints) != 0 {
					t.Fatal("fresh file acquired a legacy snapshot")
				}
				return
			}
			if got := collect(changed, true); len(got) != 0 {
				t.Fatal("restored file lost its migrated history")
			}
			if scenario != "changed body" {
				if got := collect(second+","+changed, true); len(got) != 1 || got[0].DedupKey == old {
					t.Fatal("new insertion reused a migrated index")
				}
			}
		})
	}
}

func TestCustomRuleCollectLegacyArray(t *testing.T) {
	const first = `{"extra":"a","in":1,"model":"m"}`
	const changed = `{"extra":"b","in":1,"model":"m"}`
	const second = `{"in":2,"model":"m"}`
	rule := config.CustomRule{
		Name: "array-log", Glob: "events.json", Format: "json",
		Fields: config.CustomRuleFields{Model: "model", InputTokens: "in"},
	}
	for _, scenario := range []string{"prepend", "restore body", "empty offset", "bounded backup", "backup limit"} {
		t.Run(scenario, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, rule.Glob)
			st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
			if err != nil {
				t.Fatal(err)
			}
			next := func() *store.Checkpoint { return st.BeginCollection(protocol.ToolCustom, store.ToolRoots) }
			cp := next()
			cp.SetOffset(path, int64(len(first)+2))
			if scenario != "empty offset" {
				var history strings.Builder
				history.WriteString("v1:body:" + protocol.HashOneWay(first))
				if scenario == "backup limit" {
					for i := 0; history.Len() <= maxCustomJSONBackupBytes; i++ {
						history.WriteString(",body:" + protocol.HashOneWay(fmt.Sprint(i)))
					}
				}
				cp.SetFileFingerprint(path, history.String())
			}
			cp.Commit(nil)
			_, _, backup := customJSONHistory(next(), path, nil)
			adapter := NewCustomRulesAdapter([]config.CustomRule{rule})
			collect := func(rows string, want ...int64) []protocol.UsageRecordDTO {
				t.Helper()
				writeFixture(t, path, "["+rows+"]")
				cp := next()
				got, err := adapter.Collect(t.Context(), []string{dir}, cp)
				if err != nil || len(got) != len(want) {
					t.Fatalf("collected %d rows, want %d, err=%v", len(got), len(want), err)
				}
				for i, n := range want {
					if got[i].InputTokens != n {
						t.Fatalf("row %d: got %d, want %d", i, got[i].InputTokens, n)
					}
				}
				cp.Commit(got)
				return got
			}
			dedup := func(id string) string {
				return protocol.MakeDedupKey(deviceIDFromStore(st), rule.Name, "events", id)
			}
			usage := func(n int, occurrence int) string {
				obj := map[string]any{"model": "m", "in": n}
				return dedup(customJSONItemKey(compileCustomFields(rule.Fields), obj) + fmt.Sprintf(":%d", occurrence))
			}
			prune := func() {
				t.Helper()
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				st.PruneMissingOffsets()
				if next().GetOffset(path) != 0 {
					t.Fatal("primary checkpoint survived pruning")
				}
				adapter = NewCustomRulesAdapter([]config.CustomRule{rule})
			}
			switch scenario {
			case "prepend":
				got := collect(second+","+changed, 2, 1)
				if got[0].DedupKey != usage(2, 1) || got[1].DedupKey != dedup("idx-0") {
					t.Fatal("insertion stole the previous upload identity")
				}
				adapter = NewCustomRulesAdapter([]config.CustomRule{rule})
				collect(changed + "," + second)
			case "restore body":
				if collect(changed, 1)[0].DedupKey != dedup("idx-0") {
					t.Fatal("changed body lost the legacy index")
				}
				adapter = NewCustomRulesAdapter([]config.CustomRule{rule})
				collect(first)
				adapter = NewCustomRulesAdapter([]config.CustomRule{rule})
				if collect(first+","+first, 1)[0].DedupKey != usage(1, 2) {
					t.Fatal("restoring the original body consumed a second occurrence")
				}
			case "empty offset":
				collect("")
				if next().GetFileFingerprint(path) != "" || next().GetFileFingerprint(backup) != "" {
					t.Fatal("empty array completed offset migration")
				}
				collect("")
				prune()
				if collect(first, 1)[0].DedupKey != dedup("idx-0") {
					t.Fatal("restored array lost the legacy index")
				}
				collect(first)
			case "bounded backup":
				collect(changed, 1)
				snapshot := next().GetFileFingerprint(backup)
				rows := changed
				for n := 2; n <= 12; n++ {
					rows += fmt.Sprintf(`,{"in":%d,"model":"m"}`, n)
					if collect(rows, int64(n))[0].DedupKey != usage(n, 1) {
						t.Fatal("new row used a legacy index")
					}
				}
				if snapshot == "" || next().GetFileFingerprint(backup) != snapshot {
					t.Fatal("backup grew with unrelated new usages")
				}
				prune()
				collect(first)
				collect(first+","+first, 1)
			case "backup limit":
				collect(first)
				if size := len(next().GetFileFingerprint(backup)); size == 0 || size > maxCustomJSONBackupBytes {
					t.Fatalf("unexpected backup size %d", size)
				}
				if len(next().GetFileFingerprint(path)) <= maxCustomJSONBackupBytes {
					t.Fatal("primary history was truncated")
				}
				prune()
				collect(changed)
			}
		})
	}
}

func TestCustomRuleCompletedBodyMigration(t *testing.T) {
	const path = "logs/events.json"
	const limit = 64 << 10
	fields := compileCustomFields(config.CustomRuleFields{Model: "model", InputTokens: "in"})
	for _, count := range []int{2, 4096} {
		t.Run(fmt.Sprintf("%d bodies", count), func(t *testing.T) {
			state := newCustomRegressionStore()
			row := func(n int) string { return fmt.Sprintf(`{"in":%d,"model":"m"}`, n) }
			rows, bodies := make([]string, count), make([]string, count)
			for i := range rows {
				rows[i] = row(i + 1)
				bodies[i] = "body:" + protocol.HashOneWay(rows[i])
			}
			state.SetOffset(path, int64(len(strings.Join(rows, ","))+2))
			state.SetFileFingerprint(path, "v1:"+strings.Join(bodies, ","))
			_, _, backup := customJSONHistory(state, path, nil)
			var snapshot string
			for step := 0; step <= 3; step++ {
				if step > 0 {
					rows = append(rows, row(count+step))
				}
				data := []byte("[" + strings.Join(rows, ",") + "]")
				prev, legacy, target := customJSONHistory(state, path, nil)
				if legacy || (step == 0 && target == "") || (step > 0 && target != "") {
					t.Fatalf("step %d: unexpected migration state", step)
				}
				got, valid, next := extractCustomJSONIncremental(state.DeviceID(), "array-log", path, fields, data, prev, legacy)
				if !valid || len(got) != min(step, 1) {
					t.Fatalf("step %d: valid=%v, collected %d records", step, valid, len(got))
				}
				if step > 0 {
					key := customJSONItemKey(fields, map[string]any{"in": count + step, "model": "m"}) + ":1"
					if got[0].DedupKey != protocol.MakeDedupKey(state.DeviceID(), "array-log", "events", key) {
						t.Fatalf("step %d: new usage did not get its stable identity", step)
					}
				}
				saveCustomJSONCheckpoint(state, path, target, int64(len(data)), next)
				saved := loadCustomJSONMessageState(state, path)
				if state.GetOffset(path) != int64(len(data)) || saved == nil || len(saved.emittedKeys) != len(rows) ||
					strings.Contains(state.GetFileFingerprint(path), "body:") {
					t.Fatalf("step %d: incomplete primary checkpoint", step)
				}
				if step == 0 {
					snapshot = state.GetFileFingerprint(backup)
					if count == 4096 {
						// All slots have the same length and occurrence number.
						slot, _, _ := strings.Cut(strings.TrimPrefix(snapshot, customJSONMessageStatePrefix), ",")
						capacity := (limit - len(customJSONMessageStatePrefix) + 1) / (len(slot) + 1)
						retained := loadCustomJSONMessageState(state, backup)
						if len(snapshot) > limit || retained == nil || len(retained.emittedKeys) != capacity || capacity >= count {
							t.Fatalf("expected %d whole slots in the capped backup, got %d bytes", capacity, len(snapshot))
						}
					}
				} else if state.GetFileFingerprint(backup) != snapshot {
					t.Fatalf("step %d: completed migration rewrote the backup", step)
				}
				replay, valid, _ := extractCustomJSONIncremental(state.DeviceID(), "array-log", path, fields, data, saved, false)
				if !valid || len(replay) != 0 {
					t.Fatalf("step %d: replayed %d committed records", step, len(replay))
				}
			}
		})
	}
}

func TestCustomRuleFreshArrayReorder(t *testing.T) {
	const path = "logs/events.json"
	const first = `{"model":"m","in":1}`
	const second = `{"model":"m","in":2}`
	fields := compileCustomFields(config.CustomRuleFields{Model: "model", InputTokens: "in"})
	state := newCustomRegressionStore()
	collect := func(rows string) []protocol.UsageRecordDTO {
		t.Helper()
		data := []byte("[" + rows + "]")
		prev, legacy, backup := customJSONHistory(state, path, nil)
		if legacy || backup != "" {
			t.Fatal("fresh array entered index migration")
		}
		got, valid, next := extractCustomJSONIncremental(state.DeviceID(), "array-log", path, fields, data, prev, legacy)
		if !valid || next == nil || len(next.emittedKeys) != 2 {
			t.Fatal("expected two distinct usage identities")
		}
		saveCustomJSONCheckpoint(state, path, backup, int64(len(data)), next)
		return got
	}
	initial := collect(first + "," + second)
	if len(initial) != 2 || initial[0].DedupKey == initial[1].DedupKey {
		t.Fatal("expected two distinct records")
	}
	for i, row := range []string{first, second} {
		var obj map[string]any
		if !decodeCustomJSON([]byte(row), &obj) {
			t.Fatal("invalid row")
		}
		id := customJSONItemKey(fields, obj) + ":1"
		if !strings.HasPrefix(id, "usage:") || initial[i].DedupKey != protocol.MakeDedupKey(state.DeviceID(), "array-log", "events", id) {
			t.Fatalf("row %d did not use its usage identity", i)
		}
	}
	if got := collect(second + "," + first); len(got) != 0 {
		t.Fatalf("reordering replayed %d records", len(got))
	}
	// With no local history, the Hub must still see the same keys per row.
	delete(state.offsets, path)
	delete(state.fingerprints, path)
	replay := collect(second + "," + first)
	if len(replay) != 2 || replay[0].DedupKey != initial[1].DedupKey || replay[1].DedupKey != initial[0].DedupKey {
		t.Fatal("fresh replay depended on array position")
	}
}

// Exercise the real cursor, prefix verification and line parser with small
// in-memory fragments so a drain boundary needs only 64 bytes.
func scanCustomMemory(t *testing.T, state OffsetStore, path, data string, records ...protocol.UsageRecordDTO) ([]protocol.UsageRecordDTO, ScanDiagnostics, error) {
	t.Helper()
	var diag ScanDiagnostics
	ctx := context.WithValue(t.Context(), scanDiagnosticsKey{}, &diag)
	fields := compileCustomFields(config.CustomRuleFields{Model: "m", InputTokens: "n"})
	err := scanTrackedFile(ctx, path, state, &records, func() error {
		s := jsonlScan{start: state.GetOffset(path)}
		if fp, ok := state.(fileFingerprintStore); ok {
			if err := s.verifyPrefix(strings.NewReader(data), path, state, fp); err != nil {
				return err
			}
		}
		r := bufio.NewReaderSize(strings.NewReader(data[s.start:]), 32)
		return s.readLines(ctx, r, path, state, 24, 40, nil, func(line []byte, off int64) error {
			var obj map[string]any
			if decodeCustomJSON(line, &obj) {
				if rec, ok := extractCustomRecord(state.DeviceID(), "line-log", path, fmt.Sprintf("off-%d", off), fields, obj); ok {
					records = append(records, rec)
				}
			}
			return nil
		})
	})
	return records, diag, err
}

func TestCustomRuleSharedJSONLReplacement(t *testing.T) {
	const path = "events.jsonl"
	state := newCustomRegressionStore()
	a, b := ruleOffsets{state, "a\x00"}, ruleOffsets{state, "b\x00"}
	for i, row := range []string{`{"m":"x","n":1}`, `{"m":"y","n":2}`, `{"m":"long","n":3}`} {
		data := row + "\n"
		for _, scope := range []ruleOffsets{a, b} {
			got, _, err := scanCustomMemory(t, scope, path, data)
			if err != nil || len(got) != 1 || got[0].InputTokens != int64(i+1) {
				t.Fatalf("replacement %d: got %d records, err=%v", i, len(got), err)
			}
			if state.claimed != path || state.GetFileFingerprint(scope.prefix+path) == "" || state.GetFileFingerprint(path) != "" {
				t.Fatal("expected physical claim and rule-scoped fingerprint")
			}
		}
	}
	state.blocked = true
	if got, _, err := scanCustomMemory(t, a, path, `{"m":"blocked","n":4}`); err != nil || len(got) != 0 {
		t.Fatal("ignored file ownership")
	}
}

func TestCustomRuleCollectLineDrainBatch(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.jsonl")
	other := filepath.Join(dir, "b.jsonl")
	const first = `{"m":"x","n":1}` + "\n"
	const tail = `{"m":"y","n":2}` + "\n"
	const last = `{"m":"z","n":3}` + "\n"
	writeFixture(t, other, `{"m":"w","n":4}`+"\n")
	// A sparse gap crosses the production drain limit without a large fixture.
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteString(first); err == nil {
		_, err = f.Seek(maxJSONLLineBytes+maxOversizedLineDrainBytes, io.SeekCurrent)
	}
	if err == nil {
		_, err = f.WriteString(tail + last)
	}
	if err = errors.Join(err, f.Close()); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	adapter := NewCustomRulesAdapter([]config.CustomRule{{
		Name: "line-log", Glob: "*.jsonl", Format: "jsonl",
		Fields: config.CustomRuleFields{Model: "m", InputTokens: "n"},
	}})
	for round, want := range [][]int64{{1, 4}, {3}, nil} {
		cp := st.BeginCollection(protocol.ToolCustom, store.ToolRoots)
		got, diag, err := CollectWithDiagnostics(t.Context(), adapter, []string{dir}, cp)
		wantErrors := 0
		if round == 0 {
			wantErrors = 1
		}
		if err != nil || len(got) != len(want) || diag.ReadErrors != wantErrors {
			t.Fatalf("round %d: count=%d diagnostics=%+v err=%v", round, len(got), diag, err)
		}
		for i, n := range want {
			if got[i].InputTokens != n {
				t.Fatalf("round %d row %d: got %d, want %d", round, i, got[i].InputTokens, n)
			}
		}
		if (cp.GetOffset(jsonlDrainPrefix+path) > 0) != (round == 0) || cp.GetOffset(other) == 0 {
			t.Fatalf("round %d: failed to checkpoint both files", round)
		}
		cp.Commit(got)
	}
	if st.QueueLen() != 3 {
		t.Fatalf("queued %d rows, want 3", st.QueueLen())
	}
}

func TestLineDrainCustomCheckpoint(t *testing.T) {
	const path = "events.jsonl"
	const first = `{"m":"x","n":1}` + "\n"
	const tail = `{"m":"y","n":2}` + "\n"
	const last = `{"m":"z","n":3}` + "\n"
	state := newCustomRegressionStore()
	scope := ruleOffsets{state, "a\x00"}
	data := first + strings.Repeat("x", 64) + tail + last
	got, diag, err := scanCustomMemory(t, scope, path, data)
	if !errors.Is(err, errLineDrainExceeded) || !resumableLineDrain(scope, path, err) || diag.ReadErrors != 1 ||
		len(got) != 1 || got[0].InputTokens != 1 || scope.GetOffset(path) != int64(len(first)+64) {
		t.Fatalf("drain: count=%d diagnostics=%+v err=%v", len(got), diag, err)
	}
	if resumableLineDrain(scope, path, io.ErrUnexpectedEOF) || resumableLineDrain(nil, path, err) ||
		resumableLineDrain(state, path, err) {
		t.Fatal("treated a fatal error or missing checkpoint as recoverable")
	}
	if other, _, err := scanCustomMemory(t, scope, "other.jsonl", first); err != nil || len(other) != 1 {
		t.Fatal("failed to scan another file")
	}
	got, _, err = scanCustomMemory(t, scope, path, data)
	if err != nil || len(got) != 1 || got[0].InputTokens != 3 || scope.GetOffset(path) != int64(len(data)) {
		t.Fatal("drain tail was parsed or the next line was lost")
	}
}

func TestLineDrainMultipleRounds(t *testing.T) {
	const path, other = "events.jsonl", "other.jsonl"
	const first = `{"m":"x","n":1}` + "\n"
	const tail = `{"m":"y","n":2}` + "\n"
	const last = `{"m":"z","n":3}` + "\n"
	const normal = `{"m":"w","n":4}` + "\n"
	for _, scenario := range []string{"newline", "append after EOF"} {
		t.Run(scenario, func(t *testing.T) {
			scope := ruleOffsets{newCustomRegressionStore(), "a\x00"}
			data := first + strings.Repeat("x", 3*64)
			if scenario == "newline" {
				data += tail + last
			} else {
				data += "x"
			}
			for round := 1; round <= 3; round++ {
				got, _, err := scanCustomMemory(t, scope, path, data)
				end := int64(len(first) + round*64)
				if !resumableLineDrain(scope, path, err) || scope.GetOffset(path) != end {
					t.Fatalf("round %d: offset=%d, want %d, err=%v", round, scope.GetOffset(path), end, err)
				}
				if round == 1 {
					if len(got) != 1 || got[0].InputTokens != 1 {
						t.Fatal("lost the record before the oversized line")
					}
				} else if len(got) != 0 {
					t.Fatal("replayed a record during drain")
				}
				// A normal file shares this checkpoint and must advance independently.
				rows := strings.Repeat(normal, round)
				batch, _, err := scanCustomMemory(t, scope, other, rows, got...)
				id := fmt.Sprintf("off-%d", len(rows)-len(normal))
				want := protocol.MakeDedupKey(scope.DeviceID(), "line-log", "other", id)
				if err != nil || len(batch) != len(got)+1 || batch[len(got)].InputTokens != 4 ||
					batch[len(got)].DedupKey != want || scope.GetOffset(other) != int64(len(rows)) || scope.GetOffset(path) != end {
					t.Fatalf("round %d: normal file lost progress or replayed records", round)
				}
			}
			if scenario == "append after EOF" {
				got, _, err := scanCustomMemory(t, scope, path, data)
				if err != nil || len(got) != 0 || scope.GetOffset(jsonlDrainPrefix+path) != int64(len(data)) {
					t.Fatal("unterminated line lost its drain marker at EOF")
				}
				data += tail + last
			}
			got, _, err := scanCustomMemory(t, scope, path, data)
			if err != nil || len(got) != 1 || got[0].InputTokens != 3 || scope.GetOffset(path) != int64(len(data)) ||
				scope.GetOffset(jsonlDrainPrefix+path) != 0 {
				t.Fatal("expected only the valid record after the newline and a cleared drain marker")
			}
			for name, rows := range map[string]string{path: data, other: strings.Repeat(normal, 3)} {
				if got, _, err := scanCustomMemory(t, scope, name, rows); err != nil || len(got) != 0 {
					t.Fatalf("unexpected replay of %s", name)
				}
			}
		})
	}
}

func TestJSONLOversizedEOFResume(t *testing.T) {
	const path = "events.jsonl"
	const tail = `{"m":"y","n":2}`
	const last = `{"m":"z","n":3}` + "\n"
	for _, size := range []int{25, 48} {
		for _, state := range []OffsetStore{newMemStore(), newCustomRegressionStore()} {
			data := strings.Repeat("x", size)
			for _, extra := range []string{"", tail} {
				data += extra
				if got, _, err := scanCustomMemory(t, state, path, data); err != nil || len(got) != 0 {
					t.Fatalf("size %d: unexpected EOF record or read error: %v", size, err)
				}
			}
			data += "\n" + last
			got, _, err := scanCustomMemory(t, state, path, data)
			if err != nil || len(got) != 1 || got[0].InputTokens != 3 || state.GetOffset(path) != int64(len(data)) {
				t.Fatalf("size %d: expected only the next complete line", size)
			}
		}
	}
}
