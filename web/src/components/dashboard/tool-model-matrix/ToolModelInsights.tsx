import * as React from 'react';
import { useCurrency } from '@/contexts/CurrencyContext';
import { useI18n } from '@/contexts/I18nContext';
import type { MatrixInsights, MatrixMetric, MatrixView } from '@/lib/toolModelMatrix';
import { cn, formatPercent, formatTokens } from '@/lib/utils';
import { formatSharePercent, getMetricAccentClass } from './heatStyles';

export interface ToolModelInsightsProps {
  insights: MatrixInsights;
  view: MatrixView;
  metric: MatrixMetric;
  selectedTools: Set<string>;
  selectedModels: Set<string>;
  formatAmount: (costUSD: number, unavailable: boolean, partial: boolean) => string;
  onSelectToolModel?: (tool: string, models: string[], additive?: boolean) => void;
  onSelectModels?: (models: string[], additive?: boolean) => void;
}

export function ToolModelInsights({
  insights,
  view,
  metric,
  selectedTools,
  selectedModels,
  formatAmount,
  onSelectToolModel,
  onSelectModels,
}: ToolModelInsightsProps) {
  const { t } = useI18n();
  const { formatCost } = useCurrency();

  // Insight 1 switches to Top Cache Savings Pair in cache_rate mode when savings exist.
  const useTopSavingsInsight = metric === 'cache_rate' && Boolean(insights.topSavingsPair);
  const insight1Selected = React.useMemo(() => {
    const target = useTopSavingsInsight ? insights.topSavingsPair : insights.topPair;
    if (!target || target.models.length === 0) return false;
    return (
      selectedTools.has(target.tool) && target.models.every((m) => selectedModels.has(m))
    );
  }, [useTopSavingsInsight, insights.topSavingsPair, insights.topPair, selectedTools, selectedModels]);

  const insight2Selected = React.useMemo(() => {
    if (insights.cacheGap) {
      return (
        insights.cacheGap.models.length > 0 &&
        insights.cacheGap.models.every((m) => selectedModels.has(m))
      );
    }
    if (insights.bestCachePair) {
      return (
        selectedTools.has(insights.bestCachePair.tool) &&
        insights.bestCachePair.models.length > 0 &&
        insights.bestCachePair.models.every((m) => selectedModels.has(m))
      );
    }
    return false;
  }, [insights.cacheGap, insights.bestCachePair, selectedTools, selectedModels]);

  return (
    <div className="grid grid-cols-1 overflow-hidden rounded-lg border border-border/60 bg-muted/35 dark:bg-muted/45 md:grid-cols-3">
      {/* Insight 1: Top Cost / Token / Cache Savings Pair (clickable) */}
      {(() => {
        const target = useTopSavingsInsight ? insights.topSavingsPair : insights.topPair;
        const canClick = Boolean(target && onSelectToolModel && target.models.length > 0);
        return (
          <button
            type="button"
            disabled={!canClick}
            onClick={(e) => {
              if (!target || !onSelectToolModel) return;
              onSelectToolModel(
                target.tool,
                target.models,
                e.ctrlKey || e.metaKey || e.shiftKey
              );
            }}
            className={cn(
              'min-w-0 border-b border-border/50 px-3.5 py-2.5 text-left transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-border-strong md:border-b-0 md:border-r',
              canClick ? 'cursor-pointer hover:bg-muted/60' : 'cursor-default',
              insight1Selected && 'bg-emerald-500/10'
            )}
          >
            <div className="truncate text-[11px] font-medium text-muted-foreground/90">
              {t(
                useTopSavingsInsight
                  ? 'matrix.insight.topSavingsPair'
                  : metric === 'cost'
                    ? 'matrix.insight.topCostPair'
                    : 'matrix.insight.topTokenPair'
              )}
            </div>
            {useTopSavingsInsight && insights.topSavingsPair ? (
              <div className="mt-0.5 flex min-w-0 flex-wrap items-baseline gap-x-1.5 gap-y-0.5 font-mono text-xs font-semibold tabular-nums text-foreground">
                <span
                  className="min-w-0 truncate"
                  title={`${insights.topSavingsPair.tool} × ${insights.topSavingsPair.colLabel}`}
                >
                  {insights.topSavingsPair.tool} × {insights.topSavingsPair.colLabel}
                </span>
                <span className="shrink-0 text-[11px] font-medium text-emerald-700 dark:text-emerald-400">
                  {t('matrix.savedPrefix', {
                    amount: formatCost(insights.topSavingsPair.savingsUSD),
                  })}
                  {insights.topSavingsPair.cacheHitRate !== null &&
                    ` (${formatPercent(insights.topSavingsPair.cacheHitRate)})`}
                </span>
              </div>
            ) : insights.topPair ? (
              <div className="mt-0.5 flex min-w-0 flex-wrap items-baseline gap-x-1.5 gap-y-0.5 font-mono text-xs font-semibold tabular-nums text-foreground">
                <span
                  className="min-w-0 truncate"
                  title={`${insights.topPair.tool} × ${insights.topPair.colLabel}`}
                >
                  {insights.topPair.tool} × {insights.topPair.colLabel}
                </span>
                <span
                  className={cn(
                    'shrink-0 text-[11px] font-medium',
                    getMetricAccentClass(metric)
                  )}
                >
                  {metric === 'cost'
                    ? formatAmount(
                        insights.topPair.costUSD,
                        insights.topPair.costUnavailable,
                        insights.topPair.partialCost
                      )
                    : formatTokens(insights.topPair.totalTokens)}
                  {insights.topPair.share > 0 &&
                    ` (${formatSharePercent(insights.topPair.share)})`}
                </span>
              </div>
            ) : (
              <div className="mt-0.5 font-mono text-xs text-muted-foreground">—</div>
            )}
          </button>
        );
      })()}

      {/* Insight 2: Cross-Tool Cache Gap or Best Cache Pair (clickable) */}
      {(() => {
        const canClick = Boolean(
          (insights.cacheGap && onSelectModels && insights.cacheGap.models.length > 0) ||
            (insights.bestCachePair &&
              onSelectToolModel &&
              insights.bestCachePair.models.length > 0)
        );
        return (
          <button
            type="button"
            disabled={!canClick}
            onClick={(e) => {
              const additive = e.ctrlKey || e.metaKey || e.shiftKey;
              if (insights.cacheGap && onSelectModels) {
                onSelectModels(insights.cacheGap.models, additive);
              } else if (insights.bestCachePair && onSelectToolModel) {
                onSelectToolModel(
                  insights.bestCachePair.tool,
                  insights.bestCachePair.models,
                  additive
                );
              }
            }}
            className={cn(
              'min-w-0 border-b border-border/50 px-3.5 py-2.5 text-left transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-border-strong md:border-b-0 md:border-r',
              canClick ? 'cursor-pointer hover:bg-muted/60' : 'cursor-default',
              insight2Selected && 'bg-emerald-500/10'
            )}
          >
            {insights.cacheGap ? (
              <>
                <div className="truncate text-[11px] font-medium text-muted-foreground/90">
                  {t(
                    view === 'family'
                      ? 'matrix.insight.cacheGapFamily'
                      : 'matrix.insight.cacheGap',
                    { model: insights.cacheGap.colLabel }
                  )}
                </div>
                <div
                  className="mt-0.5 flex min-w-0 flex-wrap items-baseline gap-x-1.5 gap-y-0.5 font-mono text-xs font-semibold tabular-nums"
                  title={`${insights.cacheGap.bestTool} ${formatPercent(insights.cacheGap.bestRate)} vs ${insights.cacheGap.worstTool} ${formatPercent(insights.cacheGap.worstRate)}`}
                >
                  <span className="truncate text-foreground">
                    {insights.cacheGap.bestTool} {formatPercent(insights.cacheGap.bestRate)}
                  </span>
                  <span className="text-[11px] font-normal text-muted-foreground">vs</span>
                  <span className="truncate text-muted-foreground">
                    {insights.cacheGap.worstTool}{' '}
                    {formatPercent(insights.cacheGap.worstRate)}
                  </span>
                  <span className="shrink-0 rounded bg-emerald-500/10 px-1 py-0.25 text-[10px] font-semibold text-emerald-700 dark:text-emerald-400">
                    +{insights.cacheGap.diffPoints.toFixed(1)} pp
                  </span>
                </div>
              </>
            ) : (
              <>
                <div className="truncate text-[11px] font-medium text-muted-foreground/90">
                  {t('matrix.insight.bestCachePair')}
                </div>
                {insights.bestCachePair ? (
                  <div className="mt-0.5 flex min-w-0 flex-wrap items-baseline gap-x-1.5 gap-y-0.5 font-mono text-xs font-semibold tabular-nums">
                    <span
                      className="min-w-0 truncate text-foreground"
                      title={`${insights.bestCachePair.tool} × ${insights.bestCachePair.colLabel}`}
                    >
                      {insights.bestCachePair.tool} × {insights.bestCachePair.colLabel}
                    </span>
                    <span className="shrink-0 text-emerald-700 dark:text-emerald-400">
                      {formatPercent(insights.bestCachePair.rate)}
                    </span>
                  </div>
                ) : (
                  <div className="mt-0.5 font-mono text-xs text-muted-foreground">—</div>
                )}
              </>
            )}
          </button>
        );
      })()}

      {/* Insight 3: Active Pair Coverage */}
      <div className="min-w-0 px-3.5 py-2.5">
        <div className="truncate text-[11px] font-medium text-muted-foreground/90">
          {t('matrix.insight.coverage')}
        </div>
        <div className="mt-0.5 flex flex-wrap items-baseline gap-x-2 gap-y-0.5 font-mono text-xs font-semibold tabular-nums text-foreground">
          <span>{t('matrix.insight.pairCount', { count: insights.pairCount })}</span>
          <span className="text-[11px] font-normal text-muted-foreground">
            {t('matrix.insight.dimensions', {
              tools: insights.toolCount,
              models: insights.modelCount,
            })}
          </span>
        </div>
      </div>
    </div>
  );
}
