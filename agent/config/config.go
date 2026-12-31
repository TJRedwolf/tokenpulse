package config

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/TJRedwolf/tokenpulse/agent/internal/fileperm"
	"gopkg.in/yaml.v3"
)

const (
	// DefaultInterval is the default polling/scan interval for the agent.
	DefaultInterval   = 30 * time.Second
	maxTokenFileBytes = 4096
	maxConfigBytes    = 1 << 20
)

// ReceiverConfig configures the optional local passive HTTP receiver.
type ReceiverConfig struct {
	Listen string `yaml:"listen,omitempty"`
	Token  string `yaml:"token,omitempty"`
}

// CustomRuleFields maps log JSON fields to anonymized usage record attributes.
type CustomRuleFields struct {
	Model            string `yaml:"model"`
	InputTokens      string `yaml:"input_tokens"`
	OutputTokens     string `yaml:"output_tokens"`
	CacheReadTokens  string `yaml:"cache_read_tokens,omitempty"`
	CacheWriteTokens string `yaml:"cache_write_tokens,omitempty"`
	SessionID        string `yaml:"session_id,omitempty"`
	MessageID        string `yaml:"message_id,omitempty"`
	ProjectPath      string `yaml:"project_path,omitempty"`
	Timestamp        string `yaml:"timestamp,omitempty"`
}

// CustomRule defines a declarative YAML/JSON log parsing rule.
type CustomRule struct {
	Name   string           `yaml:"name"`
	Glob   string           `yaml:"glob"`
	Format string           `yaml:"format"` // "jsonl" or "json"
	Fields CustomRuleFields `yaml:"fields"`
}

// ScanRootsConfig holds global and per-tool scan root overrides (e.g. Docker :ro mounts).
type ScanRootsConfig struct {
	Global []string            `yaml:"global,omitempty"`
	ByTool map[string][]string `yaml:"by_tool,omitempty"`
}

// RootsFor returns the configured scan roots for a specific tool, falling back to Global.
func (s ScanRootsConfig) RootsFor(tool string) []string {
	if len(s.ByTool) > 0 {
		if roots, ok := s.ByTool[tool]; ok && len(roots) > 0 {
			out := make([]string, len(roots))
			copy(out, roots)
			return out
		}
	}
	if len(s.Global) > 0 {
		out := make([]string, len(s.Global))
		copy(out, s.Global)
		return out
	}
	return nil
}

// AllRoots returns a deduplicated list of all configured scan roots.
func (s ScanRootsConfig) AllRoots() []string {
	seen := make(map[string]struct{})
	var out []string
	add := func(p string) {
		if p == "" {
			return
		}
		if _, ok := seen[p]; !ok {
			seen[p] = struct{}{}
			out = append(out, p)
		}
	}
	for _, p := range s.Global {
		add(p)
	}
	for _, list := range s.ByTool {
		for _, p := range list {
			add(p)
		}
	}
	return out
}

// Config holds the agent runtime configuration.
type Config struct {
	DeviceID      string          `yaml:"device_id,omitempty"`
	DeviceName    string          `yaml:"name"`
	HubURL        string          `yaml:"url"`
	Token         string          `yaml:"token"`
	Interval      time.Duration   `yaml:"interval"`
	StatePath     string          `yaml:"state_path,omitempty"`
	ScanRoots     ScanRootsConfig `yaml:"scan_roots,omitempty"`
	Receiver      ReceiverConfig  `yaml:"receiver,omitempty"`
	CustomRules   []CustomRule    `yaml:"custom_rules,omitempty"`
	DisabledTools []string        `yaml:"disabled_tools,omitempty"`
	TLSCAFile     string          `yaml:"tls_ca_file,omitempty"`
	ProxyURL      string          `yaml:"proxy_url,omitempty"`
	LogLevel      string          `yaml:"log_level,omitempty"`
}

// LoadOptions specifies CLI flag overrides and config file path.
type LoadOptions struct {
	ConfigPath string
	Name       string
	URL        string
	Token      string
	TokenFile  string
	Interval   time.Duration
	Listen     string

	// SuppressPermissionWarnings keeps local paths out of read-only diagnostics.
	SuppressPermissionWarnings bool
}

// DefaultConfigPath returns ~/.config/tokenpulse/config.yaml.
func DefaultConfigPath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(".", ".config", "tokenpulse", "config.yaml")
	}
	return filepath.Join(home, ".config", "tokenpulse", "config.yaml")
}

// DefaultStatePath returns ~/.local/state/tokenpulse/state.json.
func DefaultStatePath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(".", ".local", "state", "tokenpulse", "state.json")
	}
	return filepath.Join(home, ".local", "state", "tokenpulse", "state.json")
}

// ParseScanRoots parses AGENT_SCAN_ROOTS values formatted as comma-separated paths
// or key=path mappings (e.g. "/host/claude,/host/codex" or "claude-code=/host/claude,codex=/host/codex").
func ParseScanRoots(raw string) ScanRootsConfig {
	var cfg ScanRootsConfig
	if strings.TrimSpace(raw) == "" {
		return cfg
	}
	for _, part := range strings.Split(raw, ",") {
		item := strings.TrimSpace(part)
		if item == "" {
			continue
		}
		if key, val, ok := strings.Cut(item, "="); ok {
			key = strings.TrimSpace(key)
			val = strings.TrimSpace(val)
			if key != "" && val != "" {
				if cfg.ByTool == nil {
					cfg.ByTool = make(map[string][]string)
				}
				cfg.ByTool[key] = append(cfg.ByTool[key], val)
			}
			continue
		}
		cfg.Global = append(cfg.Global, item)
	}
	return cfg
}

func decodeConfig(r io.Reader, cfg *Config) error {
	data, err := io.ReadAll(io.LimitReader(r, maxConfigBytes+1))
	if err != nil {
		return err
	}
	if len(data) > maxConfigBytes {
		return fmt.Errorf("config exceeds %d bytes", maxConfigBytes)
	}
	// Keep legacy aliases and tolerate fields added by newer agents.
	var file struct {
		Config      `yaml:",inline"`
		LegacyURL   string `yaml:"hub_url"`
		LegacyToken string `yaml:"device_token"`
		LegacyName  string `yaml:"device_name"`
	}
	file.Config = *cfg
	if err := yaml.Unmarshal(data, &file); err != nil {
		return err
	}
	*cfg = file.Config
	cfg.HubURL = cmp.Or(strings.TrimSpace(cfg.HubURL), strings.TrimSpace(file.LegacyURL))
	cfg.Token = cmp.Or(strings.TrimSpace(cfg.Token), strings.TrimSpace(file.LegacyToken))
	cfg.DeviceName = cmp.Or(strings.TrimSpace(cfg.DeviceName), strings.TrimSpace(file.LegacyName))
	cfg.Receiver.Listen = strings.TrimSpace(cfg.Receiver.Listen)
	cfg.Receiver.Token = strings.TrimSpace(cfg.Receiver.Token)
	cfg.StatePath = strings.TrimSpace(cfg.StatePath)
	cfg.TLSCAFile = strings.TrimSpace(cfg.TLSCAFile)
	cfg.ProxyURL = strings.TrimSpace(cfg.ProxyURL)
	cfg.LogLevel = strings.TrimSpace(cfg.LogLevel)
	return nil
}

// Load reads configuration from YAML (if present), then applies environment variables
// and CLI flag overrides in order of precedence: CLI flags > env vars > YAML > defaults.
func Load(opts LoadOptions) (*Config, error) {
	cfg := &Config{
		Interval:  DefaultInterval,
		StatePath: DefaultStatePath(),
	}

	cfgPath := opts.ConfigPath
	if cfgPath == "" {
		cfgPath = strings.TrimSpace(os.Getenv("TOKENPULSE_CONFIG"))
	}
	if cfgPath == "" {
		cfgPath = DefaultConfigPath()
	}

	f, err := os.Open(cfgPath)
	if err == nil {
		defer f.Close()
		if err := decodeConfig(f, cfg); err != nil {
			return nil, err
		}
		if !opts.SuppressPermissionWarnings && (cfg.Token != "" || cfg.Receiver.Token != "") {
			if permErr := fileperm.VerifyOwnerOnlyReadable(cfgPath); permErr != nil {
				log.Printf("WARNING: config file %s contains credentials with overly permissive permissions (%v); restrict it to owner-only (e.g. chmod 600 or 400)", cfgPath, permErr)
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}

	return applyOverrides(cfg, opts)
}

func applyOverrides(cfg *Config, opts LoadOptions) (*Config, error) {
	// Resolve precedence before opening a file that may be overridden.
	value, path := strings.TrimSpace(opts.Token), strings.TrimSpace(opts.TokenFile)
	source := "--token-file"
	if value == "" && path == "" {
		value = strings.TrimSpace(os.Getenv("TOKENPULSE_TOKEN"))
		path = strings.TrimSpace(os.Getenv("TOKENPULSE_TOKEN_FILE"))
		source = "TOKENPULSE_TOKEN_FILE"
	}
	if value != "" {
		cfg.Token = value
	} else if path != "" {
		tok, err := readTokenFile(path, opts.SuppressPermissionWarnings)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", source, err)
		}
		cfg.Token = tok
	}

	// Environment variable overrides.
	if v := strings.TrimSpace(os.Getenv("TOKENPULSE_URL")); v != "" {
		cfg.HubURL = v
	}
	if v := strings.TrimSpace(os.Getenv("TOKENPULSE_NAME")); v != "" {
		cfg.DeviceName = v
	}
	if v := strings.TrimSpace(os.Getenv("TOKENPULSE_INTERVAL")); v != "" && opts.Interval == 0 {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return nil, errors.New("TOKENPULSE_INTERVAL must be a positive duration")
		}
		cfg.Interval = d
	}
	if v := strings.TrimSpace(os.Getenv("TOKENPULSE_LISTEN")); v != "" {
		cfg.Receiver.Listen = v
	}
	if v := strings.TrimSpace(os.Getenv("TOKENPULSE_RECEIVER_TOKEN")); v != "" {
		cfg.Receiver.Token = v
	}
	if v := strings.TrimSpace(os.Getenv("TOKENPULSE_STATE_PATH")); v != "" {
		cfg.StatePath = v
	}
	if v := strings.TrimSpace(os.Getenv("TOKENPULSE_DISABLED_TOOLS")); v != "" {
		cfg.DisabledTools = strings.Split(v, ",")
	}
	if v := strings.TrimSpace(os.Getenv("TOKENPULSE_TLS_CA_FILE")); v != "" {
		cfg.TLSCAFile = v
	}
	if v := strings.TrimSpace(os.Getenv("TOKENPULSE_PROXY_URL")); v != "" {
		cfg.ProxyURL = v
	}
	if v := strings.TrimSpace(os.Getenv("TOKENPULSE_LOG_LEVEL")); v != "" {
		cfg.LogLevel = v
	}
	if v := strings.TrimSpace(os.Getenv("AGENT_SCAN_ROOTS")); v != "" {
		parsed := ParseScanRoots(v)
		if len(parsed.Global) > 0 {
			cfg.ScanRoots.Global = parsed.Global
		}
		if len(parsed.ByTool) > 0 {
			if cfg.ScanRoots.ByTool == nil {
				cfg.ScanRoots.ByTool = make(map[string][]string)
			}
			for k, roots := range parsed.ByTool {
				cfg.ScanRoots.ByTool[k] = roots
			}
		}
	}

	// CLI flag overrides.
	if strings.TrimSpace(opts.Name) != "" {
		cfg.DeviceName = strings.TrimSpace(opts.Name)
	}
	if strings.TrimSpace(opts.URL) != "" {
		cfg.HubURL = strings.TrimSpace(opts.URL)
	}
	if opts.Interval != 0 {
		cfg.Interval = opts.Interval
	}
	if strings.TrimSpace(opts.Listen) != "" {
		cfg.Receiver.Listen = strings.TrimSpace(opts.Listen)
	}

	// Normalize and apply fallbacks.
	cfg.HubURL = strings.TrimRight(strings.TrimSpace(cfg.HubURL), "/")
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	var disabled []string
	for _, tool := range cfg.DisabledTools {
		name := strings.ToLower(strings.TrimSpace(tool))
		if name != "" && !seen[name] {
			seen[name] = true
			disabled = append(disabled, name)
		}
	}
	cfg.DisabledTools = disabled
	if cfg.StatePath == "" {
		cfg.StatePath = DefaultStatePath()
	}
	if cfg.DeviceName == "" {
		if host, err := os.Hostname(); err == nil && host != "" {
			cfg.DeviceName = host
		} else {
			cfg.DeviceName = "unknown-device"
		}
	}

	return cfg, nil
}

func (cfg *Config) validate() error {
	if cfg.Interval <= 0 {
		return errors.New("interval must be positive")
	}
	if cfg.ProxyURL == "" {
		return nil
	}
	// Parse errors can contain proxy credentials. Never echo the input.
	u, err := url.Parse(cfg.ProxyURL)
	if err != nil || u.Hostname() == "" || strings.HasSuffix(u.Host, ":") {
		return errors.New("invalid proxy_url")
	}
	switch u.Scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return errors.New("unsupported proxy_url scheme")
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return errors.New("invalid proxy_url port")
		}
	}
	return nil
}

func readTokenFile(path string, suppressPermissionWarnings bool) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	if info, statErr := f.Stat(); !suppressPermissionWarnings && statErr == nil && info.Mode().IsRegular() {
		if permErr := fileperm.VerifyOwnerOnlyReadable(path); permErr != nil {
			log.Printf("WARNING: token file %s has overly permissive permissions (%v); restrict it to owner-only (e.g. chmod 600 or 400)", path, permErr)
		}
	}

	return readToken(f)
}

func readToken(r io.Reader) (string, error) {
	raw, err := io.ReadAll(io.LimitReader(r, maxTokenFileBytes+1))
	if err != nil {
		return "", err
	}
	if len(raw) > maxTokenFileBytes {
		return "", fmt.Errorf("token file exceeds %d bytes", maxTokenFileBytes)
	}
	tok := strings.TrimSpace(string(raw))
	if tok == "" {
		return "", errors.New("token file is empty")
	}
	if strings.IndexFunc(tok, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return "", errors.New("token file contains embedded whitespace or control characters")
	}
	return tok, nil
}

func encodeConfig(cfg *Config) ([]byte, error) {
	if cfg == nil {
		return nil, errors.New("cannot save nil config")
	}
	out := *cfg
	if out.Interval == 0 {
		out.Interval = DefaultInterval
	}
	out.ProxyURL = strings.TrimSpace(out.ProxyURL)
	if err := out.validate(); err != nil {
		return nil, err
	}
	data, err := yaml.Marshal(&out)
	if err != nil {
		return nil, err
	}
	if len(data) > maxConfigBytes {
		return nil, fmt.Errorf("config exceeds %d bytes", maxConfigBytes)
	}
	return data, nil
}

// Save writes the configuration to path in YAML format with 0600 file permissions.
func Save(path string, cfg *Config) error {
	data, err := encodeConfig(cfg)
	if err != nil {
		return err
	}
	if path == "" {
		path = DefaultConfigPath()
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := fileperm.RestrictDirOwnerOnly(dir); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "config-*.yaml.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		_ = os.Remove(tmpName)
	}()

	if err := fileperm.RestrictOwnerOnly(tmp); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}
