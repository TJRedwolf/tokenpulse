package migrations_test

import (
	"testing"

	"github.com/TJRedwolf/tokenpulse/hub/migrations"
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

	for _, name := range []string{"users", "devices", "usage_records", "model_prices"} {
		col, err := app.FindCollectionByNameOrId(name)
		if err != nil || col == nil {
			t.Fatalf("expected collection %q to exist, err=%v", name, err)
		}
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
