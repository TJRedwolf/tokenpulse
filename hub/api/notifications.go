package api

import (
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/TJRedwolf/tokenpulse/hub/auth"
	"github.com/TJRedwolf/tokenpulse/hub/notify"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

const (
	maxChannelsPerUser     = 10
	maxBudgetsPerUser      = 20
	maxReportsPerUser      = 10
	maxDeviceAlertsPerUser = 20
)

func requireUserAuth(e *core.RequestEvent) (*core.Record, error) {
	if e.Auth == nil || e.Auth.Collection() == nil || e.Auth.Collection().Name != "users" {
		return nil, e.UnauthorizedError("User authentication required.", nil)
	}
	return e.Auth, nil
}

func countOwnedRecords(app core.App, collection, ownerID string) (int, error) {
	var cnt int
	err := app.DB().NewQuery("SELECT COUNT(*) FROM " + collection + " WHERE owner = {:owner}").
		Bind(dbx.Params{"owner": ownerID}).
		Row(&cnt)
	return cnt, err
}

func validateOwnedChannels(app core.App, ownerID string, ids []string) ([]string, error) {
	if len(ids) > protocol.MaxNotifyChannelsLink {
		return nil, fmt.Errorf("at most %d channels can be linked", protocol.MaxNotifyChannelsLink)
	}
	out := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		rec, err := app.FindRecordById("notification_channels", id)
		if err != nil || rec == nil || rec.GetString("owner") != ownerID {
			return nil, fmt.Errorf("channel %q not found", id)
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out, nil
}

func validateScopePermission(e *core.RequestEvent, user *core.Record, scope, teamGroup string) (string, bool, error) {
	isAdmin := auth.IsAdmin(e)
	switch scope {
	case protocol.NotifyScopePersonal:
		return "", false, nil
	case protocol.NotifyScopeGlobal:
		if !isAdmin {
			return "", true, fmt.Errorf("only admins can create global rules")
		}
		return "", false, nil
	case protocol.NotifyScopeTeam:
		tg := strings.TrimSpace(teamGroup)
		if isAdmin {
			if tg == "" {
				return "", false, fmt.Errorf("team_group is required for team scope")
			}
			return tg, false, nil
		}
		userGroup := strings.TrimSpace(user.GetString("team_group"))
		if !user.GetBool("share_team_view") || userGroup == "" {
			return "", true, fmt.Errorf("enable team view sharing to create team rules")
		}
		if tg == "" {
			tg = userGroup
		}
		if tg != userGroup {
			return "", true, fmt.Errorf("you can only target your own team_group")
		}
		return tg, false, nil
	default:
		return "", false, fmt.Errorf("invalid scope %q", scope)
	}
}

func scopePermissionError(e *core.RequestEvent, forbidden bool, err error) error {
	if forbidden {
		return e.ForbiddenError(err.Error(), nil)
	}
	return e.BadRequestError(err.Error(), nil)
}

// --- Notification Channels ---

func channelRecordToDTO(rec *core.Record) protocol.NotificationChannelDTO {
	dto := protocol.NotificationChannelDTO{
		ID:         rec.Id,
		Name:       rec.GetString("name"),
		Type:       rec.GetString("type"),
		URLMasked:  notify.MaskURL(rec.GetString("url")),
		ChatID:     rec.GetString("chat_id"),
		SecretSet:  strings.TrimSpace(rec.GetString("secret")) != "",
		Enabled:    rec.GetBool("enabled"),
		LastStatus: rec.GetString("last_status"),
		LastError:  rec.GetString("last_error"),
	}
	if ts := rec.GetDateTime("last_sent_at").Time().UTC(); !ts.IsZero() {
		dto.LastSentAt = &ts
	}
	return dto
}

func handleListNotificationChannels(e *core.RequestEvent) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	user, err := requireUserAuth(e)
	if err != nil {
		return err
	}
	recs, err := e.App.FindRecordsByFilter("notification_channels", "owner = {:owner}", "name", 0, 0, map[string]any{"owner": user.Id})
	if err != nil {
		return e.InternalServerError("Failed to list notification channels.", err)
	}
	out := make([]protocol.NotificationChannelDTO, 0, len(recs))
	for _, r := range recs {
		out = append(out, channelRecordToDTO(r))
	}
	return e.JSON(http.StatusOK, out)
}

func handleCreateNotificationChannel(e *core.RequestEvent) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	user, err := requireUserAuth(e)
	if err != nil {
		return err
	}
	cnt, err := countOwnedRecords(e.App, "notification_channels", user.Id)
	if err != nil {
		return e.InternalServerError("Failed to check channel quota.", err)
	}
	if cnt >= maxChannelsPerUser {
		return e.BadRequestError(fmt.Sprintf("Channel limit reached (max %d).", maxChannelsPerUser), nil)
	}

	var req protocol.UpsertNotificationChannelRequest
	if err := e.BindBody(&req); err != nil {
		return e.BadRequestError("Invalid channel payload.", err)
	}

	name := ""
	if req.Name != nil {
		name = strings.TrimSpace(*req.Name)
	}
	if name == "" || utf8.RuneCountInString(name) > protocol.MaxNotifyNameLen {
		return e.BadRequestError(fmt.Sprintf("Channel name must be 1..%d characters.", protocol.MaxNotifyNameLen), nil)
	}
	chType := ""
	if req.Type != nil {
		chType = strings.TrimSpace(*req.Type)
	}
	if !protocol.IsValidNotificationChannelType(chType) {
		return e.BadRequestError("Unsupported channel type.", nil)
	}

	ch := notify.Channel{Type: chType}
	if req.URL != nil {
		ch.URL = strings.TrimSpace(*req.URL)
	}
	if req.ChatID != nil {
		ch.ChatID = strings.TrimSpace(*req.ChatID)
	}
	if req.Secret != nil {
		ch.Secret = strings.TrimSpace(*req.Secret)
	}
	switch ch.Type {
	case protocol.NotifyChannelTelegram:
		ch.URL = ""
	case protocol.NotifyChannelWeCom, protocol.NotifyChannelDiscord:
		ch.ChatID = ""
		ch.Secret = ""
	default:
		ch.ChatID = ""
	}

	if err := notify.ValidateChannel(ch, notify.AllowPrivateFromEnv()); err != nil {
		return e.BadRequestError(notify.SanitizeError(err, ch.Secret, ch.URL), nil)
	}

	col, err := e.App.FindCollectionByNameOrId("notification_channels")
	if err != nil {
		return e.InternalServerError("Notification channels collection not found.", err)
	}
	rec := core.NewRecord(col)
	rec.Set("owner", user.Id)
	rec.Set("name", name)
	rec.Set("type", chType)
	rec.Set("url", ch.URL)
	rec.Set("chat_id", ch.ChatID)
	rec.Set("secret", ch.Secret)
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	rec.Set("enabled", enabled)

	if err := e.App.Save(rec); err != nil {
		return e.InternalServerError("Failed to save notification channel.", err)
	}
	return e.JSON(http.StatusCreated, channelRecordToDTO(rec))
}

func handleUpdateNotificationChannel(e *core.RequestEvent) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	user, err := requireUserAuth(e)
	if err != nil {
		return err
	}
	rec, err := e.App.FindRecordById("notification_channels", e.Request.PathValue("id"))
	if err != nil || rec == nil || rec.GetString("owner") != user.Id {
		return e.NotFoundError("Notification channel not found.", nil)
	}

	var req protocol.UpsertNotificationChannelRequest
	if err := e.BindBody(&req); err != nil {
		return e.BadRequestError("Invalid channel payload.", err)
	}
	if req.Type != nil && strings.TrimSpace(*req.Type) != rec.GetString("type") {
		return e.BadRequestError("Channel type cannot be changed after creation.", nil)
	}

	name := rec.GetString("name")
	if req.Name != nil {
		name = strings.TrimSpace(*req.Name)
		if name == "" || utf8.RuneCountInString(name) > protocol.MaxNotifyNameLen {
			return e.BadRequestError(fmt.Sprintf("Channel name must be 1..%d characters.", protocol.MaxNotifyNameLen), nil)
		}
	}

	ch := channelRecordToNotify(rec)
	if req.URL != nil && ch.Type != protocol.NotifyChannelTelegram {
		ch.URL = strings.TrimSpace(*req.URL)
	}
	if req.ChatID != nil && ch.Type == protocol.NotifyChannelTelegram {
		ch.ChatID = strings.TrimSpace(*req.ChatID)
	}
	if req.Secret != nil {
		ch.Secret = strings.TrimSpace(*req.Secret)
	}
	switch ch.Type {
	case protocol.NotifyChannelTelegram:
		ch.URL = ""
	case protocol.NotifyChannelWeCom, protocol.NotifyChannelDiscord:
		ch.ChatID = ""
		ch.Secret = ""
	default:
		ch.ChatID = ""
	}

	if err := notify.ValidateChannel(ch, notify.AllowPrivateFromEnv()); err != nil {
		return e.BadRequestError(notify.SanitizeError(err, ch.Secret, ch.URL), nil)
	}

	rec.Set("name", name)
	rec.Set("url", ch.URL)
	rec.Set("chat_id", ch.ChatID)
	rec.Set("secret", ch.Secret)
	if req.Enabled != nil {
		rec.Set("enabled", *req.Enabled)
	}

	if err := e.App.Save(rec); err != nil {
		return e.InternalServerError("Failed to update notification channel.", err)
	}
	return e.JSON(http.StatusOK, channelRecordToDTO(rec))
}

func handleDeleteNotificationChannel(e *core.RequestEvent) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	user, err := requireUserAuth(e)
	if err != nil {
		return err
	}
	rec, err := e.App.FindRecordById("notification_channels", e.Request.PathValue("id"))
	if err != nil || rec == nil || rec.GetString("owner") != user.Id {
		return e.NotFoundError("Notification channel not found.", nil)
	}
	if err := e.App.Delete(rec); err != nil {
		return e.InternalServerError("Failed to delete notification channel.", err)
	}
	return e.NoContent(http.StatusNoContent)
}

func handleTestNotificationChannel(sender *notify.Sender) func(*core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		e.Response.Header().Set("Cache-Control", "no-store")
		user, err := requireUserAuth(e)
		if err != nil {
			return err
		}
		rec, err := e.App.FindRecordById("notification_channels", e.Request.PathValue("id"))
		if err != nil || rec == nil || rec.GetString("owner") != user.Id {
			return e.NotFoundError("Notification channel not found.", nil)
		}

		n := newNotifierWithSender(e.App, nil, sender)
		ch := channelRecordToNotify(rec)
		msg := notify.Message{
			Event:     "test",
			Locale:    "zh",
			Severity:  "ok",
			Title:     "[TokenPulse] 通知渠道测试 / Notification Test",
			CardTitle: "通知渠道测试 / Notification Test",
			Subtitle:  "TokenPulse",
			Fields: []notify.MessageField{
				{Label: "渠道 / Channel", Value: rec.GetString("name"), Short: true},
				{Label: "类型 / Type", Value: ch.Type, Code: true, Short: true},
			},
			Note: "这是一条测试消息，用于确认通知配置正常工作。 / This is a test message confirming your notification channel works.",
			Lines: []string{
				fmt.Sprintf("Channel / 渠道名称: %s (%s)", rec.GetString("name"), ch.Type),
				"This is a test message confirming your notification channel works. / 这是一条测试消息，用于确认通知配置正常工作。",
			},
			Link: n.dashboardLink(),
			Payload: map[string]any{
				"channel_id":   rec.Id,
				"channel_name": rec.GetString("name"),
				"channel_type": ch.Type,
			},
		}

		now := time.Now().UTC()
		if sendErr := n.sender.Send(e.Request.Context(), ch, msg); sendErr != nil {
			errMsg := notify.SanitizeError(sendErr, ch.Secret, ch.URL)
			_ = updateChannelDeliveryStatus(e.App, rec.Id, false, errMsg, now)
			return e.JSON(http.StatusOK, protocol.NotificationActionResponse{OK: false, Error: errMsg})
		}
		_ = updateChannelDeliveryStatus(e.App, rec.Id, true, "", now)
		return e.JSON(http.StatusOK, protocol.NotificationActionResponse{OK: true})
	}
}

// --- Budgets ---
