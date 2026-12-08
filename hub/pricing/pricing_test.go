package pricing_test

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/TJRedwolf/tokenpulse/hub/migrations"
	"github.com/TJRedwolf/tokenpulse/hub/pricing"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tests"
)

func TestPricingFallbackSyncAndOverride(t *testing.T) {
	app, err := tests.NewTestApp(t.TempDir())
	if err != nil {
		t.Fatalf("NewTestApp: %v", err)
	}
	defer app.Cleanup()

	if err := migrations.EnsureSchema(app); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}

	svc := pricing.NewService(app)
	if err := svc.SeedDefaults(); err != nil {
		t.Fatalf("SeedDefaults: %v", err)
	}
	if err := svc.LoadFromDB(); err != nil {
		t.Fatalf("LoadFromDB: %v", err)
	}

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
	_, err = svc.UpsertManualPrice(protocol.UpdateModelPriceRequest{
		Model:              "gpt-4o",
		InputCostPerToken:  0.000099,
		OutputCostPerToken: 0.000199,
	})
	if err != nil {
		t.Fatalf("UpsertManualPrice: %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"gpt-4o": {
				"input_cost_per_token": 0.0000025,
				"output_cost_per_token": 0.00001,
				"cache_read_input_token_cost": 0.00000125,
				"mode": "chat"
			},
			"custom-synced-model": {
				"input_cost_per_token": 0.000001,
				"output_cost_per_token": 0.000002,
				"mode": "chat"
			}
		}`))
	}))
	defer srv.Close()

	svc.SetSourceURL(srv.URL)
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
	customRate, ok := svc.LookupRate("custom-synced-model")
	if !ok || math.Abs(customRate.InputCostPerToken-0.000001) > 1e-12 {
		t.Fatalf("expected custom-synced-model rate, got ok=%v rate=%+v", ok, customRate)
	}
}

func TestFuzzyMatchingAndBackfillZeroCosts(t *testing.T) {
	app, err := tests.NewTestApp(t.TempDir())
	if err != nil {
		t.Fatalf("NewTestApp: %v", err)
	}
	defer app.Cleanup()

	if err := migrations.EnsureSchema(app); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}

	svc := pricing.NewService(app)
	if err := svc.SeedDefaults(); err != nil {
		t.Fatalf("SeedDefaults: %v", err)
	}
	if err := svc.LoadFromDB(); err != nil {
		t.Fatalf("LoadFromDB: %v", err)
	}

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
	usersCol, _ := app.FindCollectionByNameOrId("users")
	u := core.NewRecord(usersCol)
	u.SetEmail("backfill@example.com")
	u.SetPassword("password123456")
	u.Set("role", "admin")
	if err := app.Save(u); err != nil {
		t.Fatalf("save user: %v", err)
	}

	devCol, _ := app.FindCollectionByNameOrId("devices")
	d := core.NewRecord(devCol)
	d.Set("name", "test-box")
	d.Set("owner", u.Id)
	d.Set("token_hash", "hash-backfill")
	if err := app.Save(d); err != nil {
		t.Fatalf("save device: %v", err)
	}

	recCol, _ := app.FindCollectionByNameOrId("usage_records")
	r := core.NewRecord(recCol)
	r.Set("dedup_key", "dedup-backfill-1")
	r.Set("device", d.Id)
	r.Set("owner", u.Id)
	r.Set("tool", "antigravity")
	r.Set("model", "gemini-4-neon-high")
	r.Set("input_tokens", 100_000)
	r.Set("output_tokens", 10_000)
	r.Set("cache_read_tokens", 50_000)
	r.Set("cost_usd", 0)
	r.Set("recorded_at", time.Now().UTC())
	if err := app.Save(r); err != nil {
		t.Fatalf("save usage_record: %v", err)
	}

	filled, err := svc.BackfillZeroCosts()
	if err != nil {
		t.Fatalf("BackfillZeroCosts: %v", err)
	}
	if filled != 1 {
		t.Fatalf("expected 1 backfilled record, got %d", filled)
	}

	updated, err := app.FindRecordById("usage_records", r.Id)
	if err != nil {
		t.Fatalf("FindRecordById: %v", err)
	}
	if updated.GetFloat("cost_usd") <= 0 {
		t.Fatalf("expected backfilled cost_usd > 0, got %v", updated.GetFloat("cost_usd"))
	}
}
