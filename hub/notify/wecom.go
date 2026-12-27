package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

var wecomKeyRE = regexp.MustCompile(`^[A-Za-z0-9_-]{8,128}$`)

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

	if link := safeMarkdownURL(msg.Link); link != "" {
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
