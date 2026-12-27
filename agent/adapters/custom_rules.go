package adapters

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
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
	maxCustomRules         = 64
	maxCustomRuleWalkDepth = 32
	maxCustomRuleFiles     = 10000
)

// CustomRulesAdapter executes user-defined YAML/JSON log parsing rules in read-only mode.
type CustomRulesAdapter struct {
	Rules     []config.CustomRule
	mu        sync.Mutex
	fileSigs  map[string]fileSizeMtimeSig
	msgStates map[string]*fileEmittedIndices
}

type ruleOffsets struct {
	OffsetStore
	prefix string
}

func (s ruleOffsets) GetOffset(path string) int64      { return s.OffsetStore.GetOffset(s.prefix + path) }
func (s ruleOffsets) SetOffset(path string, off int64) { s.OffsetStore.SetOffset(s.prefix+path, off) }

// NewCustomRulesAdapter constructs an adapter for the given declarative rules.
func NewCustomRulesAdapter(rules []config.CustomRule) *CustomRulesAdapter {
	return &CustomRulesAdapter{Rules: rules}
}

// ParseCustomRules parses custom rules from YAML or JSON bytes.
func ParseCustomRules(data []byte) ([]config.CustomRule, error) {
	var wrapper struct {
		CustomRules []config.CustomRule `yaml:"custom_rules" json:"custom_rules"`
	}
	if err := yaml.Unmarshal(data, &wrapper); err == nil && len(wrapper.CustomRules) > 0 {
		return wrapper.CustomRules, nil
	}
	var list []config.CustomRule
	if err := yaml.Unmarshal(data, &list); err != nil {
		return nil, err
	}
	return list, nil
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

	rules := a.Rules
	if len(rules) > maxCustomRules {
		rules = rules[:maxCustomRules]
	}
	for _, rule := range rules {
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
	if len(a.Rules) == 0 {
		return nil, nil
	}

	rules := a.Rules
	if len(rules) > maxCustomRules {
		rules = rules[:maxCustomRules]
	}

	deviceID := deviceIDFromStore(state)
	var records []protocol.UsageRecordDTO
	activeKeys := make(map[string]struct{})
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
		format := strings.ToLower(strings.TrimSpace(rule.Format))
		if format == "" {
			format = "jsonl"
		}
		toolName := strings.TrimSpace(rule.Name)
		if toolName == "" {
			toolName = protocol.ToolCustom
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
			switch format {
			case "json":
				sigKey := path
				if scoped != nil {
					sigKey = scoped.(ruleOffsets).prefix + path
				}
				activeKeys[sigKey] = struct{}{}
				sig, ok, cacheable := statFileSig(path)
				if !ok {
					_, err := statRegularFile(path)
					noteReadFailure(ctx, state, path, err)
					continue
				}
				if cacheable {
					a.mu.Lock()
					prevSig, hasSig := a.fileSigs[sigKey]
					a.mu.Unlock()
					if hasSig && prevSig == sig {
						continue
					}
				}
				data, err := readFileBounded(ctx, state, path, maxReadFileBytes)
				if err != nil {
					continue
				}
				a.mu.Lock()
				prevEmitted := a.msgStates[sigKey]
				a.mu.Unlock()
				recs, valid, nextEmitted := extractCustomJSONIncremental(deviceID, toolName, path, compiledFields, data, prevEmitted)
				if !valid {
					continue
				}
				records = append(records, recs...)
				a.mu.Lock()
				if nextEmitted != nil {
					if a.msgStates == nil {
						a.msgStates = make(map[string]*fileEmittedIndices)
					}
					a.msgStates[sigKey] = nextEmitted
				}
				if cacheable {
					if a.fileSigs == nil {
						a.fileSigs = make(map[string]fileSizeMtimeSig)
					}
					a.fileSigs[sigKey] = sig
				} else {
					delete(a.fileSigs, sigKey)
				}
				a.mu.Unlock()
				if readerState != nil {
					readerState.SetOffset(path, int64(len(data)))
				}
			default: // "jsonl"
				_ = scanJSONLIncremental(ctx, path, readerState, &records, func(line []byte, lineOffset int64) error {
					var obj map[string]any
					if err := json.Unmarshal(line, &obj); err != nil {
						return nil
					}
					if rec, ok := extractCustomRecord(deviceID, toolName, path, fmt.Sprintf("off-%d", lineOffset), compiledFields, obj); ok {
						records = append(records, rec)
					}
					return nil
				})
			}
		}
	}

	if ctx.Err() == nil {
		a.mu.Lock()
		for k := range a.fileSigs {
			if _, ok := activeKeys[k]; !ok {
				delete(a.fileSigs, k)
			}
		}
		for k := range a.msgStates {
			if _, ok := activeKeys[k]; !ok {
				delete(a.msgStates, k)
			}
		}
		a.mu.Unlock()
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
	if dotPath == "" {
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

func extractCustomJSON(deviceID, toolName, path string, fields compiledCustomFields, data []byte) ([]protocol.UsageRecordDTO, bool) {
	recs, valid, _ := extractCustomJSONIncremental(deviceID, toolName, path, fields, data, nil)
	return recs, valid
}

func extractCustomJSONIncremental(deviceID, toolName, path string, fields compiledCustomFields, data []byte, prev *fileEmittedIndices) ([]protocol.UsageRecordDTO, bool, *fileEmittedIndices) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, false, nil
	}
	if trimmed[0] == '[' {
		var items []map[string]any
		if err := json.Unmarshal(trimmed, &items); err != nil {
			return nil, false, nil
		}
		emitted := make(map[int]struct{})
		if prev != nil && len(items) >= prev.lastLen {
			for idx := range prev.emitted {
				emitted[idx] = struct{}{}
			}
		}
		var out []protocol.UsageRecordDTO
		for i, obj := range items {
			if _, already := emitted[i]; already {
				continue
			}
			if rec, ok := extractCustomRecord(deviceID, toolName, path, fmt.Sprintf("idx-%d", i), fields, obj); ok {
				out = append(out, rec)
				emitted[i] = struct{}{}
			}
		}
		return out, true, &fileEmittedIndices{lastLen: len(items), emitted: emitted}
	}

	var obj map[string]any
	if err := json.Unmarshal(trimmed, &obj); err != nil {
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
