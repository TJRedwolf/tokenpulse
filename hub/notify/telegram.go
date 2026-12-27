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
	"unicode/utf16"
	"unicode/utf8"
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
	rawBody, _ := io.ReadAll(io.LimitReader(resp.Body, maxTelegramResponseReadBytes))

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
	// Budget visible text in UTF-16 units before escaping, so an entity or
	// closing tag is never split. Only literal formatting tags are passed in.
	remaining := 4096
	write := func(text, tag string) {
		if remaining == 0 {
			return
		}
		for i, r := range text {
			n := utf16.RuneLen(r)
			if n > remaining {
				if remaining == 0 {
					_, size := utf8.DecodeLastRuneInString(text[:i])
					i -= size
				}
				text = text[:i] + "…"
				remaining = 0
				break
			}
			remaining -= n
		}
		escaped := html.EscapeString(text)
		if tag == "" {
			b.WriteString(escaped)
		} else {
			fmt.Fprintf(&b, "<%s>%s</%s>", tag, escaped, tag)
		}
	}
	plain := func(text string) { write(text, "") }
	plain(telegramIcon(msg) + " ")
	write(messageHeading(msg), "b")

	if sub := strings.TrimSpace(msg.Subtitle); sub != "" {
		plain("\n")
		write(sub, "i")
	}

	if msg.ProgressPct != nil {
		pct := *msg.ProgressPct
		plain("\n")
		write(renderProgressBar(pct), "code")
		plain(" ")
		write(fmt.Sprintf("%.1f%%", pct), "b")
		if sub := strings.TrimSpace(msg.ProgressSub); sub != "" {
			plain(" (")
			plain(sub)
			plain(")")
		}
	}

	sep := "："
	if msg.Locale == "en" {
		sep = ": "
	}

	if len(msg.Fields) > 0 {
		plain("\n")
		for _, f := range msg.Fields {
			if remaining == 0 {
				return b.String()
			}
			plain("\n• ")
			plain(f.Label)
			plain(sep)
			if f.Code {
				write(f.Value, "code")
			} else {
				plain(f.Value)
			}
		}
	} else if len(msg.Lines) > 0 {
		plain("\n")
		for _, line := range msg.Lines {
			if remaining == 0 {
				return b.String()
			}
			if line == "" {
				continue
			}
			plain("\n")
			plain(line)
		}
	}

	for _, sec := range msg.Sections {
		if len(sec.Items) == 0 {
			continue
		}
		plain("\n\n")
		write(sec.Title, "b")
		for idx, item := range sec.Items {
			if remaining == 0 {
				return b.String()
			}
			plain(fmt.Sprintf("\n%d. ", idx+1))
			write(item.Name, "code")
			if item.Value != "" {
				plain(" — ")
				write(item.Value, "code")
			}
		}
	}

	if note := strings.TrimSpace(msg.Note); note != "" {
		plain("\n\n")
		write(note, "i")
	}

	label := dashboardLinkLabel(msg.Locale) + " →"
	if link := safeHTTPURL(msg.Link); link != "" && remaining >= 2+utf8.RuneCountInString(label) {
		b.WriteString("\n\n<a href=\"")
		b.WriteString(html.EscapeString(link))
		b.WriteString("\">")
		b.WriteString(html.EscapeString(label))
		b.WriteString("</a>")
	}

	return b.String()
}
