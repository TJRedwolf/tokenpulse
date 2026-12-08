package adapters

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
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
	for _, rule := range a.Rules {
		files := matchRuleGlob(rule.Glob, roots)
		for _, f := range files {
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
	return res
}

func (a *CustomRulesAdapter) Collect(ctx context.Context, roots []string, state OffsetStore) ([]protocol.UsageRecordDTO, error) {
	if len(a.Rules) == 0 {
		return nil, nil
	}

	deviceID := deviceIDFromStore(state)
	var records []protocol.UsageRecordDTO

	for _, rule := range a.Rules {
		if ctx.Err() != nil {
			break
		}
		files := matchRuleGlob(rule.Glob, roots)
		format := strings.ToLower(strings.TrimSpace(rule.Format))
		if format == "" {
			format = "jsonl"
		}
		toolName := strings.TrimSpace(rule.Name)
		if toolName == "" {
			toolName = protocol.ToolCustom
		}

		for _, path := range files {
			if ctx.Err() != nil {
				break
			}
			switch format {
			case "json":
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
				recs := extractCustomJSON(deviceID, toolName, path, rule.Fields, data)
				records = append(records, recs...)
				if state != nil {
					state.SetOffset(path, info.Size())
				}
			default: // "jsonl"
				_ = scanJSONLIncremental(ctx, path, state, func(line []byte, lineOffset int64) error {
					var obj map[string]any
					if err := json.Unmarshal(line, &obj); err != nil {
						return nil
					}
					if rec, ok := extractCustomRecord(deviceID, toolName, path, fmt.Sprintf("off-%d", lineOffset), rule.Fields, obj); ok {
						records = append(records, rec)
					}
					return nil
				})
			}
		}
	}

	return records, nil
}

func extractCustomJSON(deviceID, toolName, path string, fields config.CustomRuleFields, data []byte) []protocol.UsageRecordDTO {
	trimmed := strings.TrimSpace(string(data))
	if strings.HasPrefix(trimmed, "[") {
		var items []map[string]any
		if err := json.Unmarshal(data, &items); err != nil {
			return nil
		}
		var out []protocol.UsageRecordDTO
		for i, obj := range items {
			if rec, ok := extractCustomRecord(deviceID, toolName, path, fmt.Sprintf("idx-%d", i), fields, obj); ok {
				out = append(out, rec)
			}
		}
		return out
	}

	var obj map[string]any
	if err := json.Unmarshal(data, &obj); err != nil {
		return nil
	}
	if rec, ok := extractCustomRecord(deviceID, toolName, path, filepath.Base(path), fields, obj); ok {
		return []protocol.UsageRecordDTO{rec}
	}
	return nil
}

func extractCustomRecord(deviceID, toolName, path, fallbackMsgID string, fields config.CustomRuleFields, obj map[string]any) (protocol.UsageRecordDTO, bool) {
	model := lookupString(obj, fields.Model)
	if model == "" {
		return protocol.UsageRecordDTO{}, false
	}

	in := lookupInt64(obj, fields.InputTokens)
	out := lookupInt64(obj, fields.OutputTokens)
	cacheRead := lookupInt64(obj, fields.CacheReadTokens)
	cacheWrite := lookupInt64(obj, fields.CacheWriteTokens)

	sessionID := lookupString(obj, fields.SessionID)
	if sessionID == "" {
		sessionID = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	}
	msgID := lookupString(obj, fields.MessageID)
	if msgID == "" {
		msgID = fallbackMsgID
	}
	projectPath := lookupString(obj, fields.ProjectPath)
	ts := parseTimestamp(lookupAny(obj, fields.Timestamp))

	return buildRecord(deviceID, toolName, model, sessionID, msgID, projectPath, in, out, cacheRead, cacheWrite, ts)
}

func lookupAny(obj map[string]any, dotPath string) any {
	dotPath = strings.TrimSpace(dotPath)
	if dotPath == "" || obj == nil {
		return nil
	}
	parts := strings.Split(dotPath, ".")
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

func lookupString(obj map[string]any, dotPath string) string {
	v := lookupAny(obj, dotPath)
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

func lookupInt64(obj map[string]any, dotPath string) int64 {
	v := lookupAny(obj, dotPath)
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

func matchRuleGlob(pattern string, roots []string) []string {
	pattern = expandHome(strings.TrimSpace(pattern))
	if pattern == "" {
		return nil
	}

	var patterns []string
	if filepath.IsAbs(pattern) || len(roots) == 0 {
		patterns = []string{pattern}
	} else {
		for _, r := range roots {
			patterns = append(patterns, filepath.Join(expandHome(r), pattern))
		}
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
		_ = filepath.WalkDir(baseDir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if filePattern != "" {
				matched, matchErr := filepath.Match(filepath.Base(filePattern), d.Name())
				if matchErr != nil || !matched {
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
