package notify

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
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
	"unicode"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

const (
	maxResponseReadBytes         = 4 << 10  // 4 KiB
	maxTelegramResponseReadBytes = 64 << 10 // Telegram sendMessage responses can include the full message
	maxSanitizedErrRunes         = 200
	maxURLLen                    = 512
	maxChatIDLen                 = 64
	maxSecretLen                 = 256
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
	siteLocalIPv6Prefix  = netip.MustParsePrefix("fec0::/10")
	ipv4CompatIPv6Prefix = netip.MustParsePrefix("::/96")
	ipv4TransIPv6Prefix  = netip.MustParsePrefix("::ffff:0:0:0/96")
	sixToFourPrefix      = netip.MustParsePrefix("2002::/16")
	sixToFourRelayPrefix = netip.MustParsePrefix("192.88.99.0/24")
	ietfProtoIPv6Prefix  = netip.MustParsePrefix("2001::/23")
	urlRedactionRE       = regexp.MustCompile(`https?://[^\s"'<>]+`)
)

type deliveryError struct {
	msg       string
	transport bool
}

func (e *deliveryError) Error() string { return e.msg }

// IsTransportError reports whether err represents a transport, timeout, DNS, TLS,
// or blocked-destination failure (as opposed to a clean HTTP 4xx/5xx or config error).
func IsTransportError(err error) bool {
	if err == nil {
		return false
	}
	var de *deliveryError
	if errors.As(err, &de) {
		return de.transport
	}
	return isTransportErr(err)
}

func isTransportErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrBlockedDestination) ||
		errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	if isTLSError(err) {
		return true
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		return true
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return true
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		return true
	}
	var addrErr *net.AddrError
	if errors.As(err, &addrErr) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr)
}

func isTLSError(err error) bool {
	if err == nil {
		return false
	}
	var (
		certInvalid   x509.CertificateInvalidError
		unknownAuth   x509.UnknownAuthorityError
		hostErr       x509.HostnameError
		sysRootsErr   x509.SystemRootsError
		recordHdrErr  tls.RecordHeaderError
		certVerifyErr *tls.CertificateVerificationError
		alertErr      tls.AlertError
	)
	if errors.As(err, &certInvalid) ||
		errors.As(err, &unknownAuth) ||
		errors.As(err, &hostErr) ||
		errors.As(err, &sysRootsErr) ||
		errors.As(err, &recordHdrErr) ||
		errors.As(err, &certVerifyErr) ||
		errors.As(err, &alertErr) {
		return true
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "tls:") ||
		strings.Contains(lower, "x509:") ||
		strings.Contains(lower, "http: server gave http response to https client")
}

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
	if !addr.IsValid() || addr.Zone() != "" {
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
		sixToFourRelayPrefix.Contains(addr) ||
		nat64WellKnownPrefix.Contains(addr) ||
		nat64LocalPrefix.Contains(addr) ||
		discardIPv6Prefix.Contains(addr) ||
		docIPv6Prefix.Contains(addr) ||
		siteLocalIPv6Prefix.Contains(addr) ||
		ipv4CompatIPv6Prefix.Contains(addr) ||
		ipv4TransIPv6Prefix.Contains(addr) ||
		sixToFourPrefix.Contains(addr) ||
		ietfProtoIPv6Prefix.Contains(addr) {
		return true
	}
	return false
}

func validChannelText(raw string, limit int) bool {
	s := strings.TrimSpace(raw)
	return s != "" && len(s) <= limit && strings.IndexFunc(raw, unicode.IsControl) < 0 &&
		strings.IndexFunc(s, unicode.IsSpace) < 0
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
		if !validChannelText(ch.ChatID, maxChatIDLen) {
			return fmt.Errorf("valid telegram chat_id is required")
		}
		if !validChannelText(ch.Secret, maxSecretLen) || strings.ContainsAny(ch.Secret, "/?#\\") {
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

// Send formats and dispatches msg to ch. Any returned error is already sanitized.
func (s *Sender) Send(ctx context.Context, ch Channel, msg Message) error {
	if err := ValidateChannel(ch, s.allowPrivate); err != nil {
		return &deliveryError{
			msg:       SanitizeError(err, ch.Secret, ch.URL),
			transport: isTransportErr(err),
		}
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
		return &deliveryError{
			msg:       SanitizeError(err, ch.Secret, ch.URL),
			transport: isTransportErr(err),
		}
	}
	return nil
}

func renderProgressBar(pct float64) string {
	if math.IsNaN(pct) || math.IsInf(pct, 0) || pct <= 0 {
		return "░░░░░░░░░░"
	}
	if pct > 100 {
		pct = 100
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

// Check syntax separately from the destination policy for each kind of link.
func validURLHost(u *url.URL) bool {
	host := u.Hostname()
	if host == "" || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 {
			return false
		}
	}
	if strings.HasPrefix(u.Host, "[") {
		addr, err := netip.ParseAddr(host)
		return err == nil && addr.Is6()
	}
	return !strings.ContainsAny(host, "[]:")
}

// SanitizeDashboardLink validates an optional dashboard URL for notification links.
// It rejects PocketBase's default localhost/loopback URLs and single-label hostnames
// (which Telegram's HTML parser strips into unclickable plain text).
func SanitizeDashboardLink(raw string) string {
	if !validChannelText(raw, maxURLLen) {
		return ""
	}
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.User != nil || !validURLHost(parsed) {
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
		if addr.Zone() != "" {
			return ""
		}
		addr = addr.Unmap()
		if !addr.IsValid() || addr.IsLoopback() || addr.IsUnspecified() || addr.IsMulticast() {
			return ""
		}
	} else if isNumericIPv4Host(host) || !strings.Contains(host, ".") {
		return ""
	}
	path := strings.TrimRight(parsed.Path, "/")
	if path != parsed.Path {
		parsed.Path = path
		parsed.RawPath = ""
	}
	return parsed.String()
}

func isNumericIPv4Host(host string) bool {
	// Browsers may strip trailing root dots before treating numeric hosts as IPv4.
	host = strings.TrimRight(host, ".")
	parts := strings.Split(host, ".")
	if len(parts) > 4 {
		return false
	}
	for _, part := range parts {
		if part == "" {
			return false
		}
		if strings.HasPrefix(strings.ToLower(part), "0x") {
			if len(part) == 2 {
				return false
			}
			for _, r := range part[2:] {
				if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
					return false
				}
			}
			continue
		}
		for _, r := range part {
			if r < '0' || r > '9' {
				return false
			}
		}
	}
	return true
}

func safeHTTPURL(raw string) string {
	return SanitizeDashboardLink(raw)
}

// url.URL.String leaves Markdown delimiters intact, especially in RawQuery.
var markdownLinkEscaper = strings.NewReplacer("(", "%28", ")", "%29", "\\", "%5C")

func safeMarkdownURL(raw string) string {
	return markdownLinkEscaper.Replace(safeHTTPURL(raw))
}

func dashboardLinkLabel(locale string) string {
	if locale == "en" {
		return "Open TokenPulse Dashboard"
	}
	return "打开 TokenPulse 看板"
}

func messageHeading(msg Message) string {
	if h := strings.TrimSpace(msg.CardTitle); h != "" {
		return h
	}
	return strings.TrimSpace(msg.Title)
}

// SanitizeError removes URLs, secrets, resolver IPs, and excessive length from errors before persisting or returning to UI.
func SanitizeError(err error, secrets ...string) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, ErrBlockedDestination) {
		return ErrBlockedDestination.Error()
	}
	var ue *url.Error
	if errors.As(err, &ue) && errors.Is(ue.Err, ErrBlockedDestination) {
		return ErrBlockedDestination.Error()
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return "target host lookup failed"
	}
	if isTLSError(err) {
		return "tls handshake failed"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "request timed out"
	}
	if ue != nil && ue.Timeout() {
		return "request timed out"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "request timed out"
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		return "connection failed"
	}
	var addrErr *net.AddrError
	if errors.As(err, &addrErr) {
		return "connection failed"
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return "connection failed"
	}

	var msg string
	if ue != nil {
		msg = fmt.Sprintf("%s: %s", strings.ToLower(ue.Op), ue.Err.Error())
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
