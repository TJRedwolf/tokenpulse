import * as React from 'react';
import { ModelIcon, ToolIcon } from '@/components/icons/BrandIcon';
import { useCurrency } from '@/contexts/CurrencyContext';
import { useI18n } from '@/contexts/I18nContext';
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
          {popover.costPerMillion !== null && (
            <div className="text-[10px] text-muted-foreground">
              {t('matrix.popover.costPerM')}: {formatCost(popover.costPerMillion)} / 1M
            </div>
          )}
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

      {/* Token Breakdown Mini Stacked Bar */}
      {popover.totalTokens > 0 && (
        <div className="mt-2.5 border-t border-border/60 pt-2">
          <div className="mb-1 text-[10px] font-medium text-muted-foreground">
            {t('matrix.popover.tokenBreakdown')}
          </div>
          <div className="flex h-1.5 w-full overflow-hidden rounded-full bg-track">
            {popover.inputTokens > 0 && (
              <div
                className="h-full bg-blue-500"
                style={{ width: `${(popover.inputTokens / popover.totalTokens) * 100}%` }}
              />
            )}
            {popover.outputTokens > 0 && (
              <div
                className="h-full bg-violet-500"
                style={{ width: `${(popover.outputTokens / popover.totalTokens) * 100}%` }}
              />
            )}
            {popover.cacheReadTokens > 0 && (
              <div
                className="h-full bg-emerald-500"
                style={{ width: `${(popover.cacheReadTokens / popover.totalTokens) * 100}%` }}
              />
            )}
            {popover.cacheWriteTokens > 0 && (
              <div
                className="h-full bg-amber-500"
                style={{ width: `${(popover.cacheWriteTokens / popover.totalTokens) * 100}%` }}
              />
            )}
          </div>
          <div className="mt-1.5 grid grid-cols-2 gap-x-2 gap-y-0.5 text-[10px] text-muted-foreground">
            <div className="flex items-center justify-between gap-1">
              <span className="inline-flex items-center gap-1">
                <span className="h-1.5 w-1.5 rounded-full bg-blue-500" />
                {t('chart.series.input')}
              </span>
              <span className="font-mono text-foreground tabular-nums">
                {formatTokens(popover.inputTokens)}
              </span>
            </div>
            <div className="flex items-center justify-between gap-1">
              <span className="inline-flex items-center gap-1">
                <span className="h-1.5 w-1.5 rounded-full bg-violet-500" />
                {t('chart.series.output')}
              </span>
              <span className="font-mono text-foreground tabular-nums">
                {formatTokens(popover.outputTokens)}
              </span>
            </div>
            <div className="flex items-center justify-between gap-1">
              <span className="inline-flex items-center gap-1">
                <span className="h-1.5 w-1.5 rounded-full bg-emerald-500" />
                {t('chart.series.cacheRead')}
              </span>
              <span className="font-mono text-foreground tabular-nums">
                {formatTokens(popover.cacheReadTokens)}
              </span>
            </div>
            <div className="flex items-center justify-between gap-1">
              <span className="inline-flex items-center gap-1">
                <span className="h-1.5 w-1.5 rounded-full bg-amber-500" />
                {t('chart.series.cacheWrite')}
              </span>
              <span className="font-mono text-foreground tabular-nums">
                {formatTokens(popover.cacheWriteTokens)}
              </span>
            </div>
          </div>
        </div>
      )}

      {/* Three-Way Attribution Shares */}
      <div className="mt-2 flex flex-wrap items-center gap-x-2.5 gap-y-0.5 border-t border-border/60 pt-2 text-[10px] text-muted-foreground">
        <span>
          {t('matrix.popover.shareOfTool')}{' '}
          <strong className="font-mono font-semibold text-foreground tabular-nums">
            {formatSharePercent(popover.shareOfTool)}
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
            {formatSharePercent(popover.shareOfCol)}
          </strong>
        </span>
        <span>
          {t('matrix.popover.shareOfTotal')}{' '}
          <strong className="font-mono font-semibold text-foreground tabular-nums">
            {formatSharePercent(popover.shareOfTotal)}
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
                    ? sub.costUnavailable
                      ? '—'
                      : formatCost(sub.costUSD)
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
