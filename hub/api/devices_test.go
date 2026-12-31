package api

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
)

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
			if response.Code != http.StatusOK || !strings.Contains(body, device.DeviceID) || strings.Contains(body, "collection_health") || strings.Contains(body, "pending_records") || strings.Contains(body, "health_summary") {
				test.Fatalf("expected visible device without diagnostics in %s (status %d)", path, response.Code)
			}
		}
	}
	// Owner and admin receive redacted health_summary in analytics, never raw collection_health or pending_records.
	for _, token := range []string{owner, admin} {
		resp := env.doJSON(test, http.MethodGet, "/api/tokenpulse/analytics", token, nil)
		body := resp.Body.String()
		if resp.Code != http.StatusOK || strings.Contains(body, "collection_health") || strings.Contains(body, "pending_records") {
			test.Fatalf("owner/admin analytics must not expose raw diagnostics (status %d)", resp.Code)
		}
		var analytics protocol.AnalyticsResponse
		if err := json.Unmarshal(resp.Body.Bytes(), &analytics); err != nil {
			test.Fatalf("decode analytics: %v", err)
		}
		if len(analytics.ByDevice) != 1 || analytics.ByDevice[0].HealthSummary == nil {
			test.Fatalf("expected health_summary for owner/admin: %+v", analytics.ByDevice)
		}
		hs := analytics.ByDevice[0].HealthSummary
		if hs.Status != "error" || hs.IssueCount != 1 || len(hs.ErrorTools) != 1 || hs.ErrorTools[0] != protocol.ToolCodex {
			test.Fatalf("unexpected health_summary: %+v", hs)
		}
		if len(analytics.Filters.Devices) != 1 || analytics.Filters.Devices[0].HealthSummary != nil {
			test.Fatalf("filters.devices must not carry health_summary: %+v", analytics.Filters.Devices)
		}
	}
	if expResp := env.doJSON(test, http.MethodGet, "/api/tokenpulse/analytics/export?format=json", owner, nil); expResp.Code != http.StatusOK || strings.Contains(expResp.Body.String(), "health_summary") {
		test.Fatalf("export must not include health_summary (status %d)", expResp.Code)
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

	t.Run("active_tools_snapshot", func(t *testing.T) {
		dev := createDevice(t, "tools")
		heartbeat := func(payload any, want string) {
			t.Helper()
			resp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", dev.DeviceToken, payload)
			if resp.Code != http.StatusOK {
				t.Fatalf("heartbeat status=%d body=%s", resp.Code, resp.Body.String())
			}
			stored, err := env.app.FindRecordById("devices", dev.DeviceID)
			if err != nil {
				t.Fatal(err)
			}
			if got := stored.GetString("active_tools"); got != want {
				t.Errorf("stored active_tools=%q, want %q", got, want)
			}
		}
		const initial = `["codex"]`
		heartbeat(protocol.HeartbeatRequest{ActiveTools: []string{protocol.ToolCodex}}, initial)
		heartbeat(protocol.HeartbeatRequest{Timestamp: time.Now().UTC()}, initial)
		heartbeat(protocol.HeartbeatRequest{Offline: true}, initial)
		heartbeat(protocol.HeartbeatRequest{UpdateStatus: protocol.UpdateStatusApplying}, initial)
		heartbeat(map[string]any{"active_tools": nil}, initial)
		heartbeat(map[string]any{"active_tools": []string{}}, "[]")
		heartbeat(protocol.HeartbeatRequest{ActiveTools: []string{protocol.ToolCodex}}, initial)
		heartbeat(protocol.HeartbeatRequest{ActiveTools: []string{}}, "[]")
		heartbeat(protocol.HeartbeatRequest{ActiveTools: []string{protocol.ToolCursor}}, `["cursor"]`)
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

type ingestTransactionProbe struct {
	core.App
	before func()
}

func (a *ingestTransactionProbe) RunInTransaction(fn func(core.App) error) error {
	a.before()
	return a.App.RunInTransaction(fn)
}

func TestIngestRepricesBatchChangedBeforeTransaction(t *testing.T) {
	env := newTestEnv(t)
	_, token := env.createUser(t, "price-race@example.invalid", "admin", "", false)
	dev := env.createDevice(t, token, "price-race")
	const model = "ingest-price"
	setPrice := func(price float64) {
		t.Helper()
		resp := env.doJSON(t, http.MethodPut, "/api/tokenpulse/pricing", token,
			protocol.UpdateModelPriceRequest{Model: model, InputCostPerToken: price / 1e6})
		if resp.Code != http.StatusOK {
			t.Fatalf("set price: HTTP %d %s", resp.Code, resp.Body.String())
		}
	}
	setPrice(2)
	// Pause the real HTTP request after preparation, before it takes the SQLite writer.
	ready := make(chan struct{})
	resume := make(chan struct{})
	probe := &ingestTransactionProbe{App: env.app, before: sync.OnceFunc(func() {
		close(ready)
		<-resume
	})}
	router, err := apis.NewRouter(probe)
	if err != nil {
		t.Fatal(err)
	}
	Register(router, env.pricingSvc, env.updatesSvc)
	handler, err := router.BuildMux()
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	defer server.Close()
	release := sync.OnceFunc(func() { close(resume) })
	defer release()

	reported := 17.0
	when := time.Now().UTC().Truncate(time.Hour)
	records := make([]protocol.UsageRecordDTO, 1000)
	for i := range records {
		records[i] = protocol.UsageRecordDTO{DedupKey: strconv.Itoa(i), Tool: "fixture", Model: model,
			InputTokens: 1_000_000, CostUSD: &reported, RecordedAt: when}
	}
	payload, err := json.Marshal(protocol.IngestBatchRequest{Records: records})
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL+"/api/tokenpulse/ingest", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+dev.DeviceToken)
	req.Header.Set("Content-Type", "application/json")
	done := make(chan struct{})
	go func() {
		defer close(done)
		resp, err := server.Client().Do(req)
		if err != nil {
			t.Error(err)
			return
		}
		defer resp.Body.Close()
		var ack protocol.IngestBatchResponse
		if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&ack) != nil || ack.Accepted != len(records) || ack.Duplicates != 0 {
			t.Errorf("ingest: HTTP %d %+v", resp.StatusCode, ack)
		}
	}()
	select {
	case <-ready:
	case <-done:
		t.Fatal("ingest never reached the transaction")
	}
	setPrice(9)
	release()
	<-done

	retry := env.doJSON(t, http.MethodPost, "/api/tokenpulse/ingest", dev.DeviceToken, protocol.IngestBatchRequest{Records: records})
	var ack protocol.IngestBatchResponse
	if retry.Code != http.StatusOK || json.Unmarshal(retry.Body.Bytes(), &ack) != nil || ack.Duplicates != len(records) || ack.Accepted != 0 {
		t.Fatalf("retry: HTTP %d %+v", retry.Code, ack)
	}
	var count, reportedCount, rollupCount int
	var raw, hourly float64
	if err := env.app.DB().NewQuery(`SELECT COUNT(*), SUM(cost_usd), SUM(cost_reported AND reported_cost_usd = 17),
		(SELECT SUM(record_count) FROM usage_hourly_rollups), (SELECT SUM(cost_usd) FROM usage_hourly_rollups)
		FROM usage_records`).Row(&count, &raw, &reportedCount, &rollupCount, &hourly); err != nil {
		t.Fatal(err)
	}
	current := env.pricingSvc.CalculateCost(model, 1_000_000_000, 0, 0, 0)
	if count != 1000 || reportedCount != count || rollupCount != count || raw != 9000 || hourly != raw || current != raw {
		t.Fatalf("records=%d reported=%d rollup=%d costs raw=%g hourly=%g current=%g, want 1000 each at $9000", count, reportedCount, rollupCount, raw, hourly, current)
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
	// All three records use gpt-4o (1M input = $2.50 each via unified Hub/LiteLLM pricing),
	// while raw device-reported costs ($1 for paid, $0 for free) stay preserved in reported_cost_usd.
	for _, tc := range []struct {
		query string
		cost  float64
	}{{"", 7.5}, {"&tool=paid", 2.5}, {"&tool=legacy", 2.5}, {"&tool=free", 2.5}} {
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
	for _, want := range []struct {
		tool     string
		reported bool
		rawCost  float64
	}{{"paid", true, 1}, {"legacy", false, 0}, {"free", true, 0}} {
		rec, err := env.app.FindFirstRecordByData("usage_records", "tool", want.tool)
		if err != nil {
			t.Fatalf("find usage_record %s: %v", want.tool, err)
		}
		if rec.GetBool("cost_reported") != want.reported || math.Abs(rec.GetFloat("reported_cost_usd")-want.rawCost) > 1e-9 {
			t.Fatalf("tool=%s reported=%v raw=%v, want reported=%v raw=%v", want.tool, rec.GetBool("cost_reported"), rec.GetFloat("reported_cost_usd"), want.reported, want.rawCost)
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

type deleteDeviceOnFirstReadBody struct {
	env      *testEnv
	deviceID string
	data     []byte
	deleted  bool
}

func (b *deleteDeviceOnFirstReadBody) Read(p []byte) (int, error) {
	if !b.deleted {
		b.deleted = true
		if _, err := b.env.app.DB().
			NewQuery("DELETE FROM devices WHERE id = {:id}").
			Bind(dbx.Params{"id": b.deviceID}).
			Execute(); err != nil {
			return 0, err
		}
	}
	if len(b.data) == 0 {
		return 0, io.EOF
	}
	n := copy(p, b.data)
	b.data = b.data[n:]
	return n, nil
}

func TestIngestRejectsDeviceDeletedAfterAuth(t *testing.T) {
	env := newTestEnv(t)
	_, tok := env.createUser(t, "ingest-delete-race@example.com", "member", "", false)
	rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", tok, protocol.CreateDeviceRequest{Name: "race-dev"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create device: %d %s", rec.Code, rec.Body.String())
	}
	var dev protocol.CreateDeviceResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &dev); err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(protocol.IngestBatchRequest{Records: []protocol.UsageRecordDTO{{
		DedupKey:    "race-record",
		Tool:        protocol.ToolCodex,
		Model:       "gpt-4o",
		InputTokens: 10,
		RecordedAt:  time.Now().UTC(),
	}}})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/tokenpulse/ingest", &deleteDeviceOnFirstReadBody{
		env: env, deviceID: dev.DeviceID, data: payload,
	})
	req.Header.Set("Authorization", "Bearer "+dev.DeviceToken)
	req.Header.Set("Content-Type", "application/json")
	out := httptest.NewRecorder()
	env.handler.ServeHTTP(out, req)
	if out.Code != http.StatusUnauthorized {
		t.Fatalf("ingest after concurrent device deletion: HTTP %d body=%s, want 401", out.Code, out.Body.String())
	}
	var count int
	if err := env.app.DB().NewQuery("SELECT COUNT(*) FROM usage_records").Row(&count); err != nil || count != 0 {
		t.Fatalf("deleted device must not receive orphan usage records: count=%d err=%v", count, err)
	}
}

func TestIngestBoundsForBatchTokensAndTimestamps(t *testing.T) {
	env := newTestEnv(t)
	_, tok := env.createUser(t, "ingest-bounds@example.com", "member", "", false)
	rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", tok, protocol.CreateDeviceRequest{Name: "bounds-dev"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create device: %d %s", rec.Code, rec.Body.String())
	}
	var dev protocol.CreateDeviceResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &dev); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	oversized := make([]protocol.UsageRecordDTO, 11)
	for i := range oversized {
		oversized[i] = protocol.UsageRecordDTO{
			DedupKey:    "oversized-" + string(rune('a'+i)),
			Tool:        protocol.ToolCodex,
			Model:       "gpt-4o",
			InputTokens: protocol.MaxTokenCount,
			RecordedAt:  now,
		}
	}
	response := env.doJSON(t, http.MethodPost, "/api/tokenpulse/ingest", dev.DeviceToken, protocol.IngestBatchRequest{Records: oversized})
	if response.Code != http.StatusBadRequest {
		t.Fatalf("oversized batch token total: HTTP %d body=%s", response.Code, response.Body.String())
	}

	future := protocol.UsageRecordDTO{
		DedupKey:    "future-record",
		Tool:        protocol.ToolCodex,
		Model:       "gpt-4o",
		InputTokens: 10,
		RecordedAt:  now.Add(8 * 24 * time.Hour),
	}
	response = env.doJSON(t, http.MethodPost, "/api/tokenpulse/ingest", dev.DeviceToken, protocol.IngestBatchRequest{Records: []protocol.UsageRecordDTO{future}})
	var ack protocol.IngestBatchResponse
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &ack) != nil || ack.Accepted != 0 || ack.Rejected != 1 {
		t.Fatalf("future timestamp should be rejected: HTTP %d ack=%+v body=%s", response.Code, ack, response.Body.String())
	}
	var count int
	if err := env.app.DB().NewQuery("SELECT COUNT(*) FROM usage_records").Row(&count); err != nil || count != 0 {
		t.Fatalf("rejected records must not be stored: count=%d err=%v", count, err)
	}

	nearFuture := future
	nearFuture.DedupKey = "near-future-record"
	nearFuture.RecordedAt = now.Add(6 * 24 * time.Hour)
	response = env.doJSON(t, http.MethodPost, "/api/tokenpulse/ingest", dev.DeviceToken, protocol.IngestBatchRequest{Records: []protocol.UsageRecordDTO{nearFuture}})
	ack = protocol.IngestBatchResponse{}
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &ack) != nil || ack.Accepted != 1 || ack.Rejected != 0 {
		t.Fatalf("timestamp within skew should be accepted: HTTP %d ack=%+v body=%s", response.Code, ack, response.Body.String())
	}
	if err := env.app.DB().NewQuery("SELECT COUNT(*) FROM usage_records").Row(&count); err != nil || count != 1 {
		t.Fatalf("accepted near-future record missing: count=%d err=%v", count, err)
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

type disableDeviceOnFirstReadBody struct {
	env      *testEnv
	deviceID string
	data     []byte
	disabled bool
}

func (b *disableDeviceOnFirstReadBody) Read(p []byte) (int, error) {
	if !b.disabled {
		b.disabled = true
		if _, err := b.env.app.DB().
			NewQuery("UPDATE devices SET disabled = 1 WHERE id = {:id}").
			Bind(dbx.Params{"id": b.deviceID}).
			Execute(); err != nil {
			return 0, err
		}
	}
	if len(b.data) == 0 {
		return 0, io.EOF
	}
	n := copy(p, b.data)
	b.data = b.data[n:]
	return n, nil
}

func TestSanitizeDeviceTagsDeduplicatesAfterTrimming(t *testing.T) {
	duplicates := make([]string, maxDeviceTags+1)
	for i := range duplicates {
		duplicates[i] = "prod"
	}
	unique := make([]string, maxDeviceTags+1)
	for i := range unique {
		unique[i] = "tag-" + strconv.Itoa(i)
	}
	cases := []struct {
		name      string
		input     []string
		want      []string
		wantError bool
	}{
		{name: "exact duplicate", input: []string{"prod", "prod"}, want: []string{"prod"}},
		{name: "whitespace duplicate", input: []string{"prod", " prod ", "  prod  "}, want: []string{"prod"}},
		{name: "case variant and order", input: []string{" Prod ", "GPU", "prod", "PROD", "gpu"}, want: []string{"Prod", "GPU"}},
		{name: "Unicode case folding", input: []string{"Σ", "ς", "σ"}, want: []string{"Σ"}},
		{name: "at limit with duplicates", input: append(unique[:maxDeviceTags:maxDeviceTags], " TAG-0 ", "", "tag-1"), want: unique[:maxDeviceTags]},
		{name: "duplicate entries do not consume the limit", input: duplicates, want: []string{"prod"}},
		{name: "unique entries exceed the limit", input: unique, wantError: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := sanitizeDeviceTags(tc.input)
			if tc.wantError {
				if err == nil {
					t.Fatalf("sanitizeDeviceTags(%v) = %v, want an error", tc.input, got)
				}
				return
			}
			if err != nil || len(got) != len(tc.want) {
				t.Fatalf("sanitizeDeviceTags(%v) = %v, %v, want %v", tc.input, got, err, tc.want)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Fatalf("sanitizeDeviceTags(%v) = %v, want %v", tc.input, got, tc.want)
				}
			}
		})
	}
}

func TestSecurityHardeningRollupSaturationDecompressCapDisabledRaceAndControlChars(t *testing.T) {
	env := newTestEnv(t)
	user, memberTok := env.createUser(t, "sec-member@example.com", "member", "", false)
	_, adminTok := env.createUser(t, "sec-admin@example.com", "admin", "", false)

	// 1. L-13: Device create/update rejects ASCII control chars in name, group_name, and tags.
	for name, req := range map[string]protocol.CreateDeviceRequest{
		"name newline": {Name: "box\nevil"},
		"name nul":     {Name: "box\x00evil"},
		"name del":     {Name: "box\x7f"},
		"group tab":    {Name: "ok-box", GroupName: "grp\tbad"},
		"group cr":     {Name: "ok-box", GroupName: "grp\rbad"},
		"tag newline":  {Name: "ok-box", Tags: []string{"prod", "bad\ntag"}},
		"tag control":  {Name: "ok-box", Tags: []string{"bad\x01tag"}},
	} {
		if resp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", memberTok, req); resp.Code != http.StatusBadRequest {
			t.Errorf("create device %s: got %d, want 400 (body=%s)", name, resp.Code, resp.Body.String())
		}
	}

	cResp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", memberTok, protocol.CreateDeviceRequest{Name: "sec-dev"})
	if cResp.Code != http.StatusCreated {
		t.Fatalf("create sec-dev: %d %s", cResp.Code, cResp.Body.String())
	}
	var dev protocol.CreateDeviceResponse
	_ = json.Unmarshal(cResp.Body.Bytes(), &dev)

	badName := "bad\nname"
	badGroup := "bad\rgroup"
	for name, req := range map[string]protocol.UpdateDeviceRequest{
		"patch name":  {Name: &badName},
		"patch group": {GroupName: &badGroup},
		"patch tag":   {Tags: []string{"ok", "bad\x7f"}},
	} {
		if resp := env.doJSON(t, http.MethodPatch, "/api/tokenpulse/devices/"+dev.DeviceID, memberTok, req); resp.Code != http.StatusBadRequest {
			t.Errorf("update device %s: got %d, want 400 (body=%s)", name, resp.Code, resp.Body.String())
		}
	}

	// 2. L-13: Pricing update rejects > $1.0/token and ASCII control chars in model name.
	for name, req := range map[string]protocol.UpdateModelPriceRequest{
		"input > 1.0":       {Model: "m1", InputCostPerToken: 1.01},
		"output > 1.0":      {Model: "m1", OutputCostPerToken: 2.0},
		"cache_read > 1.0":  {Model: "m1", CacheReadCostPerToken: 1.5},
		"cache_write > 1.0": {Model: "m1", CacheWriteCostPerToken: 10.0},
		"model newline":     {Model: "m1\nbad", InputCostPerToken: 0.001},
		"model del":         {Model: "m1\x7f", InputCostPerToken: 0.001},
	} {
		if resp := env.doJSON(t, http.MethodPut, "/api/tokenpulse/pricing", adminTok, req); resp.Code != http.StatusBadRequest {
			t.Errorf("update pricing %s: got %d, want 400 (body=%s)", name, resp.Code, resp.Body.String())
		}
	}
	if resp := env.doJSON(t, http.MethodPut, "/api/tokenpulse/pricing", adminTok, protocol.UpdateModelPriceRequest{
		Model: "m-max-ok", InputCostPerToken: 1.0, OutputCostPerToken: 1.0,
	}); resp.Code != http.StatusOK {
		t.Fatalf("pricing at $1.0/token boundary should pass, got %d body=%s", resp.Code, resp.Body.String())
	}

	// 3. H-1: Cross-batch rollup addition saturates at math.MaxInt64 as INTEGER (never promotes to REAL).
	now := time.Now().UTC().Truncate(time.Hour).Add(5 * time.Minute)
	bucketHour := now.Format("2006-01-02 15") + ":00:00Z"
	nearMax := int64(math.MaxInt64) - 50
	if _, err := env.app.DB().NewQuery(`
		INSERT INTO usage_hourly_rollups
			(bucket_hour, device, owner, tool, model, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, cost_usd, record_count)
		VALUES ({:bh}, {:dev}, {:own}, 'codex', 'gpt-4o', {:v}, {:v}, {:v}, {:v}, 0, 1)
	`).Bind(dbx.Params{"bh": bucketHour, "dev": dev.DeviceID, "own": user.Id, "v": nearMax}).Execute(); err != nil {
		t.Fatalf("seed near-max rollup: %v", err)
	}
	satResp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/ingest", dev.DeviceToken, protocol.IngestBatchRequest{
		Records: []protocol.UsageRecordDTO{{
			DedupKey:         "sat-1",
			Tool:             "codex",
			Model:            "gpt-4o",
			InputTokens:      100,
			OutputTokens:     100,
			CacheReadTokens:  100,
			CacheWriteTokens: 100,
			RecordedAt:       now,
		}},
	})
	if satResp.Code != http.StatusOK {
		t.Fatalf("saturating ingest failed: %d %s", satResp.Code, satResp.Body.String())
	}
	var inTok, outTok, crTok, cwTok int64
	var inType, outType, crType, cwType string
	if err := env.app.DB().NewQuery(`
		SELECT input_tokens, output_tokens, cache_read_tokens, cache_write_tokens,
		       typeof(input_tokens), typeof(output_tokens), typeof(cache_read_tokens), typeof(cache_write_tokens)
		FROM usage_hourly_rollups
		WHERE bucket_hour = {:bh} AND device = {:dev} AND tool = 'codex' AND model = 'gpt-4o'
	`).Bind(dbx.Params{"bh": bucketHour, "dev": dev.DeviceID}).
		Row(&inTok, &outTok, &crTok, &cwTok, &inType, &outType, &crType, &cwType); err != nil {
		t.Fatalf("query saturated rollup: %v", err)
	}
	if inTok != math.MaxInt64 || outTok != math.MaxInt64 || crTok != math.MaxInt64 || cwTok != math.MaxInt64 {
		t.Fatalf("expected all rollup token columns saturated at MaxInt64, got (%d, %d, %d, %d)", inTok, outTok, crTok, cwTok)
	}
	if inType != "integer" || outType != "integer" || crType != "integer" || cwType != "integer" {
		t.Fatalf("expected sqlite integer storage types, got (%s, %s, %s, %s)", inType, outType, crType, cwType)
	}

	// 4. L-11: Gzip payload decompressing beyond 8 MiB is rejected with 400.
	var gzBuf bytes.Buffer
	gw := gzip.NewWriter(&gzBuf)
	_, _ = gw.Write([]byte(`{"records":[` + strings.Repeat(" ", (8<<20)+1024) + `]}`))
	_ = gw.Close()
	gzReq := httptest.NewRequest(http.MethodPost, "/api/tokenpulse/ingest", bytes.NewReader(gzBuf.Bytes()))
	gzReq.Header.Set("Content-Type", "application/json")
	gzReq.Header.Set("Content-Encoding", "gzip")
	gzReq.Header.Set("Authorization", "Bearer "+dev.DeviceToken)
	gzRec := httptest.NewRecorder()
	env.handler.ServeHTTP(gzRec, gzReq)
	if gzRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for >8 MiB decompressed gzip ingest, got %d body=%s", gzRec.Code, gzRec.Body.String())
	}

	// 5. L-11: Concurrent disable between RequireDeviceToken and ingest/heartbeat is rejected.
	cRace1 := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", memberTok, protocol.CreateDeviceRequest{Name: "race-disable-ingest"})
	var devRace1 protocol.CreateDeviceResponse
	_ = json.Unmarshal(cRace1.Body.Bytes(), &devRace1)
	ingPayload, _ := json.Marshal(protocol.IngestBatchRequest{Records: []protocol.UsageRecordDTO{{
		DedupKey:    "race-disable-rec",
		Tool:        "codex",
		Model:       "gpt-4o",
		InputTokens: 10,
		RecordedAt:  now,
	}}})
	ingReq := httptest.NewRequest(http.MethodPost, "/api/tokenpulse/ingest", &disableDeviceOnFirstReadBody{
		env: env, deviceID: devRace1.DeviceID, data: ingPayload,
	})
	ingReq.Header.Set("Authorization", "Bearer "+devRace1.DeviceToken)
	ingReq.Header.Set("Content-Type", "application/json")
	ingRec := httptest.NewRecorder()
	env.handler.ServeHTTP(ingRec, ingReq)
	if ingRec.Code != http.StatusUnauthorized {
		t.Fatalf("ingest after concurrent disable: got %d body=%s, want 401", ingRec.Code, ingRec.Body.String())
	}
	var raceRecCnt int
	if err := env.app.DB().NewQuery("SELECT COUNT(*) FROM usage_records WHERE device = {:d}").Bind(dbx.Params{"d": devRace1.DeviceID}).Row(&raceRecCnt); err != nil || raceRecCnt != 0 {
		t.Fatalf("disabled device must not store records: count=%d err=%v", raceRecCnt, err)
	}

	cRace2 := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", memberTok, protocol.CreateDeviceRequest{Name: "race-disable-hb"})
	var devRace2 protocol.CreateDeviceResponse
	_ = json.Unmarshal(cRace2.Body.Bytes(), &devRace2)
	hbPayload, _ := json.Marshal(protocol.HeartbeatRequest{OS: "linux", Timestamp: now})
	hbReq := httptest.NewRequest(http.MethodPost, "/api/tokenpulse/heartbeat", &disableDeviceOnFirstReadBody{
		env: env, deviceID: devRace2.DeviceID, data: hbPayload,
	})
	hbReq.Header.Set("Authorization", "Bearer "+devRace2.DeviceToken)
	hbReq.Header.Set("Content-Type", "application/json")
	hbRec := httptest.NewRecorder()
	env.handler.ServeHTTP(hbRec, hbReq)
	if hbRec.Code != http.StatusForbidden {
		t.Fatalf("heartbeat after concurrent disable: got %d body=%s, want 403", hbRec.Code, hbRec.Body.String())
	}
	race2After, _ := env.app.FindRecordById("devices", devRace2.DeviceID)
	if race2After.GetString("os") != "" || !race2After.GetDateTime("last_seen").Time().IsZero() {
		t.Fatalf("concurrently disabled device must not be updated by heartbeat: os=%q last_seen=%v",
			race2After.GetString("os"), race2After.GetDateTime("last_seen"))
	}
}

func TestDeleteDeviceRevokesAndSurvivesCanceledRequestContext(t *testing.T) {
	env := newTestEnv(t)
	_, aliceTok := env.createUser(t, "alice-delctx@example.com", "member", "alpha", false)
	dev := env.createDevice(t, aliceTok, "Cancelable Delete Dev")

	env.ingestRecords(t, dev.DeviceToken, []protocol.UsageRecordDTO{
		{DedupKey: "delctx-1", Tool: "codex", Model: "gpt-5", InputTokens: 500, OutputTokens: 100, RecordedAt: time.Now().UTC()},
	})

	// Simulate a client that disconnects immediately while DELETE is in progress.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest(http.MethodDelete, "/api/tokenpulse/devices/"+dev.DeviceID, nil).WithContext(canceledCtx)
	req.Header.Set("Authorization", "Bearer "+aliceTok)
	rec := httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE with canceled request ctx: HTTP %d body=%s, want 204", rec.Code, rec.Body.String())
	}

	// Device and its usage_records must be completely gone.
	if d, err := env.app.FindRecordById("devices", dev.DeviceID); err == nil && d != nil {
		t.Fatalf("expected device %s to be deleted", dev.DeviceID)
	}
	var cnt int
	if err := env.app.DB().NewQuery("SELECT COUNT(*) FROM usage_records WHERE device = {:d}").Bind(dbx.Params{"d": dev.DeviceID}).Row(&cnt); err != nil {
		t.Fatalf("count usage_records: %v", err)
	}
	if cnt != 0 {
		t.Fatalf("expected 0 remaining usage_records, got %d", cnt)
	}
}

func TestHeartbeatSanitizesUpdateError(t *testing.T) {
	env := newTestEnv(t)
	_, aliceTok := env.createUser(t, "alice-hberr@example.com", "member", "alpha", false)
	dev := env.createDevice(t, aliceTok, "Sanitize Err Dev")

	if _, err := env.app.DB().NewQuery("UPDATE devices SET desired_version = '0.9.0', update_status = 'applying' WHERE id = {:id}").
		Bind(dbx.Params{"id": dev.DeviceID}).Execute(); err != nil {
		t.Fatalf("seed desired_version: %v", err)
	}

	rawErr := `webhook POST https://admin:secret@10.0.0.5:8080/hook?token=abc failed with Bearer supersecrettok tp_dev_leak123 at /home/alice/.config/tokenpulse/config.yaml and C:\Users\alice\token.yaml`
	hbResp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", dev.DeviceToken, protocol.HeartbeatRequest{
		AgentVersion:        "0.8.0",
		UpdateStatus:        protocol.UpdateStatusFailed,
		UpdateTargetVersion: "0.9.0",
		UpdateError:         rawErr,
	})
	if hbResp.Code != http.StatusOK {
		t.Fatalf("heartbeat: HTTP %d %s", hbResp.Code, hbResp.Body.String())
	}
	updated, err := env.app.FindRecordById("devices", dev.DeviceID)
	if err != nil {
		t.Fatalf("reload device: %v", err)
	}
	gotErr := updated.GetString("update_error")
	if gotErr == "" {
		t.Fatal("expected non-empty sanitized update_error")
	}
	for _, leaked := range []string{"10.0.0.5", "secret", "supersecrettok", "tp_dev_leak123", "/home/alice", `C:\Users\alice`, "https://"} {
		if strings.Contains(gotErr, leaked) {
			t.Fatalf("stored update_error leaked %q: %q", leaked, gotErr)
		}
	}
}

func TestDeviceTextBoundaries(t *testing.T) {
	env := newTestEnv(t)
	_, userAuth := env.createUser(t, "device-text@example.invalid", "member", "alpha", false)
	const path = "/api/tokenpulse/devices"
	name := strings.Repeat("界", 42) + "ab"
	group := strings.Repeat("组", 21) + "a"
	rec := env.doJSON(t, http.MethodPost, path, userAuth, protocol.CreateDeviceRequest{
		Name: "  " + name + " ", GroupName: " " + group + " ", Tags: []string{" ", " " + group + " ", group, strings.ToUpper(group)},
	})
	var dev protocol.CreateDeviceResponse
	if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &dev) != nil ||
		dev.DeviceID == "" || dev.Name != name || dev.GroupName != group || len(dev.Tags) != 1 || dev.Tags[0] != group {
		t.Fatalf("create at byte limits: HTTP %d or unexpected metadata", rec.Code)
	}
	devicePath := path + "/" + dev.DeviceID
	for _, tc := range []struct{ name, body string }{
		{"blank", `{"name":"　 "}`},
		{"invalid_utf8", "{\"name\":\"bad\xff\"}"},
		{"control_before_trim", `{"name":"\u0085node"}`},
		{"group_control", `{"name":"node","group_name":"a\u009fb"}`},
		{"tag_control", `{"name":"node","tags":["ok","\u0080"]}`},
		{"name_bytes", `{"name":"` + name + `x"}`},
		{"group_bytes", `{"name":"node","group_name":"` + group + `x"}`},
		{"tag_bytes", `{"name":"node","tags":["` + group + `x"]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, endpoint := range []struct{ method, url string }{{http.MethodPost, path}, {http.MethodPatch, devicePath}} {
				// Send raw bytes because encoding/json replaces invalid UTF-8.
				req := httptest.NewRequest(endpoint.method, endpoint.url, strings.NewReader(tc.body))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", "Bearer "+userAuth)
				res := httptest.NewRecorder()
				env.handler.ServeHTTP(res, req)
				if res.Code != http.StatusBadRequest {
					t.Errorf("%s: HTTP %d, want 400", endpoint.method, res.Code)
				}
			}
		})
	}
	stored, err := env.app.FindRecordById("devices", dev.DeviceID)
	if err != nil || stored.GetString("name") != name || stored.GetString("group_name") != group {
		t.Fatalf("invalid patch changed metadata: %v", err)
	}
	if tags := decodeStringSlice(stored.Get("tags")); len(tags) != 1 || tags[0] != group {
		t.Fatalf("stored tags after create and rejected patches = %v, want [%s]", tags, group)
	}
	rec = env.doJSON(t, http.MethodPatch, devicePath, userAuth, protocol.UpdateDeviceRequest{
		Tags: []string{" GPU ", "prod", "gpu", " prod "},
	})
	var patched protocol.DeviceDTO
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &patched) != nil ||
		len(patched.Tags) != 2 || patched.Tags[0] != "GPU" || patched.Tags[1] != "prod" {
		t.Fatalf("patch tags: HTTP %d, got %v, want [GPU prod]", rec.Code, patched.Tags)
	}
	rec = env.doJSON(t, http.MethodPatch, devicePath, userAuth, map[string]any{
		"name": "  新设备  ", "group_name": "　", "tags": []string{" "},
	})
	var updated protocol.DeviceDTO
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &updated) != nil ||
		updated.Name != "新设备" || updated.GroupName != "" || len(updated.Tags) != 0 {
		t.Fatalf("trim name and clear optional fields: HTTP %d or unexpected metadata", rec.Code)
	}
}

func TestDeviceDisableAndReenable(t *testing.T) {
	env := newTestEnv(t)
	_, userAuth := env.createUser(t, "device-state@example.invalid", "member", "alpha", false)
	dev := env.createDevice(t, userAuth, "node")
	path := "/api/tokenpulse/devices/" + dev.DeviceID
	heartbeat := func(want int) {
		t.Helper()
		rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", dev.DeviceToken, protocol.HeartbeatRequest{
			OS: "linux", Timestamp: time.Now().UTC(),
		})
		if rec.Code != want {
			t.Fatalf("heartbeat: HTTP %d, want %d", rec.Code, want)
		}
	}
	heartbeat(http.StatusOK)
	for _, disabled := range []bool{true, false} {
		rec := env.doJSON(t, http.MethodPatch, path, userAuth, map[string]bool{"disabled": disabled})
		var dto protocol.DeviceDTO
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &dto) != nil ||
			dto.Disabled != disabled || dto.Online || dto.LastSeen == nil {
			t.Fatalf("disabled=%t: HTTP %d, expected offline with last heartbeat preserved", disabled, rec.Code)
		}
		if disabled {
			heartbeat(http.StatusForbidden)
		}
	}
	heartbeat(http.StatusOK)
	stored, err := env.app.FindRecordById("devices", dev.DeviceID)
	if err != nil || !isDeviceOnline(stored, time.Now().UTC()) {
		t.Fatalf("expected online after a fresh heartbeat: %v", err)
	}
}

func TestDeviceBatchedDeleteRetry(t *testing.T) {
	env := newTestEnv(t)
	_, userAuth := env.createUser(t, "device-delete@example.invalid", "member", "alpha", false)
	dev := env.createDevice(t, userAuth, "remove")
	keep := env.createDevice(t, userAuth, "keep")
	path := "/api/tokenpulse/devices/" + dev.DeviceID
	rows := make([]protocol.UsageRecordDTO, 1001)
	now := time.Now().UTC()
	for i := range rows {
		rows[i] = protocol.UsageRecordDTO{
			DedupKey: "batch-" + time.Unix(int64(i), 0).UTC().Format("150405"),
			Tool:     "codex", Model: "gpt-5", InputTokens: 1, RecordedAt: now,
		}
	}
	for len(rows) > 0 {
		n := min(len(rows), 500)
		env.ingestRecords(t, dev.DeviceToken, rows[:n])
		rows = rows[n:]
	}
	env.ingestRecords(t, keep.DeviceToken, []protocol.UsageRecordDTO{
		{DedupKey: "keep", Tool: "codex", Model: "gpt-5", InputTokens: 1, RecordedAt: now},
	})
	db := env.app.DB()
	if _, err := db.NewQuery("INSERT INTO usage_archived_keys (device, dedup_key) VALUES ({:d}, 'old'), ({:k}, 'old')").
		Bind(dbx.Params{"d": dev.DeviceID, "k": keep.DeviceID}).Execute(); err != nil {
		t.Fatal(err)
	}
	// Abort only the last batch. A single unbounded DELETE would roll back all 1001 rows.
	if _, err := db.NewQuery(`CREATE TRIGGER fail_last_device_batch BEFORE DELETE ON usage_records
		WHEN (SELECT COUNT(*) FROM usage_records WHERE device = OLD.device) = 1
		BEGIN SELECT RAISE(ABORT, 'last batch'); END`).Execute(); err != nil {
		t.Fatal(err)
	}
	checkCounts := func(id string, records, related int) {
		t.Helper()
		for table, want := range map[string]int{"usage_records": records, "usage_hourly_rollups": related, "usage_archived_keys": related} {
			var got int
			if err := db.NewQuery("SELECT COUNT(*) FROM " + table + " WHERE device = {:id}").
				Bind(dbx.Params{"id": id}).Row(&got); err != nil || got != want {
				t.Fatalf("%s: count=%d, want %d, err=%v", table, got, want, err)
			}
		}
	}
	checkCounts(dev.DeviceID, 1001, 1)
	if rec := env.doJSON(t, http.MethodDelete, path, userAuth, nil); rec.Code != http.StatusInternalServerError {
		t.Fatalf("interrupted delete: HTTP %d, want 500", rec.Code)
	}
	checkCounts(dev.DeviceID, 1, 1)
	if rec := env.doJSON(t, http.MethodPatch, path, userAuth, map[string]any{"disabled": false, "name": "changed"}); rec.Code != http.StatusNotFound {
		t.Errorf("re-enable during deletion: HTTP %d, want 404", rec.Code)
	}
	if rec := env.doJSON(t, http.MethodPatch, path, userAuth, map[string]any{}); rec.Code != http.StatusNotFound {
		t.Errorf("empty patch during deletion: HTTP %d, want 404", rec.Code)
	}
	if rec := env.doJSON(t, http.MethodPost, path+"/rotate-token", userAuth, nil); rec.Code != http.StatusNotFound {
		t.Errorf("rotate during deletion: HTTP %d, want 404", rec.Code)
	}
	stored, err := env.app.FindRecordById("devices", dev.DeviceID)
	if err != nil || !stored.GetBool("disabled") || !stored.GetBool("offline") ||
		stored.GetString("token_hash") != "" || stored.GetString("name") != "remove" {
		t.Fatalf("interrupted deletion must leave the device revoked: %v", err)
	}
	if _, err := db.NewQuery("DROP TRIGGER fail_last_device_batch").Execute(); err != nil {
		t.Fatal(err)
	}
	if rec := env.doJSON(t, http.MethodDelete, path, userAuth, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("retry delete: HTTP %d, want 204", rec.Code)
	}
	if _, err := env.app.FindRecordById("devices", dev.DeviceID); err == nil {
		t.Fatal("device still exists after retry")
	}
	checkCounts(dev.DeviceID, 0, 0)
	checkCounts(keep.DeviceID, 1, 1)
}

func TestHeartbeatOSDistroStorageAndGuestRedaction(t *testing.T) {
	t.Setenv("TOKENPULSE_PUBLIC_READONLY", "true")
	env := newTestEnv(t)
	_, token := env.createUser(t, "distro@example.com", "admin", "core", true)

	createRec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", token, protocol.CreateDeviceRequest{
		Name: "ubuntu-box",
	})
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create device: HTTP %d %s", createRec.Code, createRec.Body.String())
	}
	var dev protocol.CreateDeviceResponse
	if err := json.Unmarshal(createRec.Body.Bytes(), &dev); err != nil {
		t.Fatalf("decode device: %v", err)
	}

	// Native Linux heartbeat stores sanitized os_distro.
	hb := env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", dev.DeviceToken, protocol.HeartbeatRequest{
		DeviceID:   dev.DeviceID,
		OS:         "linux",
		OSDistro:   "  Ubuntu!\n",
		Arch:       "amd64",
		DeployMode: protocol.DeployModeBinary,
		Timestamp:  time.Now().UTC(),
	})
	if hb.Code != http.StatusOK {
		t.Fatalf("heartbeat native: HTTP %d %s", hb.Code, hb.Body.String())
	}

	// Authenticated devices API returns os_distro.
	devListRec := env.doJSON(t, http.MethodGet, "/api/tokenpulse/devices", token, nil)
	if devListRec.Code != http.StatusOK {
		t.Fatalf("list devices: HTTP %d", devListRec.Code)
	}
	var devs []protocol.DeviceDTO
	if err := json.Unmarshal(devListRec.Body.Bytes(), &devs); err != nil {
		t.Fatalf("decode devices: %v", err)
	}
	if len(devs) != 1 || devs[0].OSDistro != "ubuntu" {
		t.Fatalf("expected os_distro=ubuntu in authenticated device list, got %+v", devs)
	}

	// Authenticated analytics includes os_distro; guest readonly redacts it.
	authAnalyticsRec := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=7d", token, nil)
	if authAnalyticsRec.Code != http.StatusOK {
		t.Fatalf("auth analytics: HTTP %d", authAnalyticsRec.Code)
	}
	var authAnalytics protocol.AnalyticsResponse
	if err := json.Unmarshal(authAnalyticsRec.Body.Bytes(), &authAnalytics); err != nil {
		t.Fatalf("decode auth analytics: %v", err)
	}
	if len(authAnalytics.ByDevice) != 1 || authAnalytics.ByDevice[0].OSDistro != "ubuntu" {
		t.Fatalf("expected os_distro=ubuntu in auth analytics, got %+v", authAnalytics.ByDevice)
	}

	guestAnalyticsRec := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=7d", "", nil)
	if guestAnalyticsRec.Code != http.StatusOK {
		t.Fatalf("guest analytics: HTTP %d", guestAnalyticsRec.Code)
	}
	var guestAnalytics protocol.AnalyticsResponse
	if err := json.Unmarshal(guestAnalyticsRec.Body.Bytes(), &guestAnalytics); err != nil {
		t.Fatalf("decode guest analytics: %v", err)
	}
	if len(guestAnalytics.ByDevice) != 1 || guestAnalytics.ByDevice[0].OSDistro != "" {
		t.Fatalf("expected os_distro redacted in guest analytics, got %+v", guestAnalytics.ByDevice)
	}

	// Switching to Docker clears stale os_distro.
	hbDocker := env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", dev.DeviceToken, protocol.HeartbeatRequest{
		DeviceID:   dev.DeviceID,
		OS:         "linux",
		OSDistro:   "alpine",
		DeployMode: protocol.DeployModeDocker,
		Timestamp:  time.Now().UTC(),
	})
	if hbDocker.Code != http.StatusOK {
		t.Fatalf("heartbeat docker: HTTP %d", hbDocker.Code)
	}
	after, err := env.app.FindRecordById("devices", dev.DeviceID)
	if err != nil {
		t.Fatalf("find device: %v", err)
	}
	if got := after.GetString("os_distro"); got != "" {
		t.Fatalf("expected docker heartbeat to clear os_distro, got %q", got)
	}
}
