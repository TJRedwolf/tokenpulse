package adapters

import (
	"context"
	"database/sql"
	"io/fs"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	_ "modernc.org/sqlite"
)

// CCSwitchAdapter is a read-only adapter for ~/.cc-switch/cc-switch.db (proxy_request_logs).
type CCSwitchAdapter struct {
	mu     sync.Mutex
	dbSeen map[string]sqliteWatermarkSeen
	dbSigs map[string]sqliteSigCacheEntry
}

func (a *CCSwitchAdapter) Name() string {
	return protocol.ToolCCSwitch
}

func ccSwitchDefaultRoots() []string {
	return []string{"~/.cc-switch"}
}

func isCCSwitchFile(_ string, d fs.DirEntry) bool {
	return !d.IsDir() && strings.EqualFold(d.Name(), "cc-switch.db")
}

func (a *CCSwitchAdapter) Detect(roots []string) DetectResult {
	return detectWithRoots(a.Name(), roots, ccSwitchDefaultRoots(), isCCSwitchFile)
}

func (a *CCSwitchAdapter) Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error) {
	resolved := resolveRoots(roots, ccSwitchDefaultRoots())
	files, _, err := collectMatchingFiles(resolved, isCCSwitchFile)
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
		recs := a.collectCCSwitchDB(ctx, dbPath, deviceID, state)
		records = append(records, recs...)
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

func (a *CCSwitchAdapter) collectCCSwitchDB(ctx context.Context, dbPath, deviceID string, state OffsetStore) []protocol.UsageRecordDTO {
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

	db, err := sql.Open("sqlite", sqliteReadOnlyDSN(dbPath))
	if err != nil {
		return nil
	}
	defer db.Close()

	var tableName string
	if err := db.QueryRowContext(ctx, "SELECT name FROM sqlite_master WHERE type='table' AND name='proxy_request_logs'").Scan(&tableName); err != nil {
		return nil
	}

	q := `SELECT request_id, COALESCE(model, ''), COALESCE(input_tokens, 0), COALESCE(output_tokens, 0),
		COALESCE(cache_read_tokens, 0), COALESCE(cache_creation_tokens, 0),
		COALESCE(total_cost_usd, '0'), COALESCE(session_id, ''), COALESCE(created_at, 0)
		FROM proxy_request_logs
		WHERE COALESCE(created_at, 0) >= ? AND (input_tokens > 0 OR output_tokens > 0 OR cache_read_tokens > 0 OR cache_creation_tokens > 0)
		ORDER BY COALESCE(created_at, 0) ASC`

	rows, err := db.QueryContext(ctx, q, watermark)
	if err != nil {
		return nil
	}
	defer rows.Close()

	var out []protocol.UsageRecordDTO
	maxCreatedAt := watermark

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
		var reqID, model, costStr, sessionID string
		var inTok, outTok, crTok, cwTok, createdAt int64
		if err := rows.Scan(&reqID, &model, &inTok, &outTok, &crTok, &cwTok, &costStr, &sessionID, &createdAt); err != nil {
			continue
		}
		if createdAt == watermark && prevSeen.ts == watermark && len(prevSeen.ids) > 0 {
			if _, seen := prevSeen.ids[reqID]; seen {
				continue
			}
		}
		if createdAt > maxCreatedAt {
			maxCreatedAt = createdAt
			atMaxIDs = make(map[string]struct{})
		}
		if createdAt == maxCreatedAt {
			atMaxIDs[reqID] = struct{}{}
		}
		if strings.TrimSpace(model) == "" {
			continue
		}
		if sessionID == "" {
			sessionID = reqID
		}
		ts := parseTimestamp(createdAt)
		if ts.IsZero() {
			ts = time.Now().UTC()
		}
		rec, ok := buildRecord(deviceID, protocol.ToolCCSwitch, model, sessionID, reqID, "", inTok, outTok, crTok, cwTok, ts)
		if !ok {
			continue
		}
		if costVal, err := strconv.ParseFloat(strings.TrimSpace(costStr), 64); err == nil && !math.IsNaN(costVal) && !math.IsInf(costVal, 0) && costVal > 0 {
			c := costVal
			rec.CostUSD = &c
		}
		out = append(out, rec)
	}

	if rows.Err() == nil && ctx.Err() == nil {
		a.mu.Lock()
		if len(atMaxIDs) > 0 {
			if a.dbSeen == nil {
				a.dbSeen = make(map[string]sqliteWatermarkSeen)
			}
			a.dbSeen[dbPath] = sqliteWatermarkSeen{ts: maxCreatedAt, ids: atMaxIDs}
		}
		if hasSig {
			if a.dbSigs == nil {
				a.dbSigs = make(map[string]sqliteSigCacheEntry)
			}
			a.dbSigs[dbPath] = sqliteSigCacheEntry{sig: sig, watermark: maxCreatedAt}
		}
		a.mu.Unlock()
		if state != nil && maxCreatedAt > watermark {
			state.SetOffset(dbPath, maxCreatedAt)
		}
	}
	return out
}
