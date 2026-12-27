package adapters

import (
	"context"
	"encoding/json"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	_ "modernc.org/sqlite"
)

// KiloCodeAdapter is a read-only adapter for Kilo Code VS Code extension tasks and Kilo CLI SQLite DB (kilo.db).
type KiloCodeAdapter struct {
	mu       sync.Mutex
	uiStates map[string]*clineFileState
	dbSeen   map[string]sqliteWatermarkSeen
	dbSigs   map[string]sqliteSigCacheEntry
}

func (a *KiloCodeAdapter) Name() string {
	return protocol.ToolKiloCode
}

func kiloCodeDefaultRoots() []string {
	roots := ideGlobalStorageRoots("kilocode.kilo-code")
	if v := strings.TrimSpace(os.Getenv("KILO_DB")); v != "" {
		roots = append(roots, v)
	}
	roots = append(roots, xdgDataDir("kilo"))
	if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
		roots = append(roots, filepath.Join(appData, "kilo"))
	}
	return roots
}

func isKiloCodeFile(_ string, d fs.DirEntry) bool {
	if d.IsDir() {
		return false
	}
	name := strings.ToLower(d.Name())
	return name == "ui_messages.json" || name == "task_metadata.json" || name == "kilo.db"
}

func (a *KiloCodeAdapter) Detect(roots []string) DetectResult {
	return detectWithRoots(a.Name(), roots, kiloCodeDefaultRoots(), isKiloCodeFile)
}

func (a *KiloCodeAdapter) Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error) {
	resolved := resolveRoots(roots, kiloCodeDefaultRoots())
	files, _, err := collectMatchingFiles(resolved, isKiloCodeFile)
	if err != nil {
		return nil, err
	}

	deviceID := deviceIDFromStore(state)
	var taskFiles []string
	var dbFiles []string
	activeDBs := make(map[string]struct{})

	for _, f := range files {
		if strings.EqualFold(filepath.Base(f), "kilo.db") {
			dbFiles = append(dbFiles, f)
			activeDBs[f] = struct{}{}
		} else {
			taskFiles = append(taskFiles, f)
		}
	}

	var records []protocol.UsageRecordDTO
	if len(taskFiles) > 0 {
		records = append(records, collectClineTaskFiles(ctx, taskFiles, deviceID, state, &a.mu, &a.uiStates, protocol.ToolKiloCode)...)
	}
	for _, dbPath := range dbFiles {
		if ctx.Err() != nil {
			break
		}
		records = append(records, a.collectKiloDB(ctx, dbPath, deviceID, state)...)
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

func (a *KiloCodeAdapter) collectKiloDB(ctx context.Context, dbPath, deviceID string, state OffsetStore) []protocol.UsageRecordDTO {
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
	if err := db.QueryRowContext(ctx, "SELECT name FROM sqlite_master WHERE type='table' AND name='message'").Scan(&tableName); err != nil {
		return nil
	}

	cols := sqliteTableColumns(ctx, db, "message")
	var query string
	var args []any
	if cols["time_updated"] {
		if watermark > 0 {
			query = `SELECT id, COALESCE(session_id, ''), COALESCE(time_created, 0), COALESCE(time_updated, time_created, 0), data
				FROM message
				WHERE (time_updated >= ? OR (time_updated IS NULL AND time_created >= ?)) AND length(data) <= ?
				ORDER BY COALESCE(time_updated, time_created, 0) ASC, id ASC`
			args = []any{watermark, watermark, maxSQLiteRowTextBytes}
		} else {
			query = `SELECT id, COALESCE(session_id, ''), COALESCE(time_created, 0), COALESCE(time_updated, time_created, 0), data
				FROM message
				WHERE length(data) <= ?
				ORDER BY COALESCE(time_updated, time_created, 0) ASC, id ASC`
			args = []any{maxSQLiteRowTextBytes}
		}
	} else if watermark > 0 {
		query = `SELECT id, COALESCE(session_id, ''), time_created, time_created, data
			FROM message
			WHERE time_created >= ? AND length(data) <= ?
			ORDER BY time_created ASC, id ASC`
		args = []any{watermark, maxSQLiteRowTextBytes}
	} else {
		query = `SELECT id, COALESCE(session_id, ''), COALESCE(time_created, 0), COALESCE(time_created, 0), data
			FROM message
			WHERE length(data) <= ?
			ORDER BY COALESCE(time_created, 0) ASC, id ASC`
		args = []any{maxSQLiteRowTextBytes}
	}
	rows, err := db.QueryContext(ctx, query, args...)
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
	maxTS := watermark

	for rows.Next() {
		if ctx.Err() != nil {
			break
		}
		var id, sessionID, rawData string
		var timeCreated, wmTS int64
		if err := rows.Scan(&id, &sessionID, &timeCreated, &wmTS, &rawData); err != nil {
			continue
		}
		if wmTS == watermark && prevSeen.ts == watermark && len(prevSeen.ids) > 0 {
			if _, seen := prevSeen.ids[id]; seen {
				continue
			}
		}

		var payload struct {
			Role    string  `json:"role"`
			ModelID string  `json:"modelID"`
			Cost    float64 `json:"cost"`
			Time    *struct {
				Created   any `json:"created"`
				Completed any `json:"completed"`
			} `json:"time"`
			Model *struct {
				ModelID string `json:"modelID"`
			} `json:"model"`
			Tokens *struct {
				Input     int64 `json:"input"`
				Output    int64 `json:"output"`
				Reasoning int64 `json:"reasoning"`
				Cache     *struct {
					Read  int64 `json:"read"`
					Write int64 `json:"write"`
				} `json:"cache"`
			} `json:"tokens"`
		}
		if json.Unmarshal([]byte(rawData), &payload) != nil || payload.Tokens == nil {
			continue
		}
		if payload.Role != "" && payload.Role != "assistant" {
			continue
		}

		model := strings.TrimSpace(payload.ModelID)
		if model == "" && payload.Model != nil {
			model = strings.TrimSpace(payload.Model.ModelID)
		}
		if model == "" {
			continue
		}

		var crTok, cwTok int64
		if payload.Tokens.Cache != nil {
			crTok = payload.Tokens.Cache.Read
			cwTok = payload.Tokens.Cache.Write
		}
		outTok := satAddTokens(payload.Tokens.Output, payload.Tokens.Reasoning)

		var ts time.Time
		if payload.Time != nil {
			ts = firstValidTime(payload.Time.Completed, payload.Time.Created)
		}
		if ts.IsZero() {
			ts = firstValidTime(wmTS, timeCreated)
		}
		if ts.IsZero() {
			ts = time.Now().UTC()
		}
		rec, ok := buildRecord(deviceID, protocol.ToolKiloCode, model, sessionID, id, "", payload.Tokens.Input, outTok, crTok, cwTok, ts)
		if !ok {
			continue
		}
		if !math.IsNaN(payload.Cost) && !math.IsInf(payload.Cost, 0) && payload.Cost > 0 {
			c := payload.Cost
			rec.CostUSD = &c
		}
		if wmTS > maxTS {
			maxTS = wmTS
			atMaxIDs = make(map[string]struct{})
		}
		if wmTS == maxTS && len(atMaxIDs) < maxDBSeenAtMaxIDs {
			atMaxIDs[id] = struct{}{}
		}
		out = append(out, rec)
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
			a.dbSeen[dbPath] = sqliteWatermarkSeen{ts: maxTS, ids: atMaxIDs}
		}
		if hasSig {
			if a.dbSigs == nil {
				a.dbSigs = make(map[string]sqliteSigCacheEntry)
			}
			a.dbSigs[dbPath] = sqliteSigCacheEntry{sig: sig, watermark: maxTS}
		}
		a.mu.Unlock()
		if state != nil && maxTS > watermark {
			state.SetOffset(dbPath, maxTS)
		}
	}
	return out
}
