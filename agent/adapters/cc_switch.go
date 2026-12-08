package adapters

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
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

	for _, dbPath := range files {
		if ctx.Err() != nil {
			break
		}
		recs := a.collectCCSwitchDB(ctx, dbPath, deviceID, state)
		records = append(records, recs...)
	}

	return records, nil
}

func (a *CCSwitchAdapter) collectCCSwitchDB(ctx context.Context, dbPath, deviceID string, state OffsetStore) []protocol.UsageRecordDTO {
	db, err := sql.Open("sqlite", sqliteReadOnlyDSN(dbPath))
	if err != nil {
		return nil
	}
	defer db.Close()

	var tableName string
	if err := db.QueryRowContext(ctx, "SELECT name FROM sqlite_master WHERE type='table' AND name='proxy_request_logs'").Scan(&tableName); err != nil {
		return nil
	}

	var watermark int64
	if state != nil {
		watermark = state.GetOffset(dbPath)
	}

	op := ">"
	if watermark > 0 {
		op = ">="
	}
	q := fmt.Sprintf(`SELECT request_id, COALESCE(model, ''), COALESCE(input_tokens, 0), COALESCE(output_tokens, 0),
		COALESCE(cache_read_tokens, 0), COALESCE(cache_creation_tokens, 0),
		COALESCE(total_cost_usd, '0'), COALESCE(session_id, ''), COALESCE(created_at, 0)
		FROM proxy_request_logs
		WHERE created_at %s ? AND (input_tokens > 0 OR output_tokens > 0 OR cache_read_tokens > 0 OR cache_creation_tokens > 0)
		ORDER BY created_at ASC`, op)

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
		if watermark > 0 && createdAt == watermark && prevSeen.ts == watermark {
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
		if costVal, err := strconv.ParseFloat(strings.TrimSpace(costStr), 64); err == nil && costVal > 0 {
			c := costVal
			rec.CostUSD = &c
		}
		out = append(out, rec)
	}

	if rows.Err() == nil && ctx.Err() == nil {
		if maxCreatedAt > 0 && len(atMaxIDs) > 0 {
			a.mu.Lock()
			if a.dbSeen == nil {
				a.dbSeen = make(map[string]sqliteWatermarkSeen)
			}
			a.dbSeen[dbPath] = sqliteWatermarkSeen{ts: maxCreatedAt, ids: atMaxIDs}
			a.mu.Unlock()
		}
		if state != nil && maxCreatedAt > watermark {
			state.SetOffset(dbPath, maxCreatedAt)
		}
	}
	return out
}
