import { Container, Laptop, Pencil, Plus, Server, Terminal, Trash2 } from 'lucide-react';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card';
import { useI18n } from '@/contexts/I18nContext';
import { formatRelativeTime, formatTokens, formatUSD } from '@/lib/utils';
import type { DeviceSummary } from '@/types/api';

interface DeviceGridProps {
  devices: DeviceSummary[];
  onAddDevice: () => void;
  onEditDevice: (device: DeviceSummary) => void;
  onDeleteDevice: (device: DeviceSummary) => void;
  currentUserId?: string;
  isAdmin?: boolean;
  canAdd?: boolean;
  onSelectDevice?: (deviceId: string) => void;
}

function formatAgentVersion(v?: string): string {
  if (!v) return '';
  const trimmed = v.trim();
  if (!trimmed) return '';
  if (trimmed.toLowerCase() === 'dev') return 'dev';
  return /^[vV]/.test(trimmed) ? trimmed : `v${trimmed}`;
}

export function DeviceGrid({
  devices,
  onAddDevice,
  onEditDevice,
  onDeleteDevice,
  currentUserId,
  isAdmin,
  canAdd = true,
  onSelectDevice,
}: DeviceGridProps) {
  const { locale, t } = useI18n();
  const onlineCount = devices.filter((d) => d.online).length;
  const enforcePermissions = currentUserId !== undefined || isAdmin !== undefined;

  return (
    <Card>
      <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-3">
        <div>
          <CardTitle className="text-base">{t('device.title')}</CardTitle>
          <p className="text-xs text-muted-foreground mt-0.5">
            {t('device.summary', { online: onlineCount, total: devices.length })}
          </p>
        </div>
        {canAdd && (
          <Button size="sm" onClick={onAddDevice}>
            <Plus className="h-3.5 w-3.5" />
            {t('device.addDevice')}
          </Button>
        )}
      </CardHeader>
      <CardContent>
        {devices.length === 0 ? (
          <div className="flex flex-col items-center justify-center rounded-lg border border-dashed border-border py-10 text-center">
            <Server className="h-8 w-8 text-muted-foreground/60 mb-2" />
            <p className="text-sm font-medium">{t('device.emptyTitle')}</p>
            <p className="text-xs text-muted-foreground mt-1 mb-3">
              {t('device.emptyDesc')}
            </p>
            {canAdd && (
              <Button size="sm" onClick={onAddDevice}>
                <Plus className="h-3.5 w-3.5" />
                {t('device.addFirst')}
              </Button>
            )}
          </div>
        ) : (
          <div className="grid grid-cols-1 gap-3 md:grid-cols-2 xl:grid-cols-3">
            {devices.map((d) => (
              <div
                key={d.device_id}
                className="group flex flex-col justify-between rounded-lg border border-border bg-background/40 p-4 transition-colors hover:bg-muted/30"
              >
                <div>
                  <div className="flex items-start justify-between gap-2">
                    <div className="flex items-center gap-2 min-w-0">
                      <span
                        className={`h-2.5 w-2.5 shrink-0 rounded-full ${
                          d.online
                            ? 'bg-emerald-500 shadow-[0_0_8px_rgba(16,185,129,0.6)]'
                            : 'bg-zinc-400 dark:bg-zinc-600'
                        }`}
                        title={d.online ? t('device.online') : t('device.offline')}
                      />
                      <Laptop className="h-4 w-4 shrink-0 text-muted-foreground" />
                      {onSelectDevice ? (
                        <button
                          type="button"
                          onClick={() => onSelectDevice(d.device_id)}
                          className="truncate text-left text-sm font-semibold hover:underline cursor-pointer"
                        >
                          {d.device_name || d.device_id}
                        </button>
                      ) : (
                        <span className="truncate text-sm font-semibold">
                          {d.device_name || d.device_id}
                        </span>
                      )}
                    </div>

                    {(!enforcePermissions ||
                      Boolean(isAdmin) ||
                      (Boolean(currentUserId) && d.owner === currentUserId)) && (
                      <div className="flex items-center gap-1 opacity-80 group-hover:opacity-100">
                        <Button
                          variant="ghost"
                          size="icon"
                          className="h-7 w-7"
                          onClick={() => onEditDevice(d)}
                          title={t('device.edit')}
                          aria-label={t('device.edit')}
                        >
                          <Pencil className="h-3.5 w-3.5" />
                        </Button>
                        <Button
                          variant="ghost"
                          size="icon"
                          className="h-7 w-7 text-muted-foreground hover:text-destructive"
                          onClick={() => onDeleteDevice(d)}
                          title={t('device.delete')}
                          aria-label={t('device.delete')}
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </Button>
                      </div>
                    )}
                  </div>

                  {/* Group, Tags, Deploy Mode & Update Status */}
                  {(d.group_name ||
                    (d.tags && d.tags.length > 0) ||
                    d.deploy_mode === 'docker' ||
                    d.deploy_mode === 'binary' ||
                    d.update_status === 'pending' ||
                    d.update_status === 'downloading' ||
                    d.update_status === 'applying' ||
                    d.update_status === 'restarting' ||
                    d.update_status === 'failed') && (
                    <div className="mt-2 flex flex-wrap items-center gap-1.5">
                      {d.deploy_mode === 'docker' && (
                        <Badge variant="secondary">
                          <Container className="h-3 w-3" />
                          {t('device.deployDocker')}
                        </Badge>
                      )}
                      {d.deploy_mode === 'binary' && (
                        <Badge variant="secondary">
                          <Terminal className="h-3 w-3" />
                          {t('device.deployBinary')}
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
                        <Badge
                          variant="destructive"
                          title={d.update_error || undefined}
                        >
                          {t('device.updateStatus.failed')}
                        </Badge>
                      )}
                      {d.group_name && <Badge variant="default">{d.group_name}</Badge>}
                      {(d.tags ?? []).map((tag) => (
                        <Badge key={tag} variant="outline">
                          #{tag}
                        </Badge>
                      ))}
                    </div>
                  )}

                  {/* Active Tools */}
                  {d.active_tools && d.active_tools.length > 0 && (
                    <div className="mt-2.5 flex flex-wrap gap-1">
                      {d.active_tools.map((tool) => (
                        <Badge key={tool} variant="outline" className="text-foreground/85">
                          {tool}
                        </Badge>
                      ))}
                    </div>
                  )}
                </div>

                {/* Metrics & Metadata */}
                <div className="mt-4 border-t border-border pt-3">
                  <div className="grid grid-cols-2 gap-2 text-xs">
                    <div>
                      <span className="text-muted-foreground block">{t('device.today')}</span>
                      <span className="font-mono font-semibold tabular-nums">
                        {formatTokens(d.today_tokens ?? 0)}
                      </span>{' '}
                      <span className="font-mono text-muted-foreground tabular-nums">
                        ({formatUSD(d.today_cost_usd ?? 0)})
                      </span>
                    </div>
                    <div className="text-right">
                      <span className="text-muted-foreground block">{t('device.rangeTotal')}</span>
                      <span className="font-mono font-semibold tabular-nums">
                        {formatTokens(d.total_tokens)}
                      </span>{' '}
                      <span className="font-mono text-muted-foreground tabular-nums">
                        ({formatUSD(d.cost_usd)})
                      </span>
                    </div>
                  </div>

                  <div className="mt-2.5 flex items-center justify-between text-[11px] text-muted-foreground">
                    <span className="truncate">
                      {[d.os, d.arch, formatAgentVersion(d.agent_version)]
                        .filter(Boolean)
                        .join(' · ') || t('device.awaitingHeartbeat')}
                    </span>
                    <span className="shrink-0 ml-2 font-mono tabular-nums">
                      {formatRelativeTime(d.last_seen_at, locale)}
                    </span>
                  </div>
                </div>
              </div>
            ))}
          </div>
        )}
      </CardContent>
    </Card>
  );
}
