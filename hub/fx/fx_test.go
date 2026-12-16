package fx

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestParseEnvRates(t *testing.T) {
	got := ParseEnvRates("cny=7.28, EUR=0.91, USD=99, BOGUS=5, JPY=-1, GBP=abc, HKD=7.8, TWD=32.4")
	if len(got) != 4 || got["CNY"] != 7.28 || got["EUR"] != 0.91 || got["HKD"] != 7.8 || got["TWD"] != 32.4 {
		t.Fatalf("unexpected parsed env rates: %+v", got)
	}
	if ParseEnvRates("   ") != nil {
		t.Fatal("expected nil for blank input")
	}
}

func TestSyncNowPrimaryFallbackAndEnvPrecedence(t *testing.T) {
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"result":"success","rates":{"USD":1,"CNY":7.19234,"EUR":0.9145,"JPY":153.2,"TWD":32.15,"BOGUS":42,"GBP":-3}}`))
	}))
	defer primary.Close()

	svc := NewService()
	svc.SetSyncEnabled(true)
	svc.SetURLs(primary.URL, "")

	if err := svc.SyncNow(context.Background()); err != nil {
		t.Fatalf("SyncNow failed: %v", err)
	}

	snap := svc.Snapshot("EUR=0.95")
	if !snap.SyncEnabled || snap.UpdatedAt == "" {
		t.Fatalf("expected sync metadata populated, got %+v", snap)
	}
	if snap.Rates["CNY"] != 7.1923 || snap.Sources["CNY"] != "live" {
		t.Fatalf("expected rounded live CNY rate, got rate=%v src=%q", snap.Rates["CNY"], snap.Sources["CNY"])
	}
	if snap.Rates["EUR"] != 0.95 || snap.Sources["EUR"] != "env" {
		t.Fatalf("expected env override on EUR, got rate=%v src=%q", snap.Rates["EUR"], snap.Sources["EUR"])
	}
	if snap.Rates["TWD"] != 32.15 || snap.Sources["TWD"] != "live" {
		t.Fatalf("expected live TWD rate, got %+v", snap)
	}
	if _, exists := snap.Rates["GBP"]; exists {
		t.Fatalf("negative rate should have been rejected: %+v", snap.Rates)
	}
	if _, exists := snap.Rates["BOGUS"]; exists {
		t.Fatalf("unsupported code should have been rejected: %+v", snap.Rates)
	}
}

func TestSyncNowFallsBackWhenPrimaryFails(t *testing.T) {
	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer failing.Close()

	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"base":"USD","rates":{"CNY":7.21,"EUR":0.92,"HKD":7.79}}`))
	}))
	defer fallback.Close()

	svc := NewService()
	svc.SetSyncEnabled(true)
	svc.SetURLs(failing.URL, fallback.URL)

	if err := svc.SyncNow(context.Background()); err != nil {
		t.Fatalf("expected fallback to succeed, got err: %v", err)
	}
	snap := svc.Snapshot("")
	if snap.Rates["CNY"] != 7.21 || snap.Rates["HKD"] != 7.79 || snap.Sources["CNY"] != "live" {
		t.Fatalf("unexpected fallback snapshot: %+v", snap)
	}
}

func TestSyncDisabledReturnsError(t *testing.T) {
	t.Setenv("TOKENPULSE_FX_SYNC", "false")
	svc := NewService()
	if svc.SyncEnabled() {
		t.Fatal("expected sync disabled")
	}
	if err := svc.SyncNow(context.Background()); err == nil {
		t.Fatal("expected error when sync disabled")
	}
}
