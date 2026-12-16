package api

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/TJRedwolf/tokenpulse/hub/auth"
	"github.com/TJRedwolf/tokenpulse/hub/notify"
	"github.com/TJRedwolf/tokenpulse/hub/pricing"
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

func budgetRecordToDTO(rec *core.Record) protocol.BudgetDTO {
	thresholds := decodeIntSlice(rec.Get("thresholds"))
	if thresholds == nil {
		thresholds = []int{}
	}
	channelIDs := rec.GetStringSlice("channels")
	if channelIDs == nil {
		channelIDs = []string{}
	}
	locale := rec.GetString("locale")
	if locale != "en" {
		locale = "zh"
	}
	return protocol.BudgetDTO{
		ID:         rec.Id,
		Name:       rec.GetString("name"),
		Scope:      rec.GetString("scope"),
		TeamGroup:  rec.GetString("team_group"),
		Metric:     rec.GetString("metric"),
		Period:     rec.GetString("period"),
		Limit:      rec.GetFloat("limit_value"),
		Thresholds: thresholds,
		TZ:         rec.GetString("tz"),
		Locale:     locale,
		ChannelIDs: channelIDs,
		Enabled:    rec.GetBool("enabled"),
		LastError:  rec.GetString("last_error"),
	}
}

func handleListBudgets(e *core.RequestEvent) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	user, err := requireUserAuth(e)
	if err != nil {
		return err
	}
	recs, err := e.App.FindRecordsByFilter("budgets", "owner = {:owner}", "name", 0, 0, map[string]any{"owner": user.Id})
	if err != nil {
		return e.InternalServerError("Failed to list budgets.", err)
	}
	out := make([]protocol.BudgetDTO, 0, len(recs))
	for _, r := range recs {
		out = append(out, budgetRecordToDTO(r))
	}
	return e.JSON(http.StatusOK, out)
}

func handleCreateBudget(e *core.RequestEvent) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	user, err := requireUserAuth(e)
	if err != nil {
		return err
	}
	cnt, err := countOwnedRecords(e.App, "budgets", user.Id)
	if err != nil {
		return e.InternalServerError("Failed to check budget quota.", err)
	}
	if cnt >= maxBudgetsPerUser {
		return e.BadRequestError(fmt.Sprintf("Budget limit reached (max %d).", maxBudgetsPerUser), nil)
	}

	var req protocol.UpsertBudgetRequest
	if err := e.BindBody(&req); err != nil {
		return e.BadRequestError("Invalid budget payload.", err)
	}

	dto := protocol.BudgetDTO{
		Scope:      protocol.NotifyScopePersonal,
		Metric:     protocol.BudgetMetricCost,
		Period:     protocol.BudgetPeriodMonth,
		Thresholds: []int{80, 100},
		TZ:         "UTC",
		Locale:     "zh",
		Enabled:    true,
	}
	if req.Name != nil {
		dto.Name = strings.TrimSpace(*req.Name)
	}
	if req.Scope != nil {
		dto.Scope = strings.TrimSpace(*req.Scope)
	}
	if req.TeamGroup != nil {
		dto.TeamGroup = strings.TrimSpace(*req.TeamGroup)
	}
	if req.Metric != nil {
		dto.Metric = strings.TrimSpace(*req.Metric)
	}
	if req.Period != nil {
		dto.Period = strings.TrimSpace(*req.Period)
	}
	if req.Limit != nil {
		dto.Limit = *req.Limit
	}
	if req.Thresholds != nil {
		dto.Thresholds = req.Thresholds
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

	tg, forbidden, err := validateScopePermission(e, user, dto.Scope, dto.TeamGroup)
	if err != nil {
		return scopePermissionError(e, forbidden, err)
	}
	dto.TeamGroup = tg

	chIDs, err := validateOwnedChannels(e.App, user.Id, req.ChannelIDs)
	if err != nil {
		return e.BadRequestError(err.Error(), nil)
	}
	dto.ChannelIDs = chIDs

	if err := protocol.ValidateBudget(dto); err != nil {
		return e.BadRequestError(err.Error(), nil)
	}
	thresholds, err := protocol.NormalizeThresholds(dto.Thresholds)
	if err != nil {
		return e.BadRequestError(err.Error(), nil)
	}

	col, err := e.App.FindCollectionByNameOrId("budgets")
	if err != nil {
		return e.InternalServerError("Budgets collection not found.", err)
	}
	rec := core.NewRecord(col)
	rec.Set("owner", user.Id)
	rec.Set("name", dto.Name)
	rec.Set("scope", dto.Scope)
	rec.Set("team_group", dto.TeamGroup)
	rec.Set("metric", dto.Metric)
	rec.Set("period", dto.Period)
	rec.Set("limit_value", dto.Limit)
	rec.Set("thresholds", thresholds)
	rec.Set("tz", dto.TZ)
	rec.Set("locale", dto.Locale)
	rec.Set("channels", dto.ChannelIDs)
	rec.Set("enabled", dto.Enabled)

	if err := e.App.Save(rec); err != nil {
		return e.InternalServerError("Failed to create budget.", err)
	}
	return e.JSON(http.StatusCreated, budgetRecordToDTO(rec))
}

func handleUpdateBudget(e *core.RequestEvent) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	user, err := requireUserAuth(e)
	if err != nil {
		return err
	}
	rec, err := e.App.FindRecordById("budgets", e.Request.PathValue("id"))
	if err != nil || rec == nil || rec.GetString("owner") != user.Id {
		return e.NotFoundError("Budget not found.", nil)
	}

	var req protocol.UpsertBudgetRequest
	if err := e.BindBody(&req); err != nil {
		return e.BadRequestError("Invalid budget payload.", err)
	}

	dto := budgetRecordToDTO(rec)
	resetAlert := false
	if req.Name != nil {
		dto.Name = strings.TrimSpace(*req.Name)
	}
	if req.Scope != nil && strings.TrimSpace(*req.Scope) != dto.Scope {
		dto.Scope = strings.TrimSpace(*req.Scope)
		resetAlert = true
	}
	if req.TeamGroup != nil && strings.TrimSpace(*req.TeamGroup) != dto.TeamGroup {
		dto.TeamGroup = strings.TrimSpace(*req.TeamGroup)
		resetAlert = true
	}
	if req.Metric != nil && strings.TrimSpace(*req.Metric) != dto.Metric {
		dto.Metric = strings.TrimSpace(*req.Metric)
		resetAlert = true
	}
	if req.Period != nil && strings.TrimSpace(*req.Period) != dto.Period {
		dto.Period = strings.TrimSpace(*req.Period)
		resetAlert = true
	}
	if req.Limit != nil && *req.Limit != dto.Limit {
		dto.Limit = *req.Limit
		resetAlert = true
	}
	if req.Thresholds != nil {
		dto.Thresholds = req.Thresholds
	}
	if req.TZ != nil && strings.TrimSpace(*req.TZ) != dto.TZ {
		dto.TZ = strings.TrimSpace(*req.TZ)
		resetAlert = true
	}
	if req.Locale != nil {
		dto.Locale = strings.TrimSpace(*req.Locale)
	}
	clearErr := false
	if req.Enabled != nil {
		dto.Enabled = *req.Enabled
		clearErr = true
	}
	if req.ChannelIDs != nil {
		chIDs, err := validateOwnedChannels(e.App, user.Id, req.ChannelIDs)
		if err != nil {
			return e.BadRequestError(err.Error(), nil)
		}
		dto.ChannelIDs = chIDs
		clearErr = true
	}

	tg, forbidden, err := validateScopePermission(e, user, dto.Scope, dto.TeamGroup)
	if err != nil {
		return scopePermissionError(e, forbidden, err)
	}
	dto.TeamGroup = tg

	if err := protocol.ValidateBudget(dto); err != nil {
		return e.BadRequestError(err.Error(), nil)
	}
	thresholds, err := protocol.NormalizeThresholds(dto.Thresholds)
	if err != nil {
		return e.BadRequestError(err.Error(), nil)
	}

	rec.Set("name", dto.Name)
	rec.Set("scope", dto.Scope)
	rec.Set("team_group", dto.TeamGroup)
	rec.Set("metric", dto.Metric)
	rec.Set("period", dto.Period)
	rec.Set("limit_value", dto.Limit)
	rec.Set("thresholds", thresholds)
	rec.Set("tz", dto.TZ)
	rec.Set("locale", dto.Locale)
	rec.Set("channels", dto.ChannelIDs)
	rec.Set("enabled", dto.Enabled)
	if resetAlert {
		rec.Set("alert_period", "")
		rec.Set("alert_level", 0)
		rec.Set("last_error", "")
	} else if clearErr {
		rec.Set("last_error", "")
	}

	if err := e.App.Save(rec); err != nil {
		return e.InternalServerError("Failed to update budget.", err)
	}
	return e.JSON(http.StatusOK, budgetRecordToDTO(rec))
}

func handleDeleteBudget(e *core.RequestEvent) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	user, err := requireUserAuth(e)
	if err != nil {
		return err
	}
	rec, err := e.App.FindRecordById("budgets", e.Request.PathValue("id"))
	if err != nil || rec == nil || rec.GetString("owner") != user.Id {
		return e.NotFoundError("Budget not found.", nil)
	}
	if err := e.App.Delete(rec); err != nil {
		return e.InternalServerError("Failed to delete budget.", err)
	}
	return e.NoContent(http.StatusNoContent)
}

func canUserViewBudget(e *core.RequestEvent, user *core.Record, rec *core.Record) bool {
	if rec.GetString("owner") == user.Id {
		return true
	}
	isAdmin := auth.IsAdmin(e)
	switch rec.GetString("scope") {
	case protocol.NotifyScopeGlobal:
		return isAdmin
	case protocol.NotifyScopeTeam:
		if isAdmin {
			return true
		}
		tg := strings.TrimSpace(user.GetString("team_group"))
		return user.GetBool("share_team_view") && tg != "" && tg == strings.TrimSpace(rec.GetString("team_group"))
	default:
		return false
	}
}

func handleBudgetStatus(pricingSvc *pricing.Service) func(*core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		e.Response.Header().Set("Cache-Control", "no-store")
		user, err := requireUserAuth(e)
		if err != nil {
			return err
		}
		recs, err := e.App.FindRecordsByFilter("budgets", "enabled = true", "", 0, 0)
		if err != nil {
			return e.InternalServerError("Failed to list enabled budgets.", err)
		}

		n := newNotifierWithSender(e.App, pricingSvc, nil)
		now := time.Now().UTC()
		out := make([]protocol.BudgetStatus, 0, len(recs))
		for _, rec := range recs {
			if !canUserViewBudget(e, user, rec) {
				continue
			}
			limit := rec.GetFloat("limit_value")
			if limit <= 0 {
				continue
			}
			used, _, start, fullEnd, approx, err := n.computeBudgetUsage(e.Request.Context(), rec, now)
			if err != nil {
				continue
			}
			out = append(out, protocol.BudgetStatus{
				BudgetID:    rec.Id,
				Name:        rec.GetString("name"),
				Scope:       rec.GetString("scope"),
				TeamGroup:   rec.GetString("team_group"),
				Metric:      rec.GetString("metric"),
				Period:      rec.GetString("period"),
				Limit:       limit,
				Used:        used,
				Ratio:       used / limit,
				PeriodStart: start.UTC().Format(time.RFC3339),
				PeriodEnd:   fullEnd.UTC().Format(time.RFC3339),
				Approximate: approx,
			})
		}

		sort.Slice(out, func(i, j int) bool {
			if out[i].Ratio != out[j].Ratio {
				return out[i].Ratio > out[j].Ratio
			}
			return out[i].Name < out[j].Name
		})
		return e.JSON(http.StatusOK, out)
	}
}

// --- Report Schedules ---

func reportRecordToDTO(rec *core.Record) protocol.ReportScheduleDTO {
	channelIDs := rec.GetStringSlice("channels")
	if channelIDs == nil {
		channelIDs = []string{}
	}
	monthDay := rec.GetInt("month_day")
	if rec.GetString("frequency") == protocol.ReportFrequencyMonthly && monthDay == 0 {
		monthDay = 1
	}
	dto := protocol.ReportScheduleDTO{
		ID:          rec.Id,
		Name:        rec.GetString("name"),
		Scope:       rec.GetString("scope"),
		TeamGroup:   rec.GetString("team_group"),
		Frequency:   rec.GetString("frequency"),
		Hour:        rec.GetInt("hour"),
		Weekday:     rec.GetInt("weekday"),
		MonthDay:    monthDay,
		TZ:          rec.GetString("tz"),
		IncludeCost: rec.GetBool("include_cost"),
		Locale:      rec.GetString("locale"),
		ChannelIDs:  channelIDs,
		Enabled:     rec.GetBool("enabled"),
		LastError:   rec.GetString("last_error"),
	}
	if ts := rec.GetDateTime("last_sent_at").Time().UTC(); !ts.IsZero() {
		dto.LastSentAt = &ts
	}
	return dto
}

func handleListReportSchedules(e *core.RequestEvent) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	user, err := requireUserAuth(e)
	if err != nil {
		return err
	}
	recs, err := e.App.FindRecordsByFilter("report_schedules", "owner = {:owner}", "name", 0, 0, map[string]any{"owner": user.Id})
	if err != nil {
		return e.InternalServerError("Failed to list report schedules.", err)
	}
	out := make([]protocol.ReportScheduleDTO, 0, len(recs))
	for _, r := range recs {
		out = append(out, reportRecordToDTO(r))
	}
	return e.JSON(http.StatusOK, out)
}

func handleCreateReportSchedule(e *core.RequestEvent) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	user, err := requireUserAuth(e)
	if err != nil {
		return err
	}
	cnt, err := countOwnedRecords(e.App, "report_schedules", user.Id)
	if err != nil {
		return e.InternalServerError("Failed to check report schedule quota.", err)
	}
	if cnt >= maxReportsPerUser {
		return e.BadRequestError(fmt.Sprintf("Report schedule limit reached (max %d).", maxReportsPerUser), nil)
	}

	var req protocol.UpsertReportScheduleRequest
	if err := e.BindBody(&req); err != nil {
		return e.BadRequestError("Invalid report schedule payload.", err)
	}

	dto := protocol.ReportScheduleDTO{
		Scope:       protocol.NotifyScopePersonal,
		Frequency:   protocol.ReportFrequencyDaily,
		Hour:        9,
		Weekday:     1,
		MonthDay:    1,
		TZ:          "UTC",
		IncludeCost: true,
		Locale:      "zh",
		Enabled:     true,
	}
	if req.Name != nil {
		dto.Name = strings.TrimSpace(*req.Name)
	}
	if req.Scope != nil {
		dto.Scope = strings.TrimSpace(*req.Scope)
	}
	if req.TeamGroup != nil {
		dto.TeamGroup = strings.TrimSpace(*req.TeamGroup)
	}
	if req.Frequency != nil {
		dto.Frequency = strings.TrimSpace(*req.Frequency)
	}
	if req.Hour != nil {
		dto.Hour = *req.Hour
	}
	if req.Weekday != nil {
		dto.Weekday = *req.Weekday
	}
	if req.MonthDay != nil {
		dto.MonthDay = *req.MonthDay
	}
	if req.TZ != nil {
		dto.TZ = strings.TrimSpace(*req.TZ)
	}
	if req.IncludeCost != nil {
		dto.IncludeCost = *req.IncludeCost
	}
	if req.Locale != nil {
		dto.Locale = strings.TrimSpace(*req.Locale)
	}
	if req.Enabled != nil {
		dto.Enabled = *req.Enabled
	}

	tg, forbidden, err := validateScopePermission(e, user, dto.Scope, dto.TeamGroup)
	if err != nil {
		return scopePermissionError(e, forbidden, err)
	}
	dto.TeamGroup = tg

	chIDs, err := validateOwnedChannels(e.App, user.Id, req.ChannelIDs)
	if err != nil {
		return e.BadRequestError(err.Error(), nil)
	}
	dto.ChannelIDs = chIDs

	if err := protocol.ValidateReportSchedule(dto); err != nil {
		return e.BadRequestError(err.Error(), nil)
	}

	col, err := e.App.FindCollectionByNameOrId("report_schedules")
	if err != nil {
		return e.InternalServerError("Report schedules collection not found.", err)
	}
	rec := core.NewRecord(col)
	rec.Set("owner", user.Id)
	rec.Set("name", dto.Name)
	rec.Set("scope", dto.Scope)
	rec.Set("team_group", dto.TeamGroup)
	rec.Set("frequency", dto.Frequency)
	rec.Set("hour", dto.Hour)
	rec.Set("weekday", dto.Weekday)
	rec.Set("month_day", dto.MonthDay)
	rec.Set("tz", dto.TZ)
	rec.Set("include_cost", dto.IncludeCost)
	rec.Set("locale", dto.Locale)
	rec.Set("channels", dto.ChannelIDs)
	rec.Set("enabled", dto.Enabled)

	if err := e.App.Save(rec); err != nil {
		return e.InternalServerError("Failed to create report schedule.", err)
	}
	return e.JSON(http.StatusCreated, reportRecordToDTO(rec))
}

func handleUpdateReportSchedule(e *core.RequestEvent) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	user, err := requireUserAuth(e)
	if err != nil {
		return err
	}
	rec, err := e.App.FindRecordById("report_schedules", e.Request.PathValue("id"))
	if err != nil || rec == nil || rec.GetString("owner") != user.Id {
		return e.NotFoundError("Report schedule not found.", nil)
	}

	var req protocol.UpsertReportScheduleRequest
	if err := e.BindBody(&req); err != nil {
		return e.BadRequestError("Invalid report schedule payload.", err)
	}

	dto := reportRecordToDTO(rec)
	resetSchedule := false
	clearErr := false
	if req.Name != nil {
		dto.Name = strings.TrimSpace(*req.Name)
	}
	if req.Scope != nil && strings.TrimSpace(*req.Scope) != dto.Scope {
		dto.Scope = strings.TrimSpace(*req.Scope)
		resetSchedule = true
	}
	if req.TeamGroup != nil && strings.TrimSpace(*req.TeamGroup) != dto.TeamGroup {
		dto.TeamGroup = strings.TrimSpace(*req.TeamGroup)
		resetSchedule = true
	}
	if req.Frequency != nil && strings.TrimSpace(*req.Frequency) != dto.Frequency {
		dto.Frequency = strings.TrimSpace(*req.Frequency)
		resetSchedule = true
	}
	if req.Hour != nil {
		dto.Hour = *req.Hour
	}
	if req.Weekday != nil {
		dto.Weekday = *req.Weekday
	}
	if req.MonthDay != nil {
		dto.MonthDay = *req.MonthDay
	}
	if dto.Frequency == protocol.ReportFrequencyMonthly && dto.MonthDay == 0 {
		dto.MonthDay = 1
	}
	if req.TZ != nil && strings.TrimSpace(*req.TZ) != dto.TZ {
		dto.TZ = strings.TrimSpace(*req.TZ)
		resetSchedule = true
	}
	if req.IncludeCost != nil {
		dto.IncludeCost = *req.IncludeCost
	}
	if req.Locale != nil {
		dto.Locale = strings.TrimSpace(*req.Locale)
	}
	if req.Enabled != nil {
		dto.Enabled = *req.Enabled
		clearErr = true
	}
	if req.ChannelIDs != nil {
		chIDs, err := validateOwnedChannels(e.App, user.Id, req.ChannelIDs)
		if err != nil {
			return e.BadRequestError(err.Error(), nil)
		}
		dto.ChannelIDs = chIDs
		clearErr = true
	}

	tg, forbidden, err := validateScopePermission(e, user, dto.Scope, dto.TeamGroup)
	if err != nil {
		return scopePermissionError(e, forbidden, err)
	}
	dto.TeamGroup = tg

	if err := protocol.ValidateReportSchedule(dto); err != nil {
		return e.BadRequestError(err.Error(), nil)
	}

	rec.Set("name", dto.Name)
	rec.Set("scope", dto.Scope)
	rec.Set("team_group", dto.TeamGroup)
	rec.Set("frequency", dto.Frequency)
	rec.Set("hour", dto.Hour)
	rec.Set("weekday", dto.Weekday)
	rec.Set("month_day", dto.MonthDay)
	rec.Set("tz", dto.TZ)
	rec.Set("include_cost", dto.IncludeCost)
	rec.Set("locale", dto.Locale)
	rec.Set("channels", dto.ChannelIDs)
	rec.Set("enabled", dto.Enabled)
	if resetSchedule {
		rec.Set("last_period", "")
		rec.Set("last_error", "")
	} else if clearErr {
		rec.Set("last_error", "")
	}

	if err := e.App.Save(rec); err != nil {
		return e.InternalServerError("Failed to update report schedule.", err)
	}
	return e.JSON(http.StatusOK, reportRecordToDTO(rec))
}

func handleDeleteReportSchedule(e *core.RequestEvent) error {
	e.Response.Header().Set("Cache-Control", "no-store")
	user, err := requireUserAuth(e)
	if err != nil {
		return err
	}
	rec, err := e.App.FindRecordById("report_schedules", e.Request.PathValue("id"))
	if err != nil || rec == nil || rec.GetString("owner") != user.Id {
		return e.NotFoundError("Report schedule not found.", nil)
	}
	if err := e.App.Delete(rec); err != nil {
		return e.InternalServerError("Failed to delete report schedule.", err)
	}
	return e.NoContent(http.StatusNoContent)
}

func handleSendReportNow(pricingSvc *pricing.Service, sender *notify.Sender) func(*core.RequestEvent) error {
	return func(e *core.RequestEvent) error {
		e.Response.Header().Set("Cache-Control", "no-store")
		user, err := requireUserAuth(e)
		if err != nil {
			return err
		}
		rec, err := e.App.FindRecordById("report_schedules", e.Request.PathValue("id"))
		if err != nil || rec == nil || rec.GetString("owner") != user.Id {
			return e.NotFoundError("Report schedule not found.", nil)
		}

		n := newNotifierWithSender(e.App, pricingSvc, sender)
		now := time.Now().UTC()
		msg, err := n.buildReportMessage(e.Request.Context(), rec, now)
		if err != nil {
			return e.JSON(http.StatusOK, protocol.NotificationActionResponse{OK: false, Error: notify.SanitizeError(err)})
		}
		channelIDs := rec.GetStringSlice("channels")
		attempted, succeeded, firstErr := n.dispatchToChannels(e.Request.Context(), user.Id, channelIDs, msg)
		if attempted == 0 {
			return e.JSON(http.StatusOK, protocol.NotificationActionResponse{OK: false, Error: "no enabled notification channels linked"})
		}
		if succeeded == 0 {
			return e.JSON(http.StatusOK, protocol.NotificationActionResponse{OK: false, Error: firstErr})
		}
		return e.JSON(http.StatusOK, protocol.NotificationActionResponse{OK: true})
	}
}

// --- Device Health Alerts ---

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
		// Re-validate existing targeted device_ids if scope narrowed from global -> personal.
		devIDs, err := validateTargetDeviceIDs(e.App, user.Id, dto.Scope, dto.DeviceIDs)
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
	if resetStates {
		rec.Set("device_states", map[string]any{})
		rec.Set("last_error", "")
	} else if clearErr {
		rec.Set("last_error", "")
	}

	if err := e.App.Save(rec); err != nil {
		return e.InternalServerError("Failed to update device alert.", err)
	}
	return e.JSON(http.StatusOK, deviceAlertRecordToDTO(rec))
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
