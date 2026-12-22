import { getModelFamily } from './modelFamily.js';
import type { ToolModelBreakdown } from '../types/api.js';

export type MatrixView = 'model' | 'family';
export type MatrixMetric = 'cost' | 'tokens' | 'cache_rate';
export type MatrixDisplayMode = 'matrix' | 'ranking';
export type MatrixThresholdMode = 'tokens' | 'records';
export type MatrixMinTokens = 0 | 100_000 | 1_000_000 | 10_000_000;
export type MatrixMinRecords = 0 | 5 | 20 | 100;

export const MATRIX_OTHER_KEY = '__other__';
export const DEFAULT_MATRIX_MAX_COLS = 6;
export const DEFAULT_MATRIX_MAX_ROWS = 8;
export const DEFAULT_MATRIX_RANKING_ROWS = 10;
export const DEFAULT_MATRIX_THRESHOLD_MODE: MatrixThresholdMode = 'tokens';
export const DEFAULT_MATRIX_MIN_TOKENS: MatrixMinTokens = 1_000_000;
export const DEFAULT_MATRIX_MIN_RECORDS: MatrixMinRecords = 20;
export const MATRIX_MIN_TOKENS_OPTIONS: readonly MatrixMinTokens[] = [
  0,
  100_000,
  1_000_000,
  10_000_000,
];
export const MATRIX_MIN_RECORDS_OPTIONS: readonly MatrixMinRecords[] = [0, 5, 20, 100];

const CACHE_SIGNIFICANCE_MIN_RECORDS = 3;
const CACHE_SIGNIFICANCE_MIN_TOKENS = 10_000;
const CACHE_RATE_INTENSITY_EXPONENT = 2.2;
const HEAT_LEGEND_LEVELS = [0.08, 0.18, 0.34, 0.62, 0.95] as const;
const CACHE_RATE_LEGEND_STOPS = [0.35, 0.65, 0.82, 0.92, 0.97] as const;

export interface MatrixCellSubModel {
  model: string;
  color: string;
  totalTokens: number;
  costUSD: number;
  costUnavailable: boolean;
  cacheHitRate: number | null;
  cacheSavingsUSD: number;
  recordCount: number;
}

export interface MatrixCell {
  tool: string;
  colKey: string;
  models: string[];
  subModels: MatrixCellSubModel[];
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
  cacheSavingsUSD: number;
  recordCount: number;
  cacheHitRate: number | null;
  shareOfTotal: number;
  shareOfRow: number;
  shareOfCol: number;
  intensity: number;
}

export interface MatrixColumn {
  key: string;
  label: string;
  color: string;
  isOther: boolean;
  models: string[];
  inputTokens: number;
  outputTokens: number;
  cacheReadTokens: number;
  cacheWriteTokens: number;
  totalTokens: number;
  costUSD: number;
  costUnavailable: boolean;
  partialCost: boolean;
  cacheSavingsUSD: number;
  recordCount: number;
  cacheHitRate: number | null;
  shareOfTotal: number;
}

export interface MatrixRow {
  tool: string;
  inputTokens: number;
  outputTokens: number;
  cacheReadTokens: number;
  cacheWriteTokens: number;
  totalTokens: number;
  costUSD: number;
  costUnavailable: boolean;
  partialCost: boolean;
  cacheSavingsUSD: number;
  recordCount: number;
  cacheHitRate: number | null;
  shareOfTotal: number;
  cells: Record<string, MatrixCell>;
}

export interface MatrixRankedPair {
  key: string;
  tool: string;
  colKey: string;
  colLabel: string;
  color: string;
  models: string[];
  subModels: MatrixCellSubModel[];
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
  cacheSavingsUSD: number;
  recordCount: number;
  cacheHitRate: number | null;
  shareOfTotal: number;
  shareOfTool: number;
  shareOfCol: number;
  intensity: number;
}

export interface MatrixTopPairInsight {
  tool: string;
  colKey: string;
  colLabel: string;
  models: string[];
  costUSD: number;
  costUnavailable: boolean;
  partialCost: boolean;
  totalTokens: number;
  share: number;
  cacheHitRate: number | null;
}

export interface MatrixTopSavingsInsight {
  tool: string;
  colKey: string;
  colLabel: string;
  models: string[];
  savingsUSD: number;
  cacheHitRate: number | null;
  totalTokens: number;
}

export interface MatrixCacheGapInsight {
  colKey: string;
  colLabel: string;
  models: string[];
  tools: [string, string];
  bestTool: string;
  bestRate: number;
  worstTool: string;
  worstRate: number;
  diffPoints: number;
}

export interface MatrixBestCacheInsight {
  tool: string;
  colKey: string;
  colLabel: string;
  models: string[];
  rate: number;
  savingsUSD: number;
}

export interface MatrixInsights {
  topPair: MatrixTopPairInsight | null;
  topSavingsPair: MatrixTopSavingsInsight | null;
  cacheGap: MatrixCacheGapInsight | null;
  bestCachePair: MatrixBestCacheInsight | null;
  toolCount: number;
  modelCount: number;
  pairCount: number;
}

export interface MatrixMinorFilterSummary {
  mode: MatrixThresholdMode;
  threshold: number;
  hiddenPairCount: number;
  hiddenToolCount: number;
  hiddenTokens: number;
  hiddenRecords: number;
  hiddenCostUSD: number;
  bypassed: boolean;
}

export interface MatrixHeatStop {
  intensity: number;
  value: number;
}

export interface ToolModelMatrixData {
  columns: MatrixColumn[];
  rows: MatrixRow[];
  rankedPairs: MatrixRankedPair[];
  hiddenModelCount: number;
  maxCellMetricVal: number;
  heatLegend: MatrixHeatStop[];
  minorFilter: MatrixMinorFilterSummary;
  totalTokens: number;
  totalCostUSD: number;
  totalCostUnavailable: boolean;
  totalPartialCost: boolean;
  totalCacheHitRate: number | null;
  insights: MatrixInsights;
}

interface SubModelAcc {
  model: string;
  color: string;
  inputTokens: number;
  outputTokens: number;
  cacheReadTokens: number;
  cacheWriteTokens: number;
  totalTokens: number;
  costUSD: number;
  hasUnavailable: boolean;
  cacheSavingsUSD: number;
  recordCount: number;
}

interface Accumulator {
  models: Set<string>;
  subModels: Map<string, SubModelAcc>;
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
  hasUnavailable: boolean;
  cacheSavingsUSD: number;
  recordCount: number;
}

function emptyAcc(): Accumulator {
  return {
    models: new Set<string>(),
    subModels: new Map<string, SubModelAcc>(),
    inputTokens: 0,
    outputTokens: 0,
    cacheReadTokens: 0,
    cacheWriteTokens: 0,
    totalTokens: 0,
    costUSD: 0,
    inputCostUSD: 0,
    outputCostUSD: 0,
    cacheReadCostUSD: 0,
    cacheWriteCostUSD: 0,
    hasUnavailable: false,
    cacheSavingsUSD: 0,
    recordCount: 0,
  };
}

function addItemToAcc(acc: Accumulator, item: ToolModelBreakdown, modelColor: string) {
  acc.models.add(item.model);
  acc.inputTokens += item.input_tokens;
  acc.outputTokens += item.output_tokens;
  acc.cacheReadTokens += item.cache_read_tokens;
  acc.cacheWriteTokens += item.cache_write_tokens;
  acc.totalTokens += item.total_tokens;
  if (item.cost_unavailable) {
    acc.hasUnavailable = true;
  } else {
    acc.costUSD += item.cost_usd;
  }
  acc.inputCostUSD += item.input_cost_usd ?? 0;
  acc.outputCostUSD += item.output_cost_usd ?? 0;
  acc.cacheReadCostUSD += item.cache_read_cost_usd ?? 0;
  acc.cacheWriteCostUSD += item.cache_write_cost_usd ?? 0;
  acc.cacheSavingsUSD += item.cache_savings_usd ?? 0;
  acc.recordCount += item.record_count;

  let sub = acc.subModels.get(item.model);
  if (!sub) {
    sub = {
      model: item.model,
      color: modelColor,
      inputTokens: 0,
      outputTokens: 0,
      cacheReadTokens: 0,
      cacheWriteTokens: 0,
      totalTokens: 0,
      costUSD: 0,
      hasUnavailable: false,
      cacheSavingsUSD: 0,
      recordCount: 0,
    };
    acc.subModels.set(item.model, sub);
  }
  sub.inputTokens += item.input_tokens;
  sub.outputTokens += item.output_tokens;
  sub.cacheReadTokens += item.cache_read_tokens;
  sub.cacheWriteTokens += item.cache_write_tokens;
  sub.totalTokens += item.total_tokens;
  if (item.cost_unavailable) {
    sub.hasUnavailable = true;
  } else {
    sub.costUSD += item.cost_usd;
  }
  sub.cacheSavingsUSD += item.cache_savings_usd ?? 0;
  sub.recordCount += item.record_count;
}

function computeHitRate(acc: {
  inputTokens: number;
  cacheReadTokens: number;
  cacheWriteTokens: number;
}): number | null {
  const denom = acc.inputTokens + acc.cacheReadTokens + acc.cacheWriteTokens;
  if (denom <= 0) return null;
  return acc.cacheReadTokens / denom;
}

function hasCacheSignificance(acc: {
  inputTokens: number;
  cacheReadTokens: number;
  cacheWriteTokens: number;
  recordCount: number;
}): boolean {
  const eligibleTokens = acc.inputTokens + acc.cacheReadTokens + acc.cacheWriteTokens;
  return (
    acc.recordCount >= CACHE_SIGNIFICANCE_MIN_RECORDS ||
    eligibleTokens >= CACHE_SIGNIFICANCE_MIN_TOKENS
  );
}

function finalizeCost(acc: { costUSD: number; hasUnavailable: boolean }): {
  costUnavailable: boolean;
  partialCost: boolean;
} {
  return {
    costUnavailable: acc.hasUnavailable && acc.costUSD === 0,
    partialCost: acc.hasUnavailable && acc.costUSD > 0,
  };
}

function computeCostPerMillion(
  totalTokens: number,
  costUSD: number,
  costUnavailable: boolean,
  partialCost: boolean
): number | null {
  if (costUnavailable || partialCost || totalTokens <= 0) return null;
  return (costUSD / totalTokens) * 1_000_000;
}

function metricRankValue(
  acc: {
    totalTokens: number;
    costUSD: number;
    hasUnavailable: boolean;
    inputTokens: number;
    cacheReadTokens: number;
    cacheWriteTokens: number;
  },
  metric: MatrixMetric
): number {
  if (metric === 'cost') {
    return acc.hasUnavailable && acc.costUSD === 0 ? -1 : acc.costUSD;
  }
  if (metric === 'cache_rate') {
    const rate = computeHitRate(acc);
    return rate === null ? -1 : rate;
  }
  return acc.totalTokens;
}

function computeIntensity(metric: MatrixMetric, value: number, maxVal: number): number {
  if (value <= 0) return 0;
  if (metric === 'cache_rate') {
    const clamped = Math.min(1, Math.max(0, value));
    return Math.min(1, Math.max(0, Math.pow(clamped, CACHE_RATE_INTENSITY_EXPONENT)));
  }
  if (maxVal <= 0) return 0;
  const ratio = Math.min(1, Math.max(0, value / maxVal));
  return Math.min(1, Math.max(0, Math.sqrt(ratio)));
}

function buildHeatLegend(metric: MatrixMetric, maxCellMetricVal: number): MatrixHeatStop[] {
  if (metric === 'cache_rate') {
    return CACHE_RATE_LEGEND_STOPS.map((rate) => ({
      intensity: computeIntensity('cache_rate', rate, 1),
      value: rate,
    }));
  }
  return HEAT_LEGEND_LEVELS.map((intensity) => ({
    intensity,
    value: maxCellMetricVal > 0 ? intensity * intensity * maxCellMetricVal : 0,
  }));
}

function finalizeSubModels(acc: Accumulator, metric: MatrixMetric): MatrixCellSubModel[] {
  const list: MatrixCellSubModel[] = [];
  for (const sub of acc.subModels.values()) {
    const flags = finalizeCost(sub);
    list.push({
      model: sub.model,
      color: sub.color,
      totalTokens: sub.totalTokens,
      costUSD: sub.costUSD,
      costUnavailable: flags.costUnavailable,
      cacheHitRate: computeHitRate(sub),
      cacheSavingsUSD: sub.cacheSavingsUSD,
      recordCount: sub.recordCount,
    });
  }
  list.sort((a, b) => {
    if (metric === 'cost') {
      const av = a.costUnavailable ? -1 : a.costUSD;
      const bv = b.costUnavailable ? -1 : b.costUSD;
      if (bv !== av) return bv - av;
    } else if (metric === 'cache_rate') {
      const av = a.cacheHitRate ?? -1;
      const bv = b.cacheHitRate ?? -1;
      if (bv !== av) return bv - av;
      if (b.cacheSavingsUSD !== a.cacheSavingsUSD) return b.cacheSavingsUSD - a.cacheSavingsUSD;
    }
    if (b.totalTokens !== a.totalTokens) return b.totalTokens - a.totalTokens;
    return a.model.localeCompare(b.model);
  });
  return list;
}

export function buildToolModelMatrix(
  items: ToolModelBreakdown[],
  options: {
    view: MatrixView;
    metric: MatrixMetric;
    isDark: boolean;
    maxCols?: number;
    expandAllCols?: boolean;
    thresholdMode?: MatrixThresholdMode;
    minThreshold?: number;
  }
): ToolModelMatrixData {
  const {
    view,
    metric,
    isDark,
    maxCols = DEFAULT_MATRIX_MAX_COLS,
    expandAllCols = false,
    thresholdMode = DEFAULT_MATRIX_THRESHOLD_MODE,
    minThreshold = 0,
  } = options;

  const validItems = items.filter((item) => item.total_tokens > 0 || item.record_count > 0);
  const emptyMinorFilter: MatrixMinorFilterSummary = {
    mode: thresholdMode,
    threshold: minThreshold,
    hiddenPairCount: 0,
    hiddenToolCount: 0,
    hiddenTokens: 0,
    hiddenRecords: 0,
    hiddenCostUSD: 0,
    bypassed: false,
  };

  if (!validItems.length) {
    return {
      columns: [],
      rows: [],
      rankedPairs: [],
      hiddenModelCount: 0,
      maxCellMetricVal: 0,
      heatLegend: buildHeatLegend(metric, 0),
      minorFilter: emptyMinorFilter,
      totalTokens: 0,
      totalCostUSD: 0,
      totalCostUnavailable: false,
      totalPartialCost: false,
      totalCacheHitRate: null,
      insights: {
        topPair: null,
        topSavingsPair: null,
        cacheGap: null,
        bestCachePair: null,
        toolCount: 0,
        modelCount: 0,
        pairCount: 0,
      },
    };
  }

  // Apply price-agnostic absolute volume threshold (Token count or Record count) before aggregation
  // so cheap/free models are never penalized and low-volume noise does not clutter sparse matrices.
  let activeItems = validItems;
  let minorFilter: MatrixMinorFilterSummary = emptyMinorFilter;

  if (minThreshold > 0 && validItems.length > 1) {
    const rawTools = new Set<string>();
    const kept: ToolModelBreakdown[] = [];
    const hidden: ToolModelBreakdown[] = [];
    for (const item of validItems) {
      rawTools.add(item.tool);
      const meets =
        thresholdMode === 'records'
          ? item.record_count >= minThreshold
          : item.total_tokens >= minThreshold;
      if (meets) {
        kept.push(item);
      } else {
        hidden.push(item);
      }
    }

    if (kept.length === 0) {
      // Safety fallback: never produce a false empty state when all items are below threshold.
      minorFilter = {
        ...emptyMinorFilter,
        bypassed: true,
      };
    } else if (hidden.length > 0) {
      activeItems = kept;
      const keptTools = new Set(kept.map((item) => item.tool));
      let hiddenToolCount = 0;
      for (const tool of rawTools) {
        if (!keptTools.has(tool)) hiddenToolCount++;
      }
      let hiddenTokens = 0;
      let hiddenRecords = 0;
      let hiddenCostUSD = 0;
      for (const item of hidden) {
        hiddenTokens += item.total_tokens;
        hiddenRecords += item.record_count;
        if (!item.cost_unavailable) {
          hiddenCostUSD += item.cost_usd;
        }
      }
      minorFilter = {
        mode: thresholdMode,
        threshold: minThreshold,
        hiddenPairCount: hidden.length,
        hiddenToolCount,
        hiddenTokens,
        hiddenRecords,
        hiddenCostUSD,
        bypassed: false,
      };
    }
  }

  const grandTotal = emptyAcc();
  const distinctTools = new Set<string>();
  const distinctModels = new Set<string>();
  const rawColTotals = new Map<string, { label: string; color: string; acc: Accumulator }>();

  for (const item of activeItems) {
    distinctTools.add(item.tool);
    distinctModels.add(item.model);
    const fam = getModelFamily(item.model, isDark);
    addItemToAcc(grandTotal, item, fam.color);

    const colKey = view === 'family' ? fam.family : item.model;
    const colLabel = view === 'family' ? fam.family : item.model;
    let col = rawColTotals.get(colKey);
    if (!col) {
      col = { label: colLabel, color: fam.color, acc: emptyAcc() };
      rawColTotals.set(colKey, col);
    }
    addItemToAcc(col.acc, item, fam.color);
  }

  const colSortMetric: MatrixMetric = metric === 'cache_rate' ? 'tokens' : metric;
  const sortedRawCols = Array.from(rawColTotals.entries()).sort((a, b) => {
    const diff = metricRankValue(b[1].acc, colSortMetric) - metricRankValue(a[1].acc, colSortMetric);
    if (diff !== 0) return diff;
    if (b[1].acc.totalTokens !== a[1].acc.totalTokens) {
      return b[1].acc.totalTokens - a[1].acc.totalTokens;
    }
    return a[0].localeCompare(b[0]);
  });

  const defaultKeepLimit =
    view === 'model' && sortedRawCols.length > maxCols + 1 ? maxCols : sortedRawCols.length;
  const hiddenModelCount =
    view === 'model' && sortedRawCols.length > defaultKeepLimit
      ? sortedRawCols.length - defaultKeepLimit
      : 0;
  const keepLimit = expandAllCols ? sortedRawCols.length : defaultKeepLimit;
  const keptColKeys = new Set(sortedRawCols.slice(0, keepLimit).map(([k]) => k));
  const hasOtherCol = keepLimit < sortedRawCols.length;
  const otherColor = isDark ? '#71717a' : '#6b7280';

  const colMap = new Map<
    string,
    { label: string; color: string; isOther: boolean; acc: Accumulator }
  >();
  for (const [k, info] of sortedRawCols.slice(0, keepLimit)) {
    colMap.set(k, { label: info.label, color: info.color, isOther: false, acc: emptyAcc() });
  }
  if (hasOtherCol) {
    colMap.set(MATRIX_OTHER_KEY, {
      label: MATRIX_OTHER_KEY,
      color: otherColor,
      isOther: true,
      acc: emptyAcc(),
    });
  }

  const rowMap = new Map<string, { acc: Accumulator; cells: Map<string, Accumulator> }>();
  const rawPairMap = new Map<
    string,
    { tool: string; colKey: string; colLabel: string; color: string; acc: Accumulator }
  >();
  const activePairs = new Set<string>();

  for (const item of activeItems) {
    activePairs.add(`${item.tool}\x00${item.model}`);
    const fam = getModelFamily(item.model, isDark);
    const rawKey = view === 'family' ? fam.family : item.model;
    const rawLabel = view === 'family' ? fam.family : item.model;
    const colKey = keptColKeys.has(rawKey) ? rawKey : MATRIX_OTHER_KEY;

    const colEntry = colMap.get(colKey);
    if (colEntry) {
      addItemToAcc(colEntry.acc, item, fam.color);
    }

    let rowEntry = rowMap.get(item.tool);
    if (!rowEntry) {
      rowEntry = { acc: emptyAcc(), cells: new Map<string, Accumulator>() };
      rowMap.set(item.tool, rowEntry);
    }
    addItemToAcc(rowEntry.acc, item, fam.color);

    let cellAcc = rowEntry.cells.get(colKey);
    if (!cellAcc) {
      cellAcc = emptyAcc();
      rowEntry.cells.set(colKey, cellAcc);
    }
    addItemToAcc(cellAcc, item, fam.color);

    const pairKey = `${item.tool}\x00${rawKey}`;
    let pairEntry = rawPairMap.get(pairKey);
    if (!pairEntry) {
      pairEntry = {
        tool: item.tool,
        colKey: rawKey,
        colLabel: rawLabel,
        color: fam.color,
        acc: emptyAcc(),
      };
      rawPairMap.set(pairKey, pairEntry);
    }
    addItemToAcc(pairEntry.acc, item, fam.color);
  }

  const grandCost = finalizeCost(grandTotal);
  const shareDenom = metric === 'cost' ? grandTotal.costUSD : grandTotal.totalTokens;

  let maxCellMetricVal = 0;
  for (const rowEntry of rowMap.values()) {
    for (const cellAcc of rowEntry.cells.values()) {
      const val =
        metric === 'cost'
          ? cellAcc.hasUnavailable && cellAcc.costUSD === 0
            ? 0
            : cellAcc.costUSD
          : metric === 'tokens'
            ? cellAcc.totalTokens
            : (computeHitRate(cellAcc) ?? 0);
      if (val > maxCellMetricVal) maxCellMetricVal = val;
    }
  }

  const columns: MatrixColumn[] = Array.from(colMap.entries()).map(([key, info]) => {
    const costFlags = finalizeCost(info.acc);
    const colVal = metric === 'cost' ? info.acc.costUSD : info.acc.totalTokens;
    return {
      key,
      label: info.label,
      color: info.color,
      isOther: info.isOther,
      models: Array.from(info.acc.models).sort(),
      inputTokens: info.acc.inputTokens,
      outputTokens: info.acc.outputTokens,
      cacheReadTokens: info.acc.cacheReadTokens,
      cacheWriteTokens: info.acc.cacheWriteTokens,
      totalTokens: info.acc.totalTokens,
      costUSD: info.acc.costUSD,
      costUnavailable: costFlags.costUnavailable,
      partialCost: costFlags.partialCost,
      cacheSavingsUSD: info.acc.cacheSavingsUSD,
      recordCount: info.acc.recordCount,
      cacheHitRate: computeHitRate(info.acc),
      shareOfTotal:
        shareDenom > 0 && !(metric === 'cost' && costFlags.costUnavailable)
          ? colVal / shareDenom
          : 0,
    };
  });

  const colDenomByKey = new Map<string, number>();
  for (const col of columns) {
    colDenomByKey.set(col.key, metric === 'cost' ? col.costUSD : col.totalTokens);
  }

  const rows: MatrixRow[] = Array.from(rowMap.entries())
    .sort((a, b) => {
      const diff = metricRankValue(b[1].acc, metric) - metricRankValue(a[1].acc, metric);
      if (diff !== 0) return diff;
      if (metric === 'cache_rate' && b[1].acc.cacheSavingsUSD !== a[1].acc.cacheSavingsUSD) {
        return b[1].acc.cacheSavingsUSD - a[1].acc.cacheSavingsUSD;
      }
      if (b[1].acc.totalTokens !== a[1].acc.totalTokens) {
        return b[1].acc.totalTokens - a[1].acc.totalTokens;
      }
      return a[0].localeCompare(b[0]);
    })
    .map(([tool, rowEntry]) => {
      const rowCost = finalizeCost(rowEntry.acc);
      const rowVal = metric === 'cost' ? rowEntry.acc.costUSD : rowEntry.acc.totalTokens;
      const cells: Record<string, MatrixCell> = {};

      for (const [colKey, cellAcc] of rowEntry.cells.entries()) {
        const cellCost = finalizeCost(cellAcc);
        const hitRate = computeHitRate(cellAcc);
        const cellMetricVal =
          metric === 'cost'
            ? cellCost.costUnavailable
              ? 0
              : cellAcc.costUSD
            : metric === 'tokens'
              ? cellAcc.totalTokens
              : (hitRate ?? 0);
        const intensity = computeIntensity(metric, cellMetricVal, maxCellMetricVal);
        const cellShareVal = metric === 'cost' ? cellAcc.costUSD : cellAcc.totalTokens;
        const canComputeShare = !(metric === 'cost' && cellCost.costUnavailable);
        const colDenom = colDenomByKey.get(colKey) ?? 0;

        cells[colKey] = {
          tool,
          colKey,
          models: Array.from(cellAcc.models).sort(),
          subModels: finalizeSubModels(cellAcc, metric),
          inputTokens: cellAcc.inputTokens,
          outputTokens: cellAcc.outputTokens,
          cacheReadTokens: cellAcc.cacheReadTokens,
          cacheWriteTokens: cellAcc.cacheWriteTokens,
          totalTokens: cellAcc.totalTokens,
          costUSD: cellAcc.costUSD,
          inputCostUSD: cellAcc.inputCostUSD,
          outputCostUSD: cellAcc.outputCostUSD,
          cacheReadCostUSD: cellAcc.cacheReadCostUSD,
          cacheWriteCostUSD: cellAcc.cacheWriteCostUSD,
          costUnavailable: cellCost.costUnavailable,
          partialCost: cellCost.partialCost,
          costPerMillion: computeCostPerMillion(
            cellAcc.totalTokens,
            cellAcc.costUSD,
            cellCost.costUnavailable,
            cellCost.partialCost
          ),
          cacheSavingsUSD: cellAcc.cacheSavingsUSD,
          recordCount: cellAcc.recordCount,
          cacheHitRate: hitRate,
          shareOfTotal: shareDenom > 0 && canComputeShare ? cellShareVal / shareDenom : 0,
          shareOfRow: rowVal > 0 && canComputeShare ? cellShareVal / rowVal : 0,
          shareOfCol: colDenom > 0 && canComputeShare ? cellShareVal / colDenom : 0,
          intensity,
        };
      }

      return {
        tool,
        inputTokens: rowEntry.acc.inputTokens,
        outputTokens: rowEntry.acc.outputTokens,
        cacheReadTokens: rowEntry.acc.cacheReadTokens,
        cacheWriteTokens: rowEntry.acc.cacheWriteTokens,
        totalTokens: rowEntry.acc.totalTokens,
        costUSD: rowEntry.acc.costUSD,
        costUnavailable: rowCost.costUnavailable,
        partialCost: rowCost.partialCost,
        cacheSavingsUSD: rowEntry.acc.cacheSavingsUSD,
        recordCount: rowEntry.acc.recordCount,
        cacheHitRate: computeHitRate(rowEntry.acc),
        shareOfTotal:
          shareDenom > 0 && !(metric === 'cost' && rowCost.costUnavailable)
            ? rowVal / shareDenom
            : 0,
        cells,
      };
    });

  // Build full unfolded ranking pairs for Ranking view & insights
  let maxRankedMetricVal = 0;
  for (const entry of rawPairMap.values()) {
    const val =
      metric === 'cost'
        ? entry.acc.hasUnavailable && entry.acc.costUSD === 0
          ? 0
          : entry.acc.costUSD
        : metric === 'tokens'
          ? entry.acc.totalTokens
          : (computeHitRate(entry.acc) ?? 0);
    if (val > maxRankedMetricVal) maxRankedMetricVal = val;
  }

  const rankedPairs: MatrixRankedPair[] = Array.from(rawPairMap.entries())
    .map(([key, entry]) => {
      const costFlags = finalizeCost(entry.acc);
      const hitRate = computeHitRate(entry.acc);
      const metricVal =
        metric === 'cost'
          ? costFlags.costUnavailable
            ? 0
            : entry.acc.costUSD
          : metric === 'tokens'
            ? entry.acc.totalTokens
            : (hitRate ?? 0);
      const shareVal = metric === 'cost' ? entry.acc.costUSD : entry.acc.totalTokens;
      const canComputeShare = !(metric === 'cost' && costFlags.costUnavailable);
      const rowAcc = rowMap.get(entry.tool)?.acc;
      const rowDenom = rowAcc ? (metric === 'cost' ? rowAcc.costUSD : rowAcc.totalTokens) : 0;
      const rawColAcc = rawColTotals.get(entry.colKey)?.acc;
      const rawColDenom = rawColAcc
        ? metric === 'cost'
          ? rawColAcc.costUSD
          : rawColAcc.totalTokens
        : 0;

      return {
        key,
        tool: entry.tool,
        colKey: entry.colKey,
        colLabel: entry.colLabel,
        color: entry.color,
        models: Array.from(entry.acc.models).sort(),
        subModels: finalizeSubModels(entry.acc, metric),
        inputTokens: entry.acc.inputTokens,
        outputTokens: entry.acc.outputTokens,
        cacheReadTokens: entry.acc.cacheReadTokens,
        cacheWriteTokens: entry.acc.cacheWriteTokens,
        totalTokens: entry.acc.totalTokens,
        costUSD: entry.acc.costUSD,
        inputCostUSD: entry.acc.inputCostUSD,
        outputCostUSD: entry.acc.outputCostUSD,
        cacheReadCostUSD: entry.acc.cacheReadCostUSD,
        cacheWriteCostUSD: entry.acc.cacheWriteCostUSD,
        costUnavailable: costFlags.costUnavailable,
        partialCost: costFlags.partialCost,
        costPerMillion: computeCostPerMillion(
          entry.acc.totalTokens,
          entry.acc.costUSD,
          costFlags.costUnavailable,
          costFlags.partialCost
        ),
        cacheSavingsUSD: entry.acc.cacheSavingsUSD,
        recordCount: entry.acc.recordCount,
        cacheHitRate: hitRate,
        shareOfTotal: shareDenom > 0 && canComputeShare ? shareVal / shareDenom : 0,
        shareOfTool: rowDenom > 0 && canComputeShare ? shareVal / rowDenom : 0,
        shareOfCol: rawColDenom > 0 && canComputeShare ? shareVal / rawColDenom : 0,
        intensity: computeIntensity(metric, metricVal, maxRankedMetricVal),
      };
    })
    .sort((a, b) => {
      if (metric === 'cost') {
        const av = a.costUnavailable ? -1 : a.costUSD;
        const bv = b.costUnavailable ? -1 : b.costUSD;
        if (bv !== av) return bv - av;
      } else if (metric === 'cache_rate') {
        const av = a.cacheHitRate ?? -1;
        const bv = b.cacheHitRate ?? -1;
        if (bv !== av) return bv - av;
        if (b.cacheSavingsUSD !== a.cacheSavingsUSD) return b.cacheSavingsUSD - a.cacheSavingsUSD;
      }
      if (b.totalTokens !== a.totalTokens) return b.totalTokens - a.totalTokens;
      if (a.tool !== b.tool) return a.tool.localeCompare(b.tool);
      return a.colKey.localeCompare(b.colKey);
    });

  // Compute insights across all unfolded active pairs with statistical significance guards
  let topPair: MatrixTopPairInsight | null = null;
  let topPairScore = -1;
  let topSavingsPair: MatrixTopSavingsInsight | null = null;
  let bestCachePairSig: MatrixBestCacheInsight | null = null;
  let bestCachePairFallback: MatrixBestCacheInsight | null = null;

  for (const pair of rankedPairs) {
    const score =
      metric === 'cost' ? (pair.costUnavailable ? -1 : pair.costUSD) : pair.totalTokens;
    if (
      score > topPairScore ||
      (score === topPairScore && topPair && pair.totalTokens > topPair.totalTokens)
    ) {
      topPairScore = score;
      topPair = {
        tool: pair.tool,
        colKey: pair.colKey,
        colLabel: pair.colLabel,
        models: pair.models,
        costUSD: pair.costUSD,
        costUnavailable: pair.costUnavailable,
        partialCost: pair.partialCost,
        totalTokens: pair.totalTokens,
        share: pair.shareOfTotal,
        cacheHitRate: pair.cacheHitRate,
      };
    }

    if (
      pair.cacheSavingsUSD > 0 &&
      (!topSavingsPair ||
        pair.cacheSavingsUSD > topSavingsPair.savingsUSD ||
        (pair.cacheSavingsUSD === topSavingsPair.savingsUSD &&
          pair.totalTokens > topSavingsPair.totalTokens))
    ) {
      topSavingsPair = {
        tool: pair.tool,
        colKey: pair.colKey,
        colLabel: pair.colLabel,
        models: pair.models,
        savingsUSD: pair.cacheSavingsUSD,
        cacheHitRate: pair.cacheHitRate,
        totalTokens: pair.totalTokens,
      };
    }

    if (pair.cacheHitRate !== null && pair.cacheReadTokens > 0) {
      const candidate: MatrixBestCacheInsight = {
        tool: pair.tool,
        colKey: pair.colKey,
        colLabel: pair.colLabel,
        models: pair.models,
        rate: pair.cacheHitRate,
        savingsUSD: pair.cacheSavingsUSD,
      };
      const isBetter = (curr: MatrixBestCacheInsight | null) =>
        !curr ||
        candidate.rate > curr.rate ||
        (candidate.rate === curr.rate && candidate.savingsUSD > curr.savingsUSD);

      if (hasCacheSignificance(pair) && isBetter(bestCachePairSig)) {
        bestCachePairSig = candidate;
      }
      if (isBetter(bestCachePairFallback)) {
        bestCachePairFallback = candidate;
      }
    }
  }

  const bestCachePair = bestCachePairSig ?? bestCachePairFallback;

  // Cross-tool cache gap across unfolded columns with significance floor
  const pairsByRawCol = new Map<string, MatrixRankedPair[]>();
  for (const pair of rankedPairs) {
    let bucket = pairsByRawCol.get(pair.colKey);
    if (!bucket) {
      bucket = [];
      pairsByRawCol.set(pair.colKey, bucket);
    }
    bucket.push(pair);
  }

  let cacheGap: MatrixCacheGapInsight | null = null;
  for (const [colKey, colInfo] of rawColTotals.entries()) {
    const colPairs = pairsByRawCol.get(colKey);
    if (!colPairs || colPairs.length < 2) continue;
    const minTokens =
      colInfo.acc.totalTokens >= 1000
        ? Math.min(CACHE_SIGNIFICANCE_MIN_TOKENS, colInfo.acc.totalTokens * 0.01)
        : 0;
    const eligible: Array<{ tool: string; rate: number }> = [];
    for (const pair of colPairs) {
      if (pair.cacheHitRate === null) continue;
      if (!hasCacheSignificance(pair)) continue;
      if (pair.totalTokens < minTokens) continue;
      eligible.push({ tool: pair.tool, rate: pair.cacheHitRate });
    }
    if (eligible.length < 2) continue;
    eligible.sort((a, b) => b.rate - a.rate || a.tool.localeCompare(b.tool));
    const best = eligible[0];
    const worst = eligible[eligible.length - 1];
    const diffPoints = (best.rate - worst.rate) * 100;
    if (diffPoints >= 1 && (!cacheGap || diffPoints > cacheGap.diffPoints)) {
      cacheGap = {
        colKey,
        colLabel: colInfo.label,
        models: Array.from(colInfo.acc.models).sort(),
        tools: [best.tool, worst.tool],
        bestTool: best.tool,
        bestRate: best.rate,
        worstTool: worst.tool,
        worstRate: worst.rate,
        diffPoints,
      };
    }
  }

  return {
    columns,
    rows,
    rankedPairs,
    hiddenModelCount,
    maxCellMetricVal,
    heatLegend: buildHeatLegend(metric, maxCellMetricVal),
    minorFilter,
    totalTokens: grandTotal.totalTokens,
    totalCostUSD: grandTotal.costUSD,
    totalCostUnavailable: grandCost.costUnavailable,
    totalPartialCost: grandCost.partialCost,
    totalCacheHitRate: computeHitRate(grandTotal),
    insights: {
      topPair,
      topSavingsPair,
      cacheGap,
      bestCachePair,
      toolCount: distinctTools.size,
      modelCount: distinctModels.size,
      pairCount: activePairs.size,
    },
  };
}
