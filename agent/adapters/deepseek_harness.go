package adapters

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/klauspost/compress/zstd"
)

const maxDSHZstdDecompressedBytes = 64 * 1024 * 1024 // 64 MiB

type dshFileMeta struct {
	sessionID string
	cwd       string
	model     string
}

// DeepSeekHarnessAdapter is a read-only adapter for DeepSeek Harness session logs
// (~/.dsh/sessions/**/session[.vN].jsonl[.zstd]) with fallback to session cache
// (~/.dsh/storages/session_projcache/sessions/*.json).
type DeepSeekHarnessAdapter struct {
	mu        sync.Mutex
	seen      map[string]sessionTokenWatermark
	sigs      map[string]sqliteFileSig
	metaCache map[string]dshFileMeta
}

func (a *DeepSeekHarnessAdapter) Name() string {
	return protocol.ToolDeepSeekHarness
}

func deepSeekHarnessDefaultRoots() []string {
	base := "~/.dsh"
	if v := strings.TrimSpace(os.Getenv("DSH_HOME")); v != "" {
		base = expandHome(v)
	}
	return []string{
		filepath.Join(base, "sessions"),
		filepath.Join(base, "storages", "session_projcache", "sessions"),
	}
}

func parseDSHSessionFileVersion(name string) (version int, isZstd bool, ok bool) {
	lower := strings.ToLower(name)
	if strings.HasSuffix(lower, ".zstd") {
		isZstd = true
		lower = strings.TrimSuffix(lower, ".zstd")
	}
	if !strings.HasSuffix(lower, ".jsonl") {
		return 0, false, false
	}
	stem := strings.TrimSuffix(lower, ".jsonl")
	if stem == "session" {
		return 1, isZstd, true
	}
	if strings.HasPrefix(stem, "session.v") {
		vStr := strings.TrimPrefix(stem, "session.v")
		if v, err := strconv.Atoi(vStr); err == nil && v >= 1 {
			return v, isZstd, true
		}
	}
	return 0, false, false
}

func isDeepSeekHarnessFile(_ string, d fs.DirEntry) bool {
	if d.IsDir() {
		return false
	}
	name := d.Name()
	if _, _, ok := parseDSHSessionFileVersion(name); ok {
		return true
	}
	return strings.HasSuffix(strings.ToLower(name), ".json")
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

	// Pick only the highest-version session*.jsonl[.zstd] per session directory.
	type bestSessionFile struct {
		path    string
		version int
		isZstd  bool
	}
	bySessionDir := make(map[string]bestSessionFile)
	var sessionDirs []string
	var projcacheFiles []string

	for _, path := range files {
		ver, isZstd, ok := parseDSHSessionFileVersion(filepath.Base(path))
		if ok {
			dir := filepath.Dir(path)
			prev, exists := bySessionDir[dir]
			if !exists {
				sessionDirs = append(sessionDirs, dir)
			}
			if !exists || ver > prev.version || (ver == prev.version && isZstd && !prev.isZstd) {
				bySessionDir[dir] = bestSessionFile{path: path, version: ver, isZstd: isZstd}
			}
			continue
		}
		if strings.HasSuffix(strings.ToLower(path), ".json") {
			projcacheFiles = append(projcacheFiles, path)
		}
	}

	coveredSessions := make(map[string]struct{})
	streamModels := make(map[string]string, len(sessionDirs)*2)
	activeStreams := make(map[string]struct{}, len(sessionDirs))
	for _, dir := range sessionDirs {
		if ctx.Err() != nil {
			break
		}
		best := bySessionDir[dir]
		if !best.isZstd {
			activeStreams[best.path] = struct{}{}
		}
		recs, sid, streamModel, covered := a.collectDSHSessionStream(ctx, best.path, best.isZstd, deviceID, state)
		dirName := filepath.Base(dir)
		if streamModel != "" {
			if sid != "" {
				streamModels[sid] = streamModel
			}
			if dirName != "" && dirName != "." {
				streamModels[dirName] = streamModel
				streamModels[strings.TrimPrefix(dirName, "session-")] = streamModel
			}
		}
		if covered {
			if sid != "" {
				coveredSessions[sid] = struct{}{}
			}
			if dirName != "" && dirName != "." {
				coveredSessions[dirName] = struct{}{}
				coveredSessions[strings.TrimPrefix(dirName, "session-")] = struct{}{}
			}
		}
		records = append(records, recs...)
	}

	active := make(map[string]struct{}, len(projcacheFiles))
	for _, path := range projcacheFiles {
		if ctx.Err() != nil {
			break
		}
		sid := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		trimmedSID := strings.TrimPrefix(sid, "session-")
		if _, ok := coveredSessions[sid]; ok {
			continue
		}
		if _, ok := coveredSessions[trimmedSID]; ok {
			continue
		}
		active[path] = struct{}{}
		fallbackModel := firstNonEmpty(streamModels[sid], streamModels[trimmedSID])
		if rec, ok := a.collectSessionFile(path, deviceID, fallbackModel, state); ok {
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
		for p := range a.metaCache {
			if _, ok := activeStreams[p]; !ok {
				delete(a.metaCache, p)
			}
		}
		a.mu.Unlock()
	}

	return records, nil
}

func (a *DeepSeekHarnessAdapter) collectDSHSessionStream(
	ctx context.Context,
	path string,
	isZstd bool,
	deviceID string,
	state OffsetStore,
) ([]protocol.UsageRecordDTO, string, string, bool) {
	dirSession := filepath.Base(filepath.Dir(path))
	sessionID := dirSession
	var cwd string
	var model string
	var headVer int
	var isSeeded bool
	var seedLength int
	var seenEndSeed bool
	var lineIdx int
	var fileRecs []protocol.UsageRecordDTO
	var hasAssistantUsage bool

	handleLine := func(line []byte, lineOffset int64) error {
		curIdx := lineIdx
		lineIdx++

		var ev struct {
			Type string `json:"type"`
			Seq  int64  `json:"seq"`
			Time any    `json:"time"`
			// Header fields (when type == "session")
			ID         string `json:"id"`
			CWD        string `json:"cwd"`
			Version    int    `json:"version"`
			IsSeeded   bool   `json:"isSeeded"`
			SeedLength int    `json:"seedLength"`
			// Event payload
			Data *struct {
				Inherited bool   `json:"inherited"`
				Model     string `json:"model"`
				Usage     *struct {
					InputTokens      int64 `json:"inputTokens"`
					OutputTokens     int64 `json:"outputTokens"`
					CacheReadTokens  int64 `json:"cacheReadTokens"`
					CacheWriteTokens int64 `json:"cacheWriteTokens"`
					ReasoningTokens  int64 `json:"reasoningTokens"`
				} `json:"usage"`
			} `json:"data"`
		}
		if json.Unmarshal(line, &ev) != nil {
			return nil
		}

		switch ev.Type {
		case "session":
			if strings.TrimSpace(ev.ID) != "" {
				sessionID = strings.TrimSpace(ev.ID)
			}
			if strings.TrimSpace(ev.CWD) != "" {
				cwd = strings.TrimSpace(ev.CWD)
			}
			headVer = ev.Version
			isSeeded = ev.IsSeeded
			seedLength = ev.SeedLength
			return nil
		case "request/context":
			if ev.Data != nil && strings.TrimSpace(ev.Data.Model) != "" {
				model = strings.TrimSpace(ev.Data.Model)
			}
			return nil
		case "session/end-seed":
			if ev.Data != nil && ev.Data.Inherited && isSeeded && headVer >= 2 && !seenEndSeed {
				seenEndSeed = true
				fileRecs = fileRecs[:0]
			}
			return nil
		case "assistant/message":
			if ev.Data == nil || ev.Data.Usage == nil {
				return nil
			}
			if m := strings.TrimSpace(ev.Data.Model); m != "" {
				model = m
			}
			if headVer < 2 && seedLength > 0 && curIdx < seedLength {
				return nil
			}
			u := ev.Data.Usage
			inTok := maxInt64Zero(u.InputTokens)
			outTok := outputOrReasoning(u.OutputTokens, u.ReasoningTokens)
			crTok := maxInt64Zero(u.CacheReadTokens)
			cwTok := maxInt64Zero(u.CacheWriteTokens)
			if inTok == 0 && outTok == 0 && crTok == 0 && cwTok == 0 {
				return nil
			}
			hasAssistantUsage = true
			usedModel := firstNonEmpty(ev.Data.Model, model, "deepseek-chat")
			msgID := fmt.Sprintf("off-%d", lineOffset)
			if ev.Seq > 0 {
				msgID = fmt.Sprintf("seq-%d", ev.Seq)
			}
			if rec, ok := buildRecord(deviceID, protocol.ToolDeepSeekHarness, usedModel, sessionID, msgID, cwd, inTok, outTok, crTok, cwTok, parseTimestamp(ev.Time)); ok {
				fileRecs = append(fileRecs, rec)
			}
		}
		return nil
	}

	if isZstd {
		info, err := os.Stat(path)
		if err != nil {
			return nil, sessionID, "", false
		}
		if state != nil && state.GetOffset(path) == info.Size() {
			return nil, sessionID, "", true
		}
		f, err := os.Open(path)
		if err != nil {
			return nil, sessionID, "", false
		}
		zr, err := zstd.NewReader(f, zstd.WithDecoderConcurrency(1))
		if err != nil {
			_ = f.Close()
			return nil, sessionID, "", false
		}
		reader := bufio.NewReaderSize(io.LimitReader(zr, maxDSHZstdDecompressedBytes), 64*1024)
		var lineOffset int64
		for {
			if ctx.Err() != nil {
				break
			}
			line, n, oversized, _, readErr := readLineBounded(reader, maxJSONLLineBytes)
			if n > 0 {
				if !oversized {
					trimmed := bytes.TrimSpace(line)
					if len(trimmed) > 0 && (bytes.Contains(trimmed, []byte(`"assistant/message"`)) ||
						bytes.Contains(trimmed, []byte(`"request/context"`)) ||
						bytes.Contains(trimmed, []byte(`"session"`)) ||
						bytes.Contains(trimmed, []byte(`"session/end-seed"`))) {
						_ = handleLine(trimmed, lineOffset)
					}
				}
				lineOffset += n
			}
			if readErr != nil {
				break
			}
		}
		zr.Close()
		_ = f.Close()
		if ctx.Err() == nil && state != nil {
			state.SetOffset(path, info.Size())
		}
		return fileRecs, sessionID, model, hasAssistantUsage || len(fileRecs) > 0
	}

	info, statErr := os.Stat(path)
	var startOffset int64
	if state != nil {
		startOffset = state.GetOffset(path)
	}
	if statErr == nil && (startOffset < 0 || startOffset > info.Size()) {
		startOffset = 0
	}
	if statErr == nil && startOffset == info.Size() {
		a.mu.Lock()
		cached := a.metaCache[path]
		a.mu.Unlock()
		return nil, firstNonEmpty(cached.sessionID, sessionID), cached.model, false
	}
	if startOffset == 0 {
		a.mu.Lock()
		delete(a.metaCache, path)
		a.mu.Unlock()
	} else if statErr == nil && startOffset > 0 && startOffset < info.Size() {
		a.mu.Lock()
		cached, ok := a.metaCache[path]
		a.mu.Unlock()
		if ok {
			if cached.sessionID != "" {
				sessionID = cached.sessionID
			}
			if cached.cwd != "" {
				cwd = cached.cwd
			}
			if cached.model != "" {
				model = cached.model
			}
		} else if peeked := peekDSHSessionMeta(path, startOffset); peeked.sessionID != "" || peeked.cwd != "" || peeked.model != "" {
			if peeked.sessionID != "" {
				sessionID = peeked.sessionID
			}
			if peeked.cwd != "" {
				cwd = peeked.cwd
			}
			if peeked.model != "" {
				model = peeked.model
			}
		}
	}

	if err := scanJSONLIncrementalFiltered(ctx, path, state, func(line []byte) bool {
		return bytes.Contains(line, []byte(`"assistant/message"`)) ||
			bytes.Contains(line, []byte(`"request/context"`)) ||
			bytes.Contains(line, []byte(`"session"`)) ||
			bytes.Contains(line, []byte(`"session/end-seed"`))
	}, handleLine); err == nil {
		a.mu.Lock()
		if a.metaCache == nil {
			a.metaCache = make(map[string]dshFileMeta)
		}
		a.metaCache[path] = dshFileMeta{
			sessionID: sessionID,
			cwd:       cwd,
			model:     model,
		}
		a.mu.Unlock()
	}

	return fileRecs, sessionID, model, hasAssistantUsage || len(fileRecs) > 0
}

func peekDSHSessionMeta(path string, maxOffset int64) dshFileMeta {
	var meta dshFileMeta
	if maxOffset <= 0 {
		return meta
	}
	f, err := os.Open(path)
	if err != nil {
		return meta
	}
	defer f.Close()

	r := bufio.NewReaderSize(io.LimitReader(f, maxOffset), 64*1024)
	for {
		line, n, oversized, _, readErr := readLineBounded(r, maxJSONLLineBytes)
		if n > 0 && !oversized {
			if bytes.Contains(line, []byte(`"session"`)) ||
				bytes.Contains(line, []byte(`"request/context"`)) ||
				bytes.Contains(line, []byte(`"assistant/message"`)) {
				var ev struct {
					Type string `json:"type"`
					ID   string `json:"id"`
					CWD  string `json:"cwd"`
					Data *struct {
						Model string `json:"model"`
					} `json:"data"`
				}
				if json.Unmarshal(line, &ev) == nil {
					switch ev.Type {
					case "session":
						if strings.TrimSpace(ev.ID) != "" {
							meta.sessionID = strings.TrimSpace(ev.ID)
						}
						if strings.TrimSpace(ev.CWD) != "" {
							meta.cwd = strings.TrimSpace(ev.CWD)
						}
					case "request/context", "assistant/message":
						if ev.Data != nil && strings.TrimSpace(ev.Data.Model) != "" {
							meta.model = strings.TrimSpace(ev.Data.Model)
						}
					}
				}
			}
		}
		if readErr != nil {
			break
		}
	}
	return meta
}

func (a *DeepSeekHarnessAdapter) collectSessionFile(path, deviceID, fallbackModel string, state OffsetStore) (protocol.UsageRecordDTO, bool) {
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
	if !hasPrev {
		prevWM, hasPrev = loadSessionWatermark(state, "dsh:"+path)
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
	saveSessionWatermark(state, "dsh:"+path, curWM)

	model := ""
	if ms := doc.Record.Rows.ModelSelection; ms != nil && ms.Val != nil && ms.Val.LastUsed != nil {
		model = strings.TrimSpace(ms.Val.LastUsed.Model)
	}
	model = firstNonEmpty(model, fallbackModel, "deepseek-chat")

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
