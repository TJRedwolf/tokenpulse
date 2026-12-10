package adapters

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"time"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

// PiAdapter is a read-only adapter for Pi agent session JSONL logs (~/.pi/agent/sessions/**/*.jsonl).
type PiAdapter struct{}

func (a *PiAdapter) Name() string {
	return protocol.ToolPi
}

func piDefaultRoots() []string {
	return []string{"~/.pi/agent/sessions"}
}

func isPiFile(_ string, d fs.DirEntry) bool {
	return !d.IsDir() && strings.HasSuffix(strings.ToLower(d.Name()), ".jsonl")
}

func (a *PiAdapter) Detect(roots []string) DetectResult {
	return detectWithRoots(a.Name(), roots, piDefaultRoots(), isPiFile)
}

func (a *PiAdapter) Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error) {
	resolved := resolveRoots(roots, piDefaultRoots())
	files, _, err := collectMatchingFiles(resolved, isPiFile)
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
		var sessionStart time.Time
		var lastModel string

		_ = scanJSONLIncrementalFiltered(ctx, path, state, func(line []byte) bool {
			return bytes.Contains(line, []byte(`"usage"`)) ||
				bytes.Contains(line, []byte(`"model_usage"`)) ||
				bytes.Contains(line, []byte(`"session"`))
		}, func(line []byte, lineOffset int64) error {
			// Parse only metadata and token usage; never read message content.
			var entry struct {
				Type      string `json:"type"`
				ID        string `json:"id"`
				Timestamp any    `json:"timestamp"`
				Model     string `json:"model"`
				Usage     *struct {
					Input      int64 `json:"input"`
					Output     int64 `json:"output"`
					CacheRead  int64 `json:"cacheRead"`
					CacheWrite int64 `json:"cacheWrite"`
					Reasoning  int64 `json:"reasoning"`
					Cost       *struct {
						Total float64 `json:"total"`
					} `json:"cost"`
				} `json:"usage"`
				Message *struct {
					Role  string `json:"role"`
					Model string `json:"model"`
					Usage *struct {
						Input      int64 `json:"input"`
						Output     int64 `json:"output"`
						CacheRead  int64 `json:"cacheRead"`
						CacheWrite int64 `json:"cacheWrite"`
						Reasoning  int64 `json:"reasoning"`
						Cost       *struct {
							Total float64 `json:"total"`
						} `json:"cost"`
					} `json:"usage"`
				} `json:"message"`
			}
			if err := json.Unmarshal(line, &entry); err != nil {
				return nil
			}
			ts := parseTimestamp(entry.Timestamp)
			if entry.Type == "session" {
				if entry.ID != "" {
					sessionID = entry.ID
				}
				if !ts.IsZero() {
					sessionStart = ts
				}
				return nil
			}
			if !sessionStart.IsZero() && !ts.IsZero() && ts.Before(sessionStart) {
				// Skip entries inherited from a parent session via --fork.
				return nil
			}

			var model string
			var u *struct {
				Input      int64 `json:"input"`
				Output     int64 `json:"output"`
				CacheRead  int64 `json:"cacheRead"`
				CacheWrite int64 `json:"cacheWrite"`
				Reasoning  int64 `json:"reasoning"`
				Cost       *struct {
					Total float64 `json:"total"`
				} `json:"cost"`
			}

			switch {
			case entry.Message != nil && entry.Message.Usage != nil:
				if entry.Message.Role != "" && entry.Message.Role != "assistant" {
					return nil
				}
				model = strings.TrimSpace(entry.Message.Model)
				u = entry.Message.Usage
			case entry.Usage != nil && (entry.Type == "usage" || entry.Type == "model_usage" || entry.Type == "compaction" || entry.Type == "branch_summary"):
				model = strings.TrimSpace(entry.Model)
				u = entry.Usage
			default:
				return nil
			}

			if model != "" {
				lastModel = model
			} else {
				model = lastModel
			}
			if model == "" || u == nil {
				return nil
			}

			outTokens := outputOrReasoning(u.Output, u.Reasoning)
			msgID := entry.ID
			if msgID == "" {
				msgID = fmt.Sprintf("off-%d", lineOffset)
			}

			rec, ok := buildRecord(
				deviceID,
				protocol.ToolPi,
				model,
				sessionID,
				msgID,
				"",
				u.Input,
				outTokens,
				u.CacheRead,
				u.CacheWrite,
				ts,
			)
			if !ok {
				return nil
			}
			if u.Cost != nil && u.Cost.Total > 0 {
				c := u.Cost.Total
				rec.CostUSD = &c
			}
			records = append(records, rec)
			return nil
		})
	}

	return records, nil
}
