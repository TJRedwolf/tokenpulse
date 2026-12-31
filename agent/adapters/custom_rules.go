package adapters

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/TJRedwolf/tokenpulse/agent/config"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"gopkg.in/yaml.v3"
)

const (
	maxCustomRules              = 64
	maxCustomRulesFileBytes     = 1 << 20
	maxCustomRuleFieldPathBytes = 256
	maxCustomRuleFieldPathDepth = 32
	maxCustomRuleWalkDepth      = 32
	maxCustomRuleFiles          = 10000
)

var reservedCustomToolNames = map[string]struct{}{
	protocol.ToolClaudeCode: {}, protocol.ToolCodex: {}, protocol.ToolGeminiCLI: {},
	protocol.ToolOpenCode: {}, protocol.ToolCline: {}, protocol.ToolRooCode: {},
	protocol.ToolAntigravity: {}, protocol.ToolPi: {}, protocol.ToolHermes: {},
	protocol.ToolCursor: {}, protocol.ToolKiloCode: {}, protocol.ToolOpenClaw: {},
	protocol.ToolCopilot: {}, protocol.ToolKimi: {}, protocol.ToolCodeBuddy: {},
	protocol.ToolWorkBuddy: {}, protocol.ToolDeepSeekHarness: {}, protocol.ToolCodeFuse: {},
	protocol.ToolQoder: {}, protocol.ToolGrok: {}, protocol.ToolZed: {}, protocol.ToolGoose: {},
	protocol.ToolZCode: {}, protocol.ToolKiro: {}, protocol.ToolOMP: {}, protocol.ToolCraft: {},
	protocol.ToolDroid: {}, protocol.ToolDevin: {}, protocol.ToolMiniMaxCode: {}, protocol.ToolRaft: {},
	protocol.ToolCindy: {}, protocol.ToolStepCode: {}, protocol.ToolAlma: {}, protocol.ToolCatPaw: {},
	protocol.ToolDim: {}, protocol.ToolLiveAgent: {}, protocol.ToolOpenMausBot: {},
	protocol.ToolCustom: {}, protocol.ToolOTLP: {}, protocol.ToolHook: {},
}

// CustomRulesAdapter executes user-defined YAML/JSON log parsing rules in read-only mode.
type CustomRulesAdapter struct {
	Rules []config.CustomRule
	mu    sync.Mutex
	files map[string]customJSONFile
}

type customJSONFile struct {
	sig     fileSizeMtimeSig
	emitted *fileEmittedIndices
}

type ruleOffsets struct {
	OffsetStore
	prefix string
}

func (s ruleOffsets) GetOffset(path string) int64      { return s.OffsetStore.GetOffset(s.prefix + path) }
func (s ruleOffsets) SetOffset(path string, off int64) { s.OffsetStore.SetOffset(s.prefix+path, off) }

// NewCustomRulesAdapter constructs an adapter for the given declarative rules.
func NewCustomRulesAdapter(rules []config.CustomRule) *CustomRulesAdapter {
	return &CustomRulesAdapter{Rules: validCustomRules(rules)}
}

// Rules is exported, so also filter rules supplied directly to the adapter.
func validCustomRules(rules []config.CustomRule) []config.CustomRule {
	if len(rules) > maxCustomRules {
		rules = rules[:maxCustomRules]
	}
	valid := make([]config.CustomRule, 0, len(rules))
	seen := make(map[string]struct{}, len(rules))
	for _, rule := range rules {
		normalized, err := normalizeCustomRule(rule)
		if err != nil {
			continue
		}
		if _, ok := seen[normalized.Name]; ok {
			continue
		}
		seen[normalized.Name] = struct{}{}
		valid = append(valid, normalized)
	}
	return valid
}

// ParseCustomRules parses custom rules from YAML or JSON bytes.
func ParseCustomRules(data []byte) ([]config.CustomRule, error) {
	if len(data) > maxCustomRulesFileBytes {
		return nil, fmt.Errorf("custom rules file exceeds %d bytes", maxCustomRulesFileBytes)
	}
	var wrapper struct {
		CustomRules []config.CustomRule `yaml:"custom_rules" json:"custom_rules"`
	}
	if err := yaml.Unmarshal(data, &wrapper); err == nil && wrapper.CustomRules != nil {
		return normalizeParsedCustomRules(wrapper.CustomRules)
	}
	var list []config.CustomRule
	if err := yaml.Unmarshal(data, &list); err != nil {
		return nil, err
	}
	return normalizeParsedCustomRules(list)
}

func normalizeParsedCustomRules(rules []config.CustomRule) ([]config.CustomRule, error) {
	if len(rules) > maxCustomRules {
		return nil, fmt.Errorf("custom rules exceed maximum of %d", maxCustomRules)
	}
	valid := make([]config.CustomRule, 0, len(rules))
	seen := make(map[string]struct{}, len(rules))
	for i, rule := range rules {
		normalized, err := normalizeCustomRule(rule)
		if err != nil {
			return nil, fmt.Errorf("custom rule %d: %w", i+1, err)
		}
		if _, ok := seen[normalized.Name]; ok {
			return nil, fmt.Errorf("custom rule %d: duplicate tool name", i+1)
		}
		seen[normalized.Name] = struct{}{}
		valid = append(valid, normalized)
	}
	return valid, nil
}

func normalizeCustomRule(rule config.CustomRule) (config.CustomRule, error) {
	rule.Name = strings.TrimSpace(rule.Name)
	if !isValidCustomToolName(rule.Name) {
		return config.CustomRule{}, fmt.Errorf("invalid tool name")
	}
	if _, reserved := reservedCustomToolNames[rule.Name]; reserved {
		return config.CustomRule{}, fmt.Errorf("reserved tool name")
	}

	rule.Glob = strings.TrimSpace(rule.Glob)
	if rule.Glob == "" || hasParentTraversal(rule.Glob) {
		return config.CustomRule{}, fmt.Errorf("invalid glob")
	}
	// path.Match checks the remaining pattern even after a prefix mismatch.
	if _, err := path.Match(filepath.ToSlash(rule.Glob), ""); err != nil {
		return config.CustomRule{}, fmt.Errorf("invalid glob")
	}

	rule.Format = strings.ToLower(strings.TrimSpace(rule.Format))
	if rule.Format == "" {
		rule.Format = "jsonl"
	}
	if rule.Format != "json" && rule.Format != "jsonl" {
		return config.CustomRule{}, fmt.Errorf("unsupported format")
	}

	fields := []string{
		rule.Fields.Model, rule.Fields.InputTokens, rule.Fields.OutputTokens,
		rule.Fields.CacheReadTokens, rule.Fields.CacheWriteTokens, rule.Fields.SessionID,
		rule.Fields.MessageID, rule.Fields.ProjectPath, rule.Fields.Timestamp,
	}
	for _, field := range fields {
		if field != "" && !isValidCustomFieldPath(field) {
			return config.CustomRule{}, fmt.Errorf("invalid field path")
		}
	}
	if !isValidCustomFieldPath(rule.Fields.Model) {
		return config.CustomRule{}, fmt.Errorf("model field path is required")
	}
	return rule, nil
}

func isValidCustomToolName(name string) bool {
	if name == "" || len(name) > protocol.MaxToolLen {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_' {
			if i == 0 && (c == '-' || c == '_') {
				return false
			}
			continue
		}
		return false
	}
	return true
}

func isValidCustomFieldPath(path string) bool {
	path = strings.TrimSpace(path)
	if path == "" || len(path) > maxCustomRuleFieldPathBytes {
		return false
	}
	parts := strings.Split(path, ".")
	if len(parts) > maxCustomRuleFieldPathDepth {
		return false
	}
	for _, part := range parts {
		if strings.TrimSpace(part) == "" {
			return false
		}
	}
	return true
}

func (a *CustomRulesAdapter) Name() string {
	return protocol.ToolCustom
}

func (a *CustomRulesAdapter) Detect(roots []string) DetectResult {
	res := DetectResult{Tool: a.Name()}
	if len(a.Rules) == 0 {
		return res
	}

	seen := make(map[string]struct{})
	pathSeen := make(map[string]struct{})
	addPath := func(dir string) {
		dir = filepath.Clean(dir)
		if dir == "" || dir == "." {
			return
		}
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			if _, ok := pathSeen[dir]; !ok {
				pathSeen[dir] = struct{}{}
				res.Paths = append(res.Paths, dir)
			}
		}
	}

	for _, rule := range validCustomRules(a.Rules) {
		for _, p := range expandRulePatterns(rule.Glob, roots) {
			addPath(globBaseDir(p))
		}
		files := matchRuleGlob(context.Background(), rule.Glob, roots)
		for _, f := range files {
			addPath(filepath.Dir(f))
			if _, ok := seen[f]; ok {
				continue
			}
			seen[f] = struct{}{}
			res.FileCount++
			res.Detected = true
			if fh, _, err := openRegularReadOnly(f); err == nil {
				_ = fh.Close()
				res.Readable = true
			}
		}
	}
	sort.Strings(res.Paths)
	return res
}

func (a *CustomRulesAdapter) Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error) {
	rules := validCustomRules(a.Rules)
	if len(rules) == 0 {
		return nil, nil
	}

	deviceID := deviceIDFromStore(state)
	var records []protocol.UsageRecordDTO
	var scanErr error
	// Published snapshots are immutable. A discarded checkpoint must leave both
	// the fast path and the per-message history at the last successful collection.
	a.mu.Lock()
	previous := a.files
	a.mu.Unlock()
	pending := make(map[string]customJSONFile)
	filesByRule := make([][]string, len(rules))
	readers := make(map[string]int)
	for i, rule := range rules {
		if ctx.Err() != nil {
			return nil, nil
		}
		filesByRule[i] = matchRuleGlob(ctx, rule.Glob, roots)
		for _, path := range filesByRule[i] {
			readers[path]++
		}
	}

	for i, rule := range rules {
		if ctx.Err() != nil {
			break
		}
		compiledFields := compileCustomFields(rule.Fields)
		var scoped OffsetStore

		for _, path := range filesByRule[i] {
			if ctx.Err() != nil {
				break
			}
			readerState := state
			if state != nil && readers[path] > 1 {
				if scoped == nil {
					definition, _ := json.Marshal(rule)
					scoped = ruleOffsets{state, protocol.HashOneWay(string(definition)) + "\x00"}
				}
				readerState = scoped
			}
			switch rule.Format {
			case "json":
				sigKey := path
				if scoped != nil {
					sigKey = scoped.(ruleOffsets).prefix + path
				}
				prev, cached := previous[sigKey]
				if cached {
					pending[sigKey] = prev
				}
				sig, ok, cacheable := statFileSig(path)
				if !ok {
					_, err := statRegularFile(path)
					noteReadFailure(ctx, state, path, err)
					continue
				}
				if cacheable && cached && prev.sig == sig {
					continue
				}
				data, err := readFileBounded(ctx, state, path, maxReadFileBytes)
				if err != nil {
					continue
				}
				prevEmitted := prev.emitted
				if prevEmitted == nil {
					prevEmitted = loadCustomJSONMessageState(state, sigKey)
				}
				// Before per-item checkpoints, the Hub only knew idx-N. Replay those
				// keys until this pass commits, even when the file length is unchanged.
				legacyIndex := prevEmitted == nil && state != nil && state.GetOffset(sigKey) > 0
				recs, valid, nextEmitted := extractCustomJSONIncremental(deviceID, rule.Name, path, compiledFields, data, prevEmitted, legacyIndex)
				if !valid {
					continue
				}
				records = append(records, recs...)
				next := customJSONFile{emitted: nextEmitted}
				if cacheable {
					next.sig = sig
				}
				pending[sigKey] = next
				if readerState != nil {
					readerState.SetOffset(path, int64(len(data)))
				}
				saveCustomJSONMessageState(state, sigKey, nextEmitted)
			default: // "jsonl"
				if err := scanJSONLIncremental(ctx, path, readerState, &records, func(line []byte, lineOffset int64) error {
					var obj map[string]any
					if !decodeCustomJSON(line, &obj) {
						return nil
					}
					if rec, ok := extractCustomRecord(deviceID, rule.Name, path, fmt.Sprintf("off-%d", lineOffset), compiledFields, obj); ok {
						records = append(records, rec)
					}
					return nil
				}); err != nil && ctx.Err() == nil {
					scanErr = errors.Join(scanErr, fmt.Errorf("custom rule %q JSONL scan failed: %w", rule.Name, err))
				}
			}
		}
	}

	if scanErr != nil {
		return records, scanErr
	}
	if ctx.Err() != nil {
		// The caller can still commit a partial pass. Keep unvisited files intact.
		for path, cached := range previous {
			if _, visited := pending[path]; !visited {
				pending[path] = cached
			}
		}
	}
	publish := func() {
		a.mu.Lock()
		a.files = pending
		a.mu.Unlock()
	}
	if checkpoint, ok := state.(interface{ OnFileCommit(func()) }); ok {
		checkpoint.OnFileCommit(publish)
	} else {
		publish()
	}
	return records, nil
}

type compiledCustomFields struct {
	model       []string
	input       []string
	output      []string
	cacheRead   []string
	cacheWrite  []string
	sessionID   []string
	messageID   []string
	projectPath []string
	timestamp   []string
}

func compileDotPath(dotPath string) []string {
	dotPath = strings.TrimSpace(dotPath)
	if !isValidCustomFieldPath(dotPath) {
		return nil
	}
	return strings.Split(dotPath, ".")
}

func compileCustomFields(f config.CustomRuleFields) compiledCustomFields {
	return compiledCustomFields{
		model:       compileDotPath(f.Model),
		input:       compileDotPath(f.InputTokens),
		output:      compileDotPath(f.OutputTokens),
		cacheRead:   compileDotPath(f.CacheReadTokens),
		cacheWrite:  compileDotPath(f.CacheWriteTokens),
		sessionID:   compileDotPath(f.SessionID),
		messageID:   compileDotPath(f.MessageID),
		projectPath: compileDotPath(f.ProjectPath),
		timestamp:   compileDotPath(f.Timestamp),
	}
}

// Keep the original numeric literals so rounding cannot turn a fraction into an integer.
func decodeCustomJSON(data []byte, dst any) bool {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	return dec.Decode(dst) == nil && len(bytes.TrimSpace(data[dec.InputOffset():])) == 0
}

const customJSONMessageStatePrefix = "v1:"

func customJSONMessageStateKey(path string) string {
	return path
}

func customJSONItemKey(fields compiledCustomFields, obj map[string]any) string {
	if msgID := lookupStringParts(obj, fields.messageID); msgID != "" {
		identity := lookupStringParts(obj, fields.sessionID)
		if identity != "" {
			identity += "\x00"
		}
		return "id:" + protocol.HashOneWay(identity+msgID)
	}
	// Use only configured usage metadata. A missing timestamp must stay zero here:
	// buildRecord's wall-clock fallback would change the key on every replay.
	data, err := json.Marshal([]any{
		lookupStringParts(obj, fields.model),
		protocol.HashOneWay(lookupStringParts(obj, fields.sessionID)),
		protocol.HashOneWay(lookupStringParts(obj, fields.projectPath)),
		parseTimestamp(lookupAnyParts(obj, fields.timestamp)),
		lookupInt64Parts(obj, fields.input), lookupInt64Parts(obj, fields.output),
		lookupInt64Parts(obj, fields.cacheRead), lookupInt64Parts(obj, fields.cacheWrite),
	})
	if err != nil {
		return ""
	}
	return "usage:" + protocol.HashOneWay(string(data))
}

func loadCustomJSONMessageState(state OffsetStore, path string) *fileEmittedIndices {
	store, ok := state.(fileFingerprintStore)
	if !ok {
		return nil
	}
	encoded := store.GetFileFingerprint(customJSONMessageStateKey(path))
	if !strings.HasPrefix(encoded, customJSONMessageStatePrefix) {
		return nil
	}
	emitted := make(map[string]struct{})
	for _, key := range strings.Split(strings.TrimPrefix(encoded, customJSONMessageStatePrefix), ",") {
		if key != "" {
			emitted[key] = struct{}{}
		}
	}
	return &fileEmittedIndices{emittedKeys: emitted}
}

func saveCustomJSONMessageState(state OffsetStore, path string, emitted *fileEmittedIndices) {
	store, ok := state.(fileFingerprintStore)
	if !ok || emitted == nil {
		return
	}
	keys := make([]string, 0, len(emitted.emittedKeys))
	for key := range emitted.emittedKeys {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	store.SetFileFingerprint(customJSONMessageStateKey(path), customJSONMessageStatePrefix+strings.Join(keys, ","))
}

func extractCustomJSON(deviceID, toolName, path string, fields compiledCustomFields, data []byte) ([]protocol.UsageRecordDTO, bool) {
	recs, valid, _ := extractCustomJSONIncremental(deviceID, toolName, path, fields, data, nil, false)
	return recs, valid
}

func nextCustomJSONOccurrence(counts map[string]int, key string) string {
	counts[key]++
	return key + ":" + strconv.Itoa(counts[key])
}

// Each distinct v1 body was already sent once. Reserve a free occurrence for
// every match before assigning keys to this array, even across partial replays.
func migrateCustomJSONBodies(fields compiledCustomFields, items []map[string]any, emitted map[string]struct{}, remaining int) {
	reserved := make(map[string]int)
	for _, obj := range items {
		if lookupStringParts(obj, fields.messageID) != "" {
			continue
		}
		encoded, err := json.Marshal(obj)
		if err != nil {
			continue
		}
		old := "body:" + protocol.HashOneWay(string(encoded))
		if _, known := emitted[old]; !known {
			continue
		}
		key := customJSONItemKey(fields, obj)
		if key == "" {
			continue
		}
		for {
			slot := nextCustomJSONOccurrence(reserved, key)
			if _, used := emitted[slot]; !used {
				emitted[slot] = struct{}{}
				break
			}
		}
		delete(emitted, old)
		remaining--
		if remaining == 0 {
			return
		}
	}
}

func extractCustomJSONIncremental(deviceID, toolName, path string, fields compiledCustomFields, data []byte, prev *fileEmittedIndices, legacyIndex bool) ([]protocol.UsageRecordDTO, bool, *fileEmittedIndices) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, false, nil
	}
	if trimmed[0] == '[' {
		var items []map[string]any
		if !decodeCustomJSON(trimmed, &items) {
			return nil, false, nil
		}
		emitted := make(map[string]struct{})
		legacyBodies := 0
		if prev != nil {
			for key := range prev.emittedKeys {
				emitted[key] = struct{}{}
				if strings.HasPrefix(key, "body:") {
					legacyBodies++
				}
			}
		}
		if legacyBodies > 0 {
			migrateCustomJSONBodies(fields, items, emitted, legacyBodies)
		}
		occurrences := make(map[string]int)
		var out []protocol.UsageRecordDTO
		for i, obj := range items {
			key := customJSONItemKey(fields, obj)
			if key == "" {
				continue
			}
			if strings.HasPrefix(key, "usage:") {
				key = nextCustomJSONOccurrence(occurrences, key)
			}
			if _, already := emitted[key]; already {
				continue
			}
			fallback := key
			if legacyIndex {
				fallback = fmt.Sprintf("idx-%d", i)
			}
			if rec, ok := extractCustomRecord(deviceID, toolName, path, fallback, fields, obj); ok {
				out = append(out, rec)
				emitted[key] = struct{}{}
			}
		}
		return out, true, &fileEmittedIndices{emittedKeys: emitted}
	}

	var obj map[string]any
	if !decodeCustomJSON(trimmed, &obj) {
		return nil, false, nil
	}
	if rec, ok := extractCustomRecord(deviceID, toolName, path, filepath.Base(path), fields, obj); ok {
		return []protocol.UsageRecordDTO{rec}, true, nil
	}
	return nil, true, nil
}

func extractCustomRecord(deviceID, toolName, path, fallbackMsgID string, fields compiledCustomFields, obj map[string]any) (protocol.UsageRecordDTO, bool) {
	model := lookupStringParts(obj, fields.model)
	if model == "" {
		return protocol.UsageRecordDTO{}, false
	}

	in := lookupInt64Parts(obj, fields.input)
	out := lookupInt64Parts(obj, fields.output)
	cacheRead := lookupInt64Parts(obj, fields.cacheRead)
	cacheWrite := lookupInt64Parts(obj, fields.cacheWrite)

	sessionID := lookupStringParts(obj, fields.sessionID)
	if sessionID == "" {
		sessionID = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	}
	msgID := lookupStringParts(obj, fields.messageID)
	if msgID == "" {
		msgID = fallbackMsgID
	}
	projectPath := lookupStringParts(obj, fields.projectPath)
	ts := parseTimestamp(lookupAnyParts(obj, fields.timestamp))

	return buildRecord(deviceID, toolName, model, sessionID, msgID, projectPath, in, out, cacheRead, cacheWrite, ts)
}

func lookupAnyParts(obj map[string]any, parts []string) any {
	if len(parts) == 0 || obj == nil {
		return nil
	}
	var cur any = obj
	for _, p := range parts {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur, ok = m[p]
		if !ok {
			return nil
		}
	}
	return cur
}

func lookupStringParts(obj map[string]any, parts []string) string {
	v := lookupAnyParts(obj, parts)
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

func lookupInt64Parts(obj map[string]any, parts []string) int64 {
	v := lookupAnyParts(obj, parts)
	switch n := v.(type) {
	case float64:
		return safeFloatToTokens(n)
	case int64:
		return clampTokens(n)
	case int:
		return clampTokens(int64(n))
	case json.Number:
		if val, err := n.Int64(); err == nil {
			return clampTokens(val)
		}
	case string:
		if val, err := strconv.ParseInt(strings.TrimSpace(n), 10, 64); err == nil {
			return clampTokens(val)
		}
	}
	return 0
}

func hasParentTraversal(pattern string) bool {
	for _, seg := range strings.FieldsFunc(pattern, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return true
		}
	}
	return false
}

func isBareRecursiveBase(prefix string) bool {
	if strings.TrimSpace(prefix) == "" {
		return true
	}
	baseDir := filepath.Clean(prefix)
	if baseDir == "." || baseDir == string(filepath.Separator) {
		return true
	}
	vol := filepath.VolumeName(baseDir)
	return vol != "" && baseDir == vol+string(filepath.Separator)
}

func canonicalPathOrAbs(p string) string {
	abs, err := filepath.Abs(filepath.Clean(p))
	if err != nil {
		abs = filepath.Clean(p)
	}
	if eval, err := filepath.EvalSymlinks(abs); err == nil {
		return eval
	}
	var tail []string
	cur := abs
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return abs
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if eval, err := filepath.EvalSymlinks(cur); err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				eval = filepath.Join(eval, tail[i])
			}
			return eval
		}
	}
}

func canonicalCustomRoots(roots []string) []string {
	resolved := resolveRoots(roots, nil)
	if len(resolved) == 0 {
		return nil
	}
	out := make([]string, 0, len(resolved))
	for _, r := range resolved {
		out = append(out, canonicalPathOrAbs(r))
	}
	return out
}

func isPathWithinRoots(path string, canonicalRoots []string) bool {
	target := canonicalPathOrAbs(path)
	for _, root := range canonicalRoots {
		rel, err := filepath.Rel(root, target)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func expandRulePatterns(pattern string, roots []string) []string {
	raw := strings.TrimSpace(pattern)
	if raw == "" || hasParentTraversal(raw) {
		return nil
	}
	expanded := expandHome(raw)
	if expanded == "" || hasParentTraversal(expanded) {
		return nil
	}

	resolvedRoots := resolveRoots(roots, nil)
	if len(resolvedRoots) == 0 {
		if prefix, _, hasRec := strings.Cut(expanded, "**"); hasRec && isBareRecursiveBase(prefix) {
			return nil
		}
		return []string{expanded}
	}

	canonRoots := canonicalCustomRoots(resolvedRoots)
	if filepath.IsAbs(expanded) || strings.HasPrefix(raw, "~") {
		if !isPathWithinRoots(globBaseDir(expanded), canonRoots) {
			return nil
		}
		return []string{expanded}
	}
	patterns := make([]string, 0, len(resolvedRoots))
	for _, r := range resolvedRoots {
		joined := filepath.Join(r, expanded)
		if isPathWithinRoots(globBaseDir(joined), canonRoots) {
			patterns = append(patterns, joined)
		}
	}
	return patterns
}

func globBaseDir(pattern string) string {
	dir := pattern
	if prefix, _, ok := strings.Cut(pattern, "**"); ok {
		dir = filepath.Clean(prefix)
		if dir == "" {
			return "."
		}
	} else {
		dir = filepath.Dir(pattern)
	}
	for strings.ContainsAny(dir, "*?[") {
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return filepath.Clean(dir)
}

func collapseGlobStars(parts []string) []string {
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "**" && len(out) > 0 && out[len(out)-1] == "**" {
			continue
		}
		out = append(out, p)
	}
	return out
}

func matchGlobSegments(relParts, patParts []string) bool {
	patParts = collapseGlobStars(patParts)
	n := len(relParts)
	m := len(patParts)
	prev := make([]bool, m+1)
	curr := make([]bool, m+1)
	prev[m] = true
	for j := m - 1; j >= 0; j-- {
		if patParts[j] == "**" {
			prev[j] = prev[j+1]
		}
	}
	for i := n - 1; i >= 0; i-- {
		clear(curr)
		for j := m - 1; j >= 0; j-- {
			if patParts[j] == "**" {
				curr[j] = curr[j+1] || prev[j]
			} else if ok, err := filepath.Match(patParts[j], relParts[i]); err == nil && ok {
				curr[j] = prev[j+1]
			}
		}
		prev, curr = curr, prev
	}
	return prev[0]
}

func matchRuleGlob(ctx context.Context, pattern string, roots []string) []string {
	patterns := expandRulePatterns(pattern, roots)
	if len(patterns) == 0 {
		return nil
	}
	canonRoots := canonicalCustomRoots(roots)

	seen := make(map[string]struct{})
	var out []string
	for _, p := range patterns {
		if ctx != nil && ctx.Err() != nil {
			break
		}
		if len(out) >= maxCustomRuleFiles {
			break
		}
		if !strings.Contains(p, "**") {
			matches, err := filepath.Glob(p)
			if err != nil {
				continue
			}
			for _, m := range matches {
				if ctx != nil && ctx.Err() != nil {
					break
				}
				if len(out) >= maxCustomRuleFiles {
					break
				}
				if _, err := statRegularFile(m); err != nil {
					continue
				}
				if len(canonRoots) > 0 && !isPathWithinRoots(m, canonRoots) {
					continue
				}
				if _, ok := seen[m]; !ok {
					seen[m] = struct{}{}
					out = append(out, m)
				}
			}
			continue
		}

		// Handle recursive "**" glob by walking from the static base dir before any wildcard.
		prefix, _, _ := strings.Cut(p, "**")
		if len(canonRoots) == 0 && isBareRecursiveBase(prefix) {
			continue
		}
		baseDir := globBaseDir(p)
		if len(canonRoots) > 0 && !isPathWithinRoots(baseDir, canonRoots) {
			continue
		}
		relPattern := p
		if rel, relErr := filepath.Rel(baseDir, p); relErr == nil {
			relPattern = rel
		}
		patParts := collapseGlobStars(strings.Split(filepath.ToSlash(relPattern), "/"))
		_ = filepath.WalkDir(baseDir, func(path string, d fs.DirEntry, err error) error {
			if ctx != nil && ctx.Err() != nil {
				return filepath.SkipAll
			}
			if len(out) >= maxCustomRuleFiles {
				return filepath.SkipAll
			}
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if path != baseDir {
					if _, skip := skipWalkDirs[d.Name()]; skip {
						return filepath.SkipDir
					}
					if rel, relErr := filepath.Rel(baseDir, path); relErr == nil {
						depth := strings.Count(filepath.ToSlash(rel), "/") + 1
						if depth > maxCustomRuleWalkDepth {
							return filepath.SkipDir
						}
					}
				}
				return nil
			}
			if !d.Type().IsRegular() {
				return nil
			}
			if len(patParts) > 0 {
				rel, relErr := filepath.Rel(baseDir, path)
				if relErr != nil {
					return nil
				}
				relParts := strings.Split(filepath.ToSlash(rel), "/")
				if !matchGlobSegments(relParts, patParts) {
					return nil
				}
			}
			if len(canonRoots) > 0 && !isPathWithinRoots(path, canonRoots) {
				return nil
			}
			if _, ok := seen[path]; !ok {
				seen[path] = struct{}{}
				out = append(out, path)
			}
			return nil
		})
	}
	return out
}
