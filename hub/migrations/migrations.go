package migrations

import (
	"fmt"
	"os"
	"strings"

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

	if changed {
		if err := app.Save(col); err != nil {
			return nil, fmt.Errorf("save users collection: %w", err)
		}
	}
	return col, nil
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
	addFieldIfMissing(&core.TextField{Name: "arch"})
	addFieldIfMissing(&core.TextField{Name: "agent_version"})
	addFieldIfMissing(&core.JSONField{Name: "active_tools"})
	addFieldIfMissing(&core.DateField{Name: "last_seen"})
	addFieldIfMissing(&core.BoolField{Name: "offline"})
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
	if addIndexIfMissing(col, "idx_usage_records_owner_tool", false, "owner, tool", "") {
		changed = true
	}
	if addIndexIfMissing(col, "idx_usage_records_owner_model", false, "owner, model", "") {
		changed = true
	}
	if addIndexIfMissing(col, "idx_usage_records_zero_cost", false, "model", "cost_usd <= 0") {
		changed = true
	}

	if changed {
		if err := app.Save(col); err != nil {
			return fmt.Errorf("save usage_records collection: %w", err)
		}
	}
	return nil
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
	return nil
}
