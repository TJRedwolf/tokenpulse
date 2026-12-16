import * as React from 'react';
import { ChevronDown, ChevronUp, Grid3x3 } from 'lucide-react';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card';
import { useCurrency } from '@/contexts/CurrencyContext';
import { useI18n } from '@/contexts/I18nContext';
import { useTheme } from '@/contexts/ThemeContext';
import { splitDimensionValues } from '@/lib/analyticsQuery';
import {
  buildToolModelMatrix,
  DEFAULT_MATRIX_MAX_ROWS,
  type MatrixCell,
  type MatrixColumn,
  type MatrixMetric,
  type MatrixView,
} from '@/lib/toolModelMatrix';
import { cn, formatPercent, formatTokens } from '@/lib/utils';
import type { ToolModelBreakdown } from '@/types/api';

interface ToolModelMatrixProps {
  items: ToolModelBreakdown[];
  selectedTool?: string;
  selectedModel?: string;
  onSelectToolModel?: (tool: string, models: string[], additive?: boolean) => void;
  onSelectTool?: (tool: string, additive?: boolean) => void;
  onSelectModels?: (models: string[], additive?: boolean) => void;
}

function getHeatBackground(
  metric: MatrixMetric,
  intensity: number,
  isDark: boolean,
  unavailable: boolean
): string | undefined {
  if (unavailable || intensity <= 0) return undefined;
  const clamped = Math.min(1, Math.max(0, intensity));
  if (metric === 'cost') {
    const alpha = isDark ? 0.08 + clamped * 0.28 : 0.06 + clamped * 0.22;
    return isDark
      ? `rgba(245, 158, 11, ${alpha.toFixed(3)})`
      : `rgba(217, 119, 6, ${alpha.toFixed(3)})`;
  }
  const alpha = isDark ? 0.08 + clamped * 0.28 : 0.06 + clamped * 0.22;
  return isDark
    ? `rgba(16, 185, 129, ${alpha.toFixed(3)})`
    : `rgba(5, 150, 105, ${alpha.toFixed(3)})`;
}

export function ToolModelMatrix({
  items,
  selectedTool,
  selectedModel,
  onSelectToolModel,
  onSelectTool,
  onSelectModels,
}: ToolModelMatrixProps) {
  const { theme } = useTheme();
  const { t } = useI18n();
  const { formatCost } = useCurrency();
  const isDark = theme === 'dark';

  const [view, setView] = React.useState<MatrixView>('model');
  const [metric, setMetric] = React.useState<MatrixMetric>('cost');
  const [showAllRows, setShowAllRows] = React.useState(false);
  const [scrollEl, setScrollEl] = React.useState<HTMLDivElement | null>(null);
  const [scrollEdge, setScrollEdge] = React.useState({ left: false, right: false });

  const selectedTools = React.useMemo(
    () => new Set(splitDimensionValues(selectedTool)),
    [selectedTool]
  );
  const selectedModels = React.useMemo(
    () => new Set(splitDimensionValues(selectedModel)),
    [selectedModel]
  );

  const matrix = React.useMemo(
    () => buildToolModelMatrix(items, { view, metric, isDark }),
    [items, view, metric, isDark]
  );

  const visibleRows = React.useMemo(
    () => (showAllRows ? matrix.rows : matrix.rows.slice(0, DEFAULT_MATRIX_MAX_ROWS)),
    [matrix.rows, showAllRows]
  );

  const updateScrollEdge = React.useCallback(() => {
    if (!scrollEl) return;
    const maxScroll = scrollEl.scrollWidth - scrollEl.clientWidth;
    if (maxScroll <= 2) {
      setScrollEdge({ left: false, right: false });
      return;
    }
    setScrollEdge({
      left: scrollEl.scrollLeft > 4,
      right: scrollEl.scrollLeft < maxScroll - 4,
    });
  }, [scrollEl]);

  React.useEffect(() => {
    if (!scrollEl) return;
    updateScrollEdge();
    const ro = new ResizeObserver(updateScrollEdge);
    ro.observe(scrollEl);
    return () => ro.disconnect();
  }, [scrollEl, updateScrollEdge]);

  React.useEffect(() => {
    updateScrollEdge();
  }, [visibleRows.length, matrix.columns.length, view, updateScrollEdge]);

  const formatAmount = React.useCallback(
    (costUSD: number, unavailable: boolean, partial: boolean): string => {
      if (unavailable) return '—';
      if (partial) return costUSD > 0 ? `≥${formatCost(costUSD)}` : '—';
      return formatCost(costUSD);
    },
    [formatCost]
  );

  const resolveColumnLabel = React.useCallback(
    (col: MatrixColumn): string =>
      col.isOther ? t('matrix.otherModels', { count: col.models.length }) : col.label,
    [t]
  );

  const formatCellPrimary = React.useCallback(
    (cell: MatrixCell): string => {
      if (metric === 'cost') {
        return formatAmount(cell.costUSD, cell.costUnavailable, cell.partialCost);
      }
      if (metric === 'cache_rate') {
        return cell.cacheHitRate !== null ? formatPercent(cell.cacheHitRate) : '—';
      }
      return formatTokens(cell.totalTokens);
    },
    [metric, formatAmount]
  );

  const formatCellSecondary = React.useCallback(
    (cell: MatrixCell): string => {
      if (metric === 'cost') {
        return formatTokens(cell.totalTokens);
      }
      if (metric === 'cache_rate') {
        return cell.cacheSavingsUSD > 0
          ? formatCost(cell.cacheSavingsUSD)
          : formatTokens(cell.totalTokens);
      }
      return formatAmount(cell.costUSD, cell.costUnavailable, cell.partialCost);
    },
    [metric, formatAmount, formatCost]
  );

  const buildCellTooltip = React.useCallback(
    (cell: MatrixCell, colLabel: string): string => {
      const costText = formatAmount(cell.costUSD, cell.costUnavailable, cell.partialCost);
      const cacheText = cell.cacheHitRate !== null ? formatPercent(cell.cacheHitRate) : '—';
      const shareText = `${(cell.shareOfTotal * 100).toFixed(1)}%`;
      const parts = [
        `${cell.tool} × ${colLabel}`,
        `${t('common.cost')}: ${costText}`,
        `${t('common.tokens')}: ${formatTokens(cell.totalTokens)}`,
        `${t('efficiency.colCacheRate')}: ${cacheText}`,
      ];
      if (cell.cacheSavingsUSD > 0) {
        parts.push(`${t('efficiency.colSavings')}: ${formatCost(cell.cacheSavingsUSD)}`);
      }
      parts.push(t('matrix.cellShare', { pct: shareText, count: cell.recordCount.toLocaleString() }));
      return parts.join('\n');
    },
    [formatAmount, formatCost, t]
  );

  const { insights } = matrix;
  const hasData = matrix.rows.length > 0 && matrix.columns.length > 0;

  return (
    <Card>
      <CardHeader className="flex flex-col gap-2.5 space-y-0 pb-3 sm:flex-row sm:items-center sm:justify-between">
        <div className="flex flex-wrap items-center gap-2">
          <Grid3x3 className="h-4 w-4 text-muted-foreground" />
          <CardTitle>{t('matrix.title')}</CardTitle>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <div className="inline-flex shrink-0 rounded-md border border-border bg-muted p-0.5 text-[11px]">
            {(['model', 'family'] as const).map((v) => (
              <button
                key={v}
                type="button"
                aria-pressed={view === v}
                onClick={() => setView(v)}
                className={cn(
                  'cursor-pointer rounded-sm px-2 py-0.5 font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong',
                  view === v
                    ? 'bg-card font-semibold text-foreground shadow-xs ring-1 ring-border/70 dark:ring-white/10'
                    : 'text-muted-foreground hover:text-foreground'
                )}
              >
                {t(v === 'model' ? 'chart.modelView.model' : 'chart.modelView.family')}
              </button>
            ))}
          </div>

          <div className="inline-flex shrink-0 rounded-md border border-border bg-muted p-0.5 text-[11px]">
            {(['cost', 'tokens', 'cache_rate'] as const).map((m) => (
              <button
                key={m}
                type="button"
                aria-pressed={metric === m}
                onClick={() => setMetric(m)}
                className={cn(
                  'cursor-pointer rounded-sm px-2 py-0.5 font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong',
                  metric === m
                    ? 'bg-card font-semibold text-foreground shadow-xs ring-1 ring-border/70 dark:ring-white/10'
                    : 'text-muted-foreground hover:text-foreground'
                )}
              >
                {t(
                  m === 'cost'
                    ? 'common.cost'
                    : m === 'tokens'
                      ? 'common.tokens'
                      : 'matrix.metric.cacheRate'
                )}
              </button>
            ))}
          </div>
        </div>
      </CardHeader>

      <CardContent className="space-y-4">
        {!hasData ? (
          <div className="flex h-[160px] items-center justify-center text-xs text-muted-foreground">
            {t('matrix.empty')}
          </div>
        ) : (
          <>
            {/* Embedded Insight Strip */}
            <div className="grid grid-cols-1 overflow-hidden rounded-lg border border-border/60 bg-muted/35 dark:bg-muted/45 md:grid-cols-3">
              {/* Insight 1: Top Pair */}
              <div className="min-w-0 border-b border-border/50 px-3.5 py-2.5 md:border-b-0 md:border-r">
                <div className="truncate text-[11px] font-medium text-muted-foreground/90">
                  {t(metric === 'cost' ? 'matrix.insight.topCostPair' : 'matrix.insight.topTokenPair')}
                </div>
                {insights.topPair ? (
                  <div className="mt-0.5 flex min-w-0 flex-wrap items-baseline gap-x-1.5 gap-y-0.5 font-mono text-xs font-semibold tabular-nums text-foreground">
                    <span
                      className="min-w-0 truncate"
                      title={`${insights.topPair.tool} × ${insights.topPair.colLabel}`}
                    >
                      {insights.topPair.tool} × {insights.topPair.colLabel}
                    </span>
                    <span className="shrink-0 text-[11px] font-medium text-amber-700 dark:text-amber-400">
                      {metric === 'cost'
                        ? formatAmount(
                            insights.topPair.costUSD,
                            insights.topPair.costUnavailable,
                            insights.topPair.partialCost
                          )
                        : formatTokens(insights.topPair.totalTokens)}
                      {insights.topPair.share > 0 && ` (${(insights.topPair.share * 100).toFixed(1)}%)`}
                    </span>
                  </div>
                ) : (
                  <div className="mt-0.5 font-mono text-xs text-muted-foreground">—</div>
                )}
              </div>

              {/* Insight 2: Cross-Tool Cache Gap or Best Cache Pair */}
              <div className="min-w-0 border-b border-border/50 px-3.5 py-2.5 md:border-b-0 md:border-r">
                {insights.cacheGap ? (
                  <>
                    <div className="truncate text-[11px] font-medium text-muted-foreground/90">
                      {t('matrix.insight.cacheGap', { model: insights.cacheGap.colLabel })}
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
                        {insights.cacheGap.worstTool} {formatPercent(insights.cacheGap.worstRate)}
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
              </div>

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

            {/* Mobile Card View (<sm) */}
            <div className="space-y-2.5 sm:hidden">
              {visibleRows.map((row) => {
                const toolSelected = selectedTools.has(row.tool);
                const activeCols = matrix.columns
                  .map((col) => ({ col, cell: row.cells[col.key] }))
                  .filter((entry): entry is { col: MatrixColumn; cell: MatrixCell } =>
                    Boolean(entry.cell)
                  )
                  .sort((a, b) =>
                    metric === 'cost'
                      ? (b.cell.costUnavailable ? -1 : b.cell.costUSD) -
                          (a.cell.costUnavailable ? -1 : a.cell.costUSD) ||
                        b.cell.totalTokens - a.cell.totalTokens
                      : metric === 'cache_rate'
                        ? (b.cell.cacheHitRate ?? -1) - (a.cell.cacheHitRate ?? -1)
                        : b.cell.totalTokens - a.cell.totalTokens
                  );

                return (
                  <div
                    key={row.tool}
                    className={cn(
                      'rounded-lg border border-border/70 bg-background/40 p-3',
                      toolSelected && 'border-emerald-500/45 bg-emerald-500/5'
                    )}
                  >
                    <div className="mb-2 flex items-center justify-between gap-2">
                      <button
                        type="button"
                        onClick={(e) =>
                          onSelectTool?.(row.tool, e.ctrlKey || e.metaKey || e.shiftKey)
                        }
                        className="truncate font-mono text-xs font-semibold text-foreground hover:underline"
                      >
                        {row.tool}
                      </button>
                      <span className="shrink-0 font-mono text-[11px] text-muted-foreground tabular-nums">
                        {metric === 'cost'
                          ? formatAmount(row.costUSD, row.costUnavailable, row.partialCost)
                          : metric === 'cache_rate'
                            ? row.cacheHitRate !== null
                              ? formatPercent(row.cacheHitRate)
                              : '—'
                            : formatTokens(row.totalTokens)}
                      </span>
                    </div>

                    <div className="grid grid-cols-2 gap-1.5">
                      {activeCols.map(({ col, cell }) => {
                        const colLabel = resolveColumnLabel(col);
                        const isCellSelected =
                          toolSelected &&
                          cell.models.length > 0 &&
                          cell.models.every((m) => selectedModels.has(m));
                        const unavailable =
                          (metric === 'cost' && cell.costUnavailable) ||
                          (metric === 'cache_rate' && cell.cacheHitRate === null);
                        const bg = getHeatBackground(metric, cell.intensity, isDark, unavailable);

                        return (
                          <button
                            key={col.key}
                            type="button"
                            aria-pressed={isCellSelected}
                            title={buildCellTooltip(cell, colLabel)}
                            onClick={(e) =>
                              onSelectToolModel?.(
                                row.tool,
                                cell.models,
                                e.ctrlKey || e.metaKey || e.shiftKey
                              )
                            }
                            style={bg ? { backgroundColor: bg } : undefined}
                            className={cn(
                              'flex min-w-0 cursor-pointer flex-col rounded-md border border-border/50 px-2 py-1.5 text-left transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong',
                              isCellSelected && 'border-emerald-500/70 ring-1 ring-emerald-500/50'
                            )}
                          >
                            <div className="flex items-center gap-1.5">
                              <span
                                className="h-2 w-2 shrink-0 rounded-full"
                                style={{ backgroundColor: col.color }}
                                aria-hidden="true"
                              />
                              <span className="truncate text-[11px] font-medium text-foreground">
                                {colLabel}
                              </span>
                            </div>
                            <div className="mt-1 flex items-baseline justify-between gap-1 font-mono tabular-nums">
                              <span className="text-xs font-semibold text-foreground">
                                {formatCellPrimary(cell)}
                              </span>
                              <span className="truncate text-[10px] text-muted-foreground">
                                {formatCellSecondary(cell)}
                              </span>
                            </div>
                          </button>
                        );
                      })}
                    </div>
                  </div>
                );
              })}
            </div>

            {/* Desktop Cross-Attribution Heatmap Matrix (sm+) */}
            <div className="relative hidden sm:block">
              {scrollEdge.right && (
                <div
                  aria-hidden="true"
                  className="pointer-events-none absolute inset-y-0 right-0 z-20 w-8 bg-gradient-to-l from-card via-card/75 to-transparent"
                />
              )}
              <div ref={setScrollEl} onScroll={updateScrollEdge} className="overflow-x-auto">
                <table className="w-full min-w-[640px] border-collapse text-left text-xs">
                  <thead>
                    <tr className="border-b border-border/80 bg-muted/25 text-[11px] font-medium text-muted-foreground">
                      <th
                        className={cn(
                          'sticky left-0 z-10 w-36 bg-card p-0 font-medium',
                          scrollEdge.left &&
                            'shadow-[4px_0_8px_-4px_rgba(0,0,0,0.18)] dark:shadow-[4px_0_10px_-4px_rgba(0,0,0,0.55)]'
                        )}
                      >
                        <div className="bg-muted/25 py-2 pl-2.5 pr-3">{t('efficiency.colTool')}</div>
                      </th>

                      {matrix.columns.map((col) => {
                        const colLabel = resolveColumnLabel(col);
                        const allSelected =
                          col.models.length > 0 && col.models.every((m) => selectedModels.has(m));
                        return (
                          <th key={col.key} className="min-w-[104px] px-1.5 py-2 text-center font-medium">
                            <button
                              type="button"
                              aria-pressed={allSelected}
                              title={
                                col.isOther
                                  ? `${colLabel}: ${col.models.join(', ')}`
                                  : colLabel
                              }
                              onClick={(e) =>
                                onSelectModels?.(
                                  col.models,
                                  e.ctrlKey || e.metaKey || e.shiftKey
                                )
                              }
                              className={cn(
                                'inline-flex max-w-[132px] cursor-pointer items-center gap-1.5 rounded px-1.5 py-0.5 transition-colors hover:bg-muted/70 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong',
                                allSelected && 'bg-emerald-500/10 text-foreground ring-1 ring-emerald-500/40'
                              )}
                            >
                              <span
                                className="h-2 w-2 shrink-0 rounded-full"
                                style={{ backgroundColor: col.color }}
                                aria-hidden="true"
                              />
                              <span className="truncate font-mono text-[11px]">{colLabel}</span>
                            </button>
                          </th>
                        );
                      })}

                      <th className="w-24 py-2 pl-2 pr-2.5 text-right font-medium">
                        {t('matrix.total')}
                      </th>
                    </tr>
                  </thead>

                  <tbody className="divide-y divide-border/50 font-mono tabular-nums">
                    {visibleRows.map((row) => {
                      const toolSelected = selectedTools.has(row.tool);
                      return (
                        <tr key={row.tool} className="group/row transition-colors hover:bg-muted/25">
                          <td
                            className={cn(
                              'sticky left-0 z-10 max-w-[168px] bg-card p-0 font-sans',
                              scrollEdge.left &&
                                'shadow-[4px_0_8px_-4px_rgba(0,0,0,0.18)] dark:shadow-[4px_0_10px_-4px_rgba(0,0,0,0.55)]'
                            )}
                          >
                            <span
                              aria-hidden="true"
                              className={cn(
                                'pointer-events-none absolute inset-0 transition-colors group-hover/row:bg-muted/25',
                                toolSelected && 'bg-emerald-500/10 group-hover/row:bg-emerald-500/15'
                              )}
                            />
                            <button
                              type="button"
                              aria-pressed={toolSelected}
                              onClick={(e) =>
                                onSelectTool?.(row.tool, e.ctrlKey || e.metaKey || e.shiftKey)
                              }
                              className="relative z-10 flex w-full cursor-pointer items-center py-2.5 pl-2.5 pr-3 text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-border-strong"
                              title={row.tool}
                            >
                              <span className="truncate font-mono text-xs font-medium text-foreground">
                                {row.tool}
                              </span>
                            </button>
                          </td>

                          {matrix.columns.map((col) => {
                            const cell = row.cells[col.key];
                            const colLabel = resolveColumnLabel(col);
                            if (!cell) {
                              return (
                                <td key={col.key} className="p-1 text-center text-muted-foreground/35">
                                  ·
                                </td>
                              );
                            }

                            const isCellSelected =
                              toolSelected &&
                              cell.models.length > 0 &&
                              cell.models.every((m) => selectedModels.has(m));
                            const unavailable =
                              (metric === 'cost' && cell.costUnavailable) ||
                              (metric === 'cache_rate' && cell.cacheHitRate === null);
                            const bg = getHeatBackground(metric, cell.intensity, isDark, unavailable);

                            return (
                              <td key={col.key} className="p-1">
                                <button
                                  type="button"
                                  aria-pressed={isCellSelected}
                                  title={buildCellTooltip(cell, colLabel)}
                                  onClick={(e) =>
                                    onSelectToolModel?.(
                                      row.tool,
                                      cell.models,
                                      e.ctrlKey || e.metaKey || e.shiftKey
                                    )
                                  }
                                  style={bg ? { backgroundColor: bg } : undefined}
                                  className={cn(
                                    'flex w-full cursor-pointer flex-col items-end rounded-md border border-transparent px-2 py-1.5 text-right transition-all hover:border-border-strong focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong',
                                    !bg && 'bg-muted/30 hover:bg-muted/50',
                                    isCellSelected &&
                                      'border-emerald-500/75 ring-1 ring-inset ring-emerald-500/60'
                                  )}
                                >
                                  <span className="text-xs font-semibold leading-tight text-foreground">
                                    {formatCellPrimary(cell)}
                                  </span>
                                  <span className="mt-0.5 text-[10px] leading-tight text-muted-foreground">
                                    {formatCellSecondary(cell)}
                                  </span>
                                </button>
                              </td>
                            );
                          })}

                          <td className="py-2 pl-2 pr-2.5 text-right">
                            <div className="text-xs font-semibold text-foreground">
                              {metric === 'cost'
                                ? formatAmount(row.costUSD, row.costUnavailable, row.partialCost)
                                : metric === 'cache_rate'
                                  ? row.cacheHitRate !== null
                                    ? formatPercent(row.cacheHitRate)
                                    : '—'
                                  : formatTokens(row.totalTokens)}
                            </div>
                            {metric !== 'cache_rate' && (
                              <div className="text-[10px] text-muted-foreground">
                                {metric === 'cost' && row.costUnavailable
                                  ? '—'
                                  : `${(row.shareOfTotal * 100).toFixed(1)}%`}
                              </div>
                            )}
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>

                  <tfoot>
                    <tr className="border-t border-border/80 bg-muted/20 font-mono text-[11px] tabular-nums">
                      <td
                        className={cn(
                          'sticky left-0 z-10 bg-card p-0 font-sans font-medium text-muted-foreground',
                          scrollEdge.left &&
                            'shadow-[4px_0_8px_-4px_rgba(0,0,0,0.18)] dark:shadow-[4px_0_10px_-4px_rgba(0,0,0,0.55)]'
                        )}
                      >
                        <div className="bg-muted/20 py-2 pl-2.5 pr-3">{t('matrix.total')}</div>
                      </td>
                      {matrix.columns.map((col) => (
                        <td key={col.key} className="px-2 py-2 text-right">
                          <div className="font-medium text-foreground">
                            {metric === 'cost'
                              ? formatAmount(col.costUSD, col.costUnavailable, col.partialCost)
                              : metric === 'cache_rate'
                                ? col.cacheHitRate !== null
                                  ? formatPercent(col.cacheHitRate)
                                  : '—'
                                : formatTokens(col.totalTokens)}
                          </div>
                          {metric !== 'cache_rate' && (
                            <div className="text-[10px] text-muted-foreground">
                              {metric === 'cost' && col.costUnavailable
                                ? '—'
                                : `${(col.shareOfTotal * 100).toFixed(1)}%`}
                            </div>
                          )}
                        </td>
                      ))}
                      <td className="py-2 pl-2 pr-2.5 text-right font-semibold text-foreground">
                        {metric === 'cost'
                          ? formatAmount(
                              matrix.totalCostUSD,
                              matrix.totalCostUnavailable,
                              matrix.totalPartialCost
                            )
                          : metric === 'cache_rate'
                            ? matrix.totalCacheHitRate !== null
                              ? formatPercent(matrix.totalCacheHitRate)
                              : '—'
                            : formatTokens(matrix.totalTokens)}
                      </td>
                    </tr>
                  </tfoot>
                </table>
              </div>
            </div>

            {matrix.rows.length > DEFAULT_MATRIX_MAX_ROWS && (
              <button
                type="button"
                onClick={() => setShowAllRows((prev) => !prev)}
                className="inline-flex w-full cursor-pointer items-center justify-center gap-1 rounded-md border border-transparent py-1.5 text-[11px] font-medium text-muted-foreground transition-colors hover:border-border/60 hover:bg-muted/50 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong"
              >
                {showAllRows ? (
                  <>
                    <ChevronUp className="h-3.5 w-3.5" />
                    <span>{t('chart.showLessModels')}</span>
                  </>
                ) : (
                  <>
                    <ChevronDown className="h-3.5 w-3.5" />
                    <span>{t('matrix.showAllTools', { count: matrix.rows.length })}</span>
                  </>
                )}
              </button>
            )}

            <p className="text-[11px] text-muted-foreground">{t('matrix.hint')}</p>
          </>
        )}
      </CardContent>
    </Card>
  );
}
