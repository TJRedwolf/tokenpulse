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

export const CACHE_SIGNIFICANCE_MIN_RECORDS = 3;
export const CACHE_SIGNIFICANCE_MIN_TOKENS = 10_000;
export const CACHE_RATE_INTENSITY_EXPONENT = 2.2;
export const HEAT_LEGEND_LEVELS = [0.08, 0.18, 0.34, 0.62, 0.95] as const;
export const CACHE_RATE_LEGEND_STOPS = [0.35, 0.65, 0.82, 0.92, 0.97] as const;

export interface MatrixCellSubModel {
  model: string;
  color: string;
  totalTokens: number;
  costUSD: number;
  costUnavailable: boolean;
  partialCost?: boolean;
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

export interface SubModelAcc {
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

export interface Accumulator {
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
