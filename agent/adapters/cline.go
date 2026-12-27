package adapters

import (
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
	"time"

	"github.com/TJRedwolf/tokenpulse/agent/store"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

// ClineAdapter reads anonymized token usage from Cline and Roo Code VS Code extension storage.
type ClineAdapter struct {
	mu       sync.Mutex
	uiStates map[string]*clineFileState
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

type clineFileState struct {
	lastLen   int
	size      int64
	modNano   int64
	cacheable bool
	emitted   map[int]struct{}
	totals    map[string]sessionTokenWatermark
}

type clineUIMessage struct {
	Index int
	TS    any
	Usage *clineAPIReqPayload
}

var clineAPIReqStartedMarker = []byte(`"api_req_started"`)

// Inspect the event kind before decoding the string payload of a usage event.
func (m *clineUIMessage) UnmarshalJSON(data []byte) error {
	if !bytes.Contains(data, clineAPIReqStartedMarker) {
		return nil
	}
	var event struct {
		Say  string `json:"say"`
		TS   any    `json:"ts"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(data, &event); err != nil || event.Say != "api_req_started" {
		return err
	}
	var usage clineAPIReqPayload
	if json.Unmarshal([]byte(event.Text), &usage) == nil {
		m.TS, m.Usage = event.TS, &usage
	}
	return nil
}

func readClineUIMessages(ctx context.Context, state OffsetStore, path string) ([]clineUIMessage, int, int64, error) {
	f, _, err := openRegularReadOnly(path)
	if err != nil {
		noteReadFailure(ctx, state, path, err)
		return nil, 0, 0, err
	}
	defer f.Close()
	r := &io.LimitedReader{R: f, N: maxReadFileBytes + 1}
	d := json.NewDecoder(r)
	open, err := d.Token()
	if err != nil || open != json.Delim('[') {
		return nil, 0, 0, fmt.Errorf("invalid Cline message array")
	}
	var msgs []clineUIMessage
	totalCount := 0
	for d.More() {
		if ctx != nil {
			if cerr := ctx.Err(); cerr != nil {
				return nil, 0, 0, cerr
			}
		}
		var m clineUIMessage
		if err := d.Decode(&m); err != nil {
			return nil, 0, 0, err
		}
		if m.Usage != nil {
			m.Index = totalCount
			msgs = append(msgs, m)
		}
		totalCount++
	}
	if _, err := d.Token(); err != nil {
		return nil, 0, 0, err
	}
	if _, err := d.Token(); err != io.EOF || r.N == 0 {
		return nil, 0, 0, fmt.Errorf("invalid or oversized Cline message array")
	}
	return msgs, totalCount, maxReadFileBytes + 1 - r.N, nil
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
	uiStates *map[string]*clineFileState,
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
		records = append(records, collectClineCLI3MessagesFile(ctx, msgFile, deviceID, state, mu, uiStates, forcedTool)...)
	}

	for _, taskDir := range taskDirs {
		if ctx.Err() != nil {
			break
		}
		tf := byTask[taskDir]
		path := firstNonEmpty(tf.uiMessages, tf.taskMetadata)
		source, tracked := state.(*store.Checkpoint)
		if tracked && !source.CanReadFile(path) {
			continue
		}
		before := len(records)
		taskID := filepath.Base(taskDir)
		tool := forcedTool
		if tool == "" {
			tool = clineToolFromPath(taskDir)
		}

		if tf.uiMessages != "" {
			activeUI[tf.uiMessages] = struct{}{}
			uiInfo, uiStatErr := statRegularFile(tf.uiMessages)
			if uiStatErr != nil {
				noteReadFailure(ctx, state, tf.uiMessages, uiStatErr)
				continue
			}
			uiCacheable := time.Since(uiInfo.ModTime()) >= racyDirectory
			mu.Lock()
			var prevUISig *clineFileState
			if *uiStates != nil {
				prevUISig = (*uiStates)[tf.uiMessages]
			}
			mu.Unlock()
			if uiCacheable && prevUISig != nil && prevUISig.cacheable && prevUISig.size == uiInfo.Size() && prevUISig.modNano == uiInfo.ModTime().UnixNano() {
				continue
			}

			msgs, totalCount, size, err := readClineUIMessages(ctx, state, tf.uiMessages)
			if err != nil {
				continue
			}

			var metaModel string
			if tf.taskMetadata != "" {
				if metaData, err := readFileBounded(ctx, state, tf.taskMetadata, maxReadFileBytes); err == nil {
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
			var prev *clineFileState
			if *uiStates != nil {
				prev = (*uiStates)[tf.uiMessages]
			}
			var emitted map[int]struct{}
			if prev != nil && totalCount >= prev.lastLen {
				emitted = make(map[int]struct{}, len(prev.emitted))
				for idx := range prev.emitted {
					emitted[idx] = struct{}{}
				}
			} else {
				emitted = make(map[int]struct{})
			}
			mu.Unlock()

			for _, m := range msgs {
				if _, already := emitted[m.Index]; already {
					continue
				}
				payload := m.Usage
				if payload == nil {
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
					fmt.Sprintf("ui-%d", m.Index),
					"",
					payload.TokensIn,
					payload.TokensOut,
					payload.CacheReads,
					payload.CacheWrites,
					parseTimestamp(m.TS),
				)
				if ok {
					records = append(records, rec)
					emitted[m.Index] = struct{}{}
				}
			}

			mu.Lock()
			if *uiStates == nil {
				*uiStates = make(map[string]*clineFileState)
			}
			(*uiStates)[tf.uiMessages] = &clineFileState{
				lastLen:   totalCount,
				size:      uiInfo.Size(),
				modNano:   uiInfo.ModTime().UnixNano(),
				cacheable: uiCacheable,
				emitted:   emitted,
			}
			mu.Unlock()
			if state != nil {
				state.SetOffset(tf.uiMessages, size)
			}
		} else if tf.taskMetadata != "" {
			metaInfo, metaStatErr := statRegularFile(tf.taskMetadata)
			if metaStatErr != nil {
				noteReadFailure(ctx, state, tf.taskMetadata, metaStatErr)
				continue
			}
			metaCacheable := time.Since(metaInfo.ModTime()) >= racyDirectory
			activeUI[tf.taskMetadata] = struct{}{}
			mu.Lock()
			previous := (*uiStates)[tf.taskMetadata]
			mu.Unlock()
			if metaCacheable && previous != nil && previous.cacheable && previous.size == metaInfo.Size() && previous.modNano == metaInfo.ModTime().UnixNano() {
				continue
			}
			data, err := readFileBounded(ctx, state, tf.taskMetadata, maxReadFileBytes)
			if err != nil {
				continue
			}
			var meta clineTaskMetadata
			if json.Unmarshal(data, &meta) != nil {
				continue
			}
			totals := make(map[string]sessionTokenWatermark)
			var models []string
			for _, usage := range meta.ModelUsage {
				model := firstNonEmpty(usage.ModelID, usage.Model, tool)
				cur, seen := totals[model]
				if !seen {
					models = append(models, model)
				}
				cur.input = satAddTokens(cur.input, usage.TotalTokensIn)
				cur.output = satAddTokens(cur.output, usage.TotalTokensOut)
				cur.cacheRead = satAddTokens(cur.cacheRead, usage.TotalCacheReads)
				cur.cacheWrite = satAddTokens(cur.cacheWrite, usage.TotalCacheWrites)
				totals[model] = cur
			}
			legacyIDs := previous == nil && (state == nil || state.GetOffset("cline-totals\x00"+tf.taskMetadata) == 0)
			for i, model := range models {
				cur := totals[model]
				key := "cline-meta:" + protocol.MakeDedupKey(deviceID, tool, taskDir, model)
				prev, found := loadSessionWatermark(state, key)
				if !found && previous != nil {
					prev, found = previous.totals[model]
				}
				cur.input, cur.output = max(cur.input, prev.input), max(cur.output, prev.output)
				cur.cacheRead, cur.cacheWrite = max(cur.cacheRead, prev.cacheRead), max(cur.cacheWrite, prev.cacheWrite)
				totals[model] = cur
				in, out, cr, cw, changed := cur.delta(prev, found)
				if !changed {
					continue
				}
				msgID := fmt.Sprintf("meta-%s-%d-%d-%d-%d", model, cur.input, cur.output, cur.cacheRead, cur.cacheWrite)
				// Reuse the pre-watermark identity once so upgrades can replay old files safely.
				if legacyIDs && !found {
					msgID = fmt.Sprintf("meta-%d", i)
				}
				if rec, ok := buildRecord(deviceID, tool, model, taskID, msgID, "", in, out, cr, cw, metaInfo.ModTime()); ok {
					saveSessionWatermark(state, key, cur)
					records = append(records, rec)
				}
			}
			mu.Lock()
			if *uiStates == nil {
				*uiStates = make(map[string]*clineFileState)
			}
			(*uiStates)[tf.taskMetadata] = &clineFileState{
				size:      metaInfo.Size(),
				modNano:   metaInfo.ModTime().UnixNano(),
				cacheable: metaCacheable,
				totals:    totals,
			}
			mu.Unlock()
			if state != nil {
				state.SetOffset("cline-totals\x00"+tf.taskMetadata, 1)
			}
		}
		if tracked && len(records) > before {
			source.ClaimFile(path)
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
	ctx context.Context,
	path, deviceID string,
	state OffsetStore,
	mu *sync.Mutex,
	uiStates *map[string]*clineFileState,
	forcedTool string,
) []protocol.UsageRecordDTO {
	if !canReadTrackedFile(state, path) {
		return nil
	}
	info, err := statRegularFile(path)
	if err != nil {
		noteReadFailure(ctx, state, path, err)
		return nil
	}
	cacheable := time.Since(info.ModTime()) >= racyDirectory
	mu.Lock()
	var prevSig *clineFileState
	if *uiStates != nil {
		prevSig = (*uiStates)[path]
	}
	mu.Unlock()
	if cacheable && prevSig != nil && prevSig.cacheable && prevSig.size == info.Size() && prevSig.modNano == info.ModTime().UnixNano() {
		return nil
	}
	data, err := readFileBounded(ctx, state, path, maxReadFileBytes)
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
	var prev *clineFileState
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

	if len(out) > 0 {
		claimTrackedFile(state, path)
	}

	mu.Lock()
	if *uiStates == nil {
		*uiStates = make(map[string]*clineFileState)
	}
	(*uiStates)[path] = &clineFileState{
		lastLen:   len(msgs),
		size:      info.Size(),
		modNano:   info.ModTime().UnixNano(),
		cacheable: cacheable,
		emitted:   emitted,
	}
	mu.Unlock()
	if state != nil {
		state.SetOffset(path, int64(len(data)))
	}
	return out
}
