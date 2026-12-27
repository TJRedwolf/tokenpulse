package adapters

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"math"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	_ "modernc.org/sqlite"
)

type sqliteWatermarkSeen struct {
	ts  int64
	ids map[string]struct{}
}

type sqliteSigCacheEntry struct {
	sig       sqliteFileSig
	watermark int64
}

// OpenCodeAdapter reads anonymized token usage from OpenCode local SQLite DB (opencode.db) and legacy JSON/JSONL logs.
type OpenCodeAdapter struct {
	mu       sync.Mutex
	dbSeen   map[string]sqliteWatermarkSeen
	dbSigs   map[string]sqliteSigCacheEntry
	fileSigs map[string]fileSizeMtimeSig
}

func (a *OpenCodeAdapter) Name() string {
	return protocol.ToolOpenCode
}

func opencodeDefaultRoots() []string {
	return []string{
		xdgDataDir("opencode"),
		"~/.opencode",
	}
}

func isOpenCodeFile(_ string, d fs.DirEntry) bool {
	if d.IsDir() {
		return false
	}
	lower := strings.ToLower(d.Name())
	if lower == "opencode.db" {
		return true
	}
	switch lower {
	case "auth.json", "package.json", "package-lock.json", "config.json", "opencode.json", "settings.json", "tsconfig.json":
		return false
	}
	return strings.HasSuffix(lower, ".json") || strings.HasSuffix(lower, ".jsonl")
}

func (a *OpenCodeAdapter) Detect(roots []string) DetectResult {
	return detectWithRoots(a.Name(), roots, opencodeDefaultRoots(), isOpenCodeFile)
}

type opencodeEntry struct {
	ID         string          `json:"id"`
	SessionID  string          `json:"sessionID"`
	SessionID2 string          `json:"session_id"`
	ModelID    string          `json:"modelID"`
	ModelRaw   json.RawMessage `json:"model"`
	Timestamp  any             `json:"timestamp"`
	Cost       float64         `json:"cost"`
	Path       *struct {
		CWD  string `json:"cwd"`
		Root string `json:"root"`
	} `json:"path"`
	Time *struct {
		Created   any `json:"created"`
		Completed any `json:"completed"`
	} `json:"time"`
	Tokens *struct {
		Input     int64 `json:"input"`
		Output    int64 `json:"output"`
		Reasoning int64 `json:"reasoning"`
		Cache     *struct {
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

func extractOpenCodeModel(modelID string, raw json.RawMessage) string {
	if strings.TrimSpace(modelID) != "" {
		return strings.TrimSpace(modelID)
	}
	if len(raw) == 0 {
		return ""
	}
	var asStr string
	if err := json.Unmarshal(raw, &asStr); err == nil && strings.TrimSpace(asStr) != "" {
		return strings.TrimSpace(asStr)
	}
	var asObj struct {
		ID      string `json:"id"`
		ModelID string `json:"modelID"`
	}
	if err := json.Unmarshal(raw, &asObj); err == nil {
		if strings.TrimSpace(asObj.ID) != "" {
			return strings.TrimSpace(asObj.ID)
		}
		if strings.TrimSpace(asObj.ModelID) != "" {
			return strings.TrimSpace(asObj.ModelID)
		}
	}
	return ""
}

func (a *OpenCodeAdapter) Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error) {
	resolved := resolveRoots(roots, opencodeDefaultRoots())
	files, _, err := collectMatchingFiles(resolved, isOpenCodeFile)
	if err != nil {
		return nil, err
	}

	deviceID := deviceIDFromStore(state)
	var records []protocol.UsageRecordDTO
	activeDBs := make(map[string]struct{})
	activeFiles := make(map[string]struct{})

	for _, path := range files {
		if ctx.Err() != nil {
			break
		}
		lower := strings.ToLower(path)
		if filepath.Base(lower) == "opencode.db" {
			activeDBs[path] = struct{}{}
			dbRecs := a.collectOpenCodeSQLite(ctx, path, deviceID, state)
			records = append(records, dbRecs...)
			continue
		}
		if strings.HasSuffix(lower, ".jsonl") {
			err := scanJSONLIncremental(ctx, path, state, &records, func(line []byte, lineOffset int64) error {
				if rec, ok := parseOpenCodeEntry(deviceID, path, fmt.Sprintf("off-%d", lineOffset), "", 0, line); ok {
					records = append(records, rec)
				}
				return nil
			})
			if err != nil {
				continue
			}
			continue
		}

		activeFiles[path] = struct{}{}
		if !canReadTrackedFile(state, path) {
			continue
		}
		sig, ok, cacheable := statFileSig(path)
		if !ok {
			_, err := statRegularFile(path)
			noteReadFailure(ctx, state, path, err)
			continue
		}
		if cacheable {
			a.mu.Lock()
			prevSig, hasSig := a.fileSigs[path]
			a.mu.Unlock()
			if hasSig && prevSig == sig {
				continue
			}
		}

		data, err := readFileBounded(ctx, state, path, maxReadFileBytes)
		if err != nil {
			continue
		}
		msgFallback := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		if rec, ok := parseOpenCodeEntry(deviceID, path, msgFallback, "", 0, data); ok {
			records = append(records, rec)
			claimTrackedFile(state, path)
		}
		if json.Valid(data) {
			if cacheable {
				a.mu.Lock()
				if a.fileSigs == nil {
					a.fileSigs = make(map[string]fileSizeMtimeSig)
				}
				a.fileSigs[path] = sig
				a.mu.Unlock()
			} else {
				a.mu.Lock()
				delete(a.fileSigs, path)
				a.mu.Unlock()
			}
			if state != nil {
				state.SetOffset(path, int64(len(data)))
			}
		}
	}

	if ctx.Err() == nil {
		a.mu.Lock()
		for dbPath := range a.dbSeen {
			if _, ok := activeDBs[dbPath]; !ok {
				delete(a.dbSeen, dbPath)
			}
		}
		for dbPath := range a.dbSigs {
			if _, ok := activeDBs[dbPath]; !ok {
				delete(a.dbSigs, dbPath)
			}
		}
		for p := range a.fileSigs {
			if _, ok := activeFiles[p]; !ok {
				delete(a.fileSigs, p)
			}
		}
		a.mu.Unlock()
	}

	return records, nil
}

func (a *OpenCodeAdapter) collectOpenCodeSQLite(ctx context.Context, dbPath, deviceID string, state OffsetStore) []protocol.UsageRecordDTO {
	if !canReadTrackedFile(state, dbPath) {
		return nil
	}
	var watermark int64
	if state != nil {
		watermark = state.GetOffset(dbPath)
	}

	sig, hasSig := statSQLiteSig(dbPath)
	if hasSig {
		a.mu.Lock()
		prevSig, ok := a.dbSigs[dbPath]
		a.mu.Unlock()
		if ok && prevSig.sig == sig && prevSig.watermark == watermark {
			return nil
		}
	}

	db, err := openSQLiteReadOnly(ctx, state, dbPath)
	if err != nil {
		return nil
	}
	defer db.Close()

	tableName := ""
	for _, cand := range []string{"session_message", "message"} {
		var name string
		if err := db.QueryRowContext(ctx, "SELECT name FROM sqlite_master WHERE type='table' AND name=?", cand).Scan(&name); err == nil && name == cand {
			tableName = cand
			break
		}
	}
	if tableName == "" {
		return nil
	}

	var query string
	var args []any
	if watermark > 0 {
		query = fmt.Sprintf("SELECT id, COALESCE(session_id, ''), COALESCE(time_created, 0), COALESCE(time_updated, time_created, 0), data FROM %s WHERE (time_updated >= ? OR (time_updated IS NULL AND time_created >= ?)) AND length(data) <= ? ORDER BY COALESCE(time_updated, time_created, 0) ASC, id ASC", tableName)
		args = []any{watermark, watermark, maxSQLiteRowTextBytes}
	} else {
		query = fmt.Sprintf("SELECT id, COALESCE(session_id, ''), COALESCE(time_created, 0), COALESCE(time_updated, time_created, 0), data FROM %s WHERE length(data) <= ? ORDER BY COALESCE(time_updated, time_created, 0) ASC, id ASC", tableName)
		args = []any{maxSQLiteRowTextBytes}
	}
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()

	var out []protocol.UsageRecordDTO
	maxUpdated := watermark

	a.mu.Lock()
	prevSeen := a.dbSeen[dbPath]
	a.mu.Unlock()

	var atMaxIDs map[string]struct{}
	if prevSeen.ts == watermark && len(prevSeen.ids) > 0 {
		atMaxIDs = make(map[string]struct{}, len(prevSeen.ids))
		for k := range prevSeen.ids {
			atMaxIDs[k] = struct{}{}
		}
	} else {
		atMaxIDs = make(map[string]struct{})
	}

	for rows.Next() {
		if ctx.Err() != nil {
			break
		}
		var msgID, sessionID, dataStr string
		var timeCreated, timeUpdated int64
		if err := rows.Scan(&msgID, &sessionID, &timeCreated, &timeUpdated, &dataStr); err != nil {
			continue
		}
		if timeUpdated == watermark && prevSeen.ts == watermark && len(prevSeen.ids) > 0 {
			if _, seen := prevSeen.ids[msgID]; seen {
				continue
			}
		}
		if rec, ok := parseOpenCodeEntry(deviceID, dbPath, msgID, sessionID, timeCreated, []byte(dataStr)); ok {
			if timeUpdated > maxUpdated {
				maxUpdated = timeUpdated
				atMaxIDs = make(map[string]struct{})
			}
			if timeUpdated == maxUpdated && len(atMaxIDs) < maxDBSeenAtMaxIDs {
				atMaxIDs[msgID] = struct{}{}
			}
			out = append(out, rec)
		}
	}

	if len(out) > 0 {
		claimTrackedFile(state, dbPath)
	}

	if rows.Err() == nil && ctx.Err() == nil {
		a.mu.Lock()
		if len(atMaxIDs) > 0 {
			if a.dbSeen == nil {
				a.dbSeen = make(map[string]sqliteWatermarkSeen)
			}
			a.dbSeen[dbPath] = sqliteWatermarkSeen{ts: maxUpdated, ids: atMaxIDs}
		}
		if hasSig {
			if a.dbSigs == nil {
				a.dbSigs = make(map[string]sqliteSigCacheEntry)
			}
			a.dbSigs[dbPath] = sqliteSigCacheEntry{sig: sig, watermark: maxUpdated}
		}
		a.mu.Unlock()
		if state != nil && maxUpdated > watermark {
			state.SetOffset(dbPath, maxUpdated)
		}
	}
	return out
}

func parseOpenCodeEntry(deviceID, path, fallbackMsgID, overrideSessionID string, fallbackCreatedMS int64, data []byte) (protocol.UsageRecordDTO, bool) {
	var e opencodeEntry
	if err := json.Unmarshal(data, &e); err != nil {
		return protocol.UsageRecordDTO{}, false
	}

	var in, out, cacheRead, cacheWrite int64
	switch {
	case e.Tokens != nil:
		in = e.Tokens.Input
		out = satAddTokens(e.Tokens.Output, e.Tokens.Reasoning)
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

	model := extractOpenCodeModel(e.ModelID, e.ModelRaw)
	if model == "" {
		return protocol.UsageRecordDTO{}, false
	}

	sessionID := overrideSessionID
	if sessionID == "" {
		sessionID = e.SessionID
	}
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
	if ts.IsZero() && fallbackCreatedMS > 0 {
		ts = parseTimestamp(fallbackCreatedMS)
	}

	rec, ok := buildRecord(deviceID, protocol.ToolOpenCode, model, sessionID, msgID, projectPath, in, out, cacheRead, cacheWrite, ts)
	if ok && !math.IsNaN(e.Cost) && !math.IsInf(e.Cost, 0) && e.Cost > 0 {
		c := e.Cost
		rec.CostUSD = &c
	}
	return rec, ok
}
