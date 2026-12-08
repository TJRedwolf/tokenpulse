package main

import (
	"context"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/TJRedwolf/tokenpulse/agent/adapters"
	"github.com/TJRedwolf/tokenpulse/agent/client"
	"github.com/TJRedwolf/tokenpulse/agent/config"
	"github.com/TJRedwolf/tokenpulse/agent/receiver"
	"github.com/TJRedwolf/tokenpulse/agent/store"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/fsnotify/fsnotify"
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
  detect    Scan local paths and report detected AI tools and readable log files
  status    Show configuration, Hub connectivity, today's uploads, and offline queue
  version   Print agent version

Flags:
  --config string     Path to YAML config (default ~/.config/tokenpulse/config.yaml)
  --name string       Device display name
  --url string        TokenPulse Hub URL
  --token string      Device Bearer token
  --interval duration Scan/heartbeat interval (default 30s)
  --listen string     Optional passive HTTP receiver listen address (e.g. 127.0.0.1:4318)`)
}

func parseCommonFlags(name string, args []string) (config.LoadOptions, error) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	var opts config.LoadOptions
	fs.StringVar(&opts.ConfigPath, "config", "", "path to YAML config")
	fs.StringVar(&opts.Name, "name", "", "device name")
	fs.StringVar(&opts.URL, "url", "", "hub URL")
	fs.StringVar(&opts.Token, "token", "", "device token")
	fs.DurationVar(&opts.Interval, "interval", 0, "scan/heartbeat interval")
	fs.StringVar(&opts.Listen, "listen", "", "optional passive HTTP receiver listen address")
	if err := fs.Parse(args); err != nil {
		return opts, err
	}
	return opts, nil
}

func buildAdapters(cfg *config.Config) []adapters.AgentAdapter {
	list := adapters.DefaultAdapters()
	if len(cfg.CustomRules) > 0 {
		list = append(list, adapters.NewCustomRulesAdapter(cfg.CustomRules))
	}
	return list
}

func detectActiveTools(cfg *config.Config, list []adapters.AgentAdapter) ([]adapters.DetectResult, []string) {
	var results []adapters.DetectResult
	var active []string
	for _, a := range list {
		res := a.Detect(cfg.ScanRoots.RootsFor(a.Name()))
		results = append(results, res)
		if res.Detected {
			active = append(active, a.Name())
		}
	}
	return results, active
}

func detectCmd(args []string) error {
	opts, err := parseCommonFlags("detect", args)
	if err != nil {
		return err
	}
	cfg, err := config.Load(opts)
	if err != nil {
		return err
	}

	results, _ := detectActiveTools(cfg, buildAdapters(cfg))
	fmt.Printf("%-14s %-10s %-10s %-10s %s\n", "TOOL", "DETECTED", "READABLE", "FILES", "PATHS")
	for _, r := range results {
		paths := "-"
		if len(r.Paths) > 0 {
			paths = strings.Join(r.Paths, ", ")
		}
		fmt.Printf("%-14s %-10v %-10v %-10d %s\n", r.Tool, r.Detected, r.Readable, r.FileCount, paths)
	}
	return nil
}

func statusCmd(args []string) error {
	opts, err := parseCommonFlags("status", args)
	if err != nil {
		return err
	}
	cfg, err := config.Load(opts)
	if err != nil {
		return err
	}
	st, err := store.Open(cfg.StatePath)
	if err != nil {
		return err
	}
	if cfg.DeviceID != "" {
		st.SetDeviceID(cfg.DeviceID)
	}

	_, activeTools := detectActiveTools(cfg, buildAdapters(cfg))

	hubStatus := "unconfigured"
	if cfg.HubURL != "" {
		cli := client.New(cfg.HubURL, cfg.Token)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err := cli.Heartbeat(ctx, protocol.HeartbeatRequest{
			DeviceID:     st.DeviceID(),
			DeviceName:   cfg.DeviceName,
			OS:           runtime.GOOS,
			Arch:         runtime.GOARCH,
			AgentVersion: version,
			ActiveTools:  activeTools,
			Timestamp:    time.Now().UTC(),
		})
		if err != nil {
			hubStatus = fmt.Sprintf("unreachable (%v)", err)
		} else {
			hubStatus = "connected"
		}
	}

	fmt.Printf("Device ID:      %s\n", st.DeviceID())
	fmt.Printf("Device Name:    %s\n", cfg.DeviceName)
	fmt.Printf("Hub URL:        %s\n", cfg.HubURL)
	fmt.Printf("Hub Status:     %s\n", hubStatus)
	fmt.Printf("Today Sent:     %d\n", st.TodaySent())
	fmt.Printf("Offline Queue:  %d\n", st.QueueLen())
	fmt.Printf("Active Tools:   %s\n", strings.Join(activeTools, ", "))
	return nil
}

func runCmd(args []string) error {
	opts, err := parseCommonFlags("run", args)
	if err != nil {
		return err
	}
	cfg, err := config.Load(opts)
	if err != nil {
		return err
	}
	st, err := store.Open(cfg.StatePath)
	if err != nil {
		return err
	}
	if cfg.DeviceID != "" {
		st.SetDeviceID(cfg.DeviceID)
	}
	if err := st.Save(); err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	adapterList := buildAdapters(cfg)
	cli := client.New(cfg.HubURL, cfg.Token)

	var cycleMu sync.Mutex
	runCycle := func() {
		cycleMu.Lock()
		defer cycleMu.Unlock()

		var collected []protocol.UsageRecordDTO
		for _, a := range adapterList {
			recs, err := a.Collect(ctx, cfg.ScanRoots.RootsFor(a.Name()), st)
			if err != nil {
				log.Printf("adapter %s collect error: %v", a.Name(), err)
				continue
			}
			collected = append(collected, recs...)
		}
		if len(collected) > 0 {
			st.Enqueue(collected)
		}

		if cfg.HubURL != "" {
			flushQueue(ctx, cli, st)
		}
		if st.Dirty() {
			if err := st.Save(); err != nil {
				log.Printf("state save error: %v", err)
			}
		}
	}

	var cachedActiveTools []string
	var lastDetectAt time.Time

	sendHeartbeat := func() {
		if cfg.HubURL == "" {
			return
		}
		if lastDetectAt.IsZero() || time.Since(lastDetectAt) >= 5*time.Minute {
			_, cachedActiveTools = detectActiveTools(cfg, adapterList)
			lastDetectAt = time.Now()
		}
		hbCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if _, err := cli.Heartbeat(hbCtx, protocol.HeartbeatRequest{
			DeviceID:     st.DeviceID(),
			DeviceName:   cfg.DeviceName,
			OS:           runtime.GOOS,
			Arch:         runtime.GOARCH,
			AgentVersion: version,
			ActiveTools:  cachedActiveTools,
			Timestamp:    time.Now().UTC(),
		}); err != nil {
			log.Printf("heartbeat failed: %v", err)
		}
	}

	// Optional passive HTTP receiver.
	if cfg.Receiver.Listen != "" {
		recv := receiver.New(cfg.Receiver.Listen, st.DeviceID(), func(recs []protocol.UsageRecordDTO) {
			st.Enqueue(recs)
			if cfg.HubURL != "" {
				cycleMu.Lock()
				flushQueue(ctx, cli, st)
				_ = st.Save()
				cycleMu.Unlock()
			}
		})
		go func() {
			log.Printf("passive receiver listening on %s", cfg.Receiver.Listen)
			if err := recv.Start(ctx); err != nil {
				log.Printf("receiver stopped: %v", err)
			}
		}()
	}

	// File watcher for near-real-time log tailing.
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		log.Printf("fsnotify unavailable, using polling only: %v", err)
	} else {
		defer watcher.Close()
		watchDetectedPaths(watcher, cfg, adapterList)
	}

	log.Printf("tokenpulse-agent %s started (device=%s interval=%s)", version, cfg.DeviceName, cfg.Interval)
	sendHeartbeat()
	runCycle()

	ticker := time.NewTicker(cfg.Interval)
	defer ticker.Stop()

	var debounceTimer *time.Timer
	var debounceCh <-chan time.Time

	for {
		var watchEvents <-chan fsnotify.Event
		var watchErrors <-chan error
		if watcher != nil {
			watchEvents = watcher.Events
			watchErrors = watcher.Errors
		}

		select {
		case <-ctx.Done():
			if debounceTimer != nil {
				debounceTimer.Stop()
			}
			_ = st.Save()
			log.Printf("tokenpulse-agent shutting down")
			return nil
		case <-ticker.C:
			sendHeartbeat()
			runCycle()
		case ev, ok := <-watchEvents:
			if !ok {
				if watcher != nil {
					_ = watcher.Close()
					watcher = nil
				}
				continue
			}
			if !ev.Has(fsnotify.Write | fsnotify.Create | fsnotify.Rename) {
				continue
			}
			if ev.Has(fsnotify.Create) {
				if info, statErr := os.Stat(ev.Name); statErr == nil && info.IsDir() && watcher != nil {
					_ = watcher.Add(ev.Name)
				}
			}
			if debounceTimer == nil {
				debounceTimer = time.NewTimer(2 * time.Second)
				debounceCh = debounceTimer.C
			} else {
				debounceTimer.Reset(2 * time.Second)
			}
		case err, ok := <-watchErrors:
			if !ok {
				if watcher != nil {
					_ = watcher.Close()
					watcher = nil
				}
				continue
			}
			if err != nil {
				log.Printf("fsnotify error: %v", err)
			}
		case <-debounceCh:
			debounceCh = nil
			debounceTimer = nil
			runCycle()
		}
	}
}

func flushQueue(ctx context.Context, cli *client.Client, st *store.Store) {
	const batchLimit = 500
	for {
		batch := st.PeekBatch(batchLimit)
		if len(batch) == 0 {
			return
		}
		if _, err := cli.Ingest(ctx, st.DeviceID(), batch); err != nil {
			log.Printf("ingest batch failed (queued=%d): %v", st.QueueLen(), err)
			return
		}
		st.AckBatch(len(batch))
		st.RecordSent(len(batch))
	}
}

func watchDetectedPaths(watcher *fsnotify.Watcher, cfg *config.Config, list []adapters.AgentAdapter) {
	results, _ := detectActiveTools(cfg, list)
	seen := make(map[string]struct{})
	for _, res := range results {
		for _, root := range res.Paths {
			_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
				if err != nil || !d.IsDir() {
					return nil
				}
				if _, ok := seen[path]; !ok {
					seen[path] = struct{}{}
					_ = watcher.Add(path)
				}
				return nil
			})
		}
	}
}
