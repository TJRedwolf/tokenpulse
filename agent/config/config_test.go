package config

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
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

	info, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatalf("Stat failed: %v", err)
	}
	if runtime.GOOS != "windows" {
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("expected 0600 permissions, got %o", perm)
		}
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
