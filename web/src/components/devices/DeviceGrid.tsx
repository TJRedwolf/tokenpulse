import * as React from 'react';
import {
  Ban,
  CheckCircle2,
  Container,
  Folder,
  KeyRound,
  Laptop,
  Monitor,
  MoreHorizontal,
  Pencil,
  Plus,
  Server,
  Stethoscope,
  Trash2,
  User,
} from 'lucide-react';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card';
import { useCurrency } from '@/contexts/CurrencyContext';
import { useI18n } from '@/contexts/I18nContext';
import { useTheme } from '@/contexts/ThemeContext';
import { splitDimensionValues } from '@/lib/analyticsQuery';
import { TOOL_PALETTE_DARK, TOOL_PALETTE_LIGHT } from '@/lib/modelFamily';
import { canViewDeviceHealth, cn, formatRelativeTime, formatTokens } from '@/lib/utils';
import type { BreakdownItem, DeviceSummary } from '@/types/api';

interface DeviceGridProps {
  devices: DeviceSummary[];
  byTool?: BreakdownItem[];
  selectedDeviceId?: string;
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

const MAX_VISIBLE_TOOLS = 4;

function formatAgentVersion(v?: string): string {
  if (!v) return '';
  const trimmed = v.trim();
  if (!trimmed) return '';
  if (trimmed.toLowerCase() === 'dev') return 'dev';
  return /^[vV]/.test(trimmed) ? trimmed : `v${trimmed}`;
}

function DeviceFormIcon({ os, deployMode }: { os?: string; deployMode?: string }) {
  const cls = 'h-4 w-4 shrink-0 text-muted-foreground';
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

export function DeviceGrid({
  devices,
  byTool = [],
  selectedDeviceId,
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
  const [openMenuId, setOpenMenuId] = React.useState<string | null>(null);
  const [expandedToolsId, setExpandedToolsId] = React.useState<string | null>(null);
  const toolPalette = theme === 'dark' ? TOOL_PALETTE_DARK : TOOL_PALETTE_LIGHT;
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

  const onlineCount = devices.filter((d) => d.online).length;
  const enforcePermissions = currentUserId !== undefined || isAdmin !== undefined;
  const showOwnerBadges = React.useMemo(() => {
    const owners = new Set(devices.map((d) => d.owner).filter(Boolean));
    if (owners.size > 1) return true;
    if (currentUserId) {
      return devices.some((d) => d.owner && d.owner !== currentUserId);
    }
    return false;
  }, [devices, currentUserId]);

  return (
    <Card>
      <CardHeader className="flex flex-row flex-wrap items-center justify-between gap-3 space-y-0 pb-3">
        <div className="flex flex-wrap items-center gap-2">
          <CardTitle>{t('device.title')}</CardTitle>
          <span className="rounded border border-border bg-muted/60 px-1.5 py-0.5 font-mono text-[10px] font-medium text-muted-foreground tabular-nums">
            {t('device.summary', { online: onlineCount, total: devices.length })}
          </span>
        </div>
        {canAdd && (
          <Button
            variant="outline"
            size="sm"
            onClick={onAddDevice}
            className="border-border-strong bg-transparent text-foreground hover:bg-muted"
          >
            <Plus className="h-3.5 w-3.5" />
            {t('device.addDevice')}
          </Button>
        )}
      </CardHeader>
      <CardContent>
        {devices.length === 0 ? (
          <div className="flex flex-col items-center justify-center rounded-lg border border-dashed border-border/80 bg-muted/20 px-4 py-12 text-center">
            <div className="mb-3 flex h-10 w-10 items-center justify-center rounded-full border border-border/70 bg-card text-muted-foreground">
              <Server className="h-5 w-5" />
            </div>
            <p className="text-sm font-medium text-foreground">{t('device.emptyTitle')}</p>
            <p className="mb-4 mt-1 max-w-sm text-xs text-muted-foreground">
              {t('device.emptyDesc')}
            </p>
            {canAdd && (
              <Button
                variant="outline"
                size="sm"
                onClick={onAddDevice}
                className="border-border-strong bg-transparent text-foreground hover:bg-muted"
              >
                <Plus className="h-3.5 w-3.5" />
                {t('device.addFirst')}
              </Button>
            )}
          </div>
        ) : (
          <div className="grid grid-cols-1 gap-3.5 md:grid-cols-2 xl:grid-cols-3 2xl:grid-cols-4">
            {devices.map((d) => {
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

              const sharePct =
                totalRangeTokens > 0 ? ((d.total_tokens || 0) / totalRangeTokens) * 100 : 0;

              const timeStatusText = !d.last_seen_at
                ? t('device.awaitingHeartbeat')
                : d.online
                ? t('device.heartbeat', { time: formatRelativeTime(d.last_seen_at, locale) })
                : t('device.offlineSince', { time: formatRelativeTime(d.last_seen_at, locale) });

              const hasOpenPopover = openMenuId === d.device_id || expandedToolsId === d.device_id;
              const displayName = d.device_name || d.device_id;
              const offlineMutedCls =
                !d.online && !hasOpenPopover
                  ? 'opacity-75 grayscale-[25%] transition-[opacity,filter] group-hover:opacity-95 group-hover:grayscale-0'
                  : '';

              const hostMetaRaw = [d.os, d.arch, deployLabel, formatAgentVersion(d.agent_version)]
                .filter(Boolean)
                .join(' · ');
              const hostMetaText = hostMetaRaw || '—';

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
                    'group relative flex h-full flex-col justify-between rounded-lg border p-4 transition-all focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong',
                    hasOpenPopover && 'z-20',
                    onSelectDevice && 'cursor-pointer',
                    d.online
                      ? 'border-border/80 bg-card hover:border-border-strong/80 hover:bg-muted/35 dark:bg-background/40 dark:hover:bg-muted/25'
                      : 'border-border/60 bg-muted/25 hover:border-border-strong/60 dark:bg-background/20',
                    isSelected &&
                      'border-emerald-500/60 ring-1 ring-emerald-500/50 dark:border-emerald-500/50'
                  )}
                >
                  <div>
                    <div className="flex items-start justify-between gap-2">
                      <div className={cn('flex min-w-0 items-center gap-2', offlineMutedCls)}>
                        <span
                          className={`h-2.5 w-2.5 shrink-0 rounded-full ${
                            d.online
                              ? 'bg-emerald-500 shadow-[0_0_8px_rgba(16,185,129,0.6)]'
                              : 'bg-zinc-400 dark:bg-zinc-600'
                          }`}
                          title={d.online ? t('device.online') : t('device.offline')}
                        />
                        <DeviceFormIcon os={d.os} deployMode={d.deploy_mode} />
                        <span
                          className="truncate text-sm font-semibold text-foreground"
                          title={displayName}
                        >
                          {displayName}
                        </span>
                      </div>

                      {canManage && (
                        <div
                          data-device-popover
                          className="relative shrink-0"
                          onClick={(e) => e.stopPropagation()}
                        >
                          <Button
                            variant="ghost"
                            size="icon"
                            className="h-7 w-7 text-muted-foreground/80 hover:text-foreground"
                            onClick={() => {
                              setExpandedToolsId(null);
                              setOpenMenuId((prev) =>
                                prev === d.device_id ? null : d.device_id
                              );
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
                              className="absolute right-0 top-full z-20 mt-1 w-56 rounded-md border border-border bg-card p-1 text-card-foreground shadow-lg"
                            >
                              {onViewHealth && canViewDeviceHealth(currentUserId, d.owner, isAdmin) && (
                                <button
                                  type="button"
                                  role="menuitem"
                                  onClick={() => {
                                    setOpenMenuId(null);
                                    onViewHealth(d);
                                  }}
                                  className="flex w-full cursor-pointer items-center gap-2 rounded px-2 py-1.5 text-left text-xs font-medium text-foreground outline-none hover:bg-muted focus-visible:bg-muted focus-visible:ring-2 focus-visible:ring-border-strong"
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
                                className="flex w-full cursor-pointer items-center gap-2 rounded px-2 py-1.5 text-left text-xs font-medium text-foreground outline-none hover:bg-muted focus-visible:bg-muted focus-visible:ring-2 focus-visible:ring-border-strong"
                              >
                                <Pencil className="h-3.5 w-3.5 text-muted-foreground" />
                                <span>{t('device.edit')}</span>
                              </button>
                              {onRotateToken && (
                                <button
                                  type="button"
                                  role="menuitem"
                                  onClick={() => {
                                    setOpenMenuId(null);
                                    onRotateToken(d);
                                  }}
                                  className="flex w-full cursor-pointer items-center gap-2 rounded px-2 py-1.5 text-left text-xs font-medium text-foreground outline-none hover:bg-muted focus-visible:bg-muted focus-visible:ring-2 focus-visible:ring-border-strong"
                                >
                                  <KeyRound className="h-3.5 w-3.5 text-muted-foreground" />
                                  <span>{t('device.rotateToken')}</span>
                                </button>
                              )}
                              {onToggleDisabled && (
                                <button
                                  type="button"
                                  role="menuitem"
                                  onClick={() => {
                                    setOpenMenuId(null);
                                    onToggleDisabled(d);
                                  }}
                                  className="flex w-full cursor-pointer items-center gap-2 rounded px-2 py-1.5 text-left text-xs font-medium text-foreground outline-none hover:bg-muted focus-visible:bg-muted focus-visible:ring-2 focus-visible:ring-border-strong"
                                >
                                  {d.disabled ? (
                                    <CheckCircle2 className="h-3.5 w-3.5 text-emerald-500" />
                                  ) : (
                                    <Ban className="h-3.5 w-3.5 text-amber-500" />
                                  )}
                                  <span>
                                    {d.disabled ? t('device.enable') : t('device.disable')}
                                  </span>
                                </button>
                              )}
                              <button
                                type="button"
                                role="menuitem"
                                onClick={() => {
                                  setOpenMenuId(null);
                                  onDeleteDevice(d);
                                }}
                                className="flex w-full cursor-pointer items-center gap-2 rounded px-2 py-1.5 text-left text-xs font-medium text-destructive outline-none hover:bg-muted focus-visible:bg-muted focus-visible:ring-2 focus-visible:ring-border-strong"
                              >
                                <Trash2 className="h-3.5 w-3.5" />
                                <span>{t('device.delete')}</span>
                              </button>
                            </div>
                          )}
                        </div>
                      )}
                    </div>

                    {/* Group, Owner, Tags & Update Status (no deploy mode badge here) */}
                    {(d.disabled ||
                      (showOwnerBadges && d.owner_name) ||
                      d.group_name ||
                      (d.tags && d.tags.length > 0) ||
                      d.update_status === 'pending' ||
                      d.update_status === 'downloading' ||
                      d.update_status === 'applying' ||
                      d.update_status === 'restarting' ||
                      d.update_status === 'failed') && (
                      <div className={cn('mt-2 flex flex-wrap items-center gap-1.5', offlineMutedCls)}>
                        {d.disabled && (
                          <Badge variant="destructive">{t('device.disabledBadge')}</Badge>
                        )}
                        {showOwnerBadges && d.owner_name && (
                          <Badge variant="secondary" className="gap-1">
                            <User className="h-2.5 w-2.5 shrink-0 opacity-75" aria-hidden="true" />
                            <span>{d.owner_name}</span>
                          </Badge>
                        )}
                        {d.update_status === 'downloading' && (
                          <Badge variant="warning">{t('device.updateStatus.downloading')}</Badge>
                        )}
                        {d.update_status === 'applying' && (
                          <Badge variant="warning">{t('device.updateStatus.applying')}</Badge>
                        )}
                        {d.update_status === 'restarting' && (
                          <Badge variant="warning">{t('device.updateStatus.restarting')}</Badge>
                        )}
                        {d.update_status === 'pending' && (
                          <Badge variant="warning">{t('device.updateStatus.pending')}</Badge>
                        )}
                        {d.update_status === 'failed' && (
                          <Badge variant="destructive" title={d.update_error || undefined}>
                            {t('device.updateStatus.failed')}
                          </Badge>
                        )}
                        {d.group_name && (
                          <Badge variant="default" className="gap-1">
                            <Folder className="h-2.5 w-2.5 shrink-0 opacity-70" aria-hidden="true" />
                            <span>{d.group_name}</span>
                          </Badge>
                        )}
                        {(d.tags ?? []).map((tag) => (
                          <Badge key={tag} variant="outline">
                            #{tag}
                          </Badge>
                        ))}
                      </div>
                    )}

                    {/* Active Tools: wrapping primary tools + +N overflow popover */}
                    {sortedTools.length > 0 && (
                      <div data-device-popover className="relative mt-2.5">
                        <div className={cn('flex flex-wrap items-center gap-1', offlineMutedCls)}>
                          {visibleTools.map((tool) => {
                            const dotColor =
                              toolColorMap.get(tool) ?? fallbackToolColor(tool, toolPalette);
                            return (
                              <span
                                key={tool}
                                className="inline-flex shrink-0 items-center gap-1.5 rounded border border-zinc-200/80 bg-zinc-100/80 px-1.5 py-0.5 text-[11px] font-medium leading-tight text-zinc-700 whitespace-nowrap dark:border-white/[0.08] dark:bg-white/[0.05] dark:text-zinc-300"
                              >
                                <span
                                  className="h-1.5 w-1.5 shrink-0 rounded-full"
                                  style={{ backgroundColor: dotColor }}
                                  aria-hidden="true"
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
                              className="inline-flex shrink-0 cursor-pointer items-center rounded border border-border bg-muted/80 px-1.5 py-0.5 font-mono text-[10px] font-medium text-muted-foreground hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong"
                            >
                              +{hiddenTools.length}
                            </button>
                          )}
                        </div>

                        {expandedToolsId === d.device_id && hiddenTools.length > 0 && (
                          <div
                            onClick={(e) => e.stopPropagation()}
                            className="absolute left-0 top-full z-20 mt-1.5 w-60 max-w-[calc(100vw-3rem)] rounded-lg border border-border bg-card p-2.5 text-card-foreground shadow-lg"
                          >
                            <div className="mb-1.5 text-[10px] font-medium text-muted-foreground">
                              {t('device.allToolsTitle')} ({sortedTools.length})
                            </div>
                            <div className="flex flex-wrap gap-1">
                              {sortedTools.map((tool) => {
                                const dotColor =
                                  toolColorMap.get(tool) ?? fallbackToolColor(tool, toolPalette);
                                return (
                                  <span
                                    key={tool}
                                    className="inline-flex items-center gap-1.5 rounded border border-zinc-200/80 bg-zinc-100/80 px-1.5 py-0.5 text-[11px] font-medium text-zinc-700 dark:border-white/[0.08] dark:bg-white/[0.05] dark:text-zinc-300"
                                  >
                                    <span
                                      className="h-1.5 w-1.5 shrink-0 rounded-full"
                                      style={{ backgroundColor: dotColor }}
                                      aria-hidden="true"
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
                  </div>

                  {/* Metrics, Share Bar & Metadata */}
                  <div className={cn('mt-3.5 pt-1', offlineMutedCls)}>
                    <div className="grid grid-cols-2 gap-2.5 text-xs">
                      <div className="min-w-0">
                        <span className="block text-[11px] text-muted-foreground">{t('device.today')}</span>
                        <div className="mt-0.5 flex flex-wrap items-baseline gap-x-1 font-mono tabular-nums">
                          <span className="font-semibold text-foreground">
                            {formatTokens(d.today_tokens ?? 0)}
                          </span>
                          <span className="text-[11px] text-muted-foreground">
                            ({d.today_cost_unavailable ? '—' : formatCost(d.today_cost_usd ?? 0)})
                          </span>
                        </div>
                      </div>
                      <div className="min-w-0 text-right">
                        <span className="block text-[11px] text-muted-foreground">
                          {t('device.rangeTotal')}
                        </span>
                        <div className="mt-0.5 flex flex-wrap items-baseline justify-end gap-x-1 font-mono tabular-nums">
                          <span className="font-semibold text-foreground">
                            {formatTokens(d.total_tokens)}
                          </span>
                          <span className="text-[11px] text-muted-foreground">
                            ({d.cost_unavailable ? '—' : formatCost(d.cost_usd)})
                          </span>
                        </div>
                      </div>
                    </div>

                    {/* Global usage share progress bar */}
                    <div
                      className="mt-2.5 space-y-1"
                      title={t('device.usageShare', { pct: `${sharePct.toFixed(1)}%` })}
                    >
                      <div className="flex items-center justify-end font-mono text-[10px] text-muted-foreground tabular-nums">
                        <span>{t('device.shareLabel', { pct: `${sharePct.toFixed(1)}%` })}</span>
                      </div>
                      <div className="h-1 w-full overflow-hidden rounded-full bg-track">
                        <div
                          className="h-full rounded-full bg-emerald-500/80 transition-all dark:bg-emerald-500/70"
                          style={{
                            width: `${Math.max(sharePct, (d.total_tokens || 0) > 0 ? 2 : 0)}%`,
                          }}
                        />
                      </div>
                    </div>

                    <div className="mt-3 flex items-center justify-between gap-2 border-t border-border/60 pt-2.5 text-[11px] text-muted-foreground">
                      <span className="truncate" title={hostMetaRaw || undefined}>
                        {hostMetaText}
                      </span>
                      <span className="shrink-0 font-mono tabular-nums">
                        {timeStatusText}
                      </span>
                    </div>
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </CardContent>
    </Card>
  );
}
