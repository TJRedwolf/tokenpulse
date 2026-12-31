package migrations_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/TJRedwolf/tokenpulse/hub/migrations"
	"github.com/TJRedwolf/tokenpulse/hub/pricing"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"
)

const testPasswordHash = "$2a$10$.5Elh8fgxypNUWhpUUr/xOa2sZm0VIaE0qWuGGl9otUfobb46T1Pq"

func TestEnsureSchemaAndUserDefaults(t *testing.T) {
	app, err := tests.NewTestApp(t.TempDir())
	if err != nil {
		t.Fatalf("NewTestApp: %v", err)
	}
	defer app.Cleanup()

	if err := migrations.EnableWAL(app); err != nil {
		t.Fatalf("EnableWAL: %v", err)
	}
	if err := migrations.EnsureSchema(app); err != nil {
		t.Fatalf("EnsureSchema (first): %v", err)
	}
	// Idempotency check.
	if err := migrations.EnsureSchema(app); err != nil {
		t.Fatalf("EnsureSchema (second): %v", err)
	}

	for _, name := range []string{"users", "devices", "usage_records", "model_prices", "profile_pages", "notification_channels", "budgets", "report_schedules", "device_alerts"} {
		col, err := app.FindCollectionByNameOrId(name)
		if err != nil || col == nil {
			t.Fatalf("expected collection %q to exist, err=%v", name, err)
		}
	}

	for _, name := range []string{"notification_channels", "budgets", "report_schedules", "device_alerts"} {
		col, err := app.FindCollectionByNameOrId(name)
		if err != nil || col.ListRule != nil || col.ViewRule != nil || col.CreateRule != nil || col.UpdateRule != nil || col.DeleteRule != nil {
			t.Fatalf("%s must not be exposed through the records API", name)
		}
		ownerField, ok := col.Fields.GetByName("owner").(*core.RelationField)
		if !ok || !ownerField.CascadeDelete || !ownerField.Required {
			t.Fatalf("%s requires cascading owner relation", name)
		}
	}
	deviceAlertsCol, _ := app.FindCollectionByNameOrId("device_alerts")
	if statesField, ok := deviceAlertsCol.Fields.GetByName("device_states").(*core.JSONField); !ok || !statesField.Hidden {
		t.Fatalf("device_alerts.device_states must be a hidden JSONField")
	}
	channelsCol, _ := app.FindCollectionByNameOrId("notification_channels")
	for _, hiddenName := range []string{"url", "secret"} {
		f, ok := channelsCol.Fields.GetByName(hiddenName).(*core.TextField)
		if !ok || !f.Hidden {
			t.Fatalf("notification_channels.%s must be a hidden TextField", hiddenName)
		}
	}

	pages, err := app.FindCollectionByNameOrId("profile_pages")
	if err != nil || pages.ListRule != nil || pages.ViewRule != nil || pages.CreateRule != nil || pages.UpdateRule != nil || pages.DeleteRule != nil {
		t.Fatal("profile settings must not be exposed through the records API")
	}
	owner, ok := pages.Fields.GetByName("owner").(*core.RelationField)
	if !ok || !owner.CascadeDelete || !owner.Required || pages.GetIndex("idx_profile_pages_owner") == "" || pages.GetIndex("idx_profile_pages_username") == "" {
		t.Fatal("profile pages require an owner, cascading deletion and unique owner and username indexes")
	}
	for _, field := range []string{"website", "overview", "stats", "heatmap", "tools", "models", "trend", "badge", "badge_metrics", "breakdown_range", "show_cost", "theme", "skin", "accent", "compact", "hide_border", "transparent_bg"} {
		if pages.Fields.GetByName(field) == nil {
			t.Fatalf("expected profile_pages field %q to exist", field)
		}
	}

	// Verify standalone idx_usage_records_recorded_at exists and is restored idempotently on !isNew.
	usageCol, err := app.FindCollectionByNameOrId("usage_records")
	if err != nil {
		t.Fatalf("find usage_records: %v", err)
	}
	if usageCol.GetIndex("idx_usage_records_recorded_at") == "" {
		t.Fatalf("expected idx_usage_records_recorded_at to exist")
	}
	if usageCol.GetIndex("idx_usage_records_device_dedup") == "" {
		t.Fatalf("expected idx_usage_records_device_dedup to exist")
	}
	if usageCol.GetIndex("idx_usage_records_zero_cost") == "" {
		t.Fatalf("expected idx_usage_records_zero_cost to exist")
	}
	// Verify legacy global idx_usage_records_dedup_key is migrated to per-device composite index.
	usageCol.RemoveIndex("idx_usage_records_device_dedup")
	usageCol.AddIndex("idx_usage_records_dedup_key", true, "dedup_key", "")
	if err := app.Save(usageCol); err != nil {
		t.Fatalf("save legacy dedup index: %v", err)
	}
	usageCol.RemoveIndex("idx_usage_records_recorded_at")
	if err := app.Save(usageCol); err != nil {
		t.Fatalf("save usage_records without index: %v", err)
	}
	if err := migrations.EnsureSchema(app); err != nil {
		t.Fatalf("EnsureSchema after index removal: %v", err)
	}
	usageCol, _ = app.FindCollectionByNameOrId("usage_records")
	if usageCol.GetIndex("idx_usage_records_recorded_at") == "" {
		t.Fatalf("expected EnsureSchema to recreate missing idx_usage_records_recorded_at on existing collection")
	}
	if usageCol.GetIndex("idx_usage_records_dedup_key") != "" {
		t.Fatalf("expected legacy idx_usage_records_dedup_key to be removed")
	}
	if usageCol.GetIndex("idx_usage_records_device_dedup") == "" {
		t.Fatalf("expected idx_usage_records_device_dedup to be recreated")
	}

	usersCol, _ := app.FindCollectionByNameOrId("users")
	for _, field := range []string{"role", "team_group", "share_team_view", "project_aliases"} {
		if usersCol.Fields.GetByName(field) == nil {
			t.Fatalf("expected users field %q to exist", field)
		}
	}
	if usersCol.DeleteRule != nil {
		t.Fatalf("expected users.DeleteRule to be nil, got %q", *usersCol.DeleteRule)
	}
	if nameField, ok := usersCol.Fields.GetByName("name").(*core.TextField); !ok || nameField.Max != 128 {
		t.Fatalf("expected users.name to have Max=128, got %+v", usersCol.Fields.GetByName("name"))
	}
	if usersCol.Fields.GetByName("avatar") != nil {
		t.Fatalf("expected unused users.avatar field to be removed")
	}
	if usersCol.OAuth2.MappedFields.AvatarURL != "" {
		t.Fatalf("expected users.OAuth2.MappedFields.AvatarURL to be empty, got %q", usersCol.OAuth2.MappedFields.AvatarURL)
	}
	aliasField, ok := usersCol.Fields.GetByName("project_aliases").(*core.JSONField)
	if !ok || !aliasField.Hidden || aliasField.MaxSize != 16384 {
		t.Fatalf("expected users.project_aliases to be hidden JSONField with MaxSize=16384, got %+v", usersCol.Fields.GetByName("project_aliases"))
	}

	// Verify OnRecordCreate hook sets default role="member" when omitted.
	migrations.Register(app)
	user := core.NewRecord(usersCol)
	user.SetEmail("alice@example.com")
	user.SetRaw("password", &core.PasswordFieldValue{Hash: testPasswordHash})
	if err := app.Save(user); err != nil {
		t.Fatalf("save user: %v", err)
	}
	if got := user.GetString("role"); got != "member" {
		t.Fatalf("expected default role=member, got %q", got)
	}
}

func TestUsersPrivilegeEscalationGuards(t *testing.T) {
	app, err := tests.NewTestApp(t.TempDir())
	if err != nil {
		t.Fatalf("NewTestApp: %v", err)
	}
	defer app.Cleanup()

	if err := migrations.EnsureSchema(app); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}
	migrations.Register(app)

	usersCol, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatalf("find users: %v", err)
	}
	// Allow open registration and self-update to test request hooks directly.
	emptyRule := ""
	selfRule := "id = @request.auth.id || @request.auth.role = 'admin'"
	usersCol.CreateRule = &emptyRule
	usersCol.UpdateRule = &selfRule
	if err := app.Save(usersCol); err != nil {
		t.Fatalf("save users rules: %v", err)
	}

	r, err := apis.NewRouter(app)
	if err != nil {
		t.Fatalf("NewRouter: %v", err)
	}
	mux, err := r.BuildMux()
	if err != nil {
		t.Fatalf("BuildMux: %v", err)
	}

	doReq := func(method, path, token string, body map[string]any) *httptest.ResponseRecorder {
		b, _ := json.Marshal(body)
		req := httptest.NewRequest(method, path, bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	// 1. Unauthenticated signup trying to claim role="admin", team_group="alpha", share_team_view=true
	// must be downgraded to role="member", team_group="", share_team_view=false.
	createResp := doReq(http.MethodPost, "/api/collections/users/records", "", map[string]any{
		"email":           "newmember@example.com",
		"password":        "password12345",
		"passwordConfirm": "password12345",
		"role":            "admin",
		"team_group":      "alpha",
		"share_team_view": true,
	})
	if createResp.Code != http.StatusOK {
		t.Fatalf("create user status=%d body=%s", createResp.Code, createResp.Body.String())
	}
	created, err := app.FindAuthRecordByEmail("users", "newmember@example.com")
	if err != nil {
		t.Fatalf("find created user: %v", err)
	}
	if created.GetString("role") != "member" || created.GetString("team_group") != "" || created.GetBool("share_team_view") {
		t.Fatalf("expected forced role=member, team_group=\"\", share_team_view=false for non-admin create, got role=%q team_group=%q share_team_view=%v",
			created.GetString("role"), created.GetString("team_group"), created.GetBool("share_team_view"))
	}

	memberTok, err := created.NewAuthToken()
	if err != nil {
		t.Fatalf("member token: %v", err)
	}

	// 2. Non-admin updating own role or team_group must be rejected with 403.
	if resp := doReq(http.MethodPatch, "/api/collections/users/records/"+created.Id, memberTok, map[string]any{
		"role": "admin",
	}); resp.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for member role escalation, got %d body=%s", resp.Code, resp.Body.String())
	}
	if resp := doReq(http.MethodPatch, "/api/collections/users/records/"+created.Id, memberTok, map[string]any{
		"team_group": "beta",
	}); resp.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for member team_group change, got %d body=%s", resp.Code, resp.Body.String())
	}

	// 3. Non-admin updating own name and share_team_view must succeed.
	if resp := doReq(http.MethodPatch, "/api/collections/users/records/"+created.Id, memberTok, map[string]any{
		"name":            "New Member",
		"share_team_view": true,
	}); resp.Code != http.StatusOK {
		t.Fatalf("expected 200 for member updating name/share_team_view, got %d body=%s", resp.Code, resp.Body.String())
	}

	// 4. Admin user can modify role and team_group.
	admin := core.NewRecord(usersCol)
	admin.SetEmail("admin@example.com")
	admin.SetRaw("password", &core.PasswordFieldValue{Hash: testPasswordHash})
	admin.Set("role", "admin")
	if err := app.Save(admin); err != nil {
		t.Fatalf("save admin: %v", err)
	}
	adminTok, err := admin.NewAuthToken()
	if err != nil {
		t.Fatalf("admin token: %v", err)
	}
	if resp := doReq(http.MethodPatch, "/api/collections/users/records/"+created.Id, adminTok, map[string]any{
		"role":       "admin",
		"team_group": "beta",
	}); resp.Code != http.StatusOK {
		t.Fatalf("expected 200 for admin updating role/team_group, got %d body=%s", resp.Code, resp.Body.String())
	}
	updated, _ := app.FindRecordById("users", created.Id)
	if updated.GetString("role") != "admin" || updated.GetString("team_group") != "beta" {
		t.Fatalf("expected admin update to persist role=admin team_group=beta, got role=%q team_group=%q",
			updated.GetString("role"), updated.GetString("team_group"))
	}

	// 5. Admin user creating a user can set team_group and share_team_view.
	adminCreateResp := doReq(http.MethodPost, "/api/collections/users/records", adminTok, map[string]any{
		"email":           "teamuser@example.com",
		"password":        "password12345",
		"passwordConfirm": "password12345",
		"role":            "member",
		"team_group":      "alpha",
		"share_team_view": true,
	})
	if adminCreateResp.Code != http.StatusOK {
		t.Fatalf("expected 200 for admin create user, got %d body=%s", adminCreateResp.Code, adminCreateResp.Body.String())
	}
	teamUser, err := app.FindAuthRecordByEmail("users", "teamuser@example.com")
	if err != nil {
		t.Fatalf("find teamuser: %v", err)
	}
	if teamUser.GetString("team_group") != "alpha" || !teamUser.GetBool("share_team_view") {
		t.Fatalf("expected admin create to persist team_group=alpha share_team_view=true, got team_group=%q share_team_view=%v",
			teamUser.GetString("team_group"), teamUser.GetBool("share_team_view"))
	}
}

func TestEnsureSchemaLocksSignupByDefaultAndHonorsEnv(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatalf("NewTestApp: %v", err)
	}
	defer app.Cleanup()

	t.Setenv("TOKENPULSE_ALLOW_SIGNUP", "")
	if err := migrations.EnsureSchema(app); err != nil {
		t.Fatalf("EnsureSchema default: %v", err)
	}
	usersCol, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatalf("find users: %v", err)
	}
	if usersCol.CreateRule != nil {
		t.Fatalf("expected users.CreateRule to be nil (locked) by default, got %q", *usersCol.CreateRule)
	}

	t.Setenv("TOKENPULSE_ALLOW_SIGNUP", "true")
	if err := migrations.EnsureSchema(app); err != nil {
		t.Fatalf("EnsureSchema allow signup: %v", err)
	}
	usersCol, err = app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatalf("find users after enable: %v", err)
	}
	if usersCol.CreateRule == nil || *usersCol.CreateRule != "" {
		t.Fatalf("expected users.CreateRule to be empty string when TOKENPULSE_ALLOW_SIGNUP=true, got %v", usersCol.CreateRule)
	}
}

func newMigrationMemoryApp(t *testing.T) core.App {
	t.Helper()
	app := core.NewBaseApp(core.BaseAppConfig{
		DataDir: ".",
		DBConnect: func(path string) (*dbx.DB, error) {
			return dbx.Open("sqlite", "file:"+t.Name()+"-"+path+"?mode=memory&cache=shared")
		},
	})
	t.Cleanup(func() { app.ResetBootstrapState() })
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	if err := migrations.EnsureSchema(app); err != nil {
		t.Fatal(err)
	}
	return app
}

func execMigrationSQL(t *testing.T, app core.App, statements ...string) {
	t.Helper()
	for _, stmt := range statements {
		if _, err := app.DB().NewQuery(stmt).Execute(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestModelPricesVersionTracksCommittedWrites(t *testing.T) {
	app := newMigrationMemoryApp(t)
	check := func(want int64) {
		t.Helper()
		var got int64
		if err := app.DB().NewQuery("SELECT version FROM model_prices_version WHERE id = 1").Row(&got); err != nil || got != want {
			t.Fatalf("version = %d, want %d, err=%v", got, want, err)
		}
	}
	check(0)
	execMigrationSQL(t, app, `INSERT INTO model_prices (id, model) VALUES ('a', 'price-a'), ('b', 'price-b')`)
	check(2)
	if err := migrations.EnsureSchema(app); err != nil {
		t.Fatal(err)
	}
	check(2)
	execMigrationSQL(t, app, `UPDATE model_prices SET input_cost_per_token = 1 WHERE id = 'a'`)
	check(3)
	if err := app.RunInTransaction(func(tx core.App) error {
		if _, err := tx.DB().NewQuery("DELETE FROM model_prices").Execute(); err != nil {
			return err
		}
		return context.Canceled
	}); err != context.Canceled {
		t.Fatalf("rollback: %v", err)
	}
	check(3)
	execMigrationSQL(t, app, "DELETE FROM model_prices")
	check(5)
}

// Install a free override after the initial snapshot, then clear it after the quote.
// Both edits finish their real recalculations before the pruning transaction starts.
type retentionABAApp struct {
	core.App
	writer   *pricing.Service
	inserted bool
	attempts int
}

func (app *retentionABAApp) FindAllRecords(collection any, conditions ...dbx.Expression) ([]*core.Record, error) {
	if collection == "model_prices" && !app.inserted {
		app.inserted = true
		if _, err := app.writer.UpsertManualPrice(protocol.UpdateModelPriceRequest{Model: "temporary-free"}); err != nil {
			return nil, err
		}
	}
	return app.App.FindAllRecords(collection, conditions...)
}

func (app *retentionABAApp) RunInTransaction(fn func(core.App) error) error {
	app.attempts++
	if app.attempts == 1 {
		if err := app.writer.ResetManualOverride("temporary-free"); err != nil {
			return err
		}
	}
	return app.App.RunInTransaction(fn)
}

func TestPruneRetriesAfterTemporaryFreeOverride(t *testing.T) {
	base := newMigrationMemoryApp(t)
	execMigrationSQL(t, base, `INSERT INTO usage_records (id, dedup_key, model, input_tokens, recorded_at)
		VALUES ('a', 'a', 'temporary-free', 17, '2020-01-01 00:00:00.000Z')`)
	if err := migrations.EnsureSchema(base); err != nil {
		t.Fatal(err)
	}
	app := &retentionABAApp{App: base, writer: pricing.NewService(base)}
	if n, err := migrations.PruneExpiredUsageRecords(t.Context(), app, 30); err != nil || n != 1 || app.attempts != 2 {
		t.Fatalf("pruned=%d attempts=%d err=%v", n, app.attempts, err)
	}
	var unpriced, free, pending int
	if err := app.DB().NewQuery(`SELECT archived_unpriced_tokens, archived_free_tokens,
		(SELECT COUNT(*) FROM pricing_pending_recalculations) FROM usage_hourly_rollups`).
		Row(&unpriced, &free, &pending); err != nil || unpriced != 17 || free != 0 || pending != 0 {
		t.Fatalf("unpriced=%d free=%d pending=%d err=%v", unpriced, free, pending, err)
	}
}

func TestPruneSkipsBillableZeroCostsAcrossBatches(t *testing.T) {
	app := newMigrationMemoryApp(t)
	prices := pricing.NewService(app)
	if _, err := prices.UpsertManualPrice(protocol.UpdateModelPriceRequest{Model: "billable", InputCostPerToken: 0.5}); err != nil {
		t.Fatal(err)
	}
	if _, err := prices.UpsertManualPrice(protocol.UpdateModelPriceRequest{Model: "free-model"}); err != nil {
		t.Fatal(err)
	}
	// A full deferred page and a mixed page share the same timestamp.
	execMigrationSQL(t, app,
		`WITH RECURSIVE rows(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM rows WHERE n < 1001)
		INSERT INTO usage_records (id, dedup_key, model, input_tokens, recorded_at)
		SELECT printf('a%04d', n), printf('a%04d', n), 'billable', 2, '2020-01-01 00:00:00.000Z' FROM rows`,
		`INSERT INTO usage_records (id, dedup_key, model, input_tokens, cost_usd, recorded_at) VALUES
			('b', 'b', 'paid-model', 2, 1, '2020-01-01 00:00:00.000Z'),
			('c', 'c', 'free-model', 3, 0, '2020-01-01 00:00:00.000Z'),
			('d', 'd', 'missing-model', 4, 0, '2020-01-01 00:00:00.000Z')`,
		`INSERT INTO pricing_pending_recalculations (model, last_row_id) VALUES ('pending-model', 50)`)
	if err := migrations.EnsureSchema(app); err != nil {
		t.Fatal(err)
	}
	prune := func(want int64) {
		t.Helper()
		if n, err := migrations.PruneExpiredUsageRecords(t.Context(), app, 30); err != nil || n != want {
			t.Fatalf("pruned=%d want=%d err=%v", n, want, err)
		}
	}
	prune(0)
	execMigrationSQL(t, app, "DELETE FROM pricing_pending_recalculations")
	prune(3)
	var raw, archived, unpriced, free int
	if err := app.DB().NewQuery(`SELECT (SELECT COUNT(*) FROM usage_records WHERE model = 'billable'),
		(SELECT COUNT(*) FROM usage_archived_keys), SUM(archived_unpriced_tokens), SUM(archived_free_tokens)
		FROM usage_hourly_rollups`).Row(&raw, &archived, &unpriced, &free); err != nil {
		t.Fatal(err)
	}
	if raw != 1001 || archived != 3 || unpriced != 4 || free != 3 {
		t.Fatalf("raw=%d archived=%d unpriced=%d free=%d", raw, archived, unpriced, free)
	}
	if n, err := prices.BackfillZeroCosts(); err != nil || n != 1001 {
		t.Fatalf("backfill=%d err=%v", n, err)
	}
	var priced int
	if err := app.DB().NewQuery(`SELECT COUNT(*) FROM usage_records WHERE model = 'billable' AND cost_usd > 0`).
		Row(&priced); err != nil || priced != 1001 {
		t.Fatalf("positive-cost rows after backfill=%d err=%v", priced, err)
	}
	prune(1001)
	if err := app.DB().NewQuery(`SELECT (SELECT COUNT(*) FROM usage_records WHERE model = 'billable'),
		(SELECT COUNT(*) FROM usage_archived_keys WHERE dedup_key GLOB 'a*')`).
		Row(&raw, &archived); err != nil || raw != 0 || archived != 1001 {
		t.Fatalf("billable rows after prune: raw=%d archived=%d err=%v", raw, archived, err)
	}
	var cost float64
	if err := app.DB().NewQuery(`SELECT cost_usd FROM usage_hourly_rollups WHERE model = 'billable'`).
		Row(&cost); err != nil || cost != 1001 {
		t.Fatalf("archived billable cost=%v err=%v", cost, err)
	}
}

func TestArchivedPricingMigration(t *testing.T) {
	app, err := tests.NewTestApp(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()
	// The old schema has no price provenance, even for a model with a current rate.
	if _, err := app.DB().NewQuery(`CREATE TABLE usage_hourly_rollups (
		bucket_hour TEXT, device TEXT, owner TEXT, tool TEXT, model TEXT,
		input_tokens INTEGER, output_tokens INTEGER, cache_read_tokens INTEGER, cache_write_tokens INTEGER,
		cost_usd REAL, record_count INTEGER, PRIMARY KEY (bucket_hour, device, owner, tool, model))`).Execute(); err != nil {
		t.Fatal(err)
	}
	if _, err := app.DB().NewQuery(`INSERT INTO usage_hourly_rollups VALUES
		('2024-01-01 10:00:00Z', 'device', 'owner', 'tool', 'gpt-4o', 100, 0, 0, 0, 0, 1),
		('2024-01-01 11:00:00Z', 'device', 'owner', 'tool', 'fixture', 200, 0, 0, 0, 2, 2)`).Execute(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := migrations.EnsureSchema(app); err != nil {
			t.Fatal(err)
		}
		var input, count, missing, free int64
		var cost float64
		if err := app.DB().NewQuery(`SELECT SUM(input_tokens), SUM(record_count), SUM(cost_usd),
			SUM(archived_unpriced_tokens), SUM(archived_free_tokens) FROM usage_hourly_rollups`).
			Row(&input, &count, &cost, &missing, &free); err != nil {
			t.Fatal(err)
		}
		if input != 300 || count != 3 || cost != 2 || missing != 0 || free != 0 {
			t.Fatalf("legacy rollups changed: input=%d count=%d cost=%g missing=%d free=%d", input, count, cost, missing, free)
		}
	}
	for _, column := range []string{"archived_unpriced_tokens", "archived_free_tokens"} {
		if _, err := app.DB().NewQuery("UPDATE usage_hourly_rollups SET " + column + " = -1").Execute(); err == nil {
			t.Errorf("%s accepted a negative count", column)
		}
	}
}

func TestHourlyRollupsAndRetentionPruning(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatalf("NewTestApp: %v", err)
	}
	defer app.Cleanup()

	if err := migrations.EnsureSchema(app); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}

	// Verify usage_hourly_rollups table and composite indexes exist.
	var tbl string
	if err := app.DB().NewQuery("SELECT name FROM sqlite_master WHERE type='table' AND name='usage_hourly_rollups'").Row(&tbl); err != nil || tbl != "usage_hourly_rollups" {
		t.Fatalf("expected usage_hourly_rollups table, got %q (err=%v)", tbl, err)
	}
	expectedRollupIndexes := []string{
		"idx_usage_hourly_rollups_owner_hour",
		"idx_usage_hourly_rollups_device_hour",
		"idx_usage_hourly_rollups_hour",
		"idx_usage_hourly_rollups_owner_tool",
		"idx_usage_hourly_rollups_owner_model",
		"idx_usage_hourly_rollups_tool_hour",
		"idx_usage_hourly_rollups_model_hour",
	}
	for _, idx := range expectedRollupIndexes {
		var name string
		if err := app.DB().NewQuery("SELECT name FROM sqlite_master WHERE type='index' AND tbl_name='usage_hourly_rollups' AND name={:name}").
			Bind(map[string]any{"name": idx}).Row(&name); err != nil || name != idx {
			t.Fatalf("expected rollup index %q to exist, got %q (err=%v)", idx, name, err)
		}
	}
	// Dropping a rollup index and re-running EnsureSchema must idempotently recreate it.
	if _, err := app.DB().NewQuery("DROP INDEX idx_usage_hourly_rollups_owner_tool").Execute(); err != nil {
		t.Fatalf("drop rollup index: %v", err)
	}
	if err := migrations.EnsureSchema(app); err != nil {
		t.Fatalf("EnsureSchema after dropping rollup index: %v", err)
	}
	var restoredIdx string
	if err := app.DB().NewQuery("SELECT name FROM sqlite_master WHERE type='index' AND tbl_name='usage_hourly_rollups' AND name='idx_usage_hourly_rollups_owner_tool'").
		Row(&restoredIdx); err != nil || restoredIdx != "idx_usage_hourly_rollups_owner_tool" {
		t.Fatalf("expected idx_usage_hourly_rollups_owner_tool to be recreated, got %q (err=%v)", restoredIdx, err)
	}

	usersCol, _ := app.FindCollectionByNameOrId("users")
	u := core.NewRecord(usersCol)
	u.SetEmail("ret@example.com")
	u.SetRaw("password", &core.PasswordFieldValue{Hash: testPasswordHash})
	if err := app.Save(u); err != nil {
		t.Fatal(err)
	}
	devCol, _ := app.FindCollectionByNameOrId("devices")
	d := core.NewRecord(devCol)
	d.Set("name", "ret-dev")
	d.Set("owner", u.Id)
	if err := app.Save(d); err != nil {
		t.Fatal(err)
	}

	urCol, _ := app.FindCollectionByNameOrId("usage_records")
	oldTime := time.Now().UTC().AddDate(0, 0, -45)
	newTime := time.Now().UTC().Add(-1 * time.Hour)
	for i, ts := range []time.Time{oldTime, newTime} {
		rec := core.NewRecord(urCol)
		rec.Set("dedup_key", "k-"+string(rune('a'+i)))
		rec.Set("device", d.Id)
		rec.Set("owner", u.Id)
		rec.Set("tool", "claude-code")
		rec.Set("model", "claude-sonnet-4")
		rec.Set("input_tokens", 100)
		rec.Set("output_tokens", 50)
		rec.Set("cost_usd", 0.01)
		if i == 0 {
			rec.Set("model", "fixture-missing")
			rec.Set("cost_usd", 0)
		}
		rec.Set("recorded_at", ts)
		if err := app.Save(rec); err != nil {
			t.Fatal(err)
		}
	}

	// Re-running EnsureSchema backfills rollups when rollups table is empty.
	if err := migrations.EnsureSchema(app); err != nil {
		t.Fatalf("EnsureSchema backfill: %v", err)
	}
	var rollupRows int
	if err := app.DB().NewQuery("SELECT COUNT(*) FROM usage_hourly_rollups").Row(&rollupRows); err != nil || rollupRows != 2 {
		t.Fatalf("expected 2 backfilled rollup rows, got %d (err=%v)", rollupRows, err)
	}

	checkArchivedPricing := func(want int64) {
		t.Helper()
		var missing, free int64
		if err := app.DB().NewQuery(`SELECT archived_unpriced_tokens, archived_free_tokens
			FROM usage_hourly_rollups WHERE model = 'fixture-missing'`).Row(&missing, &free); err != nil {
			t.Fatal(err)
		}
		if missing != want || free != 0 {
			t.Fatalf("archived missing=%d free=%d, want %d and 0", missing, free, want)
		}
	}
	if _, err := app.DB().NewQuery(`CREATE TRIGGER fail_retention BEFORE DELETE ON usage_records
		BEGIN SELECT RAISE(ABORT, 'forced retention failure'); END`).Execute(); err != nil {
		t.Fatal(err)
	}
	deleted, err := migrations.PruneExpiredUsageRecords(t.Context(), app, 30)
	if err == nil || !strings.Contains(err.Error(), "forced retention failure") || deleted != 0 {
		t.Fatalf("forced prune failure: deleted=%d, err=%v", deleted, err)
	}
	var rawCount, archivedCount int
	if err := app.DB().NewQuery(`SELECT (SELECT COUNT(*) FROM usage_records),
		(SELECT COUNT(*) FROM usage_archived_keys)`).Row(&rawCount, &archivedCount); err != nil {
		t.Fatal(err)
	}
	if rawCount != 2 || archivedCount != 0 {
		t.Fatalf("after rollback: raw=%d archived=%d, want 2 and 0", rawCount, archivedCount)
	}
	checkArchivedPricing(0)
	if _, err := app.DB().NewQuery("DROP TRIGGER fail_retention").Execute(); err != nil {
		t.Fatal(err)
	}

	// Retention prune deletes only the 45-day-old raw record, keeping both rollups intact.
	deleted, err = migrations.PruneExpiredUsageRecords(t.Context(), app, 30)
	if err != nil {
		t.Fatalf("PruneExpiredUsageRecords: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("expected 1 expired raw record deleted, got %d", deleted)
	}
	var archivedDevice, archivedKey string
	if err := app.DB().NewQuery("SELECT COUNT(*), MIN(device), MIN(dedup_key) FROM usage_archived_keys").Row(&archivedCount, &archivedDevice, &archivedKey); err != nil {
		t.Fatal(err)
	}
	if archivedCount != 1 || archivedDevice != d.Id || archivedKey != "k-a" {
		t.Fatalf("unexpected archives: count=%d device=%s key=%s", archivedCount, archivedDevice, archivedKey)
	}
	var remRaw, remRollup int
	_ = app.DB().NewQuery("SELECT COUNT(*) FROM usage_records").Row(&remRaw)
	_ = app.DB().NewQuery("SELECT COUNT(*) FROM usage_hourly_rollups").Row(&remRollup)
	if remRaw != 1 || remRollup != 2 {
		t.Fatalf("expected remRaw=1 remRollup=2, got %d / %d", remRaw, remRollup)
	}
	checkArchivedPricing(150)
	if n, err := migrations.PruneExpiredUsageRecords(t.Context(), app, 30); err != nil || n != 0 {
		t.Fatalf("repeat prune: deleted=%d err=%v", n, err)
	}
	if err := migrations.EnsureSchema(app); err != nil {
		t.Fatal(err)
	}
	checkArchivedPricing(150)
}

func TestDeviceDirectDeleteCleanupAndProfilePageUsernameSchema(t *testing.T) {
	app, err := tests.NewTestApp(t.TempDir())
	if err != nil {
		t.Fatalf("NewTestApp: %v", err)
	}
	defer app.Cleanup()

	if err := migrations.EnsureSchema(app); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}
	migrations.Register(app)

	// Verify schema-level username constraints on profile_pages and idempotent upgrade.
	pagesCol, err := app.FindCollectionByNameOrId("profile_pages")
	if err != nil {
		t.Fatalf("find profile_pages: %v", err)
	}
	usernameField, ok := pagesCol.Fields.GetByName("username").(*core.TextField)
	if !ok || usernameField.Min != 3 || usernameField.Max != 32 || usernameField.Pattern != "^[a-z0-9][a-z0-9_-]{2,31}$" {
		t.Fatalf("unexpected profile_pages.username field config: %+v", usernameField)
	}
	usernameField.Min = 0
	usernameField.Pattern = ""
	if err := app.Save(pagesCol); err != nil {
		t.Fatalf("downgrade profile_pages schema: %v", err)
	}
	if err := migrations.EnsureSchema(app); err != nil {
		t.Fatalf("re-run EnsureSchema: %v", err)
	}
	pagesCol, _ = app.FindCollectionByNameOrId("profile_pages")
	usernameField, ok = pagesCol.Fields.GetByName("username").(*core.TextField)
	if !ok || usernameField.Min != 3 || usernameField.Pattern != "^[a-z0-9][a-z0-9_-]{2,31}$" {
		t.Fatalf("EnsureSchema did not restore username constraints: %+v", usernameField)
	}

	usersCol, _ := app.FindCollectionByNameOrId("users")
	u := core.NewRecord(usersCol)
	u.SetEmail("cleanup@example.com")
	u.SetRaw("password", &core.PasswordFieldValue{Hash: testPasswordHash})
	if err := app.Save(u); err != nil {
		t.Fatal(err)
	}

	for _, bad := range []string{"ab", "-alice", "_alice", "Alice", "bad/name"} {
		page := core.NewRecord(pagesCol)
		page.Set("owner", u.Id)
		page.Set("username", bad)
		page.Set("tz", "UTC")
		if err := app.Save(page); err == nil {
			t.Errorf("expected profile_pages.username=%q to be rejected by schema", bad)
		}
	}
	validPage := core.NewRecord(pagesCol)
	validPage.Set("owner", u.Id)
	validPage.Set("username", "alice_01")
	validPage.Set("tz", "UTC")
	if err := app.Save(validPage); err != nil {
		t.Fatalf("expected valid profile_pages.username to save: %v", err)
	}

	// Create two devices, ingest usage & archived keys, then delete one directly via app.Delete
	// (matching PocketBase Admin UI deletion) and verify its rollups & archived keys are cleaned up.
	devCol, _ := app.FindCollectionByNameOrId("devices")
	newDev := func(name string) *core.Record {
		d := core.NewRecord(devCol)
		d.Set("name", name)
		d.Set("owner", u.Id)
		if err := app.Save(d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	devA := newDev("dev-a")
	devB := newDev("dev-b")

	urCol, _ := app.FindCollectionByNameOrId("usage_records")
	oldTime := time.Now().UTC().AddDate(0, 0, -45)
	for _, dev := range []*core.Record{devA, devB} {
		rec := core.NewRecord(urCol)
		rec.Set("dedup_key", "k-"+dev.Id)
		rec.Set("device", dev.Id)
		rec.Set("owner", u.Id)
		rec.Set("tool", "codex")
		rec.Set("model", "gpt-4o")
		rec.Set("input_tokens", 100)
		rec.Set("cost_usd", 0.5)
		rec.Set("recorded_at", oldTime)
		if err := app.Save(rec); err != nil {
			t.Fatal(err)
		}
	}
	if err := migrations.EnsureSchema(app); err != nil {
		t.Fatalf("backfill rollups: %v", err)
	}
	if deleted, err := migrations.PruneExpiredUsageRecords(t.Context(), app, 30); err != nil || deleted != 2 {
		t.Fatalf("prune: deleted=%d err=%v", deleted, err)
	}

	// Direct delete of devA should clean up devA's rollups and archived keys while keeping devB's intact.
	if err := app.Delete(devA); err != nil {
		t.Fatalf("app.Delete(devA): %v", err)
	}
	var rollupsA, keysA, rollupsB, keysB int
	_ = app.DB().NewQuery("SELECT COUNT(*) FROM usage_hourly_rollups WHERE device = {:d}").Bind(map[string]any{"d": devA.Id}).Row(&rollupsA)
	_ = app.DB().NewQuery("SELECT COUNT(*) FROM usage_archived_keys WHERE device = {:d}").Bind(map[string]any{"d": devA.Id}).Row(&keysA)
	_ = app.DB().NewQuery("SELECT COUNT(*) FROM usage_hourly_rollups WHERE device = {:d}").Bind(map[string]any{"d": devB.Id}).Row(&rollupsB)
	_ = app.DB().NewQuery("SELECT COUNT(*) FROM usage_archived_keys WHERE device = {:d}").Bind(map[string]any{"d": devB.Id}).Row(&keysB)
	if rollupsA != 0 || keysA != 0 || rollupsB != 1 || keysB != 1 {
		t.Fatalf("direct device delete cleanup: devA=(%d,%d) devB=(%d,%d), want (0,0) and (1,1)", rollupsA, keysA, rollupsB, keysB)
	}

	// Verify usage_table_stats stays synchronized with remaining rows.
	var rawCnt, rollupCnt int64
	var rawCost, rollupCost float64
	if err := app.DB().NewQuery("SELECT raw_count, raw_cost_usd, rollup_count, rollup_cost_usd FROM usage_table_stats WHERE id = 1").
		Row(&rawCnt, &rawCost, &rollupCnt, &rollupCost); err != nil {
		t.Fatalf("read usage_table_stats: %v", err)
	}
	if rawCnt != 0 || rawCost != 0 || rollupCnt != 1 || rollupCost != 0.5 {
		t.Fatalf("usage_table_stats = (%d, %v, %d, %v), want (0, 0, 1, 0.5)", rawCnt, rawCost, rollupCnt, rollupCost)
	}
}

func TestNotificationSchemaIdempotentUpgrade(t *testing.T) {
	app, err := tests.NewTestApp(t.TempDir())
	if err != nil {
		t.Fatalf("NewTestApp: %v", err)
	}
	defer app.Cleanup()

	if err := migrations.EnsureSchema(app); err != nil {
		t.Fatalf("EnsureSchema initial: %v", err)
	}

	// Simulate an older database with only 3 channel types and 2 report frequencies (no month_day).
	chCol, err := app.FindCollectionByNameOrId("notification_channels")
	if err != nil {
		t.Fatal(err)
	}
	typeField := chCol.Fields.GetByName("type").(*core.SelectField)
	typeField.Values = []string{"webhook", "telegram", "feishu"}
	if err := app.Save(chCol); err != nil {
		t.Fatalf("downgrade notification_channels: %v", err)
	}

	repCol, err := app.FindCollectionByNameOrId("report_schedules")
	if err != nil {
		t.Fatal(err)
	}
	freqField := repCol.Fields.GetByName("frequency").(*core.SelectField)
	freqField.Values = []string{"daily", "weekly"}
	repCol.Fields.RemoveByName("month_day")
	if err := app.Save(repCol); err != nil {
		t.Fatalf("downgrade report_schedules: %v", err)
	}

	// Re-running EnsureSchema must upgrade both SelectFields and restore month_day.
	if err := migrations.EnsureSchema(app); err != nil {
		t.Fatalf("EnsureSchema upgrade: %v", err)
	}

	usersCol, _ := app.FindCollectionByNameOrId("users")
	u := core.NewRecord(usersCol)
	u.SetEmail("upgrade@example.com")
	u.SetRaw("password", &core.PasswordFieldValue{Hash: testPasswordHash})
	if err := app.Save(u); err != nil {
		t.Fatal(err)
	}

	chCol, _ = app.FindCollectionByNameOrId("notification_channels")
	for _, typ := range []string{"wecom", "dingtalk", "discord"} {
		rec := core.NewRecord(chCol)
		rec.Set("owner", u.Id)
		rec.Set("name", "ch-"+typ)
		rec.Set("type", typ)
		if err := app.Save(rec); err != nil {
			t.Fatalf("expected upgraded notification_channels to accept type=%q: %v", typ, err)
		}
	}

	repCol, _ = app.FindCollectionByNameOrId("report_schedules")
	if repCol.Fields.GetByName("month_day") == nil {
		t.Fatalf("expected upgraded report_schedules to have month_day field")
	}
	repRec := core.NewRecord(repCol)
	repRec.Set("owner", u.Id)
	repRec.Set("name", "Monthly Summary")
	repRec.Set("scope", "personal")
	repRec.Set("frequency", "monthly")
	repRec.Set("hour", 9)
	repRec.Set("month_day", 1)
	repRec.Set("tz", "UTC")
	repRec.Set("locale", "en")
	if err := app.Save(repRec); err != nil {
		t.Fatalf("expected upgraded report_schedules to accept frequency=monthly: %v", err)
	}
}

func TestRemoveDeletedDeviceDisablesOnlyEmptiedRules(t *testing.T) {
	app := newMigrationMemoryApp(t)
	execMigrationSQL(t, app, `INSERT INTO device_alerts (id, device_ids, enabled) VALUES
		('last', '["gone"]', 1), ('some', '["gone","keep"]', 1),
		('all', '[]', 1), ('off', '["keep","gone"]', 0)`)
	checkRule := func(id, wantIDs string, wantEnabled bool) {
		t.Helper()
		var ids string
		var enabled bool
		if err := app.DB().NewQuery("SELECT device_ids, enabled FROM device_alerts WHERE id = {:id}").
			Bind(dbx.Params{"id": id}).Row(&ids, &enabled); err != nil || ids != wantIDs || enabled != wantEnabled {
			t.Fatalf("rule %s: ids=%s enabled=%t, want ids=%s enabled=%t, err=%v", id, ids, enabled, wantIDs, wantEnabled, err)
		}
	}
	for _, device := range []string{"gone", "unrelated"} {
		if err := migrations.RemoveDeletedDeviceFromAlerts(app, device); err != nil {
			t.Fatal(err)
		}
		checkRule("last", "[]", false)
		checkRule("some", `["keep"]`, true)
		checkRule("all", "[]", true)
		checkRule("off", `["keep"]`, false)
	}
	if err := migrations.RemoveDeletedDeviceFromAlerts(app, "keep"); err != nil {
		t.Fatal(err)
	}
	checkRule("some", "[]", false)
	checkRule("all", "[]", true)
}

type alertCleanupApp struct {
	core.App
	db dbx.Builder
}

func (app *alertCleanupApp) DB() dbx.Builder { return app.db }

type alertCleanupDB struct {
	dbx.Builder
	beforeUpdate func()
}

func (db *alertCleanupDB) NewQuery(query string) *dbx.Query {
	// Interleave a committed edit between the cleanup read and write.
	if db.beforeUpdate != nil && strings.HasPrefix(query, "UPDATE device_alerts ") {
		db.beforeUpdate()
	}
	return db.Builder.NewQuery(query)
}

func TestRemoveDeletedDeviceFromAlertsConcurrentChanges(t *testing.T) {
	for _, tc := range []struct {
		name, initial, edit, wantIDs string
		wantEnabled                  bool
	}{
		{"reselected", `["A"]`, `UPDATE device_alerts SET device_ids = '["B"]'`, `["B"]`, true},
		{"added device", `["A"]`, `UPDATE device_alerts SET device_ids = '["A","B"]'`, `["B"]`, true},
		{"removed other device", `["A","B"]`, `UPDATE device_alerts SET device_ids = '["A"]'`, "[]", false},
		{"deleted rule", `["A"]`, "DELETE FROM device_alerts", "", false},
		{"no conflict", `["A"]`, "", "[]", false},
		{"empty array", "[]", "", "[]", true},
		{"invalid JSON", `["A"`, "", `["A"`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := newMigrationMemoryApp(t)
			if _, err := app.DB().NewQuery("INSERT INTO device_alerts (id, device_ids, enabled) VALUES ('rule', {:ids}, 1)").
				Bind(dbx.Params{"ids": tc.initial}).Execute(); err != nil {
				t.Fatal(err)
			}
			db := &alertCleanupDB{Builder: app.DB()}
			if tc.edit != "" {
				db.beforeUpdate = sync.OnceFunc(func() { execMigrationSQL(t, app, tc.edit) })
			}
			if err := migrations.RemoveDeletedDeviceFromAlerts(&alertCleanupApp{App: app, db: db}, "A"); err != nil {
				t.Fatal(err)
			}
			var ids string
			var enabled bool
			err := app.DB().NewQuery("SELECT device_ids, enabled FROM device_alerts WHERE id = 'rule'").Row(&ids, &enabled)
			if tc.wantIDs == "" {
				if err != sql.ErrNoRows {
					t.Fatalf("expected deleted rule, got ids=%s err=%v", ids, err)
				}
				return
			}
			if err != nil || ids != tc.wantIDs || enabled != tc.wantEnabled {
				t.Fatalf("ids=%s enabled=%t, want ids=%s enabled=%t, err=%v", ids, enabled, tc.wantIDs, tc.wantEnabled, err)
			}
		})
	}
}

func TestRemoveDeletedDeviceFromAlertsPersistentConflict(t *testing.T) {
	app := newMigrationMemoryApp(t)
	execMigrationSQL(t, app, `INSERT INTO device_alerts (id, device_ids, enabled) VALUES ('rule', '["A"]', 1)`)
	db := &alertCleanupDB{Builder: app.DB()}
	attempts := 0
	db.beforeUpdate = func() {
		attempts++
		if attempts > 5 {
			t.Fatal("cleanup exceeded 5 write attempts")
		}
		execMigrationSQL(t, app, fmt.Sprintf(`UPDATE device_alerts SET device_ids = '["A","B%d"]' WHERE id = 'rule'`, attempts))
	}
	err := migrations.RemoveDeletedDeviceFromAlerts(&alertCleanupApp{App: app, db: db}, "A")
	if attempts != 5 || err == nil || !strings.Contains(err.Error(), "device_alerts rule") || !strings.Contains(err.Error(), "5 cleanup attempts") {
		t.Fatalf("expected conflict error for rule after 5 attempts, got attempts=%d err=%v", attempts, err)
	}
	var ids string
	var enabled bool
	if err := app.DB().NewQuery("SELECT device_ids, enabled FROM device_alerts WHERE id = 'rule'").
		Row(&ids, &enabled); err != nil || ids != `["A","B5"]` || !enabled {
		t.Fatalf("expected latest edit to survive, got ids=%s enabled=%t err=%v", ids, enabled, err)
	}
}

func TestReportedCostMigrationResumesAfterCopyFailure(t *testing.T) {
	app := newMigrationMemoryApp(t)
	usage, err := app.FindCollectionByNameOrId("usage_records")
	if err != nil {
		t.Fatal(err)
	}
	usage.Fields.RemoveByName("reported_cost_usd")
	if err := app.Save(usage); err != nil {
		t.Fatal(err)
	}
	execMigrationSQL(t, app,
		`INSERT INTO usage_records (id, dedup_key, cost_reported, cost_usd, recorded_at)
			VALUES ('old', 'old', 1, 12.5, '2020-01-01 00:00:00.000Z')`,
		`CREATE TRIGGER interrupt_copy BEFORE UPDATE OF cost_usd ON usage_records
			BEGIN SELECT RAISE(ABORT, 'interrupted copy'); END`)
	if err := migrations.EnsureSchema(app); err == nil || !strings.Contains(err.Error(), "interrupted copy") {
		t.Fatalf("expected interrupted copy, got %v", err)
	}
	check := func(wantReported, wantCost float64) {
		t.Helper()
		var reported, cost, rollup float64
		if err := app.DB().NewQuery(`SELECT reported_cost_usd, cost_usd,
			(SELECT cost_usd FROM usage_hourly_rollups) FROM usage_records WHERE id = 'old'`).
			Row(&reported, &cost, &rollup); err != nil || reported != wantReported || cost != wantCost || rollup != wantCost {
			t.Fatalf("reported=%v cost=%v rollup=%v err=%v", reported, cost, rollup, err)
		}
	}
	check(0, 12.5)
	execMigrationSQL(t, app, "DROP TRIGGER interrupt_copy")
	if err := migrations.EnsureSchema(app); err != nil {
		t.Fatal(err)
	}
	check(12.5, 0)
	execMigrationSQL(t, app, "UPDATE usage_records SET cost_usd = 3 WHERE id = 'old'")
	if err := migrations.EnsureSchema(app); err != nil {
		t.Fatal(err)
	}
	check(12.5, 3)
}

func TestEnsureSchemaMigratesLegacyReportedCostToReportedCostUSD(t *testing.T) {
	app, err := tests.NewTestApp(t.TempDir())
	if err != nil {
		t.Fatalf("NewTestApp: %v", err)
	}
	defer app.Cleanup()
	if err := migrations.EnsureSchema(app); err != nil {
		t.Fatalf("initial EnsureSchema: %v", err)
	}

	usersCol, _ := app.FindCollectionByNameOrId("users")
	u := core.NewRecord(usersCol)
	u.SetEmail("legacy-reported@example.com")
	u.SetRaw("password", &core.PasswordFieldValue{Hash: testPasswordHash})
	if err := app.Save(u); err != nil {
		t.Fatal(err)
	}
	devCol, _ := app.FindCollectionByNameOrId("devices")
	d := core.NewRecord(devCol)
	d.Set("name", "legacy-box")
	d.Set("owner", u.Id)
	if err := app.Save(d); err != nil {
		t.Fatal(err)
	}

	// Simulate pre-upgrade schema: remove reported_cost_usd field and seed a cost_reported=1 row with cost_usd=12.5
	// and a cost_reported=0 row with cost_usd=2.5, along with matching usage_hourly_rollups.
	usageCol, _ := app.FindCollectionByNameOrId("usage_records")
	usageCol.Fields.RemoveByName("reported_cost_usd")
	if err := app.Save(usageCol); err != nil {
		t.Fatalf("downgrade usage_records: %v", err)
	}

	const ts = "2026-05-01 10:15:00.000Z"
	const bucket = "2026-05-01 10:00:00Z"
	for _, r := range []struct {
		key      string
		cost     float64
		reported bool
	}{
		{"legacy-rep", 12.5, true},
		{"legacy-est", 2.5, false},
	} {
		rec := core.NewRecord(usageCol)
		rec.Set("dedup_key", r.key)
		rec.Set("device", d.Id)
		rec.Set("owner", u.Id)
		rec.Set("tool", "opencode")
		rec.Set("model", "gpt-4o")
		rec.Set("input_tokens", 1_000_000)
		rec.Set("cost_usd", r.cost)
		rec.Set("cost_reported", r.reported)
		rec.Set("recorded_at", ts)
		if err := app.Save(rec); err != nil {
			t.Fatalf("seed %s: %v", r.key, err)
		}
	}
	if _, err := app.DB().NewQuery(`
		INSERT INTO usage_hourly_rollups
			(bucket_hour, device, owner, tool, model, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, cost_usd, record_count)
		VALUES ({:b}, {:d}, {:o}, 'opencode', 'gpt-4o', 2000000, 0, 0, 0, 15.0, 2)
	`).Bind(dbx.Params{"b": bucket, "d": d.Id, "o": u.Id}).Execute(); err != nil {
		t.Fatalf("seed rollup: %v", err)
	}

	// Re-run EnsureSchema: must preserve 12.5 in reported_cost_usd, reset cost_usd to 0 on cost_reported=1 row,
	// leave cost_reported=0 row untouched at 2.5, and adjust rollup cost from 15.0 -> 2.5 via trigger.
	if err := migrations.EnsureSchema(app); err != nil {
		t.Fatalf("upgrade EnsureSchema: %v", err)
	}

	repRec, err := app.FindFirstRecordByData("usage_records", "dedup_key", "legacy-rep")
	if err != nil {
		t.Fatal(err)
	}
	if repRec.GetFloat("reported_cost_usd") != 12.5 || repRec.GetFloat("cost_usd") != 0 || !repRec.GetBool("cost_reported") {
		t.Fatalf("unexpected migrated reported row: reported_cost_usd=%v cost_usd=%v cost_reported=%v",
			repRec.GetFloat("reported_cost_usd"), repRec.GetFloat("cost_usd"), repRec.GetBool("cost_reported"))
	}
	estRec, err := app.FindFirstRecordByData("usage_records", "dedup_key", "legacy-est")
	if err != nil {
		t.Fatal(err)
	}
	if estRec.GetFloat("cost_usd") != 2.5 || estRec.GetFloat("reported_cost_usd") != 0 {
		t.Fatalf("unexpected non-reported row after migration: cost_usd=%v reported_cost_usd=%v",
			estRec.GetFloat("cost_usd"), estRec.GetFloat("reported_cost_usd"))
	}
	var rollupCost float64
	if err := app.DB().NewQuery(`SELECT cost_usd FROM usage_hourly_rollups WHERE bucket_hour = {:b} AND device = {:d}`).
		Bind(dbx.Params{"b": bucket, "d": d.Id}).Row(&rollupCost); err != nil {
		t.Fatal(err)
	}
	if rollupCost != 2.5 {
		t.Fatalf("rollup cost after migration = %v, want 2.5", rollupCost)
	}
}

func TestEnsureSchemaPocketBaseRateLimits(t *testing.T) {
	// 1. Disabled when TOKENPULSE_RATE_LIMIT=false.
	t.Run("disabled_by_env", func(t *testing.T) {
		t.Setenv("TOKENPULSE_RATE_LIMIT", "false")
		app, err := tests.NewTestApp(t.TempDir())
		if err != nil {
			t.Fatalf("NewTestApp: %v", err)
		}
		defer app.Cleanup()
		if err := migrations.EnsureSchema(app); err != nil {
			t.Fatalf("EnsureSchema: %v", err)
		}
		if app.Settings().RateLimits.Enabled {
			t.Fatal("expected PocketBase RateLimits to stay disabled when TOKENPULSE_RATE_LIMIT=false")
		}
	})

	// 2. Enabled by default with auth/signup/batch rules (and without broad /api/ rule).
	t.Run("enabled_by_default", func(t *testing.T) {
		t.Setenv("TOKENPULSE_RATE_LIMIT", "")
		app, err := tests.NewTestApp(t.TempDir())
		if err != nil {
			t.Fatalf("NewTestApp: %v", err)
		}
		defer app.Cleanup()
		if err := migrations.EnsureSchema(app); err != nil {
			t.Fatalf("EnsureSchema: %v", err)
		}
		rl := app.Settings().RateLimits
		if !rl.Enabled {
			t.Fatal("expected PocketBase RateLimits to be enabled by default")
		}
		hasAuth := false
		for _, rule := range rl.Rules {
			if rule.Label == "*:auth" {
				hasAuth = true
			}
			if rule.Label == "/api/" {
				t.Fatalf("unexpected broad /api/ rule in PocketBase RateLimits: %+v", rl.Rules)
			}
		}
		if !hasAuth {
			t.Fatalf("expected *:auth rule in PocketBase RateLimits, got %+v", rl.Rules)
		}
	})

	// 3. Respects admin-customized disabled rate limits.
	t.Run("preserves_custom_disabled", func(t *testing.T) {
		t.Setenv("TOKENPULSE_RATE_LIMIT", "")
		app, err := tests.NewTestApp(t.TempDir())
		if err != nil {
			t.Fatalf("NewTestApp: %v", err)
		}
		defer app.Cleanup()
		settings := app.Settings()
		settings.RateLimits.Enabled = false
		settings.RateLimits.Rules = []core.RateLimitRule{{Label: "*:auth", MaxRequests: 99, Duration: 60}}
		if err := app.Save(settings); err != nil {
			t.Fatalf("save custom settings: %v", err)
		}
		if err := migrations.EnsureSchema(app); err != nil {
			t.Fatalf("EnsureSchema: %v", err)
		}
		if app.Settings().RateLimits.Enabled {
			t.Fatal("expected EnsureSchema not to re-enable admin-customized disabled RateLimits")
		}
	})
}

func TestStartRetentionLoopGracefulWait(t *testing.T) {
	t.Setenv("TOKENPULSE_RETENTION_DAYS", "30")
	app, err := tests.NewTestApp(t.TempDir())
	if err != nil {
		t.Fatalf("NewTestApp: %v", err)
	}
	defer app.Cleanup()

	ctx, cancel := context.WithCancel(context.Background())
	wait := migrations.StartRetentionLoop(ctx, app)
	cancel()

	done := make(chan struct{})
	go func() {
		wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("StartRetentionLoop wait did not return promptly after ctx cancel")
	}
}

type retentionLoopGateContext struct {
	context.Context
	ready    chan struct{}
	release  chan struct{}
	canceled chan struct{}
	once     sync.Once
}

func (c *retentionLoopGateContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.ready) })
	<-c.release
	return c.canceled
}

func (c *retentionLoopGateContext) Err() error {
	select {
	case <-c.canceled:
		return context.Canceled
	default:
		return nil
	}
}

func TestStartRetentionLoopReentryAfterFirstContextCancelWaitsForExistingLoop(t *testing.T) {
	t.Setenv("TOKENPULSE_RETENTION_DAYS", "30")
	app := &retentionTestApp{}
	ctx := &retentionLoopGateContext{
		Context:  context.Background(),
		ready:    make(chan struct{}),
		release:  make(chan struct{}),
		canceled: make(chan struct{}),
	}
	waitFirst := migrations.StartRetentionLoop(ctx, app)
	<-ctx.ready
	close(ctx.canceled)
	waitSecond := migrations.StartRetentionLoop(ctx, app)

	secondReturned := make(chan struct{})
	go func() {
		waitSecond()
		close(secondReturned)
	}()
	select {
	case <-secondReturned:
		t.Fatal("reentrant wait returned before the existing loop exited")
	case <-time.After(100 * time.Millisecond):
	}

	close(ctx.release)
	waitFirst()
	select {
	case <-secondReturned:
	case <-time.After(2 * time.Second):
		t.Fatal("reentrant wait did not return after the existing loop exited")
	}
}

type retentionTestApp struct {
	core.App
	db dbx.Builder
}

func (app *retentionTestApp) DB() dbx.Builder {
	// A single app can return distinct query builders.
	return &struct{ dbx.Builder }{app.db}
}

func (app *retentionTestApp) RunInTransaction(fn func(core.App) error) error {
	return app.db.(*dbx.DB).Transactional(func(tx *dbx.Tx) error {
		return fn(&retentionTestApp{db: tx})
	})
}

func newRetentionTestApp(t *testing.T) *retentionTestApp {
	t.Helper()
	db, err := dbx.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	for _, stmt := range []string{
		`CREATE TABLE usage_records (id TEXT PRIMARY KEY, dedup_key TEXT, device TEXT,
			owner TEXT, tool TEXT, model TEXT, input_tokens INTEGER, output_tokens INTEGER,
			cache_read_tokens INTEGER DEFAULT 0, cache_write_tokens INTEGER DEFAULT 0,
			cost_usd REAL, recorded_at TEXT, UNIQUE(device, dedup_key))`,
		`CREATE TABLE usage_archived_keys (device TEXT, dedup_key TEXT, PRIMARY KEY(device, dedup_key)) WITHOUT ROWID`,
	} {
		if _, err := db.NewQuery(stmt).Execute(); err != nil {
			t.Fatal(err)
		}
	}
	return &retentionTestApp{db: db}
}

func TestRetentionConfigurationAndPruneBoundaries(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want int
	}{
		{"", 0},
		{"  ", 0},
		{"0", 0},
		{"-1", 0},
		{"invalid", 0},
		{" 42 ", 42},
	} {
		t.Run(fmt.Sprintf("config_%q", tc.raw), func(t *testing.T) {
			t.Setenv("TOKENPULSE_RETENTION_DAYS", tc.raw)
			if got := migrations.RetentionDays(); got != tc.want {
				t.Fatalf("RetentionDays(%q) = %d, want %d", tc.raw, got, tc.want)
			}
		})
	}

	app := newRetentionTestApp(t)
	if deleted, err := migrations.PruneExpiredUsageRecords(t.Context(), app, 30); err != nil || deleted != 0 {
		t.Fatalf("prune with no expired records: deleted=%d err=%v", deleted, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if deleted, err := migrations.PruneExpiredUsageRecords(ctx, app, 30); err != context.Canceled || deleted != 0 {
		t.Fatalf("prune with canceled context: deleted=%d err=%v", deleted, err)
	}
	if deleted, err := migrations.PruneExpiredUsageRecords(ctx, app, 0); err != nil || deleted != 0 {
		t.Fatalf("disabled prune with canceled context: deleted=%d err=%v", deleted, err)
	}
}

func TestPruneExpiredUsageRecordsCrossBatchArchiveIsIdempotent(t *testing.T) {
	app := newRetentionTestApp(t)

	const recordCount = 1001
	oldTime := time.Now().UTC().AddDate(0, 0, -60)
	for i := 0; i < recordCount; i++ {
		if _, err := app.DB().NewQuery(`INSERT INTO usage_records
			(id, dedup_key, device, owner, tool, model, input_tokens, output_tokens, cost_usd, recorded_at)
			VALUES ({:id}, {:dedup_key}, {:device}, {:owner}, {:tool}, {:model}, 1, 2, 0.01, {:recorded_at})`).
			Bind(dbx.Params{
				"id":          fmt.Sprintf("retention-record-%04d", i),
				"dedup_key":   fmt.Sprintf("retention-key-%04d", i),
				"device":      "retention-device",
				"owner":       "retention-owner",
				"tool":        "retention-tool",
				"model":       "retention-model",
				"recorded_at": oldTime,
			}).Execute(); err != nil {
			t.Fatalf("insert expired record %d: %v", i, err)
		}
	}
	if _, err := app.DB().NewQuery(`INSERT INTO usage_archived_keys (device, dedup_key)
		VALUES ({:device}, {:dedup_key})`).Bind(dbx.Params{
		"device":    "retention-device",
		"dedup_key": "retention-key-0000",
	}).Execute(); err != nil {
		t.Fatalf("seed archived key: %v", err)
	}

	deleted, err := migrations.PruneExpiredUsageRecords(t.Context(), app, 30)
	if err != nil || deleted != recordCount {
		t.Fatalf("cross-batch prune: deleted=%d err=%v, want %d", deleted, err, recordCount)
	}
	var rawCount, archivedCount int
	if err := app.DB().NewQuery(`SELECT (SELECT COUNT(*) FROM usage_records),
		(SELECT COUNT(*) FROM usage_archived_keys)`).Row(&rawCount, &archivedCount); err != nil {
		t.Fatal(err)
	}
	if rawCount != 0 || archivedCount != recordCount {
		t.Fatalf("after cross-batch prune: raw=%d archived=%d, want 0 and %d", rawCount, archivedCount, recordCount)
	}
	if deleted, err := migrations.PruneExpiredUsageRecords(t.Context(), app, 30); err != nil || deleted != 0 {
		t.Fatalf("idempotent second prune: deleted=%d err=%v", deleted, err)
	}
}

func TestStartRetentionLoopDeduplicatesSameApp(t *testing.T) {
	t.Setenv("TOKENPULSE_RETENTION_DAYS", "30")
	synctest.Test(t, func(t *testing.T) {
		app := &retentionTestApp{}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		waitFirst := migrations.StartRetentionLoop(ctx, app)
		waitSecond := migrations.StartRetentionLoop(t.Context(), app)
		done := make(chan struct{}, 2)
		go func() { waitFirst(); done <- struct{}{} }()
		go func() { waitSecond(); done <- struct{}{} }()
		synctest.Wait()
		if len(done) != 0 {
			t.Fatal("wait returned before cancellation")
		}

		// Only the first context is canceled. An independent second loop would still be running.
		cancel()
		synctest.Wait()
		if len(done) != 2 {
			t.Fatal("both callers must return when the first loop exits")
		}
	})
}
