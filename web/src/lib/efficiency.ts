import type { BreakdownItem, KPISummary } from '../types/api.js';

export type EfficiencySortKey = 'savings' | 'cache_rate' | 'cost' | 'avg_tokens' | 'cost_per_m' | 'io_ratio';

export interface EfficiencyRow {
  key: string;
  label: string;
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
  ioRatio: number | null;
  regularIoRatio: number | null;
  avgTokensPerRecord: number;
  avgCostPerRecord: number | null;
  effectiveCostPerMillion: number | null;
}

export interface EfficiencyOverview {
  effectiveCostPerMillion: number | null;
  overallIoRatio: number | null;
  overallRegularIoRatio: number | null;
  avgTokensPerRecord: number;
  topSaver: EfficiencyRow | null;
}

export function computeEfficiencyRows(items: BreakdownItem[]): EfficiencyRow[] {
  return items.map((item) => {
    const input = Math.max(0, item.input_tokens);
    const output = Math.max(0, item.output_tokens);
    const cacheRead = Math.max(0, item.cache_read_tokens);
    const cacheWrite = Math.max(0, item.cache_write_tokens);
    const total = Math.max(0, item.total_tokens);
    const records = Math.max(0, item.record_count);
    const costUnavailable = Boolean(item.cost_unavailable);
    const partialCost = Boolean(item.partial_cost);
    const costUSD = costUnavailable ? 0 : Math.max(0, item.cost_usd);
    const cacheSavingsUSD = Math.max(0, item.cache_savings_usd ?? 0);

    const cacheDenom = input + cacheRead + cacheWrite;
    const cacheHitRate = cacheDenom > 0 ? cacheRead / cacheDenom : null;
    const ioRatio = output > 0 ? cacheDenom / output : null;
    const regularIoRatio = output > 0 ? input / output : null;
    const avgTokensPerRecord = records > 0 ? total / records : 0;
    const avgCostPerRecord = !costUnavailable && !partialCost && records > 0 ? costUSD / records : null;
    const effectiveCostPerMillion = !costUnavailable && !partialCost && total > 0 ? (costUSD / total) * 1_000_000 : null;

    return {
      key: item.key,
      label: item.label || item.key,
      inputTokens: input,
      outputTokens: output,
      cacheReadTokens: cacheRead,
      cacheWriteTokens: cacheWrite,
      totalTokens: total,
      costUSD,
      costUnavailable,
      partialCost,
      cacheSavingsUSD,
      recordCount: records,
      cacheHitRate,
      ioRatio,
      regularIoRatio,
      avgTokensPerRecord,
      avgCostPerRecord,
      effectiveCostPerMillion,
    };
  });
}

function metricValue(row: EfficiencyRow, sortBy: EfficiencySortKey): number | null {
  switch (sortBy) {
    case 'savings':
      return row.cacheSavingsUSD > 0 ? row.cacheSavingsUSD : null;
    case 'cache_rate':
      return row.cacheHitRate;
    case 'cost':
      return row.costUnavailable ? null : row.costUSD;
    case 'avg_tokens':
      return row.recordCount > 0 ? row.avgTokensPerRecord : null;
    case 'cost_per_m':
      return row.effectiveCostPerMillion;
    case 'io_ratio':
      return row.regularIoRatio ?? row.ioRatio;
  }
}

export function sortEfficiencyRows(rows: EfficiencyRow[], sortBy: EfficiencySortKey): EfficiencyRow[] {
  return [...rows].sort((a, b) => {
    const av = metricValue(a, sortBy);
    const bv = metricValue(b, sortBy);
    if (av === null && bv !== null) return 1;
    if (av !== null && bv === null) return -1;
    if (av !== null && bv !== null && av !== bv) return bv - av;
    if (a.totalTokens !== b.totalTokens) return b.totalTokens - a.totalTokens;
    return a.key.localeCompare(b.key);
  });
}

export function summarizeEfficiency(rows: EfficiencyRow[], kpi?: KPISummary, incompleteCost = false): EfficiencyOverview {
  const totalTokens = kpi?.total_tokens ?? rows.reduce((s, r) => s + r.totalTokens, 0);
  const totalCost = kpi?.total_cost_usd ?? rows.reduce((s, r) => s + (r.costUnavailable ? 0 : r.costUSD), 0);
  const totalRecords = kpi?.record_count ?? rows.reduce((s, r) => s + r.recordCount, 0);
  const regularInput = kpi?.input_tokens ?? rows.reduce((s, r) => s + r.inputTokens, 0);
  const totalInput =
    regularInput +
    (kpi?.cache_read_tokens ?? rows.reduce((s, r) => s + r.cacheReadTokens, 0)) +
    (kpi?.cache_write_tokens ?? rows.reduce((s, r) => s + r.cacheWriteTokens, 0));
  const totalOutput = kpi?.output_tokens ?? rows.reduce((s, r) => s + r.outputTokens, 0);

  let topSaver: EfficiencyRow | null = null;
  for (const row of rows) {
    if (row.cacheSavingsUSD > 0 && (!topSaver || row.cacheSavingsUSD > topSaver.cacheSavingsUSD)) {
      topSaver = row;
    }
  }

  return {
    effectiveCostPerMillion: !incompleteCost && totalTokens > 0 ? (totalCost / totalTokens) * 1_000_000 : null,
    overallIoRatio: totalOutput > 0 ? totalInput / totalOutput : null,
    overallRegularIoRatio: totalOutput > 0 ? regularInput / totalOutput : null,
    avgTokensPerRecord: totalRecords > 0 ? totalTokens / totalRecords : 0,
    topSaver,
  };
}
