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

// ClaudeCodeAdapter reads anonymized token usage from Claude Code local JSONL session logs.
type ClaudeCodeAdapter struct{}

func (a *ClaudeCodeAdapter) Name() string {
	return protocol.ToolClaudeCode
}

func claudeDefaultRoots() []string {
	roots := []string{"~/.claude/projects"}
	coworkBases := []string{
		expandHome("~/.config/Claude/local-agent-mode-sessions"),
		expandHome("~/Library/Application Support/Claude/local-agent-mode-sessions"),
	}
	if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
		coworkBases = append(coworkBases, filepath.Join(appData, "Claude", "local-agent-mode-sessions"))
	}
	for _, base := range coworkBases {
		if info, err := os.Stat(base); err != nil || !info.IsDir() {
			continue
		}
		pat := filepath.Join(base, "*", "*", "local_*", ".claude", "projects")
		if matches, err := filepath.Glob(pat); err == nil {
			roots = append(roots, matches...)
		}
	}
	return roots
}

func isJSONLFile(_ string, d fs.DirEntry) bool {
	return !d.IsDir() && strings.HasSuffix(strings.ToLower(d.Name()), ".jsonl")
}

func (a *ClaudeCodeAdapter) Detect(roots []string) DetectResult {
	return detectWithRoots(a.Name(), roots, claudeDefaultRoots(), isJSONLFile)
}

type claudeLogEntry struct {
	Type      string `json:"type"`
	SessionID string `json:"sessionId"`
	CWD       string `json:"cwd"`
	Timestamp string `json:"timestamp"`
	UUID      string `json:"uuid"`
	Message   *struct {
		ID         string          `json:"id"`
		Model      string          `json:"model"`
		StopReason json.RawMessage `json:"stop_reason"`
		Usage      *struct {
			InputTokens              int64 `json:"input_tokens"`
			OutputTokens             int64 `json:"output_tokens"`
			CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
			CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	} `json:"message"`
}

func isClaudeStreamingPartial(stopReason json.RawMessage) bool {
	trimmed := bytes.TrimSpace(stopReason)
	if len(trimmed) == 0 {
		// Field omitted: non-streaming / historical entry.
		return false
	}
	return bytes.Equal(trimmed, []byte("null")) || bytes.Equal(trimmed, []byte(`""`))
}

func (a *ClaudeCodeAdapter) Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error) {
	resolved := resolveRoots(roots, claudeDefaultRoots())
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
		fileRecords, err := collectClaudeStyleJSONLFile(ctx, path, deviceID, protocol.ToolClaudeCode, state)
		records = append(records, fileRecords...)
		if err != nil {
			continue
		}
	}

	return records, nil
}

func collectClaudeStyleJSONLFile(ctx context.Context, path, deviceID, toolName string, state OffsetStore) ([]protocol.UsageRecordDTO, error) {
	fallbackSession := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	fallbackProject := filepath.Base(filepath.Dir(path))

	var fileRecords []protocol.UsageRecordDTO
	idxByDedup := make(map[string]int)

	err := scanJSONLIncrementalFiltered(ctx, path, state, &fileRecords, func(line []byte) bool {
		return bytes.Contains(line, []byte(`"usage"`))
	}, func(line []byte, lineOffset int64) error {
		var entry claudeLogEntry
		if err := json.Unmarshal(line, &entry); err != nil {
			if entry.Message == nil || !isClaudeStreamingPartial(entry.Message.StopReason) {
				noteUsageDecodeFailure(ctx, state, path, line, err)
			}
			return nil // Skip malformed line without aborting file.
		}
		if entry.Message == nil || entry.Message.Usage == nil {
			return nil
		}
		if isClaudeStreamingPartial(entry.Message.StopReason) {
			return nil
		}
		if entry.Message.Model == "" || entry.Message.Model == "<synthetic>" {
			return nil
		}

		sessionID := entry.SessionID
		if sessionID == "" {
			sessionID = fallbackSession
		}
		msgID := entry.Message.ID
		if msgID == "" {
			msgID = entry.UUID
		}
		if msgID == "" {
			msgID = fmt.Sprintf("off-%d", lineOffset)
		}
		projectPath := entry.CWD
		if projectPath == "" {
			projectPath = fallbackProject
		}

		u := entry.Message.Usage
		rec, ok := buildRecord(
			deviceID,
			toolName,
			entry.Message.Model,
			sessionID,
			msgID,
			projectPath,
			u.InputTokens,
			u.OutputTokens,
			u.CacheReadInputTokens,
			u.CacheCreationInputTokens,
			parseTimestamp(entry.Timestamp),
		)
		if ok {
			if idx, exists := idxByDedup[rec.DedupKey]; exists {
				fileRecords[idx] = rec
			} else {
				idxByDedup[rec.DedupKey] = len(fileRecords)
				fileRecords = append(fileRecords, rec)
			}
		}
		return nil
	})
	return fileRecords, err
}
