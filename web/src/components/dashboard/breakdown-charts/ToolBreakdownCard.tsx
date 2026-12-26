import * as React from 'react';
import { ChevronDown } from 'lucide-react';
import { EChartBox } from '@/components/charts/EChartBox';
import { ToolIcon } from '@/components/icons/BrandIcon';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card';
import { CollapsibleSection } from '@/components/ui/smooth-height';
import { useI18n } from '@/contexts/I18nContext';
import { TOOL_PALETTE_DARK, TOOL_PALETTE_LIGHT } from '@/lib/modelFamily';
import { cn, formatTokens } from '@/lib/utils';
import type { BreakdownItem } from '@/types/api';
import {
  buildToolPieOption,
  groupToolBreakdown,
  knownCost,
  OTHER_KEY,
  type BreakdownMetric,
  type FormatItemCostFn,
} from './helpers';
import { MetricToggle } from './MetricToggle';

export interface ToolBreakdownCardProps {
  cardRef: React.RefObject<HTMLDivElement | null>;
  onNaturalContentEl: (el: HTMLDivElement | null) => void;
  byTool: BreakdownItem[];
  selectedTools: Set<string>;
  isDark: boolean;
  toolMetric: BreakdownMetric;
  onToolMetricChange: (next: BreakdownMetric) => void;
  showOtherDetails: boolean;
  onToggleOtherDetails: () => void;
  formatSubtotal: (amount: number, incomplete: boolean) => string;
  formatItemCost: FormatItemCostFn;
  onSelectTool?: (tool: string, additive?: boolean) => void;
}

export function ToolBreakdownCard({
  cardRef,
  onNaturalContentEl,
  byTool,
  selectedTools,
  isDark,
  toolMetric,
  onToolMetricChange,
  showOtherDetails,
  onToggleOtherDetails,
  formatSubtotal,
  formatItemCost,
  onSelectTool,
}: ToolBreakdownCardProps) {
  const { t } = useI18n();

  const totalToolValue = React.useMemo(
    () =>
      byTool.reduce(
        (sum, item) => sum + (toolMetric === 'tokens' ? item.total_tokens : knownCost(item)),
        0
      ),
    [byTool, toolMetric]
  );

  const { displayTools, tailTools } = React.useMemo(
    () => groupToolBreakdown(byTool, toolMetric, totalToolValue, t),
    [byTool, toolMetric, totalToolValue, t]
  );

  const toolColors = React.useMemo(() => {
    const palette = isDark ? TOOL_PALETTE_DARK : TOOL_PALETTE_LIGHT;
    const otherColor = isDark ? '#71717a' : '#6b7280';
    return displayTools.map((item, idx) =>
      item.key === OTHER_KEY ? otherColor : palette[idx % palette.length]
    );
  }, [displayTools, isDark]);

  const toolOption = React.useMemo(
    () =>
      buildToolPieOption({
        displayTools,
        tailTools,
        toolColors,
        isDark,
        toolMetric,
        t,
        formatItemCost,
      }),
    [displayTools, tailTools, toolColors, isDark, toolMetric, t, formatItemCost]
  );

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
        onToggleOtherDetails();
        return;
      }
      const nativeEvent = ev.event?.event;
      const additive = Boolean(nativeEvent?.ctrlKey || nativeEvent?.metaKey || nativeEvent?.shiftKey);
      onSelectTool?.(row.key, additive);
    },
    [displayTools, onSelectTool, onToggleOtherDetails]
  );

  const formattedToolTotal =
    toolMetric === 'tokens'
      ? formatTokens(totalToolValue)
      : formatSubtotal(totalToolValue, byTool.some((item) => item.cost_unavailable));

  const hasSelectedInTail = tailTools.some((tl) => selectedTools.has(tl.key));

  return (
    <Card ref={cardRef} className="flex min-w-0 flex-col xl:col-span-5">
      <CardHeader className="flex flex-row items-center justify-between gap-3 space-y-0 pb-3">
        <CardTitle>{t('chart.toolTitle')}</CardTitle>
        <MetricToggle
          metric={toolMetric}
          onChange={onToolMetricChange}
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
          <div ref={onNaturalContentEl} className="space-y-0">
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
                          onToggleOtherDetails();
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
  );
}
