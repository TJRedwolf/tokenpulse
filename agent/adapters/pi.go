package adapters

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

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

		_ = scanJSONLIncrementalFiltered(ctx, path, state, func(line []byte) bool {
			return bytes.Contains(line, []byte(`"usage"`))
		}, func(line []byte, lineOffset int64) error {
			// Parse only metadata and token usage; never read message content.
			var entry struct {
				Type      string `json:"type"`
				ID        string `json:"id"`
				Timestamp any    `json:"timestamp"`
				Message   *struct {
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
			if entry.Message == nil || entry.Message.Usage == nil {
				return nil
			}
			if entry.Message.Role != "" && entry.Message.Role != "assistant" {
				return nil
			}

			u := entry.Message.Usage
			outTokens := u.Output + u.Reasoning
			msgID := entry.ID
			if msgID == "" {
				msgID = fmt.Sprintf("off-%d", lineOffset)
			}

			rec, ok := buildRecord(
				deviceID,
				protocol.ToolPi,
				entry.Message.Model,
				sessionID,
				msgID,
				"",
				u.Input,
				outTokens,
				u.CacheRead,
				u.CacheWrite,
				parseTimestamp(entry.Timestamp),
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
