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

var feishuHookIDRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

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

// SignFeishu computes the Feishu/Lark custom bot signature:
// base64(HMAC-SHA256(key=timestamp+"\n"+secret, msg="")).
func SignFeishu(secret, timestamp string) string {
	key := timestamp + "\n" + secret
	mac := hmac.New(sha256.New, []byte(key))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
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
	if fsResp.Code == nil && fsResp.StatusCode == nil {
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
