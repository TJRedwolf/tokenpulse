package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/TJRedwolf/tokenpulse/hub/api"
	"github.com/TJRedwolf/tokenpulse/hub/migrations"
	"github.com/TJRedwolf/tokenpulse/hub/pricing"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"
)

type testEnv struct {
	app        *tests.TestApp
	handler    http.Handler
	pricingSvc *pricing.Service
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	app, err := tests.NewTestApp(t.TempDir())
	if err != nil {
		t.Fatalf("NewTestApp: %v", err)
	}
	t.Cleanup(app.Cleanup)

	if err := migrations.EnsureSchema(app); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}

	pricingSvc := pricing.NewService(app)
	if err := pricingSvc.SeedDefaults(); err != nil {
		t.Fatalf("SeedDefaults: %v", err)
	}
	if err := pricingSvc.LoadFromDB(); err != nil {
		t.Fatalf("LoadFromDB: %v", err)
	}

	r, err := apis.NewRouter(app)
	if err != nil {
		t.Fatalf("NewRouter: %v", err)
	}
	api.Register(r, pricingSvc)

	mux, err := r.BuildMux()
	if err != nil {
		t.Fatalf("BuildMux: %v", err)
	}

	return &testEnv{
		app:        app,
		handler:    mux,
		pricingSvc: pricingSvc,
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
	u.SetPassword("testpass12345")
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

func TestDeviceLifecycleHeartbeatIngestAndAnalytics(t *testing.T) {
	env := newTestEnv(t)

	adminUser, adminTok := env.createUser(t, "admin@example.com", "admin", "core", true)
	aliceUser, aliceTok := env.createUser(t, "alice@example.com", "member", "alpha", false)
	bobUser, bobTok := env.createUser(t, "bob@example.com", "member", "alpha", true)
	carolUser, carolTok := env.createUser(t, "carol@example.com", "member", "beta", true)
	_, _, _ = adminUser, aliceUser, carolUser

	// 1. Alice creates a device -> receives one-time plaintext token.
	createResp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", aliceTok, protocol.CreateDeviceRequest{
		Name:      "Alice MacBook",
		GroupName: "workstation",
		Tags:      []string{"macos", "laptop"},
	})
	if createResp.Code != http.StatusCreated {
		t.Fatalf("create device status=%d body=%s", createResp.Code, createResp.Body.String())
	}
	var aliceDev protocol.CreateDeviceResponse
	if err := json.Unmarshal(createResp.Body.Bytes(), &aliceDev); err != nil {
		t.Fatalf("decode create device: %v", err)
	}
	if aliceDev.DeviceID == "" || aliceDev.DeviceToken == "" {
		t.Fatalf("expected non-empty device_id and device_token: %+v", aliceDev)
	}

	// Carol creates a device in team beta.
	carolCreate := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", carolTok, protocol.CreateDeviceRequest{
		Name:      "Carol Linux",
		GroupName: "server",
	})
	if carolCreate.Code != http.StatusCreated {
		t.Fatalf("carol create device status=%d", carolCreate.Code)
	}
	var carolDev protocol.CreateDeviceResponse
	_ = json.Unmarshal(carolCreate.Body.Bytes(), &carolDev)

	// Un-heartbeated device should have nil/omitted last_seen and last_seen_at.
	carolDevsBefore := env.doJSON(t, http.MethodGet, "/api/tokenpulse/devices", carolTok, nil)
	var carolListBefore []protocol.DeviceDTO
	_ = json.Unmarshal(carolDevsBefore.Body.Bytes(), &carolListBefore)
	if len(carolListBefore) != 1 || carolListBefore[0].LastSeen != nil {
		t.Fatalf("expected nil LastSeen for un-heartbeated device, got %+v", carolListBefore)
	}
	if bytes.Contains(carolDevsBefore.Body.Bytes(), []byte("last_seen")) {
		t.Fatalf("expected last_seen to be omitted in JSON, got %s", carolDevsBefore.Body.String())
	}
	carolAnBefore := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=24h", carolTok, nil)
	var carolAn protocol.AnalyticsResponse
	_ = json.Unmarshal(carolAnBefore.Body.Bytes(), &carolAn)
	if len(carolAn.ByDevice) != 1 || carolAn.ByDevice[0].LastSeenAt != nil {
		t.Fatalf("expected nil LastSeenAt for un-heartbeated device, got %+v", carolAn.ByDevice)
	}
	if bytes.Contains(carolAnBefore.Body.Bytes(), []byte("last_seen_at")) {
		t.Fatalf("expected last_seen_at to be omitted in JSON, got %s", carolAnBefore.Body.String())
	}

	// 2. Bearer auth check on heartbeat.
	unauthHB := env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", "invalid-token", protocol.HeartbeatRequest{})
	if unauthHB.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for invalid device token, got %d", unauthHB.Code)
	}

	// Valid heartbeat must NOT overwrite user-customized name.
	hbResp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", aliceDev.DeviceToken, protocol.HeartbeatRequest{
		DeviceID:     aliceDev.DeviceID,
		DeviceName:   "hostname-should-not-overwrite",
		OS:           "darwin",
		Arch:         "arm64",
		AgentVersion: "0.1.0",
		ActiveTools:  []string{protocol.ToolClaudeCode, protocol.ToolCodex},
		Timestamp:    time.Now().UTC(),
	})
	if hbResp.Code != http.StatusOK {
		t.Fatalf("heartbeat status=%d body=%s", hbResp.Code, hbResp.Body.String())
	}

	devRecord, err := env.app.FindRecordById("devices", aliceDev.DeviceID)
	if err != nil {
		t.Fatalf("FindRecordById: %v", err)
	}
	if devRecord.GetString("name") != "Alice MacBook" {
		t.Fatalf("heartbeat overwrote custom device name: got %q", devRecord.GetString("name"))
	}

	// 3. Batch ingest + dedup idempotency + validation rejection.
	now := time.Now().UTC()
	explicitCost := 0.25
	batch := protocol.IngestBatchRequest{
		DeviceID: aliceDev.DeviceID,
		Records: []protocol.UsageRecordDTO{
			{
				DedupKey:         protocol.MakeDedupKey(aliceDev.DeviceID, protocol.ToolClaudeCode, "s1", "m1"),
				Tool:             protocol.ToolClaudeCode,
				Model:            "claude-sonnet-4-20250514",
				InputTokens:      1000,
				OutputTokens:     500,
				CacheReadTokens:  2000,
				CacheWriteTokens: 0,
				RecordedAt:       now.Add(-1 * time.Hour),
				// CostUSD nil -> Hub computes cost
			},
			{
				DedupKey:     protocol.MakeDedupKey(aliceDev.DeviceID, protocol.ToolCodex, "s2", "m2"),
				Tool:         protocol.ToolCodex,
				Model:        "gpt-4o",
				InputTokens:  500,
				OutputTokens: 200,
				RecordedAt:   now.Add(-2 * time.Hour),
				CostUSD:      &explicitCost,
			},
			{
				// Invalid record (empty dedup_key)
				DedupKey:   "",
				Tool:       protocol.ToolClaudeCode,
				Model:      "claude-sonnet-4-20250514",
				RecordedAt: now,
			},
		},
	}

	ingest1 := env.doJSON(t, http.MethodPost, "/api/tokenpulse/ingest", aliceDev.DeviceToken, batch)
	if ingest1.Code != http.StatusOK {
		t.Fatalf("ingest1 status=%d body=%s", ingest1.Code, ingest1.Body.String())
	}
	var ir1 protocol.IngestBatchResponse
	_ = json.Unmarshal(ingest1.Body.Bytes(), &ir1)
	if ir1.Accepted != 2 || ir1.Duplicates != 0 || ir1.Rejected != 1 {
		t.Fatalf("unexpected ingest1 response: %+v", ir1)
	}

	// Re-send same batch -> 2 duplicates, 0 accepted, 1 rejected.
	ingest2 := env.doJSON(t, http.MethodPost, "/api/tokenpulse/ingest", aliceDev.DeviceToken, batch)
	var ir2 protocol.IngestBatchResponse
	_ = json.Unmarshal(ingest2.Body.Bytes(), &ir2)
	if ir2.Accepted != 0 || ir2.Duplicates != 2 || ir2.Rejected != 1 {
		t.Fatalf("unexpected ingest2 idempotency response: %+v", ir2)
	}

	// Carol ingests 1 record for her device.
	_ = env.doJSON(t, http.MethodPost, "/api/tokenpulse/ingest", carolDev.DeviceToken, protocol.IngestBatchRequest{
		DeviceID: carolDev.DeviceID,
		Records: []protocol.UsageRecordDTO{
			{
				DedupKey:     protocol.MakeDedupKey(carolDev.DeviceID, protocol.ToolGeminiCLI, "s3", "m3"),
				Tool:         protocol.ToolGeminiCLI,
				Model:        "gemini-2.5-pro",
				InputTokens:  400,
				OutputTokens: 100,
				RecordedAt:   now.Add(-30 * time.Minute),
			},
		},
	})

	// 4. Multi-dimensional analytics filtering (Alice, 24h, tool=claude-code).
	anResp := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=24h&tool=claude-code", aliceTok, nil)
	if anResp.Code != http.StatusOK {
		t.Fatalf("analytics status=%d body=%s", anResp.Code, anResp.Body.String())
	}
	var an protocol.AnalyticsResponse
	if err := json.Unmarshal(anResp.Body.Bytes(), &an); err != nil {
		t.Fatalf("decode analytics: %v", err)
	}
	if an.KPI.RecordCount != 1 || an.KPI.TotalTokens != 3500 {
		t.Fatalf("expected 1 claude-code record with 3500 tokens, got %+v", an.KPI)
	}
	if an.KPI.CacheHitRate <= 0 || an.KPI.CacheSavingsUSD <= 0 {
		t.Fatalf("expected positive cache_hit_rate and cache_savings_usd, got %+v", an.KPI)
	}
	if an.KPI.ActiveDevices != 1 {
		t.Fatalf("expected 1 active device for alice, got %d", an.KPI.ActiveDevices)
	}
	if len(an.ByDevice) != 1 || an.ByDevice[0].TodayTokens != 3500 {
		t.Fatalf("expected alice device today_tokens=3500, got %+v", an.ByDevice)
	}

	// 5. Member vs Admin isolation:
	// - Alice (share_team_view=false) sees only her 1 device.
	aliceDevs := env.doJSON(t, http.MethodGet, "/api/tokenpulse/devices", aliceTok, nil)
	var aliceList []protocol.DeviceDTO
	_ = json.Unmarshal(aliceDevs.Body.Bytes(), &aliceList)
	if len(aliceList) != 1 {
		t.Fatalf("alice expected 1 device, got %d", len(aliceList))
	}

	// - Bob (team_group=alpha, share_team_view=true) sees Alice's device (1), NOT Carol's.
	bobDevs := env.doJSON(t, http.MethodGet, "/api/tokenpulse/devices", bobTok, nil)
	var bobList []protocol.DeviceDTO
	_ = json.Unmarshal(bobDevs.Body.Bytes(), &bobList)
	if len(bobList) != 1 || bobList[0].ID != aliceDev.DeviceID {
		t.Fatalf("bob expected alice's device via team_group, got %+v", bobList)
	}

	// - Bob cannot modify Alice's device (403).
	newName := "Hijacked"
	bobPatch := env.doJSON(t, http.MethodPatch, "/api/tokenpulse/devices/"+aliceDev.DeviceID, bobTok, protocol.UpdateDeviceRequest{
		Name: &newName,
	})
	if bobPatch.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for bob editing alice device, got %d", bobPatch.Code)
	}

	// - Admin sees all 2 devices (Alice + Carol).
	adminDevs := env.doJSON(t, http.MethodGet, "/api/tokenpulse/devices", adminTok, nil)
	var adminList []protocol.DeviceDTO
	_ = json.Unmarshal(adminDevs.Body.Bytes(), &adminList)
	if len(adminList) != 2 {
		t.Fatalf("admin expected 2 devices, got %d", len(adminList))
	}
	for _, d := range adminList {
		if d.ID == aliceDev.DeviceID && d.LastSeen == nil {
			t.Fatalf("expected non-nil LastSeen for heartbeated device alice")
		}
	}
	_ = bobUser

	// 6. Pricing GET/PUT endpoints (admin-only PUT, authenticated GET).
	nonAdminPutPrice := env.doJSON(t, http.MethodPut, "/api/tokenpulse/pricing", aliceTok, protocol.UpdateModelPriceRequest{
		Model:              "custom-test-model",
		InputCostPerToken:  0.00001,
		OutputCostPerToken: 0.00002,
	})
	if nonAdminPutPrice.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin PUT pricing, got %d body=%s", nonAdminPutPrice.Code, nonAdminPutPrice.Body.String())
	}

	putPrice := env.doJSON(t, http.MethodPut, "/api/tokenpulse/pricing", adminTok, protocol.UpdateModelPriceRequest{
		Model:              "custom-test-model",
		InputCostPerToken:  0.00001,
		OutputCostPerToken: 0.00002,
	})
	if putPrice.Code != http.StatusOK {
		t.Fatalf("PUT pricing status=%d body=%s", putPrice.Code, putPrice.Body.String())
	}
	getPrices := env.doJSON(t, http.MethodGet, "/api/tokenpulse/pricing", aliceTok, nil)
	if getPrices.Code != http.StatusOK {
		t.Fatalf("GET pricing status=%d", getPrices.Code)
	}
}
