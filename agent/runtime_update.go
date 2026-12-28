package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/TJRedwolf/tokenpulse/agent/adapters"
	"github.com/TJRedwolf/tokenpulse/agent/client"
	"github.com/TJRedwolf/tokenpulse/agent/config"
	"github.com/TJRedwolf/tokenpulse/agent/store"
	"github.com/TJRedwolf/tokenpulse/agent/updater"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

const dockerRecreateWaitTimeout = 5 * time.Minute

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

type pendingSelfUpdate struct {
	cmd    protocol.AgentUpdateCommand
	tools  []string
	staged *updater.StagedUpdate
}

type runtimeCoordinator struct {
	cfg           *config.Config
	st            *store.Store
	cli           *client.Client
	targetHash    string
	deployMode    string
	canSelfUpdate bool
	adapterList   []adapters.AgentAdapter
	monitor       *collectionMonitor
	dw            *dirWatcher
	stop          context.CancelFunc

	cachedActiveTools atomic.Pointer[[]string]
	lastDetectAt      time.Time
	updating          atomic.Bool

	fatalErrMu sync.Mutex
	fatalErr   error

	updateWg      sync.WaitGroup
	applyUpdateCh chan pendingSelfUpdate
}

func newRuntimeCoordinator(
	cfg *config.Config,
	st *store.Store,
	cli *client.Client,
	targetHash string,
	deployMode string,
	canSelfUpdate bool,
	adapterList []adapters.AgentAdapter,
	monitor *collectionMonitor,
	dw *dirWatcher,
	stop context.CancelFunc,
) *runtimeCoordinator {
	return &runtimeCoordinator{
		cfg:           cfg,
		st:            st,
		cli:           cli,
		targetHash:    targetHash,
		deployMode:    deployMode,
		canSelfUpdate: canSelfUpdate,
		adapterList:   adapterList,
		monitor:       monitor,
		dw:            dw,
		stop:          stop,
		applyUpdateCh: make(chan pendingSelfUpdate, 1),
	}
}

func (rc *runtimeCoordinator) setFatalErr(err error) {
	rc.fatalErrMu.Lock()
	if rc.fatalErr == nil {
		rc.fatalErr = err
	}
	rc.fatalErrMu.Unlock()
}

func (rc *runtimeCoordinator) getFatalErr() error {
	rc.fatalErrMu.Lock()
	defer rc.fatalErrMu.Unlock()
	return rc.fatalErr
}

func (rc *runtimeCoordinator) setCachedActiveTools(tools []string) {
	cp := append([]string(nil), tools...)
	rc.cachedActiveTools.Store(&cp)
}

func (rc *runtimeCoordinator) getCachedActiveTools() []string {
	p := rc.cachedActiveTools.Load()
	if p == nil || len(*p) == 0 {
		return nil
	}
	return append([]string(nil), (*p)...)
}

func (rc *runtimeCoordinator) updaterHTTPOptions() updater.HTTPOptions {
	if rc.cfg == nil {
		return updater.HTTPOptions{}
	}
	return updater.HTTPOptions{
		TLSCAFile: rc.cfg.TLSCAFile,
		ProxyURL:  rc.cfg.ProxyURL,
	}
}

func (rc *runtimeCoordinator) refreshDetectedTools() {
	results, active := detectActiveTools(rc.cfg, rc.adapterList)
	rc.monitor.detected(results, rc.cfg.ScanRoots)
	rc.setCachedActiveTools(active)
	rc.lastDetectAt = time.Now()
	if rc.dw != nil {
		rc.dw.refresh(results)
	}
}

func (rc *runtimeCoordinator) buildHeartbeatReq(offline bool, tools []string) protocol.HeartbeatRequest {
	canSelfUpdate := rc.canSelfUpdate
	return protocol.HeartbeatRequest{
		DeviceID:      rc.st.DeviceID(),
		DeviceName:    rc.cfg.DeviceName,
		OS:            runtime.GOOS,
		OSDistro:      detectOSDistro(rc.deployMode),
		Arch:          runtime.GOARCH,
		AgentVersion:  version,
		ActiveTools:   tools,
		Offline:       offline,
		Timestamp:     time.Now().UTC(),
		DeployMode:    rc.deployMode,
		CanSelfUpdate: &canSelfUpdate,

		CollectionHealth: rc.monitor.snapshot(rc.st.QueueLen()),
	}
}

func (rc *runtimeCoordinator) reportUpdateStatus(tools []string, status, errMsg, targetVer string) {
	if rc.cfg.HubURL == "" {
		return
	}
	if errMsg != "" {
		errMsg = updater.SanitizeError(errors.New(errMsg))
	}
	req := rc.buildHeartbeatReq(false, tools)
	req.UpdateStatus = status
	req.UpdateError = errMsg
	req.UpdateTargetVersion = targetVer
	rCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := rc.cli.Heartbeat(rCtx, req); err != nil {
		log.Printf("report update status (%s) failed: %v", status, err)
	}
}

func (rc *runtimeCoordinator) startSelfUpdate(ctx context.Context, cmd protocol.AgentUpdateCommand, tools []string) {
	defer rc.updateWg.Done()
	handedOff := false
	defer func() {
		if !handedOff {
			rc.updating.Store(false)
		}
	}()

	fail := func(err error) {
		log.Printf("self-update to %s failed: %v", cmd.TargetVersion, err)
		rc.reportUpdateStatus(tools, protocol.UpdateStatusFailed, updater.SanitizeError(err), cmd.TargetVersion)
	}

	if rc.deployMode == protocol.DeployModeDocker {
		rc.reportUpdateStatus(tools, protocol.UpdateStatusApplying, "", cmd.TargetVersion)
		if err := updater.TriggerWebhookUpdateWithOptions(ctx, rc.updaterHTTPOptions(), version, cmd.TargetVersion); err != nil {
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

	rc.reportUpdateStatus(tools, protocol.UpdateStatusDownloading, "", cmd.TargetVersion)

	u, err := updater.NewWithOptions(rc.cli.BaseURL(), rc.updaterHTTPOptions())
	if err != nil {
		fail(err)
		return
	}
	staged, err := u.Prepare(ctx, cmd)
	if err != nil {
		fail(err)
		return
	}

	rc.reportUpdateStatus(tools, protocol.UpdateStatusApplying, "", cmd.TargetVersion)

	select {
	case rc.applyUpdateCh <- pendingSelfUpdate{cmd: cmd, tools: tools, staged: staged}:
		handedOff = true
	case <-ctx.Done():
		staged.Cleanup()
	}
}

func (rc *runtimeCoordinator) sendHeartbeat(ctx context.Context) {
	if rc.lastDetectAt.IsZero() || time.Since(rc.lastDetectAt) >= 5*time.Minute {
		rc.refreshDetectedTools()
	}
	if rc.cfg.HubURL == "" {
		return
	}
	hbCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	activeTools := rc.getCachedActiveTools()
	resp, err := rc.cli.Heartbeat(hbCtx, rc.buildHeartbeatReq(false, activeTools))
	if err != nil {
		log.Printf("heartbeat failed: %v", err)
		return
	}
	if resp != nil && resp.DeviceID != "" {
		if err := confirmHubDevice(rc.st, rc.cli.BaseURL(), rc.targetHash, resp); err != nil {
			log.Printf("device binding failed, stopping agent: %v", err)
			rc.setFatalErr(err)
			rc.stop()
			return
		}
	}
	if resp != nil && resp.UpdateCommand != nil {
		cmd := *resp.UpdateCommand
		if rc.canSelfUpdate &&
			(rc.deployMode == protocol.DeployModeBinary || rc.deployMode == protocol.DeployModeDocker) &&
			protocol.IsNewerVersion(cmd.TargetVersion, version) &&
			rc.updating.CompareAndSwap(false, true) {
			toolsSnapshot := append([]string(nil), activeTools...)
			rc.updateWg.Add(1)
			go rc.startSelfUpdate(ctx, cmd, toolsSnapshot)
		}
	}
}

func (rc *runtimeCoordinator) applyStagedUpdate(
	upd pendingSelfUpdate,
	stopDebounceTimers func(),
	releaseLock func(),
	wg *sync.WaitGroup,
	shutdownWaitLimit time.Duration,
) (bool, error) {
	if err := rc.st.Save(); err != nil {
		upd.staged.Cleanup()
		rc.updating.Store(false)
		log.Printf("self-update to %s aborted before stop: save state failed: %v", upd.cmd.TargetVersion, err)
		rc.reportUpdateStatus(upd.tools, protocol.UpdateStatusFailed, updater.SanitizeError(fmt.Errorf("save state before update: %w", err)), upd.cmd.TargetVersion)
		return false, nil
	}
	stopDebounceTimers()
	if rc.dw != nil {
		_ = rc.dw.close()
	}
	rc.stop()
	if !waitGroupWithTimeout(wg, shutdownWaitLimit) {
		log.Printf("timed out waiting for workers before self-update to %s", upd.cmd.TargetVersion)
	}
	if !waitGroupWithTimeout(&rc.updateWg, shutdownWaitLimit) {
		log.Printf("timed out waiting for update workers before self-update to %s", upd.cmd.TargetVersion)
	}
	if err := rc.st.Save(); err != nil {
		upd.staged.Cleanup()
		log.Printf("self-update to %s failed: final state save error: %v", upd.cmd.TargetVersion, err)
		rc.reportUpdateStatus(upd.tools, protocol.UpdateStatusFailed, updater.SanitizeError(fmt.Errorf("save state before update: %w", err)), upd.cmd.TargetVersion)
		return true, err
	}
	releaseLock()
	res, err := upd.staged.ApplyAndRestart()
	if err != nil {
		upd.staged.Cleanup()
		log.Printf("self-update to %s failed: %v", upd.cmd.TargetVersion, err)
		rc.reportUpdateStatus(upd.tools, protocol.UpdateStatusFailed, updater.SanitizeError(err), upd.cmd.TargetVersion)
		return true, err
	}
	if res.RestartViaExit {
		log.Printf("self-update to %s applied, exiting for service restart", upd.cmd.TargetVersion)
	}
	return true, nil
}

func (rc *runtimeCoordinator) shutdown(
	wg *sync.WaitGroup,
	stopDebounceTimers func(),
	shutdownWaitLimit time.Duration,
) error {
	stopDebounceTimers()
	if !waitGroupWithTimeout(wg, shutdownWaitLimit) {
		log.Printf("timed out waiting for workers during shutdown")
	}
	if !waitGroupWithTimeout(&rc.updateWg, shutdownWaitLimit) {
		log.Printf("timed out waiting for update workers during shutdown")
	}
	runErr := rc.getFatalErr()
	if rc.cfg.HubURL != "" && runErr == nil {
		offCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, _ = rc.cli.Heartbeat(offCtx, rc.buildHeartbeatReq(true, rc.getCachedActiveTools()))
		cancel()
	}
	if err := rc.st.Save(); err != nil {
		log.Printf("final state save error: %v", err)
	}
	log.Printf("tokenpulse-agent shutting down")
	return runErr
}
