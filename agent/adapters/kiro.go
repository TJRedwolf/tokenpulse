package adapters

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	_ "modernc.org/sqlite"
)

var (
	kiroModelPrefixRe  = regexp.MustCompile(`^(?:anthropic\.|openai\.|aws\.)`)
	kiroModelPortRe    = regexp.MustCompile(`:\d+$`)
	kiroModelVersionRe = regexp.MustCompile(`(?i)-\d{8}-v\d+(?:-\d+)?$`)
)

// KiroAdapter is a read-only adapter for Kiro dev_data (devdata.sqlite tokens_generated & tokens_generated.jsonl).
type KiroAdapter struct {
	mu     sync.Mutex
	dbSigs map[string]int64
}

func (a *KiroAdapter) Name() string {
	return protocol.ToolKiro
}

func kiroDefaultRoots() []string {
	roots := ideAppGlobalStorageFile([]string{"Kiro"}, "User", "globalStorage", "kiro.kiroagent", "dev_data")
	if v := strings.TrimSpace(os.Getenv("KIRO_HOME")); v != "" {
		roots = append(roots, filepath.Join(v, "sessions", "cli"))
	}
	roots = append(roots, "~/.kiro/sessions/cli")
	return roots
}

func isKiroFile(_ string, d fs.DirEntry) bool {
	if d.IsDir() {
		return false
	}
	name := strings.ToLower(d.Name())
	return name == "devdata.sqlite" || name == "tokens_generated.jsonl"
}

func (a *KiroAdapter) Detect(roots []string) DetectResult {
	return detectWithRoots(a.Name(), roots, kiroDefaultRoots(), isKiroFile)
}

func (a *KiroAdapter) Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error) {
	resolved := resolveRoots(roots, kiroDefaultRoots())
	files, _, err := collectMatchingFiles(resolved, isKiroFile)
	if err != nil {
		return nil, err
	}

	deviceID := deviceIDFromStore(state)
	var records []protocol.UsageRecordDTO
	activeDBs := make(map[string]struct{}, len(files))

	for _, path := range files {
		if ctx.Err() != nil {
			break
		}
		switch strings.ToLower(filepath.Base(path)) {
		case "devdata.sqlite":
			activeDBs[path] = struct{}{}
			records = append(records, a.collectKiroSQLite(ctx, path, deviceID, state)...)
		case "tokens_generated.jsonl":
			records = append(records, collectKiroJSONL(ctx, path, deviceID, state)...)
		}
	}

	if ctx.Err() == nil {
		a.mu.Lock()
		for dbPath := range a.dbSigs {
			if _, ok := activeDBs[dbPath]; !ok {
				delete(a.dbSigs, dbPath)
			}
		}
		a.mu.Unlock()
	}

	return records, nil
}

func normalizeKiroModel(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return "kiro-agent"
	}
	s = strings.ReplaceAll(s, "_", "-")
	s = kiroModelPrefixRe.ReplaceAllString(s, "")
	s = kiroModelPortRe.ReplaceAllString(s, "")
	s = kiroModelVersionRe.ReplaceAllString(s, "")
	if s == "" {
		return "kiro-agent"
	}
	return s
}

func (a *KiroAdapter) collectKiroSQLite(ctx context.Context, dbPath, deviceID string, state OffsetStore) []protocol.UsageRecordDTO {
	sig := sqliteSigHash(dbPath)
	if sig != 0 {
		a.mu.Lock()
		prevSig := a.dbSigs[dbPath]
		a.mu.Unlock()
		if prevSig == sig {
			return nil
		}
	}

	var watermark int64
	if state != nil {
		watermark = state.GetOffset(dbPath)
	}

	db, err := openSQLiteReadOnly(ctx, state, dbPath)
	if err != nil {
		return nil
	}
	defer db.Close()

	var tableName string
	if err := db.QueryRowContext(ctx, "SELECT name FROM sqlite_master WHERE type='table' AND name='tokens_generated'").Scan(&tableName); err != nil {
		return nil
	}

	rows, err := db.QueryContext(ctx,
		`SELECT id, COALESCE(model, ''), COALESCE(tokens_prompt, 0), COALESCE(tokens_generated, 0), timestamp FROM tokens_generated WHERE id > ? ORDER BY id ASC`,
		watermark,
	)
	if err != nil {
		return nil
	}
	defer rows.Close()

	var out []protocol.UsageRecordDTO
	maxID := watermark

	for rows.Next() {
		var id, inTok, outTok int64
		var modelRaw string
		var tsRaw any
		if err := rows.Scan(&id, &modelRaw, &inTok, &outTok, &tsRaw); err != nil {
			continue
		}
		if id > maxID {
			maxID = id
		}
		ts := parseTimestamp(tsRaw)
		if ts.IsZero() {
			ts = time.Now().UTC()
		}
		idStr := fmt.Sprintf("%d", id)
		if rec, ok := buildRecord(deviceID, protocol.ToolKiro, normalizeKiroModel(modelRaw), idStr, idStr, "", inTok, outTok, 0, 0, ts); ok {
			out = append(out, rec)
		}
	}

	if rows.Err() == nil && ctx.Err() == nil {
		if sig != 0 {
			a.mu.Lock()
			if a.dbSigs == nil {
				a.dbSigs = make(map[string]int64)
			}
			a.dbSigs[dbPath] = sig
			a.mu.Unlock()
		}
		if state != nil && maxID > watermark {
			state.SetOffset(dbPath, maxID)
		}
	}
	return out
}

func collectKiroJSONL(ctx context.Context, path, deviceID string, state OffsetStore) []protocol.UsageRecordDTO {
	var out []protocol.UsageRecordDTO
	_ = scanJSONLIncremental(ctx, path, state, &out, func(line []byte, lineOffset int64) error {
		var entry struct {
			ID              any    `json:"id"`
			Model           string `json:"model"`
			TokensPrompt    int64  `json:"tokens_prompt"`
			TokensGenerated int64  `json:"tokens_generated"`
			Timestamp       any    `json:"timestamp"`
		}
		if json.Unmarshal(line, &entry) != nil {
			return nil
		}
		msgID := fmt.Sprintf("off-%d", lineOffset)
		if entry.ID != nil {
			msgID = fmt.Sprintf("%v", entry.ID)
		}
		if rec, ok := buildRecord(deviceID, protocol.ToolKiro, normalizeKiroModel(entry.Model), msgID, msgID, "", entry.TokensPrompt, entry.TokensGenerated, 0, 0, parseTimestamp(entry.Timestamp)); ok {
			out = append(out, rec)
		}
		return nil
	})
	return out
}
