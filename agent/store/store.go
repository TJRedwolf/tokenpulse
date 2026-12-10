package store

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

const (
	// DefaultMaxQueueSize bounds the offline pending queue to prevent unbounded disk growth.
	DefaultMaxQueueSize    = 100000
	maxDailyHistoryDays    = 30
	maxPersistedWatermarks = 20000
)

// FileOffset tracks the last processed byte or size offset for an individual log file.
type FileOffset struct {
	Offset    int64     `json:"offset"`
	UpdatedAt time.Time `json:"updated_at"`
}

// TokenWatermark stores cumulative token watermarks across agent restarts.
type TokenWatermark struct {
	Input      int64     `json:"in,omitempty"`
	Output     int64     `json:"out,omitempty"`
	CacheRead  int64     `json:"cr,omitempty"`
	CacheWrite int64     `json:"cw,omitempty"`
	Total      int64     `json:"total,omitempty"`
	UpdatedAt  time.Time `json:"updated_at"`
}

type persistedState struct {
	DeviceID   string                    `json:"device_id"`
	TargetHash string                    `json:"target_hash,omitempty"`
	Offsets    map[string]FileOffset     `json:"offsets,omitempty"`
	Watermarks map[string]TokenWatermark `json:"watermarks,omitempty"`
	Queue      []protocol.UsageRecordDTO `json:"queue,omitempty"`
	DailySent  map[string]int64          `json:"daily_sent,omitempty"`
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
	version      uint64
	savedVersion uint64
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
				backupPath := fmt.Sprintf("%s.corrupt.%d", path, s.nowFn().Unix())
				if renameErr := os.Rename(path, backupPath); renameErr != nil {
					log.Printf("warning: corrupted state file %s (%v); failed to rename to %s: %v; initializing fresh state", path, err, backupPath, renameErr)
				} else {
					log.Printf("warning: corrupted state file %s (%v); backed up to %s and initializing fresh state", path, err, backupPath)
				}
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

// BindTarget binds the store to a one-way hash of (HubURL, DeviceToken).
// On legacy state (empty TargetHash) it records the hash without clearing offsets.
// If TargetHash changes (e.g. reinstalled against a new Hub or device token), it resets
// offsets, pending queue, daily counters, and rotates DeviceID so historical logs backfill cleanly.
func (s *Store) BindTarget(targetHash string) bool {
	if targetHash == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.TargetHash == "" {
		s.state.TargetHash = targetHash
		s.version++
		s.dirty = true
		return false
	}
	if s.state.TargetHash == targetHash {
		return false
	}
	s.state.Offsets = make(map[string]FileOffset)
	s.state.Watermarks = make(map[string]TokenWatermark)
	s.state.Queue = nil
	s.state.DailySent = make(map[string]int64)
	s.headSeq = 0
	s.state.DeviceID = generateDeviceID()
	s.state.TargetHash = targetHash
	s.version++
	s.dirty = true
	return true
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
	s.version++
	s.dirty = true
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
	if s.state.Watermarks == nil {
		s.state.Watermarks = make(map[string]TokenWatermark)
	}
	wm.UpdatedAt = s.nowFn().UTC()
	s.state.Watermarks[key] = wm
	if len(s.state.Watermarks) > maxPersistedWatermarks {
		// Evict the oldest 10% to avoid pruning on every single write.
		targetEvict := len(s.state.Watermarks) - maxPersistedWatermarks + maxPersistedWatermarks/10
		for i := 0; i < targetEvict && len(s.state.Watermarks) > 0; i++ {
			var oldestKey string
			var oldestTime time.Time
			first := true
			for k, v := range s.state.Watermarks {
				if k == key {
					continue
				}
				if first || v.UpdatedAt.Before(oldestTime) {
					oldestKey = k
					oldestTime = v.UpdatedAt
					first = false
				}
			}
			if oldestKey == "" {
				break
			}
			delete(s.state.Watermarks, oldestKey)
		}
	}
	s.version++
	s.dirty = true
}

// PruneMissingOffsets removes offset entries whose file paths no longer exist on disk.
// Returns the number of pruned entries.
func (s *Store) PruneMissingOffsets() int {
	s.mu.Lock()
	paths := make([]string, 0, len(s.state.Offsets))
	for p := range s.state.Offsets {
		paths = append(paths, p)
	}
	s.mu.Unlock()

	var missing []string
	for _, p := range paths {
		if _, err := os.Stat(p); errors.Is(err, os.ErrNotExist) {
			missing = append(missing, p)
		}
	}
	if len(missing) == 0 {
		return 0
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	pruned := 0
	for _, p := range missing {
		if _, ok := s.state.Offsets[p]; ok {
			delete(s.state.Offsets, p)
			pruned++
		}
	}
	if pruned > 0 {
		s.version++
		s.dirty = true
	}
	return pruned
}

// Enqueue appends records to the offline pending queue, dropping the oldest entries
// if the queue exceeds maxQueueSize.
func (s *Store) Enqueue(records []protocol.UsageRecordDTO) {
	if len(records) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	s.state.Queue = append(s.state.Queue, records...)
	if len(s.state.Queue) > s.maxQueueSize {
		excess := len(s.state.Queue) - s.maxQueueSize
		// Copy into a new slice so dropped backing array memory can be reclaimed.
		trimmed := make([]protocol.UsageRecordDTO, s.maxQueueSize)
		copy(trimmed, s.state.Queue[excess:])
		s.state.Queue = trimmed
		s.headSeq += uint64(excess)
		log.Printf("warning: offline queue exceeded max size (%d), dropped %d oldest records", s.maxQueueSize, excess)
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
		s.version++
		s.dirty = true
		return
	}
	remaining := len(s.state.Queue) - n
	next := make([]protocol.UsageRecordDTO, remaining)
	copy(next, s.state.Queue[n:])
	s.state.Queue = next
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
	today := now.Format("2006-01-02")
	s.state.DailySent[today] += int64(count)

	cutoff := now.AddDate(0, 0, -maxDailyHistoryDays).Format("2006-01-02")
	for day := range s.state.DailySent {
		if day < cutoff {
			delete(s.state.DailySent, day)
		}
	}
	s.version++
	s.dirty = true
}

// TodaySent returns the number of records uploaded today (UTC).
func (s *Store) TodaySent() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	today := s.nowFn().UTC().Format("2006-01-02")
	return s.state.DailySent[today]
}

// Save atomically persists the current state to disk with 0600 permissions.
func (s *Store) Save() error {
	s.saveMu.Lock()
	defer s.saveMu.Unlock()

	s.mu.Lock()
	snapVersion := s.version
	data, err := json.Marshal(s.state)
	s.mu.Unlock()
	if err != nil {
		return err
	}

	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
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

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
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
	if err := os.Rename(tmpName, s.path); err != nil {
		return err
	}
	s.mu.Lock()
	s.savedVersion = snapVersion
	s.dirty = s.version != s.savedVersion
	s.mu.Unlock()
	return nil
}
