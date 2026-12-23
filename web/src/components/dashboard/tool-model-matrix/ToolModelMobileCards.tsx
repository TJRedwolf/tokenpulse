import type * as React from 'react';
import { Check } from 'lucide-react';
import { ModelIcon, ToolIcon } from '@/components/icons/BrandIcon';
import { CollapsibleSection } from '@/components/ui/smooth-height';
import { MAX_MULTI_FILTER_ITEMS } from '@/lib/analyticsQuery';
import {
  DEFAULT_MATRIX_MAX_ROWS,
  type MatrixCell,
  type MatrixColumn,
  type MatrixMetric,
  type MatrixRow,
} from '@/lib/toolModelMatrix';
import { cn, formatPercent, formatTokens } from '@/lib/utils';
import {
  getHeatStyle,
  getMetricTierBarClass,
  getMetricValueTextClass,
} from './heatStyles';

export interface ToolModelMobileCardsProps {
  rows: MatrixRow[];
  showAllRows: boolean;
  resetKey?: string | number;
  toggleAnchorRef?: React.RefObject<HTMLElement | null>;
  columns: MatrixColumn[];
  metric: MatrixMetric;
  isDark: boolean;
  selectedTools: Set<string>;
  selectedModels: Set<string>;
  resolveColumnLabel: (col: MatrixColumn) => string;
  formatAmount: (costUSD: number, unavailable: boolean, partial: boolean) => string;
  formatCellPrimary: (
    cell: Pick<MatrixCell, 'costUSD' | 'costUnavailable' | 'partialCost' | 'cacheHitRate' | 'totalTokens'>
  ) => string;
  formatCellSecondary: (
    cell: Pick<
      MatrixCell,
      'costUSD' | 'costUnavailable' | 'partialCost' | 'cacheSavingsUSD' | 'totalTokens'
    >
  ) => string;
  onSelectTool?: (tool: string, additive?: boolean) => void;
  onCellClick: (tool: string, models: string[], isOtherCol: boolean, e: React.MouseEvent) => void;
}

export function ToolModelMobileCards({
  rows,
  showAllRows,
  resetKey,
  toggleAnchorRef,
  columns,
  metric,
  isDark,
  selectedTools,
  selectedModels,
  resolveColumnLabel,
  formatAmount,
  formatCellPrimary,
  formatCellSecondary,
  onSelectTool,
  onCellClick,
}: ToolModelMobileCardsProps) {
  const primaryRows = rows.slice(0, DEFAULT_MATRIX_MAX_ROWS);
  const overflowRows = rows.slice(DEFAULT_MATRIX_MAX_ROWS);

  const renderRowCard = (row: MatrixRow) => {
        const toolSelected = selectedTools.has(row.tool);
        const activeCols = columns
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
                className="inline-flex min-w-0 items-center gap-1.5 truncate font-mono text-xs font-semibold text-foreground hover:underline"
              >
                <ToolIcon tool={row.tool} className="h-3.5 w-3.5" />
                <span className="truncate">{row.tool}</span>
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
                    onClick={(e) => onCellClick(row.tool, cell.models, col.isOther, e)}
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
                        {col.isOther && cell.subModels.length !== 1 ? (
                          <span
                            className="h-2 w-2 shrink-0 rounded-full"
                            style={{ backgroundColor: dotColor }}
                            aria-hidden="true"
                          />
                        ) : (
                          <ModelIcon
                            model={col.isOther && cell.subModels.length === 1 ? cell.subModels[0].model : col.key}
                            className="h-3.5 w-3.5"
                          />
                        )}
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
  };

  return (
    <div className="sm:hidden">
      <div className="space-y-2.5">{primaryRows.map(renderRowCard)}</div>
      {overflowRows.length > 0 && (
        <CollapsibleSection
          open={showAllRows}
          resetKey={resetKey}
          anchorRef={toggleAnchorRef}
          contentClassName="space-y-2.5 pt-2.5"
        >
          {overflowRows.map(renderRowCard)}
        </CollapsibleSection>
      )}
    </div>
  );
}
