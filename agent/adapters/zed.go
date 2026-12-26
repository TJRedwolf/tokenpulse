package adapters

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/klauspost/compress/zstd"
	_ "modernc.org/sqlite"
)

const (
	maxZedDataBytes      = 64 * 1024 * 1024  // 64 MiB per row payload
	maxZedZstdScanBudget = 256 * 1024 * 1024 // 256 MiB cumulative zstd decompression budget per DB scan
)

var validSQLiteIdent = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

// Shared zstd decoder pool for adapters that read zstd-compressed logs/DB payloads (Zed, Codex, DeepSeek Harness).
var adapterZstdDecoderPool = sync.Pool{
	New: func() any {
		dec, err := zstd.NewReader(nil, zstd.WithDecoderMaxMemory(32<<20))
		if err != nil {
			return nil
		}
		return dec
	},
}

func acquireZstdDecoder() (*zstd.Decoder, error) {
	if v := adapterZstdDecoderPool.Get(); v != nil {
		return v.(*zstd.Decoder), nil
	}
	return zstd.NewReader(nil, zstd.WithDecoderMaxMemory(32<<20))
}

func releaseZstdDecoder(dec *zstd.Decoder) {
	if dec == nil {
		return
	}
	_ = dec.Reset(nil)
	adapterZstdDecoderPool.Put(dec)
}

// ZedAdapter is a read-only adapter for Zed AI threads SQLite database (threads.db).
type ZedAdapter struct {
	mu          sync.Mutex
	seen        map[string]map[string]sessionTokenWatermark
	lastUpdated map[string]string
}

func (a *ZedAdapter) Name() string {
	return protocol.ToolZed
}

func zedDefaultRoots() []string {
	roots := []string{
		filepath.Join(xdgDataDir("zed"), "threads"),
		"~/Library/Application Support/Zed/threads",
	}
	if localAppData := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); localAppData != "" {
		roots = append(roots, filepath.Join(localAppData, "Zed", "threads"))
	}
	return roots
}

func isZedDBFile(_ string, d fs.DirEntry) bool {
	return !d.IsDir() && strings.EqualFold(d.Name(), "threads.db")
}

func (a *ZedAdapter) Detect(roots []string) DetectResult {
	return detectWithRoots(a.Name(), roots, zedDefaultRoots(), isZedDBFile)
}

func (a *ZedAdapter) Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error) {
	resolved := resolveRoots(roots, zedDefaultRoots())
	files, _, err := collectMatchingFiles(resolved, isZedDBFile)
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
		records = append(records, a.collectZedDB(ctx, dbPath, deviceID, state)...)
	}

	if ctx.Err() == nil {
		a.mu.Lock()
		for dbPath := range a.seen {
			if _, ok := activeDBs[dbPath]; !ok {
				delete(a.seen, dbPath)
			}
		}
		for dbPath := range a.lastUpdated {
			if _, ok := activeDBs[dbPath]; !ok {
				delete(a.lastUpdated, dbPath)
			}
		}
		a.mu.Unlock()
	}

	return records, nil
}

func (a *ZedAdapter) collectZedDB(ctx context.Context, dbPath, deviceID string, state OffsetStore) []protocol.UsageRecordDTO {
	sig := sqliteSigHash(dbPath)
	if sig != 0 && state != nil && state.GetOffset(dbPath) == sig {
		return nil
	}

	db, err := openSQLiteReadOnly(ctx, state, dbPath)
	if err != nil {
		return nil
	}
	defer db.Close()

	var tableName string
	if err := db.QueryRowContext(ctx, "SELECT name FROM sqlite_master WHERE type='table' AND name='threads'").Scan(&tableName); err != nil {
		return nil
	}

	cols := sqliteTableColumns(ctx, db, "threads")
	if !cols["data"] || !cols["data_type"] {
		return nil
	}

	updatedExpr := "''"
	if cols["updated_at"] {
		updatedExpr = "COALESCE(updated_at, '')"
	}
	createdExpr := "''"
	if cols["created_at"] {
		createdExpr = "COALESCE(created_at, '')"
	}

	a.mu.Lock()
	prevLastUpdated := a.lastUpdated[dbPath]
	nextSeen := make(map[string]sessionTokenWatermark, len(a.seen[dbPath]))
	for k, v := range a.seen[dbPath] {
		nextSeen[k] = v
	}
	a.mu.Unlock()

	var (
		rows *sql.Rows
	)
	if cols["updated_at"] && prevLastUpdated != "" {
		q := fmt.Sprintf(`SELECT COALESCE(id, ''), %s, %s, COALESCE(data_type, ''), data FROM threads WHERE updated_at >= ? AND length(data) <= ?`, updatedExpr, createdExpr)
		rows, err = db.QueryContext(ctx, q, prevLastUpdated, maxZedDataBytes)
	} else {
		q := fmt.Sprintf(`SELECT COALESCE(id, ''), %s, %s, COALESCE(data_type, ''), data FROM threads WHERE length(data) <= ?`, updatedExpr, createdExpr)
		rows, err = db.QueryContext(ctx, q, maxZedDataBytes)
	}
	if err != nil {
		return nil
	}
	defer rows.Close()

	dec, decErr := acquireZstdDecoder()
	if decErr == nil {
		defer releaseZstdDecoder(dec)
	}

	maxUpdated := prevLastUpdated
	var totalZstdBytes int64
	var out []protocol.UsageRecordDTO

	for rows.Next() {
		if ctx.Err() != nil {
			break
		}
		var id, updatedAt, createdAt, dataType string
		var rawData []byte
		if err := rows.Scan(&id, &updatedAt, &createdAt, &dataType, &rawData); err != nil {
			continue
		}
		if id == "" || len(rawData) == 0 {
			continue
		}
		if updatedAt != "" && updatedAt > maxUpdated {
			maxUpdated = updatedAt
		}

		var jsonBytes []byte
		switch strings.ToLower(strings.TrimSpace(dataType)) {
		case "json":
			if int64(len(rawData)) > maxReadFileBytes {
				continue
			}
			jsonBytes = rawData
		case "zstd":
			if dec == nil || totalZstdBytes >= maxZedZstdScanBudget {
				continue
			}
			if err := dec.Reset(bytes.NewReader(rawData)); err != nil {
				continue
			}
			remaining := maxZedZstdScanBudget - totalZstdBytes
			rowLimit := int64(maxReadFileBytes)
			if remaining < rowLimit {
				rowLimit = remaining
			}
			decompressed, err := io.ReadAll(io.LimitReader(dec, rowLimit+1))
			totalZstdBytes += int64(len(decompressed))
			if err != nil || int64(len(decompressed)) > rowLimit {
				continue
			}
			jsonBytes = decompressed
		default:
			continue
		}

		type zedUsage struct {
			InputTokens              int64 `json:"input_tokens"`
			OutputTokens             int64 `json:"output_tokens"`
			CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
			CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
		}
		var thread struct {
			Imported bool `json:"imported"`
			Model    *struct {
				Model string `json:"model"`
			} `json:"model"`
			CumulativeTokenUsage *zedUsage       `json:"cumulative_token_usage"`
			RequestTokenUsage    json.RawMessage `json:"request_token_usage"`
		}
		if json.Unmarshal(jsonBytes, &thread) != nil || thread.Imported {
			continue
		}

		var wm sessionTokenWatermark
		if thread.CumulativeTokenUsage != nil {
			wm = sessionTokenWatermark{
				input:      clampTokens(thread.CumulativeTokenUsage.InputTokens),
				output:     clampTokens(thread.CumulativeTokenUsage.OutputTokens),
				cacheRead:  clampTokens(thread.CumulativeTokenUsage.CacheReadInputTokens),
				cacheWrite: clampTokens(thread.CumulativeTokenUsage.CacheCreationInputTokens),
			}
		} else if trimmed := bytes.TrimSpace(thread.RequestTokenUsage); len(trimmed) > 0 {
			switch trimmed[0] {
			case '[':
				var arr []zedUsage
				if json.Unmarshal(trimmed, &arr) == nil {
					for _, u := range arr {
						wm.input = satAddTokens(wm.input, u.InputTokens)
						wm.output = satAddTokens(wm.output, u.OutputTokens)
						wm.cacheRead = satAddTokens(wm.cacheRead, u.CacheReadInputTokens)
						wm.cacheWrite = satAddTokens(wm.cacheWrite, u.CacheCreationInputTokens)
					}
				}
			case '{':
				var objMap map[string]zedUsage
				if json.Unmarshal(trimmed, &objMap) == nil {
					for _, u := range objMap {
						wm.input = satAddTokens(wm.input, u.InputTokens)
						wm.output = satAddTokens(wm.output, u.OutputTokens)
						wm.cacheRead = satAddTokens(wm.cacheRead, u.CacheReadInputTokens)
						wm.cacheWrite = satAddTokens(wm.cacheWrite, u.CacheCreationInputTokens)
					}
				}
			}
		}

		prev, hasPrev := nextSeen[id]
		nextSeen[id] = wm
		if !hasPrev {
			prev, hasPrev = loadSessionWatermark(state, "zed:"+dbPath+":"+id)
		}
		emitIn, emitOut, emitCR, emitCW, changed := wm.delta(prev, hasPrev)
		if !changed {
			continue
		}
		saveSessionWatermark(state, "zed:"+dbPath+":"+id, wm)

		model := "unknown"
		if thread.Model != nil && strings.TrimSpace(thread.Model.Model) != "" {
			model = strings.TrimSpace(thread.Model.Model)
		}
		ts := parseTimestamp(updatedAt)
		if ts.IsZero() {
			if hasPrev {
				ts = time.Now().UTC()
			} else {
				ts = parseTimestamp(createdAt)
			}
		}
		if ts.IsZero() {
			ts = time.Now().UTC()
		}
		totalTok := satAddTokens(satAddTokens(wm.input, wm.output), satAddTokens(wm.cacheRead, wm.cacheWrite))
		if rec, ok := buildRecord(deviceID, protocol.ToolZed, model, id, fmt.Sprintf("%s-%d", id, totalTok), "", emitIn, emitOut, emitCR, emitCW, ts); ok {
			out = append(out, rec)
		}
	}

	if rows.Err() == nil && ctx.Err() == nil {
		a.mu.Lock()
		if a.seen == nil {
			a.seen = make(map[string]map[string]sessionTokenWatermark)
		}
		if a.lastUpdated == nil {
			a.lastUpdated = make(map[string]string)
		}
		a.seen[dbPath] = nextSeen
		if maxUpdated != "" {
			a.lastUpdated[dbPath] = maxUpdated
		}
		a.mu.Unlock()
		if state != nil && sig != 0 {
			state.SetOffset(dbPath, sig)
		}
	}
	return out
}

func sqliteTableColumns(ctx context.Context, db *sql.DB, table string) map[string]bool {
	cols := make(map[string]bool)
	if !validSQLiteIdent.MatchString(table) {
		return cols
	}
	rows, err := db.QueryContext(ctx, fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return cols
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk) == nil {
			cols[strings.ToLower(name)] = true
		}
	}
	return cols
}

func maxInt64Zero(v int64) int64 {
	if v < 0 {
		return 0
	}
	return v
}
