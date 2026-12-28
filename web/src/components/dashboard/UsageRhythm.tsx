import * as React from 'react';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card';
import { SmoothHeight } from '@/components/ui/smooth-height';
import { EChartBox, escapeHtml, type EChartsOption } from '@/components/charts/EChartBox';
import { getChartTheme, getTooltipBase } from '@/components/charts/chartTheme';
import { useCurrency } from '@/contexts/CurrencyContext';
import { useI18n, type TranslationKey } from '@/contexts/I18nContext';
import { useTheme } from '@/contexts/ThemeContext';
import {
  formatHourRange,
  isShortRhythmPeriod,
  isoWeekdayToJsDay,
  slotKey,
  summarizeRhythm,
  type RhythmBucket,
  type RhythmMetric,
} from '@/lib/rhythm';
import { cn, formatPercent, formatTokens } from '@/lib/utils';
import type { ActivitySlot, AnalyticsPeriod } from '@/types/api';

interface UsageRhythmProps {
  data: ActivitySlot[];
  period?: AnalyticsPeriod;
  tz?: string;
}

type SideTab = 'hourly' | 'weekday';

const BAND_HOURS = ['00–06', '06–12', '12–18', '18–24'] as const;
const MATRIX_GRID_LEFT = 40;
const MATRIX_GRID_RIGHT = 8;
const MATRIX_GRID_TOP = 6;
const MATRIX_GRID_BOTTOM = 24;
const MATRIX_COLS = 24;
const MATRIX_ROWS = 7;

function formatAxisTokens(v: number): string {
  return formatTokens(v)
    .replace(/\.0+(?=[KMB]$)/, '')
    .replace(/(\.\d*[1-9])0+(?=[KMB]$)/, '$1');
}

function stripTrailingZeroDecimals(formatted: string): string {
  return formatted.replace(/\.0+$/, '');
}

export function UsageRhythm({ data, period, tz }: UsageRhythmProps) {
  const { theme } = useTheme();
  const { t } = useI18n();
  const { convertCost, formatCost, formatConvertedCost } = useCurrency();
  const isDark = theme === 'dark';

  const formatBucketCost = React.useCallback(
    (amount: number, partial: boolean, unavailable: boolean): string => {
      if (unavailable) return '—';
      if (partial) return amount > 0 ? `≥${formatCost(amount)}` : '—';
      return formatCost(amount);
    },
    [formatCost]
  );

  const formatSlotCost = React.useCallback(
    (slot: ActivitySlot | undefined): string => {
      if (!slot) return formatCost(0);
      return slot.cost_unavailable ? '—' : formatCost(slot.cost_usd);
    },
    [formatCost]
  );

  const formatMetricValue = React.useCallback(
    (bucket: RhythmBucket, m: RhythmMetric): string => {
      if (m === 'tokens') return formatTokens(bucket.totalTokens);
      return formatBucketCost(bucket.costUSD, bucket.partialCost, bucket.costUnavailable);
    },
    [formatBucketCost]
  );

  const [metric, setMetric] = React.useState<RhythmMetric>('tokens');
  const [sideTab, setSideTab] = React.useState<SideTab>('hourly');
  const [scrollEl, setScrollEl] = React.useState<HTMLDivElement | null>(null);
  const [containerWidth, setContainerWidth] = React.useState(680);
  const [scrollEdge, setScrollEdge] = React.useState({ left: false, right: false });

  const updateScrollEdge = React.useCallback(() => {
    if (!scrollEl) return;
    const maxScroll = scrollEl.scrollWidth - scrollEl.clientWidth;
    if (maxScroll <= 2) {
      setScrollEdge({ left: false, right: false });
      return;
    }
    setScrollEdge({
      left: scrollEl.scrollLeft > 4,
      right: scrollEl.scrollLeft < maxScroll - 4,
    });
  }, [scrollEl]);

  React.useEffect(() => {
    if (!scrollEl) return;
    const updateWidth = () => {
      if (scrollEl.clientWidth > 0) {
        setContainerWidth(scrollEl.clientWidth);
      }
      updateScrollEdge();
    };
    updateWidth();
    const ro = new ResizeObserver(updateWidth);
    ro.observe(scrollEl);
    return () => ro.disconnect();
  }, [scrollEl, updateScrollEdge]);

  const matrixGridLeft = containerWidth < 460 ? 32 : MATRIX_GRID_LEFT;
  const matrixGridRight = containerWidth < 460 ? 4 : MATRIX_GRID_RIGHT;
  const cellSize = Math.min(
    32,
    Math.max(11, Math.floor((containerWidth - matrixGridLeft - matrixGridRight) / MATRIX_COLS))
  );
  const cellGap = cellSize >= 22 ? 3 : cellSize >= 15 ? 2 : 1;
  const gridWidth = MATRIX_COLS * cellSize;
  const gridHeight = MATRIX_ROWS * cellSize;
  const innerWidth = matrixGridLeft + gridWidth + matrixGridRight;
  const chartHeight = MATRIX_GRID_TOP + gridHeight + MATRIX_GRID_BOTTOM;

  React.useEffect(() => {
    updateScrollEdge();
  }, [innerWidth, data, updateScrollEdge]);

  const summary = React.useMemo(() => summarizeRhythm(data, metric), [data, metric]);
  const shortPeriod = React.useMemo(() => isShortRhythmPeriod(period), [period]);
  const displayTz = period?.tz || tz;

  const weekdayLabels = React.useMemo(
    () =>
      Array.from({ length: 7 }, (_, isoDay) =>
        t(`chart.weekday.${isoWeekdayToJsDay(isoDay)}` as TranslationKey)
      ),
    [t]
  );

  const hourLabels = React.useMemo(
    () => Array.from({ length: 24 }, (_, hour) => String(hour).padStart(2, '0')),
    []
  );

  const emptyCell = isDark ? '#18181b' : '#ebedf0';
  const scaleColors = React.useMemo(
    () =>
      isDark
        ? (['#064e3b', '#047857', '#10b981', '#34d399'] as const)
        : (['#d1fae5', '#6ee7b7', '#10b981', '#047857'] as const),
    [isDark]
  );

  const formatLegendValue = React.useCallback(
    (v: number) => (metric === 'tokens' ? formatTokens(v) : formatCost(v)),
    [metric, formatCost]
  );

  const matrixOption = React.useMemo<EChartsOption>(() => {
    const chartTheme = getChartTheme(isDark);
    const [t1, t2, t3] = summary.thresholds;
    const matrixData: Array<[number, number, number]> = [];
    for (let day = 0; day < 7; day++) {
      for (let hour = 0; hour < 24; hour++) {
        const slot = summary.slotMap.get(slotKey(day, hour));
        const val = !slot
          ? 0
          : metric === 'tokens'
          ? slot.total_tokens
          : slot.cost_unavailable
          ? 0
          : slot.cost_usd;
        matrixData.push([hour, day, val]);
      }
    }

    return {
      tooltip: {
        ...getTooltipBase(chartTheme),
        position: 'top',
        formatter: (p: unknown) => {
          const val = (p as { value?: unknown })?.value;
          if (!Array.isArray(val) || val.length < 3) return '';
          const [hour, day] = val as [number, number, number];
          const slot = summary.slotMap.get(slotKey(day, hour));
          const tokens = slot?.total_tokens ?? 0;
          const slotVal = !slot
            ? 0
            : metric === 'tokens'
            ? slot.total_tokens
            : slot.cost_unavailable
            ? 0
            : slot.cost_usd;
          const share = summary.metricTotal > 0 && slotVal > 0 ? formatPercent(slotVal / summary.metricTotal) : '';
          const lines = [
            `<b>${escapeHtml(weekdayLabels[day] ?? '')} ${escapeHtml(formatHourRange(hour))}</b>`,
            `${escapeHtml(t('common.tokens'))}: ${escapeHtml(formatTokens(tokens))}${
              metric === 'tokens' && share ? ` (${escapeHtml(share)})` : ''
            }`,
            `${escapeHtml(t('common.cost'))}: ${escapeHtml(formatSlotCost(slot))}${
              metric === 'cost' && share && !slot?.cost_unavailable ? ` (${escapeHtml(share)})` : ''
            }`,
          ];
          if (slot && slot.record_count > 0) {
            lines.push(
              `${escapeHtml(t('chart.records'))}: ${escapeHtml(slot.record_count.toLocaleString('en-US'))}`
            );
          }
          return lines.join('<br/>');
        },
      },
      grid: {
        left: matrixGridLeft,
        top: MATRIX_GRID_TOP,
        width: gridWidth,
        height: gridHeight,
      },
      xAxis: {
        type: 'category',
        data: hourLabels,
        splitArea: { show: false },
        axisLine: { show: false },
        axisTick: { show: false },
        axisLabel: {
          color: chartTheme.textColor,
          fontSize: cellSize < 15 ? 9 : 10,
          interval: cellSize < 15 ? 3 : 1,
        },
      },
      yAxis: {
        type: 'category',
        data: weekdayLabels,
        inverse: true,
        splitArea: { show: false },
        axisLine: { show: false },
        axisTick: { show: false },
        axisLabel: {
          color: chartTheme.textColor,
          fontSize: cellSize < 15 ? 10 : 11,
        },
      },
      visualMap: {
        show: false,
        type: 'piecewise',
        min: 0,
        max: Math.max(summary.maxSlotValue, t3),
        pieces: [
          { value: 0, color: emptyCell },
          { gt: 0, lte: t1, color: scaleColors[0] },
          { gt: t1, lte: t2, color: scaleColors[1] },
          { gt: t2, lte: t3, color: scaleColors[2] },
          { gt: t3, color: scaleColors[3] },
        ],
      },
      series: [
        {
          type: 'heatmap',
          data: matrixData,
          itemStyle: {
            borderRadius: 3,
            borderWidth: cellGap,
            borderColor: chartTheme.surfaceBg,
          },
          emphasis: {
            itemStyle: {
              borderColor: isDark ? '#e4e4e7' : '#18181b',
              borderWidth: 1.5,
            },
          },
        },
      ],
    };
  }, [summary, metric, isDark, emptyCell, scaleColors, hourLabels, weekdayLabels, t, formatSlotCost, gridWidth, gridHeight, cellGap]);

  const hourlyOption = React.useMemo<EChartsOption>(() => {
    const chartTheme = getChartTheme(isDark);
    const peakKey = summary.peakHour?.key;
    const peakColor = isDark ? '#34d399' : '#059669';
    const normalColor = isDark ? 'rgba(16, 185, 129, 0.45)' : 'rgba(16, 185, 129, 0.5)';

    return {
      tooltip: {
        ...getTooltipBase(chartTheme),
        trigger: 'axis',
        axisPointer: { type: 'shadow' },
        formatter: (params: unknown) => {
          const items = Array.isArray(params) ? params : [];
          if (!items.length) return '';
          const hour = (items[0] as { dataIndex?: number }).dataIndex;
          if (typeof hour !== 'number') return '';
          const bucket = summary.byHour[hour];
          if (!bucket) return '';
          const shareText = bucket.share > 0 ? ` (${formatPercent(bucket.share)})` : '';
          const lines = [
            `<b>${escapeHtml(formatHourRange(hour))}</b>`,
            `${escapeHtml(t('common.tokens'))}: ${escapeHtml(formatTokens(bucket.totalTokens))}${
              metric === 'tokens' ? escapeHtml(shareText) : ''
            }`,
            `${escapeHtml(t('common.cost'))}: ${escapeHtml(
              formatBucketCost(bucket.costUSD, bucket.partialCost, bucket.costUnavailable)
            )}${metric === 'cost' && !bucket.costUnavailable ? escapeHtml(shareText) : ''}`,
          ];
          if (bucket.recordCount > 0) {
            lines.push(
              `${escapeHtml(t('chart.records'))}: ${escapeHtml(bucket.recordCount.toLocaleString('en-US'))}`
            );
          }
          return lines.join('<br/>');
        },
      },
      grid: { left: 8, right: 8, top: 10, bottom: 22, containLabel: true },
      xAxis: {
        type: 'category',
        data: hourLabels,
        axisLine: { lineStyle: { color: chartTheme.axisLineColor } },
        axisTick: { show: false },
        axisLabel: {
          color: chartTheme.textColor,
          fontSize: 10,
          interval: 5,
        },
      },
      yAxis: {
        type: 'value',
        splitNumber: 3,
        splitLine: { lineStyle: { color: chartTheme.splitLineColor, type: 'dashed' } },
        axisLabel: {
          color: chartTheme.textColor,
          fontSize: 10,
          formatter: (v: number) =>
            metric === 'tokens'
              ? formatAxisTokens(v)
              : stripTrailingZeroDecimals(formatConvertedCost(v)),
        },
      },
      series: [
        {
          type: 'bar',
          barMaxWidth: 12,
          data: summary.byHour.map((bucket) => ({
            value:
              metric === 'cost'
                ? Number(convertCost(bucket.value).toFixed(4))
                : bucket.value,
            itemStyle: {
              color: bucket.key === peakKey && bucket.value > 0 ? peakColor : normalColor,
              borderRadius: [2, 2, 0, 0],
            },
          })),
        },
      ],
    };
  }, [summary, metric, isDark, hourLabels, t, convertCost, formatConvertedCost, formatBucketCost]);

  const [t1, t2, t3] = summary.thresholds;
  const legendItems = React.useMemo(() => {
    if (metric === 'tokens') {
      return [
        { color: emptyCell, title: '0' },
        { color: scaleColors[0], title: `1 – ${formatTokens(t1)}` },
        { color: scaleColors[1], title: `${formatTokens(t1 + 1)} – ${formatTokens(t2)}` },
        { color: scaleColors[2], title: `${formatTokens(t2 + 1)} – ${formatTokens(t3)}` },
        { color: scaleColors[3], title: `> ${formatTokens(t3)}` },
      ];
    }
    return [
      { color: emptyCell, title: formatCost(0) },
      { color: scaleColors[0], title: `≤ ${formatLegendValue(t1)}` },
      { color: scaleColors[1], title: `${formatLegendValue(t1)} – ${formatLegendValue(t2)}` },
      { color: scaleColors[2], title: `${formatLegendValue(t2)} – ${formatLegendValue(t3)}` },
      { color: scaleColors[3], title: `> ${formatLegendValue(t3)}` },
    ];
  }, [metric, emptyCell, scaleColors, t1, t2, t3, formatLegendValue, formatCost]);

  const costMissingAll = summary.hasData && metric === 'cost' && !summary.hasKnownCost;
  const dominantBandKey = React.useMemo(() => {
    let bestKey = -1;
    let bestVal = 0;
    for (const band of summary.timeBands) {
      if (band.value > bestVal) {
        bestVal = band.value;
        bestKey = band.key;
      }
    }
    return bestKey;
  }, [summary.timeBands]);

  const peakSlotLabel = summary.peakSlot
    ? `${weekdayLabels[summary.peakSlot.weekday]} ${formatHourRange(summary.peakSlot.hour)}`
    : '—';
  const peakSlotValue = summary.peakSlot
    ? metric === 'tokens'
      ? formatTokens(summary.peakSlot.total_tokens)
      : formatSlotCost(summary.peakSlot)
    : '—';

  const peakHourLabel = summary.peakHour ? formatHourRange(summary.peakHour.key) : '—';
  const peakHourSub = summary.peakHour
    ? `${formatMetricValue(summary.peakHour, metric)} · ${formatPercent(summary.peakHour.share)}`
    : '—';

  const peakWeekdayLabel = summary.peakWeekday ? weekdayLabels[summary.peakWeekday.key] : '—';
  const peakWeekdaySub = summary.peakWeekday
    ? `${formatMetricValue(summary.peakWeekday, metric)} · ${formatPercent(summary.peakWeekday.share)}`
    : '—';

  const weekdayPct = summary.metricTotal > 0 ? summary.weekdayGroup.share * 100 : 0;
  const weekendPct = summary.metricTotal > 0 ? summary.weekendGroup.share * 100 : 0;
  const weekdayBarColor = isDark ? '#10b981' : '#059669';
  const weekendBarColor = isDark ? '#22d3ee' : '#0891b2';

  return (
    <Card>
      <CardHeader className="flex flex-col gap-2.5 space-y-0 pb-3 sm:flex-row sm:items-center sm:justify-between">
        <div className="flex flex-wrap items-center gap-2">
          <CardTitle>{t('chart.rhythmTitle')}</CardTitle>
          {displayTz && (
            <span className="rounded border border-border bg-muted/60 px-1.5 py-0.5 font-mono text-[10px] font-medium text-muted-foreground">
              {displayTz}
            </span>
          )}
          {shortPeriod && (
            <span
              title={t('chart.rhythmShortScopeTitle')}
              className="rounded border border-amber-500/30 bg-amber-500/10 px-1.5 py-0.5 text-[10px] font-medium text-amber-700 dark:text-amber-400"
            >
              {t('chart.rhythmShortScope')}
            </span>
          )}
        </div>

        <div className="inline-flex shrink-0 self-start rounded-md border border-border bg-muted p-0.5 text-xs sm:self-auto">
          {(['tokens', 'cost'] as const).map((key) => (
            <button
              key={key}
              type="button"
              aria-pressed={metric === key}
              onClick={() => setMetric(key)}
              className={cn(
                'cursor-pointer rounded-sm px-2 py-0.5 font-medium transition-colors',
                metric === key
                  ? 'bg-card font-semibold text-foreground shadow-xs ring-1 ring-border/70 dark:ring-white/10'
                  : 'text-muted-foreground hover:text-foreground'
              )}
            >
              {t(key === 'tokens' ? 'common.tokens' : 'common.cost')}
            </button>
          ))}
        </div>
      </CardHeader>

      <CardContent>
        {!summary.hasData ? (
          <div className="flex h-[220px] items-center justify-center text-xs text-muted-foreground">
            {t('chart.rhythmEmpty')}
          </div>
        ) : costMissingAll ? (
          <div className="flex h-[220px] items-center justify-center text-center text-xs text-muted-foreground">
            {t('chart.rhythmCostUnavailable')}
          </div>
        ) : (
          <div className="space-y-4">
            {/* Embedded Insight Strip */}
            <div className="grid grid-cols-2 overflow-hidden rounded-lg border border-border/60 bg-muted/35 dark:bg-muted/45 md:grid-cols-4">
              <div className="border-b border-r border-border/50 px-3.5 py-2.5 md:border-b-0">
                <div className="truncate text-[11px] font-medium text-muted-foreground/90">
                  {t('chart.rhythmPeakSlot')}
                </div>
                <div className="mt-0.5 truncate font-mono text-xs font-semibold text-foreground sm:text-[13px]">
                  {peakSlotLabel}
                </div>
                <div className="mt-0.5 truncate font-mono text-[11px] text-muted-foreground tabular-nums">
                  {peakSlotValue}
                </div>
              </div>

              <div className="border-b border-border/50 px-3.5 py-2.5 md:border-b-0 md:border-r">
                <div className="truncate text-[11px] font-medium text-muted-foreground/90">
                  {t('chart.rhythmPeakHour')}
                </div>
                <div className="mt-0.5 truncate font-mono text-xs font-semibold text-foreground sm:text-[13px]">
                  {peakHourLabel}
                </div>
                <div className="mt-0.5 truncate font-mono text-[11px] text-muted-foreground tabular-nums">
                  {peakHourSub}
                </div>
              </div>

              <div className="border-r border-border/50 px-3.5 py-2.5">
                <div className="truncate text-[11px] font-medium text-muted-foreground/90">
                  {t('chart.rhythmPeakWeekday')}
                </div>
                <div className="mt-0.5 truncate font-mono text-xs font-semibold text-foreground sm:text-[13px]">
                  {peakWeekdayLabel}
                </div>
                <div className="mt-0.5 truncate font-mono text-[11px] text-muted-foreground tabular-nums">
                  {peakWeekdaySub}
                </div>
              </div>

              <div className="px-3.5 py-2.5">
                <div className="flex items-center justify-between gap-2 text-[11px] font-medium text-muted-foreground/90">
                  <span className="truncate">{t('chart.rhythmWeekdaySplit')}</span>
                </div>
                <div
                  className="mt-0.5 flex flex-wrap items-center gap-x-1.5 gap-y-0.5 font-mono text-xs font-semibold tabular-nums text-foreground sm:text-[13px]"
                  title={
                    summary.metricTotal > 0
                      ? `${t('chart.rhythmWeekdayLabel')}: ${formatPercent(summary.weekdayGroup.share)} · ${t('chart.rhythmWeekendLabel')}: ${formatPercent(summary.weekendGroup.share)}`
                      : undefined
                  }
                >
                  {summary.metricTotal > 0 ? (
                    <>
                      <span className="inline-flex items-center gap-1">
                        <span
                          className="h-2 w-2 shrink-0 rounded-full"
                          style={{ backgroundColor: weekdayBarColor }}
                          aria-hidden="true"
                        />
                        <span>{weekdayPct.toFixed(1)}%</span>
                      </span>
                      <span className="font-normal text-muted-foreground/60">/</span>
                      <span className="inline-flex items-center gap-1">
                        <span
                          className="h-2 w-2 shrink-0 rounded-full"
                          style={{ backgroundColor: weekendBarColor }}
                          aria-hidden="true"
                        />
                        <span>{weekendPct.toFixed(1)}%</span>
                      </span>
                    </>
                  ) : (
                    '—'
                  )}
                </div>
                <div
                  className="mt-1.5 flex h-1.5 w-full overflow-hidden rounded-full bg-track"
                  title={`${t('chart.rhythmWeekdayLabel')}: ${formatPercent(summary.weekdayGroup.share)} · ${t('chart.rhythmWeekendLabel')}: ${formatPercent(summary.weekendGroup.share)}`}
                >
                  <div
                    className="h-full transition-all"
                    style={{
                      width: `${Math.min(100, Math.max(0, weekdayPct))}%`,
                      backgroundColor: weekdayBarColor,
                    }}
                  />
                  <div
                    className="h-full transition-all"
                    style={{
                      width: `${Math.min(100, Math.max(0, weekendPct))}%`,
                      backgroundColor: weekendBarColor,
                    }}
                  />
                </div>
              </div>
            </div>

            {/* Matrix + Right Profile */}
            <div className="grid grid-cols-1 gap-5 xl:grid-cols-12">
              <div className="min-w-0 xl:col-span-8">
                <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
                  <span className="text-xs font-medium text-muted-foreground">
                    {t('chart.rhythmMatrixTitle')}
                  </span>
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
                <div className="relative">
                  {scrollEdge.left && (
                    <div
                      aria-hidden="true"
                      className="pointer-events-none absolute inset-y-0 left-0 z-10 w-6 bg-gradient-to-r from-card to-transparent"
                    />
                  )}
                  {scrollEdge.right && (
                    <div
                      aria-hidden="true"
                      className="pointer-events-none absolute inset-y-0 right-0 z-10 w-6 bg-gradient-to-l from-card to-transparent"
                    />
                  )}
                  <div
                    ref={setScrollEl}
                    onScroll={updateScrollEdge}
                    className="overflow-x-auto no-scrollbar"
                  >
                    <div className="mx-auto" style={{ width: innerWidth }}>
                      <EChartBox
                        option={matrixOption}
                        height={chartHeight}
                        ariaLabel={t('chart.rhythmMatrixTitle')}
                      />
                    </div>
                  </div>
                </div>
              </div>

              <div className="min-w-0 xl:col-span-4 xl:border-l xl:border-border/60 xl:pl-5">
                <div className="mb-2.5 flex items-center justify-between gap-2">
                  <div className="inline-flex shrink-0 rounded-md border border-border bg-muted p-0.5 text-[11px]">
                    {(['hourly', 'weekday'] as const).map((tab) => (
                      <button
                        key={tab}
                        type="button"
                        aria-pressed={sideTab === tab}
                        onClick={() => setSideTab(tab)}
                        className={cn(
                          'cursor-pointer whitespace-nowrap rounded-sm px-2 py-0.5 font-medium transition-colors',
                          sideTab === tab
                            ? 'bg-card font-semibold text-foreground shadow-xs ring-1 ring-border/70 dark:ring-white/10'
                            : 'text-muted-foreground hover:text-foreground'
                        )}
                      >
                        {t(tab === 'hourly' ? 'chart.rhythmTabHourly' : 'chart.rhythmTabWeekday')}
                      </button>
                    ))}
                  </div>
                  <span className="shrink-0 whitespace-nowrap font-mono text-[11px] text-muted-foreground tabular-nums">
                    {metric === 'tokens'
                      ? formatTokens(summary.totalTokens)
                      : formatBucketCost(
                          summary.totalCostUSD,
                          summary.hasPartialCost,
                          summary.hasPartialCost && summary.totalCostUSD === 0
                        )}
                  </span>
                </div>

                <SmoothHeight transitionKey={sideTab}>
                  {sideTab === 'hourly' ? (
                  <div className="space-y-3">
                    <EChartBox
                      option={hourlyOption}
                      height={156}
                      ariaLabel={t('chart.rhythmHourlyAria')}
                    />
                    <div className="grid grid-cols-2 gap-1.5 sm:grid-cols-4 xl:grid-cols-2">
                      {summary.timeBands.map((band) => {
                        const isDominant = band.key === dominantBandKey && band.value > 0;
                        return (
                          <div
                            key={band.key}
                            title={`${t(`chart.rhythmBand.${band.key}` as TranslationKey)} (${BAND_HOURS[band.key]}) · ${formatMetricValue(band, metric)}`}
                            className={cn(
                              'min-w-0 rounded-md border px-2.5 py-1.5 text-[11px]',
                              isDominant
                                ? 'border-emerald-500/40 bg-emerald-500/10'
                                : 'border-border/60 bg-muted/30'
                            )}
                          >
                            <div className="flex items-center justify-between gap-1">
                              <span className="whitespace-nowrap font-medium text-foreground">
                                {t(`chart.rhythmBand.${band.key}` as TranslationKey)}
                              </span>
                              <span className="shrink-0 whitespace-nowrap font-mono text-[10px] text-muted-foreground">
                                {BAND_HOURS[band.key]}
                              </span>
                            </div>
                            <div className="mt-0.5 flex items-baseline justify-between gap-1 font-mono tabular-nums">
                              <span className="shrink-0 whitespace-nowrap text-foreground">
                                {formatPercent(band.share)}
                              </span>
                              <span className="min-w-0 truncate text-[10px] text-muted-foreground">
                                {formatMetricValue(band, metric)}
                              </span>
                            </div>
                          </div>
                        );
                      })}
                    </div>
                  </div>
                ) : (
                  <div className="space-y-2.5 pt-0.5">
                    {summary.byWeekday.map((bucket) => {
                      const isWeekend = bucket.key >= 5;
                      const pct = bucket.share * 100;
                      const barColor = isWeekend ? weekendBarColor : weekdayBarColor;
                      return (
                        <div key={bucket.key} className="space-y-1">
                          <div className="flex items-baseline justify-between gap-2 text-xs">
                            <span
                              className={cn(
                                'font-medium',
                                isWeekend ? 'text-cyan-600 dark:text-cyan-400' : 'text-foreground'
                              )}
                            >
                              {weekdayLabels[bucket.key]}
                            </span>
                            <span className="flex shrink-0 items-center gap-2 font-mono text-[11px] tabular-nums">
                              <span className="text-foreground">
                                {formatMetricValue(bucket, metric)}
                              </span>
                              <span className="w-12 text-right text-muted-foreground">
                                {formatPercent(bucket.share)}
                              </span>
                            </span>
                          </div>
                          <div className="h-1.5 w-full overflow-hidden rounded-full bg-track">
                            <div
                              className="h-full rounded-full transition-all duration-300"
                              style={{
                                width: `${Math.min(100, Math.max(pct, bucket.value > 0 ? 1.5 : 0))}%`,
                                backgroundColor: barColor,
                                opacity: isDark ? 0.85 : 0.9,
                              }}
                            />
                          </div>
                        </div>
                      );
                    })}
                  </div>
                )}
                </SmoothHeight>
              </div>
            </div>
          </div>
        )}
      </CardContent>
    </Card>
  );
}
