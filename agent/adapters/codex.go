package adapters

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/klauspost/compress/zstd"
)

const maxCodexZstdDecompressedBytes = 64 * 1024 * 1024 // 64 MiB

type codexFileMeta struct {
	sessionID string
	cwd       string
	model     string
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
	InputTokens        int64 `json:"input_tokens"`
	CachedInputTokens  int64 `json:"cached_input_tokens"`
	CachedTokens       int64 `json:"cached_tokens"`
	OutputTokens       int64 `json:"output_tokens"`
	InputTokensDetails *struct {
		CachedTokens int64 `json:"cached_tokens"`
	} `json:"input_tokens_details"`
}

type codexLogEntry struct {
	ID        string           `json:"id"`
	Timestamp string           `json:"timestamp"`
	Type      string           `json:"type"`
	Model     string           `json:"model"`
	Usage     *codexTokenUsage `json:"usage"`
	Payload   *struct {
		ID    string `json:"id"`
		Type  string `json:"type"`
		CWD   string `json:"cwd"`
		Model string `json:"model"`
		Info  *struct {
			Model           string           `json:"model"`
			LastTokenUsage  *codexTokenUsage `json:"last_token_usage"`
			TotalTokenUsage *codexTokenUsage `json:"total_token_usage"`
		} `json:"info"`
		Usage *codexTokenUsage `json:"usage"`
	} `json:"payload"`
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
		sessionID := strings.TrimSuffix(strings.TrimSuffix(base, ".zst"), ".jsonl")
		var cwd string
		var model string

		handleLine := func(line []byte, lineOffset int64) error {
			var entry codexLogEntry
			if err := json.Unmarshal(line, &entry); err != nil {
				return nil
			}

			if entry.Model != "" {
				model = entry.Model
			}
			if entry.Payload != nil {
				if entry.Type == "session_meta" {
					if entry.Payload.ID != "" {
						sessionID = entry.Payload.ID
					}
					if entry.Payload.CWD != "" {
						cwd = entry.Payload.CWD
					}
					if entry.Payload.Model != "" {
						model = entry.Payload.Model
					}
					return nil
				}
				if entry.Type == "turn_context" {
					if entry.Payload.CWD != "" {
						cwd = entry.Payload.CWD
					}
					if entry.Payload.Model != "" {
						model = entry.Payload.Model
					}
					return nil
				}
				if entry.Payload.Model != "" {
					model = entry.Payload.Model
				}
				if entry.Payload.Info != nil && entry.Payload.Info.Model != "" {
					model = entry.Payload.Info.Model
				}
			}

			var usage *codexTokenUsage
			switch {
			case entry.Payload != nil && entry.Payload.Info != nil && entry.Payload.Info.LastTokenUsage != nil:
				usage = entry.Payload.Info.LastTokenUsage
			case entry.Payload != nil && entry.Payload.Usage != nil:
				usage = entry.Payload.Usage
			case entry.Usage != nil:
				usage = entry.Usage
			}
			if usage == nil {
				return nil
			}

			usedModel := model
			if usedModel == "" {
				usedModel = "codex"
			}

			cacheRead := usage.CachedInputTokens
			if cacheRead == 0 {
				cacheRead = usage.CachedTokens
			}
			if cacheRead == 0 && usage.InputTokensDetails != nil {
				cacheRead = usage.InputTokensDetails.CachedTokens
			}

			msgID := entry.ID
			if msgID == "" && entry.Payload != nil {
				msgID = entry.Payload.ID
			}
			if msgID == "" {
				msgID = fmt.Sprintf("off-%d", lineOffset)
			}

			uncachedInput := usage.InputTokens
			if cacheRead > 0 {
				if uncachedInput >= cacheRead {
					uncachedInput -= cacheRead
				} else {
					uncachedInput = 0
				}
			}

			rec, ok := buildRecord(
				deviceID,
				protocol.ToolCodex,
				usedModel,
				sessionID,
				msgID,
				cwd,
				uncachedInput,
				usage.OutputTokens,
				cacheRead,
				0,
				parseTimestamp(entry.Timestamp),
			)
			if ok {
				records = append(records, rec)
			}
			return nil
		}

		if strings.HasSuffix(strings.ToLower(path), ".zst") {
			_ = scanCodexZstd(ctx, path, state, handleLine)
			continue
		}

		info, statErr := os.Stat(path)
		var startOffset int64
		if state != nil {
			startOffset = state.GetOffset(path)
		}
		if statErr == nil && (startOffset < 0 || startOffset > info.Size()) {
			startOffset = 0
		}
		if statErr == nil && startOffset == info.Size() {
			continue
		}

		if startOffset == 0 {
			a.mu.Lock()
			delete(a.metaCache, path)
			a.mu.Unlock()
		} else if statErr == nil && startOffset > 0 && startOffset < info.Size() {
			// Use cached session metadata when available; fall back to scanning [0, startOffset) once.
			a.mu.Lock()
			cached, ok := a.metaCache[path]
			a.mu.Unlock()
			if ok {
				if cached.sessionID != "" {
					sessionID = cached.sessionID
				}
				if cached.cwd != "" {
					cwd = cached.cwd
				}
				if cached.model != "" {
					model = cached.model
				}
			} else if sid, scwd, smodel := peekCodexSessionMeta(path, startOffset); sid != "" || scwd != "" || smodel != "" {
				if sid != "" {
					sessionID = sid
				}
				if scwd != "" {
					cwd = scwd
				}
				if smodel != "" {
					model = smodel
				}
			}
		}

		codexPrefilter := func(line []byte) bool {
			return bytes.Contains(line, []byte(`"usage"`)) ||
				bytes.Contains(line, []byte(`"last_token_usage"`)) ||
				bytes.Contains(line, []byte(`"session_meta"`)) ||
				bytes.Contains(line, []byte(`"turn_context"`)) ||
				bytes.Contains(line, []byte(`"model"`))
		}
		if err := scanJSONLIncrementalFiltered(ctx, path, state, codexPrefilter, handleLine); err != nil {
			continue
		}

		a.mu.Lock()
		if a.metaCache == nil {
			a.metaCache = make(map[string]codexFileMeta)
		}
		a.metaCache[path] = codexFileMeta{
			sessionID: sessionID,
			cwd:       cwd,
			model:     model,
		}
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

func scanCodexZstd(ctx context.Context, path string, state OffsetStore, handleLine func(line []byte, lineOffset int64) error) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if state != nil && state.GetOffset(path) == info.Size() {
		return nil
	}

	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	zr, err := zstd.NewReader(f, zstd.WithDecoderConcurrency(1))
	if err != nil {
		return err
	}
	defer zr.Close()

	reader := bufio.NewReaderSize(io.LimitReader(zr, maxCodexZstdDecompressedBytes), 64*1024)
	var lineOffset int64
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		line, n, oversized, _, readErr := readLineBounded(reader, maxJSONLLineBytes)
		if n > 0 {
			if !oversized {
				trimmed := bytes.TrimSpace(line)
				if len(trimmed) > 0 {
					_ = handleLine(trimmed, lineOffset)
				}
			}
			lineOffset += n
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return readErr
		}
	}

	if state != nil {
		state.SetOffset(path, info.Size())
	}
	return nil
}

func peekCodexSessionMeta(path string, maxOffset int64) (sessionID, cwd, model string) {
	if maxOffset <= 0 {
		return "", "", ""
	}
	f, err := os.Open(path)
	if err != nil {
		return "", "", ""
	}
	defer f.Close()

	r := bufio.NewReaderSize(io.LimitReader(f, maxOffset), 64*1024)
	for {
		line, n, oversized, _, readErr := readLineBounded(r, maxJSONLLineBytes)
		if n > 0 && !oversized {
			if bytes.Contains(line, []byte(`"session_meta"`)) ||
				bytes.Contains(line, []byte(`"turn_context"`)) ||
				bytes.Contains(line, []byte(`"model"`)) {
				var entry codexLogEntry
				if json.Unmarshal(line, &entry) == nil {
					if entry.Model != "" {
						model = entry.Model
					}
					if entry.Payload != nil {
						switch entry.Type {
						case "session_meta":
							if entry.Payload.ID != "" && sessionID == "" {
								sessionID = entry.Payload.ID
							}
							if entry.Payload.CWD != "" {
								cwd = entry.Payload.CWD
							}
							if entry.Payload.Model != "" {
								model = entry.Payload.Model
							}
						case "turn_context":
							if entry.Payload.CWD != "" {
								cwd = entry.Payload.CWD
							}
							if entry.Payload.Model != "" {
								model = entry.Payload.Model
							}
						}
						if entry.Payload.Model != "" {
							model = entry.Payload.Model
						}
						if entry.Payload.Info != nil && entry.Payload.Info.Model != "" {
							model = entry.Payload.Info.Model
						}
					}
				}
			}
		}
		if readErr != nil {
			break
		}
	}
	return sessionID, cwd, model
}
