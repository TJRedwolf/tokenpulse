package adapters

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

type grokFileState struct {
	model       string
	lastTotal   int64
	sessionMark int64
}

func grokSessionMark(sid string) int64 {
	// Store only a nonnegative one-way session identifier alongside the cursor.
	hash, _ := strconv.ParseUint(protocol.HashOneWay(sid), 16, 64)
	return int64(hash >> 1)
}

func loadGrokState(state OffsetStore, path string) grokFileState {
	total, ok := loadTotalWatermark(state, "grok:"+path)
	if !ok || total == 0 {
		return grokFileState{}
	}
	return grokFileState{lastTotal: total, sessionMark: state.GetOffset("grok-session\x00" + path)}
}

func (s grokFileState) save(state OffsetStore, path string) {
	if state != nil {
		saveTotalWatermark(state, "grok:"+path, s.lastTotal)
		state.SetOffset("grok-session\x00"+path, s.sessionMark)
	}
}

type grokTurns struct {
	previous grokFileState
	records  []protocol.UsageRecordDTO
}

func newGrokTurns(previous grokFileState, previousOffset, size int64) grokTurns {
	// A shorter file starts over even if its new total exceeds the old one.
	if size < previousOffset {
		return grokTurns{}
	}
	return grokTurns{previous: previous}
}

func (t *grokTurns) flush(deviceID, model, session string, mark, baseline, total int64, ts time.Time) {
	if total <= baseline {
		return
	}
	// Earlier turns below the committed total are provisional. If replay reaches
	// that total, discard the historical turns and count only the excess. If it
	// ends below it, the counter rolled back and the new turns stand as-is.
	// A rewritten prefix can contain older sessions before the committed one.
	prev := t.previous
	if prev.lastTotal > 0 && total >= prev.lastTotal &&
		(mark == 0 || prev.sessionMark == 0 || mark == prev.sessionMark) {
		t.records = t.records[:0]
		baseline = max(baseline, prev.lastTotal)
		t.previous = grokFileState{}
	}
	if total > baseline {
		rec, ok := buildRecord(deviceID, protocol.ToolGrok, model, session, fmt.Sprintf("turn-%d", total),
			"", total-baseline, 0, 0, 0, ts)
		if ok {
			t.records = append(t.records, rec)
		}
	}
}

// Session logs normally come from the filesystem. An injected reader consumes
// explicit paths and keeps the same prefix verification and line parser.
type sessionLogReader interface {
	prefix() io.Reader
	readFiltered(context.Context, string, OffsetStore, *[]protocol.UsageRecordDTO, func([]byte) bool, func([]byte, int64) error) error
}

type sessionLogScan struct {
	sessionLogReader
	file  fs.File
	start int64
}

type sessionLogOpener func(context.Context, string, OffsetStore, func()) *sessionLogScan

func (open sessionLogOpener) prepare(ctx context.Context, path string, state OffsetStore, reset func()) *sessionLogScan {
	if open != nil {
		return open(ctx, path, state, reset)
	}
	scan := prepareTrackedJSONL(ctx, path, state, reset)
	if scan == nil {
		return nil
	}
	return &sessionLogScan{scan, scan.file, scan.start}
}

func sessionLogPaths(roots []string, match func(string, fs.DirEntry) bool, explicit bool) ([]string, error) {
	if explicit {
		return roots, nil
	}
	files, _, err := collectMatchingFiles(roots, match)
	return files, err
}

// GrokAdapter is a read-only adapter for Grok Build session updates (~/.grok/sessions/**/updates.jsonl).
type GrokAdapter struct {
	mu    sync.Mutex
	files map[string]grokFileState
	open  sessionLogOpener
}

func (a *GrokAdapter) Name() string {
	return protocol.ToolGrok
}

func grokDefaultRoots() []string {
	var roots []string
	if v := strings.TrimSpace(os.Getenv("GROK_HOME")); v != "" {
		roots = append(roots, filepath.Join(v, "sessions"))
	}
	roots = append(roots, "~/.grok/sessions")
	return roots
}

func isGrokFile(_ string, d fs.DirEntry) bool {
	return !d.IsDir() && strings.EqualFold(d.Name(), "updates.jsonl")
}

func (a *GrokAdapter) Detect(roots []string) DetectResult {
	return detectWithRoots(a.Name(), roots, grokDefaultRoots(), isGrokFile)
}

func (a *GrokAdapter) Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error) {
	resolved := resolveRoots(roots, grokDefaultRoots())
	files, err := sessionLogPaths(resolved, isGrokFile, a.open != nil)
	if err != nil {
		return nil, err
	}

	deviceID := deviceIDFromStore(state)
	var records []protocol.UsageRecordDTO
	active := make(map[string]struct{}, len(files))
	pending := make(map[string]grokFileState, len(files))
	a.mu.Lock()
	maps.Copy(pending, a.files)
	a.mu.Unlock()

	for _, path := range files {
		if ctx.Err() != nil {
			break
		}
		active[path] = struct{}{}
		defaultSession := filepath.Base(filepath.Dir(path))

		var previousOffset int64
		if state != nil {
			previousOffset = state.GetOffset(path)
		}
		var previous grokFileState
		var reset bool
		scan := a.open.prepare(ctx, path, state, func() {
			reset = true
			var ok bool
			previous, ok = pending[path]
			if !ok {
				previous = loadGrokState(state, path)
			}
		})
		if scan == nil {
			if reset { // Reset callback ran for an empty file.
				delete(pending, path)
				if previous.lastTotal > 0 {
					grokFileState{}.save(state, path)
				}
			}
			continue
		}
		rescan := previous.lastTotal > 0
		var replaySize int64
		var previousFingerprint string
		if rescan {
			info, err := scan.file.Stat()
			if err != nil {
				scan.file.Close()
				noteReadFailure(ctx, state, path, err)
				continue
			}
			replaySize = info.Size()
			if fingerprints, ok := state.(fileFingerprintStore); ok {
				previousFingerprint = fingerprints.GetFileFingerprint(path)
			}
		}
		turns := newGrokTurns(previous, previousOffset, replaySize)

		fstate, inMem := pending[path]
		if reset {
			fstate = grokFileState{}
		} else if !inMem {
			fstate = loadGrokState(state, path)
		}
		if fstate.model == "" {
			fstate.model = "grok-unknown"
		}

		hadTotal := fstate.lastTotal > 0 || rescan
		var sawTotal bool
		turnBaseline := fstate.lastTotal
		turnMax := fstate.lastTotal
		turnModel := fstate.model
		turnSession := defaultSession
		var turnTS time.Time

		flushTurn := func() {
			turns.flush(deviceID, turnModel, turnSession, fstate.sessionMark, turnBaseline, turnMax, turnTS)
		}

		readErr := scan.readFiltered(ctx, path, state, &records, func(line []byte) bool {
			return bytes.Contains(line, []byte(`"session/update"`))
		}, func(line []byte, _ int64) error {
			var entry struct {
				Method    string `json:"method"`
				Timestamp any    `json:"timestamp"`
				TS        any    `json:"ts"`
				Params    *struct {
					SessionID   string `json:"sessionId"`
					Timestamp   any    `json:"timestamp"`
					TotalTokens *int64 `json:"totalTokens"`
					Meta        *struct {
						ModelID          string `json:"modelId"`
						TotalTokens      *int64 `json:"totalTokens"`
						AgentTimestampMs any    `json:"agentTimestampMs"`
					} `json:"_meta"`
					Update *struct {
						SessionUpdate string `json:"sessionUpdate"`
						TotalTokens   *int64 `json:"totalTokens"`
						Meta          *struct {
							ModelID          string `json:"modelId"`
							TotalTokens      *int64 `json:"totalTokens"`
							AgentTimestampMs any    `json:"agentTimestampMs"`
						} `json:"_meta"`
					} `json:"update"`
				} `json:"params"`
			}
			if err := json.Unmarshal(line, &entry); err != nil {
				return nil
			}
			if entry.Method != "session/update" || entry.Params == nil {
				return nil
			}

			p := entry.Params
			sid := strings.TrimSpace(p.SessionID)
			if sid == "" {
				sid = defaultSession
			} else {
				mark := grokSessionMark(sid)
				if fstate.sessionMark != 0 && mark != fstate.sessionMark {
					flushTurn()
					fstate = grokFileState{model: "grok-unknown"}
					turnBaseline, turnMax = 0, 0
				}
				fstate.sessionMark = mark
			}
			if p.Update != nil && p.Update.Meta != nil && strings.TrimSpace(p.Update.Meta.ModelID) != "" {
				fstate.model = strings.TrimSpace(p.Update.Meta.ModelID)
			} else if p.Meta != nil && strings.TrimSpace(p.Meta.ModelID) != "" {
				fstate.model = strings.TrimSpace(p.Meta.ModelID)
			}

			var tsVal any
			if p.Meta != nil && p.Meta.AgentTimestampMs != nil {
				tsVal = p.Meta.AgentTimestampMs
			} else if p.Update != nil && p.Update.Meta != nil && p.Update.Meta.AgentTimestampMs != nil {
				tsVal = p.Update.Meta.AgentTimestampMs
			} else if p.Timestamp != nil {
				tsVal = p.Timestamp
			} else if entry.Timestamp != nil {
				tsVal = entry.Timestamp
			} else {
				tsVal = entry.TS
			}
			ts := parseTimestamp(tsVal)

			if p.Update != nil && p.Update.SessionUpdate == "user_message_chunk" {
				flushTurn()
				turnBaseline = fstate.lastTotal
				turnMax = fstate.lastTotal
				turnModel = fstate.model
				turnSession = sid
				turnTS = ts
			}

			var total *int64
			switch {
			case p.Meta != nil && p.Meta.TotalTokens != nil:
				total = p.Meta.TotalTokens
			case p.Update != nil && p.Update.Meta != nil && p.Update.Meta.TotalTokens != nil:
				total = p.Update.Meta.TotalTokens
			case p.Update != nil && p.Update.TotalTokens != nil:
				total = p.Update.TotalTokens
			case p.TotalTokens != nil:
				total = p.TotalTokens
			}
			if total == nil || *total < 0 || *total < fstate.lastTotal {
				return nil
			}
			sawTotal = true
			if *total > turnMax {
				turnMax = *total
				turnTS = ts
				turnSession = sid
				turnModel = fstate.model
			}
			if *total > fstate.lastTotal {
				fstate.lastTotal = *total
			}
			return nil
		})

		flushTurn()
		incomplete := readErr != nil || ctx.Err() != nil || (rescan && state != nil && state.GetOffset(path) < replaySize)
		if turns.previous.lastTotal > 0 && incomplete && len(turns.records) > 0 {
			// Keep the committed cursor and its fingerprint together. The next
			// pass must replay these provisional turns to decide rollback.
			if state != nil {
				state.SetOffset(path, previousOffset)
				if fingerprints, ok := state.(fileFingerprintStore); ok {
					fingerprints.SetFileFingerprint(path, previousFingerprint)
				}
			}
			continue
		}
		if prev := turns.previous; prev.lastTotal > 0 && (!sawTotal || incomplete) &&
			(fstate.sessionMark == 0 || prev.sessionMark == 0 || fstate.sessionMark == prev.sessionMark) {
			// An incomplete replay cannot establish counter rollback.
			turns.records = nil
			fstate.lastTotal = prev.lastTotal
			if fstate.sessionMark == 0 {
				fstate.sessionMark = prev.sessionMark
			}
		}
		if len(turns.records) > 0 {
			records = append(records, turns.records...)
			claimTrackedFile(state, path)
		}

		pending[path] = fstate
		if fstate.lastTotal > 0 || hadTotal {
			fstate.save(state, path)
		}
	}

	if ctx.Err() == nil {
		for p := range pending {
			if _, ok := active[p]; !ok {
				delete(pending, p)
			}
		}
	}
	publish := func() {
		a.mu.Lock()
		a.files = pending
		a.mu.Unlock()
	}
	if checkpoint, ok := state.(interface{ OnFileCommit(func()) }); ok {
		checkpoint.OnFileCommit(publish)
	} else {
		publish()
	}

	return records, nil
}
