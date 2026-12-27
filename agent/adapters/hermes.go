package adapters

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	_ "modernc.org/sqlite"
)

// HermesAdapter is a read-only adapter for Hermes Agent (~/.hermes/cron/usage_audit.jsonl and ~/.hermes/state.db).
type HermesAdapter struct {
	mu   sync.Mutex
	seen map[string]map[string]sessionTokenWatermark
}

func (a *HermesAdapter) Name() string {
	return protocol.ToolHermes
}

func hermesDefaultRoots() []string {
	return []string{"~/.hermes"}
}

func isHermesFile(path string, d fs.DirEntry) bool {
	if d.IsDir() {
		return false
	}
	name := strings.ToLower(d.Name())
	return name == "usage_audit.jsonl" || name == "state.db"
}

func (a *HermesAdapter) Detect(roots []string) DetectResult {
	return detectWithRoots(a.Name(), roots, hermesDefaultRoots(), isHermesFile)
}

func (a *HermesAdapter) Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error) {
	resolved := resolveRoots(roots, hermesDefaultRoots())
	files, _, err := collectMatchingFiles(resolved, isHermesFile)
	if err != nil {
		return nil, err
	}

	deviceID := deviceIDFromStore(state)
	var records []protocol.UsageRecordDTO
	activeDBs := make(map[string]struct{})

	for _, path := range files {
		if ctx.Err() != nil {
			break
		}
		base := strings.ToLower(filepath.Base(path))
		switch base {
		case "usage_audit.jsonl":
			_ = scanJSONLIncremental(ctx, path, state, &records, func(line []byte, lineOffset int64) error {
				var entry struct {
					TS               any    `json:"ts"`
					JobID            string `json:"job_id"`
					FireID           string `json:"fire_id"`
					Model            string `json:"model"`
					PromptTokens     *int64 `json:"prompt_tokens"`
					CompletionTokens *int64 `json:"completion_tokens"`
					CacheReadTokens  *int64 `json:"cache_read_tokens"`
					CacheWriteTokens *int64 `json:"cache_write_tokens"`
				}
				if err := json.Unmarshal(line, &entry); err != nil {
					return nil
				}
				model := strings.TrimSpace(entry.Model)
				if model == "" {
					return nil
				}
				var in, out, cr, cw int64
				if entry.PromptTokens != nil {
					in = *entry.PromptTokens
				}
				if entry.CompletionTokens != nil {
					out = *entry.CompletionTokens
				}
				if entry.CacheReadTokens != nil {
					cr = *entry.CacheReadTokens
				}
				if entry.CacheWriteTokens != nil {
					cw = *entry.CacheWriteTokens
				}
				if in == 0 && out == 0 && cr == 0 && cw == 0 {
					return nil
				}
				sessionID := entry.JobID
				if sessionID == "" {
					sessionID = "cron"
				}
				msgID := entry.FireID
				if msgID == "" {
					msgID = fmt.Sprintf("off-%d", lineOffset)
				}
				ts := parseTimestamp(entry.TS)
				if rec, ok := buildRecord(deviceID, protocol.ToolHermes, model, sessionID, msgID, "", in, out, cr, cw, ts); ok {
					records = append(records, rec)
				}
				return nil
			})
		case "state.db":
			activeDBs[path] = struct{}{}
			dbRecs := a.collectHermesStateDB(ctx, path, deviceID, state)
			records = append(records, dbRecs...)
		}
	}

	if ctx.Err() == nil {
		a.mu.Lock()
		for dbPath := range a.seen {
			if _, ok := activeDBs[dbPath]; !ok {
				delete(a.seen, dbPath)
			}
		}
		a.mu.Unlock()
	}

	return records, nil
}

func hermesUsageBucketID(sessionID, model, task string) string {
	return "smu-" + protocol.HashOneWay(sessionID+"\x00"+model+"\x00"+task)
}

func isHermesMainTask(task string) bool {
	switch strings.ToLower(strings.TrimSpace(task)) {
	case "", "main", "chat", "conversation", "agent", "default":
		return true
	default:
		return false
	}
}

type hermesUsageBucket struct {
	sessionID string
	model     string
	task      string
	bucketID  string
	wm        sessionTokenWatermark
	lastSeen  time.Time
	firstSeen time.Time
}

func (a *HermesAdapter) collectHermesStateDB(ctx context.Context, dbPath, deviceID string, state OffsetStore) []protocol.UsageRecordDTO {
	if !canReadTrackedFile(state, dbPath) {
		return nil
	}
	offsetKey := "hermes-v2\x00" + dbPath
	sig := sqliteSigHashStable(dbPath)
	if sig != 0 && state != nil && state.GetOffset(offsetKey) == sig {
		return nil
	}

	db, err := openSQLiteReadOnly(ctx, state, dbPath)
	if err != nil {
		return nil
	}
	defer db.Close()

	var usageTableName, sessionsTableName string
	hasUsageTable := db.QueryRowContext(ctx, "SELECT name FROM sqlite_master WHERE type='table' AND name='session_model_usage'").Scan(&usageTableName) == nil
	hasSessionsTable := db.QueryRowContext(ctx, "SELECT name FROM sqlite_master WHERE type='table' AND name='sessions'").Scan(&sessionsTableName) == nil
	if !hasUsageTable && !hasSessionsTable {
		return nil
	}

	a.mu.Lock()
	prevDBSeen := make(map[string]sessionTokenWatermark, len(a.seen[dbPath]))
	for k, v := range a.seen[dbPath] {
		prevDBSeen[k] = v
	}
	a.mu.Unlock()

	nextSeen := make(map[string]sessionTokenWatermark, len(prevDBSeen))
	coveredSessions := make(map[string]struct{})
	var out []protocol.UsageRecordDTO

	sessionModels := make(map[string]string)
	var sessionCols map[string]bool
	if hasSessionsTable {
		sessionCols = sqliteTableColumns(ctx, db, "sessions")
		if hasUsageTable && sessionCols["id"] && sessionCols["model"] {
			if mRows, mErr := db.QueryContext(ctx, "SELECT id, COALESCE(model, '') FROM sessions"); mErr == nil {
				for mRows.Next() {
					var sid, m string
					if mRows.Scan(&sid, &m) == nil {
						if sid != "" && strings.TrimSpace(m) != "" {
							sessionModels[sid] = strings.TrimSpace(m)
						}
					}
				}
				_ = mRows.Close()
			}
		}
	}

	queryOK := true
	if hasUsageTable {
		ok, recs := collectHermesModelUsageTable(ctx, db, dbPath, deviceID, state, prevDBSeen, nextSeen, coveredSessions, sessionModels)
		if !ok {
			queryOK = false
		}
		out = append(out, recs...)
	}

	if hasSessionsTable && queryOK && ctx.Err() == nil {
		ok, recs := collectHermesSessionsFallback(ctx, db, dbPath, deviceID, state, sessionCols, prevDBSeen, nextSeen, coveredSessions)
		if !ok {
			queryOK = false
		}
		out = append(out, recs...)
	}

	if len(out) > 0 {
		claimTrackedFile(state, dbPath)
	}

	if queryOK && ctx.Err() == nil {
		a.mu.Lock()
		if a.seen == nil {
			a.seen = make(map[string]map[string]sessionTokenWatermark)
		}
		a.seen[dbPath] = nextSeen
		a.mu.Unlock()
		if state != nil && sig != 0 {
			state.SetOffset(offsetKey, sig)
		}
	}
	return out
}

func collectHermesModelUsageTable(
	ctx context.Context,
	db *sql.DB,
	dbPath, deviceID string,
	state OffsetStore,
	prevDBSeen map[string]sessionTokenWatermark,
	nextSeen map[string]sessionTokenWatermark,
	coveredSessions map[string]struct{},
	sessionModels map[string]string,
) (bool, []protocol.UsageRecordDTO) {
	cols := sqliteTableColumns(ctx, db, "session_model_usage")
	if !cols["session_id"] || !cols["model"] || !cols["input_tokens"] || !cols["output_tokens"] {
		return true, nil
	}

	taskExpr := "''"
	if cols["task"] {
		taskExpr = "COALESCE(task, '')"
	}
	crExpr := "0"
	if cols["cache_read_tokens"] {
		crExpr = "COALESCE(cache_read_tokens, 0)"
	}
	cwExpr := "0"
	if cols["cache_write_tokens"] {
		cwExpr = "COALESCE(cache_write_tokens, 0)"
	}
	reasonExpr := "0"
	if cols["reasoning_tokens"] {
		reasonExpr = "COALESCE(reasoning_tokens, 0)"
	}
	lastSeenExpr := "0"
	if cols["last_seen"] {
		lastSeenExpr = "COALESCE(last_seen, 0)"
	}
	firstSeenExpr := "0"
	if cols["first_seen"] {
		firstSeenExpr = "COALESCE(first_seen, 0)"
	}

	q := fmt.Sprintf(
		`SELECT COALESCE(session_id, ''), COALESCE(model, ''), %s, COALESCE(input_tokens, 0), COALESCE(output_tokens, 0), %s, %s, %s, %s, %s FROM session_model_usage`,
		taskExpr, crExpr, cwExpr, reasonExpr, lastSeenExpr, firstSeenExpr,
	)
	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return false, nil
	}
	defer rows.Close()

	bySession := make(map[string]map[string]*hermesUsageBucket)
	var sessionOrder []string

	for rows.Next() {
		var sessionID, model, task string
		var inTok, outTok, crTok, cwTok, reasonTok int64
		var lastRaw, firstRaw any
		if err := rows.Scan(&sessionID, &model, &task, &inTok, &outTok, &crTok, &cwTok, &reasonTok, &lastRaw, &firstRaw); err != nil {
			continue
		}
		sessionID = strings.TrimSpace(sessionID)
		model = strings.TrimSpace(model)
		task = strings.TrimSpace(task)
		if sessionID == "" || model == "" {
			continue
		}
		inTok = maxInt64Zero(inTok)
		outTok = outputOrReasoning(maxInt64Zero(outTok), maxInt64Zero(reasonTok))
		crTok = maxInt64Zero(crTok)
		cwTok = maxInt64Zero(cwTok)
		if inTok == 0 && outTok == 0 && crTok == 0 && cwTok == 0 {
			continue
		}

		bucketID := hermesUsageBucketID(sessionID, model, task)
		sessBuckets, exists := bySession[sessionID]
		if !exists {
			sessBuckets = make(map[string]*hermesUsageBucket)
			bySession[sessionID] = sessBuckets
			sessionOrder = append(sessionOrder, sessionID)
		}
		b, ok := sessBuckets[bucketID]
		if !ok {
			b = &hermesUsageBucket{
				sessionID: sessionID,
				model:     model,
				task:      task,
				bucketID:  bucketID,
			}
			sessBuckets[bucketID] = b
		}
		b.wm.input = satAddTokens(b.wm.input, inTok)
		b.wm.output = satAddTokens(b.wm.output, outTok)
		b.wm.cacheRead = satAddTokens(b.wm.cacheRead, crTok)
		b.wm.cacheWrite = satAddTokens(b.wm.cacheWrite, cwTok)

		if ls := parseTimestamp(lastRaw); !ls.IsZero() && ls.After(b.lastSeen) {
			b.lastSeen = ls
		}
		if fs := parseTimestamp(firstRaw); !fs.IsZero() && (b.firstSeen.IsZero() || fs.After(b.firstSeen)) {
			b.firstSeen = fs
		}
	}
	if rows.Err() != nil {
		return false, nil
	}

	sort.Strings(sessionOrder)
	var out []protocol.UsageRecordDTO

	for _, sessionID := range sessionOrder {
		if ctx.Err() != nil {
			return false, out
		}
		coveredSessions[sessionID] = struct{}{}
		sessBuckets := bySession[sessionID]
		buckets := make([]*hermesUsageBucket, 0, len(sessBuckets))
		for _, b := range sessBuckets {
			buckets = append(buckets, b)
		}

		preferredModel := sessionModels[sessionID]
		sort.Slice(buckets, func(i, j int) bool {
			bi, bj := buckets[i], buckets[j]
			mi, mj := isHermesMainTask(bi.task), isHermesMainTask(bj.task)
			if mi != mj {
				return mi
			}
			if preferredModel != "" {
				pi, pj := bi.model == preferredModel, bj.model == preferredModel
				if pi != pj {
					return pi
				}
			}
			ti := satAddTokens(satAddTokens(bi.wm.input, bi.wm.output), satAddTokens(bi.wm.cacheRead, bi.wm.cacheWrite))
			tj := satAddTokens(satAddTokens(bj.wm.input, bj.wm.output), satAddTokens(bj.wm.cacheRead, bj.wm.cacheWrite))
			if ti != tj {
				return ti > tj
			}
			if bi.task != bj.task {
				return bi.task < bj.task
			}
			return bi.model < bj.model
		})

		prevByBucket := make(map[string]sessionTokenWatermark, len(buckets))
		seenByBucket := make(map[string]bool, len(buckets))
		anyBucketSeen := false
		for _, b := range buckets {
			prev, seenBefore := prevDBSeen[b.bucketID]
			if !seenBefore {
				prev, seenBefore = loadSessionWatermark(state, "hermes:"+dbPath+":"+b.bucketID)
			}
			if seenBefore {
				anyBucketSeen = true
				prevByBucket[b.bucketID] = prev
				seenByBucket[b.bucketID] = true
			}
		}

		// One-time upgrade migration: if this session was previously tracked via the legacy
		// sessions-table watermark ("hermes:<dbPath>:<sessionID>"), absorb that legacy total
		// across the session's buckets (main conversation first) so historical main-chat usage
		// is not double-counted while missed auxiliary tasks (e.g. background_review, approval)
		// are cleanly backfilled.
		var legacyRem sessionTokenWatermark
		migratingLegacy := false
		if !anyBucketSeen {
			if legacyPrev, hasLegacy := prevDBSeen[sessionID]; hasLegacy {
				legacyRem = legacyPrev
				migratingLegacy = true
			} else if legacyPrev, hasLegacy := loadSessionWatermark(state, "hermes:"+dbPath+":"+sessionID); hasLegacy {
				legacyRem = legacyPrev
				migratingLegacy = true
			}
		}

		for _, b := range buckets {
			curWM := b.wm

			prev := prevByBucket[b.bucketID]
			seenBefore := seenByBucket[b.bucketID]
			if migratingLegacy {
				base := sessionTokenWatermark{
					input:      min(curWM.input, legacyRem.input),
					output:     min(curWM.output, legacyRem.output),
					cacheRead:  min(curWM.cacheRead, legacyRem.cacheRead),
					cacheWrite: min(curWM.cacheWrite, legacyRem.cacheWrite),
				}
				legacyRem.input -= base.input
				legacyRem.output -= base.output
				legacyRem.cacheRead -= base.cacheRead
				legacyRem.cacheWrite -= base.cacheWrite
				prev = base
				seenBefore = true
			}

			emitIn, emitOut, emitCR, emitCW, changed := curWM.delta(prev, seenBefore)
			mergedWM := curWM
			if seenBefore {
				mergedWM = prev.mergeMax(curWM)
			}
			if !changed {
				if migratingLegacy {
					nextSeen[b.bucketID] = mergedWM
					saveSessionWatermark(state, "hermes:"+dbPath+":"+b.bucketID, mergedWM)
				} else if seenBefore {
					nextSeen[b.bucketID] = prev
				}
				continue
			}

			ts := b.lastSeen
			if ts.IsZero() {
				if seenBefore && !migratingLegacy {
					ts = time.Now().UTC()
				} else {
					ts = b.firstSeen
				}
			}
			if ts.IsZero() {
				ts = time.Now().UTC()
			}
			msgID := fmt.Sprintf("%s-%d-%d-%d-%d", b.bucketID, mergedWM.input, mergedWM.output, mergedWM.cacheRead, mergedWM.cacheWrite)
			if rec, ok := buildRecord(deviceID, protocol.ToolHermes, b.model, b.sessionID, msgID, "", emitIn, emitOut, emitCR, emitCW, ts); ok {
				nextSeen[b.bucketID] = mergedWM
				saveSessionWatermark(state, "hermes:"+dbPath+":"+b.bucketID, mergedWM)
				out = append(out, rec)
			}
		}
	}

	return true, out
}

func collectHermesSessionsFallback(
	ctx context.Context,
	db *sql.DB,
	dbPath, deviceID string,
	state OffsetStore,
	cols map[string]bool,
	prevDBSeen map[string]sessionTokenWatermark,
	nextSeen map[string]sessionTokenWatermark,
	coveredSessions map[string]struct{},
) (bool, []protocol.UsageRecordDTO) {
	if !cols["id"] || !cols["model"] || !cols["input_tokens"] || !cols["output_tokens"] {
		return true, nil
	}

	crExpr := "0"
	if cols["cache_read_tokens"] {
		crExpr = "COALESCE(cache_read_tokens, 0)"
	}
	cwExpr := "0"
	if cols["cache_write_tokens"] {
		cwExpr = "COALESCE(cache_write_tokens, 0)"
	}
	updatedExpr := "0"
	if cols["updated_at"] {
		updatedExpr = "COALESCE(updated_at, 0)"
	}
	endedExpr := "0"
	if cols["ended_at"] {
		endedExpr = "COALESCE(ended_at, 0)"
	}
	startedExpr := "0"
	if cols["started_at"] {
		startedExpr = "COALESCE(started_at, 0)"
	}

	q := fmt.Sprintf(
		`SELECT id, COALESCE(model, ''), COALESCE(input_tokens, 0), COALESCE(output_tokens, 0), %s, %s, %s, %s, %s FROM sessions WHERE COALESCE(input_tokens, 0) > 0 OR COALESCE(output_tokens, 0) > 0 OR %s > 0 OR %s > 0`,
		crExpr, cwExpr, updatedExpr, endedExpr, startedExpr, crExpr, cwExpr,
	)
	sRows, err := db.QueryContext(ctx, q)
	if err != nil {
		return false, nil
	}
	defer sRows.Close()

	var out []protocol.UsageRecordDTO
	for sRows.Next() {
		var id, model string
		var inTok, outTok, crTok, cwTok int64
		var updatedRaw, endedRaw, startedRaw any
		if err := sRows.Scan(&id, &model, &inTok, &outTok, &crTok, &cwTok, &updatedRaw, &endedRaw, &startedRaw); err != nil {
			continue
		}
		if _, covered := coveredSessions[id]; covered {
			continue
		}
		if strings.TrimSpace(model) == "" {
			continue
		}
		inTok = maxInt64Zero(inTok)
		outTok = maxInt64Zero(outTok)
		crTok = maxInt64Zero(crTok)
		cwTok = maxInt64Zero(cwTok)

		curWM := sessionTokenWatermark{
			input:      clampTokens(inTok),
			output:     clampTokens(outTok),
			cacheRead:  clampTokens(crTok),
			cacheWrite: clampTokens(cwTok),
		}

		prev, seenBefore := prevDBSeen[id]
		if !seenBefore {
			prev, seenBefore = loadSessionWatermark(state, "hermes:"+dbPath+":"+id)
		}
		emitIn, emitOut, emitCR, emitCW, changed := curWM.delta(prev, seenBefore)
		if !changed {
			if seenBefore {
				nextSeen[id] = prev
			}
			continue
		}
		mergedWM := curWM
		if seenBefore {
			mergedWM = prev.mergeMax(curWM)
		}

		totalTok := satAddTokens(satAddTokens(mergedWM.input, mergedWM.output), satAddTokens(mergedWM.cacheRead, mergedWM.cacheWrite))
		msgID := fmt.Sprintf("%s-%d", id, totalTok)
		ts := firstValidTime(updatedRaw, endedRaw)
		if ts.IsZero() {
			if seenBefore {
				ts = time.Now().UTC()
			} else {
				ts = parseTimestamp(startedRaw)
			}
		}
		if ts.IsZero() {
			ts = time.Now().UTC()
		}
		if rec, ok := buildRecord(deviceID, protocol.ToolHermes, model, id, msgID, "", emitIn, emitOut, emitCR, emitCW, ts); ok {
			nextSeen[id] = mergedWM
			saveSessionWatermark(state, "hermes:"+dbPath+":"+id, mergedWM)
			out = append(out, rec)
		}
	}
	if sRows.Err() != nil {
		return false, out
	}
	return true, out
}
