package adapters

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

const (
	maxJSONLLineBytes = 16 * 1024 * 1024 // 16 MiB per JSONL line
	maxReadFileBytes  = 64 * 1024 * 1024 // 64 MiB per full-file JSON read
)

var errFileTooLarge = errors.New("file exceeds maximum read size")

type sqliteFileSig struct {
	dbSize   int64
	dbMtime  int64
	walExist bool
	walSize  int64
	walMtime int64
}

func statSQLiteSig(dbPath string) (sqliteFileSig, bool) {
	info, err := os.Stat(dbPath)
	if err != nil {
		return sqliteFileSig{}, false
	}
	sig := sqliteFileSig{
		dbSize:  info.Size(),
		dbMtime: info.ModTime().UnixNano(),
	}
	if walInfo, walErr := os.Stat(dbPath + "-wal"); walErr == nil {
		sig.walExist = true
		sig.walSize = walInfo.Size()
		sig.walMtime = walInfo.ModTime().UnixNano()
	}
	return sig, true
}

func readFileBounded(ctx context.Context, state OffsetStore, path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		noteReadFailure(ctx, state, path, err)
		return nil, err
	}
	defer f.Close()

	if info, err := f.Stat(); err == nil && info.Size() > maxBytes {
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
// '\n' (or EOF) are drained and discarded, n reports the exact byte length read,
// and oversized is true.
// Note: for single-fragment lines that fit in r's internal buffer, the returned
// slice aliases r's buffer and is valid until the next read on r.
func readLineBounded(r *bufio.Reader, maxBytes int) (line []byte, n int64, oversized bool, hasNewline bool, err error) {
	frag, rerr := r.ReadSlice('\n')
	if rerr != bufio.ErrBufferFull {
		n = int64(len(frag))
		if n > 0 {
			if frag[n-1] == '\n' {
				hasNewline = true
			}
			if int(n) > maxBytes {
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
				if len(buf)+len(frag) > maxBytes {
					oversized = true
					buf = nil
				} else {
					buf = append(buf, frag...)
				}
			}
			if frag[len(frag)-1] == '\n' {
				hasNewline = true
			}
		}
		if rerr != bufio.ErrBufferFull {
			return buf, n, oversized, hasNewline, rerr
		}
		frag, rerr = r.ReadSlice('\n')
	}
}

func sqliteReadOnlyDSN(dbPath string) string {
	slashed := filepath.ToSlash(dbPath)
	slashed = strings.ReplaceAll(slashed, "%", "%25")
	slashed = strings.ReplaceAll(slashed, "?", "%3F")
	slashed = strings.ReplaceAll(slashed, "#", "%23")
	return fmt.Sprintf("file:%s?mode=ro&_pragma=busy_timeout(3000)", slashed)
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
	if _, err := os.Stat(dbPath); err != nil {
		noteReadFailure(ctx, state, dbPath, err)
		return nil, err
	}
	dsn := sqliteReadOnlyDSN(dbPath)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		noteReadFailure(ctx, state, dbPath, err)
		return nil, err
	}
	probeErr := probeSQLiteReadOnly(ctx, db)
	if probeErr == nil {
		return db, nil
	}
	_ = db.Close()
	if ctx != nil && ctx.Err() != nil {
		return nil, probeErr
	}
	walInfo, walErr := os.Stat(dbPath + "-wal")
	if walErr == nil && walInfo.Size() > 0 {
		noteReadFailure(ctx, state, dbPath, probeErr)
		return nil, probeErr
	}
	immDB, immErr := sql.Open("sqlite", dsn+"&immutable=1")
	if immErr != nil {
		noteReadFailure(ctx, state, dbPath, probeErr)
		return nil, probeErr
	}
	if immProbe := probeSQLiteReadOnly(ctx, immDB); immProbe != nil {
		_ = immDB.Close()
		noteReadFailure(ctx, state, dbPath, probeErr)
		return nil, probeErr
	}
	return immDB, nil
}

func sqliteSigHash(dbPath string) int64 {
	info, err := os.Stat(dbPath)
	if err != nil {
		return 0
	}
	sig := info.ModTime().UnixNano() ^ info.Size()
	if walInfo, walErr := os.Stat(dbPath + "-wal"); walErr == nil {
		sig ^= walInfo.ModTime().UnixNano() ^ walInfo.Size()
	}
	if sig == 0 {
		sig = info.Size() + 1
	}
	return sig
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

func buildRecord(
	deviceID, tool, model, sessionID, msgID, projectPath string,
	inputTokens, outputTokens, cacheReadTokens, cacheWriteTokens int64,
	ts time.Time,
) (protocol.UsageRecordDTO, bool) {
	model = strings.TrimSpace(model)
	tool = strings.TrimSpace(tool)
	if model == "" || tool == "" {
		return protocol.UsageRecordDTO{}, false
	}
	tool = clampUTF8Bytes(tool, protocol.MaxToolLen)
	model = clampUTF8Bytes(model, protocol.MaxModelLen)
	if tool == "" || model == "" {
		return protocol.UsageRecordDTO{}, false
	}

	if inputTokens < 0 {
		inputTokens = 0
	}
	if outputTokens < 0 {
		outputTokens = 0
	}
	if cacheReadTokens < 0 {
		cacheReadTokens = 0
	}
	if cacheWriteTokens < 0 {
		cacheWriteTokens = 0
	}
	if inputTokens == 0 && outputTokens == 0 && cacheReadTokens == 0 && cacheWriteTokens == 0 {
		return protocol.UsageRecordDTO{}, false
	}

	if ts.IsZero() {
		ts = time.Now().UTC()
	} else {
		ts = ts.UTC()
	}

	return protocol.UsageRecordDTO{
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
	}, true
}

func parseTimestamp(v any) time.Time {
	switch val := v.(type) {
	case string:
		s := strings.TrimSpace(val)
		if s == "" {
			return time.Time{}
		}
		// Fast path for pure numeric strings (Unix epoch s/ms/us/ns) to avoid 5 failed time.Parse attempts.
		if s[0] >= '0' && s[0] <= '9' && !strings.ContainsAny(s, "-T: ") {
			if num, err := strconv.ParseInt(s, 10, 64); err == nil {
				return unixToTime(num)
			}
			if f, err := strconv.ParseFloat(s, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) && f > 0 {
				return unixToTime(int64(f))
			}
		}
		for _, layout := range []string{
			time.RFC3339Nano,
			time.RFC3339,
			"2006-01-02T15:04:05.999999999",
			"2006-01-02T15:04:05",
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
			if f, err := strconv.ParseFloat(s, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) && f > 0 {
				return unixToTime(int64(f))
			}
		}
	case float64:
		if !math.IsNaN(val) && !math.IsInf(val, 0) && val > 0 {
			return unixToTime(int64(val))
		}
	case int64:
		return unixToTime(val)
	case json.Number:
		if num, err := val.Int64(); err == nil {
			return unixToTime(num)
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
