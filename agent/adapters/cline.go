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

// ClineAdapter reads anonymized token usage from Cline and Roo Code VS Code extension storage.
type ClineAdapter struct{}

func (a *ClineAdapter) Name() string {
	return protocol.ToolCline
}

func clineDefaultRoots() []string {
	return []string{
		"~/.config/Code/User/globalStorage/saoudrizwan.claude-dev",
		"~/.config/Code/User/globalStorage/rooveterinaryinc.roo-code",
		"~/.config/Cursor/User/globalStorage/saoudrizwan.claude-dev",
		"~/.config/Cursor/User/globalStorage/rooveterinaryinc.roo-code",
		"~/Library/Application Support/Code/User/globalStorage/saoudrizwan.claude-dev",
		"~/Library/Application Support/Code/User/globalStorage/rooveterinaryinc.roo-code",
	}
}

func isClineTaskFile(_ string, d fs.DirEntry) bool {
	if d.IsDir() {
		return false
	}
	name := strings.ToLower(d.Name())
	return name == "ui_messages.json" || name == "task_metadata.json"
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
	if strings.Contains(lower, "roo-code") || strings.Contains(lower, "rooveterinaryinc") {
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

	// Group files by task directory so we prefer ui_messages.json over task_metadata.json
	// and can borrow default model IDs from task_metadata.json when needed.
	type taskFiles struct {
		uiMessages   string
		taskMetadata string
	}
	byTask := make(map[string]*taskFiles)
	var taskDirs []string
	for _, f := range files {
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

	deviceID := deviceIDFromStore(state)
	var records []protocol.UsageRecordDTO

	for _, taskDir := range taskDirs {
		if ctx.Err() != nil {
			break
		}
		tf := byTask[taskDir]
		taskID := filepath.Base(taskDir)
		tool := clineToolFromPath(taskDir)

		if state != nil {
			uiUnchanged := tf.uiMessages == ""
			if !uiUnchanged {
				if info, err := os.Stat(tf.uiMessages); err == nil && state.GetOffset(tf.uiMessages) == info.Size() {
					uiUnchanged = true
				}
			}
			metaUnchanged := tf.taskMetadata == ""
			if !metaUnchanged {
				if info, err := os.Stat(tf.taskMetadata); err == nil && state.GetOffset(tf.taskMetadata) == info.Size() {
					metaUnchanged = true
				}
			}
			if uiUnchanged && metaUnchanged {
				continue
			}
		}

		var meta *clineTaskMetadata
		var metaModel string
		if tf.taskMetadata != "" {
			if data, err := os.ReadFile(tf.taskMetadata); err == nil {
				var m clineTaskMetadata
				if json.Unmarshal(data, &m) == nil {
					meta = &m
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

		emittedFromUI := false
		if tf.uiMessages != "" {
			info, err := os.Stat(tf.uiMessages)
			if err == nil && (state == nil || state.GetOffset(tf.uiMessages) != info.Size()) {
				if data, err := os.ReadFile(tf.uiMessages); err == nil {
					var msgs []clineUIMessage
					if json.Unmarshal(data, &msgs) == nil {
						for i, m := range msgs {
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
								emittedFromUI = true
							}
						}
					}
					if state != nil {
						state.SetOffset(tf.uiMessages, info.Size())
					}
				}
			} else if err == nil && state != nil && state.GetOffset(tf.uiMessages) == info.Size() {
				// Already processed ui_messages.json for this task.
				emittedFromUI = true
			}
		}

		if !emittedFromUI && tf.taskMetadata != "" && meta != nil {
			info, err := os.Stat(tf.taskMetadata)
			if err == nil && (state == nil || state.GetOffset(tf.taskMetadata) != info.Size()) {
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
						info.ModTime(),
					)
					if ok {
						records = append(records, rec)
					}
				}
				if state != nil {
					state.SetOffset(tf.taskMetadata, info.Size())
				}
			}
		}
	}

	return records, nil
}
