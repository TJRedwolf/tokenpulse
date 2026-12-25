import * as React from 'react';
import { ChevronDown } from 'lucide-react';
import { ModelIcon, ToolIcon } from '@/components/icons/BrandIcon';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card';
import {
  CollapsibleSection,
  SmoothHeight,
} from '@/components/ui/smooth-height';
import { EChartBox, escapeHtml, type EChartsOption } from '@/components/charts/EChartBox';
import { getChartTheme, getTooltipBase } from '@/components/charts/chartTheme';
import { useCurrency } from '@/contexts/CurrencyContext';
import { useI18n } from '@/contexts/I18nContext';
import { useTheme } from '@/contexts/ThemeContext';
import { splitDimensionValues } from '@/lib/analyticsQuery';
import {
  aggregateModelsByFamily,
  getModelFamily,
  TOOL_PALETTE_DARK,
  TOOL_PALETTE_LIGHT,
} from '@/lib/modelFamily';
import { cn, formatTokens } from '@/lib/utils';
import type { BreakdownItem } from '@/types/api';

interface BreakdownChartsProps {
  byTool: BreakdownItem[];
  byModel: BreakdownItem[];
  selectedTool?: string;
  selectedModel?: string;
  onSelectTool?: (tool: string, additive?: boolean) => void;
  onSelectModel?: (model: string, additive?: boolean) => void;
  onSelectModels?: (models: string[], additive?: boolean) => void;
}

type BreakdownMetric = 'tokens' | 'cost';
type ModelViewMode = 'model' | 'family';

function knownCost(item: BreakdownItem): number {
  return item.cost_unavailable ? 0 : item.cost_usd;
}

const OTHER_KEY = '__other__';
const DEFAULT_VISIBLE_MODELS = 6;
const DEFAULT_MODEL_LIST_MAX_HEIGHT = 372;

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
  onSelectModels,
}: BreakdownChartsProps) {
  const { theme } = useTheme();
  const { t } = useI18n();
  const { formatCost } = useCurrency();
  const isDark = theme === 'dark';

  const formatSubtotal = React.useCallback(
    (amount: number, incomplete: boolean): string => {
      if (!incomplete) return formatCost(amount);
      return amount > 0 ? `≥${formatCost(amount)}` : '—';
    },
    [formatCost]
  );

  const formatItemCost = React.useCallback(
    (item: { cost_usd: number; cost_unavailable?: boolean; partialCost?: boolean }): string =>
      item.cost_unavailable ? '—' : formatSubtotal(item.cost_usd, !!item.partialCost),
    [formatSubtotal]
  );
  const [toolMetric, setToolMetric] = React.useState<BreakdownMetric>('tokens');
  const [modelMetric, setModelMetric] = React.useState<BreakdownMetric>('tokens');
  const [modelView, setModelView] = React.useState<ModelViewMode>('model');
  const [showOtherDetails, setShowOtherDetails] = React.useState(false);
  const [showAllModels, setShowAllModels] = React.useState(false);
  const [canScrollModelsDown, setCanScrollModelsDown] = React.useState(false);
  const [modelListMaxHeight, setModelListMaxHeight] = React.useState(DEFAULT_MODEL_LIST_MAX_HEIGHT);
  const toolCardRef = React.useRef<HTMLDivElement | null>(null);
  const modelCardRef = React.useRef<HTMLDivElement | null>(null);
  const [toolNaturalContentEl, setToolNaturalContentEl] = React.useState<HTMLDivElement | null>(null);
  const modelListScrollRef = React.useRef<HTMLDivElement | null>(null);
  const toggleModelsBtnRef = React.useRef<HTMLButtonElement | null>(null);
  const [modelListScrollEl, setModelListScrollEl] = React.useState<HTMLDivElement | null>(null);

  const attachModelListScrollRef = React.useCallback((el: HTMLDivElement | null) => {
    modelListScrollRef.current = el;
    setModelListScrollEl(el);
  }, []);

  const updateModelListScrollHint = React.useCallback(() => {
    const el = modelListScrollRef.current;
    if (!el) {
      setCanScrollModelsDown(false);
      return;
    }
    const remaining = el.scrollHeight - el.clientHeight - el.scrollTop;
    setCanScrollModelsDown(remaining > 6);
  }, []);

  const updateModelListMaxHeight = React.useCallback(() => {
    const toolCard = toolCardRef.current;
    const modelCard = modelCardRef.current;
    const listEl = modelListScrollRef.current;
    if (!toolCard || !modelCard || !toolNaturalContentEl || !listEl) {
      setModelListMaxHeight(DEFAULT_MODEL_LIST_MAX_HEIGHT);
      return;
    }
    const toolCardRect = toolCard.getBoundingClientRect();
    const modelCardRect = modelCard.getBoundingClientRect();
    if (Math.abs(toolCardRect.top - modelCardRect.top) > 8) {
      setModelListMaxHeight(DEFAULT_MODEL_LIST_MAX_HEIGHT);
      return;
    }
    const toolBottom = toolNaturalContentEl.getBoundingClientRect().bottom;
    const listTop = listEl.getBoundingClientRect().top;
    const toggleReserve = toggleModelsBtnRef.current
      ? toggleModelsBtnRef.current.getBoundingClientRect().height + 8
      : 0;
    const available = Math.floor(toolBottom - listTop - toggleReserve);
    const next = Math.max(DEFAULT_MODEL_LIST_MAX_HEIGHT, available);
    setModelListMaxHeight((prev) => (Math.abs(prev - next) <= 1 ? prev : next));
  }, [toolNaturalContentEl]);

  React.useEffect(() => {
    if (!toolNaturalContentEl || !modelListScrollEl) {
      setModelListMaxHeight(DEFAULT_MODEL_LIST_MAX_HEIGHT);
      return;
    }
    updateModelListMaxHeight();
    window.addEventListener('resize', updateModelListMaxHeight);
    let ro: ResizeObserver | undefined;
    if (typeof ResizeObserver !== 'undefined') {
      ro = new ResizeObserver(updateModelListMaxHeight);
      ro.observe(toolNaturalContentEl);
      if (toolCardRef.current) ro.observe(toolCardRef.current);
      if (modelCardRef.current) ro.observe(modelCardRef.current);
    }
    return () => {
      window.removeEventListener('resize', updateModelListMaxHeight);
      ro?.disconnect();
    };
  }, [toolNaturalContentEl, modelListScrollEl, modelView, showOtherDetails, updateModelListMaxHeight]);

  React.useEffect(() => {
    if (!modelListScrollEl) {
      setCanScrollModelsDown(false);
      return;
    }
    updateModelListScrollHint();
    const ro = new ResizeObserver(updateModelListScrollHint);
    ro.observe(modelListScrollEl);
    for (const child of Array.from(modelListScrollEl.children)) {
      ro.observe(child);
    }
    return () => ro.disconnect();
  }, [modelListScrollEl, modelView, showAllModels, modelListMaxHeight, updateModelListScrollHint]);

  const handleToggleAllModels = React.useCallback(() => {
    setShowAllModels((prev) => !prev);
  }, []);

  const selectedTools = React.useMemo(
    () => new Set(splitDimensionValues(selectedTool)),
    [selectedTool]
  );
  const selectedModels = React.useMemo(
    () => new Set(splitDimensionValues(selectedModel)),
    [selectedModel]
  );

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

  const primaryModels = React.useMemo(
    () => sortedModels.slice(0, DEFAULT_VISIBLE_MODELS),
    [sortedModels]
  );
  const overflowModels = React.useMemo(
    () => sortedModels.slice(DEFAULT_VISIBLE_MODELS),
    [sortedModels]
  );

  const sortedFamilies = React.useMemo(() => {
    const families = aggregateModelsByFamily(byModel, isDark);
    return [...families].sort((left, right) =>
      modelMetric === 'tokens'
        ? right.total_tokens - left.total_tokens || left.family.localeCompare(right.family)
        : (right.cost_unavailable ? 0 : right.cost_usd) -
            (left.cost_unavailable ? 0 : left.cost_usd) ||
          right.total_tokens - left.total_tokens
    );
  }, [byModel, isDark, modelMetric]);

  const primaryFamilies = React.useMemo(
    () => sortedFamilies.slice(0, DEFAULT_VISIBLE_MODELS),
    [sortedFamilies]
  );
  const overflowFamilies = React.useMemo(
    () => sortedFamilies.slice(DEFAULT_VISIBLE_MODELS),
    [sortedFamilies]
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
  }, [displayTools, tailTools, toolColors, isDark, toolMetric, t, formatItemCost]);

  const handleToolClick = React.useCallback(
    (params: unknown) => {
      const ev = params as {
        dataIndex?: number;
        event?: { event?: { ctrlKey?: boolean; metaKey?: boolean; shiftKey?: boolean } };
      };
      const idx = ev?.dataIndex;
      if (typeof idx !== 'number') return;
      const row = displayTools[idx];
      if (!row) return;
      if (row.key === OTHER_KEY) {
        setShowOtherDetails((prev) => !prev);
        return;
      }
      const nativeEvent = ev.event?.event;
      const additive = Boolean(nativeEvent?.ctrlKey || nativeEvent?.metaKey || nativeEvent?.shiftKey);
      onSelectTool?.(row.key, additive);
    },
    [displayTools, onSelectTool]
  );

  const formattedToolTotal =
    toolMetric === 'tokens' ? formatTokens(totalToolValue) : formatSubtotal(totalToolValue, byTool.some((item) => item.cost_unavailable));

  const hasSelectedInTail = tailTools.some((tl) => selectedTools.has(tl.key));

  return (
    <div className="grid grid-cols-1 gap-4 xl:grid-cols-12 xl:items-stretch">
      <Card ref={toolCardRef} className="flex min-w-0 flex-col xl:col-span-5">
        <CardHeader className="flex flex-row items-center justify-between gap-3 space-y-0 pb-3">
          <CardTitle>{t('chart.toolTitle')}</CardTitle>
          <MetricToggle
            metric={toolMetric}
            onChange={setToolMetric}
            tokensLabel={t('common.tokens')}
            costLabel={t('common.cost')}
          />
        </CardHeader>
        <CardContent className="@container flex flex-1 flex-col justify-start">
          {byTool.length === 0 ? (
            <div className="flex h-[248px] items-center justify-center text-xs text-muted-foreground">
              {t('chart.toolEmpty')}
            </div>
          ) : (
            <div ref={setToolNaturalContentEl} className="space-y-0">
              <div className="flex flex-col items-center gap-4 @[560px]:flex-row @[560px]:items-center @[560px]:gap-5">
                <div className="relative h-[156px] w-[156px] shrink-0 @[560px]:h-[168px] @[560px]:w-[168px]">
                  <EChartBox
                    option={toolOption}
                    height="100%"
                    onClick={handleToolClick}
                    ariaLabel={t('chart.toolTitle')}
                  />
                  <div className="pointer-events-none absolute inset-0 flex flex-col items-center justify-center px-3 text-center">
                    <span
                      title={formattedToolTotal}
                      className="pointer-events-auto max-w-[78%] truncate font-mono text-sm font-semibold tabular-nums tracking-tight text-foreground @[560px]:text-base"
                    >
                      {formattedToolTotal}
                    </span>
                    <span className="max-w-[68%] truncate text-[11px] text-muted-foreground">
                      {t('common.total')}
                    </span>
                  </div>
                </div>
                <div className="w-full min-w-0 flex-1 space-y-1.5">
                  {displayTools.map((item, idx) => {
                    const isOther = item.key === OTHER_KEY;
                    const isSelected = isOther ? hasSelectedInTail : selectedTools.has(item.key);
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
                        aria-pressed={isOther ? undefined : isSelected}
                        aria-expanded={isOther ? (showOtherDetails || hasSelectedInTail) : undefined}
                        title={`${item.label || item.key} · ${formatTokens(item.total_tokens)} · ${formatItemCost(item)}`}
                        onClick={(e) => {
                          if (isOther) {
                            setShowOtherDetails((prev) => !prev);
                          } else {
                            onSelectTool?.(item.key, e.ctrlKey || e.metaKey || e.shiftKey);
                          }
                        }}
                        className={cn(
                          'flex w-full min-w-0 items-center justify-between gap-2 rounded-md px-2.5 py-1.5 text-left text-xs transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong',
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
                          {!isOther && <ToolIcon tool={item.key} className="h-3.5 w-3.5" />}
                          <span className="truncate font-medium text-foreground">
                            {item.label || item.key}
                          </span>
                          {isOther && (
                            <ChevronDown
                              aria-hidden="true"
                              className={cn(
                                'h-3 w-3 shrink-0 text-muted-foreground transition-transform duration-200',
                                (showOtherDetails || hasSelectedInTail) && 'rotate-180'
                              )}
                            />
                          )}
                        </span>
                        <span className="flex shrink-0 items-center gap-2 font-mono tabular-nums">
                          <span className="hidden text-[11px] text-muted-foreground @[340px]:inline">
                            {secondaryVal}
                          </span>
                          <span className="font-medium text-foreground">{formattedVal}</span>
                          <span className="w-11 text-right text-muted-foreground">
                            {toolMetric === 'cost' && item.cost_unavailable ? null : `${pct.toFixed(1)}%`}
                          </span>
                        </span>
                      </button>
                    );
                  })}
                </div>
              </div>

              <CollapsibleSection
                open={(showOtherDetails || hasSelectedInTail) && tailTools.length > 0}
                contentClassName="pt-3.5"
              >
                <div className="rounded-lg border border-border/60 bg-muted/35 p-2.5 dark:bg-muted/45">
                  <div className="mb-1.5 flex items-center justify-between px-1 text-[11px] font-medium text-muted-foreground">
                    <span>{t('chart.otherToolsCount', { count: tailTools.length })}</span>
                  </div>
                  <div className="grid grid-cols-1 gap-1 sm:grid-cols-2">
                    {tailTools.map((tl) => {
                      const formattedVal = toolMetric === 'tokens' ? formatTokens(tl.total_tokens) : formatItemCost(tl);
                      const isSelected = selectedTools.has(tl.key);
                      return (
                        <button
                          key={tl.key}
                          type="button"
                          aria-pressed={isSelected}
                          onClick={(e) => onSelectTool?.(tl.key, e.ctrlKey || e.metaKey || e.shiftKey)}
                          className={cn(
                            'flex w-full min-w-0 items-center justify-between gap-2 rounded-md px-2 py-1 text-left text-[11px] transition-colors hover:bg-muted/80 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong cursor-pointer',
                            isSelected && 'bg-emerald-500/10 ring-1 ring-emerald-500/40 hover:bg-emerald-500/15'
                          )}
                        >
                          <span className="flex min-w-0 items-center gap-1.5">
                            <ToolIcon tool={tl.key} className="h-3.5 w-3.5" />
                            <span className="truncate font-medium text-foreground">
                              {tl.label || tl.key}
                            </span>
                          </span>
                          <span className="shrink-0 font-mono text-muted-foreground tabular-nums">
                            {formattedVal}
                          </span>
                        </button>
                      );
                    })}
                  </div>
                </div>
              </CollapsibleSection>
            </div>
          )}
        </CardContent>
      </Card>

      <Card ref={modelCardRef} className="flex min-w-0 flex-col xl:col-span-7">
        <CardHeader className="flex flex-row flex-wrap items-center justify-between gap-2 space-y-0 pb-3">
          <CardTitle>{t('chart.modelTitle')}</CardTitle>
          <div className="flex items-center gap-1.5">
            <div className="inline-flex shrink-0 rounded-md border border-border bg-muted p-0.5 text-xs">
              {(['model', 'family'] as const).map((view) => (
                <button
                  key={view}
                  type="button"
                  aria-pressed={modelView === view}
                  onClick={() => {
                    setModelView(view);
                    setShowAllModels(false);
                  }}
                  className={cn(
                    'rounded-sm px-2 py-0.5 font-medium transition-colors cursor-pointer',
                    modelView === view
                      ? 'bg-card font-semibold text-foreground shadow-xs ring-1 ring-border/70 dark:ring-white/10'
                      : 'text-muted-foreground hover:text-foreground'
                  )}
                >
                  {t(`chart.modelView.${view}`)}
                </button>
              ))}
            </div>
            <MetricToggle
              metric={modelMetric}
              onChange={setModelMetric}
              tokensLabel={t('common.tokens')}
              costLabel={t('common.cost')}
            />
          </div>
        </CardHeader>
        <CardContent className="flex flex-1 flex-col">
          {byModel.length === 0 ? (
            <div className="flex h-[248px] items-center justify-center text-xs text-muted-foreground">
              {t('chart.modelEmpty')}
            </div>
          ) : (
            <SmoothHeight
              transitionKey={modelView}
              className="flex flex-1 flex-col"
              contentClassName="flex flex-1 flex-col"
            >
              {modelView === 'family' ? (
                <div className="flex flex-1 flex-col">
                  <div className="relative">
                    <div
                      ref={attachModelListScrollRef}
                      onScroll={updateModelListScrollHint}
                      style={{ maxHeight: `${modelListMaxHeight}px` }}
                      className={cn(
                        'overflow-y-auto',
                        overflowFamilies.length > 0 && 'pr-1 [scrollbar-gutter:stable]'
                      )}
                    >
                      <div className="space-y-1.5">
                    {primaryFamilies.map((fam) => {
                      const val = modelMetric === 'tokens' ? fam.total_tokens : fam.cost_unavailable ? 0 : fam.cost_usd;
                      const pct = totalModelValue > 0 ? (val / totalModelValue) * 100 : 0;
                      const formattedVal = modelMetric === 'tokens' ? formatTokens(val) : formatItemCost(fam);
                      const secondaryVal =
                        modelMetric === 'tokens' ? formatItemCost(fam) : formatTokens(fam.total_tokens);
                      const allSelected =
                        fam.models.length > 0 && fam.models.every((m) => selectedModels.has(m));
                      const someSelected =
                        !allSelected && fam.models.some((m) => selectedModels.has(m));
                      const canDrill = Boolean(onSelectModels || onSelectModel);
                      return (
                        <button
                          key={fam.family}
                          type="button"
                          aria-pressed={allSelected}
                          title={`${fam.family} (${t('chart.familyModelCount', { count: fam.models.length })}) · ${formatTokens(fam.total_tokens)} · ${formatItemCost(fam)}`}
                          onClick={(e) => {
                            const additive = e.ctrlKey || e.metaKey || e.shiftKey;
                            if (onSelectModels) {
                              onSelectModels(fam.models, additive);
                            } else if (fam.models.length === 1) {
                              onSelectModel?.(fam.models[0], additive);
                            }
                          }}
                          className={cn(
                            'group flex w-full items-stretch gap-2.5 rounded-md px-2.5 py-1.5 text-left transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong',
                            canDrill ? 'cursor-pointer hover:bg-muted/60' : 'cursor-default',
                            allSelected &&
                              'bg-emerald-500/10 ring-1 ring-emerald-500/40 hover:bg-emerald-500/15',
                            someSelected &&
                              'bg-emerald-500/5 ring-1 ring-emerald-500/25 hover:bg-emerald-500/10'
                          )}
                        >
                          <span
                            className="w-0.5 shrink-0 self-stretch rounded-full"
                            style={{ backgroundColor: fam.color }}
                            aria-hidden="true"
                          />
                          <div className="min-w-0 flex-1">
                            <div className="mb-1.5 flex items-baseline justify-between gap-3">
                              <span className="flex min-w-0 items-center gap-2">
                                <ModelIcon family={fam.family} className="h-3.5 w-3.5" />
                                <span className="truncate text-xs font-medium text-foreground">
                                  {fam.family}
                                </span>
                                <span className="shrink-0 rounded border border-border/80 bg-muted/60 px-1.5 py-0.25 font-mono text-[10px] text-muted-foreground tabular-nums">
                                  {t('chart.familyModelCount', { count: fam.models.length })}
                                </span>
                              </span>
                              <span className="flex shrink-0 items-center gap-2 font-mono text-xs tabular-nums">
                                <span className="hidden text-[11px] text-muted-foreground sm:inline">
                                  {secondaryVal}
                                </span>
                                <span className="font-medium text-foreground">{formattedVal}</span>
                                <span className="w-12 text-right text-muted-foreground">
                                  {modelMetric === 'cost' && fam.cost_unavailable ? null : `${pct.toFixed(1)}%`}
                                </span>
                              </span>
                            </div>
                            <div className="h-1.5 w-full overflow-hidden rounded-full bg-track">
                              <div
                                className="h-full rounded-full transition-all duration-300 group-hover:opacity-100"
                                style={{
                                  width: `${Math.min(100, Math.max(pct, val > 0 ? 1.5 : 0))}%`,
                                  backgroundColor: fam.color,
                                  opacity: isDark ? 0.8 : 0.85,
                                }}
                              />
                            </div>
                          </div>
                        </button>
                      );
                    })}
                  </div>

                  {overflowFamilies.length > 0 && (
                      <CollapsibleSection
                        open={showAllModels}
                        resetKey={modelView}
                        scrollContainerRef={modelListScrollRef}
                        anchorRef={toggleModelsBtnRef}
                        contentClassName="space-y-1.5 pt-1.5"
                      >
                        {overflowFamilies.map((fam) => {
                          const val = modelMetric === 'tokens' ? fam.total_tokens : fam.cost_unavailable ? 0 : fam.cost_usd;
                          const pct = totalModelValue > 0 ? (val / totalModelValue) * 100 : 0;
                          const formattedVal = modelMetric === 'tokens' ? formatTokens(val) : formatItemCost(fam);
                          const secondaryVal =
                            modelMetric === 'tokens' ? formatItemCost(fam) : formatTokens(fam.total_tokens);
                          const allSelected =
                            fam.models.length > 0 && fam.models.every((m) => selectedModels.has(m));
                          const someSelected =
                            !allSelected && fam.models.some((m) => selectedModels.has(m));
                          const canDrill = Boolean(onSelectModels || onSelectModel);
                          return (
                            <button
                              key={fam.family}
                              type="button"
                              aria-pressed={allSelected}
                              title={`${fam.family} (${t('chart.familyModelCount', { count: fam.models.length })}) · ${formatTokens(fam.total_tokens)} · ${formatItemCost(fam)}`}
                              onClick={(e) => {
                                const additive = e.ctrlKey || e.metaKey || e.shiftKey;
                                if (onSelectModels) {
                                  onSelectModels(fam.models, additive);
                                } else if (fam.models.length === 1) {
                                  onSelectModel?.(fam.models[0], additive);
                                }
                              }}
                              className={cn(
                                'group flex w-full items-stretch gap-2.5 rounded-md px-2.5 py-1.5 text-left transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong',
                                canDrill ? 'cursor-pointer hover:bg-muted/60' : 'cursor-default',
                                allSelected &&
                                  'bg-emerald-500/10 ring-1 ring-emerald-500/40 hover:bg-emerald-500/15',
                                someSelected &&
                                  'bg-emerald-500/5 ring-1 ring-emerald-500/25 hover:bg-emerald-500/10'
                              )}
                            >
                              <span
                                className="w-0.5 shrink-0 self-stretch rounded-full"
                                style={{ backgroundColor: fam.color }}
                                aria-hidden="true"
                              />
                              <div className="min-w-0 flex-1">
                                <div className="mb-1.5 flex items-baseline justify-between gap-3">
                                  <span className="flex min-w-0 items-center gap-2">
                                    <ModelIcon family={fam.family} className="h-3.5 w-3.5" />
                                    <span className="truncate text-xs font-medium text-foreground">
                                      {fam.family}
                                    </span>
                                    <span className="shrink-0 rounded border border-border/80 bg-muted/60 px-1.5 py-0.25 font-mono text-[10px] text-muted-foreground tabular-nums">
                                      {t('chart.familyModelCount', { count: fam.models.length })}
                                    </span>
                                  </span>
                                  <span className="flex shrink-0 items-center gap-2 font-mono text-xs tabular-nums">
                                    <span className="hidden text-[11px] text-muted-foreground sm:inline">
                                      {secondaryVal}
                                    </span>
                                    <span className="font-medium text-foreground">{formattedVal}</span>
                                    <span className="w-12 text-right text-muted-foreground">
                                      {modelMetric === 'cost' && fam.cost_unavailable ? null : `${pct.toFixed(1)}%`}
                                    </span>
                                  </span>
                                </div>
                                <div className="h-1.5 w-full overflow-hidden rounded-full bg-track">
                                  <div
                                    className="h-full rounded-full transition-all duration-300 group-hover:opacity-100"
                                    style={{
                                      width: `${Math.min(100, Math.max(pct, val > 0 ? 1.5 : 0))}%`,
                                      backgroundColor: fam.color,
                                      opacity: isDark ? 0.8 : 0.85,
                                    }}
                                  />
                                </div>
                              </div>
                            </button>
                          );
                        })}
                      </CollapsibleSection>
                  )}
                    </div>
                    <div
                      aria-hidden="true"
                      className={cn(
                        'pointer-events-none absolute inset-x-0 bottom-0 h-8 bg-gradient-to-t from-card via-card/75 to-transparent transition-opacity duration-200',
                        showAllModels && canScrollModelsDown ? 'opacity-100' : 'opacity-0'
                      )}
                    />
                  </div>

                  {overflowFamilies.length > 0 && (
                      <button
                        ref={toggleModelsBtnRef}
                        type="button"
                        aria-expanded={showAllModels}
                        onClick={handleToggleAllModels}
                        className="mt-2 inline-flex w-full cursor-pointer items-center justify-center gap-1 rounded-md border border-transparent pt-2 pb-1 text-[11px] font-medium text-muted-foreground transition-colors hover:border-border/60 hover:bg-muted/50 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong"
                      >
                        <ChevronDown
                          aria-hidden="true"
                          className={cn(
                            'h-3.5 w-3.5 transition-transform duration-200',
                            showAllModels && 'rotate-180'
                          )}
                        />
                        <span>
                          {showAllModels
                            ? t('chart.showLessModels')
                            : t('chart.showAllModels', { count: sortedFamilies.length })}
                        </span>
                      </button>
                  )}
                </div>
              ) : (
                <div className="flex flex-1 flex-col">
                  <div className="relative">
                    <div
                      ref={attachModelListScrollRef}
                      onScroll={updateModelListScrollHint}
                      style={{ maxHeight: `${modelListMaxHeight}px` }}
                      className={cn(
                        'overflow-y-auto',
                        overflowModels.length > 0 && 'pr-1 [scrollbar-gutter:stable]'
                      )}
                    >
                      <div className="space-y-1.5">
                    {primaryModels.map((item) => {
                      const val = modelMetric === 'tokens' ? item.total_tokens : knownCost(item);
                      const pct = totalModelValue > 0 ? (val / totalModelValue) * 100 : 0;
                      const formattedVal = modelMetric === 'tokens' ? formatTokens(val) : formatItemCost(item);
                      const secondaryVal =
                        modelMetric === 'tokens' ? formatItemCost(item) : formatTokens(item.total_tokens);
                      const { family, color: familyColor } = getModelFamily(item.key, isDark);
                      const isSelected = selectedModels.has(item.key);
                      return (
                        <button
                          key={item.key}
                          type="button"
                          aria-pressed={isSelected}
                          title={`${item.label || item.key} (${t('chart.modelFamilyTooltip', { family })}) · ${formatTokens(item.total_tokens)} · ${formatItemCost(item)}`}
                          onClick={(e) => onSelectModel?.(item.key, e.ctrlKey || e.metaKey || e.shiftKey)}
                          className={cn(
                            'group flex w-full items-stretch gap-2.5 rounded-md px-2.5 py-1.5 text-left transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong',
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
                            <div className="mb-1.5 flex items-baseline justify-between gap-3">
                              <span className="flex min-w-0 items-center gap-1.5">
                                <ModelIcon model={item.key} family={family} className="h-3.5 w-3.5" />
                                <span className="truncate font-mono text-xs text-foreground">
                                  {item.label || item.key}
                                </span>
                              </span>
                              <span className="flex shrink-0 items-center gap-2 font-mono text-xs tabular-nums">
                                <span className="hidden text-[11px] text-muted-foreground sm:inline">
                                  {secondaryVal}
                                </span>
                                <span className="font-medium text-foreground">{formattedVal}</span>
                                <span className="w-12 text-right text-muted-foreground">
                                  {modelMetric === 'cost' && item.cost_unavailable ? null : `${pct.toFixed(1)}%`}
                                </span>
                              </span>
                            </div>
                            <div className="h-1.5 w-full overflow-hidden rounded-full bg-track">
                              <div
                                className="h-full rounded-full transition-all duration-300 group-hover:opacity-100"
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
                  </div>

                  {overflowModels.length > 0 && (
                      <CollapsibleSection
                        open={showAllModels}
                        resetKey={modelView}
                        scrollContainerRef={modelListScrollRef}
                        anchorRef={toggleModelsBtnRef}
                        contentClassName="space-y-1.5 pt-1.5"
                      >
                        {overflowModels.map((item) => {
                          const val = modelMetric === 'tokens' ? item.total_tokens : knownCost(item);
                          const pct = totalModelValue > 0 ? (val / totalModelValue) * 100 : 0;
                          const formattedVal = modelMetric === 'tokens' ? formatTokens(val) : formatItemCost(item);
                          const secondaryVal =
                            modelMetric === 'tokens' ? formatItemCost(item) : formatTokens(item.total_tokens);
                          const { family, color: familyColor } = getModelFamily(item.key, isDark);
                          const isSelected = selectedModels.has(item.key);
                          return (
                            <button
                              key={item.key}
                              type="button"
                              aria-pressed={isSelected}
                              title={`${item.label || item.key} (${t('chart.modelFamilyTooltip', { family })}) · ${formatTokens(item.total_tokens)} · ${formatItemCost(item)}`}
                              onClick={(e) => onSelectModel?.(item.key, e.ctrlKey || e.metaKey || e.shiftKey)}
                              className={cn(
                                'group flex w-full items-stretch gap-2.5 rounded-md px-2.5 py-1.5 text-left transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong',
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
                                <div className="mb-1.5 flex items-baseline justify-between gap-3">
                                  <span className="flex min-w-0 items-center gap-1.5">
                                    <ModelIcon model={item.key} family={family} className="h-3.5 w-3.5" />
                                    <span className="truncate font-mono text-xs text-foreground">
                                      {item.label || item.key}
                                    </span>
                                  </span>
                                  <span className="flex shrink-0 items-center gap-2 font-mono text-xs tabular-nums">
                                    <span className="hidden text-[11px] text-muted-foreground sm:inline">
                                      {secondaryVal}
                                    </span>
                                    <span className="font-medium text-foreground">{formattedVal}</span>
                                    <span className="w-12 text-right text-muted-foreground">
                                      {modelMetric === 'cost' && item.cost_unavailable ? null : `${pct.toFixed(1)}%`}
                                    </span>
                                  </span>
                                </div>
                                <div className="h-1.5 w-full overflow-hidden rounded-full bg-track">
                                  <div
                                    className="h-full rounded-full transition-all duration-300 group-hover:opacity-100"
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
                      </CollapsibleSection>
                  )}
                    </div>
                    <div
                      aria-hidden="true"
                      className={cn(
                        'pointer-events-none absolute inset-x-0 bottom-0 h-8 bg-gradient-to-t from-card via-card/75 to-transparent transition-opacity duration-200',
                        showAllModels && canScrollModelsDown ? 'opacity-100' : 'opacity-0'
                      )}
                    />
                  </div>

                  {overflowModels.length > 0 && (
                      <button
                        ref={toggleModelsBtnRef}
                        type="button"
                        aria-expanded={showAllModels}
                        onClick={handleToggleAllModels}
                        className="mt-2 inline-flex w-full cursor-pointer items-center justify-center gap-1 rounded-md border border-transparent pt-2 pb-1 text-[11px] font-medium text-muted-foreground transition-colors hover:border-border/60 hover:bg-muted/50 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong"
                      >
                        <ChevronDown
                          aria-hidden="true"
                          className={cn(
                            'h-3.5 w-3.5 transition-transform duration-200',
                            showAllModels && 'rotate-180'
                          )}
                        />
                        <span>
                          {showAllModels
                            ? t('chart.showLessModels')
                            : t('chart.showAllModels', { count: sortedModels.length })}
                        </span>
                      </button>
                  )}
                </div>
              )}
            </SmoothHeight>
          )}
        </CardContent>
      </Card>
    </div>
  );
}
