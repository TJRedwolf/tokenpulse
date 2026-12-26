import * as React from 'react';
import { Plus, Server } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { useI18n } from '@/contexts/I18nContext';
import { useTheme } from '@/contexts/ThemeContext';
import { splitDimensionValues } from '@/lib/analyticsQuery';
import type { BreakdownItem, DeviceSummary } from '@/types/api';
import { DeviceCard } from './DeviceCard';
import { DeviceListRow } from './DeviceListRow';
import { DeviceToolbar } from './DeviceToolbar';
import {
  computeDeviceCounts,
  computeTodayCostSummary,
  filterAndSortDevices,
  type SortKey,
  type StatusFilter,
  type ViewMode,
} from './deviceGridHelpers';

export interface DeviceGridProps {
  devices: DeviceSummary[];
  byTool?: BreakdownItem[];
  selectedDeviceId?: string;
  latestVersion?: string;
  onOpenUpdates?: () => void;
  onAddDevice: () => void;
  onViewHealth?: (device: DeviceSummary) => void;
  onEditDevice: (device: DeviceSummary) => void;
  onDeleteDevice: (device: DeviceSummary) => void;
  onRotateToken?: (device: DeviceSummary) => void;
  onToggleDisabled?: (device: DeviceSummary) => void;
  currentUserId?: string;
  isAdmin?: boolean;
  canAdd?: boolean;
  onSelectDevice?: (deviceId: string, additive?: boolean) => void;
}

export function DeviceGrid({
  devices,
  byTool = [],
  selectedDeviceId,
  latestVersion,
  onOpenUpdates,
  onAddDevice,
  onViewHealth,
  onEditDevice,
  onDeleteDevice,
  onRotateToken,
  onToggleDisabled,
  currentUserId,
  isAdmin,
  canAdd = true,
  onSelectDevice,
}: DeviceGridProps) {
  const { t } = useI18n();
  const { theme } = useTheme();
  const isDark = theme === 'dark';

  const [openMenuId, setOpenMenuId] = React.useState<string | null>(null);
  const [expandedToolsId, setExpandedToolsId] = React.useState<string | null>(null);
  const [search, setSearch] = React.useState('');
  const [statusFilter, setStatusFilter] = React.useState<StatusFilter>('all');
  const [sortBy, setSortBy] = React.useState<SortKey>('range');
  const [viewMode, setViewMode] = React.useState<ViewMode>('grid');

  const selectedDevices = React.useMemo(
    () => new Set(splitDimensionValues(selectedDeviceId)),
    [selectedDeviceId]
  );

  React.useEffect(() => {
    if (!openMenuId && !expandedToolsId) return;
    const onPointerDown = (e: PointerEvent) => {
      const target = e.target as HTMLElement | null;
      if (target?.closest('[data-device-popover]')) return;
      setOpenMenuId(null);
      setExpandedToolsId(null);
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        setOpenMenuId(null);
        setExpandedToolsId(null);
      }
    };
    document.addEventListener('pointerdown', onPointerDown);
    window.addEventListener('keydown', onKeyDown);
    return () => {
      document.removeEventListener('pointerdown', onPointerDown);
      window.removeEventListener('keydown', onKeyDown);
    };
  }, [openMenuId, expandedToolsId]);

  const toolUsageMap = React.useMemo(() => {
    const map = new Map<string, number>();
    for (const item of byTool) {
      map.set(item.key, item.total_tokens);
    }
    return map;
  }, [byTool]);

  const totalRangeTokens = React.useMemo(
    () => devices.reduce((sum, d) => sum + (d.total_tokens || 0), 0),
    [devices]
  );
  const totalTodayTokens = React.useMemo(
    () => devices.reduce((sum, d) => sum + (d.today_tokens || 0), 0),
    [devices]
  );
  const todayCostSummary = React.useMemo(() => computeTodayCostSummary(devices), [devices]);
  const counts = React.useMemo(
    () => computeDeviceCounts(devices, latestVersion),
    [devices, latestVersion]
  );

  const enforcePermissions = currentUserId !== undefined || isAdmin !== undefined;
  const showOwnerBadges = React.useMemo(() => {
    const owners = new Set(devices.map((d) => d.owner).filter(Boolean));
    if (owners.size > 1) return true;
    if (currentUserId) {
      return devices.some((d) => d.owner && d.owner !== currentUserId);
    }
    return false;
  }, [devices, currentUserId]);

  const filteredDevices = React.useMemo(
    () => filterAndSortDevices(devices, search, statusFilter, sortBy, latestVersion),
    [devices, search, statusFilter, sortBy, latestVersion]
  );

  if (devices.length === 0) {
    return (
      <div className="flex flex-col items-center justify-center rounded-2xl border border-dashed border-border-strong bg-card/50 px-4 py-16 text-center">
        <div className="mb-3 flex h-11 w-11 items-center justify-center rounded-xl bg-brand-muted text-brand">
          <Server className="h-5 w-5" />
        </div>
        <p className="text-sm font-semibold text-foreground">{t('device.emptyTitle')}</p>
        <p className="mb-5 mt-1 max-w-sm text-xs text-muted-foreground">{t('device.emptyDesc')}</p>
        {canAdd && (
          <Button
            size="sm"
            onClick={onAddDevice}
            className="bg-brand text-white hover:bg-brand/90 dark:text-zinc-950"
          >
            <Plus className="h-3.5 w-3.5" />
            {t('device.addFirst')}
          </Button>
        )}
      </div>
    );
  }

  return (
    <div className="space-y-4">
      <DeviceToolbar
        totalDeviceCount={devices.length}
        counts={counts}
        totalTodayTokens={totalTodayTokens}
        todayCostSummary={todayCostSummary}
        search={search}
        onSearchChange={setSearch}
        statusFilter={statusFilter}
        onStatusFilterChange={setStatusFilter}
        sortBy={sortBy}
        onSortByChange={setSortBy}
        viewMode={viewMode}
        onViewModeChange={setViewMode}
        onOpenUpdates={onOpenUpdates}
      />

      {/* Filtered Empty State */}
      {filteredDevices.length === 0 ? (
        <div className="rounded-2xl border border-dashed border-border bg-card/50 py-12 text-center text-xs text-muted-foreground">
          {t('device.noMatches')}
        </div>
      ) : viewMode === 'list' ? (
        <div className="overflow-x-auto rounded-2xl border border-border bg-card">
          <table className="w-full text-left text-xs">
            <thead>
              <tr className="border-b border-border bg-surface-2 text-[11px] font-medium text-muted-foreground">
                <th className="whitespace-nowrap px-4 py-2.5">{t('device.sortName')}</th>
                <th className="whitespace-nowrap px-3 py-2.5">{t('device.filterAll')}</th>
                <th className="whitespace-nowrap px-3 py-2.5 text-right">{t('device.today')}</th>
                <th className="whitespace-nowrap px-3 py-2.5 text-right">{t('device.rangeTotal')}</th>
                <th className="whitespace-nowrap px-3 py-2.5">{t('device.sparkline24h')}</th>
                <th className="whitespace-nowrap px-3 py-2.5">{t('health.title')}</th>
                <th className="whitespace-nowrap px-3 py-2.5 text-right">{t('common.menu')}</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-border">
              {filteredDevices.map((d) => {
                const canManage =
                  !enforcePermissions ||
                  Boolean(isAdmin) ||
                  (Boolean(currentUserId) && d.owner === currentUserId);
                return (
                  <DeviceListRow
                    key={d.device_id}
                    device={d}
                    canManage={canManage}
                    isSelected={selectedDevices.has(d.device_id)}
                    isDark={isDark}
                    isMenuOpen={openMenuId === d.device_id}
                    currentUserId={currentUserId}
                    isAdmin={isAdmin}
                    onSelectDevice={onSelectDevice}
                    onToggleMenu={() => {
                      setExpandedToolsId(null);
                      setOpenMenuId((prev) => (prev === d.device_id ? null : d.device_id));
                    }}
                    onCloseMenu={() => setOpenMenuId(null)}
                    onViewHealth={onViewHealth}
                    onEditDevice={onEditDevice}
                    onDeleteDevice={onDeleteDevice}
                    onRotateToken={onRotateToken}
                    onToggleDisabled={onToggleDisabled}
                  />
                );
              })}
            </tbody>
          </table>
        </div>
      ) : (
        <div className="grid grid-cols-1 gap-4 lg:grid-cols-2 2xl:grid-cols-3">
          {filteredDevices.map((d) => {
            const canManage =
              !enforcePermissions ||
              Boolean(isAdmin) ||
              (Boolean(currentUserId) && d.owner === currentUserId);
            return (
              <DeviceCard
                key={d.device_id}
                device={d}
                canManage={canManage}
                isSelected={selectedDevices.has(d.device_id)}
                showOwnerBadges={showOwnerBadges}
                totalRangeTokens={totalRangeTokens}
                toolUsageMap={toolUsageMap}
                latestVersion={latestVersion}
                isDark={isDark}
                isMenuOpen={openMenuId === d.device_id}
                isToolsExpanded={expandedToolsId === d.device_id}
                currentUserId={currentUserId}
                isAdmin={isAdmin}
                onSelectDevice={onSelectDevice}
                onToggleMenu={() => {
                  setExpandedToolsId(null);
                  setOpenMenuId((prev) => (prev === d.device_id ? null : d.device_id));
                }}
                onCloseMenu={() => setOpenMenuId(null)}
                onToggleExpandedTools={() => {
                  setOpenMenuId(null);
                  setExpandedToolsId((prev) => (prev === d.device_id ? null : d.device_id));
                }}
                onOpenUpdates={onOpenUpdates}
                onViewHealth={onViewHealth}
                onEditDevice={onEditDevice}
                onDeleteDevice={onDeleteDevice}
                onRotateToken={onRotateToken}
                onToggleDisabled={onToggleDisabled}
              />
            );
          })}

          {/* Trailing Dashed Add-Device Card */}
          {canAdd && (
            <button
              type="button"
              onClick={onAddDevice}
              className="flex min-h-[220px] cursor-pointer flex-col items-center justify-center rounded-2xl border border-dashed border-border-strong bg-transparent p-6 text-center transition-colors hover:border-brand-border hover:bg-brand-muted/40 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong"
            >
              <span className="mb-2.5 flex h-10 w-10 items-center justify-center rounded-xl bg-brand-muted text-brand">
                <Plus className="h-5 w-5" />
              </span>
              <span className="text-sm font-medium text-foreground">{t('device.addDevice')}</span>
              <span className="mt-1 max-w-[220px] text-xs text-muted-foreground">
                {t('device.addCardDesc')}
              </span>
            </button>
          )}
        </div>
      )}
    </div>
  );
}
