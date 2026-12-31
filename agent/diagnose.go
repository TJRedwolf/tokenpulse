package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/netip"
	"os"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/TJRedwolf/tokenpulse/agent/adapters"
	"github.com/TJRedwolf/tokenpulse/agent/config"
	"github.com/TJRedwolf/tokenpulse/agent/store"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

func diagnoseCmd(args []string) error {
	fs := flag.NewFlagSet("diagnose", flag.ContinueOnError)
	var opts config.LoadOptions
	var toolFilter string
	var dryRun bool
	var samplePath string
	var limit int

	fs.StringVar(&opts.ConfigPath, "config", "", "path to YAML config")
	fs.StringVar(&opts.Name, "name", "", "device name")
	fs.StringVar(&toolFilter, "tool", "", "restrict dry-run to a single adapter name")
	fs.BoolVar(&dryRun, "dry-run", false, "run read-only collection without modifying state or uploading to Hub")
	fs.StringVar(&samplePath, "sample", "", "output a strictly redacted JSON/JSONL schema sample (no string values) for a log file")
	fs.IntVar(&limit, "limit", 5, "max sample lines or preview records to display")
	if err := fs.Parse(args); err != nil {
		return err
	}

	if strings.TrimSpace(samplePath) != "" {
		return printRedactedSample(samplePath, limit)
	}

	if !dryRun {
		dryRun = true
	}

	opts.SuppressPermissionWarnings = true
	cfg, err := config.Load(opts)
	if err != nil {
		return diagnoseFileError("failed to load configuration", err)
	}
	configureLogger(cfg.LogLevel)

	list := buildAdapters(cfg)
	if tf := strings.ToLower(strings.TrimSpace(toolFilter)); tf != "" {
		var filtered []adapters.AgentAdapter
		for _, a := range list {
			if strings.EqualFold(a.Name(), tf) {
				filtered = append(filtered, a)
			}
		}
		if len(filtered) == 0 {
			return fmt.Errorf("adapter %q not found (or disabled)", toolFilter)
		}
		list = filtered
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	return diagnoseDryRun(ctx, cfg, list, toolFilter, limit)
}

func diagnoseDryRun(ctx context.Context, cfg *config.Config, list []adapters.AgentAdapter, toolFilter string, limit int) error {
	beginCollection := store.NewMemoryCheckpoints("dry-run")

	type modelSummary struct {
		records    int
		input      int64
		output     int64
		cacheRead  int64
		cacheWrite int64
	}

	fmt.Println("=== TokenPulse Read-Only Diagnose (dry-run; no state written, no data uploaded) ===")
	totalRecords := 0
	for _, a := range list {
		if ctx.Err() != nil {
			break
		}
		roots := cfg.ScanRoots.RootsFor(a.Name())
		det := a.Detect(roots)
		if !det.Detected && toolFilter == "" && det.Error == "" {
			continue
		}
		start := time.Now()
		checkpoint := beginCollection(a.Name(), scanScope(cfg.ScanRoots, a.Name()))
		recs, err := a.Collect(ctx, roots, checkpoint)
		dur := time.Since(start).Round(time.Millisecond)
		fmt.Printf("\n[%s] detected=%v readable=%v files=%d duration=%s\n", a.Name(), det.Detected, det.Readable, det.FileCount, dur)
		// Detection and collection errors may contain local paths or input text.
		if det.Error != "" {
			fmt.Println("  detect_error: true")
		}
		if err != nil {
			fmt.Println("  collect_error: true")
			continue
		}
		checkpoint.Commit(nil)
		totalRecords += len(recs)
		byModel := make(map[string]*modelSummary)
		for _, r := range recs {
			model := diagnoseModel(r.Model)
			ms := byModel[model]
			if ms == nil {
				ms = &modelSummary{}
				byModel[model] = ms
			}
			ms.records++
			ms.input += r.InputTokens
			ms.output += r.OutputTokens
			ms.cacheRead += r.CacheReadTokens
			ms.cacheWrite += r.CacheWriteTokens
		}
		fmt.Printf("  records: %d\n", len(recs))
		models := make([]string, 0, len(byModel))
		for m := range byModel {
			models = append(models, m)
		}
		sort.Strings(models)
		for _, m := range models {
			ms := byModel[m]
			fmt.Printf("    - model=%s records=%d in=%d out=%d cache_read=%d cache_write=%d\n",
				m, ms.records, ms.input, ms.output, ms.cacheRead, ms.cacheWrite)
		}
		show := min(limit, len(recs))
		for i := 0; i < show; i++ {
			r := recs[i]
			fmt.Printf("    sample[%d]: tool=%s model=%s in=%d out=%d cr=%d cw=%d at=%s\n",
				i, r.Tool, diagnoseModel(r.Model), r.InputTokens, r.OutputTokens, r.CacheReadTokens, r.CacheWriteTokens, r.RecordedAt.UTC().Format(time.RFC3339))
		}
	}
	if err := ctx.Err(); err != nil {
		fmt.Printf("\nDry-run results incomplete: %d records extracted (%v)\n", totalRecords, err)
		return fmt.Errorf("dry-run incomplete: %w", err)
	}
	fmt.Printf("\nTotal dry-run records extracted: %d\n", totalRecords)
	return nil
}

// Allow provider/model, optional tags and dated revisions, but no path prefixes,
// URL schemes, email domains or free-form text.
var (
	diagnoseModelID    = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9_-]*/)?[A-Za-z0-9][A-Za-z0-9._-]*(:[A-Za-z0-9][A-Za-z0-9._-]*)?(@[0-9]{4}([0-9]{4}|-[0-9]{2}-[0-9]{2}))?$`)
	diagnoseHost       = regexp.MustCompile(`(?i)^(www\.|([a-z0-9-]+\.)+[a-z]{2,}(:|@|$)|(https?|ftp|file|mailto):)`)
	diagnoseFileSuffix = regexp.MustCompile(`(?i)\.(jsonl?|txt|log|ya?ml|csv|db|sqlite|env|key|pem|conf|cfg|ini|zst|gz)(:|@|$)`)
)

func diagnoseModel(model string) string {
	if len(model) > protocol.MaxModelLen || !diagnoseModelID.MatchString(model) ||
		diagnoseHost.MatchString(model) || diagnoseFileSuffix.MatchString(model) {
		return "<redacted-model>"
	}
	name := model[strings.LastIndexByte(model, '/')+1:]
	if i := strings.IndexAny(name, ":@"); i >= 0 {
		name = name[:i]
	}
	if _, err := netip.ParseAddr(name); err == nil {
		return "<redacted-model>"
	}
	return model
}

// Only propagate OS error codes. Paths and decoder messages may contain input data.
func diagnoseFileError(action string, err error) error {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return fmt.Errorf("%s: %w", action, errno)
	}
	return errors.New(action)
}

// O_NONBLOCK | O_NOFOLLOW are platform-specific and unavailable in syscall on Windows.
func sampleOpenFlags() int {
	switch runtime.GOOS {
	case "linux", "android":
		switch runtime.GOARCH {
		case "arm", "arm64", "ppc64", "ppc64le":
			return 0x800 | 0x8000
		case "mips", "mipsle", "mips64", "mips64le":
			return 0x80 | 0x20000
		default:
			return 0x800 | 0x20000
		}
	case "darwin", "ios", "freebsd", "openbsd", "netbsd", "dragonfly":
		return 0x4 | 0x100
	default:
		return 0
	}
}

// printRedactedSample emits a strictly privacy-safe structural schema of a JSON/JSONL file.
// All string values are replaced with "<string:N>" so prompts, code, keys, and paths can never leak.
func printRedactedSample(path string, maxLines int) error {
	if maxLines <= 0 {
		maxLines = 5
	}
	before, err := os.Lstat(path)
	if err != nil {
		return diagnoseFileError("failed to stat sample", err)
	}
	if !before.Mode().IsRegular() {
		return errors.New("sample is not a regular file")
	}
	f, err := os.OpenFile(path, os.O_RDONLY|sampleOpenFlags(), 0)
	if err != nil {
		return diagnoseFileError("failed to open sample", err)
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return diagnoseFileError("failed to stat sample", err)
	}
	if !info.Mode().IsRegular() || !os.SameFile(before, info) {
		return errors.New("sample is not a regular file or changed during open")
	}
	// Try reading as single JSON document first if small (<= 1 MiB).
	const maxSampleBytes = 1 << 20
	if info.Size() <= maxSampleBytes {
		data, err := io.ReadAll(io.LimitReader(f, maxSampleBytes+1))
		if err != nil {
			return diagnoseFileError("failed to read sample", err)
		}
		if len(data) <= maxSampleBytes {
			var doc any
			if json.Unmarshal(data, &doc) == nil {
				out, _ := json.MarshalIndent(redactSchemaValue(doc, 0), "", "  ")
				fmt.Println(string(out))
				return nil
			}
		}
		// Reset and parse as JSONL.
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return diagnoseFileError("failed to rewind sample", err)
		}
	}

	sc := bufio.NewScanner(io.LimitReader(f, maxSampleBytes+1))
	sc.Buffer(make([]byte, 64*1024), maxSampleBytes+1)
	printed := 0
	for sc.Scan() && printed < maxLines {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var doc any
		if err := json.Unmarshal([]byte(line), &doc); err != nil {
			continue
		}
		out, _ := json.Marshal(redactSchemaValue(doc, 0))
		fmt.Printf("line %d: %s\n", printed+1, string(out))
		printed++
	}
	if err := sc.Err(); err != nil {
		return diagnoseFileError("failed to scan sample", err)
	}
	if printed == 0 {
		return errors.New("no valid JSON/JSONL records found")
	}
	return nil
}

func isSafeSchemaKey(k string) bool {
	switch k {
	case "type", "role", "model", "id", "timestamp", "session_id", "sessionId",
		"message", "messages", "prompt", "content", "items", "payload", "data", "info",
		"usage", "tokens", "input_tokens", "output_tokens", "total_tokens",
		"prompt_tokens", "completion_tokens", "cached_input_tokens", "reasoning_output_tokens",
		"cache_read_input_tokens", "cache_creation_input_tokens", "last_token_usage", "total_token_usage",
		"projectHash", "usageMetadata", "promptTokenCount", "candidatesTokenCount",
		"cachedContentTokenCount", "thoughtsTokenCount", "totalTokenCount",
		"input", "output", "cached", "thoughts", "tool", "total",
		"sessionID", "providerID", "modelID", "cost", "time", "created", "completed",
		"reasoning", "cache", "read", "write", "cache_read_tokens", "cache_write_tokens",
		"path", "cwd", "root",
		"safe_key.v1-ok":
		return true
	}
	return false
}

func mergeRedactedSchema(existing, incoming any) any {
	if existing == nil {
		return incoming
	}
	existingMap, ok1 := existing.(map[string]any)
	incomingMap, ok2 := incoming.(map[string]any)
	// A scalar under an earlier dynamic key must not hide a later object's fields.
	if !ok1 && ok2 {
		return incomingMap
	}
	if ok1 && ok2 {
		for k, v := range incomingMap {
			if cur, exists := existingMap[k]; exists {
				existingMap[k] = mergeRedactedSchema(cur, v)
			} else {
				existingMap[k] = v
			}
		}
		return existingMap
	}
	return existing
}

func redactSchemaValue(v any, depth int) any {
	if depth > 8 {
		return "<max-depth>"
	}
	switch x := v.(type) {
	case map[string]any:
		res := make(map[string]any, len(x))
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			outKey := k
			if !isSafeSchemaKey(k) {
				outKey = "<redacted-key>"
			}
			redactedVal := redactSchemaValue(x[k], depth+1)
			if existing, exists := res[outKey]; exists {
				res[outKey] = mergeRedactedSchema(existing, redactedVal)
			} else {
				res[outKey] = redactedVal
			}
		}
		return res
	case []any:
		if len(x) == 0 {
			return []any{}
		}
		return []any{
			fmt.Sprintf("<array:len=%d>", len(x)),
			redactSchemaValue(x[0], depth+1),
		}
	case string:
		return fmt.Sprintf("<string:len=%d>", len(x))
	case float64:
		return "<number>"
	case bool:
		return "<bool>"
	case nil:
		return nil
	default:
		return "<value>"
	}
}
