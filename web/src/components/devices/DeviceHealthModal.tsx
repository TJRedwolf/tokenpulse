import * as React from 'react';
import { RefreshCw } from 'lucide-react';
import { ToolIcon } from '@/components/icons/BrandIcon';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Dialog, DialogContent, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import { SmoothDisclosure } from '@/components/ui/smooth-height';
import { useI18n } from '@/contexts/I18nContext';
import { fetchDeviceHealth } from '@/lib/api';
import { deviceHealthState } from '@/lib/utils';
import type { DeviceHealthResponse, DeviceSummary, ToolHealth } from '@/types/api';

interface DeviceHealthModalProps {
  device: DeviceSummary;
  onClose: () => void;
}

export function DeviceHealthModal({ device, onClose }: DeviceHealthModalProps) {
  const { t } = useI18n();
  const [result, setResult] = React.useState<DeviceHealthResponse | 'loading' | 'failed'>('loading');
  const [refresh, setRefresh] = React.useState(0);

  React.useEffect(() => {
    const controller = new AbortController();
    setResult('loading');
    fetchDeviceHealth(device.device_id, controller.signal)
      .then((response) => {
        if (!controller.signal.aborted) setResult(response);
      })
      .catch(() => {
        if (!controller.signal.aborted) setResult('failed');
      });
    return () => controller.abort();
  }, [device.device_id, refresh]);

  return (
    <Dialog open onOpenChange={onClose}>
      <DialogContent className="max-w-3xl p-4 sm:p-6" onClose={onClose}>
        <DialogHeader className="flex flex-row items-center justify-between gap-2 space-y-0 pr-8">
          <DialogTitle className="min-w-0 break-words leading-snug">
            {t('health.title')} · {device.device_name || device.device_id}
          </DialogTitle>
          <Button
            size="sm"
            variant="outline"
            className="shrink-0 whitespace-nowrap"
            disabled={result === 'loading'}
            onClick={() => setRefresh((prev) => prev + 1)}
          >
            <RefreshCw className="h-3.5 w-3.5 shrink-0" />
            {t('common.refresh')}
          </Button>
        </DialogHeader>
        {result === 'loading' ? (
          <p role="status" className="text-xs text-muted-foreground">{t('health.loading')}</p>
        ) : result === 'failed' ? (
          <p role="alert" className="text-xs text-destructive">{t('health.failed')}</p>
        ) : (
          <HealthSnapshot data={result} />
        )}
      </DialogContent>
    </Dialog>
  );
}

function HealthSnapshot({ data }: { data: DeviceHealthResponse }) {
  const { locale, t } = useI18n();
  const date = new Intl.DateTimeFormat(locale, { dateStyle: 'short', timeStyle: 'medium' });
  const time = (value?: string) => {
    if (!value) return t('common.unknown');
    const ts = Date.parse(value);
    return Number.isFinite(ts) ? date.format(ts) : t('common.unknown');
  };
  const snapshot = data.collection_health;
  const tools = snapshot?.tools ?? [];
  const missing = tools.filter((tool) => tool.status === 'not_found');
  const online = data.online && !data.disabled;
  const state = deviceHealthState(data);
  const historical = state === 'historical';

  function renderTool(tool: ToolHealth) {
    const failed = !historical && (tool.status === 'read_error' || tool.status === 'parse_error');
    return (
      <li key={tool.tool} className="grid gap-2 border-t border-border py-3 sm:grid-cols-4 sm:items-center">
        <div className="flex flex-wrap items-center justify-between gap-1 sm:flex-col sm:items-start">
          <strong className="inline-flex items-center gap-1.5 break-all font-semibold">
            <ToolIcon tool={tool.tool} className="h-3.5 w-3.5" />
            <span>{tool.tool}</span>
          </strong>
          <Badge variant={failed ? 'destructive' : !historical && tool.status === 'ok' ? 'success' : 'secondary'}>
            {t(`health.status.${tool.status}`)}
          </Badge>
          {tool.detected && (
            <span className="text-muted-foreground">{t(tool.readable ? 'health.readable' : 'health.unreadable')}</span>
          )}
        </div>
        <div className="grid grid-cols-2 gap-2 sm:col-span-3 sm:grid-cols-3">
          <div><span className="block text-muted-foreground">{t('health.scan')}</span>{time(tool.last_scan_at)}</div>
          <div><span className="block text-muted-foreground">{t('health.collected')}</span>{time(tool.last_collected_at)}</div>
          <div className="col-span-2 sm:col-span-1">
            <span className="mr-1 text-muted-foreground sm:block">{t('health.errors')}</span>
            {tool.read_errors} / {tool.parse_errors ?? t('common.unknown')}
          </div>
        </div>
        {failed && (
          <p className="sm:col-span-4">{t(tool.status === 'read_error' ? 'health.readHint' : 'health.parseHint')}</p>
        )}
      </li>
    );
  }

  return (
    <div className="space-y-3 text-xs leading-relaxed tabular-nums">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-muted-foreground">
        <Badge variant={online ? 'success' : 'secondary'}>
          {t(data.disabled ? 'device.disabledBadge' : online ? 'device.online' : 'device.offline')}
        </Badge>
        <span>{t('health.contact')} · {time(data.last_seen_at)}</span>
        {snapshot && <span>{t('health.received')} · {time(data.received_at)}</span>}
      </div>
      {!snapshot ? (
        <p>{t('health.unavailable')}</p>
      ) : (
        <SnapshotDetails historical={historical}>
          <dl className="grid grid-cols-2 gap-3 rounded-lg bg-muted/60 p-3 sm:grid-cols-3">
            <div className="col-span-2 sm:col-span-1">
              <dt className="text-muted-foreground">{t('health.upload')}</dt>
              <dd className="font-medium">{time(snapshot.last_upload_at)}</dd>
            </div>
            <div>
              <dt className="text-muted-foreground">{t(state === 'backlog' ? 'health.backlog' : 'health.pending')}</dt>
              <dd className="font-medium">{snapshot.pending_records}</dd>
            </div>
            <div>
              <dt className="text-muted-foreground">{t('health.failures')}</dt>
              <dd className="font-medium">{snapshot.upload_failures}</dd>
            </div>
          </dl>
          {state === 'backlog' && <p className="text-amber-700 dark:text-amber-400">{t('health.uploadHint')}</p>}
          {state === 'unconfirmed' && <p>{t('health.unconfirmed')}</p>}
          {!historical && snapshot.shared_root_error && (
            <p className="text-amber-700 dark:text-amber-400">{t('health.sharedRootError')}</p>
          )}
          <p className="text-muted-foreground">
            {t('health.started', { time: time(snapshot.started_at) })}{' '}
            {tools.some((tool) => tool.parse_errors == null) && t('health.basic')}
          </p>
          <ul>{tools.filter((tool) => tool.status !== 'not_found').map(renderTool)}</ul>
          {missing.length > 0 && (
            <SmoothDisclosure
              summary={`${t('health.status.not_found')} (${missing.length})`}
              summaryClassName="py-1 font-medium text-foreground"
              contentClassName="pt-1"
            >
              <ul>{missing.map(renderTool)}</ul>
            </SmoothDisclosure>
          )}
        </SnapshotDetails>
      )}
    </div>
  );
}

function SnapshotDetails({ historical, children }: React.PropsWithChildren<{ historical: boolean }>) {
  const { t } = useI18n();
  if (!historical) return <>{children}</>;
  return (
    <>
      <p>{t('health.historical')}</p>
      <SmoothDisclosure
        summary={t('health.previous')}
        className="text-muted-foreground"
        summaryClassName="py-0.5 font-medium text-foreground"
        contentClassName="space-y-3 pt-2.5"
      >
        {children}
      </SmoothDisclosure>
    </>
  );
}
