package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"strings"
)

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
