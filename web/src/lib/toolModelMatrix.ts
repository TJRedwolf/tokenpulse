export type {
  MatrixBestCacheInsight,
  MatrixCacheGapInsight,
  MatrixCell,
  MatrixCellSubModel,
  MatrixColumn,
  MatrixDisplayMode,
  MatrixHeatStop,
  MatrixInsights,
  MatrixMetric,
  MatrixMinRecords,
  MatrixMinTokens,
  MatrixMinorFilterSummary,
  MatrixRankedPair,
  MatrixRow,
  MatrixThresholdMode,
  MatrixTopPairInsight,
  MatrixTopSavingsInsight,
  MatrixView,
  ToolModelMatrixData,
} from './tool-model-matrix/types.js';

export {
  DEFAULT_MATRIX_MAX_COLS,
  DEFAULT_MATRIX_MAX_ROWS,
  DEFAULT_MATRIX_MIN_RECORDS,
  DEFAULT_MATRIX_MIN_TOKENS,
  DEFAULT_MATRIX_RANKING_ROWS,
  DEFAULT_MATRIX_THRESHOLD_MODE,
  MATRIX_MIN_RECORDS_OPTIONS,
  MATRIX_MIN_TOKENS_OPTIONS,
  MATRIX_OTHER_KEY,
} from './tool-model-matrix/types.js';

export { buildToolModelMatrix } from './tool-model-matrix/aggregate.js';
