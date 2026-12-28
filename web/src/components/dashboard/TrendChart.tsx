import * as React from 'react';
import { Eye, EyeOff } from 'lucide-react';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card';
import { SmoothHeight } from '@/components/ui/smooth-height';
import { EChartBox, escapeHtml, type EChartsOption } from '@/components/charts/EChartBox';
import { getChartTheme, getTooltipBase } from '@/components/charts/chartTheme';
import { useCurrency } from '@/contexts/CurrencyContext';
import { useI18n } from '@/contexts/I18nContext';
import { useTheme } from '@/contexts/ThemeContext';
import {
  aggregateModelSeriesByFamily,
  getFamilyColor,
  TOOL_PALETTE_DARK,
  TOOL_PALETTE_LIGHT,
} from '@/lib/modelFamily';
import { alignDimensionSeries, alignPeriods, canCompareCosts, formatChange, trendBuckets } from '@/lib/trend';
import { getTokenPalette } from '@/lib/tokenPalette';
import { cn, formatPercent, formatTokens } from '@/lib/utils';
import type {
  AnalyticsPeriod,
  AnalyticsPrevious,
  DimensionSeries,
  PricingCoverage,
  TimeRange,
  TimeseriesPoint,
} from '@/types/api';

interface TrendChartProps {
  data: TimeseriesPoint[];
  toolTimeseries?: DimensionSeries[];
  modelTimeseries?: DimensionSeries[];
  range?: TimeRange;
  period?: AnalyticsPeriod;
  previous?: AnalyticsPrevious;
  coverage?: PricingCoverage;
  sparse?: boolean;
}

type SeriesKey = 'input' | 'output' | 'cacheRead' | 'cacheWrite' | 'cost';
type StackMode = 'breakdown' | 'tool' | 'model' | 'family';
type DimensionMetric = 'tokens' | 'cost';

const HIDE_CACHE_STORAGE_KEY = 'tokenpulse_trend_hide_cache';
const BREAKDOWN_METRIC_STORAGE_KEY = 'tokenpulse_trend_breakdown_metric';
const OTHER_SERIES_KEY = '__other__';

type ChartValue = number | '-';

function finiteNonNegative(value: unknown): number | undefined {
  return typeof value === 'number' && Number.isFinite(value) && value >= 0 ? value : undefined;
}

function getBreakdownPoint(point: TimeseriesPoint) {
  const costPart = (value: unknown) => point.cost_unavailable ? undefined : finiteNonNegative(value);
  return {
    costs: {
      input: costPart(point.input_cost_usd),
      output: costPart(point.output_cost_usd),
      cacheRead: costPart(point.cache_read_cost_usd),
      cacheWrite: costPart(point.cache_write_cost_usd),
    },
    totalCost: getMetricValue(point, 'cost_usd'),
    inputTokens: finiteNonNegative(point.input_tokens),
    outputTokens: finiteNonNegative(point.output_tokens),
    cacheReadTokens: finiteNonNegative(point.cache_read_tokens),
    cacheWriteTokens: finiteNonNegative(point.cache_write_tokens),
  };
}

function sumIfComplete(values: (number | undefined)[]): number | undefined {
  let sum = 0;
  for (const value of values) {
    if (value === undefined) return undefined;
    sum += value;
  }
  return finiteNonNegative(sum);
}

function formatTokenValue(value: number | undefined): string {
  return value === undefined ? '—' : formatTokens(value);
}

function convertedChartValue(value: unknown, convertCost: (value: number) => number, unavailable = false): ChartValue {
  if (unavailable) return '-';
  const normalized = finiteNonNegative(value);
  if (normalized === undefined) return '-';
  const converted = convertCost(normalized);
  return Number.isFinite(converted) ? Number(converted.toFixed(4)) : '-';
}

function getDataIndex(params: unknown, length: number): number | undefined {
  if (!Array.isArray(params) || !params.length) return undefined;
  const first = params[0];
  if (!first || typeof first !== 'object') return undefined;
  const index = (first as { dataIndex?: unknown }).dataIndex;
  return typeof index === 'number' && Number.isInteger(index) && index >= 0 && index < length ? index : undefined;
}

function getMetricValue(
  point: TimeseriesPoint | undefined,
  metric: 'total_tokens' | 'cost_usd'
): number | undefined {
  if (!point || (metric === 'cost_usd' && point.cost_unavailable)) return undefined;
  return finiteNonNegative(point[metric]);
}

function getInitialBreakdownMetric(): DimensionMetric {
  try {
    if (typeof window !== 'undefined') {
      const saved = localStorage.getItem(BREAKDOWN_METRIC_STORAGE_KEY);
      if (saved === 'cost' || saved === 'tokens') return saved;
    }
  } catch {
    // ignore storage errors
  }
  return 'tokens';
}

function formatAxisTokens(v: number): string {
  return formatTokens(v)
    .replace(/\.0+(?=[KMB]$)/, '')
    .replace(/(\.\d*[1-9])0+(?=[KMB]$)/, '$1');
}

function stripTrailingZeroDecimals(formatted: string): string {
  return formatted.replace(/\.0+$/, '');
}

function getInitialHiddenSeries(): Set<SeriesKey> {
  try {
    if (typeof window !== 'undefined' && localStorage.getItem(HIDE_CACHE_STORAGE_KEY) === '1') {
      return new Set<SeriesKey>(['cacheRead', 'cacheWrite']);
    }
  } catch {
    // ignore storage errors
  }
  return new Set<SeriesKey>();
}

export function TrendChart({
  data,
  toolTimeseries = [],
  modelTimeseries = [],
  period,
  previous,
  coverage,
  range,
  sparse,
}: TrendChartProps) {
  const buckets = React.useMemo(() => trendBuckets(data, period, range, sparse), [data, period, range, sparse]);
  const allowCost = canCompareCosts(coverage, previous);
  return previous ? (
    <ComparisonTrend
      key={allowCost ? 'priced' : 'tokens'}
      current={buckets}
      previous={previous}
      range={range}
      allowCost={allowCost}
    />
  ) : (
    <StackedTrend
      buckets={buckets}
      toolTimeseries={toolTimeseries}
      modelTimeseries={modelTimeseries}
    />
  );
}

type TrendBuckets = ReturnType<typeof trendBuckets>;

function ComparisonTrend({ current, previous, range, allowCost }: {
  current: TrendBuckets;
  previous: AnalyticsPrevious;
  range?: TimeRange;
  allowCost: boolean;
}) {
  const { theme } = useTheme();
  const { t } = useI18n();
  const { currency, convertCost, formatCost, formatConvertedCost } = useCurrency();
  const [metric, setMetric] = React.useState<'total_tokens' | 'cost_usd'>('total_tokens');
  const rows = React.useMemo(() => alignPeriods(
    current,
    previous.available ? trendBuckets(previous.timeseries, previous.period, range) : []
  ), [current, previous, range]);
  const currentColor = theme === 'dark' ? '#2dd4bf' : '#0f766e';
  const previousColor = theme === 'dark' ? '#c4b5fd' : '#7c3aed';
  const option = React.useMemo<EChartsOption>(() => {
    const chartTheme = getChartTheme(theme === 'dark');
    const format = metric === 'cost_usd' ? formatCost : formatTokens;
    const axisFormat =
      metric === 'cost_usd'
        ? (v: number) => stripTrailingZeroDecimals(formatConvertedCost(v))
        : formatAxisTokens;
    const rowStyle =
      'display:flex;justify-content:space-between;align-items:center;gap:14px;font-family:var(--font-mono),monospace;font-variant-numeric:tabular-nums';
    const subStyle = `font-size:11px;color:${chartTheme.textColor};padding-left:13px;font-family:var(--font-mono),monospace`;
    const formatRow = (label: string, value: string, color?: string, extraStyle = '') => {
      const dot = color
        ? `<span style="display:inline-block;width:7px;height:7px;border-radius:9999px;background:${color};margin-right:6px;flex-shrink:0"></span>`
        : '';
      const left = color
        ? `<span style="display:inline-flex;align-items:center">${dot}${escapeHtml(label)}</span>`
        : `<span>${escapeHtml(label)}</span>`;
      return `<div style="${rowStyle}${extraStyle}">${left}<b>${escapeHtml(value)}</b></div>`;
    };
    return {
      tooltip: {
        ...getTooltipBase(chartTheme),
        trigger: 'axis',
        formatter: (params: unknown) => {
          if (!Array.isArray(params) || !params.length) return '';
          const index = getDataIndex(params, rows.length);
          if (index === undefined) return '';
          const row = rows[index];
          if (!row) return '';
          const lines: string[] = [];
          if (row.current) {
            const value = getMetricValue(row.current.point, metric);
            if (value !== undefined) {
            lines.push(
              formatRow(t('chart.currentPeriod'), format(value), currentColor),
              `<div style="${subStyle}">${escapeHtml(row.current.tooltipLabel)}</div>`
            );
            }
          }
          if (row.previous) {
            const value = getMetricValue(row.previous.point, metric);
            if (value !== undefined) {
            lines.push(
              formatRow(
                t('chart.previousPeriod'),
                format(value),
                previousColor,
                row.current ? ';margin-top:6px' : ''
              ),
              `<div style="${subStyle}">${escapeHtml(row.previous.tooltipLabel)}</div>`
            );
            }
          }
          if (row.current && row.previous) {
            const currentValue = getMetricValue(row.current.point, metric);
            const previousValue = getMetricValue(row.previous.point, metric);
            const change =
              currentValue === undefined || previousValue === undefined
                ? undefined
                : formatChange(currentValue, previousValue, format);
            if (change) {
              lines.push(
                formatRow(
                  t('chart.difference'),
                  change,
                  undefined,
                  `;margin-top:6px;padding-top:4px;border-top:1px solid ${chartTheme.tooltipBorder}`
                )
              );
            }
          }
          return lines.join('');
        },
      },
      grid: { left: 16, right: 16, top: 26, bottom: 24, containLabel: true },
      xAxis: {
        type: 'category',
        data: rows.map((row) => row.current?.axisLabel ?? `${t('chart.previousPeriod')} ${row.previous?.axisLabel}`),
        axisLabel: { color: chartTheme.textColor, fontSize: 11 },
        axisLine: { lineStyle: { color: chartTheme.axisLineColor } },
      },
      yAxis: {
        type: 'value',
        name: metric === 'cost_usd' ? t('chart.axisCost', { currency }) : t('chart.axisTokens'),
        nameTextStyle: { color: chartTheme.textColor, fontSize: 11 },
        axisLabel: { color: chartTheme.textColor, fontSize: 11, formatter: axisFormat },
        splitLine: { lineStyle: { color: chartTheme.splitLineColor, type: 'dashed' } },
      },
      series: (['current', 'previous'] as const).map((key) => ({
        type: 'line',
        name: t(key === 'current' ? 'chart.currentPeriod' : 'chart.previousPeriod'),
        data: rows.map((row) => {
          const value = getMetricValue(row[key]?.point, metric);
          if (value === undefined) return '-';
          return metric === 'cost_usd' ? convertedChartValue(value, convertCost) : value;
        }),
        lineStyle: { type: key === 'current' ? 'solid' : 'dashed', width: 2 },
        itemStyle: { color: key === 'current' ? currentColor : previousColor },
        symbol: 'circle',
        symbolSize: 5,
      })),
    };
  }, [theme, metric, rows, currentColor, previousColor, t, currency, convertCost, formatCost, formatConvertedCost]);

  const legend = (label: string, hasData: boolean, color: string, dashed: boolean) => (
    <span className="inline-flex items-center gap-1.5 text-xs text-muted-foreground">
      <span className={cn('w-5 border-t-2', dashed && 'border-dashed')} style={{ borderColor: color }} />
      {hasData ? label : t('chart.noPeriodData', { period: label })}
    </span>
  );
  return (
    <Card className="flex h-full flex-col">
      <CardHeader className="flex flex-col gap-2.5 space-y-0 pb-3 sm:flex-row sm:items-center sm:justify-between">
        <CardTitle>{t('chart.compareTitle')}</CardTitle>
        <div className="flex flex-wrap items-center gap-x-3.5 gap-y-2">
          {legend(t('chart.currentPeriod'), current.length > 0, currentColor, false)}
          {legend(t('chart.previousPeriod'), previous.available, previousColor, true)}
          {allowCost ? (
            <div className="inline-flex shrink-0 rounded-md border border-border bg-muted p-0.5 text-xs">
              {(['total_tokens', 'cost_usd'] as const).map((key) => (
                <button
                  type="button"
                  key={key}
                  aria-pressed={metric === key}
                  onClick={() => setMetric(key)}
                  className={cn(
                    'cursor-pointer rounded-sm px-2 py-0.5 font-medium transition-colors',
                    metric === key
                      ? 'bg-card font-semibold text-foreground shadow-xs ring-1 ring-border/70 dark:ring-white/10'
                      : 'text-muted-foreground hover:text-foreground'
                  )}
                >
                  {t(key === 'total_tokens' ? 'common.tokens' : 'common.cost')}
                </button>
              ))}
            </div>
          ) : (
            <span className="text-xs text-muted-foreground">{t('coverage.noComparison')}</span>
          )}
        </div>
      </CardHeader>
      <CardContent>
        {rows.length > 0 ? (
          <EChartBox option={option} height={280} ariaLabel={t('chart.compareTitle')} />
        ) : (
          <div className="flex h-[280px] items-center justify-center text-xs text-muted-foreground">
            {t('chart.trendEmpty')}
          </div>
        )}
      </CardContent>
    </Card>
  );
}

function StackedTrend({
  buckets,
  toolTimeseries,
  modelTimeseries,
}: {
  buckets: TrendBuckets;
  toolTimeseries: DimensionSeries[];
  modelTimeseries: DimensionSeries[];
}) {
  const { theme } = useTheme();
  const { t } = useI18n();
  const { currency, convertCost, formatCost, formatConvertedCost } = useCurrency();
  const isDark = theme === 'dark';

  const [mode, setMode] = React.useState<StackMode>('breakdown');
  const [breakdownMetric, setBreakdownMetric] = React.useState<DimensionMetric>(getInitialBreakdownMetric);
  const [dimMetric, setDimMetric] = React.useState<DimensionMetric>('tokens');
  const [hiddenSeries, setHiddenSeries] = React.useState<Set<SeriesKey>>(getInitialHiddenSeries);
  const [hiddenDimKeys, setHiddenDimKeys] = React.useState<Set<string>>(() => new Set());

  const seriesData = React.useMemo(
    () => buckets.map(({ point }) => getBreakdownPoint(point)),
    [buckets]
  );
  const hasBreakdownCost = React.useMemo(
    () => seriesData.some(({ costs }) => Object.values(costs).some((value) => value !== undefined)),
    [seriesData]
  );

  const effectiveBreakdownMetric: DimensionMetric =
    breakdownMetric === 'cost' && !hasBreakdownCost ? 'tokens' : breakdownMetric;

  const handleBreakdownMetricChange = React.useCallback((next: DimensionMetric) => {
    setBreakdownMetric(next);
    try {
      localStorage.setItem(BREAKDOWN_METRIC_STORAGE_KEY, next);
    } catch {
      // ignore storage errors
    }
  }, []);

  React.useEffect(() => {
    setHiddenDimKeys(new Set());
  }, [mode]);

  const toggleSeries = React.useCallback((key: SeriesKey) => {
    setHiddenSeries((prev) => {
      const next = new Set(prev);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });
  }, []);

  const toggleDimKey = React.useCallback((key: string) => {
    setHiddenDimKeys((prev) => {
      const next = new Set(prev);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });
  }, []);

  const cacheHidden = hiddenSeries.has('cacheRead') && hiddenSeries.has('cacheWrite');

  React.useEffect(() => {
    try {
      localStorage.setItem(HIDE_CACHE_STORAGE_KEY, cacheHidden ? '1' : '0');
    } catch {
      // ignore storage errors
    }
  }, [cacheHidden]);

  const toggleCacheSeries = React.useCallback(() => {
    setHiddenSeries((prev) => {
      const next = new Set(prev);
      if (next.has('cacheRead') && next.has('cacheWrite')) {
        next.delete('cacheRead');
        next.delete('cacheWrite');
      } else {
        next.add('cacheRead');
        next.add('cacheWrite');
      }
      return next;
    });
  }, []);

  const palette = React.useMemo(() => {
    const p = getTokenPalette(isDark);
    return {
      input: p.input,
      output: p.output,
      cacheRead: p.cacheRead,
      cacheWrite: p.cacheWrite,
      cost: p.costLine,
    };
  }, [isDark]);

  const legendItems = React.useMemo(() => {
    if (effectiveBreakdownMetric === 'cost') {
      return [
        { key: 'output' as const, label: t('chart.series.output'), color: palette.output, isLine: false },
        { key: 'input' as const, label: t('chart.series.input'), color: palette.input, isLine: false },
        { key: 'cacheWrite' as const, label: t('chart.series.cacheWrite'), color: palette.cacheWrite, isLine: false },
        { key: 'cacheRead' as const, label: t('chart.series.cacheRead'), color: palette.cacheRead, isLine: false },
      ];
    }
    return [
      { key: 'input' as const, label: t('chart.series.input'), color: palette.input, isLine: false },
      { key: 'output' as const, label: t('chart.series.output'), color: palette.output, isLine: false },
      { key: 'cacheRead' as const, label: t('chart.series.cacheRead'), color: palette.cacheRead, isLine: false },
      { key: 'cacheWrite' as const, label: t('chart.series.cacheWrite'), color: palette.cacheWrite, isLine: false },
      { key: 'cost' as const, label: t('chart.axisCost', { currency }), color: palette.cost, isLine: true },
    ];
  }, [effectiveBreakdownMetric, palette, t, currency]);

  const rawDimSeries = React.useMemo(() => {
    if (mode === 'breakdown') return [];
    const source = mode === 'tool' ? toolTimeseries : modelTimeseries;
    // 维度对齐和家族聚合都会累加，先标记无效值，避免 null 变零或负数抵消有效用量。
    const series = dimMetric === 'tokens'
      ? source.map((item) => ({
          ...item,
          points: item.points.map((point) =>
            finiteNonNegative(point.total_tokens) === undefined ? { ...point, total_tokens: NaN } : point
          ),
        }))
      : source;
    return mode === 'family' ? aggregateModelSeriesByFamily(series, isDark) : series;
  }, [mode, dimMetric, toolTimeseries, modelTimeseries, isDark]);
  const alignedDim = React.useMemo(
    () => (mode === 'breakdown' ? [] : alignDimensionSeries(buckets, rawDimSeries, dimMetric)),
    [mode, buckets, rawDimSeries, dimMetric]
  );

  const dimPalette = isDark ? TOOL_PALETTE_DARK : TOOL_PALETTE_LIGHT;
  const otherColor = mode === 'family'
    ? (isDark ? '#cbd5e1' : '#334155')
    : (isDark ? '#71717a' : '#6b7280');

  const dimLegendItems = React.useMemo(
    () =>
      alignedDim.map((item, idx) => ({
        key: item.key,
        label:
          item.key === OTHER_SERIES_KEY
            ? t(mode === 'family' ? 'chart.otherModels' : 'chart.otherTools')
            : mode === 'family' && item.key === 'Other'
              ? t('chart.uncategorizedFamily')
              : item.label,
        color:
          item.key === OTHER_SERIES_KEY
            ? otherColor
            : mode === 'family'
              ? getFamilyColor(item.key, isDark)
              : dimPalette[idx % dimPalette.length],
        series: item,
      })),
    [alignedDim, dimPalette, otherColor, mode, isDark, t]
  );

  const breakdownOption = React.useMemo<EChartsOption>(() => {
    const chartTheme = getChartTheme(isDark);
    const { textColor, splitLineColor, axisLineColor, tooltipBorder } = chartTheme;

    const labels = buckets.map((bucket) => bucket.axisLabel);

    const rowStyle =
      'display:flex;justify-content:space-between;gap:16px;font-family:var(--font-mono),monospace;font-variant-numeric:tabular-nums';

    const allSeries: NonNullable<EChartsOption['series']> = [];
    if (effectiveBreakdownMetric === 'cost') {
      if (!hiddenSeries.has('output')) {
        allSeries.push({
          name: t('chart.series.output'),
          type: 'bar',
          stack: 'cost_breakdown',
          barMaxWidth: 32,
          emphasis: { focus: 'series' },
          data: seriesData.map((d) => convertedChartValue(d.costs.output, convertCost)),
          itemStyle: { color: palette.output },
        });
      }
      if (!hiddenSeries.has('input')) {
        allSeries.push({
          name: t('chart.series.input'),
          type: 'bar',
          stack: 'cost_breakdown',
          barMaxWidth: 32,
          emphasis: { focus: 'series' },
          data: seriesData.map((d) => convertedChartValue(d.costs.input, convertCost)),
          itemStyle: { color: palette.input },
        });
      }
      if (!hiddenSeries.has('cacheWrite')) {
        allSeries.push({
          name: t('chart.series.cacheWrite'),
          type: 'bar',
          stack: 'cost_breakdown',
          barMaxWidth: 32,
          emphasis: { focus: 'series' },
          data: seriesData.map((d) => convertedChartValue(d.costs.cacheWrite, convertCost)),
          itemStyle: { color: palette.cacheWrite },
        });
      }
      if (!hiddenSeries.has('cacheRead')) {
        allSeries.push({
          name: t('chart.series.cacheRead'),
          type: 'bar',
          stack: 'cost_breakdown',
          barMaxWidth: 32,
          emphasis: { focus: 'series' },
          data: seriesData.map((d) => convertedChartValue(d.costs.cacheRead, convertCost)),
          itemStyle: { color: palette.cacheRead },
        });
      }
    } else {
      if (!hiddenSeries.has('input')) {
        allSeries.push({
          name: t('chart.series.input'),
          type: 'bar',
          stack: 'tokens',
          barMaxWidth: 32,
          emphasis: { focus: 'series' },
          data: seriesData.map((d) => d.inputTokens ?? '-'),
          itemStyle: { color: palette.input },
        });
      }
      if (!hiddenSeries.has('output')) {
        allSeries.push({
          name: t('chart.series.output'),
          type: 'bar',
          stack: 'tokens',
          barMaxWidth: 32,
          emphasis: { focus: 'series' },
          data: seriesData.map((d) => d.outputTokens ?? '-'),
          itemStyle: { color: palette.output },
        });
      }
      if (!hiddenSeries.has('cacheRead')) {
        allSeries.push({
          name: t('chart.series.cacheRead'),
          type: 'bar',
          stack: 'tokens',
          barMaxWidth: 32,
          emphasis: { focus: 'series' },
          data: seriesData.map((d) => d.cacheReadTokens ?? '-'),
          itemStyle: { color: palette.cacheRead },
        });
      }
      if (!hiddenSeries.has('cacheWrite')) {
        allSeries.push({
          name: t('chart.series.cacheWrite'),
          type: 'bar',
          stack: 'tokens',
          barMaxWidth: 32,
          emphasis: { focus: 'series' },
          data: seriesData.map((d) => d.cacheWriteTokens ?? '-'),
          itemStyle: { color: palette.cacheWrite },
        });
      }
      if (!hiddenSeries.has('cost')) {
        allSeries.push({
          name: t('chart.axisCost', { currency }),
          type: 'line',
          yAxisIndex: 1,
          smooth: false,
          symbol: 'circle',
          symbolSize: 4,
          emphasis: { focus: 'series' },
          data: seriesData.map((point) => convertedChartValue(point.totalCost, convertCost)),
          lineStyle: { color: palette.cost, width: 1.75 },
          itemStyle: { color: palette.cost },
        });
      }
    }

    return {
      tooltip: {
        ...getTooltipBase(chartTheme),
        trigger: 'axis',
        axisPointer: { type: 'shadow' },
        formatter: (params: unknown) => {
          const items = Array.isArray(params) ? params : [];
          if (!items.length) return '';
          const idx = getDataIndex(items, seriesData.length);
          if (idx === undefined) return '';
          const pt = seriesData[idx];
          const display = buckets[idx];
          if (!pt || !display) return '';
          const { costs, totalCost, inputTokens, outputTokens, cacheReadTokens, cacheWriteTokens } = pt;
          const cacheDenom = sumIfComplete([inputTokens, cacheReadTokens, cacheWriteTokens]);
          const cacheHitRate =
            cacheDenom !== undefined &&
            cacheDenom > 0 &&
            cacheReadTokens !== undefined &&
            cacheWriteTokens !== undefined &&
            (cacheReadTokens > 0 || cacheWriteTokens > 0)
              ? cacheReadTokens / cacheDenom
              : undefined;
          const makeDot = (color: string) =>
            `<span style="display:inline-block;width:7px;height:7px;border-radius:9999px;background:${escapeHtml(color)};margin-right:6px;flex-shrink:0"></span>`;
          const makeSeriesRow = (color: string, label: string, value: string, extraStyle = '') =>
            `<div style="${rowStyle}${extraStyle}"><span style="display:inline-flex;align-items:center">${makeDot(color)}${escapeHtml(label)}</span><b>${escapeHtml(value)}</b></div>`;

          if (effectiveBreakdownMetric === 'cost') {
            const makeCostRow = (color: string, label: string, usd: number | undefined, tok: number | undefined) =>
              `<div style="${rowStyle}"><span style="display:inline-flex;align-items:center">${makeDot(color)}${escapeHtml(label)}</span><span><b>${escapeHtml(usd === undefined ? '—' : formatCost(usd))}</b> <span style="opacity:0.65;font-size:11px">(${escapeHtml(formatTokenValue(tok))})</span></span></div>`;
            const estTotal = sumIfComplete(Object.values(costs));
            const lines = [
              `<div style="font-weight:600;margin-bottom:4px;font-family:var(--font-mono),monospace">${escapeHtml(display.tooltipLabel)}</div>`,
              makeCostRow(palette.output, t('chart.series.output'), costs.output, outputTokens),
              makeCostRow(palette.input, t('chart.series.input'), costs.input, inputTokens),
              makeCostRow(palette.cacheWrite, t('chart.series.cacheWrite'), costs.cacheWrite, cacheWriteTokens),
              makeCostRow(palette.cacheRead, t('chart.series.cacheRead'), costs.cacheRead, cacheReadTokens),
            ];
            if (cacheHitRate !== undefined) {
              lines.push(
                `<div style="${rowStyle}"><span>${escapeHtml(t('chart.cacheHitRate'))}</span><b>${escapeHtml(formatPercent(cacheHitRate))}</b></div>`
              );
            }
            lines.push(
              `<div style="${rowStyle};margin-top:4px;border-top:1px solid ${tooltipBorder};padding-top:4px"><span>${escapeHtml(t('chart.estimatedCostTotal'))}</span><b>${escapeHtml(estTotal === undefined ? '—' : formatCost(estTotal))}</b></div>`
            );
            return lines.join('');
          }

          const lines = [
            `<div style="font-weight:600;margin-bottom:4px;font-family:var(--font-mono),monospace">${escapeHtml(display.tooltipLabel)}</div>`,
            makeSeriesRow(palette.input, t('chart.series.input'), formatTokenValue(inputTokens)),
            makeSeriesRow(palette.output, t('chart.series.output'), formatTokenValue(outputTokens)),
            makeSeriesRow(palette.cacheRead, t('chart.series.cacheRead'), formatTokenValue(cacheReadTokens)),
            makeSeriesRow(palette.cacheWrite, t('chart.series.cacheWrite'), formatTokenValue(cacheWriteTokens)),
          ];
          if (cacheHitRate !== undefined) {
            lines.push(
              `<div style="${rowStyle}"><span>${escapeHtml(t('chart.cacheHitRate'))}</span><b>${escapeHtml(formatPercent(cacheHitRate))}</b></div>`
            );
          }
          lines.push(
            makeSeriesRow(
              palette.cost,
              t('common.cost'),
              totalCost === undefined ? '—' : formatCost(totalCost),
              `;margin-top:4px;border-top:1px solid ${tooltipBorder};padding-top:4px`
            )
          );
          return lines.join('');
        },
      },
      legend: { show: false },
      grid: { left: 16, right: 16, top: 26, bottom: 24, containLabel: true },
      xAxis: {
        type: 'category',
        data: labels,
        axisLine: { lineStyle: { color: axisLineColor } },
        axisLabel: { color: textColor, fontSize: 11 },
      },
      yAxis:
        effectiveBreakdownMetric === 'cost'
          ? {
              type: 'value',
              name: t('chart.axisCost', { currency }),
              nameTextStyle: { color: textColor, fontSize: 11 },
              splitLine: { lineStyle: { color: splitLineColor, type: 'dashed' } },
              axisLabel: {
                color: textColor,
                fontSize: 11,
                formatter: (v: number) => stripTrailingZeroDecimals(formatConvertedCost(v)),
              },
            }
          : [
              {
                type: 'value',
                name: t('chart.axisTokens'),
                nameTextStyle: { color: textColor, fontSize: 11 },
                splitLine: { lineStyle: { color: splitLineColor, type: 'dashed' } },
                axisLabel: {
                  color: textColor,
                  fontSize: 11,
                  formatter: formatAxisTokens,
                },
              },
              {
                type: 'value',
                show: !hiddenSeries.has('cost'),
                name: t('chart.axisCost', { currency }),
                nameTextStyle: { color: palette.cost, fontSize: 11 },
                splitLine: { show: false },
                axisLabel: {
                  color: palette.cost,
                  fontSize: 11,
                  formatter: (v: number) => stripTrailingZeroDecimals(formatConvertedCost(v)),
                },
              },
            ],
      series: allSeries,
    };
  }, [buckets, seriesData, isDark, palette, hiddenSeries, effectiveBreakdownMetric, t, currency, convertCost, formatCost, formatConvertedCost]);

  const dimensionOption = React.useMemo<EChartsOption>(() => {
    const chartTheme = getChartTheme(isDark);
    const { textColor, splitLineColor, axisLineColor, tooltipBorder } = chartTheme;
    const labels = buckets.map((b) => b.axisLabel);
    const rowStyle =
      'display:flex;justify-content:space-between;gap:16px;font-family:var(--font-mono),monospace;font-variant-numeric:tabular-nums';

    const visibleItems = dimLegendItems.filter((item) => !hiddenDimKeys.has(item.key));

    return {
      tooltip: {
        ...getTooltipBase(chartTheme),
        trigger: 'axis',
        axisPointer: { type: 'shadow' },
        formatter: (params: unknown) => {
          const items = Array.isArray(params) ? params : [];
          if (!items.length) return '';
          const idx = getDataIndex(items, buckets.length);
          if (idx === undefined) return '';
          const display = buckets[idx];
          if (!display) return '';
          const rows: Array<{ label: string; color: string; val: number; unavailable: boolean }> = [];
          let sum = 0;
          let anyUnavailable = false;
          for (const item of visibleItems) {
            const value = finiteNonNegative(item.series.values[idx]);
            const unavailable = Boolean(item.series.unavailable[idx]) || value === undefined;
            const val = value ?? 0;
            if (val > 0 || unavailable) {
              rows.push({ label: item.label, color: item.color, val, unavailable });
              sum += val;
              if (unavailable) anyUnavailable = true;
            }
          }
          rows.sort((a, b) => b.val - a.val);
          const lines = [
            `<div style="font-weight:600;margin-bottom:4px;font-family:var(--font-mono),monospace">${escapeHtml(display.tooltipLabel)}</div>`,
          ];
          for (const r of rows) {
            const dot = `<span style="display:inline-block;width:7px;height:7px;border-radius:9999px;background:${escapeHtml(r.color)};margin-right:6px"></span>`;
            const valStr =
              r.unavailable && r.val === 0
                ? '—'
                : dimMetric === 'tokens' ? formatTokens(r.val) : formatCost(r.val);
            lines.push(
              `<div style="${rowStyle}"><span>${dot}${escapeHtml(r.label)}</span><b>${escapeHtml(valStr)}</b></div>`
            );
          }
          const totalStr =
            dimMetric === 'tokens'
              ? formatTokenValue(anyUnavailable ? undefined : finiteNonNegative(sum))
              : anyUnavailable && sum === 0
              ? '—'
              : anyUnavailable
              ? `≥${formatCost(sum)}`
              : formatCost(sum);
          lines.push(
            `<div style="${rowStyle};margin-top:4px;border-top:1px solid ${tooltipBorder};padding-top:4px"><span>${escapeHtml(t('common.total'))}</span><b>${escapeHtml(totalStr)}</b></div>`
          );
          return lines.join('');
        },
      },
      legend: { show: false },
      grid: { left: 16, right: 16, top: 26, bottom: 24, containLabel: true },
      xAxis: {
        type: 'category',
        data: labels,
        axisLine: { lineStyle: { color: axisLineColor } },
        axisLabel: { color: textColor, fontSize: 11 },
      },
      yAxis: {
        type: 'value',
        name: dimMetric === 'tokens' ? t('chart.axisTokens') : t('chart.axisCost', { currency }),
        nameTextStyle: { color: textColor, fontSize: 11 },
        splitLine: { lineStyle: { color: splitLineColor, type: 'dashed' } },
        axisLabel: {
          color: textColor,
          fontSize: 11,
          formatter: (v: number) =>
            dimMetric === 'tokens'
              ? formatAxisTokens(v)
              : stripTrailingZeroDecimals(formatConvertedCost(v)),
        },
      },
      series: visibleItems.map((item) => ({
        name: item.label,
        type: 'bar',
        stack: 'dimension',
        barMaxWidth: 32,
        emphasis: { focus: 'series' },
        itemStyle: { color: item.color },
        data: labels.map((_, idx) =>
          dimMetric === 'tokens'
            ? (finiteNonNegative(item.series.values[idx]) ?? '-')
            : convertedChartValue(item.series.values[idx], convertCost, item.series.unavailable[idx])
        ),
      })),
    };
  }, [
    buckets,
    isDark,
    dimLegendItems,
    hiddenDimKeys,
    dimMetric,
    currency,
    convertCost,
    formatCost,
    formatConvertedCost,
    t,
  ]);

  const activeOption = mode === 'breakdown' ? breakdownOption : dimensionOption;
  const hasDimCost =
    mode === 'breakdown' ||
    dimMetric === 'tokens' ||
    rawDimSeries.some((s) =>
      s.points.some((pt) => !pt.cost_unavailable && finiteNonNegative(pt.cost_usd) !== undefined)
    );
  const hasDimData = mode === 'breakdown' || alignedDim.length > 0;

  return (
    <Card className="flex h-full flex-col">
      <CardHeader className="flex flex-col gap-2.5 space-y-0 pb-3">
        <div className="flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between">
          <CardTitle>{t('chart.trendTitle')}</CardTitle>

          <div className="flex flex-wrap items-center justify-between gap-2 sm:justify-end">
            <div className="inline-flex shrink-0 rounded-md border border-border bg-muted p-0.5 text-[11px]">
              {(['breakdown', 'tool', 'model', 'family'] as const).map((m) => (
                <button
                  key={m}
                  type="button"
                  aria-pressed={mode === m}
                  onClick={() => setMode(m)}
                  className={cn(
                    'cursor-pointer rounded-sm px-2 py-0.5 font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong',
                    mode === m
                      ? 'bg-card font-semibold text-foreground shadow-xs ring-1 ring-border/70 dark:ring-white/10'
                      : 'text-muted-foreground hover:text-foreground'
                  )}
                >
                  {t(`chart.trendMode.${m}`)}
                </button>
              ))}
            </div>

            {mode === 'breakdown' ? (
              hasBreakdownCost && (
                <div className="inline-flex shrink-0 rounded-md border border-border bg-muted p-0.5 text-[11px]">
                  {(['tokens', 'cost'] as const).map((k) => (
                    <button
                      key={k}
                      type="button"
                      aria-pressed={effectiveBreakdownMetric === k}
                      onClick={() => handleBreakdownMetricChange(k)}
                      className={cn(
                        'cursor-pointer rounded-sm px-2 py-0.5 font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong',
                        effectiveBreakdownMetric === k
                          ? 'bg-card font-semibold text-foreground shadow-xs ring-1 ring-border/70 dark:ring-white/10'
                          : 'text-muted-foreground hover:text-foreground'
                      )}
                    >
                      {t(k === 'tokens' ? 'common.tokens' : 'common.cost')}
                    </button>
                  ))}
                </div>
              )
            ) : (
              <div className="inline-flex shrink-0 rounded-md border border-border bg-muted p-0.5 text-[11px]">
                {(['tokens', 'cost'] as const).map((k) => (
                  <button
                    key={k}
                    type="button"
                    aria-pressed={dimMetric === k}
                    onClick={() => setDimMetric(k)}
                    className={cn(
                      'cursor-pointer rounded-sm px-2 py-0.5 font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong',
                      dimMetric === k
                        ? 'bg-card font-semibold text-foreground shadow-xs ring-1 ring-border/70 dark:ring-white/10'
                        : 'text-muted-foreground hover:text-foreground'
                    )}
                  >
                    {t(k === 'tokens' ? 'common.tokens' : 'common.cost')}
                  </button>
                ))}
              </div>
            )}
          </div>
        </div>

        <SmoothHeight>
          <div className="flex min-h-[26px] flex-wrap items-center gap-x-3.5 gap-y-1.5">
            {mode === 'breakdown' ? (
              <>
                {legendItems.map((item) => {
                  const isHidden = hiddenSeries.has(item.key);
                  return (
                    <button
                      key={item.key}
                      type="button"
                      aria-pressed={!isHidden}
                      onClick={() => toggleSeries(item.key)}
                      className={cn(
                        'inline-flex cursor-pointer items-center gap-1.5 rounded-sm text-[11px] text-muted-foreground transition-opacity hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong',
                        isHidden && 'opacity-40 line-through'
                      )}
                    >
                      {item.isLine ? (
                        <span
                          className="inline-block h-0.5 w-3 shrink-0 rounded-full"
                          style={{ backgroundColor: item.color }}
                        />
                      ) : (
                        <span
                          className="inline-block h-2 w-2 shrink-0 rounded-full"
                          style={{ backgroundColor: item.color }}
                        />
                      )}
                      <span>{item.label}</span>
                    </button>
                  );
                })}
                {effectiveBreakdownMetric === 'tokens' && (
                  <button
                    type="button"
                    aria-pressed={cacheHidden}
                    onClick={toggleCacheSeries}
                    className={cn(
                      'ml-auto inline-flex shrink-0 cursor-pointer items-center gap-1 rounded-md border px-2 py-0.5 text-[11px] font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong',
                      cacheHidden
                        ? 'border-emerald-500/40 bg-emerald-500/10 text-emerald-700 dark:text-emerald-400'
                        : 'border-border bg-transparent text-muted-foreground hover:bg-muted hover:text-foreground'
                    )}
                  >
                    {cacheHidden ? <Eye className="h-3 w-3" /> : <EyeOff className="h-3 w-3" />}
                    <span>{cacheHidden ? t('chart.showCache') : t('chart.hideCache')}</span>
                  </button>
                )}
              </>
            ) : (
              dimLegendItems.map((item) => {
                const isHidden = hiddenDimKeys.has(item.key);
                return (
                  <button
                    key={item.key}
                    type="button"
                    aria-pressed={!isHidden}
                    onClick={() => toggleDimKey(item.key)}
                    className={cn(
                      'inline-flex cursor-pointer items-center gap-1.5 rounded-sm text-[11px] text-muted-foreground transition-opacity hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong',
                      isHidden && 'opacity-40 line-through'
                    )}
                  >
                    <span
                      className="inline-block h-2 w-2 shrink-0 rounded-full"
                      style={{ backgroundColor: item.color }}
                    />
                    <span className="max-w-[160px] truncate">{item.label}</span>
                  </button>
                );
              })
            )}
            {mode === 'family' && hasDimData && (
              <p className="w-full text-[11px] text-muted-foreground">
                {t('chart.trendFamilyScope', { other: t('chart.otherModels') })}
              </p>
            )}
          </div>
        </SmoothHeight>
      </CardHeader>
      <CardContent className="flex flex-1 flex-col">
        {buckets.length === 0 || !hasDimData ? (
          <div className="flex min-h-[280px] flex-1 items-center justify-center text-xs text-muted-foreground">
            {t('chart.trendEmpty')}
          </div>
        ) : !hasDimCost ? (
          <div className="flex min-h-[280px] flex-1 items-center justify-center text-center text-xs text-muted-foreground">
            {t('chart.trendCostUnavailable')}
          </div>
        ) : (
          <div className="min-h-[280px] flex-1">
            <EChartBox
              option={activeOption}
              height="100%"
              className="h-full min-h-[280px]"
              ariaLabel={t('chart.trendTitle')}
            />
          </div>
        )}
      </CardContent>
    </Card>
  );
}
