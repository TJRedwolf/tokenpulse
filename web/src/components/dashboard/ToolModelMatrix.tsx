import * as React from 'react';
import {
  ChevronDown,
  Columns3,
  Filter,
  Grid3x3,
  LayoutGrid,
  ListOrdered,
} from 'lucide-react';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card';
import {
  SmoothHeight,
  useSmoothTableCollapse,
} from '@/components/ui/smooth-height';
import { useCurrency } from '@/contexts/CurrencyContext';
import { useI18n } from '@/contexts/I18nContext';
import { useTheme } from '@/contexts/ThemeContext';
import { useMediaQuery } from '@/hooks/useMediaQuery';
import { canonicalFilterModel, modelFilterValues, splitDimensionValues } from '@/lib/analyticsQuery';
import {
  buildToolModelMatrix,
  DEFAULT_MATRIX_MAX_COLS,
  DEFAULT_MATRIX_MAX_ROWS,
  DEFAULT_MATRIX_MIN_RECORDS,
  DEFAULT_MATRIX_MIN_TOKENS,
  DEFAULT_MATRIX_THRESHOLD_MODE,
  MATRIX_MIN_RECORDS_OPTIONS,
  MATRIX_MIN_TOKENS_OPTIONS,
  type MatrixCell,
  type MatrixColumn,
  type MatrixDisplayMode,
  type MatrixMetric,
  type MatrixRankedPair,
  type MatrixThresholdMode,
  type MatrixView,
} from '@/lib/toolModelMatrix';
import { cn, formatPercent, formatTokens } from '@/lib/utils';
import type { ToolModelBreakdown } from '@/types/api';
import {
  CACHE_RATE_TIER_LABELS,
  formatThresholdOption,
  getHeatStyle,
} from './tool-model-matrix/heatStyles';
import { ToolModelInsights } from './tool-model-matrix/ToolModelInsights';
import { ToolModelMatrixTable } from './tool-model-matrix/ToolModelMatrixTable';
import { ToolModelMobileCards } from './tool-model-matrix/ToolModelMobileCards';
import { ToolModelPopover, type PopoverTarget } from './tool-model-matrix/ToolModelPopover';
import { ToolModelRankingView } from './tool-model-matrix/ToolModelRankingView';

interface ToolModelMatrixProps {
  items: ToolModelBreakdown[];
  selectedTool?: string;
  selectedModel?: string;
  onSelectToolModel?: (tool: string, models: string[], additive?: boolean) => void;
  onSelectTool?: (tool: string, additive?: boolean) => void;
  onSelectModels?: (models: string[], additive?: boolean) => void;
}

// Keep one entry per normalized model for limit checks while matching display names.
class SelectedModels extends Set<string> {
  override has(model: string): boolean {
    return super.has(canonicalFilterModel(model));
  }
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

  const [displayMode, setDisplayMode] = React.useState<MatrixDisplayMode>('matrix');
  const [view, setView] = React.useState<MatrixView>('model');
  const [metric, setMetric] = React.useState<MatrixMetric>('cost');
  const [thresholdMode, setThresholdMode] = React.useState<MatrixThresholdMode>(
    DEFAULT_MATRIX_THRESHOLD_MODE
  );
  const [minThreshold, setMinThreshold] = React.useState<number>(DEFAULT_MATRIX_MIN_TOKENS);
  const [expandAllCols, setExpandAllCols] = React.useState(false);
  const [showAllRows, setShowAllRows] = React.useState(false);
  const [showAllPairs, setShowAllPairs] = React.useState(false);
  const toggleRowsBtnRef = React.useRef<HTMLButtonElement | null>(null);
  const [scrollEl, setScrollEl] = React.useState<HTMLDivElement | null>(null);
  const [scrollEdge, setScrollEdge] = React.useState({ left: false, right: false });
  const [hoveredMatrix, setHoveredMatrix] = React.useState<{ tool: string; colKey: string } | null>(
    null
  );
  const [popover, setPopover] = React.useState<PopoverTarget | null>(null);
  const isDesktop = useMediaQuery('(min-width: 640px)');

  const selectedTools = React.useMemo(
    () => new Set(splitDimensionValues(selectedTool)),
    [selectedTool]
  );
  const selectedModels = React.useMemo(
    () => new SelectedModels(modelFilterValues([selectedModel ?? '']) ?? []),
    [selectedModel]
  );

  const matrix = React.useMemo(
    () =>
      buildToolModelMatrix(items, {
        view,
        metric,
        isDark,
        expandAllCols,
        thresholdMode,
        minThreshold,
      }),
    [items, view, metric, isDark, expandAllCols, thresholdMode, minThreshold]
  );

  const matrixTransitionKey = `${displayMode}:${view}:${thresholdMode}:${minThreshold}`;
  const { containerRef: matrixTableCollapseRef, renderedCount: renderedRowCount } =
    useSmoothTableCollapse(
      showAllRows,
      DEFAULT_MATRIX_MAX_ROWS,
      matrix.rows.length,
      { resetKey: matrixTransitionKey, anchorRef: toggleRowsBtnRef }
    );

  const visibleRows = React.useMemo(
    () => matrix.rows.slice(0, renderedRowCount),
    [matrix.rows, renderedRowCount]
  );

  const handleToggleShowAllRows = React.useCallback(() => {
    setShowAllRows((prev) => !prev);
  }, []);

  const handleToggleShowAllPairs = React.useCallback(() => {
    setShowAllPairs((prev) => !prev);
  }, []);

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
  }, [
    visibleRows.length,
    matrix.columns.length,
    view,
    displayMode,
    expandAllCols,
    thresholdMode,
    minThreshold,
    updateScrollEdge,
  ]);

  // Dismiss floating popover on viewport scroll or resize so it never drifts from its anchor.
  React.useEffect(() => {
    if (!popover) return;
    const clear = () => {
      setPopover(null);
      setHoveredMatrix(null);
    };
    window.addEventListener('scroll', clear, true);
    window.addEventListener('resize', clear);
    return () => {
      window.removeEventListener('scroll', clear, true);
      window.removeEventListener('resize', clear);
    };
  }, [popover]);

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
    (cell: Pick<MatrixCell, 'costUSD' | 'costUnavailable' | 'partialCost' | 'cacheHitRate' | 'totalTokens'>): string => {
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
    (
      cell: Pick<
        MatrixCell,
        'costUSD' | 'costUnavailable' | 'partialCost' | 'cacheSavingsUSD' | 'totalTokens'
      >
    ): string => {
      if (metric === 'cost') {
        return formatTokens(cell.totalTokens);
      }
      if (metric === 'cache_rate') {
        return cell.cacheSavingsUSD > 0
          ? t('matrix.savedPrefix', { amount: formatCost(cell.cacheSavingsUSD) })
          : formatTokens(cell.totalTokens);
      }
      return formatAmount(cell.costUSD, cell.costUnavailable, cell.partialCost);
    },
    [metric, formatAmount, formatCost, t]
  );

  const formatHeatStopLabel = React.useCallback(
    (value: number, idx: number): string => {
      if (metric === 'cost') return formatCost(value);
      if (metric === 'cache_rate') return CACHE_RATE_TIER_LABELS[idx] ?? formatPercent(value);
      return formatTokens(Math.round(value));
    },
    [metric, formatCost]
  );

  const openCellPopover = React.useCallback(
    (el: HTMLElement, cell: MatrixCell, col: MatrixColumn, colLabel: string) => {
      const rect = el.getBoundingClientRect();
      setHoveredMatrix({ tool: cell.tool, colKey: col.key });
      setPopover({
        tool: cell.tool,
        colKey: col.key,
        colLabel,
        color: col.color,
        isOther: col.isOther,
        exceedsFilterLimit: col.isOther && modelFilterValues(cell.models) === null,
        inputTokens: cell.inputTokens,
        outputTokens: cell.outputTokens,
        cacheReadTokens: cell.cacheReadTokens,
        cacheWriteTokens: cell.cacheWriteTokens,
        totalTokens: cell.totalTokens,
        costUSD: cell.costUSD,
        inputCostUSD: cell.inputCostUSD,
        outputCostUSD: cell.outputCostUSD,
        cacheReadCostUSD: cell.cacheReadCostUSD,
        cacheWriteCostUSD: cell.cacheWriteCostUSD,
        costUnavailable: cell.costUnavailable,
        partialCost: cell.partialCost,
        costPerMillion: cell.costPerMillion,
        cacheHitRate: cell.cacheHitRate,
        cacheSavingsUSD: cell.cacheSavingsUSD,
        recordCount: cell.recordCount,
        shareOfTool: cell.shareOfRow,
        shareOfCol: cell.shareOfCol,
        shareOfTotal: cell.shareOfTotal,
        subModels: cell.subModels,
        rect: { left: rect.left, top: rect.top, bottom: rect.bottom, width: rect.width },
      });
    },
    []
  );

  const openPairPopover = React.useCallback((el: HTMLElement, pair: MatrixRankedPair) => {
    const rect = el.getBoundingClientRect();
    setPopover({
      tool: pair.tool,
      colKey: pair.colKey,
      colLabel: pair.colLabel,
      color: pair.color,
      isOther: false,
      exceedsFilterLimit: false,
      inputTokens: pair.inputTokens,
      outputTokens: pair.outputTokens,
      cacheReadTokens: pair.cacheReadTokens,
      cacheWriteTokens: pair.cacheWriteTokens,
      totalTokens: pair.totalTokens,
      costUSD: pair.costUSD,
      inputCostUSD: pair.inputCostUSD,
      outputCostUSD: pair.outputCostUSD,
      cacheReadCostUSD: pair.cacheReadCostUSD,
      cacheWriteCostUSD: pair.cacheWriteCostUSD,
      costUnavailable: pair.costUnavailable,
      partialCost: pair.partialCost,
      costPerMillion: pair.costPerMillion,
      cacheHitRate: pair.cacheHitRate,
      cacheSavingsUSD: pair.cacheSavingsUSD,
      recordCount: pair.recordCount,
      shareOfTool: pair.shareOfTool,
      shareOfCol: pair.shareOfCol,
      shareOfTotal: pair.shareOfTotal,
      subModels: pair.subModels,
      rect: { left: rect.left, top: rect.top, bottom: rect.bottom, width: rect.width },
    });
  }, []);

  const closePopover = React.useCallback(() => {
    setPopover(null);
    setHoveredMatrix(null);
  }, []);

  const handleModelClick = React.useCallback(
    (models: string[], additive?: boolean, tool?: string, isOther = false) => {
      const normalized = modelFilterValues(models, additive ? selectedModels : undefined);
      if (!normalized) {
        if (isOther && modelFilterValues(models) === null) setExpandAllCols(true);
        closePopover();
        return;
      }
      if (!normalized.length) return;
      if (tool === undefined) onSelectModels?.(normalized, additive);
      else onSelectToolModel?.(tool, normalized, additive);
    },
    [selectedModels, onSelectModels, onSelectToolModel, closePopover]
  );

  const handleCellClick = React.useCallback(
    (tool: string, models: string[], isOtherCol: boolean, e: React.MouseEvent) => {
      handleModelClick(models, e.ctrlKey || e.metaKey || e.shiftKey, tool, isOtherCol);
    },
    [handleModelClick]
  );

  const handleColumnClick = React.useCallback(
    (col: MatrixColumn, e: React.MouseEvent) => {
      handleModelClick(col.models, e.ctrlKey || e.metaKey || e.shiftKey, undefined, col.isOther);
    },
    [handleModelClick]
  );

  const { insights, minorFilter } = matrix;
  const hasData = matrix.rows.length > 0 && matrix.columns.length > 0;
  const thresholdOptions =
    thresholdMode === 'records' ? MATRIX_MIN_RECORDS_OPTIONS : MATRIX_MIN_TOKENS_OPTIONS;
  const tableWidthStyle = React.useMemo<React.CSSProperties>(() => {
    const fixedChrome = 132 + 88;
    const minCol = expandAllCols ? 136 : 118;
    const maxCol = 220;
    return {
      minWidth: `${fixedChrome + matrix.columns.length * minCol}px`,
      maxWidth: `${fixedChrome + matrix.columns.length * maxCol}px`,
    };
  }, [matrix.columns.length, expandAllCols]);

  return (
    <Card>
      <CardHeader className="flex flex-col gap-2.5 space-y-0 pb-3 sm:flex-row sm:items-center sm:justify-between">
        <div className="flex flex-wrap items-center gap-2.5">
          <div className="flex items-center gap-2">
            <Grid3x3 className="h-4 w-4 text-muted-foreground" />
            <CardTitle>{t('matrix.title')}</CardTitle>
          </div>

          {/* Display Mode: Matrix vs Ranking */}
          <div className="inline-flex shrink-0 rounded-md border border-border bg-muted p-0.5 text-[11px]">
            {(
              [
                { key: 'matrix', icon: LayoutGrid, labelKey: 'matrix.mode.matrix' },
                { key: 'ranking', icon: ListOrdered, labelKey: 'matrix.mode.ranking' },
              ] as const
            ).map(({ key, icon: Icon, labelKey }) => (
              <button
                key={key}
                type="button"
                aria-pressed={displayMode === key}
                onClick={() => {
                  setDisplayMode(key);
                  closePopover();
                }}
                className={cn(
                  'inline-flex cursor-pointer items-center gap-1 rounded-sm px-2 py-0.5 font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong',
                  displayMode === key
                    ? 'bg-card font-semibold text-foreground shadow-xs ring-1 ring-border/70 dark:ring-white/10'
                    : 'text-muted-foreground hover:text-foreground'
                )}
              >
                <Icon className="h-3 w-3" aria-hidden="true" />
                <span>{t(labelKey)}</span>
              </button>
            ))}
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <div className="inline-flex shrink-0 rounded-md border border-border bg-muted p-0.5 text-[11px]">
            {(['model', 'family'] as const).map((v) => (
              <button
                key={v}
                type="button"
                aria-pressed={view === v}
                onClick={() => {
                  setView(v);
                  closePopover();
                }}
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
                onClick={() => {
                  setMetric(m);
                  closePopover();
                }}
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

      <CardContent className="space-y-3.5">
        {!hasData ? (
          <div className="flex h-[160px] items-center justify-center text-xs text-muted-foreground">
            {t('matrix.empty')}
          </div>
        ) : (
          <>
            {/* Interactive Embedded Insight Strip */}
            <ToolModelInsights
              insights={insights}
              view={view}
              metric={metric}
              selectedTools={selectedTools}
              selectedModels={selectedModels}
              formatAmount={formatAmount}
              onSelectToolModel={onSelectToolModel && ((tool, models, additive) =>
                handleModelClick(models, additive, tool))}
              onSelectModels={onSelectModels && handleModelClick}
            />

            {/* Secondary Toolbar: Threshold Filter, Expand All Models & Heat Scale Legend */}
            <div className="flex min-h-[26px] flex-wrap items-center justify-between gap-2 text-[11px]">
              <div className="flex flex-wrap items-center gap-2">
                {/* Statistical Absolute Volume Threshold (Tokens or Records) */}
                <div className="flex flex-wrap items-center gap-1.5">
                  <span className="inline-flex items-center gap-1 text-muted-foreground">
                    <Filter className="h-3 w-3" aria-hidden="true" />
                    <span>{t('matrix.threshold.label')}</span>
                  </span>
                  <div className="inline-flex shrink-0 rounded-md border border-border bg-muted/70 p-0.5">
                    {(['tokens', 'records'] as const).map((mode) => (
                      <button
                        key={mode}
                        type="button"
                        aria-pressed={thresholdMode === mode}
                        onClick={() => {
                          if (thresholdMode === mode) return;
                          setThresholdMode(mode);
                          setMinThreshold((prev) =>
                            prev === 0
                              ? 0
                              : mode === 'records'
                                ? DEFAULT_MATRIX_MIN_RECORDS
                                : DEFAULT_MATRIX_MIN_TOKENS
                          );
                          closePopover();
                        }}
                        className={cn(
                          'cursor-pointer rounded-sm px-1.5 py-0.5 text-[10px] font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong',
                          thresholdMode === mode
                            ? 'bg-card font-semibold text-foreground shadow-xs ring-1 ring-border/70 dark:ring-white/10'
                            : 'text-muted-foreground hover:text-foreground'
                        )}
                      >
                        {t(
                          mode === 'tokens'
                            ? 'matrix.threshold.modeTokens'
                            : 'matrix.threshold.modeRecords'
                        )}
                      </button>
                    ))}
                  </div>
                  <div className="inline-flex shrink-0 rounded-md border border-border bg-muted/70 p-0.5">
                    {thresholdOptions.map((opt) => (
                      <button
                        key={opt}
                        type="button"
                        aria-pressed={minThreshold === opt}
                        onClick={() => {
                          setMinThreshold(opt);
                          closePopover();
                        }}
                        className={cn(
                          'cursor-pointer rounded-sm px-1.5 py-0.5 font-mono text-[10px] font-medium tabular-nums transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong',
                          minThreshold === opt
                            ? 'bg-card font-semibold text-foreground shadow-xs ring-1 ring-border/70 dark:ring-white/10'
                            : 'text-muted-foreground hover:text-foreground'
                        )}
                      >
                        {formatThresholdOption(thresholdMode, opt, t('matrix.threshold.all'), (c) =>
                          t('matrix.threshold.recordsUnit', { count: c })
                        )}
                      </button>
                    ))}
                  </div>
                </div>

                {/* Transparent Minor-Hidden or Bypassed Badge */}
                {minorFilter.hiddenPairCount > 0 ? (
                  <button
                    type="button"
                    onClick={() => {
                      setMinThreshold(0);
                      closePopover();
                    }}
                    title={t('matrix.threshold.hiddenTooltip', {
                      pairs: minorFilter.hiddenPairCount,
                      threshold: formatThresholdOption(
                        minorFilter.mode,
                        minorFilter.threshold,
                        t('matrix.threshold.all'),
                        (c) => t('matrix.threshold.recordsUnit', { count: c })
                      ),
                      tools: minorFilter.hiddenToolCount,
                      tokens: formatTokens(minorFilter.hiddenTokens),
                      records: minorFilter.hiddenRecords.toLocaleString(),
                    })}
                    className="inline-flex cursor-pointer items-center gap-1 rounded-md border border-border/70 bg-muted/40 px-2 py-0.5 text-[10px] font-medium text-muted-foreground transition-colors hover:border-border-strong hover:bg-muted/70 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong"
                  >
                    <span>
                      {t('matrix.threshold.hiddenBadge', { count: minorFilter.hiddenPairCount })}
                    </span>
                  </button>
                ) : minorFilter.bypassed ? (
                  <span className="inline-flex items-center rounded-md border border-border/60 bg-muted/30 px-2 py-0.5 text-[10px] text-muted-foreground">
                    {t('matrix.threshold.bypassedBadge')}
                  </span>
                ) : null}

                {/* Expand / Collapse All Model Columns (Matrix + Model view) */}
                {displayMode === 'matrix' && view === 'model' && matrix.hiddenModelCount > 0 && (
                  <button
                    type="button"
                    onClick={() => {
                      setExpandAllCols((prev) => !prev);
                      closePopover();
                    }}
                    className="hidden cursor-pointer items-center gap-1 rounded-md border border-border/70 bg-background/60 px-2 py-0.5 text-[10px] font-medium text-muted-foreground transition-colors hover:border-border-strong hover:bg-muted/50 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong sm:inline-flex"
                  >
                    <Columns3 className="h-3 w-3" aria-hidden="true" />
                    <span>
                      {expandAllCols
                        ? t('matrix.collapseTailModels', { count: DEFAULT_MATRIX_MAX_COLS })
                        : t('matrix.expandAllModels', { count: insights.modelCount })}
                    </span>
                  </button>
                )}
              </div>

              {/* Heat Scale Legend (Matrix view, desktop) */}
              {displayMode === 'matrix' && (
                <div className="hidden items-center gap-1.5 text-[11px] text-muted-foreground sm:flex">
                  <span>
                    {t(metric === 'cache_rate' ? 'matrix.legend.low' : 'chart.heatmapLess')}
                  </span>
                  <div className="flex items-center gap-1">
                    {matrix.heatLegend.map((stop, idx) => {
                      const stopLabel = formatHeatStopLabel(stop.value, idx);
                      const swatchStyle = getHeatStyle(
                        metric,
                        stop.intensity,
                        isDark,
                        false,
                        stop.value
                      );
                      return (
                        <div key={idx} className="group relative flex items-center">
                          <span
                            tabIndex={0}
                            aria-label={stopLabel}
                            className="h-2.5 w-2.5 rounded-[2px] border border-border/60 focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-border-strong"
                            style={swatchStyle}
                          />
                          <span
                            className={cn(
                              'pointer-events-none invisible absolute bottom-full z-20 mb-1.5 whitespace-nowrap rounded border border-border bg-card px-1.5 py-0.5 font-mono text-[10px] text-foreground opacity-0 shadow-md transition-opacity group-hover:visible group-hover:opacity-100 group-focus-within:visible group-focus-within:opacity-100 tabular-nums',
                              idx === matrix.heatLegend.length - 1
                                ? 'right-0'
                                : 'left-1/2 -translate-x-1/2'
                            )}
                          >
                            {stopLabel}
                          </span>
                        </div>
                      );
                    })}
                  </div>
                  <span>
                    {t(metric === 'cache_rate' ? 'matrix.legend.high' : 'chart.heatmapMore')}
                  </span>
                </div>
              )}
            </div>

            <SmoothHeight
              transitionKey={matrixTransitionKey}
              contentClassName="space-y-3.5"
            >
              {displayMode === 'ranking' ? (
              /* Ranking View (Desktop & Mobile) */
              <ToolModelRankingView
                pairs={matrix.rankedPairs}
                showAllPairs={showAllPairs}
                resetKey={matrixTransitionKey}
                onToggleShowAllPairs={handleToggleShowAllPairs}
                metric={metric}
                selectedTools={selectedTools}
                selectedModels={selectedModels}
                formatCellPrimary={formatCellPrimary}
                formatCellSecondary={formatCellSecondary}
                onOpenPairPopover={openPairPopover}
                onClosePopover={closePopover}
                onSelectToolModel={onSelectToolModel}
              />
            ) : (
              <>
                {!isDesktop ? (
                  /* Mobile Card View (<sm) */
                  <ToolModelMobileCards
                    rows={matrix.rows}
                    showAllRows={showAllRows}
                    resetKey={matrixTransitionKey}
                    toggleAnchorRef={toggleRowsBtnRef}
                    columns={matrix.columns}
                    metric={metric}
                    isDark={isDark}
                    selectedTools={selectedTools}
                    selectedModels={selectedModels}
                    resolveColumnLabel={resolveColumnLabel}
                    formatAmount={formatAmount}
                    formatCellPrimary={formatCellPrimary}
                    formatCellSecondary={formatCellSecondary}
                    onSelectTool={onSelectTool}
                    onCellClick={handleCellClick}
                  />
                ) : (
                  /* Desktop Cross-Attribution Heatmap Matrix (sm+) */
                  <div ref={matrixTableCollapseRef}>
                    <ToolModelMatrixTable
                      matrix={matrix}
                      visibleRows={visibleRows}
                      metric={metric}
                      isDark={isDark}
                      selectedTools={selectedTools}
                      selectedModels={selectedModels}
                      hoveredMatrix={hoveredMatrix}
                      scrollEdge={scrollEdge}
                      tableWidthStyle={tableWidthStyle}
                      setScrollEl={setScrollEl}
                      onScroll={updateScrollEdge}
                      resolveColumnLabel={resolveColumnLabel}
                      formatAmount={formatAmount}
                      formatCellPrimary={formatCellPrimary}
                      formatCellSecondary={formatCellSecondary}
                      onOpenCellPopover={openCellPopover}
                      onClosePopover={closePopover}
                      onSelectTool={onSelectTool}
                      onCellClick={handleCellClick}
                      onColumnClick={handleColumnClick}
                    />
                  </div>
                )}

                {matrix.rows.length > DEFAULT_MATRIX_MAX_ROWS && (
                  <button
                    ref={toggleRowsBtnRef}
                    type="button"
                    aria-expanded={showAllRows}
                    onClick={handleToggleShowAllRows}
                    className="inline-flex w-full cursor-pointer items-center justify-center gap-1 rounded-md border border-transparent py-1.5 text-[11px] font-medium text-muted-foreground transition-colors hover:border-border/60 hover:bg-muted/50 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong"
                  >
                    <ChevronDown
                      aria-hidden="true"
                      className={cn(
                        'h-3.5 w-3.5 transition-transform duration-200 ease-[cubic-bezier(0.22,1,0.36,1)]',
                        showAllRows && 'rotate-180'
                      )}
                    />
                    <span>
                      {showAllRows
                        ? t('chart.showLessModels')
                        : t('matrix.showAllTools', { count: matrix.rows.length })}
                    </span>
                  </button>
                )}
              </>
            )}
            </SmoothHeight>

            {/* Responsive Footer Hints */}
            <p className="hidden text-[11px] text-muted-foreground sm:block">
              {t(displayMode === 'ranking' ? 'matrix.hintRanking' : 'matrix.hint')}
            </p>
            <p className="text-[11px] text-muted-foreground sm:hidden">
              {t('matrix.hintMobile')}
            </p>
          </>
        )}
      </CardContent>

      {/* Rich Floating Detail Popover (Desktop sm+) */}
      <ToolModelPopover
        popover={popover}
        view={view}
        metric={metric}
        formatAmount={formatAmount}
      />
    </Card>
  );
}
