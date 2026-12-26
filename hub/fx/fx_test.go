package fx

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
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

func TestSyncNowSingleflightAndCooldown(t *testing.T) {
	var hits atomic.Int32
	entered := make(chan struct{}, 1)
	release := make(chan struct{})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			entered <- struct{}{}
			<-release
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"rates":{"CNY":7.25,"EUR":0.92}}`))
	}))
	defer srv.Close()

	svc := NewService()
	svc.SetSyncEnabled(true)
	svc.SetURLs(srv.URL, "")

	const callers = 5
	errs := make([]error, callers)
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			errs[idx] = svc.SyncNow(context.Background())
		}(i)
	}

	<-entered
	time.Sleep(25 * time.Millisecond)
	close(release)
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("caller %d SyncNow failed: %v", i, err)
		}
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("expected concurrent SyncNow calls to coalesce into 1 upstream request, got %d", got)
	}

	// Subsequent call within default cooldown must reuse cached rates without hitting upstream.
	if err := svc.SyncNow(context.Background()); err != nil {
		t.Fatalf("cooldown SyncNow failed: %v", err)
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("expected cooldown to suppress upstream call, got %d hits", got)
	}

	// Disabling cooldown allows an immediate refresh.
	svc.SetSyncCooldown(0)
	if err := svc.SyncNow(context.Background()); err != nil {
		t.Fatalf("post-cooldown SyncNow failed: %v", err)
	}
	if got := hits.Load(); got != 2 {
		t.Fatalf("expected 2 upstream requests after cooldown reset, got %d", got)
	}
}

func TestCheckRedirectPolicy(t *testing.T) {
	// Exceeding max 3 redirects is blocked.
	loopSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/loop", http.StatusFound)
	}))
	defer loopSrv.Close()

	svc := NewService()
	svc.SetSyncEnabled(true)
	svc.SetURLs(loopSrv.URL, "")
	if err := svc.SyncNow(context.Background()); err == nil || !strings.Contains(err.Error(), "stopped after 3 redirects") {
		t.Fatalf("expected redirect limit error, got %v", err)
	}

	// Non-HTTP(S) scheme and HTTPS->HTTP downgrade are blocked.
	httpsReq := &http.Request{URL: &url.URL{Scheme: "https", Host: "api.example.com", Path: "/v1"}}
	httpReq := &http.Request{URL: &url.URL{Scheme: "http", Host: "api.example.com", Path: "/v1"}}
	ftpReq := &http.Request{URL: &url.URL{Scheme: "ftp", Host: "api.example.com", Path: "/v1"}}

	if err := checkRedirect(ftpReq, []*http.Request{httpsReq}); err == nil {
		t.Fatal("expected non-HTTP(S) redirect to be blocked")
	}
	if err := checkRedirect(httpReq, []*http.Request{httpsReq}); err == nil {
		t.Fatal("expected HTTPS->HTTP downgrade redirect to be blocked")
	}
}
