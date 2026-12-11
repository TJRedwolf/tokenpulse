package adapters

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

// OpenClawAdapter is a read-only adapter for OpenClaw session JSONL logs (~/.openclaw/agents/*/sessions/*.jsonl).
type OpenClawAdapter struct{}

func (a *OpenClawAdapter) Name() string {
	return protocol.ToolOpenClaw
}

func openclawDefaultRoots() []string {
	var roots []string
	if v := strings.TrimSpace(os.Getenv("OPENCLAW_STATE_DIR")); v != "" {
		roots = append(roots, filepath.Join(v, "agents"))
	}
	roots = append(roots, "~/.openclaw/agents")
	return roots
}

func isOpenClawFile(_ string, d fs.DirEntry) bool {
	if d.IsDir() {
		return false
	}
	lower := strings.ToLower(d.Name())
	return strings.HasSuffix(lower, ".jsonl") && !strings.Contains(lower, ".checkpoint.")
}

func (a *OpenClawAdapter) Detect(roots []string) DetectResult {
	return detectWithRoots(a.Name(), roots, openclawDefaultRoots(), isOpenClawFile)
}

func (a *OpenClawAdapter) Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error) {
	resolved := resolveRoots(roots, openclawDefaultRoots())
	files, _, err := collectMatchingFiles(resolved, isOpenClawFile)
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

		_ = scanJSONLIncrementalFiltered(ctx, path, state, &records, func(line []byte) bool {
			return bytes.Contains(line, []byte(`"usage"`))
		}, func(line []byte, lineOffset int64) error {
			// Parse only metadata and token usage; never read message content.
			var entry struct {
				ID        string `json:"id"`
				Timestamp any    `json:"timestamp"`
				Message   *struct {
					Model     string `json:"model"`
					Timestamp any    `json:"timestamp"`
					Usage     *struct {
						Input      int64           `json:"input"`
						Output     int64           `json:"output"`
						CacheRead  int64           `json:"cacheRead"`
						CacheWrite int64           `json:"cacheWrite"`
						Cost       json.RawMessage `json:"cost"`
					} `json:"usage"`
				} `json:"message"`
			}
			if err := json.Unmarshal(line, &entry); err != nil {
				return nil
			}
			if entry.Message == nil || entry.Message.Usage == nil {
				return nil
			}

			u := entry.Message.Usage
			model := strings.TrimSpace(entry.Message.Model)
			if model == "" {
				model = "unknown"
			}
			msgID := entry.ID
			if msgID == "" {
				msgID = fmt.Sprintf("off-%d", lineOffset)
			}
			tsAny := entry.Message.Timestamp
			if tsAny == nil {
				tsAny = entry.Timestamp
			}

			rec, ok := buildRecord(
				deviceID,
				protocol.ToolOpenClaw,
				model,
				sessionID,
				msgID,
				"",
				u.Input,
				u.Output,
				u.CacheRead,
				u.CacheWrite,
				parseTimestamp(tsAny),
			)
			if !ok {
				return nil
			}
			if cost := parseOpenClawCost(u.Cost); cost > 0 {
				rec.CostUSD = &cost
			}
			records = append(records, rec)
			return nil
		})
	}

	return records, nil
}

func parseOpenClawCost(raw json.RawMessage) float64 {
	if len(raw) == 0 {
		return 0
	}
	var num float64
	if json.Unmarshal(raw, &num) == nil && !math.IsNaN(num) && !math.IsInf(num, 0) && num > 0 {
		return num
	}
	var obj struct {
		Total float64 `json:"total"`
	}
	if json.Unmarshal(raw, &obj) == nil && !math.IsNaN(obj.Total) && !math.IsInf(obj.Total, 0) && obj.Total > 0 {
		return obj.Total
	}
	return 0
}
