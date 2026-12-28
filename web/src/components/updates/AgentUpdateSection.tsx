import { ArrowUpCircle, Check, CheckCircle2, Copy, Laptop, Webhook } from 'lucide-react';
import { DeviceFormIcon } from '@/components/devices/DeviceBadges';
import { OsPlatformIcon } from '@/components/icons/PlatformIcon';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { useI18n } from '@/contexts/I18nContext';
import {
  formatVersionLabel,
  isOutdatedVersion,
  isUpdateInProgress,
  resolveAgentsSummaryBadge,
  resolveDeviceUpdateBadge,
} from '@/lib/updateStatus';
import type { DeviceSummary } from '@/types/api';
import { DeployModeBadge, UpdateStatusBadge } from './UpdateBadges';

const AGENT_DOCKER_CMD_UNIX =
  'C=tokenpulse-agent; DIR="$(docker inspect "$C" --format \'{{index .Config.Labels "com.docker.compose.project.working_dir"}}\')"; FILES="$(docker inspect "$C" --format \'{{index .Config.Labels "com.docker.compose.project.config_files"}}\')"; SVC="$(docker inspect "$C" --format \'{{index .Config.Labels "com.docker.compose.service"}}\')"; cd "$DIR" && COMPOSE_PATH_SEPARATOR=, COMPOSE_FILE="$FILES" docker compose pull "$SVC" && COMPOSE_PATH_SEPARATOR=, COMPOSE_FILE="$FILES" docker compose up -d "$SVC"';
const AGENT_DOCKER_CMD_WIN =
  '$c = \'tokenpulse-agent\'; $dir = docker inspect $c --format \'{{index .Config.Labels "com.docker.compose.project.working_dir"}}\'; $files = docker inspect $c --format \'{{index .Config.Labels "com.docker.compose.project.config_files"}}\'; $svc = docker inspect $c --format \'{{index .Config.Labels "com.docker.compose.service"}}\'; if ($dir -and $svc) { Push-Location $dir; $env:COMPOSE_PATH_SEPARATOR = \',\'; if ($files) { $env:COMPOSE_FILE = $files }; docker compose pull $svc; docker compose up -d $svc; Pop-Location }';

export interface AgentUpdateSectionProps {
  devices: DeviceSummary[];
  isAdmin: boolean;
  currentUserId?: string;
  latestVersion: string;
  outdatedDevicesCount?: number;
  updatingDeviceIds: Record<string, boolean>;
  updatingAllAgents: boolean;
  copiedKey: string | null;
  onUpdateDevice: (deviceId: string) => void;
  onUpdateAllAgents: () => void;
  onCopyCommand: (key: string, cmd: string) => void;
}

export function AgentUpdateSection({
  devices,
  isAdmin,
  currentUserId,
  latestVersion,
  outdatedDevicesCount,
  updatingDeviceIds,
  updatingAllAgents,
  copiedKey,
  onUpdateDevice,
  onUpdateAllAgents,
  onCopyCommand,
}: AgentUpdateSectionProps) {
  const { t } = useI18n();
  const agentsSummaryBadge = resolveAgentsSummaryBadge(
    devices,
    latestVersion,
    outdatedDevicesCount
  );

  const updatableOnlineBinaryDevices = devices.filter(
    (d) =>
      (d.deploy_mode === 'binary' || d.deploy_mode === 'docker') &&
      Boolean(d.can_self_update) &&
      d.online &&
      !isUpdateInProgress(d.update_status) &&
      isOutdatedVersion(d.agent_version, latestVersion)
  );

  return (
    <section className="min-w-0 rounded-lg border border-border bg-card p-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <span className="flex h-7 w-7 shrink-0 items-center justify-center rounded-lg bg-sky-500/12 text-sky-600 dark:text-sky-400">
            <Laptop className="h-4 w-4" aria-hidden="true" />
          </span>
          <h3 className="text-sm font-semibold">{t('updates.agentsSection')}</h3>
          {agentsSummaryBadge?.kind === 'outdated' && (
            <Badge variant="warning" className="gap-1">
              <ArrowUpCircle className="h-3 w-3" aria-hidden="true" />
              <span>{t('updates.outdatedCount', { count: agentsSummaryBadge.count })}</span>
            </Badge>
          )}
          {agentsSummaryBadge?.kind === 'all_up_to_date' && (
            <Badge variant="success" className="gap-1">
              <CheckCircle2 className="h-3 w-3" aria-hidden="true" />
              <span>{t('updates.allUpToDate')}</span>
            </Badge>
          )}
        </div>

        {isAdmin && updatableOnlineBinaryDevices.length > 0 && (
          <Button
            size="sm"
            variant="outline"
            onClick={onUpdateAllAgents}
            disabled={updatingAllAgents}
          >
            <ArrowUpCircle className="h-3.5 w-3.5" />
            {updatingAllAgents
              ? t('updates.updatingAllAgents')
              : t('updates.updateAllAgents')}
          </Button>
        )}
      </div>

      {devices.length === 0 ? (
        <p className="mt-3 text-xs text-muted-foreground">{t('updates.noDevices')}</p>
      ) : (
        <div className="mt-3 space-y-2.5">
          {devices.map((d) => {
            const canManage =
              isAdmin || (Boolean(currentUserId) && d.owner === currentUserId);
            const outdated = isOutdatedVersion(d.agent_version, latestVersion);
            const deviceBadge = resolveDeviceUpdateBadge(d, latestVersion);
            const isBinary = d.deploy_mode === 'binary';
            const isDocker = d.deploy_mode === 'docker';
            const canSelf = Boolean(d.can_self_update);
            const inProgress = isUpdateInProgress(d.update_status);
            const canPush =
              canManage &&
              !d.disabled &&
              (isBinary || isDocker) &&
              canSelf &&
              d.online &&
              !inProgress &&
              outdated;
            const isPushing = Boolean(updatingDeviceIds[d.device_id]);
            const binaryDisabledReason = d.disabled
              ? outdated
                ? t('updates.deviceDisabledHint')
                : undefined
              : isBinary && outdated && !inProgress
                ? !d.online
                  ? t('updates.binaryOfflineHint')
                  : !canSelf
                    ? t('updates.binaryUnwritableHint')
                    : undefined
                : undefined;

            return (
              <div
                key={d.device_id}
                className={`min-w-0 rounded-md border border-border bg-background/50 p-3 ${d.disabled ? 'opacity-70' : ''}`}
              >
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex min-w-0 flex-wrap items-center gap-2">
                    <span className="relative flex h-8 w-8 shrink-0 items-center justify-center rounded-lg bg-surface-3">
                      <DeviceFormIcon
                        os={d.os}
                        osDistro={d.os_distro}
                        deployMode={d.deploy_mode}
                      />
                    </span>
                    <span
                      className={`h-2 w-2 shrink-0 rounded-full ${
                        d.online
                          ? 'bg-emerald-500'
                          : 'bg-zinc-400 dark:bg-zinc-600'
                      }`}
                      title={d.online ? t('device.online') : t('device.offline')}
                    />
                    <span className="truncate text-xs font-semibold">
                      {d.device_name || d.device_id}
                    </span>
                    <span className="font-mono text-[11px] text-muted-foreground">
                      {formatVersionLabel(d.agent_version)}
                    </span>
                    {d.disabled && (
                      <Badge variant="destructive">{t('device.disabledBadge')}</Badge>
                    )}
                    <DeployModeBadge mode={d.deploy_mode} />
                    {isDocker && canSelf && (
                      <Badge variant="outline" className="gap-1">
                        <Webhook className="h-3 w-3 text-muted-foreground" aria-hidden="true" />
                        <span>{t('updates.webhookEnabled')}</span>
                      </Badge>
                    )}
                    <UpdateStatusBadge
                      badge={deviceBadge}
                      error={d.update_error}
                    />
                  </div>

                  <div className="flex shrink-0 items-center gap-2">
                    {d.disabled ? null : canManage && isDocker && !canSelf ? (
                      <Button size="sm" variant="outline" disabled>
                        {t('updates.selfUpdateDisabled')}
                      </Button>
                    ) : (
                      canManage &&
                      (isBinary || isDocker) &&
                      outdated && (
                        <span title={binaryDisabledReason}>
                          <Button
                            size="sm"
                            variant="outline"
                            disabled={!canPush || isPushing}
                            onClick={() => onUpdateDevice(d.device_id)}
                          >
                            <ArrowUpCircle className="h-3.5 w-3.5" />
                            {isPushing ? t('updates.pushing') : t('updates.pushUpdate')}
                          </Button>
                        </span>
                      )
                    )}
                  </div>
                </div>

                {deviceBadge?.kind === 'failed' && d.update_error && (
                  <p className="mt-2 break-all text-[11px] text-destructive">
                    {d.update_error}
                  </p>
                )}

                {binaryDisabledReason && (
                  <p className="mt-2 text-[11px] text-muted-foreground">
                    {binaryDisabledReason}
                  </p>
                )}

                {canManage && !d.disabled && isDocker && !canSelf && outdated && (
                  <div className="mt-2.5 min-w-0 space-y-2">
                    <p className="text-[11px] text-muted-foreground">
                      {t('updates.dockerNoSelfUpdate')}
                    </p>
                    {[
                      {
                        suffix: 'unix',
                        label: t('addDevice.linuxMac'),
                        cmd: AGENT_DOCKER_CMD_UNIX,
                      },
                      {
                        suffix: 'win',
                        label: t('addDevice.windows'),
                        cmd: AGENT_DOCKER_CMD_WIN,
                      },
                    ].map((item) => {
                      const key = `agent-${d.device_id}-${item.suffix}`;
                      return (
                        <div key={item.suffix} className="min-w-0 space-y-1">
                          <div className="flex items-center justify-between gap-2">
                            <p className="flex items-center gap-1.5 text-[11px] font-medium text-muted-foreground">
                              {item.suffix === 'unix' ? (
                                <>
                                  <OsPlatformIcon os="linux" className="h-3.5 w-3.5" />
                                  <OsPlatformIcon os="darwin" className="h-3.5 w-3.5" />
                                </>
                              ) : (
                                <OsPlatformIcon os="windows" className="h-3.5 w-3.5" />
                              )}
                              <span>{item.label}</span>
                            </p>
                            <Button
                              variant="outline"
                              size="sm"
                              onClick={() => onCopyCommand(key, item.cmd)}
                              className="h-6 shrink-0 whitespace-nowrap px-2 text-[10px]"
                            >
                              {copiedKey === key ? (
                                <>
                                  <Check className="h-3 w-3 text-emerald-700 dark:text-emerald-400" />
                                  {t('common.copied')}
                                </>
                              ) : (
                                <>
                                  <Copy className="h-3 w-3" />
                                  {t('common.copy')}
                                </>
                              )}
                            </Button>
                          </div>
                          <pre className="w-full max-w-full overflow-x-auto rounded border border-border bg-muted/60 p-2 font-mono text-[11px] text-foreground">
                            {item.cmd}
                          </pre>
                        </div>
                      );
                    })}
                  </div>
                )}
              </div>
            );
          })}
        </div>
      )}
    </section>
  );
}
