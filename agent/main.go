package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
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
	if st.Dirty() {
		_ = st.Save()
	}

	_, activeTools := detectActiveTools(cfg, buildAdapters(cfg))

	hubStatus := "unconfigured"
	if cfg.HubURL != "" {
		cli := client.New(cfg.HubURL, cfg.Token)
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
	return runAgent(ctx, args)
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
	if cfg.HubURL != "" && cfg.Token != "" {
		targetHash := protocol.HashOneWay(cfg.HubURL + "|" + cfg.Token)
		if st.BindTarget(targetHash) {
			log.Printf("hub url or device token changed; reset local offsets and queue for fresh backfill")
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
	cli := client.New(cfg.HubURL, cfg.Token)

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
		flushQueue(fctx, cli, st)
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
			for _, a := range targets {
				if ctx.Err() != nil {
					break
				}
				roots := cfg.ScanRoots.RootsFor(a.Name())
				// Overrides can share a file. A legacy path-only cursor cannot identify its reader.
				scope := store.DefaultRoots
				if len(roots) > 0 {
					scope = store.ToolRoots
					if len(cfg.ScanRoots.ByTool[a.Name()]) == 0 && a.Name() != protocol.ToolCustom {
						scope = store.SharedRoots
					}
				}
				checkpoint := st.BeginCollection(a.Name(), scope)
				recs, err := a.Collect(ctx, roots, checkpoint)
				if err != nil {
					log.Printf("adapter %s collect error: %v", a.Name(), err)
					continue
				}
				enqueueCollected(ctx, st, checkpoint, cfg.HubURL != "", runFlush, triggerFlush, recs)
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

	var debounceTimer *time.Timer
	var debounceCh <-chan time.Time
	debouncedPaths := make(map[string]struct{})

	for {
		var watchEvents <-chan fsnotify.Event
		var watchErrors <-chan error
		if dw != nil && dw.watcher != nil {
			watchEvents = dw.watcher.Events
			watchErrors = dw.watcher.Errors
		}

		select {
		case upd := <-applyUpdateCh:
			if debounceTimer != nil {
				debounceTimer.Stop()
			}
			if dw != nil {
				_ = dw.close()
			}
			stop()
			wg.Wait()
			if err := st.Save(); err != nil {
				upd.staged.Cleanup()
				log.Printf("self-update to %s failed: save state before update: %v", upd.cmd.TargetVersion, err)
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
			if debounceTimer != nil {
				debounceTimer.Stop()
			}
			wg.Wait()
			updateWg.Wait()
			if cfg.HubURL != "" {
				offCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				_, _ = cli.Heartbeat(offCtx, buildHeartbeatReq(true, cachedActiveTools))
				cancel()
			}
			if err := st.Save(); err != nil {
				log.Printf("final state save error: %v", err)
			}
			log.Printf("tokenpulse-agent shutting down")
			return nil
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
				debounceTimer = time.NewTimer(2 * time.Second)
				debounceCh = debounceTimer.C
			} else {
				debounceTimer.Reset(2 * time.Second)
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
			debounceCh = nil
			debounceTimer = nil
			if len(debouncedPaths) > 0 {
				paths := make([]string, 0, len(debouncedPaths))
				for p := range debouncedPaths {
					paths = append(paths, p)
				}
				clear(debouncedPaths)
				scheduleScan(false, paths)
			}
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

func flushQueue(ctx context.Context, cli *client.Client, st *store.Store) {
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
					st.AckBatchToken(token, len(batch))
					limit = batchLimit
					continue
				}
			}
			log.Printf("ingest batch failed (queued=%d): %v", st.QueueLen(), err)
			return
		}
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
	mu        sync.Mutex
	watcher   *fsnotify.Watcher
	watched   map[string]struct{}
	toolRoots map[string][]string
	cap       int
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
	dw.mu.Lock()
	defer dw.mu.Unlock()
	if dw.watcher == nil {
		return
	}
	for p := range dw.watched {
		if p == cleanPath || isPathUnder(p, cleanPath) {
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

func (dw *dirWatcher) watchTree(root string) {
	cleanRoot := filepath.Clean(root)
	_ = filepath.WalkDir(cleanRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		if _, skip := skipWatchDirs[d.Name()]; skip {
			return filepath.SkipDir
		}

		dw.mu.Lock()
		defer dw.mu.Unlock()
		if dw.watcher == nil {
			return filepath.SkipAll
		}
		if len(dw.watched) >= dw.cap {
			return filepath.SkipAll
		}
		cleanPath := filepath.Clean(path)
		if _, ok := dw.watched[cleanPath]; !ok {
			if addErr := dw.watcher.Add(cleanPath); addErr == nil {
				dw.watched[cleanPath] = struct{}{}
			}
		}
		return nil
	})
}

func (dw *dirWatcher) matchingAdapters(paths []string, all []adapters.AgentAdapter) []adapters.AgentAdapter {
	if len(paths) == 0 {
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
		for _, p := range paths {
			for _, root := range roots {
				if isPathUnder(p, root) {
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
