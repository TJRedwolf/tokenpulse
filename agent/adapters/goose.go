package adapters

import (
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

// GooseAdapter is a read-only adapter for Goose sessions SQLite database (sessions.db).
type GooseAdapter struct {
	mu          sync.Mutex
	seen        map[string]map[string]sessionTokenWatermark
	lastUpdated map[string]string
}

func (a *GooseAdapter) Name() string {
	return protocol.ToolGoose
}

func gooseDefaultRoots() []string {
	var roots []string
	if v := strings.TrimSpace(os.Getenv("GOOSE_PATH_ROOT")); v != "" {
		roots = append(roots, filepath.Join(v, "data", "sessions"))
	}
	roots = append(roots,
		filepath.Join(xdgDataDir("goose"), "sessions"),
		"~/Library/Application Support/goose/sessions",
	)
	if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
		roots = append(roots, filepath.Join(appData, "goose", "sessions"))
	}
	return roots
}

func isGooseDBFile(_ string, d fs.DirEntry) bool {
	return !d.IsDir() && strings.EqualFold(d.Name(), "sessions.db")
}

func (a *GooseAdapter) Detect(roots []string) DetectResult {
	return detectWithRoots(a.Name(), roots, gooseDefaultRoots(), isGooseDBFile)
}

func (a *GooseAdapter) Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error) {
	resolved := resolveRoots(roots, gooseDefaultRoots())
	files, _, err := collectMatchingFiles(resolved, isGooseDBFile)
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
		records = append(records, a.collectGooseDB(ctx, dbPath, deviceID, state)...)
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

func (a *GooseAdapter) collectGooseDB(ctx context.Context, dbPath, deviceID string, state OffsetStore) []protocol.UsageRecordDTO {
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
	if err := db.QueryRowContext(ctx, "SELECT name FROM sqlite_master WHERE type='table' AND name='sessions'").Scan(&tableName); err != nil {
		return nil
	}

	cols := sqliteTableColumns(ctx, db, "sessions")
	if !cols["id"] || !cols["model_config_json"] {
		return nil
	}

	colOrZero := func(name string) string {
		if cols[name] {
			return fmt.Sprintf("COALESCE(%s, 0)", name)
		}
		return "0"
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

	q := fmt.Sprintf(`SELECT id, model_config_json, %s, %s, %s, %s, %s, %s, %s, %s FROM sessions WHERE model_config_json IS NOT NULL AND TRIM(model_config_json) != ''`,
		updatedExpr,
		createdExpr,
		colOrZero("total_tokens"),
		colOrZero("input_tokens"),
		colOrZero("output_tokens"),
		colOrZero("accumulated_total_tokens"),
		colOrZero("accumulated_input_tokens"),
		colOrZero("accumulated_output_tokens"),
	)
	var args []any
	if cols["updated_at"] && prevLastUpdated != "" {
		q += ` AND (updated_at >= ? OR updated_at IS NULL OR updated_at = '')`
		args = []any{prevLastUpdated}
	}
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()

	maxUpdated := prevLastUpdated
	var out []protocol.UsageRecordDTO

	for rows.Next() {
		var id, modelConfigJSON string
		var updatedAt, createdAt any
		var totalTok, inTok, outTok, accTotal, accIn, accOut int64
		if err := rows.Scan(&id, &modelConfigJSON, &updatedAt, &createdAt, &totalTok, &inTok, &outTok, &accTotal, &accIn, &accOut); err != nil {
			continue
		}
		if s, ok := updatedAt.(string); ok && s != "" && s > maxUpdated {
			maxUpdated = s
		}

		finalIn := firstPositiveInt64(accIn, inTok)
		finalOut := firstPositiveInt64(accOut, outTok)
		finalTotal := firstPositiveInt64(accTotal, totalTok)
		if finalIn == 0 && finalOut == 0 && finalTotal > 0 {
			finalIn = finalTotal
		}
		if finalIn == 0 && finalOut == 0 {
			continue
		}

		var mc struct {
			ModelName string `json:"model_name"`
		}
		model := "unknown"
		if json.Unmarshal([]byte(modelConfigJSON), &mc) == nil && strings.TrimSpace(mc.ModelName) != "" {
			model = strings.TrimSpace(mc.ModelName)
		}

		curWM := sessionTokenWatermark{input: finalIn, output: finalOut}
		prev, hasPrev := nextSeen[id]
		nextSeen[id] = curWM
		if !hasPrev {
			prev, hasPrev = loadSessionWatermark(state, "goose:"+dbPath+":"+id)
		}
		emitIn, emitOut, _, _, changed := curWM.delta(prev, hasPrev)
		if !changed {
			continue
		}
		saveSessionWatermark(state, "goose:"+dbPath+":"+id, curWM)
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
		if rec, ok := buildRecord(deviceID, protocol.ToolGoose, model, id, fmt.Sprintf("%s-%d", id, finalIn+finalOut), "", emitIn, emitOut, 0, 0, ts); ok {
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
