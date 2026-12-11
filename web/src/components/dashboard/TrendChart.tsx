import * as React from 'react';
import { Eye, EyeOff } from 'lucide-react';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card';
import { EChartBox, escapeHtml, type EChartsOption } from '@/components/charts/EChartBox';
import { getChartTheme, getTooltipBase } from '@/components/charts/chartTheme';
import { useI18n } from '@/contexts/I18nContext';
import { useTheme } from '@/contexts/ThemeContext';
import { cn, formatPercent, formatTokens, formatUSD } from '@/lib/utils';
import type { TimeRange, TimeseriesPoint } from '@/types/api';

interface TrendChartProps {
  data: TimeseriesPoint[];
  range?: TimeRange;
}

type SeriesKey = 'input' | 'output' | 'cacheRead' | 'cacheWrite' | 'cost';

const HOUR_MS = 3_600_000;
const DAY_MS = 86_400_000;
const MAX_BUCKETS = 500;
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

function emptyPoint(timestamp: string): TimeseriesPoint {
  return {
    timestamp,
    input_tokens: 0,
    output_tokens: 0,
    cache_read_tokens: 0,
    cache_write_tokens: 0,
    total_tokens: 0,
    cost_usd: 0,
  };
}

function fillMissingBuckets(data: TimeseriesPoint[], range?: TimeRange): TimeseriesPoint[] {
  if (data.length === 0) return data;

  const now = new Date();

  if (range === '24h') {
    const pointMap = new Map<string, TimeseriesPoint>();
    const parsedMs: number[] = [];
    for (const pt of data) {
      const parsed = new Date(pt.timestamp);
      if (!Number.isNaN(parsed.getTime())) {
        const hourMs = Date.UTC(
          parsed.getUTCFullYear(),
          parsed.getUTCMonth(),
          parsed.getUTCDate(),
          parsed.getUTCHours()
        );
        const key = `${new Date(hourMs).toISOString().slice(0, 13)}:00Z`;
        pointMap.set(key, pt);
        parsedMs.push(hourMs);
      } else {
        pointMap.set(pt.timestamp, pt);
      }
    }
    const currentHourMs = Date.UTC(
      now.getUTCFullYear(),
      now.getUTCMonth(),
      now.getUTCDate(),
      now.getUTCHours()
    );
    const startMs = Math.min(currentHourMs - 23 * HOUR_MS, ...parsedMs);
    const endMs = Math.max(currentHourMs, ...parsedMs);
    if ((endMs - startMs) / HOUR_MS >= MAX_BUCKETS) {
      return data;
    }
    const filled: TimeseriesPoint[] = [];
    for (let ms = startMs; ms <= endMs && filled.length < MAX_BUCKETS; ms += HOUR_MS) {
      const key = `${new Date(ms).toISOString().slice(0, 13)}:00Z`;
      filled.push(pointMap.get(key) ?? emptyPoint(key));
    }
    return filled;
  }

  if (range === '7d' || range === '30d' || range === '90d') {
    const days = range === '7d' ? 7 : range === '30d' ? 30 : 90;
    const pointMap = new Map<string, TimeseriesPoint>();
    const parsedMs: number[] = [];
    for (const pt of data) {
      const dayKey = pt.timestamp.slice(0, 10);
      pointMap.set(dayKey, pt);
      const ms = Date.parse(`${dayKey}T00:00:00Z`);
      if (!Number.isNaN(ms)) {
        parsedMs.push(ms);
      }
    }
    const currentDayMs = Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), now.getUTCDate());
    const startMs = Math.min(currentDayMs - (days - 1) * DAY_MS, ...parsedMs);
    const endMs = Math.max(currentDayMs, ...parsedMs);
    if ((endMs - startMs) / DAY_MS >= MAX_BUCKETS) {
      return data;
    }
    const filled: TimeseriesPoint[] = [];
    for (let ms = startMs; ms <= endMs && filled.length < MAX_BUCKETS; ms += DAY_MS) {
      const key = new Date(ms).toISOString().slice(0, 10);
      filled.push(pointMap.get(key) ?? emptyPoint(key));
    }
    return filled;
  }

  return data;
}

function formatBucketDisplay(
  ts: string,
  range?: TimeRange,
  prevYear?: string
): { axisLabel: string; tooltipLabel: string; year: string } {
  if (ts.length > 10) {
    const d = new Date(ts);
    if (!Number.isNaN(d.getTime())) {
      const y = String(d.getFullYear());
      const m = String(d.getMonth() + 1).padStart(2, '0');
      const day = String(d.getDate()).padStart(2, '0');
      const hh = String(d.getHours()).padStart(2, '0');
      const mm = String(d.getMinutes()).padStart(2, '0');
      return {
        axisLabel: `${m}-${day} ${hh}:${mm}`,
        tooltipLabel: `${y}-${m}-${day} ${hh}:${mm}`,
        year: y,
      };
    }
  }
  const dayMatch = /^(\d{4})-(\d{2}-\d{2})$/.exec(ts);
  if (dayMatch) {
    const [, year, mmdd] = dayMatch;
    const omitYear = range === '24h' || range === '7d' || range === '30d' || range === '90d';
    const isYearTransition = prevYear !== undefined && prevYear !== year;
    return {
      axisLabel: omitYear && !isYearTransition ? mmdd : ts,
      tooltipLabel: ts,
      year,
    };
  }
  return { axisLabel: ts, tooltipLabel: ts, year: ts.slice(0, 4) };
}

export function TrendChart({ data, range }: TrendChartProps) {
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

  const seriesData = React.useMemo(() => fillMissingBuckets(data, range), [data, range]);

  const option = React.useMemo<EChartsOption>(() => {
    const chartTheme = getChartTheme(isDark);
    const { textColor, splitLineColor, axisLineColor, tooltipBorder } = chartTheme;

    let prevYear: string | undefined;
    const displays = seriesData.map((p) => {
      const display = formatBucketDisplay(p.timestamp, range, prevYear);
      prevYear = display.year;
      return display;
    });
    const labels = displays.map((d) => d.axisLabel);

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
        data: seriesData.map((d) => Number(d.cost_usd.toFixed(4))),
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
          const display = displays[idx];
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
            `<div style="${rowStyle};margin-top:4px;border-top:1px solid ${tooltipBorder};padding-top:4px"><span>${escapeHtml(t('common.cost'))}</span><b>${escapeHtml(formatUSD(pt.cost_usd))}</b></div>`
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
  }, [seriesData, range, isDark, palette, hiddenSeries, t]);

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
        {data.length === 0 ? (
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
