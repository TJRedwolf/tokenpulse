package adapters

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

// OpenCodeAdapter reads anonymized token usage from OpenCode local storage and logs.
type OpenCodeAdapter struct{}

func (a *OpenCodeAdapter) Name() string {
	return protocol.ToolOpenCode
}

func opencodeDefaultRoots() []string {
	return []string{
		"~/.local/share/opencode",
		"~/.opencode",
	}
}

func isOpenCodeFile(_ string, d fs.DirEntry) bool {
	if d.IsDir() {
		return false
	}
	lower := strings.ToLower(d.Name())
	return strings.HasSuffix(lower, ".json") || strings.HasSuffix(lower, ".jsonl")
}

func (a *OpenCodeAdapter) Detect(roots []string) DetectResult {
	return detectWithRoots(a.Name(), roots, opencodeDefaultRoots(), isOpenCodeFile)
}

type opencodeEntry struct {
	ID         string `json:"id"`
	SessionID  string `json:"sessionID"`
	SessionID2 string `json:"session_id"`
	ModelID    string `json:"modelID"`
	Model      string `json:"model"`
	Timestamp  any    `json:"timestamp"`
	Path       *struct {
		CWD  string `json:"cwd"`
		Root string `json:"root"`
	} `json:"path"`
	Time *struct {
		Created   any `json:"created"`
		Completed any `json:"completed"`
	} `json:"time"`
	Tokens *struct {
		Input  int64 `json:"input"`
		Output int64 `json:"output"`
		Cache  *struct {
			Read  int64 `json:"read"`
			Write int64 `json:"write"`
		} `json:"cache"`
	} `json:"tokens"`
	Usage *struct {
		InputTokens      int64 `json:"input_tokens"`
		OutputTokens     int64 `json:"output_tokens"`
		CacheReadTokens  int64 `json:"cache_read_tokens"`
		CacheWriteTokens int64 `json:"cache_write_tokens"`
	} `json:"usage"`
}

func (a *OpenCodeAdapter) Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error) {
	resolved := resolveRoots(roots, opencodeDefaultRoots())
	files, _, err := collectMatchingFiles(resolved, isOpenCodeFile)
	if err != nil {
		return nil, err
	}

	deviceID := deviceIDFromStore(state)
	var records []protocol.UsageRecordDTO

	for _, path := range files {
		if ctx.Err() != nil {
			break
		}
		if strings.HasSuffix(strings.ToLower(path), ".jsonl") {
			err := scanJSONLIncremental(ctx, path, state, func(line []byte, lineOffset int64) error {
				if rec, ok := parseOpenCodeEntry(deviceID, path, fmt.Sprintf("off-%d", lineOffset), line); ok {
					records = append(records, rec)
				}
				return nil
			})
			if err != nil {
				continue
			}
			continue
		}

		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		if state != nil && state.GetOffset(path) == info.Size() {
			continue
		}

		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		msgFallback := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		if rec, ok := parseOpenCodeEntry(deviceID, path, msgFallback, data); ok {
			records = append(records, rec)
		}
		if state != nil {
			state.SetOffset(path, info.Size())
		}
	}

	return records, nil
}

func parseOpenCodeEntry(deviceID, path, fallbackMsgID string, data []byte) (protocol.UsageRecordDTO, bool) {
	var e opencodeEntry
	if err := json.Unmarshal(data, &e); err != nil {
		return protocol.UsageRecordDTO{}, false
	}

	var in, out, cacheRead, cacheWrite int64
	switch {
	case e.Tokens != nil:
		in = e.Tokens.Input
		out = e.Tokens.Output
		if e.Tokens.Cache != nil {
			cacheRead = e.Tokens.Cache.Read
			cacheWrite = e.Tokens.Cache.Write
		}
	case e.Usage != nil:
		in = e.Usage.InputTokens
		out = e.Usage.OutputTokens
		cacheRead = e.Usage.CacheReadTokens
		cacheWrite = e.Usage.CacheWriteTokens
	default:
		return protocol.UsageRecordDTO{}, false
	}

	model := e.ModelID
	if model == "" {
		model = e.Model
	}
	if model == "" {
		return protocol.UsageRecordDTO{}, false
	}

	sessionID := e.SessionID
	if sessionID == "" {
		sessionID = e.SessionID2
	}
	if sessionID == "" {
		sessionID = filepath.Base(filepath.Dir(path))
	}

	msgID := e.ID
	if msgID == "" {
		msgID = fallbackMsgID
	}

	var projectPath string
	if e.Path != nil {
		projectPath = e.Path.CWD
		if projectPath == "" {
			projectPath = e.Path.Root
		}
	}

	var ts time.Time
	if e.Time != nil {
		if e.Time.Completed != nil {
			ts = parseTimestamp(e.Time.Completed)
		}
		if ts.IsZero() && e.Time.Created != nil {
			ts = parseTimestamp(e.Time.Created)
		}
	}
	if ts.IsZero() && e.Timestamp != nil {
		ts = parseTimestamp(e.Timestamp)
	}

	return buildRecord(deviceID, protocol.ToolOpenCode, model, sessionID, msgID, projectPath, in, out, cacheRead, cacheWrite, ts)
}
