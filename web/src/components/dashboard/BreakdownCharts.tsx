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

const TOOL_PALETTE = [
  '#10b981',
  '#a1a1aa',
  '#71717a',
  '#52525b',
  '#3f3f46',
  '#d4d4d8',
  '#059669',
  '#27272a',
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
  const { locale, t } = useI18n();
  const isDark = theme === 'dark';
  const [metric, setMetric] = React.useState<BreakdownMetric>('tokens');

  const totalToolValue = React.useMemo(
    () =>
      byTool.reduce(
        (sum, item) => sum + (metric === 'tokens' ? item.total_tokens : item.cost_usd),
        0
      ),
    [byTool, metric]
  );

  const topModels = React.useMemo(
    () =>
      [...byModel]
        .sort((a, b) =>
          metric === 'tokens' ? b.total_tokens - a.total_tokens : b.cost_usd - a.cost_usd
        )
        .slice(0, 8),
    [byModel, metric]
  );

  const totalModelValue = React.useMemo(
    () =>
      byModel.reduce(
        (sum, item) => sum + (metric === 'tokens' ? item.total_tokens : item.cost_usd),
        0
      ),
    [byModel, metric]
  );

  const maxModelValue = React.useMemo(
    () =>
      topModels.reduce((max, item) => {
        const val = metric === 'tokens' ? item.total_tokens : item.cost_usd;
        return val > max ? val : max;
      }, 0),
    [topModels, metric]
  );

  const toolOption = React.useMemo<EChartsOption>(() => {
    const borderColor = isDark ? '#111113' : '#fafafa';
    const tooltipBorder = isDark ? 'rgba(255,255,255,0.12)' : 'rgba(0,0,0,0.12)';
    const tooltipBg = isDark ? '#111113' : '#ffffff';

    return {
      tooltip: {
        trigger: 'item',
        backgroundColor: tooltipBg,
        borderColor: tooltipBorder,
        textStyle: { color: isDark ? '#fafafa' : '#09090b', fontSize: 12 },
        formatter: (p: unknown) => {
          const item = p as { name: string; value: number; percent: number; dataIndex: number };
          const row = byTool[item.dataIndex];
          const tokensText = row ? formatTokens(row.total_tokens) : formatTokens(item.value);
          const costText = row ? formatUSD(row.cost_usd) : formatUSD(item.value);
          return [
            `<b>${escapeHtml(item.name)}</b>`,
            `${escapeHtml(t('common.tokens'))}: ${escapeHtml(tokensText)}${metric === 'tokens' ? ` (${item.percent}%)` : ''}`,
            `${escapeHtml(t('common.cost'))}: ${escapeHtml(costText)}${metric === 'cost' ? ` (${item.percent}%)` : ''}`,
          ].join('<br/>');
        },
      },
      legend: { show: false },
      color: TOOL_PALETTE,
      series: [
        {
          name: 'Tool',
          type: 'pie',
          radius: ['70%', '84%'],
          center: ['50%', '50%'],
          avoidLabelOverlap: true,
          itemStyle: { borderRadius: 2, borderColor, borderWidth: 2 },
          label: { show: false },
          data: byTool.map((item) => ({
            name: item.label || item.key,
            value: metric === 'tokens' ? item.total_tokens : item.cost_usd,
          })),
        },
      ],
    };
  }, [byTool, isDark, metric, t]);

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

  const formattedToolTotal =
    metric === 'tokens' ? formatTokens(totalToolValue) : formatUSD(totalToolValue);

  return (
    <div className="grid grid-cols-1 gap-4 lg:grid-cols-12">
      <Card className="lg:col-span-5">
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
            <div className="flex h-[240px] items-center justify-center text-xs text-muted-foreground">
              {t('chart.toolEmpty')}
            </div>
          ) : (
            <div className="flex flex-col items-center gap-4 sm:flex-row sm:items-center">
              <div className="relative h-[190px] w-[190px] shrink-0 sm:h-[210px] sm:w-[210px]">
                <EChartBox
                  option={toolOption}
                  height="100%"
                  onClick={onSelectTool ? handleToolClick : undefined}
                />
                <div className="pointer-events-none absolute inset-0 flex flex-col items-center justify-center px-4 text-center">
                  <span className="font-mono text-base font-semibold tabular-nums tracking-tight text-foreground sm:text-lg">
                    {formattedToolTotal}
                  </span>
                  <span className="text-[11px] text-muted-foreground">
                    {locale === 'zh' ? '总计' : 'Total'}
                  </span>
                </div>
              </div>
              <div className="w-full min-w-0 flex-1 space-y-1">
                {byTool.map((item, idx) => {
                  const val = metric === 'tokens' ? item.total_tokens : item.cost_usd;
                  const pct = totalToolValue > 0 ? (val / totalToolValue) * 100 : 0;
                  const color = TOOL_PALETTE[idx % TOOL_PALETTE.length];
                  const formattedVal = metric === 'tokens' ? formatTokens(val) : formatUSD(val);
                  return (
                    <button
                      key={item.key}
                      type="button"
                      onClick={() => onSelectTool?.(item.key)}
                      className={cn(
                        'flex w-full items-center justify-between gap-2 rounded-md px-2 py-1 text-left text-xs transition-colors',
                        onSelectTool ? 'cursor-pointer hover:bg-muted/60' : 'cursor-default'
                      )}
                    >
                      <span className="flex min-w-0 items-center gap-2">
                        <span
                          className="h-2 w-2 shrink-0 rounded-full"
                          style={{ backgroundColor: color }}
                        />
                        <span className="truncate font-medium text-foreground">
                          {item.label || item.key}
                        </span>
                      </span>
                      <span className="flex shrink-0 items-center gap-2 font-mono tabular-nums">
                        <span className="text-foreground">{formattedVal}</span>
                        <span className="w-11 text-right text-muted-foreground">
                          {pct.toFixed(1)}%
                        </span>
                      </span>
                    </button>
                  );
                })}
              </div>
            </div>
          )}
        </CardContent>
      </Card>

      <Card className="lg:col-span-7">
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
            <div className="flex h-[240px] items-center justify-center text-xs text-muted-foreground">
              {t('chart.modelEmpty')}
            </div>
          ) : (
            <div className="space-y-2.5">
              {topModels.map((item) => {
                const val = metric === 'tokens' ? item.total_tokens : item.cost_usd;
                const pct = totalModelValue > 0 ? (val / totalModelValue) * 100 : 0;
                const barWidth = maxModelValue > 0 ? (val / maxModelValue) * 100 : 0;
                const formattedVal = metric === 'tokens' ? formatTokens(val) : formatUSD(val);
                return (
                  <button
                    key={item.key}
                    type="button"
                    onClick={() => onSelectModel?.(item.key)}
                    className={cn(
                      'group block w-full rounded-md px-2 py-1 text-left transition-colors',
                      onSelectModel ? 'cursor-pointer hover:bg-muted/50' : 'cursor-default'
                    )}
                  >
                    <div className="mb-1 flex items-baseline justify-between gap-3">
                      <span className="font-mono text-xs text-foreground break-all sm:break-normal">
                        {item.label || item.key}
                      </span>
                      <span className="flex shrink-0 items-center gap-2 font-mono text-xs tabular-nums">
                        <span className="font-medium text-foreground">{formattedVal}</span>
                        <span className="w-11 text-right text-muted-foreground">
                          {pct.toFixed(1)}%
                        </span>
                      </span>
                    </div>
                    <div className="h-1.5 w-full overflow-hidden rounded-full bg-muted">
                      <div
                        className="h-full rounded-full bg-emerald-500/75 transition-all dark:bg-emerald-500/65"
                        style={{ width: `${Math.max(barWidth, val > 0 ? 1.5 : 0)}%` }}
                      />
                    </div>
                  </button>
                );
              })}
            </div>
          )}
        </CardContent>
      </Card>
    </div>
  );
}
