import { ActivityHeatmap } from '@/components/dashboard/ActivityHeatmap';
import { BreakdownCharts } from '@/components/dashboard/BreakdownCharts';
import { BudgetProgress } from '@/components/dashboard/BudgetProgress';
import { KpiCards } from '@/components/dashboard/KpiCards';
import { TeamBreakdown } from '@/components/dashboard/TeamBreakdown';
import { TokenSplitCard } from '@/components/dashboard/TokenSplitCard';
import { TrendChart } from '@/components/dashboard/TrendChart';
import { useI18n } from '@/contexts/I18nContext';
import type { AnalyticsQuery, AnalyticsResponse, BudgetStatus } from '@/types/api';

export interface OverviewTabProps {
  data: AnalyticsResponse | null;
  hasResult: boolean;
  loading: boolean;
  isStale: boolean;
  query: AnalyticsQuery;
  dataQuery: AnalyticsQuery;
  visualQuery: AnalyticsQuery;
  drilling: boolean;
  dataDrilling: boolean;
  noRetainedRecords: boolean;
  partialHistory: boolean;
  dataPartialHistory: boolean;
  isAuthenticated: boolean;
  isAdmin: boolean;
  hasUserId: boolean;
  budgetStatuses: BudgetStatus[];
  onOpenDevices: () => void;
  onAddModelPrice: (model: string) => void;
  onManageBudgets: () => void;
  onSelectTool: (tool: string, additive?: boolean) => void;
  onSelectModel: (model: string, additive?: boolean) => void;
  onSelectModels: (models: string[], additive?: boolean) => void;
  onSelectOwner: (ownerId: string, additive?: boolean) => void;
}

export function OverviewTab({
  data,
  hasResult,
  loading,
  isStale,
  query,
  dataQuery,
  visualQuery,
  drilling,
  dataDrilling,
  noRetainedRecords,
  partialHistory,
  dataPartialHistory,
  isAuthenticated,
  isAdmin,
  hasUserId,
  budgetStatuses,
  onOpenDevices,
  onAddModelPrice,
  onManageBudgets,
  onSelectTool,
  onSelectModel,
  onSelectModels,
  onSelectOwner,
}: OverviewTabProps) {
  const { t } = useI18n();
  const showBudgets =
    !noRetainedRecords && isAuthenticated && hasUserId && budgetStatuses.length > 0;

  return (
    <div className="space-y-4">
      {!noRetainedRecords && (
        <KpiCards
          kpi={data?.kpi}
          coverage={data?.pricing_coverage}
          previous={isStale || partialHistory ? undefined : data?.previous}
          devices={data?.by_device}
          timeseries={data?.timeseries}
          budgetStatuses={showBudgets ? budgetStatuses : []}
          loading={loading && !hasResult}
          onOpenDevices={onOpenDevices}
          onAddModelPrice={isAdmin ? onAddModelPrice : undefined}
        />
      )}

      {noRetainedRecords ? null : !hasResult && loading ? (
        <div className="space-y-4">
          <div className="grid grid-cols-1 gap-4 xl:grid-cols-12">
            <div className="h-[340px] animate-pulse rounded-2xl border border-border bg-card p-5 xl:col-span-8" />
            <div className="h-[340px] animate-pulse rounded-2xl border border-border bg-card p-5 xl:col-span-4" />
          </div>
          <div className="grid grid-cols-1 gap-4 lg:grid-cols-12">
            <div className="h-[300px] animate-pulse rounded-2xl border border-border bg-card p-5 lg:col-span-5" />
            <div className="h-[300px] animate-pulse rounded-2xl border border-border bg-card p-5 lg:col-span-7" />
          </div>
          {!drilling && (
            <div className="h-44 animate-pulse rounded-2xl border border-border bg-card p-5" />
          )}
        </div>
      ) : (
        <>
          {/* Row 2 Bento: Trend (8 cols) + Token Split & Budgets (4 cols) */}
          <div className="grid grid-cols-1 items-stretch gap-4 xl:grid-cols-12">
            <div id="usage-trend" className="flex min-w-0 flex-col scroll-mt-24 xl:col-span-8">
              {query.session && (
                <h2 className="mb-1.5 text-sm font-medium">
                  {t('filter.sessionTimeline', { hash: query.session.slice(0, 8) })}
                </h2>
              )}
              <div className="min-h-0 flex-1">
                <TrendChart
                  data={data?.timeseries ?? []}
                  toolTimeseries={data?.tool_timeseries ?? []}
                  modelTimeseries={data?.model_timeseries ?? []}
                  range={dataQuery.range}
                  period={data?.period}
                  previous={
                    partialHistory || dataPartialHistory || (isStale && query.compare !== 'previous')
                      ? undefined
                      : data?.previous
                  }
                  coverage={data?.pricing_coverage}
                  sparse={Boolean(dataDrilling && data?.detail?.archived)}
                />
              </div>
            </div>

            <div className="flex min-w-0 flex-col gap-4 xl:col-span-4">
              <TokenSplitCard kpi={data?.kpi} expanded={!showBudgets} />
              {showBudgets && (
                <BudgetProgress statuses={budgetStatuses} onManage={onManageBudgets} stacked />
              )}
            </div>
          </div>

          {/* Row 3: Breakdown & Team */}
          <BreakdownCharts
            byTool={data?.by_tool ?? []}
            byModel={data?.by_model ?? []}
            selectedTool={visualQuery.tool}
            selectedModel={visualQuery.model}
            onSelectTool={onSelectTool}
            onSelectModel={onSelectModel}
            onSelectModels={onSelectModels}
          />

          <TeamBreakdown
            owners={data?.by_owner ?? []}
            selectedOwner={visualQuery.owner}
            onSelectOwner={onSelectOwner}
          />

          {/* Row 4: 365-day Activity Heatmap with Streaks */}
          {!drilling && (
            <ActivityHeatmap
              data={data?.heatmap ?? []}
              tz={dataQuery.tz}
              hasActiveFilters={Boolean(
                dataQuery.group ||
                  dataQuery.tag ||
                  dataQuery.owner ||
                  dataQuery.device ||
                  dataQuery.tool ||
                  dataQuery.model
              )}
            />
          )}
        </>
      )}
    </div>
  );
}
