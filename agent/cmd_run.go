package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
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
	"github.com/TJRedwolf/tokenpulse/agent/updater"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/fsnotify/fsnotify"
)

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
			clear(pendingPaths)
		} else if !pendingFull {
			for _, p := range paths {
				if addWatchPath(pendingPaths, p) {
					pendingFull = true
					break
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
	rc := newRuntimeCoordinator(cfg, st, cli, targetHash, deployMode, canSelfUpdate, adapterList, monitor, dw, stop)

	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-ctx.Done():
				return
			case <-hbCh:
				rc.sendHeartbeat(ctx)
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
		rc.refreshDetectedTools()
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

	const shutdownWaitLimit = 5 * time.Second
	var timers watchTimers
	defer timers.stop()
	debouncedPaths := make(map[string]struct{})
	debouncedOverflow := false

	flushDebounced := func() {
		timers.stop()
		if debouncedOverflow {
			debouncedOverflow = false
			clear(debouncedPaths)
			scheduleScan(true, nil)
			return
		}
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
		watchEvents, watchErrors := dw.channels()

		select {
		case upd := <-rc.applyUpdateCh:
			done, err := rc.applyStagedUpdate(upd, timers.stop, releaseLock, &wg, shutdownWaitLimit)
			if done {
				return err
			}
		case <-ctx.Done():
			return rc.shutdown(&wg, timers.stop, shutdownWaitLimit)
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
				if info, statErr := os.Lstat(ev.Name); statErr == nil && info.IsDir() {
					dw.watchTree(ev.Name)
				}
			}
			if !debouncedOverflow {
				debouncedOverflow = addWatchPath(debouncedPaths, ev.Name)
			}
			timers.reset()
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
		case <-timers.debounceCh:
			flushDebounced()
		case <-timers.maxWaitCh:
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
	flushBatches(ctx, st, cli.Ingest, monitor.uploaded)
}

type uploadQueue interface {
	DeviceID() string
	QueueLen() int
	PeekBatchWithToken(int) ([]protocol.UsageRecordDTO, uint64)
	AckBatchToken(uint64, int)
	RecordSent(int)
}

func flushBatches(
	ctx context.Context,
	st uploadQueue,
	ingest func(context.Context, string, []protocol.UsageRecordDTO) (*protocol.IngestBatchResponse, error),
	uploaded func(bool),
) {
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
		resp, err := ingest(ctx, st.DeviceID(), batch)
		if err != nil {
			// A canceled request must not turn a status error into a permanent drop.
			if ctx.Err() != nil {
				return
			}
			var statusErr *client.HTTPStatusError
			if errors.As(err, &statusErr) {
				switch statusErr.StatusCode {
				case http.StatusUnauthorized, http.StatusForbidden:
					uploaded(false)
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
					uploaded(false)
					st.AckBatchToken(token, len(batch))
					limit = batchLimit
					continue
				}
			}
			uploaded(false)
			log.Printf("ingest batch failed (queued=%d): %v", st.QueueLen(), err)
			return
		}
		confirmed := resp.Accepted > 0 || resp.Duplicates > 0
		if !confirmed && ctx.Err() != nil {
			return
		}
		uploaded(confirmed)
		if resp.Rejected > 0 {
			sample := strings.Join(resp.Errors[:min(3, len(resp.Errors))], "; ")
			if len(resp.Errors) > 3 {
				sample += fmt.Sprintf(" (+%d more)", len(resp.Errors)-3)
			}
			log.Printf("ingest batch response: accepted=%d duplicates=%d rejected=%d errors=[%s]",
				resp.Accepted, resp.Duplicates, resp.Rejected, sample)
		}
		st.AckBatchToken(token, len(batch))
		if resp.Accepted > 0 {
			st.RecordSent(resp.Accepted)
		}
		limit = batchLimit
	}
}
