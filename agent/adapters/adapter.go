package adapters

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/TJRedwolf/tokenpulse/agent/store"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

// DetectResult describes whether an AI coding tool's local logs were found and readable.
type DetectResult struct {
	Tool      string   `json:"tool"`
	Detected  bool     `json:"detected"`
	Paths     []string `json:"paths,omitempty"`
	FileCount int      `json:"file_count"`
	Readable  bool     `json:"readable"`
	Error     string   `json:"error,omitempty"`
}

// OffsetStore tracks incremental per-file read offsets and the persistent device ID.
type OffsetStore interface {
	GetOffset(path string) int64
	SetOffset(path string, offset int64)
	DeviceID() string
}

// WatermarkStore is an optional extension of OffsetStore for persisting cumulative token watermarks.
type WatermarkStore interface {
	GetWatermark(key string) (store.TokenWatermark, bool)
	SetWatermark(key string, wm store.TokenWatermark)
}

func loadSessionWatermark(state OffsetStore, key string) (sessionTokenWatermark, bool) {
	ws, ok := state.(WatermarkStore)
	if !ok || ws == nil {
		return sessionTokenWatermark{}, false
	}
	wm, found := ws.GetWatermark(key)
	if !found {
		return sessionTokenWatermark{}, false
	}
	return sessionTokenWatermark{
		input:      wm.Input,
		output:     wm.Output,
		cacheRead:  wm.CacheRead,
		cacheWrite: wm.CacheWrite,
	}, true
}

func saveSessionWatermark(state OffsetStore, key string, wm sessionTokenWatermark) {
	ws, ok := state.(WatermarkStore)
	if !ok || ws == nil {
		return
	}
	ws.SetWatermark(key, store.TokenWatermark{
		Input:      wm.input,
		Output:     wm.output,
		CacheRead:  wm.cacheRead,
		CacheWrite: wm.cacheWrite,
		Total:      wm.input + wm.output + wm.cacheRead + wm.cacheWrite,
	})
}

func loadTotalWatermark(state OffsetStore, key string) (int64, bool) {
	ws, ok := state.(WatermarkStore)
	if !ok || ws == nil {
		return 0, false
	}
	wm, found := ws.GetWatermark(key)
	if !found {
		return 0, false
	}
	return wm.Total, true
}

func saveTotalWatermark(state OffsetStore, key string, total int64) {
	ws, ok := state.(WatermarkStore)
	if !ok || ws == nil {
		return
	}
	ws.SetWatermark(key, store.TokenWatermark{Total: total})
}

// AgentAdapter is a 100% read-only local log collector for a specific AI coding tool.
type AgentAdapter interface {
	Name() string
	Detect(roots []string) DetectResult
	Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error)
}

type ScanDiagnostics struct {
	ReadErrors  int
	ParseErrors *int
}

type scanDiagnosticsKey struct{}

func CollectWithDiagnostics(ctx context.Context, adapter AgentAdapter, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, ScanDiagnostics, error) {
	var diagnostics ScanDiagnostics
	switch adapter.(type) {
	case *ClaudeCodeAdapter, *CodexAdapter, *genericJSONLAdapter:
		diagnostics.ParseErrors = new(int)
	}
	records, err := adapter.Collect(context.WithValue(ctx, scanDiagnosticsKey{}, &diagnostics), roots, state)
	return records, diagnostics, err
}

func fileDiagnostics(ctx context.Context, state OffsetStore, path string) *ScanDiagnostics {
	if ctx == nil {
		return nil
	}
	diagnostics, _ := ctx.Value(scanDiagnosticsKey{}).(*ScanDiagnostics)
	if diagnostics == nil || ctx.Err() != nil {
		return nil
	}
	if checkpoint, ok := state.(*store.Checkpoint); ok && !checkpoint.CanDiagnoseFile(path) {
		return nil
	}
	return diagnostics
}

func noteReadFailure(ctx context.Context, state OffsetStore, path string, err error) {
	if err == nil || errors.Is(err, os.ErrNotExist) {
		return
	}
	if diagnostics := fileDiagnostics(ctx, state, path); diagnostics != nil {
		diagnostics.ReadErrors++
	}
}

var usageKey = regexp.MustCompile(`"(usage|token_usage|last_token_usage)"\s*:`)

func noteUsageDecodeFailure(ctx context.Context, state OffsetStore, path string, line []byte, err error) {
	diagnostics := fileDiagnostics(ctx, state, path)
	if diagnostics == nil || diagnostics.ParseErrors == nil {
		return
	}
	if mismatch, ok := err.(*json.UnmarshalTypeError); ok {
		if !strings.Contains("."+mismatch.Field+".", ".usage.") && !strings.Contains("."+mismatch.Field+".", ".token_usage.") && !strings.Contains("."+mismatch.Field+".", ".last_token_usage.") {
			return
		}
	} else if !usageKey.Match(line) {
		return
	}
	(*diagnostics.ParseErrors)++
}

// DefaultAdapters returns all built-in read-only AI tool adapters.
func DefaultAdapters() []AgentAdapter {
	return []AgentAdapter{
		&ClaudeCodeAdapter{},
		&CodexAdapter{},
		&GeminiCLIAdapter{},
		&OpenCodeAdapter{},
		&ClineAdapter{},
		&AntigravityAdapter{},
		&PiAdapter{},
		&HermesAdapter{},
		&CursorAdapter{},
		&KiloCodeAdapter{},
		&OpenClawAdapter{},
		&CopilotAdapter{},
		NewKimiAdapter(),
		&CodeBuddyAdapter{},
		&WorkBuddyAdapter{},
		&DeepSeekHarnessAdapter{},
		&CodeFuseAdapter{},
		&QoderAdapter{},
		&GrokAdapter{},
		&ZedAdapter{},
		&GooseAdapter{},
		&ZCodeAdapter{},
		&KiroAdapter{},
		NewOMPAdapter(),
		NewCraftAdapter(),
		&DroidAdapter{},
		&DevinAdapter{},
		&MiniMaxCodeAdapter{},
		NewRaftAdapter(),
		NewCindyAdapter(),
		NewStepCodeAdapter(),
		&AlmaAdapter{},
		&CatPawAdapter{},
		&DimAdapter{},
		&LiveAgentAdapter{},
		&OpenMausBotAdapter{},
	}
}

const (
	maxJSONLLineBytes = 16 * 1024 * 1024 // 16 MiB per JSONL line
	maxReadFileBytes  = 64 * 1024 * 1024 // 64 MiB per full-file JSON read
)

var errFileTooLarge = errors.New("file exceeds maximum read size")

type fileEmittedIndices struct {
	lastLen int
	emitted map[int]struct{}
}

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

type sessionTokenWatermark struct {
	input      int64
	output     int64
	cacheRead  int64
	cacheWrite int64
}

func (w sessionTokenWatermark) delta(prev sessionTokenWatermark, hasPrev bool) (in, out, cr, cw int64, changed bool) {
	if !hasPrev {
		return w.input, w.output, w.cacheRead, w.cacheWrite, w.input > 0 || w.output > 0 || w.cacheRead > 0 || w.cacheWrite > 0
	}
	if w.input > prev.input {
		in = w.input - prev.input
	}
	if w.output > prev.output {
		out = w.output - prev.output
	}
	if w.cacheRead > prev.cacheRead {
		cr = w.cacheRead - prev.cacheRead
	}
	if w.cacheWrite > prev.cacheWrite {
		cw = w.cacheWrite - prev.cacheWrite
	}
	return in, out, cr, cw, in > 0 || out > 0 || cr > 0 || cw > 0
}

func xdgDataDir(app string) string {
	if strings.TrimSpace(os.Getenv("AGENT_HOST_HOME")) == "" {
		if xdg := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdg != "" {
			return filepath.Join(xdg, app)
		}
	}
	return filepath.Join("~/.local/share", app)
}

func ideAppGlobalStorageFile(appNames []string, relPath ...string) []string {
	var roots []string
	for _, app := range appNames {
		linuxElems := append([]string{"~/.config", app}, relPath...)
		macElems := append([]string{"~/Library/Application Support", app}, relPath...)
		roots = append(roots, filepath.Join(linuxElems...), filepath.Join(macElems...))
		if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
			winElems := append([]string{appData, app}, relPath...)
			roots = append(roots, filepath.Join(winElems...))
		}
	}
	return roots
}

func ideGlobalStorageRoots(extID string) []string {
	return ideAppGlobalStorageFile([]string{"Code", "Cursor", "Windsurf", "VSCodium", "CodeBuddy"}, "User", "globalStorage", extID)
}

func scanHomeDir() string {
	if v := strings.TrimSpace(os.Getenv("AGENT_HOST_HOME")); v != "" {
		return v
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

func expandHome(p string) string {
	if p == "" {
		return ""
	}
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		home := scanHomeDir()
		if home == "" {
			return p
		}
		if p == "~" {
			return home
		}
		return filepath.Join(home, p[2:])
	}
	return p
}

func resolveRoots(roots []string, defaults []string) []string {
	candidates := roots
	if len(candidates) == 0 {
		candidates = defaults
	}
	seen := make(map[string]struct{}, len(candidates))
	out := make([]string, 0, len(candidates))
	for _, r := range candidates {
		exp := filepath.Clean(expandHome(strings.TrimSpace(r)))
		if exp == "" || exp == "." {
			continue
		}
		if _, ok := seen[exp]; !ok {
			seen[exp] = struct{}{}
			out = append(out, exp)
		}
	}
	return out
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

const racyDirectory = 2 * time.Second

const (
	maxDirListCacheEntries = 4096
	dirListCacheTTL        = 15 * time.Minute
)

type cachedDirEntry struct {
	modTime    time.Time
	size       int64
	listedAt   time.Time
	lastAccess time.Time
	entries    []fs.DirEntry
}

var dirListCache = struct {
	mu      sync.Mutex
	entries map[string]cachedDirEntry
}{
	entries: make(map[string]cachedDirEntry),
}

var skipWalkDirs = map[string]struct{}{
	".git":           {},
	"node_modules":   {},
	"__pycache__":    {},
	"Cache":          {},
	"GPUCache":       {},
	"Code Cache":     {},
	"CachedData":     {},
	"DawnCache":      {},
	"Crashpad":       {},
	"Service Worker": {},
}

func pruneDirListCacheLocked(now time.Time) {
	for k, v := range dirListCache.entries {
		if now.Sub(v.lastAccess) > dirListCacheTTL {
			delete(dirListCache.entries, k)
		}
	}
	if len(dirListCache.entries) <= maxDirListCacheEntries {
		return
	}
	type dirCacheAge struct {
		key        string
		lastAccess time.Time
	}
	items := make([]dirCacheAge, 0, len(dirListCache.entries))
	for k, v := range dirListCache.entries {
		items = append(items, dirCacheAge{key: k, lastAccess: v.lastAccess})
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].lastAccess.Before(items[j].lastAccess)
	})
	excess := len(dirListCache.entries) - maxDirListCacheEntries + maxDirListCacheEntries/8
	if excess > len(items) {
		excess = len(items)
	}
	for i := 0; i < excess; i++ {
		delete(dirListCache.entries, items[i].key)
	}
}

func readDirCached(dir string) ([]fs.DirEntry, error) {
	info, err := os.Stat(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			dirListCache.mu.Lock()
			delete(dirListCache.entries, dir)
			dirListCache.mu.Unlock()
			return nil, err
		}
		dirListCache.mu.Lock()
		cached, ok := dirListCache.entries[dir]
		if ok {
			cached.lastAccess = time.Now()
			dirListCache.entries[dir] = cached
		}
		dirListCache.mu.Unlock()
		if ok {
			return cached.entries, nil
		}
		return nil, err
	}

	now := time.Now()
	mod := info.ModTime()
	sz := info.Size()

	dirListCache.mu.Lock()
	cached, ok := dirListCache.entries[dir]
	if ok && cached.modTime.Equal(mod) && cached.size == sz &&
		cached.listedAt.Sub(mod) >= racyDirectory && now.Sub(mod) >= racyDirectory {
		cached.lastAccess = now
		dirListCache.entries[dir] = cached
		dirListCache.mu.Unlock()
		return cached.entries, nil
	}
	dirListCache.mu.Unlock()

	entries, readErr := os.ReadDir(dir)
	if readErr != nil {
		if errors.Is(readErr, os.ErrNotExist) {
			dirListCache.mu.Lock()
			delete(dirListCache.entries, dir)
			dirListCache.mu.Unlock()
			return nil, readErr
		}
		if ok {
			return cached.entries, nil
		}
		return nil, readErr
	}

	dirListCache.mu.Lock()
	dirListCache.entries[dir] = cachedDirEntry{
		modTime:    mod,
		size:       sz,
		listedAt:   now,
		lastAccess: now,
		entries:    entries,
	}
	if len(dirListCache.entries) > maxDirListCacheEntries {
		pruneDirListCacheLocked(now)
	}
	dirListCache.mu.Unlock()
	return entries, nil
}

func walkDirCached(root string, fn func(path string, d fs.DirEntry)) {
	entries, err := readDirCached(root)
	if err != nil {
		return
	}
	for _, d := range entries {
		name := d.Name()
		if d.IsDir() {
			if _, skip := skipWalkDirs[name]; skip {
				continue
			}
			walkDirCached(filepath.Join(root, name), fn)
			continue
		}
		fn(filepath.Join(root, name), d)
	}
}

func collectMatchingFiles(roots []string, match func(path string, d fs.DirEntry) bool) ([]string, bool, error) {
	seen := make(map[string]struct{})
	var files []string
	readableAny := false

	for _, root := range roots {
		info, err := os.Stat(root)
		if err != nil {
			continue
		}
		if !info.IsDir() {
			if f, err := os.Open(root); err == nil {
				_ = f.Close()
				readableAny = true
				if _, ok := seen[root]; !ok {
					seen[root] = struct{}{}
					files = append(files, root)
				}
			}
			continue
		}

		walkDirCached(root, func(path string, d fs.DirEntry) {
			if !match(path, d) {
				return
			}
			if !readableAny {
				if f, err := os.Open(path); err == nil {
					_ = f.Close()
					readableAny = true
				}
			}
			if _, ok := seen[path]; !ok {
				seen[path] = struct{}{}
				files = append(files, path)
			}
		})
	}

	sort.Strings(files)
	return files, readableAny, nil
}

func detectWithRoots(tool string, roots []string, defaults []string, match func(path string, d fs.DirEntry) bool) DetectResult {
	resolved := resolveRoots(roots, defaults)
	files, readable, err := collectMatchingFiles(resolved, match)
	res := DetectResult{
		Tool:      tool,
		Detected:  len(files) > 0,
		FileCount: len(files),
		Readable:  readable,
	}
	if err != nil {
		res.Error = err.Error()
	}
	for _, r := range resolved {
		info, statErr := os.Stat(r)
		if statErr != nil {
			if !errors.Is(statErr, os.ErrNotExist) && res.Error == "" {
				res.Error = statErr.Error()
			}
			continue
		}
		res.Paths = append(res.Paths, r)
		if info.IsDir() {
			if _, readErr := readDirCached(r); readErr != nil && res.Error == "" {
				res.Error = readErr.Error()
			}
		} else if !slices.Contains(files, r) {
			res.Detected = true
			res.Error = "cannot open log file"
		}
	}
	return res
}

func deviceIDFromStore(state OffsetStore) string {
	if state != nil {
		if id := strings.TrimSpace(state.DeviceID()); id != "" {
			return id
		}
	}
	return "local"
}

// scanJSONLIncremental reads a JSONL file from the last stored byte offset and invokes
// handleLine for each complete JSON line. Partial trailing lines without a newline are
// only consumed if they are valid JSON, preventing data loss on concurrent writes.
func scanJSONLIncremental(ctx context.Context, path string, state OffsetStore, records *[]protocol.UsageRecordDTO, handleLine func(line []byte, lineOffset int64) error) error {
	return scanJSONLIncrementalFiltered(ctx, path, state, records, nil, handleLine)
}

// scanJSONLIncrementalFiltered behaves like scanJSONLIncremental but skips invoking
// handleLine when prefilter is non-nil and returns false for the trimmed line.
// Offsets still advance past skipped complete lines.
func scanJSONLIncrementalFiltered(ctx context.Context, path string, state OffsetStore, records *[]protocol.UsageRecordDTO, prefilter func([]byte) bool, handleLine func(line []byte, lineOffset int64) error) error {
	return scanTrackedFile(ctx, path, state, records, func() error {
		return scanJSONLIncrementalFilteredWithLimit(ctx, path, state, maxJSONLLineBytes, prefilter, handleLine)
	})
}

func scanTrackedFile(ctx context.Context, path string, state OffsetStore, records *[]protocol.UsageRecordDTO, scan func() error) error {
	checkpoint, tracked := state.(*store.Checkpoint)
	if tracked && !checkpoint.CanReadFile(path) {
		return nil
	}
	before := len(*records)
	err := scan()
	if tracked && len(*records) > before {
		checkpoint.ClaimFile(path)
	}
	noteReadFailure(ctx, state, path, err)
	return err
}

func resumeJSONLOffset(state OffsetStore, path string, size int64) int64 {
	if state == nil {
		return 0
	}
	offset := state.GetOffset(path)
	if offset < 0 || offset > size {
		state.SetOffset(path, 0)
		return 0
	}
	return offset
}

func scanJSONLIncrementalFilteredWithLimit(ctx context.Context, path string, state OffsetStore, maxLineBytes int, prefilter func([]byte) bool, handleLine func(line []byte, lineOffset int64) error) error {
	if maxLineBytes <= 0 {
		maxLineBytes = maxJSONLLineBytes
	}
	// Fast path: stat before open so unchanged historical JSONL files avoid open/close syscalls.
	if state != nil {
		if stInfo, stErr := os.Stat(path); stErr == nil {
			if off := state.GetOffset(path); off > 0 && off == stInfo.Size() {
				return nil
			}
		}
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return err
	}

	startOffset := resumeJSONLOffset(state, path, info.Size())
	if startOffset == info.Size() {
		return nil
	}

	if _, err := f.Seek(startOffset, io.SeekStart); err != nil {
		return err
	}

	reader := acquireJSONLReader(f)
	defer releaseJSONLReader(reader)
	curOffset := startOffset

	for {
		if err := ctx.Err(); err != nil {
			break
		}
		line, n, oversized, hasNewline, readErr := readLineBounded(reader, maxLineBytes)
		if n > 0 {
			if oversized {
				// Skip oversized line while advancing offset so we don't stall.
				curOffset += n
			} else {
				trimmed := bytes.TrimSpace(line)
				if !hasNewline && len(trimmed) > 0 && !json.Valid(trimmed) {
					// Incomplete line at EOF; do not advance offset past it.
					break
				}
				lineStart := curOffset
				curOffset += n
				if len(trimmed) > 0 && (prefilter == nil || prefilter(trimmed)) {
					if err := handleLine(trimmed, lineStart); err != nil {
						return err
					}
				}
			}
		}
		if readErr != nil {
			if readErr == io.EOF {
				break
			}
			return readErr
		}
	}

	if state != nil && curOffset != startOffset {
		state.SetOffset(path, curOffset)
	}
	return nil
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
