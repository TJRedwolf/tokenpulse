package api

import (
	"fmt"
	"math"
	"slices"
	"strconv"
)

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

func (activity *profileActivity) costText() string {
	text := formatProfileCost(activity.totalCostUSD, activity.costUnavailable)
	if activity.costPartial {
		return text + "+"
	}
	return text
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
			costText := activity.costText()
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
		costText := activity.costText()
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
		costText := activity.costText()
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
