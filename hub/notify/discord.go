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
	"time"
)

var (
	discordIDRE    = regexp.MustCompile(`^[0-9]{15,24}$`)
	discordTokenRE = regexp.MustCompile(`^[A-Za-z0-9_-]{20,128}$`)
)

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
