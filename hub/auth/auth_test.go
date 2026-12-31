package auth

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"
	"github.com/pocketbase/pocketbase/tools/router"
)

type authTestApp struct {
	core.App
	peers         []*core.Record
	err           error
	findCalls     int
	gotCollection any
	gotConditions []dbx.Expression
}

func (a *authTestApp) FindAllRecords(collection any, conditions ...dbx.Expression) ([]*core.Record, error) {
	a.findCalls++
	a.gotCollection = collection
	a.gotConditions = conditions
	return a.peers, a.err
}

func newAuthTestRecord(id string, fields map[string]any) *core.Record {
	record := core.NewRecord(core.NewAuthCollection("users"))
	record.Id = id
	if fields != nil {
		for key, value := range fields {
			record.SetRaw(key, value)
		}
	}
	return record
}

func newAuthTestEvent(record *core.Record) *core.RequestEvent {
	return &core.RequestEvent{Auth: record}
}

func TestGenerateDeviceToken(t *testing.T) {
	plaintext, tokenHash, err := GenerateDeviceToken()
	if err != nil {
		t.Fatalf("GenerateDeviceToken() error = %v", err)
	}
	if len(plaintext) != 71 {
		t.Fatalf("generated token length = %d, want 71", len(plaintext))
	}
	if len(tokenHash) != 64 {
		t.Fatalf("generated token hash length = %d, want 64", len(tokenHash))
	}
	if strings.ContainsAny(plaintext, " \t\r\n") {
		t.Fatalf("generated token contains whitespace")
	}
	if got := HashToken(plaintext); got != tokenHash {
		t.Fatalf("generated token hash = %q, HashToken() = %q", tokenHash, got)
	}

	second, _, err := GenerateDeviceToken()
	if err != nil {
		t.Fatalf("second GenerateDeviceToken() error = %v", err)
	}
	if second == plaintext {
		t.Fatalf("two generated tokens are identical")
	}
}

func TestHashToken(t *testing.T) {
	first := HashToken("sample-abc")
	if len(first) != 64 {
		t.Fatalf("HashToken() length = %d, want 64", len(first))
	}
	if first != HashToken("sample-abc") {
		t.Fatalf("HashToken() is not deterministic")
	}
	if first == HashToken("sample-def") {
		t.Fatalf("different inputs produced the same hash")
	}
}

const bearerScheme = "Bearer"

func TestParseBearerToken(t *testing.T) {
	const tok = "a"
	tests := []struct {
		name   string
		header string
		want   string
		valid  bool
	}{
		{name: "missing", header: ""},
		{name: "whitespace only", header: " \t "},
		{name: "scheme only", header: bearerScheme},
		{name: "case insensitive", header: "bEaReR" + " " + tok, want: tok, valid: true},
		{name: "extra whitespace", header: "  " + bearerScheme + "\t " + tok + "  ", want: tok, valid: true},
		{name: "wrong scheme", header: "Basic" + " " + tok},
		{name: "multiple segments", header: bearerScheme + " " + tok + " b"},
		{name: "tab separated multiple segments", header: bearerScheme + "\t" + tok + "\tb"},
		{name: "comma separated values", header: bearerScheme + " " + tok + ",b"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, valid := parseBearerToken(tt.header)
			if got != tt.want || valid != tt.valid {
				t.Fatalf("parseBearerToken(%q) = (%q, %t), want (%q, %t)", tt.header, got, valid, tt.want, tt.valid)
			}
		})
	}
}

func TestIsPublicReadOnly(t *testing.T) {
	for _, tt := range []struct {
		value string
		want  bool
	}{
		{value: "true", want: true},
		{value: " TRUE ", want: true},
		{value: "1", want: true},
		{value: "yes", want: true},
		{value: "on", want: false},
		{value: "false", want: false},
		{value: "", want: false},
	} {
		t.Run(tt.value, func(t *testing.T) {
			t.Setenv("TOKENPULSE_PUBLIC_READONLY", tt.value)
			if got := IsPublicReadOnly(); got != tt.want {
				t.Fatalf("IsPublicReadOnly() = %t, want %t", got, tt.want)
			}
		})
	}
}

func TestIsGuestAndIsAdmin(t *testing.T) {
	guest := &core.RequestEvent{}
	if !IsGuest(guest) {
		t.Fatal("nil Auth event is not considered a guest")
	}
	if IsAdmin(guest) {
		t.Fatal("nil Auth event is considered an admin")
	}

	for _, tt := range []struct {
		name string
		role string
		want bool
	}{
		{name: "admin role", role: "admin", want: true},
		{name: "case insensitive admin role", role: "AdMiN", want: true},
		{name: "ordinary role", role: "member", want: false},
		{name: "blank role", role: "", want: false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			event := newAuthTestEvent(newAuthTestRecord("user-a", map[string]any{"role": tt.role}))
			if got := IsAdmin(event); got != tt.want {
				t.Fatalf("IsAdmin() = %t, want %t", got, tt.want)
			}
			if IsGuest(event) {
				t.Fatal("authenticated event is considered a guest")
			}
		})
	}

	superuser := core.NewRecord(core.NewAuthCollection("_superusers"))
	superuser.Id = "superuser-a"
	if !IsAdmin(newAuthTestEvent(superuser)) {
		t.Fatal("superuser event is not considered an admin")
	}
}

func TestRequireAuthOrPublicReadOnly(t *testing.T) {
	authenticated := newAuthTestEvent(newAuthTestRecord("user-a", nil))
	t.Setenv("TOKENPULSE_PUBLIC_READONLY", "false")
	if err := RequireAuthOrPublicReadOnly().Func(authenticated); err != nil {
		t.Fatalf("authenticated request was rejected: %v", err)
	}

	guest := &core.RequestEvent{}
	if err := RequireAuthOrPublicReadOnly().Func(guest); err == nil {
		t.Fatal("guest request was accepted when public read-only was disabled")
	}

	t.Setenv("TOKENPULSE_PUBLIC_READONLY", "yes")
	if err := RequireAuthOrPublicReadOnly().Func(guest); err != nil {
		t.Fatalf("public read-only guest request was rejected: %v", err)
	}
}

func TestDeviceFromEvent(t *testing.T) {
	event := &core.RequestEvent{}
	if got := DeviceFromEvent(event); got != nil {
		t.Fatalf("DeviceFromEvent(empty event) = %v, want nil", got)
	}

	device := newAuthTestRecord("device-a", nil)
	event.Set(deviceContextKey, device)
	if got := DeviceFromEvent(event); got != device {
		t.Fatalf("DeviceFromEvent() = %p, want %p", got, device)
	}

	event.Set(deviceContextKey, "wrong-type")
	if got := DeviceFromEvent(event); got != nil {
		t.Fatalf("DeviceFromEvent(wrong type) = %v, want nil", got)
	}
}

func TestVisibleOwnerIDs(t *testing.T) {
	t.Setenv("TOKENPULSE_PUBLIC_READONLY", "false")

	if _, isAll, err := VisibleOwnerIDs(&authTestApp{}, &core.RequestEvent{}); err == nil || isAll {
		t.Fatalf("guest VisibleOwnerIDs() = (isAll %t, err %v), want an error and isAll false", isAll, err)
	}

	t.Setenv("TOKENPULSE_PUBLIC_READONLY", "true")
	if ids, isAll, err := VisibleOwnerIDs(&authTestApp{}, &core.RequestEvent{}); err != nil || !isAll || ids != nil {
		t.Fatalf("public guest VisibleOwnerIDs() = (%v, %t, %v), want (nil, true, nil)", ids, isAll, err)
	}

	admin := newAuthTestEvent(newAuthTestRecord("admin-a", map[string]any{"role": "ADMIN"}))
	if ids, isAll, err := VisibleOwnerIDs(&authTestApp{}, admin); err != nil || !isAll || ids != nil {
		t.Fatalf("admin VisibleOwnerIDs() = (%v, %t, %v), want (nil, true, nil)", ids, isAll, err)
	}

	t.Setenv("TOKENPULSE_PUBLIC_READONLY", "false")
	user := newAuthTestEvent(newAuthTestRecord("user-a", map[string]any{
		"team_group":      " team-a ",
		"share_team_view": true,
	}))
	app := &authTestApp{
		peers: []*core.Record{
			newAuthTestRecord("user-a", nil),
			newAuthTestRecord("user-b", nil),
			newAuthTestRecord("user-c", nil),
		},
	}
	ids, isAll, err := VisibleOwnerIDs(app, user)
	if err != nil {
		t.Fatalf("team VisibleOwnerIDs() error = %v", err)
	}
	if isAll || !reflect.DeepEqual(ids, []string{"user-a", "user-b", "user-c"}) {
		t.Fatalf("team VisibleOwnerIDs() = (%v, %t), want ([user-a user-b user-c], false)", ids, isAll)
	}
	if app.findCalls != 1 || app.gotCollection != "users" {
		t.Fatalf("team lookup calls = %d, collection = %v, want one lookup on users", app.findCalls, app.gotCollection)
	}
	wantConditions := []dbx.Expression{dbx.HashExp{"team_group": "team-a", "share_team_view": true}}
	if !reflect.DeepEqual(app.gotConditions, wantConditions) {
		t.Fatalf("team lookup conditions = %v, want %v", app.gotConditions, wantConditions)
	}

	noShare := newAuthTestEvent(newAuthTestRecord("user-a", map[string]any{
		"team_group":      "team-a",
		"share_team_view": false,
	}))
	noShareApp := &authTestApp{peers: app.peers}
	ids, isAll, err = VisibleOwnerIDs(noShareApp, noShare)
	if err != nil || isAll || !reflect.DeepEqual(ids, []string{"user-a"}) || noShareApp.findCalls != 0 {
		t.Fatalf("non-sharing VisibleOwnerIDs() = (%v, %t, %v), calls = %d", ids, isAll, err, noShareApp.findCalls)
	}

	blankGroup := newAuthTestEvent(newAuthTestRecord("user-a", map[string]any{
		"team_group":      " \t ",
		"share_team_view": true,
	}))
	blankApp := &authTestApp{peers: app.peers}
	ids, isAll, err = VisibleOwnerIDs(blankApp, blankGroup)
	if err != nil || isAll || !reflect.DeepEqual(ids, []string{"user-a"}) || blankApp.findCalls != 0 {
		t.Fatalf("blank-group VisibleOwnerIDs() = (%v, %t, %v), calls = %d", ids, isAll, err, blankApp.findCalls)
	}

	sentinel := errors.New("team lookup failed")
	errorApp := &authTestApp{err: sentinel}
	_, isAll, err = VisibleOwnerIDs(errorApp, user)
	if !errors.Is(err, sentinel) || isAll {
		t.Fatalf("failed team lookup = (isAll %t, err %v), want wrapped error and isAll false", isAll, err)
	}
}

func TestCanViewOwner(t *testing.T) {
	t.Setenv("TOKENPULSE_PUBLIC_READONLY", "false")
	user := newAuthTestEvent(newAuthTestRecord("user-a", map[string]any{
		"team_group":      "team-a",
		"share_team_view": true,
	}))
	app := &authTestApp{peers: []*core.Record{newAuthTestRecord("user-b", nil)}}

	for _, tt := range []struct {
		owner string
		want  bool
	}{
		{owner: "user-a", want: true},
		{owner: "user-b", want: true},
		{owner: "user-c", want: false},
	} {
		t.Run(tt.owner, func(t *testing.T) {
			got, err := CanViewOwner(app, user, tt.owner)
			if err != nil || got != tt.want {
				t.Fatalf("CanViewOwner(%q) = (%t, %v), want (%t, nil)", tt.owner, got, err, tt.want)
			}
		})
	}

	admin := newAuthTestEvent(newAuthTestRecord("admin-a", map[string]any{"role": "admin"}))
	if got, err := CanViewOwner(&authTestApp{}, admin, "unknown"); err != nil || !got {
		t.Fatalf("admin CanViewOwner() = (%t, %v), want (true, nil)", got, err)
	}
	if got, err := CanViewOwner(&authTestApp{}, &core.RequestEvent{}, "user-a"); err == nil || got {
		t.Fatalf("guest CanViewOwner() = (%t, %v), want false and an error", got, err)
	}
}

func TestVisibleOwnerIDsLiteralTeamGroups(t *testing.T) {
	for _, teamGroup := range []string{
		"fixture-team",
		"\uFEFFfixture-team",
		"literal\\ufefffixture-team",
		"quote\"team",
		"slash\\team",
		"x\" || share_team_view = true || team_group = \"x",
	} {
		t.Run(teamGroup, func(t *testing.T) {
			app, err := tests.NewTestApp(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(app.Cleanup)
			users, err := app.FindCollectionByNameOrId("users")
			if err != nil {
				t.Fatal(err)
			}
			users.Fields.Add(&core.TextField{Name: "team_group", Max: 64}, &core.BoolField{Name: "share_team_view"})
			if err := app.Save(users); err != nil {
				t.Fatal(err)
			}
			createUser := func(email, group string, sharing bool) *core.Record {
				t.Helper()
				user := core.NewRecord(users)
				user.SetEmail(email)
				user.SetRaw("password", &core.PasswordFieldValue{Hash: "$2a$10$.5Elh8fgxypNUWhpUUr/xOa2sZm0VIaE0qWuGGl9otUfobb46T1Pq"})
				user.Set("team_group", group)
				user.Set("share_team_view", sharing)
				if err := app.Save(user); err != nil {
					t.Fatal(err)
				}
				return user
			}
			caller := createUser("caller@example.com", teamGroup, true)
			peer := createUser("peer@example.com", teamGroup, true)
			hidden := createUser("hidden@example.com", teamGroup, false)
			otherGroup := "other-team"
			if strings.HasPrefix(teamGroup, "\uFEFF") {
				otherGroup = strings.TrimPrefix(teamGroup, "\uFEFF")
			}
			outsider := createUser("outsider@example.com", otherGroup, true)
			for _, user := range []*core.Record{caller, peer} {
				ids, isAll, err := VisibleOwnerIDs(app, newAuthTestEvent(user))
				if err != nil || isAll {
					t.Fatalf("VisibleOwnerIDs() = (%v, %t, %v)", ids, isAll, err)
				}
				seen := map[string]bool{}
				for _, id := range ids {
					seen[id] = true
				}
				if len(ids) != 2 || !seen[caller.Id] || !seen[peer.Id] || seen[hidden.Id] || seen[outsider.Id] {
					t.Errorf("visible IDs = %v, want exactly the two sharing members", ids)
				}
			}
			ids, isAll, err := VisibleOwnerIDs(app, newAuthTestEvent(hidden))
			if err != nil || isAll || !reflect.DeepEqual(ids, []string{hidden.Id}) {
				t.Fatalf("non-sharing member visibility = (%v, %t, %v)", ids, isAll, err)
			}
		})
	}
}

func TestCanModifyDevice(t *testing.T) {
	device := newAuthTestRecord("device-a", map[string]any{"owner": "user-a"})
	owner := newAuthTestEvent(newAuthTestRecord("user-a", map[string]any{"role": "member"}))
	other := newAuthTestEvent(newAuthTestRecord("user-b", map[string]any{"role": "member"}))
	admin := newAuthTestEvent(newAuthTestRecord("admin-a", map[string]any{"role": "admin"}))

	if !CanModifyDevice(owner, device) {
		t.Fatal("owner cannot modify their device")
	}
	if CanModifyDevice(other, device) {
		t.Fatal("other user can modify the device")
	}
	if !CanModifyDevice(admin, device) {
		t.Fatal("admin cannot modify another user's device")
	}
	if CanModifyDevice(&core.RequestEvent{}, device) {
		t.Fatal("guest can modify a device")
	}
	if CanModifyDevice(owner, nil) {
		t.Fatal("user can modify a nil device")
	}
}

const testDeviceID = "device000000001"

func newDeviceTokenTestApp(t *testing.T, token string, disabled bool) *tests.TestApp {
	t.Helper()

	app, err := tests.NewTestApp(t.TempDir())
	if err != nil {
		t.Fatalf("create test app: %v", err)
	}
	t.Cleanup(app.Cleanup)

	devices := core.NewBaseCollection("devices")
	devices.Fields.Add(&core.TextField{Name: "token_hash"}, &core.BoolField{Name: "disabled"})
	if err := app.Save(devices); err != nil {
		t.Fatalf("create devices collection: %v", err)
	}

	device := core.NewRecord(devices)
	device.Id = testDeviceID
	device.Set("token_hash", HashToken(token))
	device.Set("disabled", disabled)
	if err := app.Save(device); err != nil {
		t.Fatalf("save device: %v", err)
	}
	return app
}

func TestRequireDeviceToken(t *testing.T) {
	const tok = "a"
	const other = "b"
	for _, tt := range []struct {
		name     string
		token    string
		disabled bool
		header   string
		wantErr  bool
		wantCode int
		wantID   string
	}{
		{
			name:     "valid device",
			token:    tok,
			header:   "  bEaReR" + "\t" + tok + "  ",
			wantID:   testDeviceID,
			wantCode: http.StatusOK,
		},
		{
			name:     "disabled device",
			token:    tok,
			disabled: true,
			header:   bearerScheme + " " + tok,
			wantErr:  true,
			wantCode: http.StatusForbidden,
		},
		{
			name:     "invalid token",
			token:    tok,
			header:   bearerScheme + " " + other,
			wantErr:  true,
			wantCode: http.StatusUnauthorized,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			app := newDeviceTokenTestApp(t, tt.token, tt.disabled)
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.Header.Set("Authorization", tt.header)
			e := &core.RequestEvent{App: app}
			e.Request = req
			e.Response = httptest.NewRecorder()

			err := RequireDeviceToken().Func(e)
			if (err != nil) != tt.wantErr {
				t.Fatalf("RequireDeviceToken() error = %v, want error: %t", err, tt.wantErr)
			}
			if err != nil {
				apiErr, ok := err.(*router.ApiError)
				if !ok {
					t.Fatalf("RequireDeviceToken() error type = %T, want *router.ApiError", err)
				}
				if apiErr.Status != tt.wantCode {
					t.Fatalf("RequireDeviceToken() status = %d, want %d", apiErr.Status, tt.wantCode)
				}
			}
			device := DeviceFromEvent(e)
			if tt.wantID == "" {
				if device != nil {
					t.Fatalf("DeviceFromEvent() = %v, want nil", device)
				}
				return
			}
			if device == nil || device.Id != tt.wantID {
				t.Fatalf("DeviceFromEvent() = %v, want device %q", device, tt.wantID)
			}
		})
	}
}

func TestHashTokenLowercaseHex(t *testing.T) {
	alpha, beta := HashToken("alpha"), HashToken("beta")
	format := regexp.MustCompile(`^[0-9a-f]{64}$`)
	if !format.MatchString(alpha) || !format.MatchString(beta) {
		t.Fatal("HashToken must return exactly 64 lowercase hexadecimal characters")
	}
	if alpha != HashToken("alpha") {
		t.Fatal("HashToken returned different results for the same input")
	}
	if alpha == beta {
		t.Fatal("HashToken returned the same result for different inputs")
	}
}
