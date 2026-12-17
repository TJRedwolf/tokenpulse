import * as React from 'react';
import {
  Check,
  ChevronDown,
  ChevronUp,
  Columns3,
  Filter,
  Grid3x3,
  LayoutGrid,
  ListOrdered,
} from 'lucide-react';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card';
import { useCurrency } from '@/contexts/CurrencyContext';
import { useI18n } from '@/contexts/I18nContext';
import { useTheme } from '@/contexts/ThemeContext';
import { MAX_MULTI_FILTER_ITEMS, splitDimensionValues } from '@/lib/analyticsQuery';
import {
  buildToolModelMatrix,
  DEFAULT_MATRIX_MAX_COLS,
  DEFAULT_MATRIX_MAX_ROWS,
  DEFAULT_MATRIX_MIN_RECORDS,
  DEFAULT_MATRIX_MIN_TOKENS,
  DEFAULT_MATRIX_RANKING_ROWS,
  DEFAULT_MATRIX_THRESHOLD_MODE,
  MATRIX_MIN_RECORDS_OPTIONS,
  MATRIX_MIN_TOKENS_OPTIONS,
  type MatrixCell,
  type MatrixCellSubModel,
  type MatrixColumn,
  type MatrixDisplayMode,
  type MatrixMetric,
  type MatrixRankedPair,
  type MatrixThresholdMode,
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

interface PopoverTarget {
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

interface HeatVisualStyle {
  backgroundColor?: string;
  borderColor?: string;
}

const CACHE_RATE_TIER_LABELS = ['< 50%', '50% – 75%', '75% – 90%', '90% – 94%', '≥ 94%'] as const;

function getCacheRateTierIndex(rate: number): 0 | 1 | 2 | 3 | 4 {
  if (rate < 0.5) return 0;
  if (rate < 0.75) return 1;
  if (rate < 0.9) return 2;
  if (rate < 0.94) return 3;
  return 4;
}

function getCacheRateTierStyle(rate: number, isDark: boolean): HeatVisualStyle {
  const tier = getCacheRateTierIndex(rate);
  if (isDark) {
    switch (tier) {
      case 0: // <50%: Rose Red
        return {
          backgroundColor: 'rgba(244, 63, 94, 0.22)',
          borderColor: 'rgba(251, 113, 133, 0.45)',
        };
      case 1: // 50-75%: Orange
        return {
          backgroundColor: 'rgba(249, 115, 22, 0.22)',
          borderColor: 'rgba(251, 146, 60, 0.48)',
        };
      case 2: // 75-90%: Bright Yellow / Gold
        return {
          backgroundColor: 'rgba(234, 179, 8, 0.16)',
          borderColor: 'rgba(250, 204, 21, 0.42)',
        };
      case 3: // 90-94%: Soft Light Green (calm, low saturation)
        return {
          backgroundColor: 'rgba(16, 185, 129, 0.11)',
          borderColor: 'rgba(52, 211, 153, 0.30)',
        };
      case 4: // >=94%: Vivid Saturated Emerald Green (Best!)
        return {
          backgroundColor: 'rgba(16, 185, 129, 0.48)',
          borderColor: 'rgba(52, 211, 153, 0.85)',
        };
    }
  }
  switch (tier) {
    case 0: // <50%: Rose Red
      return {
        backgroundColor: 'rgba(225, 29, 72, 0.12)',
        borderColor: 'rgba(225, 29, 72, 0.32)',
      };
    case 1: // 50-75%: Orange
      return {
        backgroundColor: 'rgba(234, 88, 12, 0.14)',
        borderColor: 'rgba(234, 88, 12, 0.36)',
      };
    case 2: // 75-90%: Bright Yellow / Gold
      return {
        backgroundColor: 'rgba(234, 179, 8, 0.16)',
        borderColor: 'rgba(202, 138, 4, 0.40)',
      };
    case 3: // 90-94%: Soft Light Green
      return {
        backgroundColor: 'rgba(16, 185, 129, 0.10)',
        borderColor: 'rgba(16, 185, 129, 0.28)',
      };
    case 4: // >=94%: Vivid Saturated Emerald Green (Best!)
      return {
        backgroundColor: 'rgba(5, 150, 105, 0.36)',
        borderColor: 'rgba(5, 150, 105, 0.72)',
      };
  }
}

function getCacheRateTextClass(rate: number | null): string {
  if (rate === null) return 'text-foreground';
  switch (getCacheRateTierIndex(rate)) {
    case 0:
      return 'text-rose-700 dark:text-rose-300';
    case 1:
      return 'text-orange-700 dark:text-orange-300';
    case 2:
      return 'text-yellow-800 dark:text-yellow-300';
    case 3:
      return 'text-emerald-700 dark:text-emerald-300';
    case 4:
      return 'text-emerald-950 dark:text-white';
  }
}

function getCacheRateBarClass(rate: number | null): string {
  if (rate === null) return 'bg-muted-foreground/30';
  switch (getCacheRateTierIndex(rate)) {
    case 0:
      return 'bg-rose-500/85 dark:bg-rose-400/90';
    case 1:
      return 'bg-orange-500/85 dark:bg-orange-400/90';
    case 2:
      return 'bg-yellow-500/85 dark:bg-yellow-400/85';
    case 3:
      return 'bg-emerald-500/55 dark:bg-emerald-400/55';
    case 4:
      return 'bg-emerald-600 dark:bg-emerald-400';
  }
}

function getIntensityTierIndex(intensity: number): 0 | 1 | 2 | 3 | 4 {
  if (intensity < 0.12) return 0;
  if (intensity < 0.21) return 1;
  if (intensity < 0.45) return 2;
  if (intensity < 0.78) return 3;
  return 4;
}

function getCostTierStyle(intensity: number, isDark: boolean): HeatVisualStyle {
  const tier = getIntensityTierIndex(intensity);
  if (isDark) {
    switch (tier) {
      case 0:
        return {
          backgroundColor: 'rgba(245, 158, 11, 0.06)',
          borderColor: 'rgba(251, 191, 36, 0.16)',
        };
      case 1:
        return {
          backgroundColor: 'rgba(245, 158, 11, 0.11)',
          borderColor: 'rgba(251, 191, 36, 0.28)',
        };
      case 2:
        return {
          backgroundColor: 'rgba(245, 158, 11, 0.20)',
          borderColor: 'rgba(251, 191, 36, 0.44)',
        };
      case 3:
        return {
          backgroundColor: 'rgba(245, 158, 11, 0.34)',
          borderColor: 'rgba(251, 191, 36, 0.66)',
        };
      case 4:
        return {
          backgroundColor: 'rgba(217, 119, 6, 0.56)',
          borderColor: 'rgba(251, 191, 36, 0.90)',
        };
    }
  }
  switch (tier) {
    case 0:
      return {
        backgroundColor: 'rgba(217, 119, 6, 0.05)',
        borderColor: 'rgba(217, 119, 6, 0.16)',
      };
    case 1:
      return {
        backgroundColor: 'rgba(217, 119, 6, 0.10)',
        borderColor: 'rgba(217, 119, 6, 0.26)',
      };
    case 2:
      return {
        backgroundColor: 'rgba(217, 119, 6, 0.17)',
        borderColor: 'rgba(217, 119, 6, 0.38)',
      };
    case 3:
      return {
        backgroundColor: 'rgba(217, 119, 6, 0.27)',
        borderColor: 'rgba(217, 119, 6, 0.54)',
      };
    case 4:
      return {
        backgroundColor: 'rgba(217, 119, 6, 0.40)',
        borderColor: 'rgba(180, 83, 9, 0.74)',
      };
  }
}

function getTokensTierStyle(intensity: number, isDark: boolean): HeatVisualStyle {
  const tier = getIntensityTierIndex(intensity);
  if (isDark) {
    switch (tier) {
      case 0:
        return {
          backgroundColor: 'rgba(56, 189, 248, 0.06)',
          borderColor: 'rgba(56, 189, 248, 0.16)',
        };
      case 1:
        return {
          backgroundColor: 'rgba(56, 189, 248, 0.11)',
          borderColor: 'rgba(56, 189, 248, 0.28)',
        };
      case 2:
        return {
          backgroundColor: 'rgba(56, 189, 248, 0.20)',
          borderColor: 'rgba(56, 189, 248, 0.44)',
        };
      case 3:
        return {
          backgroundColor: 'rgba(14, 165, 233, 0.34)',
          borderColor: 'rgba(56, 189, 248, 0.66)',
        };
      case 4:
        return {
          backgroundColor: 'rgba(2, 132, 199, 0.56)',
          borderColor: 'rgba(56, 189, 248, 0.90)',
        };
    }
  }
  switch (tier) {
    case 0:
      return {
        backgroundColor: 'rgba(2, 132, 199, 0.05)',
        borderColor: 'rgba(2, 132, 199, 0.16)',
      };
    case 1:
      return {
        backgroundColor: 'rgba(2, 132, 199, 0.10)',
        borderColor: 'rgba(2, 132, 199, 0.26)',
      };
    case 2:
      return {
        backgroundColor: 'rgba(2, 132, 199, 0.17)',
        borderColor: 'rgba(2, 132, 199, 0.38)',
      };
    case 3:
      return {
        backgroundColor: 'rgba(2, 132, 199, 0.27)',
        borderColor: 'rgba(2, 132, 199, 0.54)',
      };
    case 4:
      return {
        backgroundColor: 'rgba(2, 132, 199, 0.38)',
        borderColor: 'rgba(3, 105, 161, 0.74)',
      };
  }
}

function getMetricValueTextClass(
  metric: MatrixMetric,
  intensity: number,
  unavailable: boolean,
  cacheHitRate?: number | null
): string {
  if (unavailable) return 'text-muted-foreground';
  if (metric === 'cache_rate') return getCacheRateTextClass(cacheHitRate ?? null);
  const tier = getIntensityTierIndex(intensity);
  if (metric === 'cost') {
    switch (tier) {
      case 0:
        return 'text-foreground/85';
      case 1:
        return 'text-amber-800 dark:text-amber-200/90';
      case 2:
        return 'text-amber-900 dark:text-amber-300';
      case 3:
        return 'text-amber-950 dark:text-amber-100';
      case 4:
        return 'text-amber-950 dark:text-white';
    }
  }
  switch (tier) {
    case 0:
      return 'text-foreground/85';
    case 1:
      return 'text-sky-800 dark:text-sky-200/90';
    case 2:
      return 'text-sky-900 dark:text-sky-300';
    case 3:
      return 'text-sky-950 dark:text-sky-100';
    case 4:
      return 'text-sky-950 dark:text-white';
  }
}

function getMetricTierBarClass(
  metric: MatrixMetric,
  intensity: number,
  cacheHitRate?: number | null
): string {
  if (metric === 'cache_rate') return getCacheRateBarClass(cacheHitRate ?? null);
  const tier = getIntensityTierIndex(intensity);
  if (metric === 'cost') {
    switch (tier) {
      case 0:
        return 'bg-amber-500/35 dark:bg-amber-400/35';
      case 1:
        return 'bg-amber-500/50 dark:bg-amber-400/50';
      case 2:
        return 'bg-amber-500/70 dark:bg-amber-400/70';
      case 3:
        return 'bg-amber-500/90 dark:bg-amber-400/90';
      case 4:
        return 'bg-amber-600 dark:bg-amber-300';
    }
  }
  switch (tier) {
    case 0:
      return 'bg-sky-500/35 dark:bg-sky-400/35';
    case 1:
      return 'bg-sky-500/50 dark:bg-sky-400/50';
    case 2:
      return 'bg-sky-500/70 dark:bg-sky-400/70';
    case 3:
      return 'bg-sky-500/90 dark:bg-sky-400/90';
    case 4:
      return 'bg-sky-600 dark:bg-sky-300';
  }
}

function getHeatStyle(
  metric: MatrixMetric,
  intensity: number,
  isDark: boolean,
  unavailable: boolean,
  cacheHitRate?: number | null
): HeatVisualStyle {
  if (unavailable) return {};
  if (metric === 'cache_rate') {
    if (cacheHitRate === null || cacheHitRate === undefined) return {};
    return getCacheRateTierStyle(cacheHitRate, isDark);
  }
  if (intensity <= 0) return {};
  if (metric === 'cost') return getCostTierStyle(intensity, isDark);
  return getTokensTierStyle(intensity, isDark);
}

function getMetricAccentClass(metric: MatrixMetric): string {
  if (metric === 'cost') return 'text-amber-700 dark:text-amber-400';
  if (metric === 'tokens') return 'text-sky-700 dark:text-sky-400';
  return 'text-emerald-700 dark:text-emerald-400';
}

function formatSharePercent(share: number): string {
  return `${(share * 100).toFixed(1)}%`;
}

function formatThresholdOption(
  mode: MatrixThresholdMode,
  value: number,
  allLabel: string,
  recordsLabel: (count: number) => string
): string {
  if (value <= 0) return allLabel;
  if (mode === 'records') return recordsLabel(value);
  if (value >= 1_000_000) return `≥${value / 1_000_000}M`;
  if (value >= 1_000) return `≥${value / 1_000}K`;
  return `≥${value}`;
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
  const [scrollEl, setScrollEl] = React.useState<HTMLDivElement | null>(null);
  const [scrollEdge, setScrollEdge] = React.useState({ left: false, right: false });
  const [hoveredMatrix, setHoveredMatrix] = React.useState<{ tool: string; colKey: string } | null>(
    null
  );
  const [popover, setPopover] = React.useState<PopoverTarget | null>(null);

  const selectedTools = React.useMemo(
    () => new Set(splitDimensionValues(selectedTool)),
    [selectedTool]
  );
  const selectedModels = React.useMemo(
    () => new Set(splitDimensionValues(selectedModel)),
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

  const visibleRows = React.useMemo(
    () => (showAllRows ? matrix.rows : matrix.rows.slice(0, DEFAULT_MATRIX_MAX_ROWS)),
    [matrix.rows, showAllRows]
  );

  const visiblePairs = React.useMemo(
    () =>
      showAllPairs ? matrix.rankedPairs : matrix.rankedPairs.slice(0, DEFAULT_MATRIX_RANKING_ROWS),
    [matrix.rankedPairs, showAllPairs]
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
        exceedsFilterLimit: cell.models.length > MAX_MULTI_FILTER_ITEMS,
        inputTokens: cell.inputTokens,
        outputTokens: cell.outputTokens,
        cacheReadTokens: cell.cacheReadTokens,
        cacheWriteTokens: cell.cacheWriteTokens,
        totalTokens: cell.totalTokens,
        costUSD: cell.costUSD,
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
      exceedsFilterLimit: pair.models.length > MAX_MULTI_FILTER_ITEMS,
      inputTokens: pair.inputTokens,
      outputTokens: pair.outputTokens,
      cacheReadTokens: pair.cacheReadTokens,
      cacheWriteTokens: pair.cacheWriteTokens,
      totalTokens: pair.totalTokens,
      costUSD: pair.costUSD,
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

  const handleCellClick = React.useCallback(
    (tool: string, models: string[], isOtherCol: boolean, e: React.MouseEvent) => {
      if (isOtherCol && models.length > MAX_MULTI_FILTER_ITEMS) {
        setExpandAllCols(true);
        closePopover();
        return;
      }
      onSelectToolModel?.(tool, models, e.ctrlKey || e.metaKey || e.shiftKey);
    },
    [onSelectToolModel, closePopover]
  );

  const handleColumnClick = React.useCallback(
    (col: MatrixColumn, e: React.MouseEvent) => {
      if (col.isOther && col.models.length > MAX_MULTI_FILTER_ITEMS) {
        setExpandAllCols(true);
        closePopover();
        return;
      }
      onSelectModels?.(col.models, e.ctrlKey || e.metaKey || e.shiftKey);
    },
    [onSelectModels, closePopover]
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

            {/* Secondary Toolbar: Threshold Filter, Expand All Models & Heat Scale Legend */}
            <div className="flex flex-wrap items-center justify-between gap-2 text-[11px]">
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

            {displayMode === 'ranking' ? (
              /* Ranking View (Desktop & Mobile) */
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
                        onMouseEnter={(e) => openPairPopover(e.currentTarget, pair)}
                        onFocus={(e) => openPairPopover(e.currentTarget, pair)}
                        onMouseLeave={closePopover}
                        onBlur={closePopover}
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
                          <span className="shrink-0 rounded bg-muted/80 px-1.5 py-0.5 font-mono text-[11px] font-medium text-foreground">
                            {pair.tool}
                          </span>
                          <span className="shrink-0 text-[11px] text-muted-foreground">×</span>
                          <span
                            className="h-2 w-2 shrink-0 rounded-full"
                            style={{ backgroundColor: pair.color }}
                            aria-hidden="true"
                          />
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

                {matrix.rankedPairs.length > DEFAULT_MATRIX_RANKING_ROWS && (
                  <button
                    type="button"
                    onClick={() => setShowAllPairs((prev) => !prev)}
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
                        <span>
                          {t('matrix.showAllPairs', { count: matrix.rankedPairs.length })}
                        </span>
                      </>
                    )}
                  </button>
                )}
              </div>
            ) : (
              <>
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

                        <div
                          className={cn(
                            'grid gap-1.5',
                            activeCols.length === 1 ? 'grid-cols-1' : 'grid-cols-2'
                          )}
                        >
                          {activeCols.map(({ col, cell }) => {
                            // If an "Other" bucket contains only 1 actual model for this tool, show that model name directly.
                            const mobileLabel =
                              col.isOther && cell.subModels.length === 1
                                ? cell.subModels[0].model
                                : resolveColumnLabel(col);
                            const dotColor =
                              col.isOther && cell.subModels.length === 1
                                ? cell.subModels[0].color
                                : col.color;
                            const isCellSelected =
                              toolSelected &&
                              cell.models.length > 0 &&
                              cell.models.length <= MAX_MULTI_FILTER_ITEMS &&
                              cell.models.every((m) => selectedModels.has(m));
                            const unavailable =
                              (metric === 'cost' && cell.costUnavailable) ||
                              (metric === 'cache_rate' && cell.cacheHitRate === null);
                            const heatStyle = getHeatStyle(
                              metric,
                              cell.intensity,
                              isDark,
                              unavailable,
                              cell.cacheHitRate
                            );

                            return (
                              <button
                                key={col.key}
                                type="button"
                                aria-pressed={isCellSelected}
                                onClick={(e) =>
                                  handleCellClick(row.tool, cell.models, col.isOther, e)
                                }
                                style={
                                  heatStyle.backgroundColor
                                    ? isCellSelected
                                      ? { backgroundColor: heatStyle.backgroundColor }
                                      : heatStyle
                                    : undefined
                                }
                                className={cn(
                                  'relative flex min-w-0 cursor-pointer flex-col overflow-hidden rounded-md border border-border/50 px-2.5 py-1.5 text-left transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong',
                                  isCellSelected &&
                                    'border-foreground/80 ring-2 ring-foreground/90 ring-offset-1 ring-offset-card'
                                )}
                              >
                                <div className="flex items-center justify-between gap-1.5">
                                  <div className="flex min-w-0 items-center gap-1.5">
                                    <span
                                      className="h-2 w-2 shrink-0 rounded-full"
                                      style={{ backgroundColor: dotColor }}
                                      aria-hidden="true"
                                    />
                                    <span className="truncate font-mono text-[11px] font-medium text-foreground">
                                      {mobileLabel}
                                    </span>
                                  </div>
                                  {isCellSelected && (
                                    <span className="inline-flex h-3.5 w-3.5 shrink-0 items-center justify-center rounded-full bg-foreground text-background">
                                      <Check className="h-2.5 w-2.5 stroke-[3]" aria-hidden="true" />
                                    </span>
                                  )}
                                </div>
                                <div className="mt-1 flex items-baseline justify-between gap-1 font-mono tabular-nums">
                                  <span
                                    className={cn(
                                      'text-xs font-semibold',
                                      getMetricValueTextClass(
                                        metric,
                                        cell.intensity,
                                        unavailable,
                                        cell.cacheHitRate
                                      )
                                    )}
                                  >
                                    {formatCellPrimary(cell)}
                                  </span>
                                  <span className="truncate text-[10px] text-foreground/75">
                                    {formatCellSecondary(cell)}
                                  </span>
                                </div>
                                {!unavailable && (
                                  <span
                                    aria-hidden="true"
                                    className="pointer-events-none absolute inset-x-0 bottom-0 h-[2.5px] bg-black/10 dark:bg-white/10"
                                  >
                                    <span
                                      className={cn(
                                        'block h-full',
                                        getMetricTierBarClass(
                                          metric,
                                          cell.intensity,
                                          cell.cacheHitRate
                                        )
                                      )}
                                      style={{
                                        width: `${Math.max(
                                          4,
                                          Math.round(
                                            (metric === 'cache_rate'
                                              ? (cell.cacheHitRate ?? 0)
                                              : cell.intensity) * 100
                                          )
                                        )}%`,
                                      }}
                                    />
                                  </span>
                                )}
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
                    <table
                      style={tableWidthStyle}
                      className="table-fixed w-full border-collapse text-left text-xs"
                    >
                      <colgroup>
                        <col className="w-[132px]" />
                        {matrix.columns.map((col) => (
                          <col key={col.key} />
                        ))}
                        <col className="w-[88px]" />
                      </colgroup>
                      <thead>
                        <tr className="border-b border-border/80 bg-muted/25 text-[11px] font-medium text-muted-foreground">
                          <th
                            className={cn(
                              'sticky left-0 z-10 w-[132px] bg-card p-0 align-bottom font-medium',
                              scrollEdge.left &&
                                'shadow-[4px_0_8px_-4px_rgba(0,0,0,0.18)] dark:shadow-[4px_0_10px_-4px_rgba(0,0,0,0.55)]'
                            )}
                          >
                            <div className="bg-muted/25 py-2 pl-2.5 pr-3">
                              {t('efficiency.colTool')}
                            </div>
                          </th>

                          {matrix.columns.map((col) => {
                            const colLabel = resolveColumnLabel(col);
                            const allSelected =
                              col.models.length > 0 &&
                              col.models.length <= MAX_MULTI_FILTER_ITEMS &&
                              col.models.every((m) => selectedModels.has(m));
                            const isColHovered = hoveredMatrix?.colKey === col.key;
                            return (
                              <th
                                key={col.key}
                                className={cn(
                                  'px-1 py-1.5 align-bottom text-right font-medium transition-colors',
                                  isColHovered && 'bg-muted/45 text-foreground'
                                )}
                              >
                                <button
                                  type="button"
                                  aria-pressed={allSelected}
                                  title={
                                    col.isOther
                                      ? col.models.length > MAX_MULTI_FILTER_ITEMS
                                        ? `${colLabel} — ${t('matrix.popover.clickToExpand')}`
                                        : `${colLabel}: ${col.models.join(', ')}`
                                      : colLabel
                                  }
                                  onClick={(e) => handleColumnClick(col, e)}
                                  className={cn(
                                    'inline-flex max-w-full cursor-pointer items-center justify-end rounded px-1 py-0.5 text-right transition-colors hover:bg-muted/70 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong',
                                    allSelected &&
                                      'bg-foreground/10 text-foreground ring-1 ring-foreground/60',
                                    isColHovered && 'text-foreground'
                                  )}
                                >
                                  <span className="line-clamp-2 break-words font-mono text-[11px] leading-[1.3]">
                                    <span
                                      className="mr-1.5 inline-block h-2 w-2 -translate-y-[0.5px] rounded-full align-middle"
                                      style={{ backgroundColor: col.color }}
                                      aria-hidden="true"
                                    />
                                    {colLabel}
                                  </span>
                                </button>
                              </th>
                            );
                          })}

                          <th className="w-[88px] py-2 pl-2 pr-2.5 align-bottom text-right font-medium">
                            {t('matrix.total')}
                          </th>
                        </tr>
                      </thead>

                      <tbody className="divide-y divide-border/50 font-mono tabular-nums">
                        {visibleRows.map((row) => {
                          const toolSelected = selectedTools.has(row.tool);
                          const isRowHovered = hoveredMatrix?.tool === row.tool;
                          return (
                            <tr
                              key={row.tool}
                              className={cn(
                                'group/row transition-colors hover:bg-muted/25',
                                isRowHovered && 'bg-muted/20'
                              )}
                            >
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
                                    isRowHovered && 'bg-muted/35',
                                    toolSelected &&
                                      'bg-emerald-500/10 group-hover/row:bg-emerald-500/15'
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
                                  <span
                                    className={cn(
                                      'truncate font-mono text-xs text-foreground',
                                      isRowHovered || toolSelected ? 'font-semibold' : 'font-medium'
                                    )}
                                  >
                                    {row.tool}
                                  </span>
                                </button>
                              </td>

                              {matrix.columns.map((col) => {
                                const cell = row.cells[col.key];
                                const colLabel = resolveColumnLabel(col);
                                const isColHovered = hoveredMatrix?.colKey === col.key;
                                if (!cell) {
                                  return (
                                    <td
                                      key={col.key}
                                      className={cn(
                                        'p-1 text-center text-muted-foreground/35 transition-colors',
                                        isColHovered && 'bg-muted/20 text-muted-foreground/60'
                                      )}
                                    >
                                      ·
                                    </td>
                                  );
                                }

                                const isCellSelected =
                                  toolSelected &&
                                  cell.models.length > 0 &&
                                  cell.models.length <= MAX_MULTI_FILTER_ITEMS &&
                                  cell.models.every((m) => selectedModels.has(m));
                                const unavailable =
                                  (metric === 'cost' && cell.costUnavailable) ||
                                  (metric === 'cache_rate' && cell.cacheHitRate === null);
                                const heatStyle = getHeatStyle(
                                  metric,
                                  cell.intensity,
                                  isDark,
                                  unavailable,
                                  cell.cacheHitRate
                                );

                                return (
                                  <td
                                    key={col.key}
                                    className={cn(
                                      'p-1 transition-colors',
                                      isColHovered && 'bg-muted/20'
                                    )}
                                  >
                                    <button
                                      type="button"
                                      aria-pressed={isCellSelected}
                                      onMouseEnter={(e) =>
                                        openCellPopover(e.currentTarget, cell, col, colLabel)
                                      }
                                      onFocus={(e) =>
                                        openCellPopover(e.currentTarget, cell, col, colLabel)
                                      }
                                      onMouseLeave={closePopover}
                                      onBlur={closePopover}
                                      onClick={(e) =>
                                        handleCellClick(row.tool, cell.models, col.isOther, e)
                                      }
                                      style={
                                        heatStyle.backgroundColor
                                          ? isCellSelected
                                            ? { backgroundColor: heatStyle.backgroundColor }
                                            : heatStyle
                                          : undefined
                                      }
                                      className={cn(
                                        'relative flex w-full cursor-pointer flex-col items-end overflow-hidden rounded-md border border-transparent px-2.5 py-2 text-right transition-all hover:brightness-110 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong',
                                        !heatStyle.backgroundColor &&
                                          'bg-muted/30 hover:bg-muted/50',
                                        isCellSelected &&
                                          'border-foreground/85 ring-2 ring-foreground/90 ring-offset-1 ring-offset-card'
                                      )}
                                    >
                                      {isCellSelected && (
                                        <span
                                          aria-hidden="true"
                                          className="pointer-events-none absolute left-1.5 top-1.5 inline-flex h-3.5 w-3.5 items-center justify-center rounded-full bg-foreground text-background shadow-xs"
                                        >
                                          <Check className="h-2.5 w-2.5 stroke-[3]" />
                                        </span>
                                      )}
                                      <span
                                        className={cn(
                                          'max-w-full truncate whitespace-nowrap text-xs font-semibold leading-tight',
                                          getMetricValueTextClass(
                                            metric,
                                            cell.intensity,
                                            unavailable,
                                            cell.cacheHitRate
                                          )
                                        )}
                                      >
                                        {formatCellPrimary(cell)}
                                      </span>
                                      <span className="mt-0.5 max-w-full truncate whitespace-nowrap text-[10px] leading-tight text-foreground/75">
                                        {formatCellSecondary(cell)}
                                      </span>
                                      {!unavailable && (
                                        <span
                                          aria-hidden="true"
                                          className="pointer-events-none absolute inset-x-0 bottom-0 h-[2.5px] bg-black/10 dark:bg-white/10"
                                        >
                                          <span
                                            className={cn(
                                              'block h-full',
                                              getMetricTierBarClass(
                                                metric,
                                                cell.intensity,
                                                cell.cacheHitRate
                                              )
                                            )}
                                            style={{
                                              width: `${Math.max(
                                                4,
                                                Math.round(
                                                  (metric === 'cache_rate'
                                                    ? (cell.cacheHitRate ?? 0)
                                                    : cell.intensity) * 100
                                                )
                                              )}%`,
                                            }}
                                          />
                                        </span>
                                      )}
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
                                      : formatSharePercent(row.shareOfTotal)}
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
                          {matrix.columns.map((col) => {
                            const isColHovered = hoveredMatrix?.colKey === col.key;
                            return (
                              <td
                                key={col.key}
                                className={cn(
                                  'px-2 py-2 text-right transition-colors',
                                  isColHovered && 'bg-muted/40'
                                )}
                              >
                                <div className="font-medium text-foreground">
                                  {metric === 'cost'
                                    ? formatAmount(
                                        col.costUSD,
                                        col.costUnavailable,
                                        col.partialCost
                                      )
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
                                      : formatSharePercent(col.shareOfTotal)}
                                  </div>
                                )}
                              </td>
                            );
                          })}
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
              </>
            )}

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
      {popover && popoverStyle && (
        <div
          role="tooltip"
          style={popoverStyle}
          className="pointer-events-none fixed z-50 hidden rounded-lg border border-border-strong bg-card/98 p-3 text-xs shadow-xl backdrop-blur-sm sm:block"
        >
          {/* Header */}
          <div className="flex items-start justify-between gap-2 border-b border-border/60 pb-2">
            <div className="flex min-w-0 items-start gap-1.5">
              <span
                className="mt-1 h-2 w-2 shrink-0 rounded-full"
                style={{ backgroundColor: popover.color }}
                aria-hidden="true"
              />
              <div className="min-w-0 font-mono text-[11px] font-semibold leading-snug text-foreground break-all">
                <span>{popover.tool}</span>
                <span className="mx-1 font-normal text-muted-foreground">×</span>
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
      )}
    </Card>
  );
}
