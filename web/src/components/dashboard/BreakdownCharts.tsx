import * as React from 'react';
import { ChevronDown, ChevronUp } from 'lucide-react';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card';
import { EChartBox, escapeHtml, type EChartsOption } from '@/components/charts/EChartBox';
import { getChartTheme, getTooltipBase } from '@/components/charts/chartTheme';
import { useI18n } from '@/contexts/I18nContext';
import { useTheme } from '@/contexts/ThemeContext';
import { cn, formatTokens, formatUSD } from '@/lib/utils';
import type { BreakdownItem } from '@/types/api';

interface BreakdownChartsProps {
  byTool: BreakdownItem[];
  byModel: BreakdownItem[];
  selectedTool?: string;
  selectedModel?: string;
  onSelectTool?: (tool: string) => void;
  onSelectModel?: (model: string) => void;
}

type BreakdownMetric = 'tokens' | 'cost';

function knownCost(item: BreakdownItem): number {
  return item.cost_unavailable ? 0 : item.cost_usd;
}

function formatSubtotal(amount: number, incomplete: boolean): string {
  if (!incomplete) return formatUSD(amount);
  return amount > 0 ? `≥${formatUSD(amount)}` : '—';
}

function formatItemCost(item: BreakdownItem & { partialCost?: boolean }): string {
  return item.cost_unavailable ? '—' : formatSubtotal(item.cost_usd, !!item.partialCost);
}

const TOOL_PALETTE_DARK = [
  '#60a5fa',
  '#a78bfa',
  '#f472b6',
  '#fbbf24',
  '#34d399',
  '#22d3ee',
  '#fb923c',
];

const TOOL_PALETTE_LIGHT = [
  '#2563eb',
  '#7c3aed',
  '#db2777',
  '#d97706',
  '#059669',
  '#0891b2',
  '#ea580c',
];

const OTHER_KEY = '__other__';
const DEFAULT_VISIBLE_MODELS = 6;

function getModelFamily(model: string, isDark: boolean): { family: string; color: string } {
  const lower = model.toLowerCase();
  if (lower.includes('claude')) {
    return { family: 'Claude', color: isDark ? '#f59e0b' : '#d97706' };
  }
  if (lower.includes('gemini')) {
    return { family: 'Gemini', color: isDark ? '#38bdf8' : '#0284c7' };
  }
  if (lower.includes('gpt') || lower.includes('openai') || /^o[134](-|$)/.test(lower)) {
    return { family: 'OpenAI', color: isDark ? '#10b981' : '#059669' };
  }
  if (lower.includes('deepseek')) {
    return { family: 'DeepSeek', color: isDark ? '#818cf8' : '#4f46e5' };
  }
  if (lower.includes('glm') || lower.includes('zhipu')) {
    return { family: 'GLM', color: isDark ? '#2dd4bf' : '#0d9488' };
  }
  if (lower.includes('qwen')) {
    return { family: 'Qwen', color: isDark ? '#a78bfa' : '#7c3aed' };
  }
  if (lower.includes('kimi') || lower.includes('moonshot')) {
    return { family: 'Kimi', color: isDark ? '#fb7185' : '#e11d48' };
  }
  if (lower.includes('minimax')) {
    return { family: 'MiniMax', color: isDark ? '#fb7185' : '#e11d48' };
  }
  return { family: 'Other', color: isDark ? '#71717a' : '#6b7280' };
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
        aria-pressed={metric === 'tokens'}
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
        aria-pressed={metric === 'cost'}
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
  selectedTool,
  selectedModel,
  onSelectTool,
  onSelectModel,
}: BreakdownChartsProps) {
  const { theme } = useTheme();
  const { t } = useI18n();
  const isDark = theme === 'dark';
  const [toolMetric, setToolMetric] = React.useState<BreakdownMetric>('tokens');
  const [modelMetric, setModelMetric] = React.useState<BreakdownMetric>('tokens');
  const [showOtherDetails, setShowOtherDetails] = React.useState(false);
  const [showAllModels, setShowAllModels] = React.useState(false);

  const totalToolValue = React.useMemo(
    () =>
      byTool.reduce(
        (sum, item) => sum + (toolMetric === 'tokens' ? item.total_tokens : knownCost(item)),
        0
      ),
    [byTool, toolMetric]
  );

  const { displayTools, tailTools } = React.useMemo(() => {
    const sorted = [...byTool].sort((left, right) =>
      toolMetric === 'tokens' ? right.total_tokens - left.total_tokens : knownCost(right) - knownCost(left)
    );
    if (sorted.length <= 1 || totalToolValue <= 0) {
      return { displayTools: sorted, tailTools: [] as BreakdownItem[] };
    }
    const main: BreakdownItem[] = [];
    const tail: BreakdownItem[] = [];
    for (const item of sorted) {
      const val = toolMetric === 'tokens' ? item.total_tokens : knownCost(item);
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
    const otherCost = tail.reduce((sum, item) => sum + knownCost(item), 0);
    const partialCost = tail.some((item) => item.cost_unavailable);
    const otherAgg = {
      key: OTHER_KEY,
      label: t('chart.otherToolsCount', { count: tail.length }),
      input_tokens: tail.reduce((s, i) => s + i.input_tokens, 0),
      output_tokens: tail.reduce((s, i) => s + i.output_tokens, 0),
      cache_read_tokens: tail.reduce((s, i) => s + i.cache_read_tokens, 0),
      cache_write_tokens: tail.reduce((s, i) => s + i.cache_write_tokens, 0),
      total_tokens: tail.reduce((s, i) => s + i.total_tokens, 0),
      cost_usd: otherCost,
      cost_unavailable: partialCost && otherCost === 0,
      partialCost,
      record_count: tail.reduce((s, i) => s + i.record_count, 0),
    };
    return { displayTools: [...main, otherAgg], tailTools: tail };
  }, [byTool, toolMetric, totalToolValue, t]);

  const toolColors = React.useMemo(() => {
    const palette = isDark ? TOOL_PALETTE_DARK : TOOL_PALETTE_LIGHT;
    const otherColor = isDark ? '#71717a' : '#6b7280';
    return displayTools.map((item, idx) =>
      item.key === OTHER_KEY ? otherColor : palette[idx % palette.length]
    );
  }, [displayTools, isDark]);

  const sortedModels = React.useMemo(
    () =>
      [...byModel].sort((left, right) =>
        modelMetric === 'tokens' ? right.total_tokens - left.total_tokens : knownCost(right) - knownCost(left)
      ),
    [byModel, modelMetric]
  );

  const visibleModels = React.useMemo(
    () => (showAllModels ? sortedModels : sortedModels.slice(0, DEFAULT_VISIBLE_MODELS)),
    [sortedModels, showAllModels]
  );

  const totalModelValue = React.useMemo(
    () =>
      byModel.reduce(
        (sum, item) => sum + (modelMetric === 'tokens' ? item.total_tokens : knownCost(item)),
        0
      ),
    [byModel, modelMetric]
  );

  const toolOption = React.useMemo<EChartsOption>(() => {
    const chartTheme = getChartTheme(isDark);
    const { surfaceBg: borderColor, tooltipBorder } = chartTheme;

    return {
      tooltip: {
        ...getTooltipBase(chartTheme),
        trigger: 'item',
        formatter: (p: unknown) => {
          const item = p as { name: string; value: number; percent: number; dataIndex: number };
          const row = displayTools[item.dataIndex];
          const pct = Number.isFinite(item.percent) ? item.percent : 0;
          const tokensText = row ? formatTokens(row.total_tokens) : formatTokens(item.value);
          const costText = row ? formatItemCost(row) : '—';
          const lines = [
            `<b>${escapeHtml(item.name)}</b>`,
            `${escapeHtml(t('common.tokens'))}: ${escapeHtml(tokensText)}${toolMetric === 'tokens' ? ` (${pct}%)` : ''}`,
            `${escapeHtml(t('common.cost'))}: ${escapeHtml(costText)}${toolMetric === 'cost' && row && !row.cost_unavailable ? ` (${pct}%)` : ''}`,
          ];
          if (row?.key === OTHER_KEY && tailTools.length > 0) {
            const preview = tailTools
              .slice(0, 5)
              .map((tl) => {
                const tv = toolMetric === 'tokens' ? formatTokens(tl.total_tokens) : formatItemCost(tl);
                return `${escapeHtml(tl.label || tl.key)}: ${escapeHtml(tv)}`;
              })
              .join('<br/>');
            lines.push(
              `<div style="margin-top:4px;padding-top:4px;border-top:1px solid ${tooltipBorder};font-size:11px;opacity:0.85">${preview}${tailTools.length > 5 ? '<br/>…' : ''}</div>`
            );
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
          stillShowZeroSum: false,
          radius: ['68%', '84%'],
          center: ['50%', '50%'],
          avoidLabelOverlap: true,
          itemStyle: { borderRadius: 2, borderColor, borderWidth: 2 },
          label: { show: false },
          data: displayTools.map((item) => ({
            name: item.label || item.key,
            value: toolMetric === 'tokens' ? item.total_tokens : knownCost(item),
          })),
        },
      ],
    };
  }, [displayTools, tailTools, toolColors, isDark, toolMetric, t]);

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
    toolMetric === 'tokens' ? formatTokens(totalToolValue) : formatSubtotal(totalToolValue, byTool.some((item) => item.cost_unavailable));

  const hasSelectedInTail = Boolean(selectedTool && tailTools.some((tl) => tl.key === selectedTool));

  return (
    <div className="grid grid-cols-1 gap-4 lg:grid-cols-12">
      <Card className="lg:col-span-5">
        <CardHeader className="flex flex-row items-center justify-between gap-2 space-y-0">
          <CardTitle>{t('chart.toolTitle')}</CardTitle>
          <MetricToggle
            metric={toolMetric}
            onChange={setToolMetric}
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
                    ariaLabel={t('chart.toolTitle')}
                  />
                  <div className="pointer-events-none absolute inset-0 flex flex-col items-center justify-center px-3 text-center">
                    <span className="font-mono text-base font-semibold tabular-nums tracking-tight text-foreground">
                      {formattedToolTotal}
                    </span>
                    <span className="text-[11px] text-muted-foreground">
                      {t('common.total')}
                    </span>
                  </div>
                </div>
                <div className="w-full min-w-0 flex-1 space-y-1">
                  {displayTools.map((item, idx) => {
                    const isOther = item.key === OTHER_KEY;
                    const isSelected = isOther ? hasSelectedInTail : selectedTool === item.key;
                    const val = toolMetric === 'tokens' ? item.total_tokens : knownCost(item);
                    const pct = totalToolValue > 0 ? (val / totalToolValue) * 100 : 0;
                    const color = toolColors[idx];
                    const formattedVal = toolMetric === 'tokens' ? formatTokens(val) : formatItemCost(item);
                    const secondaryVal =
                      toolMetric === 'tokens' ? formatItemCost(item) : formatTokens(item.total_tokens);
                    return (
                      <button
                        key={item.key}
                        type="button"
                        aria-pressed={isOther ? showOtherDetails : isSelected}
                        title={`${item.label || item.key} · ${formatTokens(item.total_tokens)} · ${formatItemCost(item)}`}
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
                            : 'cursor-default',
                          isSelected &&
                            'bg-emerald-500/10 ring-1 ring-emerald-500/40 hover:bg-emerald-500/15'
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
                          <span className="hidden text-[11px] text-muted-foreground @[480px]:inline">
                            {secondaryVal}
                          </span>
                          <span className="text-foreground">{formattedVal}</span>
                          <span className="w-10 text-right text-muted-foreground">
                            {toolMetric === 'cost' && item.cost_unavailable ? null : `${pct.toFixed(1)}%`}
                          </span>
                        </span>
                      </button>
                    );
                  })}
                </div>
              </div>

              {(showOtherDetails || hasSelectedInTail) && tailTools.length > 0 && (
                <div className="rounded-md border border-border bg-muted/40 p-2">
                  <div className="mb-1.5 flex items-center justify-between px-1 text-[11px] font-medium text-muted-foreground">
                    <span>{t('chart.otherToolsCount', { count: tailTools.length })}</span>
                  </div>
                  <div className="grid grid-cols-1 gap-1 sm:grid-cols-2">
                    {tailTools.map((tl) => {
                      const formattedVal = toolMetric === 'tokens' ? formatTokens(tl.total_tokens) : formatItemCost(tl);
                      const isSelected = selectedTool === tl.key;
                      return (
                        <button
                          key={tl.key}
                          type="button"
                          aria-pressed={isSelected}
                          onClick={() => onSelectTool?.(tl.key)}
                          className={cn(
                            'flex items-center justify-between gap-2 rounded px-1.5 py-1 text-left text-[11px] hover:bg-muted cursor-pointer',
                            isSelected && 'bg-emerald-500/10 ring-1 ring-emerald-500/40'
                          )}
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
            metric={modelMetric}
            onChange={setModelMetric}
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
            <div className="space-y-2">
              {visibleModels.map((item) => {
                const val = modelMetric === 'tokens' ? item.total_tokens : knownCost(item);
                const pct = totalModelValue > 0 ? (val / totalModelValue) * 100 : 0;
                const formattedVal = modelMetric === 'tokens' ? formatTokens(val) : formatItemCost(item);
                const secondaryVal =
                  modelMetric === 'tokens' ? formatItemCost(item) : formatTokens(item.total_tokens);
                const { family, color: familyColor } = getModelFamily(item.key, isDark);
                const isSelected = selectedModel === item.key;
                return (
                  <button
                    key={item.key}
                    type="button"
                    aria-pressed={isSelected}
                    title={`${item.label || item.key} (${t('chart.modelFamilyTooltip', { family })}) · ${formatTokens(item.total_tokens)} · ${formatItemCost(item)}`}
                    onClick={() => onSelectModel?.(item.key)}
                    className={cn(
                      'group flex w-full items-stretch gap-2.5 rounded-md px-2 py-1 text-left transition-colors',
                      onSelectModel ? 'cursor-pointer hover:bg-muted/60' : 'cursor-default',
                      isSelected &&
                        'bg-emerald-500/10 ring-1 ring-emerald-500/40 hover:bg-emerald-500/15'
                    )}
                  >
                    <span
                      className="w-0.5 shrink-0 self-stretch rounded-full"
                      style={{ backgroundColor: familyColor }}
                      title={t('chart.modelFamilyTooltip', { family })}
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
                            {modelMetric === 'cost' && item.cost_unavailable ? null : `${pct.toFixed(1)}%`}
                          </span>
                        </span>
                      </div>
                      <div className="h-1.5 w-full overflow-hidden rounded-full bg-track">
                        <div
                          className="h-full rounded-full transition-all"
                          style={{
                            width: `${Math.min(100, Math.max(pct, val > 0 ? 1.5 : 0))}%`,
                            backgroundColor: familyColor,
                            opacity: isDark ? 0.8 : 0.85,
                          }}
                        />
                      </div>
                    </div>
                  </button>
                );
              })}

              {sortedModels.length > DEFAULT_VISIBLE_MODELS && (
                <button
                  type="button"
                  onClick={() => setShowAllModels((prev) => !prev)}
                  className="mt-1 inline-flex w-full cursor-pointer items-center justify-center gap-1 rounded-md py-1.5 text-[11px] font-medium text-muted-foreground transition-colors hover:bg-muted/60 hover:text-foreground"
                >
                  {showAllModels ? (
                    <>
                      <ChevronUp className="h-3.5 w-3.5" />
                      <span>{t('chart.showLessModels')}</span>
                    </>
                  ) : (
                    <>
                      <ChevronDown className="h-3.5 w-3.5" />
                      <span>{t('chart.showAllModels', { count: sortedModels.length })}</span>
                    </>
                  )}
                </button>
              )}
            </div>
          )}
        </CardContent>
      </Card>
    </div>
  );
}
