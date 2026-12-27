package adapters

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	_ "modernc.org/sqlite"
)

type cursorBubbleCacheEntry struct {
	valLen int
	input  int64
	output int64
	ts     time.Time
}

type cursorBubbleRow struct {
	key    string
	valLen int
	cid    string
}

const (
	// maxCursorBubbleCacheEntries caps the total cached bubbles across all Cursor DBs.
	maxCursorBubbleCacheEntries = 200000
	// maxCursorBubbleCachePerDB keeps one large DB from starving smaller DB caches.
	maxCursorBubbleCachePerDB = 100000
)

func cursorBubbleCacheLimit(otherEntries int) int {
	limit := maxCursorBubbleCacheEntries - otherEntries
	if limit > maxCursorBubbleCachePerDB {
		limit = maxCursorBubbleCachePerDB
	}
	if limit < 0 {
		limit = 0
	}
	return limit
}

// CursorAdapter is a read-only adapter for Cursor's state.vscdb (cursorDiskKV) token counters.
// It strictly reads only tokenCount/usageData metadata and never reads conversation text.
type CursorAdapter struct {
	mu          sync.Mutex
	seen        map[string]map[string]sessionTokenWatermark
	bubbleCache map[string]map[string]cursorBubbleCacheEntry
	// scanBubbleRowsFn is an optional single-goroutine test seam for simulating query failures.
	scanBubbleRowsFn func(context.Context, *sql.DB, func(cursorBubbleRow)) error
}

func (a *CursorAdapter) Name() string {
	return protocol.ToolCursor
}

func cursorDefaultRoots() []string {
	return ideAppGlobalStorageFile([]string{"Cursor"}, "User", "globalStorage", "state.vscdb")
}

func isCursorDBFile(_ string, d fs.DirEntry) bool {
	return !d.IsDir() && strings.EqualFold(d.Name(), "state.vscdb")
}

func (a *CursorAdapter) Detect(roots []string) DetectResult {
	return detectWithRoots(a.Name(), roots, cursorDefaultRoots(), isCursorDBFile)
}

func (a *CursorAdapter) Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error) {
	resolved := resolveRoots(roots, cursorDefaultRoots())
	files, _, err := collectMatchingFiles(resolved, isCursorDBFile)
	if err != nil {
		return nil, err
	}

	deviceID := deviceIDFromStore(state)
	var records []protocol.UsageRecordDTO
	activeDBs := make(map[string]struct{}, len(files))

	for _, dbPath := range files {
		if ctx.Err() != nil {
			break
		}
		activeDBs[dbPath] = struct{}{}
		records = append(records, a.collectCursorDB(ctx, dbPath, deviceID, state)...)
	}

	if ctx.Err() == nil {
		a.mu.Lock()
		for dbPath := range a.seen {
			if _, ok := activeDBs[dbPath]; !ok {
				delete(a.seen, dbPath)
			}
		}
		for dbPath := range a.bubbleCache {
			if _, ok := activeDBs[dbPath]; !ok {
				delete(a.bubbleCache, dbPath)
			}
		}
		a.mu.Unlock()
	}

	return records, nil
}

func (a *CursorAdapter) collectCursorDB(ctx context.Context, dbPath, deviceID string, state OffsetStore) []protocol.UsageRecordDTO {
	if !canReadTrackedFile(state, dbPath) {
		return nil
	}
	sig := sqliteSigHashStable(dbPath)
	if sig != 0 && state != nil && state.GetOffset(dbPath) == sig {
		return nil
	}

	db, err := openSQLiteReadOnly(ctx, state, dbPath)
	if err != nil {
		return nil
	}
	defer db.Close()

	var tableName string
	if err := db.QueryRowContext(ctx, "SELECT name FROM sqlite_master WHERE type='table' AND name='cursorDiskKV'").Scan(&tableName); err != nil {
		return nil
	}

	rows, err := db.QueryContext(ctx, `WITH composers AS (
			SELECT key, CAST(value AS TEXT) AS raw
			FROM cursorDiskKV
			WHERE key >= 'composerData:' AND key < 'composerData;' AND length(value) > 100 AND length(value) <= ?
		)
		SELECT key,
			COALESCE(CASE WHEN json_valid(raw) THEN CAST(json_extract(raw, '$.createdAt') AS TEXT) END, ''),
			COALESCE(CASE WHEN json_valid(raw) THEN CAST(json_extract(raw, '$.lastUpdatedAt') AS TEXT) END, ''),
			COALESCE(CASE WHEN json_valid(raw) THEN CAST(json_extract(raw, '$.updatedAt') AS TEXT) END, ''),
			COALESCE(CASE WHEN json_valid(raw) THEN CAST(json_extract(raw, '$.modelConfig.modelName') AS TEXT) END, ''),
			COALESCE(CASE WHEN json_valid(raw) THEN CAST(json_extract(raw, '$.usageData.default.costInCents') AS REAL) END, 0),
			CASE WHEN json_valid(raw) THEN 1 ELSE 0 END
		FROM composers`, maxSQLiteRowTextBytes)
	if err != nil {
		return nil
	}

	type composerEntry struct {
		id            string
		createdAt     string
		lastUpdatedAt string
		model         string
		costUSD       float64
	}
	var composers []composerEntry
	for rows.Next() {
		var key, createdAt, lastUpdatedAt, updatedAt, modelName string
		var costInCents float64
		var valid int
		if err := rows.Scan(&key, &createdAt, &lastUpdatedAt, &updatedAt, &modelName, &costInCents, &valid); err != nil {
			continue
		}
		if valid == 0 {
			continue
		}
		composerID := strings.TrimPrefix(key, "composerData:")
		if composerID == "" {
			continue
		}
		model := "cursor-auto"
		if trimmed := strings.TrimSpace(modelName); trimmed != "" {
			model = trimmed
		}
		var costUSD float64
		if costInCents > 0 {
			c := costInCents / 100.0
			if !math.IsNaN(c) && !math.IsInf(c, 0) {
				costUSD = c
			}
		}
		lastUpdated := strings.TrimSpace(lastUpdatedAt)
		if lastUpdated == "" {
			lastUpdated = updatedAt
		}
		composers = append(composers, composerEntry{
			id:            composerID,
			createdAt:     createdAt,
			lastUpdatedAt: lastUpdated,
			model:         model,
			costUSD:       costUSD,
		})
	}
	rowsErr := rows.Err()
	_ = rows.Close()
	if rowsErr != nil {
		return nil
	}

	a.mu.Lock()
	prevDBSeen := a.seen[dbPath]
	prevBubbles := a.bubbleCache[dbPath]
	otherCachedEntries := 0
	for path, cache := range a.bubbleCache {
		if path != dbPath {
			otherCachedEntries += len(cache)
		}
	}
	a.mu.Unlock()

	// Cached maps are replaced (never mutated) on commit, so reading these snapshots
	// outside the lock is safe and avoids copying the whole cache on every scan.
	nextSeen := make(map[string]sessionTokenWatermark, len(composers))
	nextBubbles := make(map[string]cursorBubbleCacheEntry)
	bubbleBudget := cursorBubbleCacheLimit(otherCachedEntries)
	var out []protocol.UsageRecordDTO

	bubbleTotals := make(map[string]sessionTokenWatermark, len(composers))
	bubbleLatestTS := make(map[string]time.Time, len(composers))
	addBubbleTotals := func(cid string, entry cursorBubbleCacheEntry) {
		if entry.input <= 0 && entry.output <= 0 {
			return
		}
		cur := bubbleTotals[cid]
		cur.input += entry.input
		cur.output += entry.output
		bubbleTotals[cid] = cur
		if !entry.ts.IsZero() && entry.ts.After(bubbleLatestTS[cid]) {
			bubbleLatestTS[cid] = entry.ts
		}
	}

	// Stream bubble keys + blob lengths; cached hits contribute directly to totals, and
	// only misses keep row metadata until the chunked JSON extraction finishes.
	var missingRows []cursorBubbleRow
	err = a.scanCursorBubbleRows(ctx, db, func(row cursorBubbleRow) {
		if cached, ok := prevBubbles[row.key]; ok && cached.valLen == row.valLen {
			if len(nextBubbles) < bubbleBudget {
				nextBubbles[row.key] = cached
			}
			addBubbleTotals(row.cid, cached)
			return
		}
		missingRows = append(missingRows, row)
	})
	if err != nil {
		return nil
	}
	if len(missingRows) > 0 {
		missingKeys := make([]string, len(missingRows))
		for i, row := range missingRows {
			missingKeys[i] = row.key
		}
		parsedBubbles, err := fetchCursorBubbleEntries(ctx, db, missingKeys)
		if err != nil {
			return nil
		}
		for _, row := range missingRows {
			parsed, found := parsedBubbles[row.key]
			if !found {
				// Never cache a zero-value placeholder for a key that was not actually parsed.
				continue
			}
			parsed.valLen = row.valLen
			if len(nextBubbles) < bubbleBudget {
				nextBubbles[row.key] = parsed
			}
			addBubbleTotals(row.cid, parsed)
		}
	}

	for _, c := range composers {
		if ctx.Err() != nil {
			break
		}
		curWM := bubbleTotals[c.id]

		prev, hasPrev := prevDBSeen[c.id]
		if !hasPrev {
			prev, hasPrev = loadSessionWatermark(state, "cursor:"+dbPath+":"+c.id)
		}
		emitIn, emitOut, _, _, changed := curWM.delta(prev, hasPrev)
		if !changed {
			if hasPrev {
				nextSeen[c.id] = prev
			}
			continue
		}
		mergedWM := curWM
		if hasPrev {
			mergedWM = prev.mergeMax(curWM)
		}
		ts := parseTimestamp(c.lastUpdatedAt)
		if bTS := bubbleLatestTS[c.id]; !bTS.IsZero() && bTS.After(ts) {
			ts = bTS
		}
		if ts.IsZero() {
			if hasPrev {
				ts = time.Now().UTC()
			} else {
				ts = parseTimestamp(c.createdAt)
			}
		}
		if ts.IsZero() {
			ts = time.Now().UTC()
		}
		totalTok := satAddTokens(mergedWM.input, mergedWM.output)
		rec, ok := buildRecord(deviceID, protocol.ToolCursor, c.model, c.id, fmt.Sprintf("%s-%d", c.id, totalTok), "", emitIn, emitOut, 0, 0, ts)
		if !ok {
			if hasPrev {
				nextSeen[c.id] = prev
			}
			continue
		}
		if !hasPrev && c.costUSD > 0 {
			cost := c.costUSD
			rec.CostUSD = &cost
		}
		nextSeen[c.id] = mergedWM
		saveSessionWatermark(state, "cursor:"+dbPath+":"+c.id, mergedWM)
		out = append(out, rec)
	}

	if len(out) > 0 {
		claimTrackedFile(state, dbPath)
	}

	if ctx.Err() == nil {
		a.mu.Lock()
		if a.seen == nil {
			a.seen = make(map[string]map[string]sessionTokenWatermark)
		}
		if a.bubbleCache == nil {
			a.bubbleCache = make(map[string]map[string]cursorBubbleCacheEntry)
		}
		a.seen[dbPath] = nextSeen
		a.bubbleCache[dbPath] = nextBubbles
		a.mu.Unlock()
		if state != nil && sig != 0 {
			state.SetOffset(dbPath, sig)
		}
	}
	return out
}

func (a *CursorAdapter) scanCursorBubbleRows(ctx context.Context, db *sql.DB, fn func(cursorBubbleRow)) error {
	if a != nil && a.scanBubbleRowsFn != nil {
		return a.scanBubbleRowsFn(ctx, db, fn)
	}
	return scanCursorBubbleRows(ctx, db, fn)
}

func scanCursorBubbleRows(ctx context.Context, db *sql.DB, fn func(cursorBubbleRow)) error {
	rows, err := db.QueryContext(ctx, `SELECT key, length(CAST(value AS BLOB)) AS val_len
		FROM cursorDiskKV
		WHERE key >= 'bubbleId:' AND key < 'bubbleId;' AND length(CAST(value AS BLOB)) <= ? AND instr(CAST(value AS TEXT), '"tokenCount"') > 0`, maxSQLiteRowTextBytes)
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var bKey string
		var valLen int
		if err := rows.Scan(&bKey, &valLen); err != nil {
			return err
		}
		rest := strings.TrimPrefix(bKey, "bubbleId:")
		sep := strings.IndexByte(rest, ':')
		if sep <= 0 {
			continue
		}
		fn(cursorBubbleRow{key: bKey, valLen: valLen, cid: rest[:sep]})
	}
	return rows.Err()
}

// fetchCursorBubbleEntries extracts token/timestamp metadata only for uncached bubbles,
// chunking the IN query to stay well below SQLite's bound parameter limit.
func fetchCursorBubbleEntries(ctx context.Context, db *sql.DB, keys []string) (map[string]cursorBubbleCacheEntry, error) {
	out := make(map[string]cursorBubbleCacheEntry, len(keys))
	const chunkSize = 200
	for start := 0; start < len(keys); start += chunkSize {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		end := start + chunkSize
		if end > len(keys) {
			end = len(keys)
		}
		chunk := keys[start:end]
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		args := make([]any, len(chunk))
		for i, key := range chunk {
			args[i] = key
		}
		rows, err := db.QueryContext(ctx, `WITH bubbles AS (
				SELECT key, CAST(value AS TEXT) AS raw
				FROM cursorDiskKV WHERE key IN (`+placeholders+`)
			)
			SELECT key,
				COALESCE(CASE WHEN json_valid(raw) THEN CAST(json_extract(raw, '$.createdAt') AS TEXT) END, ''),
				COALESCE(CASE WHEN json_valid(raw) THEN CAST(json_extract(raw, '$.timestamp') AS TEXT) END, ''),
				COALESCE(CASE WHEN json_valid(raw) THEN CAST(json_extract(raw, '$.timingInfo.clientEndTime') AS TEXT) END, ''),
				COALESCE(CASE WHEN json_valid(raw) THEN CAST(json_extract(raw, '$.timingInfo.clientRpcSendTime') AS TEXT) END, ''),
				COALESCE(CASE WHEN json_valid(raw) THEN CAST(json_extract(raw, '$.tokenCount.inputTokens') AS INTEGER) END, 0),
				COALESCE(CASE WHEN json_valid(raw) THEN CAST(json_extract(raw, '$.tokenCount.outputTokens') AS INTEGER) END, 0),
				CASE WHEN json_valid(raw) THEN CASE WHEN json_type(raw, '$.tokenCount') = 'object' THEN 1 ELSE 0 END ELSE 0 END
			FROM bubbles`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var bKey, createdAt, timestamp, clientEndTime, clientRpc string
			var input, output int64
			var hasTokenCount int
			if err := rows.Scan(&bKey, &createdAt, &timestamp, &clientEndTime, &clientRpc, &input, &output, &hasTokenCount); err != nil {
				_ = rows.Close()
				return nil, err
			}
			entry := cursorBubbleCacheEntry{}
			if hasTokenCount != 0 {
				if input > 0 {
					entry.input = input
				}
				if output > 0 {
					entry.output = output
				}
				if entry.input > 0 || entry.output > 0 {
					bTS := firstValidTime(clientEndTime, clientRpc)
					if bTS.IsZero() {
						bTS = firstValidTime(createdAt, timestamp)
					}
					entry.ts = bTS
				}
			}
			out[bKey] = entry
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	for _, key := range keys {
		if _, ok := out[key]; !ok {
			return nil, fmt.Errorf("cursor bubble metadata missing for %q", key)
		}
	}
	return out, nil
}
