package adapters

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

// DeepSeekHarnessAdapter is a read-only adapter for DeepSeek Harness session cache files
// (~/.dsh/storages/session_projcache/sessions/*.json).
type DeepSeekHarnessAdapter struct {
	mu   sync.Mutex
	seen map[string]sessionTokenWatermark
	sigs map[string]sqliteFileSig
}

func (a *DeepSeekHarnessAdapter) Name() string {
	return protocol.ToolDeepSeekHarness
}

func deepSeekHarnessDefaultRoots() []string {
	return []string{"~/.dsh/storages/session_projcache/sessions"}
}

func isDeepSeekHarnessFile(_ string, d fs.DirEntry) bool {
	return !d.IsDir() && strings.HasSuffix(strings.ToLower(d.Name()), ".json")
}

func (a *DeepSeekHarnessAdapter) Detect(roots []string) DetectResult {
	return detectWithRoots(a.Name(), roots, deepSeekHarnessDefaultRoots(), isDeepSeekHarnessFile)
}

func (a *DeepSeekHarnessAdapter) Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error) {
	resolved := resolveRoots(roots, deepSeekHarnessDefaultRoots())
	files, _, err := collectMatchingFiles(resolved, isDeepSeekHarnessFile)
	if err != nil {
		return nil, err
	}

	deviceID := deviceIDFromStore(state)
	var records []protocol.UsageRecordDTO
	active := make(map[string]struct{}, len(files))

	for _, path := range files {
		if ctx.Err() != nil {
			break
		}
		active[path] = struct{}{}
		if rec, ok := a.collectSessionFile(path, deviceID); ok {
			records = append(records, rec)
		}
	}

	if ctx.Err() == nil {
		a.mu.Lock()
		for p := range a.seen {
			if _, ok := active[p]; !ok {
				delete(a.seen, p)
			}
		}
		for p := range a.sigs {
			if _, ok := active[p]; !ok {
				delete(a.sigs, p)
			}
		}
		a.mu.Unlock()
	}

	return records, nil
}

func (a *DeepSeekHarnessAdapter) collectSessionFile(path, deviceID string) (protocol.UsageRecordDTO, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return protocol.UsageRecordDTO{}, false
	}
	sig := sqliteFileSig{
		dbSize:  info.Size(),
		dbMtime: info.ModTime().UnixNano(),
	}

	a.mu.Lock()
	prevSig, hasSig := a.sigs[path]
	prevWM, hasPrev := a.seen[path]
	a.mu.Unlock()
	if hasSig && prevSig == sig {
		return protocol.UsageRecordDTO{}, false
	}

	raw, err := readFileBounded(path, maxReadFileBytes)
	if err != nil {
		return protocol.UsageRecordDTO{}, false
	}

	var doc struct {
		Record *struct {
			Identity *struct {
				CreatedAt any    `json:"createdAt"`
				CWD       string `json:"cwd"`
			} `json:"identity"`
			Rows *struct {
				TokenUsage *struct {
					Val *struct {
						Totals *struct {
							UncachedInputTokens int64 `json:"uncachedInputTokens"`
							OutputTokens        int64 `json:"outputTokens"`
							CacheReadTokens     int64 `json:"cacheReadTokens"`
							CacheWriteTokens    int64 `json:"cacheWriteTokens"`
						} `json:"totals"`
					} `json:"val"`
				} `json:"tokenUsage"`
				ModelSelection *struct {
					Val *struct {
						LastUsed *struct {
							Model string `json:"model"`
						} `json:"lastUsed"`
					} `json:"val"`
				} `json:"modelSelection"`
				SessionListMetadata *struct {
					Val *struct {
						LastPromptAt any `json:"lastPromptAt"`
					} `json:"val"`
				} `json:"sessionListMetadata"`
			} `json:"rows"`
		} `json:"record"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil || doc.Record == nil || doc.Record.Rows == nil {
		return protocol.UsageRecordDTO{}, false
	}
	tu := doc.Record.Rows.TokenUsage
	if tu == nil || tu.Val == nil || tu.Val.Totals == nil {
		return protocol.UsageRecordDTO{}, false
	}

	tot := tu.Val.Totals
	curWM := sessionTokenWatermark{
		input:      maxInt64Zero(tot.UncachedInputTokens),
		output:     maxInt64Zero(tot.OutputTokens),
		cacheRead:  maxInt64Zero(tot.CacheReadTokens),
		cacheWrite: maxInt64Zero(tot.CacheWriteTokens),
	}

	a.mu.Lock()
	if a.sigs == nil {
		a.sigs = make(map[string]sqliteFileSig)
	}
	a.sigs[path] = sig
	if a.seen == nil {
		a.seen = make(map[string]sessionTokenWatermark)
	}
	a.seen[path] = curWM
	a.mu.Unlock()

	dIn, dOut, dCR, dCW, changed := curWM.delta(prevWM, hasPrev)
	if !changed {
		return protocol.UsageRecordDTO{}, false
	}

	model := ""
	if ms := doc.Record.Rows.ModelSelection; ms != nil && ms.Val != nil && ms.Val.LastUsed != nil {
		model = strings.TrimSpace(ms.Val.LastUsed.Model)
	}
	if model == "" {
		model = "deepseek-chat"
	}

	var cwd string
	var ts time.Time
	if doc.Record.Rows.SessionListMetadata != nil && doc.Record.Rows.SessionListMetadata.Val != nil {
		ts = parseTimestamp(doc.Record.Rows.SessionListMetadata.Val.LastPromptAt)
	}
	if doc.Record.Identity != nil {
		cwd = doc.Record.Identity.CWD
		if ts.IsZero() {
			ts = parseTimestamp(doc.Record.Identity.CreatedAt)
		}
	}
	if ts.IsZero() {
		ts = info.ModTime().UTC()
	}

	sessionID := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	msgID := fmt.Sprintf("delta-%d-%d-%d-%d", curWM.input, curWM.output, curWM.cacheRead, curWM.cacheWrite)
	return buildRecord(deviceID, protocol.ToolDeepSeekHarness, model, sessionID, msgID, cwd, dIn, dOut, dCR, dCW, ts)
}
