package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

const (
	maxResponseReadBytes = 4 << 10 // 4 KiB
	maxSanitizedErrRunes = 200
	maxURLLen            = 512
	maxChatIDLen         = 64
	maxSecretLen         = 256
)

var (
	// ErrBlockedDestination indicates that a notification target was rejected by SSRF protections.
	ErrBlockedDestination = errors.New("target destination is not allowed")

	thisNetPrefix        = netip.MustParsePrefix("0.0.0.0/8")
	cgnatPrefix          = netip.MustParsePrefix("100.64.0.0/10")
	ietfProtoPrefix      = netip.MustParsePrefix("192.0.0.0/24")
	docIPv4Prefix1       = netip.MustParsePrefix("192.0.2.0/24")
	benchmarkPrefix      = netip.MustParsePrefix("198.18.0.0/15")
	docIPv4Prefix2       = netip.MustParsePrefix("198.51.100.0/24")
	docIPv4Prefix3       = netip.MustParsePrefix("203.0.113.0/24")
	reservedIPv4Prefix   = netip.MustParsePrefix("240.0.0.0/4")
	nat64WellKnownPrefix = netip.MustParsePrefix("64:ff9b::/96")
	nat64LocalPrefix     = netip.MustParsePrefix("64:ff9b:1::/48")
	discardIPv6Prefix    = netip.MustParsePrefix("100::/64")
	docIPv6Prefix        = netip.MustParsePrefix("2001:db8::/32")
	urlRedactionRE       = regexp.MustCompile(`https?://[^\s"'<>]+`)
	feishuHookIDRE       = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	wecomKeyRE           = regexp.MustCompile(`^[A-Za-z0-9_-]{8,128}$`)
	dingTalkTokenRE      = regexp.MustCompile(`^[A-Za-z0-9_-]{16,128}$`)
	discordIDRE          = regexp.MustCompile(`^[0-9]{15,24}$`)
	discordTokenRE       = regexp.MustCompile(`^[A-Za-z0-9_-]{20,128}$`)
)

// Channel holds the credentials and destination for a notification channel.
type Channel struct {
	Type   string
	URL    string
	ChatID string
	Secret string
}

// MessageField represents a structured label-value metric for rich channel rendering.
type MessageField struct {
	Label string
	Value string
	Code  bool // render value as monospace code in Telegram / inline code in Feishu
	Short bool // render as compact two-column field in Feishu cards
}

// MessageSectionItem represents a ranked entry inside a MessageSection.
type MessageSectionItem struct {
	Name  string
	Value string
}

// MessageSection represents a titled list (e.g. Top Tools or Top Models) for rich channel rendering.
type MessageSection struct {
	Title string
	Items []MessageSectionItem
}

// Message is the channel-agnostic notification payload.
// Title and Lines are used directly by Generic Webhooks and as plain-text fallbacks.
type Message struct {
	Event       string
	Locale      string // "zh" | "en"
	Severity    string // "ok" | "info" | "warn" | "critical"
	Title       string
	CardTitle   string
	Subtitle    string
	ProgressPct *float64
	ProgressSub string
	Fields      []MessageField
	Sections    []MessageSection
	Note        string
	Lines       []string
	Link        string
	Payload     map[string]any
}

// Sender dispatches notification messages with SSRF protection and response sanitization.
type Sender struct {
	client          *http.Client
	allowPrivate    bool
	now             func() time.Time
	telegramBaseURL string
}

// AllowPrivateFromEnv reports whether TOKENPULSE_NOTIFY_ALLOW_PRIVATE enables private/loopback targets.
func AllowPrivateFromEnv() bool {
	v := strings.TrimSpace(strings.ToLower(os.Getenv("TOKENPULSE_NOTIFY_ALLOW_PRIVATE")))
	return v == "true" || v == "1" || v == "yes"
}

// NewSender creates a Sender with SSRF-protected dialing and disabled redirect following.
func NewSender(allowPrivate bool) *Sender {
	dialer := &net.Dialer{
		Timeout:   5 * time.Second,
		KeepAlive: 30 * time.Second,
		Control:   safeDialControl(allowPrivate),
	}
	transport := &http.Transport{
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          16,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	return &Sender{
		client: &http.Client{
			Timeout:   10 * time.Second,
			Transport: transport,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		allowPrivate:    allowPrivate,
		now:             func() time.Time { return time.Now().UTC() },
		telegramBaseURL: "https://api.telegram.org",
	}
}

func safeDialControl(allowPrivate bool) func(network, address string, c syscall.RawConn) error {
	return func(_, address string, _ syscall.RawConn) error {
		if allowPrivate {
			return nil
		}
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return ErrBlockedDestination
		}
		addr, err := netip.ParseAddr(host)
		if err != nil || isBlockedAddr(addr) {
			return ErrBlockedDestination
		}
		return nil
	}
}

func isBlockedAddr(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	addr = addr.Unmap()
	if !addr.IsGlobalUnicast() {
		return true
	}
	if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() {
		return true
	}
	if thisNetPrefix.Contains(addr) ||
		cgnatPrefix.Contains(addr) ||
		ietfProtoPrefix.Contains(addr) ||
		docIPv4Prefix1.Contains(addr) ||
		benchmarkPrefix.Contains(addr) ||
		docIPv4Prefix2.Contains(addr) ||
		docIPv4Prefix3.Contains(addr) ||
		reservedIPv4Prefix.Contains(addr) ||
		nat64WellKnownPrefix.Contains(addr) ||
		nat64LocalPrefix.Contains(addr) ||
		discardIPv6Prefix.Contains(addr) ||
		docIPv6Prefix.Contains(addr) {
		return true
	}
	return false
}

// ValidateChannel verifies channel destination and credential syntax before saving or sending.
func ValidateChannel(ch Channel, allowPrivate bool) error {
	switch ch.Type {
	case protocol.NotifyChannelWebhook:
		if _, err := validateWebhookURL(ch.URL, allowPrivate); err != nil {
			return err
		}
		if len(ch.Secret) > maxSecretLen {
			return fmt.Errorf("secret exceeds %d characters", maxSecretLen)
		}
		return nil
	case protocol.NotifyChannelTelegram:
		chatID := strings.TrimSpace(ch.ChatID)
		if chatID == "" || len(chatID) > maxChatIDLen || strings.ContainsAny(chatID, " \t\r\n\x00") {
			return fmt.Errorf("valid telegram chat_id is required")
		}
		token := strings.TrimSpace(ch.Secret)
		if token == "" || len(token) > maxSecretLen || strings.ContainsAny(token, " \t\r\n\x00/?#\\") {
			return fmt.Errorf("valid telegram bot token is required")
		}
		return nil
	case protocol.NotifyChannelFeishu:
		if _, err := validateFeishuURL(ch.URL); err != nil {
			return err
		}
		if len(ch.Secret) > maxSecretLen {
			return fmt.Errorf("secret exceeds %d characters", maxSecretLen)
		}
		return nil
	case protocol.NotifyChannelWeCom:
		if _, err := validateWeComURL(ch.URL); err != nil {
			return err
		}
		if strings.TrimSpace(ch.Secret) != "" {
			return fmt.Errorf("wecom channel does not accept a signing secret")
		}
		return nil
	case protocol.NotifyChannelDingTalk:
		if _, err := validateDingTalkURL(ch.URL); err != nil {
			return err
		}
		if len(ch.Secret) > maxSecretLen {
			return fmt.Errorf("secret exceeds %d characters", maxSecretLen)
		}
		return nil
	case protocol.NotifyChannelDiscord:
		if _, err := validateDiscordURL(ch.URL); err != nil {
			return err
		}
		if strings.TrimSpace(ch.Secret) != "" {
			return fmt.Errorf("discord channel does not accept a signing secret")
		}
		return nil
	default:
		return fmt.Errorf("unsupported channel type %q", ch.Type)
	}
}

func validateWebhookURL(raw string, allowPrivate bool) (*url.URL, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > maxURLLen || strings.ContainsAny(trimmed, " \t\r\n\x00") {
		return nil, fmt.Errorf("valid webhook URL is required")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return nil, fmt.Errorf("invalid webhook URL")
	}
	switch strings.ToLower(parsed.Scheme) {
	case "https":
	case "http":
		if !allowPrivate {
			return nil, ErrBlockedDestination
		}
	default:
		return nil, fmt.Errorf("webhook URL must use https")
	}
	host := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	if host == "" {
		return nil, fmt.Errorf("invalid webhook host")
	}
	if !allowPrivate {
		if host == "localhost" || strings.HasSuffix(host, ".localhost") {
			return nil, ErrBlockedDestination
		}
		if addr, err := netip.ParseAddr(host); err == nil && isBlockedAddr(addr) {
			return nil, ErrBlockedDestination
		}
	}
	return parsed, nil
}

func validateFeishuURL(raw string) (*url.URL, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > maxURLLen || strings.ContainsAny(trimmed, " \t\r\n\x00") {
		return nil, fmt.Errorf("valid feishu webhook URL is required")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.User != nil || !strings.EqualFold(parsed.Scheme, "https") {
		return nil, fmt.Errorf("feishu webhook URL must use https")
	}
	host := strings.ToLower(parsed.Hostname())
	if host != "open.feishu.cn" && host != "open.larksuite.com" {
		return nil, fmt.Errorf("feishu webhook host must be open.feishu.cn or open.larksuite.com")
	}
	if parsed.Port() != "" && parsed.Port() != "443" {
		return nil, fmt.Errorf("feishu webhook URL must use standard HTTPS port")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, fmt.Errorf("feishu webhook URL must not contain query parameters or fragments")
	}
	const prefix = "/open-apis/bot/v2/hook/"
	escapedPath := parsed.EscapedPath()
	if !strings.HasPrefix(escapedPath, prefix) {
		return nil, fmt.Errorf("feishu webhook path must start with %s", prefix)
	}
	hookID := strings.TrimPrefix(escapedPath, prefix)
	if !feishuHookIDRE.MatchString(hookID) {
		return nil, fmt.Errorf("feishu webhook hook id is invalid")
	}
	return parsed, nil
}

func validateWeComURL(raw string) (*url.URL, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > maxURLLen || strings.ContainsAny(trimmed, " \t\r\n\x00") {
		return nil, fmt.Errorf("valid wecom webhook URL is required")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.User != nil || !strings.EqualFold(parsed.Scheme, "https") {
		return nil, fmt.Errorf("wecom webhook URL must use https")
	}
	if !strings.EqualFold(parsed.Hostname(), "qyapi.weixin.qq.com") {
		return nil, fmt.Errorf("wecom webhook host must be qyapi.weixin.qq.com")
	}
	if parsed.Port() != "" && parsed.Port() != "443" {
		return nil, fmt.Errorf("wecom webhook URL must use standard HTTPS port")
	}
	if parsed.Fragment != "" {
		return nil, fmt.Errorf("wecom webhook URL must not contain fragments")
	}
	if parsed.EscapedPath() != "/cgi-bin/webhook/send" {
		return nil, fmt.Errorf("wecom webhook path must be /cgi-bin/webhook/send")
	}
	q, err := url.ParseQuery(parsed.RawQuery)
	if err != nil || len(q) != 1 || len(q["key"]) != 1 || !wecomKeyRE.MatchString(q.Get("key")) {
		return nil, fmt.Errorf("wecom webhook URL must specify a single valid key query parameter")
	}
	return parsed, nil
}

func validateDingTalkURL(raw string) (*url.URL, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > maxURLLen || strings.ContainsAny(trimmed, " \t\r\n\x00") {
		return nil, fmt.Errorf("valid dingtalk webhook URL is required")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.User != nil || !strings.EqualFold(parsed.Scheme, "https") {
		return nil, fmt.Errorf("dingtalk webhook URL must use https")
	}
	if !strings.EqualFold(parsed.Hostname(), "oapi.dingtalk.com") {
		return nil, fmt.Errorf("dingtalk webhook host must be oapi.dingtalk.com")
	}
	if parsed.Port() != "" && parsed.Port() != "443" {
		return nil, fmt.Errorf("dingtalk webhook URL must use standard HTTPS port")
	}
	if parsed.Fragment != "" {
		return nil, fmt.Errorf("dingtalk webhook URL must not contain fragments")
	}
	if parsed.EscapedPath() != "/robot/send" {
		return nil, fmt.Errorf("dingtalk webhook path must be /robot/send")
	}
	q, err := url.ParseQuery(parsed.RawQuery)
	if err != nil || len(q) != 1 || len(q["access_token"]) != 1 || !dingTalkTokenRE.MatchString(q.Get("access_token")) {
		return nil, fmt.Errorf("dingtalk webhook URL must specify a single valid access_token query parameter")
	}
	return parsed, nil
}

func validateDiscordURL(raw string) (*url.URL, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > maxURLLen || strings.ContainsAny(trimmed, " \t\r\n\x00") {
		return nil, fmt.Errorf("valid discord webhook URL is required")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.User != nil || !strings.EqualFold(parsed.Scheme, "https") {
		return nil, fmt.Errorf("discord webhook URL must use https")
	}
	host := strings.ToLower(parsed.Hostname())
	if host != "discord.com" && host != "discordapp.com" {
		return nil, fmt.Errorf("discord webhook host must be discord.com or discordapp.com")
	}
	if parsed.Port() != "" && parsed.Port() != "443" {
		return nil, fmt.Errorf("discord webhook URL must use standard HTTPS port")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, fmt.Errorf("discord webhook URL must not contain query parameters or fragments")
	}
	const prefix = "/api/webhooks/"
	escapedPath := parsed.EscapedPath()
	if !strings.HasPrefix(escapedPath, prefix) {
		return nil, fmt.Errorf("discord webhook path must start with %s", prefix)
	}
	parts := strings.Split(strings.TrimPrefix(escapedPath, prefix), "/")
	if len(parts) != 2 || !discordIDRE.MatchString(parts[0]) || !discordTokenRE.MatchString(parts[1]) {
		return nil, fmt.Errorf("discord webhook id or token is invalid")
	}
	return parsed, nil
}

// MaskURL returns a redacted representation of a webhook URL suitable for UI display.
func MaskURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return ""
	}
	base := parsed.Scheme + "://" + parsed.Host
	q := parsed.Query()
	for _, param := range []string{"key", "access_token"} {
		if val := strings.TrimSpace(q.Get(param)); val != "" {
			masked := "****"
			if len(val) > 4 {
				masked = "****" + val[len(val)-4:]
			}
			return base + parsed.Path + "?" + param + "=" + masked
		}
	}
	p := strings.TrimSuffix(parsed.Path, "/")
	if p == "" {
		return base
	}
	idx := strings.LastIndex(p, "/")
	tail := p[idx+1:]
	if len(tail) > 4 {
		tail = tail[len(tail)-4:]
		return base + "/…/****" + tail
	}
	return base + "/…/****"
}

// SignWebhook computes the X-TokenPulse-Signature header value ("sha256=<hex>").
func SignWebhook(secret, timestamp string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp))
	mac.Write([]byte("."))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// SignFeishu computes the Feishu/Lark custom bot signature:
// base64(HMAC-SHA256(key=timestamp+"\n"+secret, msg="")).
func SignFeishu(secret, timestamp string) string {
	key := timestamp + "\n" + secret
	mac := hmac.New(sha256.New, []byte(key))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// SignDingTalk computes the DingTalk custom robot signature:
// base64(HMAC-SHA256(key=secret, msg=timestampMs+"\n"+secret)).
func SignDingTalk(secret, timestampMs string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestampMs + "\n" + secret))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// Send formats and dispatches msg to ch. Any returned error is already sanitized.
func (s *Sender) Send(ctx context.Context, ch Channel, msg Message) error {
	if err := ValidateChannel(ch, s.allowPrivate); err != nil {
		return errors.New(SanitizeError(err, ch.Secret, ch.URL))
	}
	var err error
	switch ch.Type {
	case protocol.NotifyChannelWebhook:
		err = s.sendWebhook(ctx, ch, msg)
	case protocol.NotifyChannelTelegram:
		err = s.sendTelegram(ctx, ch, msg)
	case protocol.NotifyChannelFeishu:
		err = s.sendFeishu(ctx, ch, msg)
	case protocol.NotifyChannelWeCom:
		err = s.sendWeCom(ctx, ch, msg)
	case protocol.NotifyChannelDingTalk:
		err = s.sendDingTalk(ctx, ch, msg)
	case protocol.NotifyChannelDiscord:
		err = s.sendDiscord(ctx, ch, msg)
	default:
		err = fmt.Errorf("unsupported channel type %q", ch.Type)
	}
	if err != nil {
		return errors.New(SanitizeError(err, ch.Secret, ch.URL))
	}
	return nil
}

func (s *Sender) sendWebhook(ctx context.Context, ch Channel, msg Message) error {
	now := s.now().UTC()
	payload := struct {
		Event  string         `json:"event"`
		Title  string         `json:"title"`
		Lines  []string       `json:"lines"`
		Link   string         `json:"link,omitempty"`
		Data   map[string]any `json:"data,omitempty"`
		SentAt string         `json:"sent_at"`
	}{
		Event:  msg.Event,
		Title:  msg.Title,
		Lines:  msg.Lines,
		Link:   msg.Link,
		Data:   msg.Payload,
		SentAt: now.Format(time.RFC3339),
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode webhook payload: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSpace(ch.URL), bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	ts := strconv.FormatInt(now.Unix(), 10)
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("User-Agent", "TokenPulse-Notifier")
	req.Header.Set("X-TokenPulse-Event", msg.Event)
	req.Header.Set("X-TokenPulse-Timestamp", ts)
	if ch.Secret != "" {
		req.Header.Set("X-TokenPulse-Signature", SignWebhook(ch.Secret, ts, body))
	}

	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseReadBytes))

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return fmt.Errorf("redirects are not allowed (HTTP %d)", resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("webhook returned HTTP %d", resp.StatusCode)
	}
	return nil
}

func (s *Sender) sendTelegram(ctx context.Context, ch Channel, msg Message) error {
	payload := struct {
		ChatID                string `json:"chat_id"`
		Text                  string `json:"text"`
		ParseMode             string `json:"parse_mode"`
		DisableWebPagePreview bool   `json:"disable_web_page_preview"`
	}{
		ChatID:                strings.TrimSpace(ch.ChatID),
		Text:                  renderTelegramHTML(msg),
		ParseMode:             "HTML",
		DisableWebPagePreview: true,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode telegram payload: %w", err)
	}
	endpoint := strings.TrimRight(s.telegramBaseURL, "/") + "/bot" + strings.TrimSpace(ch.Secret) + "/sendMessage"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("User-Agent", "TokenPulse-Notifier")

	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	rawBody, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponseReadBytes))

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return fmt.Errorf("redirects are not allowed (HTTP %d)", resp.StatusCode)
	}

	var tgResp struct {
		OK          bool   `json:"ok"`
		ErrorCode   int    `json:"error_code"`
		Description string `json:"description"`
	}
	parsedResp := json.Unmarshal(rawBody, &tgResp) == nil

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return classifyTelegramError(resp.StatusCode, tgResp.Description)
	}
	if !parsedResp {
		return fmt.Errorf("invalid telegram response")
	}
	if !tgResp.OK {
		if hint := matchTelegramDescription(tgResp.Description); hint != "" {
			code := tgResp.ErrorCode
			if code <= 0 {
				code = resp.StatusCode
			}
			return fmt.Errorf("telegram HTTP %d: %s", code, hint)
		}
		if tgResp.ErrorCode > 0 {
			return fmt.Errorf("telegram rejected message (code %d)", tgResp.ErrorCode)
		}
		return fmt.Errorf("telegram rejected message")
	}
	return nil
}

func classifyTelegramError(status int, description string) error {
	if hint := matchTelegramDescription(description); hint != "" {
		return fmt.Errorf("telegram HTTP %d: %s", status, hint)
	}
	switch status {
	case http.StatusUnauthorized:
		return fmt.Errorf("telegram HTTP 401: invalid bot token")
	case http.StatusNotFound:
		return fmt.Errorf("telegram HTTP 404: invalid bot token")
	case http.StatusTooManyRequests:
		return fmt.Errorf("telegram HTTP 429: rate limited by telegram")
	default:
		return fmt.Errorf("telegram returned HTTP %d", status)
	}
}

// matchTelegramDescription maps known official api.telegram.org error descriptions to safe static hints.
// Unknown response text is never reflected back to callers.
func matchTelegramDescription(description string) string {
	d := strings.ToLower(strings.TrimSpace(description))
	switch {
	case strings.Contains(d, "chat not found"):
		return "chat not found (open the bot and send /start first, or verify chat_id)"
	case strings.Contains(d, "bots can't send messages to bots"):
		return "chat_id belongs to a bot; use your personal or group chat_id"
	case strings.Contains(d, "bot can't initiate conversation"):
		return "bot cannot message user before /start"
	case strings.Contains(d, "bot was blocked"):
		return "bot was blocked by the user"
	case strings.Contains(d, "bot was kicked"):
		return "bot was removed from the chat"
	case strings.Contains(d, "group chat was upgraded to a supergroup"):
		return "group upgraded to supergroup (update chat_id to -100...)"
	case strings.Contains(d, "unauthorized"):
		return "invalid bot token"
	default:
		return ""
	}
}

func renderProgressBar(pct float64) string {
	if math.IsNaN(pct) || math.IsInf(pct, 0) || pct <= 0 {
		return "░░░░░░░░░░"
	}
	filled := int(math.Round(pct / 10))
	if filled < 0 {
		filled = 0
	}
	if filled > 10 {
		filled = 10
	}
	return strings.Repeat("█", filled) + strings.Repeat("░", 10-filled)
}

// SanitizeDashboardLink validates an optional dashboard URL for notification links.
// It rejects PocketBase's default localhost/loopback URLs and single-label hostnames
// (which Telegram's HTML parser strips into unclickable plain text).
func SanitizeDashboardLink(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.User != nil || parsed.Host == "" {
		return ""
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return ""
	}
	host := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return ""
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		addr = addr.Unmap()
		if !addr.IsValid() || addr.IsLoopback() || addr.IsUnspecified() || addr.IsMulticast() {
			return ""
		}
	} else if !strings.Contains(host, ".") {
		return ""
	}
	return strings.TrimRight(parsed.String(), "/")
}

func safeHTTPURL(raw string) string {
	return SanitizeDashboardLink(raw)
}

func dashboardLinkLabel(locale string) string {
	if locale == "en" {
		return "Open TokenPulse Dashboard"
	}
	return "打开 TokenPulse 看板"
}

func telegramIcon(msg Message) string {
	switch msg.Severity {
	case "critical":
		return "🔴"
	case "warn":
		return "🟠"
	case "ok":
		return "✅"
	}
	switch msg.Event {
	case "report.daily", "report.weekly", "report.monthly":
		return "📊"
	case "device.offline":
		return "🔴"
	case "device.health_error":
		return "🟠"
	case "device.recovered", "device.health_recovered":
		return "✅"
	case "test":
		return "✅"
	default:
		return "🔔"
	}
}

func renderTelegramHTML(msg Message) string {
	var b strings.Builder
	heading := strings.TrimSpace(msg.CardTitle)
	if heading == "" {
		heading = strings.TrimSpace(msg.Title)
	}
	b.WriteString(telegramIcon(msg))
	b.WriteString(" <b>")
	b.WriteString(html.EscapeString(heading))
	b.WriteString("</b>")

	if sub := strings.TrimSpace(msg.Subtitle); sub != "" {
		b.WriteString("\n<i>")
		b.WriteString(html.EscapeString(sub))
		b.WriteString("</i>")
	}

	if msg.ProgressPct != nil {
		pct := *msg.ProgressPct
		b.WriteString("\n<code>")
		b.WriteString(renderProgressBar(pct))
		b.WriteString("</code> <b>")
		b.WriteString(fmt.Sprintf("%.1f%%", pct))
		b.WriteString("</b>")
		if sub := strings.TrimSpace(msg.ProgressSub); sub != "" {
			b.WriteString(" (")
			b.WriteString(html.EscapeString(sub))
			b.WriteString(")")
		}
	}

	sep := "："
	if msg.Locale == "en" {
		sep = ": "
	}

	if len(msg.Fields) > 0 {
		b.WriteString("\n")
		for _, f := range msg.Fields {
			b.WriteString("\n• ")
			b.WriteString(html.EscapeString(f.Label))
			b.WriteString(sep)
			if f.Code {
				b.WriteString("<code>")
				b.WriteString(html.EscapeString(f.Value))
				b.WriteString("</code>")
			} else {
				b.WriteString(html.EscapeString(f.Value))
			}
		}
	} else if len(msg.Lines) > 0 {
		b.WriteString("\n")
		for _, line := range msg.Lines {
			if line == "" {
				continue
			}
			b.WriteString("\n")
			b.WriteString(html.EscapeString(line))
		}
	}

	for _, sec := range msg.Sections {
		if len(sec.Items) == 0 {
			continue
		}
		b.WriteString("\n\n<b>")
		b.WriteString(html.EscapeString(sec.Title))
		b.WriteString("</b>")
		for idx, item := range sec.Items {
			b.WriteString(fmt.Sprintf("\n%d. <code>%s</code>", idx+1, html.EscapeString(item.Name)))
			if item.Value != "" {
				b.WriteString(" — <code>")
				b.WriteString(html.EscapeString(item.Value))
				b.WriteString("</code>")
			}
		}
	}

	if note := strings.TrimSpace(msg.Note); note != "" {
		b.WriteString("\n\n<i>")
		b.WriteString(html.EscapeString(note))
		b.WriteString("</i>")
	}

	if link := safeHTTPURL(msg.Link); link != "" {
		b.WriteString("\n\n<a href=\"")
		b.WriteString(html.EscapeString(link))
		b.WriteString("\">")
		b.WriteString(html.EscapeString(dashboardLinkLabel(msg.Locale)))
		b.WriteString(" →</a>")
	}

	return b.String()
}

var feishuMDEscaper = strings.NewReplacer(
	`\`, `\\`,
	`*`, `\*`,
	`_`, `\_`,
	"`", "\\`",
	`~`, `\~`,
	`[`, `\[`,
	`]`, `\]`,
	`(`, `\(`,
	`)`, `\)`,
	`<`, `&lt;`,
	`>`, `&gt;`,
)

func escapeFeishuMD(s string) string {
	return feishuMDEscaper.Replace(s)
}

func feishuHeaderTemplate(msg Message) string {
	switch msg.Severity {
	case "critical":
		return "red"
	case "warn":
		return "orange"
	case "ok":
		return "green"
	}
	switch msg.Event {
	case "test", "device.recovered", "device.health_recovered":
		return "green"
	case "device.offline":
		return "red"
	case "device.health_error":
		return "orange"
	case "report.daily", "report.weekly", "report.monthly":
		return "blue"
	default:
		return "blue"
	}
}

func buildFeishuCard(msg Message) map[string]any {
	heading := strings.TrimSpace(msg.CardTitle)
	if heading == "" {
		heading = strings.TrimSpace(msg.Title)
	}

	elements := make([]map[string]any, 0, 8)
	if sub := strings.TrimSpace(msg.Subtitle); sub != "" {
		elements = append(elements, map[string]any{
			"tag": "div",
			"text": map[string]any{
				"tag":     "lark_md",
				"content": escapeFeishuMD(sub),
			},
		})
	}

	if msg.ProgressPct != nil {
		pct := *msg.ProgressPct
		line := fmt.Sprintf("**%s %.1f%%**", renderProgressBar(pct), pct)
		if sub := strings.TrimSpace(msg.ProgressSub); sub != "" {
			line += "  " + escapeFeishuMD(sub)
		}
		elements = append(elements, map[string]any{
			"tag": "div",
			"text": map[string]any{
				"tag":     "lark_md",
				"content": line,
			},
		})
	}

	if len(msg.Fields) > 0 {
		fields := make([]map[string]any, 0, len(msg.Fields))
		for _, f := range msg.Fields {
			fields = append(fields, map[string]any{
				"is_short": f.Short,
				"text": map[string]any{
					"tag":     "lark_md",
					"content": fmt.Sprintf("**%s**\n%s", escapeFeishuMD(f.Label), escapeFeishuMD(f.Value)),
				},
			})
		}
		elements = append(elements, map[string]any{
			"tag":    "div",
			"fields": fields,
		})
	} else if len(msg.Lines) > 0 {
		var linesBuf strings.Builder
		for _, line := range msg.Lines {
			if line == "" {
				continue
			}
			if linesBuf.Len() > 0 {
				linesBuf.WriteString("\n")
			}
			linesBuf.WriteString(escapeFeishuMD(line))
		}
		if linesBuf.Len() > 0 {
			elements = append(elements, map[string]any{
				"tag": "div",
				"text": map[string]any{
					"tag":     "lark_md",
					"content": linesBuf.String(),
				},
			})
		}
	}

	sectionFields := make([]map[string]any, 0, len(msg.Sections))
	for _, sec := range msg.Sections {
		if len(sec.Items) == 0 {
			continue
		}
		var sb strings.Builder
		sb.WriteString("**")
		sb.WriteString(escapeFeishuMD(sec.Title))
		sb.WriteString("**")
		for idx, item := range sec.Items {
			sb.WriteString(fmt.Sprintf("\n%d. %s", idx+1, escapeFeishuMD(item.Name)))
			if item.Value != "" {
				sb.WriteString(" — ")
				sb.WriteString(escapeFeishuMD(item.Value))
			}
		}
		sectionFields = append(sectionFields, map[string]any{
			"is_short": true,
			"text": map[string]any{
				"tag":     "lark_md",
				"content": sb.String(),
			},
		})
	}
	if len(sectionFields) > 0 {
		elements = append(elements, map[string]any{"tag": "hr"})
		elements = append(elements, map[string]any{
			"tag":    "div",
			"fields": sectionFields,
		})
	}

	if note := strings.TrimSpace(msg.Note); note != "" {
		elements = append(elements, map[string]any{
			"tag": "note",
			"elements": []map[string]any{
				{"tag": "plain_text", "content": note},
			},
		})
	}

	if link := safeHTTPURL(msg.Link); link != "" {
		elements = append(elements, map[string]any{
			"tag": "action",
			"actions": []map[string]any{
				{
					"tag":  "button",
					"type": "primary",
					"url":  link,
					"text": map[string]any{
						"tag":     "plain_text",
						"content": dashboardLinkLabel(msg.Locale),
					},
				},
			},
		})
	}

	if len(elements) == 0 {
		elements = append(elements, map[string]any{
			"tag": "div",
			"text": map[string]any{
				"tag":     "plain_text",
				"content": heading,
			},
		})
	}

	return map[string]any{
		"config": map[string]any{
			"wide_screen_mode": true,
			"enable_forward":   true,
		},
		"header": map[string]any{
			"template": feishuHeaderTemplate(msg),
			"title": map[string]any{
				"tag":     "plain_text",
				"content": heading,
			},
		},
		"elements": elements,
	}
}

func (s *Sender) sendFeishu(ctx context.Context, ch Channel, msg Message) error {
	now := s.now().UTC()
	payload := map[string]any{
		"msg_type": "interactive",
		"card":     buildFeishuCard(msg),
	}
	if ch.Secret != "" {
		ts := strconv.FormatInt(now.Unix(), 10)
		payload["timestamp"] = ts
		payload["sign"] = SignFeishu(ch.Secret, ts)
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode feishu payload: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSpace(ch.URL), bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("User-Agent", "TokenPulse-Notifier")

	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	rawBody, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponseReadBytes))

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return fmt.Errorf("redirects are not allowed (HTTP %d)", resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("feishu returned HTTP %d", resp.StatusCode)
	}
	var fsResp struct {
		Code       *int `json:"code"`
		StatusCode *int `json:"StatusCode"`
	}
	if err := json.Unmarshal(rawBody, &fsResp); err != nil {
		return fmt.Errorf("invalid feishu response")
	}
	if fsResp.Code != nil && *fsResp.Code != 0 {
		return fmt.Errorf("feishu rejected message (code %d)", *fsResp.Code)
	}
	if fsResp.StatusCode != nil && *fsResp.StatusCode != 0 {
		return fmt.Errorf("feishu rejected message (code %d)", *fsResp.StatusCode)
	}
	return nil
}

func messageHeading(msg Message) string {
	if h := strings.TrimSpace(msg.CardTitle); h != "" {
		return h
	}
	return strings.TrimSpace(msg.Title)
}

func wecomSeverityColor(msg Message) string {
	switch msg.Severity {
	case "critical", "warn":
		return "warning"
	case "ok":
		return "info"
	}
	switch msg.Event {
	case "device.offline", "device.health_error":
		return "warning"
	case "test", "device.recovered", "device.health_recovered":
		return "info"
	default:
		return "info"
	}
}

func renderWeComMarkdown(msg Message) string {
	var b strings.Builder
	heading := escapeFeishuMD(messageHeading(msg))
	color := wecomSeverityColor(msg)
	fmt.Fprintf(&b, `### <font color="%s">%s</font>`, color, heading)

	if sub := strings.TrimSpace(msg.Subtitle); sub != "" {
		fmt.Fprintf(&b, "\n<font color=\"comment\">%s</font>", escapeFeishuMD(sub))
	}

	if msg.ProgressPct != nil {
		pct := *msg.ProgressPct
		fmt.Fprintf(&b, "\n> `%s` **%.1f%%**", renderProgressBar(pct), pct)
		if sub := strings.TrimSpace(msg.ProgressSub); sub != "" {
			fmt.Fprintf(&b, " (%s)", escapeFeishuMD(sub))
		}
	}

	sep := "："
	if msg.Locale == "en" {
		sep = ": "
	}

	if len(msg.Fields) > 0 {
		b.WriteString("\n")
		for _, f := range msg.Fields {
			fmt.Fprintf(&b, "\n> **%s**%s", escapeFeishuMD(f.Label), sep)
			if f.Code {
				fmt.Fprintf(&b, "`%s`", strings.ReplaceAll(escapeFeishuMD(f.Value), "\\`", "'"))
			} else {
				b.WriteString(escapeFeishuMD(f.Value))
			}
		}
	} else if len(msg.Lines) > 0 {
		b.WriteString("\n")
		for _, line := range msg.Lines {
			if line == "" {
				continue
			}
			fmt.Fprintf(&b, "\n> %s", escapeFeishuMD(line))
		}
	}

	for _, sec := range msg.Sections {
		if len(sec.Items) == 0 {
			continue
		}
		fmt.Fprintf(&b, "\n\n**%s**", escapeFeishuMD(sec.Title))
		for idx, item := range sec.Items {
			fmt.Fprintf(&b, "\n%d. %s", idx+1, escapeFeishuMD(item.Name))
			if item.Value != "" {
				fmt.Fprintf(&b, " — `%s`", strings.ReplaceAll(escapeFeishuMD(item.Value), "\\`", "'"))
			}
		}
	}

	if note := strings.TrimSpace(msg.Note); note != "" {
		fmt.Fprintf(&b, "\n\n<font color=\"comment\">%s</font>", escapeFeishuMD(note))
	}

	if link := safeHTTPURL(msg.Link); link != "" {
		fmt.Fprintf(&b, "\n\n[%s](%s)", escapeFeishuMD(dashboardLinkLabel(msg.Locale)), link)
	}
	return b.String()
}

func (s *Sender) sendWeCom(ctx context.Context, ch Channel, msg Message) error {
	payload := map[string]any{
		"msgtype": "markdown",
		"markdown": map[string]string{
			"content": renderWeComMarkdown(msg),
		},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode wecom payload: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSpace(ch.URL), bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("User-Agent", "TokenPulse-Notifier")

	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	rawBody, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponseReadBytes))

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return fmt.Errorf("redirects are not allowed (HTTP %d)", resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("wecom returned HTTP %d", resp.StatusCode)
	}
	var wcResp struct {
		ErrCode *int `json:"errcode"`
	}
	if err := json.Unmarshal(rawBody, &wcResp); err != nil || wcResp.ErrCode == nil {
		return fmt.Errorf("invalid wecom response")
	}
	if *wcResp.ErrCode != 0 {
		return fmt.Errorf("wecom rejected message (errcode %d)", *wcResp.ErrCode)
	}
	return nil
}

func renderDingTalkMarkdown(msg Message) string {
	var b strings.Builder
	heading := escapeFeishuMD(messageHeading(msg))
	fmt.Fprintf(&b, "### %s %s", telegramIcon(msg), heading)

	if sub := strings.TrimSpace(msg.Subtitle); sub != "" {
		fmt.Fprintf(&b, "\n\n> %s", escapeFeishuMD(sub))
	}

	if msg.ProgressPct != nil {
		pct := *msg.ProgressPct
		fmt.Fprintf(&b, "\n\n> `%s` **%.1f%%**", renderProgressBar(pct), pct)
		if sub := strings.TrimSpace(msg.ProgressSub); sub != "" {
			fmt.Fprintf(&b, " (%s)", escapeFeishuMD(sub))
		}
	}

	sep := "："
	if msg.Locale == "en" {
		sep = ": "
	}

	if len(msg.Fields) > 0 {
		b.WriteString("\n")
		for _, f := range msg.Fields {
			fmt.Fprintf(&b, "\n- **%s**%s", escapeFeishuMD(f.Label), sep)
			if f.Code {
				fmt.Fprintf(&b, "`%s`", strings.ReplaceAll(escapeFeishuMD(f.Value), "\\`", "'"))
			} else {
				b.WriteString(escapeFeishuMD(f.Value))
			}
		}
	} else if len(msg.Lines) > 0 {
		b.WriteString("\n")
		for _, line := range msg.Lines {
			if line == "" {
				continue
			}
			fmt.Fprintf(&b, "\n- %s", escapeFeishuMD(line))
		}
	}

	for _, sec := range msg.Sections {
		if len(sec.Items) == 0 {
			continue
		}
		fmt.Fprintf(&b, "\n\n#### %s", escapeFeishuMD(sec.Title))
		for idx, item := range sec.Items {
			fmt.Fprintf(&b, "\n%d. %s", idx+1, escapeFeishuMD(item.Name))
			if item.Value != "" {
				fmt.Fprintf(&b, " — `%s`", strings.ReplaceAll(escapeFeishuMD(item.Value), "\\`", "'"))
			}
		}
	}

	if note := strings.TrimSpace(msg.Note); note != "" {
		fmt.Fprintf(&b, "\n\n> %s", escapeFeishuMD(note))
	}

	if link := safeHTTPURL(msg.Link); link != "" {
		fmt.Fprintf(&b, "\n\n[%s](%s)", escapeFeishuMD(dashboardLinkLabel(msg.Locale)), link)
	}
	return b.String()
}

func (s *Sender) sendDingTalk(ctx context.Context, ch Channel, msg Message) error {
	now := s.now().UTC()
	endpoint := strings.TrimSpace(ch.URL)
	if ch.Secret != "" {
		tsMs := strconv.FormatInt(now.UnixMilli(), 10)
		sig := SignDingTalk(ch.Secret, tsMs)
		endpoint += "&timestamp=" + tsMs + "&sign=" + url.QueryEscape(sig)
	}

	heading := messageHeading(msg)
	if heading == "" {
		heading = "TokenPulse"
	}
	payload := map[string]any{
		"msgtype": "markdown",
		"markdown": map[string]string{
			"title": heading,
			"text":  renderDingTalkMarkdown(msg),
		},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode dingtalk payload: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("User-Agent", "TokenPulse-Notifier")

	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	rawBody, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponseReadBytes))

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return fmt.Errorf("redirects are not allowed (HTTP %d)", resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("dingtalk returned HTTP %d", resp.StatusCode)
	}
	var dtResp struct {
		ErrCode *int `json:"errcode"`
	}
	if err := json.Unmarshal(rawBody, &dtResp); err != nil || dtResp.ErrCode == nil {
		return fmt.Errorf("invalid dingtalk response")
	}
	if *dtResp.ErrCode != 0 {
		return fmt.Errorf("dingtalk rejected message (errcode %d)", *dtResp.ErrCode)
	}
	return nil
}

func discordEmbedColor(msg Message) int {
	switch msg.Severity {
	case "critical":
		return 0xEF4444
	case "warn":
		return 0xF59E0B
	case "ok":
		return 0x10B981
	}
	switch msg.Event {
	case "device.offline":
		return 0xEF4444
	case "device.health_error":
		return 0xF59E0B
	case "test", "device.recovered", "device.health_recovered":
		return 0x10B981
	default:
		return 0x3B82F6
	}
}

func buildDiscordEmbed(msg Message, now time.Time) map[string]any {
	embed := map[string]any{
		"title":     messageHeading(msg),
		"color":     discordEmbedColor(msg),
		"timestamp": now.UTC().Format(time.RFC3339),
	}
	if link := safeHTTPURL(msg.Link); link != "" {
		embed["url"] = link
	}

	var descParts []string
	if sub := strings.TrimSpace(msg.Subtitle); sub != "" {
		descParts = append(descParts, sub)
	}
	if msg.ProgressPct != nil {
		pct := *msg.ProgressPct
		line := fmt.Sprintf("`%s` **%.1f%%**", renderProgressBar(pct), pct)
		if sub := strings.TrimSpace(msg.ProgressSub); sub != "" {
			line += " (" + sub + ")"
		}
		descParts = append(descParts, line)
	}
	if len(msg.Fields) == 0 && len(msg.Lines) > 0 {
		for _, line := range msg.Lines {
			if line != "" {
				descParts = append(descParts, line)
			}
		}
	}
	if len(descParts) > 0 {
		embed["description"] = strings.Join(descParts, "\n")
	}

	fields := make([]map[string]any, 0, len(msg.Fields)+len(msg.Sections))
	for _, f := range msg.Fields {
		val := f.Value
		if f.Code {
			val = "`" + strings.ReplaceAll(val, "`", "'") + "`"
		}
		if val == "" {
			val = "-"
		}
		fields = append(fields, map[string]any{
			"name":   f.Label,
			"value":  val,
			"inline": f.Short,
		})
	}
	for _, sec := range msg.Sections {
		if len(sec.Items) == 0 {
			continue
		}
		var sb strings.Builder
		for idx, item := range sec.Items {
			if idx > 0 {
				sb.WriteString("\n")
			}
			fmt.Fprintf(&sb, "%d. `%s`", idx+1, strings.ReplaceAll(item.Name, "`", "'"))
			if item.Value != "" {
				fmt.Fprintf(&sb, " — `%s`", strings.ReplaceAll(item.Value, "`", "'"))
			}
		}
		fields = append(fields, map[string]any{
			"name":   sec.Title,
			"value":  sb.String(),
			"inline": false,
		})
	}
	if len(fields) > 0 {
		embed["fields"] = fields
	}

	footerText := "TokenPulse"
	if note := strings.TrimSpace(msg.Note); note != "" {
		footerText = note
	}
	embed["footer"] = map[string]string{"text": footerText}
	return embed
}

func (s *Sender) sendDiscord(ctx context.Context, ch Channel, msg Message) error {
	now := s.now().UTC()
	payload := map[string]any{
		"embeds": []map[string]any{buildDiscordEmbed(msg, now)},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode discord payload: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSpace(ch.URL), bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("User-Agent", "TokenPulse-Notifier")

	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseReadBytes))

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return fmt.Errorf("redirects are not allowed (HTTP %d)", resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("discord returned HTTP %d", resp.StatusCode)
	}
	return nil
}

// SanitizeError removes URLs, secrets, and excessive length from errors before persisting or returning to UI.
func SanitizeError(err error, secrets ...string) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, ErrBlockedDestination) {
		return ErrBlockedDestination.Error()
	}
	var msg string
	var ue *url.Error
	if errors.As(err, &ue) {
		if errors.Is(ue.Err, ErrBlockedDestination) {
			return ErrBlockedDestination.Error()
		}
		if ue.Timeout() {
			msg = "request timed out"
		} else {
			msg = fmt.Sprintf("%s: %s", strings.ToLower(ue.Op), ue.Err.Error())
		}
	} else {
		msg = err.Error()
	}
	for _, secret := range secrets {
		s := strings.TrimSpace(secret)
		if s != "" {
			msg = strings.ReplaceAll(msg, s, "***")
		}
	}
	msg = urlRedactionRE.ReplaceAllString(msg, "***")
	msg = strings.Join(strings.Fields(msg), " ")
	runes := []rune(msg)
	if len(runes) > maxSanitizedErrRunes {
		msg = string(runes[:maxSanitizedErrRunes])
	}
	return msg
}
