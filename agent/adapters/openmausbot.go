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

// OpenMausBotAdapter is a read-only adapter for OpenMausBot usage JSONL logs (~/.openmausbot/usage/*.jsonl).
// It counts only direct model-API drivers to avoid double-counting turns logged by local agent CLIs.
type OpenMausBotAdapter struct{}

func (a *OpenMausBotAdapter) Name() string {
	return protocol.ToolOpenMausBot
}

func openMausBotDefaultRoots() []string {
	if v := strings.TrimSpace(os.Getenv("OMB_DATA_DIR")); v != "" {
		return []string{filepath.Join(expandHome(v), "usage"), "~/.openmausbot/usage"}
	}
	return []string{"~/.openmausbot/usage"}
}

func isOpenMausBotFile(_ string, d fs.DirEntry) bool {
	return !d.IsDir() && strings.HasSuffix(strings.ToLower(d.Name()), ".jsonl")
}

func (a *OpenMausBotAdapter) Detect(roots []string) DetectResult {
	return detectWithRoots(a.Name(), roots, openMausBotDefaultRoots(), isOpenMausBotFile)
}

var ombDirectAPIDrivers = map[string]struct{}{
	"cerebras":      {},
	"greenference":  {},
	"modelgo":       {},
	"grok":          {},
	"groq":          {},
	"meta":          {},
	"minimax":       {},
	"mistral":       {},
	"openai-compat": {},
}

func (a *OpenMausBotAdapter) Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error) {
	resolved := resolveRoots(roots, openMausBotDefaultRoots())
	files, _, err := collectMatchingFiles(resolved, isOpenMausBotFile)
	if err != nil {
		return nil, err
	}

	deviceID := deviceIDFromStore(state)
	var records []protocol.UsageRecordDTO

	for _, path := range files {
		if ctx.Err() != nil {
			break
		}
		fileSession := filepathBaseNoExt(path)
		_ = scanJSONLIncrementalFiltered(ctx, path, state, &records, func(line []byte) bool {
			return bytes.Contains(line, []byte(`"model"`))
		}, func(line []byte, lineOffset int64) error {
			var entry struct {
				ThreadID    string `json:"threadId"`
				DriverKind  string `json:"driverKind"`
				Model       string `json:"model"`
				Input       int64  `json:"input"`
				CachedInput int64  `json:"cachedInput"`
				CacheWrite  int64  `json:"cacheWrite"`
				Output      int64  `json:"output"`
				At          any    `json:"at"`
			}
			if json.Unmarshal(line, &entry) != nil {
				return nil
			}
			dk := strings.ToLower(strings.TrimSpace(entry.DriverKind))
			if dk != "" {
				if _, ok := ombDirectAPIDrivers[dk]; !ok {
					return nil
				}
			}
			inTok := subtractCacheRead(entry.Input, satAddTokens(entry.CachedInput, entry.CacheWrite))
			model := firstNonEmpty(entry.Model, "openmausbot")
			sessionID := firstNonEmpty(entry.ThreadID, fileSession)
			msgID := fmt.Sprintf("off-%d", lineOffset)
			if rec, ok := buildRecord(deviceID, protocol.ToolOpenMausBot, model, sessionID, msgID, "", inTok, maxInt64Zero(entry.Output), maxInt64Zero(entry.CachedInput), maxInt64Zero(entry.CacheWrite), parseTimestamp(entry.At)); ok {
				records = append(records, rec)
			}
			return nil
		})
	}

	return records, nil
}
