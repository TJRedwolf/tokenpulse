package adapters

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"strings"
	"sync"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

const (
	codexZstdPrefixBytes    = 64 * 1024                  // compressed bytes checked on each poll
	maxCodexZstdPassBytes   = 64 * 1024 * 1024           // 64 MiB per pass
	maxCodexZstdTotalBytes  = 512 * 1024 * 1024          // 512 MiB hard ceiling per archive
	codexZstdDone           = maxCodexZstdTotalBytes + 1 // Outside the range of valid resume offsets.
	minCodexZstdRatioFloor  = 16 * 1024 * 1024           // 16 MiB floor before ratio cap applies
	maxCodexZstdDecompRatio = 100
)

var errCodexZstdLimitExceeded = errors.New("codex zstd archive exceeds decompression limit")

type codexUsageKey struct {
	input      int64
	output     int64
	cacheRead  int64
	cacheWrite int64
}

type codexFileMeta struct {
	sessionID      string
	cwd            string
	model          string
	hasSessionMeta bool
	hasPrevTCTot   bool
	prevTCTot      codexUsageKey
	hasPendingTUR  bool
	pendingTUR     codexUsageKey
}

// CodexAdapter reads anonymized token usage from OpenAI Codex CLI local JSONL and .jsonl.zst session logs.
type CodexAdapter struct {
	mu        sync.Mutex
	metaCache map[string]codexFileMeta
	scanZstd  func(context.Context, string, OffsetStore, int64, func([]byte, int64, bool) error) error
}

func (a *CodexAdapter) Name() string {
	return protocol.ToolCodex
}

func codexDefaultRoots() []string {
	return []string{
		"~/.codex/sessions",
		"~/.codex/archived_sessions",
	}
}

func isCodexFile(_ string, d fs.DirEntry) bool {
	if d.IsDir() {
		return false
	}
	lower := strings.ToLower(d.Name())
	return strings.HasSuffix(lower, ".jsonl") || strings.HasSuffix(lower, ".jsonl.zst")
}

func (a *CodexAdapter) Detect(roots []string) DetectResult {
	return detectWithRoots(a.Name(), roots, codexDefaultRoots(), isCodexFile)
}

type codexTokenUsage struct {
	InputTokens              int64 `json:"input_tokens"`
	CachedInputTokens        int64 `json:"cached_input_tokens"`
	CachedTokens             int64 `json:"cached_tokens"`
	CacheWriteInputTokens    int64 `json:"cache_write_input_tokens"`
	CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
	OutputTokens             int64 `json:"output_tokens"`
	InputTokensDetails       *struct {
		CachedTokens        int64 `json:"cached_tokens"`
		CacheCreationTokens int64 `json:"cache_creation_tokens"`
	} `json:"input_tokens_details"`
}

type codexThreadSettings struct {
	Model             string `json:"model"`
	CollaborationMode *struct {
		Settings *struct {
			Model string `json:"model"`
		} `json:"settings"`
	} `json:"collaboration_mode"`
}

func (ts *codexThreadSettings) activeModel() string {
	if ts == nil {
		return ""
	}
	var collabModel string
	if ts.CollaborationMode != nil && ts.CollaborationMode.Settings != nil {
		collabModel = ts.CollaborationMode.Settings.Model
	}
	return firstNonEmpty(ts.Model, collabModel)
}

type codexLogEntry struct {
	ID        string           `json:"id"`
	Timestamp string           `json:"timestamp"`
	Type      string           `json:"type"`
	Model     string           `json:"model"`
	Usage     *codexTokenUsage `json:"usage"`
	Payload   *struct {
		ID         string `json:"id"`
		ResponseID string `json:"response_id"`
		Type       string `json:"type"`
		CWD        string `json:"cwd"`
		Model      string `json:"model"`
		Info       *struct {
			Model           string           `json:"model"`
			LastTokenUsage  *codexTokenUsage `json:"last_token_usage"`
			TotalTokenUsage *codexTokenUsage `json:"total_token_usage"`
		} `json:"info"`
		Usage            *codexTokenUsage     `json:"usage"`
		ThreadTokenUsage *codexTokenUsage     `json:"thread_token_usage"`
		ThreadSettings   *codexThreadSettings `json:"thread_settings"`
	} `json:"payload"`
}

func codexExtractCacheRead(u *codexTokenUsage) int64 {
	if u == nil {
		return 0
	}
	cacheRead := u.CachedInputTokens
	if cacheRead == 0 {
		cacheRead = u.CachedTokens
	}
	if cacheRead == 0 && u.InputTokensDetails != nil {
		cacheRead = u.InputTokensDetails.CachedTokens
	}
	return cacheRead
}

func codexExtractCacheWrite(u *codexTokenUsage) int64 {
	if u == nil {
		return 0
	}
	cacheWrite := u.CacheWriteInputTokens
	if cacheWrite == 0 {
		cacheWrite = u.CacheCreationInputTokens
	}
	if cacheWrite == 0 && u.InputTokensDetails != nil {
		cacheWrite = u.InputTokensDetails.CacheCreationTokens
	}
	return maxInt64Zero(cacheWrite)
}

func codexUsageTuple(u *codexTokenUsage) codexUsageKey {
	if u == nil {
		return codexUsageKey{}
	}
	return codexUsageKey{
		input:      u.InputTokens,
		output:     u.OutputTokens,
		cacheRead:  codexExtractCacheRead(u),
		cacheWrite: codexExtractCacheWrite(u),
	}
}

// A duplicate total is a no-op, even when it includes last_token_usage.
// Only a fresh snapshot may consume a pending token_usage_record.
func (m *codexFileMeta) snapshotUsage(total, last *codexTokenUsage) *codexTokenUsage {
	var delta codexUsageKey
	var hasDelta bool
	if total != nil {
		current := codexUsageTuple(total)
		if m.hasPrevTCTot {
			if current == m.prevTCTot {
				return nil
			}
			delta = codexUsageKey{
				input:      current.input - m.prevTCTot.input,
				output:     current.output - m.prevTCTot.output,
				cacheRead:  current.cacheRead - m.prevTCTot.cacheRead,
				cacheWrite: current.cacheWrite - m.prevTCTot.cacheWrite,
			}
			hasDelta = delta.input >= 0 && delta.output >= 0 && delta.cacheRead >= 0 && delta.cacheWrite >= 0
		}
		m.prevTCTot = current
		m.hasPrevTCTot = true
	}
	if last == nil {
		return nil
	}
	lastKey := codexUsageTuple(last)
	if m.hasPendingTUR {
		m.hasPendingTUR = false
		if lastKey == m.pendingTUR {
			return nil
		}
	} else if hasDelta && delta != lastKey &&
		delta.input >= lastKey.input && delta.output >= lastKey.output &&
		delta.cacheRead >= lastKey.cacheRead && delta.cacheWrite >= lastKey.cacheWrite {
		return &codexTokenUsage{
			InputTokens:           delta.input,
			OutputTokens:          delta.output,
			CachedInputTokens:     delta.cacheRead,
			CacheWriteInputTokens: delta.cacheWrite,
		}
	}
	return last
}

func (a *CodexAdapter) Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error) {
	resolved := resolveRoots(roots, codexDefaultRoots())
	files, err := sessionLogPaths(resolved, isCodexFile, a.scanZstd != nil)
	if err != nil {
		return nil, err
	}

	deviceID := deviceIDFromStore(state)
	var records []protocol.UsageRecordDTO
	activeFiles := make(map[string]struct{}, len(files))

	for _, path := range files {
		if ctx.Err() != nil {
			break
		}
		activeFiles[path] = struct{}{}
		base := filepath.Base(path)
		meta := codexFileMeta{
			sessionID: strings.TrimSuffix(strings.TrimSuffix(base, ".zst"), ".jsonl"),
		}

		handleLine := func(line []byte, lineOffset int64, emit bool) error {
			var entry codexLogEntry
			if err := json.Unmarshal(line, &entry); err != nil {
				if emit {
					noteUsageDecodeFailure(ctx, state, path, line, err)
				}
				return nil
			}

			if entry.Model != "" {
				meta.model = entry.Model
			}
			if entry.Payload != nil {
				if entry.Type == "session_meta" {
					if !meta.hasSessionMeta && entry.Payload.ID != "" {
						meta.sessionID = entry.Payload.ID
						meta.hasSessionMeta = true
					}
					if entry.Payload.CWD != "" {
						meta.cwd = entry.Payload.CWD
					}
					if entry.Payload.Model != "" {
						meta.model = entry.Payload.Model
					}
					if m := entry.Payload.ThreadSettings.activeModel(); m != "" {
						meta.model = m
					}
					return nil
				}
				if entry.Type == "turn_context" {
					if entry.Payload.CWD != "" {
						meta.cwd = entry.Payload.CWD
					}
					if entry.Payload.Model != "" {
						meta.model = entry.Payload.Model
					}
					if m := entry.Payload.ThreadSettings.activeModel(); m != "" {
						meta.model = m
					}
					return nil
				}
				if entry.Payload.Model != "" {
					meta.model = entry.Payload.Model
				}
				if entry.Payload.Info != nil && entry.Payload.Info.Model != "" {
					meta.model = entry.Payload.Info.Model
				}
				if m := entry.Payload.ThreadSettings.activeModel(); m != "" {
					meta.model = m
				}
			}

			var usage *codexTokenUsage
			var msgID string
			switch {
			case entry.Type == "token_usage_record":
				if entry.Payload == nil || entry.Payload.Usage == nil {
					return nil
				}
				usage = entry.Payload.Usage
				meta.pendingTUR = codexUsageTuple(usage)
				meta.hasPendingTUR = true
				msgID = firstNonEmpty(entry.ID, entry.Payload.ResponseID, entry.Payload.ID)
			case entry.Payload != nil && entry.Payload.Info != nil:
				info := entry.Payload.Info
				usage = meta.snapshotUsage(info.TotalTokenUsage, info.LastTokenUsage)
				msgID = firstNonEmpty(entry.ID, entry.Payload.ID)
			case entry.Payload != nil && entry.Payload.Usage != nil:
				usage = entry.Payload.Usage
				msgID = firstNonEmpty(entry.ID, entry.Payload.ID)
			case entry.Usage != nil:
				usage = entry.Usage
				msgID = entry.ID
			}
			if usage == nil {
				return nil
			}

			if !emit {
				return nil
			}
			usedModel := meta.model
			if usedModel == "" {
				usedModel = "codex"
			}

			cacheRead := maxInt64Zero(codexExtractCacheRead(usage))
			cacheWrite := codexExtractCacheWrite(usage)
			if msgID == "" {
				msgID = fmt.Sprintf("off-%d", lineOffset)
			}

			uncachedInput := subtractCacheRead(usage.InputTokens, satAddTokens(cacheRead, cacheWrite))

			rec, ok := buildRecord(
				deviceID,
				protocol.ToolCodex,
				usedModel,
				meta.sessionID,
				msgID,
				meta.cwd,
				uncachedInput,
				usage.OutputTokens,
				cacheRead,
				cacheWrite,
				parseTimestamp(entry.Timestamp),
			)
			if ok {
				records = append(records, rec)
			}
			return nil
		}

		if strings.HasSuffix(strings.ToLower(path), ".zst") {
			scan := a.scanZstd
			if scan == nil {
				scan = scanCodexZstd
			}
			_ = scanTrackedFile(ctx, path, state, &records, func() error {
				return scan(ctx, path, state, maxCodexZstdPassBytes, func(line []byte, offset int64, emit bool) error {
					if len(line) == 0 || !codexLineMatches(line) {
						return nil
					}
					return handleLine(line, offset, emit)
				})
			})
			continue
		}

		scan := prepareTrackedJSONL(ctx, path, state, func() {
			a.mu.Lock()
			delete(a.metaCache, path)
			a.mu.Unlock()
		})
		if scan == nil {
			continue
		}
		if scan.start > 0 {
			// Use cached session metadata when available; fall back to scanning [0, scan.start) once.
			a.mu.Lock()
			cached, ok := a.metaCache[path]
			a.mu.Unlock()
			if ok {
				if cached.sessionID != "" {
					meta.sessionID = cached.sessionID
				}
				if cached.cwd != "" {
					meta.cwd = cached.cwd
				}
				if cached.model != "" {
					meta.model = cached.model
				}
				meta.hasSessionMeta = cached.hasSessionMeta
				meta.hasPrevTCTot = cached.hasPrevTCTot
				meta.prevTCTot = cached.prevTCTot
				meta.hasPendingTUR = cached.hasPendingTUR
				meta.pendingTUR = cached.pendingTUR
			} else {
				peeked := peekCodexSessionMeta(ctx, scan.prefix())
				if peeked.sessionID != "" {
					meta.sessionID = peeked.sessionID
				}
				if peeked.cwd != "" {
					meta.cwd = peeked.cwd
				}
				if peeked.model != "" {
					meta.model = peeked.model
				}
				meta.hasSessionMeta = peeked.hasSessionMeta
				meta.hasPrevTCTot = peeked.hasPrevTCTot
				meta.prevTCTot = peeked.prevTCTot
				meta.hasPendingTUR = peeked.hasPendingTUR
				meta.pendingTUR = peeked.pendingTUR
			}
		}

		if err := scan.readFiltered(ctx, path, state, &records, codexLineMatches, func(line []byte, offset int64) error { return handleLine(line, offset, true) }); err != nil {
			continue
		}

		a.mu.Lock()
		if a.metaCache == nil {
			a.metaCache = make(map[string]codexFileMeta)
		}
		a.metaCache[path] = meta
		a.mu.Unlock()
	}

	if ctx.Err() == nil {
		a.mu.Lock()
		for path := range a.metaCache {
			if _, ok := activeFiles[path]; !ok {
				delete(a.metaCache, path)
			}
		}
		a.mu.Unlock()
	}

	return records, nil
}

func codexLineMatches(line []byte) bool {
	return bytes.Contains(line, []byte(`"usage"`)) ||
		bytes.Contains(line, []byte(`"last_token_usage"`)) ||
		bytes.Contains(line, []byte(`"total_token_usage"`)) ||
		bytes.Contains(line, []byte(`"token_usage_record"`)) ||
		bytes.Contains(line, []byte(`"session_meta"`)) ||
		bytes.Contains(line, []byte(`"turn_context"`)) ||
		bytes.Contains(line, []byte(`"model"`))
}

func codexZstdMaxAllowed(compressedSize int64) int64 {
	maxAllowed := int64(minCodexZstdRatioFloor)
	if compressedSize > 0 {
		if compressedSize >= maxCodexZstdTotalBytes/maxCodexZstdDecompRatio {
			maxAllowed = maxCodexZstdTotalBytes
		} else if byRatio := compressedSize * maxCodexZstdDecompRatio; byRatio > maxAllowed {
			maxAllowed = byRatio
		}
	}
	if maxAllowed > maxCodexZstdTotalBytes {
		maxAllowed = maxCodexZstdTotalBytes
	}
	return maxAllowed
}

func scanCodexZstd(ctx context.Context, path string, state OffsetStore, budget int64, handleLine func(line []byte, lineOffset int64, emit bool) error) error {
	return scanCodexZstdWithCeiling(ctx, path, nil, state, budget, maxCodexZstdTotalBytes, handleLine)
}

func scanCodexZstdWithCeiling(ctx context.Context, path string, _ fs.FileInfo, state OffsetStore, budget, maxAllowed int64, handleLine func(line []byte, lineOffset int64, emit bool) error) error {
	f, info, err := openRegularReadOnly(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return scanCodexZstdReader(ctx, path, f, info.Size(), info.ModTime().UnixNano(), state, budget, maxAllowed, handleLine)
}

func scanCodexZstdReader(ctx context.Context, path string, f io.ReaderAt, size, mtime int64, state OffsetStore, budget, maxAllowed int64, handleLine func(line []byte, lineOffset int64, emit bool) error) error {
	if budget <= 0 {
		budget = maxCodexZstdPassBytes
	}
	if maxAllowed <= 0 {
		maxAllowed = maxCodexZstdTotalBytes
	}
	maxAllowed = min(maxAllowed, codexZstdMaxAllowed(size))
	// A missing (evicted) progress key reads as zero and must restart the archive.
	mtimeKey, progressKey := "zstd-mtime\x00"+path, "zstd-progress\x00"+path
	fingerprintKey := "zstd-fingerprint\x00" + path
	var resume, fingerprint int64
	if state != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Check a bounded compressed prefix on the same handle as the decoder.
		prefixSize := min(size, codexZstdPrefixBytes)
		digest := sha256.New()
		if _, err := io.CopyN(digest, io.NewSectionReader(f, 0, prefixSize), prefixSize); err != nil {
			return err
		}
		fingerprint = int64(binary.BigEndian.Uint64(digest.Sum(nil))>>1) | 1
		if state.GetOffset(path) == size && state.GetOffset(mtimeKey) == mtime && state.GetOffset(fingerprintKey) == fingerprint {
			resume = state.GetOffset(progressKey)
			if resume == codexZstdDone {
				return nil
			}
		}
	}
	saveProgress := func(next int64) {
		if state != nil {
			state.SetOffset(path, size)
			state.SetOffset(mtimeKey, mtime)
			state.SetOffset(fingerprintKey, fingerprint)
			state.SetOffset(progressKey, next)
		}
	}
	if resume >= maxAllowed {
		saveProgress(codexZstdDone)
		return errCodexZstdLimitExceeded
	}

	zr, err := acquireZstdDecoder()
	if err != nil {
		return err
	}
	if err := zr.Reset(io.NewSectionReader(f, 0, size)); err != nil {
		releaseZstdDecoder(zr)
		return err
	}
	defer releaseZstdDecoder(zr)

	windowLimit := resume + budget
	atCeiling := false
	if windowLimit < resume || windowLimit >= maxAllowed {
		windowLimit = maxAllowed
		atCeiling = true
	}

	// Zstd streams are not seekable. Replay the prefix for session/model context,
	// emitting only complete records that end beyond the previous checkpoint.
	window := &io.LimitedReader{R: zr, N: windowLimit}
	reader := acquireJSONLReader(window)
	defer releaseJSONLReader(reader)
	var offset int64
	next := int64(codexZstdDone)
	var hitCeiling bool
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		line, n, oversized, newline, readErr := readLineBoundedCtx(ctx, reader, maxJSONLLineBytes, maxOversizedLineDrainBytes)
		if readErr != nil && readErr != io.EOF {
			return readErr
		}
		if readErr == io.EOF && window.N == 0 {
			var probe [1]byte
			pn, perr := zr.Read(probe[:])
			if pn > 0 {
				if atCeiling {
					hitCeiling = true
				} else {
					next = offset + n
				}
			} else if perr != nil && perr != io.EOF {
				return perr
			}
		}
		if !oversized && len(line) > 0 && (newline || (next == codexZstdDone && !hitCeiling)) {
			trimmed := bytes.TrimSpace(line)
			if !newline && bytes.HasPrefix(trimmed, []byte("{")) && !json.Valid(trimmed) {
				break
			}
			if err := handleLine(trimmed, offset, offset+n > resume); err != nil {
				return err
			}
		}
		offset += n
		if readErr == io.EOF {
			break
		}
	}
	saveProgress(next)
	if hitCeiling {
		return errCodexZstdLimitExceeded
	}
	return nil
}

func peekCodexSessionMeta(ctx context.Context, prefix io.Reader) codexFileMeta {
	var meta codexFileMeta
	r := acquireJSONLReader(prefix)
	defer releaseJSONLReader(r)
	for {
		line, n, oversized, _, readErr := readLineBoundedCtx(ctx, r, maxJSONLLineBytes, maxOversizedLineDrainBytes)
		if n > 0 && !oversized {
			if bytes.Contains(line, []byte(`"session_meta"`)) ||
				bytes.Contains(line, []byte(`"turn_context"`)) ||
				bytes.Contains(line, []byte(`"model"`)) ||
				bytes.Contains(line, []byte(`"token_usage_record"`)) ||
				bytes.Contains(line, []byte(`"last_token_usage"`)) ||
				bytes.Contains(line, []byte(`"total_token_usage"`)) {
				var entry codexLogEntry
				if json.Unmarshal(line, &entry) == nil {
					if entry.Model != "" {
						meta.model = entry.Model
					}
					if entry.Payload != nil {
						switch entry.Type {
						case "session_meta":
							if !meta.hasSessionMeta && entry.Payload.ID != "" {
								meta.sessionID = entry.Payload.ID
								meta.hasSessionMeta = true
							}
							if entry.Payload.CWD != "" {
								meta.cwd = entry.Payload.CWD
							}
							if entry.Payload.Model != "" {
								meta.model = entry.Payload.Model
							}
						case "turn_context":
							if entry.Payload.CWD != "" {
								meta.cwd = entry.Payload.CWD
							}
							if entry.Payload.Model != "" {
								meta.model = entry.Payload.Model
							}
						case "token_usage_record":
							if entry.Payload.Usage != nil {
								meta.pendingTUR = codexUsageTuple(entry.Payload.Usage)
								meta.hasPendingTUR = true
							}
						default:
							if info := entry.Payload.Info; info != nil {
								meta.snapshotUsage(info.TotalTokenUsage, info.LastTokenUsage)
							}
						}
						if entry.Payload.Model != "" {
							meta.model = entry.Payload.Model
						}
						if entry.Payload.Info != nil && entry.Payload.Info.Model != "" {
							meta.model = entry.Payload.Info.Model
						}
						if m := entry.Payload.ThreadSettings.activeModel(); m != "" {
							meta.model = m
						}
					}
				}
			}
		}
		if readErr != nil {
			break
		}
	}
	return meta
}
