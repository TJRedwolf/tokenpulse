package config

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TJRedwolf/tokenpulse/agent/internal/fileperm"
)

func TestSavePermissionsAndLoadPrecedence(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "nested", "config.yaml")

	initial := &Config{
		DeviceName: "yaml-host",
		HubURL:     "https://yaml.example.com/",
		Token:      "yaml-token",
		Interval:   45 * time.Second,
		Receiver:   ReceiverConfig{Listen: "127.0.0.1:4318"},
	}
	if err := Save(cfgPath, initial); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	if err := fileperm.VerifyOwnerOnly(cfgPath); err != nil {
		t.Fatalf("VerifyOwnerOnly failed: %v", err)
	}

	// Env overrides YAML.
	t.Setenv("TOKENPULSE_URL", "https://env.example.com")
	t.Setenv("TOKENPULSE_TOKEN", "env-token")
	t.Setenv("TOKENPULSE_NAME", "env-host")
	t.Setenv("AGENT_SCAN_ROOTS", "claude-code=/host/claude,codex=/host/codex,/host/global")

	cfg, err := Load(LoadOptions{ConfigPath: cfgPath})
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.HubURL != "https://env.example.com" || cfg.Token != "env-token" || cfg.DeviceName != "env-host" {
		t.Fatalf("env override mismatch: %+v", cfg)
	}
	if got := cfg.ScanRoots.RootsFor("claude-code"); len(got) != 1 || got[0] != "/host/claude" {
		t.Fatalf("expected claude-code root /host/claude, got %v", got)
	}
	if got := cfg.ScanRoots.RootsFor("gemini-cli"); len(got) != 1 || got[0] != "/host/global" {
		t.Fatalf("expected fallback global root /host/global, got %v", got)
	}

	// CLI flags override env and YAML.
	cfg, err = Load(LoadOptions{
		ConfigPath: cfgPath,
		Name:       "cli-host",
		URL:        "https://cli.example.com/",
		Token:      "cli-token",
		Interval:   15 * time.Second,
		Listen:     "127.0.0.1:9999",
	})
	if err != nil {
		t.Fatalf("Load with CLI flags failed: %v", err)
	}
	if cfg.DeviceName != "cli-host" || cfg.HubURL != "https://cli.example.com" || cfg.Token != "cli-token" ||
		cfg.Interval != 15*time.Second || cfg.Receiver.Listen != "127.0.0.1:9999" {
		t.Fatalf("CLI override mismatch: %+v", cfg)
	}
}

func TestLegacyYAMLKeyAliases(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	content := "hub_url: https://legacy.example.com/\ndevice_token: legacy-tok\ndevice_name: legacy-box\n"
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	cfg, err := Load(LoadOptions{ConfigPath: cfgPath})
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.HubURL != "https://legacy.example.com" || cfg.Token != "legacy-tok" || cfg.DeviceName != "legacy-box" {
		t.Fatalf("legacy alias mismatch: %+v", cfg)
	}
}

func TestEnvIntervalListenStatePathAndValidation(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	content := "interval: 10s\nstate_path: /yaml/state.json\nreceiver:\n  listen: 127.0.0.1:1111\n"
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	t.Setenv("TOKENPULSE_INTERVAL", "2m")
	t.Setenv("TOKENPULSE_LISTEN", "127.0.0.1:4319")
	t.Setenv("TOKENPULSE_STATE_PATH", "/env/state.json")

	cfg, err := Load(LoadOptions{ConfigPath: cfgPath})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Interval != 2*time.Minute || cfg.Receiver.Listen != "127.0.0.1:4319" || cfg.StatePath != "/env/state.json" {
		t.Fatalf("env override mismatch: %+v", cfg)
	}

	// CLI flags still override env.
	cfg, err = Load(LoadOptions{
		ConfigPath: cfgPath,
		Interval:   45 * time.Second,
		Listen:     "127.0.0.1:5555",
	})
	if err != nil {
		t.Fatalf("Load with CLI flags: %v", err)
	}
	if cfg.Interval != 45*time.Second || cfg.Receiver.Listen != "127.0.0.1:5555" {
		t.Fatalf("CLI override mismatch: %+v", cfg)
	}

	// Invalid TOKENPULSE_INTERVAL returns an error.
	t.Setenv("TOKENPULSE_INTERVAL", "not-a-duration")
	if _, err := Load(LoadOptions{ConfigPath: cfgPath}); err == nil {
		t.Fatal("expected error for invalid TOKENPULSE_INTERVAL")
	}
}

func TestLoadTokenFileAndPermissiveConfigWarning(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("url: https://hub.example.com\ntoken: yaml-tok\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	envTokFile := filepath.Join(dir, "env-token")
	if err := os.WriteFile(envTokFile, []byte("  env-file-tok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cliTokFile := filepath.Join(dir, "cli-token")
	if err := os.WriteFile(cliTokFile, []byte("cli-file-tok\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("TOKENPULSE_TOKEN", "")
	t.Setenv("TOKENPULSE_TOKEN_FILE", envTokFile)

	cfg, err := Load(LoadOptions{ConfigPath: cfgPath})
	if err != nil {
		t.Fatalf("Load with TOKENPULSE_TOKEN_FILE: %v", err)
	}
	if cfg.Token != "env-file-tok" {
		t.Fatalf("got token %q, want env-file-tok", cfg.Token)
	}

	// CLI --token-file overrides env TOKENPULSE_TOKEN_FILE.
	cfg, err = Load(LoadOptions{ConfigPath: cfgPath, TokenFile: cliTokFile})
	if err != nil {
		t.Fatalf("Load with --token-file: %v", err)
	}
	if cfg.Token != "cli-file-tok" {
		t.Fatalf("got token %q, want cli-file-tok", cfg.Token)
	}

	// Empty token file errors out.
	emptyFile := filepath.Join(dir, "empty-token")
	if err := os.WriteFile(emptyFile, []byte("   \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(LoadOptions{ConfigPath: cfgPath, TokenFile: emptyFile}); err == nil {
		t.Fatal("expected error for empty --token-file")
	}

	// Overly permissive config file containing credentials logs warning on Unix.
	if runtime.GOOS != "windows" {
		looseCfg := filepath.Join(dir, "loose.yaml")
		if err := os.WriteFile(looseCfg, []byte("token: secret-tok\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		var logBuf bytes.Buffer
		origOut := log.Writer()
		log.SetOutput(&logBuf)
		t.Cleanup(func() { log.SetOutput(origOut) })

		t.Setenv("TOKENPULSE_TOKEN_FILE", "")
		if _, err := Load(LoadOptions{ConfigPath: looseCfg}); err != nil {
			t.Fatalf("Load loose config: %v", err)
		}
		if !strings.Contains(logBuf.String(), "WARNING") {
			t.Fatalf("expected permission warning for 0644 config with token, got %q", logBuf.String())
		}
	}
}

func TestLoadAcceptsReadOnlyCredentialFilesWithoutWarning(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits")
	}
	dir := t.TempDir()
	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origOut) })
	t.Setenv("TOKENPULSE_TOKEN_FILE", "")
	t.Setenv("TOKENPULSE_TOKEN", "")

	for _, mode := range []os.FileMode{0o400, 0o600} {
		cfgPath := filepath.Join(dir, "ro-"+mode.String()+".yaml")
		if err := os.WriteFile(cfgPath, []byte("token: secret-tok\n"), mode); err != nil {
			t.Fatal(err)
		}
		tokPath := filepath.Join(dir, "tok-"+mode.String())
		if err := os.WriteFile(tokPath, []byte("tp_dev_fixture\n"), mode); err != nil {
			t.Fatal(err)
		}
		logBuf.Reset()
		if _, err := Load(LoadOptions{ConfigPath: cfgPath}); err != nil {
			t.Fatalf("Load config %v: %v", mode, err)
		}
		if _, err := Load(LoadOptions{ConfigPath: filepath.Join(dir, "missing.yaml"), TokenFile: tokPath}); err != nil {
			t.Fatalf("Load token file %v: %v", mode, err)
		}
		if strings.Contains(logBuf.String(), "WARNING") {
			t.Fatalf("mode %v must not warn, got %q", mode, logBuf.String())
		}
	}

	groupReadable := filepath.Join(dir, "tok-640")
	if err := os.WriteFile(groupReadable, []byte("tp_dev_fixture\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	logBuf.Reset()
	if _, err := Load(LoadOptions{ConfigPath: filepath.Join(dir, "missing.yaml"), TokenFile: groupReadable}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logBuf.String(), "WARNING") {
		t.Fatalf("expected warning for 0640 token file, got %q", logBuf.String())
	}
}

func TestConfigYAMLAndEnvNormalization(t *testing.T) {
	for _, name := range []string{"TOKENPULSE_NAME", "TOKENPULSE_TOKEN", "TOKENPULSE_TOKEN_FILE", "TOKENPULSE_INTERVAL", "TOKENPULSE_PROXY_URL", "TOKENPULSE_DISABLED_TOOLS"} {
		t.Setenv(name, "  ")
	}
	const input = `
name: "  "
device_name: " yaml-agent "
token: " sample-dev-1 "
proxy_url: " https://proxy.example.com:443 "
disabled_tools: [" CODEX ", "", "Custom", "codex", "CUSTOM"]
future_option: true
`
	load := func(opts LoadOptions) *Config {
		t.Helper()
		cfg := &Config{Interval: DefaultInterval}
		if err := decodeConfig(strings.NewReader(input), cfg); err != nil {
			t.Fatal(err)
		}
		if _, err := applyOverrides(cfg, opts); err != nil {
			t.Fatal(err)
		}
		return cfg
	}
	cfg := load(LoadOptions{})
	if cfg.DeviceName != "yaml-agent" || cfg.Token != "sample-dev-1" || cfg.ProxyURL != "https://proxy.example.com:443" || cfg.Interval != DefaultInterval {
		t.Fatal("YAML trimming, legacy fallback or interval default failed")
	}
	if !slices.Equal(cfg.DisabledTools, []string{"codex", "custom"}) {
		t.Fatal("YAML tool names were not normalized in first-seen order")
	}

	t.Setenv("TOKENPULSE_DISABLED_TOOLS", " Custom, , OTHER,custom, ")
	t.Setenv("TOKENPULSE_INTERVAL", " 2m ")
	t.Setenv("TOKENPULSE_TOKEN_FILE", "unused")
	t.Setenv("TOKENPULSE_TOKEN", " sample-dev-2 ")
	cfg = load(LoadOptions{})
	if cfg.Token != "sample-dev-2" || cfg.Interval != 2*time.Minute || !slices.Equal(cfg.DisabledTools, []string{"custom", "other"}) {
		t.Fatal("environment overrides were not normalized")
	}

	t.Setenv("TOKENPULSE_INTERVAL", "invalid")
	t.Setenv("TOKENPULSE_TOKEN", "")
	cfg = load(LoadOptions{Token: " sample-dev-3 ", Interval: time.Second})
	if cfg.Token != "sample-dev-3" || cfg.Interval != time.Second {
		t.Fatal("CLI overrides did not take precedence")
	}
}

func TestInvalidIntervals(t *testing.T) {
	t.Setenv("TOKENPULSE_TOKEN_FILE", "")
	t.Setenv("TOKENPULSE_PROXY_URL", "")
	for _, value := range []string{"0s", "-1s", "invalid"} {
		t.Setenv("TOKENPULSE_INTERVAL", value)
		if _, err := applyOverrides(&Config{Interval: DefaultInterval}, LoadOptions{}); err == nil {
			t.Fatalf("accepted environment interval %q", value)
		}
		t.Setenv("TOKENPULSE_INTERVAL", "")
		cfg := &Config{Interval: DefaultInterval}
		if err := decodeConfig(strings.NewReader("interval: "+value), cfg); err == nil {
			if _, err := applyOverrides(cfg, LoadOptions{}); err == nil {
				t.Fatalf("accepted YAML interval %q", value)
			}
		}
	}
}

func TestProxyURLValidation(t *testing.T) {
	t.Setenv("TOKENPULSE_TOKEN_FILE", "")
	t.Setenv("TOKENPULSE_INTERVAL", "")
	for _, raw := range []string{"proxy.example.com", "ftp://proxy.example.com", "http://:80", "https://proxy.example.com:", "http://proxy.example.com:0", "http://proxy.example.com:65536", "http://proxy.example.com:bad"} {
		t.Setenv("TOKENPULSE_PROXY_URL", raw)
		_, err := applyOverrides(&Config{Interval: DefaultInterval}, LoadOptions{})
		if err == nil || strings.Contains(err.Error(), raw) {
			t.Fatal("expected a proxy error without the input URL")
		}
	}
	t.Setenv("TOKENPULSE_PROXY_URL", " http://proxy.example.com:65535 ")
	cfg, err := applyOverrides(&Config{Interval: DefaultInterval, ProxyURL: "invalid"}, LoadOptions{})
	if err != nil || cfg.ProxyURL != "http://proxy.example.com:65535" {
		t.Fatal("valid environment proxy did not override YAML")
	}
}

func TestTokenReaderBoundaries(t *testing.T) {
	for _, input := range []string{"", " \r\n", "a\nb", "a b", "a\x00b", strings.Repeat("a", maxTokenFileBytes+1)} {
		if _, err := readToken(strings.NewReader(input)); err == nil {
			t.Fatal("accepted invalid file contents")
		}
	}
	input := "sample-dev-1" + strings.Repeat(" ", maxTokenFileBytes-len("sample-dev-1"))
	if got, err := readToken(strings.NewReader(input)); err != nil || got != "sample-dev-1" {
		t.Fatal("expected a trimmed value at the byte limit")
	}
}

func TestConfigSizeAndSavePreflight(t *testing.T) {
	input := "#" + strings.Repeat("a", maxConfigBytes-1)
	if err := decodeConfig(strings.NewReader(input), &Config{}); err != nil {
		t.Fatalf("config at size limit: %v", err)
	}
	if err := decodeConfig(strings.NewReader(input+"a"), &Config{}); err == nil {
		t.Fatal("accepted oversized YAML")
	}
	for _, cfg := range []*Config{nil, {DeviceName: input}, {Interval: -time.Second}, {ProxyURL: "invalid"}} {
		if _, err := encodeConfig(cfg); err == nil {
			t.Fatal("invalid config passed save preflight")
		}
	}
	cfg := &Config{DeviceName: "test-agent"}
	data, err := encodeConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var saved Config
	if err := decodeConfig(bytes.NewReader(data), &saved); err != nil || saved.Interval != DefaultInterval || cfg.Interval != 0 {
		t.Fatal("saving should default the interval without modifying the caller")
	}
}

func TestLoadMissingAndNegativeYAMLInterval(t *testing.T) {
	t.Setenv("TOKENPULSE_INTERVAL", "")
	t.Setenv("TOKENPULSE_PROXY_URL", "")
	t.Setenv("TOKENPULSE_TOKEN_FILE", "")
	path := filepath.Join(t.TempDir(), "config.yaml")
	opts := LoadOptions{ConfigPath: path}
	if err := os.WriteFile(path, []byte("name: test-agent\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(opts)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Interval != DefaultInterval {
		t.Fatalf("omitted interval: got %v, want %v", cfg.Interval, DefaultInterval)
	}
	if err := os.WriteFile(path, []byte("interval: -5s\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(opts); err == nil {
		t.Fatal("Load accepted a negative YAML interval")
	}
}

func TestSaveNilAndZeroInterval(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := Save(path, nil); err == nil {
		t.Fatal("Save accepted a nil config")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expected no file after saving nil, stat error: %v", err)
	}
	if err := Save(path, &Config{Interval: 0}); err != nil {
		t.Fatal(err)
	}
	if err := fileperm.VerifyOwnerOnly(path); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("saved mode: got %04o, want 0600", info.Mode().Perm())
	}
	// Decode without Load's defaults so an omitted interval cannot pass.
	var saved Config
	if err := decodeConfig(f, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Interval != DefaultInterval {
		t.Fatalf("saved interval: got %v, want %v", saved.Interval, DefaultInterval)
	}
}

func TestSaveRejectsSymlinkDirectoryWithoutWriting(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink directory test uses POSIX semantics")
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	link := filepath.Join(dir, "link")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(link, "config.yaml")
	if err := Save(path, &Config{DeviceName: "symlink-check"}); err == nil {
		t.Fatal("Save accepted a symlink directory")
	}
	if _, err := os.Stat(filepath.Join(target, "config.yaml")); !os.IsNotExist(err) {
		t.Fatalf("Save wrote through the symlink directory, stat error: %v", err)
	}
}
