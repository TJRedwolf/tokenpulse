import * as React from 'react';
import { Monitor, Moon, Sun } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { useI18n, type TranslationKey } from '@/contexts/I18nContext';
import { browserTimeZone } from '@/lib/analyticsQuery';
import { profileCardKinds } from '@/lib/utils';
import type { ProfileCardQuery, ProfileCardTheme } from '@/types/api';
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
  const [kind, setKind] = React.useState<ProfileCardQuery['kind']>('stats');
  const close = () => { if (!saving) onOpenChange(false); };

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
            </div>
          </div>
          <TabsContent value="static">
            <div className="mb-2 flex gap-1" role="group" aria-label={translate('cards.static')}>
              {profileCardKinds.map((option) => (
                <Button key={option} size="sm" variant="ghost" aria-pressed={kind === option}
                  onClick={() => setKind(option)} className="aria-pressed:bg-muted aria-pressed:text-foreground">
                  {translate(`cards.${option}`)}
                </Button>
              ))}
            </div>
            <ProfileCardPreview kind={kind} theme={theme} locale={locale} tz={browserTimeZone()} download />
          </TabsContent>
          <ProfilePagePanel active={tab === 'page'} theme={theme} locale={locale} saving={saving} setSaving={setSaving} />
        </Tabs>
      </DialogContent>
    </Dialog>
  );
}
