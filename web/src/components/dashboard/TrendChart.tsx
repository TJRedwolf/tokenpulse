import * as React from 'react';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { EChartBox, escapeHtml, type EChartsOption } from '@/components/charts/EChartBox';
import { useI18n } from '@/contexts/I18nContext';
import { useTheme } from '@/contexts/ThemeContext';
import { formatTokens, formatUSD } from '@/lib/utils';
import type { TimeRange, TimeseriesPoint } from '@/types/api';

interface TrendChartProps {
  data: TimeseriesPoint[];
  range?: TimeRange;
}

const HOUR_MS = 3_600_000;
const DAY_MS = 86_400_000;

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
    const filled: TimeseriesPoint[] = [];
    for (let ms = startMs; ms <= endMs; ms += HOUR_MS) {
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
    const filled: TimeseriesPoint[] = [];
    for (let ms = startMs; ms <= endMs; ms += DAY_MS) {
      const key = new Date(ms).toISOString().slice(0, 10);
      filled.push(pointMap.get(key) ?? emptyPoint(key));
    }
    return filled;
  }

  return data;
}

function formatBucketDisplay(ts: string): { axisLabel: string; tooltipLabel: string } {
  if (ts.length > 10) {
    const d = new Date(ts);
    if (!Number.isNaN(d.getTime())) {
      const y = d.getFullYear();
      const m = String(d.getMonth() + 1).padStart(2, '0');
      const day = String(d.getDate()).padStart(2, '0');
      const hh = String(d.getHours()).padStart(2, '0');
      const mm = String(d.getMinutes()).padStart(2, '0');
      return {
        axisLabel: `${m}-${day} ${hh}:${mm}`,
        tooltipLabel: `${y}-${m}-${day} ${hh}:${mm}`,
      };
    }
  }
  return { axisLabel: ts, tooltipLabel: ts };
}

export function TrendChart({ data, range }: TrendChartProps) {
  const { theme } = useTheme();
  const { t } = useI18n();
  const isDark = theme === 'dark';

  const seriesData = React.useMemo(() => fillMissingBuckets(data, range), [data, range]);

  const option = React.useMemo<EChartsOption>(() => {
    const textColor = isDark ? '#94a3b8' : '#64748b';
    const gridLine = isDark ? '#1e2430' : '#e2e8f0';
    const tooltipBg = isDark ? '#11141b' : '#ffffff';

    const displays = seriesData.map((p) => formatBucketDisplay(p.timestamp));
    const labels = displays.map((d) => d.axisLabel);

    return {
      tooltip: {
        trigger: 'axis',
        backgroundColor: tooltipBg,
        borderColor: gridLine,
        textStyle: { color: isDark ? '#f1f5f9' : '#0f172a', fontSize: 12 },
        axisPointer: { type: 'shadow' },
        formatter: (params: unknown) => {
          const items = Array.isArray(params) ? params : [];
          if (!items.length) return '';
          const idx = (items[0] as { dataIndex: number }).dataIndex;
          const pt = seriesData[idx];
          const display = displays[idx];
          if (!pt || !display) return '';
          return [
            `<div style="font-weight:600;margin-bottom:4px">${escapeHtml(display.tooltipLabel)}</div>`,
            `<div>${t('chart.series.input')}: <b>${formatTokens(pt.input_tokens)}</b></div>`,
            `<div>${t('chart.series.output')}: <b>${formatTokens(pt.output_tokens)}</b></div>`,
            `<div>${t('chart.series.cacheRead')}: <b>${formatTokens(pt.cache_read_tokens)}</b></div>`,
            `<div>${t('chart.series.cacheWrite')}: <b>${formatTokens(pt.cache_write_tokens)}</b></div>`,
            `<div style="margin-top:4px;border-top:1px solid ${gridLine};padding-top:4px">${t('common.cost')}: <b>${formatUSD(pt.cost_usd)}</b></div>`,
          ].join('');
        },
      },
      legend: {
        top: 0,
        right: 0,
        textStyle: { color: textColor, fontSize: 11 },
        itemWidth: 10,
        itemHeight: 10,
      },
      grid: { left: 48, right: 54, top: 34, bottom: 26 },
      xAxis: {
        type: 'category',
        data: labels,
        axisLine: { lineStyle: { color: gridLine } },
        axisLabel: { color: textColor, fontSize: 11 },
      },
      yAxis: [
        {
          type: 'value',
          name: t('chart.axisTokens'),
          nameTextStyle: { color: textColor, fontSize: 11 },
          splitLine: { lineStyle: { color: gridLine } },
          axisLabel: {
            color: textColor,
            fontSize: 11,
            formatter: (v: number) => formatTokens(v),
          },
        },
        {
          type: 'value',
          name: t('chart.axisUSD'),
          nameTextStyle: { color: textColor, fontSize: 11 },
          splitLine: { show: false },
          axisLabel: {
            color: textColor,
            fontSize: 11,
            formatter: (v: number) => `$${v.toFixed(2)}`,
          },
        },
      ],
      series: [
        {
          name: t('chart.series.input'),
          type: 'bar',
          stack: 'tokens',
          data: seriesData.map((d) => d.input_tokens),
          itemStyle: { color: '#3b82f6' },
        },
        {
          name: t('chart.series.output'),
          type: 'bar',
          stack: 'tokens',
          data: seriesData.map((d) => d.output_tokens),
          itemStyle: { color: '#8b5cf6' },
        },
        {
          name: t('chart.series.cacheRead'),
          type: 'bar',
          stack: 'tokens',
          data: seriesData.map((d) => d.cache_read_tokens),
          itemStyle: { color: '#10b981' },
        },
        {
          name: t('chart.series.cacheWrite'),
          type: 'bar',
          stack: 'tokens',
          data: seriesData.map((d) => d.cache_write_tokens),
          itemStyle: { color: '#f59e0b' },
        },
        {
          name: t('chart.series.cost'),
          type: 'line',
          yAxisIndex: 1,
          smooth: true,
          symbol: 'circle',
          symbolSize: 5,
          data: seriesData.map((d) => Number(d.cost_usd.toFixed(4))),
          lineStyle: { color: '#f43f5e', width: 2 },
          itemStyle: { color: '#f43f5e' },
        },
      ],
    };
  }, [seriesData, isDark, t]);

  return (
    <Card>
      <CardHeader className="flex flex-row items-center justify-between space-y-0">
        <div>
          <CardTitle>{t('chart.trendTitle')}</CardTitle>
          <CardDescription>{t('chart.trendDesc')}</CardDescription>
        </div>
      </CardHeader>
      <CardContent>
        {data.length === 0 ? (
          <div className="flex h-[280px] items-center justify-center text-xs text-muted-foreground">
            {t('chart.trendEmpty')}
          </div>
        ) : (
          <EChartBox option={option} height={280} />
        )}
      </CardContent>
    </Card>
  );
}
