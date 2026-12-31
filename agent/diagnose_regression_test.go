package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/TJRedwolf/tokenpulse/agent/adapters"
	"github.com/TJRedwolf/tokenpulse/agent/config"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

// diagnoseCmd configures slog after loading the config. Capture both the
// pre-existing standard logger and the command's stdout/stderr, then restore them.
func captureDiagnose(t *testing.T, run func() error) (string, error) {
	t.Helper()
	dir := t.TempDir()
	output := func(name string) *os.File {
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal("cannot create diagnostic output")
		}
		return f
	}
	stdout := output("stdout")
	defer stdout.Close()
	stderr := output("stderr")
	defer stderr.Close()
	prevOut, prevErr := os.Stdout, os.Stderr
	logger, writer, flags := slog.Default(), log.Writer(), log.Flags()
	defer func() {
		os.Stdout, os.Stderr = prevOut, prevErr
		slog.SetDefault(logger)
		log.SetOutput(writer)
		log.SetFlags(flags)
	}()
	os.Stdout, os.Stderr = stdout, stderr
	log.SetOutput(stderr)
	err := run()
	if info, statErr := stderr.Stat(); statErr != nil || info.Size() != 0 {
		t.Error("unexpected diagnostic stderr")
	}
	data, readErr := os.ReadFile(stdout.Name())
	if readErr != nil {
		t.Fatal("cannot read diagnostic output")
	}
	return string(data), err
}

func TestDiagnoseRegressionModelOutput(t *testing.T) {
	root := t.TempDir()
	t.Setenv("AGENT_SCAN_ROOTS", root)
	t.Setenv("AGENT_HOST_HOME", root)
	t.Setenv("TOKENPULSE_DISABLED_TOOLS", "")
	t.Setenv("TOKENPULSE_TOKEN_FILE", "")
	t.Setenv("TOKENPULSE_TOKEN", "")
	unsafe := []string{
		"https://example.invalid/model", "account" + "@" + "example.com", "example.invalid/models",
		filepath.ToSlash(filepath.Join(root, "local-model")), "../local-model", "free form",
	}
	safe := []string{
		"claude-sonnet-4-5-20250929", "gpt-4o", "gemini-2.5-pro",
		"anthropic/claude-opus-4-1", "provider/gpt-4.1:mini",
	}
	models := append(unsafe, safe...)
	var lines strings.Builder
	for i, m := range models {
		fmt.Fprintf(&lines, `{"type":"assistant","message":{"id":"msg%d","model":%q,"usage":{"input_tokens":1}}}`+"\n", i, m)
	}
	if err := os.WriteFile(filepath.Join(root, "models.jsonl"), []byte(lines.String()), 0o600); err != nil {
		t.Fatal("cannot write model sample")
	}
	out, err := captureDiagnose(t, func() error {
		return diagnoseCmd([]string{"--dry-run", "--config", filepath.Join(root, "unused.yaml"), "--tool", "claude-code", "--limit", fmt.Sprint(len(models))})
	})
	if err != nil {
		t.Fatal("dry-run failed")
	}
	for i, m := range unsafe {
		if strings.Contains(out, m) {
			t.Errorf("model case %d leaked", i)
		}
	}
	for _, m := range safe {
		if !strings.Contains(out, "- model="+m+" records=1 in=1 ") {
			t.Errorf("missing unmodified model %q in summary", m)
		}
		if !strings.Contains(out, "tool=claude-code model="+m+" in=1 ") {
			t.Errorf("missing unmodified model %q in preview", m)
		}
	}
	summary := fmt.Sprintf("- model=<redacted-model> records=%d in=%d ", len(unsafe), len(unsafe))
	if !strings.Contains(out, summary) || strings.Count(out, "tool=claude-code model=<redacted-model> in=1 ") != len(unsafe) {
		t.Error("unexpected redacted model summary or record preview")
	}
}

func TestDiagnoseRegressionModelIDs(t *testing.T) {
	for i, model := range []string{
		"reports/weekly/usage", "reports/weekly/usage.jsonl", "reports/notes.txt",
		"usage.jsonl", "notes.txt", "reports/archive.GZ", "reports/notes.txt:latest",
		"203.0.113.10", "2001:db8::1", "provider/203.0.113.10:mini",
		"2001:0db8:0000:0000:0000:0000:0000:0001", "provider/2001:db8::1",
		"anthropic/claude-3.7-sonnet.jsonl", "reports/weekly/gpt-4.1",
		"claude-sonnet@2025-0514", "account" + "@" + "example.com",
	} {
		if diagnoseModel(model) != "<redacted-model>" {
			t.Errorf("unsafe model case %d was not redacted", i)
		}
	}
	for _, model := range []string{
		"gpt-4.1", "gemini-2.5-pro", "anthropic/claude-3.7-sonnet",
		"provider/model:variant", "gpt-4.1-2025-04-14", "claude-sonnet@20250514",
		"claude-sonnet@2025-05-14", "provider/model:variant@2025-05-14",
	} {
		if diagnoseModel(model) != model {
			t.Errorf("expected model %q to be preserved", model)
		}
	}
}

func TestDiagnoseRegressionSchemaKeys(t *testing.T) {
	const doc = `{"account_17":{"input_tokens":1},"client.v1-ok":{"output_tokens":2},"message":{"model":"hidden-value","alias":"hidden-value"}}`
	path := filepath.Join(t.TempDir(), "sample.jsonl")
	for _, data := range []string{doc, doc + "\n" + doc} {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal("cannot write schema sample")
		}
		out, err := captureDiagnose(t, func() error {
			return diagnoseCmd([]string{"--sample", path, "--limit", "1"})
		})
		if err != nil {
			t.Fatal("schema sample failed")
		}
		for _, raw := range []string{"account_17", "client.v1-ok", "alias", "hidden-value"} {
			if strings.Contains(out, raw) {
				t.Error("unexpected raw schema data")
			}
		}
		var schema map[string]map[string]string
		if err := json.Unmarshal([]byte(strings.TrimPrefix(out, "line 1: ")), &schema); err != nil {
			t.Fatal("invalid schema output")
		}
		merged := schema["<redacted-key>"]
		if merged["input_tokens"] != "<number>" || merged["output_tokens"] != "<number>" ||
			schema["message"]["model"] != "<string:len=12>" || schema["message"]["<redacted-key>"] != "<string:len=12>" {
			t.Error("missing merged usage fields or nested redactions")
		}
	}
}

func TestDiagnoseRegressionAdapterSchemas(t *testing.T) {
	for _, tc := range []struct{ name, input, want string }{
		{
			"gemini",
			`{"sessionId":"abc","projectHash":"abc","messages":[{
				"tokens":{"input":1,"output":2,"cached":3,"thoughts":4,"tool":5,"total":15},
				"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":2,"cachedContentTokenCount":3,
					"thoughtsTokenCount":4,"totalTokenCount":10,"account_17":"abc"}}]}`,
			`{"sessionId":"<string:len=3>","projectHash":"<string:len=3>","messages":["<array:len=1>",{
				"tokens":{"input":"<number>","output":"<number>","cached":"<number>",
					"thoughts":"<number>","tool":"<number>","total":"<number>"},
				"usageMetadata":{"promptTokenCount":"<number>","candidatesTokenCount":"<number>","cachedContentTokenCount":"<number>",
					"thoughtsTokenCount":"<number>","totalTokenCount":"<number>","<redacted-key>":"<string:len=3>"}}]}`,
		},
		{
			"opencode",
			`{"sessionID":"abc","providerID":"abc","modelID":"abc","cost":1,"time":{"created":1,"completed":2},
				"path":{"cwd":"abc","root":"abc"},
				"tokens":{"input":1,"output":2,"reasoning":3,"cache":{"read":4,"write":5,"client_23":6}},
				"usage":{"cache_read_tokens":4,"cache_write_tokens":5}}`,
			`{"sessionID":"<string:len=3>","providerID":"<string:len=3>","modelID":"<string:len=3>","cost":"<number>",
				"path":{"cwd":"<string:len=3>","root":"<string:len=3>"},
				"time":{"created":"<number>","completed":"<number>"},
				"tokens":{"input":"<number>","output":"<number>","reasoning":"<number>",
					"cache":{"read":"<number>","write":"<number>","<redacted-key>":"<number>"}},
				"usage":{"cache_read_tokens":"<number>","cache_write_tokens":"<number>"}}`,
		},
		{
			"mixed dynamic keys",
			`{"a":1,"b":{"usage":"abc"},"c":{"usage":{"input":2}},"d":{"usage":{"output":3}},"e":true}`,
			`{"<redacted-key>":{"usage":{"input":"<number>","output":"<number>"}}}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var input, want any
			if json.Unmarshal([]byte(tc.input), &input) != nil || json.Unmarshal([]byte(tc.want), &want) != nil {
				t.Fatal("invalid schema fixture")
			}
			if !reflect.DeepEqual(redactSchemaValue(input, 0), want) {
				t.Error("unexpected redacted schema")
			}
		})
	}
}

func TestDiagnoseRegressionFileErrors(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TOKENPULSE_TOKEN", "")
	write := func(name, data string) string {
		path := filepath.Join(dir, name)
		if os.WriteFile(path, []byte(data), 0o600) != nil {
			t.Fatal("cannot prepare diagnostic input")
		}
		return path
	}
	missing := filepath.Join(dir, "missing-input")
	invalid := write("bad-input", "interval: invalid-source\n")
	// Exercise both permission warning sites without providing usable credentials.
	cfg := write("permissions.yaml", "token: true\n")
	empty := write("empty-input", "\n")
	for _, tc := range []struct {
		name, flag, path, extraFile string
	}{
		{"missing sample", "--sample", missing, ""},
		{"sample directory", "--sample", dir, ""},
		{"invalid sample", "--sample", invalid, ""},
		{"config directory", "--config", dir, ""},
		{"invalid config", "--config", invalid, ""},
		{"wrapped file error", "--config", cfg, missing},
		{"permission warnings", "--config", cfg, empty},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.extraFile == empty {
				if runtime.GOOS == "windows" {
					t.Skip("POSIX permission bits")
				}
				if os.Chmod(cfg, 0o644) != nil || os.Chmod(empty, 0o644) != nil {
					t.Fatal("cannot set permissive file modes")
				}
			}
			t.Setenv("TOKENPULSE_TOKEN_FILE", tc.extraFile)
			out, err := captureDiagnose(t, func() error {
				return diagnoseCmd([]string{tc.flag, tc.path})
			})
			var pathErr *os.PathError
			if err == nil || out != "" || errors.As(err, &pathErr) ||
				strings.Contains(err.Error(), dir) || strings.Contains(err.Error(), "invalid-source") {
				t.Fatal("expected a path-free diagnostic failure")
			}
			if (tc.path == missing || tc.extraFile == missing) && !errors.Is(err, os.ErrNotExist) {
				t.Error("missing file error category lost")
			}
		})
	}
}

func TestDiagnoseRegressionTimeout(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 0)
	defer cancel()
	out, err := captureDiagnose(t, func() error {
		return diagnoseDryRun(ctx, &config.Config{}, nil, "", 5)
	})
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(out, "results incomplete") ||
		strings.Contains(out, "Total dry-run records") {
		t.Error("timed-out diagnosis must identify partial results and return the deadline error")
	}
}

type diagnoseDeadlineAdapter string

func (a diagnoseDeadlineAdapter) Name() string { return string(a) }

func (a diagnoseDeadlineAdapter) Detect([]string) adapters.DetectResult {
	return adapters.DetectResult{Detected: true, Readable: true}
}

func (a diagnoseDeadlineAdapter) Collect(ctx context.Context, _ []string, _ adapters.OffsetStore) ([]protocol.UsageRecordDTO, error) {
	if a == "slow" {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return []protocol.UsageRecordDTO{{Tool: a.Name(), Model: "gpt-4o", InputTokens: 1}}, nil
}

func TestDiagnoseRegressionMidRunTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		list := []adapters.AgentAdapter{
			diagnoseDeadlineAdapter("first"), diagnoseDeadlineAdapter("slow"), diagnoseDeadlineAdapter("skipped"),
		}
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal("cannot capture dry-run output")
		}
		defer r.Close()
		prev := os.Stdout
		os.Stdout = w
		defer func() { os.Stdout = prev }()
		err = diagnoseDryRun(ctx, &config.Config{}, list, "", 0)
		w.Close()
		data, readErr := io.ReadAll(r)
		out := string(data)
		if readErr != nil || !errors.Is(err, context.DeadlineExceeded) ||
			!strings.Contains(out, "[first]") || !strings.Contains(out, "[slow]") || strings.Contains(out, "[skipped]") ||
			!strings.Contains(out, "results incomplete: 1 records extracted") || strings.Contains(out, "Total dry-run records") {
			t.Error("timeout should preserve completed records, stop collection and report partial results")
		}
	})
}

func TestDiagnoseRegressionSpecialFiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix symlink and FIFO checks")
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "regular")
	link := filepath.Join(dir, "link")
	if os.WriteFile(target, []byte("{}"), 0o600) != nil || os.Symlink(target, link) != nil {
		t.Fatal("cannot prepare symlink")
	}
	check := func(path string) {
		t.Helper()
		done := make(chan error, 1)
		go func() { done <- printRedactedSample(path, 1) }()
		select {
		case err := <-done:
			if err == nil || !strings.Contains(err.Error(), "not a regular file") || strings.Contains(err.Error(), dir) {
				t.Error("expected a path-free non-regular file error")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("opening non-regular sample blocked")
		}
	}
	check(link)
	fifo := filepath.Join(dir, "fifo")
	if err := exec.Command("mkfifo", fifo).Run(); err != nil {
		t.Fatal("cannot prepare FIFO")
	}
	check(fifo)
}
