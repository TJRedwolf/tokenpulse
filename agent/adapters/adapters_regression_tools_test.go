package adapters

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/TJRedwolf/tokenpulse/agent/store"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/klauspost/compress/zstd"
)

// Only the file handle is synthetic. Use the normal fingerprint check, line
// reader and checkpoint, and count metadata replays separately from hashing.
type memorySessionLog struct {
	t       *testing.T
	data    string
	scan    jsonlScan
	replays int
}

func (l *memorySessionLog) open(_ context.Context, path string, state OffsetStore, reset func()) *sessionLogScan {
	l.t.Helper()
	if !canReadTrackedFile(state, path) {
		return nil
	}
	l.scan = jsonlScan{start: resumeJSONLOffset(state, path, int64(len(l.data)))}
	if err := l.scan.verifyPrefix(strings.NewReader(l.data), path, state, state.(fileFingerprintStore)); err != nil {
		l.t.Fatal(err)
	}
	if l.scan.start == 0 {
		reset()
	}
	if l.scan.start == int64(len(l.data)) {
		return nil
	}
	file, err := fstest.MapFS{path: {Data: []byte(l.data)}}.Open(path)
	if err != nil {
		l.t.Fatal(err)
	}
	return &sessionLogScan{l, file, l.scan.start}
}

func (l *memorySessionLog) prefix() io.Reader {
	l.replays++
	return strings.NewReader(l.data[:l.scan.start])
}

func (l *memorySessionLog) readFiltered(ctx context.Context, path string, state OffsetStore, records *[]protocol.UsageRecordDTO, filter func([]byte) bool, handle func([]byte, int64) error) error {
	reader := acquireJSONLReader(strings.NewReader(l.data[l.scan.start:]))
	defer releaseJSONLReader(reader)
	return scanTrackedFile(ctx, path, state, records, func() error {
		return l.scan.readLines(ctx, reader, path, state, maxJSONLLineBytes, maxOversizedLineDrainBytes, filter, handle)
	})
}

func collectSessionInputs(t *testing.T, adapter AgentAdapter, path string, cp *store.Checkpoint, want ...int64) []protocol.UsageRecordDTO {
	t.Helper()
	records, err := adapter.Collect(t.Context(), []string{path}, cp)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != len(want) {
		t.Fatalf("got %d records, want %d", len(records), len(want))
	}
	for i, input := range want {
		if got := records[i].InputTokens; got != input {
			t.Fatalf("record %d input = %d, want %d", i, got, input)
		}
	}
	return records
}

func TestGrokCollectCheckpointReplay(t *testing.T) {
	const path = "updates.jsonl"
	turn := func(session string, total int) string {
		return fmt.Sprintf(`{"method":"session/update","params":{"sessionId":%q,"update":{"sessionUpdate":"user_message_chunk","totalTokens":%d}}}`+"\n", session, total)
	}
	t.Run("incomplete rollback", func(t *testing.T) {
		log := &memorySessionLog{t: t, data: turn("B", 20)}
		a := &GrokAdapter{open: log.open}
		begin := store.NewMemoryCheckpoints("device")
		cp := begin(a.Name(), store.DefaultRoots)
		cp.Commit(collectSessionInputs(t, a, path, cp, 20))
		offset, fingerprint := cp.GetOffset(path), cp.GetFileFingerprint(path)

		full := turn("B", 3) + turn("B", 8)
		log.data = full[:len(full)-3]
		cp = begin(a.Name(), store.DefaultRoots)
		cp.Commit(collectSessionInputs(t, a, path, cp))
		cp = begin(a.Name(), store.DefaultRoots)
		if cp.GetOffset(path) != offset || cp.GetFileFingerprint(path) != fingerprint || loadGrokState(cp, path).lastTotal != 20 {
			t.Fatal("partial replay replaced the committed cursor, fingerprint or total")
		}
		log.data = full
		cp.Commit(collectSessionInputs(t, a, path, cp, 3, 5))
		collectSessionInputs(t, a, path, begin(a.Name(), store.DefaultRoots))
	})
	t.Run("discard and retry", func(t *testing.T) {
		log := &memorySessionLog{t: t, data: turn("B", 20)}
		a := &GrokAdapter{open: log.open}
		begin := store.NewMemoryCheckpoints("device")
		cp := begin(a.Name(), store.DefaultRoots)
		cp.Commit(collectSessionInputs(t, a, path, cp, 20))
		log.data += turn("B", 30)
		collectSessionInputs(t, a, path, begin(a.Name(), store.DefaultRoots), 10)
		cp = begin(a.Name(), store.DefaultRoots)
		cp.Commit(collectSessionInputs(t, a, path, cp, 10))
		collectSessionInputs(t, a, path, begin(a.Name(), store.DefaultRoots))
	})
	t.Run("earlier session before committed session", func(t *testing.T) {
		log := &memorySessionLog{t: t, data: turn("A", 5) + turn("B", 20)}
		a := &GrokAdapter{open: log.open}
		begin := store.NewMemoryCheckpoints("device")
		cp := begin(a.Name(), store.DefaultRoots)
		cp.Commit(collectSessionInputs(t, a, path, cp, 5, 20))
		log.data = turn("A", 5) + turn("B", 30)
		cp = begin(a.Name(), store.DefaultRoots)
		records := collectSessionInputs(t, a, path, cp, 10)
		if records[0].SessionHash != protocol.HashOneWay("B") {
			t.Fatal("delta belongs to the wrong session")
		}
		cp.Commit(records)
	})
}

type grokMemoryStore struct {
	*memOffsetStore
	watermarks map[string]store.TokenWatermark
}

func (s *grokMemoryStore) GetWatermark(path string) (store.TokenWatermark, bool) {
	wm, ok := s.watermarks[path]
	return wm, ok
}

func (s *grokMemoryStore) SetWatermark(path string, wm store.TokenWatermark) {
	s.watermarks[path] = wm
}

func TestGrokRewrittenPrefixTurnDeltas(t *testing.T) {
	const path = "updates.jsonl"
	st := &grokMemoryStore{newMemStore(), make(map[string]store.TokenWatermark)}
	warm := grokFileState{lastTotal: 20, sessionMark: grokSessionMark("same")}
	warm.save(st, path)
	cold := loadGrokState(st, path)
	for _, tc := range []struct {
		name     string
		previous grokFileState
		session  string
		totals   []int64
		want     []int64
	}{
		{"same turn grows", warm, "same", []int64{30}, []int64{10}},
		{"restart", cold, "same", []int64{30}, []int64{10}},
		{"old turns before growth", cold, "same", []int64{5, 12, 30, 40}, []int64{10, 10}},
		{"unchanged", warm, "same", []int64{5, 20}, nil},
		{"counter rollback", warm, "same", []int64{3, 8}, []int64{3, 5}},
		{"new session", cold, "other", []int64{30}, []int64{30}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			turns := newGrokTurns(tc.previous, 100, 101)
			var baseline int64
			for _, total := range tc.totals {
				turns.flush(st.DeviceID(), "grok", tc.session, grokSessionMark(tc.session), baseline, total, time.Unix(1765000000, 0))
				baseline = total
			}
			if len(turns.records) != len(tc.want) {
				t.Fatalf("got %d turns, want %d", len(turns.records), len(tc.want))
			}
			for i, want := range tc.want {
				if got := turns.records[i].InputTokens; got != want {
					t.Fatalf("turn %d got %d, want %d", i, got, want)
				}
			}
		})
	}
}

func TestGrokReplayResetsCommittedBaseline(t *testing.T) {
	const path = "updates.jsonl"
	for _, tc := range []struct {
		name    string
		session string
		size    int64
		total   int64
	}{
		{"new session grows past old total", "other", 101, 30},
		{"shorter file with higher total", "same", 99, 30},
		{"lower counter in longer file", "same", 101, 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := &grokMemoryStore{newMemStore(), make(map[string]store.TokenWatermark)}
			st.SetOffset(path, 100)
			old := grokFileState{lastTotal: 20, sessionMark: grokSessionMark("same")}
			old.save(st, path)
			offset := st.GetOffset(path)
			st.SetOffset(path, 0)
			turns := newGrokTurns(loadGrokState(st, path), offset, tc.size)
			mark := grokSessionMark(tc.session)
			ts := time.Unix(1765000000, 0)
			turns.flush(st.DeviceID(), "grok", tc.session, mark, 0, 3, ts)
			turns.flush(st.DeviceID(), "grok", tc.session, mark, 3, tc.total, ts)
			if len(turns.records) != 2 {
				t.Fatalf("expected both new turns, got %d", len(turns.records))
			}
			first, second := turns.records[0].InputTokens, turns.records[1].InputTokens
			if first != 3 || second != tc.total-3 {
				t.Fatalf("got %d + %d, want full new total %d", first, second, tc.total)
			}
		})
	}
}

type codexReadCounter struct {
	*bytes.Reader
	read int
}

func (r *codexReadCounter) ReadAt(p []byte, off int64) (int, error) {
	n, err := r.Reader.ReadAt(p, off)
	r.read += n
	return n, err
}

func TestCodexCollectZstdMissingProgress(t *testing.T) {
	const path = "session.jsonl.zst"
	const first = "{\"usage\":{\"input_tokens\":3}}\n"
	const second = "{\"usage\":{\"input_tokens\":5}}\n"
	encoder, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1))
	if err != nil {
		t.Fatal(err)
	}
	defer encoder.Close()
	data := encoder.EncodeAll([]byte(first+second), nil)
	budget := int64(len(first))
	a := &CodexAdapter{scanZstd: func(ctx context.Context, path string, state OffsetStore, limit int64, handle func([]byte, int64, bool) error) error {
		return scanCodexZstdReader(ctx, path, bytes.NewReader(data), int64(len(data)), 123, state, min(budget, limit), maxCodexZstdTotalBytes, handle)
	}}
	begin := store.NewMemoryCheckpoints("device")
	cp := begin(a.Name(), store.DefaultRoots)
	cp.Commit(collectSessionInputs(t, a, path, cp, 3))
	partial := begin(a.Name(), store.DefaultRoots)
	if partial.GetOffset("zstd-progress\x00"+path) != budget {
		t.Fatal("expected a resumable first pass")
	}

	// Recreate the surviving offsets without the progress entry.
	begin = store.NewMemoryCheckpoints("device")
	cp = begin(a.Name(), store.DefaultRoots)
	for _, key := range []string{path, "zstd-mtime\x00" + path, "zstd-fingerprint\x00" + path} {
		cp.SetOffset(key, partial.GetOffset(key))
	}
	cp.Commit(nil)
	budget = maxCodexZstdPassBytes
	cp = begin(a.Name(), store.DefaultRoots)
	cp.Commit(collectSessionInputs(t, a, path, cp, 3, 5))
	collectSessionInputs(t, a, path, begin(a.Name(), store.DefaultRoots))
}

func TestCodexZstdSameSizeAndMtimeReplacement(t *testing.T) {
	encoder, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1))
	if err != nil {
		t.Fatal(err)
	}
	defer encoder.Close()
	const first = `{"n":1}` + "\n"
	const second = `{"n":2}` + "\n"
	old := encoder.EncodeAll([]byte(first+second), nil)
	replacement := encoder.EncodeAll([]byte(second+first), nil)
	if len(old) != len(replacement) {
		t.Fatal("expected equal compressed sizes")
	}
	t.Run("bounded cache hit", func(t *testing.T) {
		const limit = 64 << 10
		archive := bytes.Repeat(old, limit/len(old)+1)
		state := newMemStore()
		scan := func() (int, int) {
			t.Helper()
			reader := &codexReadCounter{Reader: bytes.NewReader(archive)}
			lines := 0
			err := scanCodexZstdReader(context.Background(), "large.jsonl.zst", reader,
				int64(len(archive)), 123, state, maxCodexZstdPassBytes, maxCodexZstdTotalBytes, func([]byte, int64, bool) error {
					lines++
					return nil
				})
			if err != nil {
				t.Fatal(err)
			}
			return reader.read, lines
		}
		if _, lines := scan(); lines == 0 {
			t.Fatal("initial scan did not decode the archive")
		}
		if n, lines := scan(); n != limit || lines != 0 {
			t.Fatalf("cache hit read %d bytes and decoded %d lines, want %d and 0", n, lines, limit)
		}
		copy(archive, replacement)
		if _, lines := scan(); lines == 0 {
			t.Fatal("equal-size replacement with changed prefix was skipped")
		}
	})
	for _, tc := range []struct {
		name   string
		budget int64
		want   string
	}{
		{"at EOF", 1024, first + second},
		{"partial progress", int64(len(first)), first},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := newMemStore()
			scan := func(data []byte, limit int64) string {
				t.Helper()
				var emitted strings.Builder
				err := scanCodexZstdReader(context.Background(), "session.jsonl.zst", bytes.NewReader(data),
					int64(len(data)), 123, state, limit, maxCodexZstdTotalBytes, func(line []byte, _ int64, emit bool) error {
						if emit {
							emitted.Write(line)
							emitted.WriteByte('\n')
						}
						return nil
					})
				if err != nil {
					t.Fatal(err)
				}
				return emitted.String()
			}
			if got := scan(old, tc.budget); got != tc.want {
				t.Fatalf("unexpected first pass %q", got)
			}
			if got := scan(replacement, 1024); got != second+first {
				t.Fatalf("replacement did not restart at byte zero, got %q", got)
			}
			if got := scan(replacement, 1024); got != "" {
				t.Fatalf("unchanged archive emitted %q", got)
			}
		})
	}
}

func TestCodexReplayDuplicateSnapshotPreservesPendingUsage(t *testing.T) {
	prefix := strings.Join([]string{
		`{"payload":{"info":{"total_token_usage":{"input_tokens":20}}}}`,
		`{"type":"token_usage_record","payload":{"usage":{"input_tokens":7}}}`,
		`{"payload":{"info":{"total_token_usage":{"input_tokens":20},"last_token_usage":{"input_tokens":4}}}}`,
	}, "\n")
	meta := peekCodexSessionMeta(context.Background(), strings.NewReader(prefix))
	if !meta.hasPendingTUR || meta.pendingTUR.input != 7 {
		t.Fatal("duplicate snapshot consumed the pending usage")
	}
	last := &codexTokenUsage{InputTokens: 7}
	if got := meta.snapshotUsage(&codexTokenUsage{InputTokens: 27}, last); got != nil || meta.hasPendingTUR {
		t.Fatal("the first matching snapshot should consume the pending usage without emitting")
	}
	if got := meta.snapshotUsage(&codexTokenUsage{InputTokens: 34}, last); got == nil || got.InputTokens != 7 {
		t.Fatal("a subsequent independent snapshot should emit")
	}
}

func TestCopilotCollectEmptyCoverage(t *testing.T) {
	const path = "events.jsonl"
	const fallback = "{\"name\":\"agent\",\"traceId\":\"one\",\"attributes\":{\"gen_ai.usage.input_tokens\":3}}\n"
	log := &memorySessionLog{t: t, data: fallback}
	a := &CopilotAdapter{open: log.open}
	begin := store.NewMemoryCheckpoints("device")
	collect := func(want ...int64) {
		t.Helper()
		cp := begin(a.Name(), store.DefaultRoots)
		cp.Commit(collectSessionInputs(t, a, path, cp, want...))
	}
	collect(3)
	if c, ok := a.covered[path]; !ok || len(c.traces) != 0 || len(c.responses) != 0 {
		t.Fatal("non-chat scan did not cache empty coverage")
	}
	for range 3 {
		log.data += fallback
		collect(3)
	}
	if log.replays != 0 {
		t.Fatalf("warm appends replayed the prefix %d times", log.replays)
	}
	a = &CopilotAdapter{open: log.open}
	for range 2 {
		log.data += fallback
		collect(3)
	}
	if log.replays != 1 {
		t.Fatalf("cold appends replayed the prefix %d times, want 1", log.replays)
	}
	log.data += strings.Replace(fallback, "agent", "chat", 1)
	collect(3)
	log.data += fallback
	collect()
	log.data = strings.Repeat(" ", len(log.data)) + fallback
	collect(3)
}

func TestCopilotReplayChatCoverage(t *testing.T) {
	prefix := strings.Join([]string{
		`{"name":"chat model","traceId":"one","attributes":{"gen_ai.usage.input_tokens":8,"gen_ai.response.id":"first"}}`,
		`{"traceId":"two","attributes":{"gen_ai.operation.name":"chat","gen_ai.usage.output_tokens":2}}`,
		`{"name":"chat","traceId":"empty","attributes":{"gen_ai.usage.input_tokens":0}}`,
		`{"name":"agent","traceId":"other","attributes":{"gen_ai.usage.input_tokens":3}}`,
	}, "\n")
	c := &copilotFileCovered{traces: make(map[string]struct{}), responses: make(map[string]struct{})}
	if err := c.replay(context.Background(), strings.NewReader(prefix), "device", "session"); err != nil {
		t.Fatal(err)
	}
	fallback, ok := c.parseSpan([]byte(`{"name":"agent","traceId":"one","attributes":{"gen_ai.usage.input_tokens":8,"gen_ai.response.id":"different"}}`), 0, "device", "session")
	if !ok || fallback.isChat || !c.covers(fallback) {
		t.Fatal("fallback sharing only the trace should be suppressed")
	}
	if !c.covers(copilotCandidate{responseID: "first"}) || !c.covers(copilotCandidate{traceID: "two"}) {
		t.Fatal("expected both response and operation-based chat coverage")
	}
	if len(c.traces) != 2 || len(c.responses) != 1 || c.covers(copilotCandidate{traceID: "other"}) {
		t.Fatal("non-chat or empty spans should not add coverage")
	}
	for i := range maxCopilotCoveredEntries {
		id := strconv.Itoa(i)
		if len(c.traces) < maxCopilotCoveredEntries {
			c.traces[id] = struct{}{}
		}
		if len(c.responses) < maxCopilotCoveredEntries {
			c.responses[id] = struct{}{}
		}
	}
	chat := `{"name":"chat","traceId":"new","attributes":{"gen_ai.usage.input_tokens":1,"gen_ai.response.id":"new"}}`
	if err := c.replay(context.Background(), strings.NewReader(chat), "device", "session"); err != nil {
		t.Fatal(err)
	}
	if len(c.traces) > maxCopilotCoveredEntries || len(c.responses) > maxCopilotCoveredEntries {
		t.Fatal("replay exceeded the coverage limits")
	}
}
