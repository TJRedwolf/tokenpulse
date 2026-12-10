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

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

// LiveAgentAdapter is a read-only adapter for LiveAgent / K-brain session.jsonl logs.
type LiveAgentAdapter struct{}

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

	for _, path := range files {
		if ctx.Err() != nil {
			break
		}
		records = append(records, collectLiveAgentFile(ctx, path, deviceID, state)...)
	}

	return records, nil
}

func collectLiveAgentFile(ctx context.Context, path, deviceID string, state OffsetStore) []protocol.UsageRecordDTO {
	var out []protocol.UsageRecordDTO
	sessionID := filepath.Base(filepath.Dir(path))
	var cwd, defaultModel string
	var forkSeq int64

	_ = scanJSONLIncrementalFiltered(ctx, path, state, func(line []byte) bool {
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
				sessionID = p.ID
			}
			if p.CWD != "" {
				cwd = p.CWD
			}
			if p.Model != "" {
				defaultModel = p.Model
			}
			if p.ForkSeq > 0 {
				forkSeq = p.ForkSeq
			}
			return nil
		}
		if row.Type != "message" || p.Message == nil || p.Message.Usage == nil {
			return nil
		}
		if forkSeq > 0 && p.Seq > 0 && p.Seq <= forkSeq {
			return nil
		}
		if p.Message.Role != "" && p.Message.Role != "assistant" {
			return nil
		}

		inTok, outTok, crTok, cwTok := p.Message.Usage.extract()
		model := firstNonEmpty(p.Message.Model, p.Model, defaultModel, "liveagent")
		if idx := strings.Index(model, " @ "); idx > 0 {
			model = strings.TrimSpace(model[:idx])
		}
		msgID := firstNonEmpty(p.Message.ID, fmt.Sprintf("seq-%d", p.Seq), fmt.Sprintf("off-%d", lineOffset))
		ts := firstValidTime(p.Message.SentAt, p.SentAt)
		if rec, ok := buildRecord(deviceID, protocol.ToolLiveAgent, model, sessionID, msgID, cwd, inTok, outTok, crTok, cwTok, ts); ok {
			out = append(out, rec)
		}
		return nil
	})
	return out
}
