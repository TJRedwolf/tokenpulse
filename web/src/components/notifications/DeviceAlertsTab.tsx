import * as React from 'react';
import { Pencil, Plus, Trash2 } from 'lucide-react';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Select } from '@/components/ui/select';
import { useI18n, type TranslationKey } from '@/contexts/I18nContext';
import { browserTimeZone } from '@/lib/analyticsQuery';
import {
  createDeviceAlert,
  deleteDeviceAlert,
  updateDeviceAlert,
} from '@/lib/api';
import { cn, formatRelativeTime } from '@/lib/utils';
import type {
  DeviceAlertDTO,
  DeviceAlertScope,
  DeviceRecord,
  NotificationChannelDTO,
} from '@/types/api';

interface DeviceAlertsTabProps {
  alerts: DeviceAlertDTO[];
  channels: NotificationChannelDTO[];
  devices: DeviceRecord[];
  currentUserId: string;
  isAdmin: boolean;
  onReload: () => Promise<void>;
}

const SCOPE_KEY: Record<DeviceAlertScope, TranslationKey> = {
  personal: 'notify.scopePersonal',
  global: 'notify.scopeGlobal',
};

const OFFLINE_PRESETS = [5, 15, 30, 60, 240] as const;
const MAX_TARGET_DEVICES = 50;

export function DeviceAlertsTab({
  alerts,
  channels,
  devices,
  currentUserId,
  isAdmin,
  onReload,
}: DeviceAlertsTabProps) {
  const { locale: appLocale, t } = useI18n();

  const [editing, setEditing] = React.useState<DeviceAlertDTO | null>(null);
  const [creating, setCreating] = React.useState(false);

  const [name, setName] = React.useState('');
  const [scope, setScope] = React.useState<DeviceAlertScope>('personal');
  const [deviceIds, setDeviceIds] = React.useState<string[]>([]);
  const [offlineMinutes, setOfflineMinutes] = React.useState('15');
  const [notifyRecovery, setNotifyRecovery] = React.useState(true);
  const [includeHealthErrors, setIncludeHealthErrors] = React.useState(true);
  const [tz, setTz] = React.useState(browserTimeZone);
  const [locale, setLocale] = React.useState<'zh' | 'en'>(appLocale);
  const [channelIds, setChannelIds] = React.useState<string[]>([]);
  const [enabled, setEnabled] = React.useState(true);

  const [saving, setSaving] = React.useState(false);
  const [error, setError] = React.useState<string | null>(null);
  const [confirmDeleteId, setConfirmDeleteId] = React.useState<string | null>(null);

  const formOpen = creating || editing !== null;

  const scopeOptions = React.useMemo(() => {
    const opts = [{ value: 'personal', label: t('notify.scopePersonal') }];
    if (isAdmin || editing?.scope === 'global') {
      opts.push({ value: 'global', label: t('notify.scopeGlobal') });
    }
    return opts;
  }, [editing?.scope, isAdmin, t]);

  const deviceNameMap = React.useMemo(() => {
    const map = new Map<string, string>();
    for (const d of devices) {
      map.set(d.id, d.name || d.id);
    }
    return map;
  }, [devices]);

  const eligibleDevices = React.useMemo(() => {
    const list =
      scope === 'global'
        ? devices
        : devices.filter((d) => !d.owner || d.owner === currentUserId);
    return [...list].sort((a, b) => (a.name || a.id).localeCompare(b.name || b.id));
  }, [devices, scope, currentUserId]);

  const openCreate = () => {
    setEditing(null);
    setCreating(true);
    setName('');
    setScope('personal');
    setDeviceIds([]);
    setOfflineMinutes('15');
    setNotifyRecovery(true);
    setIncludeHealthErrors(true);
    setTz(browserTimeZone());
    setLocale(appLocale);
    setChannelIds(channels.filter((c) => c.enabled).slice(0, 1).map((c) => c.id));
    setEnabled(true);
    setError(null);
  };

  const openEdit = (a: DeviceAlertDTO) => {
    setCreating(false);
    setEditing(a);
    setName(a.name);
    setScope(a.scope);
    setDeviceIds(a.device_ids ?? []);
    setOfflineMinutes(String(a.offline_minutes || 15));
    setNotifyRecovery(a.notify_recovery);
    setIncludeHealthErrors(a.include_health_errors);
    setTz(a.tz || browserTimeZone());
    setLocale(a.locale === 'en' ? 'en' : 'zh');
    setChannelIds(a.channel_ids ?? []);
    setEnabled(a.enabled);
    setError(null);
  };

  const closeForm = () => {
    setCreating(false);
    setEditing(null);
    setError(null);
  };

  const handleScopeChange = (nextScope: DeviceAlertScope) => {
    setScope(nextScope);
    if (nextScope === 'personal') {
      const ownIds = new Set(
        devices.filter((d) => !d.owner || d.owner === currentUserId).map((d) => d.id)
      );
      setDeviceIds((prev) => prev.filter((id) => ownIds.has(id)));
    }
  };

  const toggleDevice = (id: string) => {
    setDeviceIds((prev) => {
      if (prev.includes(id)) return prev.filter((x) => x !== id);
      if (prev.length >= MAX_TARGET_DEVICES) return prev;
      return [...prev, id];
    });
  };

  const toggleChannel = (id: string) => {
    setChannelIds((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]));
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setError(null);
    const parsedMinutes = Math.round(Number(offlineMinutes));
    if (!Number.isFinite(parsedMinutes) || parsedMinutes < 5 || parsedMinutes > 1440) {
      setError(t('deviceAlert.offlineMinutesHint'));
      return;
    }
    setSaving(true);
    try {
      const payload = {
        name: name.trim(),
        scope,
        device_ids: deviceIds,
        offline_minutes: parsedMinutes,
        notify_recovery: notifyRecovery,
        include_health_errors: includeHealthErrors,
        tz: tz.trim() || 'UTC',
        locale,
        channel_ids: channelIds,
        enabled,
      };
      if (editing) {
        await updateDeviceAlert(editing.id, payload);
      } else {
        await createDeviceAlert(payload);
      }
      closeForm();
      await onReload();
    } catch (err) {
      setError(err instanceof Error ? err.message : t('notify.saveFailed'));
    } finally {
      setSaving(false);
    }
  };

  const handleToggleEnabled = async (a: DeviceAlertDTO) => {
    setError(null);
    try {
      await updateDeviceAlert(a.id, { enabled: !a.enabled });
      await onReload();
    } catch (err) {
      setError(err instanceof Error ? err.message : t('notify.saveFailed'));
    }
  };

  const handleDelete = async (id: string) => {
    setError(null);
    try {
      await deleteDeviceAlert(id);
      setConfirmDeleteId(null);
      await onReload();
    } catch (err) {
      setError(err instanceof Error ? err.message : t('notify.deleteFailed'));
    }
  };

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="text-xs text-muted-foreground">{t('deviceAlert.privacyNote')}</p>
        {!formOpen && (
          <Button type="button" size="sm" onClick={openCreate} className="gap-1.5">
            <Plus className="h-3.5 w-3.5" />
            <span>{t('deviceAlert.add')}</span>
          </Button>
        )}
      </div>

      {error && (
        <div className="rounded-md border border-destructive/30 bg-destructive/10 px-3 py-2 text-xs text-destructive">
          {error}
        </div>
      )}

      {formOpen && (
        <form
          onSubmit={handleSubmit}
          className="space-y-3 rounded-lg border border-border bg-muted/30 p-3.5"
        >
          <div className="text-xs font-semibold text-foreground">
            {editing ? t('deviceAlert.edit') : t('deviceAlert.add')}
          </div>

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <label className="space-y-1">
              <span className="text-xs font-medium text-muted-foreground">
                {t('deviceAlert.name')}
              </span>
              <Input
                required
                maxLength={64}
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder={t('deviceAlert.namePlaceholder')}
              />
            </label>

            <div className="space-y-1">
              <span className="block text-xs font-medium text-muted-foreground">
                {t('notify.scope')}
              </span>
              <Select
                wrapperClassName="w-full"
                className="w-full"
                value={scope}
                onValueChange={(v) => handleScopeChange(v as DeviceAlertScope)}
                options={scopeOptions}
              />
            </div>

            <div className="space-y-1.5 sm:col-span-2">
              <label className="block space-y-1">
                <span className="text-xs font-medium text-muted-foreground">
                  {t('deviceAlert.offlineMinutes')}
                </span>
                <div className="flex flex-wrap items-center gap-2">
                  <Input
                    type="number"
                    required
                    min={5}
                    max={1440}
                    step={1}
                    value={offlineMinutes}
                    onChange={(e) => setOfflineMinutes(e.target.value)}
                    className="w-28 font-mono tabular-nums"
                  />
                  <div className="flex flex-wrap items-center gap-1">
                    {OFFLINE_PRESETS.map((preset) => {
                      const active = Number(offlineMinutes) === preset;
                      return (
                        <button
                          key={preset}
                          type="button"
                          onClick={() => setOfflineMinutes(String(preset))}
                          className={cn(
                            'cursor-pointer rounded-md border px-2 py-1 font-mono text-[11px] transition-colors',
                            active
                              ? 'border-emerald-600/40 bg-emerald-500/10 font-semibold text-emerald-700 dark:border-emerald-400/40 dark:text-emerald-400'
                              : 'border-border bg-card text-muted-foreground hover:bg-muted hover:text-foreground'
                          )}
                        >
                          {preset}m
                        </button>
                      );
                    })}
                  </div>
                </div>
              </label>
              <p className="text-[11px] text-muted-foreground">
                {t('deviceAlert.offlineMinutesHint')}
              </p>
            </div>

            <label className="space-y-1">
              <span className="text-xs font-medium text-muted-foreground">{t('notify.tz')}</span>
              <Input
                required
                maxLength={64}
                value={tz}
                onChange={(e) => setTz(e.target.value)}
                placeholder={t('notify.tzPlaceholder')}
              />
            </label>

            <div className="space-y-1">
              <span className="block text-xs font-medium text-muted-foreground">
                {t('deviceAlert.locale')}
              </span>
              <Select
                wrapperClassName="w-full"
                className="w-full"
                value={locale}
                onValueChange={(v) => setLocale(v as 'zh' | 'en')}
                options={[
                  { value: 'zh', label: t('notify.langZh') },
                  { value: 'en', label: t('notify.langEn') },
                ]}
              />
            </div>
          </div>

          <div className="space-y-1.5">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="text-xs font-medium text-muted-foreground">
                {t('deviceAlert.devices')}
              </span>
              {deviceIds.length > 0 && (
                <button
                  type="button"
                  onClick={() => setDeviceIds([])}
                  className="cursor-pointer text-[11px] text-muted-foreground underline underline-offset-2 hover:text-foreground"
                >
                  {t('deviceAlert.clearDevices')}
                </button>
              )}
            </div>
            {eligibleDevices.length === 0 ? (
              <p className="text-[11px] text-muted-foreground">{t('deviceAlert.noDevices')}</p>
            ) : (
              <>
                <div className="flex max-h-32 flex-wrap gap-1.5 overflow-y-auto rounded-md border border-border/70 bg-background/50 p-2">
                  {eligibleDevices.map((d) => {
                    const checked = deviceIds.includes(d.id);
                    return (
                      <label
                        key={d.id}
                        className={cn(
                          'inline-flex cursor-pointer items-center gap-1.5 rounded-md border px-2 py-1 text-xs transition-colors',
                          checked
                            ? 'border-emerald-600/40 bg-emerald-500/10 text-foreground dark:border-emerald-400/40'
                            : 'border-border bg-card text-foreground/90 hover:bg-muted/60'
                        )}
                      >
                        <input
                          type="checkbox"
                          checked={checked}
                          onChange={() => toggleDevice(d.id)}
                        />
                        <span
                          className={cn(
                            'h-1.5 w-1.5 shrink-0 rounded-full',
                            d.online ? 'bg-emerald-500' : 'bg-zinc-400 dark:bg-zinc-600'
                          )}
                          aria-hidden="true"
                        />
                        <span className="max-w-[160px] truncate">{d.name || d.id}</span>
                        {d.disabled && (
                          <span className="text-[10px] text-muted-foreground">
                            ({t('notify.disabled')})
                          </span>
                        )}
                      </label>
                    );
                  })}
                </div>
                <p className="text-[11px] text-muted-foreground">
                  {t('deviceAlert.allDevicesHint')}
                </p>
              </>
            )}
          </div>

          <div className="space-y-1.5">
            <span className="text-xs font-medium text-muted-foreground">
              {t('notify.selectChannels')}
            </span>
            {channels.length === 0 ? (
              <p className="text-[11px] text-muted-foreground">{t('notify.noChannelsHint')}</p>
            ) : (
              <div className="flex flex-wrap gap-2">
                {channels.map((ch) => (
                  <label
                    key={ch.id}
                    className="inline-flex cursor-pointer items-center gap-1.5 rounded-md border border-border bg-card px-2.5 py-1 text-xs"
                  >
                    <input
                      type="checkbox"
                      checked={channelIds.includes(ch.id)}
                      onChange={() => toggleChannel(ch.id)}
                    />
                    <span>{ch.name}</span>
                  </label>
                ))}
              </div>
            )}
          </div>

          <div className="space-y-2 pt-0.5">
            <label className="flex cursor-pointer items-center gap-1.5 text-xs text-foreground">
              <input
                type="checkbox"
                checked={notifyRecovery}
                onChange={(e) => setNotifyRecovery(e.target.checked)}
              />
              <span>{t('deviceAlert.notifyRecovery')}</span>
            </label>
            <label className="flex cursor-pointer items-center gap-1.5 text-xs text-foreground">
              <input
                type="checkbox"
                checked={includeHealthErrors}
                onChange={(e) => setIncludeHealthErrors(e.target.checked)}
              />
              <span>{t('deviceAlert.includeHealthErrors')}</span>
            </label>
          </div>

          <div className="flex flex-wrap items-center justify-between gap-2 pt-1">
            <label className="inline-flex cursor-pointer items-center gap-1.5 text-xs text-foreground">
              <input
                type="checkbox"
                checked={enabled}
                onChange={(e) => setEnabled(e.target.checked)}
              />
              <span>{t('notify.enabled')}</span>
            </label>

            <div className="flex items-center gap-2">
              <Button type="button" size="sm" variant="outline" onClick={closeForm} disabled={saving}>
                {t('common.cancel')}
              </Button>
              <Button type="submit" size="sm" disabled={saving}>
                {saving ? t('common.saving') : t('common.save')}
              </Button>
            </div>
          </div>
        </form>
      )}

      {alerts.length === 0 && !formOpen ? (
        <div className="rounded-lg border border-dashed border-border px-4 py-6 text-center text-xs text-muted-foreground">
          {t('deviceAlert.empty')}
        </div>
      ) : (
        <div className="space-y-2">
          {alerts.map((a) => {
            const targetNames = (a.device_ids ?? []).map((id) => deviceNameMap.get(id) ?? id);
            const devicesSummary =
              targetNames.length === 0
                ? t('deviceAlert.scopeAllDevices')
                : targetNames.length <= 2
                  ? targetNames.join(', ')
                  : `${targetNames.slice(0, 2).join(', ')} +${targetNames.length - 2}`;

            return (
              <div
                key={a.id}
                className="rounded-lg border border-border bg-card px-3.5 py-2.5 text-xs"
              >
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="min-w-0 space-y-1">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span className="font-medium text-foreground">{a.name}</span>
                      <Badge variant="outline" className="text-[10px]">
                        {t(SCOPE_KEY[a.scope] ?? 'notify.scopePersonal')}
                      </Badge>
                      <Badge variant="outline" className="text-[10px]">
                        {t(a.locale === 'en' ? 'notify.langBadgeEn' : 'notify.langBadgeZh')}
                      </Badge>
                      {a.notify_recovery && (
                        <Badge variant="outline" className="text-[10px]">
                          {t('deviceAlert.recoveryBadge')}
                        </Badge>
                      )}
                      {a.include_health_errors && (
                        <Badge variant="outline" className="text-[10px]">
                          {t('deviceAlert.healthBadge')}
                        </Badge>
                      )}
                      <Badge variant={a.enabled ? 'secondary' : 'outline'} className="text-[10px]">
                        {a.enabled ? t('notify.enabled') : t('notify.disabled')}
                      </Badge>
                    </div>
                    <div className="flex flex-wrap items-center gap-2 font-mono text-[11px] text-muted-foreground">
                      <span>{t('deviceAlert.offlineSummary', { minutes: a.offline_minutes })}</span>
                      <span>·</span>
                      <span className="font-sans" title={targetNames.join(', ') || undefined}>
                        {devicesSummary}
                      </span>
                      <span>·</span>
                      <span>{a.tz}</span>
                      <span>·</span>
                      <span>{t('notify.channelsLinked', { count: a.channel_ids.length })}</span>
                      {a.last_triggered_at && (
                        <>
                          <span>·</span>
                          <span className="font-sans">
                            {t('deviceAlert.lastTriggered', {
                              time: formatRelativeTime(a.last_triggered_at, appLocale),
                            })}
                          </span>
                        </>
                      )}
                    </div>
                    {a.last_error && (
                      <div className="text-[11px] text-rose-600 dark:text-rose-400">
                        {a.last_error}
                      </div>
                    )}
                  </div>

                  <div className="flex shrink-0 items-center gap-1">
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      onClick={() => handleToggleEnabled(a)}
                      className="h-7 px-2 text-[11px]"
                    >
                      {a.enabled ? t('notify.disable') : t('notify.enable')}
                    </Button>
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      onClick={() => openEdit(a)}
                      aria-label={t('notify.edit')}
                      className="h-7 px-2"
                    >
                      <Pencil className="h-3.5 w-3.5" />
                    </Button>
                    {confirmDeleteId === a.id ? (
                      <Button
                        type="button"
                        size="sm"
                        variant="destructive"
                        onClick={() => handleDelete(a.id)}
                        className="h-7 px-2 text-[11px]"
                      >
                        {t('notify.confirmDelete')}
                      </Button>
                    ) : (
                      <Button
                        type="button"
                        size="sm"
                        variant="ghost"
                        onClick={() => setConfirmDeleteId(a.id)}
                        aria-label={t('common.delete')}
                        className="h-7 px-2 text-destructive hover:text-destructive"
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </Button>
                    )}
                  </div>
                </div>
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}
