package adapters

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

const (
	maxJSONLLineBytes          = 16 * 1024 * 1024 // 16 MiB per JSONL line
	maxOversizedLineDrainBytes = 64 * 1024 * 1024 // 64 MiB max drain for an oversized line without newline
	maxReadFileBytes           = 64 * 1024 * 1024 // 64 MiB per full-file JSON read
	maxSQLiteRowTextBytes      = 16 * 1024 * 1024 // 16 MiB cap on SQLite TEXT/BLOB JSON payloads
	maxDBSeenAtMaxIDs          = 10000            // cap per-DB IDs cached at identical max timestamp
)

var (
	errFileTooLarge      = errors.New("file exceeds maximum read size")
	errLineDrainExceeded = errors.New("oversized line exceeds maximum drain size")
)

type sqliteFileSig struct {
	dbSize   int64
	dbMtime  int64
	walExist bool
	walSize  int64
	walMtime int64
}

type fileSizeMtimeSig struct {
	size  int64
	mtime int64
}

func statFileSig(path string) (sig fileSizeMtimeSig, ok bool, cacheable bool) {
	info, err := statRegularFile(path)
	if err != nil {
		return fileSizeMtimeSig{}, false, false
	}
	sig = fileSizeMtimeSig{
		size:  info.Size(),
		mtime: info.ModTime().UnixNano(),
	}
	return sig, true, time.Since(info.ModTime()) >= racyDirectory
}

func statSQLiteSigRaw(dbPath string) (sqliteFileSig, bool) {
	info, err := statRegularFile(dbPath)
	if err != nil {
		return sqliteFileSig{}, false
	}
	sig := sqliteFileSig{
		dbSize:  info.Size(),
		dbMtime: info.ModTime().UnixNano(),
	}
	if walInfo, walErr := statRegularFile(dbPath + "-wal"); walErr == nil {
		sig.walExist = true
		sig.walSize = walInfo.Size()
		sig.walMtime = walInfo.ModTime().UnixNano()
	}
	return sig, true
}

func statSQLiteSig(dbPath string) (sqliteFileSig, bool) {
	info, err := statRegularFile(dbPath)
	if err != nil {
		return sqliteFileSig{}, false
	}
	now := time.Now()
	sig := sqliteFileSig{
		dbSize:  info.Size(),
		dbMtime: info.ModTime().UnixNano(),
	}
	stable := now.Sub(info.ModTime()) >= racyDirectory
	if walInfo, walErr := statRegularFile(dbPath + "-wal"); walErr == nil {
		sig.walExist = true
		sig.walSize = walInfo.Size()
		sig.walMtime = walInfo.ModTime().UnixNano()
		if now.Sub(walInfo.ModTime()) < racyDirectory {
			stable = false
		}
	}
	return sig, stable
}

func readFileBounded(ctx context.Context, state OffsetStore, path string, maxBytes int64) ([]byte, error) {
	f, info, err := openRegularReadOnly(path)
	if err != nil {
		noteReadFailure(ctx, state, path, err)
		return nil, err
	}
	defer f.Close()

	if info.Size() > maxBytes {
		noteReadFailure(ctx, state, path, errFileTooLarge)
		return nil, errFileTooLarge
	}

	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		noteReadFailure(ctx, state, path, err)
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		noteReadFailure(ctx, state, path, errFileTooLarge)
		return nil, errFileTooLarge
	}
	return data, nil
}

var jsonlBufReaderPool = sync.Pool{
	New: func() any {
		return bufio.NewReaderSize(nil, 64*1024)
	},
}

func acquireJSONLReader(r io.Reader) *bufio.Reader {
	br := jsonlBufReaderPool.Get().(*bufio.Reader)
	br.Reset(r)
	return br
}

func releaseJSONLReader(br *bufio.Reader) {
	if br == nil {
		return
	}
	br.Reset(nil)
	jsonlBufReaderPool.Put(br)
}

// readLineBounded reads a single '\n'-delimited line up to maxBytes without
// unbounded memory growth. If a line exceeds maxBytes, its remaining bytes up to
// '\n' (or EOF) are drained and discarded up to maxOversizedLineDrainBytes,
// n reports the exact byte length read, and oversized is true.
// Note: for single-fragment lines that fit in r's internal buffer, the returned
// slice aliases r's buffer and is valid until the next read on r.
func readLineBounded(r *bufio.Reader, maxBytes int) (line []byte, n int64, oversized bool, hasNewline bool, err error) {
	return readLineBoundedCtx(context.Background(), r, maxBytes, maxOversizedLineDrainBytes)
}

func readLineBoundedCtx(ctx context.Context, r *bufio.Reader, maxBytes int, maxDrainBytes int64) (line []byte, n int64, oversized bool, hasNewline bool, err error) {
	return readLineBoundedWithDigest(ctx, r, maxBytes, maxDrainBytes, nil)
}

// Only oversized lines are hashed here, as their fragments are discarded.
// The caller decides whether to consume and hash a returned line at EOF.
// A zero limit resumes discarding an oversized line, including a short tail
// that would otherwise fit in one fragment and look like a complete record.
func readLineBoundedWithDigest(ctx context.Context, r *bufio.Reader, maxBytes int, maxDrainBytes int64, digest hash.Hash) (line []byte, n int64, oversized bool, hasNewline bool, err error) {
	if ctx != nil {
		if cerr := ctx.Err(); cerr != nil {
			return nil, 0, false, false, cerr
		}
	}
	frag, rerr := r.ReadSlice('\n')
	if rerr != bufio.ErrBufferFull {
		n = int64(len(frag))
		if n > 0 {
			if frag[n-1] == '\n' {
				hasNewline = true
			}
			if int(n) > maxBytes {
				if digest != nil {
					digest.Write(frag)
				}
				return nil, n, true, hasNewline, rerr
			}
		}
		return frag, n, false, hasNewline, rerr
	}

	var buf []byte
	for {
		if len(frag) > 0 {
			n += int64(len(frag))
			if !oversized {
				if n > int64(maxBytes) {
					oversized = true
					if digest != nil {
						digest.Write(buf)
					}
					buf = nil
				} else {
					buf = append(buf, frag...)
				}
			}
			if oversized && digest != nil {
				digest.Write(frag)
			}
			if frag[len(frag)-1] == '\n' {
				hasNewline = true
			}
		}
		if rerr != bufio.ErrBufferFull {
			return buf, n, oversized, hasNewline, rerr
		}
		if ctx != nil {
			if cerr := ctx.Err(); cerr != nil {
				return nil, n, oversized, hasNewline, cerr
			}
		}
		if oversized && maxDrainBytes > 0 && n-int64(maxBytes) >= maxDrainBytes {
			return nil, n, true, hasNewline, errLineDrainExceeded
		}
		frag, rerr = r.ReadSlice('\n')
	}
}

func sqliteReadOnlyDSN(dbPath string) string {
	slashed := filepath.ToSlash(dbPath)
	slashed = strings.ReplaceAll(slashed, "%", "%25")
	slashed = strings.ReplaceAll(slashed, "?", "%3F")
	slashed = strings.ReplaceAll(slashed, "#", "%23")
	return fmt.Sprintf("file:%s?mode=ro&_pragma=busy_timeout(3000)&_pragma=query_only(1)&_pragma=trusted_schema(0)", slashed)
}

func probeSQLiteReadOnly(ctx context.Context, db *sql.DB) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := db.PingContext(ctx); err != nil {
		return err
	}
	var one int
	err := db.QueryRowContext(ctx, "SELECT 1 FROM sqlite_master LIMIT 1").Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}

// openSQLiteReadOnly opens a SQLite database strictly in read-only mode.
// On read-only mounts (e.g. Docker :ro) where SQLite cannot create -shm for WAL,
// it safely falls back to immutable=1 when no non-empty -wal sidecar exists.
func openSQLiteReadOnly(ctx context.Context, state OffsetStore, dbPath string) (*sql.DB, error) {
	if _, err := statRegularFile(dbPath); err != nil {
		noteReadFailure(ctx, state, dbPath, err)
		return nil, err
	}
	for _, sidecar := range []string{dbPath + "-wal", dbPath + "-shm"} {
		if info, err := os.Lstat(sidecar); err == nil && !info.Mode().IsRegular() {
			noteReadFailure(ctx, state, dbPath, errNotRegularFile)
			return nil, errNotRegularFile
		}
	}
	dsn := sqliteReadOnlyDSN(dbPath)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		noteReadFailure(ctx, state, dbPath, err)
		return nil, err
	}
	db.SetMaxOpenConns(1)
	probeErr := probeSQLiteReadOnly(ctx, db)
	if probeErr == nil {
		return db, nil
	}
	_ = db.Close()
	if ctx != nil && ctx.Err() != nil {
		return nil, probeErr
	}
	walInfo, walErr := statRegularFile(dbPath + "-wal")
	if walErr != nil && !errors.Is(walErr, os.ErrNotExist) {
		noteReadFailure(ctx, state, dbPath, probeErr)
		return nil, probeErr
	}
	if walErr == nil && walInfo.Size() > 0 {
		noteReadFailure(ctx, state, dbPath, probeErr)
		return nil, probeErr
	}
	if _, jErr := os.Lstat(dbPath + "-journal"); jErr == nil || !errors.Is(jErr, os.ErrNotExist) {
		noteReadFailure(ctx, state, dbPath, probeErr)
		return nil, probeErr
	}
	immDB, immErr := sql.Open("sqlite", dsn+"&immutable=1")
	if immErr != nil {
		noteReadFailure(ctx, state, dbPath, probeErr)
		return nil, probeErr
	}
	immDB.SetMaxOpenConns(1)
	if immProbe := probeSQLiteReadOnly(ctx, immDB); immProbe != nil {
		_ = immDB.Close()
		noteReadFailure(ctx, state, dbPath, probeErr)
		return nil, probeErr
	}
	return immDB, nil
}

func hashSQLiteSig(sig sqliteFileSig) int64 {
	const (
		offset64 uint64 = 14695981039346656037
		prime64  uint64 = 1099511628211
	)
	mix := func(h uint64, v uint64) uint64 {
		h ^= v
		h *= prime64
		h ^= h >> 33
		h *= 0xff51afd7ed558ccd
		h ^= h >> 33
		return h
	}
	h := offset64
	h = mix(h, uint64(sig.dbMtime))
	h = mix(h, uint64(sig.dbSize))
	if sig.walExist {
		h = mix(h, 1)
		h = mix(h, uint64(sig.walMtime))
		h = mix(h, uint64(sig.walSize))
	} else {
		h = mix(h, 0)
	}
	res := int64(h & 0x7fffffffffffffff)
	if res == 0 {
		res = 1
	}
	return res
}

func sqliteSigHash(dbPath string) int64 {
	sig, ok := statSQLiteSigRaw(dbPath)
	if !ok {
		return 0
	}
	return hashSQLiteSig(sig)
}

func sqliteSigHashStable(dbPath string) int64 {
	sig, stable := statSQLiteSig(dbPath)
	if !stable {
		return 0
	}
	return hashSQLiteSig(sig)
}

func subtractCacheRead(totalInput, cacheRead int64) int64 {
	if totalInput < 0 {
		totalInput = 0
	}
	if cacheRead <= 0 {
		return totalInput
	}
	if totalInput >= cacheRead {
		return totalInput - cacheRead
	}
	return 0
}

func outputOrReasoning(output, reasoning int64) int64 {
	if output > 0 {
		return output
	}
	if reasoning > 0 {
		return reasoning
	}
	return 0
}

func clampUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	if maxBytes <= 0 {
		return ""
	}
	cut := 0
	for i := range s {
		if i > maxBytes {
			break
		}
		cut = i
	}
	return s[:cut]
}

func clampTokens(v int64) int64 {
	if v <= 0 {
		return 0
	}
	if v > protocol.MaxTokenCount {
		return protocol.MaxTokenCount
	}
	return v
}

func clampUint64ToTokens(v uint64) int64 {
	if v > uint64(protocol.MaxTokenCount) {
		return protocol.MaxTokenCount
	}
	return int64(v)
}

func satAddTokens(a, b int64) int64 {
	a = clampTokens(a)
	b = clampTokens(b)
	if a >= protocol.MaxTokenCount-b {
		return protocol.MaxTokenCount
	}
	return a + b
}

func safeFloatToTokens(f float64) int64 {
	if math.IsNaN(f) || math.IsInf(f, 0) || f <= 0 {
		return 0
	}
	if f >= float64(protocol.MaxTokenCount) {
		return protocol.MaxTokenCount
	}
	return int64(f)
}

func sanitizeSingleLineUTF8(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	clean := true
	for i := 0; i < len(s); {
		c := s[i]
		if c < 0x20 || c == 0x7f {
			clean = false
			break
		}
		if c < utf8.RuneSelf {
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			clean = false
			break
		}
		i += size
	}
	if clean {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		c := s[i]
		if c < utf8.RuneSelf {
			if c >= 0x20 && c != 0x7f {
				b.WriteByte(c)
			}
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			i++
			continue
		}
		b.WriteRune(r)
		i += size
	}
	return strings.TrimSpace(b.String())
}

func buildRecord(
	deviceID, tool, model, sessionID, msgID, projectPath string,
	inputTokens, outputTokens, cacheReadTokens, cacheWriteTokens int64,
	ts time.Time,
) (protocol.UsageRecordDTO, bool) {
	tool = sanitizeSingleLineUTF8(tool)
	model = sanitizeSingleLineUTF8(model)
	if model == "" || tool == "" {
		return protocol.UsageRecordDTO{}, false
	}
	tool = strings.TrimSpace(clampUTF8Bytes(tool, protocol.MaxToolLen))
	model = strings.TrimSpace(clampUTF8Bytes(model, protocol.MaxModelLen))
	if tool == "" || model == "" {
		return protocol.UsageRecordDTO{}, false
	}

	inputTokens = clampTokens(inputTokens)
	outputTokens = clampTokens(outputTokens)
	cacheReadTokens = clampTokens(cacheReadTokens)
	cacheWriteTokens = clampTokens(cacheWriteTokens)
	if inputTokens == 0 && outputTokens == 0 && cacheReadTokens == 0 && cacheWriteTokens == 0 {
		return protocol.UsageRecordDTO{}, false
	}

	if ts.IsZero() {
		ts = time.Now().UTC()
	} else {
		ts = ts.UTC()
	}

	rec := protocol.UsageRecordDTO{
		DedupKey:         protocol.MakeDedupKey(deviceID, tool, sessionID, msgID),
		Tool:             tool,
		Model:            model,
		InputTokens:      inputTokens,
		OutputTokens:     outputTokens,
		CacheReadTokens:  cacheReadTokens,
		CacheWriteTokens: cacheWriteTokens,
		ProjectHash:      protocol.HashOneWay(projectPath),
		SessionHash:      protocol.HashOneWay(sessionID),
		RecordedAt:       ts,
	}
	if err := protocol.ValidateUsageRecord(rec); err != nil {
		return protocol.UsageRecordDTO{}, false
	}
	return rec, true
}

const maxFloatTimestamp = 9.223372036854774e18 // largest float64 safely below math.MaxInt64

func parseTimestamp(v any) time.Time {
	switch val := v.(type) {
	case time.Time:
		if !val.IsZero() {
			return val.UTC()
		}
	case string:
		s := strings.TrimSpace(val)
		if s == "" {
			return time.Time{}
		}
		// Fast path for pure numeric strings (Unix epoch s/ms/us/ns) to avoid failed time.Parse attempts.
		if s[0] >= '0' && s[0] <= '9' && !strings.ContainsAny(s, "-T: ") {
			if num, err := strconv.ParseInt(s, 10, 64); err == nil {
				return unixToTime(num)
			}
			if f, err := strconv.ParseFloat(s, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) && f > 0 && f <= maxFloatTimestamp {
				return unixToTime(int64(f))
			}
		}
		for _, layout := range []string{
			time.RFC3339Nano,
			time.RFC3339,
			"2006-01-02T15:04:05.999999999",
			"2006-01-02T15:04:05",
			"2006-01-02 15:04:05.999999999Z07:00",
			"2006-01-02 15:04:05Z07:00",
			"2006-01-02 15:04:05.999999999-0700",
			"2006-01-02 15:04:05-0700",
			"2006-01-02 15:04:05.999999999 -0700",
			"2006-01-02 15:04:05 -0700",
			"2006-01-02 15:04:05.999999999 -07:00",
			"2006-01-02 15:04:05 -07:00",
			"2006-01-02 15:04:05.999999999",
			"2006-01-02 15:04:05",
		} {
			if t, err := time.Parse(layout, s); err == nil {
				return t.UTC()
			}
		}
		if num, err := strconv.ParseInt(s, 10, 64); err == nil {
			return unixToTime(num)
		}
		if strings.Contains(s, ".") {
			if f, err := strconv.ParseFloat(s, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) && f > 0 && f <= maxFloatTimestamp {
				return unixToTime(int64(f))
			}
		}
	case float64:
		if !math.IsNaN(val) && !math.IsInf(val, 0) && val > 0 && val <= maxFloatTimestamp {
			return unixToTime(int64(val))
		}
	case int64:
		return unixToTime(val)
	case json.Number:
		if num, err := val.Int64(); err == nil {
			return unixToTime(num)
		}
		if f, err := val.Float64(); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) && f > 0 && f <= maxFloatTimestamp {
			return unixToTime(int64(f))
		}
	}
	return time.Time{}
}

func unixToTime(n int64) time.Time {
	if n <= 0 {
		return time.Time{}
	}
	switch {
	case n >= 1e18: // nanoseconds
		return time.Unix(0, n).UTC()
	case n >= 1e15: // microseconds
		return time.UnixMicro(n).UTC()
	case n >= 1e12: // milliseconds
		return time.UnixMilli(n).UTC()
	default: // seconds
		return time.Unix(n, 0).UTC()
	}
}
