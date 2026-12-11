package adapters

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

// CodeFuseAdapter is a read-only adapter for CodeFuse (~/.codefuse/{projects,engine/cc/projects,engine/codex/sessions}).
type CodeFuseAdapter struct{}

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

	for _, path := range files {
		if ctx.Err() != nil {
			break
		}
		fileSession := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))

		_ = scanJSONLIncrementalFiltered(ctx, path, state, &records, func(line []byte) bool {
			return bytes.Contains(line, []byte("usage")) || bytes.Contains(line, []byte("token_usage"))
		}, func(line []byte, lineOffset int64) error {
			var entry struct {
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
					ID    string `json:"id"`
					Model string `json:"model"`
					Usage *struct {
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

			var model string
			var inTok, outTok, crTok, cwTok int64

			switch {
			case entry.Message != nil && entry.Message.Usage != nil:
				u := entry.Message.Usage
				model = firstNonEmpty(entry.Message.Model, entry.Model)
				inTok = u.InputTokens
				outTok = u.OutputTokens + u.ThinkingTokens
				crTok = u.CacheReadInputTokens
				cwTok = u.CacheCreationInputTokens
			case entry.Usage != nil:
				u := entry.Usage
				model = entry.Model
				crTok = u.CachedTokens
				if u.PromptTokens > crTok {
					inTok = u.PromptTokens - crTok
				}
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
				)
				crTok = ltu.CachedInputTokens
				if ltu.InputTokens > crTok {
					inTok = ltu.InputTokens - crTok
				}
				outTok = ltu.OutputTokens + ltu.ReasoningOutputTokens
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

			if rec, ok := buildRecord(deviceID, protocol.ToolCodeFuse, model, sessionID, msgID, entry.CWD, inTok, outTok, crTok, cwTok, parseTimestamp(tsVal)); ok {
				records = append(records, rec)
			}
			return nil
		})
	}

	return records, nil
}
