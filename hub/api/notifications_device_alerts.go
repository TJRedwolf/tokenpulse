package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/TJRedwolf/tokenpulse/hub/auth"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

func validateDeviceAlertScope(e *core.RequestEvent, scope string) (bool, error) {
	switch scope {
	case protocol.NotifyScopePersonal:
		return false, nil
	case protocol.NotifyScopeGlobal:
		if !auth.IsAdmin(e) {
			return true, fmt.Errorf("only admins can create global device alerts")
		}
		return false, nil
	default:
		return false, fmt.Errorf("invalid device alert scope %q (must be personal or global)", scope)
	}
}

func validateTargetDeviceIDs(app core.App, ownerID, scope string, rawIDs []string) ([]string, error) {
	if len(rawIDs) > protocol.MaxDeviceAlertDevices {
		return nil, fmt.Errorf("at most %d devices can be targeted", protocol.MaxDeviceAlertDevices)
	}
	out := make([]string, 0, len(rawIDs))
	seen := make(map[string]struct{}, len(rawIDs))
	for _, raw := range rawIDs {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		dev, err := app.FindRecordById("devices", id)
		if err != nil || dev == nil {
			return nil, fmt.Errorf("device %q not found", id)
		}
		if scope == protocol.NotifyScopePersonal && dev.GetString("owner") != ownerID {
			return nil, fmt.Errorf("device %q not found", id)
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out, nil
}

func deviceAlertRecordToDTO(rec *core.Record) protocol.DeviceAlertDTO {
	deviceIDs := decodeStringSlice(rec.Get("device_ids"))
	if deviceIDs == nil {
		deviceIDs = []string{}
	}
	channelIDs := rec.GetStringSlice("channels")
	if channelIDs == nil {
		channelIDs = []string{}
	}
	locale := rec.GetString("locale")
	if locale != "en" {
		locale = "zh"
	}
	dto := protocol.DeviceAlertDTO{
		ID:                  rec.Id,
		Name:                rec.GetString("name"),
		Scope:               rec.GetString("scope"),
		DeviceIDs:           deviceIDs,
		OfflineMinutes:      rec.GetInt("offline_minutes"),
		NotifyRecovery:      rec.GetBool("notify_recovery"),
		IncludeHealthErrors: rec.GetBool("include_health_errors"),
		TZ:                  rec.GetString("tz"),
		Locale:              locale,
		ChannelIDs:          channelIDs,
		Enabled:             rec.GetBool("enabled"),
		LastError:           rec.GetString("last_error"),
	}
	if ts := rec.GetDateTime("last_triggered_at").Time().UTC(); !ts.IsZero() {
		dto.LastTriggeredAt = &ts
	}
	return dto
}

func handleListDeviceAlerts(e *core.RequestEvent) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	user, err := requireUserAuth(e)
	if err != nil {
		return err
	}
	recs, err := e.App.FindRecordsByFilter("device_alerts", "owner = {:owner}", "name", 0, 0, map[string]any{"owner": user.Id})
	if err != nil {
		return e.InternalServerError("Failed to list device alerts.", err)
	}
	out := make([]protocol.DeviceAlertDTO, 0, len(recs))
	for _, r := range recs {
		out = append(out, deviceAlertRecordToDTO(r))
	}
	return e.JSON(http.StatusOK, out)
}

func handleCreateDeviceAlert(e *core.RequestEvent) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	user, err := requireUserAuth(e)
	if err != nil {
		return err
	}
	cnt, err := countOwnedRecords(e.App, "device_alerts", user.Id)
	if err != nil {
		return e.InternalServerError("Failed to check device alert quota.", err)
	}
	if cnt >= maxDeviceAlertsPerUser {
		return e.BadRequestError(fmt.Sprintf("Device alert limit reached (max %d).", maxDeviceAlertsPerUser), nil)
	}

	var req protocol.UpsertDeviceAlertRequest
	if err := e.BindBody(&req); err != nil {
		return e.BadRequestError("Invalid device alert payload.", err)
	}

	dto := protocol.DeviceAlertDTO{
		Scope:               protocol.NotifyScopePersonal,
		DeviceIDs:           []string{},
		OfflineMinutes:      15,
		NotifyRecovery:      true,
		IncludeHealthErrors: true,
		TZ:                  "UTC",
		Locale:              "zh",
		ChannelIDs:          []string{},
		Enabled:             true,
	}
	if req.Name != nil {
		dto.Name = strings.TrimSpace(*req.Name)
	}
	if req.Scope != nil {
		dto.Scope = strings.TrimSpace(*req.Scope)
	}
	if req.OfflineMinutes != nil {
		dto.OfflineMinutes = *req.OfflineMinutes
	}
	if req.NotifyRecovery != nil {
		dto.NotifyRecovery = *req.NotifyRecovery
	}
	if req.IncludeHealthErrors != nil {
		dto.IncludeHealthErrors = *req.IncludeHealthErrors
	}
	if req.TZ != nil {
		dto.TZ = strings.TrimSpace(*req.TZ)
	}
	if req.Locale != nil {
		dto.Locale = strings.TrimSpace(*req.Locale)
	}
	if req.Enabled != nil {
		dto.Enabled = *req.Enabled
	}

	if forbidden, err := validateDeviceAlertScope(e, dto.Scope); err != nil {
		return scopePermissionError(e, forbidden, err)
	}
	devIDs, err := validateTargetDeviceIDs(e.App, user.Id, dto.Scope, req.DeviceIDs)
	if err != nil {
		return e.BadRequestError(err.Error(), nil)
	}
	dto.DeviceIDs = devIDs

	chIDs, err := validateOwnedChannels(e.App, user.Id, req.ChannelIDs)
	if err != nil {
		return e.BadRequestError(err.Error(), nil)
	}
	dto.ChannelIDs = chIDs

	if err := protocol.ValidateDeviceAlert(dto); err != nil {
		return e.BadRequestError(err.Error(), nil)
	}

	col, err := e.App.FindCollectionByNameOrId("device_alerts")
	if err != nil {
		return e.InternalServerError("Device alerts collection not found.", err)
	}
	rec := core.NewRecord(col)
	rec.Set("owner", user.Id)
	rec.Set("name", dto.Name)
	rec.Set("scope", dto.Scope)
	rec.Set("device_ids", dto.DeviceIDs)
	rec.Set("offline_minutes", dto.OfflineMinutes)
	rec.Set("notify_recovery", dto.NotifyRecovery)
	rec.Set("include_health_errors", dto.IncludeHealthErrors)
	rec.Set("tz", dto.TZ)
	rec.Set("locale", dto.Locale)
	rec.Set("channels", dto.ChannelIDs)
	rec.Set("enabled", dto.Enabled)

	if err := e.App.Save(rec); err != nil {
		return e.InternalServerError("Failed to create device alert.", err)
	}
	return e.JSON(http.StatusCreated, deviceAlertRecordToDTO(rec))
}

func handleUpdateDeviceAlert(e *core.RequestEvent) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	user, err := requireUserAuth(e)
	if err != nil {
		return err
	}
	rec, err := e.App.FindRecordById("device_alerts", e.Request.PathValue("id"))
	if err != nil || rec == nil || rec.GetString("owner") != user.Id {
		return e.NotFoundError("Device alert not found.", nil)
	}

	var req protocol.UpsertDeviceAlertRequest
	if err := e.BindBody(&req); err != nil {
		return e.BadRequestError("Invalid device alert payload.", err)
	}

	dto := deviceAlertRecordToDTO(rec)
	resetStates := false
	clearErr := false
	if req.Name != nil {
		dto.Name = strings.TrimSpace(*req.Name)
	}
	if req.Scope != nil && strings.TrimSpace(*req.Scope) != dto.Scope {
		dto.Scope = strings.TrimSpace(*req.Scope)
		resetStates = true
	}
	if req.OfflineMinutes != nil {
		dto.OfflineMinutes = *req.OfflineMinutes
	}
	if req.NotifyRecovery != nil {
		dto.NotifyRecovery = *req.NotifyRecovery
	}
	if req.IncludeHealthErrors != nil {
		dto.IncludeHealthErrors = *req.IncludeHealthErrors
	}
	if req.TZ != nil {
		dto.TZ = strings.TrimSpace(*req.TZ)
	}
	if req.Locale != nil {
		dto.Locale = strings.TrimSpace(*req.Locale)
	}
	if req.Enabled != nil {
		dto.Enabled = *req.Enabled
		clearErr = true
	}

	if forbidden, err := validateDeviceAlertScope(e, dto.Scope); err != nil {
		return scopePermissionError(e, forbidden, err)
	}
	if req.DeviceIDs != nil {
		devIDs, err := validateTargetDeviceIDs(e.App, user.Id, dto.Scope, req.DeviceIDs)
		if err != nil {
			return e.BadRequestError(err.Error(), nil)
		}
		dto.DeviceIDs = devIDs
	} else {
		// Drop IDs of devices that were deleted since the rule was created, then
		// re-validate surviving devices (preserving global -> personal scope enforcement).
		surviving := make([]string, 0, len(dto.DeviceIDs))
		for _, rawID := range dto.DeviceIDs {
			id := strings.TrimSpace(rawID)
			if id == "" {
				continue
			}
			if dev, err := e.App.FindRecordById("devices", id); err == nil && dev != nil {
				surviving = append(surviving, id)
			}
		}
		devIDs, err := validateTargetDeviceIDs(e.App, user.Id, dto.Scope, surviving)
		if err != nil {
			return e.BadRequestError(err.Error(), nil)
		}
		dto.DeviceIDs = devIDs
	}
	if req.ChannelIDs != nil {
		chIDs, err := validateOwnedChannels(e.App, user.Id, req.ChannelIDs)
		if err != nil {
			return e.BadRequestError(err.Error(), nil)
		}
		dto.ChannelIDs = chIDs
		clearErr = true
	}

	if err := protocol.ValidateDeviceAlert(dto); err != nil {
		return e.BadRequestError(err.Error(), nil)
	}

	devIDsJSON, err := json.Marshal(nonNilStrings(dto.DeviceIDs))
	if err != nil {
		return e.InternalServerError("Failed to encode device IDs.", err)
	}
	chIDsJSON, err := json.Marshal(nonNilStrings(dto.ChannelIDs))
	if err != nil {
		return e.InternalServerError("Failed to encode channels.", err)
	}

	// Column-level UPDATE avoids overwriting concurrent background evaluator state
	// (device_states, last_triggered_at, last_error) when not explicitly resetting.
	setClauses := []string{
		"name = {:name}",
		"scope = {:scope}",
		"device_ids = {:device_ids}",
		"offline_minutes = {:offline_minutes}",
		"notify_recovery = {:notify_recovery}",
		"include_health_errors = {:include_health_errors}",
		"tz = {:tz}",
		"locale = {:locale}",
		"channels = {:channels}",
		"enabled = {:enabled}",
	}
	params := dbx.Params{
		"id":                    rec.Id,
		"name":                  dto.Name,
		"scope":                 dto.Scope,
		"device_ids":            string(devIDsJSON),
		"offline_minutes":       dto.OfflineMinutes,
		"notify_recovery":       dto.NotifyRecovery,
		"include_health_errors": dto.IncludeHealthErrors,
		"tz":                    dto.TZ,
		"locale":                dto.Locale,
		"channels":              string(chIDsJSON),
		"enabled":               dto.Enabled,
	}
	if resetStates || !slices.Equal(decodeStringSlice(rec.Get("device_ids")), dto.DeviceIDs) {
		// This collection has no updated column. Advance a version inside the
		// hidden state atomically, even if a scope reset clears an empty map.
		base := "COALESCE(NULLIF(device_states, 'null'), '{}')"
		if resetStates {
			base = "'{}'"
		}
		setClauses = append(setClauses, `device_states = json_set(`+base+`, '$._reset',
			json_object('version', COALESCE(json_extract(device_states, '$._reset.version'), 0) + 1))`)
	}
	if resetStates || clearErr {
		setClauses = append(setClauses, "last_error = {:last_error}")
		params["last_error"] = ""
	}

	query := "UPDATE device_alerts SET " + strings.Join(setClauses, ", ") + " WHERE id = {:id}"
	if _, err := e.App.DB().NewQuery(query).Bind(params).Execute(); err != nil {
		return e.InternalServerError("Failed to update device alert.", err)
	}
	if refreshed, err := e.App.FindRecordById("device_alerts", rec.Id); err == nil && refreshed != nil {
		rec = refreshed
	}
	return e.JSON(http.StatusOK, deviceAlertRecordToDTO(rec))
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func handleDeleteDeviceAlert(e *core.RequestEvent) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	user, err := requireUserAuth(e)
	if err != nil {
		return err
	}
	rec, err := e.App.FindRecordById("device_alerts", e.Request.PathValue("id"))
	if err != nil || rec == nil || rec.GetString("owner") != user.Id {
		return e.NotFoundError("Device alert not found.", nil)
	}
	if err := e.App.Delete(rec); err != nil {
		return e.InternalServerError("Failed to delete device alert.", err)
	}
	return e.NoContent(http.StatusNoContent)
}
