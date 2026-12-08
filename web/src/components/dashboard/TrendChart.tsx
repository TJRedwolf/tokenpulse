import * as React from 'react';
import type * as echarts from 'echarts';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { EChartBox } from '@/components/charts/EChartBox';
import { useTheme } from '@/contexts/ThemeContext';
import { formatTokens, formatUSD } from '@/lib/utils';
import type { TimeseriesPoint } from '@/types/api';

interface TrendChartProps {
  data: TimeseriesPoint[];
}

export function TrendChart({ data }: TrendChartProps) {
  const { theme } = useTheme();
  const isDark = theme === 'dark';

  const option = React.useMemo<echarts.EChartsOption>(() => {
    const textColor = isDark ? '#94a3b8' : '#64748b';
    const gridLine = isDark ? '#1e2430' : '#e2e8f0';
    const tooltipBg = isDark ? '#11141b' : '#ffffff';

    const labels = data.map((p) => {
      if (p.timestamp.length > 10) {
        return p.timestamp.slice(5, 16).replace('T', ' ');
      }
      return p.timestamp;
    });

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
          const pt = data[idx];
          if (!pt) return '';
          return [
            `<div style="font-weight:600;margin-bottom:4px">${pt.timestamp}</div>`,
            `<div>Input: <b>${formatTokens(pt.input_tokens)}</b></div>`,
            `<div>Output: <b>${formatTokens(pt.output_tokens)}</b></div>`,
            `<div>Cache Read: <b>${formatTokens(pt.cache_read_tokens)}</b></div>`,
            `<div>Cache Write: <b>${formatTokens(pt.cache_write_tokens)}</b></div>`,
            `<div style="margin-top:4px;border-top:1px solid ${gridLine};padding-top:4px">Cost: <b>${formatUSD(pt.cost_usd)}</b></div>`,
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
          name: 'Tokens',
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
          name: 'USD',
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
          name: 'Input',
          type: 'bar',
          stack: 'tokens',
          data: data.map((d) => d.input_tokens),
          itemStyle: { color: '#3b82f6' },
        },
        {
          name: 'Output',
          type: 'bar',
          stack: 'tokens',
          data: data.map((d) => d.output_tokens),
          itemStyle: { color: '#8b5cf6' },
        },
        {
          name: 'Cache Read',
          type: 'bar',
          stack: 'tokens',
          data: data.map((d) => d.cache_read_tokens),
          itemStyle: { color: '#10b981' },
        },
        {
          name: 'Cache Write',
          type: 'bar',
          stack: 'tokens',
          data: data.map((d) => d.cache_write_tokens),
          itemStyle: { color: '#f59e0b' },
        },
        {
          name: 'Cost (USD)',
          type: 'line',
          yAxisIndex: 1,
          smooth: true,
          symbol: 'circle',
          symbolSize: 5,
          data: data.map((d) => Number(d.cost_usd.toFixed(4))),
          lineStyle: { color: '#f43f5e', width: 2 },
          itemStyle: { color: '#f43f5e' },
        },
      ],
    };
  }, [data, isDark]);

  return (
    <Card>
      <CardHeader className="flex flex-row items-center justify-between space-y-0">
        <div>
          <CardTitle>Token & Cost Trend</CardTitle>
          <CardDescription>Token volume breakdown and API equivalent cost over time</CardDescription>
        </div>
      </CardHeader>
      <CardContent>
        {data.length === 0 ? (
          <div className="flex h-[280px] items-center justify-center text-xs text-muted-foreground">
            No timeseries data for the selected filters.
          </div>
        ) : (
          <EChartBox option={option} height={280} />
        )}
      </CardContent>
    </Card>
  );
}
