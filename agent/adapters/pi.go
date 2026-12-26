package adapters

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

// PiAdapter is a read-only adapter for Pi agent session JSONL logs (~/.pi/agent/sessions/**/*.jsonl).
type PiAdapter struct{}

func (a *PiAdapter) Name() string {
	return protocol.ToolPi
}

func piDefaultRoots() []string {
	return []string{"~/.pi/agent/sessions"}
}

func isPiFile(_ string, d fs.DirEntry) bool {
	return !d.IsDir() && strings.HasSuffix(strings.ToLower(d.Name()), ".jsonl")
}

func (a *PiAdapter) Detect(roots []string) DetectResult {
	return detectWithRoots(a.Name(), roots, piDefaultRoots(), isPiFile)
}

func (a *PiAdapter) Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error) {
	return collectPiJSONLFiles(ctx, protocol.ToolPi, roots, piDefaultRoots(), isPiFile, state)
}

type piStyleAdapter struct {
	tool           string
	defaultRootsFn func() []string
	fileMatch      func(string, fs.DirEntry) bool
}

func (a *piStyleAdapter) Name() string {
	return a.tool
}

func (a *piStyleAdapter) Detect(roots []string) DetectResult {
	return detectWithRoots(a.tool, roots, a.defaultRootsFn(), a.fileMatch)
}

func (a *piStyleAdapter) Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error) {
	return collectPiJSONLFiles(ctx, a.tool, roots, a.defaultRootsFn(), a.fileMatch, state)
}

// NewRaftAdapter returns a read-only adapter for Raft (.pi-sessions / .builtin-sessions).
func NewRaftAdapter() AgentAdapter {
	return &piStyleAdapter{
		tool: protocol.ToolRaft,
		defaultRootsFn: func() []string {
			base := "~/.slock"
			if v := strings.TrimSpace(os.Getenv("SLOCK_HOME")); v != "" {
				base = expandHome(v)
			}
			return []string{filepath.Join(base, "agents")}
		},
		fileMatch: func(path string, d fs.DirEntry) bool {
			if !isPiFile(path, d) {
				return false
			}
			slash := filepath.ToSlash(path)
			return strings.Contains(slash, "/.pi-sessions/") || strings.Contains(slash, "/.builtin-sessions/")
		},
	}
}

// NewCindyAdapter returns a read-only adapter for Cindy (pi-agent-home/sessions).
func NewCindyAdapter() AgentAdapter {
	return &piStyleAdapter{
		tool: protocol.ToolCindy,
		defaultRootsFn: func() []string {
			return ideAppGlobalStorageFile([]string{"Cindy", "CindyGlobal"}, "pi-agent-home", "sessions")
		},
		fileMatch: isPiFile,
	}
}

// NewStepCodeAdapter returns a read-only adapter for Step Code (~/.stepcode/agent/sessions).
func NewStepCodeAdapter() AgentAdapter {
	return &piStyleAdapter{
		tool: protocol.ToolStepCode,
		defaultRootsFn: func() []string {
			var roots []string
			if v := strings.TrimSpace(os.Getenv("STEP_CODING_AGENT_SESSION_DIR")); v != "" {
				roots = append(roots, expandHome(v))
			}
			if v := strings.TrimSpace(os.Getenv("STEP_CODING_AGENT_DIR")); v != "" {
				roots = append(roots, filepath.Join(expandHome(v), "sessions"))
			}
			cfgDir := strings.TrimSpace(os.Getenv("STEPCODE_CONFIG_DIR"))
			if cfgDir == "" {
				roots = append(roots, filepath.Join("~/.stepcode", "agent", "sessions"))
			} else if filepath.IsAbs(cfgDir) || strings.HasPrefix(cfgDir, "~") {
				roots = append(roots, filepath.Join(expandHome(cfgDir), "agent", "sessions"))
			} else {
				roots = append(roots, filepath.Join("~", cfgDir, "agent", "sessions"))
			}
			return roots
		},
		fileMatch: isPiFile,
	}
}

func collectPiJSONLFiles(
	ctx context.Context,
	tool string,
	roots []string,
	defaults []string,
	match func(string, fs.DirEntry) bool,
	state OffsetStore,
) ([]protocol.UsageRecordDTO, error) {
	resolved := resolveRoots(roots, defaults)
	files, _, err := collectMatchingFiles(resolved, match)
	if err != nil {
		return nil, err
	}

	deviceID := deviceIDFromStore(state)
	var records []protocol.UsageRecordDTO

	for _, path := range files {
		if ctx.Err() != nil {
			break
		}
		sessionID := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		var sessionStart time.Time
		var lastModel string

		_ = scanJSONLIncrementalFiltered(ctx, path, state, &records, func(line []byte) bool {
			return bytes.Contains(line, []byte(`"usage"`)) ||
				bytes.Contains(line, []byte(`"model_usage"`)) ||
				bytes.Contains(line, []byte(`"session"`))
		}, func(line []byte, lineOffset int64) error {
			// Parse only metadata and token usage; never read message content.
			var entry struct {
				Type      string `json:"type"`
				ID        string `json:"id"`
				Timestamp any    `json:"timestamp"`
				Model     string `json:"model"`
				Usage     *struct {
					Input      int64 `json:"input"`
					Output     int64 `json:"output"`
					CacheRead  int64 `json:"cacheRead"`
					CacheWrite int64 `json:"cacheWrite"`
					Reasoning  int64 `json:"reasoning"`
					Cost       *struct {
						Total float64 `json:"total"`
					} `json:"cost"`
				} `json:"usage"`
				Message *struct {
					Role  string `json:"role"`
					Model string `json:"model"`
					Usage *struct {
						Input      int64 `json:"input"`
						Output     int64 `json:"output"`
						CacheRead  int64 `json:"cacheRead"`
						CacheWrite int64 `json:"cacheWrite"`
						Reasoning  int64 `json:"reasoning"`
						Cost       *struct {
							Total float64 `json:"total"`
						} `json:"cost"`
					} `json:"usage"`
				} `json:"message"`
			}
			if err := json.Unmarshal(line, &entry); err != nil {
				return nil
			}
			ts := parseTimestamp(entry.Timestamp)
			if entry.Type == "session" {
				if entry.ID != "" {
					sessionID = entry.ID
				}
				if !ts.IsZero() {
					sessionStart = ts
				}
				return nil
			}
			if !sessionStart.IsZero() && !ts.IsZero() && ts.Before(sessionStart) {
				// Skip entries inherited from a parent session via --fork.
				return nil
			}

			var model string
			var u *struct {
				Input      int64 `json:"input"`
				Output     int64 `json:"output"`
				CacheRead  int64 `json:"cacheRead"`
				CacheWrite int64 `json:"cacheWrite"`
				Reasoning  int64 `json:"reasoning"`
				Cost       *struct {
					Total float64 `json:"total"`
				} `json:"cost"`
			}

			switch {
			case entry.Message != nil && entry.Message.Usage != nil:
				if entry.Message.Role != "" && entry.Message.Role != "assistant" {
					return nil
				}
				model = strings.TrimSpace(entry.Message.Model)
				u = entry.Message.Usage
			case entry.Usage != nil && (entry.Type == "usage" || entry.Type == "model_usage" || entry.Type == "compaction" || entry.Type == "branch_summary"):
				model = strings.TrimSpace(entry.Model)
				u = entry.Usage
			default:
				return nil
			}

			if model != "" {
				lastModel = model
			} else {
				model = lastModel
			}
			if model == "" || u == nil {
				return nil
			}

			outTokens := outputOrReasoning(u.Output, u.Reasoning)
			msgID := entry.ID
			if msgID == "" {
				msgID = fmt.Sprintf("off-%d", lineOffset)
			}

			rec, ok := buildRecord(
				deviceID,
				tool,
				model,
				sessionID,
				msgID,
				"",
				u.Input,
				outTokens,
				u.CacheRead,
				u.CacheWrite,
				ts,
			)
			if !ok {
				return nil
			}
			if u.Cost != nil && !math.IsNaN(u.Cost.Total) && !math.IsInf(u.Cost.Total, 0) && u.Cost.Total > 0 {
				c := u.Cost.Total
				rec.CostUSD = &c
			}
			records = append(records, rec)
			return nil
		})
	}

	return records, nil
}
