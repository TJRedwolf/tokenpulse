package api

import (
	"bytes"
	"fmt"
	"html"
	"math"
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
	fmt.Fprintf(card, `<svg x="24" y="%d" width="22" height="22" viewBox="0 0 64 64" fill="none"><defs><radialGradient id="tp-logo-bg" cx="34%%" cy="26%%" r="74%%"><stop offset="0%%" stop-color="#11272b"/><stop offset="58%%" stop-color="#091216"/><stop offset="100%%" stop-color="#05090c"/></radialGradient><linearGradient id="tp-logo-rim" x1="8" y1="8" x2="56" y2="56" gradientUnits="userSpaceOnUse"><stop offset="0%%" stop-color="#6ee7b7"/><stop offset="50%%" stop-color="#10b981"/><stop offset="100%%" stop-color="#22d3ee"/></linearGradient><radialGradient id="tp-logo-glow" cx="50%%" cy="50%%" r="50%%"><stop offset="0%%" stop-color="#14b8a6" stop-opacity="0.34"/><stop offset="100%%" stop-color="#091216" stop-opacity="0"/></radialGradient><linearGradient id="tp-logo-top" x1="14" y1="12" x2="50" y2="36" gradientUnits="userSpaceOnUse"><stop offset="0%%" stop-color="#6ee7b7"/><stop offset="52%%" stop-color="#10b981"/><stop offset="100%%" stop-color="#059669"/></linearGradient><linearGradient id="tp-logo-bot" x1="14" y1="30" x2="50" y2="52" gradientUnits="userSpaceOnUse"><stop offset="0%%" stop-color="#67e8f9"/><stop offset="55%%" stop-color="#06b6d4"/><stop offset="100%%" stop-color="#0284c7"/></linearGradient><clipPath id="tp-logo-shape"><path d="M29.4 13Q32 11.5 34.6 13L46.9 20.1Q49.5 21.6 49.5 24.6V39.4Q49.5 42.4 46.9 43.9L34.6 51Q32 52.5 29.4 51L17.1 43.9Q14.5 42.4 14.5 39.4V24.6Q14.5 21.6 17.1 20.1Z"/></clipPath><mask id="tp-logo-cut" maskUnits="userSpaceOnUse" x="0" y="0" width="64" height="64"><rect x="0" y="0" width="64" height="64" fill="#ffffff"/><path d="M8 32H19.5L25.5 20.5L35 43.5L40.5 32H56" stroke="#000000" stroke-width="5.0" stroke-linecap="round" stroke-linejoin="round"/></mask></defs><circle cx="32" cy="32" r="29.5" fill="url(#tp-logo-bg)"/><circle cx="32" cy="32" r="28.6" stroke="url(#tp-logo-rim)" stroke-width="1.8"/><circle cx="32" cy="32" r="22" fill="url(#tp-logo-glow)"/><g mask="url(#tp-logo-cut)"><g clip-path="url(#tp-logo-shape)"><path d="M8 8H56V32H40.5L35 43.5L25.5 20.5L19.5 32H8Z" fill="url(#tp-logo-top)"/><path d="M8 32H19.5L25.5 20.5L35 43.5L40.5 32H56V56H8Z" fill="url(#tp-logo-bot)"/></g></g></svg>`,
		logoY)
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

	// Mini T1 brand coin on left segment
	logoX, logoY, logoSize := 5, 7, 14
	if card.compact {
		logoX, logoY, logoSize = 4, 5, 12
	}
	fmt.Fprintf(card, `<svg x="%d" y="%d" width="%d" height="%d" viewBox="0 0 64 64" fill="none"><defs><radialGradient id="tp-badge-bg" cx="34%%" cy="26%%" r="74%%"><stop offset="0%%" stop-color="#11272b"/><stop offset="58%%" stop-color="#091216"/><stop offset="100%%" stop-color="#05090c"/></radialGradient><linearGradient id="tp-badge-rim" x1="8" y1="8" x2="56" y2="56" gradientUnits="userSpaceOnUse"><stop offset="0%%" stop-color="#6ee7b7"/><stop offset="50%%" stop-color="#10b981"/><stop offset="100%%" stop-color="#22d3ee"/></linearGradient><linearGradient id="tp-badge-top" x1="14" y1="12" x2="50" y2="36" gradientUnits="userSpaceOnUse"><stop offset="0%%" stop-color="#6ee7b7"/><stop offset="52%%" stop-color="#10b981"/><stop offset="100%%" stop-color="#059669"/></linearGradient><linearGradient id="tp-badge-bot" x1="14" y1="30" x2="50" y2="52" gradientUnits="userSpaceOnUse"><stop offset="0%%" stop-color="#67e8f9"/><stop offset="55%%" stop-color="#06b6d4"/><stop offset="100%%" stop-color="#0284c7"/></linearGradient><clipPath id="tp-badge-shape"><path d="M29.4 13Q32 11.5 34.6 13L46.9 20.1Q49.5 21.6 49.5 24.6V39.4Q49.5 42.4 46.9 43.9L34.6 51Q32 52.5 29.4 51L17.1 43.9Q14.5 42.4 14.5 39.4V24.6Q14.5 21.6 17.1 20.1Z"/></clipPath><mask id="tp-badge-cut" maskUnits="userSpaceOnUse" x="0" y="0" width="64" height="64"><rect x="0" y="0" width="64" height="64" fill="#ffffff"/><path d="M8 32H19.5L25.5 20.5L35 43.5L40.5 32H56" stroke="#000000" stroke-width="5.2" stroke-linecap="round" stroke-linejoin="round"/></mask></defs><circle cx="32" cy="32" r="29.5" fill="url(#tp-badge-bg)"/><circle cx="32" cy="32" r="28.4" stroke="url(#tp-badge-rim)" stroke-width="2.2"/><g mask="url(#tp-badge-cut)"><g clip-path="url(#tp-badge-shape)"><path d="M8 8H56V32H40.5L35 43.5L25.5 20.5L19.5 32H8Z" fill="url(#tp-badge-top)"/><path d="M8 32H19.5L25.5 20.5L35 43.5L40.5 32H56V56H8Z" fill="url(#tp-badge-bot)"/></g></g></svg>`,
		logoX, logoY, logoSize, logoSize)

	leftTextX := iconBlock
	if card.compact {
		leftTextX = iconBlock + 1
	}
	card.text(leftTextX, textBaseline, fontSize, 600, card.badgeLeftInk, "blink", false, "start", leftText)
	card.text(leftW+rightW/2, textBaseline, fontSize, 700, card.accentInk, "accent-ink", true, "middle", rightText)

	card.WriteString(`</svg>`)
	return card.Bytes()
}
