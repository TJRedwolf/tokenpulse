import * as React from 'react';
import {
  AlertTriangle,
  ArrowUpCircle,
  Layers,
  LayoutGrid,
  List,
  Search,
  Server,
} from 'lucide-react';
import { Select } from '@/components/ui/select';
import { useCurrency } from '@/contexts/CurrencyContext';
import { useI18n } from '@/contexts/I18nContext';
import { cn, formatTokens } from '@/lib/utils';
import type {
  DeviceCounts,
  SortKey,
  StatusFilter,
  TodayCostSummary,
  ViewMode,
} from './deviceGridHelpers';

export interface DeviceToolbarProps {
  totalDeviceCount: number;
  counts: DeviceCounts;
  totalTodayTokens: number;
  todayCostSummary: TodayCostSummary;
  search: string;
  onSearchChange: (next: string) => void;
  statusFilter: StatusFilter;
  onStatusFilterChange: React.Dispatch<React.SetStateAction<StatusFilter>>;
  sortBy: SortKey;
  onSortByChange: (next: SortKey) => void;
  viewMode: ViewMode;
  onViewModeChange: (next: ViewMode) => void;
  onOpenUpdates?: () => void;
}

export function DeviceToolbar({
  totalDeviceCount,
  counts,
  totalTodayTokens,
  todayCostSummary,
  search,
  onSearchChange,
  statusFilter,
  onStatusFilterChange,
  sortBy,
  onSortByChange,
  viewMode,
  onViewModeChange,
  onOpenUpdates,
}: DeviceToolbarProps) {
  const { t } = useI18n();
  const { formatCost } = useCurrency();

  const sortOptions = React.useMemo(
    () => [
      { value: 'range', label: t('device.sortRange') },
      { value: 'today', label: t('device.sortToday') },
      { value: 'name', label: t('device.sortName') },
      { value: 'last_seen', label: t('device.sortLastSeen') },
    ],
    [t]
  );

  return (
    <>
      {/* Top 4 Summary Cards */}
      <div className="grid grid-cols-2 gap-3.5 xl:grid-cols-4">
        <div className="flex items-center gap-3 rounded-2xl border border-border bg-card px-4 py-3">
          <span className="flex h-9 w-9 shrink-0 items-center justify-center rounded-xl bg-surface-3 text-up">
            <Server className="h-4 w-4" />
          </span>
          <div className="min-w-0">
            <div className="truncate text-[11.5px] text-muted-foreground">{t('device.statOnline')}</div>
            <div className="font-mono text-lg font-semibold text-foreground tabular-nums">
              {counts.online}
              <span className="text-sm font-normal text-muted-foreground"> / {totalDeviceCount}</span>
            </div>
          </div>
        </div>

        <div className="flex items-center gap-3 rounded-2xl border border-border bg-card px-4 py-3">
          <span className="flex h-9 w-9 shrink-0 items-center justify-center rounded-xl bg-surface-3 text-foreground/80">
            <Layers className="h-4 w-4" />
          </span>
          <div className="min-w-0">
            <div className="truncate text-[11.5px] text-muted-foreground">{t('device.statToday')}</div>
            <div className="truncate font-mono text-lg font-semibold text-foreground tabular-nums">
              {formatTokens(totalTodayTokens)}
              <span className="ml-1.5 text-xs font-normal text-muted-foreground">
                {todayCostSummary.unavailable
                  ? '—'
                  : todayCostSummary.partial
                    ? `≥${formatCost(todayCostSummary.total)}`
                    : formatCost(todayCostSummary.total)}
              </span>
            </div>
          </div>
        </div>

        <button
          type="button"
          onClick={counts.updatable > 0 && onOpenUpdates ? onOpenUpdates : undefined}
          className={cn(
            'flex items-center gap-3 rounded-2xl border border-border bg-card px-4 py-3 text-left transition-colors',
            counts.updatable > 0 && onOpenUpdates && 'cursor-pointer hover:border-border-strong'
          )}
        >
          <span
            className={cn(
              'flex h-9 w-9 shrink-0 items-center justify-center rounded-xl bg-surface-3',
              counts.updatable > 0 ? 'text-amber-500' : 'text-muted-foreground'
            )}
          >
            <ArrowUpCircle className="h-4 w-4" />
          </span>
          <div className="min-w-0">
            <div className="truncate text-[11.5px] text-muted-foreground">{t('device.statUpdatable')}</div>
            <div className="font-mono text-lg font-semibold text-foreground tabular-nums">
              {counts.updatable}
              <span className="ml-1 font-sans text-xs font-normal text-muted-foreground">
                {t('device.statUnitDevices')}
              </span>
            </div>
          </div>
        </button>

        <button
          type="button"
          onClick={() =>
            counts.healthIssues > 0 &&
            onStatusFilterChange((prev) => (prev === 'attention' ? 'all' : 'attention'))
          }
          className={cn(
            'flex items-center gap-3 rounded-2xl border border-border bg-card px-4 py-3 text-left transition-colors',
            counts.healthIssues > 0 && 'cursor-pointer hover:border-border-strong'
          )}
        >
          <span
            className={cn(
              'flex h-9 w-9 shrink-0 items-center justify-center rounded-xl bg-surface-3',
              counts.healthIssues > 0 ? 'text-amber-500' : 'text-muted-foreground'
            )}
          >
            <AlertTriangle className="h-4 w-4" />
          </span>
          <div className="min-w-0">
            <div className="truncate text-[11.5px] text-muted-foreground">{t('device.statHealthIssues')}</div>
            <div className="font-mono text-lg font-semibold text-foreground tabular-nums">
              {counts.hasAnyHealthVisibility ? counts.healthIssues : '—'}
              {counts.hasAnyHealthVisibility && (
                <span className="ml-1 font-sans text-xs font-normal text-muted-foreground">
                  {t('device.statUnitIssues')}
                </span>
              )}
            </div>
          </div>
        </button>
      </div>

      {/* Filter & View Toolbar */}
      <div className="flex flex-wrap items-center gap-2.5">
        <div className="relative min-w-[200px] max-w-xs flex-1">
          <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" />
          <input
            type="text"
            value={search}
            onChange={(e) => onSearchChange(e.target.value)}
            placeholder={t('device.searchPlaceholder')}
            className="h-8 w-full rounded-lg border border-border bg-card pl-8 pr-3 text-xs text-foreground placeholder:text-muted-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong"
          />
        </div>

        <div className="inline-flex flex-wrap items-center rounded-lg border border-border bg-card p-0.5 text-xs">
          {(
            [
              { id: 'all', label: t('device.filterAll'), count: totalDeviceCount },
              { id: 'online', label: t('device.filterOnline'), count: counts.online },
              { id: 'offline', label: t('device.filterOffline'), count: counts.offline },
              { id: 'disabled', label: t('device.filterDisabled'), count: counts.disabled },
              { id: 'attention', label: t('device.filterAttention'), count: counts.attention },
            ] as const
          ).map((item) => (
            <button
              key={item.id}
              type="button"
              onClick={() => onStatusFilterChange(item.id)}
              className={cn(
                'inline-flex cursor-pointer items-center gap-1.5 whitespace-nowrap rounded-md px-2.5 py-1 text-xs transition-colors',
                statusFilter === item.id
                  ? 'bg-surface-3 font-medium text-foreground shadow-2xs'
                  : 'text-muted-foreground hover:text-foreground'
              )}
            >
              <span>{item.label}</span>
              <span className="font-mono text-[11px] opacity-75 tabular-nums">{item.count}</span>
            </button>
          ))}
        </div>

        <div className="ml-auto flex items-center gap-2">
          <Select
            aria-label={t('efficiency.sortBy')}
            value={sortBy}
            onValueChange={(v) => onSortByChange(v as SortKey)}
            options={sortOptions}
            wrapperClassName="w-32"
          />
          <div className="inline-flex rounded-lg border border-border bg-card p-0.5">
            <button
              type="button"
              onClick={() => onViewModeChange('grid')}
              aria-label={t('device.viewGrid')}
              aria-pressed={viewMode === 'grid'}
              className={cn(
                'flex h-7 w-7 cursor-pointer items-center justify-center rounded-md transition-colors',
                viewMode === 'grid'
                  ? 'bg-surface-3 text-foreground'
                  : 'text-muted-foreground hover:text-foreground'
              )}
            >
              <LayoutGrid className="h-3.5 w-3.5" />
            </button>
            <button
              type="button"
              onClick={() => onViewModeChange('list')}
              aria-label={t('device.viewList')}
              aria-pressed={viewMode === 'list'}
              className={cn(
                'flex h-7 w-7 cursor-pointer items-center justify-center rounded-md transition-colors',
                viewMode === 'list'
                  ? 'bg-surface-3 text-foreground'
                  : 'text-muted-foreground hover:text-foreground'
              )}
            >
              <List className="h-3.5 w-3.5" />
            </button>
          </div>
        </div>
      </div>
    </>
  );
}
