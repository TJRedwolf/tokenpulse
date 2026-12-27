package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TJRedwolf/tokenpulse/hub/updates"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/apis"
)

func TestUpdatesEndpointsAndHeartbeatUpdateFlow(t *testing.T) {
	env := newTestEnv(t)

	_, adminTok := env.createUser(t, "admin@example.com", "admin", "core", true)
	_, aliceTok := env.createUser(t, "alice@example.com", "member", "alpha", false)

	// Mock GitHub Releases API for updatesSvc.
	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[
			{"tag_name":"v0.3.0","name":"v0.3.0","body":"release notes","html_url":"https://example.com/v0.3.0","published_at":"2026-04-01T00:00:00Z"}
		]`))
	}))
	defer ghSrv.Close()
	env.updatesSvc.SetAPIBaseURL(ghSrv.URL)
	env.updatesSvc.SetCheckEnabled(true)

	// 1. public-config includes hub_version, versioned_downloads, and no-store caching.
	pubResp := env.doJSON(t, http.MethodGet, "/api/tokenpulse/public-config", "", nil)
	if pubResp.Code != http.StatusOK {
		t.Fatalf("public-config status=%d", pubResp.Code)
	}
	if got := pubResp.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("expected Cache-Control=no-store on public-config, got %q", got)
	}
	var pubCfg map[string]any
	_ = json.Unmarshal(pubResp.Body.Bytes(), &pubCfg)
	if pubCfg["hub_version"] != "0.2.0" {
		t.Fatalf("expected hub_version=0.2.0, got %v", pubCfg["hub_version"])
	}
	if pubCfg["versioned_downloads"] != true {
		t.Fatalf("expected versioned_downloads=true, got %v", pubCfg["versioned_downloads"])
	}

	// 2. Non-admin cannot check or trigger hub/agents updates.
	if rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/updates/check", aliceTok, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin updates/check, got %d", rec.Code)
	}
	if rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/updates/hub", aliceTok, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin updates/hub, got %d", rec.Code)
	}
	if rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/updates/agents", aliceTok, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin updates/agents, got %d", rec.Code)
	}

	// 3. Admin triggers check -> discovers 0.3.0.
	checkResp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/updates/check", adminTok, nil)
	if checkResp.Code != http.StatusOK {
		t.Fatalf("admin updates/check status=%d body=%s", checkResp.Code, checkResp.Body.String())
	}
	var updResp protocol.UpdatesResponse
	_ = json.Unmarshal(checkResp.Body.Bytes(), &updResp)
	if !updResp.Hub.UpdateAvailable || updResp.Hub.LatestVersion != "0.3.0" {
		t.Fatalf("expected LatestVersion=0.3.0 UpdateAvailable=true, got %+v", updResp.Hub)
	}

	// 4. Create binary & docker devices for Alice.
	binCreate := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", aliceTok, protocol.CreateDeviceRequest{Name: "Alice Binary"})
	var binDev protocol.CreateDeviceResponse
	_ = json.Unmarshal(binCreate.Body.Bytes(), &binDev)

	docCreate := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", aliceTok, protocol.CreateDeviceRequest{Name: "Alice Docker"})
	var docDev protocol.CreateDeviceResponse
	_ = json.Unmarshal(docCreate.Body.Bytes(), &docDev)

	canSelfTrue := true
	canSelfFalse := false
	env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", binDev.DeviceToken, protocol.HeartbeatRequest{
		DeviceID:      binDev.DeviceID,
		OS:            "linux",
		Arch:          "amd64",
		AgentVersion:  "0.2.0",
		DeployMode:    protocol.DeployModeBinary,
		CanSelfUpdate: &canSelfTrue,
		Timestamp:     time.Now().UTC(),
	})
	env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", docDev.DeviceToken, protocol.HeartbeatRequest{
		DeviceID:      docDev.DeviceID,
		OS:            "linux",
		Arch:          "amd64",
		AgentVersion:  "0.2.0",
		DeployMode:    protocol.DeployModeDocker,
		CanSelfUpdate: &canSelfFalse,
		Timestamp:     time.Now().UTC(),
	})

	// Docker device update must be rejected with 400.
	if rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices/"+docDev.DeviceID+"/update", aliceTok, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for docker device update, got %d body=%s", rec.Code, rec.Body.String())
	}

	// Admin bulk update targets only online binary device with can_self_update.
	bulkResp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/updates/agents", adminTok, nil)
	if bulkResp.Code != http.StatusOK {
		t.Fatalf("updates/agents status=%d body=%s", bulkResp.Code, bulkResp.Body.String())
	}
	var bulkResult protocol.TriggerUpdateResponse
	_ = json.Unmarshal(bulkResp.Body.Bytes(), &bulkResult)
	if bulkResult.Triggered != 1 || bulkResult.Skipped != 1 || bulkResult.TargetVersion != "0.3.0" {
		t.Fatalf("unexpected bulk update result: %+v", bulkResult)
	}

	// 5. Heartbeat receives UpdateCommand when pending.
	hbCmdResp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", binDev.DeviceToken, protocol.HeartbeatRequest{
		DeviceID:     binDev.DeviceID,
		OS:           "linux",
		Arch:         "amd64",
		AgentVersion: "0.2.0",
		Timestamp:    time.Now().UTC(),
	})
	var hbCmd protocol.HeartbeatResponse
	_ = json.Unmarshal(hbCmdResp.Body.Bytes(), &hbCmd)
	if hbCmd.UpdateCommand == nil || hbCmd.UpdateCommand.TargetVersion != "0.3.0" {
		t.Fatalf("expected UpdateCommand for 0.3.0, got %+v", hbCmd.UpdateCommand)
	}

	// 6. Agent reports downloading -> Hub does not re-issue UpdateCommand.
	hbDlResp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", binDev.DeviceToken, protocol.HeartbeatRequest{
		DeviceID:            binDev.DeviceID,
		AgentVersion:        "0.2.0",
		UpdateStatus:        protocol.UpdateStatusDownloading,
		UpdateTargetVersion: "0.3.0",
		Timestamp:           time.Now().UTC(),
	})
	var hbDl protocol.HeartbeatResponse
	_ = json.Unmarshal(hbDlResp.Body.Bytes(), &hbDl)
	if hbDl.UpdateCommand != nil {
		t.Fatalf("expected nil UpdateCommand while downloading, got %+v", hbDl.UpdateCommand)
	}

	// 7. Agent reports failed -> clears desired_version, preserves update_error.
	env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", binDev.DeviceToken, protocol.HeartbeatRequest{
		DeviceID:            binDev.DeviceID,
		AgentVersion:        "0.2.0",
		UpdateStatus:        protocol.UpdateStatusFailed,
		UpdateError:         "checksum mismatch",
		UpdateTargetVersion: "0.3.0",
		Timestamp:           time.Now().UTC(),
	})

	devsResp := env.doJSON(t, http.MethodGet, "/api/tokenpulse/devices", aliceTok, nil)
	var devs []protocol.DeviceDTO
	_ = json.Unmarshal(devsResp.Body.Bytes(), &devs)
	var binDTO protocol.DeviceDTO
	for _, d := range devs {
		if d.ID == binDev.DeviceID {
			binDTO = d
		}
	}
	if binDTO.UpdateStatus != protocol.UpdateStatusFailed || binDTO.UpdateError != "checksum mismatch" || binDTO.DesiredVersion != "" {
		t.Fatalf("unexpected device DTO after failure: %+v", binDTO)
	}

	// 8. Guest access in public_readonly mode hides operational host/update details.
	t.Setenv("TOKENPULSE_PUBLIC_READONLY", "true")
	env.updatesSvc.SetDeployInfo(protocol.DeployModeDocker, false)
	env.updatesSvc.SetWebhook("https://updater.example.com/hook", "tok")

	guestUpd := env.doJSON(t, http.MethodGet, "/api/tokenpulse/updates", "", nil)
	if guestUpd.Code != http.StatusOK {
		t.Fatalf("guest updates status=%d", guestUpd.Code)
	}
	var guestUpdResp protocol.UpdatesResponse
	_ = json.Unmarshal(guestUpd.Body.Bytes(), &guestUpdResp)
	if guestUpdResp.Hub.WebhookEnabled || guestUpdResp.Hub.UpdateError != "" || guestUpdResp.Hub.DeployMode != "" || guestUpdResp.Hub.CanSelfUpdate || guestUpdResp.Hub.UpdateStatus != "" {
		t.Fatalf("expected guest updates to hide hub operational details, got %+v", guestUpdResp.Hub)
	}
	if guestUpdResp.OutdatedDevices != 0 {
		t.Fatalf("expected guest updates to hide outdated device count, got %d", guestUpdResp.OutdatedDevices)
	}

	guestAn := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=24h", "", nil)
	var guestAnResp protocol.AnalyticsResponse
	_ = json.Unmarshal(guestAn.Body.Bytes(), &guestAnResp)
	for _, d := range guestAnResp.ByDevice {
		if d.UpdateError != "" || d.OS != "" || d.Arch != "" || d.AgentVersion != "" || d.Owner != "" || d.DeployMode != "" || d.CanSelfUpdate || d.DesiredVersion != "" || d.UpdateStatus != "" {
			t.Fatalf("expected guest analytics to hide operational host details, got %+v", d)
		}
	}

	// 9. Re-trigger single device update and report new agent version -> succeeded.
	if rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices/"+binDev.DeviceID+"/update", aliceTok, protocol.TriggerUpdateRequest{TargetVersion: "0.3.0"}); rec.Code != http.StatusOK {
		t.Fatalf("single device update status=%d body=%s", rec.Code, rec.Body.String())
	}
	env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", binDev.DeviceToken, protocol.HeartbeatRequest{
		DeviceID:     binDev.DeviceID,
		AgentVersion: "0.3.0",
		Timestamp:    time.Now().UTC(),
	})

	devsAfter := env.doJSON(t, http.MethodGet, "/api/tokenpulse/devices", aliceTok, nil)
	var devsAfterList []protocol.DeviceDTO
	_ = json.Unmarshal(devsAfter.Body.Bytes(), &devsAfterList)
	for _, d := range devsAfterList {
		if d.ID == binDev.DeviceID {
			if d.UpdateStatus != protocol.UpdateStatusSucceeded || d.UpdateError != "" || d.DesiredVersion != "" {
				t.Fatalf("expected succeeded and cleared error/desired_version, got %+v", d)
			}
		}
	}

	// 10. Docker device with can_self_update=true (webhook configured) can trigger updates & receives UpdateCommand.
	canSelfTrue = true
	env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", docDev.DeviceToken, protocol.HeartbeatRequest{
		DeviceID:      docDev.DeviceID,
		OS:            "linux",
		Arch:          "amd64",
		AgentVersion:  "0.2.0",
		DeployMode:    protocol.DeployModeDocker,
		CanSelfUpdate: &canSelfTrue,
		Timestamp:     time.Now().UTC(),
	})

	if rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices/"+docDev.DeviceID+"/update", aliceTok, protocol.TriggerUpdateRequest{TargetVersion: "0.3.0"}); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for docker device with webhook, got %d body=%s", rec.Code, rec.Body.String())
	}

	dockerHbResp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", docDev.DeviceToken, protocol.HeartbeatRequest{
		DeviceID:      docDev.DeviceID,
		OS:            "linux",
		Arch:          "amd64",
		AgentVersion:  "0.2.0",
		DeployMode:    protocol.DeployModeDocker,
		CanSelfUpdate: &canSelfTrue,
		Timestamp:     time.Now().UTC(),
	})
	var dockerHb protocol.HeartbeatResponse
	_ = json.Unmarshal(dockerHbResp.Body.Bytes(), &dockerHb)
	if dockerHb.UpdateCommand == nil || dockerHb.UpdateCommand.TargetVersion != "0.3.0" {
		t.Fatalf("expected UpdateCommand for docker webhook device, got %+v", dockerHb.UpdateCommand)
	}

	bulkDockerResp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/updates/agents", adminTok, nil)
	var bulkDockerResult protocol.TriggerUpdateResponse
	_ = json.Unmarshal(bulkDockerResp.Body.Bytes(), &bulkDockerResult)
	if bulkDockerResult.Triggered != 1 || bulkDockerResult.Skipped != 0 {
		t.Fatalf("expected docker webhook device included in bulk update (triggered=1, skipped=0), got %+v", bulkDockerResult)
	}
}

func TestUpdatesValidationAndGuestCheckError(t *testing.T) {
	env := newTestEnv(t)
	_, adminTok := env.createUser(t, "upd-admin@example.com", "admin", "core", true)

	createResp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", adminTok, protocol.CreateDeviceRequest{Name: "Val Device"})
	var dev protocol.CreateDeviceResponse
	_ = json.Unmarshal(createResp.Body.Bytes(), &dev)

	canSelfTrue := true
	env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", dev.DeviceToken, protocol.HeartbeatRequest{
		DeviceID:      dev.DeviceID,
		OS:            "linux",
		Arch:          "amd64",
		AgentVersion:  "0.2.0",
		DeployMode:    protocol.DeployModeBinary,
		CanSelfUpdate: &canSelfTrue,
		Timestamp:     time.Now().UTC(),
	})

	// Invalid SemVer must be rejected with 400 on both device and bulk agent update endpoints.
	if r := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices/"+dev.DeviceID+"/update", adminTok, protocol.TriggerUpdateRequest{TargetVersion: "../evil"}); r.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid device target_version, got %d", r.Code)
	}
	if r := env.doJSON(t, http.MethodPost, "/api/tokenpulse/updates/agents", adminTok, protocol.TriggerUpdateRequest{TargetVersion: "not-semver"}); r.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid agents target_version, got %d", r.Code)
	}

	// Valid SemVer accepted, and heartbeat with malicious X-Forwarded-Proto must not inject non-http(s) scheme.
	if r := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices/"+dev.DeviceID+"/update", adminTok, protocol.TriggerUpdateRequest{TargetVersion: "0.3.0"}); r.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid device target_version, got %d body=%s", r.Code, r.Body.String())
	}
	bodyBytes, _ := json.Marshal(protocol.HeartbeatRequest{
		DeviceID:     dev.DeviceID,
		OS:           "linux",
		Arch:         "amd64",
		AgentVersion: "0.2.0",
		Timestamp:    time.Now().UTC(),
	})
	req := httptest.NewRequest(http.MethodPost, "/api/tokenpulse/heartbeat", bytes.NewReader(bodyBytes))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+dev.DeviceToken)
	req.Header.Set("X-Forwarded-Proto", "javascript")
	rec := httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("heartbeat status=%d", rec.Code)
	}
	var hb protocol.HeartbeatResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &hb)
	if hb.UpdateCommand == nil || strings.HasPrefix(hb.UpdateCommand.DownloadURL, "javascript:") {
		t.Fatalf("unexpected UpdateCommand with invalid X-Forwarded-Proto: %+v", hb.UpdateCommand)
	}

	// Trigger a failed GitHub check so CheckError is populated, then verify guest sees empty CheckError.
	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "internal secret error", http.StatusInternalServerError)
	}))
	defer failSrv.Close()
	env.updatesSvc.SetAPIBaseURL(failSrv.URL)
	env.updatesSvc.SetCheckEnabled(true)
	_ = env.doJSON(t, http.MethodPost, "/api/tokenpulse/updates/check", adminTok, nil)

	adminUpd := env.doJSON(t, http.MethodGet, "/api/tokenpulse/updates", adminTok, nil)
	var adminUpdResp protocol.UpdatesResponse
	_ = json.Unmarshal(adminUpd.Body.Bytes(), &adminUpdResp)
	if adminUpdResp.CheckError == "" {
		t.Fatalf("expected admin to see CheckError after failed check")
	}

	t.Setenv("TOKENPULSE_PUBLIC_READONLY", "true")
	guestUpd := env.doJSON(t, http.MethodGet, "/api/tokenpulse/updates", "", nil)
	var guestUpdResp protocol.UpdatesResponse
	_ = json.Unmarshal(guestUpd.Body.Bytes(), &guestUpdResp)
	if guestUpdResp.CheckError != "" {
		t.Fatalf("expected guest CheckError to be cleared, got %q", guestUpdResp.CheckError)
	}
}

func TestAgentUpdateHardeningAndGuards(t *testing.T) {
	env := newTestEnv(t)
	_, adminTok := env.createUser(t, "hardening-admin@example.com", "admin", "core", true)

	// Configure updatesSvc with currentVersion=0.3.0 and a local /downloads dir so ResolveAgentDownload
	// returns a same-origin /downloads URL when target == 0.3.0.
	dlDir := t.TempDir()
	archiveName := "tokenpulse-agent_linux_amd64.tar.gz"
	if err := os.WriteFile(filepath.Join(dlDir, archiveName), []byte("dummy-archive"), 0o644); err != nil {
		t.Fatalf("write dummy archive: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dlDir, "checksums.txt"), []byte("deadbeef  "+archiveName+"\n"), 0o644); err != nil {
		t.Fatalf("write checksums: %v", err)
	}
	env.updatesSvc = updates.NewService("0.3.0")
	env.updatesSvc.SetCheckEnabled(false)
	env.updatesSvc.SetDownloadsDirs([]string{dlDir})
	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"tag_name":"v0.3.0","name":"v0.3.0","body":"notes","html_url":"https://example.com/v0.3.0","published_at":"2026-04-01T00:00:00Z"}]`))
	}))
	defer ghSrv.Close()
	env.updatesSvc.SetAPIBaseURL(ghSrv.URL)
	env.updatesSvc.SetCheckEnabled(true)

	r, err := apis.NewRouter(env.app)
	if err != nil {
		t.Fatalf("NewRouter: %v", err)
	}
	Register(r, env.pricingSvc, env.updatesSvc)
	mux, err := r.BuildMux()
	if err != nil {
		t.Fatalf("BuildMux: %v", err)
	}
	env.handler = mux

	// Trigger check so LatestVersion is 0.3.0.
	if rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/updates/check", adminTok, nil); rec.Code != http.StatusOK {
		t.Fatalf("updates/check status=%d body=%s", rec.Code, rec.Body.String())
	}

	createDev := func(name string) protocol.CreateDeviceResponse {
		resp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", adminTok, protocol.CreateDeviceRequest{Name: name})
		if resp.Code != http.StatusCreated {
			t.Fatalf("create device %s: status=%d", name, resp.Code)
		}
		var out protocol.CreateDeviceResponse
		_ = json.Unmarshal(resp.Body.Bytes(), &out)
		return out
	}

	canSelfTrue := true
	sendHB := func(dev protocol.CreateDeviceResponse, ver, deployMode string, offline bool) {
		resp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", dev.DeviceToken, protocol.HeartbeatRequest{
			DeviceID:      dev.DeviceID,
			OS:            "linux",
			Arch:          "amd64",
			AgentVersion:  ver,
			DeployMode:    deployMode,
			CanSelfUpdate: &canSelfTrue,
			Offline:       offline,
			Timestamp:     time.Now().UTC(),
		})
		if resp.Code != http.StatusOK {
			t.Fatalf("heartbeat %s status=%d body=%s", dev.DeviceID, resp.Code, resp.Body.String())
		}
	}

	// Devices:
	// 1. outdatedDev (0.2.0, online, binary)
	// 2. upToDateDev (0.3.0, online, binary)
	// 3. newerDev (0.4.0, online, binary)
	// 4. devBuildDev ("DEV", online, binary)
	// 5. offlineDev (0.2.0, offline, binary)
	// 6. inProgressDev (0.2.0, online, binary, downloading)
	outdatedDev := createDev("Outdated")
	upToDateDev := createDev("UpToDate")
	newerDev := createDev("Newer")
	devBuildDev := createDev("DevBuild")
	offlineDev := createDev("Offline")
	inProgressDev := createDev("InProgress")

	sendHB(outdatedDev, "0.2.0", protocol.DeployModeBinary, false)
	sendHB(upToDateDev, "0.3.0", protocol.DeployModeBinary, false)
	sendHB(newerDev, "0.4.0", protocol.DeployModeBinary, false)
	sendHB(devBuildDev, "DEV", protocol.DeployModeBinary, false)
	sendHB(offlineDev, "0.2.0", protocol.DeployModeBinary, true)
	sendHB(inProgressDev, "0.2.0", protocol.DeployModeBinary, false)

	// 1. countOutdatedVisibleDevices ignores "DEV" devices: only outdatedDev, offlineDev, inProgressDev (3) are outdated.
	updResp := env.doJSON(t, http.MethodGet, "/api/tokenpulse/updates", adminTok, nil)
	var upd protocol.UpdatesResponse
	_ = json.Unmarshal(updResp.Body.Bytes(), &upd)
	if upd.OutdatedDevices != 3 {
		t.Fatalf("expected OutdatedDevices=3 (excluding dev/0.3.0/0.4.0), got %d", upd.OutdatedDevices)
	}

	// 2. Trigger guards on single device:
	// - offline -> 400
	if rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices/"+offlineDev.DeviceID+"/update", adminTok, protocol.TriggerUpdateRequest{TargetVersion: "0.3.0"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for offline device update, got %d body=%s", rec.Code, rec.Body.String())
	}
	// - already at target (0.3.0) -> 400
	if rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices/"+upToDateDev.DeviceID+"/update", adminTok, protocol.TriggerUpdateRequest{TargetVersion: "0.3.0"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for up-to-date device, got %d body=%s", rec.Code, rec.Body.String())
	}
	// - ahead of target (0.4.0) -> 400
	if rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices/"+newerDev.DeviceID+"/update", adminTok, protocol.TriggerUpdateRequest{TargetVersion: "0.3.0"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for newer device, got %d body=%s", rec.Code, rec.Body.String())
	}
	// - "DEV" device -> allowed (200) on single-device trigger
	if rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices/"+devBuildDev.DeviceID+"/update", adminTok, protocol.TriggerUpdateRequest{TargetVersion: "0.3.0"}); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for dev device single update, got %d body=%s", rec.Code, rec.Body.String())
	}
	// Clear devBuildDev desired_version so it stays clean for bulk test.
	devRec, _ := env.app.FindRecordById("devices", devBuildDev.DeviceID)
	devRec.Set("desired_version", "")
	devRec.Set("update_status", "")
	devRec.Set("update_started_at", "")
	_ = env.app.Save(devRec)

	// - inProgressDev: trigger -> downloading -> 409 Conflict
	if rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices/"+inProgressDev.DeviceID+"/update", adminTok, protocol.TriggerUpdateRequest{TargetVersion: "0.3.0"}); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 triggering inProgressDev, got %d", rec.Code)
	}
	env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", inProgressDev.DeviceToken, protocol.HeartbeatRequest{
		DeviceID:            inProgressDev.DeviceID,
		AgentVersion:        "0.2.0",
		UpdateStatus:        protocol.UpdateStatusDownloading,
		UpdateTargetVersion: "0.3.0",
		Timestamp:           time.Now().UTC(),
	})
	if rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices/"+inProgressDev.DeviceID+"/update", adminTok, protocol.TriggerUpdateRequest{TargetVersion: "0.3.0"}); rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict for downloading device, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 3. Bulk update skipped count:
	// outdatedDev -> triggered (1)
	// offlineDev, inProgressDev -> skipped (2)
	// upToDateDev, newerDev, devBuildDev -> ignored (not counted in skipped)
	bulkResp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/updates/agents", adminTok, protocol.TriggerUpdateRequest{TargetVersion: "0.3.0"})
	if bulkResp.Code != http.StatusOK {
		t.Fatalf("bulk update status=%d body=%s", bulkResp.Code, bulkResp.Body.String())
	}
	var bulkRes protocol.TriggerUpdateResponse
	_ = json.Unmarshal(bulkResp.Body.Bytes(), &bulkRes)
	if bulkRes.Triggered != 1 || bulkRes.Skipped != 2 {
		t.Fatalf("expected Triggered=1 Skipped=2, got %+v", bulkRes)
	}

	// Verify update_started_at was set on outdatedDev.
	outdatedRec, err := env.app.FindRecordById("devices", outdatedDev.DeviceID)
	if err != nil {
		t.Fatalf("find outdatedDev: %v", err)
	}
	if outdatedRec.GetDateTime("update_started_at").Time().IsZero() {
		t.Fatalf("expected update_started_at to be set after scheduling update")
	}

	// 4. LAN/Docker DownloadURL uses request Host/Scheme, NOT TOKENPULSE_PUBLIC_URL.
	t.Setenv("TOKENPULSE_PUBLIC_URL", "https://public.example.com")
	hbBody, _ := json.Marshal(protocol.HeartbeatRequest{
		DeviceID:     outdatedDev.DeviceID,
		OS:           "linux",
		Arch:         "amd64",
		AgentVersion: "0.2.0",
		Timestamp:    time.Now().UTC(),
	})
	hbReq := httptest.NewRequest(http.MethodPost, "/api/tokenpulse/heartbeat", bytes.NewReader(hbBody))
	hbReq.Host = "hub-internal:8090"
	hbReq.Header.Set("Content-Type", "application/json")
	hbReq.Header.Set("Authorization", "Bearer "+outdatedDev.DeviceToken)
	hbRec := httptest.NewRecorder()
	env.handler.ServeHTTP(hbRec, hbReq)
	if hbRec.Code != http.StatusOK {
		t.Fatalf("heartbeat status=%d", hbRec.Code)
	}
	var hbCmdResp protocol.HeartbeatResponse
	_ = json.Unmarshal(hbRec.Body.Bytes(), &hbCmdResp)
	if hbCmdResp.UpdateCommand == nil || !strings.HasPrefix(hbCmdResp.UpdateCommand.DownloadURL, "http://hub-internal:8090/downloads/") {
		t.Fatalf("expected same-origin internal DownloadURL, got %+v", hbCmdResp.UpdateCommand)
	}

	// 5. Prevent Agent downgrade: outdatedDev has desired=0.3.0, reports agent_version=0.4.0 -> succeeded, cleared.
	hbUpResp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", outdatedDev.DeviceToken, protocol.HeartbeatRequest{
		DeviceID:     outdatedDev.DeviceID,
		AgentVersion: "0.4.0",
		Timestamp:    time.Now().UTC(),
	})
	var hbUp protocol.HeartbeatResponse
	_ = json.Unmarshal(hbUpResp.Body.Bytes(), &hbUp)
	if hbUp.UpdateCommand != nil {
		t.Fatalf("expected nil UpdateCommand when agent_version >= desired_version, got %+v", hbUp.UpdateCommand)
	}
	outdatedAfter, _ := env.app.FindRecordById("devices", outdatedDev.DeviceID)
	if outdatedAfter.GetString("update_status") != protocol.UpdateStatusSucceeded ||
		outdatedAfter.GetString("desired_version") != "" ||
		!outdatedAfter.GetDateTime("update_started_at").Time().IsZero() {
		t.Fatalf("expected succeeded and cleared desired_version/update_started_at, got status=%q desired=%q started=%v",
			outdatedAfter.GetString("update_status"), outdatedAfter.GetString("desired_version"), outdatedAfter.GetDateTime("update_started_at"))
	}

	// 6. Stuck update timeout recovery: set inProgressDev's update_started_at to 11 minutes ago.
	staleRec, _ := env.app.FindRecordById("devices", inProgressDev.DeviceID)
	staleRec.Set("update_started_at", time.Now().UTC().Add(-11*time.Minute))
	if err := env.app.Save(staleRec); err != nil {
		t.Fatalf("save stale update_started_at: %v", err)
	}
	// Normal heartbeat without UpdateStatus should time out the stuck update.
	sendHB(inProgressDev, "0.2.0", protocol.DeployModeBinary, false)
	staleAfter, _ := env.app.FindRecordById("devices", inProgressDev.DeviceID)
	if staleAfter.GetString("update_status") != protocol.UpdateStatusFailed ||
		staleAfter.GetString("update_error") != "Update timed out without completion" ||
		staleAfter.GetString("desired_version") != "" ||
		!staleAfter.GetDateTime("update_started_at").Time().IsZero() {
		t.Fatalf("expected timed out update to fail and clear fields, got status=%q err=%q desired=%q started=%v",
			staleAfter.GetString("update_status"), staleAfter.GetString("update_error"),
			staleAfter.GetString("desired_version"), staleAfter.GetDateTime("update_started_at"))
	}
}

func TestStaleSucceededStatusClearedWhenOutdated(t *testing.T) {
	currentRelease := "v0.3.0"
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{
				"tag_name":     currentRelease,
				"name":         currentRelease,
				"body":         "Release " + currentRelease,
				"html_url":     "https://github.com/TJRedwolf/tokenpulse/releases/tag/" + currentRelease,
				"published_at": time.Now().UTC().Format(time.RFC3339),
			},
		})
	}))
	defer gh.Close()

	env := newTestEnv(t)
	env.updatesSvc.SetCheckEnabled(true)
	env.updatesSvc.SetAPIBaseURL(gh.URL)
	if err := env.updatesSvc.CheckNow(context.Background(), false); err != nil {
		t.Fatalf("initial CheckNow: %v", err)
	}
	if got := env.updatesSvc.LatestVersion(); got != "0.3.0" {
		t.Fatalf("expected latest version 0.3.0, got %q", got)
	}

	_, adminTok := env.createUser(t, "stale-admin@example.com", "admin", "", false)

	devRec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", adminTok, protocol.CreateDeviceRequest{Name: "MacBook"})
	var dev protocol.CreateDeviceResponse
	_ = json.Unmarshal(devRec.Body.Bytes(), &dev)

	canSelf := true
	env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", dev.DeviceToken, protocol.HeartbeatRequest{
		DeviceID:      dev.DeviceID,
		OS:            "darwin",
		Arch:          "arm64",
		AgentVersion:  "0.2.0",
		DeployMode:    protocol.DeployModeBinary,
		CanSelfUpdate: &canSelf,
		Timestamp:     time.Now().UTC(),
	})

	// Update to 0.3.0 (current latest) -> status becomes succeeded.
	if rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices/"+dev.DeviceID+"/update", adminTok, protocol.TriggerUpdateRequest{TargetVersion: "0.3.0"}); rec.Code != http.StatusOK {
		t.Fatalf("trigger 0.3.0 status=%d body=%s", rec.Code, rec.Body.String())
	}
	env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", dev.DeviceToken, protocol.HeartbeatRequest{
		DeviceID:     dev.DeviceID,
		AgentVersion: "0.3.0",
		Timestamp:    time.Now().UTC(),
	})

	var devList []protocol.DeviceDTO
	_ = json.Unmarshal(env.doJSON(t, http.MethodGet, "/api/tokenpulse/devices", adminTok, nil).Body.Bytes(), &devList)
	if len(devList) != 1 || devList[0].UpdateStatus != protocol.UpdateStatusSucceeded {
		t.Fatalf("expected succeeded at latest 0.3.0, got %+v", devList)
	}

	// New release v0.4.0 is published; device is still on 0.3.0 and has NOT sent a new heartbeat yet.
	currentRelease = "v0.4.0"
	if err := env.updatesSvc.CheckNow(context.Background(), false); err != nil {
		t.Fatalf("second CheckNow: %v", err)
	}
	if got := env.updatesSvc.LatestVersion(); got != "0.4.0" {
		t.Fatalf("expected latest version 0.4.0, got %q", got)
	}

	// GET /devices, PATCH /devices/{id}, and GET /analytics must immediately suppress stale succeeded.
	devList = nil
	_ = json.Unmarshal(env.doJSON(t, http.MethodGet, "/api/tokenpulse/devices", adminTok, nil).Body.Bytes(), &devList)
	if len(devList) != 1 || devList[0].UpdateStatus != "" {
		t.Fatalf("expected GET /devices to clear stale succeeded when outdated, got %+v", devList)
	}

	newName := "MacBook Pro"
	patchResp := env.doJSON(t, http.MethodPatch, "/api/tokenpulse/devices/"+dev.DeviceID, adminTok, protocol.UpdateDeviceRequest{Name: &newName})
	var patched protocol.DeviceDTO
	_ = json.Unmarshal(patchResp.Body.Bytes(), &patched)
	if patched.UpdateStatus != "" {
		t.Fatalf("expected PATCH /devices to clear stale succeeded when outdated, got %+v", patched)
	}

	anResp := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=24h", adminTok, nil)
	var an protocol.AnalyticsResponse
	_ = json.Unmarshal(anResp.Body.Bytes(), &an)
	if len(an.ByDevice) != 1 || an.ByDevice[0].UpdateStatus != "" {
		t.Fatalf("expected GET /analytics to clear stale succeeded when outdated, got %+v", an.ByDevice)
	}

	// Next heartbeat still reporting 0.3.0 clears persisted update_status in SQLite.
	env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", dev.DeviceToken, protocol.HeartbeatRequest{
		DeviceID:     dev.DeviceID,
		AgentVersion: "0.3.0",
		Timestamp:    time.Now().UTC(),
	})
	recAfterHB, err := env.app.FindRecordById("devices", dev.DeviceID)
	if err != nil {
		t.Fatalf("find device: %v", err)
	}
	if recAfterHB.GetString("update_status") != "" {
		t.Fatalf("expected heartbeat to clear stale succeeded in DB, got %q", recAfterHB.GetString("update_status"))
	}

	// Self-healing from failed to an intermediate version (0.2.0 -> 0.3.0 while latest is 0.4.0) clears failed without setting succeeded.
	recAfterHB.Set("agent_version", "0.2.0")
	recAfterHB.Set("update_status", protocol.UpdateStatusFailed)
	recAfterHB.Set("update_error", "old failure")
	if err := env.app.Save(recAfterHB); err != nil {
		t.Fatalf("save failed state: %v", err)
	}
	env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", dev.DeviceToken, protocol.HeartbeatRequest{
		DeviceID:     dev.DeviceID,
		AgentVersion: "0.3.0",
		Timestamp:    time.Now().UTC(),
	})
	recAfterHeal, _ := env.app.FindRecordById("devices", dev.DeviceID)
	if recAfterHeal.GetString("update_status") != "" || recAfterHeal.GetString("update_error") != "" {
		t.Fatalf("expected intermediate self-heal to clear status/error without succeeded, got status=%q err=%q",
			recAfterHeal.GetString("update_status"), recAfterHeal.GetString("update_error"))
	}

	// Completing an older desired_version (0.3.5 while latest is 0.4.0) clears desired_version without setting succeeded.
	recAfterHeal.Set("desired_version", "0.3.5")
	recAfterHeal.Set("update_status", protocol.UpdateStatusApplying)
	if err := env.app.Save(recAfterHeal); err != nil {
		t.Fatalf("save applying state: %v", err)
	}
	env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", dev.DeviceToken, protocol.HeartbeatRequest{
		DeviceID:     dev.DeviceID,
		AgentVersion: "0.3.5",
		Timestamp:    time.Now().UTC(),
	})
	recAfterOldTarget, _ := env.app.FindRecordById("devices", dev.DeviceID)
	if recAfterOldTarget.GetString("update_status") != "" || recAfterOldTarget.GetString("desired_version") != "" {
		t.Fatalf("expected outdated target completion to clear status/desired without succeeded, got status=%q desired=%q",
			recAfterOldTarget.GetString("update_status"), recAfterOldTarget.GetString("desired_version"))
	}

	// Reaching latest 0.4.0 sets succeeded and returns it in API responses.
	if rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices/"+dev.DeviceID+"/update", adminTok, protocol.TriggerUpdateRequest{TargetVersion: "0.4.0"}); rec.Code != http.StatusOK {
		t.Fatalf("trigger 0.4.0 status=%d body=%s", rec.Code, rec.Body.String())
	}
	env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", dev.DeviceToken, protocol.HeartbeatRequest{
		DeviceID:     dev.DeviceID,
		AgentVersion: "0.4.0",
		Timestamp:    time.Now().UTC(),
	})
	devList = nil
	_ = json.Unmarshal(env.doJSON(t, http.MethodGet, "/api/tokenpulse/devices", adminTok, nil).Body.Bytes(), &devList)
	if len(devList) != 1 || devList[0].UpdateStatus != protocol.UpdateStatusSucceeded {
		t.Fatalf("expected succeeded once device reaches latest 0.4.0, got %+v", devList)
	}
}

func TestUpdatesNonAdminRedactionAndTargetVersionGuards(t *testing.T) {
	env := newTestEnv(t)
	_, adminTok := env.createUser(t, "upd-red-admin@example.com", "admin", "core", true)
	_, memberTok := env.createUser(t, "upd-red-member@example.com", "member", "core", false)

	// Populate LatestVersion first, then populate CheckError and Hub.UpdateError.
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"tag_name":"v0.3.0","name":"v0.3.0","body":"notes","html_url":"https://example.com/v0.3.0","published_at":"2026-04-01T00:00:00Z"}]`))
	}))
	defer okSrv.Close()
	env.updatesSvc.SetAPIBaseURL(okSrv.URL)
	env.updatesSvc.SetCheckEnabled(true)
	if err := env.updatesSvc.CheckNow(context.Background(), false); err != nil {
		t.Fatalf("initial CheckNow: %v", err)
	}

	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "internal github failure", http.StatusBadGateway)
	}))
	defer failSrv.Close()
	env.updatesSvc.SetAPIBaseURL(failSrv.URL)
	_ = env.updatesSvc.CheckNow(context.Background(), false)

	env.updatesSvc.SetDeployInfo(protocol.DeployModeDocker, false)
	env.updatesSvc.SetWebhook(failSrv.URL+"/hook", "secret")
	_, _ = env.updatesSvc.TriggerHubUpdate(context.Background(), "0.3.0")

	// Admin sees operational fields and errors.
	adminRec := env.doJSON(t, http.MethodGet, "/api/tokenpulse/updates", adminTok, nil)
	if adminRec.Code != http.StatusOK {
		t.Fatalf("admin GET /updates status=%d", adminRec.Code)
	}
	var adminUpd protocol.UpdatesResponse
	_ = json.Unmarshal(adminRec.Body.Bytes(), &adminUpd)
	if adminUpd.Hub.DeployMode != protocol.DeployModeDocker || !adminUpd.Hub.WebhookEnabled || adminUpd.CheckError == "" || adminUpd.Hub.UpdateError == "" {
		t.Fatalf("expected admin to see ops fields and errors, got %+v", adminUpd)
	}

	// Non-admin member sees version/release info, but NOT DeployMode, CanSelfUpdate, WebhookEnabled, UpdateError, or CheckError.
	memberRec := env.doJSON(t, http.MethodGet, "/api/tokenpulse/updates", memberTok, nil)
	if memberRec.Code != http.StatusOK {
		t.Fatalf("member GET /updates status=%d", memberRec.Code)
	}
	var memberUpd protocol.UpdatesResponse
	_ = json.Unmarshal(memberRec.Body.Bytes(), &memberUpd)
	if memberUpd.Hub.CurrentVersion != "0.2.0" || memberUpd.Hub.LatestVersion != "0.3.0" || !memberUpd.Hub.UpdateAvailable {
		t.Fatalf("expected member to keep version availability fields, got %+v", memberUpd.Hub)
	}
	if memberUpd.Hub.DeployMode != "" || memberUpd.Hub.CanSelfUpdate || memberUpd.Hub.WebhookEnabled || memberUpd.Hub.UpdateError != "" || memberUpd.CheckError != "" {
		t.Fatalf("expected non-admin /updates to redact operational/error fields, got hub=%+v check_error=%q", memberUpd.Hub, memberUpd.CheckError)
	}

	// Admin Hub update trigger rejects downgrade, same-version, and prerelease with 400.
	for _, bad := range []string{"0.1.0", "0.2.0", "0.3.0-rc.1"} {
		if r := env.doJSON(t, http.MethodPost, "/api/tokenpulse/updates/hub", adminTok, protocol.TriggerUpdateRequest{TargetVersion: bad}); r.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for hub update target %q, got %d body=%s", bad, r.Code, r.Body.String())
		}
	}
	// Agent update triggers also reject prerelease targets with 400.
	if r := env.doJSON(t, http.MethodPost, "/api/tokenpulse/updates/agents", adminTok, protocol.TriggerUpdateRequest{TargetVersion: "0.3.0-rc.1"}); r.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for agents prerelease target, got %d body=%s", r.Code, r.Body.String())
	}
}

func TestTriggerAgentsUpdateSkipsDisabledAndInProgressAtomically(t *testing.T) {
	env := newTestEnv(t)
	_, adminTok := env.createUser(t, "admin-bulkupd@example.com", "admin", "core", true)

	eligible := env.createDevice(t, adminTok, "Eligible Dev")
	disabledDev := env.createDevice(t, adminTok, "Disabled Dev")
	inProgDev := env.createDevice(t, adminTok, "InProgress Dev")

	canSelf := true
	for _, dev := range []protocol.CreateDeviceResponse{eligible, disabledDev, inProgDev} {
		hb := env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", dev.DeviceToken, protocol.HeartbeatRequest{
			AgentVersion:  "0.1.0",
			OS:            "linux",
			Arch:          "amd64",
			DeployMode:    protocol.DeployModeBinary,
			CanSelfUpdate: &canSelf,
		})
		if hb.Code != http.StatusOK {
			t.Fatalf("heartbeat %s: HTTP %d %s", dev.DeviceID, hb.Code, hb.Body.String())
		}
	}

	// Mark disabledDev disabled and inProgDev as already downloading 0.2.0.
	if _, err := env.app.DB().NewQuery("UPDATE devices SET disabled = 1 WHERE id = {:id}").
		Bind(dbx.Params{"id": disabledDev.DeviceID}).Execute(); err != nil {
		t.Fatalf("disable device: %v", err)
	}
	if _, err := env.app.DB().NewQuery("UPDATE devices SET desired_version = '0.2.0', update_status = {:st}, update_started_at = {:ts} WHERE id = {:id}").
		Bind(dbx.Params{"st": protocol.UpdateStatusDownloading, "ts": time.Now().UTC().Format(sqliteTimeLayout), "id": inProgDev.DeviceID}).Execute(); err != nil {
		t.Fatalf("seed in-progress device: %v", err)
	}

	r := env.doJSON(t, http.MethodPost, "/api/tokenpulse/updates/agents", adminTok, protocol.TriggerUpdateRequest{TargetVersion: "0.3.0"})
	if r.Code != http.StatusOK {
		t.Fatalf("bulk trigger: HTTP %d %s", r.Code, r.Body.String())
	}
	var resp protocol.TriggerUpdateResponse
	if err := json.Unmarshal(r.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode bulk trigger response: %v", err)
	}
	if resp.Triggered != 1 || resp.Skipped != 2 {
		t.Fatalf("bulk trigger counts = (triggered=%d, skipped=%d), want (1, 2)", resp.Triggered, resp.Skipped)
	}

	// Verify inProgDev was NOT overwritten and disabledDev was NOT scheduled.
	inProgRec, _ := env.app.FindRecordById("devices", inProgDev.DeviceID)
	if inProgRec.GetString("desired_version") != "0.2.0" || inProgRec.GetString("update_status") != protocol.UpdateStatusDownloading {
		t.Fatalf("in-progress device was overwritten: desired=%q status=%q",
			inProgRec.GetString("desired_version"), inProgRec.GetString("update_status"))
	}
	disabledRec, _ := env.app.FindRecordById("devices", disabledDev.DeviceID)
	if disabledRec.GetString("desired_version") != "" {
		t.Fatalf("disabled device should not be scheduled: desired=%q", disabledRec.GetString("desired_version"))
	}

	// Simulate disabling a device after it was observed as eligible, before the
	// single-device scheduling UPDATE runs.
	racingDev := env.createDevice(t, adminTok, "Racing Disable Dev")
	canSelf = true
	hb := env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", racingDev.DeviceToken, protocol.HeartbeatRequest{
		DeviceID:      racingDev.DeviceID,
		OS:            "linux",
		Arch:          "amd64",
		AgentVersion:  "0.1.0",
		DeployMode:    protocol.DeployModeBinary,
		CanSelfUpdate: &canSelf,
		Timestamp:     time.Now().UTC(),
	})
	if hb.Code != http.StatusOK {
		t.Fatalf("heartbeat racing device: HTTP %d %s", hb.Code, hb.Body.String())
	}
	if _, err := env.app.FindRecordById("devices", racingDev.DeviceID); err != nil {
		t.Fatalf("read device before concurrent disable: %v", err)
	}
	if _, err := env.app.DB().NewQuery("UPDATE devices SET disabled = 1 WHERE id = {:id}").
		Bind(dbx.Params{"id": racingDev.DeviceID}).Execute(); err != nil {
		t.Fatalf("concurrently disable device: %v", err)
	}
	if r := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices/"+racingDev.DeviceID+"/update", adminTok, protocol.TriggerUpdateRequest{TargetVersion: "0.3.0"}); r.Code != http.StatusBadRequest {
		t.Fatalf("disabled single-device update returned HTTP %d body=%s", r.Code, r.Body.String())
	}
	racingRec, _ := env.app.FindRecordById("devices", racingDev.DeviceID)
	if racingRec.GetString("desired_version") != "" || racingRec.GetString("update_status") != "" {
		t.Fatalf("disabled device was scheduled by single-device update: desired=%q status=%q", racingRec.GetString("desired_version"), racingRec.GetString("update_status"))
	}
}

type inMemoryUpdatesTransport func(*http.Request) (*http.Response, error)

func (fn inMemoryUpdatesTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func TestUpdatesGuestRedactionAndPayloadBoundaries(t *testing.T) {
	env := newTestEnv(t)
	_, adminTok := env.createUser(t, "admin@example.invalid", "admin", "core", true)

	env.updatesSvc.SetAPIBaseURL("https://updates.example.invalid")
	env.updatesSvc.SetHTTPClient(&http.Client{Transport: inMemoryUpdatesTransport(func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body: io.NopCloser(strings.NewReader(`[{
				"tag_name":"v0.3.0","name":"v0.3.0","body":"notes",
				"html_url":"https://example.invalid/release","published_at":"2026-04-01T00:00:00Z"
			}]`)),
			Request: req,
		}, nil
	})})
	env.updatesSvc.SetCheckEnabled(true)
	env.updatesSvc.SetDeployInfo(protocol.DeployModeDocker, true)
	env.updatesSvc.SetWebhook("https://updates.example.invalid/hook", "fixture")
	if err := env.updatesSvc.CheckNow(context.Background(), false); err != nil {
		t.Fatalf("in-memory update check: %v", err)
	}

	dev := env.createDevice(t, adminTok, "Outdated Device")
	hb := env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", dev.DeviceToken, protocol.HeartbeatRequest{
		DeviceID:     dev.DeviceID,
		AgentVersion: "0.1.0",
		OS:           "linux",
		Arch:         "amd64",
		Timestamp:    time.Now().UTC(),
	})
	if hb.Code != http.StatusOK {
		t.Fatalf("seed outdated device heartbeat: HTTP %d %s", hb.Code, hb.Body.String())
	}

	adminResp := env.doJSON(t, http.MethodGet, "/api/tokenpulse/updates", adminTok, nil)
	var adminUpdates protocol.UpdatesResponse
	if err := json.Unmarshal(adminResp.Body.Bytes(), &adminUpdates); err != nil {
		t.Fatalf("decode admin updates: %v", err)
	}
	if adminUpdates.OutdatedDevices != 1 || adminUpdates.CheckedAt == nil || !adminUpdates.CheckEnabled {
		t.Fatalf("admin updates did not retain operational fields: %+v", adminUpdates)
	}

	t.Setenv("TOKENPULSE_PUBLIC_READONLY", "true")
	guestResp := env.doJSON(t, http.MethodGet, "/api/tokenpulse/updates", "", nil)
	if guestResp.Code != http.StatusOK {
		t.Fatalf("guest updates status=%d body=%s", guestResp.Code, guestResp.Body.String())
	}
	var guestUpdates protocol.UpdatesResponse
	if err := json.Unmarshal(guestResp.Body.Bytes(), &guestUpdates); err != nil {
		t.Fatalf("decode guest updates: %v", err)
	}
	if guestUpdates.Hub.CurrentVersion != "0.2.0" || guestUpdates.Hub.LatestVersion != "0.3.0" || !guestUpdates.Hub.UpdateAvailable {
		t.Fatalf("guest updates did not retain version availability fields: %+v", guestUpdates.Hub)
	}
	if guestUpdates.LatestRelease == nil || guestUpdates.LatestRelease.Version != "0.3.0" || len(guestUpdates.Changelog) == 0 {
		t.Fatalf("guest updates did not retain release information: release=%+v changelog=%+v", guestUpdates.LatestRelease, guestUpdates.Changelog)
	}
	if guestUpdates.OutdatedDevices != 0 || guestUpdates.CheckedAt != nil || guestUpdates.CheckEnabled ||
		guestUpdates.Hub.DeployMode != "" || guestUpdates.Hub.CanSelfUpdate || guestUpdates.Hub.WebhookEnabled ||
		guestUpdates.Hub.UpdateStatus != "" || guestUpdates.Hub.UpdateError != "" || guestUpdates.CheckError != "" {
		t.Fatalf("guest updates leaked operational fields: %+v", guestUpdates)
	}

	strictDev := env.createDevice(t, adminTok, "Strict JSON Device")
	canSelfUpdate := true
	hb = env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", strictDev.DeviceToken, protocol.HeartbeatRequest{
		DeviceID:      strictDev.DeviceID,
		OS:            "linux",
		Arch:          "amd64",
		AgentVersion:  "0.1.0",
		DeployMode:    protocol.DeployModeBinary,
		CanSelfUpdate: &canSelfUpdate,
		Timestamp:     time.Now().UTC(),
	})
	if hb.Code != http.StatusOK {
		t.Fatalf("seed strict JSON device heartbeat: HTTP %d %s", hb.Code, hb.Body.String())
	}

	strictJSONBodies := []struct {
		name string
		body string
	}{
		{name: "unknown field", body: `{"target_version":"0.3.0","unexpected":true}`},
		{name: "top-level null", body: `null`},
		{name: "trailing JSON value", body: `{} {}`},
		{name: "truncated JSON", body: `{"target_version":`},
	}
	strictJSONPaths := []string{
		"/api/tokenpulse/updates/check",
		"/api/tokenpulse/updates/hub",
		"/api/tokenpulse/updates/agents",
		"/api/tokenpulse/devices/" + strictDev.DeviceID + "/update",
	}
	for _, path := range strictJSONPaths {
		for _, tc := range strictJSONBodies {
			t.Run(path+"/"+tc.name, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(tc.body))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", "Bearer "+adminTok)
				rec := httptest.NewRecorder()
				env.handler.ServeHTTP(rec, req)
				if rec.Code != http.StatusBadRequest {
					t.Fatalf("invalid JSON on %s (%s) returned HTTP %d body=%s", path, tc.name, rec.Code, rec.Body.String())
				}
			})
		}
	}

	if r := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices/!/update", adminTok, nil); r.Code != http.StatusNotFound {
		t.Fatalf("invalid device ID returned HTTP %d body=%s", r.Code, r.Body.String())
	}
	if len(dev.DeviceID) != 15 || !isValidDeviceID(dev.DeviceID) || isValidDeviceID("") ||
		isValidDeviceID("bad/id") || isValidDeviceID(strings.Repeat("a", 16)) || !isValidDeviceID("Abc_12345678901") {
		t.Fatal("device ID boundary validation is incorrect")
	}
}
