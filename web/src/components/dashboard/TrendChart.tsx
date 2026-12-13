import * as React from 'react';
import { Eye, EyeOff } from 'lucide-react';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card';
import { EChartBox, escapeHtml, type EChartsOption } from '@/components/charts/EChartBox';
import { getChartTheme, getTooltipBase } from '@/components/charts/chartTheme';
import { useI18n } from '@/contexts/I18nContext';
import { useTheme } from '@/contexts/ThemeContext';
import { alignPeriods, canCompareCosts, formatChange, trendBuckets } from '@/lib/trend';
import { cn, formatPercent, formatTokens, formatUSD } from '@/lib/utils';
import type { AnalyticsPeriod, AnalyticsPrevious, PricingCoverage, TimeRange, TimeseriesPoint } from '@/types/api';

interface TrendChartProps {
  data: TimeseriesPoint[];
  range?: TimeRange;
  period?: AnalyticsPeriod;
  previous?: AnalyticsPrevious;
  coverage?: PricingCoverage;
  sparse?: boolean;
}

type SeriesKey = 'input' | 'output' | 'cacheRead' | 'cacheWrite' | 'cost';

const HIDE_CACHE_STORAGE_KEY = 'tokenpulse_trend_hide_cache';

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

export function TrendChart({ data, period, previous, coverage, range, sparse }: TrendChartProps) {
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
    <StackedTrend buckets={buckets} />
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
  const [metric, setMetric] = React.useState<'total_tokens' | 'cost_usd'>('total_tokens');
  const rows = React.useMemo(() => alignPeriods(
    current,
    previous.available ? trendBuckets(previous.timeseries, previous.period, range) : []
  ), [current, previous, range]);
  const currentColor = theme === 'dark' ? '#2dd4bf' : '#0f766e';
  const previousColor = theme === 'dark' ? '#c4b5fd' : '#7c3aed';
  const option = React.useMemo<EChartsOption>(() => {
    const chartTheme = getChartTheme(theme === 'dark');
    const format = metric === 'cost_usd' ? formatUSD : formatTokens;
    const formatRow = (label: string, value: string) =>
      `<div style="display:flex;justify-content:space-between;gap:12px"><span>${escapeHtml(label)}</span><b>${escapeHtml(value)}</b></div>`;
    return {
      tooltip: {
        ...getTooltipBase(chartTheme),
        trigger: 'axis',
        formatter: (params: unknown) => {
          if (!Array.isArray(params) || !params.length) return '';
          const row = rows[params[0].dataIndex];
          if (!row) return '';
          const lines: string[] = [];
          if (row.current) {
            lines.push(formatRow(t('chart.currentPeriod'), format(row.current.point[metric])), escapeHtml(row.current.tooltipLabel));
          }
          if (row.previous) {
            lines.push(formatRow(t('chart.previousPeriod'), format(row.previous.point[metric])), escapeHtml(row.previous.tooltipLabel));
          }
          if (row.current && row.previous) {
            const change = formatChange(row.current.point[metric], row.previous.point[metric], format);
            if (change) lines.push(formatRow(t('chart.difference'), change));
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
        name: t(metric === 'cost_usd' ? 'chart.axisUSD' : 'chart.axisTokens'),
        nameTextStyle: { color: chartTheme.textColor, fontSize: 11 },
        axisLabel: { color: chartTheme.textColor, fontSize: 11, formatter: format },
        splitLine: { lineStyle: { color: chartTheme.splitLineColor, type: 'dashed' } },
      },
      series: (['current', 'previous'] as const).map((key) => ({
        type: 'line',
        name: t(key === 'current' ? 'chart.currentPeriod' : 'chart.previousPeriod'),
        data: rows.map((row) => row[key]?.point[metric] ?? '-'),
        lineStyle: { type: key === 'current' ? 'solid' : 'dashed', width: 2 },
        itemStyle: { color: key === 'current' ? currentColor : previousColor },
        symbol: 'circle',
        symbolSize: 5,
      })),
    };
  }, [theme, metric, rows, currentColor, previousColor, t]);

  const legend = (label: string, hasData: boolean, color: string, dashed: boolean) => (
    <span className="inline-flex items-center gap-1.5 text-xs text-muted-foreground">
      <span className={cn('w-5 border-t-2', dashed && 'border-dashed')} style={{ borderColor: color }} />
      {hasData ? label : t('chart.noPeriodData', { period: label })}
    </span>
  );
  return (
    <Card>
      <CardHeader className="flex flex-col gap-2 space-y-0 sm:flex-row sm:items-center sm:justify-between">
        <CardTitle>{t('chart.compareTitle')}</CardTitle>
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5">
          {legend(t('chart.currentPeriod'), current.length > 0, currentColor, false)}
          {legend(t('chart.previousPeriod'), previous.available, previousColor, true)}
          {allowCost ? (
            <div className="inline-flex rounded-md border border-border bg-muted p-0.5 text-xs">
              {(['total_tokens', 'cost_usd'] as const).map((key) => (
                <button
                  type="button"
                  key={key}
                  aria-pressed={metric === key}
                  onClick={() => setMetric(key)}
                  className={cn('cursor-pointer rounded-sm px-2 py-1', metric === key
                    ? 'bg-card font-semibold shadow-xs'
                    : 'text-muted-foreground hover:text-foreground')}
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
          <EChartBox option={option} height={250} ariaLabel={t('chart.compareTitle')} />
        ) : (
          <div className="flex h-[250px] items-center justify-center text-xs text-muted-foreground">
            {t('chart.trendEmpty')}
          </div>
        )}
      </CardContent>
    </Card>
  );
}

function StackedTrend({ buckets }: { buckets: TrendBuckets }) {
  const { theme } = useTheme();
  const { t } = useI18n();
  const isDark = theme === 'dark';
  const [hiddenSeries, setHiddenSeries] = React.useState<Set<SeriesKey>>(getInitialHiddenSeries);

  const toggleSeries = React.useCallback((key: SeriesKey) => {
    setHiddenSeries((prev) => {
      const next = new Set(prev);
      if (next.has(key)) {
        next.delete(key);
      } else {
        next.add(key);
      }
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

  const palette = React.useMemo(
    () => ({
      input: isDark ? '#64748b' : '#475569',
      output: isDark ? '#cbd5e1' : '#94a3b8',
      cacheRead: isDark ? '#14b8a6' : '#0d9488',
      cacheWrite: isDark ? '#38bdf8' : '#0284c7',
      cost: isDark ? '#f97316' : '#ea580c',
    }),
    [isDark]
  );

  const legendItems = React.useMemo(
    () => [
      { key: 'input' as const, label: t('chart.series.input'), color: palette.input, isLine: false },
      { key: 'output' as const, label: t('chart.series.output'), color: palette.output, isLine: false },
      {
        key: 'cacheRead' as const,
        label: t('chart.series.cacheRead'),
        color: palette.cacheRead,
        isLine: false,
      },
      {
        key: 'cacheWrite' as const,
        label: t('chart.series.cacheWrite'),
        color: palette.cacheWrite,
        isLine: false,
      },
      { key: 'cost' as const, label: t('chart.series.cost'), color: palette.cost, isLine: true },
    ],
    [palette, t]
  );

  const option = React.useMemo<EChartsOption>(() => {
    const chartTheme = getChartTheme(isDark);
    const { textColor, splitLineColor, axisLineColor, tooltipBorder } = chartTheme;

    const seriesData = buckets.map((bucket) => bucket.point);
    const labels = buckets.map((bucket) => bucket.axisLabel);

    const rowStyle =
      'display:flex;justify-content:space-between;gap:16px;font-family:var(--font-mono),monospace;font-variant-numeric:tabular-nums';

    const allSeries: NonNullable<EChartsOption['series']> = [];
    if (!hiddenSeries.has('input')) {
      allSeries.push({
        name: t('chart.series.input'),
        type: 'bar',
        stack: 'tokens',
        barMaxWidth: 32,
        emphasis: { focus: 'series' },
        data: seriesData.map((d) => d.input_tokens),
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
        data: seriesData.map((d) => d.output_tokens),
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
        data: seriesData.map((d) => d.cache_read_tokens),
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
        data: seriesData.map((d) => d.cache_write_tokens),
        itemStyle: { color: palette.cacheWrite },
      });
    }
    if (!hiddenSeries.has('cost')) {
      allSeries.push({
        name: t('chart.series.cost'),
        type: 'line',
        yAxisIndex: 1,
        smooth: false,
        symbol: 'circle',
        symbolSize: 4,
        emphasis: { focus: 'series' },
        data: seriesData.map((point) => point.cost_unavailable ? '-' : Number(point.cost_usd.toFixed(4))),
        lineStyle: { color: palette.cost, width: 1.75 },
        itemStyle: { color: palette.cost },
      });
    }

    return {
      tooltip: {
        ...getTooltipBase(chartTheme),
        trigger: 'axis',
        axisPointer: { type: 'shadow' },
        formatter: (params: unknown) => {
          const items = Array.isArray(params) ? params : [];
          if (!items.length) return '';
          const idx = (items[0] as { dataIndex: number }).dataIndex;
          const pt = seriesData[idx];
          const display = buckets[idx];
          if (!pt || !display) return '';
          const cacheDenom = pt.input_tokens + pt.cache_read_tokens + pt.cache_write_tokens;
          const hasCache = pt.cache_read_tokens > 0 || pt.cache_write_tokens > 0;
          const lines = [
            `<div style="font-weight:600;margin-bottom:4px;font-family:var(--font-mono),monospace">${escapeHtml(display.tooltipLabel)}</div>`,
            `<div style="${rowStyle}"><span>${escapeHtml(t('chart.series.input'))}</span><b>${escapeHtml(formatTokens(pt.input_tokens))}</b></div>`,
            `<div style="${rowStyle}"><span>${escapeHtml(t('chart.series.output'))}</span><b>${escapeHtml(formatTokens(pt.output_tokens))}</b></div>`,
            `<div style="${rowStyle}"><span>${escapeHtml(t('chart.series.cacheRead'))}</span><b>${escapeHtml(formatTokens(pt.cache_read_tokens))}</b></div>`,
            `<div style="${rowStyle}"><span>${escapeHtml(t('chart.series.cacheWrite'))}</span><b>${escapeHtml(formatTokens(pt.cache_write_tokens))}</b></div>`,
          ];
          if (cacheDenom > 0 && hasCache) {
            lines.push(
              `<div style="${rowStyle}"><span>${escapeHtml(t('chart.cacheHitRate'))}</span><b>${escapeHtml(formatPercent(pt.cache_read_tokens / cacheDenom))}</b></div>`
            );
          }
          lines.push(
            `<div style="${rowStyle};margin-top:4px;border-top:1px solid ${tooltipBorder};padding-top:4px"><span>${escapeHtml(t('common.cost'))}</span><b>${pt.cost_unavailable ? '—' : escapeHtml(formatUSD(pt.cost_usd))}</b></div>`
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
      yAxis: [
        {
          type: 'value',
          name: t('chart.axisTokens'),
          nameTextStyle: { color: textColor, fontSize: 11 },
          splitLine: { lineStyle: { color: splitLineColor, type: 'dashed' } },
          axisLabel: {
            color: textColor,
            fontSize: 11,
            formatter: (v: number) => formatTokens(v),
          },
        },
        {
          type: 'value',
          name: t('chart.axisUSD'),
          nameTextStyle: { color: palette.cost, fontSize: 11 },
          splitLine: { show: false },
          axisLabel: {
            color: palette.cost,
            fontSize: 11,
            formatter: (v: number) => `$${v.toFixed(2)}`,
          },
        },
      ],
      series: allSeries,
    };
  }, [buckets, isDark, palette, hiddenSeries, t]);

  return (
    <Card>
      <CardHeader className="flex flex-col gap-2 space-y-0 sm:flex-row sm:items-center sm:justify-between">
        <CardTitle>{t('chart.trendTitle')}</CardTitle>
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5">
          {legendItems.map((item) => {
            const isHidden = hiddenSeries.has(item.key);
            return (
              <button
                key={item.key}
                type="button"
                aria-pressed={!isHidden}
                onClick={() => toggleSeries(item.key)}
                className={cn(
                  'inline-flex cursor-pointer items-center gap-1.5 text-[11px] text-muted-foreground transition-opacity hover:text-foreground',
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

          <button
            type="button"
            aria-pressed={cacheHidden}
            onClick={toggleCacheSeries}
            className={cn(
              'inline-flex cursor-pointer items-center gap-1 rounded border px-2 py-0.5 text-[11px] font-medium transition-colors',
              cacheHidden
                ? 'border-emerald-500/40 bg-emerald-500/10 text-emerald-600 dark:text-emerald-400'
                : 'border-border bg-transparent text-muted-foreground hover:bg-muted hover:text-foreground'
            )}
          >
            {cacheHidden ? <Eye className="h-3 w-3" /> : <EyeOff className="h-3 w-3" />}
            <span>{cacheHidden ? t('chart.showCache') : t('chart.hideCache')}</span>
          </button>
        </div>
      </CardHeader>
      <CardContent>
        {buckets.length === 0 ? (
          <div className="flex h-[250px] items-center justify-center text-xs text-muted-foreground">
            {t('chart.trendEmpty')}
          </div>
        ) : (
          <EChartBox option={option} height={250} ariaLabel={t('chart.trendTitle')} />
        )}
      </CardContent>
    </Card>
  );
}
