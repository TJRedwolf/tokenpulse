package adapters

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	_ "modernc.org/sqlite"
)

// DimAdapter is a read-only adapter for Dim alpha (dimcode-alpha) SQLite database (~/.dimcode-alpha/rust/dimcode.sqlite).
type DimAdapter struct {
	mu     sync.Mutex
	dbSigs map[string]sqliteSigCacheEntry
}

func (a *DimAdapter) Name() string {
	return protocol.ToolDim
}

func dimDefaultRoots() []string {
	if v := strings.TrimSpace(os.Getenv("DIMCODE_HOME")); v != "" {
		return []string{filepath.Join(expandHome(v), "rust"), "~/.dimcode-alpha/rust"}
	}
	return []string{"~/.dimcode-alpha/rust"}
}

func isDimDBFile(_ string, d fs.DirEntry) bool {
	return !d.IsDir() && strings.EqualFold(d.Name(), "dimcode.sqlite")
}

func (a *DimAdapter) Detect(roots []string) DetectResult {
	return detectWithRoots(a.Name(), roots, dimDefaultRoots(), isDimDBFile)
}

func (a *DimAdapter) Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error) {
	resolved := resolveRoots(roots, dimDefaultRoots())
	files, _, err := collectMatchingFiles(resolved, isDimDBFile)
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
		records = append(records, a.collectDimDB(ctx, dbPath, deviceID, state)...)
	}

	if ctx.Err() == nil {
		a.mu.Lock()
		for p := range a.dbSigs {
			if _, ok := activeDBs[p]; !ok {
				delete(a.dbSigs, p)
			}
		}
		a.mu.Unlock()
	}

	return records, nil
}

func (a *DimAdapter) collectDimDB(ctx context.Context, dbPath, deviceID string, state OffsetStore) []protocol.UsageRecordDTO {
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
	if err := db.QueryRowContext(ctx, "SELECT name FROM sqlite_master WHERE type='table' AND name='timeline_events'").Scan(&tableName); err != nil {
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

	scanFrom := func(wm int64) ([]protocol.UsageRecordDTO, int64, int, bool) {
		rows, qErr := db.QueryContext(ctx,
			`SELECT rowid, COALESCE(branch_id, ''), CAST(body AS TEXT)
			FROM timeline_events
			WHERE kind = 'model/usage' AND rowid > ? AND length(body) <= ?
			ORDER BY rowid ASC`,
			wm, maxSQLiteRowTextBytes,
		)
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
			var rowID int64
			var branchID, bodyRaw string
			if err := rows.Scan(&rowID, &branchID, &bodyRaw); err != nil {
				continue
			}
			rowCount++
			if rowID > maxRowID {
				maxRowID = rowID
			}

			var envelope struct {
				Record *struct {
					Event *dimUsageEvent `json:"event"`
				} `json:"record"`
				Records []struct {
					Event *dimUsageEvent `json:"event"`
				} `json:"records"`
			}
			if json.Unmarshal([]byte(bodyRaw), &envelope) != nil {
				continue
			}

			var events []*dimUsageEvent
			if envelope.Record != nil && envelope.Record.Event != nil {
				events = append(events, envelope.Record.Event)
			}
			for _, r := range envelope.Records {
				if r.Event != nil {
					events = append(events, r.Event)
				}
			}

			for idx, ev := range events {
				if ev.Data == nil || ev.Data.Usage == nil {
					continue
				}
				u := ev.Data.Usage
				crTok := firstPositiveInt64(u.CacheReadTokens, u.CachedTokens)
				cwTok := u.CacheWriteTokens
				inTok := subtractCacheRead(firstPositiveInt64(u.PromptTokens, u.InputTokens), satAddTokens(crTok, cwTok))
				outTok := firstPositiveInt64(u.CompletionTokens, u.OutputTokens)
				model := firstNonEmpty(ev.Data.Model, "dim")
				sessionID := firstNonEmpty(branchID, "dim")
				msgID := firstNonEmpty(ev.Data.RequestID, ev.ID, fmt.Sprintf("row-%d-%d", rowID, idx))
				ts := firstValidTime(ev.CreatedAt, ev.CreatedAtAlt)
				if rec, ok := buildRecord(deviceID, protocol.ToolDim, model, sessionID, msgID, "", inTok, outTok, crTok, cwTok, ts); ok {
					recs = append(recs, rec)
				}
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
		if err := db.QueryRowContext(ctx, "SELECT COALESCE(MAX(rowid), 0) FROM timeline_events").Scan(&dbMaxRowID); err == nil && dbMaxRowID < watermark {
			watermark = 0
			if state != nil {
				state.SetOffset(dbPath, 0)
			}
			out, maxRowID, _, ok = scanFrom(0)
		}
	}

	if len(out) > 0 {
		claimTrackedFile(state, dbPath)
	}

	if ok && ctx.Err() == nil {
		if hasSig {
			a.mu.Lock()
			if a.dbSigs == nil {
				a.dbSigs = make(map[string]sqliteSigCacheEntry)
			}
			a.dbSigs[dbPath] = sqliteSigCacheEntry{sig: sig, watermark: maxRowID}
			a.mu.Unlock()
		}
		if state != nil && maxRowID > watermark {
			state.SetOffset(dbPath, maxRowID)
		}
	}
	return out
}

type dimUsageEvent struct {
	ID           string `json:"id"`
	CreatedAt    any    `json:"create_at"`
	CreatedAtAlt any    `json:"created_at"`
	Data         *struct {
		RequestID string `json:"request_id"`
		Model     string `json:"model"`
		Usage     *struct {
			PromptTokens     int64 `json:"promptTokens"`
			InputTokens      int64 `json:"inputTokens"`
			CompletionTokens int64 `json:"completionTokens"`
			OutputTokens     int64 `json:"outputTokens"`
			CachedTokens     int64 `json:"cachedTokens"`
			CacheReadTokens  int64 `json:"cacheReadTokens"`
			CacheWriteTokens int64 `json:"cacheWriteTokens"`
		} `json:"usage"`
	} `json:"data"`
}
