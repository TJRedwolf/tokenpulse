package adapters

import (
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

// ClineAdapter reads anonymized token usage from Cline and Roo Code VS Code extension storage.
type ClineAdapter struct {
	mu       sync.Mutex
	uiStates map[string]*fileEmittedIndices
}

func (a *ClineAdapter) Name() string {
	return protocol.ToolCline
}

func clineDefaultRoots() []string {
	var roots []string
	for _, extID := range []string{
		"saoudrizwan.claude-dev",
		"rooveterinaryinc.roo-cline",
		"rooveterinaryinc.roo-code",
	} {
		roots = append(roots, ideGlobalStorageRoots(extID)...)
	}
	if d := strings.TrimSpace(os.Getenv("CLINE_SESSION_DATA_DIR")); d != "" {
		roots = append(roots, d)
	} else if d := strings.TrimSpace(os.Getenv("CLINE_DATA_DIR")); d != "" {
		roots = append(roots, filepath.Join(expandHome(d), "sessions"))
	} else if d := strings.TrimSpace(os.Getenv("CLINE_DIR")); d != "" {
		roots = append(roots, filepath.Join(expandHome(d), "data", "sessions"))
	}
	roots = append(roots, "~/.cline/data/sessions")
	return roots
}

func isClineTaskFile(_ string, d fs.DirEntry) bool {
	if d.IsDir() {
		return false
	}
	name := strings.ToLower(d.Name())
	return name == "ui_messages.json" || name == "task_metadata.json" || strings.HasSuffix(name, ".messages.json")
}

func (a *ClineAdapter) Detect(roots []string) DetectResult {
	return detectWithRoots(a.Name(), roots, clineDefaultRoots(), isClineTaskFile)
}

type clineUIMessage struct {
	TS   any    `json:"ts"`
	Type string `json:"type"`
	Say  string `json:"say"`
	Text string `json:"text"`
}

type clineAPIReqPayload struct {
	Model       string `json:"model"`
	TokensIn    int64  `json:"tokensIn"`
	TokensOut   int64  `json:"tokensOut"`
	CacheWrites int64  `json:"cacheWrites"`
	CacheReads  int64  `json:"cacheReads"`
}

type clineTaskMetadata struct {
	ModelUsage []struct {
		ModelID          string `json:"model_id"`
		Model            string `json:"model"`
		TotalTokensIn    int64  `json:"total_tokens_in"`
		TotalTokensOut   int64  `json:"total_tokens_out"`
		TotalCacheWrites int64  `json:"total_cache_writes"`
		TotalCacheReads  int64  `json:"total_cache_reads"`
	} `json:"model_usage"`
}

func clineToolFromPath(path string) string {
	lower := strings.ToLower(path)
	if strings.Contains(lower, "kilocode") || strings.Contains(lower, "kilo-code") {
		return protocol.ToolKiloCode
	}
	if strings.Contains(lower, "roo-cline") || strings.Contains(lower, "roo-code") || strings.Contains(lower, "rooveterinaryinc") {
		return protocol.ToolRooCode
	}
	return protocol.ToolCline
}

func (a *ClineAdapter) Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error) {
	resolved := resolveRoots(roots, clineDefaultRoots())
	files, _, err := collectMatchingFiles(resolved, isClineTaskFile)
	if err != nil {
		return nil, err
	}
	return collectClineTaskFiles(ctx, files, deviceIDFromStore(state), state, &a.mu, &a.uiStates, ""), nil
}

func collectClineTaskFiles(
	ctx context.Context,
	files []string,
	deviceID string,
	state OffsetStore,
	mu *sync.Mutex,
	uiStates *map[string]*fileEmittedIndices,
	forcedTool string,
) []protocol.UsageRecordDTO {

	// Group files by task directory so we prefer ui_messages.json over task_metadata.json
	// and can borrow default model IDs from task_metadata.json when needed.
	type taskFiles struct {
		uiMessages   string
		taskMetadata string
	}
	byTask := make(map[string]*taskFiles)
	var taskDirs []string
	var cli3MessageFiles []string
	for _, f := range files {
		if strings.HasSuffix(strings.ToLower(f), ".messages.json") {
			cli3MessageFiles = append(cli3MessageFiles, f)
			continue
		}
		dir := filepath.Dir(f)
		tf, ok := byTask[dir]
		if !ok {
			tf = &taskFiles{}
			byTask[dir] = tf
			taskDirs = append(taskDirs, dir)
		}
		if strings.EqualFold(filepath.Base(f), "ui_messages.json") {
			tf.uiMessages = f
		} else if strings.EqualFold(filepath.Base(f), "task_metadata.json") {
			tf.taskMetadata = f
		}
	}

	var records []protocol.UsageRecordDTO
	activeUI := make(map[string]struct{})

	for _, msgFile := range cli3MessageFiles {
		if ctx.Err() != nil {
			break
		}
		activeUI[msgFile] = struct{}{}
		records = append(records, collectClineCLI3MessagesFile(msgFile, deviceID, state, mu, uiStates, forcedTool)...)
	}

	for _, taskDir := range taskDirs {
		if ctx.Err() != nil {
			break
		}
		tf := byTask[taskDir]
		taskID := filepath.Base(taskDir)
		tool := forcedTool
		if tool == "" {
			tool = clineToolFromPath(taskDir)
		}

		if tf.uiMessages != "" {
			activeUI[tf.uiMessages] = struct{}{}
			uiInfo, uiStatErr := os.Stat(tf.uiMessages)
			if uiStatErr != nil {
				continue
			}
			if state != nil && state.GetOffset(tf.uiMessages) == uiInfo.Size() {
				continue
			}

			data, err := readFileBounded(tf.uiMessages, maxReadFileBytes)
			if err != nil {
				continue
			}
			var msgs []clineUIMessage
			if json.Unmarshal(data, &msgs) != nil {
				continue
			}

			var metaModel string
			if tf.taskMetadata != "" {
				if metaData, err := readFileBounded(tf.taskMetadata, maxReadFileBytes); err == nil {
					var m clineTaskMetadata
					if json.Unmarshal(metaData, &m) == nil {
						for _, mu := range m.ModelUsage {
							if mu.ModelID != "" {
								metaModel = mu.ModelID
								break
							}
							if mu.Model != "" {
								metaModel = mu.Model
								break
							}
						}
					}
				}
			}

			mu.Lock()
			var prev *fileEmittedIndices
			if *uiStates != nil {
				prev = (*uiStates)[tf.uiMessages]
			}
			var emitted map[int]struct{}
			if prev != nil && len(msgs) >= prev.lastLen {
				emitted = make(map[int]struct{}, len(prev.emitted))
				for idx := range prev.emitted {
					emitted[idx] = struct{}{}
				}
			} else {
				emitted = make(map[int]struct{})
			}
			mu.Unlock()

			for i, m := range msgs {
				if _, already := emitted[i]; already {
					continue
				}
				if m.Say != "api_req_started" || m.Text == "" {
					continue
				}
				var payload clineAPIReqPayload
				if json.Unmarshal([]byte(m.Text), &payload) != nil {
					continue
				}
				model := payload.Model
				if model == "" {
					model = metaModel
				}
				if model == "" {
					model = tool
				}
				rec, ok := buildRecord(
					deviceID,
					tool,
					model,
					taskID,
					fmt.Sprintf("ui-%d", i),
					"",
					payload.TokensIn,
					payload.TokensOut,
					payload.CacheReads,
					payload.CacheWrites,
					parseTimestamp(m.TS),
				)
				if ok {
					records = append(records, rec)
					emitted[i] = struct{}{}
				}
			}

			mu.Lock()
			if *uiStates == nil {
				*uiStates = make(map[string]*fileEmittedIndices)
			}
			(*uiStates)[tf.uiMessages] = &fileEmittedIndices{
				lastLen: len(msgs),
				emitted: emitted,
			}
			mu.Unlock()
			if state != nil {
				state.SetOffset(tf.uiMessages, int64(len(data)))
			}
			continue
		}

		// Only fall back to task_metadata.json when ui_messages.json does not exist.
		if tf.taskMetadata != "" {
			metaInfo, metaStatErr := os.Stat(tf.taskMetadata)
			if metaStatErr != nil {
				continue
			}
			if state != nil && state.GetOffset(tf.taskMetadata) == metaInfo.Size() {
				continue
			}
			data, err := readFileBounded(tf.taskMetadata, maxReadFileBytes)
			if err != nil {
				continue
			}
			var meta clineTaskMetadata
			if json.Unmarshal(data, &meta) != nil {
				continue
			}
			for i, mu := range meta.ModelUsage {
				model := mu.ModelID
				if model == "" {
					model = mu.Model
				}
				if model == "" {
					model = tool
				}
				rec, ok := buildRecord(
					deviceID,
					tool,
					model,
					taskID,
					fmt.Sprintf("meta-%d", i),
					"",
					mu.TotalTokensIn,
					mu.TotalTokensOut,
					mu.TotalCacheReads,
					mu.TotalCacheWrites,
					metaInfo.ModTime(),
				)
				if ok {
					records = append(records, rec)
				}
			}
			if state != nil {
				state.SetOffset(tf.taskMetadata, int64(len(data)))
			}
		}
	}

	if ctx.Err() == nil {
		mu.Lock()
		for path := range *uiStates {
			if _, ok := activeUI[path]; !ok {
				delete(*uiStates, path)
			}
		}
		mu.Unlock()
	}

	return records
}

func collectClineCLI3MessagesFile(
	path, deviceID string,
	state OffsetStore,
	mu *sync.Mutex,
	uiStates *map[string]*fileEmittedIndices,
	forcedTool string,
) []protocol.UsageRecordDTO {
	info, err := os.Stat(path)
	if err != nil {
		return nil
	}
	if state != nil && state.GetOffset(path) == info.Size() {
		return nil
	}
	data, err := readFileBounded(path, maxReadFileBytes)
	if err != nil {
		return nil
	}
	var msgs []struct {
		TS        any `json:"ts"`
		ModelInfo *struct {
			ID string `json:"id"`
		} `json:"modelInfo"`
		Metrics *struct {
			InputTokens      int64 `json:"inputTokens"`
			OutputTokens     int64 `json:"outputTokens"`
			CacheReadTokens  int64 `json:"cacheReadTokens"`
			CacheWriteTokens int64 `json:"cacheWriteTokens"`
		} `json:"metrics"`
	}
	if json.Unmarshal(data, &msgs) != nil {
		return nil
	}

	mu.Lock()
	var prev *fileEmittedIndices
	if *uiStates != nil {
		prev = (*uiStates)[path]
	}
	emitted := make(map[int]struct{})
	if prev != nil && len(msgs) >= prev.lastLen {
		for idx := range prev.emitted {
			emitted[idx] = struct{}{}
		}
	}
	mu.Unlock()

	tool := forcedTool
	if tool == "" {
		tool = protocol.ToolCline
	}
	sessionID := filepath.Base(filepath.Dir(path))
	var out []protocol.UsageRecordDTO

	for i, m := range msgs {
		if _, already := emitted[i]; already || m.Metrics == nil {
			continue
		}
		model := tool
		if m.ModelInfo != nil && strings.TrimSpace(m.ModelInfo.ID) != "" {
			model = strings.TrimSpace(m.ModelInfo.ID)
		}
		inTok := subtractCacheRead(m.Metrics.InputTokens, m.Metrics.CacheReadTokens)
		rec, ok := buildRecord(
			deviceID,
			tool,
			model,
			sessionID,
			fmt.Sprintf("cli3-%d", i),
			"",
			inTok,
			m.Metrics.OutputTokens,
			m.Metrics.CacheReadTokens,
			m.Metrics.CacheWriteTokens,
			parseTimestamp(m.TS),
		)
		if ok {
			out = append(out, rec)
			emitted[i] = struct{}{}
		}
	}

	mu.Lock()
	if *uiStates == nil {
		*uiStates = make(map[string]*fileEmittedIndices)
	}
	(*uiStates)[path] = &fileEmittedIndices{
		lastLen: len(msgs),
		emitted: emitted,
	}
	mu.Unlock()
	if state != nil {
		state.SetOffset(path, int64(len(data)))
	}
	return out
}
