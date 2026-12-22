import { Check, ChevronDown, ChevronUp } from 'lucide-react';
import { ModelIcon, ToolIcon } from '@/components/icons/BrandIcon';
import { useI18n } from '@/contexts/I18nContext';
import {
  DEFAULT_MATRIX_RANKING_ROWS,
  MATRIX_OTHER_KEY,
  type MatrixCell,
  type MatrixMetric,
  type MatrixRankedPair,
} from '@/lib/toolModelMatrix';
import { cn } from '@/lib/utils';
import {
  formatSharePercent,
  getMetricTierBarClass,
  getMetricValueTextClass,
} from './heatStyles';

export interface ToolModelRankingViewProps {
  visiblePairs: MatrixRankedPair[];
  totalPairsCount: number;
  showAllPairs: boolean;
  onToggleShowAllPairs: () => void;
  metric: MatrixMetric;
  selectedTools: Set<string>;
  selectedModels: Set<string>;
  formatCellPrimary: (
    cell: Pick<MatrixCell, 'costUSD' | 'costUnavailable' | 'partialCost' | 'cacheHitRate' | 'totalTokens'>
  ) => string;
  formatCellSecondary: (
    cell: Pick<
      MatrixCell,
      'costUSD' | 'costUnavailable' | 'partialCost' | 'cacheSavingsUSD' | 'totalTokens'
    >
  ) => string;
  onOpenPairPopover: (el: HTMLElement, pair: MatrixRankedPair) => void;
  onClosePopover: () => void;
  onSelectToolModel?: (tool: string, models: string[], additive?: boolean) => void;
}

export function ToolModelRankingView({
  visiblePairs,
  totalPairsCount,
  showAllPairs,
  onToggleShowAllPairs,
  metric,
  selectedTools,
  selectedModels,
  formatCellPrimary,
  formatCellSecondary,
  onOpenPairPopover,
  onClosePopover,
  onSelectToolModel,
}: ToolModelRankingViewProps) {
  const { t } = useI18n();

  return (
    <div className="space-y-2">
      <div className="space-y-1.5">
        {visiblePairs.map((pair, idx) => {
          const isSelected =
            selectedTools.has(pair.tool) &&
            pair.models.length > 0 &&
            pair.models.every((m) => selectedModels.has(m));
          const barPct =
            pair.intensity > 0 ? Math.max(4, Math.round(pair.intensity * 100)) : 0;

          return (
            <button
              key={pair.key}
              type="button"
              aria-pressed={isSelected}
              onMouseEnter={(e) => onOpenPairPopover(e.currentTarget, pair)}
              onFocus={(e) => onOpenPairPopover(e.currentTarget, pair)}
              onMouseLeave={onClosePopover}
              onBlur={onClosePopover}
              onClick={(e) =>
                onSelectToolModel?.(
                  pair.tool,
                  pair.models,
                  e.ctrlKey || e.metaKey || e.shiftKey
                )
              }
              className={cn(
                'group flex w-full cursor-pointer flex-col gap-1.5 rounded-lg border border-border/60 bg-background/40 px-3 py-2 text-left transition-colors hover:border-border-strong hover:bg-muted/35 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong sm:flex-row sm:items-center sm:gap-3',
                isSelected &&
                  'border-foreground/70 bg-foreground/[0.06] ring-1 ring-foreground/50'
              )}
            >
              {/* Rank + Tool x Model */}
              <div className="flex min-w-0 flex-1 items-center gap-2">
                <span className="inline-flex w-5 shrink-0 items-center font-mono text-[11px] text-muted-foreground tabular-nums">
                  {isSelected ? (
                    <span className="inline-flex h-4 w-4 items-center justify-center rounded-full bg-foreground text-background">
                      <Check className="h-2.5 w-2.5 stroke-[3]" aria-hidden="true" />
                    </span>
                  ) : (
                    `#${idx + 1}`
                  )}
                </span>
                <span className="inline-flex shrink-0 items-center gap-1.5 rounded bg-muted/80 px-1.5 py-0.5 font-mono text-[11px] font-medium text-foreground">
                  <ToolIcon tool={pair.tool} className="h-3.5 w-3.5" />
                  <span>{pair.tool}</span>
                </span>
                <span className="shrink-0 text-[11px] text-muted-foreground">×</span>
                {pair.colKey === MATRIX_OTHER_KEY ? (
                  <span
                    className="h-2 w-2 shrink-0 rounded-full"
                    style={{ backgroundColor: pair.color }}
                    aria-hidden="true"
                  />
                ) : (
                  <ModelIcon model={pair.colKey} className="h-3.5 w-3.5" />
                )}
                <span
                  className="min-w-0 truncate font-mono text-xs font-medium text-foreground"
                  title={pair.colLabel}
                >
                  {pair.colLabel}
                </span>
              </div>

              {/* Proportional Bar (sm+) */}
              <div className="hidden w-36 shrink-0 items-center gap-2 md:flex lg:w-44">
                <div className="h-2 flex-1 overflow-hidden rounded-full bg-track">
                  {barPct > 0 && (
                    <div
                      className={cn(
                        'h-full rounded-full transition-all',
                        getMetricTierBarClass(metric, pair.intensity, pair.cacheHitRate)
                      )}
                      style={{
                        width: `${
                          metric === 'cache_rate' && pair.cacheHitRate !== null
                            ? Math.max(4, Math.round(pair.cacheHitRate * 100))
                            : barPct
                        }%`,
                      }}
                    />
                  )}
                </div>
                {metric !== 'cache_rate' && (
                  <span className="w-10 shrink-0 text-right font-mono text-[10px] text-muted-foreground tabular-nums">
                    {formatSharePercent(pair.shareOfTotal)}
                  </span>
                )}
              </div>

              {/* Primary & Secondary Metrics */}
              <div className="flex items-baseline justify-between gap-3 pl-7 font-mono tabular-nums sm:w-44 sm:shrink-0 sm:justify-end sm:pl-0">
                <span
                  className={cn(
                    'text-xs font-semibold',
                    getMetricValueTextClass(
                      metric,
                      pair.intensity,
                      (metric === 'cost' && pair.costUnavailable) ||
                        (metric === 'cache_rate' && pair.cacheHitRate === null),
                      pair.cacheHitRate
                    )
                  )}
                >
                  {formatCellPrimary(pair)}
                </span>
                <span
                  className={cn(
                    'text-[11px]',
                    metric === 'cache_rate' && pair.cacheSavingsUSD > 0
                      ? 'text-emerald-700 dark:text-emerald-400'
                      : 'text-muted-foreground'
                  )}
                >
                  {formatCellSecondary(pair)}
                </span>
              </div>
            </button>
          );
        })}
      </div>

      {totalPairsCount > DEFAULT_MATRIX_RANKING_ROWS && (
        <button
          type="button"
          onClick={onToggleShowAllPairs}
          className="inline-flex w-full cursor-pointer items-center justify-center gap-1 rounded-md border border-transparent py-1.5 text-[11px] font-medium text-muted-foreground transition-colors hover:border-border/60 hover:bg-muted/50 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong"
        >
          {showAllPairs ? (
            <>
              <ChevronUp className="h-3.5 w-3.5" />
              <span>{t('chart.showLessModels')}</span>
            </>
          ) : (
            <>
              <ChevronDown className="h-3.5 w-3.5" />
              <span>{t('matrix.showAllPairs', { count: totalPairsCount })}</span>
            </>
          )}
        </button>
      )}
    </div>
  );
}
