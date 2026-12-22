import * as React from 'react';
import { ChevronLeft, ChevronRight } from 'lucide-react';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card';
import { EChartBox, escapeHtml, type EChartsOption } from '@/components/charts/EChartBox';
import { getChartTheme, getTooltipBase } from '@/components/charts/chartTheme';
import { useCurrency } from '@/contexts/CurrencyContext';
import { useI18n, type TranslationKey } from '@/contexts/I18nContext';
import { useTheme } from '@/contexts/ThemeContext';
import { zonedDate } from '@/lib/analyticsQuery';
import { computeHeatmapStreaks } from '@/lib/dashboardMetrics';
import { cn, formatTokens } from '@/lib/utils';
import type { HeatmapDay } from '@/types/api';

interface ActivityHeatmapProps {
  data: HeatmapDay[];
  tz?: string;
  hasActiveFilters?: boolean;
}

const EN_MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];

export function ActivityHeatmap({ data, tz, hasActiveFilters = false }: ActivityHeatmapProps) {
  const { theme } = useTheme();
  const { locale, t } = useI18n();
  const { formatCost } = useCurrency();
  const isDark = theme === 'dark';
  const scrollRef = React.useRef<HTMLDivElement | null>(null);
  const userScrolledLeftRef = React.useRef(false);
  const autoScrollingRef = React.useRef(false);
  const [containerWidth, setContainerWidth] = React.useState(740);
  const [scrollEdge, setScrollEdge] = React.useState({ left: false, right: false });

  const updateScrollEdge = React.useCallback(() => {
    const el = scrollRef.current;
    if (!el) return;
    const maxScroll = el.scrollWidth - el.clientWidth;
    if (maxScroll <= 2) {
      userScrolledLeftRef.current = false;
      setScrollEdge({ left: false, right: false });
      return;
    }
    const nearRight = el.scrollLeft >= maxScroll - 8;
    if (!autoScrollingRef.current) {
      userScrolledLeftRef.current = !nearRight;
    }
    setScrollEdge({
      left: el.scrollLeft > 4,
      right: el.scrollLeft < maxScroll - 4,
    });
  }, []);

  const snapToLatest = React.useCallback(() => {
    const el = scrollRef.current;
    if (!el || userScrolledLeftRef.current) return;
    const maxScroll = el.scrollWidth - el.clientWidth;
    if (maxScroll > 2) {
      autoScrollingRef.current = true;
      el.scrollLeft = el.scrollWidth;
      window.requestAnimationFrame(() => {
        autoScrollingRef.current = false;
        updateScrollEdge();
      });
    } else {
      updateScrollEdge();
    }
  }, [updateScrollEdge]);

  React.useEffect(() => {
    const el = scrollRef.current;
    if (!el) return;

    const updateWidth = () => {
      if (el.clientWidth > 0) {
        setContainerWidth(el.clientWidth);
      }
      snapToLatest();
    };
    updateWidth();

    const ro = new ResizeObserver(updateWidth);
    ro.observe(el);
    return () => ro.disconnect();
  }, [snapToLatest]);

  const cellSize = Math.min(24, Math.max(13, Math.floor((containerWidth - 44) / 53)));
  const cellGap = cellSize >= 17 ? 3 : 2;
  const cellRadius = cellSize >= 18 ? 3 : 2;
  const innerWidth = 32 + 53 * cellSize + 12;
  const chartHeight = 24 + 7 * cellSize + 8;

  React.useEffect(() => {
    const rafId = window.requestAnimationFrame(snapToLatest);
    return () => window.cancelAnimationFrame(rafId);
  }, [data, innerWidth, containerWidth, snapToLatest]);

  const todayIso = zonedDate(Date.now(), tz);
  const todayMs = Date.parse(todayIso);
  const streaks = React.useMemo(
    () => computeHeatmapStreaks(data, todayIso, 365),
    [data, todayIso]
  );
  const { option, emptyCell, scaleColors, thresholds, summary } = React.useMemo(() => {
    const end = new Date(todayMs);
    const start = new Date(end);
    start.setUTCDate(end.getUTCDate() - 364);

    const fmtDate = (d: Date) => {
      const y = d.getUTCFullYear();
      const m = String(d.getUTCMonth() + 1).padStart(2, '0');
      const day = String(d.getUTCDate()).padStart(2, '0');
      return `${y}-${m}-${day}`;
    };
    const todayKey = fmtDate(end);
    const range: [string, string] = [fmtDate(start), todayKey];

    const dayMap = new Map<string, HeatmapDay>();
    const positive: number[] = [];
    let maxTokens = 0;
    for (const d of data) {
      dayMap.set(d.date.slice(0, 10), d);
      if (d.total_tokens > 0) {
        positive.push(d.total_tokens);
        if (d.total_tokens > maxTokens) maxTokens = d.total_tokens;
      }
    }

    const todayBorderColor = isDark ? '#e4e4e7' : '#18181b';
    const seriesData: Array<
      [string, number] | { value: [string, number]; itemStyle: { borderColor: string; borderWidth: number } }
    > = [];
    let activeDays = 0;
    const cursor = new Date(start);
    while (cursor <= end) {
      const key = fmtDate(cursor);
      const entry = dayMap.get(key);
      const val = entry?.total_tokens ?? 0;
      if (val > 0) activeDays += 1;
      if (key === todayKey) {
        seriesData.push({
          value: [key, val],
          itemStyle: { borderColor: todayBorderColor, borderWidth: 1.5 },
        });
      } else {
        seriesData.push([key, val]);
      }
      cursor.setUTCDate(cursor.getUTCDate() + 1);
    }

    // Compute current consecutive active streak ending today or yesterday
    let currentStreak = 0;
    const streakCursor = new Date(end);
    if ((dayMap.get(fmtDate(streakCursor))?.total_tokens ?? 0) <= 0) {
      streakCursor.setUTCDate(streakCursor.getUTCDate() - 1);
    }
    while (streakCursor >= start) {
      const val = dayMap.get(fmtDate(streakCursor))?.total_tokens ?? 0;
      if (val > 0) {
        currentStreak += 1;
        streakCursor.setUTCDate(streakCursor.getUTCDate() - 1);
      } else {
        break;
      }
    }

    const effectiveMax = Math.max(maxTokens, 4);
    let t1: number;
    let t2: number;
    let t3: number;

    const computeLogThresholds = () => {
      const minPos = positive.length > 0 ? Math.max(1, Math.min(...positive)) : 1;
      const logMin = Math.log1p(minPos);
      const logMax = Math.log1p(effectiveMax);
      const span = Math.max(logMax - logMin, 1);
      const a = Math.max(1, Math.round(Math.expm1(logMin + span * 0.25)));
      const b = Math.max(a + 1, Math.round(Math.expm1(logMin + span * 0.55)));
      const c = Math.max(b + 1, Math.round(Math.expm1(logMin + span * 0.85)));
      return [a, b, c] as const;
    };

    if (positive.length >= 4) {
      positive.sort((a, b) => a - b);
      const quantile = (q: number) => {
        const idx = Math.min(positive.length - 1, Math.floor((positive.length - 1) * q));
        return Math.round(positive[idx]);
      };
      t1 = Math.max(1, quantile(0.25));
      t2 = Math.max(t1 + 1, quantile(0.5));
      t3 = Math.max(t2 + 1, quantile(0.85));
      if (t3 >= effectiveMax) {
        [t1, t2, t3] = computeLogThresholds();
      }
    } else {
      [t1, t2, t3] = computeLogThresholds();
    }

    const empty = isDark ? '#18181b' : '#ebedf0';
    const colors = isDark
      ? ['#064e3b', '#047857', '#10b981', '#34d399']
      : ['#d1fae5', '#6ee7b7', '#10b981', '#047857'];
    const chartTheme = getChartTheme(isDark);
    const { surfaceBg: borderColor, textColor } = chartTheme;

    const chartOption: EChartsOption = {
      tooltip: {
        ...getTooltipBase(chartTheme),
        formatter: (p: unknown) => {
          const value = (p as { value?: unknown })?.value;
          if (!Array.isArray(value) || value.length < 2) return '';
          const [date, val] = value as [string, number];
          const entry = dayMap.get(date);
          const parsed = new Date(`${date}T00:00:00Z`);
          const weekday = Number.isNaN(parsed.getTime())
            ? ''
            : t(`chart.weekday.${parsed.getUTCDay()}` as TranslationKey);
          const todayBadge = date === todayKey ? ` · ${t('chart.heatmapToday')}` : '';
          return [
            `<b>${escapeHtml(date)}${weekday ? ` (${escapeHtml(weekday)})` : ''}${escapeHtml(todayBadge)}</b>`,
            `${escapeHtml(t('common.tokens'))}: ${escapeHtml(formatTokens(val))}`,
            entry ? `${escapeHtml(t('common.cost'))}: ${entry.cost_unavailable ? '—' : escapeHtml(formatCost(entry.cost_usd))}` : '',
            entry && entry.record_count > 0
              ? `${escapeHtml(t('chart.records'))}: ${escapeHtml(entry.record_count.toLocaleString('en-US'))}`
              : '',
          ]
            .filter(Boolean)
            .join('<br/>');
        },
      },
      visualMap: {
        show: false,
        min: 0,
        max: effectiveMax,
        type: 'piecewise',
        pieces: [
          { value: 0, color: empty },
          { gt: 0, lte: t1, color: colors[0] },
          { gt: t1, lte: t2, color: colors[1] },
          { gt: t2, lte: t3, color: colors[2] },
          { gt: t3, color: colors[3] },
        ],
      },
      calendar: {
        top: 24,
        left: 32,
        cellSize: [cellSize, cellSize],
        range,
        itemStyle: {
          borderRadius: cellRadius,
          borderWidth: cellGap,
          borderColor,
          color: empty,
        },
        yearLabel: { show: false },
        monthLabel: {
          color: textColor,
          fontSize: 10,
          formatter: (param: { yyyy: string; MM: string; M: number }) => {
            if (param.M === 1) {
              return param.yyyy;
            }
            return locale === 'zh' ? `${param.M}月` : EN_MONTHS[param.M - 1] ?? param.MM;
          },
        },
        dayLabel: {
          color: textColor,
          fontSize: 10,
          firstDay: 1,
          nameMap: ['', t('chart.dayShort.1'), '', t('chart.dayShort.3'), '', t('chart.dayShort.5'), ''],
        },
        splitLine: { show: false },
      },
      series: [
        {
          type: 'heatmap',
          coordinateSystem: 'calendar',
          data: seriesData,
          itemStyle: {
            borderRadius: cellRadius,
            borderWidth: cellGap,
            borderColor,
          },
        },
      ],
    };

    return {
      option: chartOption,
      emptyCell: empty,
      scaleColors: colors,
      thresholds: [t1, t2, t3] as const,
      summary: { activeDays, currentStreak, peakTokens: maxTokens },
    };
  }, [data, todayMs, isDark, locale, t, cellSize, cellGap, cellRadius, formatCost]);

  const [t1, t2, t3] = thresholds;
  const legendItems = [
    { color: emptyCell, title: '0' },
    { color: scaleColors[0], title: `1 – ${formatTokens(t1)}` },
    { color: scaleColors[1], title: `${formatTokens(t1 + 1)} – ${formatTokens(t2)}` },
    { color: scaleColors[2], title: `${formatTokens(t2 + 1)} – ${formatTokens(t3)}` },
    { color: scaleColors[3], title: `> ${formatTokens(t3)}` },
  ];

  return (
    <Card>
      <CardHeader className="flex flex-col gap-2.5 space-y-0 pb-3 md:flex-row md:items-center md:justify-between">
        <div className="flex flex-wrap items-center gap-2">
          <CardTitle>{t('chart.heatmapTitle')}</CardTitle>
          <span
            title={t('chart.heatmapScopeTitle')}
            className="rounded border border-border bg-muted/60 px-1.5 py-0.5 text-[10px] font-medium text-muted-foreground"
          >
            {hasActiveFilters ? t('chart.heatmapScopeFiltered') : t('chart.heatmapScope')}
          </span>
        </div>

        <div className="flex flex-wrap items-center justify-between gap-x-3.5 gap-y-1.5 md:justify-end">
          <span className="font-mono text-[11px] text-muted-foreground tabular-nums">
            {t('chart.heatmapSummary', {
              active: summary.activeDays,
              streak: summary.currentStreak,
              peak: formatTokens(summary.peakTokens),
            })}
          </span>

          <span aria-hidden="true" className="hidden h-3 w-px bg-border/80 md:inline-block" />

          <div className="flex items-center gap-1.5 text-[11px] text-muted-foreground">
            <span>{t('chart.heatmapLess')}</span>
            <div className="flex items-center gap-1">
              {legendItems.map((item, idx) => (
                <div key={idx} className="group relative flex items-center">
                  <span
                    tabIndex={0}
                    aria-label={item.title}
                    className="h-2.5 w-2.5 rounded-[2px] border border-border/60 focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-border-strong"
                    style={{ backgroundColor: item.color }}
                  />
                  <span
                    className={cn(
                      'pointer-events-none invisible absolute bottom-full z-20 mb-1.5 whitespace-nowrap rounded border border-border bg-card px-1.5 py-0.5 font-mono text-[10px] text-foreground opacity-0 shadow-md transition-opacity group-hover:visible group-hover:opacity-100 group-focus-within:visible group-focus-within:opacity-100 tabular-nums',
                      idx === legendItems.length - 1
                        ? 'right-0'
                        : 'left-1/2 -translate-x-1/2'
                    )}
                  >
                    {item.title}
                  </span>
                </div>
              ))}
            </div>
            <span>{t('chart.heatmapMore')}</span>
          </div>
        </div>
      </CardHeader>
      <CardContent>
        <div className="flex flex-col gap-5 lg:flex-row lg:items-center">
          <div className="grid shrink-0 grid-cols-3 gap-3 lg:w-36 lg:grid-cols-1 lg:gap-4">
            <div>
              <div className="text-[11px] text-muted-foreground">{t('heatmap.activeDays')}</div>
              <div className="mt-0.5 font-mono text-lg font-semibold text-foreground tabular-nums">
                {streaks.activeDays}
                <span className="ml-1 text-xs font-normal text-muted-foreground">
                  / {streaks.totalDays}
                </span>
              </div>
            </div>
            <div>
              <div className="text-[11px] text-muted-foreground">{t('heatmap.currentStreak')}</div>
              <div className="mt-0.5 font-mono text-lg font-semibold text-foreground tabular-nums">
                {streaks.currentStreak}
                <span className="ml-1 text-xs font-normal text-muted-foreground">
                  {t('heatmap.daysUnit')}
                </span>
              </div>
            </div>
            <div>
              <div className="text-[11px] text-muted-foreground">{t('heatmap.longestStreak')}</div>
              <div className="mt-0.5 font-mono text-lg font-semibold text-foreground tabular-nums">
                {streaks.longestStreak}
                <span className="ml-1 text-xs font-normal text-muted-foreground">
                  {t('heatmap.daysUnit')}
                </span>
              </div>
            </div>
          </div>

          <div className="relative min-w-0 flex-1">
            {scrollEdge.left && (
              <div
                aria-hidden="true"
                className="pointer-events-none absolute inset-y-0 left-0 z-10 flex w-7 items-center justify-start bg-gradient-to-r from-card via-card/85 to-transparent pl-0.5 text-muted-foreground/75"
              >
                <ChevronLeft className="h-3.5 w-3.5" />
              </div>
            )}
            {scrollEdge.right && (
              <div
                aria-hidden="true"
                className="pointer-events-none absolute inset-y-0 right-0 z-10 flex w-7 items-center justify-end bg-gradient-to-l from-card via-card/85 to-transparent pr-0.5 text-muted-foreground/75"
              >
                <ChevronRight className="h-3.5 w-3.5" />
              </div>
            )}
            <div
              ref={scrollRef}
              onScroll={updateScrollEdge}
              className="overflow-x-auto no-scrollbar"
            >
              <div className="mx-auto" style={{ width: innerWidth }}>
                <EChartBox option={option} height={chartHeight} ariaLabel={t('chart.heatmapTitle')} />
              </div>
            </div>
          </div>
        </div>
      </CardContent>
    </Card>
  );
}
