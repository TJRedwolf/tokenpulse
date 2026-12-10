package adapters

import (
	"context"
	"database/sql"
	"encoding/json"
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
	if err := db.QueryRowContext(ctx, "SELECT name FROM sqlite_master WHERE type='table' AND name='t_ui_messages'").Scan(&tableName); err != nil {
		return nil
	}

	rows, err := db.QueryContext(ctx,
		`SELECT COALESCE(message_id, ''), COALESCE(conversation_id, ''), COALESCE(create_time, 0), CAST(content AS TEXT)
		FROM t_ui_messages
		WHERE COALESCE(create_time, 0) >= ?
		ORDER BY COALESCE(create_time, 0) ASC, message_id ASC`,
		watermark,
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
		var msgID, convID, contentRaw string
		var createdAt int64
		if err := rows.Scan(&msgID, &convID, &createdAt, &contentRaw); err != nil {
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
		if createdAt == maxCreated {
			atMaxIDs[msgID] = struct{}{}
		}

		// Parse strictly metadata/tokenUsage; ignore prompt/response text.
		var msgObj struct {
			ResponseID string `json:"responseId"`
			Model      string `json:"actualUseModelName"`
			Usage      *struct {
				Prompt      int64  `json:"prompt_tokens"`
				Completion  int64  `json:"completion_tokens"`
				CacheRead   *int64 `json:"cache_read_tokens"`
				CacheReadC  *int64 `json:"cacheReadTokens"`
				CacheWrite  *int64 `json:"cache_write_tokens"`
				CacheWriteC *int64 `json:"cacheWriteTokens"`
				Details     *struct {
					Cached int64 `json:"cached_tokens"`
				} `json:"prompt_tokens_details"`
			} `json:"tokenUsage"`
		}
		if json.Unmarshal([]byte(contentRaw), &msgObj) != nil || msgObj.Usage == nil {
			continue
		}
		respID := strings.TrimSpace(msgObj.ResponseID)
		if respID != "" {
			if _, dup := seenResp[respID]; dup {
				continue
			}
			seenResp[respID] = struct{}{}
		}

		u := msgObj.Usage
		var crTok, cwTok, inTok int64
		if u.CacheRead != nil {
			crTok = maxInt64Zero(*u.CacheRead)
			inTok = maxInt64Zero(u.Prompt)
		} else if u.CacheReadC != nil {
			crTok = maxInt64Zero(*u.CacheReadC)
			inTok = maxInt64Zero(u.Prompt)
		} else if u.Details != nil && u.Details.Cached > 0 {
			crTok = maxInt64Zero(u.Details.Cached)
			inTok = subtractCacheRead(u.Prompt, crTok)
		} else {
			inTok = maxInt64Zero(u.Prompt)
		}
		if u.CacheWrite != nil {
			cwTok = maxInt64Zero(*u.CacheWrite)
		} else if u.CacheWriteC != nil {
			cwTok = maxInt64Zero(*u.CacheWriteC)
		}

		model := firstNonEmpty(msgObj.Model, "catpaw")
		sessionID := firstNonEmpty(convID, msgID)
		dedupMsgID := firstNonEmpty(respID, msgID, fmt.Sprintf("ts-%d", createdAt))
		ts := parseTimestamp(createdAt)
		if ts.IsZero() {
			ts = time.Now().UTC()
		}
		if rec, ok := buildRecord(deviceID, protocol.ToolCatPaw, model, sessionID, dedupMsgID, "", inTok, maxInt64Zero(u.Completion), crTok, cwTok, ts); ok {
			out = append(out, rec)
		}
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
