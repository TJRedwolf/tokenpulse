package api

import (
	"bytes"
	"fmt"
	"html"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

const (
	profileCardWidth          = 760
	profileStatsHeight        = 240
	profileHeatmapHeight      = 218
	profileTrendHeight        = 236
	profileBreakdownHeight    = 236
	profileTrendDays          = 30
	profileCardFontStack      = "-apple-system, BlinkMacSystemFont, 'Segoe UI', 'PingFang SC', 'Hiragino Sans GB', 'Microsoft YaHei', system-ui, sans-serif"
	profileMonthLabelMinGap   = 36
	profileMonthLabelRightPad = 52
)

type cardPalette struct {
	background, border, ink, muted, accent string
	scale                                  [5]string
	series                                 [6]string
}

var (
	profileLightPalette = cardPalette{
		background: "#ffffff",
		border:     "#dfe3e8",
		ink:        "#18181b",
		muted:      "#596473",
		accent:     "#047857",
		scale:      [5]string{"#ebedf0", "#a7f3d0", "#42d9a0", "#10a873", "#047857"},
		series:     [6]string{"#059669", "#2563eb", "#d97706", "#7c3aed", "#db2777", "#94a3b8"},
	}
	profileDarkPalette = cardPalette{
		background: "#111113",
		border:     "#303037",
		ink:        "#fafafa",
		muted:      "#a1a1aa",
		accent:     "#34d399",
		scale:      [5]string{"#27272a", "#064e3b", "#047857", "#10b981", "#6ee7b7"},
		series:     [6]string{"#34d399", "#60a5fa", "#fbbf24", "#a78bfa", "#f472b6", "#71717a"},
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
	fmt.Fprintf(card, `<style>:root{color-scheme:light dark;--bg:%s;--border:%s;--ink:%s;--muted:%s;--accent:%s;--s0:%s;--s1:%s;--s2:%s;--s3:%s;--s4:%s;--c0:%s;--c1:%s;--c2:%s;--c3:%s;--c4:%s;--c5:%s}@media (prefers-color-scheme:dark){:root{--bg:%s;--border:%s;--ink:%s;--muted:%s;--accent:%s;--s0:%s;--s1:%s;--s2:%s;--s3:%s;--s4:%s;--c0:%s;--c1:%s;--c2:%s;--c3:%s;--c4:%s;--c5:%s}}.num{font-variant-numeric:tabular-nums}.bg-fill{fill:var(--bg)}.bg-stroke{stroke:var(--border)}.divider{stroke:var(--border)}.pulse{stroke:var(--accent)}.ink{fill:var(--ink)}.muted{fill:var(--muted)}.accent{fill:var(--accent)}.s0{fill:var(--s0)}.s1{fill:var(--s1)}.s2{fill:var(--s2)}.s3{fill:var(--s3)}.s4{fill:var(--s4)}.c0{fill:var(--c0)}.c1{fill:var(--c1)}.c2{fill:var(--c2)}.c3{fill:var(--c3)}.c4{fill:var(--c4)}.c5{fill:var(--c5)}</style>`,
		light.background, light.border, light.ink, light.muted, light.accent,
		light.scale[0], light.scale[1], light.scale[2], light.scale[3], light.scale[4],
		light.series[0], light.series[1], light.series[2], light.series[3], light.series[4], light.series[5],
		dark.background, dark.border, dark.ink, dark.muted, dark.accent,
		dark.scale[0], dark.scale[1], dark.scale[2], dark.scale[3], dark.scale[4],
		dark.series[0], dark.series[1], dark.series[2], dark.series[3], dark.series[4], dark.series[5],
	)
}

func newProfileSVG(options protocol.ProfileCardQuery) *profileSVG {
	card := &profileSVG{
		chinese:     options.Locale == "zh",
		auto:        options.Theme == "auto",
		cardPalette: profileLightPalette,
	}
	if options.Theme == "dark" {
		card.cardPalette = profileDarkPalette
	}
	return card
}

func (card *profileSVG) startCard(width, height int, title, rightMeta string, options protocol.ProfileCardQuery) {
	fmt.Fprintf(card, `<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" viewBox="0 0 %d %d" preserveAspectRatio="xMidYMid meet" role="img" font-family="%s"><title>TokenPulse · %s</title>`,
		width, height, width, height, profileCardFontStack, html.EscapeString(title))
	card.writeStyles()
	bgFill := card.background
	bgStroke := card.border
	var bgClasses []string
	if options.TransparentBg {
		bgFill = "none"
	} else {
		bgClasses = append(bgClasses, "bg-fill")
	}
	if options.HideBorder {
		bgStroke = "none"
	} else {
		bgClasses = append(bgClasses, "bg-stroke")
	}
	fmt.Fprintf(card, `<rect x="0.5" y="0.5" width="%d" height="%d" rx="16" fill="%s" stroke="%s"%s/>`,
		width-1, height-1, bgFill, bgStroke, card.classAttr(strings.Join(bgClasses, " "), false))
	fmt.Fprintf(card, `<g transform="translate(24,21)"><rect x="1" y="1" width="22" height="22" rx="6" fill="#18181b" stroke="#3f3f46" stroke-width="1.25"/><path d="M5 12.5H8.2L10.4 7.6L13.6 16.4L15.6 12.5H19" stroke="#10b981" stroke-width="2.1" stroke-linejoin="round" stroke-linecap="round" fill="none"/><circle cx="10.4" cy="7.6" r="1.3" fill="#6ee7b7"/></g>`)
	card.text(56, 39, 18, 700, card.ink, "ink", false, "start", "TokenPulse")
	card.text(182, 38, 15, 600, card.ink, "ink", false, "start", title)
	card.text(width-24, 38, 14, 500, card.muted, "muted", true, "end", rightMeta)
}

func formatIntWithCommas(value int64) string {
	s := strconv.FormatInt(value, 10)
	for position := len(s) - 3; position > 0; position -= 3 {
		s = s[:position] + "," + s[position:]
	}
	return s
}

func formatCompactTokens(value int64) string {
	if value >= 999_995_000 {
		return fmt.Sprintf("%.2fB", float64(value)/1_000_000_000)
	}
	if value >= 999_950 {
		return fmt.Sprintf("%.2fM", float64(value)/1_000_000)
	}
	if value >= 1_000 {
		return fmt.Sprintf("%.1fK", float64(value)/1_000)
	}
	return strconv.FormatInt(value, 10)
}

func formatProfileUSD(cost float64) string {
	if cost <= 0 || math.IsNaN(cost) || math.IsInf(cost, 0) {
		return "$0.00"
	}
	if cost < 0.01 {
		return fmt.Sprintf("$%.4f", cost)
	}
	rounded := math.Round(cost*100) / 100
	whole := int64(rounded)
	cents := int64(math.Round((rounded - float64(whole)) * 100))
	if cents >= 100 {
		whole++
		cents -= 100
	}
	return fmt.Sprintf("$%s.%02d", formatIntWithCommas(whole), cents)
}

func truncateSVGLabel(raw string, maxUnits int) string {
	var b strings.Builder
	units := 0
	for _, r := range raw {
		step := 1
		if r > 0x7f {
			step = 2
		}
		if units+step > maxUnits {
			return b.String() + "…"
		}
		b.WriteRune(r)
		units += step
	}
	return raw
}

func renderProfileCard(options protocol.ProfileCardQuery, activity profileActivity) []byte {
	card := newProfileSVG(options)
	end := activity.firstDay.AddDate(0, 0, profileWindowDays-1)
	endStr := end.Format(time.DateOnly)
	switch options.Kind {
	case "heatmap":
		title := card.label("365 天活跃热力图", "365-day activity")
		card.startCard(profileCardWidth, profileHeatmapHeight, title, activity.firstDay.Format(time.DateOnly)+" – "+endStr, options)
		card.heatmap(&activity)
	case "trend":
		title := card.label("近 30 天用量趋势", "30-day usage trend")
		start30 := activity.firstDay.AddDate(0, 0, profileWindowDays-profileTrendDays)
		card.startCard(profileCardWidth, profileTrendHeight, title, start30.Format(time.DateOnly)+" – "+endStr, options)
		card.trend(&activity, start30)
	default:
		title := card.label("个人用量统计", "Personal usage")
		card.startCard(profileCardWidth, profileStatsHeight, title, card.label("截至 ", "As of ")+endStr, options)
		card.stats(&activity, options.ShowCost)
	}
	card.WriteString(`</svg>`)
	return card.Bytes()
}

func renderProfileBreakdownCard(options protocol.ProfileCardQuery, breakdown profileBreakdown) []byte {
	card := newProfileSVG(options)
	title := card.label("常用 AI 工具", "Top AI tools")
	if options.Kind == "models" {
		title = card.label("常用模型", "Top AI models")
	}
	periodLabel := card.label("全部时间", "All time")
	switch options.Range {
	case "365d":
		periodLabel = card.label("近 365 天", "Last 365 days")
	case "30d":
		periodLabel = card.label("近 30 天", "Last 30 days")
	}
	rightMeta := periodLabel + " · " + card.label("截至 ", "As of ") + breakdown.endDate.Format(time.DateOnly)
	card.startCard(profileCardWidth, profileBreakdownHeight, title, rightMeta, options)
	card.breakdown(&breakdown)
	card.WriteString(`</svg>`)
	return card.Bytes()
}

func (card *profileSVG) stats(activity *profileActivity, showCost bool) {
	card.text(24, 76, 15, 500, card.muted, "muted", false, "start", card.label("累计 Token", "All-time tokens"))
	total := formatIntWithCommas(activity.totalTokens)
	maxFontSpan := 1080
	if showCost {
		maxFontSpan = 720
	}
	card.text(24, 120, min(42, maxFontSpan/len(total)), 700, card.accent, "accent", true, "start", total)
	if showCost {
		costText := formatProfileUSD(activity.totalCostUSD)
		card.text(504, 76, 15, 500, card.muted, "muted", false, "start", card.label("估算费用", "Est. cost"))
		card.text(504, 120, min(36, 380/len(costText)), 700, card.ink, "ink", true, "start", costText)
	}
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

func (card *profileSVG) trend(activity *profileActivity, startDay time.Time) {
	days := activity.days[profileWindowDays-profileTrendDays:]
	var total, peak int64
	peakIdx := -1
	for i, tokens := range days {
		total += tokens
		if tokens > peak {
			peak = tokens
			peakIdx = i
		}
	}
	avg := (total + profileTrendDays/2) / profileTrendDays

	card.text(24, 72, 13, 500, card.muted, "muted", false, "start", card.label("近 30 天总计", "30-day total"))
	card.text(24, 96, 20, 700, card.accent, "accent", true, "start", formatCompactTokens(total))

	card.text(264, 72, 13, 500, card.muted, "muted", false, "start", card.label("日均用量", "Daily average"))
	card.text(264, 96, 20, 650, card.ink, "ink", true, "start", formatCompactTokens(avg))

	card.text(504, 72, 13, 500, card.muted, "muted", false, "start", card.label("单日峰值", "Daily peak"))
	peakText := "0"
	if peak > 0 && peakIdx >= 0 {
		peakDate := startDay.AddDate(0, 0, peakIdx).Format("01-02")
		peakText = fmt.Sprintf("%s (%s)", formatCompactTokens(peak), peakDate)
	}
	card.text(504, 96, 20, 650, card.ink, "ink", true, "start", peakText)

	const baselineY = 198
	const maxBarH = 80
	fmt.Fprintf(card, `<path d="M24 158H736" stroke="%s"%s stroke-dasharray="3 4" opacity="0.5"/>`, card.border, card.classAttr("divider", false))
	fmt.Fprintf(card, `<path d="M24 %dH736" stroke="%s"%s/>`, baselineY, card.border, card.classAttr("divider", false))

	for i, tokens := range days {
		x := 24 + i*24
		if tokens <= 0 || peak <= 0 {
			fmt.Fprintf(card, `<rect x="%d" y="%d" width="16" height="2" rx="1" fill="%s"%s/>`,
				x, baselineY-2, card.scale[0], card.classAttr("s0", false))
			continue
		}
		h := max(4, int(math.Round(float64(tokens)/float64(peak)*maxBarH)))
		fill := card.scale[2]
		cls := "s2"
		if tokens == peak {
			fill = card.accent
			cls = "accent"
		}
		fmt.Fprintf(card, `<rect x="%d" y="%d" width="16" height="%d" rx="3" fill="%s"%s/>`,
			x, baselineY-h, h, fill, card.classAttr(cls, false))
	}

	card.text(24, 218, 12, 500, card.muted, "muted", true, "start", startDay.Format("01-02"))
	card.text(380, 218, 12, 500, card.muted, "muted", true, "middle", startDay.AddDate(0, 0, 14).Format("01-02"))
	card.text(736, 218, 12, 500, card.muted, "muted", true, "end", startDay.AddDate(0, 0, profileTrendDays-1).Format("01-02"))
}

func (card *profileSVG) breakdown(breakdown *profileBreakdown) {
	if breakdown.totalTokens <= 0 || len(breakdown.items) == 0 {
		card.text(profileCardWidth/2, 142, 14, 500, card.muted, "muted", false, "middle",
			card.label("该周期暂无用量记录", "No usage recorded in this period"))
		return
	}

	const barX = 24
	const barY = 66
	const barW = 712
	const barH = 12
	card.WriteString(`<defs><clipPath id="tp-bar-clip"><rect x="24" y="66" width="712" height="12" rx="6"/></clipPath></defs>`)
	card.WriteString(`<g clip-path="url(#tp-bar-clip)">`)
	cursorX := barX
	for i, item := range breakdown.items {
		colorIdx := min(i, len(card.series)-1)
		if item.Other {
			colorIdx = len(card.series) - 1
		}
		var segW int
		if i == len(breakdown.items)-1 {
			segW = barX + barW - cursorX
		} else {
			share := float64(item.Tokens) / float64(breakdown.totalTokens)
			remaining := (len(breakdown.items) - 1 - i) * 4
			maxAllowed := barX + barW - cursorX - remaining
			segW = max(4, min(maxAllowed, int(math.Round(share*barW))))
		}
		if segW > 0 {
			fmt.Fprintf(card, `<rect x="%d" y="%d" width="%d" height="%d" fill="%s"%s/>`,
				cursorX, barY, segW, barH, card.series[colorIdx], card.classAttr(fmt.Sprintf("c%d", colorIdx), false))
			cursorX += segW
		}
	}
	card.WriteString(`</g>`)

	for i, item := range breakdown.items {
		colorIdx := min(i, len(card.series)-1)
		if item.Other {
			colorIdx = len(card.series) - 1
		}
		col := i % 2
		row := i / 2
		colLeft := 24 + col*372
		colRight := colLeft + 340
		rowY := 112 + row*36

		fmt.Fprintf(card, `<circle cx="%d" cy="%d" r="5" fill="%s"%s/>`,
			colLeft+5, rowY-4, card.series[colorIdx], card.classAttr(fmt.Sprintf("c%d", colorIdx), false))
		name := item.Name
		if item.Other {
			name = card.label("其他", "Other")
		}
		card.text(colLeft+18, rowY, 14, 600, card.ink, "ink", false, "start", truncateSVGLabel(name, 22))
		pct := float64(item.Tokens) * 100 / float64(breakdown.totalTokens)
		stats := fmt.Sprintf("%.1f%% · %s", pct, formatCompactTokens(item.Tokens))
		card.text(colRight, rowY, 13, 500, card.muted, "muted", true, "end", stats)
	}

	summary := fmt.Sprintf(card.label("合计 %s Token", "Total %s tokens"), formatIntWithCommas(breakdown.totalTokens))
	card.text(24, 218, 13, 500, card.muted, "muted", true, "start", summary)
}
