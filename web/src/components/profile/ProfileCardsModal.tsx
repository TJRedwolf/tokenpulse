import * as React from 'react';
import { Moon, Sun } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { useI18n } from '@/contexts/I18nContext';
import { useTheme } from '@/contexts/ThemeContext';
import { browserTimeZone } from '@/lib/analyticsQuery';
import { profileCardKinds } from '@/lib/utils';
import type { ProfileCardQuery } from '@/types/api';
import { ProfileCardPreview } from './ProfileCardPreview';
import { ProfilePagePanel } from './ProfilePagePanel';

export function ProfileCardsModal({ onOpenChange }: { onOpenChange: (open: boolean) => void }) {
  const { locale: dashboardLocale, t: translate } = useI18n();
  const { theme: dashboardTheme } = useTheme();
  const [tab, setTab] = React.useState('static');
  const [saving, setSaving] = React.useState(false);
  const [locale, setLocale] = React.useState(dashboardLocale);
  const [theme, setTheme] = React.useState(dashboardTheme);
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
            <div className="flex gap-1.5">
              <Button size="sm" variant="outline" aria-label={translate('common.toggleLanguage')}
                onClick={() => setLocale(locale === 'zh' ? 'en' : 'zh')}>
                {locale === 'zh' ? '中文' : 'EN'}
              </Button>
              <Button size="sm" variant="outline" title={translate('common.toggleTheme')}
                aria-label={translate('common.toggleTheme')} aria-pressed={theme === 'dark'}
                onClick={() => setTheme(theme === 'dark' ? 'light' : 'dark')}>
                {theme === 'dark' ? <Moon className="size-3.5" /> : <Sun className="size-3.5" />}
                <span className="hidden sm:inline">{translate(theme === 'dark' ? 'app.themeDark' : 'app.themeLight')}</span>
              </Button>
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
