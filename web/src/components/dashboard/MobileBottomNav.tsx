import * as React from 'react';
import {
  ArrowUpCircle,
  BadgeDollarSign,
  Bell,
  ChartSpline,
  Coins,
  IdCard,
  Languages,
  LayoutDashboard,
  LogIn,
  LogOut,
  Moon,
  MoreHorizontal,
  Search,
  Server,
  Sun,
  Users,
  X,
} from 'lucide-react';
import { BrandLogo } from '@/components/ui/brand-logo';
import { useAuth } from '@/contexts/AuthContext';
import { useCurrency } from '@/contexts/CurrencyContext';
import { useI18n } from '@/contexts/I18nContext';
import { useTheme } from '@/contexts/ThemeContext';
import { updateProfile } from '@/lib/api';
import { canAccessTab, isManagementTab, type DashboardTab } from '@/lib/dashboardNav';
import { cn } from '@/lib/utils';

export interface MobileNavProps {
  activeTab: DashboardTab;
  activeTitle: string;
  onSelectTab: (tab: DashboardTab) => void;
  hasUpdates: boolean;
  formattedVersion: string;
  refreshIntervalMs: number;
  onCycleRefreshInterval: () => void;
  lastSyncText: string;
  onOpenCommandPalette: () => void;
  onOpenCurrency: () => void;
  onOpenLogin: () => void;
  onTeamShareUpdated: () => void;
  onError: (msg: string) => void;
}

export function MobileTopHeader({
  activeTitle,
  onSelectTab,
  onOpenCommandPalette,
  onOpenMore,
}: {
  activeTitle: string;
  onSelectTab: (tab: DashboardTab) => void;
  onOpenCommandPalette: () => void;
  onOpenMore: () => void;
}) {
  const { user, isAuthenticated } = useAuth();
  const { t } = useI18n();
  const displayName = isAuthenticated
    ? user?.name || user?.username || user?.email || 'TP'
    : 'G';

  return (
    <header className="sticky top-0 z-30 flex h-12 items-center gap-2.5 border-b border-border bg-background/90 px-4 backdrop-blur-md md:hidden">
      <button
        type="button"
        onClick={() => onSelectTab('overview')}
        className="flex h-7 w-7 shrink-0 items-center justify-center rounded-lg"
        aria-label="TokenPulse"
      >
        <BrandLogo className="h-6 w-6" />
      </button>
      <span className="min-w-0 flex-1 truncate text-sm font-semibold text-foreground">
        {activeTitle}
      </span>
      <button
        type="button"
        onClick={onOpenCommandPalette}
        aria-label={t('cmd.triggerPlaceholder')}
        className="flex h-8 w-8 items-center justify-center rounded-lg text-muted-foreground hover:bg-surface-2 hover:text-foreground"
      >
        <Search className="h-4 w-4" />
      </button>
      <button
        type="button"
        onClick={onOpenMore}
        aria-label={t('app.accountSettings')}
        className="flex h-7 w-7 items-center justify-center rounded-full bg-gradient-to-br from-indigo-500 to-purple-500 text-[10.5px] font-semibold text-white"
      >
        {displayName.trim().slice(0, 2).toUpperCase()}
      </button>
    </header>
  );
}

export function MobileBottomNav({
  activeTab,
  activeTitle,
  onSelectTab,
  hasUpdates,
  formattedVersion,
  refreshIntervalMs,
  onCycleRefreshInterval,
  lastSyncText,
  onOpenCommandPalette,
  onOpenCurrency,
  onOpenLogin,
  onTeamShareUpdated,
  onError,
}: MobileNavProps) {
  const { user, logout, patchUser, isAuthenticated, isGuest } = useAuth();
  const { currency, symbol } = useCurrency();
  const { theme, toggleTheme } = useTheme();
  const { locale, toggleLocale, t } = useI18n();
  const [moreOpen, setMoreOpen] = React.useState(false);
  const [togglingTeamShare, setTogglingTeamShare] = React.useState(false);

  React.useEffect(() => {
    if (!moreOpen) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        setMoreOpen(false);
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [moreOpen]);

  const manageItems = [
    { id: 'notifications' as const, label: t('notify.menuItem'), icon: Bell },
    { id: 'pricing' as const, label: t('app.pricing'), icon: BadgeDollarSign },
    { id: 'updates' as const, label: t('app.updates'), icon: ArrowUpCircle, dot: hasUpdates },
    { id: 'cards' as const, label: t('cards.title'), icon: IdCard },
  ].filter((item) => canAccessTab(item.id, isAuthenticated));

  const isMoreActive = isManagementTab(activeTab);

  return (
    <>
      <MobileTopHeader
        activeTitle={activeTitle}
        onSelectTab={onSelectTab}
        onOpenCommandPalette={onOpenCommandPalette}
        onOpenMore={() => setMoreOpen(true)}
      />

      {/* Fixed Bottom Tab Bar */}
      <nav
        aria-label={t('nav.tabsAria')}
        className="fixed inset-x-0 bottom-0 z-40 grid grid-cols-4 border-t border-border bg-side/95 pb-[env(safe-area-inset-bottom)] backdrop-blur-md md:hidden"
      >
        {(
          [
            { id: 'overview', label: t('nav.overview'), icon: LayoutDashboard },
            { id: 'analytics', label: t('nav.analytics'), icon: ChartSpline },
            { id: 'devices', label: t('nav.devices'), icon: Server },
          ] as const
        ).map((item) => {
          const Icon = item.icon;
          const active = activeTab === item.id;
          return (
            <button
              key={item.id}
              type="button"
              onClick={() => {
                setMoreOpen(false);
                onSelectTab(item.id);
              }}
              className={cn(
                'flex flex-col items-center justify-center gap-0.5 py-2 text-[10.5px] font-medium transition-colors',
                active ? 'text-brand' : 'text-muted-foreground'
              )}
            >
              <Icon className="h-5 w-5" />
              <span className="truncate">{item.label}</span>
            </button>
          );
        })}

        <button
          type="button"
          onClick={() => setMoreOpen((prev) => !prev)}
          className={cn(
            'relative flex flex-col items-center justify-center gap-0.5 py-2 text-[10.5px] font-medium transition-colors',
            isMoreActive || moreOpen ? 'text-brand' : 'text-muted-foreground'
          )}
        >
          <span className="relative">
            <MoreHorizontal className="h-5 w-5" />
            {hasUpdates && (
              <span className="absolute -right-1 -top-0.5 h-2 w-2 rounded-full bg-amber-500" />
            )}
          </span>
          <span>{t('nav.more')}</span>
        </button>
      </nav>

      {/* Mobile More Bottom Sheet */}
      {moreOpen && (
        <div
          className="fixed inset-0 z-50 md:hidden"
          role="dialog"
          aria-modal="true"
          aria-label={t('nav.more')}
        >
          <div
            className="fixed inset-0 bg-black/65 backdrop-blur-xs"
            onClick={() => setMoreOpen(false)}
          />
          <div className="fixed inset-x-0 bottom-0 z-10 max-h-[85vh] overflow-y-auto rounded-t-2xl border-t border-border bg-card p-4 pb-8 text-card-foreground shadow-2xl">
            <div className="mb-3 flex items-center justify-between">
              <div>
                <div className="text-sm font-semibold text-foreground">{t('nav.more')}</div>
                {formattedVersion && (
                  <div className="font-mono text-[11px] text-muted-foreground">
                    TokenPulse {formattedVersion}
                  </div>
                )}
              </div>
              <button
                type="button"
                onClick={() => setMoreOpen(false)}
                aria-label={t('common.close')}
                className="rounded-lg p-1.5 text-muted-foreground hover:bg-surface-2 hover:text-foreground"
              >
                <X className="h-4 w-4" />
              </button>
            </div>

            <div className="mb-3 grid grid-cols-2 gap-2">
              {manageItems.map((item) => {
                const Icon = item.icon;
                const active = activeTab === item.id;
                return (
                  <button
                    key={item.id}
                    type="button"
                    onClick={() => {
                      setMoreOpen(false);
                      onSelectTab(item.id);
                    }}
                    className={cn(
                      'relative flex items-center gap-2 rounded-xl border px-3 py-2.5 text-left text-xs font-medium transition-colors',
                      active
                        ? 'border-brand-border bg-brand-muted text-foreground'
                        : 'border-border bg-surface-2 text-foreground hover:border-border-strong'
                    )}
                  >
                    <Icon className="h-4 w-4 shrink-0 text-muted-foreground" />
                    <span className="truncate">{item.label}</span>
                    {item.dot && (
                      <span className="ml-auto h-2 w-2 shrink-0 rounded-full bg-amber-500" />
                    )}
                  </button>
                );
              })}
            </div>

            <div className="space-y-1 rounded-xl border border-border bg-surface-2 p-1.5 text-xs">
              <button
                type="button"
                onClick={() => {
                  setMoreOpen(false);
                  onOpenCurrency();
                }}
                className="flex w-full items-center justify-between rounded-lg px-2.5 py-2 text-left hover:bg-surface-3"
              >
                <span className="flex items-center gap-2">
                  <Coins className="h-4 w-4 text-muted-foreground" />
                  <span>{t('currency.menuItem')}</span>
                </span>
                <span className="font-mono text-muted-foreground">
                  {symbol} {currency}
                </span>
              </button>
              <button
                type="button"
                onClick={toggleLocale}
                className="flex w-full items-center justify-between rounded-lg px-2.5 py-2 text-left hover:bg-surface-3"
              >
                <span className="flex items-center gap-2">
                  <Languages className="h-4 w-4 text-muted-foreground" />
                  <span>{t('common.toggleLanguage')}</span>
                </span>
                <span className="font-mono text-muted-foreground">
                  {locale === 'zh' ? '中文' : 'EN'}
                </span>
              </button>
              <button
                type="button"
                onClick={toggleTheme}
                className="flex w-full items-center justify-between rounded-lg px-2.5 py-2 text-left hover:bg-surface-3"
              >
                <span className="flex items-center gap-2">
                  {theme === 'dark' ? (
                    <Sun className="h-4 w-4 text-muted-foreground" />
                  ) : (
                    <Moon className="h-4 w-4 text-muted-foreground" />
                  )}
                  <span>{t('common.toggleTheme')}</span>
                </span>
                <span className="text-muted-foreground">
                  {theme === 'dark' ? t('app.themeDark') : t('app.themeLight')}
                </span>
              </button>
              <button
                type="button"
                onClick={onCycleRefreshInterval}
                className="flex w-full items-center justify-between rounded-lg px-2.5 py-2 text-left hover:bg-surface-3"
              >
                <span className="text-muted-foreground">
                  {refreshIntervalMs > 0
                    ? t('footer.autoRefreshInterval', { seconds: refreshIntervalMs / 1000 })
                    : t('footer.autoRefreshPaused')}
                </span>
                {lastSyncText && (
                  <span className="font-mono text-[11px] text-muted-foreground">{lastSyncText}</span>
                )}
              </button>
              {isAuthenticated && user?.team_group && (
                <button
                  type="button"
                  disabled={togglingTeamShare}
                  onClick={async () => {
                    if (togglingTeamShare) return;
                    setTogglingTeamShare(true);
                    try {
                      const updated = await updateProfile({
                        share_team_view: !user.share_team_view,
                      });
                      patchUser({ share_team_view: updated.share_team_view });
                      onTeamShareUpdated();
                    } catch (err) {
                      onError(err instanceof Error ? err.message : t('app.loadFailed'));
                    } finally {
                      setTogglingTeamShare(false);
                    }
                  }}
                  className="flex w-full items-center justify-between rounded-lg px-2.5 py-2 text-left hover:bg-surface-3 disabled:opacity-50"
                >
                  <span className="flex items-center gap-2">
                    <Users className="h-4 w-4 text-muted-foreground" />
                    <span>{t('profile.shareTeamView')}</span>
                  </span>
                  <span className="text-muted-foreground">
                    {user.share_team_view ? t('profile.shareOn') : t('profile.shareOff')}
                  </span>
                </button>
              )}
            </div>

            <div className="mt-3">
              {isGuest ? (
                <button
                  type="button"
                  onClick={() => {
                    setMoreOpen(false);
                    onOpenLogin();
                  }}
                  className="flex w-full items-center justify-center gap-2 rounded-xl border border-border bg-surface-2 py-2.5 text-xs font-medium text-foreground"
                >
                  <LogIn className="h-4 w-4" />
                  <span>{t('app.adminLogin')}</span>
                </button>
              ) : (
                <button
                  type="button"
                  onClick={() => {
                    setMoreOpen(false);
                    logout();
                  }}
                  className="flex w-full items-center justify-center gap-2 rounded-xl border border-destructive/30 bg-destructive/10 py-2.5 text-xs font-medium text-destructive"
                >
                  <LogOut className="h-4 w-4" />
                  <span>{t('app.signOut')}</span>
                </button>
              )}
            </div>
          </div>
        </div>
      )}
    </>
  );
}
