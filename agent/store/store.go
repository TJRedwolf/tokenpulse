package store

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/TJRedwolf/tokenpulse/agent/internal/fileperm"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

const (
	// DefaultMaxQueueSize bounds the offline pending queue to prevent unbounded disk growth.
	DefaultMaxQueueSize = 100000
	maxDailyHistoryDays = 30
	// Legacy baselines and active OTLP streams each have their own quota.
	maxPersistedOTLPWatermarks  = 5000
	maxPersistedLocalWatermarks = 15000
	maxPersistedWatermarks      = maxPersistedLocalWatermarks + 2*maxPersistedOTLPWatermarks
	maxPersistedOffsets         = 100000
	watermarkTTL                = 30 * 24 * time.Hour
)

// FileOffset tracks the last processed byte or size offset for an individual log file.
type FileOffset struct {
	Reader    string    `json:"reader,omitempty"`
	Offset    int64     `json:"offset"`
	UpdatedAt time.Time `json:"updated_at"`
}

// TokenWatermark stores cumulative token watermarks across agent restarts.
type TokenWatermark struct {
	SampleUnixNano int64     `json:"sample_unix_nano,omitempty"`
	Input          int64     `json:"in,omitempty"`
	Output         int64     `json:"out,omitempty"`
	CacheRead      int64     `json:"cr,omitempty"`
	CacheWrite     int64     `json:"cw,omitempty"`
	Total          int64     `json:"total,omitempty"`
	UpdatedAt      time.Time `json:"updated_at"`

	// A scoped OTLP total established without a timestamp during migration.
	UntimedBaseline bool `json:"untimed_baseline,omitempty"`
}

type persistedState struct {
	DeviceID         string                    `json:"device_id"`
	TargetHash       string                    `json:"target_hash,omitempty"`
	HubDeviceHash    string                    `json:"hub_device_hash,omitempty"`
	Offsets          map[string]FileOffset     `json:"offsets,omitempty"`
	FileFingerprints map[string]string         `json:"file_fingerprints,omitempty"`
	Watermarks       map[string]TokenWatermark `json:"watermarks,omitempty"`
	Queue            []protocol.UsageRecordDTO `json:"queue,omitempty"`
	DailySent        map[string]int64          `json:"daily_sent,omitempty"`
}

// Store is a thread-safe, atomic local JSON state store for incremental file offsets,
// bounded offline record queueing, and daily upload counters.
type Store struct {
	mu           sync.Mutex
	saveMu       sync.Mutex
	path         string
	maxQueueSize int
	state        persistedState
	headSeq      uint64
	ackedPrefix  int
	version      uint64
	savedVersion uint64
	savedOnce    bool
	dirty        bool
	nowFn        func() time.Time
}

// Open loads or initializes a Store at the given file path.
func Open(path string) (*Store, error) {
	return OpenWithMaxQueue(path, DefaultMaxQueueSize)
}

// OpenWithMaxQueue loads or initializes a Store with a custom bounded offline queue size.
func OpenWithMaxQueue(path string, maxQueue int) (*Store, error) {
	if maxQueue <= 0 {
		maxQueue = DefaultMaxQueueSize
	}
	s := &Store{
		path:         path,
		maxQueueSize: maxQueue,
		nowFn:        time.Now,
		state: persistedState{
			Offsets:    make(map[string]FileOffset),
			Watermarks: make(map[string]TokenWatermark),
			DailySent:  make(map[string]int64),
		},
	}

	data, err := os.ReadFile(path)
	if err == nil {
		if len(data) > 0 {
			if err := json.Unmarshal(data, &s.state); err != nil {
				backupPath, renameErr := backupCorruptState(path, s.nowFn())
				if renameErr != nil {
					return nil, fmt.Errorf("backup corrupted state file %q: %w", path, renameErr)
				}
				log.Printf("warning: corrupted state file %s (%v); backed up to %s and initializing fresh state", path, err, backupPath)
				s.state = persistedState{
					Offsets:    make(map[string]FileOffset),
					Watermarks: make(map[string]TokenWatermark),
					DailySent:  make(map[string]int64),
				}
				s.version++
				s.dirty = true
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}

	if s.state.Offsets == nil {
		s.state.Offsets = make(map[string]FileOffset)
	}
	if s.state.Watermarks == nil {
		s.state.Watermarks = make(map[string]TokenWatermark)
	}
	if s.state.DailySent == nil {
		s.state.DailySent = make(map[string]int64)
	}
	if s.pruneOrphanFileFingerprintsLocked() {
		s.version++
		s.dirty = true
	}
	if s.pruneOffsetsCapLocked("") {
		s.version++
		s.dirty = true
	}
	if len(s.state.Queue) > s.maxQueueSize {
		excess := len(s.state.Queue) - s.maxQueueSize
		trimmed := make([]protocol.UsageRecordDTO, s.maxQueueSize)
		copy(trimmed, s.state.Queue[excess:])
		s.state.Queue = trimmed
		s.version++
		s.dirty = true
		log.Printf("warning: loaded offline queue exceeded max size (%d), dropped %d oldest records", s.maxQueueSize, excess)
	}
	if s.pruneWatermarksCapLocked("") {
		s.version++
		s.dirty = true
	}
	if s.pruneDailySentLocked(s.nowFn().UTC()) {
		s.version++
		s.dirty = true
	}
	if s.state.DeviceID == "" {
		s.state.DeviceID = generateDeviceID()
		s.version++
		s.dirty = true
	}

	return s, nil
}

func generateDeviceID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "dev-" + hex.EncodeToString([]byte(time.Now().Format("20060102150405")))
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return hex.EncodeToString(b[:4]) + "-" +
		hex.EncodeToString(b[4:6]) + "-" +
		hex.EncodeToString(b[6:8]) + "-" +
		hex.EncodeToString(b[8:10]) + "-" +
		hex.EncodeToString(b[10:16])
}

func backupCorruptState(path string, now time.Time) (string, error) {
	base := fmt.Sprintf("%s.corrupt.%d", path, now.Unix())
	for suffix := 0; ; suffix++ {
		backupPath := base
		if suffix > 0 {
			backupPath = fmt.Sprintf("%s.%d", base, suffix)
		}
		_, statErr := os.Lstat(backupPath)
		if errors.Is(statErr, os.ErrNotExist) {
			if err := os.Rename(path, backupPath); err != nil {
				return "", err
			}
			return backupPath, nil
		}
		if statErr != nil {
			return "", statErr
		}
	}
}

// DeviceID returns the persistent device identifier.
func (s *Store) DeviceID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.DeviceID
}

// Dirty reports whether the store has unsaved changes since the last Save.
func (s *Store) Dirty() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dirty
}

// SetDeviceID overrides the stored device identifier.
func (s *Store) SetDeviceID(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id != "" && s.state.DeviceID != id {
		s.state.DeviceID = id
		s.version++
		s.dirty = true
	}
}

func (state *persistedState) canInitializeTarget() bool {
	return state.HubDeviceHash == "" && len(state.Queue) == 0 && len(state.DailySent) == 0 &&
		len(state.Offsets) == 0 && len(state.Watermarks) == 0
}

func (st *Store) CanInitializeTarget() bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.state.canInitializeTarget()
}

func (s *Store) BindTarget(targetHash string) bool {
	if targetHash == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.TargetHash == targetHash {
		return false
	}
	if s.state.TargetHash == "" || s.state.canInitializeTarget() {
		s.state.TargetHash = targetHash
		s.version++
		s.dirty = true
		return false
	}
	return true
}

func (st *Store) ConfirmTarget(targetHash, hubDeviceHash string) (bool, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if targetHash == "" || hubDeviceHash == "" {
		return false, errors.New("Hub did not confirm the device identity")
	}
	if st.state.HubDeviceHash == "" && st.state.TargetHash != targetHash {
		return false, errors.New("previous device identity unknown; connect with the original credentials before rotating")
	}
	if st.state.HubDeviceHash != "" && st.state.HubDeviceHash != hubDeviceHash {
		return false, errors.New("saved state belongs to another Hub or device")
	}
	if st.state.TargetHash == targetHash && st.state.HubDeviceHash == hubDeviceHash {
		return false, nil
	}
	st.state.TargetHash = targetHash
	st.state.HubDeviceHash = hubDeviceHash
	st.version++
	st.dirty = true
	return true, nil
}

// GetOffset returns the stored byte/size offset for path (0 if unseen).
func (s *Store) GetOffset(path string) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if fo, ok := s.state.Offsets[path]; ok {
		return fo.Offset
	}
	return 0
}

// SetOffset updates the stored byte/size offset for path.
func (s *Store) SetOffset(path string, offset int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.setOffsetLocked(path, offset)
}

func (s *Store) GetFileFingerprint(path string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.FileFingerprints[path]
}

func (s *Store) SetFileFingerprint(path, fingerprint string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.setFileFingerprintLocked(path, fingerprint)
}

func (s *Store) setFileFingerprintLocked(path, fingerprint string) {
	if path == "" || fingerprint == "" {
		return
	}
	if _, ok := s.state.Offsets[path]; !ok {
		if _, exists := s.state.FileFingerprints[path]; exists {
			delete(s.state.FileFingerprints, path)
			if len(s.state.FileFingerprints) == 0 {
				s.state.FileFingerprints = nil
			}
			s.version++
			s.dirty = true
		}
		return
	}
	if s.state.FileFingerprints[path] == fingerprint {
		return
	}
	if s.state.FileFingerprints == nil {
		s.state.FileFingerprints = make(map[string]string)
	}
	s.state.FileFingerprints[path] = fingerprint
	s.version++
	s.dirty = true
}

func (s *Store) setOffsetLocked(path string, offset int64) {
	if offset < 0 {
		offset = 0
	}
	if prev, ok := s.state.Offsets[path]; ok && prev.Offset == offset {
		return
	}
	s.state.Offsets[path] = FileOffset{
		Offset:    offset,
		UpdatedAt: s.nowFn().UTC(),
	}
	s.pruneOffsetsCapLocked(path)
	s.version++
	s.dirty = true
}

func (s *Store) pruneOffsetsCapLocked(keepKey string) bool {
	if len(s.state.Offsets) <= maxPersistedOffsets {
		return false
	}
	targetEvict := len(s.state.Offsets) - maxPersistedOffsets + maxPersistedOffsets/10
	type offAge struct {
		key string
		at  time.Time
	}
	items := make([]offAge, 0, len(s.state.Offsets)-1)
	for k, v := range s.state.Offsets {
		if k != keepKey {
			items = append(items, offAge{key: k, at: v.UpdatedAt})
		}
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].at.Before(items[j].at)
	})
	for i := 0; i < targetEvict && i < len(items); i++ {
		delete(s.state.Offsets, items[i].key)
	}
	s.pruneOrphanFileFingerprintsLocked()
	return true
}

func (s *Store) pruneOrphanFileFingerprintsLocked() bool {
	changed := false
	for key := range s.state.FileFingerprints {
		if _, ok := s.state.Offsets[key]; !ok {
			delete(s.state.FileFingerprints, key)
			changed = true
		}
	}
	if changed && len(s.state.FileFingerprints) == 0 {
		s.state.FileFingerprints = nil
	}
	return changed
}

// GetWatermark returns the persisted cumulative token watermark for a key.
func (s *Store) GetWatermark(key string) (TokenWatermark, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	wm, ok := s.state.Watermarks[key]
	return wm, ok
}

// SetWatermark stores a cumulative token watermark and bounds map growth.
func (s *Store) SetWatermark(key string, wm TokenWatermark) {
	if key == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.setWatermarkLocked(key, wm)
	s.pruneWatermarksCapLocked(key)
}

func (s *Store) setWatermarkLocked(key string, wm TokenWatermark) {
	if s.state.Watermarks == nil {
		s.state.Watermarks = make(map[string]TokenWatermark)
	}
	wm.UpdatedAt = s.nowFn().UTC()
	s.state.Watermarks[key] = wm
	s.version++
	s.dirty = true
}

const (
	localWatermarks = iota
	legacyOTLPWatermarks
	scopedOTLPWatermarks
)

func watermarkPartition(key string) int {
	if !strings.HasPrefix(key, "otlp:") {
		return localWatermarks
	}
	// New OTLP keys include the separator even when the scope is empty.
	if strings.Contains(key, "#") {
		return scopedOTLPWatermarks
	}
	return legacyOTLPWatermarks
}

func (s *Store) pruneWatermarksCapLocked(keepKey string) bool {
	if len(s.state.Watermarks) <= maxPersistedOTLPWatermarks {
		return false
	}
	limits := [...]int{
		localWatermarks:      maxPersistedLocalWatermarks,
		legacyOTLPWatermarks: maxPersistedOTLPWatermarks,
		scopedOTLPWatermarks: maxPersistedOTLPWatermarks,
	}
	var counts [len(limits)]int
	for k := range s.state.Watermarks {
		counts[watermarkPartition(k)]++
	}
	changed := false
	for partition, capLimit := range limits {
		partCount := counts[partition]
		if partCount <= capLimit {
			continue
		}

		// Evict the oldest 10% within the same partition so OTLP can never evict local adapter watermarks.
		targetEvict := partCount - capLimit + capLimit/10
		type wmAge struct {
			key string
			at  time.Time
		}
		items := make([]wmAge, 0, partCount)
		for k, v := range s.state.Watermarks {
			if k != keepKey && watermarkPartition(k) == partition {
				items = append(items, wmAge{key: k, at: v.UpdatedAt})
			}
		}
		sort.Slice(items, func(i, j int) bool {
			return items[i].at.Before(items[j].at)
		})
		for i := 0; i < targetEvict && i < len(items); i++ {
			delete(s.state.Watermarks, items[i].key)
			changed = true
		}
	}
	return changed
}

// ScanScope determines how a collector resumes legacy files and handles shared roots.
type ScanScope int

const (
	DefaultRoots ScanScope = iota
	ToolRoots
	SharedRoots
)

// Checkpoint stages one collector's progress until its records are queued.
// A checkpoint belongs to a single collection pass.
type Checkpoint struct {
	store        *Store
	tool         string
	scope        ScanScope
	claimed      map[string]bool
	offsets      map[string]int64
	fingerprints map[string]string
	watermarks   map[string]TokenWatermark
	onFileCommit []func()
}

// NewMemoryCheckpoints shares reader ownership across dry-run collections without
// opening a state path or exposing Save. Commit(nil) retains progress only.
func NewMemoryCheckpoints(deviceID string) func(string, ScanScope) *Checkpoint {
	s := &Store{
		nowFn:        time.Now,
		maxQueueSize: DefaultMaxQueueSize,
		state:        persistedState{DeviceID: deviceID, Offsets: make(map[string]FileOffset)},
	}
	return s.BeginCollection
}

func (s *Store) BeginCollection(tool string, scope ScanScope) *Checkpoint {
	return &Checkpoint{store: s, tool: tool, scope: scope, offsets: make(map[string]int64), fingerprints: make(map[string]string), watermarks: make(map[string]TokenWatermark)}
}

// CanReadFile lets the first built-in parser that actually found usage own a shared file.
func (c *Checkpoint) CanReadFile(path string) bool {
	if c.scope != SharedRoots {
		return true
	}
	c.store.mu.Lock()
	defer c.store.mu.Unlock()
	owner := c.store.state.Offsets[path].Reader
	return owner == "" || owner == c.tool
}

func (checkpoint *Checkpoint) CanDiagnoseFile(path string) bool {
	if checkpoint.scope != SharedRoots || checkpoint.claimed[path] {
		return true
	}
	checkpoint.store.mu.Lock()
	defer checkpoint.store.mu.Unlock()
	return checkpoint.store.state.Offsets[path].Reader == checkpoint.tool
}

func (c *Checkpoint) ClaimFile(path string) {
	if c.scope == SharedRoots {
		if c.claimed == nil {
			c.claimed = make(map[string]bool)
		}
		c.claimed[path] = true
	}
}

func (c *Checkpoint) DeviceID() string { return c.store.DeviceID() }

func (c *Checkpoint) GetOffset(path string) int64 {
	if off, ok := c.offsets[path]; ok {
		return off
	}
	c.store.mu.Lock()
	defer c.store.mu.Unlock()
	entry, ok := c.store.state.Offsets[c.tool+"\x00"+path]
	if !ok && c.scope == DefaultRoots {
		legacy := c.store.state.Offsets[path]
		if legacy.Reader == "" || legacy.Reader == c.tool {
			entry = legacy
		}
	}
	return entry.Offset
}

func (c *Checkpoint) SetOffset(path string, offset int64) { c.offsets[path] = offset }

func (c *Checkpoint) GetFileFingerprint(path string) string {
	if fingerprint, ok := c.fingerprints[path]; ok {
		return fingerprint
	}
	c.store.mu.Lock()
	defer c.store.mu.Unlock()
	fingerprint, ok := c.store.state.FileFingerprints[c.tool+"\x00"+path]
	if !ok && c.scope == DefaultRoots {
		fingerprint = c.store.state.FileFingerprints[path]
	}
	return fingerprint
}

func (c *Checkpoint) SetFileFingerprint(path, fingerprint string) {
	if path != "" && fingerprint != "" {
		c.fingerprints[path] = fingerprint
	}
}

func (c *Checkpoint) GetWatermark(key string) (TokenWatermark, bool) {
	if wm, ok := c.watermarks[key]; ok {
		return wm, true
	}
	return c.store.GetWatermark(key)
}

func (c *Checkpoint) SetWatermark(key string, wm TokenWatermark) {
	if key != "" {
		c.watermarks[key] = wm
	}
}

// OnFileCommit publishes a collector's in-memory file cache only after its
// offsets and records have been committed together. Discarding the pass drops it.
func (c *Checkpoint) OnFileCommit(publish func()) {
	c.onFileCommit = append(c.onFileCommit, publish)
}

func (c *Checkpoint) Commit(records []protocol.UsageRecordDTO) {
	s := c.store
	s.mu.Lock()
	s.enqueueLocked(records)
	for path, offset := range c.offsets {
		s.setOffsetLocked(c.tool+"\x00"+path, offset)
	}
	for path, fingerprint := range c.fingerprints {
		s.setFileFingerprintLocked(c.tool+"\x00"+path, fingerprint)
	}
	for path := range c.claimed {
		entry := s.state.Offsets[path]
		if entry.Reader == "" {
			entry.Reader, entry.UpdatedAt = c.tool, s.nowFn().UTC()
			s.state.Offsets[path] = entry
			s.pruneOffsetsCapLocked(path)
			s.version++
			s.dirty = true
		}
	}
	// Sweep once per file batch, never once per offset or reader claim.
	if (len(c.offsets) > 0 || len(c.claimed) > 0) && s.pruneOrphanFileFingerprintsLocked() {
		s.version++
		s.dirty = true
	}
	var lastWatermark string
	for key, wm := range c.watermarks {
		s.setWatermarkLocked(key, wm)
		lastWatermark = key
	}
	if lastWatermark != "" {
		s.pruneWatermarksCapLocked(lastWatermark)
	}
	s.mu.Unlock()
	for _, publish := range c.onFileCommit {
		publish()
	}
	c.onFileCommit = nil
}

// PruneMissingOffsets removes offset entries whose file paths no longer exist on disk,
// and prunes stale watermarks (missing file-backed keys or expired anonymous stream keys).
// Returns the number of pruned entries.
func (s *Store) PruneMissingOffsets() int {
	s.mu.Lock()
	offsetSnapshot := maps.Clone(s.state.Offsets)
	paths := make([]string, 0, len(offsetSnapshot))
	for p := range offsetSnapshot {
		paths = append(paths, p)
	}
	fingerprintChanged := s.pruneOrphanFileFingerprintsLocked()
	wmSnapshot := maps.Clone(s.state.Watermarks)
	now := s.nowFn().UTC()
	s.mu.Unlock()

	var missingOffsets []string
	for _, p := range paths {
		path := p[strings.LastIndexByte(p, 0)+1:]
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			missingOffsets = append(missingOffsets, p)
		}
	}

	var staleWatermarks []string
	for k, watermark := range wmSnapshot {
		if fp, ok := extractWatermarkFilePath(k); ok {
			if _, err := os.Stat(fp); errors.Is(err, os.ErrNotExist) {
				staleWatermarks = append(staleWatermarks, k)
			}
		} else if !strings.HasPrefix(k, "cline-meta:") && !watermark.UpdatedAt.IsZero() && now.Sub(watermark.UpdatedAt) > watermarkTTL {
			staleWatermarks = append(staleWatermarks, k)
		}
	}

	if len(missingOffsets) == 0 && len(staleWatermarks) == 0 && !fingerprintChanged {
		return 0
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	pruned := 0
	for _, p := range missingOffsets {
		snapshot, snapshotOK := offsetSnapshot[p]
		current, currentOK := s.state.Offsets[p]
		if !snapshotOK || !currentOK || current != snapshot {
			continue
		}
		delete(s.state.Offsets, p)
		pruned++
		if _, ok := s.state.FileFingerprints[p]; ok {
			delete(s.state.FileFingerprints, p)
			fingerprintChanged = true
		}
	}
	for _, k := range staleWatermarks {
		if cur, ok := s.state.Watermarks[k]; ok && cur == wmSnapshot[k] {
			delete(s.state.Watermarks, k)
			pruned++
		}
	}
	if s.pruneOrphanFileFingerprintsLocked() {
		fingerprintChanged = true
	}
	if fingerprintChanged && len(s.state.FileFingerprints) == 0 {
		s.state.FileFingerprints = nil
	}
	if pruned > 0 || fingerprintChanged {
		s.version++
		s.dirty = true
	}
	return pruned
}

func extractWatermarkFilePath(key string) (string, bool) {
	if tool, path, found := strings.Cut(key, ":"); found {
		switch tool {
		case "droid", "dsh", "codebuddy-ide", "grok":
			return path, path != ""
		case "cursor", "goose", "hermes", "zed":
			volume := filepath.VolumeName(path)
			file, _, hasSession := strings.Cut(path[len(volume):], ":")
			return volume + file, hasSession && file != ""
		}
	}
	// Keys formatted as "<scope>\x00<filepath>" or "<tool>|<filepath>|..."
	if idx := strings.LastIndexByte(key, 0); idx >= 0 {
		cand := key[idx+1:]
		if filepath.IsAbs(cand) {
			return cand, true
		}
	}
	if parts := strings.Split(key, "|"); len(parts) >= 2 {
		for _, part := range parts {
			if filepath.IsAbs(part) {
				return part, true
			}
		}
	}
	if filepath.IsAbs(key) {
		return key, true
	}
	return "", false
}

// Enqueue appends records to the offline pending queue, dropping the oldest entries
// if the queue exceeds maxQueueSize.
func (s *Store) Enqueue(records []protocol.UsageRecordDTO) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.enqueueLocked(records)
}

func (s *Store) enqueueLocked(records []protocol.UsageRecordDTO) {
	if len(records) == 0 {
		return
	}

	total := len(s.state.Queue) + len(records)
	if total > s.maxQueueSize {
		keepIncoming := min(len(records), s.maxQueueSize)
		keepQueued := s.maxQueueSize - keepIncoming
		trimmed := make([]protocol.UsageRecordDTO, s.maxQueueSize)
		copy(trimmed[:keepQueued], s.state.Queue[len(s.state.Queue)-keepQueued:])
		copy(trimmed[keepQueued:], records[len(records)-keepIncoming:])
		s.state.Queue = trimmed
		s.ackedPrefix = 0
		excess := total - s.maxQueueSize
		s.headSeq += uint64(excess)
		log.Printf("warning: offline queue exceeded max size (%d), dropped %d oldest records", s.maxQueueSize, excess)
	} else {
		if len(records) > cap(s.state.Queue)-len(s.state.Queue) {
			s.ackedPrefix = 0 // append will allocate new storage
		}
		s.state.Queue = append(s.state.Queue, records...)
	}
	s.version++
	s.dirty = true
}

// PeekBatch returns up to limit queued records without removing them.
func (s *Store) PeekBatch(limit int) []protocol.UsageRecordDTO {
	batch, _ := s.PeekBatchWithToken(limit)
	return batch
}

// PeekBatchWithToken returns up to limit queued records along with the current queue head
// sequence token, allowing AckBatchToken to avoid deleting unsent records if concurrent
// Enqueue overflow truncation occurred while an upload was in-flight.
func (s *Store) PeekBatchWithToken(limit int) ([]protocol.UsageRecordDTO, uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.state.Queue) == 0 || limit <= 0 {
		return nil, s.headSeq
	}
	n := limit
	if n > len(s.state.Queue) {
		n = len(s.state.Queue)
	}
	out := make([]protocol.UsageRecordDTO, n)
	copy(out, s.state.Queue[:n])
	return out, s.headSeq
}

// AckBatch removes up to n records from the front of the offline queue.
func (s *Store) AckBatch(n int) {
	if n <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ackLocked(n)
}

// AckBatchToken removes up to count records that were peeked at head sequence token,
// compensating for any front-truncation that occurred since the peek.
func (s *Store) AckBatchToken(token uint64, count int) {
	if count <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.headSeq < token {
		return
	}
	dropped := s.headSeq - token
	if dropped >= uint64(count) {
		return
	}
	s.ackLocked(count - int(dropped))
}

func (s *Store) ackLocked(n int) {
	if n <= 0 || len(s.state.Queue) == 0 {
		return
	}
	if n >= len(s.state.Queue) {
		s.headSeq += uint64(len(s.state.Queue))
		s.state.Queue = nil
		s.ackedPrefix = 0
		s.version++
		s.dirty = true
		return
	}
	clear(s.state.Queue[:n])
	s.state.Queue = s.state.Queue[n:]
	s.ackedPrefix += n
	// Release a mostly empty large backing array without copying on each ACK.
	if s.ackedPrefix >= 4096 && s.ackedPrefix/3 >= len(s.state.Queue) {
		s.state.Queue = slices.Clone(s.state.Queue)
		s.ackedPrefix = 0
	}
	s.headSeq += uint64(n)
	s.version++
	s.dirty = true
}

// MaxQueueSize returns the configured maximum size of the offline pending queue.
func (s *Store) MaxQueueSize() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.maxQueueSize
}

// QueueLen returns the number of pending records in the offline queue.
func (s *Store) QueueLen() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.state.Queue)
}

// RecordSent increments today's uploaded record counter and prunes stale daily buckets.
func (s *Store) RecordSent(count int) {
	if count <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.nowFn().UTC()
	if s.state.DailySent == nil {
		s.state.DailySent = make(map[string]int64)
	}
	today := now.Format("2006-01-02")
	s.state.DailySent[today] += int64(count)
	s.pruneDailySentLocked(now)
	s.version++
	s.dirty = true
}

func (s *Store) pruneDailySentLocked(now time.Time) bool {
	if len(s.state.DailySent) == 0 {
		return false
	}
	now = now.UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	cutoff := today.AddDate(0, 0, -maxDailyHistoryDays)
	changed := false
	for day := range s.state.DailySent {
		parsed, err := time.ParseInLocation("2006-01-02", day, time.UTC)
		if err != nil || parsed.Before(cutoff) || parsed.After(today) {
			delete(s.state.DailySent, day)
			changed = true
		}
	}
	return changed
}

// TodaySent returns the number of records uploaded today (UTC).
func (s *Store) TodaySent() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	today := s.nowFn().UTC().Format("2006-01-02")
	return s.state.DailySent[today]
}

func (s *Store) cloneStateLocked() persistedState {
	snap := persistedState{
		DeviceID:      s.state.DeviceID,
		TargetHash:    s.state.TargetHash,
		HubDeviceHash: s.state.HubDeviceHash,
	}
	if len(s.state.Offsets) > 0 {
		snap.Offsets = maps.Clone(s.state.Offsets)
	}
	if len(s.state.FileFingerprints) > 0 {
		snap.FileFingerprints = maps.Clone(s.state.FileFingerprints)
	}
	if len(s.state.Watermarks) > 0 {
		snap.Watermarks = maps.Clone(s.state.Watermarks)
	}
	if len(s.state.Queue) > 0 {
		snap.Queue = slices.Clone(s.state.Queue)
	}
	if len(s.state.DailySent) > 0 {
		snap.DailySent = maps.Clone(s.state.DailySent)
	}
	return snap
}

// Save atomically persists the current state to disk with 0600 permissions.
// JSON streaming happens outside s.mu so large offline queues do not stall collectors or receivers.
// Concurrent callers coalesce via version-based group commit while still guaranteeing durability before returning.
func (s *Store) Save() error {
	s.saveMu.Lock()
	defer s.saveMu.Unlock()

	s.mu.Lock()
	if s.savedOnce && !s.dirty && s.savedVersion == s.version {
		s.mu.Unlock()
		return nil
	}
	snapVersion := s.version
	snap := s.cloneStateLocked()
	s.mu.Unlock()

	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := fileperm.RestrictDirOwnerOnly(dir); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(dir, "state-*.json.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		_ = os.Remove(tmpName)
	}()

	if err := fileperm.RestrictOwnerOnly(tmp); err != nil {
		_ = tmp.Close()
		return err
	}
	bw := bufio.NewWriterSize(tmp, 64*1024)
	enc := json.NewEncoder(bw)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(snap); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := bw.Flush(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	var renameErr error
	for attempt := 0; attempt < 3; attempt++ {
		renameErr = os.Rename(tmpName, s.path)
		if renameErr == nil {
			break
		}
		time.Sleep(time.Duration(attempt+1) * 20 * time.Millisecond)
	}
	if renameErr != nil {
		return renameErr
	}
	if err := syncStateDir(dir); err != nil {
		return err
	}
	s.mu.Lock()
	s.savedOnce = true
	s.savedVersion = snapVersion
	s.dirty = s.version != snapVersion
	s.mu.Unlock()
	return nil
}

func syncStateDir(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	syncErr := f.Sync()
	closeErr := f.Close()
	if syncErr != nil {
		return syncErr
	}
	return closeErr
}
