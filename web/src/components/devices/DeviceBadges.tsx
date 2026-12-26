import * as React from 'react';
import {
  Activity,
  AlertTriangle,
  Ban,
  CheckCircle2,
  Clock,
  Container,
  KeyRound,
  Laptop,
  Monitor,
  MoreHorizontal,
  Pencil,
  Server,
  Stethoscope,
  Trash2,
} from 'lucide-react';
import { Button } from '@/components/ui/button';
import { useI18n } from '@/contexts/I18nContext';
import { canViewDeviceHealth, cn, formatRelativeTime } from '@/lib/utils';
import type { DeviceSummary } from '@/types/api';

export function DeviceFormIcon({ os, deployMode }: { os?: string; deployMode?: string }) {
  const cls = 'h-4 w-4 shrink-0 text-foreground/80';
  if (deployMode === 'docker') return <Container className={cls} />;
  const lower = (os ?? '').toLowerCase();
  if (lower.includes('win')) return <Monitor className={cls} />;
  if (lower.includes('darwin') || lower.includes('mac')) return <Laptop className={cls} />;
  return <Server className={cls} />;
}

export function DeviceStatusPill({ device }: { device: DeviceSummary }) {
  const { locale, t } = useI18n();
  if (device.disabled) {
    return (
      <span className="inline-flex shrink-0 items-center gap-1.5 whitespace-nowrap rounded-full border border-dashed border-border-strong px-2 py-0.5 text-[11px] font-medium text-muted-foreground">
        <span className="h-1.5 w-1.5 rounded-full bg-muted-foreground/60" />
        {t('device.disabledBadge')}
      </span>
    );
  }
  if (device.online) {
    return (
      <span className="inline-flex shrink-0 items-center gap-1.5 whitespace-nowrap rounded-full bg-emerald-500/12 px-2 py-0.5 text-[11px] font-medium text-up">
        <span className="h-1.5 w-1.5 rounded-full bg-brand shadow-[0_0_0_3px_var(--brand-muted)]" />
        {t('device.online')}
      </span>
    );
  }
  return (
    <span className="inline-flex shrink-0 items-center gap-1.5 whitespace-nowrap rounded-full bg-surface-3 px-2 py-0.5 text-[11px] font-medium text-muted-foreground">
      <span className="h-1.5 w-1.5 rounded-full bg-muted-foreground/60" />
      {device.last_seen_at
        ? formatRelativeTime(device.last_seen_at, locale)
        : t('device.offline')}
    </span>
  );
}

export interface DeviceHealthBadgeProps {
  device: DeviceSummary;
  currentUserId?: string;
  isAdmin?: boolean;
  onViewHealth?: (device: DeviceSummary) => void;
}

export function DeviceHealthBadge({
  device,
  currentUserId,
  isAdmin,
  onViewHealth,
}: DeviceHealthBadgeProps) {
  const { locale, t } = useI18n();
  const hs = device.health_summary;
  const canView = Boolean(onViewHealth && canViewDeviceHealth(currentUserId, device.owner, isAdmin));
  if (!hs || !canView) {
    if (!device.online && !device.disabled && device.last_seen_at) {
      return (
        <span className="inline-flex items-center gap-1 text-muted-foreground">
          <Clock className="h-3.5 w-3.5 shrink-0" />
          <span className="truncate">
            {t('device.offlineSince', { time: formatRelativeTime(device.last_seen_at, locale) })}
          </span>
        </span>
      );
    }
    return null;
  }

  let content: React.ReactNode;
  let colorCls = 'text-muted-foreground';
  if (hs.status === 'ok') {
    colorCls = 'text-up';
    content = (
      <>
        <Activity className="h-3.5 w-3.5 shrink-0" />
        <span className="truncate">{t('device.healthOk')}</span>
      </>
    );
  } else if (hs.status === 'error') {
    colorCls = 'text-amber-600 dark:text-amber-400';
    const label =
      hs.error_tools && hs.error_tools.length === 1 && hs.issue_count === 1
        ? t('device.healthErrorTool', { tool: hs.error_tools[0] })
        : t('device.healthErrorCount', { count: hs.issue_count || 1 });
    content = (
      <>
        <AlertTriangle className="h-3.5 w-3.5 shrink-0" />
        <span className="truncate">{label}</span>
      </>
    );
  } else if (hs.status === 'warning') {
    colorCls = 'text-amber-600 dark:text-amber-400';
    content = (
      <>
        <AlertTriangle className="h-3.5 w-3.5 shrink-0" />
        <span className="truncate">{t('device.healthWarning')}</span>
      </>
    );
  } else if (hs.status === 'historical') {
    content = (
      <>
        <Clock className="h-3.5 w-3.5 shrink-0" />
        <span className="truncate">{t('device.healthHistorical')}</span>
      </>
    );
  } else {
    content = (
      <>
        <Stethoscope className="h-3.5 w-3.5 shrink-0" />
        <span className="truncate">{t('device.healthUnknown')}</span>
      </>
    );
  }

  return (
    <button
      type="button"
      onClick={(e) => {
        e.stopPropagation();
        onViewHealth?.(device);
      }}
      title={t('health.title')}
      className={cn(
        'inline-flex min-w-0 cursor-pointer items-center gap-1 rounded-md px-1 py-0.5 text-[11.5px] font-medium transition-colors hover:bg-surface-2',
        colorCls
      )}
    >
      {content}
    </button>
  );
}

export interface DeviceActionMenuProps {
  device: DeviceSummary;
  canManage: boolean;
  isOpen: boolean;
  currentUserId?: string;
  isAdmin?: boolean;
  onToggleOpen: () => void;
  onCloseMenu: () => void;
  onViewHealth?: (device: DeviceSummary) => void;
  onEditDevice: (device: DeviceSummary) => void;
  onDeleteDevice: (device: DeviceSummary) => void;
  onRotateToken?: (device: DeviceSummary) => void;
  onToggleDisabled?: (device: DeviceSummary) => void;
}

export function DeviceActionMenu({
  device,
  canManage,
  isOpen,
  currentUserId,
  isAdmin,
  onToggleOpen,
  onCloseMenu,
  onViewHealth,
  onEditDevice,
  onDeleteDevice,
  onRotateToken,
  onToggleDisabled,
}: DeviceActionMenuProps) {
  const { t } = useI18n();
  if (!canManage) return null;

  return (
    <div
      data-device-popover
      className="relative flex shrink-0 items-center gap-0.5"
      onClick={(e) => e.stopPropagation()}
    >
      {onRotateToken && (
        <Button
          variant="ghost"
          size="icon"
          className="h-7 w-7 text-muted-foreground hover:text-foreground"
          onClick={() => onRotateToken(device)}
          title={t('device.rotateToken')}
          aria-label={t('device.rotateToken')}
        >
          <KeyRound className="h-3.5 w-3.5" />
        </Button>
      )}
      <Button
        variant="ghost"
        size="icon"
        className="h-7 w-7 text-muted-foreground hover:text-foreground"
        onClick={onToggleOpen}
        title={t('device.moreActions')}
        aria-label={t('device.moreActions')}
        aria-expanded={isOpen}
        aria-haspopup="menu"
      >
        <MoreHorizontal className="h-4 w-4" />
      </Button>

      {isOpen && (
        <div
          role="menu"
          className="absolute bottom-full right-0 z-30 mb-1 w-52 rounded-xl border border-border bg-card p-1 text-card-foreground shadow-xl"
        >
          {onViewHealth && canViewDeviceHealth(currentUserId, device.owner, isAdmin) && (
            <button
              type="button"
              role="menuitem"
              onClick={() => {
                onCloseMenu();
                onViewHealth(device);
              }}
              className="flex w-full cursor-pointer items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-xs font-medium text-foreground hover:bg-surface-2"
            >
              <Stethoscope className="h-3.5 w-3.5 text-muted-foreground" />
              <span>{t('health.title')}</span>
            </button>
          )}
          <button
            type="button"
            role="menuitem"
            onClick={() => {
              onCloseMenu();
              onEditDevice(device);
            }}
            className="flex w-full cursor-pointer items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-xs font-medium text-foreground hover:bg-surface-2"
          >
            <Pencil className="h-3.5 w-3.5 text-muted-foreground" />
            <span>{t('device.edit')}</span>
          </button>
          {onToggleDisabled && (
            <button
              type="button"
              role="menuitem"
              onClick={() => {
                onCloseMenu();
                onToggleDisabled(device);
              }}
              className="flex w-full cursor-pointer items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-xs font-medium text-foreground hover:bg-surface-2"
            >
              {device.disabled ? (
                <CheckCircle2 className="h-3.5 w-3.5 text-emerald-500" />
              ) : (
                <Ban className="h-3.5 w-3.5 text-amber-500" />
              )}
              <span>{device.disabled ? t('device.enable') : t('device.disable')}</span>
            </button>
          )}
          <button
            type="button"
            role="menuitem"
            onClick={() => {
              onCloseMenu();
              onDeleteDevice(device);
            }}
            className="flex w-full cursor-pointer items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-xs font-medium text-destructive hover:bg-surface-2"
          >
            <Trash2 className="h-3.5 w-3.5" />
            <span>{t('device.delete')}</span>
          </button>
        </div>
      )}
    </div>
  );
}
