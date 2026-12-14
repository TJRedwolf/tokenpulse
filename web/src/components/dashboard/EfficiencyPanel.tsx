import * as React from 'react';
import { ChevronDown, ChevronUp } from 'lucide-react';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card';
import { Select } from '@/components/ui/select';
import { useCurrency } from '@/contexts/CurrencyContext';
import { useI18n } from '@/contexts/I18nContext';
import { useTheme } from '@/contexts/ThemeContext';
import {
  computeEfficiencyRows,
  sortEfficiencyRows,
  summarizeEfficiency,
  type EfficiencySortKey,
} from '@/lib/efficiency';
import { getModelFamily } from '@/lib/modelFamily';
import { cn, formatPercent, formatTokens } from '@/lib/utils';
import type { BreakdownItem, KPISummary, PricingCoverage } from '@/types/api';

interface EfficiencyPanelProps {
  byModel: BreakdownItem[];
  byTool: BreakdownItem[];
  kpi?: KPISummary;
  coverage?: PricingCoverage;
  selectedModel?: string;
  selectedTool?: string;
  onSelectModel?: (model: string) => void;
  onSelectTool?: (tool: string) => void;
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

  const sourceItems = tab === 'model' ? byModel : byTool;
  const rows = React.useMemo(() => computeEfficiencyRows(sourceItems), [sourceItems]);
  const sortedRows = React.useMemo(() => sortEfficiencyRows(rows, sortBy), [rows, sortBy]);
  const visibleRows = React.useMemo(
    () => (showAll ? sortedRows : sortedRows.slice(0, DEFAULT_VISIBLE_ROWS)),
    [sortedRows, showAll]
  );

  const unknownTotalCost =
    (kpi?.total_cost_usd ?? 0) === 0 &&
    Boolean(coverage?.unpriced_tokens || coverage?.archived_tokens);
  const overview = React.useMemo(
    () => summarizeEfficiency(rows, kpi, unknownTotalCost),
    [rows, kpi, unknownTotalCost]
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
  if (!hasAnyItems) return null;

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
                  'cursor-pointer rounded-sm px-2 py-0.5 font-medium transition-colors',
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
            <div className="mt-0.5 truncate font-mono text-xs font-semibold tabular-nums text-foreground sm:text-[13px]">
              {formatRatio(overview.overallIoRatio)}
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

          <div className="px-3.5 py-2.5">
            <div className="truncate text-[11px] font-medium text-muted-foreground/90">
              {t('efficiency.topSaver')}
            </div>
            <div
              className="mt-0.5 truncate font-mono text-xs font-semibold text-emerald-600 dark:text-emerald-400 sm:text-[13px]"
              title={overview.topSaver ? `${overview.topSaver.label} · ${formatCost(overview.topSaver.cacheSavingsUSD)}` : undefined}
            >
              {overview.topSaver
                ? `${overview.topSaver.label} (${formatCost(overview.topSaver.cacheSavingsUSD)})`
                : '—'}
            </div>
          </div>
        </div>

        {/* Efficiency Table */}
        {sortedRows.length === 0 ? (
          <div className="py-8 text-center text-xs text-muted-foreground">
            {t('efficiency.empty')}
          </div>
        ) : (
          <div className="overflow-x-auto">
            <table className="w-full min-w-[640px] border-collapse text-left text-xs">
              <thead>
                <tr className="border-b border-border/80 bg-muted/25 text-[11px] font-medium uppercase tracking-wide text-muted-foreground">
                  <th className="py-2 pl-2.5 pr-3 font-medium">
                    {t(tab === 'model' ? 'efficiency.colModel' : 'efficiency.colTool')}
                  </th>
                  <th className="px-3 py-2 font-medium">{t('efficiency.colCacheRate')}</th>
                  <th className="px-3 py-2 text-right font-medium">{t('efficiency.colSavings')}</th>
                  <th className="px-3 py-2 text-right font-medium">{t('efficiency.colIoRatio')}</th>
                  <th className="px-3 py-2 text-right font-medium" title={t('efficiency.avgPerRecordHint')}>
                    {t('efficiency.colAvgRecord')}
                  </th>
                  <th className="py-2 pl-3 pr-2.5 text-right font-medium">{t('efficiency.colCostPerM')}</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-border/50 font-mono tabular-nums">
                {visibleRows.map((row) => {
                  const isSelected =
                    tab === 'model' ? selectedModel === row.key : selectedTool === row.key;
                  const canSelect = Boolean(tab === 'model' ? onSelectModel : onSelectTool);
                  const onClick =
                    tab === 'model'
                      ? () => onSelectModel?.(row.key)
                      : () => onSelectTool?.(row.key);
                  const familyColor =
                    tab === 'model' ? getModelFamily(row.key, isDark).color : undefined;
                  const hitPct = row.cacheHitRate !== null ? row.cacheHitRate * 100 : 0;

                  return (
                    <tr
                      key={row.key}
                      onClick={onClick}
                      className={cn(
                        'transition-colors',
                        canSelect ? 'cursor-pointer hover:bg-muted/45' : 'cursor-default',
                        isSelected && 'bg-emerald-500/10 hover:bg-emerald-500/15'
                      )}
                    >
                      <td className="max-w-[220px] py-2.5 pl-2.5 pr-3 font-sans sm:max-w-[280px] lg:max-w-[380px]">
                        <div className="flex items-center gap-2">
                          {familyColor && (
                            <span
                              className="h-3.5 w-0.5 shrink-0 rounded-full"
                              style={{ backgroundColor: familyColor }}
                              aria-hidden="true"
                            />
                          )}
                          <span className="truncate font-mono text-xs font-medium text-foreground" title={row.label}>
                            {row.label}
                          </span>
                        </div>
                      </td>

                      <td className="w-40 px-3 py-2.5 lg:w-48">
                        {row.cacheHitRate !== null ? (
                          <div className="flex items-center gap-2.5">
                            <div className="h-1.5 w-16 overflow-hidden rounded-full bg-track lg:w-20">
                              <div
                                className="h-full rounded-full bg-emerald-500/80"
                                style={{ width: `${Math.min(100, Math.max(0, hitPct))}%` }}
                              />
                            </div>
                            <span className="text-[11px] text-foreground">
                              {formatPercent(row.cacheHitRate)}
                            </span>
                          </div>
                        ) : (
                          <span className="text-muted-foreground">—</span>
                        )}
                      </td>

                      <td className="px-3 py-2.5 text-right">
                        {row.cacheSavingsUSD > 0 ? (
                          <span className="font-medium text-emerald-600 dark:text-emerald-400">
                            {formatCost(row.cacheSavingsUSD)}
                          </span>
                        ) : (
                          <span className="text-muted-foreground">—</span>
                        )}
                      </td>

                      <td
                        className="px-3 py-2.5 text-right text-foreground"
                        title={
                          row.regularIoRatio !== null
                            ? t('efficiency.regularIoTooltip', { ratio: formatRatio(row.regularIoRatio) })
                            : undefined
                        }
                      >
                        {formatRatio(row.ioRatio)}
                      </td>

                      <td className="px-3 py-2.5 text-right">
                        <div className="text-foreground">
                          {row.recordCount > 0 ? formatTokens(Math.round(row.avgTokensPerRecord)) : '—'}
                        </div>
                        {row.avgCostPerRecord !== null && (
                          <div className="text-[10px] text-muted-foreground">
                            {formatCost(row.avgCostPerRecord)}
                          </div>
                        )}
                      </td>

                      <td className="py-2.5 pl-3 pr-2.5 text-right text-foreground">
                        {row.effectiveCostPerMillion !== null
                          ? formatCost(row.effectiveCostPerMillion)
                          : '—'}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>

            {sortedRows.length > DEFAULT_VISIBLE_ROWS && (
              <button
                type="button"
                onClick={() => setShowAll((prev) => !prev)}
                className="mt-2 inline-flex w-full cursor-pointer items-center justify-center gap-1 rounded-md border border-transparent py-1.5 text-[11px] font-medium text-muted-foreground transition-colors hover:border-border/60 hover:bg-muted/50 hover:text-foreground"
              >
                {showAll ? (
                  <>
                    <ChevronUp className="h-3.5 w-3.5" />
                    <span>{t('chart.showLessModels')}</span>
                  </>
                ) : (
                  <>
                    <ChevronDown className="h-3.5 w-3.5" />
                    <span>{t('chart.showAllModels', { count: sortedRows.length })}</span>
                  </>
                )}
              </button>
            )}
          </div>
        )}
      </CardContent>
    </Card>
  );
}
