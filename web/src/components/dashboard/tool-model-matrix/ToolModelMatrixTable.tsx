import type * as React from 'react';
import { Check } from 'lucide-react';
import { ModelIcon, ToolIcon } from '@/components/icons/BrandIcon';
import { useI18n } from '@/contexts/I18nContext';
import { MAX_MULTI_FILTER_ITEMS } from '@/lib/analyticsQuery';
import type {
  MatrixCell,
  MatrixColumn,
  MatrixMetric,
  MatrixRow,
  ToolModelMatrixData,
} from '@/lib/toolModelMatrix';
import { cn, formatPercent, formatTokens } from '@/lib/utils';
import {
  formatSharePercent,
  getHeatStyle,
  getMetricTierBarClass,
  getMetricValueTextClass,
} from './heatStyles';

export interface ToolModelMatrixTableProps {
  matrix: ToolModelMatrixData;
  visibleRows: MatrixRow[];
  metric: MatrixMetric;
  isDark: boolean;
  selectedTools: Set<string>;
  selectedModels: Set<string>;
  hoveredMatrix: { tool: string; colKey: string } | null;
  scrollEdge: { left: boolean; right: boolean };
  tableWidthStyle: React.CSSProperties;
  setScrollEl: (el: HTMLDivElement | null) => void;
  onScroll: () => void;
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
  onOpenCellPopover: (el: HTMLElement, cell: MatrixCell, col: MatrixColumn, colLabel: string) => void;
  onClosePopover: () => void;
  onSelectTool?: (tool: string, additive?: boolean) => void;
  onCellClick: (tool: string, models: string[], isOtherCol: boolean, e: React.MouseEvent) => void;
  onColumnClick: (col: MatrixColumn, e: React.MouseEvent) => void;
}

export function ToolModelMatrixTable({
  matrix,
  visibleRows,
  metric,
  isDark,
  selectedTools,
  selectedModels,
  hoveredMatrix,
  scrollEdge,
  tableWidthStyle,
  setScrollEl,
  onScroll,
  resolveColumnLabel,
  formatAmount,
  formatCellPrimary,
  formatCellSecondary,
  onOpenCellPopover,
  onClosePopover,
  onSelectTool,
  onCellClick,
  onColumnClick,
}: ToolModelMatrixTableProps) {
  const { t } = useI18n();

  return (
    <div className="relative hidden sm:block">
      {scrollEdge.right && (
        <div
          aria-hidden="true"
          className="pointer-events-none absolute inset-y-0 right-0 z-20 w-8 bg-gradient-to-l from-card via-card/75 to-transparent"
        />
      )}
      <div ref={setScrollEl} onScroll={onScroll} className="overflow-x-auto">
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
                  'sticky left-0 z-10 w-[132px] bg-card p-0 align-top font-medium',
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
                      'px-1 py-1.5 align-top text-right font-medium transition-colors',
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
                      onClick={(e) => onColumnClick(col, e)}
                      className={cn(
                        'inline-flex max-w-full cursor-pointer items-start justify-end gap-1.5 rounded px-1 py-0.5 text-right transition-colors hover:bg-muted/70 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring',
                        allSelected &&
                          'bg-foreground/10 text-foreground ring-1 ring-foreground/60',
                        isColHovered && 'text-foreground'
                      )}
                    >
                      {col.isOther ? (
                        <span
                          className="mt-[3.5px] inline-block h-2 w-2 shrink-0 rounded-full"
                          style={{ backgroundColor: col.color }}
                          aria-hidden="true"
                        />
                      ) : (
                        <ModelIcon model={col.key} className="mt-[1px] h-3.5 w-3.5" />
                      )}
                      <span className="line-clamp-2 break-words font-mono text-[11px] leading-[1.3]">
                        {colLabel}
                      </span>
                    </button>
                  </th>
                );
              })}

              <th className="w-[88px] py-2 pl-2 pr-2.5 align-top text-right font-medium">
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
                      className="relative z-10 flex w-full cursor-pointer items-center gap-2 py-2.5 pl-2.5 pr-3 text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-border-strong"
                      title={row.tool}
                    >
                      <ToolIcon tool={row.tool} className="h-3.5 w-3.5" />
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
                            'p-1 text-center text-[11px] text-muted-foreground/45 transition-colors dark:text-muted-foreground/40',
                            isColHovered && 'bg-muted/20 text-muted-foreground/70'
                          )}
                        >
                          —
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
                            onOpenCellPopover(e.currentTarget, cell, col, colLabel)
                          }
                          onFocus={(e) =>
                            onOpenCellPopover(e.currentTarget, cell, col, colLabel)
                          }
                          onMouseLeave={onClosePopover}
                          onBlur={onClosePopover}
                          onClick={(e) =>
                            onCellClick(row.tool, cell.models, col.isOther, e)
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

          <tfoot className="bg-card">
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
  );
}
