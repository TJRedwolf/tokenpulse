package adapters

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	_ "modernc.org/sqlite"
)

type cursorBubbleCacheEntry struct {
	valLen int
	input  int64
	output int64
	ts     time.Time
}

// CursorAdapter is a read-only adapter for Cursor's state.vscdb (cursorDiskKV) token counters.
// It strictly reads only tokenCount/usageData metadata and never reads conversation text.
type CursorAdapter struct {
	mu          sync.Mutex
	seen        map[string]map[string]sessionTokenWatermark
	bubbleCache map[string]map[string]cursorBubbleCacheEntry
}

func (a *CursorAdapter) Name() string {
	return protocol.ToolCursor
}

func cursorDefaultRoots() []string {
	return ideAppGlobalStorageFile([]string{"Cursor"}, "User", "globalStorage", "state.vscdb")
}

func isCursorDBFile(_ string, d fs.DirEntry) bool {
	return !d.IsDir() && strings.EqualFold(d.Name(), "state.vscdb")
}

func (a *CursorAdapter) Detect(roots []string) DetectResult {
	return detectWithRoots(a.Name(), roots, cursorDefaultRoots(), isCursorDBFile)
}

func (a *CursorAdapter) Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error) {
	resolved := resolveRoots(roots, cursorDefaultRoots())
	files, _, err := collectMatchingFiles(resolved, isCursorDBFile)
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
		records = append(records, a.collectCursorDB(ctx, dbPath, deviceID, state)...)
	}

	if ctx.Err() == nil {
		a.mu.Lock()
		for dbPath := range a.seen {
			if _, ok := activeDBs[dbPath]; !ok {
				delete(a.seen, dbPath)
			}
		}
		for dbPath := range a.bubbleCache {
			if _, ok := activeDBs[dbPath]; !ok {
				delete(a.bubbleCache, dbPath)
			}
		}
		a.mu.Unlock()
	}

	return records, nil
}

func (a *CursorAdapter) collectCursorDB(ctx context.Context, dbPath, deviceID string, state OffsetStore) []protocol.UsageRecordDTO {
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
	if err := db.QueryRowContext(ctx, "SELECT name FROM sqlite_master WHERE type='table' AND name='cursorDiskKV'").Scan(&tableName); err != nil {
		return nil
	}

	rows, err := db.QueryContext(ctx, `SELECT key, value FROM cursorDiskKV WHERE key >= 'composerData:' AND key < 'composerData;' AND length(value) > 100`)
	if err != nil {
		return nil
	}

	type composerEntry struct {
		id            string
		createdAt     any
		lastUpdatedAt any
		model         string
		costUSD       float64
	}
	var composers []composerEntry
	for rows.Next() {
		var key string
		var val []byte
		if err := rows.Scan(&key, &val); err != nil {
			continue
		}
		var meta struct {
			CreatedAt     any `json:"createdAt"`
			LastUpdatedAt any `json:"lastUpdatedAt"`
			UpdatedAt     any `json:"updatedAt"`
			ModelConfig   *struct {
				ModelName string `json:"modelName"`
			} `json:"modelConfig"`
			UsageData *struct {
				Default *struct {
					CostInCents float64 `json:"costInCents"`
				} `json:"default"`
			} `json:"usageData"`
		}
		if json.Unmarshal(val, &meta) != nil {
			continue
		}
		composerID := strings.TrimPrefix(key, "composerData:")
		if composerID == "" {
			continue
		}
		model := "cursor-auto"
		if meta.ModelConfig != nil && strings.TrimSpace(meta.ModelConfig.ModelName) != "" {
			model = strings.TrimSpace(meta.ModelConfig.ModelName)
		}
		var costUSD float64
		if meta.UsageData != nil && meta.UsageData.Default != nil && meta.UsageData.Default.CostInCents > 0 {
			c := meta.UsageData.Default.CostInCents / 100.0
			if !math.IsNaN(c) && !math.IsInf(c, 0) {
				costUSD = c
			}
		}
		lastUpdated := meta.LastUpdatedAt
		if lastUpdated == nil {
			lastUpdated = meta.UpdatedAt
		}
		composers = append(composers, composerEntry{
			id:            composerID,
			createdAt:     meta.CreatedAt,
			lastUpdatedAt: lastUpdated,
			model:         model,
			costUSD:       costUSD,
		})
	}
	rowsErr := rows.Err()
	_ = rows.Close()
	if rowsErr != nil {
		return nil
	}

	a.mu.Lock()
	prevDBSeen := make(map[string]sessionTokenWatermark, len(a.seen[dbPath]))
	for k, v := range a.seen[dbPath] {
		prevDBSeen[k] = v
	}
	prevBubbles := make(map[string]cursorBubbleCacheEntry, len(a.bubbleCache[dbPath]))
	for k, v := range a.bubbleCache[dbPath] {
		prevBubbles[k] = v
	}
	a.mu.Unlock()

	nextSeen := make(map[string]sessionTokenWatermark, len(composers))
	nextBubbles := make(map[string]cursorBubbleCacheEntry, len(prevBubbles))
	var out []protocol.UsageRecordDTO

	// Single sequential scan filtered in SQL for bubbleId rows containing tokenCount,
	// reusing cached parsed counts when a historical bubble's byte length is unchanged.
	bubbleTotals := make(map[string]sessionTokenWatermark, len(composers))
	bubbleLatestTS := make(map[string]time.Time, len(composers))
	if bRows, bErr := db.QueryContext(ctx, `SELECT key, value FROM cursorDiskKV WHERE key >= 'bubbleId:' AND key < 'bubbleId;' AND instr(CAST(value AS TEXT), '"tokenCount"') > 0`); bErr == nil {
		for bRows.Next() {
			var bKey string
			var bVal []byte
			if err := bRows.Scan(&bKey, &bVal); err != nil {
				continue
			}
			rest := strings.TrimPrefix(bKey, "bubbleId:")
			sep := strings.IndexByte(rest, ':')
			if sep <= 0 {
				continue
			}
			cid := rest[:sep]

			if cached, ok := prevBubbles[bKey]; ok && cached.valLen == len(bVal) {
				nextBubbles[bKey] = cached
				if cached.input > 0 || cached.output > 0 {
					cur := bubbleTotals[cid]
					cur.input += cached.input
					cur.output += cached.output
					bubbleTotals[cid] = cur
					if !cached.ts.IsZero() && cached.ts.After(bubbleLatestTS[cid]) {
						bubbleLatestTS[cid] = cached.ts
					}
				}
				continue
			}

			var bubble struct {
				CreatedAt  any `json:"createdAt"`
				Timestamp  any `json:"timestamp"`
				TimingInfo *struct {
					ClientEndTime     any `json:"clientEndTime"`
					ClientRpcSendTime any `json:"clientRpcSendTime"`
				} `json:"timingInfo"`
				TokenCount *struct {
					InputTokens  int64 `json:"inputTokens"`
					OutputTokens int64 `json:"outputTokens"`
				} `json:"tokenCount"`
			}
			entry := cursorBubbleCacheEntry{valLen: len(bVal)}
			if json.Unmarshal(bVal, &bubble) == nil && bubble.TokenCount != nil {
				if bubble.TokenCount.InputTokens > 0 {
					entry.input = bubble.TokenCount.InputTokens
				}
				if bubble.TokenCount.OutputTokens > 0 {
					entry.output = bubble.TokenCount.OutputTokens
				}
				if entry.input > 0 || entry.output > 0 {
					var bTS time.Time
					if bubble.TimingInfo != nil {
						bTS = firstValidTime(bubble.TimingInfo.ClientEndTime, bubble.TimingInfo.ClientRpcSendTime)
					}
					if bTS.IsZero() {
						bTS = firstValidTime(bubble.CreatedAt, bubble.Timestamp)
					}
					entry.ts = bTS
					cur := bubbleTotals[cid]
					cur.input += entry.input
					cur.output += entry.output
					bubbleTotals[cid] = cur
					if !bTS.IsZero() && bTS.After(bubbleLatestTS[cid]) {
						bubbleLatestTS[cid] = bTS
					}
				}
			}
			nextBubbles[bKey] = entry
		}
		_ = bRows.Close()
	}

	for _, c := range composers {
		if ctx.Err() != nil {
			break
		}
		curWM := bubbleTotals[c.id]
		inTok, outTok := curWM.input, curWM.output
		nextSeen[c.id] = curWM

		prev, hasPrev := prevDBSeen[c.id]
		if !hasPrev {
			prev, hasPrev = loadSessionWatermark(state, "cursor:"+dbPath+":"+c.id)
		}
		emitIn, emitOut, _, _, changed := curWM.delta(prev, hasPrev)
		if !changed {
			continue
		}
		saveSessionWatermark(state, "cursor:"+dbPath+":"+c.id, curWM)
		ts := parseTimestamp(c.lastUpdatedAt)
		if bTS := bubbleLatestTS[c.id]; !bTS.IsZero() && bTS.After(ts) {
			ts = bTS
		}
		if ts.IsZero() {
			if hasPrev {
				ts = time.Now().UTC()
			} else {
				ts = parseTimestamp(c.createdAt)
			}
		}
		if ts.IsZero() {
			ts = time.Now().UTC()
		}
		totalTok := inTok + outTok
		rec, ok := buildRecord(deviceID, protocol.ToolCursor, c.model, c.id, fmt.Sprintf("%s-%d", c.id, totalTok), "", emitIn, emitOut, 0, 0, ts)
		if !ok {
			continue
		}
		if !hasPrev && c.costUSD > 0 {
			cost := c.costUSD
			rec.CostUSD = &cost
		}
		out = append(out, rec)
	}

	if ctx.Err() == nil {
		a.mu.Lock()
		if a.seen == nil {
			a.seen = make(map[string]map[string]sessionTokenWatermark)
		}
		if a.bubbleCache == nil {
			a.bubbleCache = make(map[string]map[string]cursorBubbleCacheEntry)
		}
		a.seen[dbPath] = nextSeen
		a.bubbleCache[dbPath] = nextBubbles
		a.mu.Unlock()
		if state != nil && sig != 0 {
			state.SetOffset(dbPath, sig)
		}
	}
	return out
}
