import * as React from 'react';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { EChartBox, escapeHtml, type EChartsOption } from '@/components/charts/EChartBox';
import { useI18n } from '@/contexts/I18nContext';
import { useTheme } from '@/contexts/ThemeContext';
import { cn, formatTokens, formatUSD } from '@/lib/utils';
import type { BreakdownItem } from '@/types/api';

interface BreakdownChartsProps {
  byTool: BreakdownItem[];
  byModel: BreakdownItem[];
  onSelectTool?: (tool: string) => void;
  onSelectModel?: (model: string) => void;
}

type BreakdownMetric = 'tokens' | 'cost';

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

function MetricToggle({
  metric,
  onChange,
  tokensLabel,
  costLabel,
}: {
  metric: BreakdownMetric;
  onChange: (next: BreakdownMetric) => void;
  tokensLabel: string;
  costLabel: string;
}) {
  return (
    <div className="inline-flex shrink-0 rounded-md border border-border bg-muted/40 p-0.5 text-xs">
      <button
        type="button"
        onClick={() => onChange('tokens')}
        className={cn(
          'rounded-sm px-2 py-0.5 font-medium transition-colors',
          metric === 'tokens'
            ? 'bg-background text-foreground shadow-sm'
            : 'text-muted-foreground hover:text-foreground'
        )}
      >
        {tokensLabel}
      </button>
      <button
        type="button"
        onClick={() => onChange('cost')}
        className={cn(
          'rounded-sm px-2 py-0.5 font-medium transition-colors',
          metric === 'cost'
            ? 'bg-background text-foreground shadow-sm'
            : 'text-muted-foreground hover:text-foreground'
        )}
      >
        {costLabel}
      </button>
    </div>
  );
}

export function BreakdownCharts({
  byTool,
  byModel,
  onSelectTool,
  onSelectModel,
}: BreakdownChartsProps) {
  const { theme } = useTheme();
  const { t } = useI18n();
  const isDark = theme === 'dark';
  const [metric, setMetric] = React.useState<BreakdownMetric>('tokens');

  const topModels = React.useMemo(
    () =>
      [...byModel]
        .sort((a, b) =>
          metric === 'tokens' ? b.total_tokens - a.total_tokens : b.cost_usd - a.cost_usd
        )
        .slice(0, 8)
        .reverse(),
    [byModel, metric]
  );

  const toolOption = React.useMemo<EChartsOption>(() => {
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
          const tokensText = row ? formatTokens(row.total_tokens) : formatTokens(item.value);
          const costText = row ? formatUSD(row.cost_usd) : formatUSD(item.value);
          return [
            `<b>${escapeHtml(item.name)}</b>`,
            `${t('common.tokens')}: ${tokensText}${metric === 'tokens' ? ` (${item.percent}%)` : ''}`,
            `${t('common.cost')}: ${costText}${metric === 'cost' ? ` (${item.percent}%)` : ''}`,
          ].join('<br/>');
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
          data: byTool.map((item) => ({
            name: item.label || item.key,
            value: metric === 'tokens' ? item.total_tokens : item.cost_usd,
          })),
        },
      ],
    };
  }, [byTool, isDark, metric, t]);

  const modelOption = React.useMemo<EChartsOption>(() => {
    const textColor = isDark ? '#94a3b8' : '#64748b';
    const gridLine = isDark ? '#1e2430' : '#e2e8f0';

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
            `<b>${escapeHtml(row.label || row.key)}</b>`,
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
          formatter: (v: number) => (metric === 'tokens' ? formatTokens(v) : formatUSD(v)),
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
            value: metric === 'tokens' ? m.total_tokens : m.cost_usd,
            itemStyle: { color: PALETTE[idx % PALETTE.length], borderRadius: [0, 4, 4, 0] },
          })),
          barMaxWidth: 18,
        },
      ],
    };
  }, [topModels, isDark, metric, t]);

  const handleToolClick = React.useCallback(
    (params: unknown) => {
      if (!onSelectTool) return;
      const idx = (params as { dataIndex?: number })?.dataIndex;
      if (typeof idx !== 'number') return;
      const row = byTool[idx];
      if (row) onSelectTool(row.key);
    },
    [byTool, onSelectTool]
  );

  const handleModelClick = React.useCallback(
    (params: unknown) => {
      if (!onSelectModel) return;
      const idx = (params as { dataIndex?: number })?.dataIndex;
      if (typeof idx !== 'number') return;
      const row = topModels[idx];
      if (row) onSelectModel(row.key);
    },
    [topModels, onSelectModel]
  );

  return (
    <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
      <Card>
        <CardHeader className="flex flex-row items-start justify-between gap-2 space-y-0">
          <div>
            <CardTitle>{t('chart.toolTitle')}</CardTitle>
            <CardDescription>{t('chart.toolDesc')}</CardDescription>
          </div>
          <MetricToggle
            metric={metric}
            onChange={setMetric}
            tokensLabel={t('common.tokens')}
            costLabel={t('common.cost')}
          />
        </CardHeader>
        <CardContent>
          {byTool.length === 0 ? (
            <div className="flex h-[260px] items-center justify-center text-xs text-muted-foreground">
              {t('chart.toolEmpty')}
            </div>
          ) : (
            <EChartBox
              option={toolOption}
              height={260}
              onClick={onSelectTool ? handleToolClick : undefined}
            />
          )}
        </CardContent>
      </Card>

      <Card>
        <CardHeader className="flex flex-row items-start justify-between gap-2 space-y-0">
          <div>
            <CardTitle>{t('chart.modelTitle')}</CardTitle>
            <CardDescription>{t('chart.modelDesc')}</CardDescription>
          </div>
          <MetricToggle
            metric={metric}
            onChange={setMetric}
            tokensLabel={t('common.tokens')}
            costLabel={t('common.cost')}
          />
        </CardHeader>
        <CardContent>
          {byModel.length === 0 ? (
            <div className="flex h-[260px] items-center justify-center text-xs text-muted-foreground">
              {t('chart.modelEmpty')}
            </div>
          ) : (
            <EChartBox
              option={modelOption}
              height={260}
              onClick={onSelectModel ? handleModelClick : undefined}
            />
          )}
        </CardContent>
      </Card>
    </div>
  );
}
