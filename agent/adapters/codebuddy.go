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

// CodeBuddyAdapter is a read-only adapter for CodeBuddy CLI (~/.codebuddy/projects) and CodeBuddy IDE (CodeBuddyExtension/Data).
type CodeBuddyAdapter struct {
	mu      sync.Mutex
	ideSeen map[string]sessionTokenWatermark
	ideSigs map[string]int64
}

func (a *CodeBuddyAdapter) Name() string {
	return protocol.ToolCodeBuddy
}

func codeBuddyDefaultRoots() []string {
	var roots []string
	if v := strings.TrimSpace(os.Getenv("CODEBUDDY_HOME")); v != "" {
		roots = append(roots, filepath.Join(v, "projects"))
	}
	roots = append(roots,
		"~/.codebuddy/projects",
		"~/.config/CodeBuddyExtension/Data",
		filepath.Join(xdgDataDir("CodeBuddyExtension"), "Data"),
		"~/Library/Application Support/CodeBuddyExtension/Data",
	)
	if localAppData := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); localAppData != "" {
		roots = append(roots, filepath.Join(localAppData, "CodeBuddyExtension", "Data"))
	}
	if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
		roots = append(roots, filepath.Join(appData, "CodeBuddyExtension", "Data"))
	}
	return roots
}

func isCodeBuddyFile(path string, d fs.DirEntry) bool {
	if d.IsDir() {
		return false
	}
	lower := strings.ToLower(d.Name())
	if strings.HasSuffix(lower, ".jsonl") {
		return true
	}
	if strings.HasSuffix(lower, ".json") && strings.EqualFold(filepath.Base(filepath.Dir(path)), "messages") {
		return true
	}
	return false
}

func (a *CodeBuddyAdapter) Detect(roots []string) DetectResult {
	return detectWithRoots(a.Name(), roots, codeBuddyDefaultRoots(), isCodeBuddyFile)
}

func (a *CodeBuddyAdapter) Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error) {
	resolved := resolveRoots(roots, codeBuddyDefaultRoots())
	files, _, err := collectMatchingFiles(resolved, isCodeBuddyFile)
	if err != nil {
		return nil, err
	}

	deviceID := deviceIDFromStore(state)
	var records []protocol.UsageRecordDTO
	ideGroups := make(map[string][]string)

	for _, path := range files {
		if ctx.Err() != nil {
			break
		}
		if strings.HasSuffix(strings.ToLower(path), ".jsonl") {
			records = append(records, collectCodeBuddyJSONL(ctx, path, deviceID, state)...)
			continue
		}
		msgDir := filepath.Dir(path)
		ideGroups[msgDir] = append(ideGroups[msgDir], path)
	}

	activeIDEDirs := make(map[string]struct{}, len(ideGroups))
	for msgDir, msgFiles := range ideGroups {
		if ctx.Err() != nil {
			break
		}
		activeIDEDirs[msgDir] = struct{}{}
		if rec, ok := a.collectCodeBuddyIDEConversation(ctx, msgDir, msgFiles, deviceID, state); ok {
			records = append(records, rec)
		}
	}

	if ctx.Err() == nil {
		a.mu.Lock()
		for dir := range a.ideSeen {
			if _, ok := activeIDEDirs[dir]; !ok {
				delete(a.ideSeen, dir)
			}
		}
		for dir := range a.ideSigs {
			if _, ok := activeIDEDirs[dir]; !ok {
				delete(a.ideSigs, dir)
			}
		}
		a.mu.Unlock()
	}

	return records, nil
}

func collectCodeBuddyJSONL(ctx context.Context, path, deviceID string, state OffsetStore) []protocol.UsageRecordDTO {
	var out []protocol.UsageRecordDTO
	fileSession := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))

	_ = scanJSONLIncrementalFiltered(ctx, path, state, &out, func(line []byte) bool {
		return bytes.Contains(line, []byte("usage")) || bytes.Contains(line, []byte("rawUsage"))
	}, func(line []byte, lineOffset int64) error {
		var entry struct {
			ID        string `json:"id"`
			SessionID string `json:"session_id"`
			CWD       string `json:"cwd"`
			Model     string `json:"model"`
			Timestamp any    `json:"timestamp"`
			Message   *struct {
				ID        string `json:"id"`
				Model     string `json:"model"`
				Timestamp any    `json:"timestamp"`
				Usage     *struct {
					InputTokens              int64 `json:"input_tokens"`
					PromptTokens             int64 `json:"prompt_tokens"`
					OutputTokens             int64 `json:"output_tokens"`
					CompletionTokens         int64 `json:"completion_tokens"`
					CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
					CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
					CacheWriteInputTokens    int64 `json:"cache_write_input_tokens"`
					ThinkingTokens           int64 `json:"thinking_tokens"`
					ReasoningTokens          int64 `json:"reasoning_tokens"`
					PromptTokensDetails      *struct {
						CachedTokens int64 `json:"cached_tokens"`
					} `json:"prompt_tokens_details"`
				} `json:"usage"`
			} `json:"message"`
			ProviderData *struct {
				RawUsage *struct {
					PromptCacheHitTokens    int64  `json:"prompt_cache_hit_tokens"`
					PromptCacheMissTokens   *int64 `json:"prompt_cache_miss_tokens"`
					PromptTokens            int64  `json:"prompt_tokens"`
					InputTokens             int64  `json:"input_tokens"`
					CompletionTokens        int64  `json:"completion_tokens"`
					OutputTokens            int64  `json:"output_tokens"`
					PromptCacheWriteTokens  int64  `json:"prompt_cache_write_tokens"`
					CacheCreationInputToken int64  `json:"cache_creation_input_tokens"`
					CompletionThinkingToken int64  `json:"completion_thinking_tokens"`
					PromptTokensDetails     *struct {
						CachedTokens int64 `json:"cached_tokens"`
					} `json:"prompt_tokens_details"`
					CompletionTokensDetails *struct {
						ReasoningTokens int64 `json:"reasoning_tokens"`
					} `json:"completion_tokens_details"`
				} `json:"rawUsage"`
			} `json:"providerData"`
		}
		if err := json.Unmarshal(line, &entry); err != nil {
			return nil
		}

		var inTok, outTok, crTok, cwTok int64
		if entry.ProviderData != nil && entry.ProviderData.RawUsage != nil {
			ru := entry.ProviderData.RawUsage
			crTok = ru.PromptCacheHitTokens
			if crTok == 0 && ru.PromptTokensDetails != nil {
				crTok = ru.PromptTokensDetails.CachedTokens
			}
			if ru.PromptCacheMissTokens != nil && *ru.PromptCacheMissTokens >= 0 {
				inTok = *ru.PromptCacheMissTokens
			} else {
				prompt := firstPositiveInt64(ru.PromptTokens, ru.InputTokens)
				inTok = subtractCacheRead(prompt, crTok)
			}
			think := ru.CompletionThinkingToken
			if think == 0 && ru.CompletionTokensDetails != nil {
				think = ru.CompletionTokensDetails.ReasoningTokens
			}
			outTok = outputOrReasoning(firstPositiveInt64(ru.CompletionTokens, ru.OutputTokens), think)
			cwTok = firstPositiveInt64(ru.PromptCacheWriteTokens, ru.CacheCreationInputToken)
		} else if entry.Message != nil && entry.Message.Usage != nil {
			mu := entry.Message.Usage
			crTok = mu.CacheReadInputTokens
			if crTok == 0 && mu.PromptTokensDetails != nil {
				crTok = mu.PromptTokensDetails.CachedTokens
			}
			rawIn := firstPositiveInt64(mu.InputTokens, mu.PromptTokens)
			inTok = subtractCacheRead(rawIn, crTok)
			outTok = outputOrReasoning(firstPositiveInt64(mu.OutputTokens, mu.CompletionTokens), firstPositiveInt64(mu.ThinkingTokens, mu.ReasoningTokens))
			cwTok = firstPositiveInt64(mu.CacheCreationInputTokens, mu.CacheWriteInputTokens)
		} else {
			return nil
		}

		model := firstNonEmpty(
			func() string {
				if entry.Message != nil {
					return entry.Message.Model
				}
				return ""
			}(),
			entry.Model,
		)
		if model == "" {
			return nil
		}
		sessionID := firstNonEmpty(entry.SessionID, fileSession)
		msgID := firstNonEmpty(
			entry.ID,
			func() string {
				if entry.Message != nil {
					return entry.Message.ID
				}
				return ""
			}(),
			fmt.Sprintf("off-%d", lineOffset),
		)
		tsVal := entry.Timestamp
		if tsVal == nil && entry.Message != nil {
			tsVal = entry.Message.Timestamp
		}

		if rec, ok := buildRecord(deviceID, protocol.ToolCodeBuddy, model, sessionID, msgID, entry.CWD, inTok, outTok, crTok, cwTok, parseTimestamp(tsVal)); ok {
			out = append(out, rec)
		}
		return nil
	})
	return out
}

func (a *CodeBuddyAdapter) collectCodeBuddyIDEConversation(ctx context.Context, msgDir string, files []string, deviceID string, state OffsetStore) (protocol.UsageRecordDTO, bool) {
	if !canReadTrackedFile(state, msgDir) {
		return protocol.UsageRecordDTO{}, false
	}
	var dirSig int64 = 17
	cacheable := len(files) > 0
	for _, f := range files {
		if info, err := statRegularFile(f); err == nil {
			dirSig = dirSig*31 ^ info.Size() ^ info.ModTime().UnixNano()
			if time.Since(info.ModTime()) < racyDirectory {
				cacheable = false
			}
		} else {
			cacheable = false
		}
	}
	if cacheable && dirSig != 0 {
		a.mu.Lock()
		prevSig, hasSig := a.ideSigs[msgDir]
		a.mu.Unlock()
		if hasSig && prevSig == dirSig {
			return protocol.UsageRecordDTO{}, false
		}
	}
	type parsedExtra struct {
		Model                string `json:"model"`
		ModelName            string `json:"modelName"`
		ModelID              string `json:"modelId"`
		LastStepInputTokens  int64  `json:"lastStepInputTokens"`
		LastStepOutputTokens int64  `json:"lastStepOutputTokens"`
		LastStepCachedInput  int64  `json:"lastStepCachedInputTokens"`
		StatsSnapshot        *struct {
			Model             string `json:"model"`
			CachedInputTokens int64  `json:"cachedInputTokens"`
			CacheMissTokens   *int64 `json:"cacheMissTokens"`
			LastOutputTokens  int64  `json:"lastOutputTokens"`
			CacheWriteTokens  int64  `json:"cacheWriteTokens"`
			ThinkingTokens    int64  `json:"thinkingTokens"`
		} `json:"statsSnapshot"`
	}

	var latestTS time.Time
	var latestExtra *parsedExtra

	for _, f := range files {
		if !canReadTrackedFile(state, f) {
			continue
		}
		data, err := readFileBounded(ctx, state, f, maxReadFileBytes)
		if err != nil {
			continue
		}
		// Never read the "message" field (contains prompt/completion text).
		var msg struct {
			Role      string `json:"role"`
			Extra     string `json:"extra"`
			CreatedAt any    `json:"createdAt"`
		}
		if json.Unmarshal(data, &msg) != nil || msg.Role != "assistant" || strings.TrimSpace(msg.Extra) == "" {
			continue
		}
		var ex parsedExtra
		if json.Unmarshal([]byte(msg.Extra), &ex) != nil {
			continue
		}
		if ex.StatsSnapshot == nil && ex.LastStepInputTokens == 0 {
			continue
		}
		ts := parseTimestamp(msg.CreatedAt)
		if latestExtra == nil || !ts.Before(latestTS) {
			latestTS = ts
			exCopy := ex
			latestExtra = &exCopy
		}
	}

	if latestExtra == nil {
		return protocol.UsageRecordDTO{}, false
	}

	var inTok, outTok, crTok, cwTok int64
	var snapModel string
	if latestExtra.StatsSnapshot != nil {
		s := latestExtra.StatsSnapshot
		snapModel = s.Model
		crTok = s.CachedInputTokens
		if crTok == 0 {
			crTok = latestExtra.LastStepCachedInput
		}
		if s.CacheMissTokens != nil && *s.CacheMissTokens >= 0 {
			inTok = *s.CacheMissTokens
		} else {
			inTok = subtractCacheRead(latestExtra.LastStepInputTokens, crTok)
		}
		outTok = outputOrReasoning(firstPositiveInt64(s.LastOutputTokens, latestExtra.LastStepOutputTokens), s.ThinkingTokens)
		cwTok = s.CacheWriteTokens
	} else {
		crTok = latestExtra.LastStepCachedInput
		inTok = subtractCacheRead(latestExtra.LastStepInputTokens, crTok)
		outTok = latestExtra.LastStepOutputTokens
	}

	curWM := sessionTokenWatermark{
		input:      inTok,
		output:     outTok,
		cacheRead:  crTok,
		cacheWrite: cwTok,
	}

	a.mu.Lock()
	if cacheable {
		if a.ideSigs == nil {
			a.ideSigs = make(map[string]int64)
		}
		a.ideSigs[msgDir] = dirSig
	} else {
		delete(a.ideSigs, msgDir)
	}
	prev, hasPrev := a.ideSeen[msgDir]
	a.mu.Unlock()
	if !hasPrev {
		prev, hasPrev = loadSessionWatermark(state, "codebuddy-ide:"+msgDir)
	}
	emitIn, emitOut, emitCR, emitCW, changed := curWM.delta(prev, hasPrev)
	if !changed {
		if hasPrev {
			a.mu.Lock()
			if a.ideSeen == nil {
				a.ideSeen = make(map[string]sessionTokenWatermark)
			}
			a.ideSeen[msgDir] = prev
			a.mu.Unlock()
		}
		return protocol.UsageRecordDTO{}, false
	}

	mergedWM := curWM
	if hasPrev {
		mergedWM = prev.mergeMax(curWM)
	}
	model := firstNonEmpty(snapModel, latestExtra.Model, latestExtra.ModelName, latestExtra.ModelID, "codebuddy-ide")
	sessionID := filepath.Base(filepath.Dir(msgDir))
	totalTok := satAddTokens(satAddTokens(mergedWM.input, mergedWM.output), satAddTokens(mergedWM.cacheRead, mergedWM.cacheWrite))
	rec, ok := buildRecord(deviceID, protocol.ToolCodeBuddy, model, sessionID, fmt.Sprintf("%s-%d", sessionID, totalTok), "", emitIn, emitOut, emitCR, emitCW, latestTS)
	if !ok {
		return protocol.UsageRecordDTO{}, false
	}
	a.mu.Lock()
	if a.ideSeen == nil {
		a.ideSeen = make(map[string]sessionTokenWatermark)
	}
	a.ideSeen[msgDir] = mergedWM
	a.mu.Unlock()
	saveSessionWatermark(state, "codebuddy-ide:"+msgDir, mergedWM)
	claimTrackedFile(state, msgDir)
	return rec, true
}
