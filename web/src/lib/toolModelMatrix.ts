import { getModelFamily } from './modelFamily.js';
import type { ToolModelBreakdown } from '../types/api.js';

export type MatrixView = 'model' | 'family';
export type MatrixMetric = 'cost' | 'tokens' | 'cache_rate';

export const MATRIX_OTHER_KEY = '__other__';
export const DEFAULT_MATRIX_MAX_COLS = 6;
export const DEFAULT_MATRIX_MAX_ROWS = 8;

export interface MatrixCell {
  tool: string;
  colKey: string;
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

export interface MatrixTopPairInsight {
  tool: string;
  colKey: string;
  colLabel: string;
  costUSD: number;
  costUnavailable: boolean;
  partialCost: boolean;
  totalTokens: number;
  share: number;
  cacheHitRate: number | null;
}

export interface MatrixCacheGapInsight {
  colKey: string;
  colLabel: string;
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
  rate: number;
  savingsUSD: number;
}

export interface MatrixInsights {
  topPair: MatrixTopPairInsight | null;
  cacheGap: MatrixCacheGapInsight | null;
  bestCachePair: MatrixBestCacheInsight | null;
  toolCount: number;
  modelCount: number;
  pairCount: number;
}

export interface ToolModelMatrixData {
  columns: MatrixColumn[];
  rows: MatrixRow[];
  totalTokens: number;
  totalCostUSD: number;
  totalCostUnavailable: boolean;
  totalPartialCost: boolean;
  totalCacheHitRate: number | null;
  insights: MatrixInsights;
}

interface Accumulator {
  models: Set<string>;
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

function emptyAcc(): Accumulator {
  return {
    models: new Set<string>(),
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
}

function addItemToAcc(acc: Accumulator, item: ToolModelBreakdown) {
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
  acc.cacheSavingsUSD += item.cache_savings_usd ?? 0;
  acc.recordCount += item.record_count;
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

function finalizeCost(acc: { costUSD: number; hasUnavailable: boolean }): {
  costUnavailable: boolean;
  partialCost: boolean;
} {
  return {
    costUnavailable: acc.hasUnavailable && acc.costUSD === 0,
    partialCost: acc.hasUnavailable && acc.costUSD > 0,
  };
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

export function buildToolModelMatrix(
  items: ToolModelBreakdown[],
  options: {
    view: MatrixView;
    metric: MatrixMetric;
    isDark: boolean;
    maxCols?: number;
  }
): ToolModelMatrixData {
  const { view, metric, isDark, maxCols = DEFAULT_MATRIX_MAX_COLS } = options;

  if (!items.length) {
    return {
      columns: [],
      rows: [],
      totalTokens: 0,
      totalCostUSD: 0,
      totalCostUnavailable: false,
      totalPartialCost: false,
      totalCacheHitRate: null,
      insights: {
        topPair: null,
        cacheGap: null,
        bestCachePair: null,
        toolCount: 0,
        modelCount: 0,
        pairCount: 0,
      },
    };
  }

  const grandTotal = emptyAcc();
  const distinctTools = new Set<string>();
  const distinctModels = new Set<string>();
  const rawColTotals = new Map<string, { label: string; color: string; acc: Accumulator }>();

  for (const item of items) {
    if (item.total_tokens <= 0 && item.record_count <= 0) continue;
    distinctTools.add(item.tool);
    distinctModels.add(item.model);
    addItemToAcc(grandTotal, item);

    const fam = getModelFamily(item.model, isDark);
    const colKey = view === 'family' ? fam.family : item.model;
    const colLabel = view === 'family' ? fam.family : item.model;
    let col = rawColTotals.get(colKey);
    if (!col) {
      col = { label: colLabel, color: fam.color, acc: emptyAcc() };
      rawColTotals.set(colKey, col);
    }
    addItemToAcc(col.acc, item);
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

  const keepLimit = view === 'model' && sortedRawCols.length > maxCols + 1 ? maxCols : sortedRawCols.length;
  const keptColKeys = new Set(sortedRawCols.slice(0, keepLimit).map(([k]) => k));
  const hasOtherCol = keepLimit < sortedRawCols.length;
  const otherColor = isDark ? '#71717a' : '#6b7280';

  const colMap = new Map<string, { label: string; color: string; isOther: boolean; acc: Accumulator }>();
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
  const activePairs = new Set<string>();

  for (const item of items) {
    if (item.total_tokens <= 0 && item.record_count <= 0) continue;
    activePairs.add(`${item.tool}\x00${item.model}`);
    const fam = getModelFamily(item.model, isDark);
    const rawKey = view === 'family' ? fam.family : item.model;
    const colKey = keptColKeys.has(rawKey) ? rawKey : MATRIX_OTHER_KEY;

    const colEntry = colMap.get(colKey);
    if (colEntry) {
      addItemToAcc(colEntry.acc, item);
    }

    let rowEntry = rowMap.get(item.tool);
    if (!rowEntry) {
      rowEntry = { acc: emptyAcc(), cells: new Map<string, Accumulator>() };
      rowMap.set(item.tool, rowEntry);
    }
    addItemToAcc(rowEntry.acc, item);

    let cellAcc = rowEntry.cells.get(colKey);
    if (!cellAcc) {
      cellAcc = emptyAcc();
      rowEntry.cells.set(colKey, cellAcc);
    }
    addItemToAcc(cellAcc, item);
  }

  const grandCost = finalizeCost(grandTotal);
  const shareDenom =
    metric === 'cost' ? grandTotal.costUSD : grandTotal.totalTokens;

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
      shareOfTotal: shareDenom > 0 && !(metric === 'cost' && costFlags.costUnavailable) ? colVal / shareDenom : 0,
    };
  });

  const colLabelByKey = new Map(columns.map((c) => [c.key, c.label]));

  const rows: MatrixRow[] = Array.from(rowMap.entries())
    .sort((a, b) => {
      const diff = metricRankValue(b[1].acc, metric) - metricRankValue(a[1].acc, metric);
      if (diff !== 0) return diff;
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
        const intensity =
          metric === 'cache_rate'
            ? hitRate ?? 0
            : maxCellMetricVal > 0
              ? cellMetricVal / maxCellMetricVal
              : 0;
        const cellShareVal = metric === 'cost' ? cellAcc.costUSD : cellAcc.totalTokens;

        cells[colKey] = {
          tool,
          colKey,
          models: Array.from(cellAcc.models).sort(),
          inputTokens: cellAcc.inputTokens,
          outputTokens: cellAcc.outputTokens,
          cacheReadTokens: cellAcc.cacheReadTokens,
          cacheWriteTokens: cellAcc.cacheWriteTokens,
          totalTokens: cellAcc.totalTokens,
          costUSD: cellAcc.costUSD,
          costUnavailable: cellCost.costUnavailable,
          partialCost: cellCost.partialCost,
          cacheSavingsUSD: cellAcc.cacheSavingsUSD,
          recordCount: cellAcc.recordCount,
          cacheHitRate: hitRate,
          shareOfTotal:
            shareDenom > 0 && !(metric === 'cost' && cellCost.costUnavailable)
              ? cellShareVal / shareDenom
              : 0,
          intensity: Math.min(1, Math.max(0, intensity)),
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

  // Compute insights across non-__other__ columns
  let topPair: MatrixTopPairInsight | null = null;
  let topPairScore = -1;
  let bestCachePair: MatrixBestCacheInsight | null = null;

  for (const row of rows) {
    for (const cell of Object.values(row.cells)) {
      if (cell.colKey === MATRIX_OTHER_KEY) continue;
      const score =
        metric === 'cost'
          ? cell.costUnavailable
            ? -1
            : cell.costUSD
          : cell.totalTokens;
      if (
        score > topPairScore ||
        (score === topPairScore && topPair && cell.totalTokens > topPair.totalTokens)
      ) {
        topPairScore = score;
        topPair = {
          tool: row.tool,
          colKey: cell.colKey,
          colLabel: colLabelByKey.get(cell.colKey) ?? cell.colKey,
          costUSD: cell.costUSD,
          costUnavailable: cell.costUnavailable,
          partialCost: cell.partialCost,
          totalTokens: cell.totalTokens,
          share: cell.shareOfTotal,
          cacheHitRate: cell.cacheHitRate,
        };
      }

      if (
        cell.cacheHitRate !== null &&
        cell.cacheReadTokens > 0 &&
        (!bestCachePair ||
          cell.cacheHitRate > bestCachePair.rate ||
          (cell.cacheHitRate === bestCachePair.rate &&
            cell.cacheSavingsUSD > bestCachePair.savingsUSD))
      ) {
        bestCachePair = {
          tool: row.tool,
          colKey: cell.colKey,
          colLabel: colLabelByKey.get(cell.colKey) ?? cell.colKey,
          rate: cell.cacheHitRate,
          savingsUSD: cell.cacheSavingsUSD,
        };
      }
    }
  }

  let cacheGap: MatrixCacheGapInsight | null = null;
  for (const col of columns) {
    if (col.isOther) continue;
    const minTokens = col.totalTokens >= 1000 ? Math.min(1000, col.totalTokens * 0.01) : 0;
    const eligible: Array<{ tool: string; rate: number }> = [];
    for (const row of rows) {
      const cell = row.cells[col.key];
      if (!cell || cell.cacheHitRate === null || cell.totalTokens < minTokens) continue;
      eligible.push({ tool: row.tool, rate: cell.cacheHitRate });
    }
    if (eligible.length < 2) continue;
    eligible.sort((a, b) => b.rate - a.rate || a.tool.localeCompare(b.tool));
    const best = eligible[0];
    const worst = eligible[eligible.length - 1];
    const diffPoints = (best.rate - worst.rate) * 100;
    if (diffPoints >= 1 && (!cacheGap || diffPoints > cacheGap.diffPoints)) {
      cacheGap = {
        colKey: col.key,
        colLabel: col.label,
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
    totalTokens: grandTotal.totalTokens,
    totalCostUSD: grandTotal.costUSD,
    totalCostUnavailable: grandCost.costUnavailable,
    totalPartialCost: grandCost.partialCost,
    totalCacheHitRate: computeHitRate(grandTotal),
    insights: {
      topPair,
      cacheGap,
      bestCachePair,
      toolCount: distinctTools.size,
      modelCount: distinctModels.size,
      pairCount: activePairs.size,
    },
  };
}
