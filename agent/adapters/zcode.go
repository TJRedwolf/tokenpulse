package adapters

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	_ "modernc.org/sqlite"
)

// ZCodeAdapter is a read-only adapter for ZCode CLI SQLite database (~/.zcode/cli/db/db.sqlite).
type ZCodeAdapter struct {
	mu     sync.Mutex
	dbSeen map[string]sqliteWatermarkSeen
	dbSigs map[string]sqliteSigCacheEntry
}

func (a *ZCodeAdapter) Name() string {
	return protocol.ToolZCode
}

func zcodeDefaultRoots() []string {
	var roots []string
	if v := strings.TrimSpace(os.Getenv("ZCODE_HOME")); v != "" {
		roots = append(roots, filepath.Join(v, "cli", "db"))
	}
	roots = append(roots, "~/.zcode/cli/db")
	return roots
}

func isZCodeDBFile(_ string, d fs.DirEntry) bool {
	return !d.IsDir() && strings.EqualFold(d.Name(), "db.sqlite")
}

func (a *ZCodeAdapter) Detect(roots []string) DetectResult {
	return detectWithRoots(a.Name(), roots, zcodeDefaultRoots(), isZCodeDBFile)
}

func (a *ZCodeAdapter) Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error) {
	resolved := resolveRoots(roots, zcodeDefaultRoots())
	files, _, err := collectMatchingFiles(resolved, isZCodeDBFile)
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
		records = append(records, a.collectZCodeDB(ctx, dbPath, deviceID, state)...)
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
		a.mu.Unlock()
	}

	return records, nil
}

func (a *ZCodeAdapter) collectZCodeDB(ctx context.Context, dbPath, deviceID string, state OffsetStore) []protocol.UsageRecordDTO {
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

	var tableName string
	if err := db.QueryRowContext(ctx, "SELECT name FROM sqlite_master WHERE type='table' AND name='model_usage'").Scan(&tableName); err != nil {
		return nil
	}

	var sessionTable string
	hasSessionTable := db.QueryRowContext(ctx, "SELECT name FROM sqlite_master WHERE type='table' AND name='session'").Scan(&sessionTable) == nil

	cols := sqliteTableColumns(ctx, db, "model_usage")
	wmCol := ""
	wmExpr := "COALESCE(m.started_at, 0)"
	switch {
	case cols["completed_at"]:
		wmCol = "m.completed_at"
		wmExpr = "COALESCE(m.completed_at, m.started_at, 0)"
	case cols["ended_at"]:
		wmCol = "m.ended_at"
		wmExpr = "COALESCE(m.ended_at, m.started_at, 0)"
	case cols["updated_at"]:
		wmCol = "m.updated_at"
		wmExpr = "COALESCE(m.updated_at, m.started_at, 0)"
	}

	wmWhere := ""
	var args []any
	if watermark > 0 {
		if wmCol != "" {
			wmWhere = fmt.Sprintf(" AND (%s >= ? OR (%s IS NULL AND m.started_at >= ?))", wmCol, wmCol)
			args = []any{watermark, watermark}
		} else {
			wmWhere = " AND m.started_at >= ?"
			args = []any{watermark}
		}
	}

	q := fmt.Sprintf(`SELECT m.id, COALESCE(m.session_id, ''), COALESCE(m.model_id, ''), %s,
		COALESCE(m.input_tokens, 0), COALESCE(m.output_tokens, 0), COALESCE(m.reasoning_tokens, 0),
		COALESCE(m.cache_read_input_tokens, 0), COALESCE(m.cache_creation_input_tokens, 0), ''
		FROM model_usage m
		WHERE m.status = 'completed'%s
		ORDER BY %s ASC, m.id ASC`, wmExpr, wmWhere, wmExpr)
	if hasSessionTable {
		q = fmt.Sprintf(`SELECT m.id, COALESCE(m.session_id, ''), COALESCE(m.model_id, ''), %s,
			COALESCE(m.input_tokens, 0), COALESCE(m.output_tokens, 0), COALESCE(m.reasoning_tokens, 0),
			COALESCE(m.cache_read_input_tokens, 0), COALESCE(m.cache_creation_input_tokens, 0), COALESCE(s.directory, '')
			FROM model_usage m
			LEFT JOIN session s ON s.id = m.session_id
			WHERE m.status = 'completed'%s
			ORDER BY %s ASC, m.id ASC`, wmExpr, wmWhere, wmExpr)
	}

	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()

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

	var out []protocol.UsageRecordDTO
	maxStarted := watermark

	for rows.Next() {
		if ctx.Err() != nil {
			break
		}
		var id, sessionID, modelID, dir string
		var startedAt, inTok, outTok, reasonTok, crTok, cwTok int64
		if err := rows.Scan(&id, &sessionID, &modelID, &startedAt, &inTok, &outTok, &reasonTok, &crTok, &cwTok, &dir); err != nil {
			continue
		}
		if startedAt == watermark && prevSeen.ts == watermark && len(prevSeen.ids) > 0 {
			if _, seen := prevSeen.ids[id]; seen {
				continue
			}
		}
		if startedAt > maxStarted {
			maxStarted = startedAt
			atMaxIDs = make(map[string]struct{})
		}
		if startedAt == maxStarted && len(atMaxIDs) < maxDBSeenAtMaxIDs {
			atMaxIDs[id] = struct{}{}
		}

		model := strings.ToLower(strings.TrimSpace(modelID))
		if model == "" {
			model = "unknown"
		}
		if sessionID == "" {
			sessionID = id
		}
		ts := parseTimestamp(startedAt)
		if ts.IsZero() {
			ts = time.Now().UTC()
		}
		uncachedIn := inTok
		if crTok > 0 {
			if uncachedIn >= crTok {
				uncachedIn -= crTok
			} else {
				uncachedIn = 0
			}
		}
		if rec, ok := buildRecord(deviceID, protocol.ToolZCode, model, sessionID, id, dir, uncachedIn, satAddTokens(outTok, reasonTok), crTok, cwTok, ts); ok {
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
			a.dbSeen[dbPath] = sqliteWatermarkSeen{ts: maxStarted, ids: atMaxIDs}
		}
		if hasSig {
			if a.dbSigs == nil {
				a.dbSigs = make(map[string]sqliteSigCacheEntry)
			}
			a.dbSigs[dbPath] = sqliteSigCacheEntry{sig: sig, watermark: maxStarted}
		}
		a.mu.Unlock()
		if state != nil && maxStarted > watermark {
			state.SetOffset(dbPath, maxStarted)
		}
	}
	return out
}
