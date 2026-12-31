package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TJRedwolf/tokenpulse/hub/auth"
	"github.com/TJRedwolf/tokenpulse/hub/migrations"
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

type deviceQueryProbeApp struct {
	*tests.TestApp
	deviceQueries int
}

func (a *deviceQueryProbeApp) RecordQuery(collection any) *dbx.SelectQuery {
	if collectionName, ok := collection.(string); ok && collectionName == "devices" {
		a.deviceQueries++
	}
	return a.TestApp.RecordQuery(collection)
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	return newTestEnvWithProbe(t, nil)
}

func newTestEnvWithProbe(t *testing.T, probe *deviceQueryProbeApp) *testEnv {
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

	var routerApp core.App = app
	if probe != nil {
		probe.TestApp = app
		routerApp = probe
	}
	r, err := apis.NewRouter(routerApp)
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

func (e *testEnv) createDevice(t *testing.T, token, name string) protocol.CreateDeviceResponse {
	t.Helper()
	resp := e.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", token, protocol.CreateDeviceRequest{Name: name})
	var dev protocol.CreateDeviceResponse
	if resp.Code != http.StatusCreated || json.Unmarshal(resp.Body.Bytes(), &dev) != nil {
		t.Fatalf("create device %q: HTTP %d %s", name, resp.Code, resp.Body.String())
	}
	return dev
}

func (e *testEnv) ingestRecords(t *testing.T, deviceToken string, records []protocol.UsageRecordDTO) {
	t.Helper()
	resp := e.doJSON(t, http.MethodPost, "/api/tokenpulse/ingest", deviceToken, protocol.IngestBatchRequest{Records: records})
	if resp.Code != http.StatusOK {
		t.Fatalf("ingest usage records: HTTP %d %s", resp.Code, resp.Body.String())
	}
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

func pendingPricingDeletion(t *testing.T, model string) (*testEnv, func(string, int)) {
	t.Helper()
	env := newTestEnv(t)
	_, admin := env.createUser(t, "pricing-retry@example.invalid", "admin", "", false)
	const path = "/api/tokenpulse/pricing"
	if res := env.doJSON(t, http.MethodPut, path, admin, protocol.UpdateModelPriceRequest{Model: model, InputCostPerToken: 9e-6}); res.Code != http.StatusOK {
		t.Fatalf("manual price: HTTP %d", res.Code)
	}
	env.addDeviceUsage(t, admin, protocol.UsageRecordDTO{Model: model + "-high", InputTokens: 1_000_000, RecordedAt: time.Now().UTC()})
	if _, err := env.app.DB().NewQuery(`CREATE TRIGGER fail_reset BEFORE UPDATE OF cost_usd ON usage_records
		BEGIN SELECT RAISE(ABORT, 'fixture reset failure'); END`).Execute(); err != nil {
		t.Fatal(err)
	}
	reset := func(target string, want int) {
		t.Helper()
		if res := env.doJSON(t, http.MethodDelete, path+"?model="+target, admin, nil); res.Code != want {
			t.Fatalf("reset %s: HTTP %d, want %d", target, res.Code, want)
		}
	}
	reset(model, http.StatusInternalServerError)
	if _, err := env.app.DB().NewQuery("DROP TRIGGER fail_reset").Execute(); err != nil {
		t.Fatal(err)
	}
	return env, reset
}

func TestDeletePricingVariantDuringPendingDeletion(t *testing.T) {
	const model = "manual-only"
	env, reset := pendingPricingDeletion(t, model)
	var prices, linkedJobs int
	err := env.app.DB().NewQuery(`SELECT
		(SELECT COUNT(*) FROM model_prices WHERE model = {:model}),
		(SELECT COUNT(*) FROM pricing_pending_recalculations p
		 JOIN pricing_pending_recalculations v ON v.parent_model = p.model AND v.version = p.version
		 WHERE p.model = {:model} AND p.parent_model = '' AND p.reset_target = 1 AND p.version != ''
		   AND v.model = {:variant} AND v.reset_target = 0)`).
		Bind(dbx.Params{"model": model, "variant": model + "-high"}).Row(&prices, &linkedJobs)
	if err != nil || prices != 0 || linkedJobs != 1 {
		t.Fatalf("after failed reset: parent prices=%d linked pending jobs=%d err=%v", prices, linkedJobs, err)
	}
	reset(model+"-high", http.StatusNotFound)
	reset(model, http.StatusNoContent)
}

func TestResetPricingRetriesPendingDeletion(t *testing.T) {
	const model = "manual-only"
	env, reset := pendingPricingDeletion(t, model)
	reset(model, http.StatusNoContent)
	reset(model, http.StatusNotFound)
	var raw, hourly float64
	if err := env.app.DB().NewQuery(`SELECT r.cost_usd, h.cost_usd FROM usage_records r
		JOIN usage_hourly_rollups h ON r.model=h.model`).Row(&raw, &hourly); err != nil || raw != 0 || hourly != 0 {
		t.Fatalf("reset retry detail=%g hour=%g err=%v", raw, hourly, err)
	}
}

func TestRateLimiterLRUEvictionAndTTL(t *testing.T) {
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	// 1. LRU eviction: with cap=10, touching k0 moves it to MRU so k1 (oldest untouched) is evicted first.
	rl := newRateLimiterWithCap(0.01, 1, 10)
	for i := 0; i < 10; i++ {
		if ok, _ := rl.allow(fmt.Sprintf("k%d", i), base.Add(time.Duration(i)*time.Second)); !ok {
			t.Fatalf("initial k%d should be allowed", i)
		}
	}
	// Access k0 again -> denied (burst=1 exhausted), but promoted to MRU front.
	if ok, _ := rl.allow("k0", base.Add(11*time.Second)); ok {
		t.Fatal("expected k0 second hit to be denied")
	}
	// Insert k10 -> triggers eviction of targetEvict = 10/10 = 1 entry from tail (k1, NOT k0).
	if ok, _ := rl.allow("k10", base.Add(12*time.Second)); !ok {
		t.Fatal("expected k10 to be allowed")
	}
	if _, exists := rl.buckets["k1"]; exists {
		t.Fatal("expected LRU tail k1 to be evicted")
	}
	if _, exists := rl.buckets["k0"]; !exists {
		t.Fatal("expected recently accessed k0 to remain in LRU")
	}

	// 2. Expired TTL sweep removes entries older than 10 minutes before LRU eviction.
	later := base.Add(15 * time.Minute)
	if ok, _ := rl.allow("fresh", later); !ok {
		t.Fatal("expected fresh key after TTL expiry to be allowed")
	}
	// Insert another key at cap to force evictExpiredLocked at later+1s.
	rl2 := newRateLimiterWithCap(1, 1, 3)
	for i := 0; i < 3; i++ {
		rl2.allow(fmt.Sprintf("old%d", i), base)
	}
	rl2.allow("new0", base.Add(11*time.Minute))
	if len(rl2.buckets) != 1 || rl2.lru.Len() != 1 {
		t.Fatalf("expected expired buckets swept leaving only new0, got map=%d list=%d", len(rl2.buckets), rl2.lru.Len())
	}

	// 3. Stress at full maxRateLimitBuckets cap completes quickly and keeps map/list synchronized.
	full := newRateLimiter(1, 1)
	for i := 0; i < maxRateLimitBuckets+2000; i++ {
		full.allow(fmt.Sprintf("ip-%d", i), base.Add(time.Duration(i)*time.Millisecond))
	}
	if len(full.buckets) > maxRateLimitBuckets || len(full.buckets) != full.lru.Len() {
		t.Fatalf("buckets/lru invariant broken: map=%d list=%d cap=%d", len(full.buckets), full.lru.Len(), maxRateLimitBuckets)
	}
}

func TestRouteRateLimitsAndNoStoreVaryHeaders(t *testing.T) {
	t.Setenv("TOKENPULSE_RATE_LIMIT", "true")
	t.Setenv("TOKENPULSE_PUBLIC_READONLY", "true")
	prevNow := rateLimitNow
	fixedNow := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	rateLimitNow = func() time.Time { return fixedNow }
	t.Cleanup(func() { rateLimitNow = prevNow })

	env := newTestEnv(t)
	_, headerTok := env.createUser(t, "header@example.com", "member", "", false)
	_, adminTok := env.createUser(t, "rl-admin@example.com", "admin", "", false)
	_, memberTok := env.createUser(t, "rl-member@example.com", "member", "", false)

	// 1. L-9: Cache-Control: no-store and Vary: Authorization on readGroup & webGroup.
	for _, tc := range []struct {
		path  string
		token string
	}{
		{"/api/tokenpulse/analytics?range=7d", headerTok},
		{"/api/tokenpulse/analytics/export?range=7d&format=json", headerTok},
		{"/api/tokenpulse/pricing", headerTok},
		{"/api/tokenpulse/updates", headerTok},
		{"/api/tokenpulse/devices", headerTok},
		{"/api/tokenpulse/me", headerTok},
	} {
		rec := env.doJSON(t, http.MethodGet, tc.path, tc.token, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status=%d body=%s", tc.path, rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("Cache-Control"); !strings.Contains(got, "no-store") {
			t.Errorf("GET %s missing no-store Cache-Control: %q", tc.path, got)
		}
		if got := rec.Header().Get("Vary"); !strings.Contains(got, "Authorization") {
			t.Errorf("GET %s missing Vary: Authorization: %q", tc.path, got)
		}
	}

	// The header checks above use a separate account.
	const budgetPath = "/api/tokenpulse/notify/budgets/status"
	for i := 1; i <= 10; i++ {
		if rec := env.doJSON(t, http.MethodGet, budgetPath, memberTok, nil); rec.Code != http.StatusOK {
			t.Fatalf("budget request %d: HTTP %d, want 200", i, rec.Code)
		}
	}
	if rec := env.doJSON(t, http.MethodGet, budgetPath, memberTok, nil); rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != "1" {
		t.Fatalf("budget request 11: HTTP %d, want 429 with Retry-After 1", rec.Code)
	}
	if rec := env.doJSON(t, http.MethodGet, budgetPath, adminTok, nil); rec.Code != http.StatusOK {
		t.Fatalf("second user on same IP: budget status HTTP %d, want 200", rec.Code)
	}

	// 3. M-2: agentGroup IP rate limit triggers 429 BEFORE device auth lookup (burst 120).
	probe := &deviceQueryProbeApp{}
	probeEnv := newTestEnvWithProbe(t, probe)
	unregistered, _, err := auth.GenerateDeviceToken()
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 121; i++ {
		rec := probeEnv.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", unregistered, protocol.HeartbeatRequest{})
		if i == 121 {
			if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != "1" || probe.deviceQueries != 120 {
				t.Fatalf("agent request 121: HTTP %d, Retry-After %q, device queries %d, want 429, 1, 120", rec.Code, rec.Header().Get("Retry-After"), probe.deviceQueries)
			}
			continue
		}
		if rec.Code != http.StatusUnauthorized || probe.deviceQueries != i {
			t.Fatalf("agent request %d: HTTP %d, device queries %d, want 401 and %d", i, rec.Code, probe.deviceQueries, i)
		}
	}
}

func TestRouteRateLimitExactBurstBoundaries(t *testing.T) {
	t.Setenv("TOKENPULSE_RATE_LIMIT", "true")
	prevNow := rateLimitNow
	fixedNow := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	rateLimitNow = func() time.Time { return fixedNow }
	t.Cleanup(func() { rateLimitNow = prevNow })

	env := newTestEnv(t)
	_, userATok := env.createUser(t, "user-a@example.com", "member", "", false)
	_, userBTok := env.createUser(t, "user-b@example.com", "member", "", false)
	_, adminTok := env.createUser(t, "admin@example.com", "admin", "", false)

	for i := 0; i < 30; i++ {
		response := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=24h", userATok, nil)
		if response.Code != http.StatusOK {
			t.Fatalf("analytics request %d returned %d body=%s, want 200", i+1, response.Code, response.Body.String())
		}
	}
	if response := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=24h", userATok, nil); response.Code != http.StatusTooManyRequests || response.Header().Get("Retry-After") != "1" {
		t.Fatalf("analytics request 31 returned %d, want 429", response.Code)
	}
	if response := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics?range=24h", userBTok, nil); response.Code != http.StatusOK {
		t.Fatalf("analytics user B request returned %d body=%s, want 200", response.Code, response.Body.String())
	}

	for i := 0; i < 5; i++ {
		response := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics/export?range=24h&format=json", userATok, nil)
		if response.Code != http.StatusOK {
			t.Fatalf("export request %d returned %d body=%s, want 200", i+1, response.Code, response.Body.String())
		}
	}
	if response := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics/export?range=24h&format=json", userATok, nil); response.Code != http.StatusTooManyRequests || response.Header().Get("Retry-After") != "1" {
		t.Fatalf("export request 6 returned %d, want 429", response.Code)
	}
	if response := env.doJSON(t, http.MethodGet, "/api/tokenpulse/analytics/export?range=24h&format=json", userBTok, nil); response.Code != http.StatusOK {
		t.Fatalf("second user on same IP: export HTTP %d, want 200", response.Code)
	}

	for i := 0; i < 10; i++ {
		response := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", adminTok, protocol.CreateDeviceRequest{Name: "rate-device-" + strconv.Itoa(i)})
		if response.Code != http.StatusCreated {
			t.Fatalf("device request %d returned %d, want 201", i+1, response.Code)
		}
	}
	if response := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", adminTok, protocol.CreateDeviceRequest{Name: "rate-device-over"}); response.Code != http.StatusTooManyRequests || response.Header().Get("Retry-After") != "1" {
		t.Fatalf("device request 11 returned %d, want 429", response.Code)
	}
	if response := env.doJSON(t, http.MethodPost, "/api/tokenpulse/devices", userBTok, protocol.CreateDeviceRequest{Name: "other-device"}); response.Code != http.StatusCreated {
		t.Fatalf("second user on same IP: device creation HTTP %d, want 201", response.Code)
	}
}

func TestSanitizeCSVCell(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"claude-sonnet-4", "claude-sonnet-4"},
		{"  normal text", "  normal text"},
		{"=SUM(A1:A2)", "'=SUM(A1:A2)"},
		{"+cmd|'/C calc'!A0", "'+cmd|'/C calc'!A0"},
		{"-2+3", "'-2+3"},
		{"@SUM(1,2)", "'@SUM(1,2)"},
		{"\t=1+1", "'\t=1+1"},
		{"\r=1+1", "'\r=1+1"},
		{"\n=1+1", "'\n=1+1"},
		{"\nnormal", "'\nnormal"},
		{"   =1+1", "'   =1+1"},
		{"  +1+1", "'  +1+1"},
		{"  -1+1", "'  -1+1"},
		{"  @SUM(1,2)", "'  @SUM(1,2)"},
		{" \t\r\n=1+1", "' \t\r\n=1+1"},
	}
	for _, tc := range tests {
		if got := sanitizeCSVCell(tc.in); got != tc.want {
			t.Errorf("sanitizeCSVCell(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestRateLimiterBoundaryHardening(t *testing.T) {
	t.Run("normalizes non-finite rates", func(t *testing.T) {
		for _, rate := range []float64{0, -1, math.NaN(), math.Inf(1), math.Inf(-1)} {
			rl := newRateLimiterWithCap(rate, 1, 4)
			if rl.ratePerSec != 1 {
				t.Fatalf("ratePerSec(%v) = %v, want 1", rate, rl.ratePerSec)
			}
		}
	})

	t.Run("does not refill from a rolled back clock", func(t *testing.T) {
		rl := newRateLimiterWithCap(1, 1, 4)
		base := time.Unix(1_000, 0)
		if allowed, _ := rl.allow("rollback", base); !allowed {
			t.Fatal("first request should consume the burst token")
		}
		if allowed, retryAfter := rl.allow("rollback", base.Add(-10*time.Minute)); allowed || retryAfter != time.Second {
			t.Fatalf("rollback request = allowed %v, Retry-After %s, want denied with 1s", allowed, retryAfter)
		}
		if allowed, _ := rl.allow("rollback", base.Add(-9*time.Minute)); allowed {
			t.Fatal("rolled-back time must not refill the bucket")
		}
		if allowed, _ := rl.allow("rollback", base.Add(time.Second)); !allowed {
			t.Fatal("bucket should refill after the clock catches up")
		}
	})

	t.Run("rounds and bounds Retry-After", func(t *testing.T) {
		rl := newRateLimiterWithCap(0.75, 1, 4) // 4/3 seconds must round up to 2.
		base := time.Unix(2_000, 0)
		if allowed, _ := rl.allow("fractional", base); !allowed {
			t.Fatal("first request should consume the burst token")
		}
		if allowed, retryAfter := rl.allow("fractional", base); allowed || retryAfter != 2*time.Second {
			t.Fatalf("fractional rate = allowed %v, Retry-After %s, want denied with 2s", allowed, retryAfter)
		}

		rl = newRateLimiterWithCap(1e-300, 1, 4)
		if allowed, _ := rl.allow("tiny", base); !allowed {
			t.Fatal("first request should consume the burst token")
		}
		want := time.Duration(math.MaxInt64).Truncate(time.Second)
		if allowed, retryAfter := rl.allow("tiny", base); allowed || retryAfter != want {
			t.Fatalf("tiny rate = allowed %v, Retry-After %s, want denied with %s", allowed, retryAfter, want)
		}
	})

	t.Run("rejects empty client IP keys", func(t *testing.T) {
		for _, tc := range []struct {
			prefix string
			ip     string
		}{
			{prefix: "ip:", ip: ""},
			{prefix: "guest:", ip: "   "},
		} {
			if key, ok := rateLimitIPKey(tc.prefix, tc.ip); ok || key != "" {
				t.Fatalf("rateLimitIPKey(%q, %q) = %q, %v, want empty key and false", tc.prefix, tc.ip, key, ok)
			}
		}
		if key, ok := rateLimitIPKey("ip:", " 192.0.2.1 "); !ok || key != "ip:192.0.2.1" {
			t.Fatalf("rateLimitIPKey with a valid address = %q, %v", key, ok)
		}
	})
}

func TestRateLimiterConcurrentCap(t *testing.T) {
	const (
		workers       = 16
		requestsEach  = 512
		maxBuckets    = 32
		requestSecond = int64(10_000)
	)

	rl := newRateLimiterWithCap(1, 1, maxBuckets)
	var wg sync.WaitGroup
	wg.Add(workers)
	for worker := 0; worker < workers; worker++ {
		go func(worker int) {
			defer wg.Done()
			for request := 0; request < requestsEach; request++ {
				key := fmt.Sprintf("ip:%d:%d", worker, request)
				rl.allow(key, time.Unix(requestSecond+int64(request), 0))
			}
		}(worker)
	}
	wg.Wait()

	rl.mu.Lock()
	defer rl.mu.Unlock()
	if len(rl.buckets) > maxBuckets || len(rl.buckets) != rl.lru.Len() {
		t.Fatalf("buckets/lru invariant broken: map=%d list=%d cap=%d", len(rl.buckets), rl.lru.Len(), maxBuckets)
	}
	for key, elem := range rl.buckets {
		bucket, ok := elem.Value.(*tokenBucket)
		if !ok || bucket.key != key {
			t.Fatalf("bucket index mismatch for key %q", key)
		}
	}
}

func TestRateLimiterRecoveryAndHotKey(t *testing.T) {
	base := time.Unix(3_000, 0)
	recovery := newRateLimiterWithCap(1, 1, 4)
	if allowed, _ := recovery.allow("recovery", base); !allowed {
		t.Fatal("first request should be allowed")
	}
	if allowed, retryAfter := recovery.allow("recovery", base); allowed || retryAfter != time.Second {
		t.Fatalf("second request = allowed %v, Retry-After %s, want a 1s denial window", allowed, retryAfter)
	}
	if allowed, _ := recovery.allow("recovery", base.Add(time.Second)); !allowed {
		t.Fatal("request should be allowed after the Retry-After window")
	}

	hotKey := "hot"
	full := newRateLimiterWithCap(1, 1, maxRateLimitBuckets)
	if allowed, _ := full.allow(hotKey, base); !allowed {
		t.Fatal("hot key should be allowed initially")
	}
	for i := 0; i < maxRateLimitBuckets-1; i++ {
		full.allow(fmt.Sprintf("cold:%d", i), base)
	}
	full.allow(hotKey, base) // refresh the hot key's LRU position while it is empty.
	full.allow("overflow", base)

	full.mu.Lock()
	_, hotKeyPresent := full.buckets[hotKey]
	full.mu.Unlock()
	if !hotKeyPresent {
		t.Fatal("hot key was evicted during the overflow cleanup")
	}
	if allowed, _ := full.allow(hotKey, base.Add(time.Second)); !allowed {
		t.Fatal("hot key should recover after the eviction pass")
	}
}
