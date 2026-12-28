import * as React from 'react';
import { ModelIcon, ToolIcon } from '@/components/icons/BrandIcon';
import { useCurrency } from '@/contexts/CurrencyContext';
import { useI18n } from '@/contexts/I18nContext';
import { useTheme } from '@/contexts/ThemeContext';
import { getTokenPalette } from '@/lib/tokenPalette';
import type { MatrixCellSubModel, MatrixMetric, MatrixView } from '@/lib/toolModelMatrix';
import { formatPercent, formatTokens } from '@/lib/utils';
import { formatSharePercent } from './heatStyles';

export interface PopoverTarget {
  tool: string;
  colKey: string;
  colLabel: string;
  color: string;
  isOther: boolean;
  exceedsFilterLimit: boolean;
  inputTokens: number;
  outputTokens: number;
  cacheReadTokens: number;
  cacheWriteTokens: number;
  totalTokens: number;
  costUSD: number;
  inputCostUSD: number;
  outputCostUSD: number;
  cacheReadCostUSD: number;
  cacheWriteCostUSD: number;
  costUnavailable: boolean;
  partialCost: boolean;
  costPerMillion: number | null;
  cacheHitRate: number | null;
  cacheSavingsUSD: number;
  recordCount: number;
  shareOfTool: number;
  shareOfCol: number;
  shareOfTotal: number;
  subModels: MatrixCellSubModel[];
  rect: { left: number; top: number; bottom: number; width: number };
}

export interface ToolModelPopoverProps {
  popover: PopoverTarget | null;
  view: MatrixView;
  metric: MatrixMetric;
  formatAmount: (costUSD: number, unavailable: boolean, partial: boolean) => string;
}

export function ToolModelPopover({
  popover,
  view,
  metric,
  formatAmount,
}: ToolModelPopoverProps) {
  const { t } = useI18n();
  const { formatCost } = useCurrency();
  const { theme } = useTheme();
  const palette = React.useMemo(() => getTokenPalette(theme === 'dark'), [theme]);

  const popoverStyle = React.useMemo<React.CSSProperties | undefined>(() => {
    if (!popover || typeof window === 'undefined') return undefined;
    const width = 304;
    const pad = 12;
    const rawLeft = popover.rect.left + popover.rect.width / 2 - width / 2;
    const left = Math.max(pad, Math.min(rawLeft, window.innerWidth - width - pad));
    const placeBelow = popover.rect.top < 276;
    return placeBelow
      ? { left, top: popover.rect.bottom + 8, width }
      : { left, top: popover.rect.top - 8, width, transform: 'translateY(-100%)' };
  }, [popover]);

  if (!popover || !popoverStyle) return null;

  const shareUnavailable = metric === 'cost' && popover.costUnavailable;
  const formatShare = (share: number) => (shareUnavailable ? '—' : formatSharePercent(share));
  const costPerMillion =
    popover.costUnavailable || popover.partialCost ? null : popover.costPerMillion;

  return (
    <div
      role="tooltip"
      style={popoverStyle}
      className="pointer-events-none fixed z-50 hidden rounded-lg border border-border-strong bg-card/98 p-3 text-xs shadow-xl backdrop-blur-sm sm:block"
    >
      {/* Header */}
      <div className="flex items-start justify-between gap-2 border-b border-border/60 pb-2">
        <div className="flex min-w-0 items-start gap-1.5">
          <ToolIcon tool={popover.tool} className="mt-0.5 h-3.5 w-3.5" />
          <div className="min-w-0 font-mono text-[11px] font-semibold leading-snug text-foreground break-all">
            <span>{popover.tool}</span>
            <span className="mx-1 font-normal text-muted-foreground">×</span>
            {!popover.isOther && (
              <ModelIcon
                model={popover.colKey}
                className="mr-1 inline-block h-3.5 w-3.5 align-[-2px]"
              />
            )}
            <span>{popover.colLabel}</span>
          </div>
        </div>
        <span className="shrink-0 font-mono text-[10px] text-muted-foreground tabular-nums">
          {popover.recordCount.toLocaleString()} {t('chart.records')}
        </span>
      </div>

      {popover.exceedsFilterLimit && (
        <div className="mt-2 rounded bg-amber-500/10 px-2 py-1 text-[10px] text-amber-700 dark:text-amber-400">
          {t('matrix.popover.clickToExpand')}
        </div>
      )}

      {/* 2x2 Key Metrics */}
      <div className="mt-2 grid grid-cols-2 gap-x-3 gap-y-1.5 font-mono tabular-nums">
        <div>
          <div className="font-sans text-[10px] text-muted-foreground">{t('common.cost')}</div>
          <div className="text-xs font-semibold text-foreground">
            {formatAmount(popover.costUSD, popover.costUnavailable, popover.partialCost)}
          </div>
          <div className="text-[10px] text-muted-foreground">
            {t('matrix.popover.costPerM')}:{' '}
            {costPerMillion === null ? '—' : `${formatCost(costPerMillion)} / 1M`}
          </div>
        </div>
        <div>
          <div className="font-sans text-[10px] text-muted-foreground">
            {t('common.tokens')}
          </div>
          <div className="text-xs font-semibold text-foreground">
            {formatTokens(popover.totalTokens)}
          </div>
        </div>
        <div>
          <div className="font-sans text-[10px] text-muted-foreground">
            {t('efficiency.colCacheRate')}
          </div>
          <div className="text-xs font-semibold text-foreground">
            {popover.cacheHitRate !== null ? formatPercent(popover.cacheHitRate) : '—'}
          </div>
        </div>
        <div>
          <div className="font-sans text-[10px] text-muted-foreground">
            {t('efficiency.colSavings')}
          </div>
          <div className="text-xs font-semibold text-emerald-700 dark:text-emerald-400">
            {popover.cacheSavingsUSD > 0 ? formatCost(popover.cacheSavingsUSD) : '—'}
          </div>
        </div>
      </div>

      {/* Token / Cost Breakdown Mini Stacked Bar */}
      {popover.totalTokens > 0 && (() => {
        const costBreakdownSum =
          popover.inputCostUSD +
          popover.outputCostUSD +
          popover.cacheReadCostUSD +
          popover.cacheWriteCostUSD;
        const showCostBreakdown = metric === 'cost' && costBreakdownSum > 0;
        const segments = showCostBreakdown
          ? [
              { key: 'output', label: t('chart.series.output'), val: popover.outputCostUSD, tokens: popover.outputTokens, color: palette.output },
              { key: 'input', label: t('chart.series.input'), val: popover.inputCostUSD, tokens: popover.inputTokens, color: palette.input },
              { key: 'cacheWrite', label: t('chart.series.cacheWrite'), val: popover.cacheWriteCostUSD, tokens: popover.cacheWriteTokens, color: palette.cacheWrite },
              { key: 'cacheRead', label: t('chart.series.cacheRead'), val: popover.cacheReadCostUSD, tokens: popover.cacheReadTokens, color: palette.cacheRead },
            ]
          : [
              { key: 'input', label: t('chart.series.input'), val: popover.inputTokens, tokens: popover.inputTokens, color: palette.input },
              { key: 'output', label: t('chart.series.output'), val: popover.outputTokens, tokens: popover.outputTokens, color: palette.output },
              { key: 'cacheRead', label: t('chart.series.cacheRead'), val: popover.cacheReadTokens, tokens: popover.cacheReadTokens, color: palette.cacheRead },
              { key: 'cacheWrite', label: t('chart.series.cacheWrite'), val: popover.cacheWriteTokens, tokens: popover.cacheWriteTokens, color: palette.cacheWrite },
            ];
        const denom = showCostBreakdown ? costBreakdownSum : popover.totalTokens;
        return (
          <div className="mt-2.5 border-t border-border/60 pt-2">
            <div className="mb-1 text-[10px] font-medium text-muted-foreground">
              {t(showCostBreakdown ? 'matrix.popover.costBreakdown' : 'matrix.popover.tokenBreakdown')}
            </div>
            <div className="flex h-1.5 w-full overflow-hidden rounded-full bg-track">
              {segments.map((seg) =>
                seg.val > 0 ? (
                  <div
                    key={seg.key}
                    className="h-full min-w-[3px]"
                    style={{
                      width: `${(seg.val / denom) * 100}%`,
                      backgroundColor: seg.color,
                    }}
                  />
                ) : null
              )}
            </div>
            <div className="mt-1.5 grid grid-cols-2 gap-x-2 gap-y-0.5 text-[10px] text-muted-foreground">
              {segments.map((seg) => (
                <div key={seg.key} className="flex items-center justify-between gap-1">
                  <span className="inline-flex min-w-0 items-center gap-1">
                    <span
                      className="h-1.5 w-1.5 shrink-0 rounded-full"
                      style={{ backgroundColor: seg.color }}
                    />
                    <span className="truncate">{seg.label}</span>
                  </span>
                  <span className="shrink-0 font-mono text-foreground tabular-nums">
                    {showCostBreakdown ? formatCost(seg.val) : formatTokens(seg.tokens)}
                  </span>
                </div>
              ))}
            </div>
          </div>
        );
      })()}

      {/* Three-Way Attribution Shares */}
      <div className="mt-2 flex flex-wrap items-center gap-x-2.5 gap-y-0.5 border-t border-border/60 pt-2 text-[10px] text-muted-foreground">
        <span>
          {t('matrix.popover.shareOfTool')}{' '}
          <strong className="font-mono font-semibold text-foreground tabular-nums">
            {formatShare(popover.shareOfTool)}
          </strong>
        </span>
        <span>
          {t(
            popover.isOther
              ? 'matrix.popover.shareOfColOther'
              : view === 'family'
                ? 'matrix.popover.shareOfColFamily'
                : 'matrix.popover.shareOfCol'
          )}{' '}
          <strong className="font-mono font-semibold text-foreground tabular-nums">
            {formatShare(popover.shareOfCol)}
          </strong>
        </span>
        <span>
          {t('matrix.popover.shareOfTotal')}{' '}
          <strong className="font-mono font-semibold text-foreground tabular-nums">
            {formatShare(popover.shareOfTotal)}
          </strong>
        </span>
      </div>

      {/* Sub-Models Breakdown (Other or Family multi-model cells) */}
      {(popover.isOther || popover.subModels.length > 1) && popover.subModels.length > 0 && (
        <div className="mt-2 border-t border-border/60 pt-2">
          <div className="mb-1 text-[10px] font-medium text-muted-foreground">
            {t('matrix.popover.subModels', { count: popover.subModels.length })}
          </div>
          <div className="space-y-1">
            {popover.subModels.slice(0, 5).map((sub) => (
              <div
                key={sub.model}
                className="flex items-center justify-between gap-2 text-[10px]"
              >
                <div className="flex min-w-0 items-center gap-1.5">
                  <span
                    className="h-1.5 w-1.5 shrink-0 rounded-full"
                    style={{ backgroundColor: sub.color }}
                  />
                  <span className="truncate font-mono text-foreground">{sub.model}</span>
                </div>
                <span className="shrink-0 font-mono text-muted-foreground tabular-nums">
                  {metric === 'cost'
                    ? formatAmount(sub.costUSD, sub.costUnavailable, sub.partialCost ?? false)
                    : metric === 'cache_rate'
                      ? sub.cacheHitRate !== null
                        ? formatPercent(sub.cacheHitRate)
                        : '—'
                      : formatTokens(sub.totalTokens)}
                </span>
              </div>
            ))}
            {popover.subModels.length > 5 && (
              <div className="text-[10px] text-muted-foreground">
                {t('matrix.popover.moreModels', { count: popover.subModels.length - 5 })}
              </div>
            )}
          </div>
        </div>
      )}
    </div>
  );
}
