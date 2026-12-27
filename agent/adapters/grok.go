package adapters

import (
	"bytes"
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
)

type grokFileState struct {
	model     string
	lastTotal int64
}

// GrokAdapter is a read-only adapter for Grok Build session updates (~/.grok/sessions/**/updates.jsonl).
type GrokAdapter struct {
	mu    sync.Mutex
	files map[string]grokFileState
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
	files, _, err := collectMatchingFiles(resolved, isGrokFile)
	if err != nil {
		return nil, err
	}

	deviceID := deviceIDFromStore(state)
	var records []protocol.UsageRecordDTO
	active := make(map[string]struct{}, len(files))

	for _, path := range files {
		if ctx.Err() != nil {
			break
		}
		active[path] = struct{}{}
		defaultSession := filepath.Base(filepath.Dir(path))

		info, statErr := statRegularFile(path)
		if statErr != nil {
			noteReadFailure(ctx, state, path, statErr)
			continue
		}
		startOffset := resumeJSONLOffset(state, path, info.Size())
		if startOffset == 0 {
			a.mu.Lock()
			delete(a.files, path)
			a.mu.Unlock()
			if savedTotal, ok := loadTotalWatermark(state, "grok:"+path); ok && savedTotal != 0 {
				saveTotalWatermark(state, "grok:"+path, 0)
			}
		}
		if startOffset == info.Size() {
			continue
		}

		a.mu.Lock()
		fstate, inMem := a.files[path]
		a.mu.Unlock()
		if fstate.model == "" {
			fstate.model = "grok-unknown"
		}

		// Restore persisted watermark on cold start when resuming mid-file.
		if startOffset > 0 && !inMem {
			if savedTotal, ok := loadTotalWatermark(state, "grok:"+path); ok {
				fstate.lastTotal = savedTotal
			}
		}

		turnBaseline := fstate.lastTotal
		turnMax := fstate.lastTotal
		turnModel := fstate.model
		turnSession := defaultSession
		var turnTS time.Time

		flushTurn := func() {
			delta := turnMax - turnBaseline
			if delta > 0 {
				m := turnModel
				if m == "" {
					m = "grok-unknown"
				}
				rec, ok := buildRecord(
					deviceID,
					protocol.ToolGrok,
					m,
					turnSession,
					fmt.Sprintf("turn-%d", turnMax),
					"",
					delta,
					0,
					0,
					0,
					turnTS,
				)
				if ok {
					records = append(records, rec)
					claimTrackedFile(state, path)
				}
			}
		}

		_ = scanJSONLIncrementalFiltered(ctx, path, state, &records, func(line []byte) bool {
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
			if p.Update != nil && p.Update.Meta != nil && strings.TrimSpace(p.Update.Meta.ModelID) != "" {
				fstate.model = strings.TrimSpace(p.Update.Meta.ModelID)
			} else if p.Meta != nil && strings.TrimSpace(p.Meta.ModelID) != "" {
				fstate.model = strings.TrimSpace(p.Meta.ModelID)
			}

			sid := strings.TrimSpace(p.SessionID)
			if sid == "" {
				sid = defaultSession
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

		a.mu.Lock()
		if a.files == nil {
			a.files = make(map[string]grokFileState)
		}
		a.files[path] = fstate
		a.mu.Unlock()
		if fstate.lastTotal > 0 {
			saveTotalWatermark(state, "grok:"+path, fstate.lastTotal)
		}
	}

	if ctx.Err() == nil {
		a.mu.Lock()
		for p := range a.files {
			if _, ok := active[p]; !ok {
				delete(a.files, p)
			}
		}
		a.mu.Unlock()
	}

	return records, nil
}
