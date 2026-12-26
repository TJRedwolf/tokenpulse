package adapters

import (
	"bytes"
	"context"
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
	maxCodexZstdPassBytes   = 64 * 1024 * 1024  // 64 MiB per pass
	maxCodexZstdTotalBytes  = 512 * 1024 * 1024 // 512 MiB hard ceiling per archive
	minCodexZstdRatioFloor  = 16 * 1024 * 1024  // 16 MiB floor before ratio cap applies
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

func (a *CodexAdapter) Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error) {
	resolved := resolveRoots(roots, codexDefaultRoots())
	files, _, err := collectMatchingFiles(resolved, isCodexFile)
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
					return nil
				}
				if entry.Type == "turn_context" {
					if entry.Payload.CWD != "" {
						meta.cwd = entry.Payload.CWD
					}
					if entry.Payload.Model != "" {
						meta.model = entry.Payload.Model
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
				var deltaUsage codexUsageKey
				var hasDelta bool
				if info.TotalTokenUsage != nil {
					totKey := codexUsageTuple(info.TotalTokenUsage)
					if meta.hasPrevTCTot && totKey == meta.prevTCTot {
						return nil
					}
					if meta.hasPrevTCTot {
						deltaUsage = codexUsageKey{
							input:      totKey.input - meta.prevTCTot.input,
							output:     totKey.output - meta.prevTCTot.output,
							cacheRead:  totKey.cacheRead - meta.prevTCTot.cacheRead,
							cacheWrite: totKey.cacheWrite - meta.prevTCTot.cacheWrite,
						}
						hasDelta = deltaUsage.input >= 0 && deltaUsage.output >= 0 && deltaUsage.cacheRead >= 0 && deltaUsage.cacheWrite >= 0
					}
					meta.prevTCTot = totKey
					meta.hasPrevTCTot = true
				}
				if info.LastTokenUsage == nil {
					return nil
				}
				usage = info.LastTokenUsage
				lastKey := codexUsageTuple(usage)
				if meta.hasPendingTUR {
					matched := lastKey == meta.pendingTUR
					meta.hasPendingTUR = false
					if matched {
						return nil
					}
				} else if hasDelta &&
					deltaUsage.input >= lastKey.input &&
					deltaUsage.output >= lastKey.output &&
					deltaUsage.cacheRead >= lastKey.cacheRead &&
					deltaUsage.cacheWrite >= lastKey.cacheWrite &&
					deltaUsage != lastKey {
					usage = &codexTokenUsage{
						InputTokens:           deltaUsage.input,
						OutputTokens:          deltaUsage.output,
						CachedInputTokens:     deltaUsage.cacheRead,
						CacheWriteInputTokens: deltaUsage.cacheWrite,
					}
				}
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
			_ = scanTrackedFile(ctx, path, state, &records, func() error {
				return scanCodexZstd(ctx, path, state, maxCodexZstdPassBytes, func(line []byte, offset int64, emit bool) error {
					if len(line) == 0 || !codexLineMatches(line) {
						return nil
					}
					return handleLine(line, offset, emit)
				})
			})
			continue
		}

		info, statErr := statRegularFile(path)
		if statErr != nil {
			noteReadFailure(ctx, state, path, statErr)
			continue
		}
		startOffset := resumeJSONLOffset(state, path, info.Size())
		if startOffset == 0 {
			a.mu.Lock()
			delete(a.metaCache, path)
			a.mu.Unlock()
		}
		if startOffset == info.Size() {
			continue
		}
		if startOffset > 0 {
			// Use cached session metadata when available; fall back to scanning [0, startOffset) once.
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
				peeked := peekCodexSessionMeta(ctx, path, startOffset)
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

		codexPrefilter := func(line []byte) bool {
			return bytes.Contains(line, []byte(`"usage"`)) ||
				bytes.Contains(line, []byte(`"last_token_usage"`)) ||
				bytes.Contains(line, []byte(`"token_usage_record"`)) ||
				bytes.Contains(line, []byte(`"session_meta"`)) ||
				bytes.Contains(line, []byte(`"turn_context"`)) ||
				bytes.Contains(line, []byte(`"model"`))
		}
		if err := scanJSONLIncrementalFiltered(ctx, path, state, &records, codexPrefilter, func(line []byte, offset int64) error { return handleLine(line, offset, true) }); err != nil {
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
	info, err := statRegularFile(path)
	if err != nil {
		return err
	}
	return scanCodexZstdWithCeiling(ctx, path, info, state, budget, codexZstdMaxAllowed(info.Size()), handleLine)
}

func scanCodexZstdWithCeiling(ctx context.Context, path string, info fs.FileInfo, state OffsetStore, budget, maxAllowed int64, handleLine func(line []byte, lineOffset int64, emit bool) error) error {
	if budget <= 0 {
		budget = maxCodexZstdPassBytes
	}
	if maxAllowed <= 0 {
		maxAllowed = maxCodexZstdTotalBytes
	}
	// A zero resume position marks true EOF (or ceiling reached) for this version of the archive.
	mtimeKey, progressKey := "zstd-mtime\x00"+path, "zstd-progress\x00"+path
	var resume int64
	if state != nil && state.GetOffset(path) == info.Size() && state.GetOffset(mtimeKey) == info.ModTime().UnixNano() {
		resume = state.GetOffset(progressKey)
		if resume == 0 {
			return nil
		}
	}
	if resume >= maxAllowed {
		if state != nil {
			state.SetOffset(path, info.Size())
			state.SetOffset(mtimeKey, info.ModTime().UnixNano())
			state.SetOffset(progressKey, 0)
		}
		return errCodexZstdLimitExceeded
	}

	f, finfo, err := openRegularReadOnly(path)
	if err != nil {
		return err
	}
	defer f.Close()
	info = finfo

	zr, err := acquireZstdDecoder()
	if err != nil {
		return err
	}
	if err := zr.Reset(f); err != nil {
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
	var offset, next int64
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
		if !oversized && len(line) > 0 && (newline || (next == 0 && !hitCeiling)) {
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
	if state != nil {
		state.SetOffset(path, info.Size())
		state.SetOffset(mtimeKey, info.ModTime().UnixNano())
		state.SetOffset(progressKey, next)
	}
	if hitCeiling {
		return errCodexZstdLimitExceeded
	}
	return nil
}

func peekCodexSessionMeta(ctx context.Context, path string, maxOffset int64) codexFileMeta {
	var meta codexFileMeta
	if maxOffset <= 0 {
		return meta
	}
	f, _, err := openRegularReadOnly(path)
	if err != nil {
		return meta
	}
	defer f.Close()

	r := acquireJSONLReader(io.LimitReader(f, maxOffset))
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
							if entry.Payload.Info != nil {
								if entry.Payload.Info.TotalTokenUsage != nil {
									totKey := codexUsageTuple(entry.Payload.Info.TotalTokenUsage)
									if !meta.hasPrevTCTot || totKey != meta.prevTCTot {
										meta.prevTCTot = totKey
										meta.hasPrevTCTot = true
									}
								}
								if entry.Payload.Info.LastTokenUsage != nil && meta.hasPendingTUR {
									meta.hasPendingTUR = false
								}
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
