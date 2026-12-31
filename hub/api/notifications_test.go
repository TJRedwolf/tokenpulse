package api

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TJRedwolf/tokenpulse/hub/notify"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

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

func TestBudgetThresholdUpdateResetsAlertWatermark(t *testing.T) {
	t.Setenv("TOKENPULSE_RATE_LIMIT", "false")
	env := newTestEnv(t)
	_, tok := env.createUser(t, "budget-threshold@example.com", "member", "core", false)
	rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/notify/budgets", tok, map[string]any{
		"name":       "Threshold Reset",
		"scope":      "personal",
		"metric":     "tokens",
		"period":     "day",
		"limit":      1000,
		"thresholds": []int{80, 100},
		"tz":         "UTC",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create budget: %d %s", rec.Code, rec.Body.String())
	}
	var budget protocol.BudgetDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &budget); err != nil {
		t.Fatal(err)
	}
	if _, err := env.app.DB().NewQuery("UPDATE budgets SET alert_period = 'day:2026-12-16', alert_level = 100 WHERE id = {:id}").
		Bind(dbx.Params{"id": budget.ID}).Execute(); err != nil {
		t.Fatal(err)
	}

	// Changing thresholds must clear the previously reached threshold watermark.
	patch := env.doJSON(t, http.MethodPatch, "/api/tokenpulse/notify/budgets/"+budget.ID, tok, map[string]any{
		"thresholds": []int{50, 60},
	})
	if patch.Code != http.StatusOK {
		t.Fatalf("patch thresholds: %d %s", patch.Code, patch.Body.String())
	}
	stored, err := env.app.FindRecordById("budgets", budget.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.GetString("alert_period") != "" || stored.GetInt("alert_level") != 0 {
		t.Fatalf("expected threshold change to reset alert watermark, got period=%q level=%d", stored.GetString("alert_period"), stored.GetInt("alert_level"))
	}

	// Re-sending the same thresholds (normalized/unsorted) must not reset the watermark.
	if _, err := env.app.DB().NewQuery("UPDATE budgets SET alert_period = 'day:2026-12-16', alert_level = 60 WHERE id = {:id}").
		Bind(dbx.Params{"id": budget.ID}).Execute(); err != nil {
		t.Fatal(err)
	}
	patch = env.doJSON(t, http.MethodPatch, "/api/tokenpulse/notify/budgets/"+budget.ID, tok, map[string]any{
		"thresholds": []int{60, 50, 60},
	})
	if patch.Code != http.StatusOK {
		t.Fatalf("patch same thresholds: %d %s", patch.Code, patch.Body.String())
	}
	stored, err = env.app.FindRecordById("budgets", budget.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.GetInt("alert_level") != 60 {
		t.Fatalf("unchanged thresholds must preserve alert_level=60, got %d", stored.GetInt("alert_level"))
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

func TestUnifiedUSDFormattingAndBudgetCostUnavailable(t *testing.T) {
	// Sub-cent precision & thousands commas must match profile cards and web currency formatting.
	if got := formatUSD(0.0042); got != "$0.0042" {
		t.Fatalf("formatUSD(0.0042) = %q, want $0.0042", got)
	}
	if got := formatUSD(1234.56); got != "$1,234.56" {
		t.Fatalf("formatUSD(1234.56) = %q, want $1,234.56", got)
	}
	if got := formatUSD(0); got != "$0.00" {
		t.Fatalf("formatUSD(0) = %q, want $0.00", got)
	}

	env := newTestEnv(t)
	_, tok := env.createUser(t, "budget-unpriced@example.com", "member", "", false)
	env.addDeviceUsage(t, tok, protocol.UsageRecordDTO{
		Tool:        "claude-code",
		Model:       "totally-unpriced-budget-model",
		InputTokens: 50_000,
		RecordedAt:  time.Now().UTC(),
	})

	limit := 10.0
	metric := protocol.BudgetMetricCost
	period := protocol.BudgetPeriodMonth
	tz := "UTC"
	name := "Unpriced Cost Budget"
	if r := env.doJSON(t, http.MethodPost, "/api/tokenpulse/notify/budgets", tok, protocol.UpsertBudgetRequest{
		Name:   &name,
		Metric: &metric,
		Period: &period,
		Limit:  &limit,
		TZ:     &tz,
	}); r.Code != http.StatusCreated {
		t.Fatalf("create budget: HTTP %d %s", r.Code, r.Body.String())
	}

	stResp := env.doJSON(t, http.MethodGet, "/api/tokenpulse/notify/budgets/status", tok, nil)
	var statuses []protocol.BudgetStatus
	if stResp.Code != http.StatusOK || json.Unmarshal(stResp.Body.Bytes(), &statuses) != nil || len(statuses) != 1 {
		t.Fatalf("budget status: HTTP %d %s", stResp.Code, stResp.Body.String())
	}
	if !statuses[0].CostUnavailable || statuses[0].PartialCost || statuses[0].Used != 0 {
		t.Fatalf("expected CostUnavailable=true Used=0 for unpriced cost budget, got %+v", statuses[0])
	}
}

func TestDegradedChannelShortCircuitAndConcurrentDispatch(t *testing.T) {
	t.Setenv("TOKENPULSE_NOTIFY_ALLOW_PRIVATE", "true")
	t.Setenv("TOKENPULSE_RATE_LIMIT", "false")
	env := newTestEnv(t)

	_, aliceTok := env.createUser(t, "alice-hol@example.com", "member", "core", false)

	// Dead channel server: sleeps briefly, then abruptly closes the TCP connection (transport error).
	var deadHits atomic.Int32
	deadSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		deadHits.Add(1)
		time.Sleep(30 * time.Millisecond)
		if hj, ok := w.(http.Hijacker); ok {
			if conn, _, err := hj.Hijack(); err == nil {
				_ = conn.Close()
				return
			}
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer deadSrv.Close()

	// Healthy channel server.
	var healthyHits atomic.Int32
	healthySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		healthyHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer healthySrv.Close()

	createChan := func(name, url string) protocol.NotificationChannelDTO {
		rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/notify/channels", aliceTok, map[string]any{
			"name": name,
			"type": "webhook",
			"url":  url,
		})
		if rec.Code != http.StatusCreated {
			t.Fatalf("create channel %s: %d %s", name, rec.Code, rec.Body.String())
		}
		var dto protocol.NotificationChannelDTO
		_ = json.Unmarshal(rec.Body.Bytes(), &dto)
		return dto
	}
	deadCh := createChan("Dead Hook", deadSrv.URL+"/dead")
	healthyCh := createChan("Healthy Hook", healthySrv.URL+"/ok")

	// Create 3 budgets referencing the same dead channel (budget 1 also references healthyCh).
	for i, chans := range [][]string{
		{deadCh.ID, healthyCh.ID},
		{deadCh.ID},
		{deadCh.ID},
	} {
		rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/notify/budgets", aliceTok, map[string]any{
			"name":        "HOL Budget " + string(rune('A'+i)),
			"scope":       "personal",
			"metric":      "tokens",
			"period":      "day",
			"limit":       100,
			"thresholds":  []int{80},
			"tz":          "UTC",
			"channel_ids": chans,
		})
		if rec.Code != http.StatusCreated {
			t.Fatalf("create budget %d: %d %s", i, rec.Code, rec.Body.String())
		}
	}

	day := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	env.addDeviceUsage(t, aliceTok, protocol.UsageRecordDTO{
		Tool:        "claude-code",
		Model:       "claude-sonnet-4-5-20250929",
		InputTokens: 200,
		RecordedAt:  day.Add(-5 * time.Minute),
	})

	n := &notifier{
		app:     env.app,
		pricing: env.pricingSvc,
		sender:  notify.NewSender(true),
		now:     func() time.Time { return day },
	}

	// Single tick: dead channel must be dialed only ONCE despite 3 triggered budgets,
	// while the healthy channel still receives its delivery.
	n.runOnce(context.Background())
	if got := deadHits.Load(); got != 1 {
		t.Fatalf("expected dead channel to be short-circuited after 1 attempt in same tick, got %d hits", got)
	}
	if got := healthyHits.Load(); got != 1 {
		t.Fatalf("expected healthy channel to receive 1 delivery, got %d", got)
	}

	// On the next tick, per-tick degradation resets so budgets 2 & 3 retry deadCh once.
	n.runOnce(context.Background())
	if got := deadHits.Load(); got != 2 {
		t.Fatalf("expected dead channel to be retried once on next tick (total 2 hits), got %d", got)
	}
}

func TestDeviceAlertPatchPrunesDeletedDevicesAndHookCleansRefs(t *testing.T) {
	t.Setenv("TOKENPULSE_NOTIFY_ALLOW_PRIVATE", "true")
	t.Setenv("TOKENPULSE_RATE_LIMIT", "false")
	env := newTestEnv(t)

	_, adminTok := env.createUser(t, "admin-dap@example.com", "admin", "core", false)
	_, bobTok := env.createUser(t, "bob-dap@example.com", "member", "core", false)

	devA := env.createDevice(t, adminTok, "Admin Dev A")
	devB := env.createDevice(t, adminTok, "Admin Dev B")
	devBob := env.createDevice(t, bobTok, "Bob Dev")

	chResp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/notify/channels", adminTok, map[string]any{
		"name":    "Alert Ch",
		"type":    protocol.NotifyChannelWebhook,
		"enabled": true,
		"url":     "http://127.0.0.1:9999/hook",
	})
	if chResp.Code != http.StatusCreated {
		t.Fatalf("create channel: HTTP %d %s", chResp.Code, chResp.Body.String())
	}
	var ch protocol.NotificationChannelDTO
	_ = json.Unmarshal(chResp.Body.Bytes(), &ch)

	alertResp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/notify/device-alerts", adminTok, map[string]any{
		"name":            "Watch AB",
		"scope":           protocol.NotifyScopeGlobal,
		"device_ids":      []string{devA.DeviceID, devB.DeviceID, devBob.DeviceID},
		"offline_minutes": 15,
		"tz":              "UTC",
		"locale":          "en",
		"channel_ids":     []string{ch.ID},
		"enabled":         true,
	})
	if alertResp.Code != http.StatusCreated {
		t.Fatalf("create device alert: HTTP %d %s", alertResp.Code, alertResp.Body.String())
	}
	var alert protocol.DeviceAlertDTO
	_ = json.Unmarshal(alertResp.Body.Bytes(), &alert)

	// 1. Deleting devA via API triggers OnRecordAfterDeleteSuccess("devices") and cleans device_ids.
	delResp := env.doJSON(t, http.MethodDelete, "/api/tokenpulse/devices/"+devA.DeviceID, adminTok, nil)
	if delResp.Code != http.StatusNoContent {
		t.Fatalf("delete devA: HTTP %d %s", delResp.Code, delResp.Body.String())
	}
	reloaded, err := env.app.FindRecordById("device_alerts", alert.ID)
	if err != nil {
		t.Fatalf("reload alert: %v", err)
	}
	afterDelIDs := decodeStringSlice(reloaded.Get("device_ids"))
	if len(afterDelIDs) != 2 || afterDelIDs[0] != devB.DeviceID || afterDelIDs[1] != devBob.DeviceID {
		t.Fatalf("expected devA removed by delete hook, got device_ids=%v", afterDelIDs)
	}

	// 2. Simulate a stale deleted device ID in DB and PATCH enabled=false without device_ids.
	if _, err := env.app.DB().NewQuery("UPDATE device_alerts SET device_ids = {:ids} WHERE id = {:id}").
		Bind(dbx.Params{"ids": `["stale-deleted-dev","` + devB.DeviceID + `","` + devBob.DeviceID + `"]`, "id": alert.ID}).
		Execute(); err != nil {
		t.Fatalf("seed stale device_ids: %v", err)
	}
	patchResp := env.doJSON(t, http.MethodPatch, "/api/tokenpulse/notify/device-alerts/"+alert.ID, adminTok, map[string]any{
		"enabled": false,
	})
	if patchResp.Code != http.StatusOK {
		t.Fatalf("PATCH enabled=false with stale device_id: HTTP %d %s", patchResp.Code, patchResp.Body.String())
	}
	var patched protocol.DeviceAlertDTO
	_ = json.Unmarshal(patchResp.Body.Bytes(), &patched)
	if patched.Enabled {
		t.Fatal("expected enabled=false")
	}
	if len(patched.DeviceIDs) != 2 || patched.DeviceIDs[0] != devB.DeviceID || patched.DeviceIDs[1] != devBob.DeviceID {
		t.Fatalf("expected stale device ID pruned on PATCH, got %v", patched.DeviceIDs)
	}

	// 3. Narrowing scope global -> personal must still reject Bob's surviving device ID.
	narrowResp := env.doJSON(t, http.MethodPatch, "/api/tokenpulse/notify/device-alerts/"+alert.ID, adminTok, map[string]any{
		"scope": protocol.NotifyScopePersonal,
	})
	if narrowResp.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when narrowing global->personal with Bob's surviving device, got %d body=%s",
			narrowResp.Code, narrowResp.Body.String())
	}
}

func TestNotificationPatchPreservesConcurrentEvaluatorState(t *testing.T) {
	t.Setenv("TOKENPULSE_NOTIFY_ALLOW_PRIVATE", "true")
	t.Setenv("TOKENPULSE_RATE_LIMIT", "false")
	env := newTestEnv(t)

	_, aliceTok := env.createUser(t, "alice-patchstate@example.com", "member", "core", false)
	chResp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/notify/channels", aliceTok, map[string]any{
		"name":    "State Ch",
		"type":    protocol.NotifyChannelWebhook,
		"enabled": true,
		"url":     "http://127.0.0.1:9999/hook",
	})
	if chResp.Code != http.StatusCreated {
		t.Fatalf("create state channel: HTTP %d %s", chResp.Code, chResp.Body.String())
	}
	var ch protocol.NotificationChannelDTO
	_ = json.Unmarshal(chResp.Body.Bytes(), &ch)

	// 1. Budget: PATCH name preserves alert_period, alert_level, last_error; PATCH limit resets watermark.
	bResp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/notify/budgets", aliceTok, map[string]any{
		"name":        "Monthly Cost",
		"scope":       protocol.NotifyScopePersonal,
		"metric":      protocol.BudgetMetricCost,
		"period":      protocol.BudgetPeriodMonth,
		"limit":       100,
		"thresholds":  []int{80, 100},
		"tz":          "UTC",
		"locale":      "en",
		"channel_ids": []string{ch.ID},
		"enabled":     true,
	})
	var b protocol.BudgetDTO
	_ = json.Unmarshal(bResp.Body.Bytes(), &b)

	if _, err := env.app.DB().NewQuery("UPDATE budgets SET alert_period = '2026-04', alert_level = 80, last_error = 'temp err' WHERE id = {:id}").
		Bind(dbx.Params{"id": b.ID}).Execute(); err != nil {
		t.Fatalf("seed budget state: %v", err)
	}
	if r := env.doJSON(t, http.MethodPatch, "/api/tokenpulse/notify/budgets/"+b.ID, aliceTok, map[string]any{"name": "Renamed Budget"}); r.Code != http.StatusOK {
		t.Fatalf("patch budget name: HTTP %d %s", r.Code, r.Body.String())
	}
	bRec, _ := env.app.FindRecordById("budgets", b.ID)
	if bRec.GetString("alert_period") != "2026-04" || bRec.GetInt("alert_level") != 80 || bRec.GetString("last_error") != "temp err" {
		t.Fatalf("budget PATCH name clobbered evaluator state: period=%q level=%d err=%q",
			bRec.GetString("alert_period"), bRec.GetInt("alert_level"), bRec.GetString("last_error"))
	}
	if r := env.doJSON(t, http.MethodPatch, "/api/tokenpulse/notify/budgets/"+b.ID, aliceTok, map[string]any{"limit": 200}); r.Code != http.StatusOK {
		t.Fatalf("patch budget limit: HTTP %d %s", r.Code, r.Body.String())
	}
	bRec, _ = env.app.FindRecordById("budgets", b.ID)
	if bRec.GetString("alert_period") != "" || bRec.GetInt("alert_level") != 0 || bRec.GetString("last_error") != "" {
		t.Fatalf("budget PATCH limit should reset watermark: period=%q level=%d err=%q",
			bRec.GetString("alert_period"), bRec.GetInt("alert_level"), bRec.GetString("last_error"))
	}

	// 2. Report schedule: PATCH name preserves last_period, last_error; PATCH frequency resets last_period.
	rResp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/notify/reports", aliceTok, map[string]any{
		"name":         "Daily Digest",
		"scope":        protocol.NotifyScopePersonal,
		"frequency":    protocol.ReportFrequencyDaily,
		"hour":         9,
		"tz":           "UTC",
		"include_cost": true,
		"locale":       "en",
		"channel_ids":  []string{ch.ID},
		"enabled":      true,
	})
	var rpt protocol.ReportScheduleDTO
	_ = json.Unmarshal(rResp.Body.Bytes(), &rpt)

	if _, err := env.app.DB().NewQuery("UPDATE report_schedules SET last_period = '2026-04-01', last_error = 'temp err' WHERE id = {:id}").
		Bind(dbx.Params{"id": rpt.ID}).Execute(); err != nil {
		t.Fatalf("seed report state: %v", err)
	}
	if r := env.doJSON(t, http.MethodPatch, "/api/tokenpulse/notify/reports/"+rpt.ID, aliceTok, map[string]any{"name": "Renamed Digest"}); r.Code != http.StatusOK {
		t.Fatalf("patch report name: HTTP %d %s", r.Code, r.Body.String())
	}
	rRec, _ := env.app.FindRecordById("report_schedules", rpt.ID)
	if rRec.GetString("last_period") != "2026-04-01" || rRec.GetString("last_error") != "temp err" {
		t.Fatalf("report PATCH name clobbered state: last_period=%q last_error=%q",
			rRec.GetString("last_period"), rRec.GetString("last_error"))
	}

	// 3. Device alert: PATCH name preserves device_states and last_error.
	daResp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/notify/device-alerts", aliceTok, map[string]any{
		"name":            "Offline Alert",
		"scope":           protocol.NotifyScopePersonal,
		"offline_minutes": 15,
		"tz":              "UTC",
		"locale":          "en",
		"channel_ids":     []string{ch.ID},
		"enabled":         true,
	})
	var da protocol.DeviceAlertDTO
	_ = json.Unmarshal(daResp.Body.Bytes(), &da)

	if _, err := env.app.DB().NewQuery("UPDATE device_alerts SET device_states = '{\"d1\":{\"offline_alerted\":true}}', last_error = 'temp err' WHERE id = {:id}").
		Bind(dbx.Params{"id": da.ID}).Execute(); err != nil {
		t.Fatalf("seed device_alert state: %v", err)
	}
	if r := env.doJSON(t, http.MethodPatch, "/api/tokenpulse/notify/device-alerts/"+da.ID, aliceTok, map[string]any{"name": "Renamed Alert"}); r.Code != http.StatusOK {
		t.Fatalf("patch device_alert name: HTTP %d %s", r.Code, r.Body.String())
	}
	daRec, _ := env.app.FindRecordById("device_alerts", da.ID)
	states := decodeDeviceAlertStates(daRec)
	if !states["d1"].OfflineAlerted || daRec.GetString("last_error") != "temp err" {
		t.Fatalf("device_alert PATCH name clobbered state: states=%+v last_error=%q", states, daRec.GetString("last_error"))
	}
}

func TestStartNotificationLoopGracefulWait(t *testing.T) {
	env := newTestEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	wait := StartNotificationLoop(ctx, env.app, env.pricingSvc)
	cancel()

	done := make(chan struct{})
	go func() {
		wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("StartNotificationLoop wait did not return promptly after ctx cancel")
	}
}

func TestStartNotificationLoopWaitsForCanceledGeneration(t *testing.T) {
	env := newTestEnv(t)
	oldCtx, cancelOld := context.WithCancel(context.Background())
	old := &notificationLoopEntry{ctx: oldCtx, done: make(chan struct{}), version: 1}
	old.wg.Add(1)
	releaseOld := make(chan struct{})
	go func() {
		<-releaseOld
		notificationLoops.mu.Lock()
		if notificationLoops.active[env.app] == old {
			delete(notificationLoops.active, env.app)
		}
		notificationLoops.mu.Unlock()
		old.wg.Done()
		close(old.done)
	}()

	notificationLoops.mu.Lock()
	if notificationLoops.active == nil {
		notificationLoops.active = make(map[core.App]*notificationLoopEntry)
	}
	previous, hadPrevious := notificationLoops.active[env.app]
	notificationLoops.active[env.app] = old
	notificationLoops.mu.Unlock()
	defer func() {
		cancelOld()
		select {
		case <-old.done:
		default:
			close(releaseOld)
			<-old.done
		}
		notificationLoops.mu.Lock()
		if hadPrevious {
			notificationLoops.active[env.app] = previous
		} else {
			delete(notificationLoops.active, env.app)
		}
		notificationLoops.mu.Unlock()
	}()

	cancelOld()
	ctx, cancel := context.WithCancel(context.Background())
	startDone := make(chan func(), 1)
	go func() {
		startDone <- StartNotificationLoop(ctx, env.app, env.pricingSvc)
	}()

	select {
	case <-startDone:
		t.Fatal("restart returned before the canceled loop finished")
	case <-time.After(50 * time.Millisecond):
	}
	close(releaseOld)
	var wait func()
	select {
	case wait = <-startDone:
	case <-time.After(time.Second):
		t.Fatal("restart did not register after the canceled loop finished")
	}

	waitDone := make(chan struct{})
	go func() {
		wait()
		close(waitDone)
	}()
	select {
	case <-waitDone:
		t.Fatal("restart returned the canceled generation wait function")
	case <-time.After(50 * time.Millisecond):
	}
	cancel()
	select {
	case <-waitDone:
	case <-time.After(time.Second):
		t.Fatal("restarted notification loop did not stop")
	}
}

func newDeviceHealthAlertFixture(t *testing.T) (*testEnv, *core.Record, *core.Record, string) {
	t.Helper()
	env := newTestEnv(t)
	owner, auth := env.createUser(t, "health@example.com", "member", "", false)
	id := env.createDevice(t, auth, "collector").DeviceID
	dev, err := env.app.FindRecordById("devices", id)
	if err != nil {
		t.Fatal(err)
	}
	create := func(collection string, fields map[string]any) *core.Record {
		t.Helper()
		col, err := env.app.FindCollectionByNameOrId(collection)
		if err != nil {
			t.Fatal(err)
		}
		rec := core.NewRecord(col)
		rec.Set("owner", owner.Id)
		rec.Set("name", "Health")
		rec.Set("enabled", true)
		for k, v := range fields {
			rec.Set(k, v)
		}
		if err := env.app.Save(rec); err != nil {
			t.Fatal(err)
		}
		return rec
	}
	channel := create("notification_channels", map[string]any{"type": protocol.NotifyChannelWebhook})
	rule := create("device_alerts", map[string]any{
		"scope": protocol.NotifyScopePersonal, "tz": "UTC", "locale": "en",
		"offline_minutes": 15, "notify_recovery": true,
		"include_health_errors": true, "channels": []string{channel.Id},
	})
	return env, dev, rule, auth
}

func TestDeviceAlertHealthDispatchDuringThresholdPatch(t *testing.T) {
	env, dev, rule, auth := newDeviceHealthAlertFixture(t)
	now := time.Now().UTC()
	dev.Set("last_seen", now)
	dev.Set("collection_health", storedCollectionHealth{ReceivedAt: now, Health: &protocol.CollectionHealth{
		StartedAt: now.Add(-time.Hour), SharedRootError: true, Tools: []protocol.ToolHealth{},
	}})
	if err := env.app.Save(dev); err != nil {
		t.Fatal(err)
	}
	rule.Set("device_states", map[string]deviceAlertState{
		dev.Id: {HealthSig: "shared_root_error", HealthSeenCount: 1},
	})
	if err := env.app.Save(rule); err != nil {
		t.Fatal(err)
	}
	n := newNotifier(env.app, env.pricingSvc)
	n.now = func() time.Time { return now }
	var events []string
	dispatch := func(_ context.Context, _ string, _ []string, msg notify.Message) (int, int, string) {
		events = append(events, msg.Event)
		resp := env.doJSON(t, http.MethodPatch, "/api/tokenpulse/notify/device-alerts/"+rule.Id, auth,
			map[string]any{"offline_minutes": 30})
		if resp.Code != http.StatusOK {
			t.Fatalf("patch threshold: HTTP %d", resp.Code)
		}
		return 1, 1, ""
	}
	for i := range 2 {
		if err := n.evaluateDeviceAlertWithDispatch(t.Context(), rule, dispatch); err != nil {
			t.Fatal(err)
		}
		var err error
		rule, err = env.app.FindRecordById("device_alerts", rule.Id)
		if err != nil {
			t.Fatal(err)
		}
		st := decodeDeviceAlertStates(rule)[dev.Id]
		if rule.GetInt("offline_minutes") != 30 || !st.HealthAlerted || st.HealthSeenCount != 2+i ||
			rule.GetDateTime("last_triggered_at").IsZero() || !slices.Equal(events, []string{"device.health_error"}) {
			t.Fatalf("check %d lost delivery state or repeated alert: state=%+v events=%v", i, st, events)
		}
	}
}

func TestDeviceAlertScopeResetABA(t *testing.T) {
	env, dev, rule, auth := newDeviceHealthAlertFixture(t)
	owner, err := env.app.FindRecordById("users", rule.GetString("owner"))
	if err != nil {
		t.Fatal(err)
	}
	owner.Set("role", "admin")
	if err := env.app.Save(owner); err != nil {
		t.Fatal(err)
	}
	rule.Set("device_ids", []string{dev.Id})
	rule.Set("device_states", map[string]deviceAlertState{})
	if err := env.app.Save(rule); err != nil {
		t.Fatal(err)
	}
	for _, scope := range []string{protocol.NotifyScopeGlobal, protocol.NotifyScopePersonal} {
		resp := env.doJSON(t, http.MethodPatch, "/api/tokenpulse/notify/device-alerts/"+rule.Id, auth,
			map[string]any{"scope": scope})
		if resp.Code != http.StatusOK {
			t.Fatalf("patch scope: HTTP %d", resp.Code)
		}
	}
	write := func(snapshot *core.Record, states map[string]deviceAlertState) *core.Record {
		t.Helper()
		if err := updateDeviceAlertState(env.app, snapshot, states, "", nil); err != nil {
			t.Fatal(err)
		}
		current, err := env.app.FindRecordById("device_alerts", rule.Id)
		if err != nil {
			t.Fatal(err)
		}
		return current
	}
	states := map[string]deviceAlertState{dev.Id: {OfflineAlerted: true}}
	current := write(rule, states)
	if current.GetString("scope") != protocol.NotifyScopePersonal || len(decodeDeviceAlertStates(current)) != 0 ||
		current.GetString("device_states") == rule.GetString("device_states") {
		t.Fatal("stale evaluation crossed a scope reset")
	}
	// A fresh check can write and clear alerts without losing the reset version.
	active := write(current, states)
	if !decodeDeviceAlertStates(active)[dev.Id].OfflineAlerted {
		t.Fatal("fresh evaluation after reset was discarded")
	}
	if cleared := write(active, nil); cleared.GetString("device_states") != current.GetString("device_states") {
		t.Fatal("clearing the last alert lost the reset version")
	}
}

func TestDeviceAlertResetVersionIsInternal(t *testing.T) {
	env, dev, rule, auth := newDeviceHealthAlertFixture(t)
	const path = "/api/tokenpulse/notify/device-alerts"
	patch := env.doJSON(t, http.MethodPatch, path+"/"+rule.Id, auth, map[string]any{"device_ids": []string{dev.Id}})
	list := env.doJSON(t, http.MethodGet, path, auth, nil)
	for _, resp := range []*httptest.ResponseRecorder{patch, list} {
		body := resp.Body.String()
		if resp.Code != http.StatusOK || !strings.Contains(body, rule.Id) {
			t.Fatalf("expected device alert in response, HTTP %d", resp.Code)
		}
		if strings.Contains(body, "device_states") || strings.Contains(body, "_reset") {
			t.Fatal("device alert response exposed internal state")
		}
	}
	load := func() *core.Record {
		t.Helper()
		current, err := env.app.FindRecordById("device_alerts", rule.Id)
		if err != nil {
			t.Fatal(err)
		}
		var raw map[string]json.RawMessage
		if err := current.UnmarshalJSONField("device_states", &raw); err != nil || raw["_reset"] == nil {
			t.Fatal("missing persisted reset metadata")
		}
		return current
	}
	rule = load()
	if len(decodeDeviceAlertStates(rule)) != 0 {
		t.Fatal("reset metadata was decoded as a device")
	}
	now := time.Now().UTC()
	dev.Set("last_seen", now)
	dev.Set("collection_health", storedCollectionHealth{ReceivedAt: now, Health: &protocol.CollectionHealth{
		StartedAt: now.Add(-time.Hour), SharedRootError: true, Tools: []protocol.ToolHealth{},
	}})
	if err := env.app.Save(dev); err != nil {
		t.Fatal(err)
	}
	n := newNotifier(env.app, env.pricingSvc)
	n.now = func() time.Time { return now }
	if err := n.evaluateDeviceAlertWithDispatch(t.Context(), rule, func(context.Context, string, []string, notify.Message) (int, int, string) {
		t.Fatal("unexpected dispatch on first health check")
		return 0, 0, ""
	}); err != nil {
		t.Fatal(err)
	}
	got := decodeDeviceAlertStates(load())
	if len(got) != 1 || got[dev.Id].HealthSeenCount != 1 {
		t.Fatal("expected only the monitored device after evaluation")
	}
}

func TestDeviceAlertOfflineCleanupAfterScopePatch(t *testing.T) {
	env, dev, rule, auth := newDeviceHealthAlertFixture(t)
	owner, err := env.app.FindRecordById("users", rule.GetString("owner"))
	if err != nil {
		t.Fatal(err)
	}
	owner.Set("role", "admin")
	if err := env.app.Save(owner); err != nil {
		t.Fatal(err)
	}
	dev.Set("last_seen", time.Now().UTC())
	dev.Set("offline", true)
	if err := env.app.Save(dev); err != nil {
		t.Fatal(err)
	}
	// Clearing the pending streak would still write the old offline alert back.
	rule.Set("device_ids", []string{dev.Id})
	rule.Set("device_states", map[string]deviceAlertState{
		dev.Id: {OfflineAlerted: true, HealthSig: "shared_root_error", HealthSeenCount: 1},
	})
	if err := env.app.Save(rule); err != nil {
		t.Fatal(err)
	}
	resp := env.doJSON(t, http.MethodPatch, "/api/tokenpulse/notify/device-alerts/"+rule.Id, auth,
		map[string]any{"scope": protocol.NotifyScopeGlobal})
	if resp.Code != http.StatusOK {
		t.Fatalf("patch scope: HTTP %d", resp.Code)
	}
	n := newNotifier(env.app, env.pricingSvc)
	if err := n.evaluateDeviceAlert(t.Context(), rule); err != nil {
		t.Fatal(err)
	}
	current, err := env.app.FindRecordById("device_alerts", rule.Id)
	if err != nil {
		t.Fatal(err)
	}
	if current.GetString("scope") != protocol.NotifyScopeGlobal || len(decodeDeviceAlertStates(current)) != 0 {
		t.Fatal("stale offline cleanup restored pre-PATCH state")
	}
}

func TestDeviceAlertOfflineCleanupPersistsWithoutPatch(t *testing.T) {
	env, dev, rule, _ := newDeviceHealthAlertFixture(t)
	now := time.Now().UTC()
	n := newNotifier(env.app, env.pricingSvc)
	n.now = func() time.Time { return now }
	dev.Set("last_seen", now)
	dev.Set("collection_health", storedCollectionHealth{ReceivedAt: now, Health: &protocol.CollectionHealth{
		StartedAt: now.Add(-time.Hour), SharedRootError: true, Tools: []protocol.ToolHealth{},
	}})
	rule.Set("device_ids", []string{dev.Id})
	if err := env.app.Save(rule); err != nil {
		t.Fatal(err)
	}
	var events []string
	dispatch := func(_ context.Context, _ string, _ []string, msg notify.Message) (int, int, string) {
		events = append(events, msg.Event)
		return 1, 1, ""
	}
	check := func(offline bool, want deviceAlertState, wantEvents ...string) {
		t.Helper()
		dev.Set("offline", offline)
		if err := env.app.Save(dev); err != nil {
			t.Fatal(err)
		}
		if err := n.evaluateDeviceAlertWithDispatch(t.Context(), rule, dispatch); err != nil {
			t.Fatal(err)
		}
		var err error
		rule, err = env.app.FindRecordById("device_alerts", rule.Id)
		if err != nil {
			t.Fatal(err)
		}
		states := decodeDeviceAlertStates(rule)
		if states[dev.Id] != want || !slices.Equal(events, wantEvents) {
			t.Fatalf("persisted state=%+v events=%v, want %+v %v", states[dev.Id], events, want, wantEvents)
		}
	}
	pending := deviceAlertState{HealthSig: "shared_root_error", HealthSeenCount: 1}
	check(false, pending)
	check(true, deviceAlertState{})
	if rule.GetString("device_states") != "{}" {
		t.Fatal("offline cleanup did not persist an empty state map")
	}
	check(false, pending)
	check(false, deviceAlertState{HealthSig: pending.HealthSig, HealthSeenCount: 2, HealthAlerted: true}, "device.health_error")
}

func TestDeviceHealthAlertShutdownWithEmptySnapshot(t *testing.T) {
	env, _, _, auth := newDeviceHealthAlertFixture(t)
	device := env.createDevice(t, auth, "empty")
	params := dbx.Params{"id": device.DeviceID}
	if _, err := env.app.DB().NewQuery("UPDATE devices SET collection_health = '' WHERE id = {:id}").Bind(params).Execute(); err != nil {
		t.Fatal(err)
	}
	resp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", device.DeviceToken, protocol.HeartbeatRequest{Offline: true})
	if resp.Code != http.StatusOK {
		t.Fatalf("shutdown heartbeat: HTTP %d", resp.Code)
	}
	var count int
	if err := env.app.DB().NewQuery(`SELECT COUNT(*) FROM devices
		WHERE id = {:id} AND offline = 1 AND collection_health IS NULL`).Bind(params).Row(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatal("shutdown should leave the device offline with no snapshot")
	}
}

func TestDeviceHealthAlertShutdownRequiresNewSnapshot(t *testing.T) {
	for _, via := range []string{"direct", "status", "ingest"} {
		t.Run(via, func(t *testing.T) {
			env, _, rule, auth := newDeviceHealthAlertFixture(t)
			device := env.createDevice(t, auth, "restarted")
			active := deviceAlertState{HealthSig: "shared_root_error", HealthSeenCount: 2, HealthAlerted: true}
			rule.Set("device_states", map[string]deviceAlertState{device.DeviceID: active})
			if err := env.app.Save(rule); err != nil {
				t.Fatal(err)
			}
			now := time.Now().UTC().Add(-3 * time.Second)
			healthy := &protocol.CollectionHealth{StartedAt: now.Add(-time.Hour), Tools: []protocol.ToolHealth{}}
			heartbeat := func(req protocol.HeartbeatRequest) {
				t.Helper()
				resp := env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", device.DeviceToken, req)
				if resp.Code != http.StatusOK {
					t.Fatalf("heartbeat: HTTP %d", resp.Code)
				}
			}
			heartbeat(protocol.HeartbeatRequest{Timestamp: now.Add(-2 * time.Second), CollectionHealth: healthy})
			shutdown := protocol.HeartbeatRequest{Offline: true, Timestamp: now.Add(-time.Second)}
			if via == "status" {
				shutdown.CollectionHealth = healthy
			}
			heartbeat(shutdown)
			late := protocol.HeartbeatRequest{Timestamp: shutdown.Timestamp.Add(-500 * time.Millisecond), CollectionHealth: healthy}
			heartbeat(late)
			if dev, err := env.app.FindRecordById("devices", device.DeviceID); err != nil || !dev.GetBool("offline") {
				t.Fatalf("late heartbeat brought shutdown device online: %v", err)
			}
			if via == "status" {
				heartbeat(protocol.HeartbeatRequest{})
			} else if via == "ingest" {
				env.ingestRecords(t, device.DeviceToken, []protocol.UsageRecordDTO{{
					DedupKey: "restart", Tool: "fixture", Model: "fixture", InputTokens: 1, RecordedAt: now,
				}})
			}
			checkSnapshot := func(marked bool, sent time.Time) {
				t.Helper()
				dev, err := env.app.FindRecordById("devices", device.DeviceID)
				wantOnline := via != "direct" || !marked
				if err != nil || isDeviceOnline(dev, time.Now().UTC()) != wantOnline {
					t.Fatalf("expected online=%t: %v", wantOnline, err)
				}
				var snapshot struct {
					storedCollectionHealth
					Offline   json.RawMessage `json:"offline"`
					OfflineAt json.RawMessage `json:"offline_at"`
				}
				if err := dev.UnmarshalJSONField("collection_health", &snapshot); err != nil {
					t.Fatal(err)
				}
				if snapshot.SentAt != sent.UnixNano() {
					t.Fatal("unexpected stored snapshot timestamp")
				}
				if marked {
					if string(snapshot.Offline) != "true" || string(snapshot.OfflineAt) != strconv.FormatInt(shutdown.Timestamp.UnixNano(), 10) {
						t.Fatal("shutdown marker or watermark changed before a new sample")
					}
				} else if snapshot.Offline != nil || snapshot.OfflineAt != nil {
					t.Fatal("new online snapshot retained shutdown metadata")
				}
			}
			n := newNotifier(env.app, env.pricingSvc)
			var events []string
			dispatch := func(_ context.Context, _ string, _ []string, msg notify.Message) (int, int, string) {
				events = append(events, msg.Event)
				return 1, 1, ""
			}
			check := func(want deviceAlertState, wantEvents ...string) {
				t.Helper()
				if err := n.evaluateDeviceAlertWithDispatch(t.Context(), rule, dispatch); err != nil {
					t.Fatal(err)
				}
				var err error
				rule, err = env.app.FindRecordById("device_alerts", rule.Id)
				if err != nil {
					t.Fatal(err)
				}
				if got := decodeDeviceAlertStates(rule)[device.DeviceID]; got != want || !slices.Equal(events, wantEvents) {
					t.Fatalf("state=%+v events=%v, want %+v %v", got, events, want, wantEvents)
				}
			}
			checkSnapshot(true, now.Add(-2*time.Second))
			check(active)
			// The last online sample predates both of these late arrivals.
			for _, sent := range []time.Time{late.Timestamp, shutdown.Timestamp} {
				heartbeat(protocol.HeartbeatRequest{Timestamp: sent, CollectionHealth: healthy})
				checkSnapshot(true, now.Add(-2*time.Second))
				check(active)
			}
			heartbeat(protocol.HeartbeatRequest{Timestamp: now, CollectionHealth: healthy})
			checkSnapshot(false, now)
			check(deviceAlertState{}, "device.health_recovered")
			// A second evaluation must not emit the same recovery again.
			check(deviceAlertState{}, "device.health_recovered")

			unhealthy := *healthy
			unhealthy.SharedRootError = true
			heartbeat(protocol.HeartbeatRequest{Timestamp: now.Add(time.Second), CollectionHealth: &unhealthy})
			checkSnapshot(false, now.Add(time.Second))
			check(deviceAlertState{HealthSig: active.HealthSig, HealthSeenCount: 1}, "device.health_recovered")
			check(active, "device.health_recovered", "device.health_error")
			heartbeat(protocol.HeartbeatRequest{Timestamp: now.Add(2 * time.Second), CollectionHealth: healthy})
			checkSnapshot(false, now.Add(2*time.Second))
			check(deviceAlertState{}, "device.health_recovered", "device.health_error", "device.health_recovered")
		})
	}
}

func TestDeviceHealthAlertRequiresFreshSnapshotForRecovery(t *testing.T) {
	env, dev, rule, _ := newDeviceHealthAlertFixture(t)
	id := dev.Id
	now := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	health := protocol.CollectionHealth{
		StartedAt: now.Add(-time.Hour), HeartbeatIntervalMS: 30000, Tools: []protocol.ToolHealth{},
	}
	anomaly := health
	anomaly.SharedRootError = true
	stale := storedCollectionHealth{ReceivedAt: now.Add(-2 * time.Minute), Health: &anomaly}
	fresh := storedCollectionHealth{ReceivedAt: now, Health: &health}
	dev.Set("last_seen", now)
	dev.Set("offline", false)
	active := deviceAlertState{HealthSig: "shared_root_error", HealthSeenCount: 2, HealthAlerted: true}
	n := newNotifier(env.app, env.pricingSvc)
	n.now = func() time.Time { return now }
	var events []string
	dispatch := func(_ context.Context, _ string, _ []string, msg notify.Message) (int, int, string) {
		events = append(events, msg.Event)
		return 1, 1, ""
	}
	seed := func(state deviceAlertState, notifyRecovery bool) {
		t.Helper()
		events = nil
		rule.Set("notify_recovery", notifyRecovery)
		rule.Set("device_states", map[string]deviceAlertState{id: state})
		if err := env.app.Save(rule); err != nil {
			t.Fatal(err)
		}
	}
	evaluate := func(snapshot any) deviceAlertState {
		t.Helper()
		dev.Set("collection_health", snapshot)
		if err := env.app.Save(dev); err != nil {
			t.Fatal(err)
		}
		if !isDeviceOnline(dev, now) {
			t.Fatal("expected the recent usage report to keep the device online")
		}
		if err := n.evaluateDeviceAlertWithDispatch(t.Context(), rule, dispatch); err != nil {
			t.Fatal(err)
		}
		var err error
		rule, err = env.app.FindRecordById("device_alerts", rule.Id)
		if err != nil {
			t.Fatal(err)
		}
		return decodeDeviceAlertStates(rule)[id]
	}
	seed(active, true)
	if got := evaluate(stale); got != active || len(events) != 0 {
		t.Fatalf("stale snapshot changed active alert: state=%+v events=%v", got, events)
	}
	future := storedCollectionHealth{ReceivedAt: now.Add(maxFutureUsageSkew + time.Second), Health: &health}
	if got := evaluate(future); got != active || len(events) != 0 {
		t.Fatalf("far-future snapshot changed active alert: state=%+v events=%v", got, events)
	}
	for _, empty := range []string{"", "{}"} {
		if got := evaluate(empty); got != active || len(events) != 0 {
			t.Fatalf("empty snapshot %q changed active alert: state=%+v events=%v", empty, got, events)
		}
	}
	if got := evaluate(fresh); got != (deviceAlertState{}) || len(events) != 1 || events[0] != "device.health_recovered" {
		t.Fatalf("fresh healthy snapshot should recover once: state=%+v events=%v", got, events)
	}

	newAnomaly := anomaly
	newAnomaly.UploadFailures = 3
	seed(active, true)
	if got := evaluate(storedCollectionHealth{ReceivedAt: now, Health: &newAnomaly}); !got.HealthAlerted || got.HealthSeenCount != 1 || got.HealthSig == active.HealthSig || len(events) != 0 {
		t.Fatalf("signature change should retain active alert and restart streak: state=%+v events=%v", got, events)
	}
	if got := evaluate(storedCollectionHealth{ReceivedAt: now, Health: &newAnomaly}); !got.HealthAlerted || got.HealthSeenCount != 2 || len(events) != 0 {
		t.Fatalf("new anomaly streak should not duplicate an active alert: state=%+v events=%v", got, events)
	}
	if got := evaluate(fresh); got != (deviceAlertState{}) || len(events) != 1 || events[0] != "device.health_recovered" {
		t.Fatalf("healthy snapshot should recover after a changed anomaly: state=%+v events=%v", got, events)
	}

	seed(active, false)
	if got := evaluate(stale); got != active || len(events) != 0 {
		t.Fatalf("stale snapshot silently cleared active alert: state=%+v events=%v", got, events)
	}
	if got := evaluate(fresh); got != (deviceAlertState{}) || len(events) != 0 {
		t.Fatalf("expected silent recovery: state=%+v events=%v", got, events)
	}

	pending := deviceAlertState{HealthSig: active.HealthSig, HealthSeenCount: 1}
	seed(pending, true)
	if got := evaluate(stale); got != (deviceAlertState{}) || len(events) != 0 {
		t.Fatalf("stale snapshot should reset pending streak: state=%+v events=%v", got, events)
	}
	if got := evaluate(storedCollectionHealth{ReceivedAt: now, Health: &anomaly}); got != pending || len(events) != 0 {
		t.Fatalf("fresh anomaly should restart at one: state=%+v events=%v", got, events)
	}
}

func TestDeviceHealthAlertOfflineTransitions(t *testing.T) {
	env, dev, rule, _ := newDeviceHealthAlertFixture(t)
	now := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	n := newNotifier(env.app, env.pricingSvc)
	n.now = func() time.Time { return now }
	health := protocol.CollectionHealth{StartedAt: now.Add(-time.Hour), Tools: []protocol.ToolHealth{}}
	anomaly := health
	anomaly.SharedRootError = true
	bad := storedCollectionHealth{ReceivedAt: now, Health: &anomaly}
	good := storedCollectionHealth{ReceivedAt: now, Health: &health}
	dev.Set("last_seen", now)
	dev.Set("offline", false)

	var deliveryErr string
	check := func(snapshot storedCollectionHealth, want deviceAlertState, wantEvents ...string) {
		t.Helper()
		dev.Set("collection_health", snapshot)
		if err := env.app.Save(dev); err != nil {
			t.Fatal(err)
		}
		var events []string
		dispatch := func(_ context.Context, _ string, _ []string, msg notify.Message) (int, int, string) {
			events = append(events, msg.Event)
			if deliveryErr != "" {
				return 1, 0, deliveryErr
			}
			return 1, 1, ""
		}
		if err := n.evaluateDeviceAlertWithDispatch(t.Context(), rule, dispatch); err != nil {
			t.Fatal(err)
		}
		var err error
		rule, err = env.app.FindRecordById("device_alerts", rule.Id)
		if err != nil {
			t.Fatal(err)
		}
		got := decodeDeviceAlertStates(rule)[dev.Id]
		if got != want || !slices.Equal(events, wantEvents) || rule.GetString("last_error") != deliveryErr {
			t.Fatalf("state=%+v events=%v error=%q, want %+v %v %q", got, events, rule.GetString("last_error"), want, wantEvents, deliveryErr)
		}
		deliveryErr = ""
	}

	empty := deviceAlertState{}
	pending := deviceAlertState{HealthSig: "shared_root_error", HealthSeenCount: 1}
	active := deviceAlertState{HealthSig: pending.HealthSig, HealthSeenCount: 2, HealthAlerted: true}
	check(bad, pending)
	check(good, empty)
	check(bad, pending)
	check(storedCollectionHealth{}, empty)
	check(bad, pending)
	dev.Set("offline", true)
	check(bad, empty)
	dev.Set("offline", false)
	check(bad, pending)
	now = now.Add(2 * time.Minute)
	check(bad, empty)
	dev.Set("last_seen", now)
	bad.ReceivedAt = now
	check(bad, pending)
	check(bad, active, "device.health_error")

	// Even a fresh healthy snapshot on a shutdown heartbeat cannot confirm recovery.
	dev.Set("offline", true)
	good.ReceivedAt = now
	check(good, active)
	offline := active
	offline.OfflineSince = now.Format(time.RFC3339)
	offline.OfflineAlerted = true
	now = now.Add(15 * time.Minute)
	deliveryErr = "delivery failed"
	check(good, active, "device.offline")
	check(good, offline, "device.offline")
	check(good, offline)
	dev.Set("offline", false)
	dev.Set("last_seen", now)
	check(good, active, "device.recovered")
	good.ReceivedAt = now
	deliveryErr = "delivery failed"
	check(good, active, "device.health_recovered")
	check(good, empty, "device.health_recovered")
	check(good, empty)

	bad.ReceivedAt = now
	check(bad, pending)
	deliveryErr = "delivery failed"
	check(bad, deviceAlertState{HealthSig: pending.HealthSig, HealthSeenCount: 2}, "device.health_error")
	check(bad, deviceAlertState{HealthSig: pending.HealthSig, HealthSeenCount: 3, HealthAlerted: true}, "device.health_error")
}

func TestBudgetThresholdReachedTokens(t *testing.T) {
	const limit int64 = 1_000_000

	for threshold := 1; threshold <= 200; threshold++ {
		exact := float64(limit * int64(threshold) / 100)
		for _, tc := range []struct {
			name string
			used float64
			want bool
		}{
			{name: "below", used: exact - 1, want: false},
			{name: "exact", used: exact, want: true},
			{name: "above", used: exact + 1, want: true},
		} {
			if got := budgetThresholdReached(protocol.BudgetMetricTokens, tc.used, float64(limit), threshold); got != tc.want {
				t.Fatalf("threshold %d %s: used=%v got=%v want=%v", threshold, tc.name, tc.used, got, tc.want)
			}
		}
	}
}

func TestBudgetThresholdReachedExactTokens(t *testing.T) {
	limit := float64(int64(1) << 54)
	if budgetThresholdReachedExactTokens((int64(1)<<53)-1, limit, 50) {
		t.Fatal("token count below the exact 50% boundary triggered")
	}
	if !budgetThresholdReachedExactTokens((int64(1)<<53)+1, limit, 50) {
		t.Fatal("token count above the exact 50% boundary did not trigger")
	}
}

func TestBudgetEvaluationDropsStaleConfigWrite(t *testing.T) {
	env := newTestEnv(t)
	owner, _ := env.createUser(t, "budget-stale@example.invalid", "member", "", false)
	col, err := env.app.FindCollectionByNameOrId("budgets")
	if err != nil {
		t.Fatal(err)
	}
	budget := core.NewRecord(col)
	budget.Set("owner", owner.Id)
	budget.Set("name", "Stale Evaluation")
	budget.Set("scope", protocol.NotifyScopePersonal)
	budget.Set("metric", protocol.BudgetMetricTokens)
	budget.Set("period", protocol.BudgetPeriodDay)
	budget.Set("limit_value", 1000)
	budget.Set("thresholds", []int{80})
	budget.Set("tz", "UTC")
	budget.Set("locale", "en")
	budget.Set("channels", []string{})
	budget.Set("enabled", true)
	if err := env.app.Save(budget); err != nil {
		t.Fatal(err)
	}
	stored, err := env.app.FindRecordById("budgets", budget.Id)
	if err != nil {
		t.Fatal(err)
	}
	config := budgetEvaluationConfigFromRecord(stored)
	if updated, err := updateBudgetEvaluationStateIfCurrent(env.app, budget.Id, "day:fixture", 80, "", time.Now().UTC(), config); err != nil || !updated {
		t.Fatalf("matching budget configuration was not updated: updated=%v err=%v", updated, err)
	}
	if _, err := env.app.DB().NewQuery(`
		UPDATE budgets
		SET thresholds = '[50]', alert_period = '', alert_level = 0, last_error = ''
		WHERE id = {:id}
	`).Bind(dbx.Params{"id": budget.Id}).Execute(); err != nil {
		t.Fatal(err)
	}
	if updated, err := updateBudgetEvaluationStateIfCurrent(env.app, budget.Id, "day:fixture", 80, "", time.Now().UTC(), config); err != nil {
		t.Fatal(err)
	} else if updated {
		t.Fatal("stale budget evaluation overwrote state after configuration changed")
	}
	current, err := env.app.FindRecordById("budgets", budget.Id)
	if err != nil {
		t.Fatal(err)
	}
	if current.GetInt("alert_level") != 0 || current.GetString("alert_period") != "" {
		t.Fatalf("stale evaluation changed the reset watermark: period=%q level=%d", current.GetString("alert_period"), current.GetInt("alert_level"))
	}
}

func TestChannelDeliveryStatusRejectsOlderVersion(t *testing.T) {
	env := newTestEnv(t)
	owner, _ := env.createUser(t, "channel-version@example.invalid", "member", "", false)
	col, err := env.app.FindCollectionByNameOrId("notification_channels")
	if err != nil {
		t.Fatal(err)
	}
	channel := core.NewRecord(col)
	channel.Set("owner", owner.Id)
	channel.Set("name", "Versioned Channel")
	channel.Set("type", protocol.NotifyChannelWebhook)
	channel.Set("url", "http://example.invalid/hook")
	channel.Set("enabled", true)
	if err := env.app.Save(channel); err != nil {
		t.Fatal(err)
	}

	oldVersion := nextChannelDeliveryVersion(env.app, channel.Id)
	oldReady := make(chan struct{})
	releaseOld := make(chan struct{})
	oldDone := make(chan struct{})
	go func() {
		close(oldReady)
		<-releaseOld
		_ = updateChannelDeliveryStatusVersioned(env.app, channel.Id, oldVersion, true, "", time.Now().UTC())
		close(oldDone)
	}()
	<-oldReady
	newVersion := nextChannelDeliveryVersion(env.app, channel.Id)
	if err := updateChannelDeliveryStatusVersioned(env.app, channel.Id, newVersion, false, "new result", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	close(releaseOld)
	select {
	case <-oldDone:
	case <-time.After(time.Second):
		t.Fatal("older channel delivery did not finish")
	}
	current, err := env.app.FindRecordById("notification_channels", channel.Id)
	if err != nil {
		t.Fatal(err)
	}
	if current.GetString("last_status") != "error" || current.GetString("last_error") != "new result" {
		t.Fatalf("older delivery overwrote newer status: status=%q error=%q", current.GetString("last_status"), current.GetString("last_error"))
	}
}

func TestBudgetPeriodWindowUsesRawBoundaryTime(t *testing.T) {
	now := time.Date(2026, 12, 16, 23, 59, 59, int(999*time.Millisecond), time.UTC)
	_, periodKey, _, err := budgetPeriodWindow(protocol.BudgetPeriodDay, time.UTC, now)
	if err != nil {
		t.Fatal(err)
	}
	if periodKey != "day:2026-12-16" {
		t.Fatalf("boundary timestamp moved to the next period: %q", periodKey)
	}
}

func TestBudgetThresholdReachedCostDecimalBoundaries(t *testing.T) {
	cases := []struct {
		name      string
		used      float64
		limit     float64
		threshold int
	}{
		{name: "0.29 of 1.00", used: 0.29, limit: 1.00, threshold: 29},
		{name: "5.7 of 10.0", used: 5.7, limit: 10.0, threshold: 57},
		{name: "0.58 of 1.00", used: 0.58, limit: 1.00, threshold: 58},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			below := math.Nextafter(tc.used, 0)
			above := math.Nextafter(tc.used, math.Inf(1))
			if got := budgetThresholdReached(protocol.BudgetMetricCost, below, tc.limit, tc.threshold); got {
				t.Fatalf("just below threshold triggered: used=%v limit=%v threshold=%d", below, tc.limit, tc.threshold)
			}
			if got := budgetThresholdReached(protocol.BudgetMetricCost, tc.used, tc.limit, tc.threshold); !got {
				t.Fatalf("exact threshold did not trigger: used=%v limit=%v threshold=%d", tc.used, tc.limit, tc.threshold)
			}
			if got := budgetThresholdReached(protocol.BudgetMetricCost, above, tc.limit, tc.threshold); !got {
				t.Fatalf("just above threshold did not trigger: used=%v limit=%v threshold=%d", above, tc.limit, tc.threshold)
			}
		})
	}
}

func TestBudgetThresholdReachedRejectsInvalidInputs(t *testing.T) {
	for _, tc := range []struct {
		name      string
		metric    string
		used      float64
		limit     float64
		threshold int
	}{
		{name: "zero limit", metric: protocol.BudgetMetricTokens, used: 1, limit: 0, threshold: 1},
		{name: "negative limit", metric: protocol.BudgetMetricCost, used: 1, limit: -1, threshold: 1},
		{name: "nan limit", metric: protocol.BudgetMetricTokens, used: 1, limit: math.NaN(), threshold: 1},
		{name: "infinite limit", metric: protocol.BudgetMetricCost, used: 1, limit: math.Inf(1), threshold: 1},
		{name: "zero threshold", metric: protocol.BudgetMetricTokens, used: 1, limit: 1, threshold: 0},
		{name: "negative threshold", metric: protocol.BudgetMetricCost, used: 1, limit: 1, threshold: -1},
		{name: "unknown metric", metric: "unknown", used: 1, limit: 1, threshold: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := budgetThresholdReached(tc.metric, tc.used, tc.limit, tc.threshold); got {
				t.Fatalf("invalid input triggered: %+v", tc)
			}
		})
	}
}

func TestBudgetThresholdReachedNonDivisibleTokenLimit(t *testing.T) {
	const limit = 1001.0

	if got := budgetThresholdReached(protocol.BudgetMetricTokens, 290, limit, 29); got {
		t.Fatal("290 tokens must remain below 29% of a 1001-token limit")
	}
	if got := budgetThresholdReached(protocol.BudgetMetricTokens, 291, limit, 29); !got {
		t.Fatal("291 tokens must reach 29% of a 1001-token limit")
	}
}

func TestEvaluateBudgetExactThreshold(t *testing.T) {
	env := newTestEnv(t)
	owner, auth := env.createUser(t, "budget-exact@example.invalid", "member", "", false)
	device := env.createDevice(t, auth, "budget-host")
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)

	usageCol, err := env.app.FindCollectionByNameOrId("usage_records")
	if err != nil {
		t.Fatal(err)
	}
	usage := core.NewRecord(usageCol)
	usage.Set("dedup_key", "budget-exact")
	usage.Set("device", device.DeviceID)
	usage.Set("owner", owner.Id)
	usage.Set("tool", "fixture-tool")
	usage.Set("model", "fixture-model")
	usage.Set("input_tokens", 290_000)
	usage.Set("output_tokens", 0)
	usage.Set("cache_read_tokens", 0)
	usage.Set("cache_write_tokens", 0)
	usage.Set("cost_usd", 0)
	usage.Set("recorded_at", now.Add(-time.Minute))
	if err := env.app.Save(usage); err != nil {
		t.Fatal(err)
	}

	channelCol, err := env.app.FindCollectionByNameOrId("notification_channels")
	if err != nil {
		t.Fatal(err)
	}
	channel := core.NewRecord(channelCol)
	channel.Set("owner", owner.Id)
	channel.Set("name", "memory-channel")
	channel.Set("type", protocol.NotifyChannelWebhook)
	channel.Set("enabled", true)
	if err := env.app.Save(channel); err != nil {
		t.Fatal(err)
	}

	budgetCol, err := env.app.FindCollectionByNameOrId("budgets")
	if err != nil {
		t.Fatal(err)
	}
	budget := core.NewRecord(budgetCol)
	budget.Set("owner", owner.Id)
	budget.Set("name", "Exact Token Budget")
	budget.Set("scope", protocol.NotifyScopePersonal)
	budget.Set("metric", protocol.BudgetMetricTokens)
	budget.Set("period", protocol.BudgetPeriodDay)
	budget.Set("limit_value", 1_000_000)
	budget.Set("thresholds", []int{29})
	budget.Set("tz", "UTC")
	budget.Set("locale", "en")
	budget.Set("channels", []string{channel.Id})
	budget.Set("enabled", true)
	if err := env.app.Save(budget); err != nil {
		t.Fatal(err)
	}

	n := newNotifier(env.app, env.pricingSvc)
	n.now = func() time.Time { return now }
	dispatched := 0
	dispatch := func(_ context.Context, _ string, _ []string, _ notify.Message) (int, int, string) {
		dispatched++
		return 1, 1, ""
	}
	if err := n.evaluateBudgetWithDispatch(t.Context(), budget, dispatch); err != nil {
		t.Fatal(err)
	}
	stored, err := env.app.FindRecordById("budgets", budget.Id)
	if err != nil {
		t.Fatal(err)
	}
	if stored.GetInt("alert_level") != 29 {
		t.Fatalf("expected alert_level 29, got %d", stored.GetInt("alert_level"))
	}

	if err := n.evaluateBudgetWithDispatch(t.Context(), stored, dispatch); err != nil {
		t.Fatal(err)
	}
	if dispatched != 1 {
		t.Fatalf("expected one dispatch for the same-period threshold, got %d", dispatched)
	}
}

func TestFormatReportCost(t *testing.T) {
	cur := reportCost{usd: 2}
	prior := reportCost{usd: 10}
	partialCur := reportCost{usd: 2, partial: true}
	partialPrior := reportCost{usd: 10, partial: true}
	unpriced := reportCost{unavailable: true}
	for _, tc := range []struct {
		name, locale string
		cur, prior   reportCost
		want         string
	}{
		{"current partial zh", "zh", partialCur, prior, formatUSD(2) + "（部分计价）"},
		{"current partial en", "en", partialCur, prior, formatUSD(2) + " (partial pricing)"},
		{"prior partial", "en", cur, partialPrior, formatUSD(2)},
		{"both partial", "zh", partialCur, partialPrior, formatUSD(2) + "（部分计价）"},
		{"current unpriced zh", "zh", unpriced, prior, "暂无定价"},
		{"current unpriced en", "en", unpriced, prior, "N/A (unpriced)"},
		{"prior unpriced", "en", cur, unpriced, formatUSD(2)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := formatReportCost(tc.locale, tc.cur, tc.prior)
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
	t.Run("both priced", func(t *testing.T) {
		got := formatReportCost("en", cur, prior)
		if !strings.HasPrefix(got, formatUSD(2)) || !strings.Contains(got, "-80.0%") {
			t.Fatalf("expected current amount and -80.0%% change, got %q", got)
		}
	})
}

func newDailyReportFixture(t *testing.T) (*testEnv, string, *core.Record, time.Time) {
	t.Helper()
	env := newTestEnv(t)
	owner, auth := env.createUser(t, "report@example.com", "admin", "", false)
	now := time.Date(2026, 6, 3, 12, 0, 0, 0, time.UTC)
	col, err := env.app.FindCollectionByNameOrId("report_schedules")
	if err != nil {
		t.Fatal(err)
	}
	rec := core.NewRecord(col)
	rec.Set("owner", owner.Id)
	rec.Set("scope", protocol.NotifyScopePersonal)
	rec.Set("frequency", protocol.ReportFrequencyDaily)
	rec.Set("tz", "UTC")
	rec.Set("locale", "en")
	rec.Set("include_cost", true)
	return env, auth, rec, now
}

func TestBudgetAndReportScopeOwnersLiteralBOM(t *testing.T) {
	env := newTestEnv(t)
	const group = "\uFEFFteam"
	day := time.Date(2026, 6, 2, 12, 0, 0, 0, time.UTC)
	member := func(name, team string, share bool, count int64) string {
		t.Helper()
		user, auth := env.createUser(t, name+"@example.com", "member", team, share)
		env.addDeviceUsage(t, auth, protocol.UsageRecordDTO{RecordedAt: day, InputTokens: count})
		return user.Id
	}
	owner := member("owner", group, true, 1)
	member("peer", group, true, 2)
	private := member("private", group, false, 4)
	other := member("other", "team", true, 8)
	n := newNotifier(env.app, env.pricingSvc)
	for _, id := range []string{private, other} {
		if _, _, err := n.scopeOwners(id, protocol.NotifyScopeTeam, group); err == nil {
			t.Fatal("team scope accepted an owner without access")
		}
	}
	rule := func(collection string) *core.Record {
		t.Helper()
		col, err := env.app.FindCollectionByNameOrId(collection)
		if err != nil {
			t.Fatal(err)
		}
		rec := core.NewRecord(col)
		rec.Set("owner", owner)
		rec.Set("scope", protocol.NotifyScopeTeam)
		rec.Set("team_group", group)
		rec.Set("tz", "UTC")
		return rec
	}
	budget := rule("budgets")
	budget.Set("period", protocol.BudgetPeriodDay)
	budget.Set("metric", protocol.BudgetMetricTokens)
	usage, err := n.computeBudgetUsageDetails(t.Context(), budget, day.Add(time.Hour))
	if err != nil || usage.tokens != 3 {
		t.Errorf("budget got %d, want 3: %v", usage.tokens, err)
	}
	report := rule("report_schedules")
	report.Set("frequency", protocol.ReportFrequencyDaily)
	msg, err := n.buildReportMessage(t.Context(), report, day.AddDate(0, 0, 1))
	if err != nil || msg.Payload["total_tokens"] != int64(3) {
		t.Errorf("daily report got %v, want 3: %v", msg.Payload["total_tokens"], err)
	}
}

func TestBudgetAndDailyReportArchivedPricing(t *testing.T) {
	env, auth, report, now := newDailyReportFixture(t)
	day := now.AddDate(0, 0, -1)
	const model = "fixture-archive"
	device := env.addDeviceUsage(t, auth, protocol.UsageRecordDTO{
		RecordedAt: day, Tool: "fixture-tool", Model: model, InputTokens: 1_000_000,
	})
	prunePricingRecords(t, env, 1)
	if _, err := env.pricingSvc.UpsertManualPrice(protocol.UpdateModelPriceRequest{Model: model, InputCostPerToken: 1e-6}); err != nil {
		t.Fatal(err)
	}
	env.ingestRecords(t, device.DeviceToken, []protocol.UsageRecordDTO{
		{DedupKey: "late", RecordedAt: day.Add(time.Minute), Tool: "fixture-tool", Model: model, InputTokens: 1_000_000},
		{DedupKey: "prior", RecordedAt: day.AddDate(0, 0, -1), Tool: "fixture-tool", Model: model, InputTokens: 2_000_000},
	})
	n := newNotifier(env.app, env.pricingSvc)
	col, err := env.app.FindCollectionByNameOrId("budgets")
	if err != nil {
		t.Fatal(err)
	}
	budget := core.NewRecord(col)
	budget.Set("owner", report.GetString("owner"))
	budget.Set("scope", protocol.NotifyScopePersonal)
	budget.Set("period", protocol.BudgetPeriodDay)
	budget.Set("metric", protocol.BudgetMetricCost)
	budget.Set("tz", "UTC")
	usage, err := n.computeBudgetUsageDetails(t.Context(), budget, day.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if usage.tokens != 2_000_000 || usage.used != 1 || usage.costUnavailable || !usage.partialCost {
		t.Errorf("budget: tokens=%d cost=%g unavailable=%t partial=%t", usage.tokens, usage.used, usage.costUnavailable, usage.partialCost)
	}
	msg, err := n.buildReportMessage(t.Context(), report, now)
	if err != nil {
		t.Fatal(err)
	}
	if msg.Payload["total_cost_usd"] != 1.0 || msg.Payload["prev_total_cost_usd"] != 2.0 || msg.Payload["cost_partial"] != true ||
		msg.Payload["cost_unavailable"] == true || msg.Payload["prior_cost_partial"] != false ||
		!slices.Contains(msg.Lines, notifyLine("en", "cost", formatUSD(1)+" (partial pricing)")) {
		t.Errorf("daily report: cost=%v partial=%v lines=%v", msg.Payload["total_cost_usd"], msg.Payload["cost_partial"], msg.Lines)
	}
	for _, key := range []string{"top_tools", "top_models"} {
		items, _ := msg.Payload[key].([]map[string]any)
		if len(items) != 1 || items[0]["cost_usd"] != 1.0 || items[0]["cost_partial"] != true || items[0]["cost_unavailable"] != false {
			t.Errorf("daily report %s: %v", key, items)
		}
	}
}

func TestBuildReportMessagePartialCostPayload(t *testing.T) {
	env, auth, rec, now := newDailyReportFixture(t)
	cur, prior := now.AddDate(0, 0, -1), now.AddDate(0, 0, -2)
	// Both days have equal usage, but only one fifth of yesterday's usage is priced.
	env.addDeviceUsage(t, auth,
		protocol.UsageRecordDTO{RecordedAt: prior, Model: "gpt-4o", InputTokens: 5_000_000},
		protocol.UsageRecordDTO{RecordedAt: cur, Model: "gpt-4o", InputTokens: 1_000_000},
		protocol.UsageRecordDTO{RecordedAt: cur, Model: "fixture-unpriced", InputTokens: 4_000_000},
	)

	msg, err := newNotifier(env.app, env.pricingSvc).buildReportMessage(t.Context(), rec, now)
	if err != nil {
		t.Fatal(err)
	}
	if msg.Payload["cost_partial"] != true || msg.Payload["prior_cost_partial"] != false || msg.Payload["prior_cost_unavailable"] != false {
		t.Fatalf("unexpected partial pricing flags: current=%v prior=%v", msg.Payload["cost_partial"], msg.Payload["prior_cost_partial"])
	}
	cost, _ := msg.Payload["total_cost_usd"].(float64)
	prev, _ := msg.Payload["prev_total_cost_usd"].(float64)
	if cost <= 0 || math.Abs(prev-5*cost) > 1e-9 {
		t.Fatalf("expected a 1:5 priced cost ratio, got current=%v prior=%v", cost, prev)
	}

	want := formatUSD(cost) + " (partial pricing)"
	var costLine, costField string
	for _, line := range msg.Lines {
		if strings.HasPrefix(line, notifyLine("en", "cost", "")) {
			costLine = line
		}
	}
	for _, field := range msg.Fields {
		if field.Label == notifyLabel("en", "cost") {
			costField = field.Value
		}
	}
	if costLine != notifyLine("en", "cost", want) || costField != want {
		t.Fatalf("expected %q without a delta, got line=%q field=%q", want, costLine, costField)
	}
}

func TestBuildReportMessageTopRankings(t *testing.T) {
	env, auth, rec, now := newDailyReportFixture(t)
	cur, prior := now.AddDate(0, 0, -1), now.AddDate(0, 0, -2)
	const dated = "provider-a/FIXTURE-ALPHA-2026-01-01"
	for _, price := range []protocol.UpdateModelPriceRequest{
		{Model: dated, InputCostPerToken: 0.0125},
		{Model: "fixture-gamma", InputCostPerToken: 0},
	} {
		if _, err := env.pricingSvc.UpsertManualPrice(price); err != nil {
			t.Fatal(err)
		}
	}
	// Neither alias ranks in the raw top three. Only the dated alias has a price.
	env.addDeviceUsage(t, auth,
		protocol.UsageRecordDTO{RecordedAt: cur, Tool: "editor", Model: dated, InputTokens: 60},
		protocol.UsageRecordDTO{RecordedAt: cur, Tool: "agent", Model: "provider-b/fixture-alpha:free", InputTokens: 50},
		protocol.UsageRecordDTO{RecordedAt: cur, Tool: "shell", Model: "fixture-beta", InputTokens: 90},
		protocol.UsageRecordDTO{RecordedAt: cur, Tool: "batch", Model: "fixture-gamma", InputTokens: 80},
		protocol.UsageRecordDTO{RecordedAt: cur, Tool: "editor", Model: "fixture-delta", InputTokens: 70},
		protocol.UsageRecordDTO{RecordedAt: prior, Tool: " editor ", Model: " " + dated + " ", InputTokens: 20},
		protocol.UsageRecordDTO{RecordedAt: prior, Tool: "idle", Model: "fixture-idle"},
	)

	type rank struct {
		name                 string
		tokens               int64
		usd                  float64
		unavailable, partial bool
	}
	tools := []rank{
		{"editor", 130, 0.75, false, true},
		{"shell", 90, 0, true, false},
		{"batch", 80, 0, false, false},
	}
	models := []rank{
		{"fixture-alpha", 110, 0.75, false, true},
		{"fixture-beta", 90, 0, true, false},
		{"fixture-gamma", 80, 0, false, false},
	}
	for _, tc := range []struct {
		name          string
		at            time.Time
		includeCost   bool
		tools, models []rank
	}{
		{"merged top three", now, true, tools, models},
		{"hidden costs", now, false, tools, models},
		{"no zero usage padding", cur, true,
			[]rank{{"editor", 20, 0.25, false, false}},
			[]rank{{"fixture-alpha", 20, 0.25, false, false}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec.Set("include_cost", tc.includeCost)
			msg, err := newNotifier(env.app, env.pricingSvc).buildReportMessage(t.Context(), rec, tc.at)
			if err != nil {
				t.Fatal(err)
			}
			if len(msg.Sections) != 2 {
				t.Fatalf("got %d ranking sections, want 2", len(msg.Sections))
			}
			check := func(key, nameKey string, section notify.MessageSection, want []rank) {
				t.Helper()
				rows, ok := msg.Payload[key].([]map[string]any)
				if !ok || len(rows) != len(want) || len(section.Items) != len(want) || section.Title != notifyLabel("en", key) {
					t.Fatalf("%s: got %d rows and %d items under %q, want %d", key, len(rows), len(section.Items), section.Title, len(want))
				}
				var parts []string
				for i, r := range want {
					entry := map[string]any{nameKey: r.name, "total_tokens": r.tokens}
					if tc.includeCost {
						entry["cost_usd"] = r.usd
						entry["cost_unavailable"] = r.unavailable
						entry["cost_partial"] = r.partial
					}
					if !maps.Equal(rows[i], entry) {
						t.Errorf("%s rank %d: got %v, want %v", key, i+1, rows[i], entry)
					}
					value := strconv.FormatInt(r.tokens, 10)
					if item := section.Items[i]; item.Name != r.name || item.Value != value {
						t.Errorf("%s card rank %d: got %+v, want %s (%s)", key, i+1, item, r.name, value)
					}
					parts = append(parts, r.name+" ("+value+")")
				}
				if line := notifyLine("en", key, strings.Join(parts, ", ")); !slices.Contains(msg.Lines, line) {
					t.Errorf("missing report line %q", line)
				}
			}
			check("top_tools", "tool", msg.Sections[0], tc.tools)
			check("top_models", "model", msg.Sections[1], tc.models)
			lines := strings.ToLower(strings.Join(msg.Lines, "\n"))
			if strings.Contains(lines, "other") || strings.Contains(lines, "idle") {
				t.Error("report text includes Other or an idle tool/model")
			}
			if !tc.includeCost {
				for key := range msg.Payload {
					if strings.Contains(key, "cost") {
						t.Errorf("unexpected payload field %q with costs hidden", key)
					}
				}
				content := []string{lines, msg.Title, msg.CardTitle, msg.Subtitle, msg.ProgressSub, msg.Note}
				for _, field := range msg.Fields {
					content = append(content, field.Label, field.Value)
				}
				rendered := strings.ToLower(strings.Join(content, "\n"))
				for _, marker := range []string{"cost", "pricing", "usd", "$", "0.75", "0.25"} {
					if strings.Contains(rendered, marker) {
						t.Errorf("report with costs hidden contains %q", marker)
					}
				}
			}
		})
	}
}

func TestReportTopThreeFiltersBeforeLimitAndTrimsNames(t *testing.T) {
	// Ingest rejects blank names, so exercise the shared tool/model ranking directly.
	got := reportTopThree([]protocol.BreakdownItem{
		{Key: "idle"},
		{Key: "  first  ", TotalTokens: 3},
		{Key: "inactive", TotalTokens: -1},
		{Key: "   ", TotalTokens: 2},
		{Key: "third", TotalTokens: 1},
		{Key: "fourth", TotalTokens: 1},
	})
	want := []protocol.BreakdownItem{
		{Key: "first", TotalTokens: 3},
		{Key: "unknown", TotalTokens: 2},
		{Key: "third", TotalTokens: 1},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestAcquireChannelSendCanceledProbeReleasesWaiter(t *testing.T) {
	n := &notifier{channelStates: make(map[string]*channelTickState)}
	ownerCtx, cancelOwner := context.WithCancel(context.Background())
	_, _, ownerFinish, err := n.acquireChannelSend(ownerCtx, "channel")
	if err != nil || ownerFinish == nil {
		t.Fatalf("initial probe failed: finish=%v err=%v", ownerFinish != nil, err)
	}

	type acquireResult struct {
		finish func(error, string)
		err    error
	}
	resultCh := make(chan acquireResult, 1)
	go func() {
		_, _, finish, acquireErr := n.acquireChannelSend(context.Background(), "channel")
		resultCh <- acquireResult{finish: finish, err: acquireErr}
	}()
	waitForChannelProbe(t, n, "channel")
	cancelOwner()

	select {
	case result := <-resultCh:
		if result.err != nil || result.finish == nil {
			t.Fatalf("waiter did not acquire after owner cancellation: finish=%v err=%v", result.finish != nil, result.err)
		}
		result.finish(nil, "")
	case <-time.After(time.Second):
		ownerFinish(context.Canceled, "")
		t.Fatal("waiter remained blocked after probe context cancellation")
	}
	ownerFinish(context.Canceled, "")

	state := n.getChannelTickState("channel")
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.probing || state.probeCh != nil {
		t.Fatalf("probe state was not cleaned up: probing=%v probeChNil=%v", state.probing, state.probeCh == nil)
	}
}

type notificationPanicError struct{}

func (notificationPanicError) Error() string {
	panic("notification probe error")
}

func TestAcquireChannelSendPanicDuringOutcomeDoesNotPoisonState(t *testing.T) {
	n := &notifier{channelStates: make(map[string]*channelTickState)}
	_, _, finish, err := n.acquireChannelSend(context.Background(), "channel")
	if err != nil || finish == nil {
		t.Fatalf("initial probe failed: finish=%v err=%v", finish != nil, err)
	}

	done := make(chan struct{})
	go func() {
		finish(notificationPanicError{}, "")
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("panic during probe outcome did not release the probe")
	}

	state := n.getChannelTickState("channel")
	state.mu.Lock()
	if state.probing || state.probeCh != nil {
		state.mu.Unlock()
		t.Fatalf("probe state was not cleaned up after panic: probing=%v probeChNil=%v", state.probing, state.probeCh == nil)
	}
	state.mu.Unlock()

	_, _, nextFinish, err := n.acquireChannelSend(context.Background(), "channel")
	if err != nil || nextFinish == nil {
		t.Fatalf("next send could not re-probe: finish=%v err=%v", nextFinish != nil, err)
	}
	nextFinish(nil, "")
}

func TestRunRuleBatchIsolatesPanickingRule(t *testing.T) {
	n := &notifier{}
	var calls atomic.Int32
	n.runRuleBatch(context.Background(), []*core.Record{nil, nil}, func(*core.Record) {
		if calls.Add(1) == 1 {
			panic("notification rule error")
		}
	})
	if got := calls.Load(); got != 2 {
		t.Fatalf("expected both rules to be isolated and evaluated, got %d calls", got)
	}
}

func TestAcquireChannelSendAcceptsNilContext(t *testing.T) {
	n := &notifier{channelStates: make(map[string]*channelTickState)}
	_, _, finish, err := n.acquireChannelSend(nil, "channel")
	if err != nil || finish == nil {
		t.Fatalf("nil context was not normalized: finish=%v err=%v", finish != nil, err)
	}
	finish(nil, "")
}

func TestAcquireChannelSendPanicReleasesConcurrentWaiter(t *testing.T) {
	n := &notifier{channelStates: make(map[string]*channelTickState)}
	_, _, finish, err := n.acquireChannelSend(context.Background(), "channel")
	if err != nil || finish == nil {
		t.Fatalf("initial probe failed: finish=%v err=%v", finish != nil, err)
	}

	type acquireResult struct {
		finish func(error, string)
		err    error
	}
	resultCh := make(chan acquireResult, 1)
	go func() {
		_, _, nextFinish, acquireErr := n.acquireChannelSend(context.Background(), "channel")
		resultCh <- acquireResult{finish: nextFinish, err: acquireErr}
	}()
	waitForChannelProbe(t, n, "channel")
	finish(notificationPanicError{}, "")

	select {
	case result := <-resultCh:
		if result.err != nil || result.finish == nil {
			t.Fatalf("waiter did not resume after probe panic: finish=%v err=%v", result.finish != nil, result.err)
		}
		result.finish(nil, "")
	case <-time.After(time.Second):
		t.Fatal("waiter remained blocked after probe panic")
	}
}

func waitForChannelProbe(t *testing.T, n *notifier, id string) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		state := n.getChannelTickState(id)
		state.mu.Lock()
		probing := state.probing && state.probeCh != nil
		state.mu.Unlock()
		if probing {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("channel waiter did not enter the probe path")
}
