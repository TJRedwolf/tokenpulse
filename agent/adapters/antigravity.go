package adapters

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

const maxAntigravityStepCacheEntries = 50000

type agStepCache struct {
	maxStepIdx int
	hasMax     bool
	m35        map[string]agStepRef
	m9         map[string]agStepRef
	stepTS     map[int]int64
}

// AntigravityAdapter is a read-only adapter for Antigravity local conversation SQLite DBs
// (~/.gemini/antigravity/conversations/*.db) with fallback to local transcript logs
// (~/.gemini/antigravity/brain/*/.system_generated/logs/transcript.jsonl).
type AntigravityAdapter struct {
	mu        sync.Mutex
	dbSigs    map[string]sqliteSigCacheEntry
	validDBs  map[string]bool
	stepCache map[string]*agStepCache
	usedSteps map[string]map[int]struct{}
}

func (a *AntigravityAdapter) Name() string {
	return protocol.ToolAntigravity
}

func (a *AntigravityAdapter) defaultRoots() []string {
	return []string{
		"~/.gemini/antigravity/conversations",
		"~/.gemini/antigravity-cli/conversations",
		"~/.gemini/antigravity/brain",
		"~/.gemini/antigravity-cli/brain",
	}
}

func (a *AntigravityAdapter) matchFile(path string, d fs.DirEntry) bool {
	if d != nil && d.IsDir() {
		return false
	}
	lower := strings.ToLower(filepath.Base(path))
	if strings.HasSuffix(lower, ".db") && strings.EqualFold(filepath.Base(filepath.Dir(path)), "conversations") {
		return true
	}
	if lower != "transcript.jsonl" {
		return false
	}
	clean := filepath.ToSlash(path)
	return strings.HasSuffix(clean, "/.system_generated/logs/transcript.jsonl")
}

func (a *AntigravityAdapter) Detect(roots []string) DetectResult {
	return detectWithRoots(a.Name(), roots, a.defaultRoots(), a.matchFile)
}

func (a *AntigravityAdapter) Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error) {
	resolved := resolveRoots(roots, a.defaultRoots())
	files, _, err := collectMatchingFiles(resolved, a.matchFile)
	if err != nil {
		return nil, err
	}

	var dbFiles, transcriptFiles []string
	for _, file := range files {
		if strings.HasSuffix(strings.ToLower(file), ".db") {
			dbFiles = append(dbFiles, file)
		} else {
			transcriptFiles = append(transcriptFiles, file)
		}
	}

	var records []protocol.UsageRecordDTO
	devID := deviceIDFromStore(state)
	activeDBs := make(map[string]struct{}, len(dbFiles))
	coveredConvs := make(map[string]struct{}, len(dbFiles))

	for _, dbPath := range dbFiles {
		if ctx.Err() != nil {
			break
		}
		activeDBs[dbPath] = struct{}{}
		dbRecs, valid := a.collectConversationDB(ctx, dbPath, devID, state)
		if valid {
			convID := strings.TrimSuffix(filepath.Base(dbPath), filepath.Ext(dbPath))
			if convID != "" {
				coveredConvs[convID] = struct{}{}
			}
		}
		records = append(records, dbRecs...)
	}

	if ctx.Err() == nil {
		a.mu.Lock()
		for dbPath := range a.dbSigs {
			if _, ok := activeDBs[dbPath]; !ok {
				delete(a.dbSigs, dbPath)
			}
		}
		for dbPath := range a.validDBs {
			if _, ok := activeDBs[dbPath]; !ok {
				delete(a.validDBs, dbPath)
			}
		}
		for dbPath := range a.stepCache {
			if _, ok := activeDBs[dbPath]; !ok {
				delete(a.stepCache, dbPath)
			}
		}
		for dbPath := range a.usedSteps {
			if _, ok := activeDBs[dbPath]; !ok {
				delete(a.usedSteps, dbPath)
			}
		}
		a.mu.Unlock()
	}

	for _, file := range transcriptFiles {
		if ctx.Err() != nil {
			break
		}
		convID := antigravityConversationID(file)
		if _, covered := coveredConvs[convID]; covered {
			continue
		}

		antigravityPrefilter := func(line []byte) bool {
			return bytes.Contains(line, []byte(`"input_tokens"`)) ||
				bytes.Contains(line, []byte(`"output_tokens"`)) ||
				bytes.Contains(line, []byte(`"cache_read_tokens"`)) ||
				bytes.Contains(line, []byte(`"cache_write_tokens"`))
		}
		_ = scanJSONLIncrementalFiltered(ctx, file, state, &records, antigravityPrefilter, func(line []byte, lineOffset int64) error {
			// Parse strictly the metadata fields; never touch content/thinking/tool_calls.
			var entry struct {
				StepIndex        int    `json:"step_index"`
				Type             string `json:"type"`
				Model            string `json:"model"`
				InputTokens      int64  `json:"input_tokens"`
				OutputTokens     int64  `json:"output_tokens"`
				CacheReadTokens  int64  `json:"cache_read_tokens"`
				CacheWriteTokens int64  `json:"cache_write_tokens"`
				CreatedAt        string `json:"created_at"`
			}
			if err := json.Unmarshal(line, &entry); err != nil {
				return nil
			}

			msgID := fmt.Sprintf("offset-%d", lineOffset)
			if entry.StepIndex > 0 {
				msgID = fmt.Sprintf("step-%d", entry.StepIndex)
			}

			rec, ok := buildRecord(
				devID,
				protocol.ToolAntigravity,
				entry.Model,
				convID,
				msgID,
				"",
				entry.InputTokens,
				entry.OutputTokens,
				entry.CacheReadTokens,
				entry.CacheWriteTokens,
				parseTimestamp(entry.CreatedAt),
			)
			if ok {
				records = append(records, rec)
			}
			return nil
		})
	}

	return records, nil
}

type agStepRef struct {
	idx   int
	tsSec int64
}

type agGenMeta struct {
	model      string
	respID     string
	lastStep   string
	input      int64
	output     int64
	cacheRead  int64
	cacheWrite int64
}

func (a *AntigravityAdapter) collectConversationDB(ctx context.Context, dbPath, deviceID string, state OffsetStore) ([]protocol.UsageRecordDTO, bool) {
	if !canReadTrackedFile(state, dbPath) {
		return nil, false
	}
	var nextIdx int64
	if state != nil {
		nextIdx = state.GetOffset(dbPath)
	}

	sig, hasSig := statSQLiteSig(dbPath)
	if hasSig {
		a.mu.Lock()
		prevSig, ok := a.dbSigs[dbPath]
		prevValid := a.validDBs[dbPath]
		a.mu.Unlock()
		if ok && prevSig.sig == sig && prevSig.watermark == nextIdx {
			return nil, prevValid
		}
	}

	db, err := openSQLiteReadOnly(ctx, state, dbPath)
	if err != nil {
		// Transient open/lock/permission error: do not fall back to transcript.jsonl.
		return nil, true
	}
	defer db.Close()

	var genTable string
	if err := db.QueryRowContext(ctx, "SELECT name FROM sqlite_master WHERE type='table' AND name='gen_metadata'").Scan(&genTable); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			if hasSig && ctx.Err() == nil {
				a.mu.Lock()
				if a.dbSigs == nil {
					a.dbSigs = make(map[string]sqliteSigCacheEntry)
				}
				if a.validDBs == nil {
					a.validDBs = make(map[string]bool)
				}
				a.dbSigs[dbPath] = sqliteSigCacheEntry{sig: sig, watermark: nextIdx}
				a.validDBs[dbPath] = false
				a.mu.Unlock()
			}
			// Confirmed missing gen_metadata table: fall back to transcript.jsonl.
			return nil, false
		}
		// Transient query/lock/ctx error: do not cache and do not fall back.
		return nil, true
	}

	type genRow struct {
		idx  int64
		data []byte
	}
	queryGenRows := func(fromIdx int64) ([]genRow, bool) {
		rows, qErr := db.QueryContext(ctx, "SELECT idx, data FROM gen_metadata WHERE idx >= ? AND length(data) <= ? ORDER BY idx ASC", fromIdx, maxSQLiteRowTextBytes)
		if qErr != nil {
			return nil, false
		}
		var out []genRow
		for rows.Next() {
			if ctx.Err() != nil {
				break
			}
			var idx int64
			var data []byte
			if scanErr := rows.Scan(&idx, &data); scanErr != nil {
				continue
			}
			cp := make([]byte, len(data))
			copy(cp, data)
			out = append(out, genRow{idx: idx, data: cp})
		}
		rowsErr := rows.Err()
		_ = rows.Close()
		if rowsErr != nil || ctx.Err() != nil {
			return nil, false
		}
		return out, true
	}

	genRows, ok := queryGenRows(nextIdx)
	if !ok {
		return nil, true
	}

	if len(genRows) == 0 && nextIdx > 0 {
		var maxIdx int64
		if err := db.QueryRowContext(ctx, "SELECT COALESCE(MAX(idx), -1) FROM gen_metadata").Scan(&maxIdx); err == nil && maxIdx+1 < nextIdx {
			// DB was rebuilt or truncated; reset watermark and caches and rescan.
			nextIdx = 0
			if state != nil {
				state.SetOffset(dbPath, 0)
			}
			a.mu.Lock()
			delete(a.stepCache, dbPath)
			delete(a.usedSteps, dbPath)
			a.mu.Unlock()
			genRows, ok = queryGenRows(0)
			if !ok {
				return nil, true
			}
		}
	}

	if len(genRows) == 0 {
		if hasSig {
			a.mu.Lock()
			if a.dbSigs == nil {
				a.dbSigs = make(map[string]sqliteSigCacheEntry)
			}
			if a.validDBs == nil {
				a.validDBs = make(map[string]bool)
			}
			a.dbSigs[dbPath] = sqliteSigCacheEntry{sig: sig, watermark: nextIdx}
			a.validDBs[dbPath] = true
			a.mu.Unlock()
		}
		return nil, true
	}

	a.mu.Lock()
	cached := a.stepCache[dbPath]
	var sc *agStepCache
	if cached != nil {
		sc = &agStepCache{
			maxStepIdx: cached.maxStepIdx,
			hasMax:     cached.hasMax,
			m35:        make(map[string]agStepRef, len(cached.m35)),
			m9:         make(map[string]agStepRef, len(cached.m9)),
			stepTS:     make(map[int]int64, len(cached.stepTS)),
		}
		for k, v := range cached.m35 {
			sc.m35[k] = v
		}
		for k, v := range cached.m9 {
			sc.m9[k] = v
		}
		for k, v := range cached.stepTS {
			sc.stepTS[k] = v
		}
	} else {
		sc = &agStepCache{
			m35:    make(map[string]agStepRef),
			m9:     make(map[string]agStepRef),
			stepTS: make(map[int]int64),
		}
	}
	prevUsed, hasUsedCache := a.usedSteps[dbPath]
	usedSteps := make(map[int]struct{}, len(prevUsed)+len(genRows))
	for k := range prevUsed {
		usedSteps[k] = struct{}{}
	}
	a.mu.Unlock()

	stepsQueryOK := true
	var stepsTable string
	if stErr := db.QueryRowContext(ctx, "SELECT name FROM sqlite_master WHERE type='table' AND name='steps'").Scan(&stepsTable); stErr == nil {
		var (
			sRows *sql.Rows
			sErr  error
		)
		if sc.hasMax {
			sRows, sErr = db.QueryContext(ctx, "SELECT idx, metadata FROM steps WHERE idx > ? AND metadata IS NOT NULL AND length(metadata) <= ? ORDER BY idx ASC", sc.maxStepIdx, maxSQLiteRowTextBytes)
		} else {
			sRows, sErr = db.QueryContext(ctx, "SELECT idx, metadata FROM steps WHERE metadata IS NOT NULL AND length(metadata) <= ? ORDER BY idx ASC", maxSQLiteRowTextBytes)
		}
		if sErr != nil {
			stepsQueryOK = false
		} else {
			for sRows.Next() {
				if ctx.Err() != nil {
					break
				}
				var sIdx int
				var metaBytes []byte
				if sRows.Scan(&sIdx, &metaBytes) != nil {
					continue
				}
				if !sc.hasMax || sIdx > sc.maxStepIdx {
					sc.maxStepIdx = sIdx
					sc.hasMax = true
				}
				tsSec, r35, r9 := parseAntigravityStepMeta(metaBytes)
				if tsSec > 0 && len(sc.stepTS) < maxAntigravityStepCacheEntries {
					sc.stepTS[sIdx] = tsSec
				}
				if r35 != "" && len(sc.m35) < maxAntigravityStepCacheEntries {
					sc.m35[r35] = agStepRef{idx: sIdx, tsSec: tsSec}
				}
				if r9 != "" && len(sc.m9) < maxAntigravityStepCacheEntries {
					sc.m9[r9] = agStepRef{idx: sIdx, tsSec: tsSec}
				}
			}
			if sRows.Err() != nil || ctx.Err() != nil {
				stepsQueryOK = false
			}
			_ = sRows.Close()
		}
	} else if !errors.Is(stErr, sql.ErrNoRows) {
		stepsQueryOK = false
	}

	if stepsQueryOK && ctx.Err() == nil {
		a.mu.Lock()
		if a.stepCache == nil {
			a.stepCache = make(map[string]*agStepCache)
		}
		a.stepCache[dbPath] = sc
		a.mu.Unlock()
	}
	m35, m9, stepTS := sc.m35, sc.m9, sc.stepTS

	// On cold restart with nextIdx > 0, rebuild previously emitted step indices so a
	// second gen for an already-emitted step uses gen-<idx> instead of colliding on step-<N>.
	if !hasUsedCache && nextIdx > 0 && ctx.Err() == nil {
		if pRows, pErr := db.QueryContext(ctx, "SELECT data FROM gen_metadata WHERE idx < ? AND length(data) <= ? ORDER BY idx ASC", nextIdx, maxSQLiteRowTextBytes); pErr == nil {
			for pRows.Next() {
				if ctx.Err() != nil {
					break
				}
				var data []byte
				if pRows.Scan(&data) != nil {
					continue
				}
				gm := parseAntigravityGenMeta(data)
				if (gm.input == 0 && gm.output == 0 && gm.cacheRead == 0 && gm.cacheWrite == 0) || gm.model == "" || gm.respID == "" {
					continue
				}
				if ref, ok := m35[gm.respID]; ok && ref.idx > 0 && len(usedSteps) < maxAntigravityStepCacheEntries {
					usedSteps[ref.idx] = struct{}{}
				} else if ref, ok := m9[gm.respID]; ok && ref.idx > 0 && len(usedSteps) < maxAntigravityStepCacheEntries {
					usedSteps[ref.idx] = struct{}{}
				}
			}
			_ = pRows.Close()
		}
	}

	fallbackTS := time.Now().UTC()
	if info, statErr := statRegularFile(dbPath); statErr == nil {
		fallbackTS = info.ModTime().UTC()
	}

	convID := strings.TrimSuffix(filepath.Base(dbPath), filepath.Ext(dbPath))
	var out []protocol.UsageRecordDTO
	newNextIdx := nextIdx

	for _, row := range genRows {
		if ctx.Err() != nil {
			break
		}
		if row.idx+1 > newNextIdx {
			newNextIdx = row.idx + 1
		}
		gm := parseAntigravityGenMeta(row.data)
		if (gm.input == 0 && gm.output == 0 && gm.cacheRead == 0 && gm.cacheWrite == 0) || gm.model == "" {
			continue
		}

		var stepIdx int
		var tsSec int64
		if gm.respID != "" {
			if ref, ok := m35[gm.respID]; ok {
				stepIdx = ref.idx
				tsSec = ref.tsSec
			} else if ref, ok := m9[gm.respID]; ok {
				stepIdx = ref.idx
				tsSec = ref.tsSec
			}
		}
		if tsSec == 0 && gm.lastStep != "" {
			if li, convErr := strconv.Atoi(gm.lastStep); convErr == nil {
				if ts := stepTS[li+1]; ts > 0 {
					tsSec = ts
				} else if ts := stepTS[li]; ts > 0 {
					tsSec = ts
				}
			}
		}

		ts := fallbackTS
		if tsSec > 0 {
			ts = time.Unix(tsSec, 0).UTC()
		}

		msgID := fmt.Sprintf("gen-%d", row.idx)
		useStepID := false
		if stepIdx > 0 {
			if _, used := usedSteps[stepIdx]; !used {
				useStepID = true
				msgID = fmt.Sprintf("step-%d", stepIdx)
			}
		}

		if rec, ok := buildRecord(
			deviceID,
			protocol.ToolAntigravity,
			gm.model,
			convID,
			msgID,
			"",
			gm.input,
			gm.output,
			gm.cacheRead,
			gm.cacheWrite,
			ts,
		); ok {
			if useStepID && len(usedSteps) < maxAntigravityStepCacheEntries {
				usedSteps[stepIdx] = struct{}{}
			}
			out = append(out, rec)
		}
	}

	if len(out) > 0 {
		claimTrackedFile(state, dbPath)
	}

	if ctx.Err() == nil {
		a.mu.Lock()
		if hasSig {
			if a.dbSigs == nil {
				a.dbSigs = make(map[string]sqliteSigCacheEntry)
			}
			a.dbSigs[dbPath] = sqliteSigCacheEntry{sig: sig, watermark: newNextIdx}
		}
		if a.validDBs == nil {
			a.validDBs = make(map[string]bool)
		}
		a.validDBs[dbPath] = true
		if len(usedSteps) > 0 {
			if a.usedSteps == nil {
				a.usedSteps = make(map[string]map[int]struct{})
			}
			a.usedSteps[dbPath] = usedSteps
		}
		a.mu.Unlock()
		if state != nil && newNextIdx > nextIdx {
			state.SetOffset(dbPath, newNextIdx)
		}
	}

	return out, true
}

func skipProtoField(b []byte, i int, wt uint64) (int, bool) {
	switch wt {
	case 0:
		_, m := binary.Uvarint(b[i:])
		if m <= 0 {
			return 0, false
		}
		return i + m, true
	case 1:
		if i+8 > len(b) {
			return 0, false
		}
		return i + 8, true
	case 2:
		ln, m := binary.Uvarint(b[i:])
		if m <= 0 || ln > uint64(len(b)-i-m) {
			return 0, false
		}
		return i + m + int(ln), true
	case 5:
		if i+4 > len(b) {
			return 0, false
		}
		return i + 4, true
	default:
		return 0, false
	}
}

func readProtoBytes(b []byte, i int) ([]byte, int, bool) {
	ln, m := binary.Uvarint(b[i:])
	if m <= 0 || ln > uint64(len(b)-i-m) {
		return nil, 0, false
	}
	start := i + m
	end := start + int(ln)
	return b[start:end], end, true
}

func parseAntigravityUsageMsg(b []byte) (in, out, cr, cw int64, respID string) {
	i := 0
	for i < len(b) {
		tag, n := binary.Uvarint(b[i:])
		if n <= 0 {
			return
		}
		i += n
		fn, wt := tag>>3, tag&7
		switch wt {
		case 0:
			v, m := binary.Uvarint(b[i:])
			if m <= 0 {
				return
			}
			i += m
			switch fn {
			case 2:
				in = clampUint64ToTokens(v)
			case 3:
				out = clampUint64ToTokens(v)
			case 4:
				cw = clampUint64ToTokens(v)
			case 5:
				cr = clampUint64ToTokens(v)
			}
		case 2:
			sub, next, ok := readProtoBytes(b, i)
			if !ok {
				return
			}
			i = next
			if fn == 7 || (fn == 11 && respID == "") {
				respID = string(sub)
			}
		default:
			next, ok := skipProtoField(b, i, wt)
			if !ok {
				return
			}
			i = next
		}
	}
	return
}

func parseAntigravityStepMeta(b []byte) (tsSec int64, respID35, respID9 string) {
	i := 0
	for i < len(b) {
		tag, n := binary.Uvarint(b[i:])
		if n <= 0 {
			return
		}
		i += n
		fn, wt := tag>>3, tag&7
		if wt != 2 {
			next, ok := skipProtoField(b, i, wt)
			if !ok {
				return
			}
			i = next
			continue
		}
		sub, next, ok := readProtoBytes(b, i)
		if !ok {
			return
		}
		i = next
		switch fn {
		case 1:
			j := 0
			for j < len(sub) {
				t2, n2 := binary.Uvarint(sub[j:])
				if n2 <= 0 {
					break
				}
				j += n2
				fn2, wt2 := t2>>3, t2&7
				if wt2 == 0 {
					v, m2 := binary.Uvarint(sub[j:])
					if m2 <= 0 {
						break
					}
					j += m2
					if fn2 == 1 {
						tsSec = int64(v)
					}
				} else {
					nj, ok2 := skipProtoField(sub, j, wt2)
					if !ok2 {
						break
					}
					j = nj
				}
			}
		case 9:
			_, _, _, _, respID9 = parseAntigravityUsageMsg(sub)
		case 35:
			respID35 = string(sub)
		}
	}
	return
}

func parseAntigravityGenMeta(b []byte) agGenMeta {
	var gm agGenMeta
	var displayModel string
	i := 0
	for i < len(b) {
		tag, n := binary.Uvarint(b[i:])
		if n <= 0 {
			return gm
		}
		i += n
		fn, wt := tag>>3, tag&7
		if wt != 2 {
			next, ok := skipProtoField(b, i, wt)
			if !ok {
				return gm
			}
			i = next
			continue
		}
		sub, next, ok := readProtoBytes(b, i)
		if !ok {
			return gm
		}
		i = next
		if fn != 1 {
			continue
		}

		j := 0
		for j < len(sub) {
			t2, n2 := binary.Uvarint(sub[j:])
			if n2 <= 0 {
				break
			}
			j += n2
			fn2, wt2 := t2>>3, t2&7
			if wt2 != 2 {
				nj, ok2 := skipProtoField(sub, j, wt2)
				if !ok2 {
					break
				}
				j = nj
				continue
			}
			s2, nj, ok2 := readProtoBytes(sub, j)
			if !ok2 {
				break
			}
			j = nj
			switch fn2 {
			case 4:
				gm.input, gm.output, gm.cacheRead, gm.cacheWrite, gm.respID = parseAntigravityUsageMsg(s2)
			case 19:
				if utf8.Valid(s2) {
					gm.model = strings.TrimSpace(string(s2))
				}
			case 21:
				if utf8.Valid(s2) {
					displayModel = strings.TrimSpace(string(s2))
				}
			case 20:
				var mk, mv string
				k := 0
				for k < len(s2) {
					t3, n3 := binary.Uvarint(s2[k:])
					if n3 <= 0 {
						break
					}
					k += n3
					fn3, wt3 := t3>>3, t3&7
					if wt3 != 2 {
						nk, ok3 := skipProtoField(s2, k, wt3)
						if !ok3 {
							break
						}
						k = nk
						continue
					}
					s3, nk, ok3 := readProtoBytes(s2, k)
					if !ok3 {
						break
					}
					k = nk
					if fn3 == 1 {
						mk = string(s3)
					} else if fn3 == 2 {
						mv = string(s3)
					}
				}
				if mk == "last_step_index" {
					gm.lastStep = mv
				}
			}
		}
	}
	if gm.model == "" {
		gm.model = displayModel
	}
	return gm
}

func antigravityConversationID(path string) string {
	parts := strings.Split(filepath.ToSlash(path), "/")
	for i, seg := range parts {
		if seg == ".system_generated" && i > 0 {
			return parts[i-1]
		}
	}
	return filepath.Base(filepath.Dir(path))
}
