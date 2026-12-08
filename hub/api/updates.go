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
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

const deviceUpdateTimeout = 10 * time.Minute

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
				agentVer := strings.TrimSpace(d.GetString("agent_version"))
				if strings.EqualFold(agentVer, "dev") || !protocol.IsNewerVersion(normTarget, agentVer) {
					continue
				}

				online := isDeviceOnline(d, now)
				dm := d.GetString("deploy_mode")
				isSupported := dm == protocol.DeployModeBinary || dm == protocol.DeployModeDocker
				canSelf := d.GetBool("can_self_update")
				inProgress := isDeviceUpdateInProgress(d, now)

				if online && isSupported && canSelf && !inProgress {
					if _, err := txApp.DB().
						NewQuery("UPDATE devices SET desired_version = {:desired}, update_status = {:status}, update_error = {:err}, update_started_at = {:started_at} WHERE id = {:id}").
						Bind(dbx.Params{
							"desired":    normTarget,
							"status":     protocol.UpdateStatusPending,
							"err":        "",
							"started_at": now.Format(sqliteTimeLayout),
							"id":         d.Id,
						}).
						Execute(); err != nil {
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

		now := time.Now().UTC()
		if isDeviceUpdateInProgress(device, now) {
			return e.JSON(http.StatusConflict, map[string]any{
				"code":    http.StatusConflict,
				"message": "Device update is already in progress.",
			})
		}
		if !isDeviceOnline(device, now) {
			return e.BadRequestError("Device is offline.", nil)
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

		agentVer := strings.TrimSpace(device.GetString("agent_version"))
		if agentVer != "" && !strings.EqualFold(agentVer, "dev") && !protocol.IsNewerVersion(normTarget, agentVer) {
			return e.BadRequestError("Device is already at or ahead of target version.", nil)
		}

		if _, err := e.App.DB().
			NewQuery("UPDATE devices SET desired_version = {:desired}, update_status = {:status}, update_error = {:err}, update_started_at = {:started_at} WHERE id = {:id}").
			Bind(dbx.Params{
				"desired":    normTarget,
				"status":     protocol.UpdateStatusPending,
				"err":        "",
				"started_at": now.Format(sqliteTimeLayout),
				"id":         device.Id,
			}).
			Execute(); err != nil {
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

func isDeviceUpdateInProgress(device *core.Record, now time.Time) bool {
	if device == nil {
		return false
	}
	if strings.TrimSpace(device.GetString("desired_version")) == "" {
		return false
	}
	status := strings.TrimSpace(device.GetString("update_status"))
	if status != protocol.UpdateStatusDownloading && status != protocol.UpdateStatusApplying {
		return false
	}
	startedAt := device.GetDateTime("update_started_at").Time().UTC()
	if !startedAt.IsZero() && now.Sub(startedAt) > deviceUpdateTimeout {
		return false
	}
	return true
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
		if agentVer != "" && !strings.EqualFold(agentVer, "dev") && protocol.IsNewerVersion(latestVersion, agentVer) {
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
