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
)

const (
	maxDSHZstdDecompressedBytes = 64 * 1024 * 1024 // 64 MiB
	dshSignatureMinAge          = 2 * time.Second
)

type dshFileMeta struct {
	sessionID                      string
	cwd                            string
	model                          string
	offset                         int64
	decompressedOffset             int64
	covered, seeded, endSeed       bool
	version, seedLength, lineIndex int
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

func isDeepSeekHarnessFile(path string, d fs.DirEntry) bool {
	if d.IsDir() {
		return false
	}
	name := d.Name()
	if _, _, ok := parseDSHSessionFileVersion(name); ok {
		return true
	}
	lower := strings.ToLower(name)
	if !strings.HasSuffix(lower, ".json") {
		return false
	}
	slash := filepath.ToSlash(path)
	return strings.Contains(slash, "/session_projcache/") || strings.HasPrefix(lower, "session-") || lower == "session.json"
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
		activeStreams[best.path] = struct{}{}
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
		if rec, ok := a.collectSessionFile(ctx, path, deviceID, fallbackModel, state); ok {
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

type dshUsage struct {
	InputTokens      int64 `json:"inputTokens"`
	OutputTokens     int64 `json:"outputTokens"`
	CacheReadTokens  int64 `json:"cacheReadTokens"`
	CacheWriteTokens int64 `json:"cacheWriteTokens"`
	ReasoningTokens  int64 `json:"reasoningTokens"`
}

func extractDSHUsageTokens(u *dshUsage) (inTok, outTok, crTok, cwTok int64, ok bool) {
	if u == nil {
		return 0, 0, 0, 0, false
	}
	inTok = maxInt64Zero(u.InputTokens)
	outTok = outputOrReasoning(u.OutputTokens, u.ReasoningTokens)
	crTok = maxInt64Zero(u.CacheReadTokens)
	cwTok = maxInt64Zero(u.CacheWriteTokens)
	if inTok == 0 && outTok == 0 && crTok == 0 && cwTok == 0 {
		return 0, 0, 0, 0, false
	}
	return inTok, outTok, crTok, cwTok, true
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
	if !canReadTrackedFile(state, path) {
		return nil, sessionID, "", false
	}
	var cwd string
	var model string
	var headVer int
	var isSeeded bool
	var seedLength int
	var seenEndSeed bool
	var lineIdx int
	var curLineIdx int
	var fileRecs []protocol.UsageRecordDTO
	var hasAssistantUsage, replaying bool

	handleLine := func(line []byte, lineOffset int64) error {
		curIdx := curLineIdx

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
				Inherited bool      `json:"inherited"`
				Model     string    `json:"model"`
				Usage     *dshUsage `json:"usage"`
				Stream    []struct {
					Chunk *struct {
						Type  string    `json:"type"`
						Usage *dshUsage `json:"usage"`
					} `json:"chunk"`
				} `json:"stream"`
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
		case "request/context", "model/selection":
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
		case "assistant/message", "assistant/attempt":
			if ev.Data == nil {
				return nil
			}
			if m := strings.TrimSpace(ev.Data.Model); m != "" {
				model = m
			}
			if headVer < 2 && seedLength > 0 && curIdx < seedLength {
				return nil
			}
			inTok, outTok, crTok, cwTok, ok := extractDSHUsageTokens(ev.Data.Usage)
			if !ok && ev.Type == "assistant/attempt" {
				for _, item := range ev.Data.Stream {
					if item.Chunk == nil {
						continue
					}
					if i2, o2, cr2, cw2, ok2 := extractDSHUsageTokens(item.Chunk.Usage); ok2 {
						inTok, outTok, crTok, cwTok, ok = i2, o2, cr2, cw2, true
					}
				}
			}
			if !ok {
				return nil
			}
			hasAssistantUsage = true
			if replaying {
				return nil
			}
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

	info, err := statRegularFile(path)
	if err != nil {
		noteReadFailure(ctx, state, path, err)
		return nil, sessionID, model, false
	}
	start := resumeJSONLOffset(state, path, info.Size())
	a.mu.Lock()
	cached, found := a.metaCache[path]
	a.mu.Unlock()
	found = found && start > 0 && cached.offset == start
	if found && start == info.Size() {
		return nil, cached.sessionID, cached.model, cached.covered
	}

	matches := func(line []byte) bool {
		return bytes.Contains(line, []byte(`"assistant/message"`)) ||
			bytes.Contains(line, []byte(`"assistant/attempt"`)) ||
			bytes.Contains(line, []byte(`"request/context"`)) ||
			bytes.Contains(line, []byte(`"model/selection"`)) ||
			bytes.Contains(line, []byte(`"session"`)) ||
			bytes.Contains(line, []byte(`"session/end-seed"`))
	}
	prefilterCounting := func(line []byte) bool {
		curLineIdx = lineIdx
		lineIdx++
		return matches(line)
	}
	scanReader := func(src io.Reader, skipBeforeOffset int64) (int64, error) {
		r := bufio.NewReaderSize(src, 64*1024)
		var offset int64
		for {
			if err := ctx.Err(); err != nil {
				return offset, err
			}
			line, n, oversized, _, err := readLineBoundedCtx(ctx, r, maxJSONLLineBytes, maxOversizedLineDrainBytes)
			if n > 0 {
				trimmed := bytes.TrimSpace(line)
				if !oversized && len(trimmed) > 0 {
					curLineIdx = lineIdx
					lineIdx++
					if matches(trimmed) {
						prevReplaying := replaying
						if skipBeforeOffset > 0 && offset < skipBeforeOffset {
							replaying = true
						}
						_ = handleLine(trimmed, offset)
						replaying = prevReplaying
					}
				} else if oversized {
					lineIdx++
				}
				offset += n
			}
			if err == io.EOF {
				return offset, nil
			}
			if err != nil {
				return offset, err
			}
		}
	}
	var decompressedOffset int64
	if isZstd {
		f, _, err := openRegularReadOnly(path)
		if err != nil {
			noteReadFailure(ctx, state, path, err)
			return nil, sessionID, model, false
		}
		defer f.Close()
		zr, err := acquireZstdDecoder()
		if err != nil {
			noteReadFailure(ctx, state, path, err)
			return nil, sessionID, model, false
		}
		if err := zr.Reset(f); err != nil {
			releaseZstdDecoder(zr)
			noteReadFailure(ctx, state, path, err)
			return nil, sessionID, model, false
		}
		defer releaseZstdDecoder(zr)
		var prevDecompressed int64
		if found {
			prevDecompressed = cached.decompressedOffset
		}
		replaying = start == info.Size()
		decompressedRead, err := scanReader(io.LimitReader(zr, maxDSHZstdDecompressedBytes+1), prevDecompressed)
		if err != nil {
			noteReadFailure(ctx, state, path, err)
			return fileRecs, sessionID, model, hasAssistantUsage
		}
		if decompressedRead > maxDSHZstdDecompressedBytes {
			noteReadFailure(ctx, state, path, errFileTooLarge)
			if len(fileRecs) > 0 {
				claimTrackedFile(state, path)
			}
			return fileRecs, sessionID, model, hasAssistantUsage
		}
		decompressedOffset = decompressedRead
		if len(fileRecs) > 0 {
			claimTrackedFile(state, path)
		}
		if state != nil {
			state.SetOffset(path, info.Size())
		}
	} else {
		if found {
			sessionID, cwd, model = cached.sessionID, cached.cwd, cached.model
			hasAssistantUsage, isSeeded, seenEndSeed = cached.covered, cached.seeded, cached.endSeed
			headVer, seedLength, lineIdx = cached.version, cached.seedLength, cached.lineIndex
		} else if start > 0 {
			// Rebuild prior coverage and context once on restart, even for an idle stream.
			f, _, err := openRegularReadOnly(path)
			if err != nil {
				noteReadFailure(ctx, state, path, err)
				return nil, sessionID, model, false
			}
			replaying = true
			_, err = scanReader(io.LimitReader(f, start), 0)
			_ = f.Close()
			if err != nil {
				noteReadFailure(ctx, state, path, err)
				return nil, sessionID, model, hasAssistantUsage
			}
			replaying = false
		}
		if err := scanJSONLIncrementalFiltered(ctx, path, state, &fileRecs, prefilterCounting, handleLine); err != nil {
			return fileRecs, sessionID, model, hasAssistantUsage
		}
	}
	if state != nil {
		offset := state.GetOffset(path)
		a.mu.Lock()
		if a.metaCache == nil {
			a.metaCache = make(map[string]dshFileMeta)
		}
		a.metaCache[path] = dshFileMeta{sessionID: sessionID, cwd: cwd, model: model, offset: offset,
			decompressedOffset: decompressedOffset, covered: hasAssistantUsage, seeded: isSeeded, endSeed: seenEndSeed, version: headVer, seedLength: seedLength, lineIndex: lineIdx}
		a.mu.Unlock()
	}
	return fileRecs, sessionID, model, hasAssistantUsage
}

func (a *DeepSeekHarnessAdapter) collectSessionFile(ctx context.Context, path, deviceID, fallbackModel string, state OffsetStore) (protocol.UsageRecordDTO, bool) {
	if !canReadTrackedFile(state, path) {
		return protocol.UsageRecordDTO{}, false
	}
	info, err := statRegularFile(path)
	if err != nil {
		noteReadFailure(ctx, state, path, err)
		return protocol.UsageRecordDTO{}, false
	}
	sig := sqliteFileSig{
		dbSize:  info.Size(),
		dbMtime: info.ModTime().UnixNano(),
	}
	cacheable := time.Since(info.ModTime()) >= dshSignatureMinAge

	a.mu.Lock()
	prevSig, hasSig := a.sigs[path]
	prevWM, hasPrev := a.seen[path]
	a.mu.Unlock()
	if cacheable && hasSig && prevSig == sig {
		return protocol.UsageRecordDTO{}, false
	}
	if !hasPrev {
		prevWM, hasPrev = loadSessionWatermark(state, "dsh:"+path)
	}

	raw, err := readFileBounded(ctx, state, path, maxReadFileBytes)
	if err != nil {
		return protocol.UsageRecordDTO{}, false
	}

	cacheSig := func() {
		a.mu.Lock()
		if cacheable {
			if a.sigs == nil {
				a.sigs = make(map[string]sqliteFileSig)
			}
			a.sigs[path] = sig
		} else {
			delete(a.sigs, path)
		}
		a.mu.Unlock()
	}

	if !bytes.Contains(raw, []byte(`"tokenUsage"`)) {
		cacheSig()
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
		cacheSig()
		return protocol.UsageRecordDTO{}, false
	}
	tu := doc.Record.Rows.TokenUsage
	if tu == nil || tu.Val == nil || tu.Val.Totals == nil {
		cacheSig()
		return protocol.UsageRecordDTO{}, false
	}

	tot := tu.Val.Totals
	curWM := sessionTokenWatermark{
		input:      maxInt64Zero(tot.UncachedInputTokens),
		output:     maxInt64Zero(tot.OutputTokens),
		cacheRead:  maxInt64Zero(tot.CacheReadTokens),
		cacheWrite: maxInt64Zero(tot.CacheWriteTokens),
	}

	cacheSig()

	dIn, dOut, dCR, dCW, changed := curWM.delta(prevWM, hasPrev)
	if !changed {
		if hasPrev {
			a.mu.Lock()
			if a.seen == nil {
				a.seen = make(map[string]sessionTokenWatermark)
			}
			a.seen[path] = prevWM
			a.mu.Unlock()
		}
		return protocol.UsageRecordDTO{}, false
	}
	mergedWM := curWM
	if hasPrev {
		mergedWM = prevWM.mergeMax(curWM)
	}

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
		if ts.IsZero() && !hasPrev {
			ts = parseTimestamp(doc.Record.Identity.CreatedAt)
		}
	}
	if ts.IsZero() {
		ts = info.ModTime().UTC()
	}

	sessionID := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	msgID := fmt.Sprintf("delta-%d-%d-%d-%d", mergedWM.input, mergedWM.output, mergedWM.cacheRead, mergedWM.cacheWrite)
	rec, ok := buildRecord(deviceID, protocol.ToolDeepSeekHarness, model, sessionID, msgID, cwd, dIn, dOut, dCR, dCW, ts)
	if !ok {
		return protocol.UsageRecordDTO{}, false
	}
	a.mu.Lock()
	if a.seen == nil {
		a.seen = make(map[string]sessionTokenWatermark)
	}
	a.seen[path] = mergedWM
	a.mu.Unlock()
	saveSessionWatermark(state, "dsh:"+path, mergedWM)
	claimTrackedFile(state, path)
	return rec, true
}
