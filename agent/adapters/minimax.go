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

// MiniMaxCodeAdapter is a read-only adapter for MiniMax Code session logs
// (~/.minimax/v2/sessions/**/messages*.jsonl).
type MiniMaxCodeAdapter struct{}

func (a *MiniMaxCodeAdapter) Name() string {
	return protocol.ToolMiniMaxCode
}

func minimaxDefaultRoots() []string {
	if v := strings.TrimSpace(os.Getenv("MINIMAX_DATA_DIR")); v != "" {
		return []string{filepath.Join(expandHome(v), "v2", "sessions"), "~/.minimax/v2/sessions"}
	}
	return []string{"~/.minimax/v2/sessions"}
}

func isMiniMaxFile(_ string, d fs.DirEntry) bool {
	if d.IsDir() {
		return false
	}
	lower := strings.ToLower(d.Name())
	return strings.HasPrefix(lower, "messages") && strings.HasSuffix(lower, ".jsonl")
}

func (a *MiniMaxCodeAdapter) Detect(roots []string) DetectResult {
	return detectWithRoots(a.Name(), roots, minimaxDefaultRoots(), isMiniMaxFile)
}

func (a *MiniMaxCodeAdapter) Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error) {
	resolved := resolveRoots(roots, minimaxDefaultRoots())
	files, _, err := collectMatchingFiles(resolved, isMiniMaxFile)
	if err != nil {
		return nil, err
	}

	deviceID := deviceIDFromStore(state)
	var records []protocol.UsageRecordDTO
	seenMsg := make(map[string]struct{})

	for _, path := range files {
		if ctx.Err() != nil {
			break
		}
		sessionID := filepath.Base(filepath.Dir(path))
		_ = scanJSONLIncrementalFiltered(ctx, path, state, &records, func(line []byte) bool {
			return bytes.Contains(line, []byte(`"usage"`))
		}, func(line []byte, lineOffset int64) error {
			// Parse only metadata and token usage; never read message content.
			var entry struct {
				MessageID string `json:"message_id"`
				Message   *struct {
					Role      string `json:"role"`
					Model     string `json:"model"`
					Timestamp any    `json:"timestamp"`
					Usage     *struct {
						Input      int64 `json:"input"`
						Output     int64 `json:"output"`
						CacheRead  int64 `json:"cacheRead"`
						CacheWrite int64 `json:"cacheWrite"`
						Reasoning  int64 `json:"reasoning"`
					} `json:"usage"`
				} `json:"message"`
			}
			if json.Unmarshal(line, &entry) != nil || entry.Message == nil || entry.Message.Usage == nil {
				return nil
			}
			if entry.Message.Role != "" && entry.Message.Role != "assistant" {
				return nil
			}
			msgID := strings.TrimSpace(entry.MessageID)
			seenKey := ""
			if msgID != "" {
				seenKey = sessionID + "\x00" + msgID
				if _, dup := seenMsg[seenKey]; dup {
					return nil
				}
			} else {
				msgID = fmt.Sprintf("off-%d", lineOffset)
			}

			u := entry.Message.Usage
			outTok := outputOrReasoning(u.Output, u.Reasoning)
			model := firstNonEmpty(entry.Message.Model, "minimax")
			if rec, ok := buildRecord(
				deviceID,
				protocol.ToolMiniMaxCode,
				model,
				sessionID,
				msgID,
				"",
				u.Input,
				outTok,
				u.CacheRead,
				u.CacheWrite,
				parseTimestamp(entry.Message.Timestamp),
			); ok {
				if seenKey != "" {
					seenMsg[seenKey] = struct{}{}
				}
				records = append(records, rec)
			}
			return nil
		})
	}

	return records, nil
}
