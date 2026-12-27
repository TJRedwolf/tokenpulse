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

	"github.com/TJRedwolf/tokenpulse/agent/store"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

const maxCopilotCoveredEntries = 10000

type copilotFileCovered struct {
	traces    map[string]struct{}
	responses map[string]struct{}
}

// CopilotAdapter is a read-only adapter for GitHub Copilot session event logs (~/.copilot/session-state/*/events.jsonl)
// and OpenTelemetry JSONL logs (~/.copilot/otel).
type CopilotAdapter struct {
	mu      sync.Mutex
	covered map[string]*copilotFileCovered
}

func (a *CopilotAdapter) Name() string {
	return protocol.ToolCopilot
}

func copilotDefaultRoots() []string {
	var roots []string
	if v := strings.TrimSpace(os.Getenv("COPILOT_OTEL_FILE_EXPORTER_PATH")); v != "" {
		roots = append(roots, v)
	}
	roots = append(roots, "~/.copilot/session-state", "~/.copilot/otel")
	return roots
}

func isCopilotFile(_ string, d fs.DirEntry) bool {
	return !d.IsDir() && strings.HasSuffix(strings.ToLower(d.Name()), ".jsonl")
}

func (a *CopilotAdapter) Detect(roots []string) DetectResult {
	return detectWithRoots(a.Name(), roots, copilotDefaultRoots(), isCopilotFile)
}

func (a *CopilotAdapter) Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error) {
	resolved := resolveRoots(roots, copilotDefaultRoots())
	files, _, err := collectMatchingFiles(resolved, isCopilotFile)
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
		if info, statErr := statRegularFile(path); statErr == nil {
			startOffset := resumeJSONLOffset(state, path, info.Size())
			if startOffset == 0 {
				a.mu.Lock()
				delete(a.covered, path)
				a.mu.Unlock()
			}
			if startOffset == info.Size() {
				continue
			}
		}

		fileSession := strings.TrimSuffix(filepathBaseNoExt(path), "")

		type candidate struct {
			isChat     bool
			traceID    string
			responseID string
			rec        protocol.UsageRecordDTO
		}
		coveredTraces := make(map[string]struct{})
		coveredResponses := make(map[string]struct{})
		a.mu.Lock()
		if prev := a.covered[path]; prev != nil {
			for k := range prev.traces {
				coveredTraces[k] = struct{}{}
			}
			for k := range prev.responses {
				coveredResponses[k] = struct{}{}
			}
		}
		a.mu.Unlock()
		var fallbacks []candidate

		_ = scanJSONLIncrementalFiltered(ctx, path, state, &records, func(line []byte) bool {
			return bytes.Contains(line, []byte("gen_ai.usage")) || bytes.Contains(line, []byte(`"session.usage_record"`))
		}, func(line []byte, lineOffset int64) error {
			if bytes.Contains(line, []byte(`"session.usage_record"`)) {
				var ev struct {
					ID        string `json:"id"`
					Type      string `json:"type"`
					Timestamp any    `json:"timestamp"`
					Data      *struct {
						Usage *struct {
							Model            string `json:"model"`
							InputTokens      int64  `json:"inputTokens"`
							OutputTokens     int64  `json:"outputTokens"`
							CacheReadTokens  int64  `json:"cacheReadTokens"`
							CacheWriteTokens int64  `json:"cacheWriteTokens"`
							ReasoningTokens  int64  `json:"reasoningTokens"`
							ServiceRequestID string `json:"serviceRequestId"`
							Accounting       *struct {
								SourceSessionID string `json:"sourceSessionId"`
								Sequence        int64  `json:"sequence"`
							} `json:"accounting"`
						} `json:"usage"`
					} `json:"data"`
				}
				if err := json.Unmarshal(line, &ev); err != nil || ev.Type != "session.usage_record" || ev.Data == nil || ev.Data.Usage == nil {
					return nil
				}
				u := ev.Data.Usage
				crTok := maxInt64Zero(u.CacheReadTokens)
				cwTok := maxInt64Zero(u.CacheWriteTokens)
				inTok := maxInt64Zero(u.InputTokens) - crTok
				if inTok < 0 {
					inTok = 0
				}
				outTok := maxInt64Zero(u.OutputTokens)
				if outTok == 0 {
					outTok = maxInt64Zero(u.ReasoningTokens)
				}
				if inTok == 0 && outTok == 0 && crTok == 0 && cwTok == 0 {
					return nil
				}

				model := firstNonEmpty(u.Model, "unknown")
				var accSession, seqID string
				if u.Accounting != nil {
					accSession = u.Accounting.SourceSessionID
					if u.Accounting.Sequence > 0 {
						seqID = fmt.Sprintf("seq-%d", u.Accounting.Sequence)
					}
				}
				dirSession := filepath.Base(filepath.Dir(path))
				if dirSession == "." || dirSession == string(filepath.Separator) {
					dirSession = ""
				}
				sessionID := firstNonEmpty(accSession, dirSession, fileSession)
				msgID := firstNonEmpty(u.ServiceRequestID, ev.ID, seqID, fmt.Sprintf("off-%d", lineOffset))
				ts := parseTimestamp(ev.Timestamp)
				if rec, ok := buildRecord(deviceID, protocol.ToolCopilot, model, sessionID, msgID, "", inTok, outTok, crTok, cwTok, ts); ok {
					records = append(records, rec)
				}
				return nil
			}

			var raw struct {
				Name              string         `json:"name"`
				TraceID           string         `json:"traceId"`
				SpanID            string         `json:"spanId"`
				StartTimeUnixNano any            `json:"startTimeUnixNano"`
				TimeUnixNano      any            `json:"timeUnixNano"`
				Timestamp         any            `json:"timestamp"`
				Attributes        map[string]any `json:"attributes"`
			}
			if err := json.Unmarshal(line, &raw); err != nil || len(raw.Attributes) == 0 {
				return nil
			}

			attrs := raw.Attributes
			rawIn := attrInt64(attrs, "gen_ai.usage.input_tokens")
			outTok := attrInt64(attrs, "gen_ai.usage.output_tokens")
			crTok := attrInt64(attrs, "gen_ai.usage.cache_read.input_tokens")
			cwTok := attrFirstInt64(attrs, "gen_ai.usage.cache_write.input_tokens", "gen_ai.usage.cache_creation.input_tokens")
			thinkTok := attrFirstInt64(attrs, "gen_ai.usage.reasoning.output_tokens", "gen_ai.usage.reasoning_tokens")

			inTok := rawIn - crTok
			if inTok < 0 {
				inTok = 0
			}
			outTok = satAddTokens(outTok, thinkTok)
			if inTok == 0 && outTok == 0 && crTok == 0 && cwTok == 0 {
				return nil
			}

			model := firstNonEmpty(
				attrStr(attrs, "gen_ai.response.model"),
				attrStr(attrs, "gen_ai.request.model"),
				attrStr(attrs, "model"),
				"unknown",
			)
			sessionID := firstNonEmpty(
				attrStr(attrs, "gen_ai.conversation.id"),
				attrStr(attrs, "session.id"),
				raw.TraceID,
				fileSession,
			)
			respID := attrStr(attrs, "gen_ai.response.id")
			msgID := firstNonEmpty(respID, raw.SpanID, fmt.Sprintf("off-%d", lineOffset))

			ts := firstValidTime(raw.StartTimeUnixNano, raw.TimeUnixNano, raw.Timestamp)
			rec, ok := buildRecord(deviceID, protocol.ToolCopilot, model, sessionID, msgID, "", inTok, outTok, crTok, cwTok, ts)
			if !ok {
				return nil
			}

			opName := strings.ToLower(attrStr(attrs, "gen_ai.operation.name"))
			spanName := strings.ToLower(strings.TrimSpace(raw.Name))
			isChat := opName == "chat" || strings.HasPrefix(spanName, "chat")
			if isChat {
				if raw.TraceID != "" && len(coveredTraces) < maxCopilotCoveredEntries {
					coveredTraces[raw.TraceID] = struct{}{}
				}
				if respID != "" && len(coveredResponses) < maxCopilotCoveredEntries {
					coveredResponses[respID] = struct{}{}
				}
				records = append(records, rec)
			} else {
				fallbacks = append(fallbacks, candidate{
					traceID:    raw.TraceID,
					responseID: respID,
					rec:        rec,
				})
			}
			return nil
		})

		for _, fb := range fallbacks {
			if fb.traceID != "" {
				if _, ok := coveredTraces[fb.traceID]; ok {
					continue
				}
			}
			if fb.responseID != "" {
				if _, ok := coveredResponses[fb.responseID]; ok {
					continue
				}
			}
			records = append(records, fb.rec)
			if c, ok := state.(*store.Checkpoint); ok {
				c.ClaimFile(path)
			}
		}

		if ctx.Err() == nil && (len(coveredTraces) > 0 || len(coveredResponses) > 0) {
			a.mu.Lock()
			if a.covered == nil {
				a.covered = make(map[string]*copilotFileCovered)
			}
			a.covered[path] = &copilotFileCovered{
				traces:    coveredTraces,
				responses: coveredResponses,
			}
			a.mu.Unlock()
		}
	}

	if ctx.Err() == nil {
		a.mu.Lock()
		for p := range a.covered {
			if _, ok := activePaths[p]; !ok {
				delete(a.covered, p)
			}
		}
		a.mu.Unlock()
	}

	return records, nil
}

func filepathBaseNoExt(path string) string {
	idx := strings.LastIndexAny(path, `/\`)
	base := path
	if idx >= 0 {
		base = path[idx+1:]
	}
	if dot := strings.LastIndexByte(base, '.'); dot > 0 {
		return base[:dot]
	}
	return base
}

func attrStr(attrs map[string]any, key string) string {
	if attrs == nil {
		return ""
	}
	if v, ok := attrs[key].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

func attrInt64(attrs map[string]any, key string) int64 {
	if attrs == nil {
		return 0
	}
	switch v := attrs[key].(type) {
	case float64:
		return safeFloatToTokens(v)
	case int64:
		return clampTokens(v)
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return clampTokens(n)
		}
	}
	return 0
}

func attrFirstInt64(attrs map[string]any, keys ...string) int64 {
	for _, k := range keys {
		if v := attrInt64(attrs, k); v > 0 {
			return v
		}
	}
	return 0
}

func firstValidTime(vals ...any) time.Time {
	for _, v := range vals {
		if v == nil {
			continue
		}
		if t := parseTimestamp(v); !t.IsZero() {
			return t
		}
	}
	return time.Time{}
}
