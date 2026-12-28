import { finalizeCostFlags, hasMissingCost, knownCost } from '../costAggregation.js';
import { getModelFamily } from '../modelFamily.js';
import type { ToolModelBreakdown } from '../../types/api.js';
import {
  DEFAULT_MATRIX_MAX_COLS,
  DEFAULT_MATRIX_THRESHOLD_MODE,
  MATRIX_OTHER_KEY,
  type Accumulator,
  type MatrixCell,
  type MatrixCellSubModel,
  type MatrixColumn,
  type MatrixMetric,
  type MatrixMinorFilterSummary,
  type MatrixRankedPair,
  type MatrixRow,
  type MatrixThresholdMode,
  type MatrixView,
  type SubModelAcc,
  type ToolModelMatrixData,
} from './types.js';
import { buildHeatLegend, computeIntensity, computeMatrixInsights } from './insights.js';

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
  const cost = knownCost(item);
  const missing = hasMissingCost(item);
  acc.models.add(item.model);
  acc.inputTokens += item.input_tokens;
  acc.outputTokens += item.output_tokens;
  acc.cacheReadTokens += item.cache_read_tokens;
  acc.cacheWriteTokens += item.cache_write_tokens;
  acc.totalTokens += item.total_tokens;
  acc.costUSD += cost;
  acc.hasUnavailable ||= missing;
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
  sub.costUSD += cost;
  sub.hasUnavailable ||= missing;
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

function finalizeCost(acc: { costUSD: number; hasUnavailable: boolean }): {
  costUnavailable: boolean;
  partialCost: boolean;
} {
  const flags = finalizeCostFlags(acc.costUSD, acc.hasUnavailable);
  return {
    costUnavailable: flags.cost_unavailable,
    partialCost: flags.partial_cost,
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
    return finalizeCost(acc).costUnavailable ? -1 : acc.costUSD;
  }
  if (metric === 'cache_rate') {
    const rate = computeHitRate(acc);
    return rate === null ? -1 : rate;
  }
  return acc.totalTokens;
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
      partialCost: flags.partialCost,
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

function applyMinorThresholdFilter(
  validItems: ToolModelBreakdown[],
  thresholdMode: MatrixThresholdMode,
  minThreshold: number,
  emptyMinorFilter: MatrixMinorFilterSummary
): { activeItems: ToolModelBreakdown[]; minorFilter: MatrixMinorFilterSummary } {
  // Apply price-agnostic absolute volume threshold (Token count or Record count) before aggregation
  // so cheap/free models are never penalized and low-volume noise does not clutter sparse matrices.
  if (minThreshold <= 0 || validItems.length <= 1) {
    return { activeItems: validItems, minorFilter: emptyMinorFilter };
  }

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
    return {
      activeItems: validItems,
      minorFilter: {
        ...emptyMinorFilter,
        bypassed: true,
      },
    };
  }

  if (hidden.length === 0) {
    return { activeItems: validItems, minorFilter: emptyMinorFilter };
  }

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
    hiddenCostUSD += knownCost(item);
  }

  return {
    activeItems: kept,
    minorFilter: {
      mode: thresholdMode,
      threshold: minThreshold,
      hiddenPairCount: hidden.length,
      hiddenToolCount,
      hiddenTokens,
      hiddenRecords,
      hiddenCostUSD,
      bypassed: false,
    },
  };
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

  // “占本期”始终以筛选微量组合前的全量数据为准，缓存率视图沿用 Token 占比。
  const shareDenom = validItems.reduce(
    (sum, item) => sum + (metric === 'cost' ? knownCost(item) : item.total_tokens),
    0
  );
  const { activeItems, minorFilter } = applyMinorThresholdFilter(
    validItems,
    thresholdMode,
    minThreshold,
    emptyMinorFilter
  );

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

  let maxCellMetricVal = 0;
  for (const rowEntry of rowMap.values()) {
    for (const cellAcc of rowEntry.cells.values()) {
      const val =
        metric === 'cost'
          ? cellAcc.costUSD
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
        ? entry.acc.costUSD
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

  const insights = computeMatrixInsights({
    rankedPairs,
    rawColTotals,
    metric,
    toolCount: distinctTools.size,
    modelCount: distinctModels.size,
    pairCount: activePairs.size,
  });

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
    insights,
  };
}
