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
	"unicode"

	"github.com/TJRedwolf/tokenpulse/shared/protocol"
)

const (
	profileCardWidth          = 760
	profileStatsHeight        = 294
	profileStatsCompactHeight = 224
	profileHeatmapHeight      = 216
	profileHeatmapCompactH    = 192
	profileTrendHeight        = 254
	profileTrendCompactHeight = 216
	profileOverviewHeight     = 442
	profileOverviewCompactH   = 296
	profileBadgeHeight        = 28
	profileBadgeCompactHeight = 22
	profileTrendDays          = 30
	profileCardFontStack      = "-apple-system, BlinkMacSystemFont, 'Segoe UI', 'PingFang SC', 'Hiragino Sans GB', 'Microsoft YaHei', system-ui, sans-serif"
	profileMonthLabelMinGap   = 36
	profileMonthLabelRightPad = 52
)

type profileSVG struct {
	bytes.Buffer
	cardPalette
	lightPalette  cardPalette
	darkPalette   cardPalette
	chinese       bool
	auto          bool
	compact       bool
	transparentBg bool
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

func (card *profileSVG) surfaceRect(x, y, w, h, rx int) {
	fill := card.surface
	cls := "surface-fill surface-stroke"
	if card.transparentBg {
		fill = "none"
		cls = "surface-stroke"
	}
	fmt.Fprintf(card, `<rect x="%d" y="%d" width="%d" height="%d" rx="%d" fill="%s" stroke="%s"%s/>`,
		x, y, w, h, rx, fill, card.surfaceBorder, card.classAttr(cls, false))
}

func (card *profileSVG) writeStyles() {
	if !card.auto {
		card.WriteString(`<style>.num{font-variant-numeric:tabular-nums}</style>`)
		return
	}
	l := card.lightPalette
	d := card.darkPalette
	fmt.Fprintf(card, `<style>:root{color-scheme:light dark;--bg:%s;--surface:%s;--border:%s;--sborder:%s;--track:%s;--ink:%s;--muted:%s;--accent:%s;--aink:%s;--blbg:%s;--blink:%s;--s0:%s;--s1:%s;--s2:%s;--s3:%s;--s4:%s;--c0:%s;--c1:%s;--c2:%s;--c3:%s;--c4:%s;--c5:%s;--m0:%s;--m1:%s;--m2:%s;--m3:%s}@media (prefers-color-scheme:dark){:root{--bg:%s;--surface:%s;--border:%s;--sborder:%s;--track:%s;--ink:%s;--muted:%s;--accent:%s;--aink:%s;--blbg:%s;--blink:%s;--s0:%s;--s1:%s;--s2:%s;--s3:%s;--s4:%s;--c0:%s;--c1:%s;--c2:%s;--c3:%s;--c4:%s;--c5:%s;--m0:%s;--m1:%s;--m2:%s;--m3:%s}}.num{font-variant-numeric:tabular-nums}.bg-fill{fill:var(--bg)}.bg-stroke{stroke:var(--border)}.surface-fill{fill:var(--surface)}.surface-stroke{stroke:var(--sborder)}.track-fill{fill:var(--track)}.divider{stroke:var(--border)}.accent-stroke{stroke:var(--accent)}.ink{fill:var(--ink)}.muted{fill:var(--muted)}.icon-ink{color:var(--ink)}.icon-muted{color:var(--muted)}.accent{fill:var(--accent)}.accent-ink{fill:var(--aink)}.blbg{fill:var(--blbg)}.blink{fill:var(--blink)}.s0{fill:var(--s0)}.s1{fill:var(--s1)}.s2{fill:var(--s2)}.s3{fill:var(--s3)}.s4{fill:var(--s4)}.c0{fill:var(--c0)}.c1{fill:var(--c1)}.c2{fill:var(--c2)}.c3{fill:var(--c3)}.c4{fill:var(--c4)}.c5{fill:var(--c5)}.m0{fill:var(--m0)}.m1{fill:var(--m1)}.m2{fill:var(--m2)}.m3{fill:var(--m3)}</style>`,
		l.background, l.surface, l.border, l.surfaceBorder, l.track, l.ink, l.muted, l.accent, l.accentInk, l.badgeLeftBg, l.badgeLeftInk,
		l.scale[0], l.scale[1], l.scale[2], l.scale[3], l.scale[4],
		l.series[0], l.series[1], l.series[2], l.series[3], l.series[4], l.series[5],
		l.composition[0], l.composition[1], l.composition[2], l.composition[3],
		d.background, d.surface, d.border, d.surfaceBorder, d.track, d.ink, d.muted, d.accent, d.accentInk, d.badgeLeftBg, d.badgeLeftInk,
		d.scale[0], d.scale[1], d.scale[2], d.scale[3], d.scale[4],
		d.series[0], d.series[1], d.series[2], d.series[3], d.series[4], d.series[5],
		d.composition[0], d.composition[1], d.composition[2], d.composition[3],
	)
}

func newProfileSVG(options protocol.ProfileCardQuery) *profileSVG {
	light, dark := resolveCardPalettes(options.Skin, options.Accent)
	card := &profileSVG{
		chinese:       options.Locale == "zh",
		auto:          options.Theme == "auto",
		compact:       options.Compact,
		transparentBg: options.TransparentBg,
		lightPalette:  light,
		darkPalette:   dark,
		cardPalette:   light,
	}
	if options.Theme == "dark" {
		card.cardPalette = dark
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

	logoY := 16
	textY := 32
	dividerY := 50
	if card.compact {
		logoY = 12
		textY = 28
		dividerY = 42
	}
	fmt.Fprintf(card, `<g transform="translate(24,%d)"><rect x="1" y="1" width="20" height="20" rx="5.5" fill="#18181b" stroke="#3f3f46" stroke-width="1.25"/><path d="M4.8 11.5H7.6L9.6 7L12.4 15L14.3 11.5H17.2" stroke="%s" stroke-width="2" stroke-linejoin="round" stroke-linecap="round" fill="none"%s/><circle cx="9.6" cy="7" r="1.2" fill="%s"%s/></g>`,
		logoY, card.accent, card.classAttr("accent-stroke", false), card.accent, card.classAttr("accent", false))
	card.text(54, textY, 16, 700, card.ink, "ink", false, "start", "TokenPulse")
	fmt.Fprintf(card, `<line x1="152" y1="%d" x2="152" y2="%d" stroke="%s"%s opacity="0.7"/>`,
		textY-12, textY+2, card.border, card.classAttr("divider", false))
	card.text(164, textY, 14, 600, card.muted, "muted", false, "start", title)
	card.text(width-24, textY, 12, 500, card.muted, "muted", true, "end", rightMeta)
	fmt.Fprintf(card, `<path d="M24 %dH%d" stroke="%s"%s opacity="0.65"/>`,
		dividerY, width-24, card.border, card.classAttr("divider", false))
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

func formatUSDDisplay(cost float64) string {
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

func formatProfileUSD(cost float64) string {
	return formatUSDDisplay(cost)
}

func formatProfileCost(cost float64, unavailable bool) string {
	if unavailable {
		return "—"
	}
	return formatUSDDisplay(cost)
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

func estimateTextWidthPx(raw string, fontSize int) int {
	var units float64
	for _, r := range raw {
		switch {
		case r > 0x7f:
			units += 1.02
		case r == ' ' || r == '.' || r == ':' || r == ',' || r == '!' || r == 'i' || r == 'l' || r == 'I' || r == '|':
			units += 0.34
		case r == 'm' || r == 'w' || r == 'M' || r == 'W' || r == '%':
			units += 0.82
		case unicode.IsUpper(r):
			units += 0.68
		case unicode.IsDigit(r):
			units += 0.62
		default:
			units += 0.56
		}
	}
	return int(math.Ceil(units * float64(fontSize)))
}

func periodDisplayLabel(card *profileSVG, period string) string {
	switch period {
	case "365d":
		return card.label("近 365 天", "Last 365 days")
	case "30d":
		return card.label("近 30 天", "Last 30 days")
	default:
		return card.label("全部时间", "All time")
	}
}

func breakdownCardHeight(itemCount int, compact bool) int {
	if itemCount <= 0 {
		if compact {
			return 132
		}
		return 152
	}
	if compact {
		return 82 + itemCount*24 + 28
	}
	return 98 + itemCount*30 + 34
}

func renderProfileCard(options protocol.ProfileCardQuery, activity profileActivity) []byte {
	card := newProfileSVG(options)
	end := activity.firstDay.AddDate(0, 0, profileWindowDays-1)
	endStr := end.Format(time.DateOnly)
	switch options.Kind {
	case "heatmap":
		title := card.label("365 天活跃热力图", "365-day activity")
		height := profileHeatmapHeight
		if card.compact {
			height = profileHeatmapCompactH
		}
		card.startCard(profileCardWidth, height, title, activity.firstDay.Format(time.DateOnly)+" – "+endStr, options)
		card.heatmap(&activity)
	case "trend":
		title := card.label("近 30 天用量趋势", "30-day usage trend")
		height := profileTrendHeight
		if card.compact {
			height = profileTrendCompactHeight
		}
		start30 := activity.firstDay.AddDate(0, 0, profileWindowDays-profileTrendDays)
		card.startCard(profileCardWidth, height, title, start30.Format(time.DateOnly)+" – "+endStr, options)
		card.trend(&activity, start30)
	default:
		title := card.label("个人用量统计", "Personal usage")
		height := profileStatsHeight
		if card.compact {
			height = profileStatsCompactHeight
		}
		card.startCard(profileCardWidth, height, title, card.label("截至 ", "As of ")+endStr, options)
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
	periodLabel := periodDisplayLabel(card, options.Range)
	rightMeta := periodLabel + " · " + card.label("截至 ", "As of ") + breakdown.endDate.Format(time.DateOnly)
	height := breakdownCardHeight(len(breakdown.items), card.compact)
	card.startCard(profileCardWidth, height, title, rightMeta, options)
	card.breakdown(options.Kind, &breakdown)
	card.WriteString(`</svg>`)
	return card.Bytes()
}

func renderProfileOverviewCard(options protocol.ProfileCardQuery, activity profileActivity, breakdown profileBreakdown) []byte {
	card := newProfileSVG(options)
	end := activity.firstDay.AddDate(0, 0, profileWindowDays-1)
	title := card.label("综合用量总览", "Usage overview")
	height := profileOverviewHeight
	if card.compact {
		height = profileOverviewCompactH
	}
	card.startCard(profileCardWidth, height, title, card.label("截至 ", "As of ")+end.Format(time.DateOnly), options)
	card.overview(&activity, &breakdown, options.Range, options.ShowCost)
	card.WriteString(`</svg>`)
	return card.Bytes()
}

func renderProfileBadgeCard(options protocol.ProfileCardQuery, activity profileActivity) []byte {
	card := newProfileSVG(options)
	var leftText, rightText string
	switch options.Metric {
	case "30d":
		leftText = card.label("近 30 天", "TokenPulse 30d")
		rightText = formatCompactTokens(activity.last30DaysTokens())
	case "streak":
		leftText = card.label("连续活跃", "AI Streak")
		rightText = fmt.Sprintf(card.label("%d 天", "%dd"), activity.currentStreak)
	case "active":
		leftText = card.label("年度活跃", "Active Days")
		rightText = fmt.Sprintf(card.label("%d 天", "%d/365"), activity.activeDays)
	default:
		leftText = "TokenPulse"
		rightText = formatCompactTokens(activity.totalTokens) + card.label(" Token", " tokens")
	}

	height := profileBadgeHeight
	fontSize := 12
	padX := 10
	iconBlock := 22
	textBaseline := 18
	rx := 6
	if card.compact {
		height = profileBadgeCompactHeight
		fontSize = 11
		padX = 8
		iconBlock = 18
		textBaseline = 15
		rx = 5
	}

	leftTextW := estimateTextWidthPx(leftText, fontSize)
	rightTextW := estimateTextWidthPx(rightText, fontSize)
	leftW := iconBlock + leftTextW + padX
	rightW := padX + rightTextW + padX
	totalW := leftW + rightW

	title := leftText + ": " + rightText
	fmt.Fprintf(card, `<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" viewBox="0 0 %d %d" preserveAspectRatio="xMidYMid meet" role="img" font-family="%s"><title>%s</title>`,
		totalW, height, totalW, height, profileCardFontStack, html.EscapeString(title))
	card.writeStyles()

	clipID := "tp-badge-clip"
	fmt.Fprintf(card, `<defs><clipPath id="%s"><rect width="%d" height="%d" rx="%d"/></clipPath></defs>`, clipID, totalW, height, rx)
	fmt.Fprintf(card, `<g clip-path="url(#%s)">`, clipID)
	if !options.TransparentBg {
		fmt.Fprintf(card, `<rect width="%d" height="%d" fill="%s"%s/>`,
			leftW, height, card.badgeLeftBg, card.classAttr("blbg", false))
	}
	fmt.Fprintf(card, `<rect x="%d" width="%d" height="%d" fill="%s"%s/>`,
		leftW, rightW, height, card.accent, card.classAttr("accent", false))
	card.WriteString(`</g>`)

	if !options.HideBorder {
		fmt.Fprintf(card, `<rect x="0.5" y="0.5" width="%d" height="%d" rx="%d" fill="none" stroke="%s"%s/>`,
			totalW-1, height-1, rx, card.border, card.classAttr("bg-stroke", false))
	}

	// Mini pulse mark on left segment
	if card.compact {
		fmt.Fprintf(card, `<g transform="translate(6,5)"><path d="M0.5 6H2.8L4.3 2.5L6.5 9.5L8 6H10.3" stroke="%s" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" fill="none"%s/></g>`,
			card.accent, card.classAttr("accent-stroke", false))
	} else {
		fmt.Fprintf(card, `<g transform="translate(7,7)"><path d="M0.5 7H3.2L5 2.8L7.6 11.2L9.4 7H12.2" stroke="%s" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" fill="none"%s/></g>`,
			card.accent, card.classAttr("accent-stroke", false))
	}

	leftTextX := iconBlock
	if card.compact {
		leftTextX = iconBlock + 1
	}
	card.text(leftTextX, textBaseline, fontSize, 600, card.badgeLeftInk, "blink", false, "start", leftText)
	card.text(leftW+rightW/2, textBaseline, fontSize, 700, card.accentInk, "accent-ink", true, "middle", rightText)

	card.WriteString(`</svg>`)
	return card.Bytes()
}

func (card *profileSVG) renderCompositionBar(clipID string, x, y, w, h int, activity *profileActivity) {
	rx := h / 2
	fmt.Fprintf(card, `<defs><clipPath id="%s"><rect x="%d" y="%d" width="%d" height="%d" rx="%d"/></clipPath></defs>`,
		clipID, x, y, w, h, rx)
	fmt.Fprintf(card, `<g clip-path="url(#%s)">`, clipID)
	fmt.Fprintf(card, `<rect x="%d" y="%d" width="%d" height="%d" fill="%s"%s/>`,
		x, y, w, h, card.track, card.classAttr("track-fill", false))

	parts := [4]int64{
		activity.inputTokens,
		activity.outputTokens,
		activity.cacheReadTokens,
		activity.cacheWriteTokens,
	}
	var sum int64
	activeCount := 0
	for _, v := range parts {
		if v > 0 {
			sum += v
			activeCount++
		}
	}
	if sum > 0 {
		cursorX := x
		seen := 0
		for i, v := range parts {
			if v <= 0 {
				continue
			}
			seen++
			var segW int
			if seen == activeCount {
				segW = x + w - cursorX
			} else {
				remaining := (activeCount - seen) * 3
				maxAllowed := x + w - cursorX - remaining
				segW = max(3, min(maxAllowed, int(math.Round(float64(v)/float64(sum)*float64(w)))))
			}
			if segW > 0 {
				fmt.Fprintf(card, `<rect x="%d" y="%d" width="%d" height="%d" fill="%s"%s/>`,
					cursorX, y, segW, h, card.composition[i], card.classAttr(fmt.Sprintf("m%d", i), false))
				cursorX += segW
			}
		}
	}
	card.WriteString(`</g>`)
}

func (card *profileSVG) stats(activity *profileActivity, showCost bool) {
	total := formatIntWithCommas(activity.totalTokens)
	last30 := activity.last30DaysTokens()
	hitRate, hasHitRate := activity.cacheHitRate()

	if card.compact {
		card.text(24, 64, 12, 500, card.muted, "muted", false, "start", card.label("累计 Token", "All-time tokens"))
		maxSpan := 900
		if showCost {
			maxSpan = 560
		}
		card.text(24, 98, min(32, maxSpan/len(total)), 700, card.accent, "accent", true, "start", total)
		if showCost {
			costText := formatProfileCost(activity.totalCostUSD, activity.costUnavailable)
			fmt.Fprintf(card, `<line x1="484" y1="54" x2="484" y2="104" stroke="%s"%s opacity="0.7"/>`,
				card.border, card.classAttr("divider", false))
			card.text(504, 64, 12, 500, card.muted, "muted", false, "start", card.label("估算费用", "Est. cost"))
			card.text(504, 98, min(28, 320/len(costText)), 700, card.ink, "ink", true, "start", costText)
		}

		card.renderCompositionBar("tp-stats-comp", 24, 118, 560, 7, activity)
		hitLabel := card.label("缓存命中 —", "Cache —")
		if hasHitRate {
			hitLabel = fmt.Sprintf(card.label("缓存命中 %.1f%%", "Cache %.1f%%"), hitRate*100)
		}
		card.text(736, 125, 11, 600, card.muted, "muted", true, "end", hitLabel)

		card.WriteString(`<g>`)
		for i := range 3 {
			card.surfaceRect(24+i*242, 144, 228, 60, 10)
		}
		card.WriteString(`</g>`)

		metrics := []struct {
			label string
			days  int
		}{
			{card.label("活跃天数", "Active days"), activity.activeDays},
			{card.label("当前连续天数", "Current streak"), activity.currentStreak},
			{card.label("最长连续天数", "Longest streak"), activity.longestStreak},
		}
		unit := card.label("天", "days")
		for index, metric := range metrics {
			left := 24 + index*242
			valStr := strconv.Itoa(metric.days)
			card.text(left+14, 165, 12, 500, card.muted, "muted", false, "start", metric.label)
			card.text(left+14, 193, 22, 700, card.ink, "ink", true, "start", valStr)
			unitX := left + 14 + estimateTextWidthPx(valStr, 22) + 5
			card.text(unitX, 192, 11, 500, card.muted, "muted", false, "start", unit)
		}
		return
	}

	// Standard layout (height = 294)
	card.text(24, 74, 13, 500, card.muted, "muted", false, "start", card.label("累计 Token", "All-time tokens"))
	maxFontSpan := 1040
	if showCost {
		maxFontSpan = 640
	}
	card.text(24, 114, min(38, maxFontSpan/len(total)), 700, card.accent, "accent", true, "start", total)
	card.text(24, 134, 12, 500, card.muted, "muted", true, "start",
		fmt.Sprintf(card.label("近 30 天 %s · 近 365 天活跃概览", "Last 30d: %s · 365-day activity"), formatCompactTokens(last30)))

	if showCost {
		costText := formatProfileCost(activity.totalCostUSD, activity.costUnavailable)
		fmt.Fprintf(card, `<line x1="484" y1="64" x2="484" y2="136" stroke="%s"%s opacity="0.7"/>`,
			card.border, card.classAttr("divider", false))
		card.text(504, 74, 13, 500, card.muted, "muted", false, "start", card.label("估算费用", "Est. cost"))
		card.text(504, 114, min(34, 340/len(costText)), 700, card.ink, "ink", true, "start", costText)
		card.text(504, 134, 12, 500, card.muted, "muted", false, "start", card.label("参考估值 (USD)", "Estimated (USD)"))
	}

	// Composition bar & cache hit rate
	card.text(24, 160, 12, 500, card.muted, "muted", false, "start", card.label("Token 构成", "Token composition"))
	hitLabel := card.label("缓存命中率 —", "Cache hit —")
	if hasHitRate {
		hitLabel = fmt.Sprintf(card.label("缓存命中率 %.1f%%", "Cache hit %.1f%%"), hitRate*100)
	}
	card.text(736, 160, 12, 600, card.accent, "accent", true, "end", hitLabel)
	card.renderCompositionBar("tp-stats-comp", 24, 168, 712, 8, activity)

	compItems := []struct {
		label string
		val   int64
	}{
		{card.label("输入", "Input"), activity.inputTokens},
		{card.label("输出", "Output"), activity.outputTokens},
		{card.label("缓存读取", "Cache Read"), activity.cacheReadTokens},
		{card.label("缓存写入", "Cache Write"), activity.cacheWriteTokens},
	}
	for i, item := range compItems {
		x := 24 + i*180
		fmt.Fprintf(card, `<circle cx="%d" cy="190" r="3.5" fill="%s"%s/>`,
			x+4, card.composition[i], card.classAttr(fmt.Sprintf("m%d", i), false))
		card.text(x+13, 194, 11, 500, card.muted, "muted", true, "start",
			fmt.Sprintf("%s %s", item.label, formatCompactTokens(item.val)))
	}

	// Bottom 3 metric tiles
	card.WriteString(`<g>`)
	for i := range 3 {
		card.surfaceRect(24+i*242, 208, 228, 66, 10)
	}
	card.WriteString(`</g>`)

	metrics := []struct {
		label string
		days  int
	}{
		{card.label("活跃天数", "Active days"), activity.activeDays},
		{card.label("当前连续天数", "Current streak"), activity.currentStreak},
		{card.label("最长连续天数", "Longest streak"), activity.longestStreak},
	}
	unit := card.label("天", "days")
	for index, metric := range metrics {
		left := 24 + index*242
		valStr := strconv.Itoa(metric.days)
		card.text(left+16, 231, 12, 500, card.muted, "muted", false, "start", metric.label)
		card.text(left+16, 261, 24, 700, card.ink, "ink", true, "start", valStr)
		unitX := left + 16 + estimateTextWidthPx(valStr, 24) + 6
		card.text(unitX, 260, 12, 500, card.muted, "muted", false, "start", unit)
	}
}

func (card *profileSVG) heatmap(activity *profileActivity) {
	gridX := 48
	gridY := 82
	monthY := 72
	footerY := 197
	legendY := 187
	if card.compact {
		gridY = 66
		monthY = 58
		footerY = 176
		legendY = 166
	}

	for index, weekday := range []string{card.label("一", "Mon"), card.label("三", "Wed"), card.label("五", "Fri")} {
		row := index * 2
		card.text(gridX-8, gridY+row*13+9, 11, 500, card.muted, "muted", false, "end", weekday)
	}

	peak := slices.Max(activity.days[:])
	firstWeekday := (int(activity.firstDay.Weekday()) + 6) % 7
	lastMonthX := -profileMonthLabelMinGap
	maxMonthX := profileCardWidth - profileMonthLabelRightPad
	for index, tokens := range activity.days {
		cell := firstWeekday + index
		left, top := gridX+cell/7*13, gridY+cell%7*13
		date := activity.firstDay.AddDate(0, 0, index)
		if date.Day() == 1 {
			labelX := min(left, maxMonthX)
			if labelX-lastMonthX >= profileMonthLabelMinGap {
				month := card.label(fmt.Sprintf("%d月", date.Month()), date.Format("Jan"))
				card.text(labelX, monthY, 11, 500, card.muted, "muted", false, "start", month)
				lastMonthX = labelX
			}
		}
		level := 0
		if tokens > 0 {
			level = int(math.Ceil(4 * math.Sqrt(float64(tokens)/float64(peak))))
		}
		tip := fmt.Sprintf("%s: %s", date.Format(time.DateOnly), formatCompactTokens(tokens))
		fmt.Fprintf(card, `<rect x="%d" y="%d" width="11" height="11" rx="2" fill="%s"%s><title>%s</title></rect>`,
			left, top, card.scale[level], card.classAttr(fmt.Sprintf("s%d", level), false), html.EscapeString(tip))
	}

	active := fmt.Sprintf(
		card.label("活跃 %d 天 · 最长连续 %d 天", "Active %d days · Best streak %dd"),
		activity.activeDays, activity.longestStreak,
	)
	card.text(24, footerY, 12, 500, card.muted, "muted", true, "start", active)
	card.text(613, footerY, 11, 500, card.muted, "muted", false, "end", card.label("少", "Less"))
	for index, color := range card.scale {
		fmt.Fprintf(card, `<rect x="%d" y="%d" width="11" height="11" rx="2" fill="%s"%s/>`,
			622+index*13, legendY, color, card.classAttr(fmt.Sprintf("s%d", index), false))
	}
	card.text(694, footerY, 11, 500, card.muted, "muted", false, "start", card.label("多", "More"))
}

func (card *profileSVG) trend(activity *profileActivity, startDay time.Time) {
	days := activity.days[profileWindowDays-profileTrendDays:]
	var total, peak int64
	peakIdx := -1
	active30 := 0
	for i, tokens := range days {
		total += tokens
		if tokens > 0 {
			active30++
		}
		if tokens > peak {
			peak = tokens
			peakIdx = i
		}
	}
	avg := (total + profileTrendDays/2) / profileTrendDays

	kpiTop := 60
	kpiH := 48
	labelY := 78
	valY := 99
	chartTop := 130
	baselineY := 214
	dateY := 234
	if card.compact {
		kpiTop = 50
		kpiH = 40
		labelY = 65
		valY = 83
		chartTop = 108
		baselineY = 180
		dateY = 199
	}
	maxBarH := baselineY - chartTop

	card.WriteString(`<g>`)
	for i := range 3 {
		card.surfaceRect(24+i*242, kpiTop, 228, kpiH, 10)
	}
	card.WriteString(`</g>`)

	card.text(38, labelY, 11, 500, card.muted, "muted", false, "start", card.label("近 30 天总计", "30-day total"))
	card.text(238, labelY, 11, 500, card.muted, "muted", true, "end",
		fmt.Sprintf(card.label("%d/30天活跃", "%d/30d active"), active30))
	card.text(38, valY, 18, 700, card.accent, "accent", true, "start", formatCompactTokens(total))

	card.text(280, labelY, 11, 500, card.muted, "muted", false, "start", card.label("日均用量", "Daily average"))
	card.text(280, valY, 18, 600, card.ink, "ink", true, "start", formatCompactTokens(avg))

	card.text(522, labelY, 11, 500, card.muted, "muted", false, "start", card.label("单日峰值", "Daily peak"))
	peakText := "0"
	if peak > 0 && peakIdx >= 0 {
		peakDate := startDay.AddDate(0, 0, peakIdx).Format("01-02")
		peakText = fmt.Sprintf("%s (%s)", formatCompactTokens(peak), peakDate)
	}
	card.text(522, valY, 18, 600, card.ink, "ink", true, "start", peakText)

	const chartLeft = 56
	const chartRight = 736
	const step = 23
	const barW = 13

	midY := chartTop + maxBarH/2
	fmt.Fprintf(card, `<path d="M%d %dH%d" stroke="%s"%s stroke-dasharray="3 4" opacity="0.5"/>`,
		chartLeft, chartTop, chartRight, card.border, card.classAttr("divider", false))
	fmt.Fprintf(card, `<path d="M%d %dH%d" stroke="%s"%s stroke-dasharray="3 4" opacity="0.5"/>`,
		chartLeft, midY, chartRight, card.border, card.classAttr("divider", false))
	fmt.Fprintf(card, `<path d="M%d %dH%d" stroke="%s"%s/>`,
		chartLeft, baselineY, chartRight, card.border, card.classAttr("divider", false))

	if peak > 0 {
		card.text(chartLeft-6, chartTop+3, 10, 500, card.muted, "muted", true, "end", formatCompactTokens(peak))
		card.text(chartLeft-6, midY+3, 10, 500, card.muted, "muted", true, "end", formatCompactTokens(peak/2))
	}
	card.text(chartLeft-6, baselineY+3, 10, 500, card.muted, "muted", true, "end", "0")

	// Emit 30 top-level bars
	for i, tokens := range days {
		x := chartLeft + i*step
		dateStr := startDay.AddDate(0, 0, i).Format(time.DateOnly)
		tip := fmt.Sprintf("%s: %s", dateStr, formatCompactTokens(tokens))
		if tokens <= 0 || peak <= 0 {
			fmt.Fprintf(card, `<rect x="%d" y="%d" width="%d" height="2" rx="1" fill="%s"%s><title>%s</title></rect>`,
				x, baselineY-2, barW, card.scale[0], card.classAttr("s0", false), html.EscapeString(tip))
			continue
		}
		h := max(4, int(math.Round(float64(tokens)/float64(peak)*float64(maxBarH))))
		fill := card.scale[2]
		cls := "s2"
		if tokens == peak {
			fill = card.accent
			cls = "accent"
		}
		fmt.Fprintf(card, `<rect x="%d" y="%d" width="%d" height="%d" rx="3" fill="%s"%s><title>%s</title></rect>`,
			x, baselineY-h, barW, h, fill, card.classAttr(cls, false), html.EscapeString(tip))
	}

	// 7-day moving average polyline overlay + peak highlight dot
	if peak > 0 {
		var maPath strings.Builder
		var windowSum int64
		for i, tokens := range days {
			windowSum += tokens
			winLen := i + 1
			if i >= 7 {
				windowSum -= days[i-7]
				winLen = 7
			}
			maVal := float64(windowSum) / float64(winLen)
			cx := float64(chartLeft+i*step) + float64(barW)/2.0
			cy := float64(baselineY) - (maVal/float64(peak))*float64(maxBarH)
			if i == 0 {
				fmt.Fprintf(&maPath, "M%.1f %.1f", cx, cy)
			} else {
				fmt.Fprintf(&maPath, "L%.1f %.1f", cx, cy)
			}
		}
		fmt.Fprintf(card, `<path d="%s" fill="none" stroke="%s" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" opacity="0.9"%s/>`,
			maPath.String(), card.accent, card.classAttr("accent-stroke", false))
		if peakIdx >= 0 {
			px := float64(chartLeft+peakIdx*step) + float64(barW)/2.0
			fmt.Fprintf(card, `<circle cx="%.1f" cy="%d" r="3" fill="%s"%s/>`,
				px, chartTop, card.accent, card.classAttr("accent", false))
		}
	}

	for _, idx := range []int{0, 7, 14, 21, profileTrendDays - 1} {
		anchor := "middle"
		x := chartLeft + idx*step + barW/2
		if idx == 0 {
			anchor = "start"
			x = chartLeft
		} else if idx == profileTrendDays-1 {
			anchor = "end"
			x = chartRight
		}
		card.text(x, dateY, 11, 500, card.muted, "muted", true, anchor, startDay.AddDate(0, 0, idx).Format("01-02"))
	}
}

func (card *profileSVG) breakdown(kind string, breakdown *profileBreakdown) {
	if breakdown.totalTokens <= 0 || len(breakdown.items) == 0 {
		emptyY := 106
		if card.compact {
			emptyY = 92
		}
		card.text(profileCardWidth/2, emptyY, 13, 500, card.muted, "muted", false, "middle",
			card.label("该周期暂无用量记录", "No usage recorded in this period"))
		return
	}

	const barX = 24
	const barW = 712
	barY := 64
	barH := 10
	rowStartY := 98
	rowStep := 30
	nameSize := 13
	statSize := 12
	if card.compact {
		barY = 54
		barH = 8
		rowStartY = 82
		rowStep = 24
		nameSize = 12
		statSize = 11
	}

	clipID := "tp-" + kind + "-bar"
	fmt.Fprintf(card, `<defs><clipPath id="%s"><rect x="%d" y="%d" width="%d" height="%d" rx="%d"/></clipPath></defs>`,
		clipID, barX, barY, barW, barH, barH/2)
	fmt.Fprintf(card, `<g clip-path="url(#%s)">`, clipID)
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

	const trackX = 316
	const trackW = 280
	for i, item := range breakdown.items {
		colorIdx := min(i, len(card.series)-1)
		if item.Other {
			colorIdx = len(card.series) - 1
		}
		rowY := rowStartY + i*rowStep
		name := item.Name
		if item.Other {
			name = card.label("其他", "Other")
		}
		pct := float64(item.Tokens) * 100 / float64(breakdown.totalTokens)
		fillW := max(4, int(math.Round(float64(item.Tokens)/float64(breakdown.totalTokens)*float64(trackW))))
		tip := fmt.Sprintf("%s: %.1f%% (%s)", name, pct, formatCompactTokens(item.Tokens))

		fmt.Fprintf(card, `<circle cx="28" cy="%d" r="3.5" fill="%s"%s/>`,
			rowY-4, card.series[colorIdx], card.classAttr(fmt.Sprintf("c%d", colorIdx), false))
		labelX := 40
		maxChars := 34
		if !item.Other {
			iconSize := 14
			iconY := rowY - 12
			labelX = 57
			maxChars = 31
			if card.compact {
				iconSize = 12
				iconY = rowY - 10
				labelX = 54
			}
			scope := fmt.Sprintf("%s-%d", kind, i)
			if kind == "tools" {
				card.renderToolIcon(38, iconY, iconSize, item.Name, scope)
			} else {
				card.renderModelIcon(38, iconY, iconSize, item.Name, scope)
			}
		}
		card.text(labelX, rowY, nameSize, 600, card.ink, "ink", false, "start", truncateSVGLabel(name, maxChars))

		fmt.Fprintf(card, `<g><rect x="%d" y="%d" width="%d" height="8" rx="4" fill="%s"%s/><rect x="%d" y="%d" width="%d" height="8" rx="4" fill="%s"%s><title>%s</title></rect></g>`,
			trackX, rowY-9, trackW, card.track, card.classAttr("track-fill", false),
			trackX, rowY-9, fillW, card.series[colorIdx], card.classAttr(fmt.Sprintf("c%d", colorIdx), false),
			html.EscapeString(tip))

		stats := fmt.Sprintf("%.1f%% · %s", pct, formatCompactTokens(item.Tokens))
		card.text(736, rowY, statSize, 500, card.muted, "muted", true, "end", stats)
	}

	footerY := rowStartY + len(breakdown.items)*rowStep + 12
	summary := fmt.Sprintf(card.label("合计 %s Token", "Total %s tokens"), formatIntWithCommas(breakdown.totalTokens))
	card.text(24, footerY, 12, 500, card.muted, "muted", true, "start", summary)
}

func (card *profileSVG) overview(activity *profileActivity, breakdown *profileBreakdown, breakdownRange string, showCost bool) {
	// Row 1: Core KPI strip + 3 compact activity tiles
	kpiTop := 62
	kpiH := 70
	row2Top := 144
	row2H := 140
	if card.compact {
		kpiTop = 52
		kpiH = 62
		row2Top = 124
		row2H = 152
	}

	card.WriteString(`<g>`)
	card.surfaceRect(24, kpiTop, 392, kpiH, 10)
	for i := range 3 {
		card.surfaceRect(428+i*106, kpiTop, 96, kpiH, 10)
	}
	card.surfaceRect(24, row2Top, 356, row2H, 10)
	card.surfaceRect(392, row2Top, 344, row2H, 10)
	if !card.compact {
		card.surfaceRect(24, 296, 712, 126, 10)
	}
	card.WriteString(`</g>`)

	// Row 1 Left: All-time tokens (+ optional Est. cost) + Cache hit badge
	card.text(38, kpiTop+21, 12, 500, card.muted, "muted", false, "start", card.label("累计 Token", "All-time tokens"))
	if hitRate, ok := activity.cacheHitRate(); ok {
		card.text(402, kpiTop+21, 11, 600, card.accent, "accent", true, "end",
			fmt.Sprintf(card.label("缓存命中 %.1f%%", "Cache %.1f%%"), hitRate*100))
	}

	totalText := formatIntWithCommas(activity.totalTokens)
	if showCost {
		totalCompact := formatCompactTokens(activity.totalTokens)
		card.text(38, kpiTop+53, 25, 700, card.accent, "accent", true, "start", totalCompact)
		fmt.Fprintf(card, `<line x1="184" y1="%d" x2="184" y2="%d" stroke="%s"%s opacity="0.65"/>`,
			kpiTop+14, kpiTop+kpiH-12, card.border, card.classAttr("divider", false))
		costText := formatProfileCost(activity.totalCostUSD, activity.costUnavailable)
		card.text(198, kpiTop+21, 12, 500, card.muted, "muted", false, "start", card.label("估算费用", "Est. cost"))
		card.text(198, kpiTop+53, min(23, 220/len(costText)), 700, card.ink, "ink", true, "start", costText)
	} else {
		card.text(38, kpiTop+53, min(28, 520/len(totalText)), 700, card.accent, "accent", true, "start", totalText)
	}

	// Row 1 Right: 3 compact streak/active tiles
	miniMetrics := []struct {
		label string
		val   int
	}{
		{card.label("活跃天数", "Active"), activity.activeDays},
		{card.label("当前连续", "Streak"), activity.currentStreak},
		{card.label("最长连续", "Best"), activity.longestStreak},
	}
	for i, m := range miniMetrics {
		tx := 428 + i*106
		valStr := strconv.Itoa(m.val)
		card.text(tx+12, kpiTop+22, 11, 500, card.muted, "muted", false, "start", m.label)
		card.text(tx+12, kpiTop+52, 22, 700, card.ink, "ink", true, "start", valStr)
		unitX := min(tx+74, tx+12+estimateTextWidthPx(valStr, 22)+5)
		card.text(unitX, kpiTop+51, 11, 500, card.muted, "muted", false, "start", card.label("天", "d"))
	}

	// Row 2 Left: 30-day mini trend + token composition bar
	days := activity.days[profileWindowDays-profileTrendDays:]
	var total30, peak30 int64
	for _, v := range days {
		total30 += v
		if v > peak30 {
			peak30 = v
		}
	}
	card.text(38, row2Top+22, 12, 600, card.ink, "ink", false, "start", card.label("近 30 天趋势", "30-day trend"))
	card.text(366, row2Top+22, 12, 600, card.accent, "accent", true, "end", formatCompactTokens(total30))

	sparkBaseY := row2Top + 80
	sparkMaxH := 44
	if card.compact {
		sparkBaseY = row2Top + 86
		sparkMaxH = 48
	}
	fmt.Fprintf(card, `<path d="M38 %dH366" stroke="%s"%s opacity="0.6"/>`,
		sparkBaseY, card.border, card.classAttr("divider", false))
	card.WriteString(`<g>`)
	for i, tokens := range days {
		bx := 38 + i*11
		if tokens <= 0 || peak30 <= 0 {
			fmt.Fprintf(card, `<rect x="%d" y="%d" width="7" height="2" rx="1" fill="%s"%s/>`,
				bx, sparkBaseY-2, card.scale[0], card.classAttr("s0", false))
			continue
		}
		h := max(3, int(math.Round(float64(tokens)/float64(peak30)*float64(sparkMaxH))))
		fill := card.scale[2]
		cls := "s2"
		if tokens == peak30 {
			fill = card.accent
			cls = "accent"
		}
		fmt.Fprintf(card, `<rect x="%d" y="%d" width="7" height="%d" rx="2" fill="%s"%s/>`,
			bx, sparkBaseY-h, h, fill, card.classAttr(cls, false))
	}
	card.WriteString(`</g>`)

	compLabelY := row2Top + 98
	compBarY := row2Top + 105
	if card.compact {
		compLabelY = row2Top + 104
		compBarY = row2Top + 111
	}
	card.text(38, compLabelY, 10, 500, card.muted, "muted", false, "start", card.label("全量 Token 构成", "All-time composition"))
	card.renderCompositionBar("tp-overview-comp", 38, compBarY, 328, 7, activity)
	shortComp := []struct {
		label string
		val   int64
	}{
		{card.label("入", "In"), activity.inputTokens},
		{card.label("出", "Out"), activity.outputTokens},
		{card.label("读缓", "CR"), activity.cacheReadTokens},
		{card.label("写缓", "CW"), activity.cacheWriteTokens},
	}
	for i, item := range shortComp {
		lx := 38 + i*83
		fmt.Fprintf(card, `<circle cx="%d" cy="%d" r="3" fill="%s"%s/>`,
			lx+3, compBarY+18, card.composition[i], card.classAttr(fmt.Sprintf("m%d", i), false))
		card.text(lx+10, compBarY+21, 10, 500, card.muted, "muted", true, "start",
			item.label+" "+formatCompactTokens(item.val))
	}

	// Row 2 Right: Top 4 AI tools
	card.text(406, row2Top+22, 12, 600, card.ink, "ink", false, "start", card.label("常用 AI 工具", "Top AI tools"))
	card.text(722, row2Top+22, 11, 500, card.muted, "muted", false, "end", periodDisplayLabel(card, breakdownRange))

	topItems := collapseBreakdownItems(breakdown.items, 4)
	if breakdown.totalTokens <= 0 || len(topItems) == 0 {
		card.text(564, row2Top+80, 12, 500, card.muted, "muted", false, "middle",
			card.label("暂无工具记录", "No tool usage yet"))
	} else {
		rowStart := row2Top + 48
		rowStep := 24
		if card.compact {
			rowStart = row2Top + 50
			rowStep = 26
		}
		for i, item := range topItems {
			colorIdx := min(i, len(card.series)-1)
			if item.Other {
				colorIdx = len(card.series) - 1
			}
			ry := rowStart + i*rowStep
			name := item.Name
			if item.Other {
				name = card.label("其他", "Other")
			}
			pct := float64(item.Tokens) * 100 / float64(breakdown.totalTokens)
			fillW := max(4, int(math.Round(float64(item.Tokens)/float64(breakdown.totalTokens)*110.0)))

			if item.Other {
				fmt.Fprintf(card, `<circle cx="413" cy="%d" r="3.5" fill="%s"%s/>`,
					ry-4, card.series[colorIdx], card.classAttr(fmt.Sprintf("c%d", colorIdx), false))
			} else {
				card.renderToolIcon(406, ry-11, 14, item.Name, fmt.Sprintf("ov-%d", i))
			}
			card.text(425, ry, 12, 600, card.ink, "ink", false, "start", truncateSVGLabel(name, 15))
			fmt.Fprintf(card, `<g><rect x="556" y="%d" width="110" height="7" rx="3.5" fill="%s"%s/><rect x="556" y="%d" width="%d" height="7" rx="3.5" fill="%s"%s/></g>`,
				ry-8, card.track, card.classAttr("track-fill", false),
				ry-8, fillW, card.series[colorIdx], card.classAttr(fmt.Sprintf("c%d", colorIdx), false))
			card.text(722, ry, 11, 500, card.muted, "muted", true, "end", fmt.Sprintf("%.1f%%", pct))
		}
	}

	// Row 3: Full 53-week compact heatmap strip (standard mode only)
	if !card.compact {
		card.text(38, 316, 12, 600, card.ink, "ink", false, "start", card.label("近 365 天活跃分布", "365-day activity"))
		boxesEnd := 692
		if card.chinese {
			boxesEnd = 706
		}
		boxesStart := boxesEnd - 53
		card.text(boxesStart-7, 316, 10, 500, card.muted, "muted", false, "end", card.label("少", "Less"))
		card.WriteString(`<g>`)
		for i, color := range card.scale {
			fmt.Fprintf(card, `<rect x="%d" y="308" width="9" height="9" rx="2" fill="%s"%s/>`,
				boxesStart+i*11, color, card.classAttr(fmt.Sprintf("s%d", i), false))
		}
		card.WriteString(`</g>`)
		card.text(722, 316, 10, 500, card.muted, "muted", false, "end", card.label("多", "More"))

		peakYear := slices.Max(activity.days[:])
		firstWeekday := (int(activity.firstDay.Weekday()) + 6) % 7
		const gridX = 36
		const gridY = 326
		card.WriteString(`<g>`)
		for idx, tokens := range activity.days {
			cell := firstWeekday + idx
			left, top := gridX+cell/7*13, gridY+cell%7*12
			level := 0
			if tokens > 0 && peakYear > 0 {
				level = int(math.Ceil(4 * math.Sqrt(float64(tokens)/float64(peakYear))))
			}
			fmt.Fprintf(card, `<rect x="%d" y="%d" width="10" height="10" rx="2" fill="%s"%s/>`,
				left, top, card.scale[level], card.classAttr(fmt.Sprintf("s%d", level), false))
		}
		card.WriteString(`</g>`)
	}
}

func collapseBreakdownItems(items []profileBreakdownItem, limit int) []profileBreakdownItem {
	if len(items) <= limit {
		return items
	}
	out := make([]profileBreakdownItem, 0, limit)
	for _, item := range items[:limit-1] {
		out = append(out, item)
	}
	var otherTokens int64
	for _, item := range items[limit-1:] {
		otherTokens += item.Tokens
	}
	if otherTokens > 0 {
		out = append(out, profileBreakdownItem{Tokens: otherTokens, Other: true})
	}
	return out
}
