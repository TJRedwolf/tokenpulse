package adapters

import (
	"bytes"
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
	"time"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	_ "modernc.org/sqlite"
)

// DevinAdapter is a read-only adapter for Devin CLI sessions.db and sessions/*/log.jsonl.
type DevinAdapter struct {
	mu     sync.Mutex
	dbSigs map[string]sqliteSigCacheEntry
}

func (a *DevinAdapter) Name() string {
	return protocol.ToolDevin
}

func devinDefaultRoots() []string {
	var roots []string
	if v := strings.TrimSpace(os.Getenv("DEVIN_SESSIONS_DIR")); v != "" {
		roots = append(roots, filepath.Join(expandHome(v), "cli"))
	}
	roots = append(roots, xdgDataDir(filepath.Join("devin", "cli")))
	if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
		roots = append(roots, filepath.Join(appData, "devin", "cli"))
	}
	return roots
}

func isDevinFile(_ string, d fs.DirEntry) bool {
	if d.IsDir() {
		return false
	}
	lower := strings.ToLower(d.Name())
	return lower == "sessions.db" || lower == "log.jsonl"
}

func (a *DevinAdapter) Detect(roots []string) DetectResult {
	return detectWithRoots(a.Name(), roots, devinDefaultRoots(), isDevinFile)
}

func (a *DevinAdapter) Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error) {
	resolved := resolveRoots(roots, devinDefaultRoots())
	files, _, err := collectMatchingFiles(resolved, isDevinFile)
	if err != nil {
		return nil, err
	}

	deviceID := deviceIDFromStore(state)
	var records []protocol.UsageRecordDTO
	activeDBs := make(map[string]struct{})
	seenReq := make(map[string]struct{})

	for _, path := range files {
		if ctx.Err() != nil {
			break
		}
		if strings.EqualFold(filepath.Base(path), "sessions.db") {
			activeDBs[path] = struct{}{}
			for _, rec := range a.collectDevinSQLite(ctx, path, deviceID, state, seenReq) {
				records = append(records, rec)
			}
			continue
		}
		sessionID := filepath.Base(filepath.Dir(path))
		_ = scanJSONLIncrementalFiltered(ctx, path, state, &records, func(line []byte) bool {
			return bytes.Contains(line, []byte(`"metrics"`))
		}, func(line []byte, lineOffset int64) error {
			var wrapper struct {
				Kind string `json:"kind"`
				Node *struct {
					Message json.RawMessage `json:"message"`
				} `json:"node"`
			}
			rawMsg := line
			if json.Unmarshal(line, &wrapper) == nil && wrapper.Node != nil && len(wrapper.Node.Message) > 0 {
				rawMsg = wrapper.Node.Message
			}
			if rec, ok := parseDevinChatMessage(deviceID, sessionID, fmt.Sprintf("off-%d", lineOffset), rawMsg, seenReq); ok {
				records = append(records, rec)
			}
			return nil
		})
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

func (a *DevinAdapter) collectDevinSQLite(ctx context.Context, dbPath, deviceID string, state OffsetStore, seenReq map[string]struct{}) []protocol.UsageRecordDTO {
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
	if err := db.QueryRowContext(ctx, "SELECT name FROM sqlite_master WHERE type='table' AND name='message_nodes'").Scan(&tableName); err != nil {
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

	const devinNodesQuery = `WITH nodes AS (
			SELECT rowid, COALESCE(session_id, '') AS session_id, CAST(chat_message AS TEXT) AS raw
			FROM message_nodes WHERE rowid > ? AND length(chat_message) <= ?
		)
		SELECT rowid, session_id,
			COALESCE(CASE WHEN json_valid(raw) THEN CAST(json_extract(raw, '$.message_id') AS TEXT) END, ''),
			COALESCE(CASE WHEN json_valid(raw) THEN CAST(json_extract(raw, '$.role') AS TEXT) END, ''),
			COALESCE(CASE WHEN json_valid(raw) THEN CAST(json_extract(raw, '$.metadata.request_id') AS TEXT) END, ''),
			COALESCE(CASE WHEN json_valid(raw) THEN CAST(json_extract(raw, '$.metadata.generation_model') AS TEXT) END, ''),
			COALESCE(CASE WHEN json_valid(raw) THEN CAST(json_extract(raw, '$.metadata.created_at') AS TEXT) END, ''),
			COALESCE(CASE WHEN json_valid(raw) THEN CAST(json_extract(raw, '$.metadata.metrics.input_tokens') AS INTEGER) END, 0),
			COALESCE(CASE WHEN json_valid(raw) THEN CAST(json_extract(raw, '$.metadata.metrics.output_tokens') AS INTEGER) END, 0),
			COALESCE(CASE WHEN json_valid(raw) THEN CAST(json_extract(raw, '$.metadata.metrics.cache_read_tokens') AS INTEGER) END, 0),
			COALESCE(CASE WHEN json_valid(raw) THEN CAST(json_extract(raw, '$.metadata.metrics.cache_creation_tokens') AS INTEGER) END, 0),
			CASE WHEN json_valid(raw) THEN CASE WHEN json_type(raw, '$.metadata.metrics') = 'object' THEN 1 ELSE 0 END ELSE 0 END
		FROM nodes ORDER BY rowid ASC`

	scanFrom := func(wm int64) ([]protocol.UsageRecordDTO, int64, int, bool) {
		rows, qErr := db.QueryContext(ctx, devinNodesQuery, wm, maxSQLiteRowTextBytes)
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
			var rowID, input, output, cacheRead, cacheWrite int64
			var hasMetrics int
			var sessionID, msgID, role, reqID, model, createdAt string
			if err := rows.Scan(&rowID, &sessionID, &msgID, &role, &reqID, &model, &createdAt, &input, &output, &cacheRead, &cacheWrite, &hasMetrics); err != nil {
				continue
			}
			rowCount++
			if rowID > maxRowID {
				maxRowID = rowID
			}
			if hasMetrics == 0 || (role != "" && role != "assistant") {
				continue
			}
			reqID = strings.TrimSpace(reqID)
			if reqID != "" {
				if _, dup := seenReq[reqID]; dup {
					continue
				}
				seenReq[reqID] = struct{}{}
			}
			dedupID := firstNonEmpty(reqID, strings.TrimSpace(msgID), fmt.Sprintf("row-%d", rowID))
			modelName := firstNonEmpty(strings.TrimSpace(model), "devin")
			ts := parseTimestamp(createdAt)
			if ts.IsZero() {
				ts = time.Now().UTC()
			}
			if rec, ok := buildRecord(deviceID, protocol.ToolDevin, modelName, sessionID, dedupID, "", input, output, cacheRead, cacheWrite, ts); ok {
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
		if err := db.QueryRowContext(ctx, "SELECT COALESCE(MAX(rowid), 0) FROM message_nodes").Scan(&dbMaxRowID); err == nil && dbMaxRowID < watermark {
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

func parseDevinChatMessage(deviceID, sessionID, fallbackID string, raw []byte, seenReq map[string]struct{}) (protocol.UsageRecordDTO, bool) {
	// Strictly parse role and metadata metrics; never inspect content or tool arguments.
	var msg struct {
		ID       string `json:"message_id"`
		Role     string `json:"role"`
		Metadata *struct {
			RequestID string `json:"request_id"`
			CreatedAt any    `json:"created_at"`
			Model     string `json:"generation_model"`
			Metrics   *struct {
				InputTokens         int64 `json:"input_tokens"`
				OutputTokens        int64 `json:"output_tokens"`
				CacheReadTokens     int64 `json:"cache_read_tokens"`
				CacheCreationTokens int64 `json:"cache_creation_tokens"`
			} `json:"metrics"`
		} `json:"metadata"`
	}
	if json.Unmarshal(raw, &msg) != nil || msg.Metadata == nil || msg.Metadata.Metrics == nil {
		return protocol.UsageRecordDTO{}, false
	}
	if msg.Role != "" && msg.Role != "assistant" {
		return protocol.UsageRecordDTO{}, false
	}
	reqID := strings.TrimSpace(msg.Metadata.RequestID)
	if reqID != "" {
		if _, dup := seenReq[reqID]; dup {
			return protocol.UsageRecordDTO{}, false
		}
		seenReq[reqID] = struct{}{}
	}
	msgID := firstNonEmpty(reqID, msg.ID, fallbackID)
	model := firstNonEmpty(msg.Metadata.Model, "devin")
	m := msg.Metadata.Metrics
	ts := parseTimestamp(msg.Metadata.CreatedAt)
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	return buildRecord(deviceID, protocol.ToolDevin, model, sessionID, msgID, "", m.InputTokens, m.OutputTokens, m.CacheReadTokens, m.CacheCreationTokens, ts)
}
