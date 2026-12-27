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

// CatPawAdapter is a read-only adapter for CatPawAI SQLite cache (~/.sankuai/CatPawAI/sqliteDB/globalCache.sqlite).
type CatPawAdapter struct {
	mu     sync.Mutex
	dbSeen map[string]sqliteWatermarkSeen
	dbSigs map[string]sqliteSigCacheEntry
}

func (a *CatPawAdapter) Name() string {
	return protocol.ToolCatPaw
}

func catpawDefaultRoots() []string {
	return []string{"~/.sankuai/CatPawAI/sqliteDB"}
}

func isCatPawDBFile(_ string, d fs.DirEntry) bool {
	return !d.IsDir() && strings.EqualFold(d.Name(), "globalcache.sqlite")
}

func (a *CatPawAdapter) Detect(roots []string) DetectResult {
	return detectWithRoots(a.Name(), roots, catpawDefaultRoots(), isCatPawDBFile)
}

func (a *CatPawAdapter) Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error) {
	resolved := resolveRoots(roots, catpawDefaultRoots())
	files, _, err := collectMatchingFiles(resolved, isCatPawDBFile)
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
		records = append(records, a.collectCatPawDB(ctx, dbPath, deviceID, state)...)
	}

	if ctx.Err() == nil {
		a.mu.Lock()
		for p := range a.dbSeen {
			if _, ok := activeDBs[p]; !ok {
				delete(a.dbSeen, p)
			}
		}
		for p := range a.dbSigs {
			if _, ok := activeDBs[p]; !ok {
				delete(a.dbSigs, p)
			}
		}
		a.mu.Unlock()
	}

	return records, nil
}

func (a *CatPawAdapter) collectCatPawDB(ctx context.Context, dbPath, deviceID string, state OffsetStore) []protocol.UsageRecordDTO {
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
	if err := db.QueryRowContext(ctx, "SELECT name FROM sqlite_master WHERE type='table' AND name='t_ui_messages'").Scan(&tableName); err != nil {
		if errors.Is(err, sql.ErrNoRows) && hasSig && ctx.Err() == nil {
			a.mu.Lock()
			if a.dbSigs == nil {
				a.dbSigs = make(map[string]sqliteSigCacheEntry)
			}
			a.dbSigs[dbPath] = sqliteSigCacheEntry{sig: sig, watermark: watermark}
			a.mu.Unlock()
		}
		return nil
	}

	whereClause := " WHERE length(content) <= ?"
	args := []any{maxSQLiteRowTextBytes}
	if watermark > 0 {
		whereClause = " WHERE create_time >= ? AND length(content) <= ?"
		args = []any{watermark, maxSQLiteRowTextBytes}
	}
	rows, err := db.QueryContext(ctx,
		`WITH messages AS (
			SELECT COALESCE(message_id, '') AS id, COALESCE(conversation_id, '') AS conversation,
			       COALESCE(create_time, 0) AS created,
			       CASE WHEN json_valid(CAST(content AS TEXT)) THEN CAST(content AS TEXT) ELSE '{}' END AS data
			FROM t_ui_messages`+whereClause+`
		)
		SELECT id, conversation, created, COALESCE(json_extract(data, '$.responseId'), ''),
		       COALESCE(json_extract(data, '$.actualUseModelName'), ''),
		       COALESCE(json_extract(data, '$.tokenUsage.prompt_tokens'), 0),
		       COALESCE(json_extract(data, '$.tokenUsage.completion_tokens'), 0),
		       COALESCE(json_extract(data, '$.tokenUsage.cache_read_tokens'), json_extract(data, '$.tokenUsage.cacheReadTokens')),
		       COALESCE(json_extract(data, '$.tokenUsage.cache_write_tokens'), json_extract(data, '$.tokenUsage.cacheWriteTokens'), 0),
		       COALESCE(json_extract(data, '$.tokenUsage.prompt_tokens_details.cached_tokens'), 0)
		FROM messages WHERE json_type(data, '$.tokenUsage') = 'object'
		ORDER BY created ASC, id ASC`,
		args...,
	)
	if err != nil {
		return nil
	}
	defer rows.Close()

	a.mu.Lock()
	prevSeen := a.dbSeen[dbPath]
	a.mu.Unlock()

	atMaxIDs := make(map[string]struct{})
	if prevSeen.ts == watermark && len(prevSeen.ids) > 0 {
		for k := range prevSeen.ids {
			atMaxIDs[k] = struct{}{}
		}
	}

	var out []protocol.UsageRecordDTO
	maxCreated := watermark
	seenResp := make(map[string]struct{})

	for rows.Next() {
		if ctx.Err() != nil {
			break
		}
		var msgID, convID, respID, model string
		var createdAt, input, output, cacheWrite, cached int64
		var cacheRead sql.NullInt64
		if err := rows.Scan(&msgID, &convID, &createdAt, &respID, &model, &input, &output, &cacheRead, &cacheWrite, &cached); err != nil {
			continue
		}
		if createdAt == watermark && prevSeen.ts == watermark && len(prevSeen.ids) > 0 {
			if _, seen := prevSeen.ids[msgID]; seen {
				continue
			}
		}
		if createdAt > maxCreated {
			maxCreated = createdAt
			atMaxIDs = make(map[string]struct{})
		}
		if createdAt == maxCreated && len(atMaxIDs) < maxDBSeenAtMaxIDs {
			atMaxIDs[msgID] = struct{}{}
		}

		respID = strings.TrimSpace(respID)
		if respID != "" {
			if _, dup := seenResp[respID]; dup {
				continue
			}
			seenResp[respID] = struct{}{}
		}

		crTok := maxInt64Zero(cacheRead.Int64)
		if !cacheRead.Valid || (crTok == 0 && cached > 0) {
			crTok = maxInt64Zero(cached)
			input = subtractCacheRead(input, crTok)
		}
		model = firstNonEmpty(model, "catpaw")
		sessionID := firstNonEmpty(convID, msgID)
		dedupMsgID := firstNonEmpty(respID, msgID, fmt.Sprintf("ts-%d", createdAt))
		ts := parseTimestamp(createdAt)
		if ts.IsZero() {
			ts = time.Now().UTC()
		}
		if rec, ok := buildRecord(deviceID, protocol.ToolCatPaw, model, sessionID, dedupMsgID, "", input, output, crTok, cacheWrite, ts); ok {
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
			a.dbSeen[dbPath] = sqliteWatermarkSeen{ts: maxCreated, ids: atMaxIDs}
		}
		if hasSig {
			if a.dbSigs == nil {
				a.dbSigs = make(map[string]sqliteSigCacheEntry)
			}
			a.dbSigs[dbPath] = sqliteSigCacheEntry{sig: sig, watermark: maxCreated}
		}
		a.mu.Unlock()
		if state != nil && maxCreated > watermark {
			state.SetOffset(dbPath, maxCreated)
		}
	}
	return out
}
