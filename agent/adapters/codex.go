package adapters

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

// CodexAdapter reads anonymized token usage from OpenAI Codex CLI local JSONL session logs.
type CodexAdapter struct{}

func (a *CodexAdapter) Name() string {
	return protocol.ToolCodex
}

func codexDefaultRoots() []string {
	return []string{
		"~/.codex/sessions",
		"~/.codex/archived_sessions",
	}
}

func (a *CodexAdapter) Detect(roots []string) DetectResult {
	return detectWithRoots(a.Name(), roots, codexDefaultRoots(), isJSONLFile)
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
		sessionID := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		var cwd string
		var model string

		// If resuming from a non-zero offset, peek the first line for session_meta.
		if state != nil && state.GetOffset(path) > 0 {
			if sid, scwd, smodel := peekCodexSessionMeta(path); sid != "" || scwd != "" || smodel != "" {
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

		err := scanJSONLIncremental(ctx, path, state, func(line []byte, lineOffset int64) error {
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

			rec, ok := buildRecord(
				deviceID,
				protocol.ToolCodex,
				usedModel,
				sessionID,
				msgID,
				cwd,
				usage.InputTokens,
				usage.OutputTokens,
				cacheRead,
				0,
				parseTimestamp(entry.Timestamp),
			)
			if ok {
				records = append(records, rec)
			}
			return nil
		})
		if err != nil {
			continue
		}
	}

	return records, nil
}

func peekCodexSessionMeta(path string) (sessionID, cwd, model string) {
	f, err := os.Open(path)
	if err != nil {
		return "", "", ""
	}
	defer f.Close()

	r := bufio.NewReaderSize(f, 8192)
	for i := 0; i < 5; i++ {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			var entry codexLogEntry
			if json.Unmarshal(line, &entry) == nil && entry.Payload != nil {
				if entry.Type == "session_meta" || entry.Type == "turn_context" {
					if entry.Payload.ID != "" && sessionID == "" {
						sessionID = entry.Payload.ID
					}
					if entry.Payload.CWD != "" && cwd == "" {
						cwd = entry.Payload.CWD
					}
					if entry.Payload.Model != "" && model == "" {
						model = entry.Payload.Model
					}
				}
			}
		}
		if err != nil {
			break
		}
	}
	return sessionID, cwd, model
}
