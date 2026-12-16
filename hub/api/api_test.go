package api

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/csv"
	"encoding/json"
	"encoding/xml"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/TJRedwolf/tokenpulse/hub/fx"
	"github.com/TJRedwolf/tokenpulse/hub/migrations"
	"github.com/TJRedwolf/tokenpulse/hub/notify"
	"github.com/TJRedwolf/tokenpulse/hub/pricing"
	"github.com/TJRedwolf/tokenpulse/hub/updates"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/dbx"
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
		DeviceID:     "agent-local-id",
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
	var heartbeat protocol.HeartbeatResponse
	if err := json.Unmarshal(hbResp.Body.Bytes(), &heartbeat); err != nil || heartbeat.DeviceID != aliceDev.DeviceID {
		t.Fatalf("heartbeat device=%q, want server ID %q: %v", heartbeat.DeviceID, aliceDev.DeviceID, err)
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
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	claudeRecordedAt := now.Add(-1 * time.Hour)
	if claudeRecordedAt.Before(todayStart) {
		claudeRecordedAt = todayStart
	}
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
				CacheWriteTokens: 1000,
				RecordedAt:       claudeRecordedAt,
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
	if an.KPI.RecordCount != 1 || an.KPI.TotalTokens != 4500 {
		t.Fatalf("expected 1 claude-code record with 4500 tokens, got %+v", an.KPI)
	}
	if math.Abs(an.KPI.CacheHitRate-0.5) > 1e-9 || an.KPI.CacheSavingsUSD <= 0 {
		t.Fatalf("expected cache_hit_rate=0.5 (2000/(1000+2000+1000)) and positive cache_savings_usd, got %+v", an.KPI)
	}
	if an.KPI.ActiveDevices != 1 {
		t.Fatalf("expected 1 active device for alice, got %d", an.KPI.ActiveDevices)
	}
	if len(an.ByDevice) != 1 || an.ByDevice[0].TodayTokens != 4500 {
		t.Fatalf("expected alice device today_tokens=4500, got %+v", an.ByDevice)
	}

	// 5. Member vs Admin isolation:
	// - Alice (share_team_view=false) sees only her 1 device.
	aliceDevs := env.doJSON(t, http.MethodGet, "/api/tokenpulse/devices", aliceTok, nil)
	var aliceList []protocol.DeviceDTO
	_ = json.Unmarshal(aliceDevs.Body.Bytes(), &aliceList)
	if len(aliceList) != 1 {
		t.Fatalf("alice expected 1 device, got %d", len(aliceList))
	}

	// - Bob (team_group=alpha, share_team_view=true) must NOT see Alice's device because Alice opted out (share_team_view=false).
	bobDevs := env.doJSON(t, http.MethodGet, "/api/tokenpulse/devices", bobTok, nil)
	var bobList []protocol.DeviceDTO
	_ = json.Unmarshal(bobDevs.Body.Bytes(), &bobList)
	if len(bobList) != 0 {
		t.Fatalf("bob expected 0 devices when teammate alice opted out of share_team_view, got %+v", bobList)
	}

	// - Bob cannot modify Alice's device (403).
	newName := "Hijacked"
	bobPatch := env.doJSON(t, http.MethodPatch, "/api/tokenpulse/devices/"+aliceDev.DeviceID, bobTok, protocol.UpdateDeviceRequest{
		Name: &newName,
	})
	if bobPatch.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for bob editing alice device, got %d", bobPatch.Code)
	}

	// - Symmetric share_team_view: when Alice opts in and Bob has a device in alpha,
	//   Bob sees Alice + Bob (2) and NOT Carol (beta).
	bobCreate := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", bobTok, protocol.CreateDeviceRequest{
		Name: "Bob Desktop",
	})
	if bobCreate.Code != http.StatusCreated {
		t.Fatalf("bob create device status=%d", bobCreate.Code)
	}
	var bobDev protocol.CreateDeviceResponse
	_ = json.Unmarshal(bobCreate.Body.Bytes(), &bobDev)
	shareTrue := true
	if r := env.doJSON(t, http.MethodPatch, "/api/tokenpulse/me", aliceTok, protocol.UpdateProfileRequest{
		ShareTeamView: &shareTrue,
	}); r.Code != http.StatusOK {
		t.Fatalf("alice enable share_team_view status=%d body=%s", r.Code, r.Body.String())
	}
	bobSharedDevs := env.doJSON(t, http.MethodGet, "/api/tokenpulse/devices", bobTok, nil)
	var bobSharedList []protocol.DeviceDTO
	_ = json.Unmarshal(bobSharedDevs.Body.Bytes(), &bobSharedList)
	seen := map[string]bool{}
	for _, d := range bobSharedList {
		seen[d.ID] = true
	}
	if len(bobSharedList) != 2 || !seen[aliceDev.DeviceID] || !seen[bobDev.DeviceID] || seen[carolDev.DeviceID] {
		t.Fatalf("expected bob to see alice+bob in alpha and not carol, got %+v", bobSharedList)
	}

	// - Admin sees all 3 devices (Alice + Bob + Carol).
	adminDevs := env.doJSON(t, http.MethodGet, "/api/tokenpulse/devices", adminTok, nil)
	var adminList []protocol.DeviceDTO
	_ = json.Unmarshal(adminDevs.Body.Bytes(), &adminList)
	if len(adminList) != 3 {
		t.Fatalf("admin expected 3 devices, got %d", len(adminList))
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

func TestAnalyticsSQLAggregationAccuracy(t *testing.T) {
	env := newTestEnv(t)

	_, adminTok := env.createUser(t, "admin@example.com", "admin", "CoreTeam", true)
	aliceUser, aliceTok := env.createUser(t, "alice@example.com", "member", "AlphaTeam", false)
	carolUser, carolTok := env.createUser(t, "carol@example.com", "member", "BetaTeam", false)

	// Create devices: Alice has group_name="workstation", Carol has group_name="server".
	createDev := func(tok, name, group string) protocol.CreateDeviceResponse {
		resp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", tok, protocol.CreateDeviceRequest{
			Name:      name,
			GroupName: group,
		})
		if resp.Code != http.StatusCreated {
			t.Fatalf("create device %s status=%d", name, resp.Code)
		}
		var out protocol.CreateDeviceResponse
		_ = json.Unmarshal(resp.Body.Bytes(), &out)
		return out
	}

	aliceDev := createDev(aliceTok, "Alice-Laptop", "Workstation")
	carolDev := createDev(carolTok, "Carol-Server", "Server")

	// Insert usage_records directly so we can test:
	// 1. Today's records (in 24h & 30d & heatmap)
	// 2. 60-day-old record (excluded from 30d, included in 365d heatmap & range=all)
	// 3. 400-day-old record (excluded from 365d heatmap & 30d, included in range=all)
	// 4. Zero cost_usd record (triggers pricingSvc fallback in by_model & KPI)
	col, err := env.app.FindCollectionByNameOrId("usage_records")
	if err != nil {
		t.Fatalf("find usage_records: %v", err)
	}
	now := time.Now().UTC()
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	todayHour := now.Add(-10 * time.Minute)
	if todayHour.Before(todayStart) {
		todayHour = todayStart.Add(1 * time.Minute)
	}
	d2At := todayHour.Add(-2 * time.Hour)
	if d2At.Before(todayStart) {
		d2At = todayStart
	}

	insertRec := func(dedup, devID, ownerID, tool, model string, in, out, cr, cw int64, cost float64, at time.Time) {
		r := core.NewRecord(col)
		r.Set("dedup_key", dedup)
		r.Set("device", devID)
		r.Set("owner", ownerID)
		r.Set("tool", tool)
		r.Set("model", model)
		r.Set("input_tokens", in)
		r.Set("output_tokens", out)
		r.Set("cache_read_tokens", cr)
		r.Set("cache_write_tokens", cw)
		r.Set("cost_usd", cost)
		r.Set("recorded_at", at)
		if err := env.app.Save(r); err != nil {
			t.Fatalf("save usage_record %s: %v", dedup, err)
		}
	}

	// Alice today: claude-code / claude-sonnet-4-20250514 with cost=0 (fallback)
	insertRec("d1", aliceDev.DeviceID, aliceUser.Id, protocol.ToolClaudeCode, "claude-sonnet-4-20250514", 1000, 500, 2000, 0, 0, todayHour)
	// Alice today: codex / gpt-4o with explicit cost=0.25
	insertRec("d2", aliceDev.DeviceID, aliceUser.Id, protocol.ToolCodex, "gpt-4o", 500, 200, 0, 0, 0.25, d2At)
	// Alice 60 days ago: claude-code / claude-sonnet-4-20250514
	insertRec("d3", aliceDev.DeviceID, aliceUser.Id, protocol.ToolClaudeCode, "claude-sonnet-4-20250514", 300, 100, 0, 0, 0.05, now.AddDate(0, 0, -60))
	// Alice 400 days ago: codex / gpt-4o
	insertRec("d4", aliceDev.DeviceID, aliceUser.Id, protocol.ToolCodex, "gpt-4o", 400, 100, 0, 0, 0.10, now.AddDate(0, 0, -400))
	// Carol today: gemini-cli / gemini-2.5-pro
	insertRec("d5", carolDev.DeviceID, carolUser.Id, protocol.ToolGeminiCLI, "gemini-2.5-pro", 600, 400, 0, 0, 0.12, todayHour)

	// 1) Admin 30d analytics: includes d1, d2, d5 (total = 3500 + 700 + 1000 = 5200 tokens).
	// Heatmap includes d1, d2, d5, and d3 (60d ago), but NOT d4 (400d ago).
	resp30 := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=30d", adminTok, nil)
	if resp30.Code != http.StatusOK {
		t.Fatalf("analytics 30d status=%d body=%s", resp30.Code, resp30.Body.String())
	}
	var an30 protocol.AnalyticsResponse
	if err := json.Unmarshal(resp30.Body.Bytes(), &an30); err != nil {
		t.Fatalf("decode an30: %v", err)
	}
	if an30.KPI.RecordCount != 3 || an30.KPI.TotalTokens != 5200 {
		t.Fatalf("30d KPI mismatch: got %+v", an30.KPI)
	}
	expectedSonnetCost := env.pricingSvc.CalculateCost("claude-sonnet-4-20250514", 1000, 500, 2000, 0)
	if expectedSonnetCost <= 0 {
		t.Fatalf("expected positive fallback cost for claude-sonnet-4-20250514")
	}
	if an30.KPI.TotalCostUSD < expectedSonnetCost+0.36 {
		t.Fatalf("expected KPI TotalCostUSD >= fallback+0.37, got %v", an30.KPI.TotalCostUSD)
	}
	if len(an30.ByProject) != 1 || math.Abs(an30.ByProject[0].CostUSD-an30.KPI.TotalCostUSD) > 1e-9 {
		t.Fatalf("project breakdown must include the same estimated costs as the KPI: %+v", an30.ByProject)
	}
	if len(an30.ByTool) != 3 || len(an30.ByModel) != 3 || len(an30.ByDevice) != 2 {
		t.Fatalf("expected 3 tools, 3 models, 2 devices; got tools=%d models=%d devices=%d",
			len(an30.ByTool), len(an30.ByModel), len(an30.ByDevice))
	}
	if an30.ByDevice[0].DeviceID != aliceDev.DeviceID || an30.ByDevice[0].TotalTokens != 4200 || an30.ByDevice[0].TodayTokens != 4200 {
		t.Fatalf("alice device summary mismatch: %+v", an30.ByDevice[0])
	}
	// Daily timeseries format YYYY-MM-DD
	if len(an30.Timeseries) == 0 || len(an30.Timeseries[0].Timestamp) != 10 {
		t.Fatalf("expected daily timeseries YYYY-MM-DD, got %+v", an30.Timeseries)
	}
	// Heatmap should have 60-day-old bucket and NOT 400-day-old bucket.
	day60 := now.AddDate(0, 0, -60).Format("2006-01-02")
	day400 := now.AddDate(0, 0, -400).Format("2006-01-02")
	var found60, found400 bool
	for _, h := range an30.Heatmap {
		if h.Date == day60 {
			found60 = true
		}
		if h.Date == day400 {
			found400 = true
		}
	}
	if !found60 || found400 {
		t.Fatalf("heatmap window mismatch: found60=%v found400=%v", found60, found400)
	}

	// 2) Hourly timeseries (range=24h) format YYYY-MM-DDTHH:00Z
	resp24 := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=24h", adminTok, nil)
	var an24 protocol.AnalyticsResponse
	_ = json.Unmarshal(resp24.Body.Bytes(), &an24)
	if len(an24.Timeseries) == 0 || len(an24.Timeseries[0].Timestamp) != len("2006-01-02T15:00Z") || an24.Timeseries[0].Timestamp[10] != 'T' {
		t.Fatalf("expected hourly timeseries YYYY-MM-DDTHH:00Z, got %+v", an24.Timeseries)
	}

	// 3) range=all includes all 5 records (4200 + 400 + 500 + 1000 = 6100 tokens) and positive burn rate.
	respAll := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=all", adminTok, nil)
	var anAll protocol.AnalyticsResponse
	_ = json.Unmarshal(respAll.Body.Bytes(), &anAll)
	if anAll.KPI.RecordCount != 5 || anAll.KPI.TotalTokens != 6100 || anAll.KPI.BurnRateTokensPerHour <= 0 {
		t.Fatalf("range=all KPI mismatch: %+v", anAll.KPI)
	}

	// 4) groupFilter (case-insensitive):
	// - "alphateam" matches Alice's user team_group (d1, d2 in 30d -> 4200 tokens)
	respGrpUser := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=30d&group=alphateam", adminTok, nil)
	var anGrpUser protocol.AnalyticsResponse
	_ = json.Unmarshal(respGrpUser.Body.Bytes(), &anGrpUser)
	if anGrpUser.KPI.RecordCount != 2 || anGrpUser.KPI.TotalTokens != 4200 || len(anGrpUser.ByDevice) != 1 {
		t.Fatalf("group=alphateam mismatch: KPI=%+v devices=%d", anGrpUser.KPI, len(anGrpUser.ByDevice))
	}

	// - "server" matches Carol's device group_name (d5 -> 1000 tokens)
	respGrpDev := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=30d&group=server", adminTok, nil)
	var anGrpDev protocol.AnalyticsResponse
	_ = json.Unmarshal(respGrpDev.Body.Bytes(), &anGrpDev)
	if anGrpDev.KPI.RecordCount != 1 || anGrpDev.KPI.TotalTokens != 1000 || len(anGrpDev.ByDevice) != 1 {
		t.Fatalf("group=server mismatch: KPI=%+v devices=%d", anGrpDev.KPI, len(anGrpDev.ByDevice))
	}

	// - Non-matching group returns empty analytics while preserving filter options
	respGrpNone := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=30d&group=nonexistent", adminTok, nil)
	var anGrpNone protocol.AnalyticsResponse
	_ = json.Unmarshal(respGrpNone.Body.Bytes(), &anGrpNone)
	if anGrpNone.KPI.RecordCount != 0 || len(anGrpNone.ByDevice) != 0 || len(anGrpNone.Heatmap) != 0 {
		t.Fatalf("expected empty analytics for nonexistent group, got %+v", anGrpNone)
	}
	if len(anGrpNone.Filters.Tools) == 0 || len(anGrpNone.Filters.Models) == 0 || len(anGrpNone.Filters.Devices) != 2 || len(anGrpNone.Filters.Groups) == 0 || len(anGrpNone.Filters.Owners) != 3 {
		t.Fatalf("expected non-matching group to preserve Filters, got %+v", anGrpNone.Filters)
	}
}

func TestPublicReadOnlyMode(t *testing.T) {
	env := newTestEnv(t)

	aliceUser, aliceTok := env.createUser(t, "secret@example.com", "member", "alpha", false)
	aliceUser.Set("name", "Alice")
	if err := env.app.Save(aliceUser); err != nil {
		t.Fatalf("update user name: %v", err)
	}

	createResp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", aliceTok, protocol.CreateDeviceRequest{
		Name: "Alice Laptop",
	})
	if createResp.Code != http.StatusCreated {
		t.Fatalf("create device status=%d body=%s", createResp.Code, createResp.Body.String())
	}
	var dev protocol.CreateDeviceResponse
	if err := json.Unmarshal(createResp.Body.Bytes(), &dev); err != nil {
		t.Fatalf("decode device: %v", err)
	}

	now := time.Now().UTC()
	ingestResp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/ingest", dev.DeviceToken, protocol.IngestBatchRequest{
		DeviceID: dev.DeviceID,
		Records: []protocol.UsageRecordDTO{
			{
				DedupKey:     "pub_ro_1",
				Tool:         "codex",
				Model:        "gpt-5",
				InputTokens:  1200,
				OutputTokens: 300,
				RecordedAt:   now.Add(-10 * time.Minute),
			},
		},
	})
	if ingestResp.Code != http.StatusOK {
		t.Fatalf("ingest status=%d body=%s", ingestResp.Code, ingestResp.Body.String())
	}

	// 1. Default (disabled): public-config is false, unauthenticated analytics/pricing are 401.
	t.Setenv("TOKENPULSE_PUBLIC_READONLY", "")
	cfgResp := env.doJSON(t, http.MethodGet, "/api/tokenpulse/public-config", "", nil)
	if cfgResp.Code != http.StatusOK {
		t.Fatalf("public-config status=%d", cfgResp.Code)
	}
	var cfg map[string]bool
	_ = json.Unmarshal(cfgResp.Body.Bytes(), &cfg)
	if cfg["public_readonly"] {
		t.Fatalf("expected public_readonly=false by default")
	}
	if r := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=7d", "", nil); r.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for guest analytics when disabled, got %d", r.Code)
	}
	if r := env.doJSON(t, http.MethodGet, "/api/tokenpulse/pricing", "", nil); r.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for guest pricing when disabled, got %d", r.Code)
	}

	// 2. Enabled: guest can read analytics (with emails stripped) & pricing, but cannot touch devices, PUT pricing, or use restricted period filters.
	t.Setenv("TOKENPULSE_PUBLIC_READONLY", "true")
	t.Setenv("TOKENPULSE_FX_RATES", "cny=7.28, EUR=0.91, USD=99, BOGUS=5, JPY=-1, GBP=abc, HKD=7.8")
	cfgResp2 := env.doJSON(t, http.MethodGet, "/api/tokenpulse/public-config", "", nil)
	var pubCfg struct {
		PublicReadOnly bool               `json:"public_readonly"`
		FXRates        map[string]float64 `json:"fx_rates"`
	}
	_ = json.Unmarshal(cfgResp2.Body.Bytes(), &pubCfg)
	if !pubCfg.PublicReadOnly {
		t.Fatalf("expected public_readonly=true when enabled")
	}
	if len(pubCfg.FXRates) != 3 || pubCfg.FXRates["CNY"] != 7.28 || pubCfg.FXRates["EUR"] != 0.91 || pubCfg.FXRates["HKD"] != 7.8 {
		t.Fatalf("unexpected fx_rates: %+v", pubCfg.FXRates)
	}

	anResp := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=7d", "", nil)
	if anResp.Code != http.StatusOK {
		t.Fatalf("expected 200 for guest analytics when enabled, got %d body=%s", anResp.Code, anResp.Body.String())
	}
	if strings.Contains(anResp.Body.String(), "secret@example.com") {
		t.Fatalf("guest analytics leaked user email: %s", anResp.Body.String())
	}
	var an protocol.AnalyticsResponse
	if err := json.Unmarshal(anResp.Body.Bytes(), &an); err != nil {
		t.Fatalf("decode guest analytics: %v", err)
	}
	if an.KPI.RecordCount != 1 || an.KPI.TotalTokens != 1500 {
		t.Fatalf("unexpected guest analytics KPI: %+v", an.KPI)
	}
	if len(an.Filters.Owners) != 1 || an.Filters.Owners[0].Email != "" || an.Filters.Owners[0].Name != "Alice" {
		t.Fatalf("unexpected guest owner options: %+v", an.Filters.Owners)
	}

	if r := env.doJSON(t, http.MethodGet, "/api/tokenpulse/pricing", "", nil); r.Code != http.StatusOK {
		t.Fatalf("expected 200 for guest pricing when enabled, got %d", r.Code)
	}
	if r := env.doJSON(t, http.MethodGet, "/api/tokenpulse/devices", "", nil); r.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for guest devices list, got %d", r.Code)
	}
	if r := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", "", protocol.CreateDeviceRequest{Name: "x"}); r.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for guest device create, got %d", r.Code)
	}
	if r := env.doJSON(t, http.MethodPut, "/api/tokenpulse/pricing", "", protocol.UpdateModelPriceRequest{Model: "gpt-5"}); r.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for guest pricing update, got %d", r.Code)
	}
	for _, endpoint := range []string{"/api/tokenpulse/analytics?", "/api/tokenpulse/analytics/export?format=json&"} {
		for _, query := range []string{"range=7d", "from=2024-11-01&to=2024-11-02"} {
			if response := env.doJSON(t, http.MethodGet, endpoint+query, "", nil); response.Code != http.StatusOK {
				t.Errorf("guest %s%s: HTTP %d, want 200", endpoint, query, response.Code)
			}
		}
		for _, query := range []string{"range=7d&compare=previous", "range=this_week", "range=custom&from=2024-11-01&to=2024-11-02"} {
			if response := env.doJSON(t, http.MethodGet, endpoint+query, "", nil); response.Code != http.StatusUnauthorized {
				t.Errorf("guest %s%s: HTTP %d, want 401", endpoint, query, response.Code)
			}
		}
	}
}

func TestDeleteDeviceWithUsageRecords(t *testing.T) {
	env := newTestEnv(t)

	_, aliceTok := env.createUser(t, "alice-del@example.com", "member", "alpha", false)
	createResp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", aliceTok, protocol.CreateDeviceRequest{
		Name: "Temp Workstation",
	})
	if createResp.Code != http.StatusCreated {
		t.Fatalf("create device status=%d body=%s", createResp.Code, createResp.Body.String())
	}
	var dev protocol.CreateDeviceResponse
	if err := json.Unmarshal(createResp.Body.Bytes(), &dev); err != nil {
		t.Fatalf("decode device: %v", err)
	}

	now := time.Now().UTC()
	ingestResp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/ingest", dev.DeviceToken, protocol.IngestBatchRequest{
		DeviceID: dev.DeviceID,
		Records: []protocol.UsageRecordDTO{
			{
				DedupKey:     "del_rec_1",
				Tool:         protocol.ToolCodex,
				Model:        "gpt-5",
				InputTokens:  500,
				OutputTokens: 100,
				RecordedAt:   now.Add(-5 * time.Minute),
			},
			{
				DedupKey:     "del_rec_2",
				Tool:         protocol.ToolClaudeCode,
				Model:        "claude-sonnet-4-20250514",
				InputTokens:  800,
				OutputTokens: 200,
				RecordedAt:   now.Add(-2 * time.Minute),
			},
		},
	})
	if ingestResp.Code != http.StatusOK {
		t.Fatalf("ingest status=%d body=%s", ingestResp.Code, ingestResp.Body.String())
	}

	anBefore := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=7d", aliceTok, nil)
	var before protocol.AnalyticsResponse
	_ = json.Unmarshal(anBefore.Body.Bytes(), &before)
	if before.KPI.RecordCount != 2 {
		t.Fatalf("expected 2 records before delete, got %d", before.KPI.RecordCount)
	}

	delResp := env.doJSON(t, http.MethodDelete, "/api/tokenpulse/devices/"+dev.DeviceID, aliceTok, nil)
	if delResp.Code != http.StatusNoContent {
		t.Fatalf("expected 204 deleting device with usage records, got %d body=%s", delResp.Code, delResp.Body.String())
	}

	anAfter := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=7d", aliceTok, nil)
	var after protocol.AnalyticsResponse
	_ = json.Unmarshal(anAfter.Body.Bytes(), &after)
	if after.KPI.RecordCount != 0 || len(after.ByDevice) != 0 {
		t.Fatalf("expected 0 records and 0 devices after cascade delete, got records=%d devices=%d", after.KPI.RecordCount, len(after.ByDevice))
	}

	// Old device token must be immediately revoked.
	hbAfter := env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", dev.DeviceToken, protocol.HeartbeatRequest{
		DeviceID:  dev.DeviceID,
		Timestamp: time.Now().UTC(),
	})
	if hbAfter.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for revoked device token, got %d", hbAfter.Code)
	}
}

func TestDeviceHealthSnapshotsAndAccess(test *testing.T) {
	test.Setenv("TOKENPULSE_PUBLIC_READONLY", "true")
	env := newTestEnv(test)
	_, owner := env.createUser(test, "owner@example.com", "member", "alpha", true)
	_, peer := env.createUser(test, "peer@example.com", "member", "alpha", true)
	_, admin := env.createUser(test, "admin@example.com", "admin", "", false)
	created := env.doJSON(test, http.MethodPost, "/api/tokenpulse/devices", owner, protocol.CreateDeviceRequest{Name: "workstation"})
	var device protocol.CreateDeviceResponse
	if err := json.Unmarshal(created.Body.Bytes(), &device); err != nil || created.Code != http.StatusCreated {
		test.Fatalf("create device: status=%d err=%v", created.Code, err)
	}
	healthURL := "/api/tokenpulse/devices/" + device.DeviceID + "/health"
	readHealth := func(token string) protocol.DeviceHealthResponse {
		test.Helper()
		response := env.doJSON(test, http.MethodGet, healthURL, token, nil)
		if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != "no-store" {
			test.Fatalf("health: status=%d headers=%v", response.Code, response.Header())
		}
		var result protocol.DeviceHealthResponse
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
			test.Fatal(err)
		}
		return result
	}
	heartbeat := func(payload any) {
		test.Helper()
		response := env.doJSON(test, http.MethodPost, "/api/tokenpulse/heartbeat", device.DeviceToken, payload)
		if response.Code != http.StatusOK {
			test.Fatalf("heartbeat: status=%d body=%s", response.Code, response.Body.String())
		}
	}

	started := time.Now().UTC().Add(-time.Hour)
	heartbeat(protocol.HeartbeatRequest{Timestamp: started})
	if legacy := readHealth(owner); !legacy.Online || legacy.Historical || legacy.LastSeenAt == nil || legacy.CollectionHealth != nil || legacy.ReceivedAt != nil {
		test.Fatalf("legacy heartbeat must keep diagnostics unknown: %+v", legacy)
	}
	sent := started.Add(time.Minute)
	tool := map[string]any{
		"tool": protocol.ToolCodex, "detected": true, "readable": true, "last_scan_at": sent,
		"status": protocol.HealthParseError, "parse_errors": 3, "error": "excluded-marker",
	}
	health := map[string]any{
		"started_at": started, "pending_records": 8, "upload_failures": 2,
		"tools": []any{tool}, "paths": []string{"excluded-marker"},
	}
	heartbeat(map[string]any{"timestamp": sent, "collection_health": health})
	current := readHealth(owner)
	if current.CollectionHealth == nil || current.CollectionHealth.PendingRecords != 8 || current.ReceivedAt == nil || !current.ReceivedAt.After(sent) {
		test.Fatalf("missing health data or Hub reception time: %+v", current)
	}
	if tools := current.CollectionHealth.Tools; len(tools) != 1 || tools[0].ParseErrors == nil || *tools[0].ParseErrors != 3 {
		test.Fatalf("missing parse diagnostics: %+v", tools)
	}
	heartbeat(protocol.HeartbeatRequest{Timestamp: sent.Add(time.Second)})
	if status := readHealth(owner); !status.Online || status.Historical || status.ReceivedAt == nil || !status.ReceivedAt.Equal(*current.ReceivedAt) {
		test.Fatalf("a status check must not replace or expire the current snapshot: %+v", status)
	}
	record, err := env.app.FindRecordById("devices", device.DeviceID)
	if err != nil {
		test.Fatal(err)
	}
	if strings.Contains(record.GetString("collection_health"), "excluded-marker") {
		test.Fatal("unexpected diagnostic fields persisted")
	}
	if exported, err := json.Marshal(record); err != nil || bytes.Contains(exported, []byte("collection_health")) {
		test.Fatalf("PocketBase record must hide health data: %v", err)
	}
	for token, status := range map[string]int{"": http.StatusUnauthorized, device.DeviceToken: http.StatusUnauthorized, peer: http.StatusForbidden} {
		response := env.doJSON(test, http.MethodGet, healthURL, token, nil)
		if response.Code != status || strings.Contains(response.Body.String(), "pending_records") {
			test.Fatalf("unauthorized health request: got %d, want %d", response.Code, status)
		}
	}
	for _, path := range []string{"/api/tokenpulse/devices", "/api/tokenpulse/analytics", "/api/tokenpulse/analytics/export?format=json"} {
		for _, token := range []string{peer, ""} {
			if token == "" && path == "/api/tokenpulse/devices" {
				continue
			}
			response := env.doJSON(test, http.MethodGet, path, token, nil)
			body := response.Body.String()
			if response.Code != http.StatusOK || !strings.Contains(body, device.DeviceID) || strings.Contains(body, "collection_health") || strings.Contains(body, "pending_records") {
				test.Fatalf("expected visible device without diagnostics in %s (status %d)", path, response.Code)
			}
		}
	}

	health["pending_records"] = 0
	health["upload_failures"] = 0
	heartbeat(map[string]any{"timestamp": sent, "collection_health": health})
	heartbeat(map[string]any{"timestamp": sent.Add(-time.Second), "collection_health": health})
	tool["tool"] = "excluded-marker"
	heartbeat(map[string]any{"timestamp": sent.Add(time.Second), "collection_health": health})
	heartbeat(protocol.HeartbeatRequest{Offline: true})
	offline := readHealth(admin)
	if offline.Online || !offline.Historical || offline.ReceivedAt == nil || !offline.ReceivedAt.Equal(*current.ReceivedAt) || offline.CollectionHealth == nil || offline.CollectionHealth.PendingRecords != 8 {
		test.Fatalf("retry, stale, invalid or empty heartbeat changed last known health: %+v", offline)
	}
	ageSnapshot := func(age time.Duration) time.Time {
		test.Helper()
		stamp := time.Now().UTC().Add(-age)
		_, err := env.app.DB().NewQuery(`UPDATE devices SET last_seen = {:seen},
			collection_health = json_set(collection_health, '$.received_at', {:received}) WHERE id = {:id}`).
			Bind(map[string]any{"id": device.DeviceID, "seen": stamp.Format("2006-01-02 15:04:05.000Z"), "received": stamp.Format(time.RFC3339Nano)}).Execute()
		if err != nil {
			test.Fatal(err)
		}
		return stamp
	}
	previous := ageSnapshot(100 * time.Second)
	heartbeat(protocol.HeartbeatRequest{AgentVersion: "0.1.0", Timestamp: time.Now().UTC()})
	stale := readHealth(owner)
	if !stale.Online || !stale.Historical || stale.LastSeenAt == nil || !stale.LastSeenAt.After(previous) ||
		stale.ReceivedAt == nil || !stale.ReceivedAt.Equal(previous) || stale.CollectionHealth == nil || stale.CollectionHealth.PendingRecords != 8 {
		test.Fatalf("legacy heartbeats should keep the device online without refreshing old diagnostics: %+v", stale)
	}
	tool["tool"] = protocol.ToolClaudeCode
	health["heartbeat_interval_ms"] = (2 * time.Minute).Milliseconds()
	heartbeat(map[string]any{"timestamp": sent.Add(2 * time.Second), "collection_health": health})
	updated := readHealth(owner)
	if !updated.Online || updated.Historical || updated.CollectionHealth == nil || updated.CollectionHealth.PendingRecords != 0 || len(updated.CollectionHealth.Tools) != 1 || updated.CollectionHealth.Tools[0].Tool != protocol.ToolClaudeCode {
		test.Fatalf("newer snapshot did not replace previous diagnostics: %+v", updated)
	}
	ageSnapshot(100 * time.Second)
	if slow := readHealth(owner); slow.Online || !slow.Historical || slow.CollectionHealth == nil {
		test.Fatalf("diagnostics must use the dashboard's online threshold: %+v", slow)
	}
	list := env.doJSON(test, http.MethodGet, "/api/tokenpulse/devices", owner, nil)
	var devices []protocol.DeviceDTO
	if err := json.Unmarshal(list.Body.Bytes(), &devices); err != nil || len(devices) != 1 || devices[0].Online {
		test.Fatalf("custom interval must not affect the dashboard online threshold: %+v, %v", devices, err)
	}
	previous = ageSnapshot(5 * time.Minute)
	heartbeat(protocol.HeartbeatRequest{Timestamp: time.Now().UTC()})
	if recent := readHealth(owner); !recent.Online || recent.Historical || recent.ReceivedAt == nil || !recent.ReceivedAt.Equal(previous) {
		test.Fatalf("status check should not expire a snapshot within three custom intervals: %+v", recent)
	}
	previous = ageSnapshot(7 * time.Minute)
	heartbeat(protocol.HeartbeatRequest{AgentVersion: "0.1.0", Timestamp: time.Now().UTC()})
	if expired := readHealth(owner); !expired.Online || !expired.Historical || expired.ReceivedAt == nil || !expired.ReceivedAt.Equal(previous) {
		test.Fatalf("legacy heartbeat should not refresh an expired snapshot: %+v", expired)
	}
	heartbeat(map[string]any{"timestamp": time.Now().UTC(), "collection_health": health})
	disabled := env.doJSON(test, http.MethodPatch, "/api/tokenpulse/devices/"+device.DeviceID, owner, map[string]bool{"disabled": true})
	if result := readHealth(owner); disabled.Code != http.StatusOK || !result.Disabled || result.Online || !result.Historical {
		test.Fatalf("disabled device must not report current diagnostics: %+v", result)
	}
}

func TestHeartbeatLifecycleAndGuards(t *testing.T) {
	env := newTestEnv(t)
	_, aliceTok := env.createUser(t, "alice-hb@example.com", "member", "alpha", false)

	createDevice := func(t *testing.T, name string) protocol.CreateDeviceResponse {
		t.Helper()
		resp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", aliceTok, protocol.CreateDeviceRequest{Name: name})
		if resp.Code != http.StatusCreated {
			t.Fatalf("create device %s status=%d body=%s", name, resp.Code, resp.Body.String())
		}
		var dev protocol.CreateDeviceResponse
		if err := json.Unmarshal(resp.Body.Bytes(), &dev); err != nil {
			t.Fatalf("decode create device: %v", err)
		}
		return dev
	}

	t.Run("graceful_offline_and_recovery", func(t *testing.T) {
		dev := createDevice(t, "Linux Workstation")

		hbOnline := env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", dev.DeviceToken, protocol.HeartbeatRequest{
			DeviceID:  dev.DeviceID,
			Timestamp: time.Now().UTC(),
		})
		if hbOnline.Code != http.StatusOK {
			t.Fatalf("online heartbeat status=%d body=%s", hbOnline.Code, hbOnline.Body.String())
		}
		devsOnline := env.doJSON(t, http.MethodGet, "/api/tokenpulse/devices", aliceTok, nil)
		var listOnline []protocol.DeviceDTO
		_ = json.Unmarshal(devsOnline.Body.Bytes(), &listOnline)
		if len(listOnline) != 1 || !listOnline[0].Online {
			t.Fatalf("expected device online after heartbeat, got %+v", listOnline)
		}

		hbOffline := env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", dev.DeviceToken, protocol.HeartbeatRequest{
			DeviceID:  dev.DeviceID,
			Offline:   true,
			Timestamp: time.Now().UTC(),
		})
		if hbOffline.Code != http.StatusOK {
			t.Fatalf("offline heartbeat status=%d body=%s", hbOffline.Code, hbOffline.Body.String())
		}
		devsOffline := env.doJSON(t, http.MethodGet, "/api/tokenpulse/devices", aliceTok, nil)
		var listOffline []protocol.DeviceDTO
		_ = json.Unmarshal(devsOffline.Body.Bytes(), &listOffline)
		if len(listOffline) != 1 || listOffline[0].Online || listOffline[0].LastSeen == nil {
			t.Fatalf("expected device offline with non-nil LastSeen, got %+v", listOffline)
		}
		anOffline := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=24h", aliceTok, nil)
		var an protocol.AnalyticsResponse
		_ = json.Unmarshal(anOffline.Body.Bytes(), &an)
		if len(an.ByDevice) != 1 || an.ByDevice[0].Online || an.KPI.ActiveDevices != 0 {
			t.Fatalf("expected analytics device offline and active_devices=0, got %+v kpi=%+v", an.ByDevice, an.KPI)
		}

		hbRecover := env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", dev.DeviceToken, protocol.HeartbeatRequest{
			DeviceID:  dev.DeviceID,
			Timestamp: time.Now().UTC(),
		})
		if hbRecover.Code != http.StatusOK {
			t.Fatalf("recover heartbeat status=%d", hbRecover.Code)
		}
		devsRecovered := env.doJSON(t, http.MethodGet, "/api/tokenpulse/devices", aliceTok, nil)
		var listRecovered []protocol.DeviceDTO
		_ = json.Unmarshal(devsRecovered.Body.Bytes(), &listRecovered)
		if len(listRecovered) != 1 || !listRecovered[0].Online {
			t.Fatalf("expected device online after recovery heartbeat, got %+v", listRecovered)
		}
	})

	t.Run("upgrade_self_healing_from_failed", func(t *testing.T) {
		dev := createDevice(t, "heal-device")
		rec, err := env.app.FindRecordById("devices", dev.DeviceID)
		if err != nil {
			t.Fatalf("find device: %v", err)
		}
		rec.Set("agent_version", "0.2.0")
		rec.Set("desired_version", "")
		rec.Set("update_status", protocol.UpdateStatusFailed)
		rec.Set("update_error", "previous transient failure")
		rec.Set("update_started_at", time.Now().UTC().Add(-5*time.Minute))
		if err := env.app.Save(rec); err != nil {
			t.Fatalf("save device: %v", err)
		}

		respSame := env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", dev.DeviceToken, protocol.HeartbeatRequest{
			DeviceID:     dev.DeviceID,
			AgentVersion: "0.2.0",
			Timestamp:    time.Now().UTC(),
		})
		if respSame.Code != http.StatusOK {
			t.Fatalf("heartbeat same version status=%d", respSame.Code)
		}
		afterSame, _ := env.app.FindRecordById("devices", dev.DeviceID)
		if afterSame.GetString("update_status") != protocol.UpdateStatusFailed ||
			afterSame.GetString("update_error") != "previous transient failure" {
			t.Fatalf("expected failed state preserved on same version, got status=%q err=%q",
				afterSame.GetString("update_status"), afterSame.GetString("update_error"))
		}

		respNewer := env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", dev.DeviceToken, protocol.HeartbeatRequest{
			DeviceID:     dev.DeviceID,
			AgentVersion: "0.3.0",
			Timestamp:    time.Now().UTC(),
		})
		if respNewer.Code != http.StatusOK {
			t.Fatalf("heartbeat newer version status=%d", respNewer.Code)
		}
		afterNewer, _ := env.app.FindRecordById("devices", dev.DeviceID)
		if afterNewer.GetString("update_status") != protocol.UpdateStatusSucceeded ||
			afterNewer.GetString("update_error") != "" ||
			!afterNewer.GetDateTime("update_started_at").Time().IsZero() ||
			afterNewer.GetString("agent_version") != "0.3.0" {
			t.Fatalf("expected self-heal to succeeded with cleared error/started_at, got status=%q err=%q started=%v ver=%q",
				afterNewer.GetString("update_status"), afterNewer.GetString("update_error"),
				afterNewer.GetDateTime("update_started_at"), afterNewer.GetString("agent_version"))
		}
	})

	t.Run("field_bounds_enforcement", func(t *testing.T) {
		dev := createDevice(t, "bounds-device")
		rec, err := env.app.FindRecordById("devices", dev.DeviceID)
		if err != nil {
			t.Fatalf("find device: %v", err)
		}
		rec.Set("desired_version", "1.0.0")
		if err := env.app.Save(rec); err != nil {
			t.Fatalf("save device: %v", err)
		}

		longShortUTF8 := "  " + strings.Repeat("中", 11) + "  "
		longVersion := strings.Repeat("v", 80)
		longError := strings.Repeat("语", 180)
		tools := make([]string, 70)
		for i := range tools {
			tools[i] = "  " + strings.Repeat("a", 40) + "  "
		}

		resp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", dev.DeviceToken, protocol.HeartbeatRequest{
			DeviceID:            dev.DeviceID,
			OS:                  longShortUTF8,
			Arch:                strings.Repeat("x", 40),
			AgentVersion:        longVersion,
			DeployMode:          strings.Repeat("d", 40),
			ActiveTools:         tools,
			UpdateStatus:        protocol.UpdateStatusFailed,
			UpdateTargetVersion: "1.0.0",
			UpdateError:         longError,
			Timestamp:           time.Now().UTC(),
		})
		if resp.Code != http.StatusOK {
			t.Fatalf("heartbeat status=%d body=%s", resp.Code, resp.Body.String())
		}

		after, _ := env.app.FindRecordById("devices", dev.DeviceID)
		osVal := after.GetString("os")
		if len(osVal) > 32 || !utf8.ValidString(osVal) || osVal != strings.Repeat("中", 10) {
			t.Fatalf("expected os clamped UTF-8 safely to 30 bytes, got len=%d valid=%v val=%q", len(osVal), utf8.ValidString(osVal), osVal)
		}
		if got := after.GetString("arch"); len(got) != 32 {
			t.Fatalf("expected arch len 32, got %d", len(got))
		}
		if got := after.GetString("deploy_mode"); len(got) != 32 {
			t.Fatalf("expected deploy_mode len 32, got %d", len(got))
		}
		if got := after.GetString("agent_version"); len(got) != 64 {
			t.Fatalf("expected agent_version len 64, got %d", len(got))
		}
		errVal := after.GetString("update_error")
		if len(errVal) > 512 || !utf8.ValidString(errVal) || errVal != strings.Repeat("语", 170) {
			t.Fatalf("expected update_error clamped UTF-8 safely to 510 bytes, got len=%d valid=%v", len(errVal), utf8.ValidString(errVal))
		}
		var storedTools []string
		if err := json.Unmarshal([]byte(after.GetString("active_tools")), &storedTools); err != nil {
			t.Fatalf("unmarshal active_tools: %v", err)
		}
		if len(storedTools) != 64 {
			t.Fatalf("expected active_tools capped at 64 entries, got %d", len(storedTools))
		}
		for i, tool := range storedTools {
			if len(tool) != 32 {
				t.Fatalf("expected active_tools[%d] len 32, got %d", i, len(tool))
			}
		}
	})

	t.Run("corrupt_collection_health_and_out_of_range_timestamp", func(t *testing.T) {
		dev := createDevice(t, "hb-box")
		if _, err := env.app.DB().NewQuery("UPDATE devices SET collection_health = 'not-valid-json' WHERE id = {:id}").
			Bind(dbx.Params{"id": dev.DeviceID}).Execute(); err != nil {
			t.Fatal(err)
		}

		started := time.Now().UTC().Add(-time.Minute)
		hb1 := env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", dev.DeviceToken, protocol.HeartbeatRequest{
			Timestamp: time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC),
			CollectionHealth: &protocol.CollectionHealth{
				StartedAt:      started,
				PendingRecords: 5,
				Tools:          []protocol.ToolHealth{},
			},
		})
		if hb1.Code != http.StatusOK {
			t.Fatalf("heartbeat after corrupt JSON + year-9999 timestamp: status=%d body=%s", hb1.Code, hb1.Body.String())
		}
		rec, err := env.app.FindRecordById("devices", dev.DeviceID)
		if err != nil {
			t.Fatal(err)
		}
		var snap storedCollectionHealth
		if err := rec.UnmarshalJSONField("collection_health", &snap); err != nil || snap.Health == nil || snap.Health.PendingRecords != 5 {
			t.Fatalf("failed to read healed collection_health: err=%v snap=%+v", err, snap)
		}
		if sentTime := time.Unix(0, snap.SentAt).UTC(); time.Since(sentTime).Abs() > time.Minute {
			t.Fatalf("expected year-9999 timestamp to be clamped to now, got %s", sentTime)
		}

		time.Sleep(5 * time.Millisecond)
		hb2 := env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", dev.DeviceToken, protocol.HeartbeatRequest{
			Timestamp: time.Date(1960, 1, 1, 0, 0, 0, 0, time.UTC),
			CollectionHealth: &protocol.CollectionHealth{
				StartedAt:      started,
				PendingRecords: 9,
				Tools:          []protocol.ToolHealth{},
			},
		})
		if hb2.Code != http.StatusOK {
			t.Fatalf("heartbeat with year-1960 timestamp: status=%d body=%s", hb2.Code, hb2.Body.String())
		}
		rec, err = env.app.FindRecordById("devices", dev.DeviceID)
		if err != nil {
			t.Fatal(err)
		}
		if err := rec.UnmarshalJSONField("collection_health", &snap); err != nil || snap.Health == nil || snap.Health.PendingRecords != 9 {
			t.Fatalf("expected year-1960 timestamp to clamp to now and update health: err=%v snap=%+v", err, snap)
		}
	})
}

func TestUpdatesEndpointsAndHeartbeatUpdateFlow(t *testing.T) {
	env := newTestEnv(t)

	_, adminTok := env.createUser(t, "admin@example.com", "admin", "core", true)
	_, aliceTok := env.createUser(t, "alice@example.com", "member", "alpha", false)

	// Mock GitHub Releases API for updatesSvc.
	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[
			{"tag_name":"v0.3.0","name":"v0.3.0","body":"release notes","html_url":"https://example.com/v0.3.0","published_at":"2026-04-01T00:00:00Z"}
		]`))
	}))
	defer ghSrv.Close()
	env.updatesSvc.SetAPIBaseURL(ghSrv.URL)
	env.updatesSvc.SetCheckEnabled(true)

	// 1. public-config includes hub_version, versioned_downloads, and no-store caching.
	pubResp := env.doJSON(t, http.MethodGet, "/api/tokenpulse/public-config", "", nil)
	if pubResp.Code != http.StatusOK {
		t.Fatalf("public-config status=%d", pubResp.Code)
	}
	if got := pubResp.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("expected Cache-Control=no-store on public-config, got %q", got)
	}
	var pubCfg map[string]any
	_ = json.Unmarshal(pubResp.Body.Bytes(), &pubCfg)
	if pubCfg["hub_version"] != "0.2.0" {
		t.Fatalf("expected hub_version=0.2.0, got %v", pubCfg["hub_version"])
	}
	if pubCfg["versioned_downloads"] != true {
		t.Fatalf("expected versioned_downloads=true, got %v", pubCfg["versioned_downloads"])
	}

	// 2. Non-admin cannot check or trigger hub/agents updates.
	if rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/updates/check", aliceTok, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin updates/check, got %d", rec.Code)
	}
	if rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/updates/hub", aliceTok, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin updates/hub, got %d", rec.Code)
	}
	if rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/updates/agents", aliceTok, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin updates/agents, got %d", rec.Code)
	}

	// 3. Admin triggers check -> discovers 0.3.0.
	checkResp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/updates/check", adminTok, nil)
	if checkResp.Code != http.StatusOK {
		t.Fatalf("admin updates/check status=%d body=%s", checkResp.Code, checkResp.Body.String())
	}
	var updResp protocol.UpdatesResponse
	_ = json.Unmarshal(checkResp.Body.Bytes(), &updResp)
	if !updResp.Hub.UpdateAvailable || updResp.Hub.LatestVersion != "0.3.0" {
		t.Fatalf("expected LatestVersion=0.3.0 UpdateAvailable=true, got %+v", updResp.Hub)
	}

	// 4. Create binary & docker devices for Alice.
	binCreate := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", aliceTok, protocol.CreateDeviceRequest{Name: "Alice Binary"})
	var binDev protocol.CreateDeviceResponse
	_ = json.Unmarshal(binCreate.Body.Bytes(), &binDev)

	docCreate := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", aliceTok, protocol.CreateDeviceRequest{Name: "Alice Docker"})
	var docDev protocol.CreateDeviceResponse
	_ = json.Unmarshal(docCreate.Body.Bytes(), &docDev)

	canSelfTrue := true
	canSelfFalse := false
	env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", binDev.DeviceToken, protocol.HeartbeatRequest{
		DeviceID:      binDev.DeviceID,
		OS:            "linux",
		Arch:          "amd64",
		AgentVersion:  "0.2.0",
		DeployMode:    protocol.DeployModeBinary,
		CanSelfUpdate: &canSelfTrue,
		Timestamp:     time.Now().UTC(),
	})
	env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", docDev.DeviceToken, protocol.HeartbeatRequest{
		DeviceID:      docDev.DeviceID,
		OS:            "linux",
		Arch:          "amd64",
		AgentVersion:  "0.2.0",
		DeployMode:    protocol.DeployModeDocker,
		CanSelfUpdate: &canSelfFalse,
		Timestamp:     time.Now().UTC(),
	})

	// Docker device update must be rejected with 400.
	if rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices/"+docDev.DeviceID+"/update", aliceTok, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for docker device update, got %d body=%s", rec.Code, rec.Body.String())
	}

	// Admin bulk update targets only online binary device with can_self_update.
	bulkResp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/updates/agents", adminTok, nil)
	if bulkResp.Code != http.StatusOK {
		t.Fatalf("updates/agents status=%d body=%s", bulkResp.Code, bulkResp.Body.String())
	}
	var bulkResult protocol.TriggerUpdateResponse
	_ = json.Unmarshal(bulkResp.Body.Bytes(), &bulkResult)
	if bulkResult.Triggered != 1 || bulkResult.Skipped != 1 || bulkResult.TargetVersion != "0.3.0" {
		t.Fatalf("unexpected bulk update result: %+v", bulkResult)
	}

	// 5. Heartbeat receives UpdateCommand when pending.
	hbCmdResp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", binDev.DeviceToken, protocol.HeartbeatRequest{
		DeviceID:     binDev.DeviceID,
		OS:           "linux",
		Arch:         "amd64",
		AgentVersion: "0.2.0",
		Timestamp:    time.Now().UTC(),
	})
	var hbCmd protocol.HeartbeatResponse
	_ = json.Unmarshal(hbCmdResp.Body.Bytes(), &hbCmd)
	if hbCmd.UpdateCommand == nil || hbCmd.UpdateCommand.TargetVersion != "0.3.0" {
		t.Fatalf("expected UpdateCommand for 0.3.0, got %+v", hbCmd.UpdateCommand)
	}

	// 6. Agent reports downloading -> Hub does not re-issue UpdateCommand.
	hbDlResp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", binDev.DeviceToken, protocol.HeartbeatRequest{
		DeviceID:            binDev.DeviceID,
		AgentVersion:        "0.2.0",
		UpdateStatus:        protocol.UpdateStatusDownloading,
		UpdateTargetVersion: "0.3.0",
		Timestamp:           time.Now().UTC(),
	})
	var hbDl protocol.HeartbeatResponse
	_ = json.Unmarshal(hbDlResp.Body.Bytes(), &hbDl)
	if hbDl.UpdateCommand != nil {
		t.Fatalf("expected nil UpdateCommand while downloading, got %+v", hbDl.UpdateCommand)
	}

	// 7. Agent reports failed -> clears desired_version, preserves update_error.
	env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", binDev.DeviceToken, protocol.HeartbeatRequest{
		DeviceID:            binDev.DeviceID,
		AgentVersion:        "0.2.0",
		UpdateStatus:        protocol.UpdateStatusFailed,
		UpdateError:         "checksum mismatch",
		UpdateTargetVersion: "0.3.0",
		Timestamp:           time.Now().UTC(),
	})

	devsResp := env.doJSON(t, http.MethodGet, "/api/tokenpulse/devices", aliceTok, nil)
	var devs []protocol.DeviceDTO
	_ = json.Unmarshal(devsResp.Body.Bytes(), &devs)
	var binDTO protocol.DeviceDTO
	for _, d := range devs {
		if d.ID == binDev.DeviceID {
			binDTO = d
		}
	}
	if binDTO.UpdateStatus != protocol.UpdateStatusFailed || binDTO.UpdateError != "checksum mismatch" || binDTO.DesiredVersion != "" {
		t.Fatalf("unexpected device DTO after failure: %+v", binDTO)
	}

	// 8. Guest access in public_readonly mode hides operational host/update details.
	t.Setenv("TOKENPULSE_PUBLIC_READONLY", "true")
	env.updatesSvc.SetDeployInfo(protocol.DeployModeDocker, false)
	env.updatesSvc.SetWebhook("https://updater.example.com/hook", "tok")

	guestUpd := env.doJSON(t, http.MethodGet, "/api/tokenpulse/updates", "", nil)
	if guestUpd.Code != http.StatusOK {
		t.Fatalf("guest updates status=%d", guestUpd.Code)
	}
	var guestUpdResp protocol.UpdatesResponse
	_ = json.Unmarshal(guestUpd.Body.Bytes(), &guestUpdResp)
	if guestUpdResp.Hub.WebhookEnabled || guestUpdResp.Hub.UpdateError != "" || guestUpdResp.Hub.DeployMode != "" || guestUpdResp.Hub.CanSelfUpdate || guestUpdResp.Hub.UpdateStatus != "" {
		t.Fatalf("expected guest updates to hide hub operational details, got %+v", guestUpdResp.Hub)
	}
	if guestUpdResp.OutdatedDevices != 0 {
		t.Fatalf("expected guest updates to hide outdated device count, got %d", guestUpdResp.OutdatedDevices)
	}

	guestAn := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=24h", "", nil)
	var guestAnResp protocol.AnalyticsResponse
	_ = json.Unmarshal(guestAn.Body.Bytes(), &guestAnResp)
	for _, d := range guestAnResp.ByDevice {
		if d.UpdateError != "" || d.OS != "" || d.Arch != "" || d.AgentVersion != "" || d.Owner != "" || d.DeployMode != "" || d.CanSelfUpdate || d.DesiredVersion != "" || d.UpdateStatus != "" {
			t.Fatalf("expected guest analytics to hide operational host details, got %+v", d)
		}
	}

	// 9. Re-trigger single device update and report new agent version -> succeeded.
	if rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices/"+binDev.DeviceID+"/update", aliceTok, protocol.TriggerUpdateRequest{TargetVersion: "0.3.0"}); rec.Code != http.StatusOK {
		t.Fatalf("single device update status=%d body=%s", rec.Code, rec.Body.String())
	}
	env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", binDev.DeviceToken, protocol.HeartbeatRequest{
		DeviceID:     binDev.DeviceID,
		AgentVersion: "0.3.0",
		Timestamp:    time.Now().UTC(),
	})

	devsAfter := env.doJSON(t, http.MethodGet, "/api/tokenpulse/devices", aliceTok, nil)
	var devsAfterList []protocol.DeviceDTO
	_ = json.Unmarshal(devsAfter.Body.Bytes(), &devsAfterList)
	for _, d := range devsAfterList {
		if d.ID == binDev.DeviceID {
			if d.UpdateStatus != protocol.UpdateStatusSucceeded || d.UpdateError != "" || d.DesiredVersion != "" {
				t.Fatalf("expected succeeded and cleared error/desired_version, got %+v", d)
			}
		}
	}

	// 10. Docker device with can_self_update=true (webhook configured) can trigger updates & receives UpdateCommand.
	canSelfTrue = true
	env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", docDev.DeviceToken, protocol.HeartbeatRequest{
		DeviceID:      docDev.DeviceID,
		OS:            "linux",
		Arch:          "amd64",
		AgentVersion:  "0.2.0",
		DeployMode:    protocol.DeployModeDocker,
		CanSelfUpdate: &canSelfTrue,
		Timestamp:     time.Now().UTC(),
	})

	if rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices/"+docDev.DeviceID+"/update", aliceTok, protocol.TriggerUpdateRequest{TargetVersion: "0.3.0"}); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for docker device with webhook, got %d body=%s", rec.Code, rec.Body.String())
	}

	dockerHbResp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", docDev.DeviceToken, protocol.HeartbeatRequest{
		DeviceID:      docDev.DeviceID,
		OS:            "linux",
		Arch:          "amd64",
		AgentVersion:  "0.2.0",
		DeployMode:    protocol.DeployModeDocker,
		CanSelfUpdate: &canSelfTrue,
		Timestamp:     time.Now().UTC(),
	})
	var dockerHb protocol.HeartbeatResponse
	_ = json.Unmarshal(dockerHbResp.Body.Bytes(), &dockerHb)
	if dockerHb.UpdateCommand == nil || dockerHb.UpdateCommand.TargetVersion != "0.3.0" {
		t.Fatalf("expected UpdateCommand for docker webhook device, got %+v", dockerHb.UpdateCommand)
	}

	bulkDockerResp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/updates/agents", adminTok, nil)
	var bulkDockerResult protocol.TriggerUpdateResponse
	_ = json.Unmarshal(bulkDockerResp.Body.Bytes(), &bulkDockerResult)
	if bulkDockerResult.Triggered != 1 || bulkDockerResult.Skipped != 0 {
		t.Fatalf("expected docker webhook device included in bulk update (triggered=1, skipped=0), got %+v", bulkDockerResult)
	}
}

const (
	statsCardPath       = "/api/tokenpulse/me/card.svg?kind=stats&locale=en&theme=light&tz="
	profileSettingsPath = "/api/tokenpulse/me/page"
)

func (env *testEnv) expectProfileStats(test *testing.T, token, zone, total string, active, current, longest int) string {
	test.Helper()
	response := env.doJSON(test, http.MethodGet, statsCardPath+url.QueryEscape(zone), token, nil)
	var card struct {
		XMLName xml.Name `xml:"http://www.w3.org/2000/svg svg"`
		Text    []string `xml:"text"`
	}
	if response.Code != http.StatusOK || xml.Unmarshal(response.Body.Bytes(), &card) != nil {
		test.Fatalf("expected SVG: HTTP %d, %s", response.Code, response.Body.String())
	}
	if response.Header().Get("Content-Type") != "image/svg+xml; charset=utf-8" ||
		response.Header().Get("Cache-Control") != "private, no-store" || response.Header().Get("X-Content-Type-Options") != "nosniff" {
		test.Fatalf("unexpected profile card headers: %v", response.Header())
	}
	for label, expected := range map[string]string{
		"All-time tokens": total, "Active days": strconv.Itoa(active),
		"Current streak": strconv.Itoa(current), "Longest streak": strconv.Itoa(longest),
	} {
		index := slices.Index(card.Text, label)
		if index < 0 || index+1 >= len(card.Text) || card.Text[index+1] != expected {
			test.Fatalf("%s: want %s = %s, got %v", zone, label, expected, card.Text)
		}
	}
	return response.Body.String()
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

func TestProfileCardsArePrivate(test *testing.T) {
	env := newTestEnv(test)
	member, token := env.createUser(test, "member@example.invalid", "member", "fixture-team", true)
	admin, adminToken := env.createUser(test, "admin@example.invalid", "admin", "fixture-team", true)
	member.Set("name", "fixture-name")
	if err := env.app.Save(member); err != nil {
		test.Fatal(err)
	}
	test.Setenv("TOKENPULSE_PUBLIC_READONLY", "false")
	env.expectProfileStats(test, token, "UTC", "0", 0, 0, 0)
	cost := 123.456
	record := protocol.UsageRecordDTO{
		RecordedAt: time.Now().UTC(), InputTokens: 1000, OutputTokens: 200, CacheReadTokens: 30, CacheWriteTokens: 4,
		ProjectHash: protocol.HashOneWay("fixture-project"), SessionHash: protocol.HashOneWay("fixture-session"), CostUSD: &cost,
	}
	device := env.addDeviceUsage(test, token, record)
	env.addDeviceUsage(test, adminToken, protocol.UsageRecordDTO{RecordedAt: record.RecordedAt.AddDate(0, 0, -5), InputTokens: 77})
	heatmapPath := "/api/tokenpulse/me/card.svg?kind=heatmap&locale=zh&theme=dark&tz=Asia%2FShanghai"
	for _, public := range []string{"false", "true"} {
		test.Setenv("TOKENPULSE_PUBLIC_READONLY", public)
		for _, path := range []string{statsCardPath + "UTC", heatmapPath} {
			for _, invalidAuth := range []string{"", device.DeviceToken} {
				if response := env.doJSON(test, http.MethodGet, path, invalidAuth, nil); response.Code != http.StatusUnauthorized {
					test.Fatalf("guest/device must not see cards (public=%s): HTTP %d", public, response.Code)
				}
			}
		}
	}
	stats := env.expectProfileStats(test, token, "UTC", "1,234", 1, 1, 1)
	env.expectProfileStats(test, adminToken, "UTC", "77", 1, 0, 1)
	heatmap := env.doJSON(test, http.MethodGet, heatmapPath, token, nil)
	var rendered struct {
		Title string `xml:"title"`
		Rects []struct {
			Fill string `xml:"fill,attr"`
		} `xml:"rect"`
	}
	if heatmap.Code != http.StatusOK || xml.Unmarshal(heatmap.Body.Bytes(), &rendered) != nil || !strings.Contains(rendered.Title, "热力图") || len(rendered.Rects) != 1+365+5 {
		test.Fatalf("expected a Chinese, 365-day SVG heatmap: HTTP %d, %q, %d rectangles", heatmap.Code, rendered.Title, len(rendered.Rects))
	}
	if rendered.Rects[0].Fill != "#111113" || rendered.Rects[365].Fill != rendered.Rects[370].Fill || !strings.Contains(heatmap.Body.String(), "活跃 1 天") {
		test.Fatal("expected a dark heatmap with only today active at peak intensity")
	}
	for _, excluded := range []string{member.Id, admin.Id, device.DeviceID, "@", "fixture-", "123.456", "USD", "费用", record.ProjectHash, record.SessionHash, "Asia/Shanghai", "href=", "<script", "<image", "<foreignObject"} {
		if strings.Contains(stats, excluded) || strings.Contains(heatmap.Body.String(), excluded) {
			test.Fatalf("unexpected private or external content: %q", excluded)
		}
	}
	for _, invalid := range []string{"", "Local", "Missing%2FZone", "UTC&owner=" + member.Id, "UTC&tz=UTC", "UTC&include_cost=true"} {
		if response := env.doJSON(test, http.MethodGet, statsCardPath+invalid, adminToken, nil); response.Code != http.StatusBadRequest {
			test.Fatalf("unexpected response for option %q: HTTP %d", invalid, response.Code)
		}
	}
	superusers, err := env.app.FindCollectionByNameOrId(core.CollectionNameSuperusers)
	if err != nil {
		test.Fatal(err)
	}
	superuser := core.NewRecord(superusers)
	superuser.SetEmail("superuser@example.invalid")
	superuser.SetRaw("password", &core.PasswordFieldValue{Hash: testPasswordHash})
	if err := env.app.Save(superuser); err != nil {
		test.Fatal(err)
	}
	superToken, err := superuser.NewAuthToken()
	if err != nil {
		test.Fatal(err)
	}
	for _, path := range []string{heatmapPath, profileSettingsPath} {
		if response := env.doJSON(test, http.MethodGet, path, superToken, nil); response.Code != http.StatusForbidden {
			test.Fatalf("expected non-users collection to be rejected at %s, got HTTP %d", path, response.Code)
		}
	}
	autoResp := env.doJSON(test, http.MethodGet, "/api/tokenpulse/me/card.svg?kind=stats&locale=zh&theme=auto&tz=UTC", token, nil)
	if autoResp.Code != http.StatusOK {
		test.Fatalf("auto card preview failed: HTTP %d %s", autoResp.Code, autoResp.Body.String())
	}
	if csp := autoResp.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "style-src 'unsafe-inline'") || !strings.Contains(csp, "default-src 'none'") {
		test.Fatalf("unexpected SVG CSP: %q", csp)
	}
	if !strings.Contains(autoResp.Body.String(), "@media (prefers-color-scheme:dark)") {
		test.Fatal("expected authenticated auto card SVG to contain dark media query")
	}
}

func TestProfilePageSettings(test *testing.T) {
	test.Setenv("TOKENPULSE_PUBLIC_READONLY", "true")
	test.Setenv("TOKENPULSE_RATE_LIMIT", "false")
	env := newTestEnv(test)
	_, token := env.createUser(test, "page@example.invalid", "member", "", false)
	device := env.addDeviceUsage(test, token, protocol.UsageRecordDTO{RecordedAt: time.Now().UTC(), InputTokens: 1})
	page := protocol.ProfilePageSettings{Enabled: true, Username: "public-page", TimeZone: "UTC", Stats: true}
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		for _, auth := range []string{"", device.DeviceToken} {
			if response := env.doJSON(test, method, profileSettingsPath, auth, page); response.Code != http.StatusUnauthorized {
				test.Fatalf("guest/device %s settings: HTTP %d", method, response.Code)
			}
		}
	}
	if response := env.doJSON(test, http.MethodPut, profileSettingsPath, token, map[string]any{
		"enabled": true, "username": "demo", "tz": "UTC", "stats": true, "owner": "other",
	}); response.Code != http.StatusBadRequest {
		test.Fatalf("profile owner cannot be supplied by a client: HTTP %d", response.Code)
	}
	for field, change := range map[string]func(*protocol.ProfilePageSettings){
		"disabled": func(value *protocol.ProfilePageSettings) { value.Enabled = false },
		"no cards": func(value *protocol.ProfilePageSettings) { value.Stats = false },
		"short":    func(value *protocol.ProfilePageSettings) { value.Username = "ab" },
		"prefix":   func(value *protocol.ProfilePageSettings) { value.Username = "-not-valid" },
		"long":     func(value *protocol.ProfilePageSettings) { value.Username = strings.Repeat("a", 33) },
		"nickname": func(value *protocol.ProfilePageSettings) { value.Nickname = strings.Repeat("名", 41) },
		"bio":      func(value *protocol.ProfilePageSettings) { value.Bio = strings.Repeat("文", 161) },
		"httpUrl":  func(value *protocol.ProfilePageSettings) { value.Website = "http://example.com" },
		"jsUrl":    func(value *protocol.ProfilePageSettings) { value.Website = "javascript:alert(1)" },
		"userUrl":  func(value *protocol.ProfilePageSettings) { value.Website = "https://user:pass@example.com" },
		"noDotUrl": func(value *protocol.ProfilePageSettings) { value.Website = "https://localhost" },
		"longUrl": func(value *protocol.ProfilePageSettings) {
			value.Website = "https://example.com/" + strings.Repeat("a", 190)
		},
		"badRange": func(value *protocol.ProfilePageSettings) { value.BreakdownRange = "7d" },
		"timezone": func(value *protocol.ProfilePageSettings) { value.TimeZone = "Missing/Zone" },
	} {
		invalid := page
		change(&invalid)
		if response := env.doJSON(test, http.MethodPut, profileSettingsPath, token, invalid); response.Code != http.StatusBadRequest {
			test.Errorf("invalid %s: HTTP %d", field, response.Code)
		}
	}
	response := env.doJSON(test, http.MethodGet, profileSettingsPath, token, nil)
	var settings protocol.ProfilePageSettings
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &settings) != nil || !reflect.DeepEqual(settings, protocol.ProfilePageSettings{}) {
		test.Fatalf("invalid publication must leave initial settings private: %s", response.Body.String())
	}
}

func TestProfilePagePublishing(test *testing.T) {
	test.Setenv("TOKENPULSE_PUBLIC_READONLY", "false")
	test.Setenv("TOKENPULSE_RATE_LIMIT", "false")
	env := newTestEnv(test)
	member, token := env.createUser(test, "publisher@example.invalid", "member", "fixture-team", true)
	admin, peer := env.createUser(test, "other@example.invalid", "admin", "fixture-team", true)
	midnight := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -10).Add(16 * time.Hour)
	cost := 123.456
	record := protocol.UsageRecordDTO{
		RecordedAt: midnight.Add(-time.Minute), InputTokens: 1200, CostUSD: &cost,
		ProjectHash: protocol.HashOneWay("fixture-project"), SessionHash: protocol.HashOneWay("fixture-session"),
	}
	device := env.addDeviceUsage(test, token, record, protocol.UsageRecordDTO{RecordedAt: midnight, CacheReadTokens: 34})
	env.addDeviceUsage(test, peer, protocol.UsageRecordDTO{RecordedAt: midnight, InputTokens: 88})
	page := protocol.ProfilePageSettings{
		Enabled: true, Username: "demo_1", Nickname: "A & B", Bio: "测试 <sample>", TimeZone: "Asia/Shanghai", Stats: true, BreakdownRange: "all",
	}
	settings := func(method string, body any, want protocol.ProfilePageSettings) {
		test.Helper()
		response := env.doJSON(test, method, profileSettingsPath, token, body)
		var got protocol.ProfilePageSettings
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &got) != nil || !reflect.DeepEqual(got, want) {
			test.Fatalf("%s settings: HTTP %d, got %s, want %+v", method, response.Code, response.Body.String(), want)
		}
	}
	read := func(path, viewer string, status int) string {
		test.Helper()
		response := env.doJSON(test, http.MethodGet, path, viewer, nil)
		if response.Code != status || !strings.Contains(response.Header().Get("Cache-Control"), "no-store") {
			test.Fatalf("%s: HTTP %d (want %d), headers: %v", path, response.Code, status, response.Header())
		}
		body := response.Body.String()
		for _, private := range []string{member.Id, admin.Id, device.DeviceID, "@example.invalid", "fixture-", record.ProjectHash, record.SessionHash, "123.456", "<script"} {
			if strings.Contains(body, private) {
				test.Fatalf("unexpected private or executable content in %s: %q", path, private)
			}
		}
		return body
	}
	const path = "/u/demo_1"
	read(path, "", http.StatusNotFound)
	settings(http.MethodPut, page, page)
	if response := env.doJSON(test, http.MethodPut, profileSettingsPath, peer, page); response.Code != http.StatusConflict {
		test.Fatalf("duplicate public address: HTTP %d", response.Code)
	}
	settings(http.MethodGet, nil, page)
	home := read(path, "", http.StatusOK)
	if !strings.Contains(home, `class="auto"`) || !strings.Contains(home, "<picture>") || !strings.Contains(home, "A &amp; B") || !strings.Contains(home, "测试 &lt;sample&gt;") || !strings.Contains(home, path+"/stats.svg") || strings.Contains(home, "heatmap.svg") || !strings.Contains(home, `href="https://github.com/TJRedwolf/tokenpulse"`) || !strings.Contains(home, `rel="noopener noreferrer"`) {
		test.Fatal("expected auto-themed page with escaped public fields, footer repo link and only the selected stats card")
	}
	autoStats := read(path+"/stats.svg", "", http.StatusOK)
	if !strings.Contains(autoStats, "@media (prefers-color-scheme:dark)") || !strings.Contains(autoStats, `width="760"`) || strings.Contains(autoStats, "github.com") {
		test.Fatal("expected default public stats card to use auto theme, unified 760px width, and no repo link")
	}
	read(path+"/heatmap.svg", "", http.StatusNotFound)
	preview := env.expectProfileStats(test, token, page.TimeZone, "1,234", 2, 0, 2)
	for _, viewer := range []string{"", peer} {
		if read(path+"/stats.svg?locale=en&theme=light", viewer, http.StatusOK) != preview {
			test.Fatal("public stats must match the owner's preview regardless of viewer or team sharing")
		}
	}
	if count, err := migrations.PruneExpiredUsageRecords(test.Context(), env.app, 7); err != nil || count != 3 {
		test.Fatalf("prune published activity: %d, %v", count, err)
	}
	env.addDeviceUsage(test, token, protocol.UsageRecordDTO{RecordedAt: midnight.Add(time.Hour), OutputTokens: 1})
	if read(path+"/stats.svg?locale=en&theme=light", "", http.StatusOK) != env.expectProfileStats(test, token, page.TimeZone, "1,235", 2, 0, 2) {
		test.Fatal("existing card link must reflect both archived and newly received activity")
	}
	for _, suffix := range []string{"?owner=" + admin.Id, "/stats.svg?tz=UTC", "/stats.svg?theme=other", "?locale=en&locale=zh"} {
		read(path+suffix, "", http.StatusBadRequest)
	}
	test.Setenv("TOKENPULSE_PUBLIC_READONLY", "true")
	page.Username, page.Stats, page.Heatmap, page.Bio = "demo-2", false, true, ""
	settings(http.MethodPut, page, page)
	read(path, "", http.StatusNotFound)
	read(path+"/stats.svg", "", http.StatusNotFound)
	const renamed = "/u/demo-2"
	home = read(renamed, "", http.StatusOK)
	if !strings.Contains(home, renamed+"/heatmap.svg") || strings.Contains(home, "stats.svg") || strings.Contains(home, "sample") {
		test.Fatal("changed profile still contains withdrawn fields or is missing the selected heatmap")
	}
	read(renamed+"/stats.svg", peer, http.StatusNotFound)
	heatmap := read(renamed+"/heatmap.svg?theme=dark", "", http.StatusOK)
	if !strings.Contains(heatmap, "活跃 2 天") || !strings.Contains(heatmap, "#111113") || strings.Contains(heatmap, "1,235") {
		test.Fatal("expected dark heatmap without the private stats total")
	}
	page.Enabled = false
	settings(http.MethodDelete, nil, page)
	settings(http.MethodGet, nil, page)
	read(renamed, "", http.StatusNotFound)
	read(renamed+"/heatmap.svg?theme=dark", "", http.StatusNotFound)
	page.Enabled = true
	if response := env.doJSON(test, http.MethodPut, profileSettingsPath, peer, page); response.Code != http.StatusConflict {
		test.Fatalf("withdrawn address is still reserved: HTTP %d", response.Code)
	}
	page.Stats = true
	settings(http.MethodPut, page, page)
	read(renamed+"/stats.svg", "", http.StatusOK)
	read(renamed+"/heatmap.svg", "", http.StatusOK)
	page.Heatmap = false
	settings(http.MethodPut, page, page)
	read(renamed+"/heatmap.svg", "", http.StatusNotFound)
	read(renamed+"/stats.svg", "", http.StatusOK)
}

func TestProfileCardTimeWindowsAndTimeZones(test *testing.T) {
	env := newTestEnv(test)

	test.Run("calendar_window", func(test *testing.T) {
		_, token := env.createUser(test, "window@example.invalid", "member", "", false)
		now := time.Now().UTC()
		today := now.Truncate(24 * time.Hour)
		var records []protocol.UsageRecordDTO
		for _, ago := range []int{365, 364, 363, 362, 2, 1} {
			records = append(records, protocol.UsageRecordDTO{RecordedAt: today.AddDate(0, 0, -ago), CacheReadTokens: 1})
		}
		records = append(records, protocol.UsageRecordDTO{RecordedAt: today}, protocol.UsageRecordDTO{RecordedAt: now.Add(time.Minute), OutputTokens: 100})
		env.addDeviceUsage(test, token, records...)
		env.expectProfileStats(test, token, "UTC", "6", 5, 2, 3)
		env.addDeviceUsage(test, token, protocol.UsageRecordDTO{RecordedAt: now, CacheWriteTokens: 10})
		env.expectProfileStats(test, token, "UTC", "16", 6, 3, 3)
	})

	test.Run("historical_dst_offsets", func(test *testing.T) {
		_, token := env.createUser(test, "dst@example.invalid", "member", "", false)
		location, err := time.LoadLocation("America/New_York")
		if err != nil {
			test.Fatal(err)
		}
		now := time.Now().In(location)
		var records []protocol.UsageRecordDTO
		for monthsAgo := time.Month(1); monthsAgo <= 11; monthsAgo++ {
			midnight := time.Date(now.Year(), now.Month()-monthsAgo, 15, 0, 0, 0, 0, location)
			records = append(records,
				protocol.UsageRecordDTO{RecordedAt: midnight.Add(-time.Millisecond), InputTokens: 1},
				protocol.UsageRecordDTO{RecordedAt: midnight, OutputTokens: 1})
		}
		env.addDeviceUsage(test, token, records...)
		env.expectProfileStats(test, token, location.String(), "22", 22, 0, 2)
		env.expectProfileStats(test, token, "UTC", "22", 11, 0, 1)
		if count, err := migrations.PruneExpiredUsageRecords(test.Context(), env.app, 7); err != nil || count < 22 {
			test.Fatalf("prune DST fixtures: %d, %v", count, err)
		}
		env.expectProfileStats(test, token, location.String(), "22", 22, 0, 2)
	})

	test.Run("fractional_midnight", func(test *testing.T) {
		_, token := env.createUser(test, "midnight@example.invalid", "member", "", false)
		midnight := time.Now().UTC().AddDate(0, 0, -10).Truncate(24 * time.Hour).Add(18*time.Hour + 15*time.Minute)
		env.addDeviceUsage(test, token,
			protocol.UsageRecordDTO{RecordedAt: midnight.Add(-time.Millisecond), InputTokens: 4},
			protocol.UsageRecordDTO{RecordedAt: midnight, OutputTokens: 5})
		env.expectProfileStats(test, token, "Asia/Kathmandu", "9", 2, 0, 2)
		env.expectProfileStats(test, token, "UTC", "9", 1, 0, 1)
	})
}

func TestProfileCardAutoThemeAndLayout(test *testing.T) {
	firstDay := time.Date(2025, 1, 2, 0, 0, 0, 0, time.UTC)
	activity := profileActivity{
		firstDay:      firstDay,
		totalTokens:   1234567890,
		activeDays:    120,
		currentStreak: 14,
		longestStreak: 30,
	}
	activity.days[0] = 100
	activity.days[profileWindowDays-1] = 500

	for _, kind := range []string{"stats", "heatmap"} {
		autoBytes := renderProfileCard(protocol.ProfileCardQuery{
			Kind: kind, Locale: "zh", Theme: "auto", TimeZone: "UTC",
		}, activity)
		autoSVG := string(autoBytes)
		var parsed struct {
			XMLName             xml.Name `xml:"http://www.w3.org/2000/svg svg"`
			Width               string   `xml:"width,attr"`
			ViewBox             string   `xml:"viewBox,attr"`
			PreserveAspectRatio string   `xml:"preserveAspectRatio,attr"`
			Texts               []struct {
				X int `xml:"x,attr"`
				Y int `xml:"y,attr"`
			} `xml:"text"`
		}
		if err := xml.Unmarshal(autoBytes, &parsed); err != nil {
			test.Fatalf("parse %s auto SVG: %v", kind, err)
		}
		if parsed.Width != "760" || !strings.HasPrefix(parsed.ViewBox, "0 0 760 ") || parsed.PreserveAspectRatio != "xMidYMid meet" {
			test.Fatalf("%s unexpected dimensions: width=%q viewBox=%q par=%q", kind, parsed.Width, parsed.ViewBox, parsed.PreserveAspectRatio)
		}
		if !strings.Contains(autoSVG, "@media (prefers-color-scheme:dark)") || !strings.Contains(autoSVG, "tabular-nums") {
			test.Fatalf("%s auto SVG missing dark media query or tabular-nums", kind)
		}
		if kind == "heatmap" {
			prevX := -1000
			for _, item := range parsed.Texts {
				if item.Y != 72 {
					continue
				}
				if item.X > profileCardWidth-profileMonthLabelRightPad {
					test.Fatalf("heatmap month label overflows right edge: x=%d", item.X)
				}
				if item.X-prevX < profileMonthLabelMinGap {
					test.Fatalf("heatmap month labels overlap: prev=%d curr=%d", prevX, item.X)
				}
				prevX = item.X
			}
		}

		for _, fixed := range []string{"light", "dark"} {
			fixedSVG := string(renderProfileCard(protocol.ProfileCardQuery{
				Kind: kind, Locale: "en", Theme: fixed, TimeZone: "UTC",
			}, activity))
			if strings.Contains(fixedSVG, "@media") {
				test.Fatalf("%s %s SVG should not emit @media rules", kind, fixed)
			}
		}
	}

	// All 6 skins render valid XML across auto, light, and dark.
	for _, skin := range []string{"default", "github", "tokyo", "dracula", "nord", "catppuccin"} {
		for _, theme := range []string{"auto", "light", "dark"} {
			svg := renderProfileCard(protocol.ProfileCardQuery{
				Kind: "stats", Locale: "zh", Theme: theme, Skin: skin, TimeZone: "UTC",
			}, activity)
			var parsed struct {
				XMLName xml.Name `xml:"http://www.w3.org/2000/svg svg"`
			}
			if err := xml.Unmarshal(svg, &parsed); err != nil {
				test.Fatalf("skin=%s theme=%s invalid SVG: %v", skin, theme, err)
			}
		}
	}
}

func TestProfileExtendedCardsAndOptions(test *testing.T) {
	test.Setenv("TOKENPULSE_PUBLIC_READONLY", "false")
	test.Setenv("TOKENPULSE_RATE_LIMIT", "false")
	env := newTestEnv(test)
	_, token := env.createUser(test, "extended@example.invalid", "member", "", false)

	now := time.Now().UTC()
	recent := now.Add(-2 * time.Hour)
	old60d := now.AddDate(0, 0, -60)
	cost := 123.456
	zeroCost := 0.0

	records := []protocol.UsageRecordDTO{
		{RecordedAt: recent, Tool: "claude-code", Model: "claude-sonnet-4", InputTokens: 6000, CostUSD: &cost},
		{RecordedAt: recent, Tool: "cursor", Model: "gpt-4o", InputTokens: 3000, CostUSD: &zeroCost},
		{RecordedAt: recent, Tool: "codex", Model: "o3", InputTokens: 2000, CostUSD: &zeroCost},
		{RecordedAt: recent, Tool: "gemini-cli", Model: "gemini-2.5-pro", InputTokens: 1500, CostUSD: &zeroCost},
		{RecordedAt: recent, Tool: "opencode", Model: "deepseek-r1", InputTokens: 1000, CostUSD: &zeroCost},
		{RecordedAt: recent, Tool: "cline", Model: "qwen3-coder", InputTokens: 500, CostUSD: &zeroCost},
		{RecordedAt: recent, Tool: "zed", Model: "llama-4-very-long-model-identifier-extra", InputTokens: 200, CostUSD: &zeroCost},
		{RecordedAt: old60d, Tool: "legacy-tool", Model: "legacy-model", InputTokens: 50000, CostUSD: &zeroCost},
	}
	env.addDeviceUsage(test, token, records...)

	// Publish initially with stats + trend + tools + models, breakdown_range=30d, show_cost=false, website set.
	page := protocol.ProfilePageSettings{
		Enabled:        true,
		Username:       "ext_user",
		Nickname:       "Ext User",
		Website:        "https://github.com/ext-user/",
		TimeZone:       "UTC",
		Stats:          true,
		Trend:          true,
		Tools:          true,
		Models:         true,
		BreakdownRange: "30d",
		ShowCost:       false,
	}
	resp := env.doJSON(test, http.MethodPut, profileSettingsPath, token, page)
	if resp.Code != http.StatusOK {
		test.Fatalf("publish extended profile: HTTP %d %s", resp.Code, resp.Body.String())
	}

	// HTML profile renders website and enabled cards, omits disabled heatmap.
	htmlResp := env.doJSON(test, http.MethodGet, "/u/ext_user?locale=en", "", nil)
	if htmlResp.Code != http.StatusOK {
		test.Fatalf("GET /u/ext_user: HTTP %d", htmlResp.Code)
	}
	htmlBody := htmlResp.Body.String()
	for _, want := range []string{
		`href="https://github.com/ext-user/"`,
		`github.com/ext-user`,
		`/u/ext_user/stats.svg`,
		`/u/ext_user/trend.svg`,
		`/u/ext_user/tools.svg`,
		`/u/ext_user/models.svg`,
	} {
		if !strings.Contains(htmlBody, want) {
			test.Fatalf("profile HTML missing %q", want)
		}
	}
	if strings.Contains(htmlBody, "heatmap.svg") {
		test.Fatal("disabled heatmap should not appear in profile HTML")
	}
	if r := env.doJSON(test, http.MethodGet, "/u/ext_user/heatmap.svg", "", nil); r.Code != http.StatusNotFound {
		test.Fatalf("disabled heatmap route should return 404, got %d", r.Code)
	}

	// Visitors cannot override show_cost or range on public cards.
	for _, forbidden := range []string{
		"/u/ext_user/stats.svg?show_cost=1",
		"/u/ext_user/tools.svg?range=all",
		"/u/ext_user/tools.svg?bg=red",
		"/u/ext_user/tools.svg?hide_border=maybe",
	} {
		if r := env.doJSON(test, http.MethodGet, forbidden, "", nil); r.Code != http.StatusBadRequest {
			test.Fatalf("expected 400 for %s, got %d", forbidden, r.Code)
		}
	}

	// With show_cost=false, stats.svg must NOT leak any cost.
	statsNoCost := env.doJSON(test, http.MethodGet, "/u/ext_user/stats.svg?locale=en&theme=light", "", nil)
	if statsNoCost.Code != http.StatusOK || strings.Contains(statsNoCost.Body.String(), "$") || strings.Contains(statsNoCost.Body.String(), "Est. cost") {
		test.Fatalf("show_cost=false leaked cost or failed: HTTP %d", statsNoCost.Code)
	}

	// 30d tools card excludes 60d-old legacy-tool and groups 7 recent tools into Top 5 + Other.
	tools30 := env.doJSON(test, http.MethodGet, "/u/ext_user/tools.svg?locale=en&theme=light&hide_border=1&bg=transparent", "", nil)
	if tools30.Code != http.StatusOK {
		test.Fatalf("tools.svg 30d: HTTP %d %s", tools30.Code, tools30.Body.String())
	}
	toolsSVG := tools30.Body.String()
	for _, want := range []string{`width="760"`, `fill="none" stroke="none"`, "Last 30 days", "claude-code", "Other"} {
		if !strings.Contains(toolsSVG, want) {
			test.Fatalf("tools.svg missing %q", want)
		}
	}
	if strings.Contains(toolsSVG, "legacy-tool") {
		test.Fatal("30d tools card must not include 60d-old legacy-tool")
	}

	// Models card renders cleanly and trend card renders 30 bars.
	modelsResp := env.doJSON(test, http.MethodGet, "/u/ext_user/models.svg?locale=zh", "", nil)
	if modelsResp.Code != http.StatusOK || !strings.Contains(modelsResp.Body.String(), "claude-sonnet-4") || !strings.Contains(modelsResp.Body.String(), "其他") {
		test.Fatalf("models.svg unexpected: HTTP %d", modelsResp.Code)
	}
	trendResp := env.doJSON(test, http.MethodGet, "/u/ext_user/trend.svg?locale=zh&theme=dark", "", nil)
	var trendParsed struct {
		Rects []struct {
			Width int `xml:"width,attr"`
		} `xml:"rect"`
	}
	if trendResp.Code != http.StatusOK || xml.Unmarshal(trendResp.Body.Bytes(), &trendParsed) != nil || len(trendParsed.Rects) != 1+30 {
		test.Fatalf("trend.svg expected 1 background + 30 day bars, got HTTP %d rects=%d", trendResp.Code, len(trendParsed.Rects))
	}

	// Prune records older than 7 days, switch breakdown_range=all & show_cost=true -> archived legacy-tool and cost appear.
	if _, err := migrations.PruneExpiredUsageRecords(test.Context(), env.app, 7); err != nil {
		test.Fatalf("prune records: %v", err)
	}
	page.BreakdownRange = "all"
	page.ShowCost = true
	if r := env.doJSON(test, http.MethodPut, profileSettingsPath, token, page); r.Code != http.StatusOK {
		test.Fatalf("update profile to all+show_cost: HTTP %d %s", r.Code, r.Body.String())
	}
	toolsAll := env.doJSON(test, http.MethodGet, "/u/ext_user/tools.svg?locale=en", "", nil)
	if toolsAll.Code != http.StatusOK || !strings.Contains(toolsAll.Body.String(), "legacy-tool") || !strings.Contains(toolsAll.Body.String(), "All time") {
		test.Fatalf("all-time tools card should include archived legacy-tool: HTTP %d", toolsAll.Code)
	}
	statsWithCost := env.doJSON(test, http.MethodGet, "/u/ext_user/stats.svg?locale=en&theme=light", "", nil)
	if statsWithCost.Code != http.StatusOK || !strings.Contains(statsWithCost.Body.String(), "Est. cost") || !strings.Contains(statsWithCost.Body.String(), "$123.46") {
		test.Fatalf("show_cost=true stats card missing formatted cost: HTTP %d", statsWithCost.Code)
	}

	// Authenticated preview endpoint supports range/show_cost/hide_border/bg with strict validation.
	authPreview := env.doJSON(test, http.MethodGet, "/api/tokenpulse/me/card.svg?kind=stats&locale=zh&theme=auto&tz=UTC&show_cost=1&hide_border=1&bg=transparent", token, nil)
	if authPreview.Code != http.StatusOK || !strings.Contains(authPreview.Body.String(), "估算费用") || !strings.Contains(authPreview.Body.String(), `fill="none" stroke="none"`) {
		test.Fatalf("authenticated preview options failed: HTTP %d", authPreview.Code)
	}
	for _, invalid := range []string{
		"/api/tokenpulse/me/card.svg?kind=heatmap&locale=zh&theme=auto&tz=UTC&show_cost=1",
		"/api/tokenpulse/me/card.svg?kind=stats&locale=zh&theme=auto&tz=UTC&range=30d",
		"/api/tokenpulse/me/card.svg?kind=tools&locale=zh&theme=auto&tz=UTC&range=7d",
		"/api/tokenpulse/me/card.svg?kind=tools&locale=zh&theme=auto&tz=UTC&bg=white",
	} {
		if r := env.doJSON(test, http.MethodGet, invalid, token, nil); r.Code != http.StatusBadRequest {
			test.Fatalf("expected 400 for invalid auth card query %s, got %d", invalid, r.Code)
		}
	}
}

func TestProfileOverviewBadgeSkinsAndAppearance(test *testing.T) {
	test.Setenv("TOKENPULSE_PUBLIC_READONLY", "false")
	test.Setenv("TOKENPULSE_RATE_LIMIT", "false")
	env := newTestEnv(test)
	_, token := env.createUser(test, "skins@example.invalid", "member", "", false)

	now := time.Now().UTC()
	recent := now.Add(-1 * time.Hour)
	cost := 42.5
	env.addDeviceUsage(test, token,
		protocol.UsageRecordDTO{RecordedAt: recent, Tool: "claude-code", Model: "claude-sonnet-4-20250514", InputTokens: 5000, OutputTokens: 2000, CacheReadTokens: 5000, CacheWriteTokens: 0, CostUSD: &cost},
		protocol.UsageRecordDTO{RecordedAt: now.AddDate(0, 0, -40), Tool: "old-tool", Model: "old-model", InputTokens: 9000},
	)

	// Publish overview + badge + stats + tools with 30d range and show_cost=false.
	page := protocol.ProfilePageSettings{
		Enabled:        true,
		Username:       "showcase_1",
		Nickname:       "Showcase",
		TimeZone:       "UTC",
		Overview:       true,
		Stats:          true,
		Tools:          true,
		Badge:          true,
		BreakdownRange: "30d",
		ShowCost:       false,
	}
	if r := env.doJSON(test, http.MethodPut, profileSettingsPath, token, page); r.Code != http.StatusOK {
		test.Fatalf("publish showcase profile: HTTP %d %s", r.Code, r.Body.String())
	}

	// Public HTML page respects skin parameter and renders badge row + overview without fixed height distortion.
	pageResp := env.doJSON(test, http.MethodGet, "/u/showcase_1?locale=en&theme=dark&skin=tokyo", "", nil)
	if pageResp.Code != http.StatusOK {
		test.Fatalf("GET public page with skin=tokyo: HTTP %d", pageResp.Code)
	}
	pageHTML := pageResp.Body.String()
	for _, want := range []string{`#16161e`, `/u/showcase_1/badge.svg?locale=en&amp;theme=dark&amp;metric=tokens&amp;skin=tokyo`, `/u/showcase_1/overview.svg?locale=en&amp;theme=dark&amp;skin=tokyo`} {
		if !strings.Contains(pageHTML, want) {
			test.Fatalf("public profile HTML missing %q", want)
		}
	}

	// Overview card hides cost when show_cost=false, locks 30d tool range, and changes height with compact=1.
	ovStd := env.doJSON(test, http.MethodGet, "/u/showcase_1/overview.svg?locale=en&theme=dark&skin=dracula&accent=3b82f6", "", nil)
	if ovStd.Code != http.StatusOK {
		test.Fatalf("overview.svg failed: HTTP %d %s", ovStd.Code, ovStd.Body.String())
	}
	ovBody := ovStd.Body.String()
	var ovParsed struct {
		Width  int `xml:"width,attr"`
		Height int `xml:"height,attr"`
	}
	if err := xml.Unmarshal(ovStd.Body.Bytes(), &ovParsed); err != nil || ovParsed.Width != 760 || ovParsed.Height != profileOverviewHeight {
		test.Fatalf("unexpected overview SVG dimensions: %+v err=%v", ovParsed, err)
	}
	for _, want := range []string{"#282a36", "#3b82f6", "claude-code", "Cache 26.3%"} {
		if !strings.Contains(ovBody, want) {
			test.Fatalf("overview.svg missing %q", want)
		}
	}
	for _, forbidden := range []string{"$", "Est. cost", "old-tool", `font-weight="650"`, "Trial", "试行"} {
		if strings.Contains(ovBody, forbidden) {
			test.Fatalf("overview.svg should not contain %q", forbidden)
		}
	}

	ovCompact := env.doJSON(test, http.MethodGet, "/u/showcase_1/overview.svg?locale=zh&theme=light&compact=1", "", nil)
	if ovCompact.Code != http.StatusOK || xml.Unmarshal(ovCompact.Body.Bytes(), &ovParsed) != nil || ovParsed.Height != profileOverviewCompactH {
		test.Fatalf("compact overview.svg unexpected: HTTP %d height=%d", ovCompact.Code, ovParsed.Height)
	}

	// Stats card includes composition and accurate cache hit rate (5000 / (5000+9000+5000) = 26.3%).
	statsResp := env.doJSON(test, http.MethodGet, "/u/showcase_1/stats.svg?locale=en&theme=light", "", nil)
	if statsResp.Code != http.StatusOK || !strings.Contains(statsResp.Body.String(), "Token composition") || !strings.Contains(statsResp.Body.String(), "Cache hit 26.3%") {
		test.Fatalf("stats.svg missing composition or cache hit rate: HTTP %d", statsResp.Code)
	}

	// Breakdown card adapts height to item count (1 item in 30d vs 2 items in all-time).
	tools1 := env.doJSON(test, http.MethodGet, "/api/tokenpulse/me/card.svg?kind=tools&locale=en&theme=light&tz=UTC&range=30d", token, nil)
	tools2 := env.doJSON(test, http.MethodGet, "/api/tokenpulse/me/card.svg?kind=tools&locale=en&theme=light&tz=UTC&range=all", token, nil)
	var h1, h2 struct {
		Height int `xml:"height,attr"`
	}
	if tools1.Code != http.StatusOK || tools2.Code != http.StatusOK || xml.Unmarshal(tools1.Body.Bytes(), &h1) != nil || xml.Unmarshal(tools2.Body.Bytes(), &h2) != nil || h1.Height >= h2.Height {
		test.Fatalf("expected tools.svg height to scale with item count: h1=%d h2=%d", h1.Height, h2.Height)
	}

	// Badge card supports all 4 metrics, compact height, and never exposes cost.
	for _, metric := range []string{"tokens", "30d", "streak", "active"} {
		resp := env.doJSON(test, http.MethodGet, "/u/showcase_1/badge.svg?locale=en&theme=auto&metric="+metric, "", nil)
		var bParsed struct {
			Width  int `xml:"width,attr"`
			Height int `xml:"height,attr"`
		}
		if resp.Code != http.StatusOK || xml.Unmarshal(resp.Body.Bytes(), &bParsed) != nil || bParsed.Height != profileBadgeHeight || bParsed.Width < 80 {
			test.Fatalf("badge.svg metric=%s failed: HTTP %d parsed=%+v", metric, resp.Code, bParsed)
		}
		if strings.Contains(resp.Body.String(), "$") || strings.Contains(resp.Body.String(), "42.5") {
			test.Fatalf("badge.svg metric=%s leaked cost", metric)
		}
	}
	badgeCompact := env.doJSON(test, http.MethodGet, "/u/showcase_1/badge.svg?locale=zh&theme=dark&skin=nord&compact=1", "", nil)
	var bcParsed struct {
		Height int `xml:"height,attr"`
	}
	if badgeCompact.Code != http.StatusOK || xml.Unmarshal(badgeCompact.Body.Bytes(), &bcParsed) != nil || bcParsed.Height != profileBadgeCompactHeight {
		test.Fatalf("compact badge.svg unexpected: HTTP %d height=%d", badgeCompact.Code, bcParsed.Height)
	}

	// Enabling show_cost reveals formatted USD cost on overview.svg.
	// Persisting appearance defaults (skin, accent, theme, compact, hide_border, transparent_bg) and multi-selected badge_metrics applies automatically to /u/:username and /u/:username/:card.svg without query params.
	page.ShowCost = true
	page.Theme = "dark"
	page.Skin = "nord"
	page.Accent = "ec4899"
	page.Compact = true
	page.HideBorder = true
	page.TransparentBg = true
	page.BadgeMetrics = []string{"active", "tokens"}
	if r := env.doJSON(test, http.MethodPut, profileSettingsPath, token, page); r.Code != http.StatusOK {
		test.Fatalf("update persisted appearance and badge_metrics: HTTP %d %s", r.Code, r.Body.String())
	}
	var persisted protocol.ProfilePageSettings
	if r := env.doJSON(test, http.MethodGet, profileSettingsPath, token, nil); r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &persisted) != nil {
		test.Fatalf("read persisted settings: HTTP %d", r.Code)
	}
	if persisted.Theme != "dark" || persisted.Skin != "nord" || persisted.Accent != "ec4899" || !persisted.Compact || !persisted.HideBorder || !persisted.TransparentBg || !reflect.DeepEqual(persisted.BadgeMetrics, []string{"tokens", "active"}) {
		test.Fatalf("unexpected persisted appearance/badge settings: %+v", persisted)
	}
	defaultPage := env.doJSON(test, http.MethodGet, "/u/showcase_1", "", nil)
	if defaultPage.Code != http.StatusOK {
		test.Fatalf("GET /u/showcase_1 with persisted defaults: HTTP %d", defaultPage.Code)
	}
	defaultHTML := defaultPage.Body.String()
	for _, want := range []string{`class="dark"`, `#242933`, `#ec4899`, `metric=tokens`, `metric=active`, `height="22"`} {
		if !strings.Contains(defaultHTML, want) {
			test.Fatalf("persisted default profile HTML missing %q", want)
		}
	}
	for _, absent := range []string{`metric=30d`, `metric=streak`} {
		if strings.Contains(defaultHTML, absent) {
			test.Fatalf("unselected badge metric %q should not appear on public page", absent)
		}
	}
	ovCost := env.doJSON(test, http.MethodGet, "/u/showcase_1/overview.svg?locale=en", "", nil)
	if ovCost.Code != http.StatusOK {
		test.Fatalf("overview.svg with persisted defaults failed: HTTP %d", ovCost.Code)
	}
	ovCostBody := ovCost.Body.String()
	for _, want := range []string{"$42.50", "#ec4899", `fill="none" stroke="none"`} {
		if !strings.Contains(ovCostBody, want) {
			test.Fatalf("overview.svg missing persisted default %q", want)
		}
	}
	var ovCompactParsed struct {
		Height int `xml:"height,attr"`
	}
	if xml.Unmarshal(ovCost.Body.Bytes(), &ovCompactParsed) != nil || ovCompactParsed.Height != profileOverviewCompactH {
		test.Fatalf("expected persisted compact overview height=%d, got %d", profileOverviewCompactH, ovCompactParsed.Height)
	}

	// Reject invalid persisted appearance/badge_metrics on PUT /api/tokenpulse/me/page.
	for _, mutate := range []func(*protocol.ProfilePageSettings){
		func(p *protocol.ProfilePageSettings) { p.Theme = "neon" },
		func(p *protocol.ProfilePageSettings) { p.Skin = "unknown" },
		func(p *protocol.ProfilePageSettings) { p.Accent = "xyz123" },
		func(p *protocol.ProfilePageSettings) { p.BadgeMetrics = []string{"cost"} },
	} {
		bad := page
		mutate(&bad)
		if r := env.doJSON(test, http.MethodPut, profileSettingsPath, token, bad); r.Code != http.StatusBadRequest {
			test.Fatalf("expected 400 for invalid persisted profile appearance, got %d", r.Code)
		}
	}

	// Strict 400 validation for invalid new parameters on both public and authenticated endpoints.
	for _, invalid := range []string{
		"/u/showcase_1?skin=invalid",
		"/u/showcase_1/overview.svg?show_cost=1",
		"/u/showcase_1/overview.svg?range=all",
		"/u/showcase_1/stats.svg?skin=unknown",
		"/u/showcase_1/stats.svg?accent=red",
		"/u/showcase_1/stats.svg?accent=%233b82f6",
		"/u/showcase_1/stats.svg?compact=maybe",
		"/u/showcase_1/stats.svg?metric=tokens",
		"/u/showcase_1/badge.svg?metric=cost",
	} {
		if r := env.doJSON(test, http.MethodGet, invalid, "", nil); r.Code != http.StatusBadRequest {
			test.Fatalf("expected 400 for public %s, got %d", invalid, r.Code)
		}
	}
	for _, invalid := range []string{
		"/api/tokenpulse/me/card.svg?kind=stats&locale=zh&theme=auto&tz=UTC&skin=bad",
		"/api/tokenpulse/me/card.svg?kind=stats&locale=zh&theme=auto&tz=UTC&accent=12345",
		"/api/tokenpulse/me/card.svg?kind=stats&locale=zh&theme=auto&tz=UTC&compact=yes",
		"/api/tokenpulse/me/card.svg?kind=stats&locale=zh&theme=auto&tz=UTC&metric=tokens",
		"/api/tokenpulse/me/card.svg?kind=badge&locale=zh&theme=auto&tz=UTC&metric=cost",
		"/api/tokenpulse/me/card.svg?kind=badge&locale=zh&theme=auto&tz=UTC&show_cost=1",
		"/api/tokenpulse/me/card.svg?kind=badge&locale=zh&theme=auto&tz=UTC&range=30d",
	} {
		if r := env.doJSON(test, http.MethodGet, invalid, token, nil); r.Code != http.StatusBadRequest {
			test.Fatalf("expected 400 for auth %s, got %d", invalid, r.Code)
		}
	}
}

func TestIngestBatchCapAndTargetedDeviceUpdate(t *testing.T) {
	env := newTestEnv(t)
	_, aliceTok := env.createUser(t, "ingest-cap@example.com", "member", "alpha", false)

	createResp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", aliceTok, protocol.CreateDeviceRequest{Name: "Cap Device"})
	var dev protocol.CreateDeviceResponse
	_ = json.Unmarshal(createResp.Body.Bytes(), &dev)

	// Exceeding maxIngestBatchSize (1000) must return 400.
	oversized := make([]protocol.UsageRecordDTO, 1001)
	overResp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/ingest", dev.DeviceToken, protocol.IngestBatchRequest{
		DeviceID: dev.DeviceID,
		Records:  oversized,
	})
	if overResp.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for batch size 1001, got %d body=%s", overResp.Code, overResp.Body.String())
	}

	// Mark device offline first, then ingest 1 valid record -> targeted SQL update clears offline & sets last_seen.
	rec, err := env.app.FindRecordById("devices", dev.DeviceID)
	if err != nil {
		t.Fatalf("find device: %v", err)
	}
	rec.Set("offline", true)
	rec.Set("desired_version", "0.9.0")
	if err := env.app.Save(rec); err != nil {
		t.Fatalf("save device: %v", err)
	}

	ingResp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/ingest", dev.DeviceToken, protocol.IngestBatchRequest{
		DeviceID: dev.DeviceID,
		Records: []protocol.UsageRecordDTO{
			{
				DedupKey:     "targeted_upd_1",
				Tool:         protocol.ToolClaudeCode,
				Model:        "claude-sonnet-4-20250514",
				InputTokens:  100,
				OutputTokens: 50,
				RecordedAt:   time.Now().UTC(),
			},
		},
	})
	if ingResp.Code != http.StatusOK {
		t.Fatalf("ingest status=%d body=%s", ingResp.Code, ingResp.Body.String())
	}

	after, err := env.app.FindRecordById("devices", dev.DeviceID)
	if err != nil {
		t.Fatalf("find device after ingest: %v", err)
	}
	if after.GetBool("offline") || after.GetDateTime("last_seen").Time().IsZero() {
		t.Fatalf("expected targeted SQL update to clear offline and set last_seen, got offline=%v last_seen=%v",
			after.GetBool("offline"), after.GetDateTime("last_seen"))
	}
	if after.GetString("desired_version") != "0.9.0" {
		t.Fatalf("expected desired_version to be preserved, got %q", after.GetString("desired_version"))
	}
}

func TestIngestRollsBackStorageFailuresAndPreservesReportedZero(t *testing.T) {
	env := newTestEnv(t)
	_, token := env.createUser(t, "rollback@example.invalid", "member", "", false)
	created := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", token, protocol.CreateDeviceRequest{Name: "fixture"})
	var dev protocol.CreateDeviceResponse
	if err := json.Unmarshal(created.Body.Bytes(), &dev); err != nil || created.Code != http.StatusCreated {
		t.Fatalf("create device: %d %v", created.Code, err)
	}
	zero, one := 0., 1.
	records := []protocol.UsageRecordDTO{}
	for _, tc := range []struct {
		tool string
		cost *float64
	}{{"paid", &one}, {"legacy", nil}, {"free", &zero}} {
		records = append(records, protocol.UsageRecordDTO{DedupKey: tc.tool, Tool: tc.tool, Model: "gpt-4o", InputTokens: 1_000_000, CostUSD: tc.cost, RecordedAt: time.Now().UTC().Truncate(24 * time.Hour)})
	}
	exec := func(query string) {
		t.Helper()
		if _, err := env.app.DB().NewQuery(query).Execute(); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TRIGGER fail_insert BEFORE INSERT ON usage_records WHEN NEW.dedup_key='legacy' BEGIN SELECT RAISE(ABORT,'fixture storage fault'); END`)
	ingest := func() *httptest.ResponseRecorder {
		return env.doJSON(t, http.MethodPost, "/api/tokenpulse/ingest", dev.DeviceToken, protocol.IngestBatchRequest{Records: records})
	}
	if r := ingest(); r.Code != http.StatusInternalServerError {
		t.Fatalf("storage failure returned %d", r.Code)
	}
	exec(`DROP TRIGGER fail_insert`)
	var ack protocol.IngestBatchResponse
	if r := ingest(); r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &ack) != nil || ack.Accepted != 3 {
		t.Fatalf("retry after rollback: %d %+v", r.Code, ack)
	}
	exec(`UPDATE usage_records SET cost_usd=0 WHERE tool='legacy'`)
	for _, tc := range []struct {
		query string
		cost  float64
	}{{"", 3.5}, {"&tool=paid", 1}, {"&tool=legacy", 2.5}, {"&tool=free", 0}} {
		r := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=24h"+tc.query, token, nil)
		var res protocol.AnalyticsResponse
		if r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &res) != nil || len(res.ByDevice) != 1 || len(res.Heatmap) != 1 || len(res.Timeseries) != 1 || len(res.ByModel) != 1 {
			t.Fatalf("invalid analytics %s: %d", tc.query, r.Code)
		}
		for _, got := range []float64{res.KPI.TotalCostUSD, res.ByModel[0].CostUSD, res.ByDevice[0].CostUSD, res.ByDevice[0].TodayCostUSD, res.Heatmap[0].CostUSD, res.Timeseries[0].CostUSD} {
			if math.Abs(got-tc.cost) > 1e-8 {
				t.Fatalf("%s cost %v want %v", tc.query, got, tc.cost)
			}
		}
	}
	shifted := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=24h&tool=legacy&tz_offset=-60", token, nil)
	var local protocol.AnalyticsResponse
	if shifted.Code != http.StatusOK || json.Unmarshal(shifted.Body.Bytes(), &local) != nil || len(local.Heatmap) != 1 || local.Heatmap[0].Date != records[1].RecordedAt.Add(-time.Hour).Format(time.DateOnly) || math.Abs(local.Heatmap[0].CostUSD-2.5) > 1e-8 {
		t.Fatalf("hourly fallback on previous local day: %d %+v", shifted.Code, local.Heatmap)
	}
	if count, err := env.pricingSvc.BackfillZeroCosts(); err != nil || count != 1 {
		t.Fatalf("backfilled %d: %v", count, err)
	}
}

func TestUpdatesValidationAndGuestCheckError(t *testing.T) {
	env := newTestEnv(t)
	_, adminTok := env.createUser(t, "upd-admin@example.com", "admin", "core", true)

	createResp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", adminTok, protocol.CreateDeviceRequest{Name: "Val Device"})
	var dev protocol.CreateDeviceResponse
	_ = json.Unmarshal(createResp.Body.Bytes(), &dev)

	canSelfTrue := true
	env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", dev.DeviceToken, protocol.HeartbeatRequest{
		DeviceID:      dev.DeviceID,
		OS:            "linux",
		Arch:          "amd64",
		AgentVersion:  "0.2.0",
		DeployMode:    protocol.DeployModeBinary,
		CanSelfUpdate: &canSelfTrue,
		Timestamp:     time.Now().UTC(),
	})

	// Invalid SemVer must be rejected with 400 on both device and bulk agent update endpoints.
	if r := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices/"+dev.DeviceID+"/update", adminTok, protocol.TriggerUpdateRequest{TargetVersion: "../evil"}); r.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid device target_version, got %d", r.Code)
	}
	if r := env.doJSON(t, http.MethodPost, "/api/tokenpulse/updates/agents", adminTok, protocol.TriggerUpdateRequest{TargetVersion: "not-semver"}); r.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid agents target_version, got %d", r.Code)
	}

	// Valid SemVer accepted, and heartbeat with malicious X-Forwarded-Proto must not inject non-http(s) scheme.
	if r := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices/"+dev.DeviceID+"/update", adminTok, protocol.TriggerUpdateRequest{TargetVersion: "0.3.0"}); r.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid device target_version, got %d body=%s", r.Code, r.Body.String())
	}
	bodyBytes, _ := json.Marshal(protocol.HeartbeatRequest{
		DeviceID:     dev.DeviceID,
		OS:           "linux",
		Arch:         "amd64",
		AgentVersion: "0.2.0",
		Timestamp:    time.Now().UTC(),
	})
	req := httptest.NewRequest(http.MethodPost, "/api/tokenpulse/heartbeat", bytes.NewReader(bodyBytes))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+dev.DeviceToken)
	req.Header.Set("X-Forwarded-Proto", "javascript")
	rec := httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("heartbeat status=%d", rec.Code)
	}
	var hb protocol.HeartbeatResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &hb)
	if hb.UpdateCommand == nil || strings.HasPrefix(hb.UpdateCommand.DownloadURL, "javascript:") {
		t.Fatalf("unexpected UpdateCommand with invalid X-Forwarded-Proto: %+v", hb.UpdateCommand)
	}

	// Trigger a failed GitHub check so CheckError is populated, then verify guest sees empty CheckError.
	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "internal secret error", http.StatusInternalServerError)
	}))
	defer failSrv.Close()
	env.updatesSvc.SetAPIBaseURL(failSrv.URL)
	env.updatesSvc.SetCheckEnabled(true)
	_ = env.doJSON(t, http.MethodPost, "/api/tokenpulse/updates/check", adminTok, nil)

	adminUpd := env.doJSON(t, http.MethodGet, "/api/tokenpulse/updates", adminTok, nil)
	var adminUpdResp protocol.UpdatesResponse
	_ = json.Unmarshal(adminUpd.Body.Bytes(), &adminUpdResp)
	if adminUpdResp.CheckError == "" {
		t.Fatalf("expected admin to see CheckError after failed check")
	}

	t.Setenv("TOKENPULSE_PUBLIC_READONLY", "true")
	guestUpd := env.doJSON(t, http.MethodGet, "/api/tokenpulse/updates", "", nil)
	var guestUpdResp protocol.UpdatesResponse
	_ = json.Unmarshal(guestUpd.Body.Bytes(), &guestUpdResp)
	if guestUpdResp.CheckError != "" {
		t.Fatalf("expected guest CheckError to be cleared, got %q", guestUpdResp.CheckError)
	}
}

func TestAgentUpdateHardeningAndGuards(t *testing.T) {
	env := newTestEnv(t)
	_, adminTok := env.createUser(t, "hardening-admin@example.com", "admin", "core", true)

	// Configure updatesSvc with currentVersion=0.3.0 and a local /downloads dir so ResolveAgentDownload
	// returns a same-origin /downloads URL when target == 0.3.0.
	dlDir := t.TempDir()
	archiveName := "tokenpulse-agent_linux_amd64.tar.gz"
	if err := os.WriteFile(filepath.Join(dlDir, archiveName), []byte("dummy-archive"), 0o644); err != nil {
		t.Fatalf("write dummy archive: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dlDir, "checksums.txt"), []byte("deadbeef  "+archiveName+"\n"), 0o644); err != nil {
		t.Fatalf("write checksums: %v", err)
	}
	env.updatesSvc = updates.NewService("0.3.0")
	env.updatesSvc.SetCheckEnabled(false)
	env.updatesSvc.SetDownloadsDirs([]string{dlDir})
	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"tag_name":"v0.3.0","name":"v0.3.0","body":"notes","html_url":"https://example.com/v0.3.0","published_at":"2026-04-01T00:00:00Z"}]`))
	}))
	defer ghSrv.Close()
	env.updatesSvc.SetAPIBaseURL(ghSrv.URL)
	env.updatesSvc.SetCheckEnabled(true)

	r, err := apis.NewRouter(env.app)
	if err != nil {
		t.Fatalf("NewRouter: %v", err)
	}
	Register(r, env.pricingSvc, env.updatesSvc)
	mux, err := r.BuildMux()
	if err != nil {
		t.Fatalf("BuildMux: %v", err)
	}
	env.handler = mux

	// Trigger check so LatestVersion is 0.3.0.
	if rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/updates/check", adminTok, nil); rec.Code != http.StatusOK {
		t.Fatalf("updates/check status=%d body=%s", rec.Code, rec.Body.String())
	}

	createDev := func(name string) protocol.CreateDeviceResponse {
		resp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", adminTok, protocol.CreateDeviceRequest{Name: name})
		if resp.Code != http.StatusCreated {
			t.Fatalf("create device %s: status=%d", name, resp.Code)
		}
		var out protocol.CreateDeviceResponse
		_ = json.Unmarshal(resp.Body.Bytes(), &out)
		return out
	}

	canSelfTrue := true
	sendHB := func(dev protocol.CreateDeviceResponse, ver, deployMode string, offline bool) {
		resp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", dev.DeviceToken, protocol.HeartbeatRequest{
			DeviceID:      dev.DeviceID,
			OS:            "linux",
			Arch:          "amd64",
			AgentVersion:  ver,
			DeployMode:    deployMode,
			CanSelfUpdate: &canSelfTrue,
			Offline:       offline,
			Timestamp:     time.Now().UTC(),
		})
		if resp.Code != http.StatusOK {
			t.Fatalf("heartbeat %s status=%d body=%s", dev.DeviceID, resp.Code, resp.Body.String())
		}
	}

	// Devices:
	// 1. outdatedDev (0.2.0, online, binary)
	// 2. upToDateDev (0.3.0, online, binary)
	// 3. newerDev (0.4.0, online, binary)
	// 4. devBuildDev ("DEV", online, binary)
	// 5. offlineDev (0.2.0, offline, binary)
	// 6. inProgressDev (0.2.0, online, binary, downloading)
	outdatedDev := createDev("Outdated")
	upToDateDev := createDev("UpToDate")
	newerDev := createDev("Newer")
	devBuildDev := createDev("DevBuild")
	offlineDev := createDev("Offline")
	inProgressDev := createDev("InProgress")

	sendHB(outdatedDev, "0.2.0", protocol.DeployModeBinary, false)
	sendHB(upToDateDev, "0.3.0", protocol.DeployModeBinary, false)
	sendHB(newerDev, "0.4.0", protocol.DeployModeBinary, false)
	sendHB(devBuildDev, "DEV", protocol.DeployModeBinary, false)
	sendHB(offlineDev, "0.2.0", protocol.DeployModeBinary, true)
	sendHB(inProgressDev, "0.2.0", protocol.DeployModeBinary, false)

	// 1. countOutdatedVisibleDevices ignores "DEV" devices: only outdatedDev, offlineDev, inProgressDev (3) are outdated.
	updResp := env.doJSON(t, http.MethodGet, "/api/tokenpulse/updates", adminTok, nil)
	var upd protocol.UpdatesResponse
	_ = json.Unmarshal(updResp.Body.Bytes(), &upd)
	if upd.OutdatedDevices != 3 {
		t.Fatalf("expected OutdatedDevices=3 (excluding dev/0.3.0/0.4.0), got %d", upd.OutdatedDevices)
	}

	// 2. Trigger guards on single device:
	// - offline -> 400
	if rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices/"+offlineDev.DeviceID+"/update", adminTok, protocol.TriggerUpdateRequest{TargetVersion: "0.3.0"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for offline device update, got %d body=%s", rec.Code, rec.Body.String())
	}
	// - already at target (0.3.0) -> 400
	if rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices/"+upToDateDev.DeviceID+"/update", adminTok, protocol.TriggerUpdateRequest{TargetVersion: "0.3.0"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for up-to-date device, got %d body=%s", rec.Code, rec.Body.String())
	}
	// - ahead of target (0.4.0) -> 400
	if rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices/"+newerDev.DeviceID+"/update", adminTok, protocol.TriggerUpdateRequest{TargetVersion: "0.3.0"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for newer device, got %d body=%s", rec.Code, rec.Body.String())
	}
	// - "DEV" device -> allowed (200) on single-device trigger
	if rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices/"+devBuildDev.DeviceID+"/update", adminTok, protocol.TriggerUpdateRequest{TargetVersion: "0.3.0"}); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for dev device single update, got %d body=%s", rec.Code, rec.Body.String())
	}
	// Clear devBuildDev desired_version so it stays clean for bulk test.
	devRec, _ := env.app.FindRecordById("devices", devBuildDev.DeviceID)
	devRec.Set("desired_version", "")
	devRec.Set("update_status", "")
	devRec.Set("update_started_at", "")
	_ = env.app.Save(devRec)

	// - inProgressDev: trigger -> downloading -> 409 Conflict
	if rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices/"+inProgressDev.DeviceID+"/update", adminTok, protocol.TriggerUpdateRequest{TargetVersion: "0.3.0"}); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 triggering inProgressDev, got %d", rec.Code)
	}
	env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", inProgressDev.DeviceToken, protocol.HeartbeatRequest{
		DeviceID:            inProgressDev.DeviceID,
		AgentVersion:        "0.2.0",
		UpdateStatus:        protocol.UpdateStatusDownloading,
		UpdateTargetVersion: "0.3.0",
		Timestamp:           time.Now().UTC(),
	})
	if rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices/"+inProgressDev.DeviceID+"/update", adminTok, protocol.TriggerUpdateRequest{TargetVersion: "0.3.0"}); rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict for downloading device, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 3. Bulk update skipped count:
	// outdatedDev -> triggered (1)
	// offlineDev, inProgressDev -> skipped (2)
	// upToDateDev, newerDev, devBuildDev -> ignored (not counted in skipped)
	bulkResp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/updates/agents", adminTok, protocol.TriggerUpdateRequest{TargetVersion: "0.3.0"})
	if bulkResp.Code != http.StatusOK {
		t.Fatalf("bulk update status=%d body=%s", bulkResp.Code, bulkResp.Body.String())
	}
	var bulkRes protocol.TriggerUpdateResponse
	_ = json.Unmarshal(bulkResp.Body.Bytes(), &bulkRes)
	if bulkRes.Triggered != 1 || bulkRes.Skipped != 2 {
		t.Fatalf("expected Triggered=1 Skipped=2, got %+v", bulkRes)
	}

	// Verify update_started_at was set on outdatedDev.
	outdatedRec, err := env.app.FindRecordById("devices", outdatedDev.DeviceID)
	if err != nil {
		t.Fatalf("find outdatedDev: %v", err)
	}
	if outdatedRec.GetDateTime("update_started_at").Time().IsZero() {
		t.Fatalf("expected update_started_at to be set after scheduling update")
	}

	// 4. LAN/Docker DownloadURL uses request Host/Scheme, NOT TOKENPULSE_PUBLIC_URL.
	t.Setenv("TOKENPULSE_PUBLIC_URL", "https://public.example.com")
	hbBody, _ := json.Marshal(protocol.HeartbeatRequest{
		DeviceID:     outdatedDev.DeviceID,
		OS:           "linux",
		Arch:         "amd64",
		AgentVersion: "0.2.0",
		Timestamp:    time.Now().UTC(),
	})
	hbReq := httptest.NewRequest(http.MethodPost, "/api/tokenpulse/heartbeat", bytes.NewReader(hbBody))
	hbReq.Host = "hub-internal:8090"
	hbReq.Header.Set("Content-Type", "application/json")
	hbReq.Header.Set("Authorization", "Bearer "+outdatedDev.DeviceToken)
	hbRec := httptest.NewRecorder()
	env.handler.ServeHTTP(hbRec, hbReq)
	if hbRec.Code != http.StatusOK {
		t.Fatalf("heartbeat status=%d", hbRec.Code)
	}
	var hbCmdResp protocol.HeartbeatResponse
	_ = json.Unmarshal(hbRec.Body.Bytes(), &hbCmdResp)
	if hbCmdResp.UpdateCommand == nil || !strings.HasPrefix(hbCmdResp.UpdateCommand.DownloadURL, "http://hub-internal:8090/downloads/") {
		t.Fatalf("expected same-origin internal DownloadURL, got %+v", hbCmdResp.UpdateCommand)
	}

	// 5. Prevent Agent downgrade: outdatedDev has desired=0.3.0, reports agent_version=0.4.0 -> succeeded, cleared.
	hbUpResp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", outdatedDev.DeviceToken, protocol.HeartbeatRequest{
		DeviceID:     outdatedDev.DeviceID,
		AgentVersion: "0.4.0",
		Timestamp:    time.Now().UTC(),
	})
	var hbUp protocol.HeartbeatResponse
	_ = json.Unmarshal(hbUpResp.Body.Bytes(), &hbUp)
	if hbUp.UpdateCommand != nil {
		t.Fatalf("expected nil UpdateCommand when agent_version >= desired_version, got %+v", hbUp.UpdateCommand)
	}
	outdatedAfter, _ := env.app.FindRecordById("devices", outdatedDev.DeviceID)
	if outdatedAfter.GetString("update_status") != protocol.UpdateStatusSucceeded ||
		outdatedAfter.GetString("desired_version") != "" ||
		!outdatedAfter.GetDateTime("update_started_at").Time().IsZero() {
		t.Fatalf("expected succeeded and cleared desired_version/update_started_at, got status=%q desired=%q started=%v",
			outdatedAfter.GetString("update_status"), outdatedAfter.GetString("desired_version"), outdatedAfter.GetDateTime("update_started_at"))
	}

	// 6. Stuck update timeout recovery: set inProgressDev's update_started_at to 11 minutes ago.
	staleRec, _ := env.app.FindRecordById("devices", inProgressDev.DeviceID)
	staleRec.Set("update_started_at", time.Now().UTC().Add(-11*time.Minute))
	if err := env.app.Save(staleRec); err != nil {
		t.Fatalf("save stale update_started_at: %v", err)
	}
	// Normal heartbeat without UpdateStatus should time out the stuck update.
	sendHB(inProgressDev, "0.2.0", protocol.DeployModeBinary, false)
	staleAfter, _ := env.app.FindRecordById("devices", inProgressDev.DeviceID)
	if staleAfter.GetString("update_status") != protocol.UpdateStatusFailed ||
		staleAfter.GetString("update_error") != "Update timed out without completion" ||
		staleAfter.GetString("desired_version") != "" ||
		!staleAfter.GetDateTime("update_started_at").Time().IsZero() {
		t.Fatalf("expected timed out update to fail and clear fields, got status=%q err=%q desired=%q started=%v",
			staleAfter.GetString("update_status"), staleAfter.GetString("update_error"),
			staleAfter.GetString("desired_version"), staleAfter.GetDateTime("update_started_at"))
	}
}

func TestIngestDedupScopedPerDeviceAndAnalyticsFromAfterTo(t *testing.T) {
	env := newTestEnv(t)
	_, aliceTok := env.createUser(t, "alice-dedup@example.com", "member", "", false)
	_, bobTok := env.createUser(t, "bob-dedup@example.com", "member", "", false)

	var devA, devB protocol.CreateDeviceResponse
	respA := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", aliceTok, protocol.CreateDeviceRequest{Name: "dev-a"})
	if respA.Code != http.StatusCreated || json.Unmarshal(respA.Body.Bytes(), &devA) != nil {
		t.Fatalf("create devA failed: %d %s", respA.Code, respA.Body.String())
	}
	respB := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", bobTok, protocol.CreateDeviceRequest{Name: "dev-b"})
	if respB.Code != http.StatusCreated || json.Unmarshal(respB.Body.Bytes(), &devB) != nil {
		t.Fatalf("create devB failed: %d %s", respB.Code, respB.Body.String())
	}

	sharedKey := strings.Repeat("a", 64)
	rec := protocol.UsageRecordDTO{
		DedupKey:     sharedKey,
		Tool:         "codex",
		Model:        "gpt-5",
		InputTokens:  100,
		OutputTokens: 20,
		RecordedAt:   time.Now().UTC(),
	}

	// Device A ingests once (accepted=1), then repeats (duplicates=1).
	inA1 := env.doJSON(t, http.MethodPost, "/api/tokenpulse/ingest", devA.DeviceToken, protocol.IngestBatchRequest{Records: []protocol.UsageRecordDTO{rec}})
	if inA1.Code != http.StatusOK {
		t.Fatalf("ingest A1 status=%d body=%s", inA1.Code, inA1.Body.String())
	}
	var outA1 protocol.IngestBatchResponse
	_ = json.Unmarshal(inA1.Body.Bytes(), &outA1)
	if outA1.Accepted != 1 || outA1.Duplicates != 0 {
		t.Fatalf("unexpected A1 resp: %+v", outA1)
	}

	inA2 := env.doJSON(t, http.MethodPost, "/api/tokenpulse/ingest", devA.DeviceToken, protocol.IngestBatchRequest{Records: []protocol.UsageRecordDTO{rec}})
	var outA2 protocol.IngestBatchResponse
	_ = json.Unmarshal(inA2.Body.Bytes(), &outA2)
	if outA2.Accepted != 0 || outA2.Duplicates != 1 {
		t.Fatalf("unexpected A2 resp: %+v", outA2)
	}

	// Device B with the exact same dedup_key must NOT collide with Device A.
	inB1 := env.doJSON(t, http.MethodPost, "/api/tokenpulse/ingest", devB.DeviceToken, protocol.IngestBatchRequest{Records: []protocol.UsageRecordDTO{rec}})
	var outB1 protocol.IngestBatchResponse
	_ = json.Unmarshal(inB1.Body.Bytes(), &outB1)
	if outB1.Accepted != 1 || outB1.Duplicates != 0 {
		t.Fatalf("expected Device B to accept same dedup_key independently, got %+v", outB1)
	}

	// Analytics with from > to must return 400 Bad Request.
	badRange := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?from=2026-12-10&to=2026-12-01", aliceTok, nil)
	if badRange.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for from > to, got %d (%s)", badRange.Code, badRange.Body.String())
	}
}

func TestAnalyticsMergedModelDisplayAndFiltering(t *testing.T) {
	env := newTestEnv(t)
	user, tok := env.createUser(t, "merge-models@example.com", "member", "team-m", false)

	createResp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", tok, protocol.CreateDeviceRequest{Name: "merge-dev"})
	if createResp.Code != http.StatusCreated {
		t.Fatalf("create device status=%d body=%s", createResp.Code, createResp.Body.String())
	}
	var dev protocol.CreateDeviceResponse
	if err := json.Unmarshal(createResp.Body.Bytes(), &dev); err != nil {
		t.Fatalf("decode device: %v", err)
	}

	if _, err := env.pricingSvc.UpsertManualPrice(protocol.UpdateModelPriceRequest{
		Model:              "deepseek-v4.1-flash",
		InputCostPerToken:  0.000001,
		OutputCostPerToken: 0.000004,
	}); err != nil {
		t.Fatalf("UpsertManualPrice: %v", err)
	}

	col, err := env.app.FindCollectionByNameOrId("usage_records")
	if err != nil {
		t.Fatalf("find usage_records: %v", err)
	}
	now := time.Now().UTC()
	insertRec := func(dedup, tool, model string, inTok, outTok int64, cost float64) {
		r := core.NewRecord(col)
		r.Set("dedup_key", dedup)
		r.Set("device", dev.DeviceID)
		r.Set("owner", user.Id)
		r.Set("tool", tool)
		r.Set("model", model)
		r.Set("input_tokens", inTok)
		r.Set("output_tokens", outTok)
		r.Set("cache_read_tokens", 0)
		r.Set("cache_write_tokens", 0)
		r.Set("cost_usd", cost)
		r.Set("recorded_at", now.Add(-10*time.Minute))
		if err := env.app.Save(r); err != nil {
			t.Fatalf("save usage_record %s: %v", dedup, err)
		}
	}

	// Thinking & tier variants -> gemini-4-hydrogen
	insertRec("m1", protocol.ToolAntigravity, "gemini-4-hydrogen-high", 1000, 200, 0.10)
	insertRec("m2", protocol.ToolAntigravity, "gemini-4-hydrogen-medium", 500, 100, 0.05)
	insertRec("m3", protocol.ToolAntigravity, "gemini-4-hydrogen-tiered-high", 300, 100, 0.03)
	// Provider prefix -> deepseek-v4-pro
	insertRec("m4", protocol.ToolOpenCode, "deepseek-v4-pro", 400, 100, 0.04)
	insertRec("m5", protocol.ToolPi, "deepseek/deepseek-v4-pro", 600, 200, 0.06)
	// Free variant (cost=0 to verify fallback applies before merging) -> deepseek-v4.1-flash
	insertRec("m6", protocol.ToolPi, "deepseek-v4.1-flash", 1000, 500, 0.02)
	insertRec("m7", protocol.ToolOpenCode, "deepseek-v4.1-flash-free", 2000, 500, 0)
	// Date & latest -> claude-sonnet-4
	insertRec("m8", protocol.ToolClaudeCode, "claude-sonnet-4-20250514", 800, 200, 0.08)
	insertRec("m9", protocol.ToolClaudeCode, "claude-sonnet-4-latest", 200, 50, 0.02)
	// Preview must NOT merge into base
	insertRec("m10", protocol.ToolGeminiCLI, "gemini-2.5-pro-preview", 450, 50, 0.07)

	resp := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=30d", tok, nil)
	if resp.Code != http.StatusOK {
		t.Fatalf("analytics status=%d body=%s", resp.Code, resp.Body.String())
	}
	var an protocol.AnalyticsResponse
	if err := json.Unmarshal(resp.Body.Bytes(), &an); err != nil {
		t.Fatalf("decode analytics: %v", err)
	}

	wantFilterModels := []string{
		"claude-sonnet-4",
		"deepseek-v4-pro",
		"deepseek-v4.1-flash",
		"gemini-2.5-pro-preview",
		"gemini-4-hydrogen",
	}
	if len(an.Filters.Models) != len(wantFilterModels) {
		t.Fatalf("Filters.Models = %v, want %v", an.Filters.Models, wantFilterModels)
	}
	for i, want := range wantFilterModels {
		if an.Filters.Models[i] != want {
			t.Fatalf("Filters.Models[%d] = %q, want %q (all=%v)", i, an.Filters.Models[i], want, an.Filters.Models)
		}
	}

	byModelMap := make(map[string]protocol.BreakdownItem, len(an.ByModel))
	var sumModelTokens int64
	var sumModelCost float64
	for _, item := range an.ByModel {
		byModelMap[item.Key] = item
		sumModelTokens += item.TotalTokens
		sumModelCost += item.CostUSD
		if item.Label != item.Key {
			t.Fatalf("expected Label == Key (%q), got %q", item.Key, item.Label)
		}
	}
	if len(byModelMap) != len(wantFilterModels) {
		t.Fatalf("ByModel len = %d, want %d: %+v", len(byModelMap), len(wantFilterModels), an.ByModel)
	}
	if sumModelTokens != an.KPI.TotalTokens || math.Abs(sumModelCost-an.KPI.TotalCostUSD) > 1e-9 {
		t.Fatalf("ByModel sums (tokens=%d cost=%v) != KPI (tokens=%d cost=%v)",
			sumModelTokens, sumModelCost, an.KPI.TotalTokens, an.KPI.TotalCostUSD)
	}

	// Verify gemini-4-hydrogen merged totals.
	h := byModelMap["gemini-4-hydrogen"]
	if h.TotalTokens != 2200 || h.RecordCount != 3 || math.Abs(h.CostUSD-0.18) > 1e-9 {
		t.Fatalf("gemini-4-hydrogen breakdown mismatch: %+v", h)
	}

	// Verify deepseek-v4.1-flash includes zero-cost fallback for the -free variant:
	// tokens: (1000+500) + (2000+500) = 4000;
	// explicit 0.02 + fallback(2000*1e-6 + 500*4e-6 = 0.004) = 0.024.
	dsFreeFallback := env.pricingSvc.CalculateCost("deepseek-v4.1-flash-free", 2000, 500, 0, 0)
	f := byModelMap["deepseek-v4.1-flash"]
	if f.InputTokens != 3000 || f.OutputTokens != 1000 || f.TotalTokens != 4000 || f.RecordCount != 2 || math.Abs(f.CostUSD-(0.02+dsFreeFallback)) > 1e-9 {
		t.Fatalf("deepseek-v4.1-flash breakdown mismatch: got %+v, want input=3000 output=1000 tokens=4000 records=2 cost=%v", f, 0.02+dsFreeFallback)
	}

	// Filtering by canonical name returns all 3 hydrogen variants across KPI, ByModel, Timeseries, Heatmap, ByDevice.
	respCanon := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=30d&model=gemini-4-hydrogen", tok, nil)
	if respCanon.Code != http.StatusOK {
		t.Fatalf("canonical filter status=%d", respCanon.Code)
	}
	var anCanon protocol.AnalyticsResponse
	_ = json.Unmarshal(respCanon.Body.Bytes(), &anCanon)
	if anCanon.KPI.RecordCount != 3 || anCanon.KPI.TotalTokens != 2200 || len(anCanon.ByModel) != 1 || anCanon.ByModel[0].Key != "gemini-4-hydrogen" {
		t.Fatalf("canonical model filter mismatch: KPI=%+v ByModel=%+v", anCanon.KPI, anCanon.ByModel)
	}
	if len(anCanon.Timeseries) == 0 || anCanon.Timeseries[0].TotalTokens != 2200 || len(anCanon.Heatmap) == 0 || anCanon.Heatmap[0].TotalTokens != 2200 || len(anCanon.ByDevice) != 1 || anCanon.ByDevice[0].TotalTokens != 2200 {
		t.Fatalf("canonical filter dimensions mismatch: ts=%+v hm=%+v dev=%+v", anCanon.Timeseries, anCanon.Heatmap, anCanon.ByDevice)
	}

	// Filtering by raw variant name resolves to canonical group (backward-compatible URLs).
	respRaw := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=30d&model=deepseek/deepseek-v4-pro", tok, nil)
	if respRaw.Code != http.StatusOK {
		t.Fatalf("raw variant filter status=%d", respRaw.Code)
	}
	var anRaw protocol.AnalyticsResponse
	_ = json.Unmarshal(respRaw.Body.Bytes(), &anRaw)
	if anRaw.KPI.RecordCount != 2 || anRaw.KPI.TotalTokens != 1300 || len(anRaw.ByModel) != 1 || anRaw.ByModel[0].Key != "deepseek-v4-pro" {
		t.Fatalf("raw variant filter mismatch: KPI=%+v ByModel=%+v", anRaw.KPI, anRaw.ByModel)
	}

	// Filtering by nonexistent model returns 0 records while preserving Filters.Models.
	respNone := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=30d&model=nonexistent-model", tok, nil)
	if respNone.Code != http.StatusOK {
		t.Fatalf("nonexistent filter status=%d", respNone.Code)
	}
	var anNone protocol.AnalyticsResponse
	_ = json.Unmarshal(respNone.Body.Bytes(), &anNone)
	if anNone.KPI.RecordCount != 0 || anNone.KPI.TotalTokens != 0 || len(anNone.ByModel) != 0 || len(anNone.Filters.Models) != len(wantFilterModels) {
		t.Fatalf("nonexistent filter mismatch: KPI=%+v ByModel=%+v Filters=%+v", anNone.KPI, anNone.ByModel, anNone.Filters)
	}
}

func TestSecurityHardeningQuotasPartialUpdateAndRateLimit(t *testing.T) {
	env := newTestEnv(t)

	_, adminTok := env.createUser(t, "admin@example.com", "admin", "", false)
	_, memberTok := env.createUser(t, "member@example.com", "member", "", false)

	createDev := func(tok, name string) protocol.CreateDeviceResponse {
		t.Helper()
		rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", tok, protocol.CreateDeviceRequest{Name: name})
		if rec.Code != http.StatusCreated {
			t.Fatalf("create device %s status=%d body=%s", name, rec.Code, rec.Body.String())
		}
		var out protocol.CreateDeviceResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out
	}

	// 1. Per-user device quota enforced for non-admins.
	t.Setenv("TOKENPULSE_MAX_DEVICES_PER_USER", "1")
	dev1 := createDev(memberTok, "m-dev-1")
	if rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", memberTok, protocol.CreateDeviceRequest{Name: "m-dev-2"}); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when non-admin exceeds device quota, got %d body=%s", rec.Code, rec.Body.String())
	}
	// Admin is not blocked by non-admin quota.
	_ = createDev(adminTok, "a-dev-1")
	_ = createDev(adminTok, "a-dev-2")

	// 2. Targeted PATCH /devices/{id} preserves concurrent heartbeat fields.
	hbRec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", dev1.DeviceToken, protocol.HeartbeatRequest{
		DeviceID:     dev1.DeviceID,
		OS:           "linux",
		Arch:         "amd64",
		AgentVersion: "0.3.3",
		Timestamp:    time.Now().UTC(),
	})
	if hbRec.Code != http.StatusOK {
		t.Fatalf("heartbeat status=%d", hbRec.Code)
	}
	newName := "m-dev-1-renamed"
	patchRec := env.doJSON(t, http.MethodPatch, "/api/tokenpulse/devices/"+dev1.DeviceID, memberTok, protocol.UpdateDeviceRequest{
		Name: &newName,
	})
	if patchRec.Code != http.StatusOK {
		t.Fatalf("patch device status=%d body=%s", patchRec.Code, patchRec.Body.String())
	}
	var patched protocol.DeviceDTO
	_ = json.Unmarshal(patchRec.Body.Bytes(), &patched)
	if patched.Name != newName || patched.AgentVersion != "0.3.3" || patched.OS != "linux" || patched.LastSeen == nil {
		t.Fatalf("expected targeted PATCH to preserve heartbeat fields, got %+v", patched)
	}

	// 3. Pricing update rejects overly long model names.
	tooLongModel := strings.Repeat("m", protocol.MaxModelLen+1)
	if rec := env.doJSON(t, http.MethodPut, "/api/tokenpulse/pricing", adminTok, protocol.UpdateModelPriceRequest{
		Model:              tooLongModel,
		InputCostPerToken:  0.001,
		OutputCostPerToken: 0.002,
	}); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for overly long model name, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 4. Guest public_readonly analytics endpoint enforces rate limiting with 429 + Retry-After.
	t.Setenv("TOKENPULSE_PUBLIC_READONLY", "true")
	got429 := false
	for i := 0; i < 30; i++ {
		rec := env.doJSON(t, http.MethodGet, "/api/tokenpulse/updates", "", nil)
		if rec.Code == http.StatusTooManyRequests {
			if rec.Header().Get("Retry-After") == "" {
				t.Fatalf("expected Retry-After header on 429 response")
			}
			got429 = true
			break
		}
		if rec.Code != http.StatusOK {
			t.Fatalf("unexpected status %d before rate limit", rec.Code)
		}
	}
	if !got429 {
		t.Fatalf("expected guest endpoint to enforce 429 rate limit after exceeding burst")
	}
}

func TestArchivedUsageSurvivesReplayAndRepricing(test *testing.T) {
	env := newTestEnv(test)
	_, token := env.createUser(test, "history@example.invalid", "member", "", false)
	_, other := env.createUser(test, "other@example.invalid", "member", "", false)
	create := func(owner string) protocol.CreateDeviceResponse {
		test.Helper()
		response := env.doJSON(test, http.MethodPost, "/api/tokenpulse/devices", owner, protocol.CreateDeviceRequest{Name: "fixture"})
		var device protocol.CreateDeviceResponse
		if response.Code != http.StatusCreated || json.Unmarshal(response.Body.Bytes(), &device) != nil {
			test.Fatalf("create device: %d", response.Code)
		}
		return device
	}
	device, otherDevice := create(token), create(other)
	ingest := func(target protocol.CreateDeviceResponse, accepted, duplicates int, records ...protocol.UsageRecordDTO) {
		test.Helper()
		response := env.doJSON(test, http.MethodPost, "/api/tokenpulse/ingest", target.DeviceToken, protocol.IngestBatchRequest{Records: records})
		var ack protocol.IngestBatchResponse
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &ack) != nil || ack.Accepted != accepted || ack.Duplicates != duplicates || ack.Rejected != 0 {
			test.Fatalf("ingest: HTTP %d, %+v", response.Code, ack)
		}
	}
	read := func(path string) protocol.AnalyticsResponse {
		test.Helper()
		response := env.doJSON(test, http.MethodGet, "/api/tokenpulse/analytics"+path, token, nil)
		var data protocol.AnalyticsResponse
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &data) != nil {
			test.Fatalf("analytics %s: %d %s", path, response.Code, response.Body.String())
		}
		return data
	}
	now := time.Now().UTC()
	oldTime := now.AddDate(0, 0, -45).Truncate(24 * time.Hour).Add(18*time.Hour + 5*time.Minute)
	old := protocol.UsageRecordDTO{DedupKey: "old", Tool: "archived", Model: "gpt-4o", InputTokens: 100, RecordedAt: oldTime}
	second := old
	second.DedupKey, second.InputTokens = "second", 50
	recent := protocol.UsageRecordDTO{DedupKey: "recent", Tool: "current", Model: old.Model, InputTokens: 40, RecordedAt: now}
	archiveOnly := protocol.UsageRecordDTO{DedupKey: "separate", Tool: "archived", Model: "fixture-old", OutputTokens: 10, RecordedAt: oldTime}
	ingest(device, 4, 1, old, second, recent, archiveOnly, old)
	if count, err := migrations.PruneExpiredUsageRecords(test.Context(), env.app, 30); err != nil || count != 3 {
		test.Fatalf("prune: deleted=%d, err=%v", count, err)
	}
	if err := migrations.EnsureSchema(env.app); err != nil {
		test.Fatal(err)
	}
	ingest(device, 0, 2, old, recent)
	ingest(otherDevice, 1, 0, old)
	before := read("?range=all&tz_offset=480")
	if before.KPI.TotalTokens != 200 || before.KPI.RecordCount != 4 || len(before.Heatmap) != 2 || before.Heatmap[0].TotalTokens != 160 {
		test.Fatalf("archive after replay: %+v, %+v", before.KPI, before.Heatmap)
	}
	if coverage := before.PricingCoverage; coverage == nil || coverage.ArchivedTokens != 160 || coverage.EstimatedTokens != 40 || coverage.CoverageRate == nil || *coverage.CoverageRate != 1 {
		test.Fatalf("coverage must exclude archived tokens: %+v", coverage)
	}
	if before.Detail == nil || !before.Detail.Archived || before.Detail.UnidentifiedSessionTokens != 40 || len(before.ByProject) != 1 || before.ByProject[0].Key != "unknown" || before.ByProject[0].TotalTokens != 40 {
		test.Fatalf("only retained records can be unidentified: %+v %+v", before.Detail, before.ByProject)
	}
	archived := read("?range=all&tool=archived")
	if archived.Detail == nil || !archived.Detail.Archived || archived.Detail.FirstAt != "" || len(archived.ByProject) != 0 || archived.PricingCoverage == nil || archived.PricingCoverage.ArchivedTokens != 160 || archived.PricingCoverage.CoverageRate != nil {
		test.Fatalf("archived-only usage has no detail or coverage denominator: %+v %+v", archived.Detail, archived.PricingCoverage)
	}
	unknown := read("?range=all&tool=archived&project=unknown")
	if unknown.Detail == nil || !unknown.Detail.Archived || unknown.KPI.RecordCount != 0 || len(unknown.Heatmap) != 0 || unknown.PricingCoverage == nil || unknown.PricingCoverage.ArchivedTokens != 0 || unknown.PricingCoverage.CoverageRate != nil {
		test.Fatalf("archives cannot be attributed to an unknown project: %+v", unknown)
	}
	const csvPath = "/api/tokenpulse/analytics/export?format=csv&range=all&project=unknown"
	unavailable := env.doJSON(test, http.MethodGet, csvPath+"&tool=archived", token, nil)
	lines := strings.Split(strings.TrimSpace(unavailable.Body.String()), "\n")
	if unavailable.Code != http.StatusOK || len(lines) != 2 || !strings.Contains(lines[0], "section,key,") || !strings.HasPrefix(lines[1], "detail,unavailable,") {
		test.Fatalf("archive-only project CSV should not report zero usage: %s", unavailable.Body.String())
	}
	partial := env.doJSON(test, http.MethodGet, csvPath, token, nil)
	if partial.Code != http.StatusOK || !strings.Contains(partial.Body.String(), "detail,partial,") || !strings.Contains(partial.Body.String(), "kpi,total,40,0,0,0,40,") {
		test.Fatalf("partial project CSV must label retained totals: %s", partial.Body.String())
	}
	nextDate := oldTime.AddDate(0, 0, 1).Format(time.DateOnly)
	compared := read("?range=custom&from=" + nextDate + "&to=" + nextDate + "&compare=previous&project=unknown")
	if compared.Detail == nil || compared.Detail.Archived || !compared.Detail.PreviousArchived || compared.Previous == nil || compared.Previous.Available {
		test.Fatalf("archived baseline is not zero project usage: %+v %+v", compared.Detail, compared.Previous)
	}
	if _, err := env.pricingSvc.UpsertManualPrice(protocol.UpdateModelPriceRequest{Model: old.Model, InputCostPerToken: 0.00001}); err != nil {
		test.Fatal(err)
	}
	for _, path := range []string{"?range=all&tz_offset=480", "/export?format=json&range=all&tz_offset=480&device=" + device.DeviceID} {
		data := read(path)
		if data.KPI.TotalTokens != 200 || data.KPI.RecordCount != 4 || math.Abs(data.KPI.TotalCostUSD-(before.Heatmap[0].CostUSD+0.0004)) > 1e-10 {
			test.Fatalf("all-time KPI: %+v", data.KPI)
		}
		if len(data.ByDevice) != 1 || data.ByDevice[0].TotalTokens != 200 || len(data.ByModel) != 2 || data.ByModel[0].RecordCount != 3 || data.ByModel[0].TotalTokens != 190 || len(data.ByTool) != 2 || data.ByTool[0].TotalTokens != 160 {
			test.Fatalf("all-time breakdown: %+v %+v %+v", data.ByDevice, data.ByModel, data.ByTool)
		}
		oldDay := oldTime.Add(8 * time.Hour).Format(time.DateOnly)
		if len(data.Timeseries) != 2 || data.Timeseries[0].Timestamp != oldDay || data.Timeseries[0].TotalTokens != 160 || len(data.Heatmap) != 2 || data.Heatmap[0] != before.Heatmap[0] || data.Heatmap[0].Date != oldDay {
			test.Fatalf("historical buckets: %+v %+v", data.Timeseries, data.Heatmap)
		}
		if !slices.Contains(data.Filters.Tools, "archived") || !slices.Contains(data.Filters.Models, archiveOnly.Model) {
			test.Fatalf("missing archive filters: %+v", data.Filters)
		}
	}
	if data := read("?range=all&model=fixture-old"); data.KPI.TotalTokens != 10 || data.KPI.RecordCount != 1 {
		test.Fatalf("archive-only model: %+v", data.KPI)
	}
	archivedCSV := env.doJSON(test, http.MethodGet, "/api/tokenpulse/analytics/export?format=csv&range=all&model=fixture-old", token, nil)
	if archivedCSV.Code != http.StatusOK || !strings.Contains(archivedCSV.Body.String(), "kpi,total,0,10,0,0,10,,1") || !strings.Contains(archivedCSV.Body.String(), "model,fixture-old,0,10,0,0,10,,1") {
		test.Fatalf("zero archived cost has no known price source: %s", archivedCSV.Body.String())
	}
	if data := read("?range=24h"); data.KPI.TotalTokens != 40 || data.KPI.RecordCount != 1 {
		test.Fatalf("short window: %+v", data.KPI)
	}
	late := old
	late.DedupKey = "late"
	late.RecordedAt = oldTime.Add(50 * time.Minute)
	ingest(device, 1, 1, late, old)
	env.expectProfileStats(test, token, "Asia/Kolkata", "300", 3, 1, 2)
	env.expectProfileStats(test, token, "UTC", "300", 2, 1, 1)
	if data := read("?range=all&tool=archived"); data.KPI.TotalTokens != 260 || data.KPI.RecordCount != 4 {
		test.Fatalf("first late arrival: %+v", data.KPI)
	}
	local := read("?range=all&tool=archived&tz_offset=330")
	priorDay, nextDay := oldTime.Format(time.DateOnly), oldTime.AddDate(0, 0, 1).Format(time.DateOnly)
	if len(local.Timeseries) != 2 || local.Timeseries[0].Timestamp != priorDay || local.Timeseries[0].TotalTokens != 160 || local.Timeseries[1].Timestamp != nextDay || local.Timeseries[1].TotalTokens != 100 {
		test.Fatalf("retained and archived usage across local midnight: %+v", local.Timeseries)
	}
	if len(local.Heatmap) != 2 || local.Heatmap[0].Date != priorDay || local.Heatmap[0].RecordCount != 3 || local.Heatmap[1].Date != nextDay || local.Heatmap[1].RecordCount != 1 || math.Abs(local.Heatmap[1].CostUSD-0.001) > 1e-10 {
		test.Fatalf("heatmap across local midnight: %+v", local.Heatmap)
	}
	first := recent
	first.DedupKey = "first-retained"
	first.RecordedAt = now.Truncate(time.Hour).Add(-2*time.Hour + 50*time.Minute)
	ingest(device, 1, 0, first)
	actual := read("?range=all&tool=current").KPI.BurnRateTokensPerHour
	expected := 80 / time.Since(first.RecordedAt).Hours()
	if math.Abs(actual-expected) > 0.1 {
		test.Fatalf("retained first timestamp rounded despite filter: got %v tokens/hour, want %v", actual, expected)
	}
	if response := env.doJSON(test, http.MethodDelete, "/api/tokenpulse/devices/"+device.DeviceID, token, nil); response.Code != http.StatusNoContent {
		test.Fatalf("delete device: %d", response.Code)
	}
	var remaining int
	if err := env.app.DB().NewQuery("SELECT COUNT(*) FROM usage_archived_keys").Row(&remaining); err != nil || remaining != 0 {
		test.Fatalf("archived keys after deleting device: %d, %v", remaining, err)
	}
}

func TestAnalyticsMixedPricingExports(test *testing.T) {
	env := newTestEnv(test)
	_, token := env.createUser(test, "coverage@example.invalid", "member", "", false)
	start := time.Date(2024, 5, 11, 10, 0, 0, 0, time.UTC)
	zero := 0.0
	env.addDeviceUsage(test, token, protocol.UsageRecordDTO{Tool: "unknown-price", Model: "fixture-unpriced", InputTokens: 10, RecordedAt: start})
	env.addDeviceUsage(test, token, protocol.UsageRecordDTO{Tool: "reported", Model: "fixture-reported", InputTokens: 20, CostUSD: &zero, RecordedAt: start.Add(time.Hour)})
	env.addDeviceUsage(test, token, protocol.UsageRecordDTO{Tool: "estimated", Model: "gpt-4o", InputTokens: 1_000_000, RecordedAt: start.Add(2 * time.Hour)})
	const path = "/api/tokenpulse/analytics/export?range=custom&from=2024-05-11&to=2024-05-11&tz=UTC&format="
	response := env.doJSON(test, http.MethodGet, path+"json", token, nil)
	var data protocol.AnalyticsResponse
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &data) != nil || len(data.ByModel) != 3 || len(data.ByTool) != 3 || len(data.ByDevice) != 3 || len(data.Timeseries) != 3 {
		test.Fatalf("expected three distinct rows per dimension: %s", response.Body.String())
	}
	export := env.doJSON(test, http.MethodGet, path+"csv", token, nil)
	rows, err := csv.NewReader(export.Body).ReadAll()
	if export.Code != http.StatusOK || err != nil || len(rows) == 0 || len(rows[0]) != 9 {
		test.Fatalf("CSV export: HTTP %d, %v", export.Code, err)
	}
	amounts := make(map[string]string)
	for _, row := range rows {
		amounts[row[0]+":"+row[6]] = row[7]
	}
	check := func(section string, tokens int64, cost float64, unavailable bool) {
		test.Helper()
		key := section + ":" + strconv.FormatInt(tokens, 10)
		if unavailable != (tokens == 10) || (tokens == 1_000_000) != (cost > 0) {
			test.Errorf("%s JSON cost=%v unavailable=%t", key, cost, unavailable)
		}
		want := strconv.FormatFloat(cost, 'f', 6, 64)
		if tokens == 10 {
			want = ""
		}
		if amount, found := amounts[key]; !found || amount != want {
			test.Errorf("%s CSV amount=%q found=%t, want %q", key, amount, found, want)
		}
	}
	for index, model := range data.ByModel {
		tool, device, point := data.ByTool[index], data.ByDevice[index], data.Timeseries[index]
		check("model", model.TotalTokens, model.CostUSD, model.CostUnavailable)
		check("tool", tool.TotalTokens, tool.CostUSD, tool.CostUnavailable)
		check("device", device.TotalTokens, device.CostUSD, device.CostUnavailable)
		check("timeseries", point.TotalTokens, point.CostUSD, point.CostUnavailable)
	}

	// Guest CSV export (PricingCoverage == nil) must leave kpi,total cost blank for unpriced-only
	// models, while keeping 0.000000 for explicitly reported zero-cost models.
	test.Setenv("TOKENPULSE_PUBLIC_READONLY", "true")
	unpricedGuest := env.doJSON(test, http.MethodGet, "/api/tokenpulse/analytics/export?format=csv&range=all&model=fixture-unpriced", "", nil)
	if unpricedGuest.Code != http.StatusOK || !strings.Contains(unpricedGuest.Body.String(), "kpi,total,10,0,0,0,10,,1") {
		test.Fatalf("expected blank kpi total cost for unpriced guest CSV: HTTP %d\n%s", unpricedGuest.Code, unpricedGuest.Body.String())
	}
	zeroGuest := env.doJSON(test, http.MethodGet, "/api/tokenpulse/analytics/export?format=csv&range=all&model=fixture-reported", "", nil)
	if zeroGuest.Code != http.StatusOK || !strings.Contains(zeroGuest.Body.String(), "kpi,total,20,0,0,0,20,0.000000,1") {
		test.Fatalf("expected 0.000000 kpi total cost for reported-zero guest CSV: HTTP %d\n%s", zeroGuest.Code, zeroGuest.Body.String())
	}
}

func TestAnalyticsUsageDetails(test *testing.T) {
	test.Setenv("TOKENPULSE_PUBLIC_READONLY", "true")
	env := newTestEnv(test)
	_, token := env.createUser(test, "viewer@example.invalid", "member", "fixture", true)
	_, peer := env.createUser(test, "peer@example.invalid", "member", "fixture", true)
	_, private := env.createUser(test, "private@example.invalid", "member", "fixture", false)
	first := protocol.HashOneWay("fixture-alpha")
	second := protocol.HashOneWay("fixture-beta")
	session := protocol.HashOneWay("fixture-session")
	start := time.Date(2024, 5, 11, 11, 10, 0, 123_000_000, time.UTC)
	previous := start.Add(-24 * time.Hour)
	end := start.Add(time.Hour)
	zero := 0.0
	device := env.addDeviceUsage(test, token,
		protocol.UsageRecordDTO{ProjectHash: first, SessionHash: session, Tool: "codex", Model: "gpt-4o", InputTokens: 10, OutputTokens: 20, RecordedAt: start},
		protocol.UsageRecordDTO{ProjectHash: first, SessionHash: session, Tool: "codex", Model: "gpt-4o", CacheReadTokens: 30, CostUSD: &zero, RecordedAt: end},
		protocol.UsageRecordDTO{ProjectHash: first, SessionHash: session, Tool: "other", CacheWriteTokens: 10, RecordedAt: start},
		protocol.UsageRecordDTO{Tool: "codex", InputTokens: 12, RecordedAt: start},
		protocol.UsageRecordDTO{Tool: "codex", InputTokens: 8, RecordedAt: start},
		protocol.UsageRecordDTO{ProjectHash: first, SessionHash: session, Tool: "codex", InputTokens: 7, RecordedAt: previous},
		protocol.UsageRecordDTO{ProjectHash: second, SessionHash: session, Tool: "codex", InputTokens: 500, RecordedAt: previous},
	)
	if _, err := env.app.DB().NewQuery(`UPDATE usage_records SET project_hash='fake-project-key', session_hash='fake-session-key' WHERE input_tokens=8`).Execute(); err != nil {
		test.Fatal(err)
	}
	env.addDeviceUsage(test, peer, protocol.UsageRecordDTO{ProjectHash: second, SessionHash: session, Tool: "codex", Model: "gpt-4o", InputTokens: 10, RecordedAt: start})
	hidden := env.addDeviceUsage(test, private, protocol.UsageRecordDTO{ProjectHash: first, SessionHash: session, Tool: "codex", InputTokens: 500, RecordedAt: start})
	const endpoint = "/api/tokenpulse/analytics"
	const window = "?range=custom&from=2024-05-11&to=2024-05-11&tz=UTC&compare=previous"
	read := func(path string) protocol.AnalyticsResponse {
		test.Helper()
		response := env.doJSON(test, http.MethodGet, endpoint+path, token, nil)
		if strings.Contains(response.Body.String(), "fake-project-key") || strings.Contains(response.Body.String(), "fake-session-key") {
			test.Fatalf("invalid legacy identifiers exposed in %s", path)
		}
		var data protocol.AnalyticsResponse
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &data) != nil {
			test.Fatalf("analytics %s: HTTP %d %s", path, response.Code, response.Body.String())
		}
		return data
	}
	data := read(window)
	if data.KPI.TotalTokens != 100 || len(data.ByProject) != 3 || data.ByProject[0].Key != first || data.ByProject[0].TotalTokens != 70 || len(data.BySession) != 3 {
		test.Fatalf("team rankings: %+v %+v", data.ByProject, data.BySession)
	}
	if detail := data.Detail; detail == nil || detail.Archived || detail.FirstAt != start.Format("2006-01-02T15:04:05.000Z") || detail.LastAt != end.Format("2006-01-02T15:04:05.000Z") || detail.UnidentifiedSessionTokens != 20 {
		test.Fatalf("detail window: %+v", detail)
	}
	if top := data.BySession[0]; top.Key != session || top.DeviceID != device.DeviceID || top.Tool != "codex" || top.TotalTokens != 60 || top.RecordCount != 2 || top.FirstAt != data.Detail.FirstAt || top.LastAt != data.Detail.LastAt {
		test.Fatalf("session identity and timeline: %+v", top)
	}
	coverage := data.PricingCoverage
	if coverage == nil || coverage.ReportedTokens != 30 || coverage.EstimatedTokens != 40 || coverage.UnpricedTokens != 30 || coverage.CoverageRate == nil || *coverage.CoverageRate != 0.7 ||
		!slices.Equal(coverage.UnpricedModels, []protocol.UnpricedModel{{Model: "fixture-model", TotalTokens: 30}}) {
		test.Fatalf("token-weighted coverage including reported zero and cached tokens: %+v", coverage)
	}
	if merged := read(window + "&project=" + first + "," + second); merged.KPI.TotalTokens != 80 || len(merged.ByProject) != 2 || merged.Detail == nil || merged.Detail.UnidentifiedSessionTokens != 0 {
		test.Fatalf("merged project filter: %+v", merged)
	}
	if missing := read(window + "&project=unknown"); missing.KPI.TotalTokens != 20 || len(missing.BySession) != 0 || missing.PricingCoverage == nil || missing.PricingCoverage.CoverageRate == nil || *missing.PricingCoverage.CoverageRate != 0 {
		test.Fatalf("unknown project with no pricing: %+v", missing)
	}
	if exported := read("/export" + window + "&project=unknown&format=json"); len(exported.ByProject) != 1 || exported.ByProject[0].Key != "unknown" || exported.ByProject[0].TotalTokens != 20 || len(exported.BySession) != 0 {
		test.Fatalf("unidentified export: %+v %+v", exported.ByProject, exported.BySession)
	}
	unpriced := env.doJSON(test, http.MethodGet, endpoint+"/export"+window+"&project=unknown&format=csv", token, nil)
	if unpriced.Code != http.StatusOK || !strings.Contains(unpriced.Body.String(), "pricing,unpriced,,,,,20,,") || !strings.Contains(unpriced.Body.String(), "kpi,total,20,0,0,0,20,,2") {
		test.Fatalf("fully unpriced CSV should leave the amount blank: %s", unpriced.Body.String())
	}
	filter := "&session=" + session + "&tool=codex&device=" + device.DeviceID
	if selected := read(window + filter); selected.KPI.TotalTokens != 60 || len(selected.BySession) != 1 || len(selected.Timeseries) != 2 || selected.Timeseries[1].TotalTokens != 30 {
		test.Fatalf("session filter must include device and tool: %+v", selected)
	}
	query := window + filter + "&project=" + first
	selected := read(query)
	if selected.Previous == nil || selected.Previous.KPI.TotalTokens != 7 || selected.KPI.TotalTokens != 60 || selected.PricingCoverage == nil || selected.PricingCoverage.UnpricedTokens != 0 ||
		selected.KPI.TotalCostUSD != env.pricingSvc.CalculateCost("gpt-4o", 10, 20, 0, 0) {
		test.Fatalf("combined filters or reported zero ignored: %+v", selected)
	}
	if baseline := selected.Previous.PricingCoverage; baseline == nil || baseline.UnpricedTokens != 7 || baseline.CoverageRate == nil || *baseline.CoverageRate != 0 {
		test.Fatalf("previous coverage must use the same filters and prior window: %+v", baseline)
	}
	if exported := read("/export" + query + "&format=json"); exported.Previous != nil || exported.KPI != selected.KPI || !slices.Equal(exported.Timeseries, selected.Timeseries) {
		test.Fatalf("filtered JSON export: %+v", exported)
	}
	csv := env.doJSON(test, http.MethodGet, endpoint+"/export"+query+"&format=csv", token, nil)
	if csv.Code != http.StatusOK || !strings.Contains(csv.Body.String(), "kpi,total,10,20,30,0,60,") {
		test.Fatalf("filtered CSV export: HTTP %d %s", csv.Code, csv.Body.String())
	}
	if denied := read(window + "&session=" + session + "&tool=codex&device=" + hidden.DeviceID); denied.KPI.RecordCount != 0 || len(denied.BySession) != 0 || len(denied.ByProject) != 0 {
		test.Fatalf("private usage visible after drill-down: %+v", denied)
	}
	for _, path := range []string{endpoint + "?range=all", endpoint + "/export?range=all&format=json"} {
		guest := env.doJSON(test, http.MethodGet, path, "", nil)
		if guest.Code != http.StatusOK {
			test.Fatalf("public analytics: HTTP %d", guest.Code)
		}
		for _, excluded := range []string{first, second, session, `"by_project"`, `"by_session"`, `"detail"`, `"pricing_coverage"`} {
			if strings.Contains(guest.Body.String(), excluded) {
				test.Errorf("public response contains %q", excluded)
			}
		}
		for _, suffix := range []string{"&project=" + first, filter} {
			if response := env.doJSON(test, http.MethodGet, path+suffix, "", nil); response.Code != http.StatusUnauthorized {
				test.Errorf("guest filter %s: HTTP %d", suffix, response.Code)
			}
		}
	}
	for _, invalid := range []string{"project=alias", "project=unknown," + first, "project=" + strings.Repeat(first+",", 32) + second, "session=" + session, "session=invalid&tool=codex&device=" + device.DeviceID} {
		if response := env.doJSON(test, http.MethodGet, endpoint+"?"+invalid, token, nil); response.Code != http.StatusBadRequest {
			test.Errorf("invalid filter %s: HTTP %d", invalid, response.Code)
		}
	}
	if _, err := env.pricingSvc.UpsertManualPrice(protocol.UpdateModelPriceRequest{Model: "fixture-model"}); err != nil {
		test.Fatal(err)
	}
	if priced := read(window).PricingCoverage; priced == nil || priced.ReportedTokens != 30 || priced.EstimatedTokens != 70 || len(priced.UnpricedModels) != 0 || priced.CoverageRate == nil || *priced.CoverageRate != 1 {
		test.Fatalf("a matched zero rate is not missing pricing: %+v", priced)
	}
}

func TestAnalyticsUsageDetailLimits(test *testing.T) {
	env := newTestEnv(test)
	_, token := env.createUser(test, "ranking@example.invalid", "member", "", false)
	stamp := time.Now().UTC().Add(-time.Minute)
	records := []protocol.UsageRecordDTO{{RecordedAt: stamp, InputTokens: 1}}
	for index := range 101 {
		records = append(records, protocol.UsageRecordDTO{
			ProjectHash: protocol.HashOneWay("project-" + strconv.Itoa(index)),
			SessionHash: protocol.HashOneWay("session-" + strconv.Itoa(index)),
			InputTokens: int64(index + 2), RecordedAt: stamp,
		})
	}
	env.addDeviceUsage(test, token, records...)
	response := env.doJSON(test, http.MethodGet, "/api/tokenpulse/analytics?range=all", token, nil)
	var data protocol.AnalyticsResponse
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &data) != nil || data.Detail == nil || !data.Detail.ProjectsTruncated || !data.Detail.SessionsTruncated {
		test.Fatalf("expected both truncation flags: HTTP %d %+v", response.Code, data.Detail)
	}
	if len(data.BySession) != 20 || data.BySession[19].TotalTokens != 83 || len(data.ByProject) != 101 || !slices.ContainsFunc(data.ByProject, func(item protocol.BreakdownItem) bool {
		return item.Key == "unknown" && item.TotalTokens == 1
	}) {
		test.Fatalf("expected the top 20 sessions and top 100 projects plus unknown, got %d and %d", len(data.BySession), len(data.ByProject))
	}
}

func TestAnalyticsPeriodWindows(test *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		test.Fatal(err)
	}
	at := func(month time.Month, day, hour int) time.Time {
		return time.Date(2024, month, day, hour, 0, 0, 0, berlin).UTC()
	}
	now := at(3, 31, 12)
	for _, window := range []struct {
		query                        string
		from, to, priorFrom, priorTo time.Time
		hourly                       bool
	}{
		{"range=today", at(3, 31, 0), now, at(3, 30, 0), at(3, 30, 12), true},
		{"range=yesterday", at(3, 30, 0), at(3, 31, 0), at(3, 29, 0), at(3, 30, 0), true},
		{"range=this_week", at(3, 25, 0), now, at(3, 18, 0), at(3, 24, 12), false},
		{"range=last_week", at(3, 18, 0), at(3, 25, 0), at(3, 11, 0), at(3, 18, 0), false},
		{"range=this_month", at(3, 1, 0), now, at(2, 1, 0), at(3, 1, 0), false},
		{"range=last_month", at(2, 1, 0), at(3, 1, 0), at(1, 1, 0), at(2, 1, 0), false},
		{"range=custom&from=2024-03-29&to=2024-03-31", at(3, 29, 0), now, at(3, 26, 0), at(3, 28, 12), false},
		{"range=24h", at(3, 30, 11), now, at(3, 29, 11), at(3, 30, 11), true},
		{"", at(3, 1, 11), now, at(1, 31, 11), at(3, 1, 11), false},
	} {
		query, err := url.ParseQuery(window.query)
		if err != nil {
			test.Fatal(err)
		}
		query.Set("tz", berlin.String())
		query.Set("compare", "previous")
		current, prior, err := resolveAnalyticsPeriods(query, now)
		if err != nil || prior == nil || !current.from.Equal(window.from) || !current.to.Equal(window.to) ||
			!prior.from.Equal(window.priorFrom) || !prior.to.Equal(window.priorTo) || current.hourly != window.hourly || prior.hourly != window.hourly {
			test.Errorf("%s: current=%+v prior=%+v err=%v, want %+v", query.Encode(), current, prior, err, window)
		}
	}
	all, prior, err := resolveAnalyticsPeriods(url.Values{"range": {"all"}}, now)
	if err != nil || prior != nil || !all.from.IsZero() || !all.to.Equal(now) || all.hourly {
		test.Errorf("all: current=%+v prior=%+v err=%v", all, prior, err)
	}
	for _, query := range []url.Values{
		{"range": {"all"}, "compare": {"previous"}},
		{"range": {"today"}, "compare": {"unknown"}},
		{"from": {"2024-03-01"}, "compare": {"previous"}},
		{"range": {"this_month"}, "from": {"2024-03-01"}},
		{"to": {"9999-12-31"}},
		{"range": {"today"}, "tz": {"+03:00"}},
	} {
		if _, _, err := resolveAnalyticsPeriods(query, now); err == nil {
			test.Errorf("accepted invalid parameters: %s", query.Encode())
		}
	}
}

func TestAnalyticsPeriodComparison(test *testing.T) {
	env := newTestEnv(test)
	_, token := env.createUser(test, "period@example.invalid", "member", "team", true)
	_, private := env.createUser(test, "private@example.invalid", "member", "team", false)
	create := func(owner string) string {
		test.Helper()
		response := env.doJSON(test, http.MethodPost, "/api/tokenpulse/devices", owner, protocol.CreateDeviceRequest{Name: "fixture"})
		var device protocol.CreateDeviceResponse
		if response.Code != http.StatusCreated || json.Unmarshal(response.Body.Bytes(), &device) != nil {
			test.Fatalf("create device: HTTP %d", response.Code)
		}
		return device.DeviceToken
	}
	ingest := func(device string, records ...protocol.UsageRecordDTO) {
		test.Helper()
		response := env.doJSON(test, http.MethodPost, "/api/tokenpulse/ingest", device, protocol.IngestBatchRequest{Records: records})
		var ack protocol.IngestBatchResponse
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &ack) != nil || ack.Accepted != len(records) {
			test.Fatalf("ingest: HTTP %d, %+v", response.Code, ack)
		}
	}
	read := func(path string) protocol.AnalyticsResponse {
		test.Helper()
		response := env.doJSON(test, http.MethodGet, "/api/tokenpulse/analytics"+path, token, nil)
		var data protocol.AnalyticsResponse
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &data) != nil {
			test.Fatalf("analytics %s: HTTP %d %s", path, response.Code, response.Body.String())
		}
		return data
	}
	record := func(key, tool string, at time.Time, tokens int64) protocol.UsageRecordDTO {
		return protocol.UsageRecordDTO{DedupKey: key, Tool: tool, Model: "fixture", RecordedAt: at, InputTokens: tokens}
	}
	device := create(token)
	prior := time.Date(2024, 11, 1, 18, 5, 0, 0, time.UTC)
	start := time.Date(2024, 11, 2, 4, 0, 0, 0, time.UTC)
	firstOneAM := time.Date(2024, 11, 3, 5, 0, 0, 0, time.UTC)
	ingest(device,
		record("prior", "codex", prior, 13), record("start", "codex", start, 2),
		record("edt", "codex", firstOneAM, 3), record("est", "codex", firstOneAM.Add(time.Hour), 4),
		record("exclusive-end", "codex", start.Add(49*time.Hour), 100),
		record("zero", "idle", prior, 0), record("new", "new", start, 7),
	)
	ingest(create(private), record("prior", "codex", prior, 500), record("start", "codex", start, 500), record("new", "new", prior, 500))
	ingest(device, record("odd-hour", "boundary", prior, 8))

	const query = "?range=custom&from=2024-11-02&to=2024-11-03&tz=America%2FNew_York&compare=previous&tool="
	data := read(query + "codex")
	if data.Period.TZ != "America/New_York" || data.Period.Bucket != "hour" || data.Period.From != "2024-11-02T04:00:00Z" || data.Period.To != "2024-11-04T05:00:00Z" {
		test.Fatalf("49-hour calendar window: %+v", data.Period)
	}
	if data.KPI.TotalTokens != 9 || data.KPI.RecordCount != 3 || len(data.Timeseries) != 3 || data.Timeseries[1].Timestamp == data.Timeseries[2].Timestamp {
		test.Fatalf("repeated hour must remain distinct: %+v %+v", data.KPI, data.Timeseries)
	}
	if prev := data.Previous; prev == nil || !prev.Available || prev.Period.From != "2024-10-31T04:00:00Z" || prev.Period.To != data.Period.From ||
		prev.KPI.TotalTokens != 13 || prev.KPI.RecordCount != 1 || len(prev.Timeseries) != 1 || prev.Timeseries[0].TotalTokens != 13 {
		test.Fatalf("filtered previous two calendar days: %+v", prev)
	}
	if prev := read(query + "idle").Previous; prev == nil || !prev.Available || prev.KPI.RecordCount != 1 || prev.KPI.TotalTokens != 0 {
		test.Fatalf("recorded zero: %+v", prev)
	}
	if prev := read(query + "new").Previous; prev == nil || prev.Available || prev.KPI.RecordCount != 0 {
		test.Fatalf("no visible records: %+v", prev)
	}
	exported := read("/export" + query + "codex&format=json")
	if exported.Previous != nil || exported.KPI.TotalTokens != 9 || !slices.Equal(exported.Timeseries, data.Timeseries) {
		test.Fatalf("JSON export must contain only current usage: %+v", exported)
	}
	csv := env.doJSON(test, http.MethodGet, "/api/tokenpulse/analytics/export"+query+"codex&format=csv", token, nil)
	if csv.Code != http.StatusOK || !strings.Contains(csv.Body.String(), "kpi,total,9,0,0,0,9,") || strings.Contains(csv.Body.String(), "2024-11-01") {
		test.Fatalf("CSV export: HTTP %d %s", csv.Code, csv.Body.String())
	}

	for _, day := range []struct{ zone, date, from, to, first, second string }{
		{"Asia/Amman", "2021-10-29", "2021-10-28T21:00:00Z", "2021-10-29T22:00:00Z", "2021-10-28T21:00Z", "2021-10-28T22:00Z"},
		{"Australia/Lord_Howe", "2024-10-06", "2024-10-05T13:30:00Z", "2024-10-06T13:00:00Z", "2024-10-05T15:30Z", "2024-10-05T16:00Z"},
		{"America/New_York", "2024-03-10", "2024-03-10T05:00:00Z", "2024-03-11T04:00:00Z", "2024-03-10T06:00Z", "2024-03-10T07:00Z"},
	} {
		var records []protocol.UsageRecordDTO
		for index, stamp := range []string{day.first, day.second} {
			at, err := time.Parse("2006-01-02T15:04Z", stamp)
			if err != nil {
				test.Fatal(err)
			}
			records = append(records, record(stamp, "codex", at, int64(index+1)))
		}
		ingest(device, records...)
		result := read("?range=custom&from=" + day.date + "&to=" + day.date + "&tz=" + day.zone + "&compare=previous")
		if result.Period.From != day.from || result.Period.To != day.to || result.Period.Bucket != "hour" ||
			result.Previous == nil || result.Previous.Available || result.Previous.Period.To != day.from {
			test.Errorf("%s boundaries: %+v previous=%+v", day.zone, result.Period, result.Previous)
		}
		if result.KPI.TotalTokens != 3 || len(result.Timeseries) != 2 || result.Timeseries[0].Timestamp != day.first || result.Timeseries[1].Timestamp != day.second {
			test.Errorf("%s transition: %+v %+v", day.zone, result.KPI, result.Timeseries)
		}
	}
	for _, date := range []string{"2024-02-30", "9999-12-31"} {
		path := "/api/tokenpulse/analytics?range=custom&from=" + date + "&to=" + date + "&tz=UTC"
		if response := env.doJSON(test, http.MethodGet, path, token, nil); response.Code != http.StatusBadRequest {
			test.Errorf("invalid date %s: HTTP %d, want 400", date, response.Code)
		}
	}

	if count, err := migrations.PruneExpiredUsageRecords(test.Context(), env.app, 30); err != nil || count == 0 {
		test.Fatalf("prune: deleted=%d, err=%v", count, err)
	}
	ingest(device, record("late", "codex", prior.Add(50*time.Minute), 17))
	local := read("?range=custom&from=2024-11-02&to=2024-11-02&tz=Asia%2FKolkata&compare=previous&tool=codex")
	if local.KPI.TotalTokens != 19 || local.KPI.RecordCount != 2 || len(local.ByTool) != 1 || local.ByTool[0].TotalTokens != 19 ||
		len(local.ByDevice) != 1 || local.ByDevice[0].TotalTokens != 19 || len(local.ByModel) != 1 || local.ByModel[0].TotalTokens != 19 {
		test.Fatalf("archived and late usage after local midnight: %+v", local)
	}
	if prev := local.Previous; prev == nil || !prev.Available || !prev.Period.Approximate || prev.KPI.TotalTokens != 13 || prev.KPI.RecordCount != 1 {
		test.Fatalf("archived remainder before local midnight: %+v", prev)
	}
	boundary := read("?range=custom&from=2024-11-02&to=2024-11-02&tz=Asia%2FKolkata&compare=previous&tool=boundary")
	if !boundary.Period.Approximate || boundary.KPI.RecordCount != 0 || boundary.Previous == nil || boundary.Previous.KPI.TotalTokens != 8 {
		test.Fatalf("an archive bucket crossing midnight must be marked, not double counted: %+v", boundary)
	}
	if result := read(query + "new"); result.Previous == nil || result.Previous.Available || result.Previous.Period.Approximate {
		test.Fatalf("private archive must not affect prior availability or precision: %+v", result.Previous)
	}
	if legacy := read("?from=2024-11-01&to=2024-11-01&tool=codex"); legacy.KPI.TotalTokens != 30 || legacy.KPI.RecordCount != 2 {
		test.Fatalf("legacy UTC dates must count the mixed hour once: %+v", legacy.KPI)
	}
	test.Setenv("TOKENPULSE_PUBLIC_READONLY", "true")
	for _, endpoint := range []string{"/api/tokenpulse/analytics?", "/api/tokenpulse/analytics/export?format=json&"} {
		response := env.doJSON(test, http.MethodGet, endpoint+"from=2024-11-01&to=2024-11-01&tool=codex", "", nil)
		var guest protocol.AnalyticsResponse
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &guest) != nil || guest.KPI.TotalTokens != 17 || guest.Period.Approximate || guest.Previous != nil {
			test.Fatalf("public legacy dates must stay limited to retained records: %d, %+v", response.Code, guest)
		}
	}
	const ownerWhere = "owner = {:owner}"
	for _, history := range []struct {
		source string
		params dbx.Params
	}{
		{historicalUsage, dbx.Params{"current_hour": time.Now().UTC().Truncate(time.Hour).Format(sqliteTimeLayout)}},
		{usageWithRetainedTimes(ownerWhere), dbx.Params{}},
	} {
		history.params["owner"] = local.ByDevice[0].Owner
		var total, count int64
		err := env.app.DB().NewQuery("SELECT SUM(input_tokens), SUM(record_count) FROM "+history.source+" WHERE "+ownerWhere+" AND tool = 'codex'").Bind(history.params).Row(&total, &count)
		if err != nil || total != 148 || count != 12 {
			test.Errorf("lifetime usage without range parameters: tokens=%d, records=%d, err=%v", total, count, err)
		}
	}
}

func TestGzipIngestUpdatesHourlyRollupsAndHeatmap(t *testing.T) {
	env := newTestEnv(t)

	_, tok := env.createUser(t, "gz@example.com", "member", "", false)
	rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", tok, protocol.CreateDeviceRequest{Name: "gz-dev"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create device status=%d", rec.Code)
	}
	var dev protocol.CreateDeviceResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &dev)

	now := time.Now().UTC().Truncate(time.Second)
	payload, _ := json.Marshal(protocol.IngestBatchRequest{
		DeviceID: dev.DeviceID,
		Records: []protocol.UsageRecordDTO{
			{
				DedupKey:     protocol.MakeDedupKey(dev.DeviceID, "claude-code", "s1", "m1"),
				Tool:         "claude-code",
				Model:        "claude-sonnet-4",
				InputTokens:  1000,
				OutputTokens: 200,
				RecordedAt:   now,
			},
		},
	})
	var gzBuf bytes.Buffer
	gw := gzip.NewWriter(&gzBuf)
	_, _ = gw.Write(payload)
	_ = gw.Close()

	req := httptest.NewRequest(http.MethodPost, "/api/tokenpulse/ingest", bytes.NewReader(gzBuf.Bytes()))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Content-Encoding", "gzip")
	req.Header.Set("Authorization", "Bearer "+dev.DeviceToken)
	respRec := httptest.NewRecorder()
	env.handler.ServeHTTP(respRec, req)
	if respRec.Code != http.StatusOK {
		t.Fatalf("gzip ingest status=%d body=%s", respRec.Code, respRec.Body.String())
	}

	var rollupCount int64
	if err := env.app.DB().NewQuery("SELECT COALESCE(SUM(record_count), 0) FROM usage_hourly_rollups").Row(&rollupCount); err != nil || rollupCount != 1 {
		t.Fatalf("expected rollup record_count=1 after ingest, got %d (err=%v)", rollupCount, err)
	}

	anRec := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=24h", tok, nil)
	if anRec.Code != http.StatusOK {
		t.Fatalf("analytics status=%d", anRec.Code)
	}
	var an protocol.AnalyticsResponse
	_ = json.Unmarshal(anRec.Body.Bytes(), &an)
	if len(an.Heatmap) != 1 || an.Heatmap[0].TotalTokens != 1200 {
		t.Fatalf("expected heatmap from rollups with 1200 tokens, got %+v", an.Heatmap)
	}
}

func TestPhase3RotateTokenDisableTagExportResetPricingAndProfile(t *testing.T) {
	env := newTestEnv(t)

	_, adminTok := env.createUser(t, "p3admin@example.com", "admin", "core", false)
	_, memberTok := env.createUser(t, "p3member@example.com", "member", "core", false)

	// 1. Create two devices with distinct tags.
	c1 := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", memberTok, protocol.CreateDeviceRequest{
		Name: "=calc-dev",
		Tags: []string{"prod", "gpu"},
	})
	if c1.Code != http.StatusCreated {
		t.Fatalf("create dev1 status=%d", c1.Code)
	}
	var dev1 protocol.CreateDeviceResponse
	_ = json.Unmarshal(c1.Body.Bytes(), &dev1)

	c2 := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", memberTok, protocol.CreateDeviceRequest{
		Name: "dev-staging",
		Tags: []string{"staging"},
	})
	var dev2 protocol.CreateDeviceResponse
	_ = json.Unmarshal(c2.Body.Bytes(), &dev2)

	now := time.Now().UTC().Truncate(time.Second)
	ingestOne := func(devTok, devID, key, proj string, in int64) int {
		rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/ingest", devTok, protocol.IngestBatchRequest{
			DeviceID: devID,
			Records: []protocol.UsageRecordDTO{
				{
					DedupKey:    protocol.MakeDedupKey(devID, "claude-code", "s1", key),
					Tool:        "claude-code",
					Model:       "claude-sonnet-4",
					InputTokens: in,
					ProjectHash: protocol.HashOneWay(proj),
					RecordedAt:  now,
				},
			},
		})
		return rec.Code
	}

	if code := ingestOne(dev1.DeviceToken, dev1.DeviceID, "m1", "/repo/alpha", 100); code != http.StatusOK {
		t.Fatalf("initial ingest dev1=%d", code)
	}
	if code := ingestOne(dev2.DeviceToken, dev2.DeviceID, "m2", "/repo/beta", 200); code != http.StatusOK {
		t.Fatalf("initial ingest dev2=%d", code)
	}

	// 2. Rotate dev1 token: old token rejected (401), new token works (200), history preserved.
	rotRec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices/"+dev1.DeviceID+"/rotate-token", memberTok, nil)
	if rotRec.Code != http.StatusOK {
		t.Fatalf("rotate token status=%d body=%s", rotRec.Code, rotRec.Body.String())
	}
	var rotated protocol.RotateDeviceTokenResponse
	_ = json.Unmarshal(rotRec.Body.Bytes(), &rotated)
	if rotated.DeviceToken == "" || rotated.DeviceToken == dev1.DeviceToken {
		t.Fatalf("expected new distinct token, got %+v", rotated)
	}
	if code := ingestOne(dev1.DeviceToken, dev1.DeviceID, "m3", "/repo/alpha", 50); code != http.StatusUnauthorized {
		t.Fatalf("expected 401 with old token after rotation, got %d", code)
	}
	if code := ingestOne(rotated.DeviceToken, dev1.DeviceID, "m3", "/repo/alpha", 50); code != http.StatusOK {
		t.Fatalf("expected 200 with rotated token, got %d", code)
	}

	// 3. Disable dev1: ingest rejected with 403; re-enable restores 200.
	disabledTrue, disabledFalse := true, false
	if rec := env.doJSON(t, http.MethodPatch, "/api/tokenpulse/devices/"+dev1.DeviceID, memberTok, protocol.UpdateDeviceRequest{Disabled: &disabledTrue}); rec.Code != http.StatusOK {
		t.Fatalf("disable device status=%d", rec.Code)
	}
	if code := ingestOne(rotated.DeviceToken, dev1.DeviceID, "m4", "/repo/alpha", 25); code != http.StatusForbidden {
		t.Fatalf("expected 403 for disabled device, got %d", code)
	}
	if rec := env.doJSON(t, http.MethodPatch, "/api/tokenpulse/devices/"+dev1.DeviceID, memberTok, protocol.UpdateDeviceRequest{Disabled: &disabledFalse}); rec.Code != http.StatusOK {
		t.Fatalf("re-enable device status=%d", rec.Code)
	}
	if code := ingestOne(rotated.DeviceToken, dev1.DeviceID, "m4", "/repo/alpha", 25); code != http.StatusOK {
		t.Fatalf("expected 200 after re-enabling device, got %d", code)
	}

	// 4. Tag filter, by_project, tz_offset, and CSV/JSON export (with CSV formula injection protection).
	anTagRec := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=24h&tag=prod&tz_offset=480", memberTok, nil)
	if anTagRec.Code != http.StatusOK {
		t.Fatalf("analytics tag status=%d", anTagRec.Code)
	}
	var anTag protocol.AnalyticsResponse
	_ = json.Unmarshal(anTagRec.Body.Bytes(), &anTag)
	if anTag.KPI.TotalTokens != 175 || len(anTag.ByDevice) != 1 || len(anTag.ByProject) != 1 || len(anTag.Filters.Tags) != 3 {
		t.Fatalf("unexpected tag analytics: KPI=%+v ByDevice=%d ByProject=%+v Tags=%v", anTag.KPI, len(anTag.ByDevice), anTag.ByProject, anTag.Filters.Tags)
	}

	csvRec := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics/export?range=24h&tag=prod&format=csv", memberTok, nil)
	if csvRec.Code != http.StatusOK || !strings.Contains(csvRec.Header().Get("Content-Type"), "text/csv") {
		t.Fatalf("csv export status=%d ct=%q", csvRec.Code, csvRec.Header().Get("Content-Type"))
	}
	csvBody := csvRec.Body.String()
	if !strings.HasPrefix(csvBody, "\xef\xbb\xbfsection,key,") || !strings.Contains(csvBody, "'=calc-dev") {
		t.Fatalf("expected UTF-8 BOM and formula-escaped device name in CSV, got %q", csvBody)
	}

	jsonRec := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics/export?range=24h&format=json", memberTok, nil)
	if jsonRec.Code != http.StatusOK || !strings.Contains(jsonRec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("json export status=%d ct=%q", jsonRec.Code, jsonRec.Header().Get("Content-Type"))
	}

	// 5. Custom pricing add + reset (admin-only).
	if rec := env.doJSON(t, http.MethodDelete, "/api/tokenpulse/pricing?model=custom-test-m", memberTok, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for member reset pricing, got %d", rec.Code)
	}
	if rec := env.doJSON(t, http.MethodPut, "/api/tokenpulse/pricing", adminTok, protocol.UpdateModelPriceRequest{
		Model:              "custom-test-m",
		InputCostPerToken:  0.00001,
		OutputCostPerToken: 0.00002,
	}); rec.Code != http.StatusOK {
		t.Fatalf("upsert custom model status=%d", rec.Code)
	}
	if rec := env.doJSON(t, http.MethodDelete, "/api/tokenpulse/pricing?model=custom-test-m", adminTok, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("reset custom model status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 6. Profile self-service share_team_view toggle.
	shareTrue := true
	profRec := env.doJSON(t, http.MethodPatch, "/api/tokenpulse/me", memberTok, protocol.UpdateProfileRequest{
		ShareTeamView: &shareTrue,
	})
	if profRec.Code != http.StatusOK {
		t.Fatalf("patch /me status=%d body=%s", profRec.Code, profRec.Body.String())
	}
	var prof protocol.UserProfileDTO
	_ = json.Unmarshal(profRec.Body.Bytes(), &prof)
	if !prof.ShareTeamView || prof.TeamGroup != "core" {
		t.Fatalf("unexpected profile after update: %+v", prof)
	}
}

func TestAnalyticsTimeBoundsAndAllRangeDST(t *testing.T) {
	env := newTestEnv(t)
	_, tok := env.createUser(t, "bounds@example.com", "member", "", false)

	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	for _, query := range []url.Values{
		{"from": {"1969-12-31"}},
		{"from": {"0001-01-01"}},
		{"to": {"1969-12-31"}},
		{"to": {"2099-01-01"}},
		{"to": {"9999-12-30"}},
		{"from": {"2026-06-15"}, "to": {"2026-06-18"}},
	} {
		if _, _, err := resolveAnalyticsPeriods(query, now); err == nil {
			t.Errorf("expected out-of-bounds query %s to be rejected", query.Encode())
		}
	}
	// Today's end-of-day date must remain valid (within now + 24h).
	if _, _, err := resolveAnalyticsPeriods(url.Values{"from": {"2026-06-15"}, "to": {"2026-06-15"}}, now); err != nil {
		t.Fatalf("expected same-day from/to to succeed, got %v", err)
	}

	// HTTP-level 400 checks for extreme past/future non-calendar bounds.
	for _, qs := range []string{
		"?from=1969-12-31&tz=America/New_York",
		"?from=0001-01-01&to=9999-12-30&tz=America/New_York",
		"?to=2099-01-01&tz=America/New_York",
	} {
		if resp := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics"+qs, tok, nil); resp.Code != http.StatusBadRequest {
			t.Errorf("GET /analytics%s status = %d, want 400", qs, resp.Code)
		}
	}

	// range=all in DST timezone with no records must succeed with empty timeseries.
	emptyResp := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=all&tz=America/New_York", tok, nil)
	if emptyResp.Code != http.StatusOK {
		t.Fatalf("range=all empty status=%d body=%s", emptyResp.Code, emptyResp.Body.String())
	}

	// range=all with data spanning a DST transition in America/New_York (2024-11-03 06:00Z).
	// Record 1: 2024-11-03 03:30Z = 2024-11-02 23:30 EDT -> local day 2024-11-02
	// Record 2: 2024-11-03 06:30Z = 2024-11-03 01:30 EST -> local day 2024-11-03
	env.addDeviceUsage(t, tok,
		protocol.UsageRecordDTO{Tool: "codex", Model: "gpt-4o", InputTokens: 100, RecordedAt: time.Date(2024, 11, 3, 3, 30, 0, 0, time.UTC)},
		protocol.UsageRecordDTO{Tool: "codex", Model: "gpt-4o", InputTokens: 200, RecordedAt: time.Date(2024, 11, 3, 6, 30, 0, 0, time.UTC)},
	)
	dstResp := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=all&tz=America/New_York", tok, nil)
	var data protocol.AnalyticsResponse
	if dstResp.Code != http.StatusOK || json.Unmarshal(dstResp.Body.Bytes(), &data) != nil {
		t.Fatalf("range=all DST status=%d body=%s", dstResp.Code, dstResp.Body.String())
	}
	if len(data.Timeseries) != 2 || data.Timeseries[0].Timestamp != "2024-11-02" || data.Timeseries[0].TotalTokens != 100 ||
		data.Timeseries[1].Timestamp != "2024-11-03" || data.Timeseries[1].TotalTokens != 200 {
		t.Fatalf("range=all DST timeseries = %+v", data.Timeseries)
	}

	// Clamped bucketSQL for a recent span must emit only the transitions within that span, not since 1970.
	ny, _ := time.LoadLocation("America/New_York")
	clamped := analyticsWindow{
		from:     time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC),
		to:       time.Date(2025, 12, 31, 0, 0, 0, 0, time.UTC),
		location: ny,
	}
	expr, wholeHours := clamped.bucketSQL()
	if !wholeHours || strings.Count(expr, "WHEN ") != 2 {
		t.Fatalf("expected 2 DST WHEN clauses for 2025 NY span, got wholeHours=%v expr=%s", wholeHours, expr)
	}
}

func TestRetainedUsageSQLPushdownAndRollupCoverage(t *testing.T) {
	env := newTestEnv(t)
	alice, aliceTok := env.createUser(t, "push-alice@example.com", "member", "", false)
	_, bobTok := env.createUser(t, "push-bob@example.com", "member", "", false)

	// 1. Empty DB: rollups ready, no archive.
	ready, archived, err := rollupCoverage(t.Context(), env.app)
	if err != nil || !ready || archived {
		t.Fatalf("empty coverage = (%v, %v, %v), want (true, false, nil)", ready, archived, err)
	}

	oldTime := time.Now().UTC().AddDate(0, 0, -45).Truncate(time.Hour).Add(10 * time.Minute)
	env.addDeviceUsage(t, aliceTok,
		protocol.UsageRecordDTO{Tool: "codex", Model: "gpt-4o", InputTokens: 100, RecordedAt: oldTime},
		protocol.UsageRecordDTO{Tool: "codex", Model: "gpt-4o", InputTokens: 50, RecordedAt: time.Now().UTC().Add(-time.Minute)},
	)
	env.addDeviceUsage(t, bobTok,
		protocol.UsageRecordDTO{Tool: "codex", Model: "gpt-4o", InputTokens: 999, RecordedAt: oldTime},
	)

	// 2. Normal ingest: rollups ready, no archive.
	ready, archived, err = rollupCoverage(t.Context(), env.app)
	if err != nil || !ready || archived {
		t.Fatalf("post-ingest coverage = (%v, %v, %v), want (true, false, nil)", ready, archived, err)
	}

	// 3. Repricing via manual override keeps rollups in sync via triggers.
	if _, err := env.pricingSvc.UpsertManualPrice(protocol.UpdateModelPriceRequest{
		Model:             "gpt-4o",
		InputCostPerToken: 0.00001,
	}); err != nil {
		t.Fatal(err)
	}
	ready, archived, err = rollupCoverage(t.Context(), env.app)
	if err != nil || !ready || archived {
		t.Fatalf("post-reprice coverage = (%v, %v, %v), want (true, false, nil)", ready, archived, err)
	}

	// 4. Retention pruning sets archived=true and ready=true.
	if deleted, err := migrations.PruneExpiredUsageRecords(t.Context(), env.app, 30); err != nil || deleted != 2 {
		t.Fatalf("prune: deleted=%d err=%v", deleted, err)
	}
	ready, archived, err = rollupCoverage(t.Context(), env.app)
	if err != nil || !ready || !archived {
		t.Fatalf("post-prune coverage = (%v, %v, %v), want (true, true, nil)", ready, archived, err)
	}

	// 5. retainedUsageSQL must push dimWhere into both UNION ALL branches and preserve tenant isolation.
	dimWhere := "owner = {:owner}"
	sqlSrc := retainedUsageSQL(dimWhere, "", "")
	if strings.Count(sqlSrc, "WHERE ("+dimWhere+")") != 3 {
		t.Fatalf("expected dimWhere pushed into CTE and both UNION ALL branches, got SQL:\n%s", sqlSrc)
	}
	var aliceTokens, aliceCount int64
	if err := env.app.DB().NewQuery("SELECT SUM(input_tokens), SUM(record_count) FROM "+sqlSrc+" WHERE "+dimWhere).
		Bind(dbx.Params{"owner": alice.Id}).Row(&aliceTokens, &aliceCount); err != nil {
		t.Fatalf("query retainedUsageSQL: %v", err)
	}
	if aliceTokens != 150 || aliceCount != 2 {
		t.Fatalf("alice retainedUsageSQL = (%d, %d), want (150, 2)", aliceTokens, aliceCount)
	}

	// 6. Out-of-sync rollups (rollup cost drifted or missing rows) must mark ready=false.
	if _, err := env.app.DB().NewQuery("DELETE FROM usage_hourly_rollups").Execute(); err != nil {
		t.Fatal(err)
	}
	ready, archived, err = rollupCoverage(t.Context(), env.app)
	if err != nil || ready || archived {
		t.Fatalf("out-of-sync coverage = (%v, %v, %v), want (false, false, nil)", ready, archived, err)
	}
}

func TestAnalyticsActivityRhythm(t *testing.T) {
	t.Setenv("TOKENPULSE_PUBLIC_READONLY", "true")
	env := newTestEnv(t)
	_, tok := env.createUser(t, "rhythm@example.com", "member", "", false)

	zero := 0.0
	// 2024-11-02 is Saturday; 2024-11-03 is Sunday (US DST fall-back at 06:00Z); 2024-11-04 is Monday.
	env.addDeviceUsage(t, tok,
		// Sat 23:30Z -> UTC(Sat=5,23), Shanghai(Sun=6,07), NY(Sat=5,19 EDT)
		protocol.UsageRecordDTO{
			Tool:        "claude-code",
			Model:       "gpt-4o",
			InputTokens: 1_000_000,
			RecordedAt:  time.Date(2024, 11, 2, 23, 30, 0, 0, time.UTC),
		},
		// Sun 05:30Z -> NY(Sun=6,01 EDT); Sun 06:30Z -> NY(Sun=6,01 EST) (same local hour across DST fall-back)
		protocol.UsageRecordDTO{
			Tool:        "codex",
			Model:       "fixture-rhythm-unpriced",
			InputTokens: 100,
			RecordedAt:  time.Date(2024, 11, 3, 5, 30, 0, 0, time.UTC),
		},
		protocol.UsageRecordDTO{
			Tool:        "codex",
			Model:       "fixture-rhythm-zero-reported",
			InputTokens: 200,
			CostUSD:     &zero,
			RecordedAt:  time.Date(2024, 11, 3, 6, 30, 0, 0, time.UTC),
		},
		// Sun 22:30Z -> UTC(Sun=6,22), Shanghai(Mon=0,06), NY(Sun=6,17 EST)
		protocol.UsageRecordDTO{
			Tool:        "claude-code",
			Model:       "fixture-rhythm-unpriced",
			InputTokens: 300,
			RecordedAt:  time.Date(2024, 11, 3, 22, 30, 0, 0, time.UTC),
		},
		// Mon 18:45Z -> Kolkata(+05:30) = Tue 00:15 (Tue=1, 00)
		protocol.UsageRecordDTO{
			Tool:        "claude-code",
			Model:       "fixture-rhythm-zero-reported",
			InputTokens: 400,
			CostUSD:     &zero,
			RecordedAt:  time.Date(2024, 11, 4, 18, 45, 0, 0, time.UTC),
		},
	)

	// Force gpt-4o record cost_usd=0 in DB to verify fallback pricing populates slot CostUSD.
	if _, err := env.app.DB().NewQuery("UPDATE usage_records SET cost_usd = 0, cost_reported = 0 WHERE model = 'gpt-4o'").Execute(); err != nil {
		t.Fatal(err)
	}

	read := func(path, authToken string) protocol.AnalyticsResponse {
		t.Helper()
		rec := env.doJSON(t, http.MethodGet, path, authToken, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: status=%d body=%s", path, rec.Code, rec.Body.String())
		}
		var out protocol.AnalyticsResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
		return out
	}

	findSlot := func(slots []protocol.ActivitySlot, weekday, hour int) (protocol.ActivitySlot, bool) {
		for _, s := range slots {
			if s.Weekday == weekday && s.Hour == hour {
				return s, true
			}
		}
		return protocol.ActivitySlot{}, false
	}

	// 1. Asia/Shanghai (+08:00): Sun 22:30Z shifts to Monday 06:00; Sat 23:30Z shifts to Sunday 07:00 with fallback cost.
	sh := read("/api/tokenpulse/analytics?range=custom&from=2024-11-01&to=2024-11-06&tz=Asia%2FShanghai", tok)
	if len(sh.ActivityRhythm) != 5 {
		t.Fatalf("shanghai slots = %+v, want 5", sh.ActivityRhythm)
	}
	if slot, ok := findSlot(sh.ActivityRhythm, 0, 6); !ok || slot.TotalTokens != 300 || !slot.CostUnavailable || slot.RecordCount != 1 {
		t.Fatalf("shanghai Mon 06:00 slot = %+v (ok=%v), want tokens=300 cost_unavailable=true", slot, ok)
	}
	if slot, ok := findSlot(sh.ActivityRhythm, 6, 7); !ok || slot.TotalTokens != 1_000_000 || slot.CostUSD <= 0 || slot.CostUnavailable {
		t.Fatalf("shanghai Sun 07:00 slot = %+v (ok=%v), want fallback cost > 0", slot, ok)
	}
	if slot, ok := findSlot(sh.ActivityRhythm, 6, 14); !ok || slot.TotalTokens != 200 || slot.CostUSD != 0 || slot.CostUnavailable {
		t.Fatalf("shanghai Sun 14:00 reported-zero slot = %+v (ok=%v), want cost=0 cost_unavailable=false", slot, ok)
	}

	// 2. America/New_York DST fall-back: 05:30Z (EDT) and 06:30Z (EST) both land in Sunday 01:00.
	ny := read("/api/tokenpulse/analytics?range=custom&from=2024-11-01&to=2024-11-06&tz=America%2FNew_York", tok)
	if slot, ok := findSlot(ny.ActivityRhythm, 6, 1); !ok || slot.TotalTokens != 300 || slot.RecordCount != 2 || !slot.CostUnavailable {
		t.Fatalf("NY DST Sun 01:00 slot = %+v (ok=%v), want combined tokens=300 records=2 cost_unavailable=true", slot, ok)
	}
	if slot, ok := findSlot(ny.ActivityRhythm, 5, 19); !ok || slot.TotalTokens != 1_000_000 || slot.CostUSD <= 0 {
		t.Fatalf("NY Sat 19:00 EDT slot = %+v (ok=%v)", slot, ok)
	}
	if slot, ok := findSlot(ny.ActivityRhythm, 6, 17); !ok || slot.TotalTokens != 300 {
		t.Fatalf("NY Sun 17:00 EST slot = %+v (ok=%v)", slot, ok)
	}

	// 3. Non-whole-hour timezone Asia/Kolkata (+05:30): Mon 18:45Z -> Tue 00:15 (weekday=1, hour=0).
	ist := read("/api/tokenpulse/analytics?range=custom&from=2024-11-01&to=2024-11-06&tz=Asia%2FKolkata", tok)
	if slot, ok := findSlot(ist.ActivityRhythm, 1, 0); !ok || slot.TotalTokens != 400 || slot.CostUnavailable {
		t.Fatalf("Kolkata Tue 00:00 slot = %+v (ok=%v), want tokens=400 cost_unavailable=false", slot, ok)
	}

	// 4. Dimension filter + Guest mode + JSON/CSV export.
	filtered := read("/api/tokenpulse/analytics?range=all&tz=UTC&tool=codex", tok)
	if len(filtered.ActivityRhythm) != 2 || filtered.KPI.TotalTokens != 300 {
		t.Fatalf("filtered codex rhythm = %+v", filtered.ActivityRhythm)
	}
	guest := read("/api/tokenpulse/analytics?range=all&tz=UTC", "")
	if len(guest.ActivityRhythm) != 5 {
		t.Fatalf("guest rhythm = %+v, want 5 slots", guest.ActivityRhythm)
	}
	exported := read("/api/tokenpulse/analytics/export?range=all&tz=UTC&format=json", tok)
	if len(exported.ActivityRhythm) != 5 {
		t.Fatalf("json export rhythm = %+v, want 5 slots", exported.ActivityRhythm)
	}
	csvRec := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics/export?range=all&tz=UTC&format=csv", tok, nil)
	if csvRec.Code != http.StatusOK || !strings.HasPrefix(csvRec.Body.String(), "\xef\xbb\xbfsection,key,") {
		t.Fatalf("csv export failed: status=%d", csvRec.Code)
	}

	// 5. Archived hourly rollups + non-whole-hour timezone fallback.
	if deleted, err := migrations.PruneExpiredUsageRecords(t.Context(), env.app, 30); err != nil || deleted != 5 {
		t.Fatalf("prune usage records: deleted=%d err=%v", deleted, err)
	}
	archived := read("/api/tokenpulse/analytics?range=all&tz=UTC", tok)
	if !archived.Period.Approximate || len(archived.ActivityRhythm) != 5 {
		t.Fatalf("archived UTC rhythm: approximate=%v slots=%+v", archived.Period.Approximate, archived.ActivityRhythm)
	}
	archivedIST := read("/api/tokenpulse/analytics?range=all&tz=Asia%2FKolkata", tok)
	if !archivedIST.Period.Approximate || len(archivedIST.ActivityRhythm) == 0 {
		t.Fatalf("archived Kolkata rhythm: approximate=%v slots=%+v", archivedIST.Period.Approximate, archivedIST.ActivityRhythm)
	}
}

func TestAnalyticsEfficiencyAndDimensionTimeseries(t *testing.T) {
	env := newTestEnv(t)
	_, tok := env.createUser(t, "eff@example.com", "member", "", false)

	day1 := time.Date(2025, 3, 10, 10, 0, 0, 0, time.UTC)
	day2 := time.Date(2025, 3, 11, 10, 0, 0, 0, time.UTC)

	// 8 distinct tools so Top 6 + __other__ kicks in (tools 7 and 8 fold into __other__).
	// Also test canonical model merging + cache read savings + unpriced fallback cost_unavailable.
	env.addDeviceUsage(t, tok,
		protocol.UsageRecordDTO{Tool: "tool-1", Model: "claude-sonnet-4-5-20250929", InputTokens: 100_000, OutputTokens: 10_000, CacheReadTokens: 1_000_000, RecordedAt: day1},
		protocol.UsageRecordDTO{Tool: "tool-1", Model: "anthropic/claude-sonnet-4-5-20250929", InputTokens: 50_000, OutputTokens: 5_000, CacheReadTokens: 500_000, RecordedAt: day2},
		protocol.UsageRecordDTO{Tool: "tool-2", Model: "gpt-4o", InputTokens: 900_000, OutputTokens: 100_000, CacheReadTokens: 1_000_000, RecordedAt: day1},
		protocol.UsageRecordDTO{Tool: "tool-3", Model: "gemini-2.5-pro", InputTokens: 800_000, RecordedAt: day1},
		protocol.UsageRecordDTO{Tool: "tool-4", Model: "deepseek-chat", InputTokens: 700_000, RecordedAt: day1},
		protocol.UsageRecordDTO{Tool: "tool-5", Model: "qwen3-coder", InputTokens: 600_000, RecordedAt: day1},
		protocol.UsageRecordDTO{Tool: "tool-6", Model: "glm-4.5", InputTokens: 500_000, RecordedAt: day1},
		protocol.UsageRecordDTO{Tool: "tool-7", Model: "kimi-k2", InputTokens: 200_000, RecordedAt: day1},
		protocol.UsageRecordDTO{Tool: "tool-8", Model: "fixture-unpriced-tail", InputTokens: 100_000, RecordedAt: day2},
	)

	// Force gpt-4o record cost_usd=0 to verify fallback pricing propagates to tool_timeseries & model_timeseries.
	if _, err := env.app.DB().NewQuery("UPDATE usage_records SET cost_usd = 0, cost_reported = 0 WHERE model = 'gpt-4o'").Execute(); err != nil {
		t.Fatal(err)
	}

	rec := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=custom&from=2025-03-10&to=2025-03-11&tz=UTC", tok, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("analytics status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out protocol.AnalyticsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}

	// 1. Per-model and per-tool cache savings must sum to KPI.CacheSavingsUSD.
	if out.KPI.CacheSavingsUSD <= 0 {
		t.Fatalf("expected positive KPI.CacheSavingsUSD, got %v", out.KPI.CacheSavingsUSD)
	}
	var sumModelSavings, sumToolSavings float64
	for _, m := range out.ByModel {
		sumModelSavings += m.CacheSavingsUSD
	}
	for _, tl := range out.ByTool {
		sumToolSavings += tl.CacheSavingsUSD
	}
	if math.Abs(sumModelSavings-out.KPI.CacheSavingsUSD) > 1e-6 {
		t.Fatalf("sum(ByModel.CacheSavingsUSD)=%v != KPI=%v", sumModelSavings, out.KPI.CacheSavingsUSD)
	}
	if math.Abs(sumToolSavings-out.KPI.CacheSavingsUSD) > 1e-6 {
		t.Fatalf("sum(ByTool.CacheSavingsUSD)=%v != KPI=%v", sumToolSavings, out.KPI.CacheSavingsUSD)
	}

	// 2. tool_timeseries must have Top 6 + __other__ (= 7 series).
	if len(out.ToolTimeseries) != 7 || out.ToolTimeseries[6].Key != otherSeriesKey {
		t.Fatalf("expected 7 tool series ending in __other__, got %+v", out.ToolTimeseries)
	}
	otherTool := out.ToolTimeseries[6]
	if len(otherTool.Points) != 2 || otherTool.Points[0].TotalTokens != 200_000 || otherTool.Points[1].TotalTokens != 100_000 || !otherTool.Points[1].CostUnavailable {
		t.Fatalf("unexpected __other__ tool series points: %+v", otherTool.Points)
	}
	// tool-2 (gpt-4o) must receive fallback cost > 0 in tool_timeseries.
	var foundTool2 bool
	for _, s := range out.ToolTimeseries {
		if s.Key == "tool-2" {
			foundTool2 = true
			if len(s.Points) != 1 || s.Points[0].CostUSD <= 0 || s.Points[0].CostUnavailable {
				t.Fatalf("tool-2 fallback cost missing in tool_timeseries: %+v", s.Points)
			}
		}
	}
	if !foundTool2 {
		t.Fatalf("tool-2 not found in tool_timeseries")
	}

	// 3. model_timeseries must merge canonical anthropic/claude-sonnet-4-5-20250929 and claude-sonnet-4-5-20250929 into 1 series with 2 days.
	if len(out.ModelTimeseries) != 7 || out.ModelTimeseries[6].Key != otherSeriesKey {
		t.Fatalf("expected 7 model series ending in __other__, got %d", len(out.ModelTimeseries))
	}
	var mergedClaude *protocol.DimensionSeries
	for i := range out.ModelTimeseries {
		if strings.Contains(out.ModelTimeseries[i].Key, "claude-sonnet-4-5") {
			mergedClaude = &out.ModelTimeseries[i]
			break
		}
	}
	if mergedClaude == nil || len(mergedClaude.Points) != 2 {
		t.Fatalf("expected merged claude model series with 2 daily points, got %+v", mergedClaude)
	}
}

func TestAnalyticsByOwnerAndGuestRedaction(t *testing.T) {
	t.Setenv("TOKENPULSE_PUBLIC_READONLY", "true")
	env := newTestEnv(t)
	aliceRec, aliceTok := env.createUser(t, "alice-team@example.com", "member", "core", true)
	bobRec, bobTok := env.createUser(t, "bob-team@example.com", "member", "core", true)
	aliceRec.Set("name", "Alice Chen")
	if err := env.app.Save(aliceRec); err != nil {
		t.Fatal(err)
	}
	bobRec.Set("name", "")
	if err := env.app.Save(bobRec); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC().Add(-2 * time.Minute)
	env.addDeviceUsage(t, aliceTok, protocol.UsageRecordDTO{
		Tool: "claude-code", Model: "claude-sonnet-4-5-20250929",
		InputTokens: 200_000, OutputTokens: 20_000, CacheReadTokens: 400_000, RecordedAt: now,
	})
	env.addDeviceUsage(t, bobTok, protocol.UsageRecordDTO{
		Tool: "codex", Model: "gpt-4o",
		InputTokens: 100_000, OutputTokens: 10_000, RecordedAt: now,
	})

	// Authenticated team view sees both members, email, device count, and per-owner cache savings.
	teamRec := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=7d&tz=UTC", aliceTok, nil)
	if teamRec.Code != http.StatusOK {
		t.Fatalf("team analytics status=%d body=%s", teamRec.Code, teamRec.Body.String())
	}
	var team protocol.AnalyticsResponse
	if err := json.Unmarshal(teamRec.Body.Bytes(), &team); err != nil {
		t.Fatal(err)
	}
	if len(team.ByOwner) != 2 {
		t.Fatalf("expected 2 owners in team view, got %+v", team.ByOwner)
	}
	if team.ByOwner[0].OwnerID != aliceRec.Id || team.ByOwner[0].Email != "alice-team@example.com" || team.ByOwner[0].DeviceCount != 1 || team.ByOwner[0].CacheSavingsUSD <= 0 {
		t.Fatalf("unexpected Alice owner summary: %+v", team.ByOwner[0])
	}
	if team.ByOwner[1].OwnerID != bobRec.Id || team.ByOwner[1].TotalTokens != 110_000 || team.ByOwner[1].DeviceCount != 1 {
		t.Fatalf("unexpected Bob owner summary: %+v", team.ByOwner[1])
	}

	// Guest mode must strictly redact emails while preserving device counts and aggregates.
	guestRec := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=7d&tz=UTC", "", nil)
	if guestRec.Code != http.StatusOK {
		t.Fatalf("guest analytics status=%d body=%s", guestRec.Code, guestRec.Body.String())
	}
	if strings.Contains(guestRec.Body.String(), "alice-team@example.com") || strings.Contains(guestRec.Body.String(), "bob-team@example.com") {
		t.Fatalf("guest analytics leaked member email: %s", guestRec.Body.String())
	}
	var guest protocol.AnalyticsResponse
	if err := json.Unmarshal(guestRec.Body.Bytes(), &guest); err != nil {
		t.Fatal(err)
	}
	if len(guest.ByOwner) != 2 || guest.ByOwner[0].DeviceCount != 1 || guest.ByOwner[1].DeviceCount != 1 {
		t.Fatalf("guest by_owner device counts missing: %+v", guest.ByOwner)
	}
	for _, o := range guest.ByOwner {
		if o.Email != "" || strings.Contains(o.OwnerName, "@") {
			t.Fatalf("guest by_owner leaked email: %+v", o)
		}
	}
}

func TestParseFXRatesEnv(t *testing.T) {
	got := parseFXRatesEnv("cny=7.28, EUR=0.91, USD=99, BOGUS=5, JPY=-1, GBP=abc, HKD=7.8")
	if len(got) != 3 || got["CNY"] != 7.28 || got["EUR"] != 0.91 || got["HKD"] != 7.8 {
		t.Fatalf("unexpected fx_rates: %+v", got)
	}
}

func TestNotificationChannelsCRUDAndSecrets(t *testing.T) {
	t.Setenv("TOKENPULSE_NOTIFY_ALLOW_PRIVATE", "true")
	t.Setenv("TOKENPULSE_RATE_LIMIT", "false")
	env := newTestEnv(t)

	_, aliceTok := env.createUser(t, "alice-notify@example.com", "member", "core", false)
	_, bobTok := env.createUser(t, "bob-notify@example.com", "member", "core", false)

	var mu sync.Mutex
	var received []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		received = append(received, string(body))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	// Create webhook channel with secret.
	secret := "my-top-secret-hmac-key"
	rawURL := srv.URL + "/hooks/secret-token-9999"
	createRec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/notify/channels", aliceTok, map[string]any{
		"name":   "My Hook",
		"type":   "webhook",
		"url":    rawURL,
		"secret": secret,
	})
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create channel status=%d body=%s", createRec.Code, createRec.Body.String())
	}
	if strings.Contains(createRec.Body.String(), secret) || strings.Contains(createRec.Body.String(), "secret-token-9999") {
		t.Fatalf("channel response leaked secret or raw URL: %s", createRec.Body.String())
	}
	var ch protocol.NotificationChannelDTO
	if err := json.Unmarshal(createRec.Body.Bytes(), &ch); err != nil {
		t.Fatal(err)
	}
	if !ch.SecretSet || !strings.HasSuffix(ch.URLMasked, "****9999") {
		t.Fatalf("unexpected channel DTO: %+v", ch)
	}

	// Bob cannot view, modify, test, or delete Alice's channel (must return 404).
	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodPatch, "/api/tokenpulse/notify/channels/" + ch.ID, map[string]any{"name": "Hack"}},
		{http.MethodPost, "/api/tokenpulse/notify/channels/" + ch.ID + "/test", nil},
		{http.MethodDelete, "/api/tokenpulse/notify/channels/" + ch.ID, nil},
	} {
		rec := env.doJSON(t, tc.method, tc.path, bobTok, tc.body)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for bob %s %s, got %d body=%s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// Alice tests the channel successfully.
	testRec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/notify/channels/"+ch.ID+"/test", aliceTok, nil)
	if testRec.Code != http.StatusOK {
		t.Fatalf("test channel status=%d body=%s", testRec.Code, testRec.Body.String())
	}
	var action protocol.NotificationActionResponse
	if err := json.Unmarshal(testRec.Body.Bytes(), &action); err != nil || !action.OK {
		t.Fatalf("expected test OK, got %+v (%v)", action, err)
	}
	mu.Lock()
	if len(received) != 1 || !strings.Contains(received[0], `"event":"test"`) {
		t.Fatalf("unexpected test webhook payload: %v", received)
	}
	mu.Unlock()

	// Link channel to a budget, then delete the channel and verify PocketBase cleans the relation.
	bRec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/notify/budgets", aliceTok, map[string]any{
		"name":        "Daily Tokens",
		"scope":       "personal",
		"metric":      "tokens",
		"period":      "day",
		"limit":       10000,
		"thresholds":  []int{80, 100},
		"tz":          "UTC",
		"channel_ids": []string{ch.ID},
	})
	if bRec.Code != http.StatusCreated {
		t.Fatalf("create budget status=%d body=%s", bRec.Code, bRec.Body.String())
	}
	var budget protocol.BudgetDTO
	if err := json.Unmarshal(bRec.Body.Bytes(), &budget); err != nil {
		t.Fatal(err)
	}
	delRec := env.doJSON(t, http.MethodDelete, "/api/tokenpulse/notify/channels/"+ch.ID, aliceTok, nil)
	if delRec.Code != http.StatusNoContent {
		t.Fatalf("delete channel status=%d body=%s", delRec.Code, delRec.Body.String())
	}
	listBudgetsRec := env.doJSON(t, http.MethodGet, "/api/tokenpulse/notify/budgets", aliceTok, nil)
	var budgets []protocol.BudgetDTO
	if err := json.Unmarshal(listBudgetsRec.Body.Bytes(), &budgets); err != nil {
		t.Fatal(err)
	}
	if len(budgets) != 1 || len(budgets[0].ChannelIDs) != 0 {
		t.Fatalf("expected budget channels to be cleared after channel delete, got %+v", budgets)
	}
}

func TestBudgetThresholdAlerts(t *testing.T) {
	t.Setenv("TOKENPULSE_NOTIFY_ALLOW_PRIVATE", "true")
	t.Setenv("TOKENPULSE_RATE_LIMIT", "false")
	env := newTestEnv(t)

	_, aliceTok := env.createUser(t, "alice-budget@example.com", "member", "core", false)

	var mu sync.Mutex
	var events []map[string]any
	failMode := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		shouldFail := failMode
		mu.Unlock()
		if shouldFail {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		events = append(events, body)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	chRec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/notify/channels", aliceTok, map[string]any{
		"name": "Hook",
		"type": "webhook",
		"url":  srv.URL + "/alerts",
	})
	var ch protocol.NotificationChannelDTO
	_ = json.Unmarshal(chRec.Body.Bytes(), &ch)

	// Create daily token budget of 1000 with thresholds [80, 100] and locale="en".
	bRec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/notify/budgets", aliceTok, map[string]any{
		"name":        "Daily Cap",
		"scope":       "personal",
		"metric":      "tokens",
		"period":      "day",
		"limit":       1000,
		"thresholds":  []int{80, 100},
		"tz":          "UTC",
		"locale":      "en",
		"channel_ids": []string{ch.ID},
	})
	if bRec.Code != http.StatusCreated {
		t.Fatalf("create budget failed: %d %s", bRec.Code, bRec.Body.String())
	}

	day1 := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	n := &notifier{
		app:     env.app,
		pricing: env.pricingSvc,
		sender:  notify.NewSender(true),
		now:     func() time.Time { return day1 },
	}

	// Add 850 tokens (85% -> crosses 80%). First simulate failure so alert_level must NOT advance.
	env.addDeviceUsage(t, aliceTok, protocol.UsageRecordDTO{
		Tool: "claude-code", Model: "claude-sonnet-4-5-20250929",
		InputTokens: 800, OutputTokens: 50, RecordedAt: day1.Add(-10 * time.Minute),
	})
	mu.Lock()
	failMode = true
	mu.Unlock()
	n.runOnce(context.Background())

	mu.Lock()
	failMode = false
	mu.Unlock()
	// Retry succeeds and fires 80% alert once.
	n.runOnce(context.Background())
	// Re-run in same period without crossing 100% -> must NOT duplicate.
	n.runOnce(context.Background())

	mu.Lock()
	if len(events) != 1 {
		t.Fatalf("expected 1 alert after retry+dedup, got %d", len(events))
	}
	data0, _ := events[0]["data"].(map[string]any)
	if data0["threshold"] != float64(80) {
		t.Fatalf("expected threshold 80, got %v", data0["threshold"])
	}
	if title0, _ := events[0]["title"].(string); !strings.Contains(title0, `Budget "Daily Cap" reached`) {
		t.Fatalf("expected English budget alert title, got %q", title0)
	}
	mu.Unlock()

	// Next day: jump directly to 1200 tokens (120%) -> crosses both 80% and 100%, must send ONLY 100%.
	day2 := day1.AddDate(0, 0, 1)
	n.now = func() time.Time { return day2 }
	env.addDeviceUsage(t, aliceTok, protocol.UsageRecordDTO{
		Tool: "claude-code", Model: "claude-sonnet-4-5-20250929",
		InputTokens: 1100, OutputTokens: 100, RecordedAt: day2.Add(-5 * time.Minute),
	})
	n.runOnce(context.Background())

	mu.Lock()
	if len(events) != 2 {
		t.Fatalf("expected 2 total alerts after rollover jump, got %d", len(events))
	}
	data1, _ := events[1]["data"].(map[string]any)
	if data1["threshold"] != float64(100) {
		t.Fatalf("expected threshold 100 on jump, got %v", data1["threshold"])
	}
	mu.Unlock()

	// Verify cost budget matches /analytics KPI (including zero-cost fallback pricing).
	nowLive := time.Now().UTC().Add(-2 * time.Minute)
	env.addDeviceUsage(t, aliceTok, protocol.UsageRecordDTO{
		Tool: "codex", Model: "gpt-4o",
		InputTokens: 100_000, OutputTokens: 20_000, RecordedAt: nowLive,
	})
	costBudgetRec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/notify/budgets", aliceTok, map[string]any{
		"name":       "Today Cost",
		"scope":      "personal",
		"metric":     "cost",
		"period":     "day",
		"limit":      100,
		"thresholds": []int{80},
		"tz":         "UTC",
	})
	if costBudgetRec.Code != http.StatusCreated {
		t.Fatalf("create cost budget failed: %d %s", costBudgetRec.Code, costBudgetRec.Body.String())
	}
	statusRec := env.doJSON(t, http.MethodGet, "/api/tokenpulse/notify/budgets/status", aliceTok, nil)
	if statusRec.Code != http.StatusOK {
		t.Fatalf("budget status failed: %d %s", statusRec.Code, statusRec.Body.String())
	}
	var statuses []protocol.BudgetStatus
	_ = json.Unmarshal(statusRec.Body.Bytes(), &statuses)

	analyticsRec := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=today&tz=UTC", aliceTok, nil)
	var analytics protocol.AnalyticsResponse
	_ = json.Unmarshal(analyticsRec.Body.Bytes(), &analytics)

	var foundCost *protocol.BudgetStatus
	for i := range statuses {
		if statuses[i].Name == "Today Cost" {
			foundCost = &statuses[i]
		}
	}
	if foundCost == nil || math.Abs(foundCost.Used-analytics.KPI.TotalCostUSD) > 1e-6 || foundCost.Used <= 0 {
		t.Fatalf("cost budget status %+v did not match analytics KPI cost %v", foundCost, analytics.KPI.TotalCostUSD)
	}
}

func TestBudgetScopePermissions(t *testing.T) {
	env := newTestEnv(t)

	aliceRec, aliceTok := env.createUser(t, "alice-scope@example.com", "member", "core", true)
	_, bobTok := env.createUser(t, "bob-scope@example.com", "member", "core", true)
	_, carolTok := env.createUser(t, "carol-scope@example.com", "member", "other", true)
	_, adminTok := env.createUser(t, "admin-scope@example.com", "admin", "", false)

	// Member cannot create global budget.
	rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/notify/budgets", aliceTok, map[string]any{
		"name": "Global", "scope": "global", "metric": "tokens", "period": "day", "limit": 1000, "thresholds": []int{80}, "tz": "UTC",
	})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for member global budget, got %d", rec.Code)
	}

	// Member cannot create budget for another team_group.
	rec = env.doJSON(t, http.MethodPost, "/api/tokenpulse/notify/budgets", aliceTok, map[string]any{
		"name": "Other Team", "scope": "team", "team_group": "other", "metric": "tokens", "period": "day", "limit": 1000, "thresholds": []int{80}, "tz": "UTC",
	})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-team budget, got %d", rec.Code)
	}

	// Member with share_team_view can create budget for own team_group.
	rec = env.doJSON(t, http.MethodPost, "/api/tokenpulse/notify/budgets", aliceTok, map[string]any{
		"name": "Core Team", "scope": "team", "team_group": "core", "metric": "tokens", "period": "day", "limit": 1000, "thresholds": []int{80}, "tz": "UTC",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 for own team budget, got %d %s", rec.Code, rec.Body.String())
	}
	var teamBudget protocol.BudgetDTO
	_ = json.Unmarshal(rec.Body.Bytes(), &teamBudget)

	// Admin creates global budget.
	rec = env.doJSON(t, http.MethodPost, "/api/tokenpulse/notify/budgets", adminTok, map[string]any{
		"name": "Global Cap", "scope": "global", "metric": "tokens", "period": "day", "limit": 5000, "thresholds": []int{80}, "tz": "UTC",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 for admin global budget, got %d %s", rec.Code, rec.Body.String())
	}

	// Invalid scope and admin missing team_group must return 400 Bad Request, not 403.
	rec = env.doJSON(t, http.MethodPost, "/api/tokenpulse/notify/budgets", aliceTok, map[string]any{
		"name": "Bad Scope", "scope": "invalid", "metric": "tokens", "period": "day", "limit": 1000, "thresholds": []int{80}, "tz": "UTC",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid budget scope, got %d", rec.Code)
	}
	rec = env.doJSON(t, http.MethodPost, "/api/tokenpulse/notify/budgets", adminTok, map[string]any{
		"name": "Admin Team Missing Group", "scope": "team", "metric": "tokens", "period": "day", "limit": 1000, "thresholds": []int{80}, "tz": "UTC",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for admin team budget without team_group, got %d", rec.Code)
	}

	// Bob (same team, sharing) sees Core Team (with team_group) but NOT Global Cap.
	bobStatusRec := env.doJSON(t, http.MethodGet, "/api/tokenpulse/notify/budgets/status", bobTok, nil)
	var bobStatuses []protocol.BudgetStatus
	_ = json.Unmarshal(bobStatusRec.Body.Bytes(), &bobStatuses)
	if len(bobStatuses) != 1 || bobStatuses[0].Name != "Core Team" || bobStatuses[0].TeamGroup != "core" {
		t.Fatalf("unexpected bob budget statuses: %+v", bobStatuses)
	}

	// Carol (different team) sees neither.
	carolStatusRec := env.doJSON(t, http.MethodGet, "/api/tokenpulse/notify/budgets/status", carolTok, nil)
	var carolStatuses []protocol.BudgetStatus
	_ = json.Unmarshal(carolStatusRec.Body.Bytes(), &carolStatuses)
	if len(carolStatuses) != 0 {
		t.Fatalf("expected 0 statuses for carol, got %+v", carolStatuses)
	}

	// Alice disables share_team_view -> next evaluation skips team budget and records last_error.
	aliceRec.Set("share_team_view", false)
	if err := env.app.Save(aliceRec); err != nil {
		t.Fatal(err)
	}
	n := &notifier{
		app:     env.app,
		pricing: env.pricingSvc,
		sender:  notify.NewSender(true),
		now:     func() time.Time { return time.Now().UTC() },
	}
	n.runOnce(context.Background())

	updated, err := env.app.FindRecordById("budgets", teamBudget.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.GetString("last_error") == "" {
		t.Fatal("expected last_error to be populated after creator disabled share_team_view")
	}
}

func TestReportScheduleDispatch(t *testing.T) {
	t.Setenv("TOKENPULSE_NOTIFY_ALLOW_PRIVATE", "true")
	t.Setenv("TOKENPULSE_RATE_LIMIT", "false")
	env := newTestEnv(t)

	_, aliceTok := env.createUser(t, "alice-report@example.com", "member", "core", false)

	var mu sync.Mutex
	var rawBodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		rawBodies = append(rawBodies, string(b))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	chRec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/notify/channels", aliceTok, map[string]any{
		"name": "Digest Hook",
		"type": "webhook",
		"url":  srv.URL + "/digest",
	})
	var ch protocol.NotificationChannelDTO
	_ = json.Unmarshal(chRec.Body.Bytes(), &ch)

	// Schedule daily report at 09:00 UTC.
	repRec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/notify/reports", aliceTok, map[string]any{
		"name":         "Morning Digest",
		"scope":        "personal",
		"frequency":    "daily",
		"hour":         9,
		"tz":           "UTC",
		"include_cost": true,
		"locale":       "en",
		"channel_ids":  []string{ch.ID},
	})
	if repRec.Code != http.StatusCreated {
		t.Fatalf("create report failed: %d %s", repRec.Code, repRec.Body.String())
	}
	var rep protocol.ReportScheduleDTO
	_ = json.Unmarshal(repRec.Body.Bytes(), &rep)

	// Insert usage on Dec 15 (yesterday relative to Dec 16) with project/session hashes.
	env.addDeviceUsage(t, aliceTok, protocol.UsageRecordDTO{
		Tool: "claude-code", Model: "claude-sonnet-4-5-20250929",
		InputTokens: 50_000, OutputTokens: 10_000, CacheReadTokens: 20_000,
		ProjectHash: protocol.HashOneWay("/secret/repo"),
		SessionHash: protocol.HashOneWay("sess-secret"),
		RecordedAt:  time.Date(2026, 12, 15, 14, 0, 0, 0, time.UTC),
	})

	// Before scheduled hour (08:30 UTC on Dec 16) -> must NOT send.
	n := &notifier{
		app:     env.app,
		pricing: env.pricingSvc,
		sender:  notify.NewSender(true),
		now:     func() time.Time { return time.Date(2026, 12, 16, 8, 30, 0, 0, time.UTC) },
	}
	n.runOnce(context.Background())
	mu.Lock()
	if len(rawBodies) != 0 {
		t.Fatalf("expected 0 reports before scheduled hour, got %d", len(rawBodies))
	}
	mu.Unlock()

	// Immediate send-now works without advancing last_period.
	sendNowRec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/notify/reports/"+rep.ID+"/send", aliceTok, nil)
	if sendNowRec.Code != http.StatusOK {
		t.Fatalf("send report now status=%d body=%s", sendNowRec.Code, sendNowRec.Body.String())
	}
	mu.Lock()
	if len(rawBodies) != 1 {
		t.Fatalf("expected 1 report after send-now, got %d", len(rawBodies))
	}
	mu.Unlock()

	// Missed 09:00, now 11:15 UTC on Dec 16 -> backfills once within the period.
	n.now = func() time.Time { return time.Date(2026, 12, 16, 11, 15, 0, 0, time.UTC) }
	n.runOnce(context.Background())
	// Running again at 12:00 UTC -> must NOT send a duplicate for Dec 15.
	n.now = func() time.Time { return time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC) }
	n.runOnce(context.Background())

	mu.Lock()
	defer mu.Unlock()
	if len(rawBodies) != 2 {
		t.Fatalf("expected 2 total deliveries (1 send-now + 1 scheduled), got %d", len(rawBodies))
	}
	payload := rawBodies[1]
	if !strings.Contains(payload, `"event":"report.daily"`) || !strings.Contains(payload, `"total_tokens":80000`) {
		t.Fatalf("unexpected report payload: %s", payload)
	}
	for _, forbidden := range []string{"alice-report@example.com", "project_hash", "session_hash", protocol.HashOneWay("/secret/repo"), protocol.HashOneWay("sess-secret")} {
		if strings.Contains(payload, forbidden) {
			t.Fatalf("report payload leaked forbidden value %q: %s", forbidden, payload)
		}
	}
}

func TestNotificationHardeningRegressions(t *testing.T) {
	t.Setenv("TOKENPULSE_NOTIFY_ALLOW_PRIVATE", "true")
	t.Setenv("TOKENPULSE_RATE_LIMIT", "false")
	env := newTestEnv(t)

	_, aliceTok := env.createUser(t, "alice-harden@example.com", "member", "core", true)

	inFlight := make(chan struct{})
	release := make(chan struct{})
	var mu sync.Mutex
	var bodies []string
	var blockOnce sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		blockOnce.Do(func() {
			close(inFlight)
			<-release
		})
		mu.Lock()
		bodies = append(bodies, string(b))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	// 1. Concurrent PATCH during in-flight budget alert delivery must NOT be overwritten.
	chRec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/notify/channels", aliceTok, map[string]any{
		"name": "Original Channel",
		"type": "webhook",
		"url":  srv.URL + "/hook",
	})
	var ch protocol.NotificationChannelDTO
	_ = json.Unmarshal(chRec.Body.Bytes(), &ch)

	bRec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/notify/budgets", aliceTok, map[string]any{
		"name":        "Original Budget",
		"scope":       "personal",
		"metric":      "tokens",
		"period":      "day",
		"limit":       1000,
		"thresholds":  []int{80},
		"tz":          "UTC",
		"channel_ids": []string{ch.ID},
	})
	var budget protocol.BudgetDTO
	_ = json.Unmarshal(bRec.Body.Bytes(), &budget)

	day := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	env.addDeviceUsage(t, aliceTok, protocol.UsageRecordDTO{
		Tool: "claude-code", Model: "custom-unpriced-model-xyz",
		InputTokens: 900, OutputTokens: 0, RecordedAt: day.Add(-5 * time.Minute),
	})

	n := &notifier{
		app:     env.app,
		pricing: env.pricingSvc,
		sender:  notify.NewSender(true),
		now:     func() time.Time { return day },
	}
	done := make(chan struct{})
	go func() {
		n.runOnce(context.Background())
		close(done)
	}()

	<-inFlight
	patchBudget := env.doJSON(t, http.MethodPatch, "/api/tokenpulse/notify/budgets/"+budget.ID, aliceTok, map[string]any{
		"name":    "Renamed Budget",
		"enabled": false,
	})
	if patchBudget.Code != http.StatusOK {
		t.Fatalf("concurrent budget patch failed: %d %s", patchBudget.Code, patchBudget.Body.String())
	}
	patchCh := env.doJSON(t, http.MethodPatch, "/api/tokenpulse/notify/channels/"+ch.ID, aliceTok, map[string]any{
		"name": "Renamed Channel",
	})
	if patchCh.Code != http.StatusOK {
		t.Fatalf("concurrent channel patch failed: %d %s", patchCh.Code, patchCh.Body.String())
	}
	close(release)
	<-done

	gotBudget, err := env.app.FindRecordById("budgets", budget.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotBudget.GetString("name") != "Renamed Budget" || gotBudget.GetBool("enabled") {
		t.Fatalf("concurrent budget edit was overwritten: name=%q enabled=%v", gotBudget.GetString("name"), gotBudget.GetBool("enabled"))
	}
	if gotBudget.GetInt("alert_level") != 80 {
		t.Fatalf("expected alert_level=80, got %d", gotBudget.GetInt("alert_level"))
	}
	gotCh, err := env.app.FindRecordById("notification_channels", ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotCh.GetString("name") != "Renamed Channel" || gotCh.GetString("last_status") != "ok" {
		t.Fatalf("concurrent channel edit or status failed: name=%q status=%q", gotCh.GetString("name"), gotCh.GetString("last_status"))
	}

	// 2. Budget linked only to disabled channels must record last_error when threshold is crossed.
	disChRec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/notify/channels", aliceTok, map[string]any{
		"name":    "Disabled Hook",
		"type":    "webhook",
		"url":     srv.URL + "/disabled",
		"enabled": false,
	})
	var disCh protocol.NotificationChannelDTO
	_ = json.Unmarshal(disChRec.Body.Bytes(), &disCh)

	b2Rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/notify/budgets", aliceTok, map[string]any{
		"name":        "Disabled Channel Budget",
		"scope":       "personal",
		"metric":      "tokens",
		"period":      "day",
		"limit":       1000,
		"thresholds":  []int{80},
		"tz":          "UTC",
		"channel_ids": []string{disCh.ID},
	})
	var b2 protocol.BudgetDTO
	_ = json.Unmarshal(b2Rec.Body.Bytes(), &b2)
	n.runOnce(context.Background())

	gotB2, err := env.app.FindRecordById("budgets", b2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotB2.GetString("last_error") != "no enabled notification channels linked" {
		t.Fatalf("expected disabled-channel error on budget, got %q", gotB2.GetString("last_error"))
	}

	// 3. Report for unpriced model marks cost_unavailable=true, and changing report scope resets last_period.
	repRec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/notify/reports", aliceTok, map[string]any{
		"name":         "Unpriced Digest",
		"scope":        "personal",
		"frequency":    "daily",
		"hour":         9,
		"tz":           "UTC",
		"include_cost": true,
		"locale":       "en",
		"channel_ids":  []string{ch.ID},
	})
	var rep protocol.ReportScheduleDTO
	_ = json.Unmarshal(repRec.Body.Bytes(), &rep)

	nextDay := day.AddDate(0, 0, 1) // Dec 17 10:00 UTC -> summarizes Dec 16 (unpriced model usage)
	n.now = func() time.Time { return nextDay }
	n.runOnce(context.Background())

	mu.Lock()
	if len(bodies) != 2 {
		mu.Unlock()
		t.Fatalf("expected 2 webhook deliveries (budget + report), got %d", len(bodies))
	}
	repPayload := bodies[1]
	mu.Unlock()
	if !strings.Contains(repPayload, `"cost_unavailable":true`) || !strings.Contains(repPayload, `N/A (unpriced)`) {
		t.Fatalf("expected unpriced cost marker in report payload: %s", repPayload)
	}

	// Changing report scope from personal -> team resets last_period so it can send again for the same day.
	patchRep := env.doJSON(t, http.MethodPatch, "/api/tokenpulse/notify/reports/"+rep.ID, aliceTok, map[string]any{
		"scope":      "team",
		"team_group": "core",
	})
	if patchRep.Code != http.StatusOK {
		t.Fatalf("patch report scope failed: %d %s", patchRep.Code, patchRep.Body.String())
	}
	n.runOnce(context.Background())
	mu.Lock()
	totalBodies := len(bodies)
	mu.Unlock()
	if totalBodies != 3 {
		t.Fatalf("expected report to re-send after scope change reset last_period, got %d deliveries", totalBodies)
	}
}

func assertBreakdownSlicesEqual(t *testing.T, label string, got, want []protocol.BreakdownItem) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s length mismatch: got %d (%+v), want %d (%+v)", label, len(got), got, len(want), want)
	}
	for i := range got {
		g, w := got[i], want[i]
		if g.Key != w.Key || g.Label != w.Label ||
			g.InputTokens != w.InputTokens || g.OutputTokens != w.OutputTokens ||
			g.CacheReadTokens != w.CacheReadTokens || g.CacheWriteTokens != w.CacheWriteTokens ||
			g.TotalTokens != w.TotalTokens || g.RecordCount != w.RecordCount ||
			g.CostUnavailable != w.CostUnavailable ||
			math.Abs(g.CostUSD-w.CostUSD) > 1e-9 ||
			math.Abs(g.CacheSavingsUSD-w.CacheSavingsUSD) > 1e-9 {
			t.Fatalf("%s[%d] mismatch:\n got=%+v\nwant=%+v", label, i, g, w)
		}
	}
}

func assertDimensionSeriesEqual(t *testing.T, label string, got, want []protocol.DimensionSeries) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s length mismatch: got %d, want %d", label, len(got), len(want))
	}
	for i := range got {
		if got[i].Key != want[i].Key || got[i].Label != want[i].Label || len(got[i].Points) != len(want[i].Points) {
			t.Fatalf("%s[%d] header mismatch:\n got=%+v\nwant=%+v", label, i, got[i], want[i])
		}
		for j := range got[i].Points {
			gp, wp := got[i].Points[j], want[i].Points[j]
			if gp.Timestamp != wp.Timestamp || gp.TotalTokens != wp.TotalTokens ||
				gp.CostUnavailable != wp.CostUnavailable || math.Abs(gp.CostUSD-wp.CostUSD) > 1e-9 {
				t.Fatalf("%s[%d].Points[%d] mismatch:\n got=%+v\nwant=%+v", label, i, j, gp, wp)
			}
		}
	}
}

func TestConsolidatedAnalyticsQueryEquivalence(t *testing.T) {
	env := newTestEnv(t)
	if err := env.pricingSvc.SeedDefaults(); err != nil {
		t.Fatalf("SeedDefaults: %v", err)
	}

	adminUser, adminTok := env.createUser(t, "equiv-admin@example.com", "admin", "core", true)
	memberUser, memberTok := env.createUser(t, "equiv-member@example.com", "member", "core", true)

	createDevice := func(tok, name string) (string, string) {
		rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", tok, protocol.CreateDeviceRequest{Name: name})
		if rec.Code != http.StatusCreated {
			t.Fatalf("create device %s: %d %s", name, rec.Code, rec.Body.String())
		}
		var out protocol.CreateDeviceResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.DeviceID, out.DeviceToken
	}
	devA1, devA1Tok := createDevice(adminTok, "admin-dev-1")
	_, devA2Tok := createDevice(adminTok, "admin-dev-2")
	_, devM1Tok := createDevice(memberTok, "member-dev-1")
	_, _ = adminUser, memberUser

	now := time.Now().UTC().Truncate(time.Hour)
	oldBase := now.AddDate(0, 0, -45) // Will be pruned into usage_hourly_rollups.
	recentBase := now.Add(-26 * time.Hour)
	zeroCost := 0.0
	explicitCost := 0.25

	ingest := func(devTok string, records []protocol.UsageRecordDTO) {
		rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/ingest", devTok, protocol.IngestBatchRequest{Records: records})
		if rec.Code != http.StatusOK {
			t.Fatalf("ingest failed: %d %s", rec.Code, rec.Body.String())
		}
		var resp protocol.IngestBatchResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || resp.Accepted != len(records) {
			t.Fatalf("unexpected ingest resp: %+v err=%v", resp, err)
		}
	}

	// 8 distinct tools and 8+ distinct models (including canonical aliases + unpriced + reported zero cost)
	// across both archived (>30d) and retained (<30d) windows.
	ingest(devA1Tok, []protocol.UsageRecordDTO{
		{DedupKey: "eq-old-1", Tool: "tool-1", Model: "claude-sonnet-4", InputTokens: 5000, OutputTokens: 1000, CacheReadTokens: 2000, CacheWriteTokens: 500, RecordedAt: oldBase},
		{DedupKey: "eq-old-2", Tool: "tool-2", Model: "anthropic/claude-sonnet-4", InputTokens: 4000, OutputTokens: 800, CacheReadTokens: 1500, RecordedAt: oldBase.Add(2 * time.Hour)},
		{DedupKey: "eq-rec-1", Tool: "tool-1", Model: "claude-sonnet-4-20250514", InputTokens: 3000, OutputTokens: 700, CacheReadTokens: 1200, CostUSD: &explicitCost, RecordedAt: recentBase},
		{DedupKey: "eq-rec-2", Tool: "tool-3", Model: "gpt-4o", InputTokens: 2500, OutputTokens: 600, CacheReadTokens: 900, RecordedAt: recentBase.Add(1 * time.Hour)},
		{DedupKey: "eq-rec-3", Tool: "tool-4", Model: "gpt-4.1", InputTokens: 2000, OutputTokens: 500, CacheReadTokens: 400, RecordedAt: recentBase.Add(2 * time.Hour)},
		{DedupKey: "eq-rec-4", Tool: "tool-5", Model: "gemini-2.5-pro", InputTokens: 1800, OutputTokens: 400, CacheReadTokens: 300, RecordedAt: recentBase.Add(3 * time.Hour)},
		// Explicitly reported $0 cost.
		{DedupKey: "eq-rec-5", Tool: "tool-6", Model: "deepseek-chat", InputTokens: 1500, OutputTokens: 300, CostUSD: &zeroCost, RecordedAt: recentBase.Add(4 * time.Hour)},
		// Unpriced model with zero cost -> should trigger CostUnavailable=true.
		{DedupKey: "eq-rec-6", Tool: "tool-7", Model: "unpriced-custom-alpha", InputTokens: 1200, OutputTokens: 200, RecordedAt: recentBase.Add(5 * time.Hour)},
		// 8th tool & 8th model -> triggers __other__ bucketing in both toolTimeseries and modelTimeseries.
		{DedupKey: "eq-rec-7", Tool: "tool-8", Model: "unpriced-custom-beta", InputTokens: 900, OutputTokens: 100, RecordedAt: recentBase.Add(6 * time.Hour)},
	})
	ingest(devA2Tok, []protocol.UsageRecordDTO{
		{DedupKey: "eq-a2-1", Tool: "tool-1", Model: "claude-opus-4", InputTokens: 3500, OutputTokens: 900, CacheReadTokens: 2500, RecordedAt: recentBase.Add(2 * time.Hour)},
		{DedupKey: "eq-a2-2", Tool: "tool-2", Model: "o3", InputTokens: 2200, OutputTokens: 500, CacheReadTokens: 600, RecordedAt: recentBase.Add(3 * time.Hour)},
	})
	ingest(devM1Tok, []protocol.UsageRecordDTO{
		{DedupKey: "eq-m1-old", Tool: "tool-3", Model: "claude-sonnet-4", InputTokens: 2800, OutputTokens: 600, CacheReadTokens: 1000, RecordedAt: oldBase.Add(1 * time.Hour)},
		{DedupKey: "eq-m1-rec", Tool: "tool-4", Model: "gpt-4o-mini", InputTokens: 1600, OutputTokens: 400, CacheReadTokens: 500, RecordedAt: recentBase.Add(4 * time.Hour)},
	})

	// Force one retained priced record to cost_usd=0, cost_reported=0 to exercise zero-cost fallback estimation.
	if _, err := env.app.DB().NewQuery("UPDATE usage_records SET cost_usd = 0, cost_reported = 0 WHERE dedup_key = 'eq-a2-1'").Execute(); err != nil {
		t.Fatalf("force zero cost: %v", err)
	}
	// Prune records older than 30 days so we have a true hybrid archive + retained window.
	deleted, err := migrations.PruneExpiredUsageRecords(context.Background(), env.app, 30)
	if err != nil || deleted != 3 {
		t.Fatalf("PruneExpiredUsageRecords: deleted=%d err=%v, want 3", deleted, err)
	}

	ctx := context.Background()
	_, hasArchive, err := rollupCoverage(ctx, env.app)
	if err != nil || !hasArchive {
		t.Fatalf("expected hasArchive=true, got %v err=%v", hasArchive, err)
	}

	verifyWindow := func(name string, win analyticsWindow) {
		t.Helper()
		scope := analyticsScope{
			app:      env.app,
			pricing:  env.pricingSvc,
			where:    "1=1",
			params:   dbx.Params{},
			archived: hasArchive,
			rhythm:   true,
			now:      now.Add(time.Minute),
		}
		where, params := buildRangeWhere(scope.where, scope.params, win.from, win.to)
		archived, err := scope.hasArchiveIn(ctx, win)
		if err != nil {
			t.Fatalf("%s hasArchiveIn: %v", name, err)
		}
		scope.archived = archived
		bucketWin := win
		if bucketWin.from.IsZero() {
			earliest, err := queryEarliestRecordedAt(ctx, env.app, scope.usageSource(win, params), where, params)
			if err != nil {
				t.Fatalf("%s earliest: %v", name, err)
			}
			bucketWin.from = earliest.UTC().Truncate(time.Hour)
		}
		bucketExpr, wholeHours := bucketWin.bucketSQL()
		source := scope.periodSource(win, params, archived && wholeHours)

		// Compare queryMultiBreakdown vs individual legacy SQL queries.
		multi, err := queryMultiBreakdown(ctx, env.app, source, where, params, true)
		if err != nil {
			t.Fatalf("%s queryMultiBreakdown: %v", name, err)
		}
		wantModel, err := queryBreakdown(ctx, env.app, source, "model", where, params)
		if err != nil {
			t.Fatalf("%s queryBreakdown(model): %v", name, err)
		}
		wantTool, err := queryBreakdown(ctx, env.app, source, "tool", where, params)
		if err != nil {
			t.Fatalf("%s queryBreakdown(tool): %v", name, err)
		}
		wantOwner, err := queryBreakdown(ctx, env.app, source, "owner", where, params)
		if err != nil {
			t.Fatalf("%s queryBreakdown(owner): %v", name, err)
		}
		wantDevice, err := queryDeviceAgg(ctx, env.app, source, where, params)
		if err != nil {
			t.Fatalf("%s queryDeviceAgg: %v", name, err)
		}

		assertBreakdownSlicesEqual(t, name+"/byModel", multi.byModel, wantModel)
		assertBreakdownSlicesEqual(t, name+"/byTool", multi.byTool, wantTool)
		assertBreakdownSlicesEqual(t, name+"/byOwner", multi.byOwner, wantOwner)
		if len(multi.byDevice) != len(wantDevice) {
			t.Fatalf("%s byDevice len=%d want=%d", name, len(multi.byDevice), len(wantDevice))
		}
		for devID, wd := range wantDevice {
			gd, ok := multi.byDevice[devID]
			if !ok || gd.TotalTokens != wd.TotalTokens || math.Abs(gd.CostUSD-wd.CostUSD) > 1e-9 {
				t.Fatalf("%s byDevice[%s] mismatch: got=%+v want=%+v", name, devID, gd, wd)
			}
		}

		// Verify cache savings computed in Go matches SQL-grouped (tool, owner, model) cache_read_tokens.
		gotToolSav, gotOwnerSav, _ := computeCacheReadSavings(env.pricingSvc, multi.cacheReadRows)
		var expectedCacheRows []struct {
			Tool            string `db:"tool"`
			Owner           string `db:"owner"`
			Model           string `db:"model"`
			CacheReadTokens int64  `db:"cache_read_tokens"`
		}
		cacheQ := `SELECT
			CASE WHEN tool = '' THEN 'unknown' ELSE tool END AS tool,
			CASE WHEN owner = '' THEN 'unknown' ELSE owner END AS owner,
			CASE WHEN model = '' THEN 'unknown' ELSE model END AS model,
			COALESCE(SUM(cache_read_tokens), 0) AS cache_read_tokens
			FROM ` + source + ` WHERE ` + where + ` AND cache_read_tokens > 0 GROUP BY tool, owner, model`
		if err := env.app.DB().NewQuery(cacheQ).Bind(params).All(&expectedCacheRows); err != nil {
			t.Fatalf("%s expected cache savings SQL: %v", name, err)
		}
		wantToolSav := map[string]float64{}
		wantOwnerSav := map[string]float64{}
		for _, r := range expectedCacheRows {
			s := env.pricingSvc.CalculateCacheSavings(r.Model, r.CacheReadTokens)
			if s > 0 {
				wantToolSav[r.Tool] += s
				wantOwnerSav[r.Owner] += s
			}
		}
		if len(gotToolSav) != len(wantToolSav) || len(gotOwnerSav) != len(wantOwnerSav) {
			t.Fatalf("%s cache savings map len mismatch: tool=%v vs %v, owner=%v vs %v", name, gotToolSav, wantToolSav, gotOwnerSav, wantOwnerSav)
		}
		for k, wv := range wantToolSav {
			if math.Abs(gotToolSav[k]-wv) > 1e-9 {
				t.Fatalf("%s toolSavings[%s]=%v want=%v", name, k, gotToolSav[k], wv)
			}
		}
		for k, wv := range wantOwnerSav {
			if math.Abs(gotOwnerSav[k]-wv) > 1e-9 {
				t.Fatalf("%s ownerSavings[%s]=%v want=%v", name, k, gotOwnerSav[k], wv)
			}
		}

		// Compare queryCombinedTimeseries vs individual queryTimeseries + queryDimensionTimeseries.
		toolKeys := make([]string, 0, len(multi.byTool))
		for _, item := range multi.byTool {
			toolKeys = append(toolKeys, item.Key)
		}
		topTools, hasOtherTool := selectTopSeriesKeys(toolKeys)
		mergedModels := mergeModelBreakdown(multi.byModel)
		modelKeys := make([]string, 0, len(mergedModels))
		for _, item := range mergedModels {
			modelKeys = append(modelKeys, item.Key)
		}
		topModels, hasOtherModel := selectTopSeriesKeys(modelKeys)

		gotTS, gotToolTS, gotModelTS, err := queryCombinedTimeseries(
			ctx, env.app, source, where, params, bucketExpr,
			toolKeys, topTools, hasOtherTool,
			modelKeys, topModels, hasOtherModel,
		)
		if err != nil {
			t.Fatalf("%s queryCombinedTimeseries: %v", name, err)
		}
		wantTS, err := queryTimeseries(ctx, env.app, source, where, params, bucketExpr)
		if err != nil {
			t.Fatalf("%s queryTimeseries: %v", name, err)
		}
		wantToolTS, err := queryDimensionTimeseries(ctx, env.app, source, "tool", where, params, bucketExpr, toolKeys, topTools, hasOtherTool, false)
		if err != nil {
			t.Fatalf("%s queryDimensionTimeseries(tool): %v", name, err)
		}
		wantModelTS, err := queryDimensionTimeseries(ctx, env.app, source, "model", where, params, bucketExpr, modelKeys, topModels, hasOtherModel, true)
		if err != nil {
			t.Fatalf("%s queryDimensionTimeseries(model): %v", name, err)
		}
		if len(gotTS) != len(wantTS) {
			t.Fatalf("%s timeseries len=%d want=%d", name, len(gotTS), len(wantTS))
		}
		for i := range gotTS {
			if gotTS[i].Timestamp != wantTS[i].Timestamp ||
				gotTS[i].InputTokens != wantTS[i].InputTokens ||
				gotTS[i].OutputTokens != wantTS[i].OutputTokens ||
				gotTS[i].CacheReadTokens != wantTS[i].CacheReadTokens ||
				gotTS[i].CacheWriteTokens != wantTS[i].CacheWriteTokens ||
				gotTS[i].TotalTokens != wantTS[i].TotalTokens ||
				math.Abs(gotTS[i].CostUSD-wantTS[i].CostUSD) > 1e-9 {
				t.Fatalf("%s timeseries[%d] mismatch:\n got=%+v\nwant=%+v", name, i, gotTS[i], wantTS[i])
			}
		}
		assertDimensionSeriesEqual(t, name+"/toolTimeseries", gotToolTS, wantToolTS)
		assertDimensionSeriesEqual(t, name+"/modelTimeseries", gotModelTS, wantModelTS)

		// Also run full queryPeriod and verify zero-cost fallback, __other__ presence, and cache savings.
		stats, err := scope.queryPeriod(ctx, win, true)
		if err != nil {
			t.Fatalf("%s queryPeriod: %v", name, err)
		}
		if !stats.hasOtherTool || !stats.hasOtherModel {
			t.Fatalf("%s expected __other__ bucketing for >7 tools and models, got hasOtherTool=%v hasOtherModel=%v", name, stats.hasOtherTool, stats.hasOtherModel)
		}
		if stats.kpi.CacheSavingsUSD <= 0 {
			t.Fatalf("%s expected positive KPI CacheSavingsUSD, got %v", name, stats.kpi.CacheSavingsUSD)
		}
		// Verify zero-cost fallback estimated claude-opus-4 (which had cost_usd=0 forced) and marked unpriced-custom-alpha CostUnavailable.
		foundOpus := false
		foundUnpriced := false
		for _, m := range stats.byModel {
			if m.Key == "claude-opus-4" {
				foundOpus = true
				if m.CostUSD <= 0 || m.CostUnavailable {
					t.Fatalf("%s expected zero-cost fallback cost > 0 for claude-opus-4, got %+v", name, m)
				}
			}
			if m.Key == "unpriced-custom-alpha" {
				foundUnpriced = true
				if m.CostUSD != 0 || !m.CostUnavailable {
					t.Fatalf("%s expected CostUnavailable=true for unpriced-custom-alpha, got %+v", name, m)
				}
			}
		}
		if !foundOpus || !foundUnpriced {
			t.Fatalf("%s missing expected models in byModel: opus=%v unpriced=%v", name, foundOpus, foundUnpriced)
		}
		if stats.byDevice[devA1].TotalTokens <= 0 {
			t.Fatalf("%s expected positive tokens for devA1", name)
		}
	}

	verifyWindow("recent-raw-window", analyticsWindow{
		from:     now.Add(-7 * 24 * time.Hour),
		to:       now.Add(time.Minute),
		location: time.UTC,
	})
	verifyWindow("archive-hybrid-window", analyticsWindow{
		from:     time.Time{},
		to:       now.Add(time.Minute),
		location: time.UTC,
	})
}

func TestAnalyticsFilterOptionsCacheAndInvalidation(t *testing.T) {
	env := newTestEnv(t)

	aliceUser, aliceTok := env.createUser(t, "cache-alice@example.com", "member", "alpha", false)
	_, bobTok := env.createUser(t, "cache-bob@example.com", "member", "beta", false)

	createDev := func(tok, name string) (string, string) {
		rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", tok, protocol.CreateDeviceRequest{Name: name})
		if rec.Code != http.StatusCreated {
			t.Fatalf("create device %s: %d %s", name, rec.Code, rec.Body.String())
		}
		var out protocol.CreateDeviceResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out.DeviceID, out.DeviceToken
	}
	aliceDevID, aliceDevTok := createDev(aliceTok, "alice-box")
	_, bobDevTok := createDev(bobTok, "bob-box")

	now := time.Now().UTC().Add(-10 * time.Minute)
	if rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/ingest", aliceDevTok, protocol.IngestBatchRequest{
		Records: []protocol.UsageRecordDTO{
			{DedupKey: "cache-a1", Tool: "claude-code", Model: "claude-sonnet-4", InputTokens: 100, OutputTokens: 50, RecordedAt: now},
		},
	}); rec.Code != http.StatusOK {
		t.Fatalf("alice ingest: %d %s", rec.Code, rec.Body.String())
	}
	if rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/ingest", bobDevTok, protocol.IngestBatchRequest{
		Records: []protocol.UsageRecordDTO{
			{DedupKey: "cache-b1", Tool: "codex", Model: "gpt-4o", InputTokens: 100, OutputTokens: 50, RecordedAt: now},
		},
	}); rec.Code != http.StatusOK {
		t.Fatalf("bob ingest: %d %s", rec.Code, rec.Body.String())
	}

	getFilters := func(tok string) protocol.FilterOptions {
		rec := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=30d&tz=UTC", tok, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("analytics: %d %s", rec.Code, rec.Body.String())
		}
		var resp protocol.AnalyticsResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		return resp.Filters
	}

	// 1. Prime caches for alice and bob; verify owner visibility isolation.
	aliceF := getFilters(aliceTok)
	bobF := getFilters(bobTok)
	if !slices.Equal(aliceF.Tools, []string{"claude-code"}) || !slices.Equal(aliceF.Models, []string{"claude-sonnet-4"}) {
		t.Fatalf("unexpected initial alice filters: %+v", aliceF)
	}
	if !slices.Equal(bobF.Tools, []string{"codex"}) || !slices.Equal(bobF.Models, []string{"gpt-4o"}) {
		t.Fatalf("unexpected initial bob filters: %+v", bobF)
	}

	// 2. Insert a row directly into SQLite (bypassing /ingest) and verify cache hit returns stale cached options.
	urCol, err := env.app.FindCollectionByNameOrId("usage_records")
	if err != nil {
		t.Fatal(err)
	}
	directRec := core.NewRecord(urCol)
	directRec.Set("dedup_key", "cache-direct-sql")
	directRec.Set("device", aliceDevID)
	directRec.Set("owner", aliceUser.Id)
	directRec.Set("tool", "direct-sql-tool")
	directRec.Set("model", "direct-sql-model")
	directRec.Set("input_tokens", 10)
	directRec.Set("recorded_at", now)
	if err := env.app.Save(directRec); err != nil {
		t.Fatal(err)
	}
	aliceCached := getFilters(aliceTok)
	if !slices.Equal(aliceCached.Tools, []string{"claude-code"}) {
		t.Fatalf("expected cache hit returning [claude-code], got %v", aliceCached.Tools)
	}

	// 3. Duplicate-only /ingest (accepted == 0) must NOT invalidate the cache.
	dupRec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/ingest", aliceDevTok, protocol.IngestBatchRequest{
		Records: []protocol.UsageRecordDTO{
			{DedupKey: "cache-a1", Tool: "claude-code", Model: "claude-sonnet-4", InputTokens: 100, OutputTokens: 50, RecordedAt: now},
		},
	})
	if dupRec.Code != http.StatusOK {
		t.Fatalf("dup ingest: %d %s", dupRec.Code, dupRec.Body.String())
	}
	aliceStillCached := getFilters(aliceTok)
	if !slices.Equal(aliceStillCached.Tools, []string{"claude-code"}) {
		t.Fatalf("duplicate-only ingest should not invalidate filter cache, got %v", aliceStillCached.Tools)
	}

	// 4. New accepted /ingest (accepted > 0) MUST invalidate the cache immediately.
	newRec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/ingest", aliceDevTok, protocol.IngestBatchRequest{
		Records: []protocol.UsageRecordDTO{
			{DedupKey: "cache-a2", Tool: "cursor", Model: "gpt-4o", InputTokens: 50, OutputTokens: 25, RecordedAt: now},
		},
	})
	if newRec.Code != http.StatusOK {
		t.Fatalf("new ingest: %d %s", newRec.Code, newRec.Body.String())
	}
	aliceRefreshed := getFilters(aliceTok)
	if !slices.Equal(aliceRefreshed.Tools, []string{"claude-code", "cursor", "direct-sql-tool"}) {
		t.Fatalf("expected invalidated filter cache to return refreshed tools, got %v", aliceRefreshed.Tools)
	}

	// 5. DELETE /devices/{id} MUST invalidate the cache immediately.
	delRec := env.doJSON(t, http.MethodDelete, "/api/tokenpulse/devices/"+aliceDevID, aliceTok, nil)
	if delRec.Code != http.StatusNoContent {
		t.Fatalf("delete device: %d %s", delRec.Code, delRec.Body.String())
	}
	aliceAfterDel := getFilters(aliceTok)
	if len(aliceAfterDel.Tools) != 0 || len(aliceAfterDel.Models) != 0 {
		t.Fatalf("expected empty filters after device deletion, got tools=%v models=%v", aliceAfterDel.Tools, aliceAfterDel.Models)
	}

	// 6. Verify singleflight coalescing and generation guard on analyticsFilterCache directly.
	c := newAnalyticsFilterCache(time.Minute, 2)
	key1 := analyticsFilterCacheKey{appScope: profileCacheAppScope(env.app), visibilityOwnersKey: "u1", hasArchive: false}
	started1 := make(chan struct{})
	release1 := make(chan struct{})
	var calls int
	var mu sync.Mutex
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		got, err := c.getOrLoad(context.Background(), key1, func(context.Context) (analyticsFilterOptions, error) {
			mu.Lock()
			calls++
			mu.Unlock()
			close(started1)
			<-release1
			return analyticsFilterOptions{tools: []string{"coalesced-tool"}}, nil
		})
		if err != nil || !slices.Equal(got.tools, []string{"coalesced-tool"}) {
			t.Errorf("caller 1 unexpected result: got=%+v err=%v", got, err)
		}
	}()
	<-started1
	// Second concurrent caller joins the in-flight call (or cached entry once released) without invoking loader again.
	wg.Add(1)
	go func() {
		defer wg.Done()
		got, err := c.getOrLoad(context.Background(), key1, func(context.Context) (analyticsFilterOptions, error) {
			mu.Lock()
			calls++
			mu.Unlock()
			return analyticsFilterOptions{tools: []string{"duplicate-loader"}}, nil
		})
		if err != nil || !slices.Equal(got.tools, []string{"coalesced-tool"}) {
			t.Errorf("caller 2 unexpected result: got=%+v err=%v", got, err)
		}
	}()
	close(release1)
	wg.Wait()
	if calls != 1 {
		t.Fatalf("expected singleflight loader to run once, ran %d times", calls)
	}

	// Generation guard: invalidation while a load is in flight must prevent stale data from being stored.
	key2 := analyticsFilterCacheKey{appScope: profileCacheAppScope(env.app), visibilityOwnersKey: "u2", hasArchive: false}
	started2 := make(chan struct{})
	release2 := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, err := c.getOrLoad(context.Background(), key2, func(context.Context) (analyticsFilterOptions, error) {
			close(started2)
			<-release2
			return analyticsFilterOptions{tools: []string{"stale-tool"}}, nil
		})
		if err != nil {
			t.Errorf("generation-guard getOrLoad error: %v", err)
		}
	}()
	<-started2
	c.invalidateApp(env.app)
	close(release2)
	wg.Wait()
	c.mu.Lock()
	_, cached := c.entries[key2]
	c.mu.Unlock()
	if cached {
		t.Fatalf("generation guard failed: stale in-flight load was stored after invalidation")
	}
}

func TestAnalyticsWeakETagAndConditional304(t *testing.T) {
	env := newTestEnv(t)
	_, aliceTok := env.createUser(t, "etag-alice@example.com", "member", "", false)

	createRec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", aliceTok, protocol.CreateDeviceRequest{Name: "etag-dev"})
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create device: %d %s", createRec.Code, createRec.Body.String())
	}
	var dev protocol.CreateDeviceResponse
	_ = json.Unmarshal(createRec.Body.Bytes(), &dev)

	now := time.Now().UTC().Add(-15 * time.Minute)
	if rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/ingest", dev.DeviceToken, protocol.IngestBatchRequest{
		Records: []protocol.UsageRecordDTO{
			{DedupKey: "etag-1", Tool: "claude-code", Model: "claude-sonnet-4", InputTokens: 500, OutputTokens: 200, CacheReadTokens: 12345, RecordedAt: now},
			{DedupKey: "etag-1b", Tool: "codex", Model: "gpt-4o", InputTokens: 300, OutputTokens: 100, CacheReadTokens: 54321, RecordedAt: now.Add(time.Second)},
			{DedupKey: "etag-1c", Tool: "cursor", Model: "claude-opus-4", InputTokens: 400, OutputTokens: 150, CacheReadTokens: 67890, RecordedAt: now.Add(2 * time.Second)},
			{DedupKey: "etag-1d", Tool: "gemini-cli", Model: "gemini-2.5-pro", InputTokens: 250, OutputTokens: 100, CacheReadTokens: 98765, RecordedAt: now.Add(3 * time.Second)},
		},
	}); rec.Code != http.StatusOK {
		t.Fatalf("ingest: %d %s", rec.Code, rec.Body.String())
	}

	doAnalytics := func(path, ifNoneMatch string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+aliceTok)
		if ifNoneMatch != "" {
			req.Header.Set("If-None-Match", ifNoneMatch)
		}
		rec := httptest.NewRecorder()
		env.handler.ServeHTTP(rec, req)
		return rec
	}

	isWeak16HexETag := func(tag string) bool {
		if len(tag) != 20 || !strings.HasPrefix(tag, `W/"`) || !strings.HasSuffix(tag, `"`) {
			return false
		}
		for _, ch := range tag[3:19] {
			if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f')) {
				return false
			}
		}
		return true
	}

	// 1. Initial GET returns 200 with Cache-Control: no-store, Vary: Authorization, and weak 16-hex ETag.
	r1 := doAnalytics("/api/tokenpulse/analytics?range=30d&tz=UTC", "")
	if r1.Code != http.StatusOK {
		t.Fatalf("initial analytics status=%d body=%s", r1.Code, r1.Body.String())
	}
	var initial protocol.AnalyticsResponse
	if err := json.Unmarshal(r1.Body.Bytes(), &initial); err != nil {
		t.Fatalf("decode initial analytics: %v", err)
	}
	if got := r1.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("expected Cache-Control=no-store, got %q", got)
	}
	if got := r1.Header().Get("Vary"); !strings.Contains(got, "Authorization") {
		t.Fatalf("expected Vary to contain Authorization, got %q", got)
	}
	etag1 := r1.Header().Get("ETag")
	if !isWeak16HexETag(etag1) {
		t.Fatalf("expected weak 16-hex ETag W/\"<16-hex>\", got %q", etag1)
	}

	// Sleep briefly so wall-clock milliseconds advance (simulating rolling-window poll).
	time.Sleep(5 * time.Millisecond)

	// 2. Repeated conditional GETs with matching weak ETag -> deterministic 304 Not Modified every time
	// (guards against map-iteration float64 ULP drift in cache savings / cost sums).
	for attempt := 0; attempt < 15; attempt++ {
		r2 := doAnalytics("/api/tokenpulse/analytics?range=30d&tz=UTC", etag1)
		if r2.Code != http.StatusNotModified {
			t.Fatalf("attempt %d: expected 304 Not Modified on matching ETag %q, got %d (ETag=%q)", attempt, etag1, r2.Code, r2.Header().Get("ETag"))
		}
		if r2.Body.Len() != 0 {
			t.Fatalf("attempt %d: expected empty body on 304, got %d bytes", attempt, r2.Body.Len())
		}
		if r2.Header().Get("ETag") != etag1 || r2.Header().Get("Cache-Control") != "no-store" || !strings.Contains(r2.Header().Get("Vary"), "Authorization") {
			t.Fatalf("attempt %d: unexpected 304 headers: ETag=%q Cache-Control=%q Vary=%q", attempt, r2.Header().Get("ETag"), r2.Header().Get("Cache-Control"), r2.Header().Get("Vary"))
		}
	}

	// 3. RFC 9110 weak comparison: strong form of same opaque tag, comma-separated list, and wildcard '*'.
	strongTag := strings.TrimPrefix(etag1, "W/")
	for _, hdr := range []string{
		strongTag,
		`W/"0000000000000000", ` + etag1 + `, "ffffffffffffffff"`,
		`*`,
	} {
		rec := doAnalytics("/api/tokenpulse/analytics?range=30d&tz=UTC", hdr)
		if rec.Code != http.StatusNotModified || rec.Body.Len() != 0 {
			t.Fatalf("If-None-Match=%q: expected 304 empty body, got status=%d len=%d", hdr, rec.Code, rec.Body.Len())
		}
	}

	// 4. Non-matching and malformed lowercase 'w/' tags must return 200 OK.
	for _, hdr := range []string{
		`W/"0000000000000000"`,
		`w/` + strongTag,
	} {
		rec := doAnalytics("/api/tokenpulse/analytics?range=30d&tz=UTC", hdr)
		if rec.Code != http.StatusOK || rec.Body.Len() == 0 {
			t.Fatalf("If-None-Match=%q: expected 200 with body, got status=%d len=%d", hdr, rec.Code, rec.Body.Len())
		}
	}

	// 5. Rolling partial range (range=today, where burn_rate_tokens_per_hour & period.to tick) also returns 304.
	today1 := doAnalytics("/api/tokenpulse/analytics?range=today&tz=UTC", "")
	if today1.Code != http.StatusOK {
		t.Fatalf("today initial: %d", today1.Code)
	}
	todayETag := today1.Header().Get("ETag")
	time.Sleep(5 * time.Millisecond)
	today2 := doAnalytics("/api/tokenpulse/analytics?range=today&tz=UTC", todayETag)
	if today2.Code != http.StatusNotModified {
		t.Fatalf("expected 304 for rolling range=today, got %d", today2.Code)
	}

	// 6. After new data is ingested, old ETag returns 200 OK with a new ETag and updated totals.
	if rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/ingest", dev.DeviceToken, protocol.IngestBatchRequest{
		Records: []protocol.UsageRecordDTO{
			{DedupKey: "etag-2", Tool: "claude-code", Model: "claude-sonnet-4", InputTokens: 300, OutputTokens: 100, RecordedAt: now.Add(time.Minute)},
		},
	}); rec.Code != http.StatusOK {
		t.Fatalf("second ingest: %d %s", rec.Code, rec.Body.String())
	}
	r3 := doAnalytics("/api/tokenpulse/analytics?range=30d&tz=UTC", etag1)
	if r3.Code != http.StatusOK {
		t.Fatalf("expected 200 after new ingest, got %d", r3.Code)
	}
	etag2 := r3.Header().Get("ETag")
	if !isWeak16HexETag(etag2) || etag2 == etag1 {
		t.Fatalf("expected new distinct ETag after ingest: old=%q new=%q", etag1, etag2)
	}
	var updated protocol.AnalyticsResponse
	if err := json.Unmarshal(r3.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode updated analytics: %v", err)
	}
	if updated.KPI.TotalTokens != initial.KPI.TotalTokens+400 {
		t.Fatalf("expected updated TotalTokens=%d, got %d", initial.KPI.TotalTokens+400, updated.KPI.TotalTokens)
	}
}

func TestProjectAliasesSyncAndExport(t *testing.T) {
	env := newTestEnv(t)

	alice, aliceTok := env.createUser(t, "alias-alice@example.com", "member", "core", true)
	_, bobTok := env.createUser(t, "alias-bob@example.com", "member", "core", true)

	// Allow self-view on users collection to verify Hidden: true on PocketBase generic records API.
	usersCol, err := env.app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatal(err)
	}
	selfRule := "id = @request.auth.id"
	usersCol.ViewRule = &selfRule
	if err := env.app.Save(usersCol); err != nil {
		t.Fatal(err)
	}

	const (
		hash1 = "1111111111111111"
		hash2 = "2222222222222222"
		hash3 = "3333333333333333"
		hash4 = "4444444444444444"
		hash5 = "5555555555555555"
	)

	getProfile := func(tok string) protocol.UserProfileDTO {
		t.Helper()
		rec := env.doJSON(t, http.MethodGet, "/api/tokenpulse/me", tok, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /me: %d %s", rec.Code, rec.Body.String())
		}
		var out protocol.UserProfileDTO
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	// 1. Initial GET /me has no project_aliases.
	if initProf := getProfile(aliceTok); len(initProf.ProjectAliases) != 0 {
		t.Fatalf("expected empty initial project_aliases, got %+v", initProf.ProjectAliases)
	}

	// 2. PATCH /me sets & trims aliases.
	patch1 := env.doJSON(t, http.MethodPatch, "/api/tokenpulse/me", aliceTok, protocol.UpdateProfileRequest{
		ProjectAliases: map[string]string{
			hash1: "  tokenpulse  ",
			hash2: "monorepo",
		},
	})
	if patch1.Code != http.StatusOK {
		t.Fatalf("PATCH /me #1: %d %s", patch1.Code, patch1.Body.String())
	}
	var prof1 protocol.UserProfileDTO
	_ = json.Unmarshal(patch1.Body.Bytes(), &prof1)
	if len(prof1.ProjectAliases) != 2 || prof1.ProjectAliases[hash1] != "tokenpulse" || prof1.ProjectAliases[hash2] != "monorepo" {
		t.Fatalf("unexpected aliases after patch #1: %+v", prof1.ProjectAliases)
	}

	// 3. Incremental merge + delete via "" + name-only patch preserves aliases.
	patch2 := env.doJSON(t, http.MethodPatch, "/api/tokenpulse/me", aliceTok, protocol.UpdateProfileRequest{
		ProjectAliases: map[string]string{
			hash1: "",
			hash3: "monorepo",
			hash4: "=SUM(A1)",
		},
	})
	if patch2.Code != http.StatusOK {
		t.Fatalf("PATCH /me #2: %d %s", patch2.Code, patch2.Body.String())
	}
	newName := "Alice Dev"
	patch3 := env.doJSON(t, http.MethodPatch, "/api/tokenpulse/me", aliceTok, protocol.UpdateProfileRequest{
		Name: &newName,
	})
	if patch3.Code != http.StatusOK {
		t.Fatalf("PATCH /me #3: %d %s", patch3.Code, patch3.Body.String())
	}
	profAfter := getProfile(aliceTok)
	if profAfter.Name != "Alice Dev" || len(profAfter.ProjectAliases) != 3 ||
		profAfter.ProjectAliases[hash1] != "" ||
		profAfter.ProjectAliases[hash2] != "monorepo" ||
		profAfter.ProjectAliases[hash3] != "monorepo" ||
		profAfter.ProjectAliases[hash4] != "=SUM(A1)" {
		t.Fatalf("unexpected profile after merge/delete/name patch: %+v", profAfter)
	}

	// 4. Validation errors return 400 and leave stored aliases intact.
	tooManyShared := make(map[string]string, protocol.MaxProjectsPerAlias+1)
	for i := 0; i < protocol.MaxProjectsPerAlias+1; i++ {
		tooManyShared[strings.Repeat("a", 12)+strconv.FormatInt(int64(1000+i), 10)] = "crowded"
	}
	tooManyTotal := make(map[string]string, protocol.MaxProjectAliases+1)
	for i := 0; i < protocol.MaxProjectAliases+1; i++ {
		tooManyTotal[strings.Repeat("b", 12)+strconv.FormatInt(int64(1000+i), 10)] = "p-" + strconv.Itoa(i)
	}
	for name, badPatch := range map[string]map[string]string{
		"bad hash":          {"not-a-valid-hash": "app"},
		"bad hash delete":   {"UPPERCASE0123456": ""},
		"control newline":   {hash2: "line1\nline2"},
		"control del":       {hash2: "bad\x7fname"},
		"too long runes":    {hash2: strings.Repeat("项", protocol.MaxProjectAliasLen+1)},
		"too many per name": tooManyShared,
		"too many total":    tooManyTotal,
	} {
		rec := env.doJSON(t, http.MethodPatch, "/api/tokenpulse/me", aliceTok, protocol.UpdateProfileRequest{
			ProjectAliases: badPatch,
		})
		if rec.Code != http.StatusBadRequest {
			t.Errorf("case %q: expected 400, got %d body=%s", name, rec.Code, rec.Body.String())
		}
	}
	if checkProf := getProfile(aliceTok); len(checkProf.ProjectAliases) != 3 {
		t.Fatalf("failed patches mutated stored aliases: %+v", checkProf.ProjectAliases)
	}

	// 5. PocketBase generic users record API MUST NOT expose hidden project_aliases field.
	pbRec := env.doJSON(t, http.MethodGet, "/api/collections/users/records/"+alice.Id, aliceTok, nil)
	if pbRec.Code != http.StatusOK {
		t.Fatalf("GET users record: %d %s", pbRec.Code, pbRec.Body.String())
	}
	if strings.Contains(pbRec.Body.String(), "project_aliases") || strings.Contains(pbRec.Body.String(), "monorepo") {
		t.Fatalf("PocketBase generic users API leaked hidden project_aliases: %s", pbRec.Body.String())
	}

	// 6. Cross-user isolation: Bob (same team_group + share_team_view=true) does not see Alice's aliases.
	if bobProf := getProfile(bobTok); len(bobProf.ProjectAliases) != 0 {
		t.Fatalf("bob should not see alice's project_aliases: %+v", bobProf.ProjectAliases)
	}

	// 7. Ingest usage with aliased (shared & formula), unaliased, and unknown project hashes, then check JSON & CSV export.
	devRec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", aliceTok, protocol.CreateDeviceRequest{Name: "alias-dev"})
	if devRec.Code != http.StatusCreated {
		t.Fatalf("create device: %d %s", devRec.Code, devRec.Body.String())
	}
	var dev protocol.CreateDeviceResponse
	_ = json.Unmarshal(devRec.Body.Bytes(), &dev)

	now := time.Now().UTC().Add(-10 * time.Minute)
	if rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/ingest", dev.DeviceToken, protocol.IngestBatchRequest{
		Records: []protocol.UsageRecordDTO{
			{DedupKey: "pa-1", Tool: "claude-code", Model: "claude-sonnet-4", InputTokens: 500, ProjectHash: hash2, RecordedAt: now},
			{DedupKey: "pa-2", Tool: "claude-code", Model: "claude-sonnet-4", InputTokens: 400, ProjectHash: hash3, RecordedAt: now.Add(time.Second)},
			{DedupKey: "pa-3", Tool: "claude-code", Model: "claude-sonnet-4", InputTokens: 300, ProjectHash: hash4, RecordedAt: now.Add(2 * time.Second)},
			{DedupKey: "pa-4", Tool: "claude-code", Model: "claude-sonnet-4", InputTokens: 200, ProjectHash: hash5, RecordedAt: now.Add(3 * time.Second)},
			{DedupKey: "pa-5", Tool: "claude-code", Model: "claude-sonnet-4", InputTokens: 100, ProjectHash: "", RecordedAt: now.Add(4 * time.Second)},
		},
	}); rec.Code != http.StatusOK {
		t.Fatalf("ingest: %d %s", rec.Code, rec.Body.String())
	}

	// Alice JSON export: ByProject keeps 16-hex Key and populates readable alias in Label.
	jsonRec := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics/export?format=json&range=30d&tz=UTC", aliceTok, nil)
	if jsonRec.Code != http.StatusOK {
		t.Fatalf("alice JSON export: %d %s", jsonRec.Code, jsonRec.Body.String())
	}
	var exported protocol.AnalyticsResponse
	if err := json.Unmarshal(jsonRec.Body.Bytes(), &exported); err != nil {
		t.Fatal(err)
	}
	labelByKey := make(map[string]string, len(exported.ByProject))
	for _, p := range exported.ByProject {
		labelByKey[p.Key] = p.Label
	}
	if labelByKey[hash2] != "monorepo" || labelByKey[hash3] != "monorepo" || labelByKey[hash4] != "=SUM(A1)" ||
		labelByKey[hash5] != "proj:"+hash5[:8] || labelByKey["unknown"] != "unknown" {
		t.Fatalf("unexpected JSON export ByProject labels: %+v", labelByKey)
	}

	// Alice CSV export: project section between tool and device, disambiguated shared alias, sanitized formula cell.
	csvRec := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics/export?format=csv&range=30d&tz=UTC", aliceTok, nil)
	if csvRec.Code != http.StatusOK {
		t.Fatalf("alice CSV export: %d %s", csvRec.Code, csvRec.Body.String())
	}
	csvText := strings.TrimPrefix(csvRec.Body.String(), "\xef\xbb\xbf")
	csvRows, err := csv.NewReader(strings.NewReader(csvText)).ReadAll()
	if err != nil {
		t.Fatalf("parse CSV: %v", err)
	}
	toolIdx, firstProjIdx, lastProjIdx, devIdx := -1, -1, -1, -1
	projKeys := make([]string, 0)
	for i, row := range csvRows {
		if len(row) < 2 {
			continue
		}
		switch row[0] {
		case "tool":
			toolIdx = i
		case "project":
			if firstProjIdx == -1 {
				firstProjIdx = i
			}
			lastProjIdx = i
			projKeys = append(projKeys, row[1])
		case "device":
			if devIdx == -1 {
				devIdx = i
			}
		}
	}
	if toolIdx < 0 || firstProjIdx <= toolIdx || devIdx <= lastProjIdx {
		t.Fatalf("expected project rows between tool and device sections: tool=%d proj=[%d..%d] device=%d", toolIdx, firstProjIdx, lastProjIdx, devIdx)
	}
	wantProjKeys := []string{
		"monorepo (" + hash2[:8] + ")",
		"monorepo (" + hash3[:8] + ")",
		"'=SUM(A1)",
		"proj:" + hash5[:8],
		"unknown",
	}
	if !slices.Equal(projKeys, wantProjKeys) {
		t.Fatalf("CSV project keys = %v, want %v", projKeys, wantProjKeys)
	}

	// Bob (teammate with shared team view) export MUST NOT contain Alice's private aliases.
	bobCSV := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics/export?format=csv&range=30d&tz=UTC", bobTok, nil)
	if bobCSV.Code != http.StatusOK {
		t.Fatalf("bob CSV export: %d %s", bobCSV.Code, bobCSV.Body.String())
	}
	if strings.Contains(bobCSV.Body.String(), "monorepo") || strings.Contains(bobCSV.Body.String(), "SUM(A1)") {
		t.Fatalf("bob CSV export leaked alice's project aliases: %s", bobCSV.Body.String())
	}

	// Guest mode: MUST NOT receive any project rows or aliases, and /me remains 401.
	t.Setenv("TOKENPULSE_PUBLIC_READONLY", "true")
	if r := env.doJSON(t, http.MethodGet, "/api/tokenpulse/me", "", nil); r.Code != http.StatusUnauthorized {
		t.Fatalf("guest GET /me expected 401, got %d", r.Code)
	}
	if r := env.doJSON(t, http.MethodPatch, "/api/tokenpulse/me", "", protocol.UpdateProfileRequest{ProjectAliases: map[string]string{hash1: "x"}}); r.Code != http.StatusUnauthorized {
		t.Fatalf("guest PATCH /me expected 401, got %d", r.Code)
	}
	guestCSV := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics/export?format=csv&range=30d&tz=UTC", "", nil)
	if guestCSV.Code != http.StatusOK {
		t.Fatalf("guest CSV export: %d %s", guestCSV.Code, guestCSV.Body.String())
	}
	if strings.Contains(guestCSV.Body.String(), "\nproject,") || strings.Contains(guestCSV.Body.String(), "monorepo") || strings.Contains(guestCSV.Body.String(), "SUM(A1)") {
		t.Fatalf("guest CSV export leaked project section or aliases: %s", guestCSV.Body.String())
	}
	guestJSON := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics/export?format=json&range=30d&tz=UTC", "", nil)
	if guestJSON.Code != http.StatusOK {
		t.Fatalf("guest JSON export: %d %s", guestJSON.Code, guestJSON.Body.String())
	}
	var guestOut protocol.AnalyticsResponse
	if err := json.Unmarshal(guestJSON.Body.Bytes(), &guestOut); err != nil {
		t.Fatal(err)
	}
	if len(guestOut.ByProject) != 0 || strings.Contains(guestJSON.Body.String(), "monorepo") {
		t.Fatalf("guest JSON export leaked projects/aliases: %s", guestJSON.Body.String())
	}
}

func TestAnalyticsMultiDimensionFilters(t *testing.T) {
	env := newTestEnv(t)

	_, adminTok := env.createUser(t, "multi-admin@example.com", "admin", "core", true)
	alice, aliceTok := env.createUser(t, "multi-alice@example.com", "member", "alpha", true)
	bob, bobTok := env.createUser(t, "multi-bob@example.com", "member", "beta", true)
	carol, carolTok := env.createUser(t, "multi-carol@example.com", "member", "gamma", true)

	createDev := func(tok, name, group string, tags []string) (string, string) {
		rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", tok, protocol.CreateDeviceRequest{
			Name:      name,
			GroupName: group,
			Tags:      tags,
		})
		if rec.Code != http.StatusCreated {
			t.Fatalf("create device %s: %d %s", name, rec.Code, rec.Body.String())
		}
		var out protocol.CreateDeviceResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out.DeviceID, out.DeviceToken
	}

	devAlice, devAliceTok := createDev(aliceTok, "alice-mac", "workstations", []string{"macos", "laptop"})
	devBob, devBobTok := createDev(bobTok, "bob-gpu", "servers", []string{"linux", "gpu"})
	devCarol, devCarolTok := createDev(carolTok, "carol-box", "qa-lab", []string{"windows"})

	now := time.Now().UTC().Add(-10 * time.Minute)
	const sessHash = "0123456789abcdef"
	ingest := func(devTok string, recs []protocol.UsageRecordDTO) {
		rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/ingest", devTok, protocol.IngestBatchRequest{Records: recs})
		if rec.Code != http.StatusOK {
			t.Fatalf("ingest: %d %s", rec.Code, rec.Body.String())
		}
	}
	ingest(devAliceTok, []protocol.UsageRecordDTO{
		{DedupKey: "mf-a1", Tool: "claude-code", Model: "claude-sonnet-4-20250514", InputTokens: 100, SessionHash: sessHash, RecordedAt: now},
		{DedupKey: "mf-a2", Tool: "codex", Model: "gpt-4o", InputTokens: 200, RecordedAt: now.Add(time.Second)},
	})
	ingest(devBobTok, []protocol.UsageRecordDTO{
		{DedupKey: "mf-b1", Tool: "claude-code", Model: "anthropic/claude-sonnet-4", InputTokens: 300, RecordedAt: now.Add(2 * time.Second)},
		{DedupKey: "mf-b2", Tool: "cursor", Model: "gemini-2.5-pro", InputTokens: 400, RecordedAt: now.Add(3 * time.Second)},
	})
	ingest(devCarolTok, []protocol.UsageRecordDTO{
		{DedupKey: "mf-c1", Tool: "gemini-cli", Model: "deepseek-chat", InputTokens: 500, RecordedAt: now.Add(4 * time.Second)},
	})

	getAnalytics := func(query string) protocol.AnalyticsResponse {
		t.Helper()
		rec := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=30d&tz=UTC&"+query, adminTok, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET analytics (%s): %d %s", query, rec.Code, rec.Body.String())
		}
		var out protocol.AnalyticsResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	// 1. Multi-tool OR: claude-code (100+300) + codex (200) = 600.
	if resp := getAnalytics("tool=claude-code,codex"); resp.KPI.TotalTokens != 600 || len(resp.ByTool) != 2 {
		t.Fatalf("multi-tool filter: tokens=%d byTool=%+v, want 600 & 2 tools", resp.KPI.TotalTokens, resp.ByTool)
	}

	// 2. Multi-model canonical expansion: claude-sonnet-4 (100+300) + gpt-4o (200) = 600.
	if resp := getAnalytics("model=claude-sonnet-4,gpt-4o"); resp.KPI.TotalTokens != 600 || len(resp.ByModel) != 2 {
		t.Fatalf("multi-model filter: tokens=%d byModel=%+v, want 600 & 2 models", resp.KPI.TotalTokens, resp.ByModel)
	}

	// 3. Multi-device OR: devAlice (300) + devCarol (500) = 800, 2 devices in ByDevice.
	if resp := getAnalytics("device=" + devAlice + "," + devCarol); resp.KPI.TotalTokens != 800 || len(resp.ByDevice) != 2 || len(resp.ByOwner) != 2 {
		t.Fatalf("multi-device filter: tokens=%d devices=%d owners=%d, want 800/2/2", resp.KPI.TotalTokens, len(resp.ByDevice), len(resp.ByOwner))
	}

	// 4. Multi-owner OR: alice (300) + bob (700) = 1000, excludes carol.
	if resp := getAnalytics("owner=" + alice.Id + "," + bob.Id); resp.KPI.TotalTokens != 1000 || len(resp.ByOwner) != 2 || len(resp.ByDevice) != 2 {
		t.Fatalf("multi-owner filter: tokens=%d owners=%d devices=%d, want 1000/2/2", resp.KPI.TotalTokens, len(resp.ByOwner), len(resp.ByDevice))
	}

	// 5. Multi-group case-insensitive union (device group_name "WORKSTATIONS" + user team_group "BETA"): alice (300) + bob (700) = 1000.
	if resp := getAnalytics("group=WORKSTATIONS,BETA"); resp.KPI.TotalTokens != 1000 || len(resp.ByDevice) != 2 {
		t.Fatalf("multi-group filter: tokens=%d devices=%d, want 1000/2", resp.KPI.TotalTokens, len(resp.ByDevice))
	}

	// 6. Multi-tag case-insensitive union ("MACOS" + "GPU"): alice (300) + bob (700) = 1000.
	if resp := getAnalytics("tag=MACOS,GPU"); resp.KPI.TotalTokens != 1000 || len(resp.ByDevice) != 2 {
		t.Fatalf("multi-tag filter: tokens=%d devices=%d, want 1000/2", resp.KPI.TotalTokens, len(resp.ByDevice))
	}

	// 7. Cross-dimension AND + within-dimension OR:
	// (tool IN {claude-code, cursor}) AND (device IN {devAlice, devBob}) AND (model IN {claude-sonnet-4, gemini-2.5-pro})
	// Matches: mf-a1 (100), mf-b1 (300), mf-b2 (400) = 800 (excludes mf-a2 codex/gpt-4o and mf-c1 carol).
	combinedQ := "tool=claude-code,cursor&device=" + devAlice + "," + devBob + "&model=claude-sonnet-4,gemini-2.5-pro"
	if resp := getAnalytics(combinedQ); resp.KPI.TotalTokens != 800 || resp.KPI.RecordCount != 3 {
		t.Fatalf("cross-dimension filter: tokens=%d records=%d, want 800/3", resp.KPI.TotalTokens, resp.KPI.RecordCount)
	}

	// 8. Export (JSON & CSV) inherits multi-select filtering and matches KPI totals.
	expJSON := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics/export?format=json&range=30d&tz=UTC&"+combinedQ, adminTok, nil)
	if expJSON.Code != http.StatusOK {
		t.Fatalf("multi-filter JSON export: %d %s", expJSON.Code, expJSON.Body.String())
	}
	var expData protocol.AnalyticsResponse
	if err := json.Unmarshal(expJSON.Body.Bytes(), &expData); err != nil || expData.KPI.TotalTokens != 800 {
		t.Fatalf("multi-filter JSON export mismatch: tokens=%d err=%v", expData.KPI.TotalTokens, err)
	}
	expCSV := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics/export?format=csv&range=30d&tz=UTC&"+combinedQ, adminTok, nil)
	if expCSV.Code != http.StatusOK || !strings.Contains(expCSV.Body.String(), "kpi,total,800,0,0,0,800,") {
		t.Fatalf("multi-filter CSV export mismatch: %d %s", expCSV.Code, expCSV.Body.String())
	}

	// 9. ETag + 304 Not Modified works deterministically with multi-select query.
	r1 := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=30d&tz=UTC&"+combinedQ, adminTok, nil)
	etag := r1.Header().Get("ETag")
	req304 := httptest.NewRequest(http.MethodGet, "/api/tokenpulse/analytics?range=30d&tz=UTC&"+combinedQ, nil)
	req304.Header.Set("Authorization", "Bearer "+adminTok)
	req304.Header.Set("If-None-Match", etag)
	rec304 := httptest.NewRecorder()
	env.handler.ServeHTTP(rec304, req304)
	if rec304.Code != http.StatusNotModified {
		t.Fatalf("multi-filter conditional GET expected 304, got %d", rec304.Code)
	}

	// 10. Session drilldown requires exact cardinality 1 for device and tool.
	if r := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=30d&tz=UTC&session="+sessHash+"&device="+devAlice+"&tool=claude-code", adminTok, nil); r.Code != http.StatusOK {
		t.Fatalf("valid single-device single-tool session filter expected 200, got %d %s", r.Code, r.Body.String())
	}
	for name, badSessionQ := range map[string]string{
		"multi-tool":   "session=" + sessHash + "&device=" + devAlice + "&tool=claude-code,codex",
		"multi-device": "session=" + sessHash + "&device=" + devAlice + "," + devBob + "&tool=claude-code",
	} {
		if r := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=30d&tz=UTC&"+badSessionQ, adminTok, nil); r.Code != http.StatusBadRequest {
			t.Errorf("session %s expected 400, got %d body=%s", name, r.Code, r.Body.String())
		}
	}

	// 11. Validation 400 errors: >16 items, >128 byte item, empty segments, duplicate query keys.
	seventeen := make([]string, 17)
	for i := range seventeen {
		seventeen[i] = "t" + strconv.Itoa(i)
	}
	for name, badQ := range map[string]string{
		"over 16 items":     "tool=" + strings.Join(seventeen, ","),
		"over 128 bytes":    "model=" + strings.Repeat("m", 129),
		"trailing comma":    "tool=claude-code,",
		"leading comma":     "tool=,claude-code",
		"double comma":      "tool=claude-code,,codex",
		"duplicate param":   "tool=claude-code&tool=codex",
		"bad owner segment": "owner=" + alice.Id + ",",
	} {
		if r := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=30d&tz=UTC&"+badQ, adminTok, nil); r.Code != http.StatusBadRequest {
			t.Errorf("validation %q expected 400, got %d body=%s", name, r.Code, r.Body.String())
		}
	}
	_ = carol
}

func TestM4ChannelsMonthlyReportsAndDeviceAlerts(t *testing.T) {
	env := newTestEnv(t)

	_, adminTok := env.createUser(t, "m4-admin@example.com", "admin", "core", true)
	_, aliceTok := env.createUser(t, "m4-alice@example.com", "member", "core", true)
	_, bobTok := env.createUser(t, "m4-bob@example.com", "member", "core", true)

	// 1. WeCom / DingTalk / Discord channel creation & secret/chat_id sanitization.
	wecomRec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/notify/channels", aliceTok, map[string]any{
		"name":    "WeCom Ops",
		"type":    protocol.NotifyChannelWeCom,
		"url":     "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=abcdef1234567890",
		"secret":  "should-be-cleared",
		"chat_id": "ignored",
	})
	if wecomRec.Code != http.StatusCreated {
		t.Fatalf("create wecom channel: %d %s", wecomRec.Code, wecomRec.Body.String())
	}
	var wecomDTO protocol.NotificationChannelDTO
	_ = json.Unmarshal(wecomRec.Body.Bytes(), &wecomDTO)
	if wecomDTO.URLMasked != "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=****7890" || wecomDTO.SecretSet || wecomDTO.ChatID != "" {
		t.Fatalf("unexpected wecom DTO: %+v", wecomDTO)
	}

	dtRec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/notify/channels", aliceTok, map[string]any{
		"name":   "DingTalk Bot",
		"type":   protocol.NotifyChannelDingTalk,
		"url":    "https://oapi.dingtalk.com/robot/send?access_token=0123456789abcdef0123456789abcdef",
		"secret": "SEC-dingtalk-signing-key",
	})
	if dtRec.Code != http.StatusCreated {
		t.Fatalf("create dingtalk channel: %d %s", dtRec.Code, dtRec.Body.String())
	}
	var dtDTO protocol.NotificationChannelDTO
	_ = json.Unmarshal(dtRec.Body.Bytes(), &dtDTO)
	if dtDTO.URLMasked != "https://oapi.dingtalk.com/robot/send?access_token=****cdef" || !dtDTO.SecretSet {
		t.Fatalf("unexpected dingtalk DTO: %+v", dtDTO)
	}

	discRec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/notify/channels", aliceTok, map[string]any{
		"name":   "Discord Alerts",
		"type":   protocol.NotifyChannelDiscord,
		"url":    "https://discord.com/api/webhooks/123456789012345678/abcdefghijklmnopqrstuvwxyz987654",
		"secret": "should-be-cleared",
	})
	if discRec.Code != http.StatusCreated {
		t.Fatalf("create discord channel: %d %s", discRec.Code, discRec.Body.String())
	}
	var discDTO protocol.NotificationChannelDTO
	_ = json.Unmarshal(discRec.Body.Bytes(), &discDTO)
	if discDTO.URLMasked != "https://discord.com/…/****7654" || discDTO.SecretSet {
		t.Fatalf("unexpected discord DTO: %+v", discDTO)
	}

	// Capture webhook deliveries via local test server.
	var mu sync.Mutex
	var events []string
	var payloads []string
	failNext := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		shouldFail := failNext
		failNext = false
		if !shouldFail {
			events = append(events, r.Header.Get("X-TokenPulse-Event"))
			payloads = append(payloads, string(body))
		}
		mu.Unlock()
		if shouldFail {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	t.Setenv("TOKENPULSE_NOTIFY_ALLOW_PRIVATE", "true")
	whRec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/notify/channels", aliceTok, map[string]any{
		"name":    "Local Test Hook",
		"type":    protocol.NotifyChannelWebhook,
		"url":     srv.URL + "/hook",
		"enabled": true,
	})
	if whRec.Code != http.StatusCreated {
		t.Fatalf("create webhook channel: %d %s", whRec.Code, whRec.Body.String())
	}
	var whDTO protocol.NotificationChannelDTO
	_ = json.Unmarshal(whRec.Body.Bytes(), &whDTO)

	// 2. Monthly report schedule CRUD, due check, window calculation & deduplicated delivery.
	repRec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/notify/reports", aliceTok, map[string]any{
		"name":         "Monthly Digest",
		"scope":        protocol.NotifyScopePersonal,
		"frequency":    protocol.ReportFrequencyMonthly,
		"hour":         9,
		"month_day":    5,
		"tz":           "UTC",
		"include_cost": true,
		"locale":       "en",
		"channel_ids":  []string{whDTO.ID},
		"enabled":      true,
	})
	if repRec.Code != http.StatusCreated {
		t.Fatalf("create monthly report: %d %s", repRec.Code, repRec.Body.String())
	}
	var repDTO protocol.ReportScheduleDTO
	_ = json.Unmarshal(repRec.Body.Bytes(), &repDTO)
	if repDTO.Frequency != protocol.ReportFrequencyMonthly || repDTO.MonthDay != 5 {
		t.Fatalf("unexpected monthly report DTO: %+v", repDTO)
	}

	// Verify due boundary (Dec 5 08:59 -> not due; Dec 5 09:00 -> due; Dec 6 00:00 -> due).
	if isReportDue(protocol.ReportFrequencyMonthly, 9, 0, 5, time.UTC, time.Date(2026, 12, 5, 8, 59, 0, 0, time.UTC)) {
		t.Fatal("monthly report should not be due before configured hour on month_day")
	}
	if !isReportDue(protocol.ReportFrequencyMonthly, 9, 0, 5, time.UTC, time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)) {
		t.Fatal("monthly report should be due at configured hour on month_day")
	}
	if !isReportDue(protocol.ReportFrequencyMonthly, 9, 0, 5, time.UTC, time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)) {
		t.Fatal("monthly report should backfill after month_day within same month")
	}

	// Seed November usage for Alice and run notifier on Dec 5 09:00 UTC.
	env.addDeviceUsage(t, aliceTok, protocol.UsageRecordDTO{
		Tool: "claude-code", Model: "claude-sonnet-4", InputTokens: 2000, OutputTokens: 500,
		RecordedAt: time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC),
	})
	n := &notifier{
		app:     env.app,
		pricing: env.pricingSvc,
		sender:  notify.NewSender(true),
		now:     func() time.Time { return time.Date(2026, 12, 5, 8, 30, 0, 0, time.UTC) },
	}
	n.runOnce(context.Background())
	mu.Lock()
	if len(events) != 0 {
		mu.Unlock()
		t.Fatalf("expected 0 events before monthly due time, got %v", events)
	}
	mu.Unlock()

	n.now = func() time.Time { return time.Date(2026, 12, 5, 9, 5, 0, 0, time.UTC) }
	n.runOnce(context.Background())
	// Second run in the same month must be deduplicated.
	n.now = func() time.Time { return time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC) }
	n.runOnce(context.Background())
	mu.Lock()
	if len(events) != 1 || events[0] != "report.monthly" || !strings.Contains(payloads[0], `"period_key":"monthly:2026-11"`) || !strings.Contains(payloads[0], `"total_tokens":2500`) {
		mu.Unlock()
		t.Fatalf("unexpected monthly report delivery: events=%v payloads=%v", events, payloads)
	}
	events = nil
	payloads = nil
	mu.Unlock()

	// Disable monthly report so subsequent ticks only test device alerts.
	if r := env.doJSON(t, http.MethodPatch, "/api/tokenpulse/notify/reports/"+repDTO.ID, aliceTok, map[string]any{"enabled": false}); r.Code != http.StatusOK {
		t.Fatalf("disable report: %d", r.Code)
	}

	// 3. Device Alert CRUD, permission boundaries, and state machine.
	createDev := func(tok, name string) (string, string) {
		rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", tok, protocol.CreateDeviceRequest{Name: name})
		if rec.Code != http.StatusCreated {
			t.Fatalf("create device %s: %d %s", name, rec.Code, rec.Body.String())
		}
		var out protocol.CreateDeviceResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out.DeviceID, out.DeviceToken
	}
	aliceDevID, _ := createDev(aliceTok, "alice-laptop")
	neverSeenDevID, _ := createDev(aliceTok, "unactivated-dev")
	disabledDevID, _ := createDev(aliceTok, "disabled-dev")
	bobDevID, _ := createDev(bobTok, "bob-desktop")
	_ = neverSeenDevID

	// Scope & ownership guards.
	if r := env.doJSON(t, http.MethodPost, "/api/tokenpulse/notify/device-alerts", aliceTok, map[string]any{
		"name": "Global Forbidden", "scope": protocol.NotifyScopeGlobal, "offline_minutes": 15, "tz": "UTC", "locale": "en",
	}); r.Code != http.StatusForbidden {
		t.Fatalf("non-admin global device alert expected 403, got %d", r.Code)
	}
	if r := env.doJSON(t, http.MethodPost, "/api/tokenpulse/notify/device-alerts", adminTok, map[string]any{
		"name": "Team Disallowed", "scope": protocol.NotifyScopeTeam, "offline_minutes": 15, "tz": "UTC", "locale": "en",
	}); r.Code != http.StatusBadRequest {
		t.Fatalf("team scope device alert expected 400, got %d", r.Code)
	}
	if r := env.doJSON(t, http.MethodPost, "/api/tokenpulse/notify/device-alerts", aliceTok, map[string]any{
		"name": "Other User Device", "scope": protocol.NotifyScopePersonal, "device_ids": []string{bobDevID}, "offline_minutes": 15, "tz": "UTC", "locale": "en",
	}); r.Code != http.StatusBadRequest {
		t.Fatalf("personal device alert targeting bob's device expected 400, got %d", r.Code)
	}

	// Admin can create a global device alert targeting any device; delete afterward.
	adminAlertRec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/notify/device-alerts", adminTok, map[string]any{
		"name": "Admin Global Monitor", "scope": protocol.NotifyScopeGlobal, "device_ids": []string{bobDevID}, "offline_minutes": 10, "tz": "UTC", "locale": "en", "enabled": false,
	})
	if adminAlertRec.Code != http.StatusCreated {
		t.Fatalf("admin global device alert: %d %s", adminAlertRec.Code, adminAlertRec.Body.String())
	}
	var adminAlert protocol.DeviceAlertDTO
	_ = json.Unmarshal(adminAlertRec.Body.Bytes(), &adminAlert)
	if r := env.doJSON(t, http.MethodDelete, "/api/tokenpulse/notify/device-alerts/"+adminAlert.ID, adminTok, nil); r.Code != http.StatusNoContent {
		t.Fatalf("delete admin alert: %d", r.Code)
	}

	// Alice creates personal device alert monitoring all her active devices.
	alertRec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/notify/device-alerts", aliceTok, map[string]any{
		"name":                  "My Devices Guard",
		"scope":                 protocol.NotifyScopePersonal,
		"offline_minutes":       15,
		"notify_recovery":       true,
		"include_health_errors": true,
		"tz":                    "UTC",
		"locale":                "en",
		"channel_ids":           []string{whDTO.ID},
		"enabled":               true,
	})
	if alertRec.Code != http.StatusCreated {
		t.Fatalf("create alice device alert: %d %s", alertRec.Code, alertRec.Body.String())
	}
	var alertDTO protocol.DeviceAlertDTO
	_ = json.Unmarshal(alertRec.Body.Bytes(), &alertDTO)

	// List & patch verify CRUD roundtrip.
	if listRec := env.doJSON(t, http.MethodGet, "/api/tokenpulse/notify/device-alerts", aliceTok, nil); listRec.Code != http.StatusOK || !strings.Contains(listRec.Body.String(), alertDTO.ID) {
		t.Fatalf("list device alerts: %d %s", listRec.Code, listRec.Body.String())
	}

	baseTime := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	setDevState := func(id string, lastSeen time.Time, disabled bool, health *protocol.CollectionHealth, receivedAt time.Time) {
		var healthJSON string
		if health != nil {
			b, _ := json.Marshal(storedCollectionHealth{SentAt: receivedAt.UnixNano(), ReceivedAt: receivedAt, Health: health})
			healthJSON = string(b)
		}
		if _, err := env.app.DB().NewQuery(`UPDATE devices SET last_seen = {:ls}, offline = false, disabled = {:dis}, collection_health = {:ch} WHERE id = {:id}`).
			Bind(dbx.Params{"ls": lastSeen.UTC().Format(sqliteTimeLayout), "dis": disabled, "ch": healthJSON, "id": id}).Execute(); err != nil {
			t.Fatal(err)
		}
	}

	// Disabled device is 2 hours stale (must NEVER alert); alice-laptop is 10m stale (< 15m threshold -> no alert).
	setDevState(disabledDevID, baseTime.Add(-2*time.Hour), true, nil, time.Time{})
	setDevState(aliceDevID, baseTime.Add(-10*time.Minute), false, nil, time.Time{})
	n.now = func() time.Time { return baseTime }
	n.runOnce(context.Background())
	mu.Lock()
	if len(events) != 0 {
		mu.Unlock()
		t.Fatalf("expected 0 events below offline threshold / disabled / never-seen, got %v", events)
	}
	mu.Unlock()

	// At +20m with a transient webhook failure, state must NOT advance so the next tick retries.
	setDevState(aliceDevID, baseTime.Add(-20*time.Minute), false, nil, time.Time{})
	mu.Lock()
	failNext = true
	mu.Unlock()
	n.runOnce(context.Background())
	mu.Lock()
	if len(events) != 0 {
		mu.Unlock()
		t.Fatalf("expected 0 delivered events on forced failure, got %v", events)
	}
	mu.Unlock()

	// Retry succeeds -> fires device.offline ONCE; subsequent tick does not duplicate.
	n.runOnce(context.Background())
	n.runOnce(context.Background())
	mu.Lock()
	if len(events) != 1 || events[0] != "device.offline" {
		mu.Unlock()
		t.Fatalf("expected single device.offline event, got %v", events)
	}
	offlinePayload := payloads[0]
	events = nil
	payloads = nil
	mu.Unlock()
	if !strings.Contains(offlinePayload, "alice-laptop") || strings.Contains(offlinePayload, "m4-alice@example.com") {
		t.Fatalf("privacy/content check failed on offline payload: %s", offlinePayload)
	}

	// Device comes back online -> fires device.recovered ONCE.
	tRec := baseTime.Add(5 * time.Minute)
	healthySnap := &protocol.CollectionHealth{
		StartedAt: baseTime.Add(-time.Hour),
		Tools:     []protocol.ToolHealth{{Tool: protocol.ToolClaudeCode, Detected: true, Readable: true, Status: protocol.HealthOK}},
	}
	setDevState(aliceDevID, tRec.Add(-10*time.Second), false, healthySnap, tRec.Add(-10*time.Second))
	n.now = func() time.Time { return tRec }
	n.runOnce(context.Background())
	n.runOnce(context.Background())
	mu.Lock()
	if len(events) != 1 || events[0] != "device.recovered" {
		mu.Unlock()
		t.Fatalf("expected single device.recovered event, got %v", events)
	}
	events = nil
	payloads = nil
	mu.Unlock()

	// Persistent health anomaly 2-cycle anti-flap test:
	// Tick 1 (unhealthy) -> seen_count=1, no alert; Tick 2 (healthy) -> self-healed, reset, no alert!
	tH1 := tRec.Add(5 * time.Minute)
	badHealth := &protocol.CollectionHealth{
		StartedAt:      baseTime.Add(-time.Hour),
		UploadFailures: 3,
		Tools:          []protocol.ToolHealth{{Tool: protocol.ToolClaudeCode, Detected: true, Readable: false, Status: protocol.HealthReadError}},
	}
	setDevState(aliceDevID, tH1.Add(-5*time.Second), false, badHealth, tH1.Add(-5*time.Second))
	n.now = func() time.Time { return tH1 }
	n.runOnce(context.Background())
	mu.Lock()
	if len(events) != 0 {
		mu.Unlock()
		t.Fatalf("1st cycle of health error must not fire immediately, got %v", events)
	}
	mu.Unlock()

	tH2 := tH1.Add(5 * time.Minute)
	setDevState(aliceDevID, tH2.Add(-5*time.Second), false, healthySnap, tH2.Add(-5*time.Second))
	n.now = func() time.Time { return tH2 }
	n.runOnce(context.Background())
	mu.Lock()
	if len(events) != 0 {
		mu.Unlock()
		t.Fatalf("self-healed 1-cycle glitch must not fire alert, got %v", events)
	}
	mu.Unlock()

	// Two consecutive unhealthy ticks -> fires device.health_error ONCE on 2nd tick; 3rd tick deduped!
	tH3 := tH2.Add(5 * time.Minute)
	setDevState(aliceDevID, tH3.Add(-5*time.Second), false, badHealth, tH3.Add(-5*time.Second))
	n.now = func() time.Time { return tH3 }
	n.runOnce(context.Background()) // cycle 1
	mu.Lock()
	if len(events) != 0 {
		mu.Unlock()
		t.Fatalf("expected 0 events on 1st persistent cycle, got %v", events)
	}
	mu.Unlock()

	tH4 := tH3.Add(5 * time.Minute)
	badHealthIncreased := &protocol.CollectionHealth{
		StartedAt:      baseTime.Add(-time.Hour),
		UploadFailures: 4, // climbing count must still match "upload_failures>=3" signature
		Tools:          []protocol.ToolHealth{{Tool: protocol.ToolClaudeCode, Detected: true, Readable: false, Status: protocol.HealthReadError}},
	}
	setDevState(aliceDevID, tH4.Add(-5*time.Second), false, badHealthIncreased, tH4.Add(-5*time.Second))
	n.now = func() time.Time { return tH4 }
	n.runOnce(context.Background()) // cycle 2 -> fires!
	n.runOnce(context.Background()) // cycle 3 -> deduped!
	mu.Lock()
	if len(events) != 1 || events[0] != "device.health_error" {
		mu.Unlock()
		t.Fatalf("expected single device.health_error on 2nd consecutive cycle, got %v", events)
	}
	healthPayload := payloads[0]
	events = nil
	payloads = nil
	mu.Unlock()
	if !strings.Contains(healthPayload, "claude-code:read_error") || !strings.Contains(healthPayload, "upload_failures") || strings.Contains(healthPayload, "m4-alice@example.com") {
		t.Fatalf("unexpected health_error payload: %s", healthPayload)
	}

	// Health recovers -> fires device.health_recovered ONCE.
	tH5 := tH4.Add(5 * time.Minute)
	setDevState(aliceDevID, tH5.Add(-5*time.Second), false, healthySnap, tH5.Add(-5*time.Second))
	n.now = func() time.Time { return tH5 }
	n.runOnce(context.Background())
	n.runOnce(context.Background())
	mu.Lock()
	if len(events) != 1 || events[0] != "device.health_recovered" {
		mu.Unlock()
		t.Fatalf("expected single device.health_recovered event, got %v", events)
	}
	mu.Unlock()
}

func TestAnalyticsByToolModel(t *testing.T) {
	t.Setenv("TOKENPULSE_PUBLIC_READONLY", "true")
	env := newTestEnv(t)
	_, token := env.createUser(t, "matrix@example.invalid", "member", "core", true)
	now := time.Now().UTC().Add(-10 * time.Minute)
	env.addDeviceUsage(t, token,
		protocol.UsageRecordDTO{Tool: "claude-code", Model: "claude-sonnet-4-5-20250929", InputTokens: 1000, OutputTokens: 200, CacheReadTokens: 8000, RecordedAt: now},
		protocol.UsageRecordDTO{Tool: "claude-code", Model: "claude-sonnet-4-5", InputTokens: 500, OutputTokens: 100, CacheReadTokens: 2000, RecordedAt: now.Add(time.Minute)},
		protocol.UsageRecordDTO{Tool: "cursor", Model: "claude-sonnet-4-5", InputTokens: 2000, OutputTokens: 400, CacheReadTokens: 1000, RecordedAt: now.Add(2 * time.Minute)},
		protocol.UsageRecordDTO{Tool: "opencode", Model: "unpriced-local-model", InputTokens: 300, OutputTokens: 50, RecordedAt: now.Add(3 * time.Minute)},
	)

	check := func(authToken string) {
		t.Helper()
		resp := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=24h", authToken, nil)
		if resp.Code != http.StatusOK {
			t.Fatalf("analytics HTTP %d: %s", resp.Code, resp.Body.String())
		}
		var data protocol.AnalyticsResponse
		if err := json.Unmarshal(resp.Body.Bytes(), &data); err != nil {
			t.Fatalf("decode analytics: %v", err)
		}
		if len(data.ByToolModel) != 3 {
			t.Fatalf("expected 3 canonical (tool, model) pairs, got %d: %+v", len(data.ByToolModel), data.ByToolModel)
		}
		byPair := make(map[string]protocol.ToolModelBreakdown, len(data.ByToolModel))
		for _, item := range data.ByToolModel {
			byPair[item.Tool+"\x00"+item.Model] = item
		}
		cc := byPair["claude-code\x00claude-sonnet-4-5"]
		if cc.TotalTokens != 11800 || cc.CacheReadTokens != 10000 || cc.RecordCount != 2 || cc.CostUSD <= 0 || cc.CostUnavailable || cc.CacheSavingsUSD <= 0 {
			t.Fatalf("expected merged canonical claude-code pair with cost & cache savings, got %+v", cc)
		}
		cur := byPair["cursor\x00claude-sonnet-4-5"]
		if cur.TotalTokens != 3400 || cur.CacheReadTokens != 1000 || cur.RecordCount != 1 || cur.CostUSD <= 0 || cur.CostUnavailable || cur.CacheSavingsUSD <= 0 {
			t.Fatalf("expected cursor pair with cost & cache savings, got %+v", cur)
		}
		unpriced := byPair["opencode\x00unpriced-local-model"]
		if unpriced.TotalTokens != 350 || unpriced.CostUSD != 0 || !unpriced.CostUnavailable {
			t.Fatalf("expected unpriced pair with CostUnavailable=true, got %+v", unpriced)
		}
	}

	check(token)
	check("") // public read-only guest view also receives non-sensitive tool x model matrix
}

func TestFXSyncEndpointAndPublicConfig(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"result":"success","rates":{"CNY":7.18,"EUR":0.91,"JPY":152.5,"GBP":0.78,"HKD":7.77,"TWD":32.2}}`))
	}))
	defer upstream.Close()

	app, err := tests.NewTestApp(templateDataDir)
	if err != nil {
		t.Fatalf("NewTestApp: %v", err)
	}
	t.Cleanup(app.Cleanup)

	pricingSvc := pricing.NewService(app)
	updatesSvc := updates.NewService("0.4.4")
	updatesSvc.SetCheckEnabled(false)
	fxSvc := fx.NewService()
	fxSvc.SetSyncEnabled(true)
	fxSvc.SetURLs(upstream.URL, "")

	r, err := apis.NewRouter(app)
	if err != nil {
		t.Fatalf("NewRouter: %v", err)
	}
	Register(r, pricingSvc, updatesSvc, fxSvc)
	mux, err := r.BuildMux()
	if err != nil {
		t.Fatalf("BuildMux: %v", err)
	}
	env := &testEnv{app: app, handler: mux, pricingSvc: pricingSvc, updatesSvc: updatesSvc}
	_, userTok := env.createUser(t, "fx@example.invalid", "member", "", false)

	// Guest cannot trigger POST /api/tokenpulse/fx/sync.
	if res := env.doJSON(t, http.MethodPost, "/api/tokenpulse/fx/sync", "", nil); res.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated fx sync, got %d", res.Code)
	}

	// Authenticated user triggers sync -> returns live rates & updates public-config.
	t.Setenv("TOKENPULSE_FX_RATES", "EUR=0.95")
	syncRes := env.doJSON(t, http.MethodPost, "/api/tokenpulse/fx/sync", userTok, nil)
	if syncRes.Code != http.StatusOK {
		t.Fatalf("expected 200 from fx sync, got %d: %s", syncRes.Code, syncRes.Body.String())
	}
	var snap fx.Snapshot
	if err := json.Unmarshal(syncRes.Body.Bytes(), &snap); err != nil {
		t.Fatalf("decode fx sync response: %v", err)
	}
	if !snap.SyncEnabled || snap.UpdatedAt == "" || snap.Rates["CNY"] != 7.18 || snap.Sources["CNY"] != "live" || snap.Rates["EUR"] != 0.95 || snap.Sources["EUR"] != "env" {
		t.Fatalf("unexpected fx sync snapshot: %+v", snap)
	}

	pubRes := env.doJSON(t, http.MethodGet, "/api/tokenpulse/public-config", "", nil)
	if pubRes.Code != http.StatusOK {
		t.Fatalf("expected 200 from public-config, got %d", pubRes.Code)
	}
	var pubSnap fx.Snapshot
	if err := json.Unmarshal(pubRes.Body.Bytes(), &pubSnap); err != nil {
		t.Fatalf("decode public-config: %v", err)
	}
	if pubSnap.Rates["CNY"] != 7.18 || pubSnap.Sources["CNY"] != "live" || pubSnap.Rates["EUR"] != 0.95 || pubSnap.Sources["EUR"] != "env" || pubSnap.UpdatedAt == "" || !pubSnap.SyncEnabled {
		t.Fatalf("unexpected public-config fx fields: %+v", pubSnap)
	}
}
