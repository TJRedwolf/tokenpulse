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

	"github.com/TJRedwolf/tokenpulse/agent/config"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"gopkg.in/yaml.v3"
)

// CustomRulesAdapter executes user-defined YAML/JSON log parsing rules in read-only mode.
type CustomRulesAdapter struct {
	Rules []config.CustomRule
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

	for _, rule := range a.Rules {
		for _, p := range expandRulePatterns(rule.Glob, roots) {
			addPath(globBaseDir(p))
		}
		files := matchRuleGlob(rule.Glob, roots)
		for _, f := range files {
			addPath(filepath.Dir(f))
			if _, ok := seen[f]; ok {
				continue
			}
			seen[f] = struct{}{}
			res.FileCount++
			res.Detected = true
			if fh, err := os.Open(f); err == nil {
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

	deviceID := deviceIDFromStore(state)
	var records []protocol.UsageRecordDTO
	filesByRule := make([][]string, len(a.Rules))
	readers := make(map[string]int)
	for i, rule := range a.Rules {
		if ctx.Err() != nil {
			return nil, nil
		}
		filesByRule[i] = matchRuleGlob(rule.Glob, roots)
		for _, path := range filesByRule[i] {
			readers[path]++
		}
	}

	for i, rule := range a.Rules {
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
				info, err := os.Stat(path)
				if err != nil {
					noteReadFailure(ctx, state, path, err)
					continue
				}
				if readerState != nil && readerState.GetOffset(path) == info.Size() {
					continue
				}
				data, err := readFileBounded(ctx, state, path, maxReadFileBytes)
				if err != nil {
					continue
				}
				recs, valid := extractCustomJSON(deviceID, toolName, path, compiledFields, data)
				if !valid {
					continue
				}
				records = append(records, recs...)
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
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, false
	}
	if trimmed[0] == '[' {
		var items []map[string]any
		if err := json.Unmarshal(trimmed, &items); err != nil {
			return nil, false
		}
		var out []protocol.UsageRecordDTO
		for i, obj := range items {
			if rec, ok := extractCustomRecord(deviceID, toolName, path, fmt.Sprintf("idx-%d", i), fields, obj); ok {
				out = append(out, rec)
			}
		}
		return out, true
	}

	var obj map[string]any
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return nil, false
	}
	if rec, ok := extractCustomRecord(deviceID, toolName, path, filepath.Base(path), fields, obj); ok {
		return []protocol.UsageRecordDTO{rec}, true
	}
	return nil, true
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
		return int64(n)
	case int64:
		return n
	case int:
		return int64(n)
	case json.Number:
		if val, err := n.Int64(); err == nil {
			return val
		}
	case string:
		if val, err := strconv.ParseInt(strings.TrimSpace(n), 10, 64); err == nil {
			return val
		}
	}
	return 0
}

func expandRulePatterns(pattern string, roots []string) []string {
	pattern = expandHome(strings.TrimSpace(pattern))
	if pattern == "" {
		return nil
	}
	if filepath.IsAbs(pattern) || len(roots) == 0 {
		return []string{pattern}
	}
	patterns := make([]string, 0, len(roots))
	for _, r := range roots {
		patterns = append(patterns, filepath.Join(expandHome(r), pattern))
	}
	return patterns
}

func globBaseDir(pattern string) string {
	if prefix, _, ok := strings.Cut(pattern, "**"); ok {
		baseDir := filepath.Clean(prefix)
		if baseDir == "" {
			return "."
		}
		return baseDir
	}
	dir := filepath.Dir(pattern)
	for strings.ContainsAny(dir, "*?[") {
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return filepath.Clean(dir)
}

func matchGlobSegments(relParts, patParts []string) bool {
	if len(patParts) == 0 {
		return len(relParts) == 0
	}
	if patParts[0] == "**" {
		for i := 0; i <= len(relParts); i++ {
			if matchGlobSegments(relParts[i:], patParts[1:]) {
				return true
			}
		}
		return false
	}
	if len(relParts) == 0 {
		return false
	}
	ok, err := filepath.Match(patParts[0], relParts[0])
	if err != nil || !ok {
		return false
	}
	return matchGlobSegments(relParts[1:], patParts[1:])
}

func matchRuleGlob(pattern string, roots []string) []string {
	patterns := expandRulePatterns(pattern, roots)
	if len(patterns) == 0 {
		return nil
	}

	seen := make(map[string]struct{})
	var out []string
	for _, p := range patterns {
		if !strings.Contains(p, "**") {
			matches, err := filepath.Glob(p)
			if err != nil {
				continue
			}
			for _, m := range matches {
				if info, err := os.Stat(m); err == nil && !info.IsDir() {
					if _, ok := seen[m]; !ok {
						seen[m] = struct{}{}
						out = append(out, m)
					}
				}
			}
			continue
		}

		// Handle recursive "**" glob by walking from the prefix before "**".
		prefix, suffix, _ := strings.Cut(p, "**")
		baseDir := filepath.Clean(prefix)
		if baseDir == "." || baseDir == "" {
			baseDir = "."
		}
		filePattern := strings.TrimLeft(suffix, string(filepath.Separator)+"/")
		var patParts []string
		if filePattern != "" {
			patParts = append([]string{"**"}, strings.Split(filepath.ToSlash(filePattern), "/")...)
		}
		_ = filepath.WalkDir(baseDir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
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
			if _, ok := seen[path]; !ok {
				seen[path] = struct{}{}
				out = append(out, path)
			}
			return nil
		})
	}
	return out
}
