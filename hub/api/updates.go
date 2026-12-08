package api

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/TJRedwolf/tokenpulse/hub/auth"
	"github.com/TJRedwolf/tokenpulse/hub/updates"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/pocketbase/core"
)

func handleGetUpdates(updatesSvc *updates.Service) func(*core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		if updatesSvc == nil {
			return e.JSON(http.StatusOK, protocol.UpdatesResponse{})
		}

		outdated, err := countOutdatedVisibleDevices(e, updatesSvc.LatestVersion())
		if err != nil {
			return e.InternalServerError("Failed to inspect devices.", err)
		}

		resp := updatesSvc.GetUpdates(outdated)
		if auth.IsGuest(e) {
			resp.Hub.UpdateError = ""
			resp.Hub.WebhookEnabled = false
			resp.CheckError = ""
		}
		return e.JSON(http.StatusOK, resp)
	}
}

func handleCheckUpdates(updatesSvc *updates.Service) func(*core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		if !auth.IsAdmin(e) {
			return e.ForbiddenError("Admin permission required to check for updates.", nil)
		}
		if updatesSvc == nil {
			return e.InternalServerError("Updates service unavailable.", nil)
		}

		_ = updatesSvc.CheckNow(e.Request.Context(), true)

		outdated, err := countOutdatedVisibleDevices(e, updatesSvc.LatestVersion())
		if err != nil {
			return e.InternalServerError("Failed to inspect devices.", err)
		}
		return e.JSON(http.StatusOK, updatesSvc.GetUpdates(outdated))
	}
}

func handleTriggerHubUpdate(updatesSvc *updates.Service) func(*core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		if !auth.IsAdmin(e) {
			return e.ForbiddenError("Admin permission required to update Hub.", nil)
		}
		if updatesSvc == nil {
			return e.InternalServerError("Updates service unavailable.", nil)
		}

		req, err := bindOptionalTriggerUpdate(e)
		if err != nil {
			return e.BadRequestError("Invalid update request payload.", err)
		}

		targetVersion := strings.TrimSpace(req.TargetVersion)
		if targetVersion == "" {
			targetVersion = updatesSvc.LatestVersion()
		}
		if targetVersion == "" {
			return e.BadRequestError("Target version is required.", nil)
		}

		resp, err := updatesSvc.TriggerHubUpdate(e.Request.Context(), targetVersion)
		if err != nil {
			switch {
			case errors.Is(err, updates.ErrUpdateInProgress):
				return e.JSON(http.StatusConflict, map[string]any{
					"code":    http.StatusConflict,
					"message": err.Error(),
				})
			case errors.Is(err, updates.ErrSelfUpdateDisabled), errors.Is(err, updates.ErrInvalidTargetVer):
				return e.BadRequestError(err.Error(), err)
			default:
				return e.InternalServerError(fmt.Sprintf("Failed to trigger Hub update: %v", err), err)
			}
		}
		return e.JSON(http.StatusOK, resp)
	}
}

func handleTriggerAgentsUpdate(updatesSvc *updates.Service) func(*core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		if !auth.IsAdmin(e) {
			return e.ForbiddenError("Admin permission required to update agents.", nil)
		}

		req, err := bindOptionalTriggerUpdate(e)
		if err != nil {
			return e.BadRequestError("Invalid update request payload.", err)
		}

		targetVersion := strings.TrimSpace(req.TargetVersion)
		if targetVersion == "" && updatesSvc != nil {
			targetVersion = updatesSvc.LatestVersion()
		}
		normTarget := protocol.NormalizeVersion(targetVersion)
		if normTarget == "" {
			return e.BadRequestError("Target version is required.", nil)
		}
		if !updates.IsValidSemVer(normTarget) {
			return e.BadRequestError("Invalid target version.", nil)
		}

		devices, err := e.App.FindAllRecords("devices")
		if err != nil {
			return e.InternalServerError("Failed to list devices.", err)
		}

		now := time.Now().UTC()
		triggered, skipped := 0, 0
		if err := e.App.RunInTransaction(func(txApp core.App) error {
			for _, d := range devices {
				online := isDeviceOnline(d, now)
				dm := d.GetString("deploy_mode")
				isSupported := dm == protocol.DeployModeBinary || dm == protocol.DeployModeDocker
				canSelf := d.GetBool("can_self_update")
				isNewer := protocol.IsNewerVersion(normTarget, d.GetString("agent_version"))

				if online && isSupported && canSelf && isNewer {
					d.Set("desired_version", normTarget)
					d.Set("update_status", protocol.UpdateStatusPending)
					d.Set("update_error", "")
					if err := txApp.Save(d); err != nil {
						return err
					}
					triggered++
				} else {
					skipped++
				}
			}
			return nil
		}); err != nil {
			return e.InternalServerError("Failed to schedule agent update.", err)
		}

		return e.JSON(http.StatusOK, protocol.TriggerUpdateResponse{
			OK:            true,
			TargetVersion: normTarget,
			Status:        protocol.UpdateStatusPending,
			Triggered:     triggered,
			Skipped:       skipped,
		})
	}
}

func handleTriggerDeviceUpdate(updatesSvc *updates.Service) func(*core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		id := e.Request.PathValue("id")
		device, err := e.App.FindRecordById("devices", id)
		if err != nil || device == nil {
			return e.NotFoundError("Device not found.", err)
		}
		if !auth.CanModifyDevice(e, device) {
			return e.ForbiddenError("You do not have permission to update this device.", nil)
		}

		if !device.GetBool("can_self_update") {
			if device.GetString("deploy_mode") == protocol.DeployModeDocker {
				return e.BadRequestError("Docker-deployed agent requires TOKENPULSE_UPDATER_WEBHOOK_URL to enable panel updates.", nil)
			}
			return e.BadRequestError("Device does not support self-update.", nil)
		}

		req, err := bindOptionalTriggerUpdate(e)
		if err != nil {
			return e.BadRequestError("Invalid update request payload.", err)
		}

		targetVersion := strings.TrimSpace(req.TargetVersion)
		if targetVersion == "" && updatesSvc != nil {
			targetVersion = updatesSvc.LatestVersion()
		}
		normTarget := protocol.NormalizeVersion(targetVersion)
		if normTarget == "" {
			return e.BadRequestError("Target version is required.", nil)
		}
		if !updates.IsValidSemVer(normTarget) {
			return e.BadRequestError("Invalid target version.", nil)
		}

		device.Set("desired_version", normTarget)
		device.Set("update_status", protocol.UpdateStatusPending)
		device.Set("update_error", "")
		if err := e.App.Save(device); err != nil {
			return e.InternalServerError("Failed to schedule device update.", err)
		}

		return e.JSON(http.StatusOK, protocol.TriggerUpdateResponse{
			OK:            true,
			TargetVersion: normTarget,
			Status:        protocol.UpdateStatusPending,
			Triggered:     1,
		})
	}
}

func countOutdatedVisibleDevices(e *core.RequestEvent, latestVersion string) (int, error) {
	if latestVersion == "" {
		return 0, nil
	}
	devices, err := findVisibleDevices(e)
	if err != nil {
		return 0, err
	}
	outdated := 0
	for _, d := range devices {
		agentVer := strings.TrimSpace(d.GetString("agent_version"))
		if agentVer != "" && protocol.IsNewerVersion(latestVersion, agentVer) {
			outdated++
		}
	}
	return outdated, nil
}

func bindOptionalTriggerUpdate(e *core.RequestEvent) (protocol.TriggerUpdateRequest, error) {
	var req protocol.TriggerUpdateRequest
	if e.Request.Body == nil || e.Request.ContentLength == 0 {
		return req, nil
	}
	err := e.BindBody(&req)
	if errors.Is(err, io.EOF) {
		return req, nil
	}
	return req, err
}
