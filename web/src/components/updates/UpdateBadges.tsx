import { Container, Terminal } from 'lucide-react';
import { Badge } from '@/components/ui/badge';
import { useI18n } from '@/contexts/I18nContext';
import type { DeviceUpdateBadge } from '@/lib/updateStatus';

export function DeployModeBadge({ mode }: { mode?: string }) {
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
    return <Badge variant="warning">{t('device.updateStatus.downloading')}</Badge>;
  }
  if (badge.kind === 'applying') {
    return <Badge variant="warning">{t('device.updateStatus.applying')}</Badge>;
  }
  if (badge.kind === 'restarting') {
    return <Badge variant="warning">{t('device.updateStatus.restarting')}</Badge>;
  }
  if (badge.kind === 'pending') {
    return <Badge variant="warning">{t('device.updateStatus.pending')}</Badge>;
  }
  if (badge.kind === 'outdated') {
    return <Badge variant="warning">{t('updates.deviceOutdated')}</Badge>;
  }
  if (badge.kind === 'up_to_date') {
    return <Badge variant="success">{t('updates.upToDate')}</Badge>;
  }
  if (badge.kind === 'failed') {
    return (
      <Badge variant="destructive" title={error || undefined}>
        {t('device.updateStatus.failed')}
      </Badge>
    );
  }
  return <Badge variant="outline">{badge.rawStatus}</Badge>;
}
