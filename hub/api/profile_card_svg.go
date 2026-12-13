package api

import (
	"bytes"
	"fmt"
	"html"
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

type cardPalette struct {
	background, border, ink, muted, accent string
	scale                                  [5]string
}

type profileSVG struct {
	bytes.Buffer
	cardPalette
	chinese bool
}

func (card *profileSVG) label(zh, en string) string {
	if card.chinese {
		return zh
	}
	return en
}

func (card *profileSVG) text(left, baseline, size, weight int, color, anchor, value string) {
	fmt.Fprintf(card, `<text x="%d" y="%d" font-size="%d" font-weight="%d" fill="%s" text-anchor="%s">%s</text>`,
		left, baseline, size, weight, color, anchor, html.EscapeString(value))
}

func renderProfileCard(options protocol.ProfileCardQuery, activity profileActivity) []byte {
	card := &profileSVG{chinese: options.Locale == "zh"}
	card.cardPalette = cardPalette{
		"#ffffff", "#dfe3e8", "#18181b", "#596473", "#047857",
		[5]string{"#ebedf0", "#a7f3d0", "#42d9a0", "#10a873", "#047857"},
	}
	if options.Theme == "dark" {
		card.cardPalette = cardPalette{
			"#111113", "#303037", "#fafafa", "#a1a1aa", "#34d399",
			[5]string{"#27272a", "#064e3b", "#047857", "#10b981", "#6ee7b7"},
		}
	}
	width, height := 560, 240
	title := card.label("个人用量统计", "Personal usage")
	if options.Kind == "heatmap" {
		width, height = 760, 218
		title = card.label("365 天活跃热力图", "365-day activity")
	}
	fmt.Fprintf(card, `<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" viewBox="0 0 %d %d" role="img" font-family="system-ui, sans-serif"><title>TokenPulse · %s</title>`, width, height, width, height, title)
	fmt.Fprintf(card, `<rect x="0.5" y="0.5" width="%d" height="%d" rx="16" fill="%s" stroke="%s"/>`, width-1, height-1, card.background, card.border)
	fmt.Fprintf(card, `<path d="M24 33h6l4-10 6 20 4-10h6" stroke="%s" stroke-width="2.5" stroke-linejoin="round" stroke-linecap="round" fill="none"/>`, card.accent)
	card.text(60, 39, 18, 700, card.ink, "start", "TokenPulse")
	end := activity.firstDay.AddDate(0, 0, profileWindowDays-1).Format(time.DateOnly)
	if options.Kind == "heatmap" {
		card.text(186, 38, 15, 600, card.ink, "start", title)
		card.text(width-24, 38, 14, 500, card.muted, "end", activity.firstDay.Format(time.DateOnly)+" – "+end)
		card.heatmap(&activity)
	} else {
		card.text(width-24, 38, 14, 500, card.muted, "end", card.label("截至 ", "As of ")+end)
		card.stats(&activity)
	}
	card.WriteString(`</svg>`)
	return card.Bytes()
}

func (card *profileSVG) stats(activity *profileActivity) {
	card.text(24, 78, 15, 500, card.muted, "start", card.label("累计 Token", "All-time tokens"))
	total := strconv.FormatInt(activity.totalTokens, 10)
	for position := len(total) - 3; position > 0; position -= 3 {
		total = total[:position] + "," + total[position:]
	}
	card.text(22, 122, min(42, 760/len(total)), 700, card.accent, "start", total)
	card.text(24, 154, 13, 500, card.muted, "start", card.label("近 365 天 · 试行", "Last 365 days · Trial"))
	fmt.Fprintf(card, `<path d="M174 150H536" stroke="%s"/>`, card.border)
	metrics := []struct {
		label string
		days  int
	}{
		{card.label("活跃天数", "Active days"), activity.activeDays},
		{card.label("当前连续天数", "Current streak"), activity.currentStreak},
		{card.label("最长连续天数", "Longest streak"), activity.longestStreak},
	}
	for index, metric := range metrics {
		left := 24 + index*180
		card.text(left, 184, 15, 500, card.muted, "start", metric.label)
		card.text(left, 218, 28, 650, card.ink, "start", strconv.Itoa(metric.days))
	}
}

func (card *profileSVG) heatmap(activity *profileActivity) {
	for index, weekday := range []string{card.label("一", "Mon"), card.label("三", "Wed"), card.label("五", "Fri")} {
		card.text(45, 92+index*26, 12, 500, card.muted, "end", weekday)
	}
	peak := slices.Max(activity.days[:])
	firstWeekday := (int(activity.firstDay.Weekday()) + 6) % 7
	for index, tokens := range activity.days {
		cell := firstWeekday + index
		left, top := 54+cell/7*13, 82+cell%7*13
		date := activity.firstDay.AddDate(0, 0, index)
		if date.Day() == 1 {
			month := card.label(fmt.Sprintf("%d月", date.Month()), date.Format("Jan"))
			card.text(min(left, 710), 72, 12, 500, card.muted, "start", month)
		}
		level := 0
		if tokens > 0 {
			level = int(math.Ceil(4 * math.Sqrt(float64(tokens)/float64(peak))))
		}
		fmt.Fprintf(card, `<rect x="%d" y="%d" width="11" height="11" rx="2" fill="%s"/>`, left, top, card.scale[level])
	}
	active := fmt.Sprintf(card.label("活跃 %d 天 · 试行", "Active days: %d · Trial"), activity.activeDays)
	card.text(24, 199, 14, 500, card.muted, "start", active)
	card.text(615, 199, 12, 500, card.muted, "end", card.label("少", "Less"))
	for index, color := range card.scale {
		fmt.Fprintf(card, `<rect x="%d" y="189" width="11" height="11" rx="2" fill="%s"/>`, 624+index*13, color)
	}
	card.text(696, 199, 12, 500, card.muted, "start", card.label("多", "More"))
}
