package adapters

import (
	"context"
	"database/sql"
	"encoding/json"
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

// HermesAdapter is a read-only adapter for Hermes Agent (~/.hermes/cron/usage_audit.jsonl and ~/.hermes/state.db).
type HermesAdapter struct {
	mu   sync.Mutex
	seen map[string]int64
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

	for _, path := range files {
		if ctx.Err() != nil {
			break
		}
		base := strings.ToLower(filepath.Base(path))
		switch base {
		case "usage_audit.jsonl":
			_ = scanJSONLIncremental(ctx, path, state, func(line []byte, lineOffset int64) error {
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
			dbRecs := a.collectHermesStateDB(ctx, path, deviceID, state)
			records = append(records, dbRecs...)
		}
	}

	return records, nil
}

func (a *HermesAdapter) collectHermesStateDB(ctx context.Context, dbPath, deviceID string, state OffsetStore) []protocol.UsageRecordDTO {
	var sig int64
	if info, statErr := os.Stat(dbPath); statErr == nil {
		sig = info.ModTime().UnixNano() ^ info.Size()
		if walInfo, walErr := os.Stat(dbPath + "-wal"); walErr == nil {
			sig ^= walInfo.ModTime().UnixNano() ^ walInfo.Size()
		}
		if sig == 0 {
			sig = info.Size() + 1
		}
		if state != nil && state.GetOffset(dbPath) == sig {
			return nil
		}
	}

	dsn := sqliteReadOnlyDSN(dbPath)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil
	}
	defer db.Close()

	// Check if sessions table exists and inspect available token columns safely.
	var tableName string
	if err := db.QueryRowContext(ctx, "SELECT name FROM sqlite_master WHERE type='table' AND name='sessions'").Scan(&tableName); err != nil {
		return nil
	}

	cols := make(map[string]bool)
	rows, err := db.QueryContext(ctx, "PRAGMA table_info(sessions)")
	if err != nil {
		return nil
	}
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err == nil {
			cols[strings.ToLower(name)] = true
		}
	}
	_ = rows.Close()

	if !cols["id"] || !cols["model"] || !cols["input_tokens"] || !cols["output_tokens"] {
		return nil
	}

	crExpr := "0"
	if cols["cache_read_tokens"] {
		crExpr = "COALESCE(cache_read_tokens, 0)"
	}
	cwExpr := "0"
	if cols["cache_write_tokens"] {
		cwExpr = "COALESCE(cache_write_tokens, 0)"
	}
	tsExpr := "0"
	if cols["ended_at"] {
		tsExpr = "COALESCE(ended_at, started_at, 0)"
	} else if cols["started_at"] {
		tsExpr = "COALESCE(started_at, 0)"
	}

	q := fmt.Sprintf(`SELECT id, COALESCE(model, ''), COALESCE(input_tokens, 0), COALESCE(output_tokens, 0), %s, %s, %s FROM sessions WHERE COALESCE(input_tokens, 0) > 0 OR COALESCE(output_tokens, 0) > 0`, crExpr, cwExpr, tsExpr)
	sRows, err := db.QueryContext(ctx, q)
	if err != nil {
		return nil
	}
	defer sRows.Close()

	var out []protocol.UsageRecordDTO
	for sRows.Next() {
		var id, model string
		var inTok, outTok, crTok, cwTok int64
		var tsRaw any
		if err := sRows.Scan(&id, &model, &inTok, &outTok, &crTok, &cwTok, &tsRaw); err != nil {
			continue
		}
		if strings.TrimSpace(model) == "" {
			continue
		}
		totalTok := inTok + outTok + crTok + cwTok
		key := dbPath + "|" + id
		a.mu.Lock()
		prevTok, seenBefore := a.seen[key]
		a.mu.Unlock()
		if seenBefore && prevTok == totalTok {
			continue
		}
		ts := parseTimestamp(tsRaw)
		if ts.IsZero() {
			ts = time.Now().UTC()
		}
		if rec, ok := buildRecord(deviceID, protocol.ToolHermes, model, id, id, "", inTok, outTok, crTok, cwTok, ts); ok {
			out = append(out, rec)
			a.mu.Lock()
			if a.seen == nil {
				a.seen = make(map[string]int64)
			}
			a.seen[key] = totalTok
			a.mu.Unlock()
		}
	}
	if state != nil && sig != 0 && sRows.Err() == nil && ctx.Err() == nil {
		state.SetOffset(dbPath, sig)
	}
	return out
}
