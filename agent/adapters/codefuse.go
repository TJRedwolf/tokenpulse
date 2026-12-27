package adapters

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

// CodeFuseAdapter is a read-only adapter for CodeFuse (~/.codefuse/{projects,engine/cc/projects,engine/codex/sessions}).
type CodeFuseAdapter struct {
	mu          sync.Mutex
	modelByFile map[string]string
}

func (a *CodeFuseAdapter) Name() string {
	return protocol.ToolCodeFuse
}

func codeFuseDefaultRoots() []string {
	var bases []string
	if v := strings.TrimSpace(os.Getenv("CODEFUSE_HOME")); v != "" {
		bases = append(bases, v)
	}
	bases = append(bases, "~/.codefuse")

	var roots []string
	for _, b := range bases {
		roots = append(roots,
			filepath.Join(b, "projects"),
			filepath.Join(b, "engine", "cc", "projects"),
			filepath.Join(b, "engine", "codex", "sessions"),
		)
	}
	return roots
}

func (a *CodeFuseAdapter) Detect(roots []string) DetectResult {
	return detectWithRoots(a.Name(), roots, codeFuseDefaultRoots(), isJSONLFile)
}

func (a *CodeFuseAdapter) Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error) {
	resolved := resolveRoots(roots, codeFuseDefaultRoots())
	files, _, err := collectMatchingFiles(resolved, isJSONLFile)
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
		fileSession := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))

		a.mu.Lock()
		lastModel := a.modelByFile[path]
		a.mu.Unlock()
		if info, statErr := statRegularFile(path); statErr == nil && state != nil && resumeJSONLOffset(state, path, info.Size()) == 0 {
			lastModel = ""
		}

		// Track best Claude streaming frame by message.id so stop_reason==null intermediate
		// frames don't emit duplicate/under-counted rows.
		type claudePending struct {
			idx     int
			stopped bool
		}
		pendingByMsg := make(map[string]claudePending)
		fileStart := len(records)

		_ = scanJSONLIncrementalFiltered(ctx, path, state, &records, func(line []byte) bool {
			return bytes.Contains(line, []byte("usage")) ||
				bytes.Contains(line, []byte("token_usage")) ||
				bytes.Contains(line, []byte(`"session_meta"`)) ||
				bytes.Contains(line, []byte(`"turn_context"`)) ||
				bytes.Contains(line, []byte(`"model"`))
		}, func(line []byte, lineOffset int64) error {
			var entry struct {
				Type      string `json:"type"`
				ID        string `json:"id"`
				RequestID string `json:"requestId"`
				SessionID string `json:"sessionId"`
				Session2  string `json:"session_id"`
				CWD       string `json:"cwd"`
				Model     string `json:"model"`
				Timestamp any    `json:"timestamp"`
				TS        any    `json:"ts"`
				Usage     *struct {
					PromptTokens     int64 `json:"promptTokens"`
					CompletionTokens int64 `json:"completionTokens"`
					CachedTokens     int64 `json:"cachedTokens"`
				} `json:"usage"`
				Message *struct {
					ID         string          `json:"id"`
					Model      string          `json:"model"`
					StopReason json.RawMessage `json:"stop_reason"`
					Usage      *struct {
						InputTokens              int64 `json:"input_tokens"`
						OutputTokens             int64 `json:"output_tokens"`
						CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
						CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
						ThinkingTokens           int64 `json:"thinking_tokens"`
					} `json:"usage"`
				} `json:"message"`
				Payload *struct {
					Model          string `json:"model"`
					LastTokenUsage *struct {
						InputTokens           int64 `json:"input_tokens"`
						CachedInputTokens     int64 `json:"cached_input_tokens"`
						OutputTokens          int64 `json:"output_tokens"`
						ReasoningOutputTokens int64 `json:"reasoning_output_tokens"`
					} `json:"last_token_usage"`
					Info *struct {
						Model          string `json:"model"`
						LastTokenUsage *struct {
							InputTokens           int64 `json:"input_tokens"`
							CachedInputTokens     int64 `json:"cached_input_tokens"`
							OutputTokens          int64 `json:"output_tokens"`
							ReasoningOutputTokens int64 `json:"reasoning_output_tokens"`
						} `json:"last_token_usage"`
					} `json:"info"`
				} `json:"payload"`
			}
			if err := json.Unmarshal(line, &entry); err != nil {
				return nil
			}

			if entry.Type == "session_meta" || entry.Type == "turn_context" {
				if entry.Payload != nil && strings.TrimSpace(entry.Payload.Model) != "" {
					lastModel = strings.TrimSpace(entry.Payload.Model)
				} else if strings.TrimSpace(entry.Model) != "" {
					lastModel = strings.TrimSpace(entry.Model)
				}
				return nil
			}
			if m := strings.TrimSpace(entry.Model); m != "" && m != "<synthetic>" {
				lastModel = m
			}
			if entry.Payload != nil {
				if m := strings.TrimSpace(entry.Payload.Model); m != "" && m != "<synthetic>" {
					lastModel = m
				}
				if entry.Payload.Info != nil {
					if m := strings.TrimSpace(entry.Payload.Info.Model); m != "" && m != "<synthetic>" {
						lastModel = m
					}
				}
			}

			var model string
			var inTok, outTok, crTok, cwTok int64
			isClaudeFrame := false
			claudeStopped := true
			claudeMsgKey := ""

			switch {
			case entry.Message != nil && entry.Message.Usage != nil:
				isClaudeFrame = true
				u := entry.Message.Usage
				model = firstNonEmpty(entry.Message.Model, entry.Model, lastModel)
				if model != "" && model != "<synthetic>" {
					lastModel = model
				}
				if len(entry.Message.StopReason) > 0 {
					sr := strings.TrimSpace(string(entry.Message.StopReason))
					claudeStopped = sr != "" && sr != "null"
				} else {
					claudeStopped = true
				}
				claudeMsgKey = strings.TrimSpace(entry.Message.ID)
				inTok = u.InputTokens
				outTok = satAddTokens(u.OutputTokens, u.ThinkingTokens)
				crTok = u.CacheReadInputTokens
				cwTok = u.CacheCreationInputTokens
			case entry.Usage != nil:
				u := entry.Usage
				model = firstNonEmpty(entry.Model, lastModel)
				crTok = u.CachedTokens
				inTok = subtractCacheRead(u.PromptTokens, crTok)
				outTok = u.CompletionTokens
			case entry.Payload != nil && (entry.Payload.LastTokenUsage != nil || (entry.Payload.Info != nil && entry.Payload.Info.LastTokenUsage != nil)):
				ltu := entry.Payload.LastTokenUsage
				if ltu == nil {
					ltu = entry.Payload.Info.LastTokenUsage
				}
				model = firstNonEmpty(
					entry.Payload.Model,
					func() string {
						if entry.Payload.Info != nil {
							return entry.Payload.Info.Model
						}
						return ""
					}(),
					entry.Model,
					lastModel,
				)
				crTok = ltu.CachedInputTokens
				inTok = subtractCacheRead(ltu.InputTokens, crTok)
				outTok = satAddTokens(ltu.OutputTokens, ltu.ReasoningOutputTokens)
			default:
				return nil
			}

			if model == "" || model == "<synthetic>" {
				return nil
			}
			sessionID := firstNonEmpty(entry.SessionID, entry.Session2, fileSession)
			msgID := firstNonEmpty(
				entry.ID,
				entry.RequestID,
				func() string {
					if entry.Message != nil {
						return entry.Message.ID
					}
					return ""
				}(),
				fmt.Sprintf("off-%d", lineOffset),
			)
			tsVal := entry.Timestamp
			if tsVal == nil {
				tsVal = entry.TS
			}

			rec, ok := buildRecord(deviceID, protocol.ToolCodeFuse, model, sessionID, msgID, entry.CWD, inTok, outTok, crTok, cwTok, parseTimestamp(tsVal))
			if !ok {
				return nil
			}

			if isClaudeFrame && claudeMsgKey != "" {
				if prev, exists := pendingByMsg[claudeMsgKey]; exists {
					// Always overwrite intermediate frame with a later/final frame for the same message.id.
					if !prev.stopped || claudeStopped {
						records[prev.idx] = rec
						pendingByMsg[claudeMsgKey] = claudePending{idx: prev.idx, stopped: claudeStopped}
					}
					return nil
				}
				if !claudeStopped {
					// Keep the intermediate frame as a candidate in case no final frame arrives in this chunk,
					// and overwrite it if a later frame arrives.
					pendingByMsg[claudeMsgKey] = claudePending{idx: len(records), stopped: false}
					records = append(records, rec)
					return nil
				}
				pendingByMsg[claudeMsgKey] = claudePending{idx: len(records), stopped: true}
			}
			records = append(records, rec)
			return nil
		})
		_ = fileStart

		if ctx.Err() == nil && lastModel != "" {
			a.mu.Lock()
			if a.modelByFile == nil {
				a.modelByFile = make(map[string]string)
			}
			a.modelByFile[path] = lastModel
			a.mu.Unlock()
		}
	}

	if ctx.Err() == nil {
		a.mu.Lock()
		for p := range a.modelByFile {
			if _, ok := activeFiles[p]; !ok {
				delete(a.modelByFile, p)
			}
		}
		a.mu.Unlock()
	}

	return records, nil
}
