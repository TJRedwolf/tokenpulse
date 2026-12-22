import * as React from 'react';
import {
  Activity,
  AlertTriangle,
  ArrowUpCircle,
  Ban,
  CheckCircle2,
  Clock,
  Container,
  Folder,
  KeyRound,
  Laptop,
  Layers,
  LayoutGrid,
  List,
  Monitor,
  MoreHorizontal,
  Pencil,
  Plus,
  Search,
  Server,
  Stethoscope,
  Trash2,
  User,
} from 'lucide-react';
import { MiniSparkline } from '@/components/charts/MiniSparkline';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Select } from '@/components/ui/select';
import { useCurrency } from '@/contexts/CurrencyContext';
import { useI18n } from '@/contexts/I18nContext';
import { useTheme } from '@/contexts/ThemeContext';
import { splitDimensionValues } from '@/lib/analyticsQuery';
import { TOOL_PALETTE_DARK, TOOL_PALETTE_LIGHT } from '@/lib/modelFamily';
import { isOutdatedVersion, formatVersionLabel } from '@/lib/updateStatus';
import { canViewDeviceHealth, cn, formatRelativeTime, formatTokens } from '@/lib/utils';
import type { BreakdownItem, DeviceSummary } from '@/types/api';

interface DeviceGridProps {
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

type StatusFilter = 'all' | 'online' | 'offline' | 'disabled' | 'attention';
type SortKey = 'range' | 'today' | 'name' | 'last_seen';
type ViewMode = 'grid' | 'list';

const MAX_VISIBLE_TOOLS = 4;

function formatAgentVersion(v?: string): string {
  if (!v) return '';
  const trimmed = v.trim();
  if (!trimmed) return '';
  if (trimmed.toLowerCase() === 'dev') return 'dev';
  return /^[vV]/.test(trimmed) ? trimmed : `v${trimmed}`;
}

function DeviceFormIcon({ os, deployMode }: { os?: string; deployMode?: string }) {
  const cls = 'h-4 w-4 shrink-0 text-foreground/80';
  if (deployMode === 'docker') return <Container className={cls} />;
  const lower = (os ?? '').toLowerCase();
  if (lower.includes('win')) return <Monitor className={cls} />;
  if (lower.includes('darwin') || lower.includes('mac')) return <Laptop className={cls} />;
  return <Server className={cls} />;
}

function fallbackToolColor(tool: string, palette: string[]): string {
  let hash = 0;
  for (let i = 0; i < tool.length; i++) {
    hash = (hash * 31 + tool.charCodeAt(i)) >>> 0;
  }
  return palette[hash % palette.length];
}

function hasHealthIssue(d: DeviceSummary): boolean {
  const s = d.health_summary?.status;
  return s === 'error' || s === 'warning';
}

function deviceNeedsAttention(d: DeviceSummary, latestVersion?: string): boolean {
  if (d.disabled) return false;
  if (hasHealthIssue(d)) return true;
  if (d.update_status === 'failed') return true;
  if (latestVersion && isOutdatedVersion(d.agent_version, latestVersion)) return true;
  if (!d.online && Boolean(d.last_seen_at)) return true;
  return false;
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
  const { locale, t } = useI18n();
  const { theme } = useTheme();
  const { formatCost } = useCurrency();
  const isDark = theme === 'dark';

  const [openMenuId, setOpenMenuId] = React.useState<string | null>(null);
  const [expandedToolsId, setExpandedToolsId] = React.useState<string | null>(null);
  const [search, setSearch] = React.useState('');
  const [statusFilter, setStatusFilter] = React.useState<StatusFilter>('all');
  const [sortBy, setSortBy] = React.useState<SortKey>('range');
  const [viewMode, setViewMode] = React.useState<ViewMode>('grid');

  const toolPalette = isDark ? TOOL_PALETTE_DARK : TOOL_PALETTE_LIGHT;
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

  const toolColorMap = React.useMemo(() => {
    const sorted = [...byTool].sort((a, b) => b.total_tokens - a.total_tokens);
    const map = new Map<string, string>();
    sorted.forEach((item, idx) => {
      map.set(item.key, toolPalette[idx % toolPalette.length]);
    });
    return map;
  }, [byTool, toolPalette]);

  const totalRangeTokens = React.useMemo(
    () => devices.reduce((sum, d) => sum + (d.total_tokens || 0), 0),
    [devices]
  );
  const totalTodayTokens = React.useMemo(
    () => devices.reduce((sum, d) => sum + (d.today_tokens || 0), 0),
    [devices]
  );
  const totalTodayCost = React.useMemo(
    () => devices.reduce((sum, d) => sum + (d.today_cost_usd || 0), 0),
    [devices]
  );

  const counts = React.useMemo(() => {
    let online = 0;
    let offline = 0;
    let disabled = 0;
    let attention = 0;
    let updatable = 0;
    let healthIssues = 0;
    let hasAnyHealthVisibility = false;

    for (const d of devices) {
      if (d.disabled) {
        disabled++;
      } else if (d.online) {
        online++;
      } else {
        offline++;
      }
      if (deviceNeedsAttention(d, latestVersion)) attention++;
      if (!d.disabled && latestVersion && isOutdatedVersion(d.agent_version, latestVersion)) {
        updatable++;
      }
      if (d.health_summary) {
        hasAnyHealthVisibility = true;
        if (hasHealthIssue(d)) healthIssues++;
      }
    }
    return { online, offline, disabled, attention, updatable, healthIssues, hasAnyHealthVisibility };
  }, [devices, latestVersion]);

  const enforcePermissions = currentUserId !== undefined || isAdmin !== undefined;
  const showOwnerBadges = React.useMemo(() => {
    const owners = new Set(devices.map((d) => d.owner).filter(Boolean));
    if (owners.size > 1) return true;
    if (currentUserId) {
      return devices.some((d) => d.owner && d.owner !== currentUserId);
    }
    return false;
  }, [devices, currentUserId]);

  const filteredDevices = React.useMemo(() => {
    const q = search.trim().toLowerCase();
    const list = devices.filter((d) => {
      if (statusFilter === 'online' && (!d.online || d.disabled)) return false;
      if (statusFilter === 'offline' && (d.online || d.disabled)) return false;
      if (statusFilter === 'disabled' && !d.disabled) return false;
      if (statusFilter === 'attention' && !deviceNeedsAttention(d, latestVersion)) return false;
      if (q) {
        const hay = [
          d.device_name,
          d.device_id,
          d.group_name,
          d.owner_name,
          d.os,
          ...(d.tags ?? []),
          ...(d.active_tools ?? []),
        ]
          .filter(Boolean)
          .join(' ')
          .toLowerCase();
        if (!hay.includes(q)) return false;
      }
      return true;
    });

    const sorted = [...list];
    sorted.sort((a, b) => {
      if (sortBy === 'today') {
        const diff = (b.today_tokens ?? 0) - (a.today_tokens ?? 0);
        if (diff !== 0) return diff;
      } else if (sortBy === 'name') {
        return (a.device_name || a.device_id).localeCompare(b.device_name || b.device_id);
      } else if (sortBy === 'last_seen') {
        const ta = a.last_seen_at ? Date.parse(a.last_seen_at) : 0;
        const tb = b.last_seen_at ? Date.parse(b.last_seen_at) : 0;
        if (tb !== ta) return tb - ta;
      } else {
        const diff = (b.total_tokens || 0) - (a.total_tokens || 0);
        if (diff !== 0) return diff;
      }
      return (a.device_name || a.device_id).localeCompare(b.device_name || b.device_id);
    });
    return sorted;
  }, [devices, search, statusFilter, sortBy, latestVersion]);

  const sortOptions = React.useMemo(
    () => [
      { value: 'range', label: t('device.sortRange') },
      { value: 'today', label: t('device.sortToday') },
      { value: 'name', label: t('device.sortName') },
      { value: 'last_seen', label: t('device.sortLastSeen') },
    ],
    [t]
  );

  const renderHealthBadge = (d: DeviceSummary) => {
    const hs = d.health_summary;
    const canView = Boolean(onViewHealth && canViewDeviceHealth(currentUserId, d.owner, isAdmin));
    if (!hs || !canView) {
      if (!d.online && !d.disabled && d.last_seen_at) {
        return (
          <span className="inline-flex items-center gap-1 text-muted-foreground">
            <Clock className="h-3.5 w-3.5 shrink-0" />
            <span className="truncate">
              {t('device.offlineSince', { time: formatRelativeTime(d.last_seen_at, locale) })}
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
          onViewHealth?.(d);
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
  };

  const renderStatusPill = (d: DeviceSummary) => {
    if (d.disabled) {
      return (
        <span className="inline-flex shrink-0 items-center gap-1.5 whitespace-nowrap rounded-full border border-dashed border-border-strong px-2 py-0.5 text-[11px] font-medium text-muted-foreground">
          <span className="h-1.5 w-1.5 rounded-full bg-muted-foreground/60" />
          {t('device.disabledBadge')}
        </span>
      );
    }
    if (d.online) {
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
        {d.last_seen_at
          ? formatRelativeTime(d.last_seen_at, locale)
          : t('device.offline')}
      </span>
    );
  };

  const renderActionMenu = (d: DeviceSummary, canManage: boolean) => {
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
            onClick={() => onRotateToken(d)}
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
          onClick={() => {
            setExpandedToolsId(null);
            setOpenMenuId((prev) => (prev === d.device_id ? null : d.device_id));
          }}
          title={t('device.moreActions')}
          aria-label={t('device.moreActions')}
          aria-expanded={openMenuId === d.device_id}
          aria-haspopup="menu"
        >
          <MoreHorizontal className="h-4 w-4" />
        </Button>

        {openMenuId === d.device_id && (
          <div
            role="menu"
            className="absolute bottom-full right-0 z-30 mb-1 w-52 rounded-xl border border-border bg-card p-1 text-card-foreground shadow-xl"
          >
            {onViewHealth && canViewDeviceHealth(currentUserId, d.owner, isAdmin) && (
              <button
                type="button"
                role="menuitem"
                onClick={() => {
                  setOpenMenuId(null);
                  onViewHealth(d);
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
                setOpenMenuId(null);
                onEditDevice(d);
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
                  setOpenMenuId(null);
                  onToggleDisabled(d);
                }}
                className="flex w-full cursor-pointer items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-xs font-medium text-foreground hover:bg-surface-2"
              >
                {d.disabled ? (
                  <CheckCircle2 className="h-3.5 w-3.5 text-emerald-500" />
                ) : (
                  <Ban className="h-3.5 w-3.5 text-amber-500" />
                )}
                <span>{d.disabled ? t('device.enable') : t('device.disable')}</span>
              </button>
            )}
            <button
              type="button"
              role="menuitem"
              onClick={() => {
                setOpenMenuId(null);
                onDeleteDevice(d);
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
  };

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
              <span className="text-sm font-normal text-muted-foreground"> / {devices.length}</span>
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
                {formatCost(totalTodayCost)}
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
            setStatusFilter((prev) => (prev === 'attention' ? 'all' : 'attention'))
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
            onChange={(e) => setSearch(e.target.value)}
            placeholder={t('device.searchPlaceholder')}
            className="h-8 w-full rounded-lg border border-border bg-card pl-8 pr-3 text-xs text-foreground placeholder:text-muted-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong"
          />
        </div>

        <div className="inline-flex flex-wrap items-center rounded-lg border border-border bg-card p-0.5 text-xs">
          {(
            [
              { id: 'all', label: t('device.filterAll'), count: devices.length },
              { id: 'online', label: t('device.filterOnline'), count: counts.online },
              { id: 'offline', label: t('device.filterOffline'), count: counts.offline },
              { id: 'disabled', label: t('device.filterDisabled'), count: counts.disabled },
              { id: 'attention', label: t('device.filterAttention'), count: counts.attention },
            ] as const
          ).map((item) => (
            <button
              key={item.id}
              type="button"
              onClick={() => setStatusFilter(item.id)}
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
            onValueChange={(v) => setSortBy(v as SortKey)}
            options={sortOptions}
            wrapperClassName="w-32"
          />
          <div className="inline-flex rounded-lg border border-border bg-card p-0.5">
            <button
              type="button"
              onClick={() => setViewMode('grid')}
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
              onClick={() => setViewMode('list')}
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
                const isSelected = selectedDevices.has(d.device_id);
                const deployLabel =
                  d.deploy_mode === 'docker'
                    ? t('device.deployDocker')
                    : d.deploy_mode === 'binary'
                      ? t('device.deployBinary')
                      : '';
                const hostMeta = [d.os, d.arch, formatAgentVersion(d.agent_version), deployLabel]
                  .filter(Boolean)
                  .join(' · ');

                return (
                  <tr
                    key={d.device_id}
                    onClick={(e) => onSelectDevice?.(d.device_id, e.ctrlKey || e.metaKey || e.shiftKey)}
                    className={cn(
                      'transition-colors hover:bg-surface-2/70',
                      onSelectDevice && 'cursor-pointer',
                      isSelected && 'bg-brand-muted',
                      d.disabled && 'opacity-65'
                    )}
                  >
                    <td className="px-4 py-3">
                      <div className="flex items-center gap-2.5">
                        <span className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg bg-surface-3">
                          <DeviceFormIcon os={d.os} deployMode={d.deploy_mode} />
                        </span>
                        <div className="min-w-0">
                          <div className="truncate font-semibold text-foreground">
                            {d.device_name || d.device_id}
                          </div>
                          {hostMeta && (
                            <div className="truncate font-mono text-[11px] text-muted-foreground">
                              {hostMeta}
                            </div>
                          )}
                        </div>
                      </div>
                    </td>
                    <td className="px-3 py-3">{renderStatusPill(d)}</td>
                    <td className="px-3 py-3 text-right font-mono tabular-nums">
                      <div className="font-medium text-foreground">{formatTokens(d.today_tokens ?? 0)}</div>
                      <div className="text-[11px] text-muted-foreground">
                        {d.today_cost_unavailable ? '—' : formatCost(d.today_cost_usd ?? 0)}
                      </div>
                    </td>
                    <td className="px-3 py-3 text-right font-mono tabular-nums">
                      <div className="font-medium text-foreground">{formatTokens(d.total_tokens)}</div>
                      <div className="text-[11px] text-muted-foreground">
                        {d.cost_unavailable ? '—' : formatCost(d.cost_usd)}
                      </div>
                    </td>
                    <td className="w-28 px-3 py-3">
                      {d.sparkline_24h && d.sparkline_24h.length > 1 ? (
                        <MiniSparkline
                          values={d.sparkline_24h}
                          color={d.online ? (isDark ? '#10b981' : '#059669') : '#7b838e'}
                          height={24}
                        />
                      ) : (
                        <span className="text-muted-foreground">—</span>
                      )}
                    </td>
                    <td className="px-3 py-3">{renderHealthBadge(d)}</td>
                    <td className="px-3 py-3 text-right">{renderActionMenu(d, canManage)}</td>
                  </tr>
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
            const isSelected = selectedDevices.has(d.device_id);
            const sortedTools = [...(d.active_tools ?? [])].sort((a, b) => {
              const diff = (toolUsageMap.get(b) ?? 0) - (toolUsageMap.get(a) ?? 0);
              return diff !== 0 ? diff : a.localeCompare(b);
            });
            const visibleTools = sortedTools.slice(0, MAX_VISIBLE_TOOLS);
            const hiddenTools = sortedTools.slice(MAX_VISIBLE_TOOLS);

            const deployLabel =
              d.deploy_mode === 'docker'
                ? t('device.deployDocker')
                : d.deploy_mode === 'binary'
                  ? t('device.deployBinary')
                  : '';
            const hostMetaRaw = [d.os, d.arch, formatAgentVersion(d.agent_version), deployLabel]
              .filter(Boolean)
              .join(' · ');

            const sharePct =
              totalRangeTokens > 0 ? ((d.total_tokens || 0) / totalRangeTokens) * 100 : 0;
            const hasUpdate =
              !d.disabled && Boolean(latestVersion && isOutdatedVersion(d.agent_version, latestVersion));
            const hasOpenPopover = openMenuId === d.device_id || expandedToolsId === d.device_id;
            const displayName = d.device_name || d.device_id;

            return (
              <div
                key={d.device_id}
                role={onSelectDevice ? 'button' : undefined}
                tabIndex={onSelectDevice ? 0 : undefined}
                aria-pressed={onSelectDevice ? isSelected : undefined}
                onClick={(e) => onSelectDevice?.(d.device_id, e.ctrlKey || e.metaKey || e.shiftKey)}
                onKeyDown={(e) => {
                  if (!onSelectDevice || e.target !== e.currentTarget) return;
                  if (e.key === 'Enter' || e.key === ' ') {
                    e.preventDefault();
                    onSelectDevice(d.device_id, e.ctrlKey || e.metaKey || e.shiftKey);
                  }
                }}
                className={cn(
                  'group relative flex h-full flex-col justify-between gap-3 rounded-2xl border bg-card p-4 transition-all focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong',
                  hasOpenPopover && 'z-20',
                  onSelectDevice && 'cursor-pointer',
                  isSelected
                    ? 'border-brand-border ring-2 ring-brand-muted'
                    : 'border-border hover:border-border-strong',
                  d.disabled && 'opacity-65'
                )}
              >
                <div className="space-y-3">
                  {/* Card Header */}
                  <div className="flex items-start gap-2.5">
                    <span className="flex h-9 w-9 shrink-0 items-center justify-center rounded-xl bg-surface-3">
                      <DeviceFormIcon os={d.os} deployMode={d.deploy_mode} />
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
                    {renderStatusPill(d)}
                  </div>

                  {/* Group, Owner & Tags */}
                  {(d.group_name ||
                    (showOwnerBadges && d.owner_name) ||
                    (d.tags && d.tags.length > 0)) && (
                    <div className="flex flex-wrap items-center gap-1.5">
                      {showOwnerBadges && d.owner_name && (
                        <Badge variant="secondary" className="gap-1">
                          <User className="h-2.5 w-2.5 shrink-0 opacity-75" />
                          <span>{d.owner_name}</span>
                        </Badge>
                      )}
                      {d.group_name && (
                        <span className="inline-flex items-center gap-1 rounded-md border border-border bg-surface-2 px-2 py-0.5 text-[11px] font-medium text-foreground">
                          <Folder className="h-3 w-3 text-muted-foreground" />
                          <span>{d.group_name}</span>
                        </span>
                      )}
                      {(d.tags ?? []).map((tag) => (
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
                        {visibleTools.map((tool) => {
                          const dotColor =
                            toolColorMap.get(tool) ?? fallbackToolColor(tool, toolPalette);
                          return (
                            <span
                              key={tool}
                              className="inline-flex shrink-0 items-center gap-1.5 rounded-md border border-border bg-surface-2 px-2 py-0.5 text-[11px] font-medium text-foreground/85"
                            >
                              <span
                                className="h-1.5 w-1.5 shrink-0 rounded-full"
                                style={{ backgroundColor: dotColor }}
                              />
                              <span>{tool}</span>
                            </span>
                          );
                        })}
                        {hiddenTools.length > 0 && (
                          <button
                            type="button"
                            aria-expanded={expandedToolsId === d.device_id}
                            onClick={(e) => {
                              e.stopPropagation();
                              setOpenMenuId(null);
                              setExpandedToolsId((prev) =>
                                prev === d.device_id ? null : d.device_id
                              );
                            }}
                            title={hiddenTools.join(', ')}
                            className="inline-flex cursor-pointer items-center rounded-md border border-border bg-surface-2 px-1.5 py-0.5 font-mono text-[10.5px] text-muted-foreground hover:text-foreground"
                          >
                            +{hiddenTools.length}
                          </button>
                        )}
                      </div>

                      {expandedToolsId === d.device_id && hiddenTools.length > 0 && (
                        <div
                          onClick={(e) => e.stopPropagation()}
                          className="absolute left-0 top-full z-20 mt-1.5 w-60 max-w-[calc(100vw-3rem)] rounded-xl border border-border bg-card p-2.5 text-card-foreground shadow-xl"
                        >
                          <div className="mb-1.5 text-[10.5px] font-medium text-muted-foreground">
                            {t('device.allToolsTitle')} ({sortedTools.length})
                          </div>
                          <div className="flex flex-wrap gap-1">
                            {sortedTools.map((tool) => {
                              const dotColor =
                                toolColorMap.get(tool) ?? fallbackToolColor(tool, toolPalette);
                              return (
                                <span
                                  key={tool}
                                  className="inline-flex items-center gap-1.5 rounded-md border border-border bg-surface-2 px-1.5 py-0.5 text-[11px] font-medium text-foreground/85"
                                >
                                  <span
                                    className="h-1.5 w-1.5 shrink-0 rounded-full"
                                    style={{ backgroundColor: dotColor }}
                                  />
                                  <span>{tool}</span>
                                </span>
                              );
                            })}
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
                        {d.disabled ? '—' : formatTokens(d.today_tokens ?? 0)}
                      </div>
                      {!d.disabled && (
                        <div className="truncate font-mono text-[10.5px] text-muted-foreground tabular-nums">
                          {d.today_cost_unavailable ? '—' : formatCost(d.today_cost_usd ?? 0)}
                        </div>
                      )}
                    </div>
                    <div className="px-2.5 py-2">
                      <div className="text-[10.5px] text-muted-foreground">{t('device.rangeTotal')}</div>
                      <div className="mt-0.5 truncate font-mono text-xs font-semibold text-foreground tabular-nums">
                        {formatTokens(d.total_tokens)}
                      </div>
                      <div className="truncate font-mono text-[10.5px] text-muted-foreground tabular-nums">
                        {d.cost_unavailable ? '—' : formatCost(d.cost_usd)}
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
                          className="h-full rounded-full bg-brand transition-all"
                          style={{
                            width: `${Math.max(sharePct, (d.total_tokens || 0) > 0 ? 3 : 0)}%`,
                          }}
                        />
                      </div>
                    </div>
                  </div>

                  {/* 24h Sparkline (Hub API Extension) */}
                  {!d.disabled && d.sparkline_24h && d.sparkline_24h.length > 1 && (
                    <div title={t('device.sparkline24h')}>
                      <MiniSparkline
                        values={d.sparkline_24h}
                        color={d.online ? (isDark ? '#10b981' : '#059669') : '#7b838e'}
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
                      {d.last_seen_at
                        ? formatRelativeTime(d.last_seen_at, locale)
                        : t('device.awaitingHeartbeat')}
                    </span>
                    {renderHealthBadge(d)}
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
                    {renderActionMenu(d, canManage)}
                  </div>
                </div>
              </div>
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
