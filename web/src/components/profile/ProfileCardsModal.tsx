import * as React from 'react';
import { Monitor, Moon, Sun, X } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { useI18n, type TranslationKey } from '@/contexts/I18nContext';
import { browserTimeZone } from '@/lib/analyticsQuery';
import {
  cn,
  isValidHexAccent,
  normalizeHexAccent,
  profileBadgeMetrics,
  profileCardKinds,
  profileCardRanges,
  profileCardSkins,
} from '@/lib/utils';
import type {
  ProfileBadgeMetric,
  ProfileCardKind,
  ProfileCardRange,
  ProfileCardSkin,
  ProfileCardTheme,
} from '@/types/api';
import { ProfileCardPreview } from './ProfileCardPreview';
import { ProfilePagePanel, type PageAppearanceDefaults } from './ProfilePagePanel';

const cardThemeOptions: readonly { value: ProfileCardTheme; label: TranslationKey; icon: typeof Monitor }[] = [
  { value: 'auto', label: 'app.themeAuto', icon: Monitor },
  { value: 'light', label: 'app.themeLight', icon: Sun },
  { value: 'dark', label: 'app.themeDark', icon: Moon },
];

const skinSwatches: Record<ProfileCardSkin, [string, string]> = {
  default: ['#111113', '#10b981'],
  github: ['#0d1117', '#3fb950'],
  tokyo: ['#1a1b26', '#7aa2f7'],
  dracula: ['#282a36', '#bd93f9'],
  nord: ['#2e3440', '#88c0d0'],
  catppuccin: ['#1e1e2e', '#94e2d5'],
};

const accentPresets = ['10b981', '3b82f6', '8b5cf6', 'f59e0b', 'ec4899'] as const;

export function ProfileCardsModal({ onOpenChange }: { onOpenChange: (open: boolean) => void }) {
  const { locale: dashboardLocale, t: translate } = useI18n();
  const [tab, setTab] = React.useState('static');
  const [saving, setSaving] = React.useState(false);
  const [locale, setLocale] = React.useState(dashboardLocale);
  const [theme, setTheme] = React.useState<ProfileCardTheme>('auto');
  const [skin, setSkin] = React.useState<ProfileCardSkin>('default');
  const [accentInput, setAccentInput] = React.useState('');
  const [compact, setCompact] = React.useState(false);
  const [hideBorder, setHideBorder] = React.useState(false);
  const [transparentBg, setTransparentBg] = React.useState(false);
  const [kind, setKind] = React.useState<ProfileCardKind>('overview');
  const [staticRange, setStaticRange] = React.useState<ProfileCardRange>('all');
  const [staticShowCost, setStaticShowCost] = React.useState(false);
  const [badgeMetric, setBadgeMetric] = React.useState<ProfileBadgeMetric>('tokens');
  const close = () => { if (!saving) onOpenChange(false); };

  const validAccent = isValidHexAccent(accentInput);
  const normalizedAccent = normalizeHexAccent(accentInput) || undefined;
  const supportsRange = kind === 'overview' || kind === 'tools' || kind === 'models';
  const supportsCost = kind === 'overview' || kind === 'stats';

  const syncAppearanceFromPage = React.useCallback((defaults: PageAppearanceDefaults) => {
    setTheme(defaults.theme);
    setSkin(defaults.skin);
    setAccentInput(defaults.accent);
    setCompact(defaults.compact);
    setHideBorder(defaults.hide_border);
    setTransparentBg(defaults.transparent_bg);
  }, []);

  return (
    <Dialog open onOpenChange={close}>
      <DialogContent className="max-h-[92vh] max-w-3xl p-4 sm:p-5" onClose={close}>
        <DialogHeader className="mb-3 space-y-1">
          <DialogTitle>{translate('cards.title')}</DialogTitle>
          <DialogDescription className="leading-relaxed">{translate('cards.scope')}</DialogDescription>
        </DialogHeader>
        <Tabs value={tab} onValueChange={setTab}>
          <div className="space-y-2">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <TabsList aria-label={translate('cards.title')}>
                <TabsTrigger value="static" disabled={saving}>{translate('cards.static')}</TabsTrigger>
                <TabsTrigger value="page" disabled={saving}>{translate('page.tab')}</TabsTrigger>
              </TabsList>
              <div className="flex flex-wrap items-center gap-1.5">
                <Button size="sm" variant="outline" aria-label={translate('common.toggleLanguage')}
                  onClick={() => setLocale(locale === 'zh' ? 'en' : 'zh')}>
                  {locale === 'zh' ? '中文' : 'EN'}
                </Button>
                <div className="inline-flex rounded-md border border-border bg-background p-0.5" role="group" aria-label={translate('common.toggleTheme')}>
                  {cardThemeOptions.map(({ value, label, icon: Icon }) => (
                    <Button key={value} size="sm" variant="ghost" aria-pressed={theme === value}
                      title={translate(label)}
                      className="h-7 gap-1 px-2 text-xs aria-pressed:bg-muted aria-pressed:text-foreground"
                      onClick={() => setTheme(value)}>
                      <Icon className="size-3.5" />
                      <span className="hidden sm:inline">{translate(label)}</span>
                    </Button>
                  ))}
                </div>
                <Button size="sm" variant="outline" aria-pressed={compact}
                  className="h-8 px-2 text-xs aria-pressed:border-primary aria-pressed:bg-muted aria-pressed:text-foreground"
                  onClick={() => setCompact((value) => !value)}>
                  {translate('cards.compact')}
                </Button>
                <Button size="sm" variant="outline" aria-pressed={hideBorder}
                  className="h-8 px-2 text-xs aria-pressed:border-primary aria-pressed:bg-muted aria-pressed:text-foreground"
                  onClick={() => setHideBorder((value) => !value)}>
                  {translate('cards.hideBorder')}
                </Button>
                <Button size="sm" variant="outline" aria-pressed={transparentBg}
                  className="h-8 px-2 text-xs aria-pressed:border-primary aria-pressed:bg-muted aria-pressed:text-foreground"
                  onClick={() => setTransparentBg((value) => !value)}>
                  {translate('cards.transparentBg')}
                </Button>
              </div>
            </div>

            <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border/70 bg-muted/35 px-2.5 py-2 text-xs">
              <div className="flex flex-wrap items-center gap-1" role="group" aria-label={translate('cards.skin')}>
                <span className="mr-1 font-medium text-muted-foreground">{translate('cards.skin')}</span>
                {profileCardSkins.map((item) => {
                  const [bgDot, accentDot] = skinSwatches[item];
                  return (
                    <Button
                      key={item}
                      type="button"
                      size="sm"
                      variant="ghost"
                      aria-pressed={skin === item}
                      onClick={() => setSkin(item)}
                      className="h-7 gap-1.5 px-2 text-xs aria-pressed:bg-background aria-pressed:text-foreground aria-pressed:shadow-xs"
                    >
                      <span
                        aria-hidden="true"
                        className="inline-flex size-3 overflow-hidden rounded-full border border-border/80"
                        style={{ background: `linear-gradient(135deg, ${bgDot} 50%, ${accentDot} 50%)` }}
                      />
                      {translate(`cards.skin.${item}`)}
                    </Button>
                  );
                })}
              </div>
              <div className="flex flex-wrap items-center gap-1.5">
                <span className="font-medium text-muted-foreground">{translate('cards.accent')}</span>
                <div className="flex items-center gap-1">
                  {accentPresets.map((hex) => (
                    <button
                      key={hex}
                      type="button"
                      aria-label={`#${hex}`}
                      aria-pressed={normalizedAccent === hex}
                      onClick={() => setAccentInput((curr) => (normalizeHexAccent(curr) === hex ? '' : hex))}
                      className={cn(
                        'size-4 rounded-full border border-black/15 transition-transform hover:scale-110',
                        normalizedAccent === hex && 'ring-2 ring-primary ring-offset-1 ring-offset-background'
                      )}
                      style={{ backgroundColor: `#${hex}` }}
                    />
                  ))}
                </div>
                <div className="relative flex items-center">
                  <span className="pointer-events-none absolute left-2 font-mono text-[11px] text-muted-foreground">#</span>
                  <input
                    type="text"
                    value={accentInput.replace(/^#/, '')}
                    maxLength={6}
                    spellCheck={false}
                    autoCapitalize="none"
                    placeholder="auto"
                    aria-label={translate('cards.accent')}
                    aria-invalid={!validAccent}
                    onChange={(event) => setAccentInput(event.target.value.replace(/[^0-9a-fA-F]/g, '').slice(0, 6))}
                    className={cn(
                      'h-7 w-[74px] rounded-md border bg-background pl-5 pr-5 font-mono text-[11px] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary/40',
                      validAccent ? 'border-border' : 'border-destructive'
                    )}
                  />
                  {accentInput && (
                    <button
                      type="button"
                      title={translate('cards.accentReset')}
                      aria-label={translate('cards.accentReset')}
                      onClick={() => setAccentInput('')}
                      className="absolute right-1 rounded p-0.5 text-muted-foreground hover:text-foreground"
                    >
                      <X className="size-3" />
                    </button>
                  )}
                </div>
              </div>
            </div>
            {!validAccent && <p className="text-[11px] text-destructive">{translate('cards.accentInvalid')}</p>}
          </div>

          <TabsContent value="static">
            <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
              <div className="flex flex-wrap gap-1" role="group" aria-label={translate('cards.static')}>
                {profileCardKinds.map((option) => (
                  <Button key={option} size="sm" variant="ghost" aria-pressed={kind === option}
                    onClick={() => setKind(option)} className="aria-pressed:bg-muted aria-pressed:text-foreground">
                    {translate(`cards.${option}`)}
                  </Button>
                ))}
              </div>
              <div className="flex flex-wrap items-center gap-2">
                {supportsCost && (
                  <label className="flex cursor-pointer items-center gap-1.5 text-xs text-muted-foreground">
                    <input type="checkbox" className="size-3.5 accent-emerald-600" checked={staticShowCost}
                      onChange={(event) => setStaticShowCost(event.target.checked)} />
                    {translate('cards.showCost')}
                  </label>
                )}
                {supportsRange && (
                  <div className="inline-flex rounded-md border border-border bg-background p-0.5" role="group" aria-label={translate('cards.range')}>
                    {profileCardRanges.map((period) => (
                      <Button key={period} size="sm" variant="ghost" aria-pressed={staticRange === period}
                        className="h-7 px-2 text-xs aria-pressed:bg-muted aria-pressed:text-foreground"
                        onClick={() => setStaticRange(period)}>
                        {translate(`cards.range.${period}`)}
                      </Button>
                    ))}
                  </div>
                )}
                {kind === 'badge' && (
                  <div className="inline-flex rounded-md border border-border bg-background p-0.5" role="group" aria-label={translate('cards.metric')}>
                    {profileBadgeMetrics.map((metricOpt) => (
                      <Button key={metricOpt} size="sm" variant="ghost" aria-pressed={badgeMetric === metricOpt}
                        className="h-7 px-2 text-xs aria-pressed:bg-muted aria-pressed:text-foreground"
                        onClick={() => setBadgeMetric(metricOpt)}>
                        {translate(`cards.metric.${metricOpt}`)}
                      </Button>
                    ))}
                  </div>
                )}
              </div>
            </div>
            <ProfileCardPreview
              kind={kind}
              theme={theme}
              locale={locale}
              tz={browserTimeZone()}
              skin={skin}
              accent={normalizedAccent}
              compact={compact}
              metric={kind === 'badge' ? badgeMetric : undefined}
              range={supportsRange ? staticRange : undefined}
              show_cost={supportsCost && staticShowCost}
              hide_border={hideBorder}
              transparent_bg={transparentBg}
              download
            />
          </TabsContent>
          <ProfilePagePanel
            active={tab === 'page'}
            theme={theme}
            locale={locale}
            skin={skin}
            accent={normalizedAccent}
            validAccent={validAccent}
            compact={compact}
            hide_border={hideBorder}
            transparent_bg={transparentBg}
            saving={saving}
            setSaving={setSaving}
            onSyncAppearance={syncAppearanceFromPage}
          />
        </Tabs>
      </DialogContent>
    </Dialog>
  );
}
