import * as React from 'react';
import { Check, Copy, ExternalLink, Globe, Lock } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { SmoothDisclosure } from '@/components/ui/smooth-height';
import { TabsContent } from '@/components/ui/tabs';
import { useAuth } from '@/contexts/AuthContext';
import { useI18n, type TranslationKey } from '@/contexts/I18nContext';
import { useTheme } from '@/contexts/ThemeContext';
import { browserTimeZone, queryInZone } from '@/lib/analyticsQuery';
import { ApiError, fetchProfilePage, getStoredToken, publishProfilePage, unpublishProfilePage } from '@/lib/api';
import { copyTextToClipboard } from '@/lib/clipboard';
import {
  cn,
  defaultProfileBadgeMetrics,
  formatProfileWebsiteLabel,
  isValidProfileWebsite,
  normalizeBadgeMetrics,
  normalizeHexAccent,
  profileBadgeMetrics,
  profileCardKinds,
  profileCardRanges,
  profileCardSkins,
  profileShareLinks,
  profileUsername,
} from '@/lib/utils';
import type {
  ProfileBadgeMetric,
  ProfileCardQuery,
  ProfileCardSkin,
  ProfileCardTheme,
  ProfilePageSettings,
} from '@/types/api';
import { ProfileCardPreview } from './ProfileCardPreview';

export interface PageAppearanceDefaults {
  theme: ProfileCardTheme;
  skin: ProfileCardSkin;
  accent: string;
  compact: boolean;
  hide_border: boolean;
  transparent_bg: boolean;
}

type Appearance = Pick<
  ProfileCardQuery,
  'locale' | 'theme' | 'skin' | 'accent' | 'compact' | 'hide_border' | 'transparent_bg'
>;

interface PanelProps extends Appearance {
  active: boolean;
  validAccent: boolean;
  saving: boolean;
  setSaving: (value: boolean) => void;
  onSyncAppearance: (defaults: PageAppearanceDefaults) => void;
}

const zones = (Intl as { supportedValuesOf?: (key: 'timeZone') => string[] }).supportedValuesOf?.('timeZone') ?? [];

function isCardSkin(value: string | undefined): value is ProfileCardSkin {
  return Boolean(value && (profileCardSkins as readonly string[]).includes(value));
}

function normalizeTheme(value: string | undefined): ProfileCardTheme {
  return value === 'light' || value === 'dark' ? value : 'auto';
}

function normalizeSkin(value: string | undefined): ProfileCardSkin {
  return isCardSkin(value) ? value : 'default';
}

function normalizeProfilePage(page: ProfilePageSettings): ProfilePageSettings {
  const badge = Boolean(page.badge);
  const metrics = badge
    ? normalizeBadgeMetrics(page.badge_metrics)
    : [];
  return {
    enabled: Boolean(page.enabled),
    username: page.username ?? '',
    nickname: page.nickname ?? '',
    bio: page.bio ?? '',
    website: page.website ?? '',
    tz: page.tz || browserTimeZone(),
    overview: Boolean(page.overview),
    stats: Boolean(page.stats),
    heatmap: Boolean(page.heatmap),
    tools: Boolean(page.tools),
    models: Boolean(page.models),
    trend: Boolean(page.trend),
    badge,
    badge_metrics: badge ? (metrics.length ? metrics : [...defaultProfileBadgeMetrics]) : [],
    breakdown_range: page.breakdown_range === '365d' || page.breakdown_range === '30d' ? page.breakdown_range : 'all',
    show_cost: Boolean(page.show_cost),
    theme: normalizeTheme(page.theme),
    skin: normalizeSkin(page.skin),
    accent: normalizeHexAccent(page.accent ?? ''),
    compact: Boolean(page.compact),
    hide_border: Boolean(page.hide_border),
    transparent_bg: Boolean(page.transparent_bg),
  };
}

function serializePageForCompare(page: ProfilePageSettings, resolvedTz: string): string {
  const badge = Boolean(page.badge);
  return JSON.stringify({
    enabled: Boolean(page.enabled),
    username: page.username,
    nickname: page.nickname.trim(),
    bio: page.bio.trim(),
    website: page.website.trim(),
    tz: resolvedTz,
    overview: Boolean(page.overview),
    stats: Boolean(page.stats),
    heatmap: Boolean(page.heatmap),
    tools: Boolean(page.tools),
    models: Boolean(page.models),
    trend: Boolean(page.trend),
    badge,
    badge_metrics: badge ? normalizeBadgeMetrics(page.badge_metrics) : [],
    breakdown_range: page.breakdown_range,
    show_cost: Boolean(page.show_cost),
    theme: normalizeTheme(page.theme),
    skin: normalizeSkin(page.skin),
    accent: normalizeHexAccent(page.accent ?? ''),
    compact: Boolean(page.compact),
    hide_border: Boolean(page.hide_border),
    transparent_bg: Boolean(page.transparent_bg),
  });
}

export function ProfilePagePanel({
  active,
  locale,
  theme,
  skin,
  accent,
  validAccent,
  compact,
  hide_border,
  transparent_bg,
  saving,
  setSaving,
  onSyncAppearance,
}: PanelProps) {
  const { t: translate } = useI18n();
  const { theme: appTheme } = useTheme();
  const { token } = useAuth();
  const zoneList = React.useId();
  const [saved, setSaved] = React.useState<ProfilePageSettings>();
  const [draft, setDraft] = React.useState<ProfilePageSettings>();
  const [error, setError] = React.useState<TranslationKey>();
  const [confirming, setConfirming] = React.useState(false);
  const [previews, setPreviews] = React.useState<Record<string, boolean>>({});
  const previewDark = theme === 'dark' || (theme === 'auto' && appTheme === 'dark');

  const onReadyChange = React.useCallback((key: string, ready: boolean) => {
    setPreviews((current) => (current[key] === ready ? current : { ...current, [key]: ready }));
    if (!ready) setConfirming(false);
  }, []);

  // Load saved profile settings once when opening Public profile tab.
  React.useEffect(() => {
    if (!active) setConfirming(false);
    if (!active || saved || error) return;
    const controller = new AbortController();
    fetchProfilePage(controller.signal).then((page) => {
      if (controller.signal.aborted) return;
      const settings = normalizeProfilePage(page);
      setSaved(settings);
      if (settings.enabled) {
        setDraft(settings);
        onSyncAppearance({
          theme: normalizeTheme(settings.theme),
          skin: normalizeSkin(settings.skin),
          accent: settings.accent ?? '',
          compact: Boolean(settings.compact),
          hide_border: Boolean(settings.hide_border),
          transparent_bg: Boolean(settings.transparent_bg),
        });
      } else {
        setDraft({
          ...settings,
          theme,
          skin: skin ?? 'default',
          accent: accent ?? '',
          compact: Boolean(compact),
          hide_border: Boolean(hide_border),
          transparent_bg: Boolean(transparent_bg),
        });
      }
    }).catch(() => {
      if (!controller.signal.aborted) setError('page.loadFailed');
    });
    return () => controller.abort();
  }, [active, saved, error, onSyncAppearance, theme, skin, accent, compact, hide_border, transparent_bg]);

  // Keep draft appearance fields synced whenever user adjusts the top toolbar while on Public profile tab.
  React.useEffect(() => {
    if (!active) return;
    const nextSkin = skin ?? 'default';
    const nextAccent = accent ?? '';
    const nextCompact = Boolean(compact);
    const nextHideBorder = Boolean(hide_border);
    const nextTransparentBg = Boolean(transparent_bg);
    setDraft((current) => {
      if (!current) return current;
      if (
        normalizeTheme(current.theme) === theme &&
        normalizeSkin(current.skin) === nextSkin &&
        (current.accent ?? '') === nextAccent &&
        Boolean(current.compact) === nextCompact &&
        Boolean(current.hide_border) === nextHideBorder &&
        Boolean(current.transparent_bg) === nextTransparentBg
      ) {
        return current;
      }
      setConfirming(false);
      return {
        ...current,
        theme,
        skin: nextSkin,
        accent: nextAccent,
        compact: nextCompact,
        hide_border: nextHideBorder,
        transparent_bg: nextTransparentBg,
      };
    });
  }, [active, theme, skin, accent, compact, hide_border, transparent_bg]);

  if (!active) return null;
  if (!saved || !draft) return (
    <TabsContent value="page" className="py-6 text-center text-xs">
      {error ? (
        <div role="alert" className="space-y-2">
          <p>{translate(error)}</p>
          <Button size="sm" variant="outline" onClick={() => setError(undefined)}>{translate('errorBoundary.retry')}</Button>
        </div>
      ) : <p role="status">{translate('page.loading')}</p>}
    </TabsContent>
  );

  const validUsername = profileUsername.test(draft.username);
  const validWebsite = isValidProfileWebsite(draft.website);
  const tz = queryInZone({ range: 'all' }, draft.tz.trim())?.tz ?? '';
  const selectedBadgeMetrics = draft.badge ? normalizeBadgeMetrics(draft.badge_metrics) : [];
  const validBadges = !draft.badge || selectedBadgeMetrics.length > 0;
  const hasAnyCard = profileCardKinds.some((kind) => draft[kind]);
  const hasBreakdown = draft.overview || draft.tools || draft.models;
  const hasCostCard = draft.stats || draft.overview;

  const fullWidthKinds = profileCardKinds.filter((k) => k !== 'badge');
  const requiredPreviewKeys: string[] = [
    ...selectedBadgeMetrics.map((m) => `badge:${m}`),
    ...fullWidthKinds.filter((k) => draft[k]),
  ];
  const allPreviewsReady = requiredPreviewKeys.every((key) => previews[key]);
  const canPublish = validUsername && validWebsite && validAccent && validBadges && Boolean(tz) && hasAnyCard && allPreviewsReady;
  const renamed = saved.username && saved.username !== draft.username;
  const savedTz = queryInZone({ range: 'all' }, saved.tz.trim())?.tz ?? saved.tz.trim();
  const changed = serializePageForCompare(saved, savedTz) !== serializePageForCompare(draft, tz || draft.tz.trim());

  function edit(change: Partial<ProfilePageSettings>) {
    setDraft((current) => current && { ...current, ...change });
    setConfirming(false);
    setError(undefined);
  }

  function toggleBadgeCard(checked: boolean) {
    if (checked) {
      const current = normalizeBadgeMetrics(draft?.badge_metrics);
      edit({ badge: true, badge_metrics: current.length ? current : [...defaultProfileBadgeMetrics] });
    } else {
      edit({ badge: false });
    }
  }

  function toggleBadgeMetric(metric: ProfileBadgeMetric, checked: boolean) {
    const current = new Set(normalizeBadgeMetrics(draft?.badge_metrics));
    if (checked) {
      current.add(metric);
    } else {
      current.delete(metric);
    }
    const next = profileBadgeMetrics.filter((item) => current.has(item));
    edit({ badge_metrics: next });
  }

  async function save(publish: boolean) {
    if (saving || !draft || (publish && (!canPublish || !confirming))) return;
    setConfirming(false);
    setError(undefined);
    setSaving(true);
    try {
      if (!token || getStoredToken() !== token) throw new Error('Session changed');
      const result = publish
        ? await publishProfilePage({
          ...draft,
          nickname: draft.nickname.trim(),
          bio: draft.bio.trim(),
          website: draft.website.trim(),
          tz,
          badge_metrics: draft.badge ? selectedBadgeMetrics : undefined,
          theme: normalizeTheme(draft.theme) === 'auto' ? '' : normalizeTheme(draft.theme),
          skin: normalizeSkin(draft.skin) === 'default' ? '' : normalizeSkin(draft.skin),
          accent: normalizeHexAccent(draft.accent ?? ''),
          compact: Boolean(draft.compact),
          hide_border: Boolean(draft.hide_border),
          transparent_bg: Boolean(draft.transparent_bg),
        })
        : await unpublishProfilePage();
      const settings = normalizeProfilePage(result);
      setSaved(settings);
      setDraft(settings);
      onSyncAppearance({
        theme: normalizeTheme(settings.theme),
        skin: normalizeSkin(settings.skin),
        accent: settings.accent ?? '',
        compact: Boolean(settings.compact),
        hide_border: Boolean(settings.hide_border),
        transparent_bg: Boolean(settings.transparent_bg),
      });
    } catch (reason) {
      if (reason instanceof ApiError && reason.status === 409) setError('page.taken');
      else if (reason instanceof ApiError && reason.status === 400) setError('page.invalid');
      else setError('page.saveFailed');
    } finally {
      setSaving(false);
    }
  }

  return (
    <TabsContent value="page" className="space-y-3 text-xs leading-relaxed">
      <div className="flex flex-wrap items-center justify-between gap-2 border-t border-border pt-3">
        <p role="status" className={cn('flex items-center gap-1.5 font-medium', saved.enabled && 'text-emerald-700 dark:text-emerald-400')}>
          {saved.enabled ? <Globe className="size-3.5" /> : <Lock className="size-3.5" />}
          {translate(saved.enabled ? 'page.public' : 'page.private')}
          {saved.enabled && changed && <span className="text-muted-foreground">· {translate('page.unsaved')}</span>}
        </p>
        {saved.enabled && (
          <Button size="sm" variant="outline" disabled={saving} className="text-destructive" onClick={() => save(false)}>
            {translate('page.revoke')}
          </Button>
        )}
      </div>
      {saved.enabled && (
        <PublishedLinks
          key={`${saved.username}:${saved.overview}:${saved.stats}:${saved.heatmap}:${saved.trend}:${saved.tools}:${saved.models}:${saved.badge}:${(saved.badge_metrics ?? []).join(',')}:${locale}:${theme}:${skin ?? ''}:${accent ?? ''}:${compact ? 1 : 0}:${hide_border ? 1 : 0}:${transparent_bg ? 1 : 0}`}
          page={saved}
          locale={locale}
          theme={theme}
          skin={skin}
          accent={accent}
          compact={compact}
          hide_border={hide_border}
          transparent_bg={transparent_bg}
        />
      )}
      <div className="grid items-start gap-4 sm:grid-cols-[minmax(0,4fr)_minmax(0,5fr)]">
        <fieldset disabled={saving} className="min-w-0 space-y-3 sm:sticky sm:top-0">
          <label className="block space-y-1">
            <span className="font-medium">{translate('page.address')}</span>
            <span className="flex items-center gap-2 font-mono">/u/
              <Input value={draft.username} maxLength={32} autoCapitalize="none" autoComplete="off" spellCheck={false}
                className="min-w-0" aria-invalid={Boolean(draft.username) && !validUsername}
                onChange={(event) => edit({ username: event.target.value })} />
            </span>
            <span className={cn('block text-[11px]', draft.username && !validUsername ? 'text-destructive' : 'text-muted-foreground')}>
              {translate('page.usernameHint')}
            </span>
          </label>
          {renamed && <p className="text-amber-700 dark:text-amber-400">{translate('page.renameWarning')}</p>}
          <label className="block space-y-1">
            <span className="font-medium">{translate('page.nickname')}</span>
            <Input autoComplete="off" value={draft.nickname} maxLength={40} onChange={(event) => edit({ nickname: event.target.value })} />
          </label>
          <label className="block space-y-1">
            <span className="font-medium">{translate('page.bio')}</span>
            <textarea rows={2} autoComplete="off" maxLength={160} value={draft.bio} onChange={(event) => edit({ bio: event.target.value })}
              className="block w-full resize-y rounded-md border border-border bg-background px-3 py-2 text-sm shadow-xs focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary/40" />
          </label>
          <label className="block space-y-1">
            <span className="font-medium">{translate('page.website')}</span>
            <Input type="url" autoComplete="off" spellCheck={false} maxLength={200}
              placeholder="https://github.com/username"
              value={draft.website} aria-invalid={Boolean(draft.website.trim()) && !validWebsite}
              onChange={(event) => edit({ website: event.target.value })} />
            {draft.website.trim() && !validWebsite && (
              <span className="block text-[11px] text-destructive">{translate('page.websiteHint')}</span>
            )}
          </label>
          <label className="block space-y-1">
            <span className="font-medium">{translate('page.zone')}</span>
            <Input value={draft.tz} maxLength={64} list={zoneList} autoComplete="off" spellCheck={false}
              aria-invalid={!tz} onChange={(event) => edit({ tz: event.target.value })} />
            <datalist id={zoneList}>
              <option value="UTC" />
              {zones.map((zone) => <option key={zone} value={zone} />)}
            </datalist>
            {!tz && <span className="text-destructive">{translate('page.zoneHint')}</span>}
          </label>
          <fieldset>
            <legend className="mb-1 font-medium">{translate('page.cards')}</legend>
            <div className="flex flex-wrap gap-x-4 gap-y-1.5">
              {profileCardKinds.map((kind) => (
                <label key={kind} className="flex cursor-pointer items-center gap-1.5 py-0.5">
                  <input
                    type="checkbox"
                    className="size-4 accent-emerald-600"
                    checked={draft[kind]}
                    onChange={(event) => (kind === 'badge' ? toggleBadgeCard(event.target.checked) : edit({ [kind]: event.target.checked }))}
                  />
                  {translate(`cards.${kind}`)}
                </label>
              ))}
            </div>
          </fieldset>
          {draft.badge && (
            <fieldset className="space-y-1 rounded-md border border-border/80 bg-muted/40 p-2">
              <legend className="font-medium">{translate('page.badgeMetrics')}</legend>
              <div className="flex flex-wrap gap-x-3 gap-y-1">
                {profileBadgeMetrics.map((metricOpt) => (
                  <label key={metricOpt} className="flex cursor-pointer items-center gap-1.5 py-0.5">
                    <input
                      type="checkbox"
                      className="size-3.5 accent-emerald-600"
                      checked={selectedBadgeMetrics.includes(metricOpt)}
                      onChange={(event) => toggleBadgeMetric(metricOpt, event.target.checked)}
                    />
                    {translate(`cards.metric.${metricOpt}`)}
                  </label>
                ))}
              </div>
              {!validBadges && (
                <p className="text-[11px] text-destructive">{translate('page.badgeMetricsHint')}</p>
              )}
            </fieldset>
          )}
          {hasBreakdown && (
            <div className="space-y-1">
              <span className="block font-medium">{translate('page.breakdownRange')}</span>
              <div className="inline-flex rounded-md border border-border bg-background p-0.5" role="group" aria-label={translate('page.breakdownRange')}>
                {profileCardRanges.map((period) => (
                  <Button key={period} type="button" size="sm" variant="ghost" aria-pressed={draft.breakdown_range === period}
                    className="h-7 px-2 text-xs aria-pressed:bg-muted aria-pressed:text-foreground"
                    onClick={() => edit({ breakdown_range: period })}>
                    {translate(`cards.range.${period}`)}
                  </Button>
                ))}
              </div>
            </div>
          )}
          {hasCostCard && (
            <div className="space-y-1 rounded-md border border-border/80 bg-muted/40 p-2">
              <label className="flex cursor-pointer items-center gap-1.5 font-medium">
                <input type="checkbox" className="size-4 accent-emerald-600" checked={draft.show_cost}
                  onChange={(event) => edit({ show_cost: event.target.checked })} />
                {translate('page.showCost')}
              </label>
              <p className={cn('text-[11px]', draft.show_cost ? 'text-amber-700 dark:text-amber-400' : 'text-muted-foreground')}>
                {translate('page.showCostHint')}
              </p>
            </div>
          )}
        </fieldset>
        <section className="min-w-0 space-y-1">
          <h3 className="font-medium">{translate('page.preview')}</h3>
          <div className={cn('space-y-3 rounded-xl border border-border p-3',
            previewDark ? 'bg-zinc-950 text-zinc-100' : 'bg-zinc-50 text-zinc-900')}>
            <div className="wrap-anywhere">
              <h4 className="text-base font-semibold"><bdi>{draft.nickname.trim() || `@${draft.username || '…'}`}</bdi></h4>
              {draft.nickname.trim() && <p className="opacity-70">@{draft.username || '…'}</p>}
              {draft.bio.trim() && <p dir="auto" className="mt-1 whitespace-pre-wrap">{draft.bio.trim()}</p>}
              {draft.website.trim() && validWebsite && (
                <p className="mt-1 truncate text-[11px] underline underline-offset-4 opacity-75">
                  {formatProfileWebsiteLabel(draft.website)}
                </p>
              )}
            </div>
            {!hasAnyCard && <p className="py-8 text-center opacity-70">{translate('page.selectCards')}</p>}
            {tz && draft.badge && selectedBadgeMetrics.length > 0 && (
              <div className="flex flex-wrap items-center gap-2">
                {selectedBadgeMetrics.map((metricOpt) => (
                  <ProfileCardPreview
                    key={`badge:${metricOpt}`}
                    previewKey={`badge:${metricOpt}`}
                    kind="badge"
                    theme={theme}
                    locale={locale}
                    tz={tz}
                    skin={skin}
                    accent={accent}
                    compact={compact}
                    metric={metricOpt}
                    hide_border={hide_border}
                    transparent_bg={transparent_bg}
                    onReadyChange={onReadyChange}
                  />
                ))}
              </div>
            )}
            {tz && fullWidthKinds.map((kind) => draft[kind] && (
              <ProfileCardPreview
                key={kind}
                previewKey={kind}
                kind={kind}
                theme={theme}
                locale={locale}
                tz={tz}
                skin={skin}
                accent={accent}
                compact={compact}
                range={kind === 'tools' || kind === 'models' || kind === 'overview' ? draft.breakdown_range : undefined}
                show_cost={(kind === 'stats' || kind === 'overview') && draft.show_cost}
                hide_border={hide_border}
                transparent_bg={transparent_bg}
                onReadyChange={onReadyChange}
              />
            ))}
          </div>
          <p className="text-[11px] text-muted-foreground">{translate('page.appearance')}</p>
        </section>
      </div>
      <div className="sticky -bottom-4 -mx-4 mt-4 space-y-2 border-t border-border bg-card/95 px-4 py-3 backdrop-blur-sm sm:-bottom-6 sm:-mx-6 sm:px-6">
        <p className="text-muted-foreground">{translate('page.privacy')}</p>
        {error && <p role="alert" className="text-destructive">{translate(error)}</p>}
        {confirming ? (
          <div className="flex flex-wrap items-center justify-end gap-2">
            <span className={cn('mr-auto font-medium', hasCostCard && draft.show_cost && 'text-amber-700 dark:text-amber-400')}>
              {translate(hasCostCard && draft.show_cost ? 'page.confirmAudienceWithCost' : 'page.confirmAudience')}
            </span>
            <Button size="sm" variant="outline" onClick={() => setConfirming(false)}>{translate('common.cancel')}</Button>
            <Button size="sm" disabled={saving || !canPublish} onClick={() => save(true)}>{translate('page.confirm')}</Button>
          </div>
        ) : (
          <div className="flex justify-end">
            <Button size="sm" disabled={saving || !canPublish || (saved.enabled && !changed)} onClick={() => setConfirming(true)}>
              {translate(saving ? 'common.saving' : saved.enabled ? 'page.update' : 'page.publish')}
            </Button>
          </div>
        )}
      </div>
    </TabsContent>
  );
}

function PublishedLinks({
  page,
  locale,
  theme,
  skin,
  accent,
  compact,
  hide_border,
  transparent_bg,
}: Appearance & { page: ProfilePageSettings }) {
  const { t: translate } = useI18n();
  const [copied, setCopied] = React.useState<string>();
  const [fallback, setFallback] = React.useState<string>();
  React.useEffect(() => {
    if (!copied) return;
    const timeout = window.setTimeout(() => setCopied(undefined), 1800);
    return () => window.clearTimeout(timeout);
  }, [copied]);
  const links = profileShareLinks(window.location.origin, page, {
    locale,
    theme,
    skin,
    accent,
    compact,
    hide_border,
    transparent_bg,
  });
  if (!links) return null;

  function copyButton(label: string, value: string) {
    return (
      <Button
        size="sm"
        variant="outline"
        className="shrink-0 whitespace-nowrap"
        onClick={async () => {
          const success = await copyTextToClipboard(value);
          setCopied(success ? value : undefined);
          setFallback(success ? undefined : value);
        }}
      >
        {copied === value ? <Check className="size-3.5 shrink-0" /> : <Copy className="size-3.5 shrink-0" />}
        {copied === value ? translate('common.copied') : label}
      </Button>
    );
  }

  return (
    <section className="space-y-2 rounded-lg bg-muted/60 p-3">
      <div className="flex flex-wrap items-center justify-between gap-1.5">
        <a href={links.link} target="_blank" rel="noopener noreferrer" className="inline-flex items-center gap-1 font-mono wrap-anywhere hover:underline">
          /u/{page.username}<ExternalLink className="size-3.5 shrink-0" />
        </a>
        {copyButton(translate('page.copyLink'), links.link)}
      </div>
      {links.cards.length > 0 && (
        <SmoothDisclosure
          summary={translate('page.embedCodes', { count: links.cards.length })}
          className="border-t border-border/60 pt-1.5"
          summaryClassName="select-none py-1 text-xs font-medium text-muted-foreground hover:text-foreground"
          contentClassName="pt-1.5"
        >
          <div className="space-y-2">
            {links.cards.map(({ kind, markdown, html }) => (
              <div key={kind} className="flex flex-wrap items-center justify-between gap-x-2 gap-y-1.5">
                <span className="min-w-0 flex flex-wrap items-center gap-1.5">
                  <span>{translate(`cards.${kind}`)}</span>
                  {kind === 'badge' && page.badge_metrics && page.badge_metrics.length > 0 && (
                    <span className="text-[11px] text-muted-foreground">
                      ({page.badge_metrics.map((m) => translate(`cards.metric.${m}`)).join(' / ')})
                    </span>
                  )}
                </span>
                <div className="flex shrink-0 items-center gap-1.5">
                  {copyButton('Markdown', markdown)}
                  {copyButton('GitHub / HTML', html)}
                </div>
              </div>
            ))}
          </div>
        </SmoothDisclosure>
      )}
      {fallback && (
        <label className="block">
          {translate('page.manualCopy')}
          <textarea readOnly className="w-full rounded-md bg-background p-2 font-mono" value={fallback} onFocus={(event) => event.target.select()} />
        </label>
      )}
    </section>
  );
}
