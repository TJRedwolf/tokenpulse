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

const (
	profileCardWidth          = 760
	profileStatsHeight        = 240
	profileHeatmapHeight      = 218
	profileCardFontStack      = "-apple-system, BlinkMacSystemFont, 'Segoe UI', 'PingFang SC', 'Hiragino Sans GB', 'Microsoft YaHei', system-ui, sans-serif"
	profileMonthLabelMinGap   = 36
	profileMonthLabelRightPad = 52
)

type cardPalette struct {
	background, border, ink, muted, accent string
	scale                                  [5]string
}

var (
	profileLightPalette = cardPalette{
		background: "#ffffff",
		border:     "#dfe3e8",
		ink:        "#18181b",
		muted:      "#596473",
		accent:     "#047857",
		scale:      [5]string{"#ebedf0", "#a7f3d0", "#42d9a0", "#10a873", "#047857"},
	}
	profileDarkPalette = cardPalette{
		background: "#111113",
		border:     "#303037",
		ink:        "#fafafa",
		muted:      "#a1a1aa",
		accent:     "#34d399",
		scale:      [5]string{"#27272a", "#064e3b", "#047857", "#10b981", "#6ee7b7"},
	}
)

type profileSVG struct {
	bytes.Buffer
	cardPalette
	chinese bool
	auto    bool
}

func (card *profileSVG) label(zh, en string) string {
	if card.chinese {
		return zh
	}
	return en
}

func (card *profileSVG) classAttr(themeClass string, numeric bool) string {
	var class string
	if card.auto && themeClass != "" {
		class = themeClass
	}
	if numeric {
		if class != "" {
			class += " num"
		} else {
			class = "num"
		}
	}
	if class == "" {
		return ""
	}
	return ` class="` + class + `"`
}

func (card *profileSVG) text(left, baseline, size, weight int, color, themeClass string, numeric bool, anchor, value string) {
	fmt.Fprintf(card, `<text x="%d" y="%d" font-size="%d" font-weight="%d" fill="%s"%s text-anchor="%s">%s</text>`,
		left, baseline, size, weight, color, card.classAttr(themeClass, numeric), anchor, html.EscapeString(value))
}

func (card *profileSVG) writeStyles() {
	if !card.auto {
		card.WriteString(`<style>.num{font-variant-numeric:tabular-nums}</style>`)
		return
	}
	light := profileLightPalette
	dark := profileDarkPalette
	fmt.Fprintf(card, `<style>:root{color-scheme:light dark;--bg:%s;--border:%s;--ink:%s;--muted:%s;--accent:%s;--s0:%s;--s1:%s;--s2:%s;--s3:%s;--s4:%s}@media (prefers-color-scheme:dark){:root{--bg:%s;--border:%s;--ink:%s;--muted:%s;--accent:%s;--s0:%s;--s1:%s;--s2:%s;--s3:%s;--s4:%s}}.num{font-variant-numeric:tabular-nums}.bg{fill:var(--bg);stroke:var(--border)}.divider{stroke:var(--border)}.pulse{stroke:var(--accent)}.ink{fill:var(--ink)}.muted{fill:var(--muted)}.accent{fill:var(--accent)}.s0{fill:var(--s0)}.s1{fill:var(--s1)}.s2{fill:var(--s2)}.s3{fill:var(--s3)}.s4{fill:var(--s4)}</style>`,
		light.background, light.border, light.ink, light.muted, light.accent,
		light.scale[0], light.scale[1], light.scale[2], light.scale[3], light.scale[4],
		dark.background, dark.border, dark.ink, dark.muted, dark.accent,
		dark.scale[0], dark.scale[1], dark.scale[2], dark.scale[3], dark.scale[4],
	)
}

func renderProfileCard(options protocol.ProfileCardQuery, activity profileActivity) []byte {
	card := &profileSVG{
		chinese:     options.Locale == "zh",
		auto:        options.Theme == "auto",
		cardPalette: profileLightPalette,
	}
	if options.Theme == "dark" {
		card.cardPalette = profileDarkPalette
	}
	width, height := profileCardWidth, profileStatsHeight
	title := card.label("个人用量统计", "Personal usage")
	if options.Kind == "heatmap" {
		height = profileHeatmapHeight
		title = card.label("365 天活跃热力图", "365-day activity")
	}
	fmt.Fprintf(card, `<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" viewBox="0 0 %d %d" preserveAspectRatio="xMidYMid meet" role="img" font-family="%s"><title>TokenPulse · %s</title>`,
		width, height, width, height, profileCardFontStack, title)
	card.writeStyles()
	fmt.Fprintf(card, `<rect x="0.5" y="0.5" width="%d" height="%d" rx="16" fill="%s" stroke="%s"%s/>`,
		width-1, height-1, card.background, card.border, card.classAttr("bg", false))
	fmt.Fprintf(card, `<path d="M24 33h6l4-10 6 20 4-10h6" stroke="%s"%s stroke-width="2.5" stroke-linejoin="round" stroke-linecap="round" fill="none"/>`,
		card.accent, card.classAttr("pulse", false))
	card.text(60, 39, 18, 700, card.ink, "ink", false, "start", "TokenPulse")
	card.text(186, 38, 15, 600, card.ink, "ink", false, "start", title)
	end := activity.firstDay.AddDate(0, 0, profileWindowDays-1).Format(time.DateOnly)
	if options.Kind == "heatmap" {
		card.text(width-24, 38, 14, 500, card.muted, "muted", true, "end", activity.firstDay.Format(time.DateOnly)+" – "+end)
		card.heatmap(&activity)
	} else {
		card.text(width-24, 38, 14, 500, card.muted, "muted", true, "end", card.label("截至 ", "As of ")+end)
		card.stats(&activity)
	}
	card.WriteString(`</svg>`)
	return card.Bytes()
}

func (card *profileSVG) stats(activity *profileActivity) {
	card.text(24, 76, 15, 500, card.muted, "muted", false, "start", card.label("累计 Token", "All-time tokens"))
	total := strconv.FormatInt(activity.totalTokens, 10)
	for position := len(total) - 3; position > 0; position -= 3 {
		total = total[:position] + "," + total[position:]
	}
	card.text(24, 120, min(42, 1080/len(total)), 700, card.accent, "accent", true, "start", total)
	fmt.Fprintf(card, `<path d="M24 140H736" stroke="%s"%s/>`, card.border, card.classAttr("divider", false))
	card.text(24, 162, 13, 500, card.muted, "muted", false, "start", card.label("近 365 天 · 试行", "Last 365 days · Trial"))
	metrics := []struct {
		label string
		days  int
	}{
		{card.label("活跃天数", "Active days"), activity.activeDays},
		{card.label("当前连续天数", "Current streak"), activity.currentStreak},
		{card.label("最长连续天数", "Longest streak"), activity.longestStreak},
	}
	for index, metric := range metrics {
		left := 24 + index*240
		card.text(left, 188, 14, 500, card.muted, "muted", false, "start", metric.label)
		card.text(left, 220, 28, 650, card.ink, "ink", true, "start", strconv.Itoa(metric.days))
	}
}

func (card *profileSVG) heatmap(activity *profileActivity) {
	for index, weekday := range []string{card.label("一", "Mon"), card.label("三", "Wed"), card.label("五", "Fri")} {
		card.text(45, 92+index*26, 12, 500, card.muted, "muted", false, "end", weekday)
	}
	peak := slices.Max(activity.days[:])
	firstWeekday := (int(activity.firstDay.Weekday()) + 6) % 7
	lastMonthX := -profileMonthLabelMinGap
	maxMonthX := profileCardWidth - profileMonthLabelRightPad
	for index, tokens := range activity.days {
		cell := firstWeekday + index
		left, top := 54+cell/7*13, 82+cell%7*13
		date := activity.firstDay.AddDate(0, 0, index)
		if date.Day() == 1 {
			labelX := min(left, maxMonthX)
			if labelX-lastMonthX >= profileMonthLabelMinGap {
				month := card.label(fmt.Sprintf("%d月", date.Month()), date.Format("Jan"))
				card.text(labelX, 72, 12, 500, card.muted, "muted", false, "start", month)
				lastMonthX = labelX
			}
		}
		level := 0
		if tokens > 0 {
			level = int(math.Ceil(4 * math.Sqrt(float64(tokens)/float64(peak))))
		}
		fmt.Fprintf(card, `<rect x="%d" y="%d" width="11" height="11" rx="2" fill="%s"%s/>`,
			left, top, card.scale[level], card.classAttr(fmt.Sprintf("s%d", level), false))
	}
	active := fmt.Sprintf(card.label("活跃 %d 天 · 试行", "Active days: %d · Trial"), activity.activeDays)
	card.text(24, 199, 14, 500, card.muted, "muted", true, "start", active)
	card.text(615, 199, 12, 500, card.muted, "muted", false, "end", card.label("少", "Less"))
	for index, color := range card.scale {
		fmt.Fprintf(card, `<rect x="%d" y="189" width="11" height="11" rx="2" fill="%s"%s/>`,
			624+index*13, color, card.classAttr(fmt.Sprintf("s%d", index), false))
	}
	card.text(696, 199, 12, 500, card.muted, "muted", false, "start", card.label("多", "More"))
}
