import {
  ArrowUpCircle,
  CheckCircle2,
  Clock,
  Loader2,
  Terminal,
  XCircle,
} from 'lucide-react';
import { OsPlatformIcon } from '@/components/icons/PlatformIcon';
import { Badge } from '@/components/ui/badge';
import { useI18n } from '@/contexts/I18nContext';
import type { DeviceUpdateBadge } from '@/lib/updateStatus';

export function DeployModeBadge({ mode }: { mode?: string }) {
  const { t } = useI18n();
  if (mode === 'docker') {
    return (
      <Badge variant="secondary" className="gap-1">
        <OsPlatformIcon deployMode="docker" className="h-3 w-3" />
        <span>{t('device.deployDocker')}</span>
      </Badge>
    );
  }
  if (mode === 'binary') {
    return (
      <Badge variant="secondary" className="gap-1">
        <Terminal className="h-3 w-3" />
        <span>{t('device.deployBinary')}</span>
      </Badge>
    );
  }
  return (
    <Badge variant="outline">
      {t('device.deployUnknown')}
    </Badge>
  );
}

export function UpdateStatusBadge({
  badge,
  error,
}: {
  badge: DeviceUpdateBadge | null;
  error?: string;
}) {
  const { t } = useI18n();
  if (!badge) return null;

  if (badge.kind === 'downloading') {
    return (
      <Badge variant="warning" className="gap-1">
        <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />
        <span>{t('device.updateStatus.downloading')}</span>
      </Badge>
    );
  }
  if (badge.kind === 'applying') {
    return (
      <Badge variant="warning" className="gap-1">
        <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />
        <span>{t('device.updateStatus.applying')}</span>
      </Badge>
    );
  }
  if (badge.kind === 'restarting') {
    return (
      <Badge variant="warning" className="gap-1">
        <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />
        <span>{t('device.updateStatus.restarting')}</span>
      </Badge>
    );
  }
  if (badge.kind === 'pending') {
    return (
      <Badge variant="warning" className="gap-1">
        <Clock className="h-3 w-3" aria-hidden="true" />
        <span>{t('device.updateStatus.pending')}</span>
      </Badge>
    );
  }
  if (badge.kind === 'outdated') {
    return (
      <Badge variant="warning" className="gap-1">
        <ArrowUpCircle className="h-3 w-3" aria-hidden="true" />
        <span>{t('updates.deviceOutdated')}</span>
      </Badge>
    );
  }
  if (badge.kind === 'up_to_date') {
    return (
      <Badge variant="success" className="gap-1">
        <CheckCircle2 className="h-3 w-3" aria-hidden="true" />
        <span>{t('updates.upToDate')}</span>
      </Badge>
    );
  }
  if (badge.kind === 'failed') {
    return (
      <Badge variant="destructive" className="gap-1" title={error || undefined}>
        <XCircle className="h-3 w-3" aria-hidden="true" />
        <span>{t('device.updateStatus.failed')}</span>
      </Badge>
    );
  }
  return <Badge variant="outline">{badge.rawStatus}</Badge>;
}
