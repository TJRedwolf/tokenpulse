package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/TJRedwolf/tokenpulse/agent/adapters"
	"github.com/TJRedwolf/tokenpulse/agent/config"
	"github.com/TJRedwolf/tokenpulse/agent/store"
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

	cfg, err := config.Load(opts)
	if err != nil {
		return err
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
			ms := byModel[r.Model]
			if ms == nil {
				ms = &modelSummary{}
				byModel[r.Model] = ms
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
				i, r.Tool, r.Model, r.InputTokens, r.OutputTokens, r.CacheReadTokens, r.CacheWriteTokens, r.RecordedAt.UTC().Format(time.RFC3339))
		}
	}
	fmt.Printf("\nTotal dry-run records extracted: %d\n", totalRecords)
	return nil
}

// printRedactedSample emits a strictly privacy-safe structural schema of a JSON/JSONL file.
// All string values are replaced with "<string:N>" so prompts, code, keys, and paths can never leak.
func printRedactedSample(path string, maxLines int) error {
	if maxLines <= 0 {
		maxLines = 5
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	// Try reading as single JSON document first if small (<= 1 MiB).
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("sample path %s is not a regular file", path)
	}
	const maxSampleBytes = 1 << 20
	if info.Size() <= maxSampleBytes {
		data, err := io.ReadAll(io.LimitReader(f, maxSampleBytes+1))
		if err != nil {
			return err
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
			return err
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
	if printed == 0 {
		return fmt.Errorf("no valid JSON/JSONL records found in %s", path)
	}
	return sc.Err()
}

func isSafeSchemaKey(k string) bool {
	if k == "" || len(k) > 48 {
		return false
	}
	for _, r := range k {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '.' || r == '-' {
			continue
		}
		return false
	}
	return true
}

func mergeRedactedSchema(existing, incoming any) any {
	if existing == nil {
		return incoming
	}
	existingMap, ok1 := existing.(map[string]any)
	incomingMap, ok2 := incoming.(map[string]any)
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
