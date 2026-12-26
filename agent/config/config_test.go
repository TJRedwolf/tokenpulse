package config

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"runtime"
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
