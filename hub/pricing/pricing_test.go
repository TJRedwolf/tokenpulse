package pricing_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/TJRedwolf/tokenpulse/hub/migrations"
	"github.com/TJRedwolf/tokenpulse/hub/pricing"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"
)

const testPasswordHash = "$2a$10$.5Elh8fgxypNUWhpUUr/xOa2sZm0VIaE0qWuGGl9otUfobb46T1Pq"

var pricingTemplateDir string

func TestMain(m *testing.M) {
	emptyDir, err := os.MkdirTemp("", "tokenpulse-pricing-tpl-*")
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
	pricingTemplateDir = app.DataDir()
	_, _ = app.DB().NewQuery("PRAGMA wal_checkpoint(TRUNCATE)").Execute()
	_, _ = app.AuxDB().NewQuery("PRAGMA wal_checkpoint(TRUNCATE)").Execute()
	app.ClearBootstrap()

	code := m.Run()
	_ = os.RemoveAll(pricingTemplateDir)
	os.Exit(code)
}

func newPricingTestEnv(t *testing.T, seed bool) (*tests.TestApp, *pricing.Service) {
	t.Helper()
	app, err := tests.NewTestApp(pricingTemplateDir)
	if err != nil {
		t.Fatalf("NewTestApp: %v", err)
	}
	t.Cleanup(app.Cleanup)

	svc := pricing.NewService(app)
	if seed {
		if err := svc.SeedDefaults(); err != nil {
			t.Fatalf("SeedDefaults: %v", err)
		}
		if err := svc.LoadFromDB(); err != nil {
			t.Fatalf("LoadFromDB: %v", err)
		}
	}
	return app, svc
}

func TestPricingFallbackSyncAndOverride(t *testing.T) {
	_, svc := newPricingTestEnv(t, true)

	// Fallback cost calculation: claude-sonnet-4-20250514 ($3/1M in, $15/1M out, $0.30/1M cache_read, $3.75/1M cache_write)
	cost := svc.CalculateCost("anthropic/claude-sonnet-4-20250514", 1_000_000, 100_000, 500_000, 0)
	wantCost := 3.0 + 1.5 + 0.15
	if math.Abs(cost-wantCost) > 1e-9 {
		t.Fatalf("CalculateCost = %v, want %v", cost, wantCost)
	}

	savings := svc.CalculateCacheSavings("claude-sonnet-4-20250514", 1_000_000)
	wantSavings := 3.0 - 0.30
	if math.Abs(savings-wantSavings) > 1e-9 {
		t.Fatalf("CalculateCacheSavings = %v, want %v", savings, wantSavings)
	}

	// Manual override for gpt-4o should survive LiteLLM sync.
	_, err := svc.UpsertManualPrice(protocol.UpdateModelPriceRequest{
		Model:              "gpt-4o",
		InputCostPerToken:  0.000099,
		OutputCostPerToken: 0.000199,
	})
	if err != nil {
		t.Fatalf("UpsertManualPrice: %v", err)
	}

	srv := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"gpt-4o": {
				"input_cost_per_token": 0.0000025,
				"output_cost_per_token": 0.00001,
				"cache_read_input_token_cost": 0.00000125,
				"mode": "chat"
			},
			"explicit-free-cache": {"input_cost_per_token":0.000001, "cache_read_input_token_cost":0},
			"custom-synced-model": {
				"input_cost_per_token": 0.000001,
				"output_cost_per_token": 0.000002,
				"mode": "chat"
			}
		}`))
	})

	svc.SetSourceURL("https://pricing.test/model_prices.json")
	svc.SetHTTPTransport(pricingHandlerTransport(srv))
	count, err := svc.SyncFromLiteLLM(context.Background())
	if err != nil {
		t.Fatalf("SyncFromLiteLLM: %v", err)
	}
	if count == 0 {
		t.Fatalf("expected at least 1 synced model")
	}

	// gpt-4o override must be preserved.
	gpt4oRate, ok := svc.LookupRate("gpt-4o")
	if !ok {
		t.Fatalf("expected gpt-4o rate")
	}
	if math.Abs(gpt4oRate.InputCostPerToken-0.000099) > 1e-12 || !gpt4oRate.IsOverride {
		t.Fatalf("override was overwritten: %+v", gpt4oRate)
	}

	// New model from LiteLLM must be synced.
	if err := svc.LoadFromDB(); err != nil {
		t.Fatal(err)
	}
	for model, want := range map[string]float64{"explicit-free-cache": 0, "custom-synced-model": 0.25} {
		if got, quoted := svc.CalculateCostQuoted(model, 0, 0, 1_000_000, 0); !quoted || math.Abs(got-want) > 1e-12 {
			t.Errorf("%s quoted=%v cache cost %g, want quoted and %g", model, quoted, got, want)
		}
	}
	customRate, ok := svc.LookupRate("custom-synced-model")
	if !ok || math.Abs(customRate.InputCostPerToken-0.000001) > 1e-12 {
		t.Fatalf("expected custom-synced-model rate, got ok=%v rate=%+v", ok, customRate)
	}
}

func TestFuzzyMatchingAndBackfillZeroCosts(t *testing.T) {
	app, svc := newPricingTestEnv(t, false)

	models := []string{
		"gemini-4-neon-high",
		"gemini-4-hydrogen-medium",
		"gemini-4-argon-medium",
		"gemini-pro-orchestrator-neon",
		"gemini-flash-worker-agy",
		"codex-auto-review",
		"anthropic/claude-sonnet-4-20250514",
		"claude-opus-5",
	}
	for _, m := range models {
		rate, ok := svc.LookupRate(m)
		if !ok || rate.InputCostPerToken <= 0 || rate.OutputCostPerToken <= 0 {
			t.Fatalf("expected valid fallback rate for %s, got ok=%v rate=%+v", m, ok, rate)
		}
		if c := svc.CalculateCost(m, 100_000, 10_000, 50_000, 0); c <= 0 {
			t.Fatalf("expected positive cost for %s, got %v", m, c)
		}
		if sav := svc.CalculateCacheSavings(m, 50_000); sav <= 0 {
			t.Fatalf("expected positive cache savings for %s, got %v", m, sav)
		}
	}

	// Insert a user, device, and zero-cost usage_record to verify BackfillZeroCosts.
	userID, deviceID := seedTestUserAndDevice(t, app, "backfill")
	recID := insertUsageRecord(t, app, "dedup-backfill-1", userID, deviceID, "gemini-4-neon-high", 100_000, 10_000, 50_000, 0, 0)

	filled, err := svc.BackfillZeroCosts()
	if err != nil {
		t.Fatalf("BackfillZeroCosts: %v", err)
	}
	if filled != 1 {
		t.Fatalf("expected 1 backfilled record, got %d", filled)
	}

	updated, err := app.FindRecordById("usage_records", recID)
	if err != nil {
		t.Fatalf("FindRecordById: %v", err)
	}
	if updated.GetFloat("cost_usd") <= 0 {
		t.Fatalf("expected backfilled cost_usd > 0, got %v", updated.GetFloat("cost_usd"))
	}
}

func seedTestUserAndDevice(t *testing.T, app core.App, suffix string) (userID, deviceID string) {
	t.Helper()
	usersCol, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatalf("find users collection: %v", err)
	}
	u := core.NewRecord(usersCol)
	u.SetEmail("user-" + suffix + "@example.com")
	u.SetRaw("password", &core.PasswordFieldValue{Hash: testPasswordHash})
	u.Set("role", "admin")
	if err := app.Save(u); err != nil {
		t.Fatalf("save user: %v", err)
	}

	devCol, err := app.FindCollectionByNameOrId("devices")
	if err != nil {
		t.Fatalf("find devices collection: %v", err)
	}
	d := core.NewRecord(devCol)
	d.Set("name", "box-"+suffix)
	d.Set("owner", u.Id)
	d.Set("token_hash", "hash-"+suffix)
	if err := app.Save(d); err != nil {
		t.Fatalf("save device: %v", err)
	}
	return u.Id, d.Id
}

func insertUsageRecord(t *testing.T, app core.App, dedupKey, userID, deviceID, model string, inTok, outTok, cacheRead, cacheWrite int64, costUSD float64) string {
	t.Helper()
	recCol, err := app.FindCollectionByNameOrId("usage_records")
	if err != nil {
		t.Fatalf("find usage_records collection: %v", err)
	}
	r := core.NewRecord(recCol)
	r.Set("dedup_key", dedupKey)
	r.Set("device", deviceID)
	r.Set("owner", userID)
	r.Set("tool", "claude-code")
	r.Set("model", model)
	r.Set("input_tokens", inTok)
	r.Set("output_tokens", outTok)
	r.Set("cache_read_tokens", cacheRead)
	r.Set("cache_write_tokens", cacheWrite)
	r.Set("cost_usd", costUSD)
	r.Set("recorded_at", time.Now().UTC())
	if err := app.Save(r); err != nil {
		t.Fatalf("save usage_record %s: %v", dedupKey, err)
	}
	return r.Id
}

func TestDirectDBPriceEditRefreshesMemoryRates(t *testing.T) {
	app, svc := newPricingTestEnv(t, true)
	rec, err := app.FindFirstRecordByData("model_prices", "model", "gpt-4o")
	if err != nil {
		t.Fatalf("find seeded gpt-4o price: %v", err)
	}
	rec.Set("input_cost_per_token", 0.000123)
	if err := app.Save(rec); err != nil {
		t.Fatalf("direct model_prices save: %v", err)
	}
	rate, ok := svc.LookupRate("gpt-4o")
	if !ok || math.Abs(rate.InputCostPerToken-0.000123) > 1e-12 {
		t.Fatalf("LookupRate after direct DB edit = %+v ok=%v", rate, ok)
	}

	if err := app.Delete(rec); err != nil {
		t.Fatalf("direct model_prices delete: %v", err)
	}
	rate, ok = svc.LookupRate("gpt-4o")
	if !ok || math.Abs(rate.InputCostPerToken-2.5e-6) > 1e-12 {
		t.Fatalf("deleting DB override must restore fallback rate, got %+v ok=%v", rate, ok)
	}
}

func TestRateSnapshotEmpty(t *testing.T) {
	var svc *pricing.Service
	if view, err := svc.Snapshot(); err == nil || view != nil {
		t.Fatalf("nil service returned snapshot=%v err=%v", view, err)
	}
	for _, view := range []*pricing.RateSnapshot{nil, {}} {
		if rate, ok := view.LookupRate("gpt-4o"); ok || rate != (pricing.ModelRate{}) {
			t.Fatalf("empty snapshot returned rate=%+v ok=%v", rate, ok)
		}
		if cost, ok := view.CalculateCostQuoted("gpt-4o", 1, 1, 1, 1); ok || cost != 0 {
			t.Fatalf("empty snapshot returned cost=%g ok=%v", cost, ok)
		}
	}
}

func TestRateSnapshotConcurrentSyncAndCacheRead(t *testing.T) {
	_, svc := newCostTestService(t)
	const model = "snapshot-cache"
	const variant = "provider/snapshot-cache-high"
	payload := `{"snapshot-cache":{"input_cost_per_token":0.000004,"cache_read_input_token_cost":0}}`
	svc.SetHTTPTransport(pricingRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		return newPricingTestResponse(req, http.StatusOK, payload, ""), nil
	}))
	syncSnapshot := func() *pricing.RateSnapshot {
		t.Helper()
		if n, err := svc.SyncFromLiteLLM(t.Context()); err != nil || n != 1 {
			t.Fatalf("sync updated=%d err=%v", n, err)
		}
		view, err := svc.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		return view
	}
	old := syncSnapshot()
	unchanged := func() bool {
		rate, found := old.LookupRate(model)
		cost, quoted := old.CalculateCostQuoted(variant, 0, 0, 1e6, 0)
		return found && rate.InputCostPerToken == 4e-6 && rate.CacheReadPriceSet && quoted && cost == 0
	}
	var readers, ready sync.WaitGroup
	done := make(chan struct{})
	for range 2 {
		ready.Add(1)
		readers.Go(func() {
			ready.Done()
			for {
				if !unchanged() {
					t.Error("old snapshot lost its explicit free cache read price")
					return
				}
				select {
				case <-done:
					return
				default:
				}
			}
		})
	}
	defer readers.Wait()
	defer close(done)
	ready.Wait()
	payload = `{"snapshot-cache":{"input_cost_per_token":0.000008}}`
	fresh := syncSnapshot()
	if rate, ok := fresh.LookupRate(model); !ok || rate.InputCostPerToken != 8e-6 || rate.CacheReadPriceSet {
		t.Fatalf("new snapshot rate=%+v ok=%v", rate, ok)
	}
	if cost, ok := fresh.CalculateCostQuoted(variant, 0, 0, 1e6, 0); !ok || cost != 2 {
		t.Fatalf("default cache read cost=%g ok=%v, want 25%% of 8", cost, ok)
	}
	if !unchanged() {
		t.Fatal("new sync changed the old snapshot")
	}
}

func TestRateSnapshotPinsPricesWithoutDatabaseQueries(t *testing.T) {
	app, svc := newCostTestService(t)
	const model = "snapshot-model"
	const variant = "provider/snapshot-model-high"
	payload := `{"snapshot-model":{"input_cost_per_token":0.000002,"output_cost_per_token":0.000004,"cache_creation_input_token_cost":0.000001}}`
	svc.SetHTTPTransport(pricingRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		return newPricingTestResponse(req, http.StatusOK, payload, ""), nil
	}))
	if _, err := svc.SyncFromLiteLLM(t.Context()); err != nil {
		t.Fatal(err)
	}
	view, err := svc.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	payload = `{"snapshot-model":{"input_cost_per_token":0.000007}}`
	if _, err := svc.SyncFromLiteLLM(t.Context()); err != nil {
		t.Fatal(err)
	}
	if rate, ok := svc.LookupRate(model); !ok || rate.InputCostPerToken != 7e-6 {
		t.Fatalf("live price after sync: %+v", rate)
	}
	rec, err := app.FindFirstRecordByData("model_prices", "model", model)
	if err != nil {
		t.Fatal(err)
	}
	rec.Set("input_cost_per_token", 9e-6)
	if err := app.Save(rec); err != nil {
		t.Fatal(err)
	}
	db := app.ConcurrentDB().(*dbx.DB)
	previous := db.QueryLogFunc
	defer func() { db.QueryLogFunc = previous }()
	queries := 0
	db.QueryLogFunc = func(context.Context, time.Duration, string, *sql.Rows, error) { queries++ }
	for _, name := range []string{model, variant} {
		if rate, ok := view.LookupRate(name); !ok || rate.Model != model || rate.InputCostPerToken != 2e-6 {
			t.Fatalf("snapshot price for %s: %+v", name, rate)
		}
		if cost, ok := view.CalculateCostQuoted(name, 1e6, 1e6, 1e6, 1e6); !ok || cost != 7.5 {
			t.Fatalf("snapshot quote for %s: cost=%g ok=%v", name, cost, ok)
		}
	}
	if cost, ok := view.CalculateCostQuoted("unpriced", 1, 1, 1, 1); ok || cost != 0 || queries != 0 {
		t.Fatalf("missing quote: cost=%g ok=%v snapshot queries=%d", cost, ok, queries)
	}
	fresh, err := svc.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if rate, ok := fresh.LookupRate(variant); !ok || rate.InputCostPerToken != 9e-6 || queries == 0 {
		t.Fatalf("new snapshot did not reload: rate=%+v queries=%d", rate, queries)
	}
}

func TestLoadFromDBDoesNotLoseInvalidationDuringReload(t *testing.T) {
	app, svc := newPricingTestEnv(t, true)
	rec, err := app.FindFirstRecordByData("model_prices", "model", "gpt-4o")
	if err != nil {
		t.Fatalf("find seeded gpt-4o price: %v", err)
	}
	var hookErr error
	hookCalls := 0
	svc.SetBeforeApplyRatesHookForTest(func() {
		hookCalls++
		if hookCalls != 1 {
			return
		}
		rec.Set("input_cost_per_token", 0.000321)
		hookErr = app.Save(rec)
	})
	defer svc.SetBeforeApplyRatesHookForTest(nil)

	if err := svc.LoadFromDB(); err != nil {
		t.Fatalf("LoadFromDB: %v", err)
	}
	if hookErr != nil {
		t.Fatalf("save price during reload: %v", hookErr)
	}
	if hookCalls == 0 {
		t.Fatal("expected before-apply hook to run")
	}
	rate, ok := svc.LookupRate("gpt-4o")
	if !ok || math.Abs(rate.InputCostPerToken-0.000321) > 1e-12 {
		t.Fatalf("concurrent price update was lost during reload: rate=%+v ok=%v", rate, ok)
	}
}

func TestSyncDoesNotClearStaleFlagAfterConcurrentPriceEdit(t *testing.T) {
	app, svc := newPricingTestEnv(t, true)
	gpt4o, err := app.FindFirstRecordByData("model_prices", "model", "gpt-4o")
	if err != nil {
		t.Fatalf("find seeded gpt-4o price: %v", err)
	}
	hookRan := false
	var hookErr error
	app.OnRecordAfterCreateSuccess("model_prices").BindFunc(func(e *core.RecordEvent) error {
		if err := e.Next(); err != nil {
			return err
		}
		if hookRan || e.Record.GetString("model") != "sync-race-model" {
			return nil
		}
		hookRan = true
		gpt4o.Set("input_cost_per_token", 0.000777)
		hookErr = e.App.Save(gpt4o)
		return nil
	})

	srv := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"sync-race-model": {
				"input_cost_per_token": 0.000001,
				"output_cost_per_token": 0.000002,
				"mode": "chat"
			}
		}`))
	})
	svc.SetSourceURL("https://pricing.test/model_prices.json")
	svc.SetHTTPTransport(pricingRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		return newPricingTestResponse(req, http.StatusOK, "{}", "old"), nil
	}))
	if _, err := svc.SyncFromLiteLLM(t.Context()); err != nil {
		t.Fatal(err)
	}
	svc.SetHTTPTransport(pricingHandlerTransport(srv))
	synced, err := svc.SyncFromLiteLLM(context.Background())
	if err != nil || synced != 1 {
		t.Fatalf("SyncFromLiteLLM: synced=%d err=%v", synced, err)
	}
	if !hookRan {
		t.Fatal("expected concurrent admin edit hook to run during sync")
	}
	if hookErr != nil {
		t.Fatalf("concurrent admin edit during sync: %v", hookErr)
	}
	rate, ok := svc.LookupRate("gpt-4o")
	if !ok || math.Abs(rate.InputCostPerToken-0.000777) > 1e-12 {
		t.Fatalf("sync cleared dbRatesStale after concurrent admin edit: rate=%+v ok=%v", rate, ok)
	}
	svc.SetHTTPTransport(pricingRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if got := req.Header.Get("If-None-Match"); got != "" {
			t.Errorf("stale conditional request after concurrent edit: %q", got)
		}
		return newPricingTestResponse(req, http.StatusOK, "{}", "old"), nil
	}))
	if _, err := svc.SyncFromLiteLLM(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestSyncPreservesManualOverrideBetweenChunks(t *testing.T) {
	app, svc := newPricingTestEnv(t, false)
	if _, err := app.DB().NewQuery(`WITH RECURSIVE seq(n) AS (
		VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n < 500
	) INSERT INTO model_prices (id, model, input_cost_per_token, source)
		SELECT printf('%015d', n), printf('chunk-%03d', n), 0.000001, 'litellm' FROM seq`).Execute(); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpsertManualPrice(protocol.UpdateModelPriceRequest{Model: "chunk-000", InputCostPerToken: 77e-6}); err != nil {
		t.Fatal(err)
	}
	var payload strings.Builder
	payload.WriteString("{")
	for i := 0; i <= 500; i++ {
		if i > 0 {
			payload.WriteByte(',')
		}
		fmt.Fprintf(&payload, `"chunk-%03d":{"input_cost_per_token":0.000002}`, i)
	}
	payload.WriteString("}")
	svc.SetHTTPTransport(pricingRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		return newPricingTestResponse(req, http.StatusOK, payload.String(), ""), nil
	}))

	// PocketBase runs success hooks after commit. Pick an untouched row because
	// the manifest is processed in map order, then edit it before the next chunk.
	var target string
	app.OnRecordAfterUpdateSuccess("model_prices").BindFunc(func(e *core.RecordEvent) error {
		if target == "" {
			var remaining int
			if err := app.DB().NewQuery(`SELECT MIN(model), COUNT(*) FROM model_prices
				WHERE input_cost_per_token = 0.000001`).Row(&target, &remaining); err != nil {
				return err
			}
			if remaining != 250 {
				return fmt.Errorf("first chunk left %d prices, want 250", remaining)
			}
			if _, err := svc.UpsertManualPrice(protocol.UpdateModelPriceRequest{Model: target, InputCostPerToken: 99e-6}); err != nil {
				return err
			}
		}
		return e.Next()
	})
	synced, err := svc.SyncFromLiteLLM(t.Context())
	if err != nil || target == "" {
		t.Fatalf("sync target=%q: %v", target, err)
	}
	for model, want := range map[string]float64{"chunk-000": 77e-6, target: 99e-6} {
		rec, err := app.FindFirstRecordByData("model_prices", "model", model)
		if err != nil {
			t.Fatal(err)
		}
		if !rec.GetBool("is_override") || rec.GetString("source") != "manual" || rec.GetFloat("input_cost_per_token") != want {
			t.Errorf("%s stored price=%g override=%v, want %g/true", model, rec.GetFloat("input_cost_per_token"), rec.GetBool("is_override"), want)
		}
		if rate, ok := svc.LookupRate(model); !ok || !rate.IsOverride || rate.InputCostPerToken != want {
			t.Errorf("%s cached rate=%+v, want %g override", model, rate, want)
		}
	}
	var pending, versions int
	if err := app.DB().NewQuery(`SELECT COUNT(*), COUNT(DISTINCT version) FROM pricing_pending_recalculations`).Row(&pending, &versions); err != nil {
		t.Fatal(err)
	}
	if synced != 499 || pending != 499 || versions != 1 {
		t.Fatalf("synced=%d pending=%d versions=%d, want 499/499/1", synced, pending, versions)
	}
}

func TestSyncDiscardsObsoleteETag(t *testing.T) {
	for _, mode := range []string{"failure", "cancel", "no-etag"} {
		t.Run(mode, func(t *testing.T) {
			app, svc := newCostTestService(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			const old = `"old"`
			payload, etag := "{}", old
			var sent string
			svc.SetHTTPTransport(pricingRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				sent = req.Header.Get("If-None-Match")
				return newPricingTestResponse(req, http.StatusOK, payload, etag), nil
			}))
			if _, err := svc.SyncFromLiteLLM(ctx); err != nil {
				t.Fatal(err)
			}
			if mode == "no-etag" {
				etag = ""
			} else {
				var entries []string
				for i := range 251 {
					entries = append(entries, fmt.Sprintf(`"etag-model-%d":{"input_cost_per_token":0.000007}`, i))
				}
				payload, etag = "{"+strings.Join(entries, ",")+"}", `"partial"`
			}
			created := 0
			app.OnRecordCreate("model_prices").BindFunc(func(e *core.RecordEvent) error {
				created++
				if created == 251 && mode == "failure" {
					return errors.New("second chunk")
				}
				return e.Next()
			})
			var committed string
			app.OnRecordAfterCreateSuccess("model_prices").BindFunc(func(e *core.RecordEvent) error {
				committed = e.Record.GetString("model")
				if mode == "cancel" {
					cancel()
				}
				return e.Next()
			})
			n, err := svc.SyncFromLiteLLM(ctx)
			if sent != old {
				t.Fatalf("initial conditional request sent %q", sent)
			}
			switch mode {
			case "failure":
				if n != 250 || err == nil || !strings.Contains(err.Error(), "second chunk") {
					t.Fatalf("partial sync: updated=%d err=%v", n, err)
				}
			case "cancel":
				if n != 250 || !errors.Is(err, context.Canceled) {
					t.Fatalf("canceled sync: updated=%d err=%v", n, err)
				}
			default:
				if err != nil {
					t.Fatal(err)
				}
			}
			if n > 0 {
				if rate, ok := svc.LookupRate(committed); !ok || rate.Model != committed || rate.InputCostPerToken != 7e-6 {
					t.Fatalf("committed price not refreshed: %+v", rate)
				}
			}
			payload = "{}"
			if _, err := svc.SyncFromLiteLLM(t.Context()); err != nil || sent != "" {
				t.Fatalf("next conditional request sent %q, err=%v", sent, err)
			}
		})
	}
}

func TestSyncAndRecalculateRecoversCommittedChunksAfterSyncError(t *testing.T) {
	app, svc := newPricingTestEnv(t, false)

	const (
		totalModels   = 260
		syncChunkSize = 250
	)
	userID, deviceID := seedTestUserAndDevice(t, app, "partial-sync")
	for i := 0; i < totalModels; i++ {
		model := fmt.Sprintf("chunk-model-%03d", i)
		insertUsageRecord(t, app, fmt.Sprintf("partial-sync-%03d", i), userID, deviceID, model, 1_000_000, 0, 0, 0, 999)
	}

	creates := 0
	app.OnRecordCreate("model_prices").BindFunc(func(e *core.RecordEvent) error {
		creates++
		if creates == syncChunkSize+1 {
			return errors.New("simulated chunk 2 failure")
		}
		return e.Next()
	})

	var payload strings.Builder
	payload.WriteString("{")
	for i := 0; i < totalModels; i++ {
		if i > 0 {
			payload.WriteString(",")
		}
		fmt.Fprintf(&payload, `"chunk-model-%03d":{"input_cost_per_token":0.000001,"output_cost_per_token":0,"mode":"chat"}`, i)
	}
	payload.WriteString("}")
	srv := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(payload.String()))
	})
	svc.SetSourceURL("https://pricing.test/model_prices.json")
	svc.SetHTTPTransport(pricingHandlerTransport(srv))

	synced, recalculated, err := svc.SyncAndRecalculate(t.Context())
	if err == nil || !strings.Contains(err.Error(), "simulated chunk 2 failure") {
		t.Fatalf("expected partial sync error, got synced=%d recalculated=%d err=%v", synced, recalculated, err)
	}
	if synced != syncChunkSize || recalculated != syncChunkSize {
		t.Fatalf("committed chunk must still be recalculated: synced=%d recalculated=%d", synced, recalculated)
	}
	var costs []float64
	if err := app.DB().NewQuery(`SELECT ur.cost_usd FROM usage_records ur
		JOIN model_prices mp ON mp.model = ur.model`).Column(&costs); err != nil {
		t.Fatal(err)
	}
	if len(costs) != syncChunkSize {
		t.Fatalf("expected %d committed models with usage records, got %d", syncChunkSize, len(costs))
	}
	for _, cost := range costs {
		if math.Abs(cost-1.0) > 1e-9 {
			t.Fatalf("committed chunk usage cost not recalculated: got %v, want 1.0", cost)
		}
	}

	synced, recalculated, err = svc.SyncAndRecalculate(t.Context())
	if err != nil {
		t.Fatalf("second SyncAndRecalculate: %v", err)
	}
	if synced != totalModels-syncChunkSize || recalculated != totalModels-syncChunkSize {
		t.Fatalf("second sync = synced:%d recalculated:%d, want %d/%d", synced, recalculated, totalModels-syncChunkSize, totalModels-syncChunkSize)
	}
	costs = nil
	if err := app.DB().NewQuery(`SELECT ur.cost_usd FROM usage_records ur
		JOIN model_prices mp ON mp.model = ur.model`).Column(&costs); err != nil {
		t.Fatal(err)
	}
	if len(costs) != totalModels {
		t.Fatalf("expected all %d usage records linked, got %d", totalModels, len(costs))
	}
	for _, cost := range costs {
		if math.Abs(cost-1.0) > 1e-9 {
			t.Fatalf("final usage cost = %v, want 1.0", cost)
		}
	}
}

func TestRecalculateModelCostsSQL(t *testing.T) {
	app, svc := newPricingTestEnv(t, false)

	userID, deviceID := seedTestUserAndDevice(t, app, "recalc")

	// Target model records with all four token types.
	rec1ID := insertUsageRecord(t, app, "recalc-1", userID, deviceID, "claude-sonnet-4-20250514", 200_000, 50_000, 100_000, 25_000, 0)
	rec2ID := insertUsageRecord(t, app, "recalc-2", userID, deviceID, "claude-sonnet-4-20250514", 10_000, 2_000, 0, 0, 999.0)
	// Control model record that must remain untouched.
	ctrlID := insertUsageRecord(t, app, "recalc-ctrl", userID, deviceID, "gpt-4o", 50_000, 10_000, 0, 0, 12.34)
	// Unknown model record that should be recalculated to 0.
	unkID := insertUsageRecord(t, app, "recalc-unk", userID, deviceID, "totally-unknown-xyz", 10_000, 5_000, 0, 0, 5.55)

	updated, err := svc.RecalculateModelCosts("claude-sonnet-4-20250514")
	if err != nil {
		t.Fatalf("RecalculateModelCosts: %v", err)
	}
	if updated != 2 {
		t.Fatalf("RecalculateModelCosts updated = %d, want 2", updated)
	}

	r1, err := app.FindRecordById("usage_records", rec1ID)
	if err != nil {
		t.Fatalf("FindRecordById rec1: %v", err)
	}
	want1 := svc.CalculateCost("claude-sonnet-4-20250514", 200_000, 50_000, 100_000, 25_000)
	if math.Abs(r1.GetFloat("cost_usd")-want1) > 1e-12 {
		t.Fatalf("rec1 cost_usd = %v, want %v", r1.GetFloat("cost_usd"), want1)
	}

	r2, err := app.FindRecordById("usage_records", rec2ID)
	if err != nil {
		t.Fatalf("FindRecordById rec2: %v", err)
	}
	want2 := svc.CalculateCost("claude-sonnet-4-20250514", 10_000, 2_000, 0, 0)
	if math.Abs(r2.GetFloat("cost_usd")-want2) > 1e-12 {
		t.Fatalf("rec2 cost_usd = %v, want %v", r2.GetFloat("cost_usd"), want2)
	}

	// Control record must be unchanged.
	ctrl, err := app.FindRecordById("usage_records", ctrlID)
	if err != nil {
		t.Fatalf("FindRecordById ctrl: %v", err)
	}
	if math.Abs(ctrl.GetFloat("cost_usd")-12.34) > 1e-12 {
		t.Fatalf("control record cost_usd mutated: got %v, want 12.34", ctrl.GetFloat("cost_usd"))
	}

	// UpsertManualPrice with CacheReadCostPerToken == 0 must use 0.25x input fallback in SQL recalculation.
	_, err = svc.UpsertManualPrice(protocol.UpdateModelPriceRequest{
		Model:                  "claude-sonnet-4-20250514",
		InputCostPerToken:      0.000010,
		OutputCostPerToken:     0.000040,
		CacheReadCostPerToken:  0,
		CacheWriteCostPerToken: 0.000012,
	})
	if err != nil {
		t.Fatalf("UpsertManualPrice: %v", err)
	}
	r1After, err := app.FindRecordById("usage_records", rec1ID)
	if err != nil {
		t.Fatalf("FindRecordById rec1After: %v", err)
	}
	want1After := svc.CalculateCost("claude-sonnet-4-20250514", 200_000, 50_000, 100_000, 25_000)
	if math.Abs(r1After.GetFloat("cost_usd")-want1After) > 1e-12 {
		t.Fatalf("rec1 after override cost_usd = %v, want %v", r1After.GetFloat("cost_usd"), want1After)
	}

	// Unknown model recalculates to 0.
	unkUpdated, err := svc.RecalculateModelCosts("totally-unknown-xyz")
	if err != nil {
		t.Fatalf("RecalculateModelCosts unknown: %v", err)
	}
	if unkUpdated != 1 {
		t.Fatalf("unknown model updated = %d, want 1", unkUpdated)
	}
	unkRec, err := app.FindRecordById("usage_records", unkID)
	if err != nil {
		t.Fatalf("FindRecordById unk: %v", err)
	}
	if unkRec.GetFloat("cost_usd") != 0 {
		t.Fatalf("unknown model cost_usd = %v, want 0", unkRec.GetFloat("cost_usd"))
	}
}

func TestPricingWithPartiallyArchivedHour(test *testing.T) {
	app, _ := newPricingTestEnv(test, false)

	const model = "gpt-4o"
	userID, deviceID := seedTestUserAndDevice(test, app, "partial-hour")
	insertUsageRecord(test, app, "archived", userID, deviceID, model, 100, 10, 0, 0, 4)
	insertUsageRecord(test, app, "estimate", userID, deviceID, model, 1_000_000, 0, 0, 0, 0)
	reportedID := insertUsageRecord(test, app, "reported", userID, deviceID, model, 300, 30, 0, 0, 0)
	if _, err := app.DB().NewQuery(`UPDATE usage_records SET cost_reported = (dedup_key = 'reported'),
		reported_cost_usd = CASE WHEN dedup_key = 'reported' THEN 7 ELSE 0 END,
		recorded_at = CASE WHEN dedup_key = 'archived' THEN '2025-01-01 10:05:00.000Z' ELSE '2025-01-01 10:55:00.000Z' END`).Execute(); err != nil {
		test.Fatal(err)
	}
	if err := migrations.EnsureSchema(app); err != nil {
		test.Fatal(err)
	}
	if _, err := app.DB().NewQuery("DELETE FROM usage_records WHERE recorded_at < '2025-01-01 10:30:00.000Z'").Execute(); err != nil {
		test.Fatal(err)
	}

	checkHour := func(estimatedRetainedCost float64) {
		test.Helper()
		var count, input, output int64
		var cost float64
		if err := app.DB().NewQuery(`SELECT record_count, input_tokens, output_tokens, cost_usd
			FROM usage_hourly_rollups WHERE bucket_hour = '2025-01-01 10:00:00Z'`).Row(&count, &input, &output, &cost); err != nil {
			test.Fatal(err)
		}
		if count != 3 || input != 1_000_400 || output != 40 || math.Abs(cost-(4+estimatedRetainedCost)) > 1e-12 {
			test.Fatalf("hour: count=%d input=%d output=%d cost=%g, want 3/1000400/40/%g", count, input, output, cost, 4+estimatedRetainedCost)
		}
		reported, err := app.FindRecordById("usage_records", reportedID)
		if err != nil || reported.GetFloat("reported_cost_usd") != 7 {
			test.Fatalf("reported_cost_usd must stay preserved at 7, got=%v err=%v", reported.GetFloat("reported_cost_usd"), err)
		}
	}
	service := pricing.NewService(app)
	checkHour(0)
	if filled, err := service.BackfillZeroCosts(); err != nil || filled != 2 {
		test.Fatalf("backfill: filled=%d, err=%v", filled, err)
	}
	checkHour(service.CalculateCost(model, 1_000_000, 0, 0, 0) + service.CalculateCost(model, 300, 30, 0, 0))
	if _, err := service.UpsertManualPrice(protocol.UpdateModelPriceRequest{Model: model, InputCostPerToken: 0.000001}); err != nil {
		test.Fatal(err)
	}
	checkHour(1.0003)
}

func TestLookupRateIndexedEquivalence(t *testing.T) {
	_, svc := newPricingTestEnv(t, false)

	// Sync prefixed, mixed-case, and prefix-overlapping models to exercise all index tiers.
	srv := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"anthropic/Custom-Alpha": {
				"input_cost_per_token": 0.000004,
				"output_cost_per_token": 0.000008,
				"mode": "chat"
			},
			"prefix-model": {
				"input_cost_per_token": 0.000001,
				"output_cost_per_token": 0.000002,
				"mode": "chat"
			},
			"prefix-model-pro": {
				"input_cost_per_token": 0.000005,
				"output_cost_per_token": 0.000010,
				"mode": "chat"
			}
		}`))
	})

	svc.SetSourceURL("https://pricing.test/model_prices.json")
	svc.SetHTTPTransport(pricingHandlerTransport(srv))
	if _, err := svc.SyncFromLiteLLM(context.Background()); err != nil {
		t.Fatalf("SyncFromLiteLLM: %v", err)
	}

	// Manual override on a longer prefix variant to test override preference in prefix lookup.
	_, err := svc.UpsertManualPrice(protocol.UpdateModelPriceRequest{
		Model:              "prefix-model-ultra",
		InputCostPerToken:  0.000077,
		OutputCostPerToken: 0.000088,
	})
	if err != nil {
		t.Fatalf("UpsertManualPrice: %v", err)
	}

	cases := []struct {
		query     string
		wantOK    bool
		wantInput float64
	}{
		// Empty / whitespace
		{"   ", false, 0},
		// Exact & case-insensitive
		{"gpt-4o", true, 2.50e-6},
		{"GPT-4O", true, 2.50e-6},
		// Provider prefix stripping + case folding
		{"global.anthropic.claude-sonnet-4-20250514", true, 3.0e-6},
		{"replicate/google/gemini-2.5-pro", true, 1.25e-6},
		{"custom-alpha", true, 0.000004},
		{"openai/custom-alpha", true, 0.000004},
		// Variant suffix stripping (stacked effort + date)
		{"gpt-4.1-mini-high", true, 0.40e-6},
		{"custom-alpha-20250514-xhigh", true, 0.000004},
		// Longest prefix match (Direction B: stripped is longer than known key)
		{"prefix-model-pro-v2", true, 0.000005},
		{"prefix-model-lite", true, 0.000001},
		// Longest prefix match (Direction A: known key starts with stripped, preferring override)
		{"prefix-model-", true, 0.000077},
		// Short query (< 5 chars) must NOT trigger prefix match
		{"pref", false, 0},
		// Short known key ("o3", len 2) must NOT match via prefix
		{"o3-unmatched-suffix", false, 0},
		// Family fallback
		{"gemini-4-neon-high", true, 1.25e-6},
		{"claude-opus-99", true, 15.0e-6},
	}

	for _, tc := range cases {
		rate, ok := svc.LookupRate(tc.query)
		if ok != tc.wantOK {
			t.Errorf("LookupRate(%q) ok = %v, want %v (rate=%+v)", tc.query, ok, tc.wantOK, rate)
			continue
		}
		if tc.wantOK && math.Abs(rate.InputCostPerToken-tc.wantInput) > 1e-12 {
			t.Errorf("LookupRate(%q) input = %v, want %v (matched model=%q)", tc.query, rate.InputCostPerToken, tc.wantInput, rate.Model)
		}
	}
}

func TestSyncFromLiteLLMTransactionRollbackAndBodyLimit(t *testing.T) {
	app, svc := newPricingTestEnv(t, false)

	// Inject a failure on saving a specific model to verify transaction rollback.
	app.OnRecordCreate("model_prices").BindFunc(func(e *core.RecordEvent) error {
		if e.Record.GetString("model") == "poison-tx-model" {
			return errors.New("simulated db failure")
		}
		return e.Next()
	})

	txSrv := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"valid-tx-model": {
				"input_cost_per_token": 0.000003,
				"output_cost_per_token": 0.000006,
				"mode": "chat"
			},
			"poison-tx-model": {
				"input_cost_per_token": 0.000003,
				"output_cost_per_token": 0.000006,
				"mode": "chat"
			}
		}`))
	})

	svc.SetSourceURL("https://pricing.test/model_prices.json")
	svc.SetHTTPTransport(pricingHandlerTransport(txSrv))
	if _, err := svc.SyncFromLiteLLM(context.Background()); err == nil {
		t.Fatalf("expected SyncFromLiteLLM to fail on poisoned record")
	}

	// Transaction must have rolled back valid-tx-model in both DB and memory.
	if rec, err := app.FindFirstRecordByData("model_prices", "model", "valid-tx-model"); err == nil && rec != nil {
		t.Fatalf("valid-tx-model was not rolled back from DB")
	}
	if _, ok := svc.LookupRate("valid-tx-model"); ok {
		t.Fatalf("valid-tx-model should not be present in memory after failed transaction")
	}

	// Oversized response (> maxBodyBytes) must be rejected by body limit.
	svc.SetMaxBodyBytes(128 << 10) // 128 KiB for fast, deterministic test execution

	bigSrv := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		chunk := []byte(strings.Repeat(" ", 16*1024))
		_, _ = w.Write([]byte("{"))
		for written := 1; written <= (128<<10)+1024; written += len(chunk) {
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
		_, _ = w.Write([]byte("}"))
	})

	svc.SetSourceURL("https://pricing.test/model_prices.json")
	svc.SetHTTPTransport(pricingHandlerTransport(bigSrv))
	if _, err := svc.SyncFromLiteLLM(context.Background()); err == nil {
		t.Fatalf("expected SyncFromLiteLLM to reject response exceeding body limit")
	} else if !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("expected body limit error, got: %v", err)
	}
}

func TestStartSyncLoopNonBlockingBackfill(t *testing.T) {
	app, svc := newPricingTestEnv(t, false)

	userID, deviceID := seedTestUserAndDevice(t, app, "async-bf")
	recID := insertUsageRecord(t, app, "async-bf-1", userID, deviceID, "claude-sonnet-4-20250514", 100_000, 10_000, 0, 0, 0)

	syncHit := make(chan struct{}, 1)
	srv := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case syncHit <- struct{}{}:
		default:
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	})

	svc.SetSourceURL("https://pricing.test/model_prices.json")
	svc.SetHTTPTransport(pricingHandlerTransport(srv))

	ctx, cancel := context.WithCancel(context.Background())
	defer func() {
		cancel()
		svc.WaitSyncLoop()
	}()

	svc.StartSyncLoop(ctx)

	select {
	case <-syncHit:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for background startup backfill and sync attempt")
	}

	wantCost := svc.CalculateCost("claude-sonnet-4-20250514", 100_000, 10_000, 0, 0)
	rec, err := app.FindRecordById("usage_records", recID)
	if err != nil {
		t.Fatalf("FindRecordById: %v", err)
	}
	if math.Abs(rec.GetFloat("cost_usd")-wantCost) > 1e-12 {
		t.Fatalf("background backfill cost_usd = %v, want %v", rec.GetFloat("cost_usd"), wantCost)
	}
}

func TestNormalizeDisplayModel(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		// Provider prefixes
		{"deepseek/deepseek-flash", "deepseek-flash"},
		{"deepseek/deepseek-v4-pro", "deepseek-v4-pro"},
		{"anthropic/claude-sonnet-4-20250514", "claude-sonnet-4"},
		{"global.anthropic.claude-opus-5-5-medium", "claude-opus-5-5"},
		{"us.anthropic.claude-sonnet-4-20250514", "claude-sonnet-4"},
		{"openrouter/deepseek/deepseek-r1:free", "deepseek-r1"},
		// Thinking & internal tier suffixes (including stacked)
		{"claude-opus-5-5-medium", "claude-opus-5-5"},
		{"gemini-4-argon-medium", "gemini-4-argon"},
		{"gemini-4-hydrogen-tiered-high", "gemini-4-hydrogen"},
		{"gemini-4-hydrogen-high", "gemini-4-hydrogen"},
		{"claude-sonnet-4-20250514-thinking-xhigh", "claude-sonnet-4"},
		// Dates & latest
		{"claude-sonnet-4-20250514", "claude-sonnet-4"},
		{"claude-sonnet-4@20250514", "claude-sonnet-4"},
		{"gpt-4o-2024-08-06", "gpt-4o"},
		{"claude-3-5-sonnet-latest", "claude-3-5-sonnet"},
		{"gpt-4o:latest", "gpt-4o"},
		// Free suffixes
		{"deepseek-v4.1-flash-free", "deepseek-v4.1-flash"},
		{"deepseek-r1:free", "deepseek-r1"},
		// Preserved release tags and distinct specs
		{"gemini-2.5-pro-preview", "gemini-2.5-pro-preview"},
		{"gemini-2.5-pro-preview-high", "gemini-2.5-pro-preview"},
		{"gemini-2.5-pro-exp", "gemini-2.5-pro-exp"},
		{"claude-opus-5", "claude-opus-5"},
		{"claude-opus-5-5", "claude-opus-5-5"},
		{"deepseek-v4-flash", "deepseek-v4-flash"},
		{"deepseek-v4.1-flash", "deepseek-v4.1-flash"},
		{"deepseek-v4-pro", "deepseek-v4-pro"},
		// Empty / degenerate safety
		{"", ""},
		{"   ", ""},
		{"-high", "-high"},
	}

	for _, tc := range cases {
		if got := pricing.NormalizeDisplayModel(tc.raw); got != tc.want {
			t.Errorf("NormalizeDisplayModel(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}

	_, svc := newPricingTestEnv(t, false)

	if _, err := svc.UpsertManualPrice(protocol.UpdateModelPriceRequest{
		Model:              "deepseek-v4.1-flash",
		InputCostPerToken:  0.000002,
		OutputCostPerToken: 0.000008,
	}); err != nil {
		t.Fatalf("UpsertManualPrice: %v", err)
	}

	freeRate, ok := svc.LookupRate("deepseek-v4.1-flash-free")
	if !ok || math.Abs(freeRate.InputCostPerToken-0.000002) > 1e-12 {
		t.Fatalf("LookupRate(deepseek-v4.1-flash-free) = ok:%v rate:%+v, want input 2e-6", ok, freeRate)
	}

	previewRate, ok := svc.LookupRate("gemini-2.5-pro-preview")
	if !ok || math.Abs(previewRate.InputCostPerToken-1.25e-6) > 1e-12 {
		t.Fatalf("LookupRate(gemini-2.5-pro-preview) = ok:%v rate:%+v, want gemini-2.5-pro fallback 1.25e-6", ok, previewRate)
	}
}

func TestPricingETagPrefixAndOverrideReset(t *testing.T) {
	app, svc := newPricingTestEnv(t, true)

	var calls int
	srv := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("If-None-Match") == `"etag-v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"etag-v1"`)
		_, _ = w.Write([]byte(`{
			"acme-model-7-32k": {"input_cost_per_token": 0.00006, "output_cost_per_token": 0.00012, "mode": "chat"},
			"acme-model-7-base": {"input_cost_per_token": 0.00003, "output_cost_per_token": 0.00006, "mode": "chat"},
			"acme-model-7-turbo-preview": {"input_cost_per_token": 0.00001, "output_cost_per_token": 0.00003, "mode": "chat"},
			"acme-model-7x": {"input_cost_per_token": 0.00002, "output_cost_per_token": 0.00004, "mode": "chat"},
			"synced-etag-model": {"input_cost_per_token": 0.000004, "output_cost_per_token": 0.000008, "mode": "chat"}
		}`))
	})

	svc.SetSourceURL("https://pricing.test/model_prices.json")
	svc.SetHTTPTransport(pricingHandlerTransport(srv))
	// SeedDefaults must mark cache_read_price_set=true.
	rec, err := app.FindFirstRecordByData("model_prices", "model", "gpt-4o")
	if err != nil || !rec.GetBool("cache_read_price_set") {
		t.Fatalf("expected seeded gpt-4o to have cache_read_price_set=true")
	}

	// First sync fetches 200; second sync sends If-None-Match and receives 304.
	n1, err := svc.SyncFromLiteLLM(t.Context())
	if err != nil || n1 != 5 {
		t.Fatalf("first sync = %d, err=%v", n1, err)
	}
	n2, err := svc.SyncFromLiteLLM(t.Context())
	if err != nil || n2 != 0 || calls != 2 {
		t.Fatalf("second sync (304) = %d, err=%v, calls=%d", n2, err, calls)
	}

	// Shortest prefix match: "acme-model-7" should pick shortest key "acme-model-7x", not "acme-model-7-32k".
	rate, ok := svc.LookupRate("acme-model-7")
	if !ok || rate.Model != "acme-model-7x" {
		t.Fatalf("LookupRate(acme-model-7) = ok:%v model:%q, want shortest match acme-model-7x", ok, rate.Model)
	}

	// Override -> reset clears ETag and restores LiteLLM rate on next sync.
	if _, err := svc.UpsertManualPrice(protocol.UpdateModelPriceRequest{Model: rate.Model, InputCostPerToken: 0.00009}); err != nil {
		t.Fatal(err)
	}
	if err := svc.ResetManualOverride(rate.Model); err != nil {
		t.Fatal(err)
	}
	if synced, err := svc.SyncFromLiteLLM(t.Context()); err != nil || synced != 1 {
		t.Fatalf("sync after reset: synced=%d, err=%v, want one restored price", synced, err)
	}
	restored, found := svc.LookupRate(rate.Model)
	if !found || restored.Model != rate.Model || restored.IsOverride || restored.InputCostPerToken != rate.InputCostPerToken || restored.OutputCostPerToken != rate.OutputCostPerToken {
		t.Fatalf("expected original LiteLLM rate after reset and sync, got %+v", restored)
	}

	// Manual override reprices variants and resetting recalculates them back to 0.
	userID, deviceID := seedTestUserAndDevice(t, app, "reset-variants")
	datedID := insertUsageRecord(t, app, "var-dated", userID, deviceID, "my-custom-model-20250514", 1_000_000, 0, 0, 0, 0)
	highID := insertUsageRecord(t, app, "var-high", userID, deviceID, "provider/my-custom-model-high", 1_000_000, 0, 0, 0, 0)

	if _, err := svc.UpsertManualPrice(protocol.UpdateModelPriceRequest{
		Model:              "my-custom-model",
		InputCostPerToken:  0.000010,
		OutputCostPerToken: 0.000020,
	}); err != nil {
		t.Fatalf("UpsertManualPrice: %v", err)
	}
	for _, id := range []string{datedID, highID} {
		rec, err := app.FindRecordById("usage_records", id)
		if err != nil {
			t.Fatal(err)
		}
		if math.Abs(rec.GetFloat("cost_usd")-10.0) > 1e-9 {
			t.Fatalf("record %s after override cost_usd = %v, want 10.0", id, rec.GetFloat("cost_usd"))
		}
	}
	if err := svc.ResetManualOverride("my-custom-model"); err != nil {
		t.Fatalf("ResetManualOverride: %v", err)
	}
	for _, id := range []string{datedID, highID} {
		rec, err := app.FindRecordById("usage_records", id)
		if err != nil {
			t.Fatal(err)
		}
		if rec.GetFloat("cost_usd") != 0 {
			t.Fatalf("record %s after reset cost_usd = %v, want 0", id, rec.GetFloat("cost_usd"))
		}
	}

	// UpsertManualPrice with is_override=false must clear ETag so next sync re-fetches instead of 304.
	if n, err := svc.SyncFromLiteLLM(t.Context()); err != nil || n != 0 {
		t.Fatalf("pre-non-override sync: n=%d err=%v", n, err)
	}
	overrideFalse := false
	if _, err := svc.UpsertManualPrice(protocol.UpdateModelPriceRequest{
		Model:              "synced-etag-model",
		InputCostPerToken:  0.000099,
		OutputCostPerToken: 0.000199,
		IsOverride:         &overrideFalse,
	}); err != nil {
		t.Fatalf("UpsertManualPrice non-override: %v", err)
	}
	if n, err := svc.SyncFromLiteLLM(t.Context()); err != nil || n != 1 {
		t.Fatalf("sync after non-override upsert: n=%d err=%v, want 1 (must bypass stale ETag)", n, err)
	}
	restoredSync, ok := svc.LookupRate("synced-etag-model")
	if !ok || math.Abs(restoredSync.InputCostPerToken-0.000004) > 1e-12 || restoredSync.IsOverride {
		t.Fatalf("expected LiteLLM rate restored after sync, got ok=%v rate=%+v", ok, restoredSync)
	}
}

func TestCalculateCostBreakdown(t *testing.T) {
	svc := pricing.NewService(nil)
	// claude-sonnet-4-20250514: $3/1M in, $15/1M out, $0.30/1M cache_read, $3.75/1M cache_write
	cb, ok := svc.CalculateCostBreakdown("claude-sonnet-4-20250514", 1_000_000, 200_000, 10_000_000, 500_000)
	if !ok {
		t.Fatalf("expected known model claude-sonnet-4-20250514 to be quoted")
	}
	if math.Abs(cb.InputUSD-3.0) > 1e-9 ||
		math.Abs(cb.OutputUSD-3.0) > 1e-9 ||
		math.Abs(cb.CacheReadUSD-3.0) > 1e-9 ||
		math.Abs(cb.CacheWriteUSD-1.875) > 1e-9 {
		t.Fatalf("unexpected cost breakdown: %+v", cb)
	}
	total, quoted := svc.CalculateCostQuoted("claude-sonnet-4-20250514", 1_000_000, 200_000, 10_000_000, 500_000)
	if !quoted || math.Abs((cb.InputUSD+cb.OutputUSD+cb.CacheReadUSD+cb.CacheWriteUSD)-total) > 1e-9 {
		t.Fatalf("breakdown sum mismatch vs CalculateCostQuoted: breakdown=%+v total=%v", cb, total)
	}

	if empty, found := svc.CalculateCostBreakdown("nonexistent-model-xyz", 1000, 500, 2000, 100); found || empty != (pricing.CostBreakdown{}) {
		t.Fatalf("expected unpriced model to return zero breakdown and ok=false, got ok=%v cb=%+v", found, empty)
	}

	// ReconcileCostBreakdown scales breakdown proportionally to authoritative cost and zeroes unavailable/zero costs.
	scaled := pricing.ReconcileCostBreakdown(cb, true, 21.75, false)
	if math.Abs(scaled.InputUSD-6.0) > 1e-9 ||
		math.Abs(scaled.OutputUSD-6.0) > 1e-9 ||
		math.Abs(scaled.CacheReadUSD-6.0) > 1e-9 ||
		math.Abs(scaled.CacheWriteUSD-3.75) > 1e-9 {
		t.Fatalf("unexpected reconciled breakdown: %+v", scaled)
	}
	if zero := pricing.ReconcileCostBreakdown(cb, true, 10.0, true); zero != (pricing.CostBreakdown{}) {
		t.Fatalf("expected zero breakdown when costUnavailable=true, got %+v", zero)
	}
}

func TestResetOverrideThenSyncAndRecalculateRestoresOfficialRate(t *testing.T) {
	app, svc := newPricingTestEnv(t, true)
	srv := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"gpt-5": {
				"input_cost_per_token": 0.00000125,
				"output_cost_per_token": 0.00001,
				"cache_read_input_token_cost": 0.000000125,
				"mode": "chat"
			}
		}`))
	})
	svc.SetSourceURL("https://pricing.test/model_prices.json")
	svc.SetHTTPTransport(pricingHandlerTransport(srv))

	var changeCallbacks int
	svc.SetOnPricingChanged(func() { changeCallbacks++ })

	userID, deviceID := seedTestUserAndDevice(t, app, "reset-sync-gpt5")
	if _, _, err := svc.SyncAndRecalculate(t.Context()); err != nil {
		t.Fatalf("initial SyncAndRecalculate: %v", err)
	}
	recID := insertUsageRecord(t, app, "gpt5-rec", userID, deviceID, "gpt-5", 1_000_000, 0, 0, 0, 1.25)

	// Override to $99/1M -> recalculates usage_records to 99.0.
	if _, err := svc.UpsertManualPrice(protocol.UpdateModelPriceRequest{
		Model:              "gpt-5",
		InputCostPerToken:  0.000099,
		OutputCostPerToken: 0.000099,
	}); err != nil {
		t.Fatalf("UpsertManualPrice: %v", err)
	}
	// Reset override -> deletes gpt-5, recalculates to family fallback (gpt-4.1 = $2.00/1M, non-zero!).
	if err := svc.ResetManualOverride("gpt-5"); err != nil {
		t.Fatalf("ResetManualOverride: %v", err)
	}
	afterReset, err := app.FindRecordById("usage_records", recID)
	if err != nil {
		t.Fatal(err)
	}
	if afterReset.GetFloat("cost_usd") <= 0 || math.Abs(afterReset.GetFloat("cost_usd")-1.25) < 1e-6 {
		t.Fatalf("expected non-zero family fallback cost after reset, got %v", afterReset.GetFloat("cost_usd"))
	}

	// SyncAndRecalculate restores LiteLLM gpt-5 rate and MUST recalculate the non-zero fallback record back to $1.25!
	synced, recalced, err := svc.SyncAndRecalculate(t.Context())
	if err != nil || synced != 1 || recalced < 1 {
		t.Fatalf("SyncAndRecalculate after reset: synced=%d recalced=%d err=%v", synced, recalced, err)
	}
	restored, err := app.FindRecordById("usage_records", recID)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(restored.GetFloat("cost_usd")-1.25) > 1e-9 {
		t.Fatalf("expected restored gpt-5 cost_usd=1.25, got %v", restored.GetFloat("cost_usd"))
	}
	if changeCallbacks == 0 {
		t.Fatal("expected onPricingChanged callback to be invoked")
	}
}

func TestPricingValidationBoundsRedirectsAndOverflow(t *testing.T) {
	_, svc := newPricingTestEnv(t, false)

	// 1. UpsertManualPrice rejects out-of-range costs (> $1/token, negative, NaN, Inf) and bad model names.
	for _, bad := range []protocol.UpdateModelPriceRequest{
		{Model: "too-expensive", InputCostPerToken: 1.01},
		{Model: "too-expensive-out", OutputCostPerToken: 2.5},
		{Model: "neg-cost", InputCostPerToken: -0.001},
		{Model: "nan-cost", InputCostPerToken: math.NaN()},
		{Model: "inf-cost", InputCostPerToken: math.Inf(1)},
		{Model: strings.Repeat("a", protocol.MaxModelLen+1), InputCostPerToken: 0.0001},
		{Model: "ctrl\x00model", InputCostPerToken: 0.0001},
		{Model: "newline\nmodel", InputCostPerToken: 0.0001},
		{Model: "del\x7fmodel", InputCostPerToken: 0.0001},
	} {
		if _, err := svc.UpsertManualPrice(bad); err == nil {
			t.Errorf("expected UpsertManualPrice to reject %+v", bad)
		}
	}

	// 2. SyncFromLiteLLM skips invalid model names and out-of-bounds costs while syncing valid entries.
	longModel := strings.Repeat("m", protocol.MaxModelLen+5)
	srv := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{
			%q: {"input_cost_per_token": 0.000001, "output_cost_per_token": 0.000002, "mode": "chat"},
			"bad\nctrl": {"input_cost_per_token": 0.000001, "output_cost_per_token": 0.000002, "mode": "chat"},
			"absurd-cost-model": {"input_cost_per_token": 5.0, "output_cost_per_token": 0.000002, "mode": "chat"},
			"valid-bounded-model": {"input_cost_per_token": 0.5, "output_cost_per_token": 1.0, "mode": "chat"}
		}`, longModel)
	})
	svc.SetSourceURL("https://pricing.test/model_prices.json")
	svc.SetHTTPTransport(pricingHandlerTransport(srv))

	synced, err := svc.SyncFromLiteLLM(context.Background())
	if err != nil {
		t.Fatalf("SyncFromLiteLLM: %v", err)
	}
	if synced != 1 {
		t.Fatalf("expected only 1 valid model synced, got %d", synced)
	}
	if _, ok := svc.LookupRate(longModel); ok {
		t.Fatal("oversized model name must not be synced")
	}
	if _, ok := svc.LookupRate("bad\nctrl"); ok {
		t.Fatal("control-char model name must not be synced")
	}
	if _, ok := svc.LookupRate("absurd-cost-model"); ok {
		t.Fatal("cost > $1/token model must not be synced")
	}
	if _, ok := svc.LookupRate("valid-bounded-model"); !ok {
		t.Fatal("valid-bounded-model should have been synced")
	}

	// 3. Redirect cap (> 3 redirects) is enforced on LiteLLM sync client.
	loopSrv := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/again", http.StatusFound)
	})
	svc.SetSourceURL("https://pricing.test/model_prices.json")
	svc.SetHTTPTransport(pricingHandlerTransport(loopSrv))
	if _, err := svc.SyncFromLiteLLM(context.Background()); err == nil || !strings.Contains(err.Error(), "stopped after 3 redirects") {
		t.Fatalf("expected redirect cap error, got %v", err)
	}

	// 4. Overflow guard in ReconcileCostBreakdown and CalculateCostQuoted.
	huge := pricing.CostBreakdown{
		InputUSD:  math.MaxFloat64,
		OutputUSD: math.MaxFloat64,
	}
	if rec := pricing.ReconcileCostBreakdown(huge, true, 10.0, false); rec != (pricing.CostBreakdown{}) {
		t.Fatalf("expected zero breakdown on +Inf component sum, got %+v", rec)
	}
	cost, quoted := svc.CalculateCostQuoted("valid-bounded-model", 1_000_000, 1_000_000, 0, 0)
	if !quoted || math.IsInf(cost, 0) || math.IsNaN(cost) || cost <= 0 {
		t.Fatalf("expected finite positive cost, got cost=%v quoted=%v", cost, quoted)
	}
}

func BenchmarkLookupRate(b *testing.B) {
	svc := pricing.NewService(nil)
	models := []string{
		"anthropic/claude-sonnet-4-5-20250929",
		"claude-sonnet-4-5-20250929-thinking",
		"gpt-4o-2024-08-06",
		"gemini-2.5-pro-preview",
		"unknown-custom-model-v1",
	}
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, _ = svc.LookupRate(models[i%len(models)])
	}
}

func BenchmarkListPrices(b *testing.B) {
	t := &testing.T{}
	_, svc := newPricingTestEnv(t, true)
	if _, err := svc.ListPrices(); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := svc.ListPrices(); err != nil {
			b.Fatal(err)
		}
	}
}

func TestRecalculateModelCostsRespectsContextCancellation(t *testing.T) {
	_, svc := newPricingTestEnv(t, true)

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := svc.RecalculateModelCostsContext(canceledCtx, "claude-sonnet-4-20250514"); !errors.Is(err, context.Canceled) {
		t.Fatalf("RecalculateModelCostsContext(canceled) err = %v, want context.Canceled", err)
	}
}

type pricingRoundTripFunc func(*http.Request) (*http.Response, error)

func (f pricingRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func pricingHandlerTransport(handler http.Handler) http.RoundTripper {
	return pricingRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, req)
		response := recorder.Result()
		response.Request = req
		return response, nil
	})
}

type cancelOnEOFBody struct {
	io.ReadCloser
	cancel context.CancelFunc
	once   sync.Once
}

func (b *cancelOnEOFBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err == io.EOF {
		b.once.Do(b.cancel)
	}
	return n, err
}

func newPricingTestResponse(req *http.Request, status int, body, etag string) *http.Response {
	header := make(http.Header)
	if etag != "" {
		header.Set("ETag", etag)
	}
	return &http.Response{
		StatusCode: status,
		Header:     header,
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    req,
	}
}

func runPendingRecalculationRecoveryTest(t *testing.T, secondStatus int, restart bool) {
	t.Helper()
	app, svc := newPricingTestEnv(t, false)
	userID, deviceID := seedTestUserAndDevice(t, app, fmt.Sprintf("pending-%d-%t", secondStatus, restart))
	recID := insertUsageRecord(t, app, "pending-recalc", userID, deviceID, "pending-recovery-model", 1_000_000, 0, 0, 0, 999)
	payload := `{"pending-recovery-model":{"input_cost_per_token":0.000001,"output_cost_per_token":0,"mode":"chat"}}`
	sourceURL := "https://pricing.test/model_prices.json"

	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	svc.SetSourceURL(sourceURL)
	svc.SetHTTPTransport(pricingRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			cancel()
			return newPricingTestResponse(req, http.StatusOK, payload, `"pending-v1"`), nil
		}
		if secondStatus == http.StatusNotModified {
			return newPricingTestResponse(req, http.StatusNotModified, "", ""), nil
		}
		return newPricingTestResponse(req, http.StatusOK, payload, `"pending-v1"`), nil
	}))

	synced, recalculated, err := svc.SyncAndRecalculate(ctx)
	if !errors.Is(err, context.Canceled) || synced != 1 || recalculated != 0 {
		t.Fatalf("interrupted sync = synced:%d recalculated:%d err:%v, want 1/0 with cancellation", synced, recalculated, err)
	}
	first, err := app.FindRecordById("usage_records", recID)
	if err != nil {
		t.Fatal(err)
	}
	if first.GetFloat("cost_usd") != 999 {
		t.Fatalf("interrupted sync changed historical cost to %v", first.GetFloat("cost_usd"))
	}

	recoverySvc := svc
	if restart {
		recoverySvc = pricing.NewService(app)
		recoverySvc.SetSourceURL(sourceURL)
		recoverySvc.SetHTTPTransport(pricingRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			return newPricingTestResponse(req, http.StatusOK, payload, `"pending-v1"`), nil
		}))
	}
	synced, recalculated, err = recoverySvc.SyncAndRecalculate(context.Background())
	if err != nil || synced != 0 || recalculated != 1 {
		t.Fatalf("recovery sync = synced:%d recalculated:%d err:%v, want 0/1", synced, recalculated, err)
	}
	final, err := app.FindRecordById("usage_records", recID)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(final.GetFloat("cost_usd")-1) > 1e-12 {
		t.Fatalf("recovered historical cost = %v, want 1", final.GetFloat("cost_usd"))
	}
	var pending int
	if err := app.DB().NewQuery("SELECT COUNT(*) FROM pricing_pending_recalculations").Row(&pending); err != nil {
		t.Fatal(err)
	}
	if pending != 0 {
		t.Fatalf("pending recalculation markers remain: %d", pending)
	}
}

type priceTransactionProbe struct {
	core.App
	before   func()
	rollback bool
}

func (p *priceTransactionProbe) RunInTransaction(fn func(core.App) error) error {
	if before := p.before; before != nil {
		p.before = nil
		before()
	}
	if p.rollback {
		p.rollback = false
		return p.App.RunInTransaction(func(tx core.App) error {
			if err := fn(tx); err != nil {
				return err
			}
			return errors.New("fixture rollback before commit")
		})
	}
	return p.App.RunInTransaction(fn)
}

func TestManualPriceChangeIncludesNewVariantBeforeTransaction(t *testing.T) {
	for _, tc := range []struct {
		name, model, variant string
		release, fail        bool
		want                 float64
	}{
		{"delete", "manual-model", "provider/manual-model-high", false, false, 0},
		{"delete-restart", "manual-model", "provider/manual-model-high", false, true, 0},
		{"release-override", "manual-model-long", "provider/manual-model", true, false, 7},
		{"release-restart", "manual-model-long", "provider/manual-model", true, true, 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, _ := newPricingTestEnv(t, false)
			probe := &priceTransactionProbe{App: app}
			svc := pricing.NewService(probe)
			user, device := seedTestUserAndDevice(t, app, "late-variant")
			off := false
			if tc.release {
				// With no override, the shorter prefix wins the variant.
				if _, err := svc.UpsertManualPrice(protocol.UpdateModelPriceRequest{Model: "manual-model-a", InputCostPerToken: 7e-6, IsOverride: &off}); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := svc.UpsertManualPrice(protocol.UpdateModelPriceRequest{Model: tc.model, InputCostPerToken: 2e-6}); err != nil {
				t.Fatal(err)
			}
			insertUsageRecord(t, app, "control", user, device, "unrelated", 1_000_000, 0, 0, 0, 31)
			probe.before = func() {
				cost := svc.CalculateCost(tc.variant, 1_000_000, 0, 0, 0)
				if cost != 2 {
					t.Fatalf("initial cost=%g, want 2", cost)
				}
				insertUsageRecord(t, app, "late", user, device, tc.variant, 1_000_000, 0, 0, 0, cost)
				if tc.release {
					// Invalidate the old index before the writer is acquired. A retry
					// must reload outside the transaction and still find the variant.
					rec, err := app.FindFirstRecordByData("model_prices", "model", "manual-model-a")
					if err != nil {
						t.Fatal(err)
					}
					if err := app.Save(rec); err != nil {
						t.Fatal(err)
					}
				}
				if tc.fail {
					if _, err := app.DB().NewQuery(`CREATE TRIGGER stop_reprice BEFORE UPDATE OF cost_usd ON usage_records
						BEGIN SELECT RAISE(ABORT,'reprice interrupted'); END`).Execute(); err != nil {
						t.Fatal(err)
					}
				}
			}
			var err error
			if tc.release {
				_, err = svc.UpsertManualPrice(protocol.UpdateModelPriceRequest{Model: tc.model, InputCostPerToken: 9e-6, IsOverride: &off})
			} else {
				err = svc.ResetManualOverride(tc.model)
			}
			if tc.fail {
				if err == nil || !strings.Contains(err.Error(), "reprice interrupted") {
					t.Fatalf("expected interrupted reprice, got %v", err)
				}
				var n int
				if err := app.DB().NewQuery(`SELECT COUNT(*) FROM pricing_pending_recalculations
					WHERE model={:variant} AND version=(SELECT version FROM pricing_pending_recalculations WHERE model={:model})`).
					Bind(dbx.Params{"variant": tc.variant, "model": tc.model}).Row(&n); err != nil || n != 1 {
					t.Fatalf("missing variant marker: count=%d err=%v", n, err)
				}
				if _, err := app.DB().NewQuery(`DROP TRIGGER stop_reprice;
					CREATE TRIGGER replace_variant_marker AFTER UPDATE OF cost_usd ON usage_records
					BEGIN UPDATE pricing_pending_recalculations SET version='newer' WHERE model=NEW.model; END`).Execute(); err != nil {
					t.Fatal(err)
				}
				svc = pricing.NewService(app)
				svc.SetHTTPTransport(pricingRoundTripFunc(func(req *http.Request) (*http.Response, error) {
					return newPricingTestResponse(req, http.StatusNotModified, "", ""), nil
				}))
				if _, n, err := svc.SyncAndRecalculate(t.Context()); err != nil || n != 1 {
					t.Fatalf("restart recalculated=%d err=%v", n, err)
				}
				if err := app.DB().NewQuery(`SELECT COUNT(*) FROM pricing_pending_recalculations WHERE model={:model} AND version='newer'`).
					Bind(dbx.Params{"model": tc.variant}).Row(&n); err != nil || n != 1 {
					t.Fatalf("newer variant marker missing: count=%d err=%v", n, err)
				}
				if _, err := app.DB().NewQuery("DROP TRIGGER replace_variant_marker").Execute(); err != nil {
					t.Fatal(err)
				}
				if _, n, err := svc.SyncAndRecalculate(t.Context()); err != nil || n != 1 {
					t.Fatalf("newer job recalculated=%d err=%v", n, err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			var detail, control float64
			var pending int
			if err := app.DB().NewQuery(`SELECT cost_usd, (SELECT cost_usd FROM usage_records WHERE dedup_key='control'),
				(SELECT COUNT(*) FROM pricing_pending_recalculations) FROM usage_records WHERE dedup_key='late'`).Row(&detail, &control, &pending); err != nil {
				t.Fatal(err)
			}
			catalog := svc.CalculateCost(tc.variant, 1_000_000, 0, 0, 0)
			if detail != tc.want || catalog != tc.want || pending != 0 || control != 31 {
				t.Fatalf("detail=%g catalog=%g pending=%d control=%g, want %g/%g/0/31", detail, catalog, pending, control, tc.want, tc.want)
			}
		})
	}
}

func TestNewVariantAfterDeleteCommitUsesCurrentRate(t *testing.T) {
	app, _ := newPricingTestEnv(t, false)
	user, device := seedTestUserAndDevice(t, app, "committed-delete")
	const variant = "provider/manual-model-high"
	var svc *pricing.Service
	// Register before the service's normal invalidation hook. PocketBase has
	// already released the writer, so an ingest can commit at this point.
	app.OnRecordAfterDeleteSuccess("model_prices").BindFunc(func(e *core.RecordEvent) error {
		var cost float64
		if err := svc.RunPricedTransaction(t.Context(), app, func() {
			cost = svc.CalculateCost(variant, 1_000_000, 0, 0, 0)
		}, func(tx core.App) error {
			insertUsageRecord(t, tx, "after-delete", user, device, variant, 1_000_000, 0, 0, 0, cost)
			return nil
		}); err != nil {
			return err
		}
		return e.Next()
	})
	probe := &priceTransactionProbe{App: app}
	svc = pricing.NewService(probe)
	if _, err := svc.UpsertManualPrice(protocol.UpdateModelPriceRequest{Model: "manual-model", InputCostPerToken: 2e-6}); err != nil {
		t.Fatal(err)
	}
	if cost := svc.CalculateCost(variant, 1_000_000, 0, 0, 0); cost != 2 {
		t.Fatalf("initial variant cost=%g, want 2", cost)
	}
	probe.rollback = true
	if err := svc.ResetManualOverride("manual-model"); err == nil || !strings.Contains(err.Error(), "fixture rollback") {
		t.Fatalf("expected rollback, got %v", err)
	}
	if cost := svc.CalculateCost(variant, 1_000_000, 0, 0, 0); cost != 2 {
		t.Fatalf("variant after rollback costs %g, want 2", cost)
	}
	if err := svc.ResetManualOverride("manual-model"); err != nil {
		t.Fatal(err)
	}
	var detail float64
	var pending int
	if err := app.DB().NewQuery(`SELECT cost_usd, (SELECT COUNT(*) FROM pricing_pending_recalculations) FROM usage_records`).Row(&detail, &pending); err != nil {
		t.Fatal(err)
	}
	if catalog := svc.CalculateCost(variant, 1_000_000, 0, 0, 0); detail != 0 || catalog != 0 || pending != 0 {
		t.Fatalf("after commit: detail=%g catalog=%g pending=%d, want 0/0/0", detail, catalog, pending)
	}
}

func TestManualPriceRecoveryAfterRestart(t *testing.T) {
	for _, tc := range []struct {
		name, model, usageModel string
		reset                   bool
		want                    float64
		quote                   string
	}{
		{"update-304", "manual-model", "manual-model", false, 9, ""},
		{"reset-same-quote", "gpt-4o", "gpt-4o", true, 2.5, `{"gpt-4o":{"input_cost_per_token":0.0000025,"output_cost_per_token":0.00001,"cache_read_input_token_cost":0.00000125}}`},
		{"delete-variant-304", "manual-model", "provider/manual-model-high", true, 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, svc := newPricingTestEnv(t, false)
			user, device := seedTestUserAndDevice(t, app, "manual-recovery")
			if _, err := svc.UpsertManualPrice(protocol.UpdateModelPriceRequest{Model: tc.model, InputCostPerToken: 2e-6}); err != nil {
				t.Fatal(err)
			}
			insertUsageRecord(t, app, "retained", user, device, tc.usageModel, 1_000_000, 0, 0, 0, 2)
			// The hour also includes an archived $4 charge. Only the $2 detail can change.
			if _, err := app.DB().NewQuery(`UPDATE usage_records SET cost_reported=1, reported_cost_usd=17;
				INSERT INTO usage_hourly_rollups (bucket_hour, device, owner, tool, model, cost_usd, record_count)
				SELECT substr(recorded_at, 1, 13) || ':00:00Z', device, owner, tool, model, 6, 2 FROM usage_records;
				CREATE TRIGGER fail_reprice BEFORE UPDATE OF cost_usd ON usage_records
				BEGIN SELECT RAISE(ABORT, 'fixture reprice failure'); END`).Execute(); err != nil {
				t.Fatal(err)
			}
			var err error
			if tc.reset {
				// A cold service still needs the old price to identify its variants.
				svc = pricing.NewService(app)
				err = svc.ResetManualOverride(tc.model)
			} else {
				_, err = svc.UpsertManualPrice(protocol.UpdateModelPriceRequest{Model: tc.model, InputCostPerToken: 9e-6})
			}
			if err == nil || !strings.Contains(err.Error(), "fixture reprice failure") {
				t.Fatalf("expected failed recalculation, got %v", err)
			}
			check := func(want float64) {
				t.Helper()
				var raw, hourly, reported float64
				var count int
				if err := app.DB().NewQuery(`SELECT r.cost_usd, h.cost_usd, r.reported_cost_usd, h.record_count
					FROM usage_records r JOIN usage_hourly_rollups h ON r.model=h.model WHERE r.cost_reported=1`).Row(&raw, &hourly, &reported, &count); err != nil {
					t.Fatal(err)
				}
				if raw != want || hourly != 4+want || count != 2 || reported != 17 {
					t.Errorf("detail=%g hour=%g count=%d reported=%g, want %g/%g/2/17", raw, hourly, count, reported, want, 4+want)
				}
			}
			check(2)
			svc = pricing.NewService(app)
			svc.SetHTTPTransport(pricingRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				if tc.quote == "" {
					return newPricingTestResponse(req, http.StatusNotModified, "", ""), nil
				}
				return newPricingTestResponse(req, http.StatusOK, tc.quote, ""), nil
			}))
			if n, changed, err := svc.SyncAndRecalculate(t.Context()); n != 0 || changed != 0 || err == nil || !strings.Contains(err.Error(), "fixture reprice failure") {
				t.Errorf("retry with fault: synced=%d recalculated=%d err=%v", n, changed, err)
			}
			check(2)
			if _, err := app.DB().NewQuery("DROP TRIGGER fail_reprice").Execute(); err != nil {
				t.Fatal(err)
			}
			if n, changed, err := svc.SyncAndRecalculate(t.Context()); n != 0 || changed != 1 || err != nil {
				t.Errorf("recovery: synced=%d recalculated=%d err=%v, want 0/1/nil", n, changed, err)
			}
			check(tc.want)
			var pending int
			if err := app.DB().NewQuery("SELECT COUNT(*) FROM pricing_pending_recalculations").Row(&pending); err != nil || pending != 0 {
				t.Fatalf("pending after recovery=%d err=%v", pending, err)
			}
		})
	}
}

func TestManualPriceRetryKeepsOnlyItsOwnVariants(t *testing.T) {
	for _, action := range []string{"release", "delete"} {
		t.Run(action, func(t *testing.T) {
			app, svc := newCostTestService(t)
			off := false
			const model = "manual-model-long"
			const variant = "provider/manual-model"
			if _, err := svc.UpsertManualPrice(protocol.UpdateModelPriceRequest{Model: "manual-model-a", InputCostPerToken: 7e-6, IsOverride: &off}); err != nil {
				t.Fatal(err)
			}
			if _, err := svc.UpsertManualPrice(protocol.UpdateModelPriceRequest{Model: model, InputCostPerToken: 2e-6}); err != nil {
				t.Fatal(err)
			}
			if _, err := app.DB().NewQuery(`INSERT INTO usage_records
				(id, dedup_key, model, input_tokens, cost_usd) VALUES ('detail', 'detail', {:variant}, 1000000, 2);
				CREATE TRIGGER interrupt_cost BEFORE UPDATE OF cost_usd ON usage_records
				BEGIN SELECT RAISE(ABORT, 'interrupted cost'); END`).Bind(dbx.Params{"variant": variant}).Execute(); err != nil {
				t.Fatal(err)
			}
			change := func() error {
				if action == "delete" {
					return svc.ResetManualOverride(model)
				}
				_, err := svc.UpsertManualPrice(protocol.UpdateModelPriceRequest{Model: model, InputCostPerToken: 9e-6, IsOverride: &off})
				return err
			}
			if err := change(); err == nil || !strings.Contains(err.Error(), "interrupted cost") {
				t.Fatalf("expected interruption, got %v", err)
			}
			if _, err := app.DB().NewQuery("DROP TRIGGER interrupt_cost").Execute(); err != nil {
				t.Fatal(err)
			}
			var version string
			if action == "delete" {
				if err := app.DB().NewQuery(`SELECT version FROM pricing_pending_recalculations
					WHERE model={:model} AND reset_target=1`).Bind(dbx.Params{"model": model}).Row(&version); err != nil || version == "" {
					t.Fatalf("missing pending deletion: version=%q err=%v", version, err)
				}
			}
			if err := svc.ResetManualOverride(variant); !errors.Is(err, sql.ErrNoRows) || !strings.Contains(err.Error(), "not found") {
				t.Fatalf("reset of variant without a price returned %v", err)
			}
			if action == "delete" {
				var remaining int
				if err := app.DB().NewQuery(`SELECT COUNT(*) FROM pricing_pending_recalculations
					WHERE version={:version} AND ((model={:model} AND reset_target=1)
					OR (model={:variant} AND parent_model={:model} AND reset_target=0))`).
					Bind(dbx.Params{"version": version, "model": model, "variant": variant}).Row(&remaining); err != nil || remaining != 2 {
					t.Fatalf("variant reset disturbed the deletion: remaining=%d err=%v", remaining, err)
				}
				if err := svc.ResetManualOverride(model); err != nil {
					t.Fatalf("retry original deletion: %v", err)
				}
			} else if err := change(); err != nil {
				t.Fatal(err)
			}
			var detail float64
			var pending int
			if err := app.DB().NewQuery(`SELECT cost_usd, (SELECT COUNT(*) FROM pricing_pending_recalculations)
				FROM usage_records WHERE id='detail'`).Row(&detail, &pending); err != nil || detail != 7 || pending != 0 {
				t.Fatalf("after retry: cost=%g pending=%d err=%v, want 7/0/nil", detail, pending, err)
			}
		})
	}
}

func TestPendingDeletionSurvivesAnotherPriceCapturingItAsVariant(t *testing.T) {
	app, svc := newCostTestService(t)
	const deleted = "retry-model-high"
	for _, model := range []string{"retry-model", deleted} {
		if _, err := svc.UpsertManualPrice(protocol.UpdateModelPriceRequest{Model: model, InputCostPerToken: 2e-6}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := app.DB().NewQuery(`INSERT INTO usage_records (id, dedup_key, model, input_tokens, cost_usd)
		VALUES ('detail', 'detail', 'retry-model-high', 1000000, 2);
		CREATE TRIGGER interrupt_cost BEFORE UPDATE OF cost_usd ON usage_records
		BEGIN SELECT RAISE(ABORT, 'interrupted cost'); END`).Execute(); err != nil {
		t.Fatal(err)
	}
	if err := svc.ResetManualOverride(deleted); err == nil || !strings.Contains(err.Error(), "interrupted cost") {
		t.Fatalf("expected interrupted deletion, got %v", err)
	}
	var version string
	if err := app.DB().NewQuery(`SELECT version FROM pricing_pending_recalculations
		WHERE model='retry-model-high' AND reset_target=1`).Row(&version); err != nil {
		t.Fatal(err)
	}
	if _, err := app.DB().NewQuery("DROP TRIGGER interrupt_cost").Execute(); err != nil {
		t.Fatal(err)
	}
	off := false
	if _, err := svc.UpsertManualPrice(protocol.UpdateModelPriceRequest{Model: "retry-model", InputCostPerToken: 7e-6, IsOverride: &off}); err != nil {
		t.Fatal(err)
	}
	var cost float64
	var pending int
	if err := app.DB().NewQuery(`SELECT cost_usd, (SELECT COUNT(*) FROM pricing_pending_recalculations
		WHERE model='retry-model-high' AND version={:version} AND parent_model='' AND reset_target=1)
		FROM usage_records`).Bind(dbx.Params{"version": version}).Row(&cost, &pending); err != nil || cost != 7 || pending != 1 {
		t.Fatalf("after base change: cost=%g deletion=%d err=%v", cost, pending, err)
	}
	if err := svc.ResetManualOverride(deleted); err != nil {
		t.Fatalf("retry deletion: %v", err)
	}
	if err := app.DB().NewQuery("SELECT COUNT(*) FROM pricing_pending_recalculations").Row(&pending); err != nil || pending != 0 {
		t.Fatalf("after deletion retry: pending=%d err=%v", pending, err)
	}
}

func seedPendingCursorBatches(t *testing.T) (core.App, *pricing.Service) {
	t.Helper()
	app, svc := newCostTestService(t)
	if _, err := app.DB().NewQuery(`CREATE TABLE pricing_pending_recalculations (model TEXT PRIMARY KEY);
		INSERT INTO pricing_pending_recalculations VALUES ('legacy');
		WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n < 2001)
		INSERT INTO usage_records (id, dedup_key, model, input_tokens, cost_usd)
		SELECT printf('%015d', n), n, 'provider/cursor-model-high', 1000000, 1 FROM seq;
		CREATE TRIGGER fail_second_batch BEFORE UPDATE OF cost_usd ON usage_records WHEN OLD.rowid > 2000
		BEGIN SELECT RAISE(ABORT, 'second batch'); END`).Execute(); err != nil {
		t.Fatal(err)
	}
	if err := svc.ResetManualOverride("legacy"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("legacy marker treated as a deletion: %v", err)
	}
	return app, svc
}

func TestPendingCursorRestartsForMoreSpecificQuote(t *testing.T) {
	app, svc := seedPendingCursorBatches(t)
	const base = `"cursor-model":{"input_cost_per_token":0.000002}`
	payload := "{" + base + "}"
	svc.SetHTTPTransport(pricingRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		return newPricingTestResponse(req, http.StatusOK, payload, ""), nil
	}))
	if synced, n, err := svc.SyncAndRecalculate(t.Context()); synced != 1 || n != 2000 || err == nil || !strings.Contains(err.Error(), "second batch") {
		t.Fatalf("first sync: synced=%d rows=%d err=%v", synced, n, err)
	}
	var cursor, priced int
	if err := app.DB().NewQuery(`SELECT last_row_id, (SELECT COUNT(*) FROM usage_records WHERE cost_usd=2)
		FROM pricing_pending_recalculations WHERE model='provider/cursor-model-high' AND parent_model='cursor-model'`).
		Row(&cursor, &priced); err != nil || cursor != 2000 || priced != 2000 {
		t.Fatalf("committed cursor=%d priced=%d err=%v", cursor, priced, err)
	}
	if _, err := app.DB().NewQuery("DROP TRIGGER fail_second_batch").Execute(); err != nil {
		t.Fatal(err)
	}
	payload = "{" + base + `,"cursor-model-high":{"input_cost_per_token":0.000007}}`
	if synced, n, err := svc.SyncAndRecalculate(t.Context()); err != nil || synced != 1 || n != 2001 {
		t.Fatalf("more specific quote: synced=%d rows=%d err=%v", synced, n, err)
	}
	var pending int
	if err := app.DB().NewQuery(`SELECT COUNT(*), (SELECT COUNT(*) FROM pricing_pending_recalculations)
		FROM usage_records WHERE cost_usd=7`).Row(&priced, &pending); err != nil || priced != 2001 || pending != 0 {
		t.Fatalf("new quote: priced=%d pending=%d err=%v", priced, pending, err)
	}
}

func TestPendingCursorResumesCommittedBatches(t *testing.T) {
	app, svc := seedPendingCursorBatches(t)
	req := protocol.UpdateModelPriceRequest{Model: "cursor-model", InputCostPerToken: 2e-6}
	if _, err := svc.UpsertManualPrice(req); err == nil || !strings.Contains(err.Error(), "second batch") {
		t.Fatalf("expected second batch failure, got %v", err)
	}
	var cursor, priced int
	if err := app.DB().NewQuery(`SELECT last_row_id, (SELECT COUNT(*) FROM usage_records WHERE cost_usd = 2)
		FROM pricing_pending_recalculations WHERE model='provider/cursor-model-high'`).Row(&cursor, &priced); err != nil || cursor != 2000 || priced != 2000 {
		t.Fatalf("committed cursor=%d priced=%d err=%v", cursor, priced, err)
	}
	if _, err := app.DB().NewQuery(`DROP TRIGGER fail_second_batch;
		CREATE TRIGGER reject_replay BEFORE UPDATE OF cost_usd ON usage_records WHEN OLD.rowid <= 2000
		BEGIN SELECT RAISE(ABORT, 'replayed batch'); END`).Execute(); err != nil {
		t.Fatal(err)
	}
	svc = pricing.NewService(app)
	svc.SetHTTPTransport(pricingRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		return newPricingTestResponse(req, http.StatusNotModified, "", ""), nil
	}))
	if _, n, err := svc.SyncAndRecalculate(t.Context()); err != nil || n != 1 {
		t.Fatalf("resumed rows=%d err=%v, want 1/nil", n, err)
	}
	if err := app.DB().NewQuery("SELECT COUNT(*) FROM pricing_pending_recalculations").Row(&priced); err != nil || priced != 0 {
		t.Fatalf("remaining markers=%d err=%v", priced, err)
	}
}

type recoveryProbe struct {
	core.App
	failures int
}

func (p *recoveryProbe) RunInTransaction(fn func(core.App) error) error {
	err := p.App.RunInTransaction(fn)
	if err != nil && strings.Contains(err.Error(), "fixture reprice failure") {
		p.failures++
	}
	return err
}

func TestManualPriceRecoveryWithUpstreamSyncDisabled(t *testing.T) {
	t.Setenv("TOKENPULSE_PRICING_SYNC", "false")
	app, svc := newCostTestService(t)
	const model = "offline-model"
	if _, err := app.DB().NewQuery(`INSERT INTO usage_records (id, dedup_key, model, input_tokens, cost_usd)
		VALUES ('retained', 'retained', {:model}, 1000000, 2);
		CREATE TRIGGER fail_reprice BEFORE UPDATE OF cost_usd ON usage_records
		BEGIN SELECT RAISE(ABORT, 'fixture reprice failure'); END`).Bind(dbx.Params{"model": model}).Execute(); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpsertManualPrice(protocol.UpdateModelPriceRequest{Model: model, InputCostPerToken: 9e-6}); err == nil || !strings.Contains(err.Error(), "fixture reprice failure") {
		t.Fatalf("expected recalculation failure, got %v", err)
	}
	synctest.Test(t, func(t *testing.T) {
		probe := &recoveryProbe{App: app}
		svc := pricing.NewService(probe)
		svc.SetHTTPTransport(pricingRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			t.Error("unexpected upstream request")
			return nil, errors.New("offline")
		}))
		recovered, release := make(chan struct{}), make(chan struct{})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		svc.SetOnPricingChanged(func() {
			close(recovered)
			select {
			case <-release: // Hold the sync semaphore until the canceled caller returns.
			case <-ctx.Done():
			}
		})
		svc.StartSyncLoop(ctx)
		stopped := make(chan struct{})
		go func() { svc.WaitSyncLoop(); close(stopped) }()
		synctest.Wait()
		if probe.failures != 1 {
			t.Fatalf("background reprice failures at startup=%d, want 1", probe.failures)
		}
		if _, err := app.DB().NewQuery("DROP TRIGGER fail_reprice").Execute(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(5*time.Minute - time.Second)
		synctest.Wait()
		select {
		case <-recovered:
			t.Fatal("local recovery ran before the five-minute retry")
		default:
		}
		time.Sleep(time.Second)
		synctest.Wait()
		select {
		case <-recovered:
		default:
			t.Fatal("local recovery did not run at the five-minute retry")
		}
		canceled, stop := context.WithCancel(t.Context())
		stop()
		result := make(chan error, 1)
		go func() { _, _, err := svc.SyncAndRecalculate(canceled); result <- err }()
		synctest.Wait()
		select {
		case err := <-result:
			if err != canceled.Err() {
				t.Errorf("already canceled sync returned %v, want %v", err, canceled.Err())
			}
		default:
			t.Error("already canceled sync waited for the semaphore")
		}
		close(release)
		synctest.Wait() // The loop must now be waiting for its periodic retry.
		select {
		case <-stopped:
			t.Fatal("local recovery exited before cancellation")
		default:
		}
		cancel()
		synctest.Wait()
		select {
		case <-stopped:
		default:
			t.Fatal("local recovery did not exit immediately on cancellation")
		}
	})
	var cost float64
	var pending int
	if err := app.DB().NewQuery(`SELECT cost_usd, (SELECT COUNT(*) FROM pricing_pending_recalculations)
		FROM usage_records WHERE id='retained'`).Row(&cost, &pending); err != nil || cost != 9 || pending != 0 {
		t.Fatalf("after retry: cost=%g pending=%d err=%v, want 9/0/nil", cost, pending, err)
	}
}

func TestOlderRecalculationCannotOverwriteNewPrice(t *testing.T) {
	app, svc := newPricingTestEnv(t, false)
	user, device := seedTestUserAndDevice(t, app, "overlapping-prices")
	const model = "overlapping-prices"
	insertUsageRecord(t, app, "retained", user, device, model, 1_000_000, 0, 0, 0, 1)
	// Finish a newer edit after the older job has selected a cost batch.
	db := app.ConcurrentDB().(*dbx.DB)
	previous := db.QueryLogFunc
	defer func() { db.QueryLogFunc = previous }()
	edited := false
	db.QueryLogFunc = func(_ context.Context, _ time.Duration, query string, _ *sql.Rows, _ error) {
		if !edited && strings.Contains(query, "SELECT rowid, id FROM usage_records") {
			edited = true
			if _, err := svc.UpsertManualPrice(protocol.UpdateModelPriceRequest{Model: model, InputCostPerToken: 9e-6}); err != nil {
				t.Error(err)
			}
		}
	}
	if _, err := svc.UpsertManualPrice(protocol.UpdateModelPriceRequest{Model: model, InputCostPerToken: 2e-6}); err != nil {
		t.Fatal(err)
	}
	var cost float64
	if err := app.DB().NewQuery("SELECT cost_usd FROM usage_records").Row(&cost); err != nil || !edited || cost != 9 {
		t.Fatalf("new edit=%v cost=%g err=%v, want 9", edited, cost, err)
	}
}

func TestManualPriceMarkersAreAtomicAndVersioned(t *testing.T) {
	app, svc := newPricingTestEnv(t, false)
	svc.SetHTTPTransport(pricingRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		return newPricingTestResponse(req, http.StatusOK, "{}", ""), nil
	}))
	if _, err := svc.SyncFromLiteLLM(t.Context()); err != nil {
		t.Fatal(err)
	}
	const model = "versioned-price"
	user, device := seedTestUserAndDevice(t, app, "marker-version")
	insertUsageRecord(t, app, "versioned", user, device, model, 1_000_000, 0, 0, 0, 2)
	if _, err := app.DB().NewQuery(`CREATE TRIGGER newer_task AFTER UPDATE OF cost_usd ON usage_records
		BEGIN UPDATE pricing_pending_recalculations SET version = 'newer' WHERE model = NEW.model; END`).Execute(); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpsertManualPrice(protocol.UpdateModelPriceRequest{Model: model, InputCostPerToken: 9e-6}); err != nil {
		t.Fatal(err)
	}
	var version string
	var cursor int64
	if err := app.DB().NewQuery("SELECT version, last_row_id FROM pricing_pending_recalculations").Row(&version, &cursor); err != nil || version != "newer" || cursor != 0 {
		t.Errorf("newer marker changed: version=%q cursor=%d err=%v", version, cursor, err)
	}
	if _, err := app.DB().NewQuery(`DROP TRIGGER newer_task;
		CREATE TRIGGER fail_marker BEFORE INSERT ON pricing_pending_recalculations
		BEGIN SELECT RAISE(ABORT, 'fixture marker failure'); END`).Execute(); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpsertManualPrice(protocol.UpdateModelPriceRequest{Model: model, InputCostPerToken: 3e-6}); err == nil {
		t.Error("expected failed marker to roll back the price update")
	}
	if err := svc.ResetManualOverride(model); err == nil {
		t.Error("expected failed marker to roll back the deletion")
	}
	if rec, err := app.FindFirstRecordByData("model_prices", "model", model); err != nil || rec.GetFloat("input_cost_per_token") != 9e-6 {
		t.Fatalf("original price missing after marker failure: %v", err)
	}
}

func TestSyncAndRecalculateResumesPendingOnNotModified(t *testing.T) {
	runPendingRecalculationRecoveryTest(t, http.StatusNotModified, false)
}

func TestSyncAndRecalculateResumesPendingOnSameQuote(t *testing.T) {
	runPendingRecalculationRecoveryTest(t, http.StatusOK, false)
}

func TestSyncAndRecalculateResumesPendingAfterServiceRestart(t *testing.T) {
	runPendingRecalculationRecoveryTest(t, http.StatusOK, true)
}

func TestSyncAndRecalculateRecoversPendingAfterUpstreamFailure(t *testing.T) {
	app, svc := newPricingTestEnv(t, false)
	userID, deviceID := seedTestUserAndDevice(t, app, "pending-upstream-failure")
	recID := insertUsageRecord(t, app, "pending-upstream-failure", userID, deviceID, "pending-upstream-model", 1_000_000, 0, 0, 0, 999)
	payload := `{"pending-upstream-model":{"input_cost_per_token":0.000001,"output_cost_per_token":0,"mode":"chat"}}`
	sourceURL := "https://pricing.test/model_prices.json"
	svc.SetSourceURL(sourceURL)
	svc.SetHTTPTransport(pricingRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		return newPricingTestResponse(req, http.StatusOK, payload, `"pending-upstream-v1"`), nil
	}))
	if synced, err := svc.SyncFromLiteLLM(context.Background()); err != nil || synced != 1 {
		t.Fatalf("initial price sync = synced:%d err:%v, want 1 with no error", synced, err)
	}

	svc.SetHTTPTransport(pricingRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		return newPricingTestResponse(req, http.StatusInternalServerError, "", ""), nil
	}))
	synced, recalculated, err := svc.SyncAndRecalculate(context.Background())
	if synced != 0 || recalculated != 1 || err == nil || !strings.Contains(err.Error(), "litellm returned status 500") {
		t.Fatalf("failed-upstream recovery = synced:%d recalculated:%d err:%v, want 0/1 with status 500", synced, recalculated, err)
	}
	rec, err := app.FindRecordById("usage_records", recID)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(rec.GetFloat("cost_usd")-1) > 1e-12 {
		t.Fatalf("recovered historical cost = %v, want 1", rec.GetFloat("cost_usd"))
	}
	var pending int
	if err := app.DB().NewQuery("SELECT COUNT(*) FROM pricing_pending_recalculations").Row(&pending); err != nil {
		t.Fatal(err)
	}
	if pending != 0 {
		t.Fatalf("pending recalculation markers remain: %d", pending)
	}
}

func newCostTestService(t *testing.T) (core.App, *pricing.Service) {
	t.Helper()
	app := core.NewBaseApp(core.BaseAppConfig{
		DataDir: ".",
		DBConnect: func(path string) (*dbx.DB, error) {
			return dbx.Open("sqlite", "file:"+t.Name()+"-"+path+"?mode=memory&cache=shared")
		},
	})
	t.Cleanup(func() { app.ResetBootstrapState() })
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	if err := migrations.EnsureSchema(app); err != nil {
		t.Fatal(err)
	}
	// Bypass write-time validation to exercise malformed stored prices.
	if _, err := app.DB().NewQuery(`INSERT INTO model_prices
		(id, model, input_cost_per_token, output_cost_per_token, cache_read_cost_per_token, cache_read_price_set, cache_write_cost_per_token)
		VALUES ('mixed', 'mixed-rate', -1, 0.5, 1e999, 1, 2),
		       ('invalid', 'invalid-rate', 1e999, -1e999, 'NaN', 1, -1),
		       ('negative', 'negative-read', 1, 0, -1, 0, 0),
		       ('unset-nan', 'unset-nan-read', 1, 0, 'NaN', 0, 0),
		       ('unset-posinf', 'unset-posinf-read', 1, 0, 1e999, 0, 0),
		       ('unset-neginf', 'unset-neginf-read', 1, 0, -1e999, 0, 0),
		       ('unset-over', 'unset-over-read', 1, 0, 2, 0, 0),
		       ('unset-zero', 'unset-zero-read', 1, 0, 0, 0, 0),
		       ('explicit-zero', 'explicit-zero-read', 1, 0, 0, 1, 0)`).Execute(); err != nil {
		t.Fatal(err)
	}
	svc := pricing.NewService(app)
	if err := svc.LoadFromDB(); err != nil {
		t.Fatal(err)
	}
	return app, svc
}

func TestCostRateSanitization(t *testing.T) {
	_, svc := newCostTestService(t)
	rate, ok := svc.LookupRate("invalid-rate")
	if !ok || !math.IsInf(rate.InputCostPerToken, 1) || !math.IsInf(rate.OutputCostPerToken, -1) || !math.IsNaN(rate.CacheReadCostPerToken) {
		t.Fatalf("non-finite prices did not reach the cost calculator: %+v", rate)
	}
	for _, tc := range []struct {
		model   string
		want    pricing.CostBreakdown
		savings float64
	}{
		{"mixed-rate", pricing.CostBreakdown{OutputUSD: 1}, 0},
		{"invalid-rate", pricing.CostBreakdown{}, 0},
		{"negative-read", pricing.CostBreakdown{InputUSD: 1, CacheReadUSD: 0.25}, 0.75},
		{"unset-nan-read", pricing.CostBreakdown{InputUSD: 1, CacheReadUSD: 0.25}, 0.75},
		{"unset-posinf-read", pricing.CostBreakdown{InputUSD: 1, CacheReadUSD: 0.25}, 0.75},
		{"unset-neginf-read", pricing.CostBreakdown{InputUSD: 1, CacheReadUSD: 0.25}, 0.75},
		{"unset-over-read", pricing.CostBreakdown{InputUSD: 1, CacheReadUSD: 0.25}, 0.75},
		{"unset-zero-read", pricing.CostBreakdown{InputUSD: 1, CacheReadUSD: 0.25}, 0.75},
		{"explicit-zero-read", pricing.CostBreakdown{InputUSD: 1}, 1},
	} {
		got, ok := svc.CalculateCostBreakdown(tc.model, 1, 2, 1, 1)
		if !ok || got != tc.want {
			t.Errorf("%s breakdown = %+v, ok=%v, want %+v", tc.model, got, ok, tc.want)
		}
		if cost, ok := svc.CalculateCostQuoted(tc.model, 1, 2, 1, 1); !ok || cost != tc.want.InputUSD+tc.want.OutputUSD+tc.want.CacheReadUSD+tc.want.CacheWriteUSD {
			t.Errorf("%s quoted cost = %g, ok=%v", tc.model, cost, ok)
		}
		if got := svc.CalculateCacheSavings(tc.model, 1); got != tc.savings {
			t.Errorf("%s savings = %g, want %g", tc.model, got, tc.savings)
		}
	}
	minimal := pricing.ReconcileCostBreakdown(pricing.CostBreakdown{InputUSD: math.SmallestNonzeroFloat64}, true, 1, false)
	if minimal.InputUSD != 1 || math.IsInf(minimal.InputUSD, 0) || math.IsNaN(minimal.InputUSD) {
		t.Fatalf("minimal positive base reconciliation = %+v, want finite input 1", minimal)
	}
	if got := svc.CalculateCost("mixed-rate", -1, -2, -1, -1); got != 0 {
		t.Fatalf("cost with negative counts = %g, want 0", got)
	}
}

func TestReconcileCostBreakdownInvalidValues(t *testing.T) {
	for _, bad := range []float64{-1, math.NaN(), math.Inf(1), math.Inf(-1)} {
		cb := pricing.CostBreakdown{InputUSD: 1, OutputUSD: bad, CacheReadUSD: 3, CacheWriteUSD: bad}
		want := pricing.CostBreakdown{InputUSD: 2, CacheReadUSD: 6}
		if got := pricing.ReconcileCostBreakdown(cb, true, 8, false); got != want {
			t.Errorf("reconcile with %g components = %+v, want %+v", bad, got, want)
		}
		if got := pricing.ReconcileCostBreakdown(want, true, bad, false); got != (pricing.CostBreakdown{}) {
			t.Errorf("reconcile with total %g = %+v, want zero", bad, got)
		}
	}
}

func TestBackfillNilContextAndBatchedRollupDelta(t *testing.T) {
	app, svc := newCostTestService(t)
	// One archived row, 2,001 unpriced rows and one previously priced row share an hour.
	if _, err := app.DB().NewQuery(`WITH RECURSIVE seq(n) AS (
		VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n < 2003
	) INSERT INTO usage_records (id, dedup_key, device, owner, tool, model, recorded_at,
		input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, cost_usd)
		SELECT printf('%015d', n), n, 'device', 'owner', 'tool', 'mixed-rate', '2025-01-01 10:05:00.000Z',
			1, 2, 1, 1, CASE n WHEN 1 THEN 7 WHEN 2003 THEN 3 ELSE 0 END FROM seq`).Execute(); err != nil {
		t.Fatal(err)
	}
	if err := migrations.EnsureSchema(app); err != nil {
		t.Fatal(err)
	}
	if _, err := app.DB().NewQuery(`DELETE FROM usage_records WHERE dedup_key = '1'`).Execute(); err != nil {
		t.Fatal(err)
	}
	checkHour := func(wantRaw float64) {
		t.Helper()
		var records, inputs int
		var raw, total float64
		if err := app.DB().NewQuery(`SELECT record_count, input_tokens, cost_usd,
			(SELECT SUM(cost_usd) FROM usage_records) FROM usage_hourly_rollups
			WHERE model = 'mixed-rate' AND bucket_hour = '2025-01-01 10:00:00Z'`).Row(&records, &inputs, &total, &raw); err != nil {
			t.Fatal(err)
		}
		if records != 2003 || inputs != 2003 || raw != wantRaw || total != wantRaw+7 {
			t.Fatalf("hour records=%d inputs=%d raw=%g total=%g, want 2003/2003/%g/%g", records, inputs, raw, total, wantRaw, wantRaw+7)
		}
	}
	checkHour(3)
	if n, err := svc.BackfillZeroCosts(); err != nil || n != 2001 {
		t.Fatalf("nil-context backfill = %d, %v, want 2001, nil", n, err)
	}
	checkHour(2004)
	if n, err := svc.BackfillZeroCosts(); err != nil || n != 0 {
		t.Fatalf("repeat backfill = %d, %v, want 0, nil", n, err)
	}
	checkHour(2004)
	// Suppress unchanged writes so the first full batch affects zero rows.
	if _, err := app.DB().NewQuery(`CREATE TRIGGER skip_unchanged BEFORE UPDATE OF cost_usd ON usage_records
		WHEN NEW.cost_usd = OLD.cost_usd BEGIN SELECT RAISE(IGNORE); END`).Execute(); err != nil {
		t.Fatal(err)
	}
	if n, err := svc.RecalculateModelCosts("mixed-rate"); err != nil || n != 1 {
		t.Fatalf("recalculation = %d, %v, want 1, nil", n, err)
	}
	checkHour(2002)
}

func TestBackfillZeroCostsContinuesPastConcurrentFirstBatch(t *testing.T) {
	app, svc := newCostTestService(t)
	if _, err := app.DB().NewQuery(`WITH RECURSIVE seq(n) AS (
		VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n < 2001
	) INSERT INTO usage_records (id, dedup_key, device, owner, tool, model, recorded_at,
		input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, cost_usd)
		SELECT printf('cursor-%04d', n), n, 'device', 'owner', 'tool', 'negative-read', '2025-01-01 10:05:00.000Z',
			1, 0, 0, 0, 0 FROM seq`).Execute(); err != nil {
		t.Fatal(err)
	}
	if _, err := app.DB().NewQuery(`CREATE TABLE prepriced_once (done INTEGER NOT NULL);
		CREATE TRIGGER preprice_first_batch BEFORE UPDATE OF cost_usd ON usage_records
		WHEN NEW.model = 'negative-read' AND NOT EXISTS (SELECT 1 FROM prepriced_once)
		BEGIN
			INSERT INTO prepriced_once VALUES (0);
			UPDATE usage_records SET cost_usd = 99 WHERE model = 'negative-read' AND rowid <= 2000;
			UPDATE prepriced_once SET done = 1;
			SELECT RAISE(IGNORE);
		END;
		CREATE TRIGGER skip_prepriced_first_batch BEFORE UPDATE OF cost_usd ON usage_records
		WHEN NEW.model = 'negative-read' AND NEW.rowid <= 2000 AND EXISTS (SELECT 1 FROM prepriced_once WHERE done = 1)
		BEGIN
			SELECT RAISE(IGNORE);
		END`).Execute(); err != nil {
		t.Fatal(err)
	}
	updated, err := svc.BackfillZeroCosts()
	if err != nil {
		t.Fatal(err)
	}
	if updated != 1 {
		t.Fatalf("BackfillZeroCosts updated %d rows, want tail row 1", updated)
	}
	var zeroCount, prepricedCount int
	if err := app.DB().NewQuery(`SELECT COUNT(*) FROM usage_records WHERE model = 'negative-read' AND cost_usd <= 0`).Row(&zeroCount); err != nil {
		t.Fatal(err)
	}
	if err := app.DB().NewQuery(`SELECT COUNT(*) FROM usage_records WHERE model = 'negative-read' AND cost_usd = 99`).Row(&prepricedCount); err != nil {
		t.Fatal(err)
	}
	if zeroCount != 0 || prepricedCount != 2000 {
		t.Fatalf("zero rows=%d prepriced rows=%d, want 0/2000", zeroCount, prepricedCount)
	}
}

func TestSyncCapturesBodyLimitBeforeRequest(t *testing.T) {
	_, svc := newCostTestService(t)
	svc.SetMaxBodyBytes(8)
	svc.SetHTTPTransport(pricingRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		svc.SetMaxBodyBytes(1)
		return newPricingTestResponse(req, http.StatusOK, "{}", ""), nil
	}))
	if _, err := svc.SyncFromLiteLLM(t.Context()); err != nil {
		t.Fatalf("in-flight limit changed: %v", err)
	}
	if _, err := svc.SyncFromLiteLLM(t.Context()); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("new limit not applied: %v", err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range 1000 {
			svc.SetMaxBodyBytes(int64(8 + i))
		}
	}()
	_, err := svc.SyncFromLiteLLM(t.Context())
	<-done
	if err != nil && !strings.Contains(err.Error(), "exceeds") {
		t.Fatal(err)
	}
}

func TestSyncRejectsTrailingJSONAndWhitespaceBeyondLimit(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"trailing-json", `{} {}`, "trailing JSON"},
		{"trailing-garbage", `{} garbage`, "decode trailing"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, svc := newPricingTestEnv(t, false)
			svc.SetHTTPTransport(pricingRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				return newPricingTestResponse(req, http.StatusOK, tc.body, ""), nil
			}))
			if _, err := svc.SyncFromLiteLLM(t.Context()); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("SyncFromLiteLLM error = %v, want %q", err, tc.want)
			}
		})
	}
	_, svc := newPricingTestEnv(t, false)
	svc.SetMaxBodyBytes(8)
	svc.SetHTTPTransport(pricingRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		resp := newPricingTestResponse(req, http.StatusOK, "", "")
		resp.Body = io.NopCloser(io.MultiReader(strings.NewReader("{}"), strings.NewReader(strings.Repeat(" ", 16))))
		return resp, nil
	}))
	if _, err := svc.SyncFromLiteLLM(t.Context()); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("whitespace overflow error = %v, want body limit error", err)
	}
}

func TestSyncTrimsModelNamesAndRejectsWhitespaceOnly(t *testing.T) {
	app, svc := newPricingTestEnv(t, false)
	svc.SetHTTPTransport(pricingRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		return newPricingTestResponse(req, http.StatusOK, `{"  trimmed-sync-model  ":{"input_cost_per_token":0.000001,"output_cost_per_token":0.000002},"   ":{"input_cost_per_token":0.000001}}`, ""), nil
	}))
	if synced, err := svc.SyncFromLiteLLM(t.Context()); err != nil || synced != 1 {
		t.Fatalf("sync = %d, %v, want 1", synced, err)
	}
	if _, ok := svc.LookupRate("  trimmed-sync-model "); !ok {
		t.Fatal("trimmed model was not indexed")
	}
	if _, err := app.FindFirstRecordByData("model_prices", "model", "trimmed-sync-model"); err != nil {
		t.Fatalf("trimmed model record missing: %v", err)
	}
}

func TestListPricesDoesNotPublishStaleSnapshot(t *testing.T) {
	app, svc := newPricingTestEnv(t, true)
	rec, err := app.FindFirstRecordByData("model_prices", "model", "gpt-4o")
	if err != nil {
		t.Fatal(err)
	}
	var calls int
	svc.SetBeforeListPricesPublishHookForTest(func() {
		calls++
		if calls != 1 {
			return
		}
		rec.Set("input_cost_per_token", 0.000321)
		if err := app.Save(rec); err != nil {
			t.Errorf("concurrent price update: %v", err)
		}
	})
	defer svc.SetBeforeListPricesPublishHookForTest(nil)
	prices, err := svc.ListPrices()
	if err != nil {
		t.Fatal(err)
	}
	for _, price := range prices {
		if price.Model == "gpt-4o" {
			if math.Abs(price.InputCostPerToken-0.000321) > 1e-12 {
				t.Fatalf("published stale gpt-4o price %v", price.InputCostPerToken)
			}
			return
		}
	}
	t.Fatal("gpt-4o price missing")
}

func TestSyncAndRecalculateSerializesCancelableRuns(t *testing.T) {
	app, svc := newPricingTestEnv(t, false)
	userID, deviceID := seedTestUserAndDevice(t, app, "serial-sync")
	insertUsageRecord(t, app, "serial-sync-a", userID, deviceID, "serial-model-a", 1_000_000, 0, 0, 0, 99)
	insertUsageRecord(t, app, "serial-sync-b", userID, deviceID, "serial-model-b", 1_000_000, 0, 0, 0, 99)
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	var mu sync.Mutex
	calls := 0
	firstCtx, cancelFirst := context.WithCancel(context.Background())
	svc.SetHTTPTransport(pricingRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		mu.Lock()
		calls++
		call := calls
		mu.Unlock()
		if call == 1 {
			close(firstStarted)
			<-releaseFirst
			response := newPricingTestResponse(req, http.StatusOK, `{"serial-model-a":{"input_cost_per_token":0.000001}}`, "")
			response.Body = &cancelOnEOFBody{ReadCloser: response.Body, cancel: cancelFirst}
			return response, nil
		}
		return newPricingTestResponse(req, http.StatusOK, `{"serial-model-b":{"input_cost_per_token":0.000002}}`, ""), nil
	}))
	firstDone := make(chan error, 1)
	go func() { _, _, err := svc.SyncAndRecalculate(firstCtx); firstDone <- err }()
	<-firstStarted
	waitCtx, cancelWait := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancelWait()
	waiters := make(chan error, 2)
	go func() { _, err := svc.SyncFromLiteLLM(waitCtx); waiters <- err }()
	go func() { _, _, err := svc.SyncAndRecalculate(waitCtx); waiters <- err }()
	for range 2 {
		select {
		case err := <-waiters:
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("waiting sync returned %v, want deadline exceeded", err)
			}
		case <-time.After(2 * time.Second):
			close(releaseFirst)
			<-firstDone
			t.Fatal("canceled sync blocked on the preceding run")
		}
	}
	secondDone := make(chan error, 1)
	go func() { _, _, err := svc.SyncAndRecalculate(context.Background()); secondDone <- err }()
	close(releaseFirst)
	if err := <-firstDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("first canceled sync error = %v, want context.Canceled", err)
	}
	if err := <-secondDone; err != nil {
		t.Fatalf("second serialized sync error = %v", err)
	}
	if _, err := app.FindFirstRecordByData("model_prices", "model", "serial-model-b"); err != nil {
		t.Fatalf("second sync did not complete: %v", err)
	}
}
