package adapters

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"time"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

// AntigravityAdapter is a read-only adapter for Antigravity local transcript logs
// under ~/.gemini/antigravity/brain/*/.system_generated/logs/transcript.jsonl.
type AntigravityAdapter struct{}

func (a *AntigravityAdapter) Name() string {
	return protocol.ToolAntigravity
}

func (a *AntigravityAdapter) defaultRoots() []string {
	return []string{
		"~/.gemini/antigravity/brain",
		"~/.gemini/antigravity-cli/brain",
	}
}

func (a *AntigravityAdapter) matchFile(path string, _ fs.DirEntry) bool {
	if filepath.Base(path) != "transcript.jsonl" {
		return false
	}
	clean := filepath.ToSlash(path)
	return strings.Contains(clean, "/.system_generated/logs/transcript.jsonl") ||
		strings.HasSuffix(clean, "transcript.jsonl")
}

func (a *AntigravityAdapter) Detect(roots []string) DetectResult {
	return detectWithRoots(a.Name(), roots, a.defaultRoots(), a.matchFile)
}

func (a *AntigravityAdapter) Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error) {
	resolved := resolveRoots(roots, a.defaultRoots())
	files, _, err := collectMatchingFiles(resolved, a.matchFile)
	if err != nil {
		return nil, err
	}

	var records []protocol.UsageRecordDTO
	devID := deviceIDFromStore(state)

	for _, file := range files {
		if ctx.Err() != nil {
			return records, ctx.Err()
		}
		convID := antigravityConversationID(file)
		sessionHash := protocol.HashOneWay(convID)

		_ = scanJSONLIncremental(ctx, file, state, func(line []byte, lineOffset int64) error {
			// Parse strictly the metadata fields; never touch content/thinking/tool_calls.
			var entry struct {
				StepIndex        int    `json:"step_index"`
				Type             string `json:"type"`
				Model            string `json:"model"`
				InputTokens      int64  `json:"input_tokens"`
				OutputTokens     int64  `json:"output_tokens"`
				CacheReadTokens  int64  `json:"cache_read_tokens"`
				CacheWriteTokens int64  `json:"cache_write_tokens"`
				CreatedAt        string `json:"created_at"`
			}
			if err := json.Unmarshal(line, &entry); err != nil {
				return nil
			}
			if entry.Model == "" {
				return nil
			}
			if entry.InputTokens == 0 && entry.OutputTokens == 0 && entry.CacheReadTokens == 0 && entry.CacheWriteTokens == 0 {
				return nil
			}

			ts := parseTimestamp(entry.CreatedAt)
			if ts.IsZero() {
				ts = time.Now().UTC()
			}

			msgID := fmt.Sprintf("offset-%d", lineOffset)
			if entry.StepIndex > 0 {
				msgID = fmt.Sprintf("step-%d", entry.StepIndex)
			}

			rec := protocol.UsageRecordDTO{
				DedupKey:         protocol.MakeDedupKey(devID, protocol.ToolAntigravity, convID, msgID),
				Tool:             protocol.ToolAntigravity,
				Model:            entry.Model,
				InputTokens:      entry.InputTokens,
				OutputTokens:     entry.OutputTokens,
				CacheReadTokens:  entry.CacheReadTokens,
				CacheWriteTokens: entry.CacheWriteTokens,
				SessionHash:      sessionHash,
				RecordedAt:       ts,
			}
			if err := protocol.ValidateUsageRecord(rec); err == nil {
				records = append(records, rec)
			}
			return nil
		})
	}

	return records, nil
}

func antigravityConversationID(path string) string {
	parts := strings.Split(filepath.ToSlash(path), "/")
	for i, seg := range parts {
		if seg == ".system_generated" && i > 0 {
			return parts[i-1]
		}
	}
	return filepath.Base(filepath.Dir(path))
}
