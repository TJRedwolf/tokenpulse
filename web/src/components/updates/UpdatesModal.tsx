import * as React from 'react';
import {
  AlertTriangle,
  ArrowUpCircle,
  Check,
  ChevronDown,
  ChevronRight,
  Container,
  Copy,
  ExternalLink,
  Laptop,
  Loader2,
  RefreshCw,
  Server,
  Terminal,
} from 'lucide-react';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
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
import { formatRelativeTime } from '@/lib/utils';
import type { DeviceSummary, UpdatesResponse } from '@/types/api';

interface UpdatesModalProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  devices: DeviceSummary[];
  isAdmin: boolean;
  currentUserId?: string;
  updatesInfo: UpdatesResponse | null;
  onUpdatesChange: (next: UpdatesResponse) => void;
  onRefreshAnalytics?: () => void;
}

const HUB_DOCKER_CMD =
  'C=tokenpulse-hub; DIR="$(docker inspect "$C" --format \'{{index .Config.Labels "com.docker.compose.project.working_dir"}}\')"; FILES="$(docker inspect "$C" --format \'{{index .Config.Labels "com.docker.compose.project.config_files"}}\')"; SVC="$(docker inspect "$C" --format \'{{index .Config.Labels "com.docker.compose.service"}}\')"; cd "$DIR" && COMPOSE_PATH_SEPARATOR=, COMPOSE_FILE="$FILES" docker compose pull "$SVC" && COMPOSE_PATH_SEPARATOR=, COMPOSE_FILE="$FILES" docker compose up -d "$SVC"';
const AGENT_DOCKER_CMD_UNIX =
  'C=tokenpulse-agent; DIR="$(docker inspect "$C" --format \'{{index .Config.Labels "com.docker.compose.project.working_dir"}}\')"; FILES="$(docker inspect "$C" --format \'{{index .Config.Labels "com.docker.compose.project.config_files"}}\')"; SVC="$(docker inspect "$C" --format \'{{index .Config.Labels "com.docker.compose.service"}}\')"; cd "$DIR" && COMPOSE_PATH_SEPARATOR=, COMPOSE_FILE="$FILES" docker compose pull "$SVC" && COMPOSE_PATH_SEPARATOR=, COMPOSE_FILE="$FILES" docker compose up -d "$SVC"';
const AGENT_DOCKER_CMD_WIN =
  '$c = \'tokenpulse-agent\'; $dir = docker inspect $c --format \'{{index .Config.Labels "com.docker.compose.project.working_dir"}}\'; $files = docker inspect $c --format \'{{index .Config.Labels "com.docker.compose.project.config_files"}}\'; $svc = docker inspect $c --format \'{{index .Config.Labels "com.docker.compose.service"}}\'; if ($dir -and $svc) { Push-Location $dir; $env:COMPOSE_PATH_SEPARATOR = \',\'; if ($files) { $env:COMPOSE_FILE = $files }; docker compose pull $svc; docker compose up -d $svc; Pop-Location }';

const ACTIVE_UPDATE_STATUSES = new Set(['pending', 'downloading', 'applying', 'restarting']);

function isUpdateInProgress(status?: string): boolean {
  return Boolean(status && ACTIVE_UPDATE_STATUSES.has(status));
}

function isSafeHttpUrl(url: string): boolean {
  return url.startsWith('https://') || url.startsWith('http://');
}

interface ParsedSemver {
  major: number;
  minor: number;
  patch: number;
  prerelease: string[];
}

function normalizeVersion(v?: string): string {
  if (!v) return '';
  return v.trim().replace(/^[vV]/, '');
}

function parseSemver(raw?: string): ParsedSemver | null {
  const v = normalizeVersion(raw);
  if (!v || v.toLowerCase() === 'dev') return null;
  const plusIdx = v.indexOf('+');
  const withoutBuild = plusIdx >= 0 ? v.slice(0, plusIdx) : v;
  const dashIdx = withoutBuild.indexOf('-');
  const core = dashIdx >= 0 ? withoutBuild.slice(0, dashIdx) : withoutBuild;
  const pre = dashIdx >= 0 ? withoutBuild.slice(dashIdx + 1) : '';
  const parts = core.split('.');
  if (parts.length !== 3) return null;
  const nums = parts.map((p) => (/^\d+$/.test(p) ? Number(p) : NaN));
  if (nums.some((n) => !Number.isFinite(n))) return null;
  return {
    major: nums[0],
    minor: nums[1],
    patch: nums[2],
    prerelease: pre ? pre.split('.') : [],
  };
}

function compareVersions(a?: string, b?: string): number {
  const pa = parseSemver(a);
  const pb = parseSemver(b);
  if (!pa && !pb) return 0;
  if (!pa) return -1;
  if (!pb) return 1;

  if (pa.major !== pb.major) return pa.major > pb.major ? 1 : -1;
  if (pa.minor !== pb.minor) return pa.minor > pb.minor ? 1 : -1;
  if (pa.patch !== pb.patch) return pa.patch > pb.patch ? 1 : -1;

  if (pa.prerelease.length === 0 && pb.prerelease.length === 0) return 0;
  if (pa.prerelease.length === 0) return 1;
  if (pb.prerelease.length === 0) return -1;

  const len = Math.max(pa.prerelease.length, pb.prerelease.length);
  for (let i = 0; i < len; i++) {
    const ia = pa.prerelease[i];
    const ib = pb.prerelease[i];
    if (ia === undefined) return -1;
    if (ib === undefined) return 1;
    const na = /^\d+$/.test(ia) ? Number(ia) : null;
    const nb = /^\d+$/.test(ib) ? Number(ib) : null;
    if (na !== null && nb !== null) {
      if (na !== nb) return na > nb ? 1 : -1;
    } else if (na !== null) {
      return -1;
    } else if (nb !== null) {
      return 1;
    } else if (ia !== ib) {
      return ia > ib ? 1 : -1;
    }
  }
  return 0;
}

function isOutdatedVersion(current?: string, latest?: string): boolean {
  if (!latest) return false;
  if (current && current.trim().toLowerCase() === 'dev') return false;
  return compareVersions(latest, current) > 0;
}

function formatVersionLabel(v?: string): string {
  if (!v) return '—';
  const trimmed = v.trim();
  if (!trimmed) return '—';
  if (trimmed.toLowerCase() === 'dev') return 'dev';
  return trimmed.startsWith('v') || trimmed.startsWith('V') ? trimmed : `v${trimmed}`;
}

/**
 * Pure-React safe Markdown renderer (never uses dangerouslySetInnerHTML).
 * Supports headings (##/###), horizontal rules (---, ***, ___), bullet/ordered lists (-, *, 1.),
 * blockquotes (>), fenced code blocks, inline code (`...`), bold (**...**), and http/https links ([label](url)).
 */
function renderInlineMarkdown(text: string, keyPrefix: string): React.ReactNode[] {
  const nodes: React.ReactNode[] = [];
  let remaining = text;
  let idx = 0;

  // Match inline code `...`, bold **...**, or markdown link [text](url)
  const tokenRegex = /(`[^`]+`|\*\*[^*]+\*\*|\[[^\]]+\]\([^)]+\))/;

  while (remaining.length > 0) {
    const match = tokenRegex.exec(remaining);
    if (!match || match.index === undefined) {
      nodes.push(remaining);
      break;
    }

    if (match.index > 0) {
      nodes.push(remaining.slice(0, match.index));
    }

    const token = match[0];
    const key = `${keyPrefix}-${idx++}`;

    if (token.startsWith('`') && token.endsWith('`') && token.length >= 2) {
      nodes.push(
        <code
          key={key}
          className="rounded bg-muted px-1 py-0.5 font-mono text-[11px] text-foreground"
        >
          {token.slice(1, -1)}
        </code>
      );
    } else if (token.startsWith('**') && token.endsWith('**') && token.length >= 4) {
      nodes.push(
        <strong key={key} className="font-semibold text-foreground">
          {token.slice(2, -2)}
        </strong>
      );
    } else if (token.startsWith('[')) {
      const closeBracket = token.indexOf('](');
      const label = token.slice(1, closeBracket);
      const href = token.slice(closeBracket + 2, -1).trim();
      if (isSafeHttpUrl(href)) {
        nodes.push(
          <a
            key={key}
            href={href}
            target="_blank"
            rel="noopener noreferrer"
            className="text-primary underline underline-offset-2 hover:opacity-80"
          >
            {label}
          </a>
        );
      } else {
        nodes.push(token);
      }
    } else {
      nodes.push(token);
    }

    remaining = remaining.slice(match.index + token.length);
  }

  return nodes;
}

function SafeMarkdown({ content }: { content: string }) {
  const lines = content.replace(/\r\n/g, '\n').split('\n');
  const blocks: React.ReactNode[] = [];
  let listType: 'ul' | 'ol' | null = null;
  let listItems: string[] = [];
  let quoteLines: string[] = [];
  let inCodeBlock = false;
  let codeLines: string[] = [];

  const flushList = (key: string) => {
    if (listItems.length === 0 || !listType) return;
    const ListTag = listType;
    blocks.push(
      <ListTag
        key={key}
        className={`my-1.5 space-y-1 pl-5 text-xs text-muted-foreground ${
          listType === 'ol' ? 'list-decimal' : 'list-disc'
        }`}
      >
        {listItems.map((item, i) => (
          <li key={`${key}-li-${i}`}>{renderInlineMarkdown(item, `${key}-li-${i}`)}</li>
        ))}
      </ListTag>
    );
    listItems = [];
    listType = null;
  };

  const flushQuote = (key: string) => {
    if (quoteLines.length === 0) return;
    blocks.push(
      <blockquote
        key={key}
        className="my-1.5 border-l-2 border-border pl-3 text-xs italic text-muted-foreground"
      >
        {quoteLines.map((q, i) => (
          <p key={`${key}-q-${i}`}>{renderInlineMarkdown(q, `${key}-q-${i}`)}</p>
        ))}
      </blockquote>
    );
    quoteLines = [];
  };

  const flushCodeBlock = (key: string) => {
    if (!inCodeBlock) return;
    blocks.push(
      <pre
        key={key}
        className="my-1.5 overflow-x-auto rounded-md border border-border bg-muted/60 p-2.5 font-mono text-[11px] leading-relaxed text-foreground"
      >
        <code>{codeLines.join('\n')}</code>
      </pre>
    );
    inCodeBlock = false;
    codeLines = [];
  };

  lines.forEach((rawLine, i) => {
    const trimmed = rawLine.trim();

    if (trimmed.startsWith('```')) {
      if (inCodeBlock) {
        flushCodeBlock(`code-${i}`);
      } else {
        flushList(`l-before-code-${i}`);
        flushQuote(`q-before-code-${i}`);
        inCodeBlock = true;
        codeLines = [];
      }
      return;
    }

    if (inCodeBlock) {
      codeLines.push(rawLine);
      return;
    }

    if (/^(?:(?:-\s*){3,}|(?:\*\s*){3,}|(?:_\s*){3,})$/.test(trimmed)) {
      flushList(`l-before-hr-${i}`);
      flushQuote(`q-before-hr-${i}`);
      blocks.push(<hr key={`hr-${i}`} className="my-2 border-border" />);
      return;
    }

    if (/^[-*]\s+/.test(trimmed)) {
      flushQuote(`q-before-${i}`);
      if (listType && listType !== 'ul') {
        flushList(`l-switch-${i}`);
      }
      listType = 'ul';
      listItems.push(trimmed.replace(/^[-*]\s+/, ''));
      return;
    }

    if (/^\d+\.\s+/.test(trimmed)) {
      flushQuote(`q-before-${i}`);
      if (listType && listType !== 'ol') {
        flushList(`l-switch-${i}`);
      }
      listType = 'ol';
      listItems.push(trimmed.replace(/^\d+\.\s+/, ''));
      return;
    }

    if (trimmed.startsWith('>')) {
      flushList(`l-before-${i}`);
      quoteLines.push(trimmed.replace(/^>\s?/, ''));
      return;
    }

    flushList(`l-${i}`);
    flushQuote(`q-${i}`);

    if (!trimmed) {
      return;
    }

    if (trimmed.startsWith('### ')) {
      blocks.push(
        <h4 key={`h3-${i}`} className="mt-2.5 mb-1 text-xs font-semibold text-foreground">
          {renderInlineMarkdown(trimmed.slice(4), `h3-${i}`)}
        </h4>
      );
      return;
    }

    if (trimmed.startsWith('## ')) {
      blocks.push(
        <h3 key={`h2-${i}`} className="mt-3 mb-1 text-xs font-semibold text-foreground">
          {renderInlineMarkdown(trimmed.slice(3), `h2-${i}`)}
        </h3>
      );
      return;
    }

    if (trimmed.startsWith('# ')) {
      blocks.push(
        <h3 key={`h1-${i}`} className="mt-3 mb-1 text-sm font-semibold text-foreground">
          {renderInlineMarkdown(trimmed.slice(2), `h1-${i}`)}
        </h3>
      );
      return;
    }

    blocks.push(
      <p key={`p-${i}`} className="my-1 text-xs leading-relaxed text-muted-foreground">
        {renderInlineMarkdown(trimmed, `p-${i}`)}
      </p>
    );
  });

  flushCodeBlock('code-end');
  flushList('l-end');
  flushQuote('q-end');

  return <div>{blocks}</div>;
}

function DeployModeBadge({ mode }: { mode?: string }) {
  const { t } = useI18n();
  if (mode === 'docker') {
    return (
      <Badge variant="secondary">
        <Container className="h-3 w-3" />
        {t('device.deployDocker')}
      </Badge>
    );
  }
  if (mode === 'binary') {
    return (
      <Badge variant="secondary">
        <Terminal className="h-3 w-3" />
        {t('device.deployBinary')}
      </Badge>
    );
  }
  return (
    <Badge variant="outline">
      {t('device.deployUnknown')}
    </Badge>
  );
}

function UpdateStatusBadge({ status, error }: { status?: string; error?: string }) {
  const { t } = useI18n();
  if (!status) return null;

  if (status === 'downloading') {
    return <Badge variant="warning">{t('device.updateStatus.downloading')}</Badge>;
  }
  if (status === 'applying') {
    return <Badge variant="warning">{t('device.updateStatus.applying')}</Badge>;
  }
  if (status === 'restarting') {
    return <Badge variant="warning">{t('device.updateStatus.restarting')}</Badge>;
  }
  if (status === 'pending') {
    return <Badge variant="warning">{t('device.updateStatus.pending')}</Badge>;
  }
  if (status === 'succeeded') {
    return <Badge variant="success">{t('device.updateStatus.succeeded')}</Badge>;
  }
  if (status === 'failed') {
    return (
      <Badge variant="destructive" title={error || undefined}>
        {t('device.updateStatus.failed')}
      </Badge>
    );
  }
  return <Badge variant="outline">{status}</Badge>;
}

export function UpdatesModal({
  open,
  onOpenChange,
  devices,
  isAdmin,
  currentUserId,
  updatesInfo,
  onUpdatesChange,
  onRefreshAnalytics,
}: UpdatesModalProps) {
  const { locale, t } = useI18n();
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
      onUpdatesChange(res);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('updates.loadFailed'));
    } finally {
      setLoading(false);
    }
  }, [onUpdatesChange, t]);

  React.useEffect(() => {
    if (open) {
      setConfirmHubOpen(false);
      setActionMsg(null);
      setShowOlderReleases(false);
      void loadUpdates();
    } else {
      stopPolling();
      setReconnecting(false);
    }
  }, [open, loadUpdates, stopPolling]);

  const hasActiveUpdate =
    isUpdateInProgress(updatesInfo?.hub.update_status) ||
    devices.some((d) => isUpdateInProgress(d.update_status));

  React.useEffect(() => {
    if (!open || !hasActiveUpdate || reconnecting) return;
    let cancelled = false;
    let activeController: AbortController | null = null;
    const timer = window.setInterval(() => {
      if (cancelled || document.hidden) return;
      activeController?.abort();
      const controller = new AbortController();
      activeController = controller;
      void fetchUpdates(controller.signal)
        .then((res) => {
          if (!cancelled && !controller.signal.aborted) onUpdatesChange(res);
        })
        .catch(() => {
          // ignore transient polling errors during live progress refresh
        });
      onRefreshAnalytics?.();
    }, 3000);
    return () => {
      cancelled = true;
      window.clearInterval(timer);
      activeController?.abort();
    };
  }, [open, hasActiveUpdate, reconnecting, onUpdatesChange, onRefreshAnalytics]);

  async function handleCheckNow() {
    setChecking(true);
    setError(null);
    setActionMsg(null);
    try {
      const res = await checkUpdates();
      onUpdatesChange(res);
      if (!res.check_error) {
        if (res.hub.update_available && res.hub.latest_version) {
          setActionMsg(
            t('updates.checkResultAvailable', {
              version: formatVersionLabel(res.hub.latest_version),
            })
          );
        } else {
          setActionMsg(
            t('updates.checkResultUpToDate', {
              version: formatVersionLabel(res.hub.current_version),
            })
          );
        }
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : t('updates.checkFailed'));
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
            setActionMsg(t('updates.reconnected'));
            await loadUpdates();
            onRefreshAnalytics?.();
            window.setTimeout(() => {
              window.location.reload();
            }, 1500);
            return;
          }
          try {
            const upd = await fetchUpdates();
            if (pollSessionRef.current !== sessionId) return;
            onUpdatesChange(upd);
            if (upd.hub.update_status === 'failed') {
              stopPolling();
              setReconnecting(false);
              setError(upd.hub.update_error || t('updates.hubTriggerFailed'));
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
          setError(t('updates.reconnectTimeout'));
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
        setError(err instanceof Error ? err.message : t('updates.hubTriggerFailed'));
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
      onRefreshAnalytics?.();
      void loadUpdates();
    } catch (err) {
      setError(err instanceof Error ? err.message : t('updates.agentTriggerFailed'));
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
        t('updates.agentsBatchResult', {
          triggered: res.triggered,
          skipped: res.skipped,
        })
      );
      onRefreshAnalytics?.();
      void loadUpdates();
    } catch (err) {
      setError(err instanceof Error ? err.message : t('updates.agentTriggerFailed'));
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

  const updatableOnlineBinaryDevices = devices.filter(
    (d) =>
      (d.deploy_mode === 'binary' || d.deploy_mode === 'docker') &&
      Boolean(d.can_self_update) &&
      d.online &&
      !isUpdateInProgress(d.update_status) &&
      isOutdatedVersion(d.agent_version, latestVersion)
  );

  const canSelfUpdateHub =
    isAdmin && Boolean(hub?.update_available) && Boolean(hub?.can_self_update || hub?.webhook_enabled);

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        className="max-w-3xl max-h-[85vh] flex flex-col"
        onClose={() => onOpenChange(false)}
      >
        <DialogHeader>
          <div className="flex flex-wrap items-center justify-between gap-2 pr-6">
            <div>
              <DialogTitle className="flex items-center gap-2">
                <ArrowUpCircle className="h-4 w-4 text-primary" />
                {t('updates.title')}
              </DialogTitle>
              <DialogDescription className="mt-1">{t('updates.desc')}</DialogDescription>
            </div>
            {isAdmin && (
              <Button
                variant="outline"
                size="sm"
                onClick={handleCheckNow}
                disabled={checking || loading || reconnecting}
              >
                <RefreshCw className={`h-3.5 w-3.5 ${checking ? 'animate-spin' : ''}`} />
                {checking ? t('updates.checking') : t('updates.checkNow')}
              </Button>
            )}
          </div>
        </DialogHeader>

        <div className="min-w-0 flex-1 space-y-5 overflow-x-hidden overflow-y-auto pr-1">
          {error && (
            <div className="rounded-lg border border-destructive/30 bg-destructive/10 px-3 py-2 text-xs text-destructive">
              {error}
            </div>
          )}

          {updatesInfo?.check_error && (
            <div className="rounded-lg border border-amber-500/30 bg-amber-500/10 px-3 py-2 text-xs text-amber-700 dark:text-amber-400">
              {updatesInfo.check_error}
            </div>
          )}

          {actionMsg && (
            <div className="rounded-lg border border-emerald-500/30 bg-emerald-500/10 px-3 py-2 text-xs text-emerald-700 dark:text-emerald-400">
              {actionMsg}
            </div>
          )}

          {reconnecting && (
            <div className="flex items-center gap-2 rounded-lg border border-primary/30 bg-primary/10 px-3 py-2.5 text-xs text-primary">
              <Loader2 className="h-3.5 w-3.5 animate-spin shrink-0" />
              <span>{t('updates.reconnecting')}</span>
            </div>
          )}

          {updatesInfo && !updatesInfo.check_enabled && (
            <div className="rounded-lg border border-border bg-muted/40 px-3 py-2 text-xs text-muted-foreground">
              {t('updates.checkDisabled')}
            </div>
          )}

          {loading && !updatesInfo ? (
            <div className="py-10 text-center text-xs text-muted-foreground">
              {t('updates.loading')}
            </div>
          ) : (
            <>
              {/* Hub Update Section */}
              <section className="min-w-0 rounded-lg border border-border bg-card p-4">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex items-center gap-2">
                    <Server className="h-4 w-4 text-muted-foreground" />
                    <h3 className="text-sm font-semibold">{t('updates.hubSection')}</h3>
                    {hub && <DeployModeBadge mode={hub.deploy_mode} />}
                    {hub?.deploy_mode === 'docker' && hub?.webhook_enabled && (
                      <Badge variant="outline">{t('updates.webhookEnabled')}</Badge>
                    )}
                    {hub?.update_status && (
                      <UpdateStatusBadge status={hub.update_status} error={hub.update_error} />
                    )}
                  </div>

                  <div className="flex items-center gap-2">
                    {hub?.update_available ? (
                      <Badge variant="warning">{t('updates.updateAvailable')}</Badge>
                    ) : (
                      <Badge variant="success">{t('updates.upToDate')}</Badge>
                    )}

                    {canSelfUpdateHub && !confirmHubOpen && !reconnecting && (
                      <Button
                        size="sm"
                        onClick={() => setConfirmHubOpen(true)}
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
                  {updatesInfo?.checked_at && (
                    <div className="col-span-2 sm:col-span-1 sm:text-right">
                      <span className="text-muted-foreground block">
                        {t('updates.lastChecked', {
                          time: formatRelativeTime(updatesInfo.checked_at, locale),
                        })}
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
                        onClick={handleConfirmHubUpdate}
                        disabled={hubUpdating}
                      >
                        {hubUpdating ? t('updates.updatingHub') : t('updates.confirmAction')}
                      </Button>
                      <Button
                        variant="outline"
                        size="sm"
                        onClick={() => setConfirmHubOpen(false)}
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
                        onClick={() => copyCommand('hub-docker', HUB_DOCKER_CMD)}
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

              {/* Agent Updates Section */}
              <section className="min-w-0 rounded-lg border border-border bg-card p-4">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex items-center gap-2">
                    <Laptop className="h-4 w-4 text-muted-foreground" />
                    <h3 className="text-sm font-semibold">{t('updates.agentsSection')}</h3>
                    {(updatesInfo?.outdated_devices ?? 0) > 0 ? (
                      <Badge variant="warning">
                        {t('updates.outdatedCount', { count: updatesInfo?.outdated_devices ?? 0 })}
                      </Badge>
                    ) : (
                      devices.length > 0 && (
                        <Badge variant="success">{t('updates.allUpToDate')}</Badge>
                      )
                    )}
                  </div>

                  {isAdmin && updatableOnlineBinaryDevices.length > 0 && (
                    <Button
                      size="sm"
                      variant="outline"
                      onClick={handleUpdateAllAgents}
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
                                <Badge variant="outline">{t('updates.webhookEnabled')}</Badge>
                              )}
                              <UpdateStatusBadge
                                status={d.update_status}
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
                                      onClick={() => handleDeviceUpdate(d.device_id)}
                                    >
                                      <ArrowUpCircle className="h-3.5 w-3.5" />
                                      {isPushing ? t('updates.pushing') : t('updates.pushUpdate')}
                                    </Button>
                                  </span>
                                )
                              )}
                            </div>
                          </div>

                          {d.update_status === 'failed' && d.update_error && (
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
                                      <p className="text-[11px] font-medium text-muted-foreground">
                                        {item.label}
                                      </p>
                                      <Button
                                        variant="outline"
                                        size="sm"
                                        onClick={() => copyCommand(key, item.cmd)}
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

              {/* Changelog Section */}
              <section className="rounded-lg border border-border bg-card p-4">
                <h3 className="text-sm font-semibold">{t('updates.changelogSection')}</h3>
                {releases.length === 0 ? (
                  <p className="mt-2 text-xs text-muted-foreground">{t('updates.noChangelog')}</p>
                ) : (
                  <div className="mt-3 space-y-4">
                    {(showOlderReleases ? releases : releases.slice(0, 1)).map((rel) => (
                      <div
                        key={rel.tag_name || rel.version}
                        className="border-t border-border pt-3 first:border-t-0 first:pt-0"
                      >
                        <div className="flex flex-wrap items-center justify-between gap-2">
                          <div className="flex items-center gap-2">
                            <span className="font-mono text-xs font-semibold text-foreground">
                              {rel.tag_name || formatVersionLabel(rel.version)}
                            </span>
                            {rel.name && rel.name !== rel.tag_name && (
                              <span className="text-xs text-muted-foreground">{rel.name}</span>
                            )}
                          </div>
                          <div className="flex items-center gap-3 text-[11px] text-muted-foreground">
                            {rel.published_at && (
                              <span>{formatRelativeTime(rel.published_at, locale)}</span>
                            )}
                            {rel.html_url && isSafeHttpUrl(rel.html_url) && (
                              <a
                                href={rel.html_url}
                                target="_blank"
                                rel="noopener noreferrer"
                                className="inline-flex items-center gap-1 text-primary hover:underline"
                              >
                                {t('updates.viewOnGithub')}
                                <ExternalLink className="h-3 w-3" />
                              </a>
                            )}
                          </div>
                        </div>
                        {rel.body && (
                          <div className="mt-2">
                            <SafeMarkdown content={rel.body} />
                          </div>
                        )}
                      </div>
                    ))}
                    {releases.length > 1 && (
                      <div className="border-t border-border pt-3">
                        <Button
                          type="button"
                          variant="ghost"
                          size="sm"
                          onClick={() => setShowOlderReleases((prev) => !prev)}
                          className="h-7 px-2 text-xs text-muted-foreground hover:text-foreground"
                        >
                          {showOlderReleases ? (
                            <ChevronDown className="h-3.5 w-3.5" />
                          ) : (
                            <ChevronRight className="h-3.5 w-3.5" />
                          )}
                          {showOlderReleases
                            ? t('updates.hideOlderReleases')
                            : t('updates.showOlderReleases', { count: releases.length - 1 })}
                        </Button>
                      </div>
                    )}
                  </div>
                )}
              </section>
            </>
          )}
        </div>
      </DialogContent>
    </Dialog>
  );
}
