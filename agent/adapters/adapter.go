package adapters

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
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
	if checkpoint, ok := state.(*store.Checkpoint); ok && !checkpoint.CanDiagnoseFile(path) {
		return nil
	}
	return diagnostics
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

func canReadTrackedFile(state OffsetStore, path string) bool {
	if checkpoint, ok := state.(*store.Checkpoint); ok {
		return checkpoint.CanReadFile(path)
	}
	return true
}

type fileFingerprintStore interface {
	GetFileFingerprint(path string) string
	SetFileFingerprint(path, fingerprint string)
}

const fileFingerprintBytes = 4096

func fileHeadFingerprint(path string, offset int64) (string, error) {
	f, _, err := openRegularReadOnly(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	hash := sha256.New()
	limit := offset
	if limit < 0 {
		limit = 0
	}
	if _, err := io.Copy(hash, io.LimitReader(f, limit)); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func updateFileFingerprint(state OffsetStore, path string) {
	store, ok := state.(fileFingerprintStore)
	if !ok {
		return
	}
	offset := state.GetOffset(path)
	if offset <= 0 {
		return
	}
	if fingerprint, err := fileHeadFingerprint(path, offset); err == nil {
		store.SetFileFingerprint(path, fingerprint)
	}
}

func claimTrackedFile(state OffsetStore, path string) {
	if checkpoint, ok := state.(*store.Checkpoint); ok {
		checkpoint.ClaimFile(path)
	}
}

func scanTrackedFile(ctx context.Context, path string, state OffsetStore, records *[]protocol.UsageRecordDTO, scan func() error) error {
	checkpoint, tracked := state.(*store.Checkpoint)
	if tracked && !checkpoint.CanReadFile(path) {
		return nil
	}
	before := len(*records)
	err := scan()
	if tracked && len(*records) > before {
		checkpoint.ClaimFile(path)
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
	if maxLineBytes <= 0 {
		maxLineBytes = maxJSONLLineBytes
	}
	// Fast path: stat before open so unchanged historical JSONL files avoid open/close syscalls.
	if state != nil {
		if stInfo, stErr := statRegularFile(path); stErr == nil {
			if off := state.GetOffset(path); off > 0 && off <= stInfo.Size() {
				fingerprintOK := true
				if fingerprintStore, ok := state.(fileFingerprintStore); ok {
					if current, fingerprintErr := fileHeadFingerprint(path, off); fingerprintErr == nil {
						stored := fingerprintStore.GetFileFingerprint(path)
						if stored == "" {
							fingerprintStore.SetFileFingerprint(path, current)
						} else if stored != current {
							state.SetOffset(path, 0)
							fingerprintStore.SetFileFingerprint(path, current)
						}
					} else {
						fingerprintOK = false
					}
				}
				off = state.GetOffset(path)
				if fingerprintOK && off > 0 && off == stInfo.Size() {
					return nil
				}
			}
		}
	}
	f, info, err := openRegularReadOnly(path)
	if err != nil {
		return err
	}
	defer f.Close()

	startOffset := resumeJSONLOffset(state, path, info.Size())
	if startOffset == info.Size() {
		updateFileFingerprint(state, path)
		return nil
	}

	if _, err := f.Seek(startOffset, io.SeekStart); err != nil {
		return err
	}

	reader := acquireJSONLReader(f)
	defer releaseJSONLReader(reader)
	curOffset := startOffset

	for {
		if err := ctx.Err(); err != nil {
			break
		}
		line, n, oversized, hasNewline, readErr := readLineBoundedCtx(ctx, reader, maxLineBytes, maxOversizedLineDrainBytes)
		if n > 0 {
			if oversized {
				// Skip oversized line while advancing offset so we don't stall.
				curOffset += n
			} else if readErr == nil || readErr == io.EOF {
				trimmed := bytes.TrimSpace(line)
				if !hasNewline && len(trimmed) > 0 && !json.Valid(trimmed) {
					// Incomplete line at EOF; do not advance offset past it.
					break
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
			if readErr == io.EOF {
				break
			}
			if errors.Is(readErr, errLineDrainExceeded) && state != nil && curOffset != startOffset {
				state.SetOffset(path, curOffset)
			}
			return readErr
		}
	}

	if state != nil && curOffset != startOffset {
		state.SetOffset(path, curOffset)
	}
	updateFileFingerprint(state, path)
	return nil
}
