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
	"io"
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
)

// Channel holds the credentials and destination for a notification channel.
type Channel struct {
	Type   string
	URL    string
	ChatID string
	Secret string
}

// Message is the channel-agnostic notification payload.
type Message struct {
	Event   string
	Title   string
	Lines   []string
	Link    string
	Payload map[string]any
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
	var text strings.Builder
	text.WriteString(msg.Title)
	for _, line := range msg.Lines {
		if line == "" {
			continue
		}
		text.WriteString("\n")
		text.WriteString(line)
	}
	if msg.Link != "" {
		text.WriteString("\n")
		text.WriteString(msg.Link)
	}
	payload := struct {
		ChatID                string `json:"chat_id"`
		Text                  string `json:"text"`
		DisableWebPagePreview bool   `json:"disable_web_page_preview"`
	}{
		ChatID:                strings.TrimSpace(ch.ChatID),
		Text:                  text.String(),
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
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("telegram returned HTTP %d", resp.StatusCode)
	}
	var tgResp struct {
		OK        bool `json:"ok"`
		ErrorCode int  `json:"error_code"`
	}
	if err := json.Unmarshal(rawBody, &tgResp); err != nil {
		return fmt.Errorf("invalid telegram response")
	}
	if !tgResp.OK {
		if tgResp.ErrorCode > 0 {
			return fmt.Errorf("telegram rejected message (code %d)", tgResp.ErrorCode)
		}
		return fmt.Errorf("telegram rejected message")
	}
	return nil
}

func (s *Sender) sendFeishu(ctx context.Context, ch Channel, msg Message) error {
	now := s.now().UTC()
	type feishuNode struct {
		Tag  string `json:"tag"`
		Text string `json:"text"`
		Href string `json:"href,omitempty"`
	}
	rows := make([][]feishuNode, 0, len(msg.Lines)+1)
	for _, line := range msg.Lines {
		if line == "" {
			continue
		}
		rows = append(rows, []feishuNode{{Tag: "text", Text: line}})
	}
	if msg.Link != "" {
		rows = append(rows, []feishuNode{{Tag: "a", Text: msg.Link, Href: msg.Link}})
	}
	if len(rows) == 0 {
		rows = append(rows, []feishuNode{{Tag: "text", Text: msg.Title}})
	}

	payload := map[string]any{
		"msg_type": "post",
		"content": map[string]any{
			"post": map[string]any{
				"zh_cn": map[string]any{
					"title":   msg.Title,
					"content": rows,
				},
			},
		},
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
