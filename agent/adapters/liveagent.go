package adapters

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

type liveAgentSessionMeta struct {
	sessionID    string
	cwd          string
	defaultModel string
	forkSeq      int64
}

// LiveAgentAdapter is a read-only adapter for LiveAgent / K-brain session.jsonl logs.
type LiveAgentAdapter struct {
	mu   sync.Mutex
	meta map[string]liveAgentSessionMeta
}

func (a *LiveAgentAdapter) Name() string {
	return protocol.ToolLiveAgent
}

func liveAgentDefaultRoots() []string {
	if v := strings.TrimSpace(os.Getenv("LIVEAGENT_DIR")); v != "" {
		return []string{filepath.Join(expandHome(v), "sessions"), "~/.liveagent/sessions", "~/.k-brain/sessions"}
	}
	return []string{"~/.liveagent/sessions", "~/.k-brain/sessions"}
}

func isLiveAgentFile(path string, d fs.DirEntry) bool {
	if d.IsDir() || !strings.EqualFold(d.Name(), "session.jsonl") {
		return false
	}
	slash := filepath.ToSlash(path)
	return !strings.Contains(slash, "/.runs/") && !strings.Contains(slash, "/.deleted-history/")
}

func (a *LiveAgentAdapter) Detect(roots []string) DetectResult {
	return detectWithRoots(a.Name(), roots, liveAgentDefaultRoots(), isLiveAgentFile)
}

func (a *LiveAgentAdapter) Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error) {
	resolved := resolveRoots(roots, liveAgentDefaultRoots())
	files, _, err := collectMatchingFiles(resolved, isLiveAgentFile)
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
		records = append(records, a.collectLiveAgentFile(ctx, path, deviceID, state)...)
	}

	if ctx.Err() == nil {
		a.mu.Lock()
		for p := range a.meta {
			if _, ok := activePaths[p]; !ok {
				delete(a.meta, p)
			}
		}
		a.mu.Unlock()
	}

	return records, nil
}

func readLiveAgentHeaderMeta(ctx context.Context, path string, meta *liveAgentSessionMeta) bool {
	f, _, err := openRegularReadOnly(path)
	if err != nil {
		return false
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 64*1024)
	for i := 0; i < 4; i++ {
		if ctx != nil && ctx.Err() != nil {
			return false
		}
		line, _, oversized, _, err := readLineBoundedCtx(ctx, r, maxJSONLLineBytes, maxOversizedLineDrainBytes)
		if len(line) > 0 && !oversized && (err == nil || err == io.EOF) && bytes.Contains(line, []byte(`"session_meta"`)) {
			var row struct {
				Type    string `json:"type"`
				Payload *struct {
					ID      string `json:"id"`
					CWD     string `json:"cwd"`
					Model   string `json:"model"`
					ForkSeq int64  `json:"fork_seq"`
				} `json:"payload"`
			}
			if json.Unmarshal(line, &row) == nil && row.Type == "session_meta" && row.Payload != nil {
				if row.Payload.ID != "" {
					meta.sessionID = row.Payload.ID
				}
				if row.Payload.CWD != "" {
					meta.cwd = row.Payload.CWD
				}
				if row.Payload.Model != "" {
					meta.defaultModel = row.Payload.Model
				}
				if row.Payload.ForkSeq > 0 {
					meta.forkSeq = row.Payload.ForkSeq
				}
				return true
			}
		}
		if err == io.EOF {
			return true
		}
		if err != nil {
			return false
		}
	}
	return ctx == nil || ctx.Err() == nil
}

func (a *LiveAgentAdapter) collectLiveAgentFile(ctx context.Context, path, deviceID string, state OffsetStore) []protocol.UsageRecordDTO {
	if !canReadTrackedFile(state, path) {
		return nil
	}
	var out []protocol.UsageRecordDTO
	info, statErr := statRegularFile(path)
	if statErr != nil {
		noteReadFailure(ctx, state, path, statErr)
		return nil
	}
	startOffset := resumeJSONLOffset(state, path, info.Size())
	if startOffset == 0 {
		a.mu.Lock()
		delete(a.meta, path)
		a.mu.Unlock()
	}
	if startOffset == info.Size() {
		return nil
	}

	a.mu.Lock()
	meta, hasMeta := a.meta[path]
	a.mu.Unlock()
	metaOK := true
	if !hasMeta {
		meta = liveAgentSessionMeta{sessionID: filepath.Base(filepath.Dir(path))}
		if startOffset > 0 {
			metaOK = readLiveAgentHeaderMeta(ctx, path, &meta)
		}
	}

	scanErr := scanJSONLIncrementalFiltered(ctx, path, state, &out, func(line []byte) bool {
		return bytes.Contains(line, []byte(`"session_meta"`)) || bytes.Contains(line, []byte(`"usage"`))
	}, func(line []byte, lineOffset int64) error {
		var row struct {
			Type    string `json:"type"`
			Payload *struct {
				// session_meta fields
				ID      string `json:"id"`
				CWD     string `json:"cwd"`
				Model   string `json:"model"`
				ForkSeq int64  `json:"fork_seq"`
				// message fields
				Seq     int64 `json:"seq"`
				SentAt  any   `json:"sent_at"`
				Message *struct {
					ID     string               `json:"id"`
					Role   string               `json:"role"`
					Model  string               `json:"model"`
					SentAt any                  `json:"sent_at"`
					Usage  *genericUsagePayload `json:"usage"`
				} `json:"message"`
			} `json:"payload"`
		}
		if json.Unmarshal(line, &row) != nil || row.Payload == nil {
			return nil
		}
		p := row.Payload
		if row.Type == "session_meta" {
			if p.ID != "" {
				meta.sessionID = p.ID
			}
			if p.CWD != "" {
				meta.cwd = p.CWD
			}
			if p.Model != "" {
				meta.defaultModel = p.Model
			}
			if p.ForkSeq > 0 {
				meta.forkSeq = p.ForkSeq
			}
			return nil
		}
		if row.Type != "message" || p.Message == nil || p.Message.Usage == nil {
			return nil
		}
		if meta.forkSeq > 0 && p.Seq > 0 && p.Seq <= meta.forkSeq {
			return nil
		}
		if p.Message.Role != "" && p.Message.Role != "assistant" {
			return nil
		}

		inTok, outTok, crTok, cwTok := p.Message.Usage.extract()
		model := firstNonEmpty(p.Message.Model, p.Model, meta.defaultModel, "liveagent")
		if idx := strings.Index(model, " @ "); idx > 0 {
			model = strings.TrimSpace(model[:idx])
		}
		seqID := ""
		if p.Seq > 0 {
			seqID = fmt.Sprintf("seq-%d", p.Seq)
		}
		msgID := firstNonEmpty(p.Message.ID, seqID, fmt.Sprintf("off-%d", lineOffset))
		ts := firstValidTime(p.Message.SentAt, p.SentAt)
		if rec, ok := buildRecord(deviceID, protocol.ToolLiveAgent, model, meta.sessionID, msgID, meta.cwd, inTok, outTok, crTok, cwTok, ts); ok {
			out = append(out, rec)
		}
		return nil
	})

	if metaOK && scanErr == nil && ctx.Err() == nil {
		a.mu.Lock()
		if a.meta == nil {
			a.meta = make(map[string]liveAgentSessionMeta)
		}
		a.meta[path] = meta
		a.mu.Unlock()
	}
	return out
}
