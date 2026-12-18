package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"testing"

	"github.com/TJRedwolf/tokenpulse/hub/migrations"
	"github.com/TJRedwolf/tokenpulse/hub/pricing"
	"github.com/TJRedwolf/tokenpulse/hub/updates"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"
)

const testPasswordHash = "$2a$10$.5Elh8fgxypNUWhpUUr/xOa2sZm0VIaE0qWuGGl9otUfobb46T1Pq"

var templateDataDir string

func TestMain(m *testing.M) {
	emptyDir, err := os.MkdirTemp("", "tokenpulse-api-tpl-*")
	if err != nil {
		panic(err)
	}
	app, err := tests.NewTestApp(emptyDir)
	_ = os.RemoveAll(emptyDir)
	if err != nil {
		panic(err)
	}
	if err := migrations.EnsureSchema(app); err != nil {
		app.Cleanup()
		panic(err)
	}
	templateDataDir = app.DataDir()
	_, _ = app.DB().NewQuery("PRAGMA wal_checkpoint(TRUNCATE)").Execute()
	_, _ = app.AuxDB().NewQuery("PRAGMA wal_checkpoint(TRUNCATE)").Execute()
	app.ClearBootstrap()

	code := m.Run()
	_ = os.RemoveAll(templateDataDir)
	os.Exit(code)
}

type testEnv struct {
	app        *tests.TestApp
	handler    http.Handler
	pricingSvc *pricing.Service
	updatesSvc *updates.Service
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	app, err := tests.NewTestApp(templateDataDir)
	if err != nil {
		t.Fatalf("NewTestApp: %v", err)
	}
	t.Cleanup(app.Cleanup)

	// pricing.NewService already preloads FallbackRates() into memory; tests that need
	// seeded model_prices DB rows can call pricingSvc.SeedDefaults() explicitly.
	pricingSvc := pricing.NewService(app)

	updatesSvc := updates.NewService("0.2.0")
	updatesSvc.SetCheckEnabled(false)

	r, err := apis.NewRouter(app)
	if err != nil {
		t.Fatalf("NewRouter: %v", err)
	}
	Register(r, pricingSvc, updatesSvc)

	mux, err := r.BuildMux()
	if err != nil {
		t.Fatalf("BuildMux: %v", err)
	}

	return &testEnv{
		app:        app,
		handler:    mux,
		pricingSvc: pricingSvc,
		updatesSvc: updatesSvc,
	}
}

func (e *testEnv) createUser(t *testing.T, email, role, teamGroup string, shareTeamView bool) (*core.Record, string) {
	t.Helper()
	col, err := e.app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatalf("find users: %v", err)
	}
	u := core.NewRecord(col)
	u.SetEmail(email)
	u.SetRaw("password", &core.PasswordFieldValue{Hash: testPasswordHash})
	u.Set("role", role)
	u.Set("team_group", teamGroup)
	u.Set("share_team_view", shareTeamView)
	if err := e.app.Save(u); err != nil {
		t.Fatalf("save user %s: %v", email, err)
	}
	tok, err := u.NewAuthToken()
	if err != nil {
		t.Fatalf("NewAuthToken: %v", err)
	}
	return u, tok
}

func (e *testEnv) doJSON(t *testing.T, method, path, token string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode body: %v", err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	return rec
}

func (env *testEnv) addDeviceUsage(test *testing.T, token string, records ...protocol.UsageRecordDTO) protocol.CreateDeviceResponse {
	test.Helper()
	created := env.doJSON(test, http.MethodPost, "/api/tokenpulse/devices", token, protocol.CreateDeviceRequest{Name: "fixture-host"})
	var device protocol.CreateDeviceResponse
	if created.Code != http.StatusCreated || json.Unmarshal(created.Body.Bytes(), &device) != nil {
		test.Fatalf("create device fixture: HTTP %d", created.Code)
	}
	for index := range records {
		records[index].DedupKey = strconv.Itoa(index)
		if records[index].Tool == "" {
			records[index].Tool = "fixture-tool"
		}
		if records[index].Model == "" {
			records[index].Model = "fixture-model"
		}
	}
	response := env.doJSON(test, http.MethodPost, "/api/tokenpulse/ingest", device.DeviceToken, protocol.IngestBatchRequest{Records: records})
	var ack protocol.IngestBatchResponse
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &ack) != nil || ack.Accepted != len(records) {
		test.Fatalf("fixture ingest: HTTP %d, %+v", response.Code, ack)
	}
	return device
}
