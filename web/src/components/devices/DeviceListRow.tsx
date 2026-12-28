import { MiniSparkline } from '@/components/charts/MiniSparkline';
import { useCurrency } from '@/contexts/CurrencyContext';
import { useI18n } from '@/contexts/I18nContext';
import { cn, formatTokens } from '@/lib/utils';
import type { DeviceSummary } from '@/types/api';
import {
  DeviceActionMenu,
  DeviceFormIcon,
  DeviceHealthBadge,
  DeviceStatusPill,
} from './DeviceBadges';
import { buildDeviceHostMeta } from './deviceGridHelpers';

export interface DeviceListRowProps {
  device: DeviceSummary;
  canManage: boolean;
  isSelected: boolean;
  isDark: boolean;
  isMenuOpen: boolean;
  currentUserId?: string;
  isAdmin?: boolean;
  onSelectDevice?: (deviceId: string, additive?: boolean) => void;
  onToggleMenu: () => void;
  onCloseMenu: () => void;
  onViewHealth?: (device: DeviceSummary) => void;
  onEditDevice: (device: DeviceSummary) => void;
  onDeleteDevice: (device: DeviceSummary) => void;
  onRotateToken?: (device: DeviceSummary) => void;
  onToggleDisabled?: (device: DeviceSummary) => void;
}

export function DeviceListRow({
  device,
  canManage,
  isSelected,
  isDark,
  isMenuOpen,
  currentUserId,
  isAdmin,
  onSelectDevice,
  onToggleMenu,
  onCloseMenu,
  onViewHealth,
  onEditDevice,
  onDeleteDevice,
  onRotateToken,
  onToggleDisabled,
}: DeviceListRowProps) {
  const { t } = useI18n();
  const { formatCost } = useCurrency();
  const hostMeta = buildDeviceHostMeta(device, t);

  return (
    <tr
      onClick={(e) => onSelectDevice?.(device.device_id, e.ctrlKey || e.metaKey || e.shiftKey)}
      className={cn(
        'transition-colors hover:bg-surface-2/70',
        onSelectDevice && 'cursor-pointer',
        isSelected && 'bg-brand-muted',
        device.disabled && 'opacity-65'
      )}
    >
      <td className="px-4 py-3">
        <div className="flex items-center gap-2.5">
          <span className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg bg-surface-3">
            <DeviceFormIcon os={device.os} osDistro={device.os_distro} deployMode={device.deploy_mode} />
          </span>
          <div className="min-w-0">
            <div className="truncate font-semibold text-foreground">
              {device.device_name || device.device_id}
            </div>
            {hostMeta && (
              <div className="truncate font-mono text-[11px] text-muted-foreground">
                {hostMeta}
              </div>
            )}
          </div>
        </div>
      </td>
      <td className="px-3 py-3">
        <DeviceStatusPill device={device} />
      </td>
      <td className="px-3 py-3 text-right font-mono tabular-nums">
        <div className="font-medium text-foreground">{formatTokens(device.today_tokens ?? 0)}</div>
        <div className="text-[11px] text-muted-foreground">
          {device.today_cost_unavailable ? '—' : formatCost(device.today_cost_usd ?? 0)}
        </div>
      </td>
      <td className="px-3 py-3 text-right font-mono tabular-nums">
        <div className="font-medium text-foreground">{formatTokens(device.total_tokens)}</div>
        <div className="text-[11px] text-muted-foreground">
          {device.cost_unavailable ? '—' : formatCost(device.cost_usd)}
        </div>
      </td>
      <td className="w-28 px-3 py-3">
        {device.sparkline_24h && device.sparkline_24h.length > 1 ? (
          <MiniSparkline
            values={device.sparkline_24h}
            color={device.online ? (isDark ? '#10b981' : '#059669') : '#7b838e'}
            height={24}
          />
        ) : (
          <span className="text-muted-foreground">—</span>
        )}
      </td>
      <td className="px-3 py-3">
        <DeviceHealthBadge
          device={device}
          currentUserId={currentUserId}
          isAdmin={isAdmin}
          onViewHealth={onViewHealth}
        />
      </td>
      <td className="px-3 py-3 text-right">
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
      </td>
    </tr>
  );
}
