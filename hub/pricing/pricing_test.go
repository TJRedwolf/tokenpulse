package pricing_test

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/TJRedwolf/tokenpulse/hub/migrations"
	"github.com/TJRedwolf/tokenpulse/hub/pricing"
	"github.com/TJRedwolf/tokenpulse/shared/protocol"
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
