package api

import (
	"fmt"
	"html"
	"math"
	"slices"
	"strings"
	"time"
)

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
