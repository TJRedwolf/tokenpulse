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

// WorkBuddyAdapter is a read-only adapter for WorkBuddy local session JSONL logs (~/.workbuddy/projects).
type WorkBuddyAdapter struct{}

func (a *WorkBuddyAdapter) Name() string {
	return protocol.ToolWorkBuddy
}

func workBuddyDefaultRoots() []string {
	roots := []string{"~/.workbuddy/projects"}
	if localAppData := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); localAppData != "" {
		roots = append(roots, filepath.Join(localAppData, ".workbuddy", "projects"))
	}
	return roots
}

func isWorkBuddyFile(_ string, d fs.DirEntry) bool {
	return !d.IsDir() && strings.HasSuffix(strings.ToLower(d.Name()), ".jsonl")
}

func (a *WorkBuddyAdapter) Detect(roots []string) DetectResult {
	return detectWithRoots(a.Name(), roots, workBuddyDefaultRoots(), isWorkBuddyFile)
}

func (a *WorkBuddyAdapter) Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error) {
	resolved := resolveRoots(roots, workBuddyDefaultRoots())
	files, _, err := collectMatchingFiles(resolved, isWorkBuddyFile)
	if err != nil {
		return nil, err
	}

	deviceID := deviceIDFromStore(state)
	var records []protocol.UsageRecordDTO

	for _, path := range files {
		if ctx.Err() != nil {
			break
		}
		records = append(records, collectWorkBuddyJSONL(ctx, path, deviceID, state)...)
	}

	return records, nil
}

func collectWorkBuddyJSONL(ctx context.Context, path, deviceID string, state OffsetStore) []protocol.UsageRecordDTO {
	var out []protocol.UsageRecordDTO
	fileSession := filepathBaseNoExt(path)
	fallbackProject := filepath.Base(filepath.Dir(path))

	_ = scanJSONLIncrementalFiltered(ctx, path, state, &out, func(line []byte) bool {
		return bytes.Contains(line, []byte(`"rawUsage"`)) || bytes.Contains(line, []byte(`"usage"`))
	}, func(line []byte, lineOffset int64) error {
		var entry struct {
			ID        string `json:"id"`
			SessionID string `json:"sessionId"`
			CWD       string `json:"cwd"`
			Timestamp any    `json:"timestamp"`
			Model     string `json:"model"`
			Message   *struct {
				ID    string `json:"id"`
				Model string `json:"model"`
				Usage *struct {
					InputTokens          int64 `json:"input_tokens"`
					OutputTokens         int64 `json:"output_tokens"`
					CacheReadInputTokens int64 `json:"cache_read_input_tokens"`
					CacheWriteTokens     int64 `json:"cache_creation_input_tokens"`
				} `json:"usage"`
			} `json:"message"`
			ProviderData *struct {
				MessageID        string `json:"messageId"`
				Model            string `json:"model"`
				RequestModelID   string `json:"requestModelId"`
				RequestModelName string `json:"requestModelName"`
				RawUsage         *struct {
					PromptCacheHitTokens    int64  `json:"prompt_cache_hit_tokens"`
					PromptCacheMissTokens   *int64 `json:"prompt_cache_miss_tokens"`
					PromptTokens            int64  `json:"prompt_tokens"`
					InputTokens             int64  `json:"input_tokens"`
					CompletionTokens        int64  `json:"completion_tokens"`
					OutputTokens            int64  `json:"output_tokens"`
					CacheReadInputTokens    int64  `json:"cache_read_input_tokens"`
					PromptCacheWriteTokens  int64  `json:"prompt_cache_write_tokens"`
					CacheCreationInputToken int64  `json:"cache_creation_input_tokens"`
					CompletionThinkingToken int64  `json:"completion_thinking_tokens"`
					PromptTokensDetails     *struct {
						CachedTokens int64 `json:"cached_tokens"`
					} `json:"prompt_tokens_details"`
					CompletionTokensDetails *struct {
						ReasoningTokens int64 `json:"reasoning_tokens"`
					} `json:"completion_tokens_details"`
				} `json:"rawUsage"`
				Usage *struct {
					InputTokens  int64 `json:"inputTokens"`
					OutputTokens int64 `json:"outputTokens"`
				} `json:"usage"`
			} `json:"providerData"`
		}
		if err := json.Unmarshal(line, &entry); err != nil {
			return nil
		}

		var inTok, outTok, crTok, cwTok int64
		switch {
		case entry.ProviderData != nil && entry.ProviderData.RawUsage != nil:
			ru := entry.ProviderData.RawUsage
			crTok = firstPositiveInt64(ru.PromptCacheHitTokens, ru.CacheReadInputTokens)
			if crTok == 0 && ru.PromptTokensDetails != nil {
				crTok = ru.PromptTokensDetails.CachedTokens
			}
			if ru.PromptCacheMissTokens != nil && *ru.PromptCacheMissTokens >= 0 {
				inTok = *ru.PromptCacheMissTokens
			} else {
				prompt := firstPositiveInt64(ru.PromptTokens, ru.InputTokens)
				if prompt > crTok {
					inTok = prompt - crTok
				}
			}
			outTok = firstPositiveInt64(ru.CompletionTokens, ru.OutputTokens)
			if outTok == 0 {
				outTok = ru.CompletionThinkingToken
				if outTok == 0 && ru.CompletionTokensDetails != nil {
					outTok = ru.CompletionTokensDetails.ReasoningTokens
				}
			}
			cwTok = firstPositiveInt64(ru.PromptCacheWriteTokens, ru.CacheCreationInputToken)
		case entry.Message != nil && entry.Message.Usage != nil:
			mu := entry.Message.Usage
			crTok = mu.CacheReadInputTokens
			if mu.InputTokens > crTok {
				inTok = mu.InputTokens - crTok
			} else {
				inTok = mu.InputTokens
			}
			outTok = mu.OutputTokens
			cwTok = mu.CacheWriteTokens
		case entry.ProviderData != nil && entry.ProviderData.Usage != nil:
			inTok = entry.ProviderData.Usage.InputTokens
			outTok = entry.ProviderData.Usage.OutputTokens
		default:
			return nil
		}

		var model string
		if entry.ProviderData != nil {
			model = firstNonEmpty(entry.ProviderData.Model, entry.ProviderData.RequestModelID, entry.ProviderData.RequestModelName)
		}
		if model == "" && entry.Message != nil {
			model = entry.Message.Model
		}
		model = firstNonEmpty(model, entry.Model)
		if model == "" {
			return nil
		}

		sessionID := firstNonEmpty(entry.SessionID, fileSession)
		var msgID string
		if entry.ProviderData != nil {
			msgID = entry.ProviderData.MessageID
		}
		if msgID == "" && entry.Message != nil {
			msgID = entry.Message.ID
		}
		msgID = firstNonEmpty(entry.ID, msgID, fmt.Sprintf("off-%d", lineOffset))
		projectPath := firstNonEmpty(entry.CWD, fallbackProject)

		if rec, ok := buildRecord(deviceID, protocol.ToolWorkBuddy, model, sessionID, msgID, projectPath, inTok, outTok, crTok, cwTok, parseTimestamp(entry.Timestamp)); ok {
			out = append(out, rec)
		}
		return nil
	})
	return out
}
