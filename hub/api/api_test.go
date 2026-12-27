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
	_, adminTok := env.createUser(t, "rl-admin@example.com", "admin", "", false)
	_, memberTok := env.createUser(t, "rl-member@example.com", "member", "", false)

	// 1. L-9: Cache-Control: no-store and Vary: Authorization on readGroup & webGroup.
	for _, tc := range []struct {
		path  string
		token string
	}{
		{"/api/tokenpulse/analytics?range=7d", memberTok},
		{"/api/tokenpulse/analytics/export?range=7d&format=json", memberTok},
		{"/api/tokenpulse/pricing", memberTok},
		{"/api/tokenpulse/updates", memberTok},
		{"/api/tokenpulse/devices", memberTok},
		{"/api/tokenpulse/me", memberTok},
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

	// 2. M-2: Per-user rate limits on /analytics (burst 30), /analytics/export (burst 5),
	// POST /devices (burst 10), and L-14 GET /notify/budgets/status (burst 10).
	assertRateLimited := func(label, method, path, tok string, body any, maxCalls int) {
		t.Helper()
		hit429 := false
		for i := 0; i < maxCalls; i++ {
			rec := env.doJSON(t, method, path, tok, body)
			if rec.Code == http.StatusTooManyRequests {
				if rec.Header().Get("Retry-After") == "" {
					t.Fatalf("%s 429 missing Retry-After header", label)
				}
				hit429 = true
				break
			}
		}
		if !hit429 {
			t.Fatalf("expected %s to hit 429 within %d requests", label, maxCalls)
		}
	}

	assertRateLimited("GET /analytics", http.MethodGet, "/api/tokenpulse/analytics?range=24h", adminTok, nil, 40)
	assertRateLimited("GET /analytics/export", http.MethodGet, "/api/tokenpulse/analytics/export?range=24h&format=csv", adminTok, nil, 10)
	assertRateLimited("POST /devices", http.MethodPost, "/api/tokenpulse/devices", adminTok, protocol.CreateDeviceRequest{Name: "rl-dev"}, 15)
	assertRateLimited("GET /notify/budgets/status", http.MethodGet, "/api/tokenpulse/notify/budgets/status", memberTok, nil, 15)

	// 3. M-2: agentGroup IP rate limit triggers 429 BEFORE device auth lookup (burst 120).
	hitAgent429 := false
	for i := 0; i < 135; i++ {
		rec := env.doJSON(t, http.MethodPost, "/api/tokenpulse/heartbeat", "tp_dev_invalid_token", protocol.HeartbeatRequest{})
		if rec.Code == http.StatusTooManyRequests {
			if rec.Header().Get("Retry-After") == "" {
				t.Fatal("agent IP 429 missing Retry-After header")
			}
			hitAgent429 = true
			break
		}
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 before agent IP rate limit, got %d", rec.Code)
		}
	}
	if !hitAgent429 {
		t.Fatal("expected agentGroup IP rate limit to block invalid-token flood with 429")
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
		rl := newRateLimiterWithCap(0.5, 1, 4)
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
		if allowed, retryAfter := rl.allow("tiny", base); allowed || retryAfter <= 0 || retryAfter%time.Second != 0 {
			t.Fatalf("tiny rate = allowed %v, Retry-After %s, want a positive whole-second duration", allowed, retryAfter)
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
