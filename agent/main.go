package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/TJRedwolf/tokenpulse/agent/adapters"
	"github.com/TJRedwolf/tokenpulse/agent/client"
	"github.com/TJRedwolf/tokenpulse/agent/config"
	"github.com/TJRedwolf/tokenpulse/agent/receiver"
	"github.com/TJRedwolf/tokenpulse/agent/store"
	"github.com/TJRedwolf/tokenpulse/agent/updater"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/fsnotify/fsnotify"
)

var version = "dev"

const dockerRecreateWaitTimeout = 5 * time.Minute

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
	fs := flag.NewFlagSet("detect", flag.ContinueOnError)
	var opts config.LoadOptions
	var asJSON bool
	var verbose bool
	var toolFilter string
	fs.StringVar(&opts.ConfigPath, "config", "", "path to YAML config")
	fs.StringVar(&opts.Name, "name", "", "device name")
	fs.StringVar(&opts.URL, "url", "", "hub URL")
	fs.StringVar(&opts.Token, "token", "", "device token")
	fs.DurationVar(&opts.Interval, "interval", 0, "scan/heartbeat interval")
	fs.StringVar(&opts.Listen, "listen", "", "optional passive HTTP receiver listen address")
	fs.BoolVar(&asJSON, "json", false, "output detection results as JSON")
	fs.BoolVar(&verbose, "verbose", false, "show configured scan roots and disabled tools")
	fs.StringVar(&toolFilter, "tool", "", "filter output to a single tool name")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := config.Load(opts)
	if err != nil {
		return err
	}

	adapterList := buildAdapters(cfg)
	if tf := strings.ToLower(strings.TrimSpace(toolFilter)); tf != "" {
		var filtered []adapters.AgentAdapter
		for _, a := range adapterList {
			if strings.EqualFold(a.Name(), tf) {
				filtered = append(filtered, a)
			}
		}
		adapterList = filtered
	}

	results, _ := detectActiveTools(cfg, adapterList)
	if asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(results)
	}
	if verbose {
		if len(cfg.DisabledTools) > 0 {
			fmt.Printf("Disabled tools: %s\n", strings.Join(cfg.DisabledTools, ", "))
		}
		if len(cfg.ScanRoots.Global) > 0 {
			fmt.Printf("Global scan roots: %s\n", strings.Join(cfg.ScanRoots.Global, ", "))
		}
	}
	fmt.Printf("%-14s %-10s %-10s %-10s %-40s %s\n", "TOOL", "DETECTED", "READABLE", "FILES", "PATHS", "ERROR")
	for _, r := range results {
		paths := "-"
		if len(r.Paths) > 0 {
			paths = strings.Join(r.Paths, ", ")
		}
		errMsg := "-"
		if strings.TrimSpace(r.Error) != "" {
			errMsg = strings.TrimSpace(r.Error)
		}
		fmt.Printf("%-14s %-10v %-10v %-10d %-40s %s\n", r.Tool, r.Detected, r.Readable, r.FileCount, paths, errMsg)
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
	if st.Dirty() {
		_ = st.Save()
	}

	_, activeTools := detectActiveTools(cfg, buildAdapters(cfg))

	hubStatus := "unconfigured"
	if cfg.HubURL != "" {
		cli, cliErr := newHubClient(cfg)
		if cliErr != nil {
			hubStatus = fmt.Sprintf("invalid client config (%v)", cliErr)
		} else {
			deployMode := updater.DetectDeployMode()
			canSelfUpdate := updater.TrustedUpdateHub(cfg.HubURL) && updater.CanSelfUpdate(deployMode)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, err := cli.Heartbeat(ctx, protocol.HeartbeatRequest{
				DeviceID:      st.DeviceID(),
				DeviceName:    cfg.DeviceName,
				OS:            runtime.GOOS,
				Arch:          runtime.GOARCH,
				AgentVersion:  version,
				ActiveTools:   activeTools,
				Timestamp:     time.Now().UTC(),
				DeployMode:    deployMode,
				CanSelfUpdate: &canSelfUpdate,
			})
			if err != nil {
				hubStatus = fmt.Sprintf("unreachable (%v)", err)
			} else {
				hubStatus = "connected"
			}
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
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// Release signal interception on first shutdown signal so a second Ctrl-C terminates immediately.
	go func() {
		<-ctx.Done()
		stop()
	}()
	return runAgent(ctx, args)
}

func waitGroupWithTimeout(wg *sync.WaitGroup, timeout time.Duration) bool {
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}

func confirmHubDevice(st *store.Store, hubURL, targetHash string, response *protocol.HeartbeatResponse) error {
	if response == nil || !response.OK || strings.TrimSpace(response.DeviceID) == "" {
		return errors.New("Hub did not confirm the device identity; upgrade the Hub before rotating the device token")
	}
	deviceHash := protocol.HashOneWay(hubURL + "\x00" + response.DeviceID)
	changed, err := st.ConfirmTarget(targetHash, deviceHash)
	if err != nil {
		return fmt.Errorf("%w; use a separate TOKENPULSE_STATE_PATH for a new device", err)
	}
	if changed {
		return st.Save()
	}
	return nil
}

func verifyTarget(ctx context.Context, cli *client.Client, st *store.Store, targetHash string, interval time.Duration, firstContact bool) error {
	for {
		checkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		response, err := cli.Heartbeat(checkCtx, protocol.HeartbeatRequest{Timestamp: time.Now().UTC()})
		cancel()
		if err == nil {
			if firstContact && response != nil && response.OK && response.DeviceID == "" {
				return nil
			}
			return confirmHubDevice(st, cli.BaseURL(), targetHash, response)
		}
		var statusErr *client.HTTPStatusError
		if errors.As(err, &statusErr) && !statusErr.Retryable() {
			return fmt.Errorf("device confirmation failed (HTTP %d); state kept intact, check the Hub URL and device token", statusErr.StatusCode)
		}
		if firstContact {
			log.Printf("initial heartbeat unavailable; collecting offline: %v", err)
			return ctx.Err()
		}
		log.Printf("waiting for Hub device confirmation before resuming collection and uploads: %v", err)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(interval):
		}
	}
}

func runAgent(parent context.Context, args []string) error {
	opts, err := parseCommonFlags("run", args)
	if err != nil {
		return err
	}
	cfg, err := config.Load(opts)
	if err != nil {
		return err
	}
	configureLogger(cfg.LogLevel)
	rawReleaseLock, alreadyRunning, lockErr := acquireInstanceLock(cfg.StatePath, 3*time.Second)
	if lockErr != nil {
		log.Printf("instance lock unavailable, continuing anyway: %v", lockErr)
		rawReleaseLock = func() {}
	} else if alreadyRunning {
		log.Printf("another tokenpulse-agent instance is already running for %s, exiting", cfg.StatePath)
		return nil
	}
	var releaseLockOnce sync.Once
	releaseLock := func() {
		releaseLockOnce.Do(rawReleaseLock)
	}
	defer releaseLock()

	st, err := store.Open(cfg.StatePath)
	if err != nil {
		return err
	}
	cli, err := newHubClient(cfg)
	if err != nil {
		return err
	}
	var targetHash string
	if cfg.HubURL != "" {
		if strings.TrimSpace(cfg.Token) == "" {
			return errors.New("device token is required when a Hub URL is configured")
		}
		targetHash = protocol.HashOneWay(cfg.HubURL + "|" + cfg.Token)
		firstContact := st.CanInitializeTarget()
		if st.BindTarget(targetHash) || firstContact {
			if err := verifyTarget(parent, cli, st, targetHash, cfg.Interval, firstContact); err != nil {
				if parent.Err() != nil {
					return nil
				}
				return err
			}
		}
	}
	if cfg.DeviceID != "" {
		st.SetDeviceID(cfg.DeviceID)
	}
	if pruned := st.PruneMissingOffsets(); pruned > 0 {
		log.Printf("pruned %d missing file offsets", pruned)
	}
	if err := st.Save(); err != nil {
		return err
	}

	updater.CleanupOldBinary()
	deployMode := updater.DetectDeployMode()
	canSelfUpdate := updater.TrustedUpdateHub(cfg.HubURL) && updater.CanSelfUpdate(deployMode)

	ctx, stop := context.WithCancel(parent)
	defer stop()

	adapterList := buildAdapters(cfg)
	monitor := newCollectionMonitor(adapterList, cfg.Interval)

	// File watcher for near-real-time log tailing.
	dw, err := newDirWatcher(maxWatchedDirs)
	if err != nil {
		log.Printf("fsnotify unavailable, using polling only: %v", err)
	} else {
		defer dw.close()
	}

	flushCh := make(chan struct{}, 1)
	triggerFlush := func() {
		select {
		case flushCh <- struct{}{}:
		default:
		}
	}

	hbCh := make(chan struct{}, 1)
	triggerHeartbeat := func() {
		select {
		case hbCh <- struct{}{}:
		default:
		}
	}

	var pendingMu sync.Mutex
	var pendingFull bool
	pendingPaths := make(map[string]struct{})
	scanSignal := make(chan struct{}, 1)
	scheduleScan := func(full bool, paths []string) {
		pendingMu.Lock()
		if full {
			pendingFull = true
		} else {
			for _, p := range paths {
				if p != "" {
					pendingPaths[p] = struct{}{}
				}
			}
		}
		pendingMu.Unlock()
		select {
		case scanSignal <- struct{}{}:
		default:
		}
	}

	pruneCh := make(chan struct{}, 1)
	triggerPrune := func() {
		select {
		case pruneCh <- struct{}{}:
		default:
		}
	}

	var flushMu sync.Mutex
	runFlush := func(fctx context.Context) {
		if cfg.HubURL == "" {
			return
		}
		flushMu.Lock()
		defer flushMu.Unlock()
		flushQueue(fctx, cli, st, monitor)
	}

	var wg sync.WaitGroup

	// Collector worker: runs local log adapters without blocking on Hub network I/O.
	wg.Add(1)
	go func() {
		defer wg.Done()
		runCollect := func(full bool, paths []string) {
			targets := adapterList
			if !full && dw != nil {
				targets = dw.matchingAdapters(paths, adapterList)
			}
			// Keep sequential execution when shared AGENT_SCAN_ROOTS is active so first-adapter-wins
			// file claiming order remains deterministic. Otherwise use a small bounded worker pool so
			// slow SQLite/archive adapters (e.g. Cursor) do not stall fast JSONL adapters.
			workers := 1
			if len(targets) > 1 && len(cfg.ScanRoots.Global) == 0 {
				workers = min(4, max(1, runtime.GOMAXPROCS(0)))
				if workers > len(targets) {
					workers = len(targets)
				}
			}
			if workers <= 1 {
				for _, a := range targets {
					if ctx.Err() != nil {
						break
					}
					roots := cfg.ScanRoots.RootsFor(a.Name())
					// Overrides can share a file. A legacy path-only cursor cannot identify its reader.
					checkpoint := st.BeginCollection(a.Name(), scanScope(cfg.ScanRoots, a.Name()))
					recs, diagnostics, err := adapters.CollectWithDiagnostics(ctx, a, roots, checkpoint)
					if err != nil {
						if ctx.Err() == nil {
							diagnostics.ReadErrors++
							monitor.scanned(a.Name(), diagnostics, false)
						}
						log.Printf("adapter %s collect error: %v", a.Name(), err)
						continue
					}
					enqueueCollected(ctx, st, checkpoint, cfg.HubURL != "", runFlush, triggerFlush, recs)
					if ctx.Err() == nil {
						monitor.scanned(a.Name(), diagnostics, len(recs) > 0)
					}
				}
			} else {
				type collectOutcome struct {
					adapter     adapters.AgentAdapter
					checkpoint  *store.Checkpoint
					recs        []protocol.UsageRecordDTO
					diagnostics adapters.ScanDiagnostics
					err         error
				}
				outcomes := make([]collectOutcome, len(targets))
				jobs := make(chan int, len(targets))
				for i := range targets {
					jobs <- i
				}
				close(jobs)

				var cwg sync.WaitGroup
				cwg.Add(workers)
				for w := 0; w < workers; w++ {
					go func() {
						defer cwg.Done()
						for idx := range jobs {
							if ctx.Err() != nil {
								return
							}
							a := targets[idx]
							roots := cfg.ScanRoots.RootsFor(a.Name())
							checkpoint := st.BeginCollection(a.Name(), scanScope(cfg.ScanRoots, a.Name()))
							recs, diagnostics, err := adapters.CollectWithDiagnostics(ctx, a, roots, checkpoint)
							outcomes[idx] = collectOutcome{
								adapter:     a,
								checkpoint:  checkpoint,
								recs:        recs,
								diagnostics: diagnostics,
								err:         err,
							}
						}
					}()
				}
				cwg.Wait()

				for _, res := range outcomes {
					if res.adapter == nil {
						continue
					}
					if res.err != nil {
						if ctx.Err() == nil {
							res.diagnostics.ReadErrors++
							monitor.scanned(res.adapter.Name(), res.diagnostics, false)
						}
						log.Printf("adapter %s collect error: %v", res.adapter.Name(), res.err)
						continue
					}
					enqueueCollected(ctx, st, res.checkpoint, cfg.HubURL != "", runFlush, triggerFlush, res.recs)
					if ctx.Err() == nil {
						monitor.scanned(res.adapter.Name(), res.diagnostics, len(res.recs) > 0)
					}
				}
			}
			if st.Dirty() {
				if err := st.Save(); err != nil {
					log.Printf("state save error: %v", err)
				}
			}
		}

		for {
			select {
			case <-ctx.Done():
				return
			case <-pruneCh:
				if pruned := st.PruneMissingOffsets(); pruned > 0 {
					log.Printf("pruned %d missing file offsets", pruned)
				}
			case <-scanSignal:
				pendingMu.Lock()
				full := pendingFull
				pendingFull = false
				var paths []string
				if len(pendingPaths) > 0 {
					paths = make([]string, 0, len(pendingPaths))
					for p := range pendingPaths {
						paths = append(paths, p)
					}
					clear(pendingPaths)
				}
				pendingMu.Unlock()

				if full || len(paths) > 0 {
					runCollect(full, paths)
				}
			}
		}
	}()

	// Uploader worker: drains flush signals and uploads queued records to Hub.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-ctx.Done():
				return
			case <-flushCh:
				runFlush(ctx)
				if st.Dirty() {
					if err := st.Save(); err != nil {
						log.Printf("state save error: %v", err)
					}
				}
			}
		}
	}()

	// Heartbeat & tool-detection refresh worker.
	var cachedActiveTools []string
	var lastDetectAt time.Time
	var updating atomic.Bool
	var fatalErrMu sync.Mutex
	var fatalErr error
	setFatalErr := func(err error) {
		fatalErrMu.Lock()
		if fatalErr == nil {
			fatalErr = err
		}
		fatalErrMu.Unlock()
	}
	getFatalErr := func() error {
		fatalErrMu.Lock()
		defer fatalErrMu.Unlock()
		return fatalErr
	}

	buildHeartbeatReq := func(offline bool, tools []string) protocol.HeartbeatRequest {
		return protocol.HeartbeatRequest{
			DeviceID:      st.DeviceID(),
			DeviceName:    cfg.DeviceName,
			OS:            runtime.GOOS,
			Arch:          runtime.GOARCH,
			AgentVersion:  version,
			ActiveTools:   tools,
			Offline:       offline,
			Timestamp:     time.Now().UTC(),
			DeployMode:    deployMode,
			CanSelfUpdate: &canSelfUpdate,

			CollectionHealth: monitor.snapshot(st.QueueLen()),
		}
	}

	reportUpdateStatus := func(tools []string, status, errMsg, targetVer string) {
		if cfg.HubURL == "" {
			return
		}
		req := buildHeartbeatReq(false, tools)
		req.UpdateStatus = status
		req.UpdateError = errMsg
		req.UpdateTargetVersion = targetVer
		rCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := cli.Heartbeat(rCtx, req); err != nil {
			log.Printf("report update status (%s) failed: %v", status, err)
		}
	}

	type pendingSelfUpdate struct {
		cmd    protocol.AgentUpdateCommand
		tools  []string
		staged *updater.StagedUpdate
	}
	var updateWg sync.WaitGroup
	applyUpdateCh := make(chan pendingSelfUpdate, 1)

	startSelfUpdate := func(cmd protocol.AgentUpdateCommand, tools []string) {
		defer updateWg.Done()
		handedOff := false
		defer func() {
			if !handedOff {
				updating.Store(false)
			}
		}()

		fail := func(err error) {
			log.Printf("self-update to %s failed: %v", cmd.TargetVersion, err)
			reportUpdateStatus(tools, protocol.UpdateStatusFailed, err.Error(), cmd.TargetVersion)
		}

		if deployMode == protocol.DeployModeDocker {
			reportUpdateStatus(tools, protocol.UpdateStatusApplying, "", cmd.TargetVersion)
			if err := updater.TriggerWebhookUpdate(ctx, version, cmd.TargetVersion); err != nil {
				if ctx.Err() != nil {
					return
				}
				fail(err)
				return
			}
			log.Printf("triggered docker updater webhook for version %s; waiting for container recreation", cmd.TargetVersion)
			timer := time.NewTimer(dockerRecreateWaitTimeout)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				fail(errors.New("container was not recreated after webhook"))
				return
			}
		}

		reportUpdateStatus(tools, protocol.UpdateStatusDownloading, "", cmd.TargetVersion)

		u := updater.New(cli.BaseURL())
		staged, err := u.Prepare(ctx, cmd)
		if err != nil {
			fail(err)
			return
		}

		reportUpdateStatus(tools, protocol.UpdateStatusApplying, "", cmd.TargetVersion)

		select {
		case applyUpdateCh <- pendingSelfUpdate{cmd: cmd, tools: tools, staged: staged}:
			handedOff = true
		case <-ctx.Done():
			staged.Cleanup()
		}
	}

	sendHeartbeat := func() {
		if lastDetectAt.IsZero() || time.Since(lastDetectAt) >= 5*time.Minute {
			results, active := detectActiveTools(cfg, adapterList)
			monitor.detected(results, cfg.ScanRoots)
			cachedActiveTools = active
			lastDetectAt = time.Now()
			if dw != nil {
				dw.refresh(results)
			}
		}
		if cfg.HubURL == "" {
			return
		}
		hbCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		resp, err := cli.Heartbeat(hbCtx, buildHeartbeatReq(false, cachedActiveTools))
		if err != nil {
			log.Printf("heartbeat failed: %v", err)
			return
		}
		if resp != nil && resp.DeviceID != "" {
			if err := confirmHubDevice(st, cli.BaseURL(), targetHash, resp); err != nil {
				log.Printf("device binding failed, stopping agent: %v", err)
				setFatalErr(err)
				stop()
				return
			}
		}
		if resp != nil && resp.UpdateCommand != nil {
			cmd := *resp.UpdateCommand
			if canSelfUpdate &&
				(deployMode == protocol.DeployModeBinary || deployMode == protocol.DeployModeDocker) &&
				protocol.IsNewerVersion(cmd.TargetVersion, version) &&
				updating.CompareAndSwap(false, true) {
				toolsSnapshot := append([]string(nil), cachedActiveTools...)
				updateWg.Add(1)
				go startSelfUpdate(cmd, toolsSnapshot)
			}
		}
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-ctx.Done():
				return
			case <-hbCh:
				sendHeartbeat()
			}
		}
	}()

	// Optional passive HTTP receiver: enqueue and signal non-blocking flush immediately.
	if cfg.Receiver.Listen != "" {
		recv := receiver.NewPersistent(cfg.Receiver.Listen, st, triggerFlush)
		if cfg.Receiver.Token != "" {
			recv.SetAuthToken(cfg.Receiver.Token)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			log.Printf("passive receiver listening on %s", cfg.Receiver.Listen)
			if err := recv.Start(ctx); err != nil {
				log.Printf("receiver stopped: %v", err)
			}
		}()
	}

	// Perform initial detection/watch setup before entering the event loop.
	if dw != nil {
		results, active := detectActiveTools(cfg, adapterList)
		monitor.detected(results, cfg.ScanRoots)
		cachedActiveTools = active
		lastDetectAt = time.Now()
		dw.refresh(results)
	}

	log.Printf("tokenpulse-agent %s started (device=%s interval=%s)", version, cfg.DeviceName, cfg.Interval)
	periodic := func() {
		triggerHeartbeat()
		scheduleScan(true, nil)
		if cfg.HubURL != "" && st.QueueLen() > 0 {
			triggerFlush()
		}
	}
	periodic()

	ticker := time.NewTicker(cfg.Interval)
	defer ticker.Stop()

	pruneTicker := time.NewTicker(1 * time.Hour)
	defer pruneTicker.Stop()

	const (
		watchDebounceDelay = 2 * time.Second
		watchMaxWaitDelay  = 10 * time.Second
		shutdownWaitLimit  = 5 * time.Second
	)

	var debounceTimer *time.Timer
	var debounceCh <-chan time.Time
	var maxWaitTimer *time.Timer
	var maxWaitCh <-chan time.Time
	debouncedPaths := make(map[string]struct{})

	stopDebounceTimers := func() {
		if debounceTimer != nil {
			debounceTimer.Stop()
			debounceTimer = nil
		}
		debounceCh = nil
		if maxWaitTimer != nil {
			maxWaitTimer.Stop()
			maxWaitTimer = nil
		}
		maxWaitCh = nil
	}

	flushDebounced := func() {
		stopDebounceTimers()
		if len(debouncedPaths) > 0 {
			paths := make([]string, 0, len(debouncedPaths))
			for p := range debouncedPaths {
				paths = append(paths, p)
			}
			clear(debouncedPaths)
			scheduleScan(false, paths)
		}
	}

	for {
		var watchEvents <-chan fsnotify.Event
		var watchErrors <-chan error
		if dw != nil && dw.watcher != nil {
			watchEvents = dw.watcher.Events
			watchErrors = dw.watcher.Errors
		}

		select {
		case upd := <-applyUpdateCh:
			if err := st.Save(); err != nil {
				upd.staged.Cleanup()
				log.Printf("self-update to %s aborted before stop: save state failed: %v", upd.cmd.TargetVersion, err)
				reportUpdateStatus(upd.tools, protocol.UpdateStatusFailed, fmt.Sprintf("save state before update: %v", err), upd.cmd.TargetVersion)
				continue
			}
			stopDebounceTimers()
			if dw != nil {
				_ = dw.close()
			}
			stop()
			if !waitGroupWithTimeout(&wg, shutdownWaitLimit) {
				log.Printf("timed out waiting for workers before self-update to %s", upd.cmd.TargetVersion)
			}
			if !waitGroupWithTimeout(&updateWg, shutdownWaitLimit) {
				log.Printf("timed out waiting for update workers before self-update to %s", upd.cmd.TargetVersion)
			}
			if err := st.Save(); err != nil {
				upd.staged.Cleanup()
				log.Printf("self-update to %s failed: final state save error: %v", upd.cmd.TargetVersion, err)
				reportUpdateStatus(upd.tools, protocol.UpdateStatusFailed, fmt.Sprintf("save state before update: %v", err), upd.cmd.TargetVersion)
				return err
			}
			releaseLock()
			res, err := upd.staged.ApplyAndRestart()
			if err != nil {
				upd.staged.Cleanup()
				log.Printf("self-update to %s failed: %v", upd.cmd.TargetVersion, err)
				reportUpdateStatus(upd.tools, protocol.UpdateStatusFailed, err.Error(), upd.cmd.TargetVersion)
				return err
			}
			if res.RestartViaExit {
				log.Printf("self-update to %s applied, exiting for service restart", upd.cmd.TargetVersion)
			}
			return nil
		case <-ctx.Done():
			stopDebounceTimers()
			if !waitGroupWithTimeout(&wg, shutdownWaitLimit) {
				log.Printf("timed out waiting for workers during shutdown")
			}
			if !waitGroupWithTimeout(&updateWg, shutdownWaitLimit) {
				log.Printf("timed out waiting for update workers during shutdown")
			}
			runErr := getFatalErr()
			if cfg.HubURL != "" && runErr == nil {
				offCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				_, _ = cli.Heartbeat(offCtx, buildHeartbeatReq(true, cachedActiveTools))
				cancel()
			}
			if err := st.Save(); err != nil {
				log.Printf("final state save error: %v", err)
			}
			log.Printf("tokenpulse-agent shutting down")
			return runErr
		case <-ticker.C:
			periodic()
		case <-pruneTicker.C:
			triggerPrune()
		case ev, ok := <-watchEvents:
			if !ok {
				if dw != nil {
					_ = dw.close()
				}
				continue
			}
			if ev.Has(fsnotify.Remove|fsnotify.Rename) && dw != nil {
				dw.removePath(ev.Name)
			}
			if !ev.Has(fsnotify.Write | fsnotify.Create | fsnotify.Rename) {
				continue
			}
			if ev.Has(fsnotify.Create) && dw != nil {
				if info, statErr := os.Stat(ev.Name); statErr == nil && info.IsDir() {
					dw.watchTree(ev.Name)
				}
			}
			debouncedPaths[ev.Name] = struct{}{}
			if debounceTimer == nil {
				debounceTimer = time.NewTimer(watchDebounceDelay)
				debounceCh = debounceTimer.C
				maxWaitTimer = time.NewTimer(watchMaxWaitDelay)
				maxWaitCh = maxWaitTimer.C
			} else {
				debounceTimer.Reset(watchDebounceDelay)
			}
		case err, ok := <-watchErrors:
			if !ok {
				if dw != nil {
					_ = dw.close()
				}
				continue
			}
			if err != nil {
				log.Printf("fsnotify error: %v", err)
			}
		case <-debounceCh:
			flushDebounced()
		case <-maxWaitCh:
			flushDebounced()
		}
	}
}

func enqueueCollected(
	ctx context.Context,
	st *store.Store,
	checkpoint *store.Checkpoint,
	hubConfigured bool,
	flushFn func(context.Context),
	triggerFlush func(),
	recs []protocol.UsageRecordDTO,
) {
	if len(recs) == 0 {
		checkpoint.Commit(nil)
		return
	}
	maxQ := st.MaxQueueSize()
	if maxQ <= 0 {
		maxQ = store.DefaultMaxQueueSize
	}
	if st.QueueLen()+len(recs) <= maxQ {
		checkpoint.Commit(recs)
		if triggerFlush != nil {
			triggerFlush()
		}
		return
	}

	chunkSize := maxQ / 2
	if chunkSize < 1 {
		chunkSize = 1
	}
	if chunkSize > 2000 {
		chunkSize = 2000
	}

	hubReachable := hubConfigured && flushFn != nil
	for start := 0; start < len(recs); start += chunkSize {
		if ctx.Err() != nil {
			checkpoint.Commit(recs[start:])
			break
		}
		end := start + chunkSize
		if end > len(recs) {
			end = len(recs)
		}
		chunk := recs[start:end]

		if hubReachable && st.QueueLen()+len(chunk) > maxQ {
			before := st.QueueLen()
			flushFn(ctx)
			if st.QueueLen() >= before {
				hubReachable = false
			}
		}
		if !hubReachable {
			checkpoint.Commit(recs[start:])
			break
		}
		if end == len(recs) {
			checkpoint.Commit(chunk)
			break
		}

		st.Enqueue(chunk)
		if st.QueueLen() >= maxQ-chunkSize {
			before := st.QueueLen()
			flushFn(ctx)
			if st.QueueLen() >= before {
				hubReachable = false
			}
		}
	}
	if triggerFlush != nil {
		triggerFlush()
	}
}

func flushQueue(ctx context.Context, cli *client.Client, st *store.Store, monitor *collectionMonitor) {
	const batchLimit = 500
	limit := batchLimit
	for {
		if ctx.Err() != nil {
			return
		}
		batch, token := st.PeekBatchWithToken(limit)
		if len(batch) == 0 {
			return
		}
		resp, err := cli.Ingest(ctx, st.DeviceID(), batch)
		if err != nil {
			var statusErr *client.HTTPStatusError
			if errors.As(err, &statusErr) {
				switch statusErr.StatusCode {
				case http.StatusUnauthorized, http.StatusForbidden:
					monitor.uploaded(false)
					log.Printf("ingest unauthorized (%d), keeping queue intact (queued=%d): %v",
						statusErr.StatusCode, st.QueueLen(), err)
					return
				case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
					if len(batch) > 1 {
						limit = len(batch) / 2
						log.Printf("ingest batch rejected (%d records, status=%d), splitting batch to %d: %v",
							len(batch), statusErr.StatusCode, limit, err)
						continue
					}
					log.Printf("dropping non-retryable poison-pill record (status=%d): %v",
						statusErr.StatusCode, err)
					monitor.uploaded(false)
					st.AckBatchToken(token, len(batch))
					limit = batchLimit
					continue
				}
			}
			if ctx.Err() == nil {
				monitor.uploaded(false)
			}
			log.Printf("ingest batch failed (queued=%d): %v", st.QueueLen(), err)
			return
		}
		monitor.uploaded(resp.Accepted > 0 || resp.Duplicates > 0)
		if resp.Rejected > 0 {
			sample := strings.Join(resp.Errors, "; ")
			if len(resp.Errors) > 3 {
				sample = strings.Join(resp.Errors[:3], "; ") + fmt.Sprintf(" (+%d more)", len(resp.Errors)-3)
			}
			log.Printf("ingest batch partially rejected: accepted=%d duplicates=%d rejected=%d errors=[%s]",
				resp.Accepted, resp.Duplicates, resp.Rejected, sample)
		}
		st.AckBatchToken(token, len(batch))
		if resp.Accepted > 0 {
			st.RecordSent(resp.Accepted)
		}
		limit = batchLimit
	}
}

const maxWatchedDirs = 2048

var skipWatchDirs = map[string]struct{}{
	".git":         {},
	"node_modules": {},
	"__pycache__":  {},
	".cache":       {},
}

type dirWatcher struct {
	mu           sync.Mutex
	watcher      *fsnotify.Watcher
	watched      map[string]struct{}
	toolRoots    map[string][]string
	cap          int
	capWarned    bool
	addErrWarned bool
}

func newDirWatcher(cap int) (*dirWatcher, error) {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	return &dirWatcher{
		watcher:   w,
		watched:   make(map[string]struct{}),
		toolRoots: make(map[string][]string),
		cap:       cap,
	}, nil
}

func (dw *dirWatcher) close() error {
	dw.mu.Lock()
	defer dw.mu.Unlock()
	if dw.watcher == nil {
		return nil
	}
	err := dw.watcher.Close()
	dw.watcher = nil
	return err
}

func (dw *dirWatcher) removePath(path string) {
	cleanPath := filepath.Clean(path)
	prefix := cleanPath + string(filepath.Separator)
	dw.mu.Lock()
	defer dw.mu.Unlock()
	if dw.watcher == nil {
		return
	}
	if _, exact := dw.watched[cleanPath]; exact {
		_ = dw.watcher.Remove(cleanPath)
		delete(dw.watched, cleanPath)
	}
	for p := range dw.watched {
		if strings.HasPrefix(p, prefix) {
			_ = dw.watcher.Remove(p)
			delete(dw.watched, p)
		}
	}
}

func (dw *dirWatcher) pruneMissing(paths []string) {
	var missing []string
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil || !info.IsDir() {
			missing = append(missing, p)
		}
	}
	if len(missing) == 0 {
		return
	}
	dw.mu.Lock()
	defer dw.mu.Unlock()
	if dw.watcher == nil {
		return
	}
	for _, p := range missing {
		if _, ok := dw.watched[p]; ok {
			_ = dw.watcher.Remove(p)
			delete(dw.watched, p)
		}
	}
}

func (dw *dirWatcher) refresh(results []adapters.DetectResult) {
	dw.mu.Lock()
	if dw.watcher == nil {
		dw.mu.Unlock()
		return
	}
	nextRoots := make(map[string][]string, len(results))
	var rootsToWatch []string
	for _, res := range results {
		if len(res.Paths) == 0 {
			continue
		}
		cleaned := make([]string, 0, len(res.Paths))
		for _, r := range res.Paths {
			c := filepath.Clean(r)
			cleaned = append(cleaned, c)
			rootsToWatch = append(rootsToWatch, c)
		}
		nextRoots[res.Tool] = cleaned
	}
	dw.toolRoots = nextRoots
	watchedSnapshot := make([]string, 0, len(dw.watched))
	for p := range dw.watched {
		watchedSnapshot = append(watchedSnapshot, p)
	}
	dw.mu.Unlock()

	dw.pruneMissing(watchedSnapshot)

	for _, root := range rootsToWatch {
		dw.watchTree(root)
	}
}

func (dw *dirWatcher) addDir(dir string) bool {
	cleanPath := filepath.Clean(dir)
	dw.mu.Lock()
	defer dw.mu.Unlock()
	if dw.watcher == nil {
		return false
	}
	if _, ok := dw.watched[cleanPath]; ok {
		return true
	}
	if len(dw.watched) >= dw.cap {
		if !dw.capWarned {
			dw.capWarned = true
			log.Printf("fsnotify watch cap reached (%d dirs); remaining directories will rely on periodic polling", dw.cap)
		}
		return false
	}
	if addErr := dw.watcher.Add(cleanPath); addErr != nil {
		if !dw.addErrWarned {
			dw.addErrWarned = true
			log.Printf("fsnotify watch add failed for %s (further add errors suppressed; polling remains active): %v", cleanPath, addErr)
		}
		return true
	}
	dw.watched[cleanPath] = struct{}{}
	return true
}

func (dw *dirWatcher) watchTree(root string) {
	cleanRoot := filepath.Clean(root)
	if info, err := os.Stat(cleanRoot); err == nil && !info.IsDir() {
		// File-level roots (e.g. Cursor state.vscdb, Alma chat_threads.db): watch the parent directory only.
		parent := filepath.Dir(cleanRoot)
		if parent != "" && parent != cleanRoot {
			dw.addDir(parent)
		}
		return
	}
	_ = filepath.WalkDir(cleanRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		if _, skip := skipWatchDirs[d.Name()]; skip {
			return filepath.SkipDir
		}
		if !dw.addDir(path) {
			return filepath.SkipAll
		}
		return nil
	})
}

func (dw *dirWatcher) matchingAdapters(paths []string, all []adapters.AgentAdapter) []adapters.AgentAdapter {
	if len(paths) == 0 {
		return all
	}
	cleanedPaths := make([]string, 0, len(paths))
	for _, p := range paths {
		if p != "" {
			cleanedPaths = append(cleanedPaths, filepath.Clean(p))
		}
	}
	if len(cleanedPaths) == 0 {
		return all
	}

	dw.mu.Lock()
	defer dw.mu.Unlock()

	var matched []adapters.AgentAdapter
	for _, a := range all {
		roots := dw.toolRoots[a.Name()]
		if len(roots) == 0 {
			continue
		}
		found := false
		for _, p := range cleanedPaths {
			for _, root := range roots {
				if isCleanPathUnder(p, root) || isCleanSQLiteSidecarOf(p, root) {
					found = true
					break
				}
			}
			if found {
				break
			}
		}
		if found {
			matched = append(matched, a)
		}
	}
	return matched
}

func isCleanPathUnder(cleanPath, cleanRoot string) bool {
	if cleanPath == cleanRoot {
		return true
	}
	if len(cleanPath) <= len(cleanRoot) {
		return false
	}
	if cleanRoot == string(filepath.Separator) {
		return strings.HasPrefix(cleanPath, cleanRoot)
	}
	return strings.HasPrefix(cleanPath, cleanRoot) && cleanPath[len(cleanRoot)] == filepath.Separator
}

func isCleanSQLiteSidecarOf(cleanPath, cleanRoot string) bool {
	if cleanPath == cleanRoot+"-wal" || cleanPath == cleanRoot+"-journal" || cleanPath == cleanRoot+"-shm" {
		return true
	}
	return false
}

func isSQLiteSidecarOf(path, root string) bool {
	cleanPath := filepath.Clean(path)
	cleanRoot := filepath.Clean(root)
	return cleanPath == cleanRoot+"-wal" ||
		cleanPath == cleanRoot+"-journal" ||
		cleanPath == cleanRoot+"-shm"
}

func isPathUnder(path, root string) bool {
	cleanPath := filepath.Clean(path)
	cleanRoot := filepath.Clean(root)
	if cleanPath == cleanRoot {
		return true
	}
	rel, err := filepath.Rel(cleanRoot, cleanPath)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
