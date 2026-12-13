package migrations_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/TJRedwolf/tokenpulse/hub/migrations"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"
)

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

	for _, name := range []string{"users", "devices", "usage_records", "model_prices", "profile_pages"} {
		col, err := app.FindCollectionByNameOrId(name)
		if err != nil || col == nil {
			t.Fatalf("expected collection %q to exist, err=%v", name, err)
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
	for _, field := range []string{"role", "team_group", "share_team_view"} {
		if usersCol.Fields.GetByName(field) == nil {
			t.Fatalf("expected users field %q to exist", field)
		}
	}

	// Verify OnRecordCreate hook sets default role="member" when omitted.
	migrations.Register(app)
	user := core.NewRecord(usersCol)
	user.SetEmail("alice@example.com")
	user.SetPassword("password12345")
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
	admin.SetPassword("password12345")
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

func TestHourlyRollupsAndRetentionPruning(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatalf("NewTestApp: %v", err)
	}
	defer app.Cleanup()

	if err := migrations.EnsureSchema(app); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}

	// Verify usage_hourly_rollups table exists.
	var tbl string
	if err := app.DB().NewQuery("SELECT name FROM sqlite_master WHERE type='table' AND name='usage_hourly_rollups'").Row(&tbl); err != nil || tbl != "usage_hourly_rollups" {
		t.Fatalf("expected usage_hourly_rollups table, got %q (err=%v)", tbl, err)
	}

	usersCol, _ := app.FindCollectionByNameOrId("users")
	u := core.NewRecord(usersCol)
	u.SetEmail("ret@example.com")
	u.SetPassword("password12345")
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
}
