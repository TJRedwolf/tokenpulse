import * as React from 'react';
import { Monitor, Moon, Sun } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { useI18n, type TranslationKey } from '@/contexts/I18nContext';
import { browserTimeZone } from '@/lib/analyticsQuery';
import { profileCardKinds, profileCardRanges } from '@/lib/utils';
import type { ProfileCardKind, ProfileCardRange, ProfileCardTheme } from '@/types/api';
import { ProfileCardPreview } from './ProfileCardPreview';
import { ProfilePagePanel } from './ProfilePagePanel';

const cardThemeOptions: readonly { value: ProfileCardTheme; label: TranslationKey; icon: typeof Monitor }[] = [
  { value: 'auto', label: 'app.themeAuto', icon: Monitor },
  { value: 'light', label: 'app.themeLight', icon: Sun },
  { value: 'dark', label: 'app.themeDark', icon: Moon },
];

export function ProfileCardsModal({ onOpenChange }: { onOpenChange: (open: boolean) => void }) {
  const { locale: dashboardLocale, t: translate } = useI18n();
  const [tab, setTab] = React.useState('static');
  const [saving, setSaving] = React.useState(false);
  const [locale, setLocale] = React.useState(dashboardLocale);
  const [theme, setTheme] = React.useState<ProfileCardTheme>('auto');
  const [hideBorder, setHideBorder] = React.useState(false);
  const [transparentBg, setTransparentBg] = React.useState(false);
  const [kind, setKind] = React.useState<ProfileCardKind>('stats');
  const [staticRange, setStaticRange] = React.useState<ProfileCardRange>('all');
  const [staticShowCost, setStaticShowCost] = React.useState(false);
  const close = () => { if (!saving) onOpenChange(false); };

  const isBreakdown = kind === 'tools' || kind === 'models';

  return (
    <Dialog open onOpenChange={close}>
      <DialogContent className="max-w-3xl p-4 sm:p-6" onClose={close}>
        <DialogHeader>
          <DialogTitle>{translate('cards.title')}</DialogTitle>
          <DialogDescription className="leading-relaxed">{translate('cards.scope')}</DialogDescription>
        </DialogHeader>
        <Tabs value={tab} onValueChange={setTab}>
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
              {kind === 'stats' && (
                <label className="flex cursor-pointer items-center gap-1.5 text-xs text-muted-foreground">
                  <input type="checkbox" className="size-3.5 accent-emerald-600" checked={staticShowCost}
                    onChange={(event) => setStaticShowCost(event.target.checked)} />
                  {translate('cards.showCost')}
                </label>
              )}
              {isBreakdown && (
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
            </div>
            <ProfileCardPreview
              kind={kind}
              theme={theme}
              locale={locale}
              tz={browserTimeZone()}
              range={isBreakdown ? staticRange : undefined}
              show_cost={kind === 'stats' && staticShowCost}
              hide_border={hideBorder}
              transparent_bg={transparentBg}
              download
            />
          </TabsContent>
          <ProfilePagePanel
            active={tab === 'page'}
            theme={theme}
            locale={locale}
            hide_border={hideBorder}
            transparent_bg={transparentBg}
            saving={saving}
            setSaving={setSaving}
          />
        </Tabs>
      </DialogContent>
    </Dialog>
  );
}
