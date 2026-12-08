package adapters

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

// GeminiCLIAdapter reads anonymized token usage from Gemini CLI local chat session JSON files.
type GeminiCLIAdapter struct{}

func (a *GeminiCLIAdapter) Name() string {
	return protocol.ToolGeminiCLI
}

func geminiDefaultRoots() []string {
	return []string{"~/.gemini/tmp"}
}

func isGeminiChatFile(path string, d fs.DirEntry) bool {
	if d.IsDir() || !strings.HasSuffix(strings.ToLower(d.Name()), ".json") {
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

	for _, path := range files {
		if ctx.Err() != nil {
			break
		}
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		if state != nil && state.GetOffset(path) == info.Size() {
			continue
		}

		data, err := os.ReadFile(path)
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

		for i, msg := range session.Messages {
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
			}
		}

		if state != nil {
			state.SetOffset(path, info.Size())
		}
	}

	return records, nil
}
