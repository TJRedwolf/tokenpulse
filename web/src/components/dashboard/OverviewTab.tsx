import { ActivityHeatmap } from '@/components/dashboard/ActivityHeatmap';
import { BreakdownCharts } from '@/components/dashboard/BreakdownCharts';
import { BudgetProgress } from '@/components/dashboard/BudgetProgress';
import { KpiCards } from '@/components/dashboard/KpiCards';
import { TeamBreakdown } from '@/components/dashboard/TeamBreakdown';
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

  return (
    <>
      {!noRetainedRecords && (
        <KpiCards
          kpi={data?.kpi}
          coverage={data?.pricing_coverage}
          previous={isStale || partialHistory ? undefined : data?.previous}
          devices={data?.by_device}
          loading={loading && !hasResult}
          onOpenDevices={onOpenDevices}
          onAddModelPrice={isAdmin ? onAddModelPrice : undefined}
        />
      )}

      {!noRetainedRecords && isAuthenticated && hasUserId && budgetStatuses.length > 0 && (
        <BudgetProgress statuses={budgetStatuses} onManage={onManageBudgets} />
      )}

      {noRetainedRecords ? null : !hasResult && loading ? (
        <div className="space-y-4">
          <div className="rounded-lg border border-border bg-card p-4 sm:px-5">
            <div className="flex items-center justify-between gap-3">
              <div className="h-4 w-40 animate-pulse rounded bg-muted" />
              <div className="h-7 w-44 animate-pulse rounded-md bg-muted" />
            </div>
            <div className="mt-4 h-[280px] animate-pulse rounded-md bg-muted/60" />
          </div>
          <div className="grid grid-cols-1 gap-4 lg:grid-cols-12">
            <div className="h-[320px] animate-pulse rounded-lg border border-border bg-card p-4 sm:px-5 lg:col-span-5">
              <div className="h-4 w-32 rounded bg-muted" />
              <div className="mt-6 h-56 rounded-md bg-muted/60" />
            </div>
            <div className="h-[320px] animate-pulse rounded-lg border border-border bg-card p-4 sm:px-5 lg:col-span-7">
              <div className="h-4 w-32 rounded bg-muted" />
              <div className="mt-6 h-56 rounded-md bg-muted/60" />
            </div>
          </div>
          {!drilling && (
            <div className="animate-pulse rounded-lg border border-border bg-card p-4 sm:px-5">
              <div className="flex items-center justify-between gap-3">
                <div className="h-4 w-44 rounded bg-muted" />
                <div className="h-3.5 w-48 rounded bg-muted" />
              </div>
              <div className="mt-4 h-36 rounded-md bg-muted/60" />
            </div>
          )}
        </div>
      ) : (
        <>
          <div id="usage-trend" className="scroll-mt-24 md:scroll-mt-16">
            {query.session && (
              <h2 className="mb-1.5 text-sm font-medium">
                {t('filter.sessionTimeline', { hash: query.session.slice(0, 8) })}
              </h2>
            )}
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
    </>
  );
}
