import { AlertTriangle, ArrowUpCircle, Check, CheckCircle2, Clock, Copy, Webhook } from 'lucide-react';
import { Badge } from '@/components/ui/badge';
import { BrandLogo } from '@/components/ui/brand-logo';
import { Button } from '@/components/ui/button';
import { useI18n } from '@/contexts/I18nContext';
import {
  formatVersionLabel,
  resolveHubTaskBadge,
  resolveHubVersionBadge,
} from '@/lib/updateStatus';
import { formatRelativeTime } from '@/lib/utils';
import type { UpdatesResponse } from '@/types/api';
import { DeployModeBadge, UpdateStatusBadge } from './UpdateBadges';

const HUB_DOCKER_CMD =
  'C=tokenpulse-hub; DIR="$(docker inspect "$C" --format \'{{index .Config.Labels "com.docker.compose.project.working_dir"}}\')"; FILES="$(docker inspect "$C" --format \'{{index .Config.Labels "com.docker.compose.project.config_files"}}\')"; SVC="$(docker inspect "$C" --format \'{{index .Config.Labels "com.docker.compose.service"}}\')"; cd "$DIR" && COMPOSE_PATH_SEPARATOR=, COMPOSE_FILE="$FILES" docker compose pull "$SVC" && COMPOSE_PATH_SEPARATOR=, COMPOSE_FILE="$FILES" docker compose up -d "$SVC"';

export interface HubUpdateSectionProps {
  hub?: UpdatesResponse['hub'];
  checkedAt?: string;
  latestVersion: string;
  canSelfUpdateHub: boolean;
  confirmHubOpen: boolean;
  hubUpdating: boolean;
  reconnecting: boolean;
  copiedKey: string | null;
  onOpenConfirm: () => void;
  onCloseConfirm: () => void;
  onConfirmUpdate: () => void;
  onCopyCommand: (key: string, cmd: string) => void;
}

export function HubUpdateSection({
  hub,
  checkedAt,
  latestVersion,
  canSelfUpdateHub,
  confirmHubOpen,
  hubUpdating,
  reconnecting,
  copiedKey,
  onOpenConfirm,
  onCloseConfirm,
  onConfirmUpdate,
  onCopyCommand,
}: HubUpdateSectionProps) {
  const { locale, t } = useI18n();
  const hubTaskBadge = resolveHubTaskBadge(hub?.update_status);
  const hubVersionBadge = resolveHubVersionBadge(hub, latestVersion);

  return (
    <section className="min-w-0 rounded-lg border border-border bg-card p-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <span className="flex h-7 w-7 shrink-0 items-center justify-center rounded-lg bg-brand-muted">
            <BrandLogo className="h-4.5 w-4.5" />
          </span>
          <h3 className="text-sm font-semibold">{t('updates.hubSection')}</h3>
          {hub && <DeployModeBadge mode={hub.deploy_mode} />}
          {hub?.deploy_mode === 'docker' && hub?.webhook_enabled && (
            <Badge variant="outline" className="gap-1">
              <Webhook className="h-3 w-3 text-muted-foreground" aria-hidden="true" />
              <span>{t('updates.webhookEnabled')}</span>
            </Badge>
          )}
          {hubTaskBadge && (
            <UpdateStatusBadge badge={hubTaskBadge} error={hub?.update_error} />
          )}
        </div>

        <div className="flex items-center gap-2">
          {hubVersionBadge === 'update_available' && (
            <Badge variant="warning" className="gap-1">
              <ArrowUpCircle className="h-3 w-3" aria-hidden="true" />
              <span>{t('updates.updateAvailable')}</span>
            </Badge>
          )}
          {hubVersionBadge === 'up_to_date' && (
            <Badge variant="success" className="gap-1">
              <CheckCircle2 className="h-3 w-3" aria-hidden="true" />
              <span>{t('updates.upToDate')}</span>
            </Badge>
          )}

          {canSelfUpdateHub && !confirmHubOpen && !reconnecting && (
            <Button
              size="sm"
              onClick={onOpenConfirm}
              disabled={hubUpdating}
            >
              <ArrowUpCircle className="h-3.5 w-3.5" />
              {t('updates.updateHub')}
            </Button>
          )}
        </div>
      </div>

      <div className="mt-3 grid grid-cols-2 gap-3 text-xs sm:grid-cols-3">
        <div>
          <span className="text-muted-foreground block">{t('updates.currentVersion')}</span>
          <span className="font-mono font-medium">
            {formatVersionLabel(hub?.current_version)}
          </span>
        </div>
        <div>
          <span className="text-muted-foreground block">{t('updates.latestVersion')}</span>
          <span className="font-mono font-medium">
            {formatVersionLabel(latestVersion)}
          </span>
        </div>
        {checkedAt && (
          <div className="col-span-2 sm:col-span-1 sm:text-right">
            <span className="inline-flex items-center gap-1 text-muted-foreground">
              <Clock className="h-3 w-3 shrink-0" aria-hidden="true" />
              <span>
                {t('updates.lastChecked', {
                  time: formatRelativeTime(checkedAt, locale),
                })}
              </span>
            </span>
          </div>
        )}
      </div>

      {hub?.update_error && (
        <div className="mt-3 flex items-start gap-2 rounded-md border border-destructive/30 bg-destructive/10 px-3 py-2 text-xs text-destructive">
          <AlertTriangle className="h-3.5 w-3.5 shrink-0 mt-0.5" />
          <span className="break-all">{hub.update_error}</span>
        </div>
      )}

      {confirmHubOpen && (
        <div className="mt-3 rounded-lg border border-amber-500/30 bg-amber-500/10 p-3">
          <p className="text-xs font-semibold text-foreground">
            {t('updates.confirmHubTitle', {
              version: formatVersionLabel(latestVersion),
            })}
          </p>
          <p className="mt-1 text-xs text-muted-foreground">
            {t('updates.confirmHubDesc')}
          </p>
          <div className="mt-2.5 flex items-center gap-2">
            <Button
              size="sm"
              onClick={onConfirmUpdate}
              disabled={hubUpdating}
            >
              {hubUpdating ? t('updates.updatingHub') : t('updates.confirmAction')}
            </Button>
            <Button
              variant="outline"
              size="sm"
              onClick={onCloseConfirm}
              disabled={hubUpdating}
            >
              {t('common.cancel')}
            </Button>
          </div>
        </div>
      )}

      {hub?.deploy_mode === 'docker' && !hub?.webhook_enabled && (
        <div className="mt-3 min-w-0 space-y-1.5">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <p className="text-xs text-muted-foreground">{t('updates.hubDockerHint')}</p>
            <Button
              variant="outline"
              size="sm"
              onClick={() => onCopyCommand('hub-docker', HUB_DOCKER_CMD)}
              className="h-6 shrink-0 whitespace-nowrap px-2 text-[11px]"
            >
              {copiedKey === 'hub-docker' ? (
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
          <pre className="w-full max-w-full overflow-x-auto rounded-md border border-border bg-muted/60 p-2.5 font-mono text-[11px] text-foreground">
            {HUB_DOCKER_CMD}
          </pre>
        </div>
      )}
    </section>
  );
}
