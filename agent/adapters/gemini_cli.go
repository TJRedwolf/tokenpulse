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

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

// GeminiCLIAdapter reads anonymized token usage from Gemini CLI local chat session JSON files.
type GeminiCLIAdapter struct {
	mu        sync.Mutex
	msgStates map[string]*fileEmittedIndices
	fileSigs  map[string]fileSizeMtimeSig
}

func (a *GeminiCLIAdapter) Name() string {
	return protocol.ToolGeminiCLI
}

func geminiDefaultRoots() []string {
	var roots []string
	if v := strings.TrimSpace(os.Getenv("GEMINI_CLI_HOME")); v != "" {
		roots = append(roots, filepath.Join(expandHome(v), ".gemini", "tmp"))
	}
	roots = append(roots, "~/.gemini/tmp")
	return roots
}

func isGeminiChatFile(path string, d fs.DirEntry) bool {
	if d.IsDir() {
		return false
	}
	lower := strings.ToLower(d.Name())
	if !strings.HasSuffix(lower, ".json") && !strings.HasSuffix(lower, ".jsonl") {
		return false
	}
	return filepath.Base(filepath.Dir(path)) == "chats"
}

func (a *GeminiCLIAdapter) Detect(roots []string) DetectResult {
	return detectWithRoots(a.Name(), roots, geminiDefaultRoots(), isGeminiChatFile)
}

type geminiChatSession struct {
	SessionID   string `json:"sessionId"`
	ProjectHash string `json:"projectHash"`
	Messages    []struct {
		ID        string `json:"id"`
		Timestamp string `json:"timestamp"`
		Type      string `json:"type"`
		Model     string `json:"model"`
		Tokens    *struct {
			Input  int64 `json:"input"`
			Output int64 `json:"output"`
			Cached int64 `json:"cached"`
		} `json:"tokens"`
		UsageMetadata *struct {
			PromptTokenCount        int64 `json:"promptTokenCount"`
			CandidatesTokenCount    int64 `json:"candidatesTokenCount"`
			CachedContentTokenCount int64 `json:"cachedContentTokenCount"`
		} `json:"usageMetadata"`
	} `json:"messages"`
}

func (a *GeminiCLIAdapter) Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error) {
	resolved := resolveRoots(roots, geminiDefaultRoots())
	files, _, err := collectMatchingFiles(resolved, isGeminiChatFile)
	if err != nil {
		return nil, err
	}

	deviceID := deviceIDFromStore(state)
	var records []protocol.UsageRecordDTO
	activeFiles := make(map[string]struct{}, len(files))

	for _, path := range files {
		if ctx.Err() != nil {
			break
		}
		if strings.HasSuffix(strings.ToLower(path), ".jsonl") {
			fileSession := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
			projectHint := filepath.Base(filepath.Dir(filepath.Dir(path)))
			_ = scanJSONLIncrementalFiltered(ctx, path, state, &records, func(line []byte) bool {
				return bytes.Contains(line, []byte(`"tokens"`)) || bytes.Contains(line, []byte(`"usageMetadata"`))
			}, func(line []byte, lineOffset int64) error {
				var msg struct {
					ID          string `json:"id"`
					SessionID   string `json:"sessionId"`
					ProjectHash string `json:"projectHash"`
					Timestamp   any    `json:"timestamp"`
					Model       string `json:"model"`
					Tokens      *struct {
						Input  int64 `json:"input"`
						Output int64 `json:"output"`
						Cached int64 `json:"cached"`
					} `json:"tokens"`
					UsageMetadata *struct {
						PromptTokenCount        int64 `json:"promptTokenCount"`
						CandidatesTokenCount    int64 `json:"candidatesTokenCount"`
						CachedContentTokenCount int64 `json:"cachedContentTokenCount"`
					} `json:"usageMetadata"`
				}
				if json.Unmarshal(line, &msg) != nil {
					return nil
				}
				var in, out, cached int64
				switch {
				case msg.Tokens != nil:
					in, out, cached = msg.Tokens.Input, msg.Tokens.Output, msg.Tokens.Cached
				case msg.UsageMetadata != nil:
					in, out, cached = msg.UsageMetadata.PromptTokenCount, msg.UsageMetadata.CandidatesTokenCount, msg.UsageMetadata.CachedContentTokenCount
				default:
					return nil
				}
				in = subtractCacheRead(in, cached)
				model := firstNonEmpty(msg.Model, "gemini")
				sid := firstNonEmpty(msg.SessionID, fileSession)
				proj := firstNonEmpty(msg.ProjectHash, projectHint)
				msgID := firstNonEmpty(msg.ID, fmt.Sprintf("off-%d", lineOffset))
				if rec, ok := buildRecord(deviceID, protocol.ToolGeminiCLI, model, sid, msgID, proj, in, out, cached, 0, parseTimestamp(msg.Timestamp)); ok {
					records = append(records, rec)
				}
				return nil
			})
			continue
		}
		activeFiles[path] = struct{}{}
		if !canReadTrackedFile(state, path) {
			continue
		}
		sig, ok, cacheable := statFileSig(path)
		if !ok {
			_, err := statRegularFile(path)
			noteReadFailure(ctx, state, path, err)
			continue
		}
		if cacheable {
			a.mu.Lock()
			prevSig, hasSig := a.fileSigs[path]
			a.mu.Unlock()
			if hasSig && prevSig == sig {
				continue
			}
		}

		data, err := readFileBounded(ctx, state, path, maxReadFileBytes)
		if err != nil {
			continue
		}
		var session geminiChatSession
		if err := json.Unmarshal(data, &session); err != nil {
			continue
		}

		sessionID := session.SessionID
		if sessionID == "" {
			sessionID = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		}
		projectHint := session.ProjectHash
		if projectHint == "" {
			projectHint = filepath.Base(filepath.Dir(filepath.Dir(path)))
		}

		a.mu.Lock()
		prev := a.msgStates[path]
		var emitted map[int]struct{}
		if prev != nil && len(session.Messages) >= prev.lastLen {
			emitted = make(map[int]struct{}, len(prev.emitted))
			for idx := range prev.emitted {
				emitted[idx] = struct{}{}
			}
		} else {
			emitted = make(map[int]struct{})
		}
		a.mu.Unlock()

		emittedAny := false
		for i, msg := range session.Messages {
			if _, already := emitted[i]; already {
				continue
			}
			var in, out, cached int64
			switch {
			case msg.Tokens != nil:
				in = msg.Tokens.Input
				out = msg.Tokens.Output
				cached = msg.Tokens.Cached
			case msg.UsageMetadata != nil:
				in = msg.UsageMetadata.PromptTokenCount
				out = msg.UsageMetadata.CandidatesTokenCount
				cached = msg.UsageMetadata.CachedContentTokenCount
			default:
				continue
			}

			if cached > 0 {
				if in >= cached {
					in -= cached
				} else {
					in = 0
				}
			}

			model := msg.Model
			if model == "" {
				model = "gemini"
			}
			msgID := msg.ID
			if msgID == "" {
				msgID = fmt.Sprintf("msg-%d", i)
			}

			rec, ok := buildRecord(
				deviceID,
				protocol.ToolGeminiCLI,
				model,
				sessionID,
				msgID,
				projectHint,
				in,
				out,
				cached,
				0,
				parseTimestamp(msg.Timestamp),
			)
			if ok {
				records = append(records, rec)
				emitted[i] = struct{}{}
				emittedAny = true
			}
		}

		if emittedAny {
			claimTrackedFile(state, path)
		}

		a.mu.Lock()
		if a.msgStates == nil {
			a.msgStates = make(map[string]*fileEmittedIndices)
		}
		a.msgStates[path] = &fileEmittedIndices{
			lastLen: len(session.Messages),
			emitted: emitted,
		}
		if cacheable {
			if a.fileSigs == nil {
				a.fileSigs = make(map[string]fileSizeMtimeSig)
			}
			a.fileSigs[path] = sig
		} else {
			delete(a.fileSigs, path)
		}
		a.mu.Unlock()

		if state != nil {
			state.SetOffset(path, int64(len(data)))
		}
	}

	if ctx.Err() == nil {
		a.mu.Lock()
		for path := range a.msgStates {
			if _, ok := activeFiles[path]; !ok {
				delete(a.msgStates, path)
			}
		}
		for path := range a.fileSigs {
			if _, ok := activeFiles[path]; !ok {
				delete(a.fileSigs, path)
			}
		}
		a.mu.Unlock()
	}

	return records, nil
}
