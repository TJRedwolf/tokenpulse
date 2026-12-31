package migrations

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

// Register attaches the startup schema migration hook and user default hooks to app.
func Register(app core.App) {
	app.OnBootstrap().BindFunc(func(e *core.BootstrapEvent) error {
		if err := e.Next(); err != nil {
			return err
		}
		if err := EnableWAL(e.App); err != nil {
			return err
		}
		return EnsureSchema(e.App)
	})

	app.OnRecordCreate("users").BindFunc(func(e *core.RecordEvent) error {
		if e.Record.GetString("role") == "" {
			e.Record.Set("role", "member")
		}
		return e.Next()
	})

	app.OnRecordCreateRequest("users").BindFunc(func(e *core.RecordRequestEvent) error {
		if !isAdminRecordRequest(e) {
			e.Record.Set("role", "member")
			e.Record.Set("team_group", "")
			e.Record.Set("share_team_view", false)
		}
		return e.Next()
	})

	app.OnRecordUpdateRequest("users").BindFunc(func(e *core.RecordRequestEvent) error {
		if !isAdminRecordRequest(e) {
			orig := e.Record.Original()
			if orig == nil {
				return e.ForbiddenError("Unable to verify user permissions.", nil)
			}
			if e.Record.GetString("role") != orig.GetString("role") ||
				e.Record.GetString("team_group") != orig.GetString("team_group") {
				return e.ForbiddenError("Only admins can modify role or team_group.", nil)
			}
		}
		return e.Next()
	})

	app.OnRecordAfterDeleteSuccess("devices").BindFunc(func(e *core.RecordEvent) error {
		for _, query := range []string{
			"DELETE FROM usage_hourly_rollups WHERE device = {:device}",
			"DELETE FROM usage_archived_keys WHERE device = {:device}",
		} {
			if _, err := e.App.DB().NewQuery(query).Bind(dbx.Params{"device": e.Record.Id}).Execute(); err != nil {
				return fmt.Errorf("cleanup deleted device %s: %w", e.Record.Id, err)
			}
		}
		if err := RemoveDeletedDeviceFromAlerts(e.App, e.Record.Id); err != nil {
			return fmt.Errorf("cleanup device_alerts for deleted device %s: %w", e.Record.Id, err)
		}
		return e.Next()
	})
}

// RemoveDeletedDeviceFromAlerts strips deviceID from every device_alerts.device_ids JSON array.
func RemoveDeletedDeviceFromAlerts(app core.App, deviceID string) error {
	if deviceID == "" {
		return nil
	}
	if _, err := app.FindCollectionByNameOrId("device_alerts"); err != nil {
		return nil
	}
	type alertRow struct {
		ID        string `db:"id"`
		DeviceIDs string `db:"device_ids"`
	}
	var rows []alertRow
	if err := app.DB().
		NewQuery("SELECT id, device_ids FROM device_alerts WHERE device_ids != '' AND device_ids != '[]' AND device_ids != 'null'").
		All(&rows); err != nil {
		return err
	}
	for _, row := range rows {
		if err := removeDeletedDeviceFromAlert(app.DB(), row.ID, row.DeviceIDs, deviceID); err != nil {
			return err
		}
	}
	return nil
}

func removeDeletedDeviceFromAlert(db dbx.Builder, alertID, rawIDs, deviceID string) error {
	const maxAttempts = 5
	for attempts := 0; ; attempts++ {
		var ids []string
		if err := json.Unmarshal([]byte(rawIDs), &ids); err != nil || len(ids) == 0 {
			return nil
		}
		filtered := make([]string, 0, len(ids))
		changed := false
		for _, id := range ids {
			if strings.TrimSpace(id) == deviceID {
				changed = true
				continue
			}
			filtered = append(filtered, id)
		}
		if !changed {
			return nil
		}
		if attempts == maxAttempts {
			return fmt.Errorf("device_alerts %s changed during all %d cleanup attempts", alertID, maxAttempts)
		}
		encoded, err := json.Marshal(filtered)
		if err != nil {
			return err
		}
		// An empty selection normally means all devices. Never broaden an explicit rule.
		query := "UPDATE device_alerts SET device_ids = {:device_ids}"
		if len(filtered) == 0 {
			query += ", enabled = 0"
		}
		result, err := db.NewQuery(query + " WHERE id = {:id} AND device_ids = {:old_device_ids}").
			Bind(dbx.Params{"device_ids": string(encoded), "id": alertID, "old_device_ids": rawIDs}).
			Execute()
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n > 0 {
			return err
		}

		// A concurrent edit or deletion invalidated the selection. Recheck before retrying.
		err = db.NewQuery("SELECT COALESCE(device_ids, '') FROM device_alerts WHERE id = {:id}").
			Bind(dbx.Params{"id": alertID}).Row(&rawIDs)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func isAdminRecordRequest(e *core.RecordRequestEvent) bool {
	if e.HasSuperuserAuth() {
		return true
	}
	if e.Auth == nil {
		return false
	}
	return strings.EqualFold(e.Auth.GetString("role"), "admin")
}

func addIndexIfMissing(col *core.Collection, name string, unique bool, columnsExpr, optWhereExpr string) bool {
	if col.GetIndex(name) != "" {
		return false
	}
	col.AddIndex(name, unique, columnsExpr, optWhereExpr)
	return true
}

// EnableWAL configures SQLite Write-Ahead Logging for concurrent read/write performance.
func EnableWAL(app core.App) error {
	if _, err := app.DB().NewQuery("PRAGMA journal_mode=WAL;").Execute(); err != nil {
		return fmt.Errorf("enable WAL mode: %w", err)
	}
	return nil
}

// EnsureSchema idempotently creates or updates all TokenPulse PocketBase collections.
func EnsureSchema(app core.App) error {
	usersCol, err := ensureUsersFields(app)
	if err != nil {
		return err
	}
	if err := ensureProfilePagesCollection(app, usersCol.Id); err != nil {
		return err
	}
	devicesCol, err := ensureDevicesCollection(app, usersCol.Id)
	if err != nil {
		return err
	}
	if err := ensureUsageRecordsCollection(app, devicesCol.Id, usersCol.Id); err != nil {
		return err
	}
	if err := ensureModelPricesCollection(app); err != nil {
		return err
	}
	if err := ensureUsageHourlyRollupsTable(app); err != nil {
		return err
	}
	if err := migrateReportedCosts(app); err != nil {
		return fmt.Errorf("migrate reported_cost_usd: %w", err)
	}
	channelsCol, err := ensureNotificationChannelsCollection(app, usersCol.Id)
	if err != nil {
		return err
	}
	if err := ensureBudgetsCollection(app, usersCol.Id, channelsCol.Id); err != nil {
		return err
	}
	if err := ensureReportSchedulesCollection(app, usersCol.Id, channelsCol.Id); err != nil {
		return err
	}
	if err := ensureDeviceAlertsCollection(app, usersCol.Id, channelsCol.Id); err != nil {
		return err
	}
	if err := ensureRateLimits(app); err != nil {
		return err
	}
	return nil
}

func isRateLimitEnabled() bool {
	raw := strings.TrimSpace(strings.ToLower(os.Getenv("TOKENPULSE_RATE_LIMIT")))
	return raw != "false" && raw != "0" && raw != "no"
}

func isDefaultPBRateLimitRules(rules []core.RateLimitRule) bool {
	defaultRules := []core.RateLimitRule{
		{Label: "*:auth", MaxRequests: 2, Duration: 3},
		{Label: "*:create", MaxRequests: 20, Duration: 5},
		{Label: "/api/batch", MaxRequests: 3, Duration: 1},
		{Label: "/api/", MaxRequests: 300, Duration: 10},
	}
	return slices.Equal(rules, defaultRules)
}

func ensureRateLimits(app core.App) error {
	if !isRateLimitEnabled() {
		return nil
	}
	settings := app.Settings()
	if settings == nil || settings.RateLimits.Enabled {
		return nil
	}
	if len(settings.RateLimits.Rules) != 0 && !isDefaultPBRateLimitRules(settings.RateLimits.Rules) {
		return nil
	}
	settings.RateLimits.Rules = []core.RateLimitRule{
		{Label: "*:auth", MaxRequests: 10, Duration: 60},
		{Label: "*:requestPasswordReset", MaxRequests: 5, Duration: 60},
		{Label: "*:create", MaxRequests: 20, Duration: 60},
		{Label: "/api/batch", MaxRequests: 3, Duration: 1},
	}
	settings.RateLimits.Enabled = true
	if err := app.Save(settings); err != nil {
		return fmt.Errorf("enable PocketBase rate limits: %w", err)
	}
	return nil
}

func isSignupAllowed() bool {
	raw := strings.TrimSpace(strings.ToLower(os.Getenv("TOKENPULSE_ALLOW_SIGNUP")))
	return raw == "true" || raw == "1" || raw == "yes"
}

func ensureUsersFields(app core.App) (*core.Collection, error) {
	col, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		return nil, fmt.Errorf("find users collection: %w", err)
	}

	changed := false
	if col.Fields.GetByName("role") == nil {
		col.Fields.Add(&core.SelectField{
			Name:      "role",
			Values:    []string{"admin", "member"},
			MaxSelect: 1,
		})
		changed = true
	}
	if col.Fields.GetByName("team_group") == nil {
		col.Fields.Add(&core.TextField{
			Name: "team_group",
		})
		changed = true
	}
	if col.Fields.GetByName("share_team_view") == nil {
		col.Fields.Add(&core.BoolField{
			Name: "share_team_view",
		})
		changed = true
	}
	if col.Fields.GetByName("project_aliases") == nil {
		col.Fields.Add(&core.JSONField{
			Name:    "project_aliases",
			Hidden:  true,
			MaxSize: 16384,
		})
		changed = true
	}

	// Lock public self-registration by default unless TOKENPULSE_ALLOW_SIGNUP=true is explicitly set.
	if isSignupAllowed() {
		emptyRule := ""
		if col.CreateRule == nil || *col.CreateRule != emptyRule {
			col.CreateRule = &emptyRule
			changed = true
		}
	} else if col.CreateRule != nil {
		col.CreateRule = nil
		changed = true
	}

	// Disallow self-service account deletion via PocketBase records API.
	if col.DeleteRule != nil {
		col.DeleteRule = nil
		changed = true
	}
	// Tighten name field length and remove unused avatar upload field.
	if f, ok := col.Fields.GetByName("name").(*core.TextField); ok && f.Max != 128 {
		f.Max = 128
		changed = true
	}
	if col.Fields.GetByName("avatar") != nil {
		col.Fields.RemoveByName("avatar")
		changed = true
	}
	if col.OAuth2.MappedFields.AvatarURL == "avatar" {
		col.OAuth2.MappedFields.AvatarURL = ""
		changed = true
	}

	if addIndexIfMissing(col, "idx_users_team_share", false, "team_group, share_team_view", "") {
		changed = true
	}

	if changed {
		if err := app.Save(col); err != nil {
			return nil, fmt.Errorf("save users collection: %w", err)
		}
	}
	return col, nil
}

func ensureProfilePagesCollection(app core.App, usersColID string) error {
	col, err := app.FindCollectionByNameOrId("profile_pages")
	if err != nil {
		col = core.NewBaseCollection("profile_pages")
	}
	const usernamePattern = "^[a-z0-9][a-z0-9_-]{2,31}$"
	changed := false
	for _, field := range []core.Field{
		&core.RelationField{Name: "owner", CollectionId: usersColID, MaxSelect: 1, Required: true, CascadeDelete: true},
		&core.TextField{Name: "username", Required: true, Min: 3, Max: 32, Pattern: usernamePattern},
		&core.TextField{Name: "nickname", Max: 40},
		&core.TextField{Name: "bio", Max: 160},
		&core.TextField{Name: "website", Max: 200},
		&core.TextField{Name: "tz", Required: true, Max: 64},
		&core.BoolField{Name: "enabled"},
		&core.BoolField{Name: "overview"},
		&core.BoolField{Name: "stats"},
		&core.BoolField{Name: "heatmap"},
		&core.BoolField{Name: "tools"},
		&core.BoolField{Name: "models"},
		&core.BoolField{Name: "trend"},
		&core.BoolField{Name: "badge"},
		&core.TextField{Name: "badge_metrics", Max: 64},
		&core.TextField{Name: "breakdown_range", Max: 16},
		&core.BoolField{Name: "show_cost"},
		&core.TextField{Name: "theme", Max: 16},
		&core.TextField{Name: "skin", Max: 24},
		&core.TextField{Name: "accent", Max: 16},
		&core.BoolField{Name: "compact"},
		&core.BoolField{Name: "hide_border"},
		&core.BoolField{Name: "transparent_bg"},
	} {
		if col.Fields.GetByName(field.GetName()) == nil {
			col.Fields.Add(field)
			changed = true
		}
	}
	if f, ok := col.Fields.GetByName("username").(*core.TextField); ok {
		if f.Min != 3 || f.Max != 32 || f.Pattern != usernamePattern {
			f.Min = 3
			f.Max = 32
			f.Pattern = usernamePattern
			changed = true
		}
	}
	for _, field := range []string{"owner", "username"} {
		if addIndexIfMissing(col, "idx_profile_pages_"+field, true, field, "") {
			changed = true
		}
	}
	if changed {
		if err := app.Save(col); err != nil {
			return fmt.Errorf("save profile_pages collection: %w", err)
		}
	}
	return nil
}

func ensureDevicesCollection(app core.App, usersColID string) (*core.Collection, error) {
	col, err := app.FindCollectionByNameOrId("devices")
	isNew := err != nil
	if isNew {
		col = core.NewBaseCollection("devices")
	}

	changed := isNew
	addFieldIfMissing := func(f core.Field) {
		if col.Fields.GetByName(f.GetName()) == nil {
			col.Fields.Add(f)
			changed = true
		}
	}

	addFieldIfMissing(&core.TextField{Name: "name", Required: true})
	addFieldIfMissing(&core.RelationField{
		Name:         "owner",
		CollectionId: usersColID,
		MaxSelect:    1,
		Required:     true,
	})
	addFieldIfMissing(&core.TextField{Name: "group_name"})
	addFieldIfMissing(&core.JSONField{Name: "tags"})
	addFieldIfMissing(&core.TextField{Name: "token_hash", Hidden: true})
	addFieldIfMissing(&core.TextField{Name: "os"})
	addFieldIfMissing(&core.TextField{Name: "os_distro"})
	addFieldIfMissing(&core.TextField{Name: "arch"})
	addFieldIfMissing(&core.TextField{Name: "agent_version"})
	addFieldIfMissing(&core.JSONField{Name: "active_tools"})
	addFieldIfMissing(&core.JSONField{Name: "collection_health", Hidden: true})
	addFieldIfMissing(&core.DateField{Name: "last_seen"})
	addFieldIfMissing(&core.BoolField{Name: "offline"})
	addFieldIfMissing(&core.BoolField{Name: "disabled"})
	addFieldIfMissing(&core.TextField{Name: "deploy_mode"})
	addFieldIfMissing(&core.BoolField{Name: "can_self_update"})
	addFieldIfMissing(&core.TextField{Name: "desired_version"})
	addFieldIfMissing(&core.TextField{Name: "update_status"})
	addFieldIfMissing(&core.TextField{Name: "update_error"})
	addFieldIfMissing(&core.DateField{Name: "update_started_at"})

	if addIndexIfMissing(col, "idx_devices_token_hash", true, "token_hash", "token_hash != ''") {
		changed = true
	}
	if addIndexIfMissing(col, "idx_devices_owner", false, "owner", "") {
		changed = true
	}

	if changed {
		if err := app.Save(col); err != nil {
			return nil, fmt.Errorf("save devices collection: %w", err)
		}
	}
	return col, nil
}

func ensureUsageRecordsCollection(app core.App, devicesColID, usersColID string) error {
	col, err := app.FindCollectionByNameOrId("usage_records")
	isNew := err != nil
	if isNew {
		col = core.NewBaseCollection("usage_records")
	}

	// Persist the intent before Save can commit the new field. Existing installations
	// can legitimately have a reported zero alongside a positive Hub estimate.
	if _, err := app.DB().NewQuery(`CREATE TABLE IF NOT EXISTS usage_pending_migrations (
		name TEXT PRIMARY KEY
	) WITHOUT ROWID`).Execute(); err != nil {
		return fmt.Errorf("ensure usage_pending_migrations: %w", err)
	}
	if !isNew && col.Fields.GetByName("reported_cost_usd") == nil {
		if _, err := app.DB().NewQuery(`INSERT OR IGNORE INTO usage_pending_migrations (name)
			VALUES ('reported_cost_usd')`).Execute(); err != nil {
			return fmt.Errorf("mark reported_cost_usd migration pending: %w", err)
		}
	}
	changed := isNew
	addFieldIfMissing := func(f core.Field) {
		if col.Fields.GetByName(f.GetName()) == nil {
			col.Fields.Add(f)
			changed = true
		}
	}

	addFieldIfMissing(&core.TextField{Name: "dedup_key", Required: true})
	addFieldIfMissing(&core.RelationField{
		Name:          "device",
		CollectionId:  devicesColID,
		MaxSelect:     1,
		Required:      true,
		CascadeDelete: true,
	})
	if f, ok := col.Fields.GetByName("device").(*core.RelationField); ok && !f.CascadeDelete {
		f.CascadeDelete = true
		changed = true
	}
	addFieldIfMissing(&core.RelationField{
		Name:         "owner",
		CollectionId: usersColID,
		MaxSelect:    1,
		Required:     true,
	})
	addFieldIfMissing(&core.TextField{Name: "tool", Required: true})
	addFieldIfMissing(&core.TextField{Name: "model", Required: true})
	addFieldIfMissing(&core.NumberField{Name: "input_tokens", OnlyInt: true})
	addFieldIfMissing(&core.NumberField{Name: "output_tokens", OnlyInt: true})
	addFieldIfMissing(&core.NumberField{Name: "cache_read_tokens", OnlyInt: true})
	addFieldIfMissing(&core.NumberField{Name: "cache_write_tokens", OnlyInt: true})
	addFieldIfMissing(&core.TextField{Name: "project_hash"})
	addFieldIfMissing(&core.TextField{Name: "session_hash"})
	addFieldIfMissing(&core.NumberField{Name: "cost_usd"})
	addFieldIfMissing(&core.NumberField{Name: "reported_cost_usd"})
	addFieldIfMissing(&core.BoolField{Name: "cost_reported"})
	addFieldIfMissing(&core.DateField{Name: "recorded_at", Required: true})

	if col.GetIndex("idx_usage_records_dedup_key") != "" {
		col.RemoveIndex("idx_usage_records_dedup_key")
		changed = true
	}
	if addIndexIfMissing(col, "idx_usage_records_device_dedup", true, "device, dedup_key", "") {
		changed = true
	}
	if addIndexIfMissing(col, "idx_usage_records_recorded_at", false, "recorded_at", "") {
		changed = true
	}
	if addIndexIfMissing(col, "idx_usage_records_owner_recorded", false, "owner, recorded_at", "") {
		changed = true
	}
	if addIndexIfMissing(col, "idx_usage_records_device_recorded", false, "device, recorded_at", "") {
		changed = true
	}
	if addIndexIfMissing(col, "idx_usage_records_tool", false, "tool", "") {
		changed = true
	}
	if addIndexIfMissing(col, "idx_usage_records_model", false, "model", "") {
		changed = true
	}
	if col.GetIndex("idx_usage_records_owner_tool") != "" {
		col.RemoveIndex("idx_usage_records_owner_tool")
		changed = true
	}
	if col.GetIndex("idx_usage_records_owner_model") != "" {
		col.RemoveIndex("idx_usage_records_owner_model")
		changed = true
	}
	if addIndexIfMissing(col, "idx_usage_records_owner_tool_recorded", false, "owner, tool, recorded_at", "") {
		changed = true
	}
	if addIndexIfMissing(col, "idx_usage_records_owner_model_recorded", false, "owner, model, recorded_at", "") {
		changed = true
	}
	if addIndexIfMissing(col, "idx_usage_records_project_hash", false, "project_hash", "project_hash != ''") {
		changed = true
	}
	if addIndexIfMissing(col, "idx_usage_records_session_hash", false, "session_hash", "session_hash != ''") {
		changed = true
	}
	if existingZero := col.GetIndex("idx_usage_records_zero_cost"); existingZero == "" || strings.Contains(existingZero, "cost_reported") {
		if existingZero != "" {
			col.RemoveIndex("idx_usage_records_zero_cost")
		}
		col.AddIndex("idx_usage_records_zero_cost", false, "model, recorded_at", "cost_usd <= 0")
		changed = true
	}
	if existingZeroRec := col.GetIndex("idx_usage_records_zero_cost_recorded"); existingZeroRec == "" || strings.Contains(existingZeroRec, "cost_reported") {
		if existingZeroRec != "" {
			col.RemoveIndex("idx_usage_records_zero_cost_recorded")
		}
		col.AddIndex("idx_usage_records_zero_cost_recorded", false, "recorded_at, owner", "cost_usd <= 0")
		changed = true
	}

	if changed {
		if err := app.Save(col); err != nil {
			return fmt.Errorf("save usage_records collection: %w", err)
		}
	}
	return nil
}

// Run after the rollup triggers are installed. A failed copy rolls back the marker deletion too.
func migrateReportedCosts(app core.App) error {
	return app.RunInTransaction(func(tx core.App) error {
		result, err := tx.DB().NewQuery(`DELETE FROM usage_pending_migrations WHERE name = 'reported_cost_usd'`).Execute()
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n == 0 {
			return err
		}
		_, err = tx.DB().NewQuery(`
			UPDATE usage_records
			SET reported_cost_usd = cost_usd, cost_usd = 0
			WHERE cost_reported = 1
		`).Execute()
		return err
	})
}

func ensureModelPricesCollection(app core.App) error {
	col, err := app.FindCollectionByNameOrId("model_prices")
	isNew := err != nil
	if isNew {
		col = core.NewBaseCollection("model_prices")
	}

	changed := isNew
	addFieldIfMissing := func(f core.Field) {
		if col.Fields.GetByName(f.GetName()) == nil {
			col.Fields.Add(f)
			changed = true
		}
	}

	addFieldIfMissing(&core.TextField{Name: "model", Required: true})
	addFieldIfMissing(&core.NumberField{Name: "input_cost_per_token"})
	addFieldIfMissing(&core.NumberField{Name: "output_cost_per_token"})
	addFieldIfMissing(&core.NumberField{Name: "cache_read_cost_per_token"})
	addFieldIfMissing(&core.BoolField{Name: "cache_read_price_set"})
	addFieldIfMissing(&core.NumberField{Name: "cache_write_cost_per_token"})
	addFieldIfMissing(&core.SelectField{
		Name:      "source",
		Values:    []string{"litellm", "manual"},
		MaxSelect: 1,
	})
	addFieldIfMissing(&core.BoolField{Name: "is_override"})
	addFieldIfMissing(&core.DateField{Name: "updated_at"})

	if addIndexIfMissing(col, "idx_model_prices_model", true, "model", "") {
		changed = true
	}

	if changed {
		if err := app.Save(col); err != nil {
			return fmt.Errorf("save model_prices collection: %w", err)
		}
	}
	// Count committed mutations even when a temporary override leaves the catalog unchanged.
	if _, err := app.DB().NewQuery(`CREATE TABLE IF NOT EXISTS model_prices_version (
		id INTEGER PRIMARY KEY CHECK (id = 1),
		version INTEGER NOT NULL CHECK (typeof(version) = 'integer' AND version >= 0)
	) WITHOUT ROWID`).Execute(); err != nil {
		return fmt.Errorf("ensure model_prices_version: %w", err)
	}
	if _, err := app.DB().NewQuery(`INSERT OR IGNORE INTO model_prices_version (id, version) VALUES (1, 0)`).Execute(); err != nil {
		return fmt.Errorf("initialize model_prices_version: %w", err)
	}
	for _, event := range []string{"INSERT", "UPDATE", "DELETE"} {
		stmt := fmt.Sprintf(`CREATE TRIGGER IF NOT EXISTS model_prices_version_%s
			AFTER %s ON model_prices
			BEGIN
				UPDATE model_prices_version SET version = version + 1 WHERE id = 1;
			END`, strings.ToLower(event), event)
		if _, err := app.DB().NewQuery(stmt).Execute(); err != nil {
			return fmt.Errorf("ensure model_prices version trigger for %s: %w", event, err)
		}
	}
	return nil
}

func ensureUsageHourlyRollupsTable(app core.App) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS usage_archived_keys (
			device TEXT NOT NULL,
			dedup_key TEXT NOT NULL,
			PRIMARY KEY (device, dedup_key)
		) WITHOUT ROWID`,
		`CREATE TABLE IF NOT EXISTS usage_hourly_rollups (
			bucket_hour TEXT NOT NULL,
			device TEXT NOT NULL,
			owner TEXT NOT NULL,
			tool TEXT NOT NULL,
			model TEXT NOT NULL,
			input_tokens INTEGER NOT NULL DEFAULT 0,
			output_tokens INTEGER NOT NULL DEFAULT 0,
			cache_read_tokens INTEGER NOT NULL DEFAULT 0,
			cache_write_tokens INTEGER NOT NULL DEFAULT 0,
			cost_usd REAL NOT NULL DEFAULT 0,
			record_count INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (bucket_hour, device, owner, tool, model)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_usage_hourly_rollups_owner_hour ON usage_hourly_rollups (owner, bucket_hour)`,
		`CREATE INDEX IF NOT EXISTS idx_usage_hourly_rollups_device_hour ON usage_hourly_rollups (device, bucket_hour)`,
		`CREATE INDEX IF NOT EXISTS idx_usage_hourly_rollups_hour ON usage_hourly_rollups (bucket_hour)`,
		`CREATE INDEX IF NOT EXISTS idx_usage_hourly_rollups_owner_tool ON usage_hourly_rollups (owner, tool)`,
		`CREATE INDEX IF NOT EXISTS idx_usage_hourly_rollups_owner_model ON usage_hourly_rollups (owner, model)`,
		`CREATE INDEX IF NOT EXISTS idx_usage_hourly_rollups_tool_hour ON usage_hourly_rollups (tool, bucket_hour)`,
		`CREATE INDEX IF NOT EXISTS idx_usage_hourly_rollups_model_hour ON usage_hourly_rollups (model, bucket_hour)`,
		`CREATE TRIGGER IF NOT EXISTS usage_records_adjust_hourly_cost
		AFTER UPDATE OF cost_usd ON usage_records WHEN NEW.cost_usd != OLD.cost_usd
		BEGIN
			UPDATE usage_hourly_rollups SET cost_usd = MAX(0, cost_usd + (NEW.cost_usd - OLD.cost_usd))
			WHERE bucket_hour = substr(NEW.recorded_at, 1, 13) || ':00:00Z'
			AND device = NEW.device AND owner = NEW.owner AND tool = NEW.tool AND model = NEW.model;
		END`,
	}
	for _, stmt := range stmts {
		if _, err := app.DB().NewQuery(stmt).Execute(); err != nil {
			return fmt.Errorf("ensure usage_hourly_rollups: %w", err)
		}
	}

	// Only retention can establish these counts. A legacy cost of zero does not
	// distinguish free usage from an absent quote, so never backfill either one.
	columns, err := app.TableColumns("usage_hourly_rollups")
	if err != nil {
		return fmt.Errorf("inspect usage_hourly_rollups: %w", err)
	}
	for _, name := range []string{"archived_unpriced_tokens", "archived_free_tokens"} {
		if slices.Contains(columns, name) {
			continue
		}
		stmt := fmt.Sprintf("ALTER TABLE usage_hourly_rollups ADD COLUMN %s INTEGER NOT NULL DEFAULT 0 CHECK (%s >= 0)", name, name)
		if _, err := app.DB().NewQuery(stmt).Execute(); err != nil {
			return fmt.Errorf("add usage_hourly_rollups.%s: %w", name, err)
		}
	}

	// Idempotent one-time backfill when upgrading an existing database with usage_records.
	var rollupCnt, rawCnt int
	_ = app.DB().NewQuery("SELECT COUNT(*) FROM usage_hourly_rollups").Row(&rollupCnt)
	if rollupCnt == 0 {
		_ = app.DB().NewQuery("SELECT COUNT(*) FROM usage_records").Row(&rawCnt)
		if rawCnt > 0 {
			if _, err := app.DB().NewQuery(`
				INSERT INTO usage_hourly_rollups
					(bucket_hour, device, owner, tool, model, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, cost_usd, record_count)
				SELECT
					substr(recorded_at, 1, 13) || ':00:00Z' AS bucket_hour,
					device,
					owner,
					tool,
					model,
					COALESCE(SUM(COALESCE(input_tokens, 0)), 0),
					COALESCE(SUM(COALESCE(output_tokens, 0)), 0),
					COALESCE(SUM(COALESCE(cache_read_tokens, 0)), 0),
					COALESCE(SUM(COALESCE(cache_write_tokens, 0)), 0),
					COALESCE(SUM(COALESCE(cost_usd, 0)), 0),
					COUNT(*)
				FROM usage_records
				WHERE recorded_at != ''
				GROUP BY substr(recorded_at, 1, 13), device, owner, tool, model
			`).Execute(); err != nil {
				return fmt.Errorf("backfill usage_hourly_rollups: %w", err)
			}
		}
	}

	if _, err := app.DB().NewQuery(`CREATE TABLE IF NOT EXISTS usage_table_stats (
		id INTEGER PRIMARY KEY CHECK (id = 1),
		raw_count INTEGER NOT NULL DEFAULT 0,
		raw_cost_usd REAL NOT NULL DEFAULT 0,
		rollup_count INTEGER NOT NULL DEFAULT 0,
		rollup_cost_usd REAL NOT NULL DEFAULT 0
	) WITHOUT ROWID`).Execute(); err != nil {
		return fmt.Errorf("ensure usage_table_stats: %w", err)
	}

	statsTriggerStmts := []string{
		`CREATE TRIGGER IF NOT EXISTS usage_records_stats_insert
		AFTER INSERT ON usage_records
		BEGIN
			UPDATE usage_table_stats
			SET raw_count = raw_count + 1,
				raw_cost_usd = raw_cost_usd + COALESCE(NEW.cost_usd, 0)
			WHERE id = 1;
		END`,
		`CREATE TRIGGER IF NOT EXISTS usage_records_stats_delete
		AFTER DELETE ON usage_records
		BEGIN
			UPDATE usage_table_stats
			SET raw_count = MAX(0, raw_count - 1),
				raw_cost_usd = CASE WHEN raw_count <= 1 THEN 0 ELSE raw_cost_usd - COALESCE(OLD.cost_usd, 0) END
			WHERE id = 1;
		END`,
		`CREATE TRIGGER IF NOT EXISTS usage_records_stats_update
		AFTER UPDATE OF cost_usd ON usage_records WHEN COALESCE(NEW.cost_usd, 0) != COALESCE(OLD.cost_usd, 0)
		BEGIN
			UPDATE usage_table_stats
			SET raw_cost_usd = raw_cost_usd + (COALESCE(NEW.cost_usd, 0) - COALESCE(OLD.cost_usd, 0))
			WHERE id = 1;
		END`,
		`CREATE TRIGGER IF NOT EXISTS usage_hourly_rollups_stats_insert
		AFTER INSERT ON usage_hourly_rollups
		BEGIN
			UPDATE usage_table_stats
			SET rollup_count = rollup_count + COALESCE(NEW.record_count, 0),
				rollup_cost_usd = rollup_cost_usd + COALESCE(NEW.cost_usd, 0)
			WHERE id = 1;
		END`,
		`CREATE TRIGGER IF NOT EXISTS usage_hourly_rollups_stats_delete
		AFTER DELETE ON usage_hourly_rollups
		BEGIN
			UPDATE usage_table_stats
			SET rollup_count = MAX(0, rollup_count - COALESCE(OLD.record_count, 0)),
				rollup_cost_usd = CASE WHEN rollup_count <= COALESCE(OLD.record_count, 0) THEN 0 ELSE rollup_cost_usd - COALESCE(OLD.cost_usd, 0) END
			WHERE id = 1;
		END`,
		`CREATE TRIGGER IF NOT EXISTS usage_hourly_rollups_stats_update
		AFTER UPDATE OF record_count, cost_usd ON usage_hourly_rollups
		WHEN COALESCE(NEW.record_count, 0) != COALESCE(OLD.record_count, 0) OR COALESCE(NEW.cost_usd, 0) != COALESCE(OLD.cost_usd, 0)
		BEGIN
			UPDATE usage_table_stats
			SET rollup_count = MAX(0, rollup_count + (COALESCE(NEW.record_count, 0) - COALESCE(OLD.record_count, 0))),
				rollup_cost_usd = CASE
					WHEN rollup_count + (COALESCE(NEW.record_count, 0) - COALESCE(OLD.record_count, 0)) <= 0 THEN 0
					ELSE rollup_cost_usd + (COALESCE(NEW.cost_usd, 0) - COALESCE(OLD.cost_usd, 0))
				END
			WHERE id = 1;
		END`,
	}

	var hasStats int
	if err := app.DB().NewQuery("SELECT COUNT(*) FROM usage_table_stats WHERE id = 1").Row(&hasStats); err != nil {
		return fmt.Errorf("check usage_table_stats: %w", err)
	}
	if hasStats == 0 {
		if err := app.RunInTransaction(func(txApp core.App) error {
			for _, stmt := range statsTriggerStmts {
				if _, err := txApp.DB().NewQuery(stmt).Execute(); err != nil {
					return err
				}
			}
			_, err := txApp.DB().NewQuery(`
				INSERT INTO usage_table_stats (id, raw_count, raw_cost_usd, rollup_count, rollup_cost_usd)
				SELECT 1,
					(SELECT COUNT(*) FROM usage_records),
					(SELECT COALESCE(SUM(cost_usd), 0) FROM usage_records),
					(SELECT COALESCE(SUM(record_count), 0) FROM usage_hourly_rollups),
					(SELECT COALESCE(SUM(cost_usd), 0) FROM usage_hourly_rollups)
				WHERE NOT EXISTS (SELECT 1 FROM usage_table_stats WHERE id = 1)
			`).Execute()
			return err
		}); err != nil {
			return fmt.Errorf("initialize usage_table_stats: %w", err)
		}
	} else {
		for _, stmt := range statsTriggerStmts {
			if _, err := app.DB().NewQuery(stmt).Execute(); err != nil {
				return fmt.Errorf("ensure usage_table_stats triggers: %w", err)
			}
		}
	}
	return nil
}

func ensureNotificationChannelsCollection(app core.App, usersColID string) (*core.Collection, error) {
	col, err := app.FindCollectionByNameOrId("notification_channels")
	isNew := err != nil
	if isNew {
		col = core.NewBaseCollection("notification_channels")
	}

	channelTypes := []string{"webhook", "telegram", "feishu", "wecom", "dingtalk", "discord"}
	changed := isNew
	for _, field := range []core.Field{
		&core.RelationField{Name: "owner", CollectionId: usersColID, MaxSelect: 1, Required: true, CascadeDelete: true},
		&core.TextField{Name: "name", Required: true, Max: 64},
		&core.SelectField{Name: "type", Values: channelTypes, MaxSelect: 1, Required: true},
		&core.TextField{Name: "url", Max: 512, Hidden: true},
		&core.TextField{Name: "chat_id", Max: 64},
		&core.TextField{Name: "secret", Max: 256, Hidden: true},
		&core.BoolField{Name: "enabled"},
		&core.TextField{Name: "last_status", Max: 16},
		&core.TextField{Name: "last_error", Max: 200},
		&core.DateField{Name: "last_sent_at"},
	} {
		if col.Fields.GetByName(field.GetName()) == nil {
			col.Fields.Add(field)
			changed = true
		}
	}
	if f, ok := col.Fields.GetByName("type").(*core.SelectField); ok && !slices.Equal(f.Values, channelTypes) {
		f.Values = channelTypes
		changed = true
	}
	if addIndexIfMissing(col, "idx_notification_channels_owner", false, "owner", "") {
		changed = true
	}

	if changed {
		if err := app.Save(col); err != nil {
			return nil, fmt.Errorf("save notification_channels collection: %w", err)
		}
	}
	return col, nil
}

func ensureBudgetsCollection(app core.App, usersColID, channelsColID string) error {
	col, err := app.FindCollectionByNameOrId("budgets")
	isNew := err != nil
	if isNew {
		col = core.NewBaseCollection("budgets")
	}

	changed := isNew
	for _, field := range []core.Field{
		&core.RelationField{Name: "owner", CollectionId: usersColID, MaxSelect: 1, Required: true, CascadeDelete: true},
		&core.TextField{Name: "name", Required: true, Max: 64},
		&core.SelectField{Name: "scope", Values: []string{"personal", "team", "global"}, MaxSelect: 1, Required: true},
		&core.TextField{Name: "team_group", Max: 64},
		&core.SelectField{Name: "metric", Values: []string{"tokens", "cost"}, MaxSelect: 1, Required: true},
		&core.SelectField{Name: "period", Values: []string{"day", "week", "month"}, MaxSelect: 1, Required: true},
		&core.NumberField{Name: "limit_value", Required: true},
		&core.JSONField{Name: "thresholds"},
		&core.TextField{Name: "tz", Required: true, Max: 64},
		&core.SelectField{Name: "locale", Values: []string{"zh", "en"}, MaxSelect: 1},
		&core.RelationField{Name: "channels", CollectionId: channelsColID, MaxSelect: 10},
		&core.BoolField{Name: "enabled"},
		&core.TextField{Name: "alert_period", Max: 32},
		&core.NumberField{Name: "alert_level", OnlyInt: true},
		&core.TextField{Name: "last_error", Max: 200},
		&core.DateField{Name: "last_evaluated_at"},
	} {
		if col.Fields.GetByName(field.GetName()) == nil {
			col.Fields.Add(field)
			changed = true
		}
	}
	if addIndexIfMissing(col, "idx_budgets_owner", false, "owner", "") {
		changed = true
	}
	if addIndexIfMissing(col, "idx_budgets_enabled", false, "enabled", "") {
		changed = true
	}

	if changed {
		if err := app.Save(col); err != nil {
			return fmt.Errorf("save budgets collection: %w", err)
		}
	}
	return nil
}

func ensureReportSchedulesCollection(app core.App, usersColID, channelsColID string) error {
	col, err := app.FindCollectionByNameOrId("report_schedules")
	isNew := err != nil
	if isNew {
		col = core.NewBaseCollection("report_schedules")
	}

	frequencies := []string{"daily", "weekly", "monthly"}
	changed := isNew
	for _, field := range []core.Field{
		&core.RelationField{Name: "owner", CollectionId: usersColID, MaxSelect: 1, Required: true, CascadeDelete: true},
		&core.TextField{Name: "name", Required: true, Max: 64},
		&core.SelectField{Name: "scope", Values: []string{"personal", "team", "global"}, MaxSelect: 1, Required: true},
		&core.TextField{Name: "team_group", Max: 64},
		&core.SelectField{Name: "frequency", Values: frequencies, MaxSelect: 1, Required: true},
		&core.NumberField{Name: "hour", OnlyInt: true},
		&core.NumberField{Name: "weekday", OnlyInt: true},
		&core.NumberField{Name: "month_day", OnlyInt: true},
		&core.TextField{Name: "tz", Required: true, Max: 64},
		&core.BoolField{Name: "include_cost"},
		&core.SelectField{Name: "locale", Values: []string{"zh", "en"}, MaxSelect: 1, Required: true},
		&core.RelationField{Name: "channels", CollectionId: channelsColID, MaxSelect: 10},
		&core.BoolField{Name: "enabled"},
		&core.TextField{Name: "last_period", Max: 32},
		&core.DateField{Name: "last_sent_at"},
		&core.TextField{Name: "last_error", Max: 200},
	} {
		if col.Fields.GetByName(field.GetName()) == nil {
			col.Fields.Add(field)
			changed = true
		}
	}
	if f, ok := col.Fields.GetByName("frequency").(*core.SelectField); ok && !slices.Equal(f.Values, frequencies) {
		f.Values = frequencies
		changed = true
	}
	if addIndexIfMissing(col, "idx_report_schedules_owner", false, "owner", "") {
		changed = true
	}
	if addIndexIfMissing(col, "idx_report_schedules_enabled", false, "enabled", "") {
		changed = true
	}

	if changed {
		if err := app.Save(col); err != nil {
			return fmt.Errorf("save report_schedules collection: %w", err)
		}
	}
	return nil
}

func ensureDeviceAlertsCollection(app core.App, usersColID, channelsColID string) error {
	col, err := app.FindCollectionByNameOrId("device_alerts")
	isNew := err != nil
	if isNew {
		col = core.NewBaseCollection("device_alerts")
	}

	changed := isNew
	for _, field := range []core.Field{
		&core.RelationField{Name: "owner", CollectionId: usersColID, MaxSelect: 1, Required: true, CascadeDelete: true},
		&core.TextField{Name: "name", Required: true, Max: 64},
		&core.SelectField{Name: "scope", Values: []string{"personal", "global"}, MaxSelect: 1, Required: true},
		&core.JSONField{Name: "device_ids"},
		&core.NumberField{Name: "offline_minutes", OnlyInt: true},
		&core.BoolField{Name: "notify_recovery"},
		&core.BoolField{Name: "include_health_errors"},
		&core.TextField{Name: "tz", Required: true, Max: 64},
		&core.SelectField{Name: "locale", Values: []string{"zh", "en"}, MaxSelect: 1, Required: true},
		&core.RelationField{Name: "channels", CollectionId: channelsColID, MaxSelect: 10},
		&core.BoolField{Name: "enabled"},
		&core.JSONField{Name: "device_states", Hidden: true, MaxSize: 65536},
		&core.DateField{Name: "last_triggered_at"},
		&core.TextField{Name: "last_error", Max: 200},
	} {
		if col.Fields.GetByName(field.GetName()) == nil {
			col.Fields.Add(field)
			changed = true
		}
	}
	if addIndexIfMissing(col, "idx_device_alerts_owner", false, "owner", "") {
		changed = true
	}
	if addIndexIfMissing(col, "idx_device_alerts_enabled", false, "enabled", "") {
		changed = true
	}

	if changed {
		if err := app.Save(col); err != nil {
			return fmt.Errorf("save device_alerts collection: %w", err)
		}
	}
	return nil
}
