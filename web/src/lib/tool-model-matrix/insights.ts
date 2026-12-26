import {
  CACHE_RATE_INTENSITY_EXPONENT,
  CACHE_RATE_LEGEND_STOPS,
  CACHE_SIGNIFICANCE_MIN_RECORDS,
  CACHE_SIGNIFICANCE_MIN_TOKENS,
  HEAT_LEGEND_LEVELS,
  type Accumulator,
  type MatrixBestCacheInsight,
  type MatrixCacheGapInsight,
  type MatrixHeatStop,
  type MatrixInsights,
  type MatrixMetric,
  type MatrixRankedPair,
  type MatrixTopPairInsight,
  type MatrixTopSavingsInsight,
} from './types.js';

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

export function computeIntensity(metric: MatrixMetric, value: number, maxVal: number): number {
  if (value <= 0) return 0;
  if (metric === 'cache_rate') {
    const clamped = Math.min(1, Math.max(0, value));
    return Math.min(1, Math.max(0, Math.pow(clamped, CACHE_RATE_INTENSITY_EXPONENT)));
  }
  if (maxVal <= 0) return 0;
  const ratio = Math.min(1, Math.max(0, value / maxVal));
  return Math.min(1, Math.max(0, Math.sqrt(ratio)));
}

export function buildHeatLegend(metric: MatrixMetric, maxCellMetricVal: number): MatrixHeatStop[] {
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

export function computeMatrixInsights(params: {
  rankedPairs: MatrixRankedPair[];
  rawColTotals: Map<string, { label: string; color: string; acc: Accumulator }>;
  metric: MatrixMetric;
  toolCount: number;
  modelCount: number;
  pairCount: number;
}): MatrixInsights {
  const { rankedPairs, rawColTotals, metric, toolCount, modelCount, pairCount } = params;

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
    topPair,
    topSavingsPair,
    cacheGap,
    bestCachePair,
    toolCount,
    modelCount,
    pairCount,
  };
}
