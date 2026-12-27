package notify

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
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

	sender := NewSender(true)
	sender.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		gotEvent = r.Header.Get("X-TokenPulse-Event")
		gotTS = r.Header.Get("X-TokenPulse-Timestamp")
		gotSig = r.Header.Get("X-TokenPulse-Signature")
		gotBody, _ = io.ReadAll(r.Body)
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
	})}
	sender.now = func() time.Time { return fixedTime }

	ch := Channel{
		Type:   protocol.NotifyChannelWebhook,
		URL:    "https://example.invalid/hook",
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
	// Default sender (allowPrivate=false) rejects loopback HTTP and HTTPS.
	strict := NewSender(false)
	if err := strict.Send(context.Background(), Channel{
		Type: protocol.NotifyChannelWebhook,
		URL:  "http://127.0.0.1",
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

	// allowPrivate=true permits the request through the in-memory transport.
	permissive := NewSender(true)
	permissive.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
	})}
	if err := permissive.Send(context.Background(), Channel{
		Type: protocol.NotifyChannelWebhook,
		URL:  "https://example.invalid",
	}, Message{Event: "test", Title: "Test"}); err != nil {
		t.Fatalf("expected allowPrivate=true to succeed, got %v", err)
	}
}

func TestWebhookDoesNotFollowRedirects(t *testing.T) {
	sender := NewSender(true)
	sender.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusFound, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
	})}
	err := sender.Send(context.Background(), Channel{
		Type: protocol.NotifyChannelWebhook,
		URL:  "https://example.invalid/redirect",
	}, Message{Event: "test", Title: "Test"})
	if err == nil || !strings.Contains(err.Error(), "redirects are not allowed") {
		t.Fatalf("expected redirect error, got %v", err)
	}
}

func TestTelegramHTMLFormattingAndErrorMapping(t *testing.T) {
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

	pct := 125.0
	err := sender.Send(context.Background(), Channel{
		Type:   protocol.NotifyChannelTelegram,
		ChatID: "-100999",
		Secret: botToken,
	}, Message{
		Event:       "budget.threshold",
		Locale:      "en",
		Severity:    "critical",
		Title:       "[TokenPulse] Fallback",
		CardTitle:   "Budget <script>&\"cap\"",
		Subtitle:    "Personal · 2026-12-16 (UTC)",
		ProgressPct: &pct,
		ProgressSub: "100% threshold reached",
		Fields: []MessageField{
			{Label: "Current Usage", Value: "$1.25 / $1.00", Code: true, Short: true},
		},
		Sections: []MessageSection{
			{
				Title: "Top Models",
				Items: []MessageSectionItem{{Name: "claude_3_7*<sonnet>", Value: "120.0K"}},
			},
		},
		Link: "https://pulse.example.com",
	})
	if err != nil {
		t.Fatalf("telegram send failed: %v", err)
	}
	if gotPath != "/bot"+botToken+"/sendMessage" {
		t.Fatalf("unexpected telegram path %q", gotPath)
	}
	if gotPayload["parse_mode"] != "HTML" {
		t.Fatalf("expected parse_mode=HTML, got %v", gotPayload["parse_mode"])
	}
	text, _ := gotPayload["text"].(string)
	for _, want := range []string{
		"🔴 <b>Budget &lt;script&gt;&amp;&#34;cap&#34;</b>",
		"<code>██████████</code> <b>125.0%</b>",
		"• Current Usage: <code>$1.25 / $1.00</code>",
		"1. <code>claude_3_7*&lt;sonnet&gt;</code> — <code>120.0K</code>",
		`<a href="https://pulse.example.com">Open TokenPulse Dashboard →</a>`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("telegram HTML missing %q in:\n%s", want, text)
		}
	}
	if strings.Contains(text, "<script>") {
		t.Fatalf("telegram HTML did not escape script tag: %s", text)
	}

	// Known official Telegram API errors map to actionable static hints; unknown text is never echoed.
	for _, tc := range []struct {
		status  int
		body    string
		wantSub string
		forbid  string
	}{
		{http.StatusBadRequest, `{"ok":false,"error_code":400,"description":"Bad Request: chat not found"}`, "send /start first", ""},
		{http.StatusBadRequest, `{"ok":false,"error_code":400,"description":"Bad Request: bots can't send messages to bots"}`, "belongs to a bot", ""},
		{http.StatusForbidden, `{"ok":false,"error_code":403,"description":"Forbidden: bot was blocked by the user"}`, "blocked by the user", ""},
		{http.StatusUnauthorized, `{"ok":false,"error_code":401,"description":"Unauthorized"}`, "invalid bot token", ""},
		{http.StatusBadRequest, `{"ok":false,"error_code":400,"description":"Bad Request: SECRET_INTERNAL_DETAIL"}`, "telegram returned HTTP 400", "SECRET_INTERNAL_DETAIL"},
	} {
		sender.client = &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: tc.status,
					Body:       io.NopCloser(strings.NewReader(tc.body)),
					Header:     make(http.Header),
				}, nil
			}),
		}
		err := sender.Send(context.Background(), Channel{
			Type:   protocol.NotifyChannelTelegram,
			ChatID: "-100999",
			Secret: botToken,
		}, Message{Event: "test", Title: "Test"})
		if err == nil || !strings.Contains(err.Error(), tc.wantSub) {
			t.Fatalf("status=%d body=%s -> err=%v, want substring %q", tc.status, tc.body, err, tc.wantSub)
		}
		if tc.forbid != "" && strings.Contains(err.Error(), tc.forbid) {
			t.Fatalf("error echoed raw response detail %q: %v", tc.forbid, err)
		}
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

	// Verify signed interactive card body over mock transport.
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
		Event:     "report.daily",
		Locale:    "zh",
		Severity:  "info",
		Title:     "[TokenPulse] Daily Digest",
		CardTitle: "每日用量简报 · 2026-12-15",
		Subtitle:  "个人 · Asia/Shanghai",
		Fields: []MessageField{
			{Label: "Token 总量", Value: "1.20M", Code: true, Short: true},
		},
		Sections: []MessageSection{
			{
				Title: "常用模型",
				Items: []MessageSectionItem{{Name: "claude_[3]*sonnet", Value: "1.20M"}},
			},
		},
		Link: "https://pulse.example.com",
	})
	if err != nil {
		t.Fatalf("feishu send failed: %v", err)
	}
	if gotBody["timestamp"] != ts || gotBody["sign"] != wantSign {
		t.Fatalf("unexpected feishu signature fields: ts=%v sign=%v", gotBody["timestamp"], gotBody["sign"])
	}
	if gotBody["msg_type"] != "interactive" {
		t.Fatalf("unexpected msg_type=%v, want interactive", gotBody["msg_type"])
	}
	cardJSON, _ := json.Marshal(gotBody["card"])
	cardStr := string(cardJSON)
	for _, want := range []string{
		`"template":"blue"`,
		`"content":"每日用量简报 · 2026-12-15"`,
		`claude\\_\\[3\\]\\*sonnet`,
		`"tag":"button"`,
		`"url":"https://pulse.example.com"`,
	} {
		if !strings.Contains(cardStr, want) {
			t.Fatalf("feishu card missing %q in:\n%s", want, cardStr)
		}
	}
}

func TestMaskURL(t *testing.T) {
	tests := []struct {
		raw  string
		want string
	}{
		{"https://open.feishu.cn/open-apis/bot/v2/hook/abcdef1234", "https://open.feishu.cn/…/****1234"},
		{"https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=abcdefgh1234", "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=****1234"},
		{"https://oapi.dingtalk.com/robot/send?access_token=0123456789abcdef9876", "https://oapi.dingtalk.com/robot/send?access_token=****9876"},
		{"https://discord.com/api/webhooks/123456789012345678/abcdefghijklmnopqrstuvwxyz9999", "https://discord.com/…/****9999"},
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

func TestWeComValidationAndDelivery(t *testing.T) {
	const validURL = "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=693a91f6-7xxx-4bc4-97a0-0ec2sifa5aaa"
	for _, bad := range []Channel{
		{Type: protocol.NotifyChannelWeCom, URL: "http://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=12345678"},
		{Type: protocol.NotifyChannelWeCom, URL: "https://evil.example.com/cgi-bin/webhook/send?key=12345678"},
		{Type: protocol.NotifyChannelWeCom, URL: "https://qyapi.weixin.qq.com:8443/cgi-bin/webhook/send?key=12345678"},
		{Type: protocol.NotifyChannelWeCom, URL: "https://qyapi.weixin.qq.com/other/path?key=12345678"},
		{Type: protocol.NotifyChannelWeCom, URL: "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=short"},
		{Type: protocol.NotifyChannelWeCom, URL: "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=12345678&extra=1"},
		{Type: protocol.NotifyChannelWeCom, URL: "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=12345678#frag"},
		{Type: protocol.NotifyChannelWeCom, URL: validURL, Secret: "not-allowed"},
	} {
		if err := ValidateChannel(bad, true); err == nil {
			t.Errorf("expected ValidateChannel to reject WeCom channel %+v", bad)
		}
	}

	var gotBody map[string]any
	sender := NewSender(false)
	sender.client = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &gotBody)
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"errcode":0,"errmsg":"ok"}`)),
				Header:     make(http.Header),
			}, nil
		}),
	}
	pct := 92.5
	err := sender.Send(context.Background(), Channel{
		Type: protocol.NotifyChannelWeCom,
		URL:  validURL,
	}, Message{
		Event:       "device.offline",
		Locale:      "zh",
		Severity:    "critical",
		CardTitle:   "设备离线告警：<macbook>",
		Subtitle:    "个人 · Asia/Shanghai",
		ProgressPct: &pct,
		Fields:      []MessageField{{Label: "设备", Value: "macbook", Code: true}},
		Sections:    []MessageSection{{Title: "异常项", Items: []MessageSectionItem{{Name: "claude-code", Value: "read_error"}}}},
		Note:        "请检查设备连接",
		Link:        "https://pulse.example.com",
	})
	if err != nil {
		t.Fatalf("WeCom send failed: %v", err)
	}
	if gotBody["msgtype"] != "markdown" {
		t.Fatalf("expected msgtype=markdown, got %v", gotBody["msgtype"])
	}
	md, _ := gotBody["markdown"].(map[string]any)
	content, _ := md["content"].(string)
	for _, want := range []string{
		`<font color="warning">设备离线告警：&lt;macbook&gt;</font>`,
		`<font color="comment">个人 · Asia/Shanghai</font>`,
		`92.5%`,
		`**设备**：` + "`macbook`",
		`[打开 TokenPulse 看板](https://pulse.example.com)`,
	} {
		if !strings.Contains(content, want) {
			t.Fatalf("WeCom markdown missing %q in:\n%s", want, content)
		}
	}

	// Non-zero errcode must return error without leaking key/URL.
	sender.client = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"errcode":93000,"errmsg":"invalid webhook"}`)),
				Header:     make(http.Header),
			}, nil
		}),
	}
	if err := sender.Send(context.Background(), Channel{Type: protocol.NotifyChannelWeCom, URL: validURL}, Message{Event: "test", Title: "Test"}); err == nil || !strings.Contains(err.Error(), "errcode 93000") || strings.Contains(err.Error(), "693a91f6") {
		t.Fatalf("unexpected WeCom errcode error: %v", err)
	}
}

func TestDingTalkValidationSigningAndDelivery(t *testing.T) {
	const validURL = "https://oapi.dingtalk.com/robot/send?access_token=abcdef0123456789abcdef0123456789"
	const secret = "SEC1234567890abcdef"
	const tsMs = "1700000000000"

	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(tsMs + "\n" + secret))
	wantSign := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	if got := SignDingTalk(secret, tsMs); got != wantSign {
		t.Fatalf("SignDingTalk = %q, want %q", got, wantSign)
	}

	for _, bad := range []Channel{
		{Type: protocol.NotifyChannelDingTalk, URL: "http://oapi.dingtalk.com/robot/send?access_token=abcdef0123456789"},
		{Type: protocol.NotifyChannelDingTalk, URL: "https://evil.example.com/robot/send?access_token=abcdef0123456789"},
		{Type: protocol.NotifyChannelDingTalk, URL: "https://oapi.dingtalk.com/other?access_token=abcdef0123456789"},
		{Type: protocol.NotifyChannelDingTalk, URL: "https://oapi.dingtalk.com/robot/send?access_token=tooshort"},
		{Type: protocol.NotifyChannelDingTalk, URL: "https://oapi.dingtalk.com/robot/send?access_token=abcdef0123456789&foo=1"},
		{Type: protocol.NotifyChannelDingTalk, URL: "https://oapi.dingtalk.com/robot/send?access_token=abcdef0123456789#frag"},
	} {
		if err := ValidateChannel(bad, true); err == nil {
			t.Errorf("expected ValidateChannel to reject DingTalk channel %+v", bad)
		}
	}

	if err := ValidateChannel(Channel{
		Type: protocol.NotifyChannelDingTalk,
		URL:  validURL + "#",
	}, true); err == nil {
		t.Fatal("accepted DingTalk webhook with an empty fragment")
	}

	fixedTime := time.UnixMilli(1700000000000).UTC()
	var gotReqURL *url.URL
	var gotBody map[string]any
	sender := NewSender(false)
	sender.now = func() time.Time { return fixedTime }
	sender.client = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			gotReqURL = r.URL
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &gotBody)
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"errcode":0,"errmsg":"ok"}`)),
				Header:     make(http.Header),
			}, nil
		}),
	}
	err := sender.Send(context.Background(), Channel{
		Type:   protocol.NotifyChannelDingTalk,
		URL:    validURL,
		Secret: secret,
	}, Message{
		Event:     "report.monthly",
		Locale:    "en",
		Severity:  "info",
		CardTitle: "Monthly Report · 2026-11",
		Subtitle:  "Personal · UTC",
		Fields:    []MessageField{{Label: "Total Tokens", Value: "2.50M", Code: true}},
		Link:      "https://pulse.example.com",
	})
	if err != nil {
		t.Fatalf("DingTalk send failed: %v", err)
	}
	if gotReqURL.Query().Get("timestamp") != tsMs || gotReqURL.Query().Get("sign") != wantSign {
		t.Fatalf("unexpected DingTalk signed query: %s", gotReqURL.RawQuery)
	}
	if gotBody["msgtype"] != "markdown" {
		t.Fatalf("expected msgtype=markdown, got %v", gotBody["msgtype"])
	}
	md, _ := gotBody["markdown"].(map[string]any)
	text, _ := md["text"].(string)
	if md["title"] != "Monthly Report · 2026-11" || !strings.Contains(text, "📊") || !strings.Contains(text, "**Total Tokens**: `2.50M`") {
		t.Fatalf("unexpected DingTalk markdown payload: %+v", md)
	}

	// Error response must fail and never leak secret or access_token.
	sender.client = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"errcode":310000,"errmsg":"sign not match"}`)),
				Header:     make(http.Header),
			}, nil
		}),
	}
	if err := sender.Send(context.Background(), Channel{Type: protocol.NotifyChannelDingTalk, URL: validURL, Secret: secret}, Message{Event: "test", Title: "Test"}); err == nil || !strings.Contains(err.Error(), "errcode 310000") || strings.Contains(err.Error(), secret) {
		t.Fatalf("unexpected DingTalk errcode error: %v", err)
	}
}

func TestDiscordValidationAndEmbedDelivery(t *testing.T) {
	const validURL = "https://discord.com/api/webhooks/123456789012345678/abcdefghijklmnopqrstuvwxyz0123456789"
	const legacyURL = "https://discordapp.com/api/webhooks/123456789012345678/abcdefghijklmnopqrstuvwxyz0123456789"

	if err := ValidateChannel(Channel{Type: protocol.NotifyChannelDiscord, URL: legacyURL}, false); err != nil {
		t.Fatalf("expected discordapp.com webhook to be accepted: %v", err)
	}
	for _, bad := range []Channel{
		{Type: protocol.NotifyChannelDiscord, URL: "http://discord.com/api/webhooks/123456789012345678/abcdefghijklmnopqrstuvwxyz0123456789"},
		{Type: protocol.NotifyChannelDiscord, URL: "https://evil.example.com/api/webhooks/123456789012345678/abcdefghijklmnopqrstuvwxyz0123456789"},
		{Type: protocol.NotifyChannelDiscord, URL: "https://discord.com/api/webhooks/shortid/abcdefghijklmnopqrstuvwxyz0123456789"},
		{Type: protocol.NotifyChannelDiscord, URL: "https://discord.com/api/webhooks/123456789012345678/tooshort"},
		{Type: protocol.NotifyChannelDiscord, URL: validURL + "?wait=true"},
		{Type: protocol.NotifyChannelDiscord, URL: validURL + "#frag"},
		{Type: protocol.NotifyChannelDiscord, URL: validURL + "/extra"},
		{Type: protocol.NotifyChannelDiscord, URL: validURL, Secret: "nope"},
	} {
		if err := ValidateChannel(bad, true); err == nil {
			t.Errorf("expected ValidateChannel to reject Discord channel %+v", bad)
		}
	}

	var gotBody map[string]any
	sender := NewSender(false)
	sender.now = func() time.Time { return time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC) }
	sender.client = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &gotBody)
			return &http.Response{
				StatusCode: http.StatusNoContent,
				Body:       io.NopCloser(strings.NewReader("")),
				Header:     make(http.Header),
			}, nil
		}),
	}
	err := sender.Send(context.Background(), Channel{
		Type: protocol.NotifyChannelDiscord,
		URL:  validURL,
	}, Message{
		Event:     "device.recovered",
		Locale:    "en",
		Severity:  "ok",
		CardTitle: "Device Back Online: macbook-pro",
		Subtitle:  "Personal · UTC",
		Fields:    []MessageField{{Label: "Offline Duration", Value: "18m", Code: true, Short: true}},
		Sections:  []MessageSection{{Title: "Top Tools", Items: []MessageSectionItem{{Name: "claude-code", Value: "100K"}}}},
		Note:      "TokenPulse Device Monitor",
		Link:      "https://pulse.example.com",
	})
	if err != nil {
		t.Fatalf("Discord send failed (204): %v", err)
	}
	embeds, _ := gotBody["embeds"].([]any)
	if len(embeds) != 1 {
		t.Fatalf("expected 1 Discord embed, got %+v", gotBody)
	}
	embed, _ := embeds[0].(map[string]any)
	if embed["title"] != "Device Back Online: macbook-pro" || embed["color"] != float64(0x10B981) || embed["url"] != "https://pulse.example.com" {
		t.Fatalf("unexpected Discord embed metadata: %+v", embed)
	}
	fields, _ := embed["fields"].([]any)
	if len(fields) != 2 {
		t.Fatalf("expected 2 embed fields (metric + section), got %+v", fields)
	}

	// Verify event icon & Feishu header mapping for monthly report & device events.
	if got := telegramIcon(Message{Event: "report.monthly"}); got != "📊" {
		t.Fatalf("telegramIcon(report.monthly)=%q, want 📊", got)
	}
	if got := feishuHeaderTemplate(Message{Event: "device.offline"}); got != "red" {
		t.Fatalf("feishuHeaderTemplate(device.offline)=%q, want red", got)
	}
	if got := feishuHeaderTemplate(Message{Event: "device.health_error"}); got != "orange" {
		t.Fatalf("feishuHeaderTemplate(device.health_error)=%q, want orange", got)
	}
	if got := feishuHeaderTemplate(Message{Event: "device.recovered"}); got != "green" {
		t.Fatalf("feishuHeaderTemplate(device.recovered)=%q, want green", got)
	}
}

func TestSanitizeDashboardLinkAndTelegramOmission(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"", ""},
		{"http://localhost:8090", ""},
		{"https://localhost", ""},
		{"http://app.localhost:8090", ""},
		{"http://127.0.0.1:8090", ""},
		{"http://[::1]:8090", ""},
		{"http://0.0.0.0:8090", ""},
		{"http://tokenpulse-hub:8090", ""},
		{"ftp://pulse.example.com", ""},
		{"https://user:pass@pulse.example.com", ""},
		{"https://pulse.example.com/", "https://pulse.example.com"},
		{"http://192.168.1.10:8090/", "http://192.168.1.10:8090"},
		{"http://100.64.1.2:8090", "http://100.64.1.2:8090"},
		{"https://127.1", ""},
		{"https://0x7f.1", ""},
		{"https://2130706433", ""},
		{"https://0177.0.0.1", ""},
		{"https://example.com/path/?query=tail/", "https://example.com/path?query=tail/"},
		{"https://example.com/path/#fragment/", "https://example.com/path#fragment/"},
	}
	for _, tc := range cases {
		if got := SanitizeDashboardLink(tc.raw); got != tc.want {
			t.Errorf("SanitizeDashboardLink(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}

	omitted := renderTelegramHTML(Message{
		Event:     "test",
		Locale:    "zh",
		CardTitle: "测试",
		Link:      "http://localhost:8090",
	})
	if strings.Contains(omitted, "打开 TokenPulse 看板") || strings.Contains(omitted, "<a href=") {
		t.Fatalf("expected localhost dashboard link to be omitted in Telegram HTML, got: %s", omitted)
	}

	included := renderTelegramHTML(Message{
		Event:     "test",
		Locale:    "zh",
		CardTitle: "测试",
		Link:      "https://pulse.example.com/",
	})
	if !strings.Contains(included, `<a href="https://pulse.example.com">打开 TokenPulse 看板 →</a>`) {
		t.Fatalf("expected valid dashboard link in Telegram HTML, got: %s", included)
	}
}

func TestSanitizeErrorRedactsDNSResolverAndNetDetails(t *testing.T) {
	dnsErr := &url.Error{
		Op:  "Post",
		URL: "https://internal-db.corp.local/hook",
		Err: &net.OpError{
			Op:  "dial",
			Net: "tcp",
			Err: &net.DNSError{
				Err:    "no such host",
				Name:   "internal-db.corp.local",
				Server: "10.96.0.10:53",
			},
		},
	}
	gotDNS := SanitizeError(dnsErr)
	if gotDNS != "target host lookup failed" {
		t.Fatalf("SanitizeError(dnsErr) = %q, want %q", gotDNS, "target host lookup failed")
	}
	for _, leaked := range []string{"10.96.0.10", "internal-db.corp.local", "53"} {
		if strings.Contains(gotDNS, leaked) {
			t.Fatalf("SanitizeError leaked %q in %q", leaked, gotDNS)
		}
	}

	opErr := &url.Error{
		Op:  "Post",
		URL: "https://10.0.0.5/hook",
		Err: &net.OpError{
			Op:   "dial",
			Net:  "tcp",
			Addr: &net.TCPAddr{IP: net.ParseIP("10.0.0.5"), Port: 443},
			Err:  syscall.ECONNREFUSED,
		},
	}
	if got := SanitizeError(opErr); got != "connection failed" || strings.Contains(got, "10.0.0.5") {
		t.Fatalf("SanitizeError(opErr) = %q, want %q", got, "connection failed")
	}

	tlsErr := &url.Error{
		Op:  "Post",
		URL: "https://selfsigned.internal/hook",
		Err: x509.UnknownAuthorityError{},
	}
	if got := SanitizeError(tlsErr); got != "tls handshake failed" {
		t.Fatalf("SanitizeError(tlsErr) = %q, want %q", got, "tls handshake failed")
	}

	tlsRecordErr := &url.Error{
		Op:  "Post",
		URL: "https://plain.internal/hook",
		Err: tls.RecordHeaderError{Msg: "first record does not look like a TLS handshake"},
	}
	if got := SanitizeError(tlsRecordErr); got != "tls handshake failed" {
		t.Fatalf("SanitizeError(tlsRecordErr) = %q, want %q", got, "tls handshake failed")
	}

	blockedErr := &url.Error{
		Op:  "Post",
		URL: "https://metadata.internal/hook",
		Err: &net.OpError{Op: "dial", Net: "tcp", Err: ErrBlockedDestination},
	}
	if got := SanitizeError(blockedErr); got != ErrBlockedDestination.Error() {
		t.Fatalf("SanitizeError(blockedErr) = %q, want %q", got, ErrBlockedDestination.Error())
	}

	timeoutErr := &url.Error{
		Op:  "Post",
		URL: "https://slow.example.com/hook",
		Err: context.DeadlineExceeded,
	}
	if got := SanitizeError(timeoutErr); got != "request timed out" {
		t.Fatalf("SanitizeError(timeoutErr) = %q, want %q", got, "request timed out")
	}

	if !IsTransportError(dnsErr) || !IsTransportError(opErr) || !IsTransportError(tlsErr) || !IsTransportError(timeoutErr) || !IsTransportError(blockedErr) {
		t.Fatal("expected IsTransportError=true for transport/DNS/TLS/timeout/blocked errors")
	}
	if IsTransportError(errors.New("webhook returned HTTP 400")) {
		t.Fatal("expected IsTransportError=false for HTTP 400 error")
	}
}

func TestSSRFBlocksRFC6890PrefixesAndZones(t *testing.T) {
	blockedAddrs := []string{
		"fec0::1",                              // site-local IPv6 (fec0::/10)
		"::1.2.3.4",                            // IPv4-compatible IPv6 (::/96)
		"::ffff:0:1.2.3.4",                     // IPv4-translated IPv6 (::ffff:0:0:0/96)
		"2002:c000:0201::1",                    // 6to4 (2002::/16)
		"192.88.99.1",                          // 6to4 relay anycast (192.88.99.0/24)
		"2001:0:4136:e378:8000:63bf:3fff:fdd2", // Teredo (2001::/23)
		"2001:1ff::1",                          // IETF protocol assignments upper bound (2001::/23)
		"2606:4700:4700::1111%eth0",            // zoned IPv6
		"fe80::1%eth0",                         // zoned link-local IPv6
	}
	for _, raw := range blockedAddrs {
		addr := netip.MustParseAddr(raw)
		if !isBlockedAddr(addr) {
			t.Errorf("expected isBlockedAddr(%q) = true", raw)
		}
	}

	for _, raw := range []string{"1.1.1.1", "2606:4700:4700::1111", "2001:4860:4860::8888"} {
		addr := netip.MustParseAddr(raw)
		if isBlockedAddr(addr) {
			t.Errorf("expected isBlockedAddr(%q) = false", raw)
		}
	}
}

func TestNotificationRenderingBoundaries(t *testing.T) {
	msg := Message{
		CardTitle: `<A&B> "标题"`,
		Fields:    []MessageField{{Label: "[x]*", Value: "</code>&`", Code: true}},
		Link:      "https://example.com/view?a=1&b=(x)",
	}
	html := renderTelegramHTML(msg)
	for _, want := range []string{
		"<b>&lt;A&amp;B&gt; &#34;标题&#34;</b>",
		"[x]*：<code>&lt;/code&gt;&amp;`</code>",
		`href="https://example.com/view?a=1&amp;b=(x)"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("missing Telegram fragment %q", want)
		}
	}
	msg.CardTitle = "标题\r\n# [x]*"
	for _, render := range []func(Message) string{renderDingTalkMarkdown, renderWeComMarkdown} {
		md := render(msg)
		for _, want := range []string{"标题\r\n# \\[x\\]\\*", `**\[x\]\***`, "(https://example.com/view?a=1&b=%28x%29)"} {
			if !strings.Contains(md, want) {
				t.Errorf("missing Markdown fragment %q", want)
			}
		}
	}
}

func TestTelegramLongHTML(t *testing.T) {
	msg := Message{
		Event: "test", Title: "中文",
		Fields: []MessageField{{Label: "值", Value: strings.Repeat("中&🚀", 2000), Code: true}},
		Note:   "end", Link: "https://example.com",
	}
	// The prefix takes 10 UTF-16 units. Each repeated group takes four.
	want := "✅ <b>中文</b>\n\n• 值：<code>" + strings.Repeat("中&amp;🚀", 1021) + "中…</code>"
	if got := renderTelegramHTML(msg); got != want {
		t.Errorf("unexpected Telegram truncation, got %d bytes, want %d", len(got), len(want))
	}

	// Escaped entities count as one visible character, including at the limit.
	msg = Message{Event: "test", Title: strings.Repeat("&", 4094)}
	if got := renderTelegramHTML(msg); got != "✅ <b>"+strings.Repeat("&amp;", 4094)+"</b>" {
		t.Error("truncated an exact-limit title")
	}
	msg.Title += "中"
	if got := renderTelegramHTML(msg); got != "✅ <b>"+strings.Repeat("&amp;", 4093)+"…</b>" {
		t.Error("failed to truncate at an entity boundary")
	}
}

func TestTelegramAcceptsLargeSuccessResponse(t *testing.T) {
	responseBody := `{"ok":true,"result":{"text":"` + strings.Repeat("x", 5000) + `"}}`
	if len(responseBody) <= maxResponseReadBytes {
		t.Fatal("test response must exceed the default response limit")
	}

	sender := NewSender(false)
	sender.telegramBaseURL = "https://example.invalid"
	sender.client = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(responseBody)),
				Header:     make(http.Header),
			}, nil
		}),
	}
	if err := sender.Send(context.Background(), Channel{
		Type:   protocol.NotifyChannelTelegram,
		ChatID: "example-chat",
		Secret: strings.Repeat("a", 16),
	}, Message{
		Event: "test", Title: strings.Repeat("中", 2048),
	}); err != nil {
		t.Fatalf("Telegram accepted response was rejected: %v", err)
	}
}

func TestFeishuRequiresSuccessfulBusinessStatus(t *testing.T) {
	for _, tc := range []struct {
		name    string
		body    string
		wantErr bool
	}{
		{name: "code", body: `{"code":0}`},
		{name: "status code", body: `{"StatusCode":0}`},
		{name: "both zero", body: `{"code":0,"StatusCode":0}`},
		{name: "code rejected", body: `{"code":1}`, wantErr: true},
		{name: "status code rejected", body: `{"StatusCode":1}`, wantErr: true},
		{name: "mixed rejected", body: `{"code":0,"StatusCode":1}`, wantErr: true},
		{name: "missing", body: `{}`, wantErr: true},
		{name: "null", body: `null`, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sender := NewSender(true)
			sender.client = &http.Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(strings.NewReader(tc.body)),
						Header:     make(http.Header),
					}, nil
				}),
			}
			err := sender.sendFeishu(context.Background(), Channel{URL: "https://example.invalid"}, Message{Title: "test"})
			if (err != nil) != tc.wantErr {
				t.Fatalf("body %s returned err=%v, wantErr=%v", tc.body, err, tc.wantErr)
			}
		})
	}
}

func TestEscapeFeishuMDPreservesLineBreaks(t *testing.T) {
	raw := "first\r\nsecond\rthird\nfourth"
	if got := escapeFeishuMD(raw); got != raw {
		t.Fatalf("escapeFeishuMD changed line breaks: got %q, want %q", got, raw)
	}
}

func TestRenderProgressBarClampsLargeFiniteValues(t *testing.T) {
	if got := renderProgressBar(math.MaxFloat64); got != strings.Repeat("█", 10) {
		t.Fatalf("renderProgressBar(MaxFloat64) = %q, want a full bar", got)
	}
}

func TestNotificationURLBoundaries(t *testing.T) {
	for _, raw := range []string{
		"https://example.com:", "https://example.com:0", "https://example.com:65536",
		"https://[example.com]/", "https://[2001:db8::1]:65536/",
		"ftp://example.invalid/", "\nhttps://example.com/", "https://example.com/\u0085x",
		"https://example.com/" + strings.Repeat("x", maxURLLen),
	} {
		ch := Channel{Type: protocol.NotifyChannelWebhook, URL: raw}
		if ValidateChannel(ch, true) == nil || SanitizeDashboardLink(raw) != "" {
			t.Errorf("accepted malformed URL %q", raw)
		}
	}
	for _, raw := range []string{"https://example.com:65535", "https://[2001:db8::1]:443"} {
		ch := Channel{Type: protocol.NotifyChannelWebhook, URL: raw}
		if ValidateChannel(ch, true) != nil || SanitizeDashboardLink(raw) != raw {
			t.Errorf("rejected valid URL %q", raw)
		}
	}
	ch := Channel{Type: protocol.NotifyChannelWebhook, URL: "https://[2001:db8::1]:443"}
	if !errors.Is(ValidateChannel(ch, false), ErrBlockedDestination) {
		t.Error("default policy must still block the IPv6 documentation range")
	}
	if SanitizeDashboardLink("https://[2001:db8::1%25zone]/") != "" {
		t.Error("accepted a scoped IPv6 dashboard link")
	}
}

func TestSignWebhookRawBytes(t *testing.T) {
	for _, body := range [][]byte{nil, []byte("中.\x00\r\n")} {
		mac := hmac.New(sha256.New, nil)
		mac.Write(append([]byte("123."), body...))
		if SignWebhook("", "123", body) != "sha256="+hex.EncodeToString(mac.Sum(nil)) {
			t.Error("webhook signature did not cover the exact body")
		}
	}
}

func TestTelegramShortMessageAndValidHost(t *testing.T) {
	msg := Message{
		Event: "test", Title: "用量报告 🚀",
		Lines: []string{"同步完成 🎉"}, Link: "https://example.com",
	}
	want := "✅ <b>用量报告 🚀</b>\n\n同步完成 🎉\n\n" +
		`<a href="https://example.com">打开 TokenPulse 看板 →</a>`
	if got := renderTelegramHTML(msg); got != want {
		t.Errorf("short Telegram message = %q, want %q", got, want)
	}

	u := &url.URL{Scheme: "https", Host: net.JoinHostPort("2001:db8::1", "8443")}
	if !validURLHost(u) {
		t.Error("rejected a bracketed IPv6 address with a valid port")
	}
}
