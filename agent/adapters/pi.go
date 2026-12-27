package adapters

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

type piSessionMeta struct {
	sessionID    string
	sessionStart time.Time
	lastModel    string
}

type piMetaCache struct {
	mu   sync.Mutex
	meta map[string]piSessionMeta
}

// PiAdapter is a read-only adapter for Pi agent session JSONL logs (~/.pi/agent/sessions/**/*.jsonl).
type PiAdapter struct {
	cache piMetaCache
}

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
	return collectPiJSONLFiles(ctx, protocol.ToolPi, roots, piDefaultRoots(), isPiFile, state, &a.cache)
}

type piStyleAdapter struct {
	tool           string
	defaultRootsFn func() []string
	fileMatch      func(string, fs.DirEntry) bool
	cache          piMetaCache
}

func (a *piStyleAdapter) Name() string {
	return a.tool
}

func (a *piStyleAdapter) Detect(roots []string) DetectResult {
	return detectWithRoots(a.tool, roots, a.defaultRootsFn(), a.fileMatch)
}

func (a *piStyleAdapter) Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error) {
	return collectPiJSONLFiles(ctx, a.tool, roots, a.defaultRootsFn(), a.fileMatch, state, &a.cache)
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

func readPiHeaderMeta(ctx context.Context, path string, limitOffset int64, meta *piSessionMeta) bool {
	f, _, err := openRegularReadOnly(path)
	if err != nil {
		return false
	}
	defer f.Close()

	reader := acquireJSONLReader(f)
	defer releaseJSONLReader(reader)

	var pos int64
	for pos < limitOffset {
		if ctx != nil && ctx.Err() != nil {
			return false
		}
		line, n, oversized, _, rerr := readLineBoundedCtx(ctx, reader, maxJSONLLineBytes, maxOversizedLineDrainBytes)
		if n > 0 {
			pos += n
			if !oversized && (rerr == nil || rerr == io.EOF) {
				trimmed := bytes.TrimSpace(line)
				if len(trimmed) > 0 && (bytes.Contains(trimmed, []byte(`"session"`)) || bytes.Contains(trimmed, []byte(`"model"`))) {
					var hdr struct {
						Type      string `json:"type"`
						ID        string `json:"id"`
						Timestamp any    `json:"timestamp"`
						Model     string `json:"model"`
						Message   *struct {
							Role  string `json:"role"`
							Model string `json:"model"`
						} `json:"message"`
					}
					if json.Unmarshal(trimmed, &hdr) == nil {
						if hdr.Type == "session" {
							if hdr.ID != "" {
								meta.sessionID = hdr.ID
							}
							if ts := parseTimestamp(hdr.Timestamp); !ts.IsZero() {
								meta.sessionStart = ts
							}
						} else if hdr.Message != nil && (hdr.Message.Role == "" || hdr.Message.Role == "assistant") {
							if m := strings.TrimSpace(hdr.Message.Model); m != "" {
								meta.lastModel = m
							}
						} else if m := strings.TrimSpace(hdr.Model); m != "" && (hdr.Type == "usage" || hdr.Type == "model_usage" || hdr.Type == "compaction" || hdr.Type == "branch_summary") {
							meta.lastModel = m
						}
					}
				}
			}
		}
		if rerr != nil {
			if rerr == io.EOF {
				break
			}
			return false
		}
	}
	return ctx == nil || ctx.Err() == nil
}

func collectPiJSONLFiles(
	ctx context.Context,
	tool string,
	roots []string,
	defaults []string,
	match func(string, fs.DirEntry) bool,
	state OffsetStore,
	cache *piMetaCache,
) ([]protocol.UsageRecordDTO, error) {
	resolved := resolveRoots(roots, defaults)
	files, _, err := collectMatchingFiles(resolved, match)
	if err != nil {
		return nil, err
	}

	deviceID := deviceIDFromStore(state)
	var records []protocol.UsageRecordDTO
	activePaths := make(map[string]struct{}, len(files))

	for _, path := range files {
		if ctx.Err() != nil {
			break
		}
		activePaths[path] = struct{}{}
		if !canReadTrackedFile(state, path) {
			continue
		}
		info, statErr := statRegularFile(path)
		if statErr != nil {
			noteReadFailure(ctx, state, path, statErr)
			continue
		}
		startOffset := resumeJSONLOffset(state, path, info.Size())
		if startOffset == 0 && cache != nil {
			cache.mu.Lock()
			delete(cache.meta, path)
			cache.mu.Unlock()
		}
		if startOffset == info.Size() {
			continue
		}

		var meta piSessionMeta
		var hasMeta bool
		if cache != nil {
			cache.mu.Lock()
			meta, hasMeta = cache.meta[path]
			cache.mu.Unlock()
		}
		metaOK := true
		if !hasMeta {
			meta = piSessionMeta{
				sessionID: strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)),
			}
			if startOffset > 0 {
				metaOK = readPiHeaderMeta(ctx, path, startOffset, &meta)
			}
		}

		scanErr := scanJSONLIncrementalFiltered(ctx, path, state, &records, func(line []byte) bool {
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
					meta.sessionID = entry.ID
				}
				if !ts.IsZero() {
					meta.sessionStart = ts
				}
				return nil
			}
			if !meta.sessionStart.IsZero() && !ts.IsZero() && ts.Before(meta.sessionStart) {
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
				meta.lastModel = model
			} else {
				model = meta.lastModel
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
				meta.sessionID,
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

		if cache != nil && metaOK && scanErr == nil && ctx.Err() == nil {
			cache.mu.Lock()
			if cache.meta == nil {
				cache.meta = make(map[string]piSessionMeta)
			}
			cache.meta[path] = meta
			cache.mu.Unlock()
		}
	}

	if cache != nil && ctx.Err() == nil {
		cache.mu.Lock()
		for p := range cache.meta {
			if _, ok := activePaths[p]; !ok {
				delete(cache.meta, p)
			}
		}
		cache.mu.Unlock()
	}

	return records, nil
}
