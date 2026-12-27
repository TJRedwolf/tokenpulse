package adapters

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

type genericJSONLAdapter struct {
	tool           string
	defaultRootsFn func() []string
	fileMatch      func(string, fs.DirEntry) bool
}

func (a *genericJSONLAdapter) Name() string {
	return a.tool
}

func (a *genericJSONLAdapter) Detect(roots []string) DetectResult {
	return detectWithRoots(a.Name(), roots, a.defaultRootsFn(), a.fileMatch)
}

func (a *genericJSONLAdapter) Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error) {
	resolved := resolveRoots(roots, a.defaultRootsFn())
	files, _, err := collectMatchingFiles(resolved, a.fileMatch)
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
			return bytes.Contains(line, []byte("usage")) || bytes.Contains(line, []byte("token"))
		}, func(line []byte, lineOffset int64) error {
			// Parse only metadata and token usage; never read message content or prompts.
			var entry struct {
				ID        string               `json:"id"`
				RequestID string               `json:"request_id"`
				SessionID string               `json:"session_id"`
				Session2  string               `json:"sessionId"`
				CWD       string               `json:"cwd"`
				Model     string               `json:"model"`
				ModelID   string               `json:"model_id"`
				ModelName string               `json:"modelName"`
				Timestamp any                  `json:"timestamp"`
				TS        any                  `json:"ts"`
				CreatedAt any                  `json:"created_at"`
				Usage     *genericUsagePayload `json:"usage"`
				Message   *struct {
					ID        string               `json:"id"`
					Model     string               `json:"model"`
					Timestamp any                  `json:"timestamp"`
					Usage     *genericUsagePayload `json:"usage"`
					Payload   *struct {
						TokenUsage *genericUsagePayload `json:"token_usage"`
					} `json:"payload"`
				} `json:"message"`
				Event *struct {
					Model string               `json:"model"`
					Usage *genericUsagePayload `json:"usage"`
				} `json:"event"`
				Payload *struct {
					Model      string               `json:"model"`
					TokenUsage *genericUsagePayload `json:"token_usage"`
				} `json:"payload"`
				Data *struct {
					Model string               `json:"model"`
					Usage *genericUsagePayload `json:"usage"`
				} `json:"data"`
			}
			if err := json.Unmarshal(line, &entry); err != nil {
				noteUsageDecodeFailure(ctx, state, path, line, err)
				return nil
			}

			var usage *genericUsagePayload
			switch {
			case entry.Message != nil && entry.Message.Usage != nil:
				usage = entry.Message.Usage
			case entry.Usage != nil:
				usage = entry.Usage
			case entry.Event != nil && entry.Event.Usage != nil:
				usage = entry.Event.Usage
			case entry.Payload != nil && entry.Payload.TokenUsage != nil:
				usage = entry.Payload.TokenUsage
			case entry.Message != nil && entry.Message.Payload != nil && entry.Message.Payload.TokenUsage != nil:
				usage = entry.Message.Payload.TokenUsage
			case entry.Data != nil && entry.Data.Usage != nil:
				usage = entry.Data.Usage
			}
			if usage == nil {
				return nil
			}

			inTok, outTok, crTok, cwTok := usage.extract()
			if inTok == 0 && outTok == 0 && crTok == 0 && cwTok == 0 {
				return nil
			}

			model := firstNonEmpty(
				func() string {
					if entry.Message != nil {
						return entry.Message.Model
					}
					return ""
				}(),
				entry.Model,
				entry.ModelID,
				entry.ModelName,
				func() string {
					if entry.Event != nil {
						return entry.Event.Model
					}
					return ""
				}(),
				func() string {
					if entry.Data != nil {
						return entry.Data.Model
					}
					return ""
				}(),
				func() string {
					if entry.Payload != nil {
						return entry.Payload.Model
					}
					return ""
				}(),
			)
			if model == "" {
				return nil
			}

			sessionID := firstNonEmpty(entry.SessionID, entry.Session2, fileSession)
			msgID := firstNonEmpty(
				entry.ID,
				func() string {
					if entry.Message != nil {
						return entry.Message.ID
					}
					return ""
				}(),
				entry.RequestID,
				fmt.Sprintf("off-%d", lineOffset),
			)

			var tsAny any = entry.Timestamp
			if tsAny == nil {
				tsAny = entry.TS
			}
			if tsAny == nil {
				tsAny = entry.CreatedAt
			}
			if tsAny == nil && entry.Message != nil {
				tsAny = entry.Message.Timestamp
			}

			rec, ok := buildRecord(
				deviceID,
				a.tool,
				model,
				sessionID,
				msgID,
				entry.CWD,
				inTok,
				outTok,
				crTok,
				cwTok,
				parseTimestamp(tsAny),
			)
			if ok {
				records = append(records, rec)
			}
			return nil
		})
	}

	return records, nil
}

type genericUsagePayload struct {
	InputTokens              int64 `json:"input_tokens"`
	Input                    int64 `json:"input"`
	PromptTokens             int64 `json:"prompt_tokens"`
	InputOther               int64 `json:"input_other"`
	TokensIn                 int64 `json:"tokensIn"`
	OutputTokens             int64 `json:"output_tokens"`
	Output                   int64 `json:"output"`
	CompletionTokens         int64 `json:"completion_tokens"`
	TokensOut                int64 `json:"tokensOut"`
	ThinkingTokens           int64 `json:"thinking_tokens"`
	ReasoningTokens          int64 `json:"reasoning_tokens"`
	ReasoningOutputTokens    int64 `json:"reasoning_output_tokens"`
	CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
	CacheReadTokens          int64 `json:"cache_read_tokens"`
	InputCacheRead           int64 `json:"input_cache_read"`
	CacheReads               int64 `json:"cacheReads"`
	CacheRead                int64 `json:"cacheRead"`
	CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
	CacheWriteInputTokens    int64 `json:"cache_write_input_tokens"`
	CacheWriteTokens         int64 `json:"cache_write_tokens"`
	InputCacheCreation       int64 `json:"input_cache_creation"`
	CacheWrites              int64 `json:"cacheWrites"`
	CacheWrite               int64 `json:"cacheWrite"`
	PromptTokensDetails      *struct {
		CachedTokens int64 `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
	InputTokensDetails *struct {
		CachedTokens int64 `json:"cached_tokens"`
	} `json:"input_tokens_details"`
}

func (u *genericUsagePayload) extract() (inTok, outTok, crTok, cwTok int64) {
	var cachedDetails int64
	if u.PromptTokensDetails != nil && u.PromptTokensDetails.CachedTokens > 0 {
		cachedDetails = u.PromptTokensDetails.CachedTokens
	} else if u.InputTokensDetails != nil && u.InputTokensDetails.CachedTokens > 0 {
		cachedDetails = u.InputTokensDetails.CachedTokens
	}

	rawIn := firstPositiveInt64(u.InputTokens, u.Input, u.PromptTokens, u.InputOther, u.TokensIn)
	if cachedDetails > 0 {
		if rawIn >= cachedDetails {
			inTok = rawIn - cachedDetails
		} else {
			inTok = 0
		}
	} else {
		inTok = rawIn
	}

	outTok = firstPositiveInt64(u.OutputTokens, u.Output, u.CompletionTokens, u.TokensOut)
	outTok = outputOrReasoning(outTok, firstPositiveInt64(u.ThinkingTokens, u.ReasoningTokens, u.ReasoningOutputTokens))
	crTok = firstPositiveInt64(u.CacheReadInputTokens, u.CacheReadTokens, u.InputCacheRead, u.CacheReads, u.CacheRead, cachedDetails)
	cwTok = firstPositiveInt64(u.CacheCreationInputTokens, u.CacheWriteInputTokens, u.CacheWriteTokens, u.InputCacheCreation, u.CacheWrites, u.CacheWrite)
	return inTok, outTok, crTok, cwTok
}

func firstPositiveInt64(vals ...int64) int64 {
	for _, v := range vals {
		if v > 0 {
			return v
		}
	}
	return 0
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

// NewKimiAdapter returns a read-only adapter for Kimi Code (wire.jsonl).
func NewKimiAdapter() AgentAdapter {
	return &genericJSONLAdapter{
		tool: protocol.ToolKimi,
		defaultRootsFn: func() []string {
			var roots []string
			if v := strings.TrimSpace(os.Getenv("KIMI_CODE_HOME")); v != "" {
				roots = append(roots, filepath.Join(v, "sessions"))
			}
			if v := strings.TrimSpace(os.Getenv("KIMI_HOME")); v != "" {
				roots = append(roots, filepath.Join(v, "sessions"))
			}
			roots = append(roots, "~/.kimi-code/sessions", "~/.kimi/sessions")
			return roots
		},
		fileMatch: func(_ string, d fs.DirEntry) bool {
			return !d.IsDir() && strings.EqualFold(d.Name(), "wire.jsonl")
		},
	}
}

func sharedRootToolHint(path string) string {
	slash := strings.ToLower(filepath.ToSlash(path))
	switch {
	case strings.Contains(slash, "/.craft-agent/"):
		return protocol.ToolCraft
	case strings.Contains(slash, "/.droid/") || strings.Contains(slash, "/.factory/"):
		return protocol.ToolDroid
	case strings.Contains(slash, "/.omp/"):
		return protocol.ToolOMP
	default:
		return ""
	}
}

func isJSONLFileWithHint(tool string, path string, d fs.DirEntry) bool {
	if !isJSONLFile(path, d) {
		return false
	}
	if hint := sharedRootToolHint(path); hint != "" && hint != tool {
		return false
	}
	return true
}

// NewOMPAdapter returns a read-only adapter for oh-my-pi (~/.omp/agent/sessions/**/*.jsonl).
func NewOMPAdapter() AgentAdapter {
	return &genericJSONLAdapter{
		tool: protocol.ToolOMP,
		defaultRootsFn: func() []string {
			var roots []string
			if v := strings.TrimSpace(os.Getenv("OMP_HOME")); v != "" {
				roots = append(roots, filepath.Join(v, "agent", "sessions"))
			}
			roots = append(roots, "~/.omp/agent/sessions")
			return roots
		},
		fileMatch: func(path string, d fs.DirEntry) bool {
			return isJSONLFileWithHint(protocol.ToolOMP, path, d)
		},
	}
}

// NewCraftAdapter returns a read-only adapter for Craft (~/.craft-agent/**/*.jsonl).
func NewCraftAdapter() AgentAdapter {
	return &genericJSONLAdapter{
		tool: protocol.ToolCraft,
		defaultRootsFn: func() []string {
			var roots []string
			if v := strings.TrimSpace(os.Getenv("CRAFT_CONFIG_DIR")); v != "" {
				roots = append(roots, v)
			}
			roots = append(roots, "~/.craft-agent")
			return roots
		},
		fileMatch: func(path string, d fs.DirEntry) bool {
			return isJSONLFileWithHint(protocol.ToolCraft, path, d)
		},
	}
}
