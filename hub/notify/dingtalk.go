package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

var dingTalkTokenRE = regexp.MustCompile(`^[A-Za-z0-9_-]{16,128}$`)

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
	if parsed.Fragment != "" || strings.Contains(trimmed, "#") {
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

// SignDingTalk computes the DingTalk custom robot signature:
// base64(HMAC-SHA256(key=secret, msg=timestampMs+"\n"+secret)).
func SignDingTalk(secret, timestampMs string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestampMs + "\n" + secret))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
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

	if link := safeMarkdownURL(msg.Link); link != "" {
		fmt.Fprintf(&b, "\n\n[%s](%s)", escapeFeishuMD(dashboardLinkLabel(msg.Locale)), link)
	}
	return b.String()
}

func (s *Sender) sendDingTalk(ctx context.Context, ch Channel, msg Message) error {
	now := s.now().UTC()
	endpointURL, err := validateDingTalkURL(ch.URL)
	if err != nil {
		return err
	}
	if ch.Secret != "" {
		tsMs := strconv.FormatInt(now.UnixMilli(), 10)
		sig := SignDingTalk(ch.Secret, tsMs)
		q := endpointURL.Query()
		q.Set("timestamp", tsMs)
		q.Set("sign", sig)
		endpointURL.RawQuery = q.Encode()
	}
	endpoint := endpointURL.String()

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
