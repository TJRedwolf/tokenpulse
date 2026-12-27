package adapters

import (
	"bytes"
	"context"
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

// QoderAdapter is a read-only adapter for Qoder sessions JSONL and desktop SQLite database.
type QoderAdapter struct {
	mu     sync.Mutex
	dbSeen map[string]sqliteWatermarkSeen
	dbSigs map[string]sqliteSigCacheEntry
}

func (a *QoderAdapter) Name() string {
	return protocol.ToolQoder
}

func qoderDefaultRoots() []string {
	var roots []string
	if v := strings.TrimSpace(os.Getenv("QODER_CONFIG_DIR")); v != "" {
		roots = append(roots, filepath.Join(expandHome(v), "logs", "sessions"), filepath.Join(expandHome(v), "projects"))
	}
	if v := strings.TrimSpace(os.Getenv("QODERCN_CONFIG_DIR")); v != "" {
		roots = append(roots, filepath.Join(expandHome(v), "logs", "sessions"), filepath.Join(expandHome(v), "projects"))
	}
	roots = append(roots,
		"~/.qoder/logs/sessions",
		"~/.qoder/projects",
		"~/.qoder-cn/logs/sessions",
		"~/.qoder-cn/projects",
	)
	if localAppData := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); localAppData != "" {
		roots = append(roots,
			filepath.Join(localAppData, ".qoder", "logs", "sessions"),
			filepath.Join(localAppData, ".qoder", "projects"),
			filepath.Join(localAppData, ".qoder-cn", "logs", "sessions"),
			filepath.Join(localAppData, ".qoder-cn", "projects"),
		)
	}
	if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
		roots = append(roots,
			filepath.Join(appData, "Qoder", "logs", "sessions"),
			filepath.Join(appData, "Qoder", "projects"),
		)
	}
	roots = append(roots, ideAppGlobalStorageFile([]string{"Qoder"})...)
	return roots
}

func isQoderFile(path string, d fs.DirEntry) bool {
	if d.IsDir() {
		return false
	}
	lower := strings.ToLower(d.Name())
	if strings.HasSuffix(lower, ".jsonl") {
		if strings.EqualFold(filepath.Base(filepath.Dir(path)), "segments") {
			return true
		}
		slash := filepath.ToSlash(strings.ToLower(path))
		return strings.Contains(slash, "/projects/")
	}
	return strings.HasSuffix(lower, ".db") || strings.HasSuffix(lower, ".sqlite")
}

func (a *QoderAdapter) Detect(roots []string) DetectResult {
	return detectWithRoots(a.Name(), roots, qoderDefaultRoots(), isQoderFile)
}

func (a *QoderAdapter) Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error) {
	resolved := resolveRoots(roots, qoderDefaultRoots())
	files, _, err := collectMatchingFiles(resolved, isQoderFile)
	if err != nil {
		return nil, err
	}

	deviceID := deviceIDFromStore(state)
	var records []protocol.UsageRecordDTO
	activeDBs := make(map[string]struct{})

	for _, path := range files {
		if ctx.Err() != nil {
			break
		}
		lower := strings.ToLower(path)
		if strings.HasSuffix(lower, ".jsonl") {
			if strings.EqualFold(filepath.Base(filepath.Dir(path)), "segments") {
				records = append(records, collectQoderSegmentJSONL(ctx, path, deviceID, state)...)
			} else {
				if recs, err := collectClaudeStyleJSONLFile(ctx, path, deviceID, protocol.ToolQoder, state); err == nil {
					for i := range recs {
						if recs[i].CacheReadTokens > 0 {
							if recs[i].InputTokens >= recs[i].CacheReadTokens {
								recs[i].InputTokens -= recs[i].CacheReadTokens
							} else {
								recs[i].InputTokens = 0
							}
						}
					}
					records = append(records, recs...)
				}
			}
			continue
		}
		activeDBs[path] = struct{}{}
		records = append(records, a.collectQoderDB(ctx, path, deviceID, state)...)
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

func collectQoderSegmentJSONL(ctx context.Context, path, deviceID string, state OffsetStore) []protocol.UsageRecordDTO {
	var out []protocol.UsageRecordDTO
	sessionID := filepath.Base(filepath.Dir(filepath.Dir(path)))
	if sessionID == "" || sessionID == "." {
		sessionID = filepathBaseNoExt(path)
	}

	_ = scanJSONLIncrementalFiltered(ctx, path, state, &out, func(line []byte) bool {
		return bytes.Contains(line, []byte(`"model.response.completed"`))
	}, func(line []byte, lineOffset int64) error {
		var entry struct {
			Type string `json:"type"`
			TS   any    `json:"ts"`
			Data *struct {
				Model                    string `json:"model"`
				InputTokens              int64  `json:"input_tokens"`
				OutputTokens             int64  `json:"output_tokens"`
				CacheReadInputTokens     int64  `json:"cache_read_input_tokens"`
				CacheReadTokens          int64  `json:"cache_read_tokens"`
				CacheCreationInputTokens int64  `json:"cache_creation_input_tokens"`
				CacheWriteInputTokens    int64  `json:"cache_write_input_tokens"`
				CacheWriteTokens         int64  `json:"cache_write_tokens"`
				ThinkingTokens           int64  `json:"thinking_tokens"`
				ReasoningTokens          int64  `json:"reasoning_tokens"`
				ReasoningOutputTokens    int64  `json:"reasoning_output_tokens"`
			} `json:"data"`
		}
		if err := json.Unmarshal(line, &entry); err != nil {
			return nil
		}
		if entry.Type != "model.response.completed" || entry.Data == nil {
			return nil
		}
		d := entry.Data
		model := strings.TrimSpace(d.Model)
		if model == "" {
			model = "qoder-auto"
		}
		crTok := firstPositiveInt64(d.CacheReadInputTokens, d.CacheReadTokens)
		cwTok := firstPositiveInt64(d.CacheCreationInputTokens, d.CacheWriteInputTokens, d.CacheWriteTokens)
		outTok := outputOrReasoning(d.OutputTokens, firstPositiveInt64(d.ThinkingTokens, d.ReasoningTokens, d.ReasoningOutputTokens))

		if rec, ok := buildRecord(deviceID, protocol.ToolQoder, model, sessionID, fmt.Sprintf("off-%d", lineOffset), "", d.InputTokens, outTok, crTok, cwTok, parseTimestamp(entry.TS)); ok {
			out = append(out, rec)
		}
		return nil
	})
	return out
}

func (a *QoderAdapter) collectQoderDB(ctx context.Context, dbPath, deviceID string, state OffsetStore) []protocol.UsageRecordDTO {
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

	var msgTable string
	if err := db.QueryRowContext(ctx, "SELECT name FROM sqlite_master WHERE type='table' AND name='chat_message'").Scan(&msgTable); err != nil {
		return nil
	}

	var recTable string
	hasChatRecord := db.QueryRowContext(ctx, "SELECT name FROM sqlite_master WHERE type='table' AND name='chat_record'").Scan(&recTable) == nil

	msgCols := sqliteTableColumns(ctx, db, "chat_message")
	wmCol := "m.gmt_create"
	wmExpr := "COALESCE(m.gmt_create, 0)"
	switch {
	case msgCols["gmt_modified"]:
		wmCol = "m.gmt_modified"
		wmExpr = "COALESCE(m.gmt_modified, m.gmt_create, 0)"
	case msgCols["gmt_updated"]:
		wmCol = "m.gmt_updated"
		wmExpr = "COALESCE(m.gmt_updated, m.gmt_create, 0)"
	case msgCols["updated_at"]:
		wmCol = "m.updated_at"
		wmExpr = "COALESCE(m.updated_at, m.gmt_create, 0)"
	}

	wmWhere := ""
	wmOrder := wmExpr + " ASC, m.id ASC"
	var args []any
	args = append(args, maxSQLiteRowTextBytes)
	if watermark > 0 {
		if wmCol != "m.gmt_create" {
			wmWhere = fmt.Sprintf(" AND (%s >= ? OR (%s IS NULL AND m.gmt_create >= ?))", wmCol, wmCol)
			args = append(args, watermark, watermark)
		} else {
			wmWhere = " AND m.gmt_create >= ?"
			args = append(args, watermark)
		}
	}
	q := fmt.Sprintf(`SELECT m.id, COALESCE(m.session_id, ''), %s, COALESCE(m.token_info, ''), ''
		FROM chat_message m
		WHERE m.role = 'assistant' AND length(COALESCE(m.token_info, '')) > 2 AND length(COALESCE(m.token_info, '')) <= ?%s
		ORDER BY %s`, wmExpr, wmWhere, wmOrder)
	if hasChatRecord {
		args = append([]any{maxSQLiteRowTextBytes}, args...)
		q = fmt.Sprintf(`SELECT m.id, COALESCE(m.session_id, ''), %s, COALESCE(m.token_info, ''),
			CASE WHEN length(COALESCE(r.extra, '')) <= ? THEN COALESCE(r.extra, '') ELSE '' END
			FROM chat_message m
			LEFT JOIN chat_record r ON m.request_id = r.request_id
			WHERE m.role = 'assistant' AND length(COALESCE(m.token_info, '')) > 2 AND length(COALESCE(m.token_info, '')) <= ?%s
			ORDER BY %s`, wmExpr, wmWhere, wmOrder)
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
	maxCreated := watermark

	for rows.Next() {
		if ctx.Err() != nil {
			break
		}
		var id, sessionID, tokenInfoRaw, extraRaw string
		var gmtCreate int64
		if err := rows.Scan(&id, &sessionID, &gmtCreate, &tokenInfoRaw, &extraRaw); err != nil {
			continue
		}
		if gmtCreate == watermark && prevSeen.ts == watermark && len(prevSeen.ids) > 0 {
			if _, seen := prevSeen.ids[id]; seen {
				continue
			}
		}

		var ti struct {
			PromptTokens     int64 `json:"prompt_tokens"`
			CompletionTokens int64 `json:"completion_tokens"`
			CachedTokens     int64 `json:"cached_tokens"`
		}
		if json.Unmarshal([]byte(tokenInfoRaw), &ti) != nil {
			continue
		}
		crTok := maxInt64Zero(ti.CachedTokens)
		inTok := subtractCacheRead(ti.PromptTokens, crTok)
		outTok := maxInt64Zero(ti.CompletionTokens)
		if inTok == 0 && outTok == 0 && crTok == 0 {
			continue
		}

		model := "qoder-auto"
		if extraRaw != "" {
			var ex struct {
				ModelConfig *struct {
					Key string `json:"key"`
				} `json:"modelConfig"`
			}
			if json.Unmarshal([]byte(extraRaw), &ex) == nil && ex.ModelConfig != nil && strings.TrimSpace(ex.ModelConfig.Key) != "" {
				model = strings.TrimSpace(ex.ModelConfig.Key)
			}
		}
		if sessionID == "" {
			sessionID = id
		}
		ts := parseTimestamp(gmtCreate)
		if ts.IsZero() {
			ts = time.Now().UTC()
		}
		if rec, ok := buildRecord(deviceID, protocol.ToolQoder, model, sessionID, id, "", inTok, outTok, crTok, 0, ts); ok {
			if gmtCreate > maxCreated {
				maxCreated = gmtCreate
				atMaxIDs = make(map[string]struct{})
			}
			if gmtCreate == maxCreated && len(atMaxIDs) < maxDBSeenAtMaxIDs {
				atMaxIDs[id] = struct{}{}
			}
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
