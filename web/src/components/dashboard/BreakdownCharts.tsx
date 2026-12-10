import * as React from 'react';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card';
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

const TOOL_PALETTE_DARK = [
  '#10b981',
  '#38bdf8',
  '#f59e0b',
  '#a78bfa',
  '#fb7185',
  '#2dd4bf',
  '#60a5fa',
];

const TOOL_PALETTE_LIGHT = [
  '#059669',
  '#0284c7',
  '#d97706',
  '#7c3aed',
  '#e11d48',
  '#0d9488',
  '#2563eb',
];

const OTHER_KEY = '__other__';

function getModelFamilyColor(model: string, isDark: boolean): string {
  const lower = model.toLowerCase();
  if (lower.includes('claude')) return isDark ? '#f59e0b' : '#d97706';
  if (lower.includes('gemini')) return isDark ? '#38bdf8' : '#0284c7';
  if (
    lower.includes('gpt') ||
    lower.includes('openai') ||
    /^o[134](-|$)/.test(lower)
  ) {
    return isDark ? '#10b981' : '#059669';
  }
  if (lower.includes('deepseek')) return isDark ? '#818cf8' : '#4f46e5';
  if (lower.includes('glm') || lower.includes('zhipu')) return isDark ? '#2dd4bf' : '#0d9488';
  if (lower.includes('qwen')) return isDark ? '#a78bfa' : '#7c3aed';
  if (lower.includes('kimi') || lower.includes('moonshot') || lower.includes('minimax')) {
    return isDark ? '#fb7185' : '#e11d48';
  }
  return isDark ? '#71717a' : '#6b7280';
}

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
    <div className="inline-flex shrink-0 rounded-md border border-border bg-muted p-0.5 text-xs">
      <button
        type="button"
        onClick={() => onChange('tokens')}
        className={cn(
          'rounded-sm px-2 py-0.5 font-medium transition-colors cursor-pointer',
          metric === 'tokens'
            ? 'bg-card font-semibold text-foreground shadow-xs ring-1 ring-border/70 dark:ring-white/10'
            : 'text-muted-foreground hover:text-foreground'
        )}
      >
        {tokensLabel}
      </button>
      <button
        type="button"
        onClick={() => onChange('cost')}
        className={cn(
          'rounded-sm px-2 py-0.5 font-medium transition-colors cursor-pointer',
          metric === 'cost'
            ? 'bg-card font-semibold text-foreground shadow-xs ring-1 ring-border/70 dark:ring-white/10'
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
  const [showOtherDetails, setShowOtherDetails] = React.useState(false);

  const totalToolValue = React.useMemo(
    () =>
      byTool.reduce(
        (sum, item) => sum + (metric === 'tokens' ? item.total_tokens : item.cost_usd),
        0
      ),
    [byTool, metric]
  );

  const { displayTools, tailTools } = React.useMemo(() => {
    const sorted = [...byTool].sort((a, b) =>
      metric === 'tokens' ? b.total_tokens - a.total_tokens : b.cost_usd - a.cost_usd
    );
    if (sorted.length <= 1 || totalToolValue <= 0) {
      return { displayTools: sorted, tailTools: [] as BreakdownItem[] };
    }
    const main: BreakdownItem[] = [];
    const tail: BreakdownItem[] = [];
    for (const item of sorted) {
      const val = metric === 'tokens' ? item.total_tokens : item.cost_usd;
      const pct = (val / totalToolValue) * 100;
      if (pct >= 1 && main.length < 6) {
        main.push(item);
      } else {
        tail.push(item);
      }
    }
    if (main.length === 0) {
      return { displayTools: sorted.slice(0, 6), tailTools: sorted.slice(6) };
    }
    if (tail.length === 0) {
      return { displayTools: main, tailTools: [] as BreakdownItem[] };
    }
    if (tail.length === 1) {
      return { displayTools: [...main, tail[0]], tailTools: [] as BreakdownItem[] };
    }
    const otherAgg: BreakdownItem = {
      key: OTHER_KEY,
      label: t('chart.otherToolsCount', { count: tail.length }),
      input_tokens: tail.reduce((s, i) => s + i.input_tokens, 0),
      output_tokens: tail.reduce((s, i) => s + i.output_tokens, 0),
      cache_read_tokens: tail.reduce((s, i) => s + i.cache_read_tokens, 0),
      cache_write_tokens: tail.reduce((s, i) => s + i.cache_write_tokens, 0),
      total_tokens: tail.reduce((s, i) => s + i.total_tokens, 0),
      cost_usd: tail.reduce((s, i) => s + i.cost_usd, 0),
      record_count: tail.reduce((s, i) => s + i.record_count, 0),
    };
    return { displayTools: [...main, otherAgg], tailTools: tail };
  }, [byTool, metric, totalToolValue, t]);

  const toolColors = React.useMemo(() => {
    const palette = isDark ? TOOL_PALETTE_DARK : TOOL_PALETTE_LIGHT;
    const otherColor = isDark ? '#71717a' : '#6b7280';
    return displayTools.map((item, idx) =>
      item.key === OTHER_KEY ? otherColor : palette[idx % palette.length]
    );
  }, [displayTools, isDark]);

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
    const borderColor = isDark ? '#111113' : '#ffffff';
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
          const row = displayTools[item.dataIndex];
          const pct = Number.isFinite(item.percent) ? item.percent : 0;
          const tokensText = row ? formatTokens(row.total_tokens) : formatTokens(item.value);
          const costText = row ? formatUSD(row.cost_usd) : formatUSD(item.value);
          const lines = [
            `<b>${escapeHtml(item.name)}</b>`,
            `${escapeHtml(t('common.tokens'))}: ${escapeHtml(tokensText)}${metric === 'tokens' ? ` (${pct}%)` : ''}`,
            `${escapeHtml(t('common.cost'))}: ${escapeHtml(costText)}${metric === 'cost' ? ` (${pct}%)` : ''}`,
          ];
          if (row?.key === OTHER_KEY && tailTools.length > 0) {
            const preview = tailTools
              .slice(0, 5)
              .map((tl) => {
                const tv = metric === 'tokens' ? formatTokens(tl.total_tokens) : formatUSD(tl.cost_usd);
                return `${escapeHtml(tl.label || tl.key)}: ${escapeHtml(tv)}`;
              })
              .join('<br/>');
            lines.push(`<div style="margin-top:4px;padding-top:4px;border-top:1px solid ${tooltipBorder};font-size:11px;opacity:0.85">${preview}${tailTools.length > 5 ? '<br/>…' : ''}</div>`);
          }
          return lines.join('<br/>');
        },
      },
      legend: { show: false },
      color: toolColors,
      series: [
        {
          name: 'Tool',
          type: 'pie',
          radius: ['68%', '84%'],
          center: ['50%', '50%'],
          avoidLabelOverlap: true,
          itemStyle: { borderRadius: 2, borderColor, borderWidth: 2 },
          label: { show: false },
          data: displayTools.map((item) => ({
            name: item.label || item.key,
            value: metric === 'tokens' ? item.total_tokens : item.cost_usd,
          })),
        },
      ],
    };
  }, [displayTools, tailTools, toolColors, isDark, metric, t]);

  const handleToolClick = React.useCallback(
    (params: unknown) => {
      const idx = (params as { dataIndex?: number })?.dataIndex;
      if (typeof idx !== 'number') return;
      const row = displayTools[idx];
      if (!row) return;
      if (row.key === OTHER_KEY) {
        setShowOtherDetails((prev) => !prev);
        return;
      }
      onSelectTool?.(row.key);
    },
    [displayTools, onSelectTool]
  );

  const formattedToolTotal =
    metric === 'tokens' ? formatTokens(totalToolValue) : formatUSD(totalToolValue);

  return (
    <div className="grid grid-cols-1 gap-4 lg:grid-cols-12">
      <Card className="lg:col-span-5">
        <CardHeader className="flex flex-row items-center justify-between gap-2 space-y-0">
          <CardTitle>{t('chart.toolTitle')}</CardTitle>
          <MetricToggle
            metric={metric}
            onChange={setMetric}
            tokensLabel={t('common.tokens')}
            costLabel={t('common.cost')}
          />
        </CardHeader>
        <CardContent className="@container">
          {byTool.length === 0 ? (
            <div className="flex h-[240px] items-center justify-center text-xs text-muted-foreground">
              {t('chart.toolEmpty')}
            </div>
          ) : (
            <div className="space-y-3">
              <div className="flex flex-col items-center gap-4 @[440px]:flex-row @[440px]:items-center">
                <div className="relative h-[156px] w-[156px] shrink-0 @[440px]:h-[168px] @[440px]:w-[168px]">
                  <EChartBox
                    option={toolOption}
                    height="100%"
                    onClick={handleToolClick}
                  />
                  <div className="pointer-events-none absolute inset-0 flex flex-col items-center justify-center px-3 text-center">
                    <span className="font-mono text-base font-semibold tabular-nums tracking-tight text-foreground">
                      {formattedToolTotal}
                    </span>
                    <span className="text-[11px] text-muted-foreground">
                      {locale === 'zh' ? '总计' : 'Total'}
                    </span>
                  </div>
                </div>
                <div className="w-full min-w-0 flex-1 space-y-1">
                  {displayTools.map((item, idx) => {
                    const isOther = item.key === OTHER_KEY;
                    const val = metric === 'tokens' ? item.total_tokens : item.cost_usd;
                    const pct = totalToolValue > 0 ? (val / totalToolValue) * 100 : 0;
                    const color = toolColors[idx];
                    const formattedVal = metric === 'tokens' ? formatTokens(val) : formatUSD(val);
                    return (
                      <button
                        key={item.key}
                        type="button"
                        onClick={() => {
                          if (isOther) {
                            setShowOtherDetails((prev) => !prev);
                          } else {
                            onSelectTool?.(item.key);
                          }
                        }}
                        className={cn(
                          'flex w-full items-center justify-between gap-2 rounded-md px-2 py-1 text-left text-xs transition-colors',
                          isOther || onSelectTool
                            ? 'cursor-pointer hover:bg-muted/70'
                            : 'cursor-default'
                        )}
                      >
                        <span className="flex min-w-0 items-center gap-2">
                          <span
                            className="h-2 w-2 shrink-0 rounded-full"
                            style={{ backgroundColor: color }}
                          />
                          <span className="break-words font-medium text-foreground">
                            {item.label || item.key}
                          </span>
                        </span>
                        <span className="flex shrink-0 items-center gap-1.5 font-mono tabular-nums">
                          <span className="text-foreground">{formattedVal}</span>
                          <span className="w-10 text-right text-muted-foreground">
                            {pct.toFixed(1)}%
                          </span>
                        </span>
                      </button>
                    );
                  })}
                </div>
              </div>

              {showOtherDetails && tailTools.length > 0 && (
                <div className="rounded-md border border-border bg-muted/40 p-2">
                  <div className="mb-1.5 flex items-center justify-between px-1 text-[11px] font-medium text-muted-foreground">
                    <span>{t('chart.otherToolsCount', { count: tailTools.length })}</span>
                  </div>
                  <div className="grid grid-cols-1 gap-1 sm:grid-cols-2">
                    {tailTools.map((tl) => {
                      const val = metric === 'tokens' ? tl.total_tokens : tl.cost_usd;
                      const formattedVal = metric === 'tokens' ? formatTokens(val) : formatUSD(val);
                      return (
                        <button
                          key={tl.key}
                          type="button"
                          onClick={() => onSelectTool?.(tl.key)}
                          className="flex items-center justify-between gap-2 rounded px-1.5 py-1 text-left text-[11px] hover:bg-muted cursor-pointer"
                        >
                          <span className="truncate font-medium text-foreground">
                            {tl.label || tl.key}
                          </span>
                          <span className="shrink-0 font-mono text-muted-foreground tabular-nums">
                            {formattedVal}
                          </span>
                        </button>
                      );
                    })}
                  </div>
                </div>
              )}
            </div>
          )}
        </CardContent>
      </Card>

      <Card className="lg:col-span-7">
        <CardHeader className="flex flex-row items-center justify-between gap-2 space-y-0">
          <CardTitle>{t('chart.modelTitle')}</CardTitle>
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
                const secondaryVal =
                  metric === 'tokens' ? formatUSD(item.cost_usd) : formatTokens(item.total_tokens);
                const familyColor = getModelFamilyColor(item.key, isDark);
                return (
                  <button
                    key={item.key}
                    type="button"
                    title={`${item.label || item.key} · ${formatTokens(item.total_tokens)} · ${formatUSD(item.cost_usd)}`}
                    onClick={() => onSelectModel?.(item.key)}
                    className={cn(
                      'group flex w-full items-stretch gap-2.5 rounded-md px-2 py-1 text-left transition-colors',
                      onSelectModel ? 'cursor-pointer hover:bg-muted/60' : 'cursor-default'
                    )}
                  >
                    <span
                      className="w-0.5 shrink-0 self-stretch rounded-full"
                      style={{ backgroundColor: familyColor }}
                      aria-hidden="true"
                    />
                    <div className="min-w-0 flex-1">
                      <div className="mb-1 flex items-baseline justify-between gap-3">
                        <span className="truncate font-mono text-xs text-foreground">
                          {item.label || item.key}
                        </span>
                        <span className="flex shrink-0 items-center gap-2 font-mono text-xs tabular-nums">
                          <span className="hidden text-[11px] text-muted-foreground sm:inline">
                            {secondaryVal}
                          </span>
                          <span className="font-medium text-foreground">{formattedVal}</span>
                          <span className="w-11 text-right text-muted-foreground">
                            {pct.toFixed(1)}%
                          </span>
                        </span>
                      </div>
                      <div className="h-1.5 w-full overflow-hidden rounded-full bg-track">
                        <div
                          className="h-full rounded-full bg-emerald-500/80 transition-all dark:bg-emerald-500/70"
                          style={{ width: `${Math.max(barWidth, val > 0 ? 1.5 : 0)}%` }}
                        />
                      </div>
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
