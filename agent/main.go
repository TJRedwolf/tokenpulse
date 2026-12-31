package main

import (
	"flag"
	"fmt"
	"log"
	"log/slog"
	"net/url"
	"os"
	"runtime"
	"strings"

	"github.com/TJRedwolf/tokenpulse/agent/adapters"
	"github.com/TJRedwolf/tokenpulse/agent/client"
	"github.com/TJRedwolf/tokenpulse/agent/config"
	"github.com/TJRedwolf/tokenpulse/agent/store"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

var version = "dev"

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}

	subcmd := os.Args[1]
	args := os.Args[2:]

	switch subcmd {
	case "run":
		if err := runCmd(args); err != nil {
			log.Fatalf("tokenpulse-agent run: %v", err)
		}
	case "detect":
		if err := detectCmd(args); err != nil {
			log.Fatalf("tokenpulse-agent detect: %v", err)
		}
	case "diagnose":
		if err := diagnoseCmd(args); err != nil {
			log.Fatalf("tokenpulse-agent diagnose: %v", err)
		}
	case "status":
		if err := statusCmd(args); err != nil {
			log.Fatalf("tokenpulse-agent status: %v", err)
		}
	case "version", "--version", "-v":
		fmt.Printf("tokenpulse-agent %s (%s/%s)\n", version, runtime.GOOS, runtime.GOARCH)
	case "help", "--help", "-h":
		printUsage()
	default:
		fmt.Fprintf(os.Stderr, "unknown subcommand %q\n\n", subcmd)
		printUsage()
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Println(`tokenpulse-agent - 100% read-only local AI token usage collector

Usage:
  tokenpulse-agent <command> [flags]

Commands:
  run       Start watcher, periodic log scanner, heartbeat, and optional receiver
  detect    Scan local paths and report detected AI tools and readable log files (--verbose, --json, --tool)
  diagnose  Read-only dry-run collection or strictly redacted log schema sampler (--dry-run, --sample)
  status    Show configuration, Hub connectivity, today's uploads, and offline queue
  version   Print agent version

Flags:
  --config string     Path to YAML config (default ~/.config/tokenpulse/config.yaml)
  --name string       Device display name
  --url string        TokenPulse Hub URL
  --token string      Device Bearer token (prefer --token-file or env/config to avoid process-list exposure)
  --token-file string Path to file containing Device Bearer token
  --interval duration Scan/heartbeat interval (default 30s)
  --listen string     Optional passive HTTP receiver listen address (e.g. 127.0.0.1:4318)`)
}

func warnCLIToken(token string) {
	if strings.TrimSpace(token) != "" {
		fmt.Fprintln(os.Stderr, "WARNING: passing --token on the command line exposes the token in process listings; prefer --token-file, TOKENPULSE_TOKEN_FILE, TOKENPULSE_TOKEN, or config.yaml")
	}
}

func redactURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "<invalid-url>"
	}
	return u.Redacted()
}

func parseCommonFlags(name string, args []string) (config.LoadOptions, error) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	var opts config.LoadOptions
	fs.StringVar(&opts.ConfigPath, "config", "", "path to YAML config")
	fs.StringVar(&opts.Name, "name", "", "device name")
	fs.StringVar(&opts.URL, "url", "", "hub URL")
	fs.StringVar(&opts.Token, "token", "", "device token")
	fs.StringVar(&opts.TokenFile, "token-file", "", "path to file containing device token")
	fs.DurationVar(&opts.Interval, "interval", 0, "scan/heartbeat interval")
	fs.StringVar(&opts.Listen, "listen", "", "optional passive HTTP receiver listen address")
	if err := fs.Parse(args); err != nil {
		return opts, err
	}
	warnCLIToken(opts.Token)
	return opts, nil
}

func configureLogger(levelStr string) {
	var level slog.Level
	switch strings.ToLower(strings.TrimSpace(levelStr)) {
	case "debug":
		level = slog.LevelDebug
	case "warn", "warning":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	default:
		level = slog.LevelInfo
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})))
}

func newHubClient(cfg *config.Config) (*client.Client, error) {
	return client.NewWithOptions(cfg.HubURL, cfg.Token, client.Options{
		UserAgent:  "tokenpulse-agent/" + version,
		TLSCAFile:  cfg.TLSCAFile,
		ProxyURL:   cfg.ProxyURL,
		EnableGzip: true,
	})
}

func buildAdapters(cfg *config.Config) []adapters.AgentAdapter {
	disabled := make(map[string]struct{}, len(cfg.DisabledTools))
	for _, name := range cfg.DisabledTools {
		if norm := strings.ToLower(strings.TrimSpace(name)); norm != "" {
			disabled[norm] = struct{}{}
		}
	}
	raw := adapters.DefaultAdapters()
	if len(cfg.CustomRules) > 0 {
		raw = append(raw, adapters.NewCustomRulesAdapter(cfg.CustomRules))
	}
	if len(disabled) == 0 {
		return raw
	}
	list := make([]adapters.AgentAdapter, 0, len(raw))
	for _, a := range raw {
		if _, skip := disabled[strings.ToLower(a.Name())]; skip {
			continue
		}
		list = append(list, a)
	}
	return list
}

func scanScope(roots config.ScanRootsConfig, tool string) store.ScanScope {
	if len(roots.ByTool[tool]) > 0 {
		return store.ToolRoots
	}
	if len(roots.Global) == 0 {
		return store.DefaultRoots
	}
	if tool == protocol.ToolCustom {
		return store.ToolRoots
	}
	return store.SharedRoots
}

func detectActiveTools(cfg *config.Config, list []adapters.AgentAdapter) ([]adapters.DetectResult, []string) {
	var results []adapters.DetectResult
	active := []string{}
	hadError := false
	for _, a := range list {
		res := a.Detect(cfg.ScanRoots.RootsFor(a.Name()))
		results = append(results, res)
		if res.Error != "" {
			hadError = true
		}
		if res.Detected {
			active = append(active, a.Name())
		}
	}
	if hadError && len(active) == 0 {
		// Omit an inconclusive scan so only a successful empty scan clears the Hub list.
		return results, nil
	}
	return results, active
}
