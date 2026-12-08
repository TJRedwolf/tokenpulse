import * as React from 'react';
import type * as echarts from 'echarts';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { EChartBox } from '@/components/charts/EChartBox';
import { useI18n } from '@/contexts/I18nContext';
import { useTheme } from '@/contexts/ThemeContext';
import { formatTokens, formatUSD } from '@/lib/utils';
import type { BreakdownItem } from '@/types/api';

interface BreakdownChartsProps {
  byTool: BreakdownItem[];
  byModel: BreakdownItem[];
}

const PALETTE = [
  '#3b82f6',
  '#10b981',
  '#8b5cf6',
  '#f59e0b',
  '#f43f5e',
  '#06b6d4',
  '#ec4899',
  '#6366f1',
];

export function BreakdownCharts({ byTool, byModel }: BreakdownChartsProps) {
  const { theme } = useTheme();
  const { t } = useI18n();
  const isDark = theme === 'dark';

  const toolOption = React.useMemo<echarts.EChartsOption>(() => {
    const textColor = isDark ? '#94a3b8' : '#64748b';
    const borderColor = isDark ? '#11141b' : '#ffffff';
    const gridLine = isDark ? '#1e2430' : '#e2e8f0';

    return {
      tooltip: {
        trigger: 'item',
        backgroundColor: isDark ? '#11141b' : '#ffffff',
        borderColor: gridLine,
        textStyle: { color: isDark ? '#f1f5f9' : '#0f172a', fontSize: 12 },
        formatter: (p: unknown) => {
          const item = p as { name: string; value: number; percent: number; dataIndex: number };
          const row = byTool[item.dataIndex];
          return [
            `<b>${item.name}</b>`,
            `${t('common.tokens')}: ${formatTokens(item.value)} (${item.percent}%)`,
            row ? `${t('common.cost')}: ${formatUSD(row.cost_usd)}` : '',
          ]
            .filter(Boolean)
            .join('<br/>');
        },
      },
      legend: {
        bottom: 0,
        textStyle: { color: textColor, fontSize: 11 },
        itemWidth: 10,
        itemHeight: 10,
      },
      color: PALETTE,
      series: [
        {
          name: 'Tool',
          type: 'pie',
          radius: ['48%', '74%'],
          center: ['50%', '44%'],
          avoidLabelOverlap: true,
          itemStyle: { borderRadius: 4, borderColor, borderWidth: 2 },
          label: { show: false },
          data: byTool.map((t) => ({
            name: t.label || t.key,
            value: t.total_tokens,
          })),
        },
      ],
    };
  }, [byTool, isDark, t]);

  const modelOption = React.useMemo<echarts.EChartsOption>(() => {
    const textColor = isDark ? '#94a3b8' : '#64748b';
    const gridLine = isDark ? '#1e2430' : '#e2e8f0';
    const topModels = [...byModel]
      .sort((a, b) => b.total_tokens - a.total_tokens)
      .slice(0, 8)
      .reverse();

    return {
      tooltip: {
        trigger: 'axis',
        axisPointer: { type: 'shadow' },
        backgroundColor: isDark ? '#11141b' : '#ffffff',
        borderColor: gridLine,
        textStyle: { color: isDark ? '#f1f5f9' : '#0f172a', fontSize: 12 },
        formatter: (params: unknown) => {
          const arr = Array.isArray(params) ? params : [];
          if (!arr.length) return '';
          const idx = (arr[0] as { dataIndex: number }).dataIndex;
          const row = topModels[idx];
          if (!row) return '';
          return [
            `<b>${row.label || row.key}</b>`,
            `${t('common.tokens')}: ${formatTokens(row.total_tokens)}`,
            `${t('common.cost')}: ${formatUSD(row.cost_usd)}`,
          ].join('<br/>');
        },
      },
      grid: { left: 130, right: 24, top: 10, bottom: 24 },
      xAxis: {
        type: 'value',
        splitLine: { lineStyle: { color: gridLine } },
        axisLabel: {
          color: textColor,
          fontSize: 11,
          formatter: (v: number) => formatTokens(v),
        },
      },
      yAxis: {
        type: 'category',
        data: topModels.map((m) => m.label || m.key),
        axisLine: { lineStyle: { color: gridLine } },
        axisLabel: {
          color: textColor,
          fontSize: 11,
          width: 118,
          overflow: 'truncate',
        },
      },
      series: [
        {
          type: 'bar',
          data: topModels.map((m, idx) => ({
            value: m.total_tokens,
            itemStyle: { color: PALETTE[idx % PALETTE.length], borderRadius: [0, 4, 4, 0] },
          })),
          barMaxWidth: 18,
        },
      ],
    };
  }, [byModel, isDark, t]);

  return (
    <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
      <Card>
        <CardHeader>
          <CardTitle>{t('chart.toolTitle')}</CardTitle>
          <CardDescription>{t('chart.toolDesc')}</CardDescription>
        </CardHeader>
        <CardContent>
          {byTool.length === 0 ? (
            <div className="flex h-[260px] items-center justify-center text-xs text-muted-foreground">
              {t('chart.toolEmpty')}
            </div>
          ) : (
            <EChartBox option={toolOption} height={260} />
          )}
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle>{t('chart.modelTitle')}</CardTitle>
          <CardDescription>{t('chart.modelDesc')}</CardDescription>
        </CardHeader>
        <CardContent>
          {byModel.length === 0 ? (
            <div className="flex h-[260px] items-center justify-center text-xs text-muted-foreground">
              {t('chart.modelEmpty')}
            </div>
          ) : (
            <EChartBox option={modelOption} height={260} />
          )}
        </CardContent>
      </Card>
    </div>
  );
}
