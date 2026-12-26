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

const droidSignatureMinAge = 2 * time.Second

// DroidAdapter is a read-only adapter for Factory Droid session settings
// (~/.factory/sessions/**/*.settings.json) and legacy ~/.droid/sessions/**/*.jsonl logs.
type DroidAdapter struct {
	mu   sync.Mutex
	seen map[string]sessionTokenWatermark
	sigs map[string]sqliteFileSig
}

func (a *DroidAdapter) Name() string {
	return protocol.ToolDroid
}

func droidDefaultRoots() []string {
	var roots []string
	if v := strings.TrimSpace(os.Getenv("FACTORY_HOME_OVERRIDE")); v != "" {
		roots = append(roots, filepath.Join(expandHome(v), ".factory", "sessions"))
	}
	roots = append(roots, "~/.factory/sessions", "~/.droid/sessions")
	return roots
}

func isDroidFile(_ string, d fs.DirEntry) bool {
	if d.IsDir() {
		return false
	}
	lower := strings.ToLower(d.Name())
	return strings.HasSuffix(lower, ".settings.json") || strings.HasSuffix(lower, ".jsonl")
}

func (a *DroidAdapter) Detect(roots []string) DetectResult {
	return detectWithRoots(a.Name(), roots, droidDefaultRoots(), isDroidFile)
}

func (a *DroidAdapter) Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error) {
	resolved := resolveRoots(roots, droidDefaultRoots())
	files, _, err := collectMatchingFiles(resolved, isDroidFile)
	if err != nil {
		return nil, err
	}

	deviceID := deviceIDFromStore(state)
	var records []protocol.UsageRecordDTO
	activeSettings := make(map[string]struct{})
	var legacyJSONL []string

	for _, path := range files {
		if ctx.Err() != nil {
			break
		}
		if strings.HasSuffix(strings.ToLower(path), ".settings.json") {
			activeSettings[path] = struct{}{}
			if rec, ok := a.collectSettingsFile(ctx, path, deviceID, state); ok {
				records = append(records, rec)
			}
			continue
		}
		legacyJSONL = append(legacyJSONL, path)
	}

	if len(legacyJSONL) > 0 && ctx.Err() == nil {
		legacy := &genericJSONLAdapter{
			tool: protocol.ToolDroid,
			defaultRootsFn: func() []string {
				return legacyJSONL
			},
			fileMatch: isJSONLFile,
		}
		if recs, err := legacy.Collect(ctx, legacyJSONL, state); err == nil {
			records = append(records, recs...)
		}
	}

	if ctx.Err() == nil {
		a.mu.Lock()
		for p := range a.seen {
			if _, ok := activeSettings[p]; !ok {
				delete(a.seen, p)
			}
		}
		for p := range a.sigs {
			if _, ok := activeSettings[p]; !ok {
				delete(a.sigs, p)
			}
		}
		a.mu.Unlock()
	}

	return records, nil
}

func (a *DroidAdapter) collectSettingsFile(ctx context.Context, path, deviceID string, state OffsetStore) (protocol.UsageRecordDTO, bool) {
	info, err := statRegularFile(path)
	if err != nil {
		noteReadFailure(ctx, state, path, err)
		return protocol.UsageRecordDTO{}, false
	}
	sig := sqliteFileSig{
		dbSize:  info.Size(),
		dbMtime: info.ModTime().UnixNano(),
	}
	cacheable := time.Since(info.ModTime()) >= droidSignatureMinAge

	a.mu.Lock()
	prevSig, hasSig := a.sigs[path]
	prevWM, hasPrev := a.seen[path]
	a.mu.Unlock()
	if cacheable && hasSig && prevSig == sig {
		return protocol.UsageRecordDTO{}, false
	}
	if !hasPrev {
		prevWM, hasPrev = loadSessionWatermark(state, "droid:"+path)
	}

	raw, err := readFileBounded(ctx, state, path, maxReadFileBytes)
	if err != nil {
		return protocol.UsageRecordDTO{}, false
	}

	var doc struct {
		Model string `json:"model"`
		Usage *struct {
			InputTokens         int64 `json:"inputTokens"`
			OutputTokens        int64 `json:"outputTokens"`
			CacheReadTokens     int64 `json:"cacheReadTokens"`
			CacheCreationTokens int64 `json:"cacheCreationTokens"`
		} `json:"tokenUsage"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil || doc.Usage == nil {
		return protocol.UsageRecordDTO{}, false
	}

	curWM := sessionTokenWatermark{
		input:      maxInt64Zero(doc.Usage.InputTokens),
		output:     maxInt64Zero(doc.Usage.OutputTokens),
		cacheRead:  maxInt64Zero(doc.Usage.CacheReadTokens),
		cacheWrite: maxInt64Zero(doc.Usage.CacheCreationTokens),
	}

	a.mu.Lock()
	if cacheable {
		if a.sigs == nil {
			a.sigs = make(map[string]sqliteFileSig)
		}
		a.sigs[path] = sig
	} else {
		delete(a.sigs, path)
	}
	if a.seen == nil {
		a.seen = make(map[string]sessionTokenWatermark)
	}
	a.seen[path] = curWM
	a.mu.Unlock()

	dIn, dOut, dCR, dCW, changed := curWM.delta(prevWM, hasPrev)
	if !changed {
		return protocol.UsageRecordDTO{}, false
	}
	saveSessionWatermark(state, "droid:"+path, curWM)

	model := strings.TrimSpace(doc.Model)
	if model == "" {
		model = "droid"
	}

	base := filepath.Base(path)
	sessionID := strings.TrimSuffix(base, ".settings.json")
	if sessionID == base {
		sessionID = filepathBaseNoExt(path)
	}
	msgID := fmt.Sprintf("delta-%d-%d-%d-%d", curWM.input, curWM.output, curWM.cacheRead, curWM.cacheWrite)
	return buildRecord(deviceID, protocol.ToolDroid, model, sessionID, msgID, "", dIn, dOut, dCR, dCW, info.ModTime().UTC())
}
