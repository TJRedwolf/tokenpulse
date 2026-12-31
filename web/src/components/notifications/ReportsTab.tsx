import * as React from 'react';
import { Pencil, Plus, Send, Trash2 } from 'lucide-react';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Select } from '@/components/ui/select';
import { useI18n, type TranslationKey } from '@/contexts/I18nContext';
import { browserTimeZone, trimDimensionValue } from '@/lib/analyticsQuery';
import {
  createReportSchedule,
  deleteReportSchedule,
  sendReportScheduleNow,
  updateReportSchedule,
} from '@/lib/api';
import { formatRelativeTime } from '@/lib/utils';
import type {
  NotificationChannelDTO,
  NotifyScope,
  ReportFrequency,
  ReportScheduleDTO,
} from '@/types/api';

interface ReportsTabProps {
  reports: ReportScheduleDTO[];
  channels: NotificationChannelDTO[];
  isAdmin: boolean;
  userTeamGroup?: string;
  userShareTeamView?: boolean;
  onReload: () => Promise<void>;
}

const SCOPE_KEY: Record<NotifyScope, TranslationKey> = {
  personal: 'notify.scopePersonal',
  team: 'notify.scopeTeam',
  global: 'notify.scopeGlobal',
};

const WEEKDAY_KEYS: TranslationKey[] = [
  'report.weekday1',
  'report.weekday2',
  'report.weekday3',
  'report.weekday4',
  'report.weekday5',
  'report.weekday6',
  'report.weekday7',
];

export function ReportsTab({
  reports,
  channels,
  isAdmin,
  userTeamGroup,
  userShareTeamView,
  onReload,
}: ReportsTabProps) {
  const { locale: appLocale, t } = useI18n();

  const [editing, setEditing] = React.useState<ReportScheduleDTO | null>(null);
  const [creating, setCreating] = React.useState(false);

  const [name, setName] = React.useState('');
  const [scope, setScope] = React.useState<NotifyScope>('personal');
  const [teamGroup, setTeamGroup] = React.useState('');
  const [frequency, setFrequency] = React.useState<ReportFrequency>('daily');
  const [hour, setHour] = React.useState('9');
  const [weekday, setWeekday] = React.useState('1');
  const [monthDay, setMonthDay] = React.useState('1');
  const [tz, setTz] = React.useState(browserTimeZone);
  const [locale, setLocale] = React.useState<'zh' | 'en'>(appLocale);
  const [includeCost, setIncludeCost] = React.useState(true);
  const [channelIds, setChannelIds] = React.useState<string[]>([]);
  const [enabled, setEnabled] = React.useState(true);

  const [saving, setSaving] = React.useState(false);
  const [error, setError] = React.useState<string | null>(null);
  const [sendingId, setSendingId] = React.useState<string | null>(null);
  const [sendNotice, setSendNotice] = React.useState<{ id: string; ok: boolean; text: string } | null>(null);
  const [confirmDeleteId, setConfirmDeleteId] = React.useState<string | null>(null);

  const canUseTeam = isAdmin || Boolean(userShareTeamView && userTeamGroup);
  const formOpen = creating || editing !== null;

  const scopeOptions = React.useMemo(() => {
    const opts = [{ value: 'personal', label: t('notify.scopePersonal') }];
    if (canUseTeam || editing?.scope === 'team') {
      opts.push({ value: 'team', label: t('notify.scopeTeam') });
    }
    if (isAdmin || editing?.scope === 'global') {
      opts.push({ value: 'global', label: t('notify.scopeGlobal') });
    }
    return opts;
  }, [canUseTeam, editing?.scope, isAdmin, t]);

  const hourOptions = React.useMemo(
    () =>
      Array.from({ length: 24 }, (_, h) => ({
        value: String(h),
        label: `${String(h).padStart(2, '0')}:00`,
      })),
    []
  );

  const weekdayOptions = React.useMemo(
    () =>
      WEEKDAY_KEYS.map((key, idx) => ({
        value: String(idx + 1),
        label: t(key),
      })),
    [t]
  );

  const monthDayOptions = React.useMemo(
    () =>
      Array.from({ length: 28 }, (_, idx) => ({
        value: String(idx + 1),
        label: t('report.monthDayOption', { day: idx + 1 }),
      })),
    [t]
  );

  const openCreate = () => {
    setEditing(null);
    setCreating(true);
    setName('');
    setScope('personal');
    setTeamGroup(userTeamGroup ?? '');
    setFrequency('daily');
    setHour('9');
    setWeekday('1');
    setMonthDay('1');
    setTz(browserTimeZone());
    setLocale(appLocale);
    setIncludeCost(true);
    setChannelIds(channels.filter((c) => c.enabled).slice(0, 1).map((c) => c.id));
    setEnabled(true);
    setError(null);
  };

  const openEdit = (r: ReportScheduleDTO) => {
    setCreating(false);
    setEditing(r);
    setName(r.name);
    setScope(r.scope);
    setTeamGroup(r.team_group || userTeamGroup || '');
    setFrequency(r.frequency);
    setHour(String(r.hour));
    setWeekday(String(r.weekday || 1));
    setMonthDay(String(r.month_day || 1));
    setTz(r.tz || browserTimeZone());
    setLocale(r.locale === 'en' ? 'en' : 'zh');
    setIncludeCost(r.include_cost);
    setChannelIds(r.channel_ids ?? []);
    setEnabled(r.enabled);
    setError(null);
  };

  const closeForm = () => {
    setCreating(false);
    setEditing(null);
    setError(null);
  };

  const toggleChannel = (id: string) => {
    setChannelIds((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]));
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setSaving(true);
    setError(null);
    try {
      const payload = {
        name: name.trim(),
        scope,
        team_group: scope === 'team' ? (isAdmin ? trimDimensionValue(teamGroup) : userTeamGroup || '') : '',
        frequency,
        hour: Number(hour),
        weekday: frequency === 'weekly' ? Number(weekday) : 1,
        month_day: frequency === 'monthly' ? Number(monthDay) : 1,
        tz: tz.trim() || 'UTC',
        include_cost: includeCost,
        locale,
        channel_ids: channelIds,
        enabled,
      };
      if (editing) {
        await updateReportSchedule(editing.id, payload);
      } else {
        await createReportSchedule(payload);
      }
      closeForm();
      await onReload();
    } catch (err) {
      setError(err instanceof Error ? err.message : t('notify.saveFailed'));
    } finally {
      setSaving(false);
    }
  };

  const handleToggleEnabled = async (r: ReportScheduleDTO) => {
    setError(null);
    try {
      await updateReportSchedule(r.id, { enabled: !r.enabled });
      await onReload();
    } catch (err) {
      setError(err instanceof Error ? err.message : t('notify.saveFailed'));
    }
  };

  const handleDelete = async (id: string) => {
    setError(null);
    try {
      await deleteReportSchedule(id);
      setConfirmDeleteId(null);
      await onReload();
    } catch (err) {
      setError(err instanceof Error ? err.message : t('notify.deleteFailed'));
    }
  };

  const handleSendNow = async (r: ReportScheduleDTO) => {
    setSendingId(r.id);
    setSendNotice(null);
    try {
      const res = await sendReportScheduleNow(r.id);
      setSendNotice({
        id: r.id,
        ok: res.ok,
        text: res.ok
          ? t('report.sendOk')
          : t('report.sendFailed', { error: res.error || t('common.unknown') }),
      });
      await onReload();
    } catch (err) {
      setSendNotice({
        id: r.id,
        ok: false,
        text: t('report.sendFailed', {
          error: err instanceof Error ? err.message : t('common.unknown'),
        }),
      });
    } finally {
      setSendingId(null);
    }
  };

  return (
    <div className="space-y-3">
      <div className="flex items-center justify-end">
        {!formOpen && (
          <Button type="button" size="sm" onClick={openCreate} className="gap-1.5">
            <Plus className="h-3.5 w-3.5" />
            <span>{t('report.add')}</span>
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
            {editing ? t('report.edit') : t('report.add')}
          </div>

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <label className="space-y-1">
              <span className="text-xs font-medium text-muted-foreground">{t('report.name')}</span>
              <Input
                required
                maxLength={64}
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder={t('report.namePlaceholder')}
              />
            </label>

            <div className="space-y-1">
              <span className="block text-xs font-medium text-muted-foreground">{t('notify.scope')}</span>
              <Select
                wrapperClassName="w-full"
                className="w-full"
                value={scope}
                onValueChange={(v) => setScope(v as NotifyScope)}
                options={scopeOptions}
              />
            </div>

            {scope === 'team' && (
              <label className="space-y-1 sm:col-span-2">
                <span className="text-xs font-medium text-muted-foreground">
                  {t('notify.teamGroup')}
                </span>
                <Input
                  required
                  maxLength={64}
                  readOnly={!isAdmin}
                  value={isAdmin ? teamGroup : userTeamGroup ?? ''}
                  onChange={(e) => setTeamGroup(e.target.value)}
                  placeholder={t('notify.teamGroupPlaceholder')}
                />
              </label>
            )}

            <div className="space-y-1">
              <span className="block text-xs font-medium text-muted-foreground">
                {t('report.frequency')}
              </span>
              <Select
                wrapperClassName="w-full"
                className="w-full"
                value={frequency}
                onValueChange={(v) => setFrequency(v as ReportFrequency)}
                options={[
                  { value: 'daily', label: t('report.freqDaily') },
                  { value: 'weekly', label: t('report.freqWeekly') },
                  { value: 'monthly', label: t('report.freqMonthly') },
                ]}
              />
            </div>

            <div className="space-y-1">
              <span className="block text-xs font-medium text-muted-foreground">{t('report.hour')}</span>
              <Select wrapperClassName="w-full" className="w-full" value={hour} onValueChange={setHour} options={hourOptions} />
            </div>

            {frequency === 'weekly' && (
              <div className="space-y-1">
                <span className="block text-xs font-medium text-muted-foreground">
                  {t('report.weekday')}
                </span>
                <Select wrapperClassName="w-full" className="w-full" value={weekday} onValueChange={setWeekday} options={weekdayOptions} />
              </div>
            )}

            {frequency === 'monthly' && (
              <div className="space-y-1">
                <span className="block text-xs font-medium text-muted-foreground">
                  {t('report.monthDay')}
                </span>
                <Select wrapperClassName="w-full" className="w-full" value={monthDay} onValueChange={setMonthDay} options={monthDayOptions} />
              </div>
            )}

            <div className="space-y-1">
              <span className="block text-xs font-medium text-muted-foreground">
                {t('report.locale')}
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

            <label className="space-y-1 sm:col-span-2">
              <span className="text-xs font-medium text-muted-foreground">{t('notify.tz')}</span>
              <Input
                required
                maxLength={64}
                value={tz}
                onChange={(e) => setTz(e.target.value)}
                placeholder={t('notify.tzPlaceholder')}
              />
            </label>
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

          <div className="flex flex-wrap items-center justify-between gap-2 pt-1">
            <div className="flex flex-wrap items-center gap-4">
              <label className="inline-flex cursor-pointer items-center gap-1.5 text-xs text-foreground">
                <input
                  type="checkbox"
                  checked={includeCost}
                  onChange={(e) => setIncludeCost(e.target.checked)}
                />
                <span>{t('report.includeCost')}</span>
              </label>

              <label className="inline-flex cursor-pointer items-center gap-1.5 text-xs text-foreground">
                <input
                  type="checkbox"
                  checked={enabled}
                  onChange={(e) => setEnabled(e.target.checked)}
                />
                <span>{t('notify.enabled')}</span>
              </label>
            </div>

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

      {reports.length === 0 && !formOpen ? (
        <div className="rounded-lg border border-dashed border-border px-4 py-6 text-center text-xs text-muted-foreground">
          {t('report.empty')}
        </div>
      ) : (
        <div className="space-y-2">
          {reports.map((r) => {
            const wdIdx = Math.max(0, Math.min(6, (r.weekday || 1) - 1));
            const dayOfMonth = Math.max(1, Math.min(28, r.month_day || 1));
            const scheduleText =
              r.frequency === 'monthly'
                ? `${t('report.monthDayOption', { day: dayOfMonth })} ${String(r.hour).padStart(2, '0')}:00`
                : r.frequency === 'weekly'
                  ? `${t(WEEKDAY_KEYS[wdIdx])} ${String(r.hour).padStart(2, '0')}:00`
                  : `${String(r.hour).padStart(2, '0')}:00`;
            const freqLabel =
              r.frequency === 'monthly'
                ? t('report.freqMonthly')
                : r.frequency === 'weekly'
                  ? t('report.freqWeekly')
                  : t('report.freqDaily');
            return (
              <div
                key={r.id}
                className="rounded-lg border border-border bg-card px-3.5 py-2.5 text-xs"
              >
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="min-w-0 space-y-1">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span className="font-medium text-foreground">{r.name}</span>
                      <Badge variant="outline" className="text-[10px]">
                        {t(SCOPE_KEY[r.scope] ?? 'notify.scopePersonal')}
                        {r.scope === 'team' && r.team_group ? `: ${r.team_group}` : ''}
                      </Badge>
                      <Badge variant="outline" className="text-[10px]">
                        {freqLabel}
                      </Badge>
                      <Badge variant="outline" className="text-[10px]">
                        {t(r.locale === 'en' ? 'notify.langBadgeEn' : 'notify.langBadgeZh')}
                      </Badge>
                      <Badge variant={r.enabled ? 'secondary' : 'outline'} className="text-[10px]">
                        {r.enabled ? t('notify.enabled') : t('notify.disabled')}
                      </Badge>
                    </div>
                    <div className="flex flex-wrap items-center gap-2 font-mono text-[11px] text-muted-foreground">
                      <span>{scheduleText}</span>
                      <span>·</span>
                      <span>{r.tz}</span>
                      <span>·</span>
                      <span>{t('notify.channelsLinked', { count: r.channel_ids.length })}</span>
                      {r.last_sent_at && (
                        <>
                          <span>·</span>
                          <span className="font-sans">
                            {t('report.lastSent', { time: formatRelativeTime(r.last_sent_at, appLocale) })}
                          </span>
                        </>
                      )}
                    </div>
                    {r.last_error && (
                      <div className="text-[11px] text-rose-600 dark:text-rose-400">
                        {r.last_error}
                      </div>
                    )}
                    {sendNotice?.id === r.id && (
                      <div
                        className={
                          sendNotice.ok
                            ? 'text-[11px] text-emerald-600 dark:text-emerald-400'
                            : 'text-[11px] text-rose-600 dark:text-rose-400'
                        }
                      >
                        {sendNotice.text}
                      </div>
                    )}
                  </div>

                  <div className="flex shrink-0 flex-wrap items-center gap-1">
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      disabled={sendingId === r.id}
                      onClick={() => handleSendNow(r)}
                      className="h-7 gap-1 px-2 text-[11px]"
                    >
                      <Send className="h-3 w-3" />
                      <span>
                        {sendingId === r.id ? t('report.sending') : t('report.sendNow')}
                      </span>
                    </Button>
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      onClick={() => handleToggleEnabled(r)}
                      className="h-7 px-2 text-[11px]"
                    >
                      {r.enabled ? t('notify.disable') : t('notify.enable')}
                    </Button>
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      onClick={() => openEdit(r)}
                      aria-label={t('notify.edit')}
                      className="h-7 px-2"
                    >
                      <Pencil className="h-3.5 w-3.5" />
                    </Button>
                    {confirmDeleteId === r.id ? (
                      <Button
                        type="button"
                        size="sm"
                        variant="destructive"
                        onClick={() => handleDelete(r.id)}
                        className="h-7 px-2 text-[11px]"
                      >
                        {t('notify.confirmDelete')}
                      </Button>
                    ) : (
                      <Button
                        type="button"
                        size="sm"
                        variant="ghost"
                        onClick={() => setConfirmDeleteId(r.id)}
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
