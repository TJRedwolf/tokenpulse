import * as React from 'react';
import { Pencil, Plus, Trash2 } from 'lucide-react';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Select } from '@/components/ui/select';
import { useCurrency } from '@/contexts/CurrencyContext';
import { useI18n, type TranslationKey } from '@/contexts/I18nContext';
import { browserTimeZone, trimDimensionValue } from '@/lib/analyticsQuery';
import { createBudget, deleteBudget, updateBudget } from '@/lib/api';
import { parseThresholdsInput } from '@/lib/budget';
import { formatTokens, formatUSD } from '@/lib/utils';
import type {
  BudgetDTO,
  BudgetMetric,
  BudgetPeriod,
  NotificationChannelDTO,
  NotifyScope,
} from '@/types/api';

interface BudgetsTabProps {
  budgets: BudgetDTO[];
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

const PERIOD_KEY: Record<BudgetPeriod, TranslationKey> = {
  day: 'budget.periodDay',
  week: 'budget.periodWeek',
  month: 'budget.periodMonth',
};

export function BudgetsTab({
  budgets,
  channels,
  isAdmin,
  userTeamGroup,
  userShareTeamView,
  onReload,
}: BudgetsTabProps) {
  const { locale: appLocale, t } = useI18n();
  const { currency, formatCost } = useCurrency();

  const [editing, setEditing] = React.useState<BudgetDTO | null>(null);
  const [creating, setCreating] = React.useState(false);

  const [name, setName] = React.useState('');
  const [scope, setScope] = React.useState<NotifyScope>('personal');
  const [teamGroup, setTeamGroup] = React.useState('');
  const [metric, setMetric] = React.useState<BudgetMetric>('cost');
  const [period, setPeriod] = React.useState<BudgetPeriod>('month');
  const [limitInput, setLimitInput] = React.useState('50');
  const [thresholdsInput, setThresholdsInput] = React.useState('80, 100');
  const [tz, setTz] = React.useState(browserTimeZone);
  const [locale, setLocale] = React.useState<'zh' | 'en'>(appLocale);
  const [channelIds, setChannelIds] = React.useState<string[]>([]);
  const [enabled, setEnabled] = React.useState(true);

  const [saving, setSaving] = React.useState(false);
  const [error, setError] = React.useState<string | null>(null);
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

  const openCreate = () => {
    setEditing(null);
    setCreating(true);
    setName('');
    setScope('personal');
    setTeamGroup(userTeamGroup ?? '');
    setMetric('cost');
    setPeriod('month');
    setLimitInput('50');
    setThresholdsInput('80, 100');
    setTz(browserTimeZone());
    setLocale(appLocale);
    setChannelIds(channels.filter((c) => c.enabled).slice(0, 1).map((c) => c.id));
    setEnabled(true);
    setError(null);
  };

  const openEdit = (b: BudgetDTO) => {
    setCreating(false);
    setEditing(b);
    setName(b.name);
    setScope(b.scope);
    setTeamGroup(b.team_group || userTeamGroup || '');
    setMetric(b.metric);
    setPeriod(b.period);
    setLimitInput(String(b.limit));
    setThresholdsInput(b.thresholds.join(', '));
    setTz(b.tz || browserTimeZone());
    setLocale(b.locale === 'en' ? 'en' : 'zh');
    setChannelIds(b.channel_ids ?? []);
    setEnabled(b.enabled);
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
    setError(null);
    const limit = Number(limitInput);
    const parsedThresholds = parseThresholdsInput(thresholdsInput);
    if (!Number.isFinite(limit) || limit <= 0) {
      setError(t('budget.limit'));
      return;
    }
    if (!parsedThresholds.valid) {
      setError(t('budget.thresholdsHint'));
      return;
    }
    const thresholds = parsedThresholds.thresholds;
    setSaving(true);
    try {
      const payload = {
        name: name.trim(),
        scope,
        team_group: scope === 'team' ? (isAdmin ? trimDimensionValue(teamGroup) : userTeamGroup || '') : '',
        metric,
        period,
        limit: metric === 'tokens' ? Math.round(limit) : limit,
        thresholds,
        tz: tz.trim() || 'UTC',
        locale,
        channel_ids: channelIds,
        enabled,
      };
      if (editing) {
        await updateBudget(editing.id, payload);
      } else {
        await createBudget(payload);
      }
      closeForm();
      await onReload();
    } catch (err) {
      setError(err instanceof Error ? err.message : t('notify.saveFailed'));
    } finally {
      setSaving(false);
    }
  };

  const handleToggleEnabled = async (b: BudgetDTO) => {
    setError(null);
    try {
      await updateBudget(b.id, { enabled: !b.enabled });
      await onReload();
    } catch (err) {
      setError(err instanceof Error ? err.message : t('notify.saveFailed'));
    }
  };

  const handleDelete = async (id: string) => {
    setError(null);
    try {
      await deleteBudget(id);
      setConfirmDeleteId(null);
      await onReload();
    } catch (err) {
      setError(err instanceof Error ? err.message : t('notify.deleteFailed'));
    }
  };

  const parsedLimit = Number(limitInput);
  const convertedPreview =
    metric === 'cost' && currency !== 'USD' && Number.isFinite(parsedLimit) && parsedLimit > 0
      ? formatCost(parsedLimit)
      : null;

  return (
    <div className="space-y-3">
      <div className="flex items-center justify-end">
        {!formOpen && (
          <Button type="button" size="sm" onClick={openCreate} className="gap-1.5">
            <Plus className="h-3.5 w-3.5" />
            <span>{t('budget.add')}</span>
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
            {editing ? t('budget.edit') : t('budget.add')}
          </div>

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <label className="space-y-1">
              <span className="text-xs font-medium text-muted-foreground">{t('budget.name')}</span>
              <Input
                required
                maxLength={64}
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder={t('budget.namePlaceholder')}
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
              <span className="block text-xs font-medium text-muted-foreground">{t('budget.metric')}</span>
              <Select
                wrapperClassName="w-full"
                className="w-full"
                value={metric}
                onValueChange={(v) => setMetric(v as BudgetMetric)}
                options={[
                  { value: 'cost', label: t('budget.metricCost') },
                  { value: 'tokens', label: t('budget.metricTokens') },
                ]}
              />
            </div>

            <div className="space-y-1">
              <span className="block text-xs font-medium text-muted-foreground">{t('budget.period')}</span>
              <Select
                wrapperClassName="w-full"
                className="w-full"
                value={period}
                onValueChange={(v) => setPeriod(v as BudgetPeriod)}
                options={[
                  { value: 'day', label: t('budget.periodDay') },
                  { value: 'week', label: t('budget.periodWeek') },
                  { value: 'month', label: t('budget.periodMonth') },
                ]}
              />
            </div>

            <label className="space-y-1">
              <span className="text-xs font-medium text-muted-foreground">{t('budget.limit')}</span>
              <Input
                type="number"
                required
                min={metric === 'tokens' ? 1 : 0.01}
                step={metric === 'tokens' ? 1 : 'any'}
                value={limitInput}
                onChange={(e) => setLimitInput(e.target.value)}
              />
              <p className="text-[11px] text-muted-foreground">
                {metric === 'cost'
                  ? convertedPreview
                    ? t('budget.limitCostHint', { converted: convertedPreview })
                    : 'USD'
                  : t('budget.limitTokensHint')}
              </p>
            </label>

            <label className="space-y-1">
              <span className="text-xs font-medium text-muted-foreground">
                {t('budget.thresholds')}
              </span>
              <Input
                required
                value={thresholdsInput}
                onChange={(e) => setThresholdsInput(e.target.value)}
                placeholder="80, 100"
              />
              <p className="text-[11px] text-muted-foreground">{t('budget.thresholdsHint')}</p>
            </label>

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
                {t('budget.locale')}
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

      {budgets.length === 0 && !formOpen ? (
        <div className="rounded-lg border border-dashed border-border px-4 py-6 text-center text-xs text-muted-foreground">
          {t('budget.empty')}
        </div>
      ) : (
        <div className="space-y-2">
          {budgets.map((b) => (
            <div
              key={b.id}
              className="rounded-lg border border-border bg-card px-3.5 py-2.5 text-xs"
            >
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="min-w-0 space-y-1">
                  <div className="flex flex-wrap items-center gap-1.5">
                    <span className="font-medium text-foreground">{b.name}</span>
                    <Badge variant="outline" className="text-[10px]">
                      {t(SCOPE_KEY[b.scope] ?? 'notify.scopePersonal')}
                      {b.scope === 'team' && b.team_group ? `: ${b.team_group}` : ''}
                    </Badge>
                    <Badge variant="outline" className="text-[10px]">
                      {t(PERIOD_KEY[b.period] ?? 'budget.periodMonth')}
                    </Badge>
                    <Badge variant="outline" className="text-[10px]">
                      {t(b.locale === 'en' ? 'notify.langBadgeEn' : 'notify.langBadgeZh')}
                    </Badge>
                    <Badge variant={b.enabled ? 'secondary' : 'outline'} className="text-[10px]">
                      {b.enabled ? t('notify.enabled') : t('notify.disabled')}
                    </Badge>
                  </div>
                  <div className="flex flex-wrap items-center gap-2 font-mono text-[11px] text-muted-foreground">
                    <span>
                      {b.metric === 'cost'
                        ? currency !== 'USD'
                          ? `${formatUSD(b.limit)} (~${formatCost(b.limit)})`
                          : formatUSD(b.limit)
                        : `${formatTokens(b.limit)} tokens`}
                    </span>
                    <span>·</span>
                    <span>{b.thresholds.map((v) => `${v}%`).join(' / ')}</span>
                    <span>·</span>
                    <span>{b.tz}</span>
                    <span>·</span>
                    <span>{t('notify.channelsLinked', { count: b.channel_ids.length })}</span>
                  </div>
                  {b.last_error && (
                    <div className="text-[11px] text-rose-600 dark:text-rose-400">
                      {b.last_error}
                    </div>
                  )}
                </div>

                <div className="flex shrink-0 items-center gap-1">
                  <Button
                    type="button"
                    size="sm"
                    variant="ghost"
                    onClick={() => handleToggleEnabled(b)}
                    className="h-7 px-2 text-[11px]"
                  >
                    {b.enabled ? t('notify.disable') : t('notify.enable')}
                  </Button>
                  <Button
                    type="button"
                    size="sm"
                    variant="ghost"
                    onClick={() => openEdit(b)}
                    aria-label={t('notify.edit')}
                    className="h-7 px-2"
                  >
                    <Pencil className="h-3.5 w-3.5" />
                  </Button>
                  {confirmDeleteId === b.id ? (
                    <Button
                      type="button"
                      size="sm"
                      variant="destructive"
                      onClick={() => handleDelete(b.id)}
                      className="h-7 px-2 text-[11px]"
                    >
                      {t('notify.confirmDelete')}
                    </Button>
                  ) : (
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      onClick={() => setConfirmDeleteId(b.id)}
                      aria-label={t('common.delete')}
                      className="h-7 px-2 text-destructive hover:text-destructive"
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                    </Button>
                  )}
                </div>
              </div>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}
