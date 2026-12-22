import { EfficiencyPanel } from '@/components/dashboard/EfficiencyPanel';
import { ToolModelMatrix } from '@/components/dashboard/ToolModelMatrix';
import { UsageRhythm } from '@/components/dashboard/UsageRhythm';
import type { AnalyticsQuery, AnalyticsResponse } from '@/types/api';

export interface AnalyticsTabProps {
  data: AnalyticsResponse | null;
  hasResult: boolean;
  loading: boolean;
  noRetainedRecords: boolean;
  dataQuery: AnalyticsQuery;
  visualQuery: AnalyticsQuery;
  onSelectModel: (model: string, additive?: boolean) => void;
  onSelectTool: (tool: string, additive?: boolean) => void;
  onSelectToolModel: (tool: string, models: string[], additive?: boolean) => void;
  onSelectModels: (models: string[], additive?: boolean) => void;
}

export function AnalyticsTab({
  data,
  hasResult,
  loading,
  noRetainedRecords,
  dataQuery,
  visualQuery,
  onSelectModel,
  onSelectTool,
  onSelectToolModel,
  onSelectModels,
}: AnalyticsTabProps) {
  if (noRetainedRecords) {
    return null;
  }

  if (!hasResult && loading) {
    return (
      <div className="space-y-4">
        <div className="animate-pulse rounded-lg border border-border bg-card p-4 sm:px-5">
          <div className="flex items-center justify-between gap-3">
            <div className="h-4 w-40 rounded bg-muted" />
            <div className="h-7 w-36 rounded-md bg-muted" />
          </div>
          <div className="mt-4 grid grid-cols-2 gap-3 rounded-lg bg-muted/40 p-3 md:grid-cols-4">
            {Array.from({ length: 4 }).map((_, i) => (
              <div key={i} className="space-y-1.5">
                <div className="h-3 w-20 rounded bg-muted" />
                <div className="h-5 w-16 rounded bg-muted" />
              </div>
            ))}
          </div>
          <div className="mt-4 space-y-2.5">
            {Array.from({ length: 4 }).map((_, i) => (
              <div key={i} className="h-8 rounded bg-muted/50" />
            ))}
          </div>
        </div>
        <div className="animate-pulse rounded-lg border border-border bg-card p-4 sm:px-5">
          <div className="flex items-center justify-between gap-3">
            <div className="h-4 w-36 rounded bg-muted" />
            <div className="h-7 w-32 rounded-md bg-muted" />
          </div>
          <div className="mt-4 grid grid-cols-1 gap-4 lg:grid-cols-12">
            <div className="h-52 rounded-md bg-muted/60 lg:col-span-8" />
            <div className="h-52 rounded-md bg-muted/60 lg:col-span-4" />
          </div>
        </div>
        <div className="animate-pulse rounded-lg border border-border bg-card p-4 sm:px-5">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div className="h-4 w-44 rounded bg-muted" />
            <div className="flex gap-2">
              <div className="h-7 w-24 rounded-md bg-muted" />
              <div className="h-7 w-36 rounded-md bg-muted" />
            </div>
          </div>
          <div className="mt-4 grid grid-cols-1 gap-3 rounded-lg bg-muted/40 p-3 md:grid-cols-3">
            {Array.from({ length: 3 }).map((_, i) => (
              <div key={i} className="space-y-1.5">
                <div className="h-3 w-24 rounded bg-muted" />
                <div className="h-4 w-36 rounded bg-muted" />
              </div>
            ))}
          </div>
          <div className="mt-4 space-y-2">
            {Array.from({ length: 4 }).map((_, i) => (
              <div key={i} className="grid grid-cols-6 gap-2">
                <div className="h-9 rounded bg-muted/50" />
                <div className="h-9 rounded bg-muted/60" />
                <div className="h-9 rounded bg-muted/40" />
                <div className="h-9 rounded bg-muted/55" />
                <div className="h-9 rounded bg-muted/45" />
                <div className="h-9 rounded bg-muted/50" />
              </div>
            ))}
          </div>
        </div>
      </div>
    );
  }

  return (
    <div className="space-y-4">
      <div className="grid grid-cols-1 gap-4 2xl:grid-cols-12">
        <div className="min-w-0 2xl:col-span-7">
          <EfficiencyPanel
            byModel={data?.by_model ?? []}
            byTool={data?.by_tool ?? []}
            kpi={data?.kpi}
            coverage={data?.pricing_coverage}
            selectedModel={visualQuery.model}
            selectedTool={visualQuery.tool}
            onSelectModel={onSelectModel}
            onSelectTool={onSelectTool}
          />
        </div>

        <div className="min-w-0 2xl:col-span-5">
          <UsageRhythm
            data={data?.activity_rhythm ?? []}
            period={data?.period}
            tz={dataQuery.tz}
          />
        </div>
      </div>

      <ToolModelMatrix
        items={data?.by_tool_model ?? []}
        selectedTool={visualQuery.tool}
        selectedModel={visualQuery.model}
        onSelectToolModel={onSelectToolModel}
        onSelectTool={onSelectTool}
        onSelectModels={onSelectModels}
      />
    </div>
  );
}
