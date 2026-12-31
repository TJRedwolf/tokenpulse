package adapters

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/TJRedwolf/tokenpulse/agent/store"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

// DetectResult describes whether an AI coding tool's local logs were found and readable.
type DetectResult struct {
	Tool      string   `json:"tool"`
	Detected  bool     `json:"detected"`
	Paths     []string `json:"paths,omitempty"`
	FileCount int      `json:"file_count"`
	Readable  bool     `json:"readable"`
	Error     string   `json:"error,omitempty"`
}

// OffsetStore tracks incremental per-file read offsets and the persistent device ID.
type OffsetStore interface {
	GetOffset(path string) int64
	SetOffset(path string, offset int64)
	DeviceID() string
}

// WatermarkStore is an optional extension of OffsetStore for persisting cumulative token watermarks.
type WatermarkStore interface {
	GetWatermark(key string) (store.TokenWatermark, bool)
	SetWatermark(key string, wm store.TokenWatermark)
}

type sessionTokenWatermark struct {
	input      int64
	output     int64
	cacheRead  int64
	cacheWrite int64
}

func (w sessionTokenWatermark) delta(prev sessionTokenWatermark, hasPrev bool) (in, out, cr, cw int64, changed bool) {
	if !hasPrev {
		return w.input, w.output, w.cacheRead, w.cacheWrite, w.input > 0 || w.output > 0 || w.cacheRead > 0 || w.cacheWrite > 0
	}
	if w.input > prev.input {
		in = w.input - prev.input
	}
	if w.output > prev.output {
		out = w.output - prev.output
	}
	if w.cacheRead > prev.cacheRead {
		cr = w.cacheRead - prev.cacheRead
	}
	if w.cacheWrite > prev.cacheWrite {
		cw = w.cacheWrite - prev.cacheWrite
	}
	return in, out, cr, cw, in > 0 || out > 0 || cr > 0 || cw > 0
}

func (w sessionTokenWatermark) mergeMax(other sessionTokenWatermark) sessionTokenWatermark {
	if other.input > w.input {
		w.input = other.input
	}
	if other.output > w.output {
		w.output = other.output
	}
	if other.cacheRead > w.cacheRead {
		w.cacheRead = other.cacheRead
	}
	if other.cacheWrite > w.cacheWrite {
		w.cacheWrite = other.cacheWrite
	}
	return w
}

func loadSessionWatermark(state OffsetStore, key string) (sessionTokenWatermark, bool) {
	ws, ok := state.(WatermarkStore)
	if !ok || ws == nil {
		return sessionTokenWatermark{}, false
	}
	wm, found := ws.GetWatermark(key)
	if !found {
		return sessionTokenWatermark{}, false
	}
	return sessionTokenWatermark{
		input:      wm.Input,
		output:     wm.Output,
		cacheRead:  wm.CacheRead,
		cacheWrite: wm.CacheWrite,
	}, true
}

func saveSessionWatermark(state OffsetStore, key string, wm sessionTokenWatermark) {
	ws, ok := state.(WatermarkStore)
	if !ok || ws == nil {
		return
	}
	ws.SetWatermark(key, store.TokenWatermark{
		Input:      wm.input,
		Output:     wm.output,
		CacheRead:  wm.cacheRead,
		CacheWrite: wm.cacheWrite,
		Total:      satAddTokens(satAddTokens(wm.input, wm.output), satAddTokens(wm.cacheRead, wm.cacheWrite)),
	})
}

func loadTotalWatermark(state OffsetStore, key string) (int64, bool) {
	ws, ok := state.(WatermarkStore)
	if !ok || ws == nil {
		return 0, false
	}
	wm, found := ws.GetWatermark(key)
	if !found {
		return 0, false
	}
	return wm.Total, true
}

func saveTotalWatermark(state OffsetStore, key string, total int64) {
	ws, ok := state.(WatermarkStore)
	if !ok || ws == nil {
		return
	}
	ws.SetWatermark(key, store.TokenWatermark{Total: total})
}

// AgentAdapter is a 100% read-only local log collector for a specific AI coding tool.
type AgentAdapter interface {
	Name() string
	Detect(roots []string) DetectResult
	Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error)
}

type ScanDiagnostics struct {
	ReadErrors  int
	ParseErrors *int
}

type scanDiagnosticsKey struct{}

func CollectWithDiagnostics(ctx context.Context, adapter AgentAdapter, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, ScanDiagnostics, error) {
	var diagnostics ScanDiagnostics
	switch adapter.(type) {
	case *ClaudeCodeAdapter, *CodexAdapter, *genericJSONLAdapter:
		diagnostics.ParseErrors = new(int)
	}
	records, err := adapter.Collect(context.WithValue(ctx, scanDiagnosticsKey{}, &diagnostics), roots, state)
	return records, diagnostics, err
}

func fileDiagnostics(ctx context.Context, state OffsetStore, path string) *ScanDiagnostics {
	if ctx == nil {
		return nil
	}
	diagnostics, _ := ctx.Value(scanDiagnosticsKey{}).(*ScanDiagnostics)
	if diagnostics == nil || ctx.Err() != nil {
		return nil
	}
	if !canDiagnoseTrackedFile(state, path) {
		return nil
	}
	return diagnostics
}

func canDiagnoseTrackedFile(state OffsetStore, path string) bool {
	checkpoint, ok := state.(interface{ CanDiagnoseFile(string) bool })
	return !ok || checkpoint.CanDiagnoseFile(path)
}

func noteReadFailure(ctx context.Context, state OffsetStore, path string, err error) {
	if err == nil || errors.Is(err, os.ErrNotExist) {
		return
	}
	if diagnostics := fileDiagnostics(ctx, state, path); diagnostics != nil {
		diagnostics.ReadErrors++
	}
}

var usageKey = regexp.MustCompile(`"(usage|token_usage|last_token_usage)"\s*:`)

func noteUsageDecodeFailure(ctx context.Context, state OffsetStore, path string, line []byte, err error) {
	diagnostics := fileDiagnostics(ctx, state, path)
	if diagnostics == nil || diagnostics.ParseErrors == nil {
		return
	}
	if mismatch, ok := err.(*json.UnmarshalTypeError); ok {
		if !strings.Contains("."+mismatch.Field+".", ".usage.") && !strings.Contains("."+mismatch.Field+".", ".token_usage.") && !strings.Contains("."+mismatch.Field+".", ".last_token_usage.") {
			return
		}
	} else if !usageKey.Match(line) {
		return
	}
	(*diagnostics.ParseErrors)++
}

// DefaultAdapters returns all built-in read-only AI tool adapters.
func DefaultAdapters() []AgentAdapter {
	return []AgentAdapter{
		&ClaudeCodeAdapter{},
		&CodexAdapter{},
		&GeminiCLIAdapter{},
		&OpenCodeAdapter{},
		&ClineAdapter{},
		&AntigravityAdapter{},
		&PiAdapter{},
		&HermesAdapter{},
		&CursorAdapter{},
		&KiloCodeAdapter{},
		&OpenClawAdapter{},
		&CopilotAdapter{},
		NewKimiAdapter(),
		&CodeBuddyAdapter{},
		&WorkBuddyAdapter{},
		&DeepSeekHarnessAdapter{},
		&CodeFuseAdapter{},
		&QoderAdapter{},
		&GrokAdapter{},
		&ZedAdapter{},
		&GooseAdapter{},
		&ZCodeAdapter{},
		&KiroAdapter{},
		NewOMPAdapter(),
		NewCraftAdapter(),
		&DroidAdapter{},
		&DevinAdapter{},
		&MiniMaxCodeAdapter{},
		NewRaftAdapter(),
		NewCindyAdapter(),
		NewStepCodeAdapter(),
		&AlmaAdapter{},
		&CatPawAdapter{},
		&DimAdapter{},
		&LiveAgentAdapter{},
		&OpenMausBotAdapter{},
	}
}

type fileEmittedIndices struct {
	lastLen     int
	emitted     map[int]struct{}
	emittedKeys map[string]struct{}
}

func deviceIDFromStore(state OffsetStore) string {
	if state != nil {
		if id := strings.TrimSpace(state.DeviceID()); id != "" {
			return id
		}
	}
	return "local"
}

// scanJSONLIncremental reads a JSONL file from the last stored byte offset and invokes
// handleLine for each complete JSON line. Partial trailing lines without a newline are
// only consumed if they are valid JSON, preventing data loss on concurrent writes.
func scanJSONLIncremental(ctx context.Context, path string, state OffsetStore, records *[]protocol.UsageRecordDTO, handleLine func(line []byte, lineOffset int64) error) error {
	return scanJSONLIncrementalFiltered(ctx, path, state, records, nil, handleLine)
}

// scanJSONLIncrementalFiltered behaves like scanJSONLIncremental but skips invoking
// handleLine when prefilter is non-nil and returns false for the trimmed line.
// Offsets still advance past skipped complete lines.
func scanJSONLIncrementalFiltered(ctx context.Context, path string, state OffsetStore, records *[]protocol.UsageRecordDTO, prefilter func([]byte) bool, handleLine func(line []byte, lineOffset int64) error) error {
	return scanTrackedFile(ctx, path, state, records, func() error {
		return scanJSONLIncrementalFilteredWithLimit(ctx, path, state, maxJSONLLineBytes, prefilter, handleLine)
	})
}

type fileClaimer interface {
	CanReadFile(path string) bool
	ClaimFile(path string)
}

func canReadTrackedFile(state OffsetStore, path string) bool {
	checkpoint, ok := state.(fileClaimer)
	return !ok || checkpoint.CanReadFile(path)
}

type fileFingerprintStore interface {
	GetFileFingerprint(path string) string
	SetFileFingerprint(path, fingerprint string)
}

// Use one open file for fingerprinting, metadata replay and scanning so a rename
// cannot pair records from the old file with a fingerprint from the new one.
type jsonlScan struct {
	file   *os.File
	start  int64
	digest hash.Hash
}

func openJSONLScan(path string, state OffsetStore) (*jsonlScan, error) {
	s := &jsonlScan{}
	if state != nil {
		s.start = state.GetOffset(path)
	}
	fingerprints, tracked := state.(fileFingerprintStore)
	if !tracked && s.start > 0 {
		if info, err := statRegularFile(path); err == nil && s.start == info.Size() {
			return s, nil
		}
	}
	f, info, err := openRegularReadOnly(path)
	if err != nil {
		return nil, err
	}
	if s.start < 0 || s.start > info.Size() {
		s.start = 0
		state.SetOffset(path, 0)
	}
	if tracked {
		if err := s.verifyPrefix(f, path, state, fingerprints); err != nil {
			f.Close()
			return nil, err
		}
	}
	if s.start == info.Size() {
		f.Close()
		return s, nil
	}
	s.file = f
	return s, nil
}

func (s *jsonlScan) verifyPrefix(r io.Reader, path string, state OffsetStore, fingerprints fileFingerprintStore) error {
	s.digest = sha256.New()
	if s.start == 0 {
		return nil
	}
	if _, err := io.CopyN(s.digest, r, s.start); err != nil {
		return err
	}
	current := hex.EncodeToString(s.digest.Sum(nil))
	stored := fingerprints.GetFileFingerprint(path)
	if stored == "" {
		// Preserve a legacy cursor and establish its first fingerprint.
		state.SetOffset(path, s.start)
		fingerprints.SetFileFingerprint(path, current)
	} else if stored != current {
		s.start = 0
		s.digest.Reset()
		state.SetOffset(path, 0)
	}
	return nil
}

// Session adapters need the verified offset before consulting path-based caches.
func prepareTrackedJSONL(ctx context.Context, path string, state OffsetStore, reset func()) *jsonlScan {
	if !canReadTrackedFile(state, path) {
		return nil
	}
	s, err := openJSONLScan(path, state)
	if err != nil {
		noteReadFailure(ctx, state, path, err)
		return nil
	}
	if s.start == 0 {
		reset() // This includes truncation to an empty file.
	}
	if s.file == nil {
		return nil
	}
	return s
}

func (s *jsonlScan) prefix() io.Reader {
	return io.NewSectionReader(s.file, 0, s.start)
}

func (s *jsonlScan) readFiltered(ctx context.Context, path string, state OffsetStore, records *[]protocol.UsageRecordDTO, prefilter func([]byte) bool, handleLine func([]byte, int64) error) error {
	defer s.file.Close()
	return scanTrackedFile(ctx, path, state, records, func() error {
		return s.read(ctx, path, state, maxJSONLLineBytes, prefilter, handleLine)
	})
}

func claimTrackedFile(state OffsetStore, path string) {
	if checkpoint, ok := state.(fileClaimer); ok {
		checkpoint.ClaimFile(path)
	}
}

func scanTrackedFile(ctx context.Context, path string, state OffsetStore, records *[]protocol.UsageRecordDTO, scan func() error) error {
	if !canReadTrackedFile(state, path) {
		return nil
	}
	before := len(*records)
	err := scan()
	if len(*records) > before {
		claimTrackedFile(state, path)
	}
	noteReadFailure(ctx, state, path, err)
	return err
}

func resumeJSONLOffset(state OffsetStore, path string, size int64) int64 {
	if state == nil {
		return 0
	}
	offset := state.GetOffset(path)
	if offset < 0 || offset > size {
		state.SetOffset(path, 0)
		return 0
	}
	return offset
}

func scanJSONLIncrementalFilteredWithLimit(ctx context.Context, path string, state OffsetStore, maxLineBytes int, prefilter func([]byte) bool, handleLine func(line []byte, lineOffset int64) error) error {
	s, err := openJSONLScan(path, state)
	if err != nil || s.file == nil {
		return err
	}
	defer s.file.Close()
	return s.read(ctx, path, state, maxLineBytes, prefilter, handleLine)
}

func (s *jsonlScan) read(ctx context.Context, path string, state OffsetStore, maxLineBytes int, prefilter func([]byte) bool, handleLine func([]byte, int64) error) error {
	if maxLineBytes <= 0 {
		maxLineBytes = maxJSONLLineBytes
	}
	if _, err := s.file.Seek(s.start, io.SeekStart); err != nil {
		return err
	}
	reader := acquireJSONLReader(s.file)
	defer releaseJSONLReader(reader)
	return s.readLines(ctx, reader, path, state, maxLineBytes, maxOversizedLineDrainBytes, prefilter, handleLine)
}

// A nonzero marker is valid only for the exact cursor inside the oversized line.
// Offset-only stores need the same protection as fingerprint-capable stores.
const jsonlDrainPrefix = "jsonl-drain\x00"

func resumableLineDrain(state OffsetStore, path string, err error) bool {
	if state == nil || !errors.Is(err, errLineDrainExceeded) {
		return false
	}
	end := state.GetOffset(jsonlDrainPrefix + path)
	return end > 0 && end == state.GetOffset(path)
}

func (s *jsonlScan) readLines(ctx context.Context, reader *bufio.Reader, path string, state OffsetStore, maxLineBytes int, maxDrainBytes int64, prefilter func([]byte) bool, handleLine func([]byte, int64) error) error {
	curOffset := s.start
	var drainEnd int64
	if state != nil {
		drainEnd = state.GetOffset(jsonlDrainPrefix + path)
	}
	draining := drainEnd > 0 && drainEnd == s.start
	var scanErr error

	for {
		if err := ctx.Err(); err != nil {
			break
		}
		limit := maxLineBytes
		if draining {
			limit = 0
		}
		line, n, oversized, hasNewline, readErr := readLineBoundedWithDigest(ctx, reader, limit, maxDrainBytes, s.digest)
		if n > 0 {
			if oversized {
				// The reader already hashed the discarded fragments.
				curOffset += n
				draining = !hasNewline
			} else if readErr == nil || readErr == io.EOF {
				trimmed := bytes.TrimSpace(line)
				if !hasNewline && len(trimmed) > 0 && !json.Valid(trimmed) {
					// Incomplete line at EOF; do not advance offset past it.
					break
				}
				// Hash exactly the bytes consumed, before callbacks can change the file.
				if s.digest != nil {
					s.digest.Write(line)
				}
				lineStart := curOffset
				curOffset += n
				if len(trimmed) > 0 && (prefilter == nil || prefilter(trimmed)) {
					if err := handleLine(trimmed, lineStart); err != nil {
						return err
					}
				}
			}
		}
		if readErr != nil {
			if errors.Is(readErr, errLineDrainExceeded) {
				scanErr = readErr
			} else if readErr != io.EOF {
				return readErr
			}
			break
		}
	}
	s.advance(state, path, curOffset)
	var nextDrainEnd int64
	if draining {
		nextDrainEnd = curOffset
	}
	if state != nil && nextDrainEnd != drainEnd {
		state.SetOffset(jsonlDrainPrefix+path, nextDrainEnd)
	}
	return scanErr
}

func (s *jsonlScan) advance(state OffsetStore, path string, end int64) {
	if state == nil || end == s.start {
		return
	}
	state.SetOffset(path, end)
	if s.digest != nil {
		state.(fileFingerprintStore).SetFileFingerprint(path, hex.EncodeToString(s.digest.Sum(nil)))
	}
}
