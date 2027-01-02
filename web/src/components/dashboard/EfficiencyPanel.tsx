import * as React from 'react';
import { ChevronDown } from 'lucide-react';
import { ModelIcon, ToolIcon } from '@/components/icons/BrandIcon';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card';
import { Select } from '@/components/ui/select';
import {
  CollapsibleSection,
  SmoothHeight,
  useSmoothTableCollapse,
} from '@/components/ui/smooth-height';
import { useCurrency } from '@/contexts/CurrencyContext';
import { useI18n } from '@/contexts/I18nContext';
import { useTheme } from '@/contexts/ThemeContext';
import { useMediaQuery } from '@/hooks/useMediaQuery';
import { splitDimensionValues } from '@/lib/analyticsQuery';
import {
  computeEfficiencyRows,
  sortEfficiencyRows,
  summarizeEfficiency,
  type EfficiencySortKey,
} from '@/lib/efficiency';
import { getModelFamily } from '@/lib/modelFamily';
import { cn, formatPercent, formatTokens } from '@/lib/utils';
import type { BreakdownItem, KPISummary, PricingCoverage } from '@/types/api';
import { getCacheRateBarClass, getCacheRateTextClass } from './tool-model-matrix/heatStyles';

interface EfficiencyPanelProps {
  byModel: BreakdownItem[];
  byTool: BreakdownItem[];
  kpi?: KPISummary;
  coverage?: PricingCoverage;
  selectedModel?: string;
  selectedTool?: string;
  onSelectModel?: (model: string, additive?: boolean) => void;
  onSelectTool?: (tool: string, additive?: boolean) => void;
}

type DimensionTab = 'model' | 'tool';

const DEFAULT_VISIBLE_ROWS = 8;

function formatRatio(ratio: number | null): string {
  if (ratio === null || !Number.isFinite(ratio)) return '—';
  if (ratio >= 100) return `${Math.round(ratio)} : 1`;
  return `${ratio.toFixed(1)} : 1`;
}

export function EfficiencyPanel({
  byModel,
  byTool,
  kpi,
  coverage,
  selectedModel,
  selectedTool,
  onSelectModel,
  onSelectTool,
}: EfficiencyPanelProps) {
  const { theme } = useTheme();
  const { t } = useI18n();
  const { formatCost } = useCurrency();
  const isDark = theme === 'dark';

  const [tab, setTab] = React.useState<DimensionTab>('model');
  const [sortBy, setSortBy] = React.useState<EfficiencySortKey>('savings');
  const [showAll, setShowAll] = React.useState(false);
  const [scrollEl, setScrollEl] = React.useState<HTMLDivElement | null>(null);
  const [scrollEdge, setScrollEdge] = React.useState({ left: false, right: false });
  const toggleBtnRef = React.useRef<HTMLButtonElement | null>(null);
  const isDesktop = useMediaQuery('(min-width: 640px)');

  const handleToggleShowAll = React.useCallback(() => {
    setShowAll((prev) => !prev);
  }, []);

  const selectedModels = React.useMemo(
    () => new Set(splitDimensionValues(selectedModel)),
    [selectedModel]
  );
  const selectedTools = React.useMemo(
    () => new Set(splitDimensionValues(selectedTool)),
    [selectedTool]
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

  const sourceItems = tab === 'model' ? byModel : byTool;
  const rows = React.useMemo(() => computeEfficiencyRows(sourceItems), [sourceItems]);
  const sortedRows = React.useMemo(() => sortEfficiencyRows(rows, sortBy), [rows, sortBy]);
  const { containerRef: tableCollapseRef, renderedCount } = useSmoothTableCollapse(
    showAll,
    DEFAULT_VISIBLE_ROWS,
    sortedRows.length,
    { resetKey: tab, anchorRef: toggleBtnRef }
  );
  const primaryMobileRows = React.useMemo(
    () => sortedRows.slice(0, DEFAULT_VISIBLE_ROWS),
    [sortedRows]
  );
  const overflowMobileRows = React.useMemo(
    () => sortedRows.slice(DEFAULT_VISIBLE_ROWS),
    [sortedRows]
  );
  const desktopRows = React.useMemo(
    () => sortedRows.slice(0, renderedCount),
    [sortedRows, renderedCount]
  );

  React.useEffect(() => {
    updateScrollEdge();
  }, [desktopRows.length, tab, updateScrollEdge]);

  const incompleteTotalCost =
    Boolean(kpi?.cost_unavailable) ||
    Boolean(kpi?.partial_cost) ||
    Boolean(coverage?.unpriced_tokens) ||
    ((kpi?.total_cost_usd ?? 0) === 0 && Boolean(coverage?.archived_tokens));
  const overview = React.useMemo(
    () => summarizeEfficiency(rows, kpi, incompleteTotalCost),
    [rows, kpi, incompleteTotalCost]
  );

  const sortOptions = React.useMemo(
    () => [
      { value: 'savings', label: t('efficiency.sort.savings') },
      { value: 'cache_rate', label: t('efficiency.sort.cache_rate') },
      { value: 'cost', label: t('efficiency.sort.cost') },
      { value: 'cost_per_m', label: t('efficiency.sort.cost_per_m') },
      { value: 'avg_tokens', label: t('efficiency.sort.avg_tokens') },
      { value: 'io_ratio', label: t('efficiency.sort.io_ratio') },
    ],
    [t]
  );

  const hasAnyItems = byModel.length > 0 || byTool.length > 0;

  return (
    <Card>
      <CardHeader className="flex flex-col gap-2.5 space-y-0 pb-3 sm:flex-row sm:items-center sm:justify-between">
        <div className="flex flex-wrap items-center gap-2.5">
          <CardTitle>{t('efficiency.title')}</CardTitle>
          <div className="inline-flex rounded-md border border-border bg-muted p-0.5 text-[11px]">
            {(['model', 'tool'] as const).map((key) => (
              <button
                key={key}
                type="button"
                aria-pressed={tab === key}
                onClick={() => {
                  setTab(key);
                  setShowAll(false);
                }}
                className={cn(
                  'cursor-pointer rounded-sm px-2 py-0.5 font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong',
                  tab === key
                    ? 'bg-card font-semibold text-foreground shadow-xs ring-1 ring-border/70 dark:ring-white/10'
                    : 'text-muted-foreground hover:text-foreground'
                )}
              >
                {t(key === 'model' ? 'efficiency.tabModel' : 'efficiency.tabTool')}
              </button>
            ))}
          </div>
        </div>

        <div className="flex items-center gap-2 self-start sm:self-auto">
          <span className="text-[11px] text-muted-foreground">{t('efficiency.sortBy')}</span>
          <Select
            aria-label={t('efficiency.sortBy')}
            value={sortBy}
            onValueChange={(v) => setSortBy(v as EfficiencySortKey)}
            options={sortOptions}
            wrapperClassName="w-36"
          />
        </div>
      </CardHeader>

      <CardContent className="space-y-4">
        {!hasAnyItems ? (
          <div className="flex h-[180px] items-center justify-center text-xs text-muted-foreground">
            {t('efficiency.empty')}
          </div>
        ) : (
          <>
            {/* Embedded Summary Strip */}
            <div className="grid grid-cols-2 overflow-hidden rounded-lg border border-border/60 bg-muted/35 dark:bg-muted/45 md:grid-cols-4">
              <div className="border-b border-r border-border/50 px-3.5 py-2.5 md:border-b-0">
                <div className="truncate text-[11px] font-medium text-muted-foreground/90">
                  {t('efficiency.costPerMillion')}
                </div>
                <div className="mt-0.5 truncate font-mono text-xs font-semibold tabular-nums text-foreground sm:text-[13px]">
                  {overview.effectiveCostPerMillion !== null
                    ? `${formatCost(overview.effectiveCostPerMillion)} / 1M`
                    : '—'}
                </div>
              </div>

              <div className="border-b border-border/50 px-3.5 py-2.5 md:border-b-0 md:border-r">
                <div className="truncate text-[11px] font-medium text-muted-foreground/90">
                  {t('efficiency.ioRatio')}
                </div>
                <div className="mt-0.5 flex flex-wrap items-baseline gap-x-1.5 font-mono tabular-nums">
                  <span className="truncate text-xs font-semibold text-foreground sm:text-[13px]">
                    {formatRatio(overview.overallRegularIoRatio ?? overview.overallIoRatio)}
                  </span>
                  {overview.overallIoRatio !== null &&
                    overview.overallRegularIoRatio !== null &&
                    Math.abs(overview.overallIoRatio - overview.overallRegularIoRatio) > 0.05 && (
                      <span className="truncate text-[10px] text-muted-foreground">
                        {t('efficiency.inclCacheShort', { ratio: formatRatio(overview.overallIoRatio) })}
                      </span>
                    )}
                </div>
              </div>

              <div className="border-r border-border/50 px-3.5 py-2.5">
                <div className="truncate text-[11px] font-medium text-muted-foreground/90" title={t('efficiency.avgPerRecordHint')}>
                  {t('efficiency.avgPerRecord')}
                </div>
                <div className="mt-0.5 truncate font-mono text-xs font-semibold tabular-nums text-foreground sm:text-[13px]">
                  {overview.avgTokensPerRecord > 0
                    ? `${formatTokens(Math.round(overview.avgTokensPerRecord))} tok`
                    : '—'}
                </div>
              </div>

              <div className="min-w-0 px-3.5 py-2.5">
                <div className="truncate text-[11px] font-medium text-muted-foreground/90">
                  {t('efficiency.topSaver')}
                </div>
                <div
                  className="mt-0.5 flex min-w-0 flex-col font-mono text-xs font-semibold tabular-nums text-emerald-700 dark:text-emerald-400 sm:flex-row sm:items-baseline sm:gap-1 sm:text-[13px]"
                  title={
                    overview.topSaver
                      ? `${overview.topSaver.label} (${formatCost(overview.topSaver.cacheSavingsUSD)})`
                      : undefined
                  }
                >
                  {overview.topSaver ? (
                    <>
                      <span className="inline-flex min-w-0 items-center gap-1.5">
                        {tab === 'model' ? (
                          <ModelIcon model={overview.topSaver.key} className="h-3.5 w-3.5" />
                        ) : (
                          <ToolIcon tool={overview.topSaver.key} className="h-3.5 w-3.5" />
                        )}
                        <span className="min-w-0 truncate">{overview.topSaver.label}</span>
                      </span>
                      <span className="shrink-0 text-[11px] opacity-90 sm:text-xs sm:opacity-100">
                        ({formatCost(overview.topSaver.cacheSavingsUSD)})
                      </span>
                    </>
                  ) : (
                    <span>—</span>
                  )}
                </div>
              </div>
            </div>

            {/* Efficiency Table */}
            <SmoothHeight transitionKey={tab}>
              {sortedRows.length === 0 ? (
              <div className="py-8 text-center text-xs text-muted-foreground">
                {t('efficiency.empty')}
              </div>
            ) : (
              <div>
                {/* Mobile Card List (<sm): mounted only below sm breakpoint */}
                {!isDesktop ? (
                <div className="sm:hidden">
                  <div className="space-y-2">
                    {primaryMobileRows.map((row) => {
                      const isSelected =
                        tab === 'model' ? selectedModels.has(row.key) : selectedTools.has(row.key);
                      const canSelect = Boolean(tab === 'model' ? onSelectModel : onSelectTool);
                      const onClick =
                        tab === 'model'
                          ? (e: React.MouseEvent) =>
                              onSelectModel?.(row.key, e.ctrlKey || e.metaKey || e.shiftKey)
                          : (e: React.MouseEvent) =>
                              onSelectTool?.(row.key, e.ctrlKey || e.metaKey || e.shiftKey);
                      const familyColor =
                        tab === 'model' ? getModelFamily(row.key, isDark).color : undefined;
                      const hitPct = row.cacheHitRate !== null ? row.cacheHitRate * 100 : 0;

                      return (
                        <button
                          key={row.key}
                          type="button"
                          disabled={!canSelect}
                          aria-pressed={canSelect ? isSelected : undefined}
                          onClick={canSelect ? onClick : undefined}
                          className={cn(
                            'w-full rounded-lg border border-border/70 bg-background/40 p-3 text-left transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong',
                            canSelect ? 'cursor-pointer hover:bg-muted/45' : 'cursor-default',
                            isSelected && 'border-emerald-500/50 bg-emerald-500/10'
                          )}
                        >
                          <div className="flex items-center justify-between gap-2">
                            <div className="flex min-w-0 items-center gap-2">
                              {familyColor && (
                                <span
                                  className="h-3.5 w-0.5 shrink-0 rounded-full"
                                  style={{ backgroundColor: familyColor }}
                                  aria-hidden="true"
                                />
                              )}
                              {tab === 'model' ? (
                                <ModelIcon model={row.key} className="h-3.5 w-3.5" />
                              ) : (
                                <ToolIcon tool={row.key} className="h-3.5 w-3.5" />
                              )}
                              <span
                                className="truncate font-mono text-xs font-medium text-foreground"
                                title={row.label}
                              >
                                {row.label}
                              </span>
                            </div>
                            {row.cacheSavingsUSD > 0 ? (
                              <span className="shrink-0 font-mono text-xs font-semibold text-emerald-700 tabular-nums dark:text-emerald-400">
                                {formatCost(row.cacheSavingsUSD)}
                              </span>
                            ) : (
                              <span className="shrink-0 font-mono text-xs text-muted-foreground">—</span>
                            )}
                          </div>

                          <div className="mt-2 flex items-center gap-2">
                            <span className="shrink-0 text-[10px] text-muted-foreground">
                              {t('efficiency.colCacheRate')}
                            </span>
                            {row.cacheHitRate !== null ? (
                              <>
                                <div className="h-1.5 flex-1 overflow-hidden rounded-full bg-track">
                                  <div
                                    className={cn('h-full rounded-full transition-all duration-300', getCacheRateBarClass(row.cacheHitRate))}
                                    style={{ width: `${Math.min(100, Math.max(0, hitPct))}%` }}
                                  />
                                </div>
                                <span
                                  className={cn(
                                    'shrink-0 font-mono text-[11px] font-medium tabular-nums',
                                    getCacheRateTextClass(row.cacheHitRate)
                                  )}
                                >
                                  {formatPercent(row.cacheHitRate)}
                                </span>
                              </>
                            ) : (
                              <span className="font-mono text-[11px] text-muted-foreground">—</span>
                            )}
                          </div>

                          <div className="mt-2 grid grid-cols-3 gap-2 border-t border-border/50 pt-2 font-mono text-[11px] tabular-nums">
                            <div>
                              <div className="font-sans text-[10px] text-muted-foreground">
                                {t('efficiency.colIoRatio')}
                              </div>
                              <div className="text-foreground">
                                {formatRatio(row.regularIoRatio ?? row.ioRatio)}
                              </div>
                              {row.ioRatio !== null &&
                                row.regularIoRatio !== null &&
                                Math.abs(row.ioRatio - row.regularIoRatio) > 0.05 && (
                                  <div className="text-[10px] text-muted-foreground">
                                    {t('efficiency.inclCacheShort', { ratio: formatRatio(row.ioRatio) })}
                                  </div>
                                )}
                            </div>
                            <div>
                              <div className="font-sans text-[10px] text-muted-foreground">
                                {t('efficiency.colAvgRecord')}
                              </div>
                              <div className="text-foreground">
                                {row.recordCount > 0
                                  ? formatTokens(Math.round(row.avgTokensPerRecord))
                                  : '—'}
                              </div>
                            </div>
                            <div className="text-right">
                              <div className="font-sans text-[10px] text-muted-foreground">
                                {t('efficiency.colCostPerM')}
                              </div>
                              <div className="text-foreground">
                                {row.effectiveCostPerMillion !== null
                                  ? formatCost(row.effectiveCostPerMillion)
                                  : '—'}
                              </div>
                            </div>
                          </div>
                        </button>
                      );
                    })}
                  </div>
                  {overflowMobileRows.length > 0 && (
                    <CollapsibleSection
                      open={showAll}
                      resetKey={tab}
                      anchorRef={toggleBtnRef}
                      contentClassName="space-y-2 pt-2"
                    >
                      {overflowMobileRows.map((row) => {
                        const isSelected =
                          tab === 'model' ? selectedModels.has(row.key) : selectedTools.has(row.key);
                        const canSelect = Boolean(tab === 'model' ? onSelectModel : onSelectTool);
                        const onClick =
                          tab === 'model'
                            ? (e: React.MouseEvent) =>
                                onSelectModel?.(row.key, e.ctrlKey || e.metaKey || e.shiftKey)
                            : (e: React.MouseEvent) =>
                                onSelectTool?.(row.key, e.ctrlKey || e.metaKey || e.shiftKey);
                        const familyColor =
                          tab === 'model' ? getModelFamily(row.key, isDark).color : undefined;
                        const hitPct = row.cacheHitRate !== null ? row.cacheHitRate * 100 : 0;

                        return (
                          <button
                            key={row.key}
                            type="button"
                            disabled={!canSelect}
                            aria-pressed={canSelect ? isSelected : undefined}
                            onClick={canSelect ? onClick : undefined}
                            className={cn(
                              'w-full rounded-lg border border-border/70 bg-background/40 p-3 text-left transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong',
                              canSelect ? 'cursor-pointer hover:bg-muted/45' : 'cursor-default',
                              isSelected && 'border-emerald-500/50 bg-emerald-500/10'
                            )}
                          >
                            <div className="flex items-center justify-between gap-2">
                              <div className="flex min-w-0 items-center gap-2">
                                {familyColor && (
                                  <span
                                    className="h-3.5 w-0.5 shrink-0 rounded-full"
                                    style={{ backgroundColor: familyColor }}
                                    aria-hidden="true"
                                  />
                                )}
                                {tab === 'model' ? (
                                  <ModelIcon model={row.key} className="h-3.5 w-3.5" />
                                ) : (
                                  <ToolIcon tool={row.key} className="h-3.5 w-3.5" />
                                )}
                                <span
                                  className="truncate font-mono text-xs font-medium text-foreground"
                                  title={row.label}
                                >
                                  {row.label}
                                </span>
                              </div>
                              {row.cacheSavingsUSD > 0 ? (
                                <span className="shrink-0 font-mono text-xs font-semibold text-emerald-700 tabular-nums dark:text-emerald-400">
                                  {formatCost(row.cacheSavingsUSD)}
                                </span>
                              ) : (
                                <span className="shrink-0 font-mono text-xs text-muted-foreground">—</span>
                              )}
                            </div>

                            <div className="mt-2 flex items-center gap-2">
                              <span className="shrink-0 text-[10px] text-muted-foreground">
                                {t('efficiency.colCacheRate')}
                              </span>
                              {row.cacheHitRate !== null ? (
                                <>
                                  <div className="h-1.5 flex-1 overflow-hidden rounded-full bg-track">
                                    <div
                                      className={cn('h-full rounded-full transition-all duration-300', getCacheRateBarClass(row.cacheHitRate))}
                                      style={{ width: `${Math.min(100, Math.max(0, hitPct))}%` }}
                                    />
                                  </div>
                                  <span
                                    className={cn(
                                      'shrink-0 font-mono text-[11px] font-medium tabular-nums',
                                      getCacheRateTextClass(row.cacheHitRate)
                                    )}
                                  >
                                    {formatPercent(row.cacheHitRate)}
                                  </span>
                                </>
                              ) : (
                                <span className="font-mono text-[11px] text-muted-foreground">—</span>
                              )}
                            </div>

                            <div className="mt-2 grid grid-cols-3 gap-2 border-t border-border/50 pt-2 font-mono text-[11px] tabular-nums">
                              <div>
                                <div className="font-sans text-[10px] text-muted-foreground">
                                  {t('efficiency.colIoRatio')}
                                </div>
                                <div className="text-foreground">
                                  {formatRatio(row.regularIoRatio ?? row.ioRatio)}
                                </div>
                                {row.ioRatio !== null &&
                                  row.regularIoRatio !== null &&
                                  Math.abs(row.ioRatio - row.regularIoRatio) > 0.05 && (
                                    <div className="text-[10px] text-muted-foreground">
                                      {t('efficiency.inclCacheShort', { ratio: formatRatio(row.ioRatio) })}
                                    </div>
                                  )}
                              </div>
                              <div>
                                <div className="font-sans text-[10px] text-muted-foreground">
                                  {t('efficiency.colAvgRecord')}
                                </div>
                                <div className="text-foreground">
                                  {row.recordCount > 0
                                    ? formatTokens(Math.round(row.avgTokensPerRecord))
                                    : '—'}
                                </div>
                              </div>
                              <div className="text-right">
                                <div className="font-sans text-[10px] text-muted-foreground">
                                  {t('efficiency.colCostPerM')}
                                </div>
                                <div className="text-foreground">
                                  {row.effectiveCostPerMillion !== null
                                    ? formatCost(row.effectiveCostPerMillion)
                                    : '—'}
                                </div>
                              </div>
                            </div>
                          </button>
                        );
                      })}
                    </CollapsibleSection>
                  )}
                </div>
                ) : (
                <div ref={tableCollapseRef} className="relative hidden sm:block">
                  {scrollEdge.right && (
                    <div
                      aria-hidden="true"
                      className="pointer-events-none absolute inset-y-0 right-0 z-20 w-8 bg-gradient-to-l from-card via-card/75 to-transparent"
                    />
                  )}
                  <div
                    ref={setScrollEl}
                    onScroll={updateScrollEdge}
                    className="overflow-x-auto"
                  >
                    <table className="w-full min-w-[720px] table-fixed border-collapse text-left text-xs">
                      <colgroup>
                        <col className="w-[28%]" />
                        <col className="w-[19%]" />
                        <col className="w-[12%]" />
                        <col className="w-[13%]" />
                        <col className="w-[13%]" />
                        <col className="w-[15%]" />
                      </colgroup>
                      <thead>
                        <tr className="border-b border-border/80 bg-muted/25 text-[11px] font-medium uppercase tracking-wide text-muted-foreground">
                          <th
                            className={cn(
                              'sticky left-0 z-10 bg-card p-0 font-medium',
                              scrollEdge.left &&
                                'shadow-[4px_0_8px_-4px_rgba(0,0,0,0.18)] dark:shadow-[4px_0_10px_-4px_rgba(0,0,0,0.55)]'
                            )}
                          >
                            <div className="bg-muted/25 py-2 pl-2.5 pr-3">
                              {t(tab === 'model' ? 'efficiency.colModel' : 'efficiency.colTool')}
                            </div>
                          </th>
                          <th className="whitespace-nowrap px-3 py-2 font-medium">{t('efficiency.colCacheRate')}</th>
                          <th className="whitespace-nowrap px-3 py-2 text-right font-medium">{t('efficiency.colSavings')}</th>
                          <th className="whitespace-nowrap px-3 py-2 text-right font-medium">{t('efficiency.colIoRatio')}</th>
                          <th className="whitespace-nowrap px-3 py-2 text-right font-medium" title={t('efficiency.avgPerRecordHint')}>
                            {t('efficiency.colAvgRecord')}
                          </th>
                          <th className="whitespace-nowrap py-2 pl-3 pr-2.5 text-right font-medium">{t('efficiency.colCostPerM')}</th>
                        </tr>
                      </thead>
                      <tbody className="divide-y divide-border/50 font-mono tabular-nums">
                        {desktopRows.map((row) => {
                          const isSelected =
                            tab === 'model' ? selectedModels.has(row.key) : selectedTools.has(row.key);
                          const canSelect = Boolean(tab === 'model' ? onSelectModel : onSelectTool);
                          const selectRow = (additive?: boolean) => {
                            if (tab === 'model') onSelectModel?.(row.key, additive);
                            else onSelectTool?.(row.key, additive);
                          };
                          const onClick = (e: React.MouseEvent) =>
                            selectRow(e.ctrlKey || e.metaKey || e.shiftKey);
                          const handleKeyDown = canSelect
                            ? (e: React.KeyboardEvent<HTMLTableRowElement>) => {
                                if (e.key === 'Enter' || e.key === ' ') {
                                  e.preventDefault();
                                  selectRow(e.ctrlKey || e.metaKey || e.shiftKey);
                                }
                              }
                            : undefined;
                          const familyColor =
                            tab === 'model' ? getModelFamily(row.key, isDark).color : undefined;
                          const hitPct = row.cacheHitRate !== null ? row.cacheHitRate * 100 : 0;

                          return (
                            <tr
                              key={row.key}
                              onClick={canSelect ? onClick : undefined}
                              onKeyDown={handleKeyDown}
                              tabIndex={canSelect ? 0 : undefined}
                              aria-selected={canSelect ? isSelected : undefined}
                              className={cn(
                                'group/row transition-colors',
                                canSelect
                                  ? 'cursor-pointer hover:bg-muted/45 focus-visible:bg-muted/55 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-border-strong'
                                  : 'cursor-default',
                                isSelected &&
                                  'bg-emerald-500/10 shadow-[inset_0_1px_0_0_rgb(16_185_129/0.45),inset_0_-1px_0_0_rgb(16_185_129/0.45),inset_-1px_0_0_0_rgb(16_185_129/0.45)] hover:bg-emerald-500/15'
                              )}
                            >
                              <td
                                className={cn(
                                  'sticky left-0 z-10 overflow-hidden bg-card p-0 font-sans',
                                  scrollEdge.left &&
                                    'shadow-[4px_0_8px_-4px_rgba(0,0,0,0.18)] dark:shadow-[4px_0_10px_-4px_rgba(0,0,0,0.55)]'
                                )}
                              >
                                  <span
                                    aria-hidden="true"
                                    className={cn(
                                      'pointer-events-none absolute inset-0 transition-colors',
                                      canSelect && 'group-hover/row:bg-muted/45 group-focus-visible/row:bg-muted/55',
                                      isSelected &&
                                        'bg-emerald-500/10 shadow-[inset_2px_0_0_0_rgb(16_185_129),inset_0_1px_0_0_rgb(16_185_129/0.45),inset_0_-1px_0_0_rgb(16_185_129/0.45)] group-hover/row:bg-emerald-500/15'
                                    )}
                                  />
                                <div className="relative z-10 flex min-w-0 items-center gap-2 py-2.5 pl-2.5 pr-3">
                                  {familyColor && (
                                    <span
                                      className="h-3.5 w-0.5 shrink-0 rounded-full"
                                      style={{ backgroundColor: familyColor }}
                                      aria-hidden="true"
                                    />
                                  )}
                                  {tab === 'model' ? (
                                    <ModelIcon model={row.key} className="h-3.5 w-3.5" />
                                  ) : (
                                    <ToolIcon tool={row.key} className="h-3.5 w-3.5" />
                                  )}
                                  <span className="truncate font-mono text-xs font-medium text-foreground" title={row.label}>
                                    {row.label}
                                  </span>
                                </div>
                              </td>

                              <td className="px-3 py-2.5">
                                {row.cacheHitRate !== null ? (
                                  <div className="flex items-center gap-2.5">
                                    <div className="h-1.5 w-16 overflow-hidden rounded-full bg-track lg:w-20">
                                      <div
                                        className={cn('h-full rounded-full transition-all duration-300', getCacheRateBarClass(row.cacheHitRate))}
                                        style={{ width: `${Math.min(100, Math.max(0, hitPct))}%` }}
                                      />
                                    </div>
                                    <span
                                      className={cn(
                                        'text-[11px] font-medium',
                                        getCacheRateTextClass(row.cacheHitRate)
                                      )}
                                    >
                                      {formatPercent(row.cacheHitRate)}
                                    </span>
                                  </div>
                                ) : (
                                  <span className="text-muted-foreground">—</span>
                                )}
                              </td>

                              <td className="px-3 py-2.5 text-right">
                                {row.cacheSavingsUSD > 0 ? (
                                  <span className="font-medium text-emerald-700 dark:text-emerald-400">
                                    {formatCost(row.cacheSavingsUSD)}
                                  </span>
                                ) : (
                                  <span className="text-muted-foreground">—</span>
                                )}
                              </td>

                              <td
                                className="whitespace-nowrap px-3 py-2.5 text-right text-foreground"
                                title={
                                  row.ioRatio !== null
                                    ? t('efficiency.totalIoTooltip', { ratio: formatRatio(row.ioRatio) })
                                    : undefined
                                }
                              >
                                <div>{formatRatio(row.regularIoRatio ?? row.ioRatio)}</div>
                                {row.ioRatio !== null &&
                                  row.regularIoRatio !== null &&
                                  Math.abs(row.ioRatio - row.regularIoRatio) > 0.05 && (
                                    <div className="text-[10px] text-muted-foreground">
                                      {t('efficiency.inclCacheShort', { ratio: formatRatio(row.ioRatio) })}
                                    </div>
                                  )}
                              </td>

                              <td className="whitespace-nowrap px-3 py-2.5 text-right">
                                <div className="text-foreground">
                                  {row.recordCount > 0 ? formatTokens(Math.round(row.avgTokensPerRecord)) : '—'}
                                </div>
                                {row.avgCostPerRecord !== null && (
                                  <div className="text-[10px] text-muted-foreground">
                                    {formatCost(row.avgCostPerRecord)}
                                  </div>
                                )}
                              </td>

                              <td className="whitespace-nowrap py-2.5 pl-3 pr-2.5 text-right text-foreground">
                                {row.effectiveCostPerMillion !== null ? (
                                  <span className="inline-flex items-center justify-end gap-1.5 whitespace-nowrap">
                                    {overview.effectiveCostPerMillion !== null &&
                                      overview.effectiveCostPerMillion > 0 &&
                                      row.effectiveCostPerMillion > overview.effectiveCostPerMillion * 1.5 && (
                                        <span className="shrink-0 whitespace-nowrap rounded bg-rose-500/12 px-1.5 py-0.5 font-sans text-[10px] font-semibold text-down">
                                          {t('efficiency.highCost')}
                                        </span>
                                      )}
                                    <span>{formatCost(row.effectiveCostPerMillion)}</span>
                                  </span>
                                ) : (
                                  '—'
                                )}
                              </td>
                            </tr>
                          );
                        })}
                      </tbody>
                    </table>
                  </div>
                </div>
                )}

                {sortedRows.length > DEFAULT_VISIBLE_ROWS && (
                  <button
                    ref={toggleBtnRef}
                    type="button"
                    aria-expanded={showAll}
                    onClick={handleToggleShowAll}
                    className="mt-2 inline-flex w-full cursor-pointer items-center justify-center gap-1 rounded-md border border-transparent py-1.5 text-[11px] font-medium text-muted-foreground transition-colors hover:border-border/60 hover:bg-muted/50 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong"
                  >
                    <ChevronDown
                      aria-hidden="true"
                      className={cn(
                        'h-3.5 w-3.5 transition-transform duration-200 ease-[cubic-bezier(0.22,1,0.36,1)]',
                        showAll && 'rotate-180'
                      )}
                    />
                    <span>
                      {showAll
                        ? t('chart.showLessModels')
                        : t('chart.showAllModels', { count: sortedRows.length })}
                    </span>
                  </button>
                )}
              </div>
            )}
            </SmoothHeight>
          </>
        )}
      </CardContent>
    </Card>
  );
}
