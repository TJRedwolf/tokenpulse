package adapters

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"sync"
	"time"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	_ "modernc.org/sqlite"
)

// AlmaAdapter is a read-only adapter for Alma desktop app SQLite database (chat_threads.db).
type AlmaAdapter struct {
	mu     sync.Mutex
	dbSigs map[string]sqliteSigCacheEntry
}

func (a *AlmaAdapter) Name() string {
	return protocol.ToolAlma
}

func almaDefaultRoots() []string {
	return ideAppGlobalStorageFile([]string{"alma"}, "chat_threads.db")
}

func isAlmaDBFile(_ string, d fs.DirEntry) bool {
	return !d.IsDir() && strings.EqualFold(d.Name(), "chat_threads.db")
}

func (a *AlmaAdapter) Detect(roots []string) DetectResult {
	return detectWithRoots(a.Name(), roots, almaDefaultRoots(), isAlmaDBFile)
}

func (a *AlmaAdapter) Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error) {
	resolved := resolveRoots(roots, almaDefaultRoots())
	files, _, err := collectMatchingFiles(resolved, isAlmaDBFile)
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
		records = append(records, a.collectAlmaDB(ctx, dbPath, deviceID, state)...)
	}

	if ctx.Err() == nil {
		a.mu.Lock()
		for p := range a.dbSigs {
			dbPath := p
			if idx := strings.LastIndexByte(p, '\x00'); idx >= 0 {
				dbPath = p[idx+1:]
			} else if idx := strings.LastIndexByte(p, '#'); idx > 0 {
				dbPath = p[:idx]
			}
			if _, ok := activeDBs[dbPath]; !ok {
				delete(a.dbSigs, p)
			}
		}
		a.mu.Unlock()
	}

	return records, nil
}

func (a *AlmaAdapter) collectAlmaDB(ctx context.Context, dbPath, deviceID string, state OffsetStore) []protocol.UsageRecordDTO {
	if !canReadTrackedFile(state, dbPath) {
		return nil
	}
	tables := []string{"usage_records", "aux_usage_records"}
	sig, hasSig := statSQLiteSig(dbPath)

	type pendingTable struct {
		name      string
		offsetKey string
		watermark int64
	}
	pending := make([]pendingTable, 0, len(tables))
	for _, tableName := range tables {
		offsetKey := tableName + "\x00" + dbPath
		var watermark int64
		if state != nil {
			watermark = state.GetOffset(offsetKey)
			if watermark == 0 {
				// Migrate legacy "<dbPath>#<tableName>" key format that failed path-based offset pruning.
				if legacy := state.GetOffset(dbPath + "#" + tableName); legacy > 0 {
					watermark = legacy
					state.SetOffset(offsetKey, watermark)
				}
			}
		}
		if hasSig {
			a.mu.Lock()
			prevSig, ok := a.dbSigs[offsetKey]
			a.mu.Unlock()
			if ok && prevSig.sig == sig && prevSig.watermark == watermark {
				continue
			}
		}
		pending = append(pending, pendingTable{name: tableName, offsetKey: offsetKey, watermark: watermark})
	}
	if len(pending) == 0 {
		return nil
	}

	db, err := openSQLiteReadOnly(ctx, state, dbPath)
	if err != nil {
		return nil
	}
	defer db.Close()

	var out []protocol.UsageRecordDTO
	for _, pt := range pending {
		if ctx.Err() != nil {
			break
		}
		out = append(out, a.collectAlmaTable(ctx, db, pt.name, pt.offsetKey, pt.watermark, sig, hasSig, deviceID, state)...)
	}
	if len(out) > 0 {
		claimTrackedFile(state, dbPath)
	}
	return out
}

func (a *AlmaAdapter) collectAlmaTable(ctx context.Context, db *sql.DB, tableName, offsetKey string, watermark int64, sig sqliteFileSig, hasSig bool, deviceID string, state OffsetStore) []protocol.UsageRecordDTO {
	var found string
	if err := db.QueryRowContext(ctx, "SELECT name FROM sqlite_master WHERE type='table' AND name=?", tableName).Scan(&found); err != nil {
		if errors.Is(err, sql.ErrNoRows) && hasSig && ctx.Err() == nil {
			a.mu.Lock()
			if a.dbSigs == nil {
				a.dbSigs = make(map[string]sqliteSigCacheEntry)
			}
			a.dbSigs[offsetKey] = sqliteSigCacheEntry{sig: sig, watermark: watermark}
			a.mu.Unlock()
		}
		return nil
	}

	q := fmt.Sprintf(`SELECT rowid, COALESCE(thread_id, ''), COALESCE(model, ''), COALESCE(input_tokens, 0), COALESCE(output_tokens, 0), COALESCE(cached_input_tokens, 0), COALESCE(cache_write_input_tokens, 0), COALESCE(timestamp, '') FROM %s WHERE rowid > ? ORDER BY rowid ASC`, tableName)
	scanFrom := func(wm int64) ([]protocol.UsageRecordDTO, int64, int, bool) {
		rows, qErr := db.QueryContext(ctx, q, wm)
		if qErr != nil {
			return nil, wm, 0, false
		}
		defer rows.Close()

		var recs []protocol.UsageRecordDTO
		maxRowID := wm
		rowCount := 0
		for rows.Next() {
			if ctx.Err() != nil {
				break
			}
			var rowID, rawIn, outTok, crTok, cwTok int64
			var threadID, model, tsRaw string
			if err := rows.Scan(&rowID, &threadID, &model, &rawIn, &outTok, &crTok, &cwTok, &tsRaw); err != nil {
				continue
			}
			rowCount++
			if rowID > maxRowID {
				maxRowID = rowID
			}
			inTok := subtractCacheRead(rawIn, satAddTokens(crTok, cwTok))
			model = firstNonEmpty(model, "alma")
			sessionID := firstNonEmpty(threadID, tableName)
			msgID := fmt.Sprintf("%s-%d", tableName, rowID)
			ts := parseTimestamp(tsRaw)
			if ts.IsZero() {
				ts = time.Now().UTC()
			}
			if rec, ok := buildRecord(deviceID, protocol.ToolAlma, model, sessionID, msgID, "", inTok, outTok, crTok, cwTok, ts); ok {
				recs = append(recs, rec)
			}
		}
		if rows.Err() != nil || ctx.Err() != nil {
			return recs, maxRowID, rowCount, false
		}
		return recs, maxRowID, rowCount, true
	}

	out, maxRowID, rowCount, ok := scanFrom(watermark)
	if ok && rowCount == 0 && watermark > 0 {
		var dbMaxRowID int64
		maxQ := fmt.Sprintf("SELECT COALESCE(MAX(rowid), 0) FROM %s", tableName)
		if err := db.QueryRowContext(ctx, maxQ).Scan(&dbMaxRowID); err == nil && dbMaxRowID < watermark {
			watermark = 0
			if state != nil {
				state.SetOffset(offsetKey, 0)
			}
			out, maxRowID, _, ok = scanFrom(0)
		}
	}

	if ok && ctx.Err() == nil {
		if hasSig {
			a.mu.Lock()
			if a.dbSigs == nil {
				a.dbSigs = make(map[string]sqliteSigCacheEntry)
			}
			a.dbSigs[offsetKey] = sqliteSigCacheEntry{sig: sig, watermark: maxRowID}
			a.mu.Unlock()
		}
		if state != nil && maxRowID > watermark {
			state.SetOffset(offsetKey, maxRowID)
		}
	}
	return out
}
