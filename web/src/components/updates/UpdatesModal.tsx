import * as React from 'react';
import { AlertCircle, AlertTriangle, CheckCircle2, Info, Loader2, RefreshCw } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { ManagementPageShell } from '@/components/ui/management-page-shell';
import { useAuth } from '@/contexts/AuthContext';
import { useI18n } from '@/contexts/I18nContext';
import {
  ApiError,
  checkUpdates,
  fetchPublicConfig,
  fetchUpdates,
  triggerAllAgentsUpdate,
  triggerDeviceUpdate,
  triggerHubUpdate,
} from '@/lib/api';
import { copyTextToClipboard } from '@/lib/clipboard';
import { formatVersionLabel, isUpdateInProgress } from '@/lib/updateStatus';
import type { DeviceSummary, UpdatesResponse } from '@/types/api';
import { AgentUpdateSection } from './AgentUpdateSection';
import { ChangelogSection } from './ChangelogSection';
import { HubUpdateSection } from './HubUpdateSection';

export interface UpdatesPageProps {
  devices: DeviceSummary[];
  isAdmin: boolean;
  currentUserId?: string;
  updatesInfo: UpdatesResponse | null;
  onUpdatesChange: (next: UpdatesResponse) => void;
  onRefreshAnalytics?: () => void;
}

export function UpdatesPage({
  devices,
  isAdmin,
  currentUserId,
  updatesInfo,
  onUpdatesChange,
  onRefreshAnalytics,
}: UpdatesPageProps) {
  const { isAuthenticated } = useAuth();
  const { t } = useI18n();
  // Keep the latest callbacks/translator in refs so effects (mount load, 3s polling,
  // Hub reconnect polling) do not restart when a parent re-renders or the language changes.
  const tRef = React.useRef(t);
  const onUpdatesChangeRef = React.useRef(onUpdatesChange);
  const onRefreshAnalyticsRef = React.useRef(onRefreshAnalytics);
  React.useEffect(() => {
    tRef.current = t;
    onUpdatesChangeRef.current = onUpdatesChange;
    onRefreshAnalyticsRef.current = onRefreshAnalytics;
  });
  const [loading, setLoading] = React.useState(false);
  const [checking, setChecking] = React.useState(false);
  const [error, setError] = React.useState<string | null>(null);
  const [actionMsg, setActionMsg] = React.useState<string | null>(null);

  const [confirmHubOpen, setConfirmHubOpen] = React.useState(false);
  const [hubUpdating, setHubUpdating] = React.useState(false);
  const [reconnecting, setReconnecting] = React.useState(false);

  const [updatingDeviceIds, setUpdatingDeviceIds] = React.useState<Record<string, boolean>>({});
  const [updatingAllAgents, setUpdatingAllAgents] = React.useState(false);
  const [copiedKey, setCopiedKey] = React.useState<string | null>(null);
  const [showOlderReleases, setShowOlderReleases] = React.useState(false);

  const pollTimerRef = React.useRef<number | null>(null);
  const pollSessionRef = React.useRef(0);

  const stopPolling = React.useCallback(() => {
    pollSessionRef.current += 1;
    if (pollTimerRef.current !== null) {
      window.clearTimeout(pollTimerRef.current);
      pollTimerRef.current = null;
    }
  }, []);

  React.useEffect(() => {
    return () => stopPolling();
  }, [stopPolling]);

  const loadUpdates = React.useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const res = await fetchUpdates();
      onUpdatesChangeRef.current(res);
    } catch (err) {
      setError(err instanceof Error ? err.message : tRef.current('updates.loadFailed'));
    } finally {
      setLoading(false);
    }
  }, []);

  React.useEffect(() => {
    setConfirmHubOpen(false);
    setActionMsg(null);
    setShowOlderReleases(false);
    void loadUpdates();
    return () => {
      stopPolling();
      setReconnecting(false);
    };
  }, [loadUpdates, stopPolling]);

  const hasActiveUpdate =
    isUpdateInProgress(updatesInfo?.hub.update_status) ||
    devices.some((d) => isUpdateInProgress(d.update_status));

  React.useEffect(() => {
    if (!hasActiveUpdate || reconnecting) return;
    let cancelled = false;
    let activeController: AbortController | null = null;
    const timer = window.setInterval(() => {
      if (cancelled || document.hidden) return;
      activeController?.abort();
      const controller = new AbortController();
      activeController = controller;
      void fetchUpdates(controller.signal)
        .then((res) => {
          if (!cancelled && !controller.signal.aborted) onUpdatesChangeRef.current(res);
        })
        .catch(() => {
          // ignore transient polling errors during live progress refresh
        });
      onRefreshAnalyticsRef.current?.();
    }, 3000);
    return () => {
      cancelled = true;
      window.clearInterval(timer);
      activeController?.abort();
    };
  }, [hasActiveUpdate, reconnecting]);

  async function handleCheckNow() {
    setChecking(true);
    setError(null);
    setActionMsg(null);
    try {
      const res = await checkUpdates();
      onUpdatesChangeRef.current(res);
      if (!res.check_error) {
        if (res.hub.update_available && res.hub.latest_version) {
          setActionMsg(
            tRef.current('updates.checkResultAvailable', {
              version: formatVersionLabel(res.hub.latest_version),
            })
          );
        } else {
          setActionMsg(
            tRef.current('updates.checkResultUpToDate', {
              version: formatVersionLabel(res.hub.current_version),
            })
          );
        }
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : tRef.current('updates.checkFailed'));
    } finally {
      setChecking(false);
    }
  }

  function startReconnectPolling(previousVersion?: string, initialSawDisconnect = false) {
    stopPolling();
    const sessionId = pollSessionRef.current;
    setReconnecting(true);
    let attempts = 0;
    let sawDisconnect = initialSawDisconnect;
    const maxAttempts = 120;

    const scheduleNext = () => {
      pollTimerRef.current = window.setTimeout(async () => {
        if (pollSessionRef.current !== sessionId) return;
        attempts += 1;
        try {
          const cfg = await fetchPublicConfig();
          if (pollSessionRef.current !== sessionId) return;
          const versionChanged = Boolean(
            cfg.hub_version && previousVersion && cfg.hub_version !== previousVersion
          );
          if (sawDisconnect || versionChanged) {
            stopPolling();
            setReconnecting(false);
            setActionMsg(tRef.current('updates.reconnected'));
            await loadUpdates();
            onRefreshAnalyticsRef.current?.();
            window.setTimeout(() => {
              window.location.reload();
            }, 1500);
            return;
          }
          try {
            const upd = await fetchUpdates();
            if (pollSessionRef.current !== sessionId) return;
            onUpdatesChangeRef.current(upd);
            if (upd.hub.update_status === 'failed') {
              stopPolling();
              setReconnecting(false);
              setError(upd.hub.update_error || tRef.current('updates.hubTriggerFailed'));
              return;
            }
          } catch {
            sawDisconnect = true;
          }
        } catch {
          // Expected while hub is restarting
          sawDisconnect = true;
        }
        if (pollSessionRef.current !== sessionId) return;
        if (attempts >= maxAttempts) {
          stopPolling();
          setReconnecting(false);
          setError(tRef.current('updates.reconnectTimeout'));
          return;
        }
        scheduleNext();
      }, 3000);
    };

    scheduleNext();
  }

  async function handleConfirmHubUpdate() {
    if (!updatesInfo) return;
    setHubUpdating(true);
    setError(null);
    setActionMsg(null);
    const prevVersion = updatesInfo.hub.current_version;
    try {
      await triggerHubUpdate(updatesInfo.hub.latest_version);
      setConfirmHubOpen(false);
      startReconnectPolling(prevVersion);
    } catch (err) {
      const isRestartDisconnect =
        !(err instanceof ApiError) ||
        err.status === 502 ||
        err.status === 503 ||
        err.status === 504;
      if (isRestartDisconnect) {
        setConfirmHubOpen(false);
        startReconnectPolling(prevVersion, true);
      } else {
        setError(err instanceof Error ? err.message : tRef.current('updates.hubTriggerFailed'));
      }
    } finally {
      setHubUpdating(false);
    }
  }

  async function handleDeviceUpdate(deviceId: string) {
    const targetVersion = updatesInfo?.hub.latest_version;
    setUpdatingDeviceIds((prev) => ({ ...prev, [deviceId]: true }));
    setError(null);
    setActionMsg(null);
    try {
      await triggerDeviceUpdate(deviceId, targetVersion);
      onRefreshAnalyticsRef.current?.();
      void loadUpdates();
    } catch (err) {
      setError(err instanceof Error ? err.message : tRef.current('updates.agentTriggerFailed'));
    } finally {
      setUpdatingDeviceIds((prev) => ({ ...prev, [deviceId]: false }));
    }
  }

  async function handleUpdateAllAgents() {
    const targetVersion = updatesInfo?.hub.latest_version;
    setUpdatingAllAgents(true);
    setError(null);
    setActionMsg(null);
    try {
      const res = await triggerAllAgentsUpdate(targetVersion);
      setActionMsg(
        tRef.current('updates.agentsBatchResult', {
          triggered: res.triggered,
          skipped: res.skipped,
        })
      );
      onRefreshAnalyticsRef.current?.();
      void loadUpdates();
    } catch (err) {
      setError(err instanceof Error ? err.message : tRef.current('updates.agentTriggerFailed'));
    } finally {
      setUpdatingAllAgents(false);
    }
  }

  async function copyCommand(key: string, cmd: string) {
    if (await copyTextToClipboard(cmd)) {
      setCopiedKey(key);
      window.setTimeout(() => setCopiedKey((prev) => (prev === key ? null : prev)), 1800);
    }
  }

  const hub = updatesInfo?.hub;
  const latestVersion = hub?.latest_version || updatesInfo?.latest_release?.version || '';
  const releases =
    updatesInfo?.changelog && updatesInfo.changelog.length > 0
      ? updatesInfo.changelog
      : updatesInfo?.latest_release
        ? [updatesInfo.latest_release]
        : [];

  const canSelfUpdateHub =
    isAdmin && Boolean(hub?.update_available) && Boolean(hub?.can_self_update || hub?.webhook_enabled);

  return (
    <ManagementPageShell
      title={t('updates.title')}
      description={t('updates.desc')}
      actions={
        isAdmin ? (
          <Button
            variant="outline"
            size="sm"
            onClick={handleCheckNow}
            disabled={checking || loading || reconnecting}
          >
            <RefreshCw className={`h-3.5 w-3.5 ${checking ? 'animate-spin' : ''}`} />
            {checking ? t('updates.checking') : t('updates.checkNow')}
          </Button>
        ) : undefined
      }
    >
      <div className="min-w-0 space-y-5">
        {error && (
          <div className="flex items-start gap-2 rounded-lg border border-destructive/30 bg-destructive/10 px-3 py-2 text-xs text-destructive">
            <AlertCircle className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
            <span>{error}</span>
          </div>
        )}

        {updatesInfo?.check_error && (
          <div className="flex items-start gap-2 rounded-lg border border-amber-500/30 bg-amber-500/10 px-3 py-2 text-xs text-amber-700 dark:text-amber-400">
            <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
            <span>{updatesInfo.check_error}</span>
          </div>
        )}

        {actionMsg && (
          <div className="flex items-start gap-2 rounded-lg border border-emerald-500/30 bg-emerald-500/10 px-3 py-2 text-xs text-emerald-700 dark:text-emerald-400">
            <CheckCircle2 className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
            <span>{actionMsg}</span>
          </div>
        )}

        {reconnecting && (
          <div className="flex items-center gap-2 rounded-lg border border-primary/30 bg-primary/10 px-3 py-2.5 text-xs text-primary">
            <Loader2 className="h-3.5 w-3.5 animate-spin shrink-0" />
            <span>{t('updates.reconnecting')}</span>
          </div>
        )}

        {updatesInfo && isAuthenticated && !updatesInfo.check_enabled && (
          <div className="flex items-start gap-2 rounded-lg border border-border bg-muted/40 px-3 py-2 text-xs text-muted-foreground">
            <Info className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
            <span>{t('updates.checkDisabled')}</span>
          </div>
        )}

        {loading && !updatesInfo ? (
          <div className="py-10 text-center text-xs text-muted-foreground">
            {t('updates.loading')}
          </div>
        ) : (
          <>
            <HubUpdateSection
              hub={hub}
              checkedAt={updatesInfo?.checked_at}
              latestVersion={latestVersion}
              canSelfUpdateHub={canSelfUpdateHub}
              confirmHubOpen={confirmHubOpen}
              hubUpdating={hubUpdating}
              reconnecting={reconnecting}
              copiedKey={copiedKey}
              onOpenConfirm={() => setConfirmHubOpen(true)}
              onCloseConfirm={() => setConfirmHubOpen(false)}
              onConfirmUpdate={handleConfirmHubUpdate}
              onCopyCommand={copyCommand}
            />

            <AgentUpdateSection
              devices={devices}
              isAdmin={isAdmin}
              currentUserId={currentUserId}
              latestVersion={latestVersion}
              outdatedDevicesCount={updatesInfo?.outdated_devices}
              updatingDeviceIds={updatingDeviceIds}
              updatingAllAgents={updatingAllAgents}
              copiedKey={copiedKey}
              onUpdateDevice={handleDeviceUpdate}
              onUpdateAllAgents={handleUpdateAllAgents}
              onCopyCommand={copyCommand}
            />

            <ChangelogSection
              releases={releases}
              showOlderReleases={showOlderReleases}
              onToggleOlderReleases={() => setShowOlderReleases((prev) => !prev)}
            />
          </>
        )}
      </div>
    </ManagementPageShell>
  );
}
