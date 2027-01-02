import { Folder, User } from 'lucide-react';
import { MiniSparkline } from '@/components/charts/MiniSparkline';
import { ToolIcon } from '@/components/icons/BrandIcon';
import { Badge } from '@/components/ui/badge';
import { useCurrency } from '@/contexts/CurrencyContext';
import { useI18n } from '@/contexts/I18nContext';
import { formatVersionLabel, isOutdatedVersion } from '@/lib/updateStatus';
import { cn, formatRelativeTime, formatTokens } from '@/lib/utils';
import type { DeviceSummary } from '@/types/api';
import {
  DeviceActionMenu,
  DeviceFormIcon,
  DeviceHealthBadge,
  DeviceStatusPill,
} from './DeviceBadges';
import { buildDeviceHostMeta, MAX_VISIBLE_TOOLS } from './deviceGridHelpers';

export interface DeviceCardProps {
  device: DeviceSummary;
  canManage: boolean;
  isSelected: boolean;
  showOwnerBadges: boolean;
  totalRangeTokens: number;
  toolUsageMap: Map<string, number>;
  latestVersion?: string;
  isDark: boolean;
  isMenuOpen: boolean;
  isToolsExpanded: boolean;
  currentUserId?: string;
  isAdmin?: boolean;
  onSelectDevice?: (deviceId: string, additive?: boolean) => void;
  onToggleMenu: () => void;
  onCloseMenu: () => void;
  onToggleExpandedTools: () => void;
  onOpenUpdates?: () => void;
  onViewHealth?: (device: DeviceSummary) => void;
  onEditDevice: (device: DeviceSummary) => void;
  onDeleteDevice: (device: DeviceSummary) => void;
  onRotateToken?: (device: DeviceSummary) => void;
  onToggleDisabled?: (device: DeviceSummary) => void;
}

export function DeviceCard({
  device,
  canManage,
  isSelected,
  showOwnerBadges,
  totalRangeTokens,
  toolUsageMap,
  latestVersion,
  isDark,
  isMenuOpen,
  isToolsExpanded,
  currentUserId,
  isAdmin,
  onSelectDevice,
  onToggleMenu,
  onCloseMenu,
  onToggleExpandedTools,
  onOpenUpdates,
  onViewHealth,
  onEditDevice,
  onDeleteDevice,
  onRotateToken,
  onToggleDisabled,
}: DeviceCardProps) {
  const { locale, t } = useI18n();
  const { formatCost } = useCurrency();

  const sortedTools = [...(device.active_tools ?? [])].sort((a, b) => {
    const diff = (toolUsageMap.get(b) ?? 0) - (toolUsageMap.get(a) ?? 0);
    return diff !== 0 ? diff : a.localeCompare(b);
  });
  const visibleTools = sortedTools.slice(0, MAX_VISIBLE_TOOLS);
  const hiddenTools = sortedTools.slice(MAX_VISIBLE_TOOLS);

  const hostMetaRaw = buildDeviceHostMeta(device, t);
  const sharePct =
    totalRangeTokens > 0 ? ((device.total_tokens || 0) / totalRangeTokens) * 100 : 0;
  const hasUpdate =
    !device.disabled && Boolean(latestVersion && isOutdatedVersion(device.agent_version, latestVersion));
  const hasOpenPopover = isMenuOpen || isToolsExpanded;
  const displayName = device.device_name || device.device_id;

  return (
    <div
      role={onSelectDevice ? 'button' : undefined}
      tabIndex={onSelectDevice ? 0 : undefined}
      aria-pressed={onSelectDevice ? isSelected : undefined}
      onClick={(e) => onSelectDevice?.(device.device_id, e.ctrlKey || e.metaKey || e.shiftKey)}
      onKeyDown={(e) => {
        if (!onSelectDevice || e.target !== e.currentTarget) return;
        if (e.key === 'Enter' || e.key === ' ') {
          e.preventDefault();
          onSelectDevice(device.device_id, e.ctrlKey || e.metaKey || e.shiftKey);
        }
      }}
      className={cn(
        'group relative flex h-full flex-col justify-between gap-3 rounded-2xl border bg-card p-4 transition-all focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong',
        hasOpenPopover && 'z-20',
        onSelectDevice && 'cursor-pointer',
        isSelected
          ? 'border-brand-border ring-2 ring-brand-muted'
          : 'border-border hover:border-border-strong',
        device.disabled && 'opacity-65'
      )}
    >
      <div className="space-y-3">
        {/* Card Header */}
        <div className="flex items-start gap-2.5">
          <span className="flex h-9 w-9 shrink-0 items-center justify-center rounded-xl bg-surface-3">
            <DeviceFormIcon os={device.os} osDistro={device.os_distro} deployMode={device.deploy_mode} />
          </span>
          <div className="min-w-0 flex-1">
            <div className="truncate text-sm font-semibold text-foreground" title={displayName}>
              {displayName}
            </div>
            {hostMetaRaw && (
              <div
                className="mt-0.5 truncate font-mono text-[11px] text-muted-foreground"
                title={hostMetaRaw}
              >
                {hostMetaRaw}
              </div>
            )}
          </div>
          <DeviceStatusPill device={device} />
        </div>

        {/* Group, Owner & Tags */}
        {(device.group_name ||
          (showOwnerBadges && device.owner_name) ||
          (device.tags && device.tags.length > 0)) && (
          <div className="flex flex-wrap items-center gap-1.5">
            {showOwnerBadges && device.owner_name && (
              <Badge variant="secondary" className="gap-1">
                <User className="h-2.5 w-2.5 shrink-0 opacity-75" />
                <span>{device.owner_name}</span>
              </Badge>
            )}
            {device.group_name && (
              <span className="inline-flex items-center gap-1 rounded-md border border-border bg-surface-2 px-2 py-0.5 text-[11px] font-medium text-foreground">
                <Folder className="h-3 w-3 text-muted-foreground" />
                <span>{device.group_name}</span>
              </span>
            )}
            {(device.tags ?? []).map((tag) => (
              <span
                key={tag}
                className="inline-flex items-center rounded-md border border-border bg-surface-2 px-1.5 py-0.5 text-[11px] text-muted-foreground"
              >
                #{tag}
              </span>
            ))}
          </div>
        )}

        {/* Active Tools */}
        {sortedTools.length > 0 && (
          <div data-device-popover className="relative">
            <div className="flex flex-wrap items-center gap-1.5">
              {visibleTools.map((tool) => (
                <span
                  key={tool}
                  className="inline-flex shrink-0 items-center gap-1.5 rounded-md border border-border bg-surface-2 px-2 py-0.5 text-[11px] font-medium text-foreground/85"
                >
                  <ToolIcon tool={tool} className="h-3 w-3" />
                  <span>{tool}</span>
                </span>
              ))}
              {hiddenTools.length > 0 && (
                <button
                  type="button"
                  aria-expanded={isToolsExpanded}
                  onClick={(e) => {
                    e.stopPropagation();
                    onToggleExpandedTools();
                  }}
                  title={hiddenTools.join(', ')}
                  className="inline-flex cursor-pointer items-center rounded-md border border-border bg-surface-2 px-1.5 py-0.5 font-mono text-[10.5px] text-muted-foreground hover:text-foreground"
                >
                  +{hiddenTools.length}
                </button>
              )}
            </div>

            {isToolsExpanded && hiddenTools.length > 0 && (
              <div
                onClick={(e) => e.stopPropagation()}
                className="tp-popover-enter absolute left-0 top-full z-20 mt-1.5 w-60 max-w-[calc(100vw-3rem)] rounded-xl border border-border bg-card p-2.5 text-card-foreground shadow-xl"
              >
                <div className="mb-1.5 text-[10.5px] font-medium text-muted-foreground">
                  {t('device.allToolsTitle')} ({sortedTools.length})
                </div>
                <div className="flex flex-wrap gap-1">
                  {sortedTools.map((tool) => (
                    <span
                      key={tool}
                      className="inline-flex items-center gap-1.5 rounded-md border border-border bg-surface-2 px-1.5 py-0.5 text-[11px] font-medium text-foreground/85"
                    >
                      <ToolIcon tool={tool} className="h-3 w-3" />
                      <span>{tool}</span>
                    </span>
                  ))}
                </div>
              </div>
            )}
          </div>
        )}

        {/* 3-Column Metrics Box */}
        <div className="grid grid-cols-3 divide-x divide-border rounded-xl border border-border bg-surface-2">
          <div className="px-2.5 py-2">
            <div className="text-[10.5px] text-muted-foreground">{t('device.today')}</div>
            <div className="mt-0.5 truncate font-mono text-xs font-semibold text-foreground tabular-nums">
              {device.disabled ? '—' : formatTokens(device.today_tokens ?? 0)}
            </div>
            {!device.disabled && (
              <div className="truncate font-mono text-[10.5px] text-muted-foreground tabular-nums">
                {device.today_cost_unavailable ? '—' : formatCost(device.today_cost_usd ?? 0)}
              </div>
            )}
          </div>
          <div className="px-2.5 py-2">
            <div className="text-[10.5px] text-muted-foreground">{t('device.rangeTotal')}</div>
            <div className="mt-0.5 truncate font-mono text-xs font-semibold text-foreground tabular-nums">
              {formatTokens(device.total_tokens)}
            </div>
            <div className="truncate font-mono text-[10.5px] text-muted-foreground tabular-nums">
              {device.cost_unavailable ? '—' : formatCost(device.cost_usd)}
            </div>
          </div>
          <div className="px-2.5 py-2">
            <div className="text-[10.5px] text-muted-foreground">
              {t('device.shareLabel', { pct: '' }).replace(/\s+/g, '') || '%'}
            </div>
            <div className="mt-0.5 font-mono text-xs font-semibold text-foreground tabular-nums">
              {sharePct.toFixed(1)}%
            </div>
            <div className="mt-1.5 h-1 w-full overflow-hidden rounded-full bg-surface-3">
              <div
                className="bg-brand-gradient h-full rounded-full transition-all"
                style={{
                  width: `${Math.max(sharePct, (device.total_tokens || 0) > 0 ? 3 : 0)}%`,
                }}
              />
            </div>
          </div>
        </div>

        {/* 24h Sparkline (Hub API Extension) */}
        {!device.disabled && device.sparkline_24h && device.sparkline_24h.length > 1 && (
          <div title={t('device.sparkline24h')}>
            <MiniSparkline
              values={device.sparkline_24h}
              color={device.online ? (isDark ? '#10b981' : '#059669') : '#7b838e'}
              height={30}
              ariaLabel={t('device.sparkline24h')}
            />
          </div>
        )}
      </div>

      {/* Card Footer: Heartbeat + Health Summary + Update Pill + Quick Actions */}
      <div className="flex flex-wrap items-center justify-between gap-2 border-t border-border/70 pt-2.5 text-[11.5px] text-muted-foreground">
        <div className="flex min-w-0 items-center gap-2.5">
          <span className="shrink-0 whitespace-nowrap font-mono text-[11px] tabular-nums">
            {device.last_seen_at
              ? formatRelativeTime(device.last_seen_at, locale)
              : t('device.awaitingHeartbeat')}
          </span>
          <DeviceHealthBadge
            device={device}
            currentUserId={currentUserId}
            isAdmin={isAdmin}
            onViewHealth={onViewHealth}
          />
        </div>

        <div className="flex shrink-0 items-center gap-1.5">
          {hasUpdate && onOpenUpdates && (
            <button
              type="button"
              onClick={(e) => {
                e.stopPropagation();
                onOpenUpdates();
              }}
              className="inline-flex cursor-pointer items-center whitespace-nowrap rounded-full bg-amber-500/14 px-2 py-0.5 font-mono text-[10.5px] font-medium text-amber-600 hover:bg-amber-500/20 dark:text-amber-400"
            >
              {t('device.updateBadge', { version: formatVersionLabel(latestVersion) })}
            </button>
          )}
          <DeviceActionMenu
            device={device}
            canManage={canManage}
            isOpen={isMenuOpen}
            currentUserId={currentUserId}
            isAdmin={isAdmin}
            onToggleOpen={onToggleMenu}
            onCloseMenu={onCloseMenu}
            onViewHealth={onViewHealth}
            onEditDevice={onEditDevice}
            onDeleteDevice={onDeleteDevice}
            onRotateToken={onRotateToken}
            onToggleDisabled={onToggleDisabled}
          />
        </div>
      </div>
    </div>
  );
}
