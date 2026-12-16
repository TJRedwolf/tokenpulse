package notify

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestWebhookHMACAndPayload(t *testing.T) {
	fixedTime := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	var gotBody []byte
	var gotEvent, gotTS, gotSig string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotEvent = r.Header.Get("X-TokenPulse-Event")
		gotTS = r.Header.Get("X-TokenPulse-Timestamp")
		gotSig = r.Header.Get("X-TokenPulse-Signature")
		gotBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	sender := NewSender(true)
	sender.now = func() time.Time { return fixedTime }

	ch := Channel{
		Type:   protocol.NotifyChannelWebhook,
		URL:    srv.URL + "/hook",
		Secret: "super-secret-key",
	}
	msg := Message{
		Event: "budget.threshold",
		Title: "[TokenPulse] Budget Alert",
		Lines: []string{"Usage reached 82%"},
		Link:  "https://pulse.example.com",
		Payload: map[string]any{
			"budget_name": "Monthly Cost",
			"ratio":       0.82,
		},
	}

	if err := sender.Send(context.Background(), ch, msg); err != nil {
		t.Fatalf("Send failed: %v", err)
	}
	if gotEvent != "budget.threshold" {
		t.Fatalf("X-TokenPulse-Event = %q, want budget.threshold", gotEvent)
	}
	if gotTS != "1797415200" {
		t.Fatalf("X-TokenPulse-Timestamp = %q, want 1797415200", gotTS)
	}
	mac := hmac.New(sha256.New, []byte("super-secret-key"))
	mac.Write([]byte(gotTS + "."))
	mac.Write(gotBody)
	wantSig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if gotSig != wantSig {
		t.Fatalf("signature = %q, want %q", gotSig, wantSig)
	}
	var decoded map[string]any
	if err := json.Unmarshal(gotBody, &decoded); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	for _, forbidden := range []string{"email", "project_hash", "session_hash"} {
		if strings.Contains(string(gotBody), forbidden) {
			t.Fatalf("webhook payload unexpectedly contained %q", forbidden)
		}
	}
}

func TestSSRFBlocksLoopbackAndPrivateIPs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	// Default sender (allowPrivate=false) rejects loopback HTTP and HTTPS.
	strict := NewSender(false)
	if err := strict.Send(context.Background(), Channel{
		Type: protocol.NotifyChannelWebhook,
		URL:  srv.URL,
	}, Message{Event: "test", Title: "Test"}); err == nil || !strings.Contains(err.Error(), ErrBlockedDestination.Error()) {
		t.Fatalf("expected ErrBlockedDestination for loopback, got %v", err)
	}

	// Verify dial control directly against IPv4, IPv6, IPv4-mapped IPv6, metadata, and CGNAT addresses.
	control := safeDialControl(false)
	for _, blocked := range []string{
		"127.0.0.1:443",
		"10.0.0.1:443",
		"172.16.5.4:443",
		"192.168.1.1:443",
		"169.254.169.254:80",
		"100.64.0.1:443",
		"[::1]:443",
		"[::ffff:127.0.0.1]:443",
		"[fe80::1]:443",
		"[fc00::1]:443",
		"0.0.0.0:443",
		"0.1.2.3:443",
		"240.0.0.1:443",
		"[64:ff9b::127.0.0.1]:443",
		"[64:ff9b::169.254.169.254]:443",
		"[100::1]:443",
	} {
		if err := control("tcp4", blocked, nil); !errors.Is(err, ErrBlockedDestination) {
			t.Errorf("expected %s to be blocked, got %v", blocked, err)
		}
	}
	for _, allowed := range []string{"1.1.1.1:443", "8.8.8.8:443", "[2606:4700:4700::1111]:443"} {
		if err := control("tcp4", allowed, nil); err != nil {
			t.Errorf("expected %s to be allowed, got %v", allowed, err)
		}
	}
	if !isBlockedAddr(netip.MustParseAddr("169.254.169.254")) {
		t.Fatal("expected metadata IP to be blocked")
	}

	// allowPrivate=true allows loopback test server.
	permissive := NewSender(true)
	if err := permissive.Send(context.Background(), Channel{
		Type: protocol.NotifyChannelWebhook,
		URL:  srv.URL,
	}, Message{Event: "test", Title: "Test"}); err != nil {
		t.Fatalf("expected allowPrivate=true to succeed, got %v", err)
	}
}

func TestWebhookDoesNotFollowRedirects(t *testing.T) {
	followed := false
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		followed = true
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer redirector.Close()

	sender := NewSender(true)
	err := sender.Send(context.Background(), Channel{
		Type: protocol.NotifyChannelWebhook,
		URL:  redirector.URL,
	}, Message{Event: "test", Title: "Test"})
	if err == nil || !strings.Contains(err.Error(), "redirects are not allowed") {
		t.Fatalf("expected redirect error, got %v", err)
	}
	if followed {
		t.Fatal("redirect target must not be contacted")
	}
}

func TestTelegramPlainTextAndErrorRedaction(t *testing.T) {
	const botToken = "123456:ABC-SECRET-TOKEN"
	var gotPath string
	var gotPayload map[string]any

	sender := NewSender(false)
	sender.client = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			gotPath = r.URL.Path
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &gotPayload)
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"ok":true}`)),
				Header:     make(http.Header),
			}, nil
		}),
	}

	err := sender.Send(context.Background(), Channel{
		Type:   protocol.NotifyChannelTelegram,
		ChatID: "-100999",
		Secret: botToken,
	}, Message{
		Event: "test",
		Title: "TokenPulse Test",
		Lines: []string{"model: claude_3_7*sonnet [ok]"},
	})
	if err != nil {
		t.Fatalf("telegram send failed: %v", err)
	}
	if gotPath != "/bot"+botToken+"/sendMessage" {
		t.Fatalf("unexpected telegram path %q", gotPath)
	}
	if _, hasParseMode := gotPayload["parse_mode"]; hasParseMode {
		t.Fatal("telegram message must not set parse_mode")
	}

	// Transport error must never leak botToken or URL.
	sender.client = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return nil, errors.New("dial tcp: connection refused for " + r.URL.String())
		}),
	}
	err = sender.Send(context.Background(), Channel{
		Type:   protocol.NotifyChannelTelegram,
		ChatID: "-100999",
		Secret: botToken,
	}, Message{Event: "test", Title: "Test"})
	if err == nil {
		t.Fatal("expected error on transport failure")
	}
	if strings.Contains(err.Error(), botToken) || strings.Contains(err.Error(), "api.telegram.org") {
		t.Fatalf("error leaked secret or URL: %q", err.Error())
	}
}

func TestFeishuValidationAndSignature(t *testing.T) {
	// Known vector verification for Feishu custom bot signing.
	const ts = "1700000000"
	const secret = "feishu-secret-key"
	mac := hmac.New(sha256.New, []byte(ts+"\n"+secret))
	wantSign := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	if got := SignFeishu(secret, ts); got != wantSign {
		t.Fatalf("SignFeishu = %q, want %q", got, wantSign)
	}

	// Reject non-Feishu hosts and bad paths.
	sender := NewSender(true)
	for _, badURL := range []string{
		"https://evil.example.com/open-apis/bot/v2/hook/abc",
		"http://open.feishu.cn/open-apis/bot/v2/hook/abc",
		"https://open.feishu.cn/other/path",
		"https://open.feishu.cn/open-apis/bot/v2/hook/",
		"https://open.feishu.cn/open-apis/bot/v2/hook/../../other",
		"https://open.feishu.cn/open-apis/bot/v2/hook/abc/extra",
		"https://open.feishu.cn/open-apis/bot/v2/hook/abc?foo=bar",
		"https://open.feishu.cn/open-apis/bot/v2/hook/abc#frag",
		"https://open.feishu.cn/open-apis/bot/v2/hook/%2e%2e",
	} {
		if err := ValidateChannel(Channel{Type: protocol.NotifyChannelFeishu, URL: badURL}, true); err == nil {
			t.Errorf("expected ValidateChannel to reject %q", badURL)
		}
	}

	// Verify signed post body over mock transport.
	fixedTime := time.Unix(1700000000, 0).UTC()
	var gotBody map[string]any
	sender.now = func() time.Time { return fixedTime }
	sender.client = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &gotBody)
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"code":0,"msg":"success"}`)),
				Header:     make(http.Header),
			}, nil
		}),
	}
	err := sender.Send(context.Background(), Channel{
		Type:   protocol.NotifyChannelFeishu,
		URL:    "https://open.feishu.cn/open-apis/bot/v2/hook/abc12345",
		Secret: secret,
	}, Message{
		Event: "report.daily",
		Title: "Daily Digest",
		Lines: []string{"Tokens: 1.2M"},
	})
	if err != nil {
		t.Fatalf("feishu send failed: %v", err)
	}
	if gotBody["timestamp"] != ts || gotBody["sign"] != wantSign {
		t.Fatalf("unexpected feishu signature fields: ts=%v sign=%v", gotBody["timestamp"], gotBody["sign"])
	}
	if gotBody["msg_type"] != "post" {
		t.Fatalf("unexpected msg_type=%v", gotBody["msg_type"])
	}
}

func TestMaskURL(t *testing.T) {
	tests := []struct {
		raw  string
		want string
	}{
		{"https://open.feishu.cn/open-apis/bot/v2/hook/abcdef1234", "https://open.feishu.cn/…/****1234"},
		{"https://hooks.example.com/v1/notify?token=secret", "https://hooks.example.com/…/****tify"},
		{"https://hooks.example.com/abc", "https://hooks.example.com/…/****"},
		{"https://hooks.example.com", "https://hooks.example.com"},
		{"", ""},
	}
	for _, tc := range tests {
		if got := MaskURL(tc.raw); got != tc.want {
			t.Errorf("MaskURL(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}
