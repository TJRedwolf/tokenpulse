import * as React from 'react';
import {
  ArrowUpCircle,
  BarChart3,
  Bell,
  ChevronDown,
  Coins,
  IdCard,
  Languages,
  LayoutDashboard,
  LogIn,
  LogOut,
  Moon,
  RefreshCw,
  Server,
  Sun,
  Tags,
  User,
  Users,
} from 'lucide-react';
import { BrandLogo } from '@/components/ui/brand-logo';
import { Button } from '@/components/ui/button';
import { useAuth } from '@/contexts/AuthContext';
import { useCurrency } from '@/contexts/CurrencyContext';
import { useI18n } from '@/contexts/I18nContext';
import { useTheme } from '@/contexts/ThemeContext';
import { updateProfile } from '@/lib/api';

export type DashboardTab = 'overview' | 'analytics' | 'devices';

export const NAV_TABS = [
  { id: 'overview', labelKey: 'nav.overview', icon: LayoutDashboard },
  { id: 'analytics', labelKey: 'nav.analytics', icon: BarChart3 },
  { id: 'devices', labelKey: 'nav.devices', icon: Server },
] as const;

export interface DashboardHeaderProps {
  activeTab: DashboardTab;
  onSelectTab: (tab: DashboardTab) => void;
  deviceCounts: { online: number; total: number } | null;
  hasUpdates: boolean;
  loading: boolean;
  anyModalOpen: boolean;
  onRefresh: () => void;
  onOpenUpdates: () => void;
  onOpenCurrency: () => void;
  onOpenPricing: () => void;
  onOpenNotifications: () => void;
  onOpenCards: () => void;
  onOpenLogin: () => void;
  onTeamShareUpdated: () => void;
  onError: (msg: string) => void;
}

export function DashboardHeader({
  activeTab,
  onSelectTab,
  deviceCounts,
  hasUpdates,
  loading,
  anyModalOpen,
  onRefresh,
  onOpenUpdates,
  onOpenCurrency,
  onOpenPricing,
  onOpenNotifications,
  onOpenCards,
  onOpenLogin,
  onTeamShareUpdated,
  onError,
}: DashboardHeaderProps) {
  const { user, logout, patchUser, isAuthenticated, isGuest } = useAuth();
  const { currency, symbol } = useCurrency();
  const { theme, toggleTheme } = useTheme();
  const { locale, toggleLocale, t } = useI18n();

  const [menuOpen, setMenuOpen] = React.useState(false);
  const [togglingTeamShare, setTogglingTeamShare] = React.useState(false);
  const menuRef = React.useRef<HTMLDivElement | null>(null);

  React.useEffect(() => {
    if (!menuOpen) return;
    const onPointerDown = (e: PointerEvent) => {
      if (menuRef.current && !menuRef.current.contains(e.target as Node)) {
        setMenuOpen(false);
      }
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setMenuOpen(false);
    };
    document.addEventListener('pointerdown', onPointerDown);
    window.addEventListener('keydown', onKeyDown);
    return () => {
      document.removeEventListener('pointerdown', onPointerDown);
      window.removeEventListener('keydown', onKeyDown);
    };
  }, [menuOpen]);

  React.useEffect(() => {
    if (anyModalOpen) {
      setMenuOpen(false);
    }
  }, [anyModalOpen]);

  const handleTabKeyDown = React.useCallback(
    (e: React.KeyboardEvent<HTMLButtonElement>, index: number) => {
      let nextIndex: number | null = null;
      if (e.key === 'ArrowRight') nextIndex = (index + 1) % NAV_TABS.length;
      else if (e.key === 'ArrowLeft') nextIndex = (index - 1 + NAV_TABS.length) % NAV_TABS.length;
      else if (e.key === 'Home') nextIndex = 0;
      else if (e.key === 'End') nextIndex = NAV_TABS.length - 1;
      if (nextIndex === null) return;
      e.preventDefault();
      onSelectTab(NAV_TABS[nextIndex].id);
      const tablist = e.currentTarget.closest('[role="tablist"]');
      const buttons = tablist?.querySelectorAll<HTMLButtonElement>('[role="tab"]');
      buttons?.[nextIndex]?.focus();
    },
    [onSelectTab]
  );

  const role = (isGuest ? 'guest' : user?.role || 'member').toLowerCase();
  const roleLabel =
    role === 'admin' ? t('role.admin') : role === 'guest' ? t('role.guest') : t('role.member');
  const userIdentity = isAuthenticated ? user?.name || user?.email || user?.username : undefined;

  return (
    <>
      {/* Top Bar */}
      <header className="sticky top-0 z-40 border-b border-border bg-card/85 backdrop-blur-md dark:bg-background/85">
        <div className="mx-auto flex h-12 max-w-[1440px] items-center justify-between gap-3 px-4 sm:px-6 md:grid md:grid-cols-[1fr_auto_1fr] md:items-center">
          <div className="flex min-w-0 items-center gap-2 md:justify-self-start">
            <BrandLogo className="h-5 w-5" />
            <span className="truncate text-sm font-semibold tracking-tight">TokenPulse</span>
            <span className="shrink-0 rounded border border-border px-1.5 py-0.5 font-mono text-[10px] tracking-wider text-muted-foreground">
              {roleLabel}
            </span>
          </div>

          {/* Desktop Navigation Tabs */}
          <nav
            aria-label={t('nav.tabsAria')}
            className="hidden md:flex items-center md:justify-self-center"
          >
            <div
              role="tablist"
              aria-label={t('nav.tabsAria')}
              className="inline-flex items-center gap-0.5 rounded-lg border border-border/80 bg-muted/60 p-0.5"
            >
              {NAV_TABS.map((tab, idx) => {
                const Icon = tab.icon;
                const isActive = activeTab === tab.id;
                return (
                  <button
                    key={tab.id}
                    id={`dashboard-tab-desktop-${tab.id}`}
                    type="button"
                    role="tab"
                    aria-selected={isActive}
                    aria-controls={isActive ? `dashboard-tabpanel-${tab.id}` : undefined}
                    tabIndex={isActive ? 0 : -1}
                    onClick={() => onSelectTab(tab.id)}
                    onKeyDown={(e) => handleTabKeyDown(e, idx)}
                    className={`inline-flex cursor-pointer items-center gap-1.5 rounded-md px-2.5 py-1 text-xs font-medium transition-colors outline-none focus-visible:ring-2 focus-visible:ring-border-strong ${
                      isActive
                        ? 'bg-card text-foreground shadow-xs'
                        : 'text-muted-foreground hover:text-foreground'
                    }`}
                  >
                    <Icon className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
                    <span>{t(tab.labelKey)}</span>
                    {tab.id === 'devices' && deviceCounts !== null && (
                      <span
                        className={`rounded-full px-1.5 py-0.5 font-mono text-[10px] leading-none tabular-nums ${
                          isActive
                            ? 'bg-muted text-foreground'
                            : 'bg-background/70 text-muted-foreground'
                        }`}
                      >
                        {deviceCounts.online}/{deviceCounts.total}
                      </span>
                    )}
                  </button>
                );
              })}
            </div>
          </nav>

          <div ref={menuRef} className="relative flex shrink-0 items-center gap-1 md:justify-self-end">
            {hasUpdates && (
              <Button
                variant="ghost"
                size="sm"
                onClick={() => {
                  setMenuOpen(false);
                  onOpenUpdates();
                }}
                className="hidden lg:inline-flex gap-1.5 text-amber-700 hover:text-amber-800 dark:text-amber-400 dark:hover:text-amber-300"
                title={t('updates.updateAvailable')}
              >
                <ArrowUpCircle className="h-3.5 w-3.5" />
                <span>{t('app.updatesAvailable')}</span>
              </Button>
            )}

            <Button
              variant="ghost"
              size="sm"
              onClick={() => {
                setMenuOpen(false);
                onOpenCurrency();
              }}
              className="hidden sm:inline-flex gap-1 font-mono text-xs"
              title={t('currency.title')}
            >
              <span>{symbol}</span>
              <span>{currency}</span>
            </Button>

            <Button
              variant="ghost"
              size="sm"
              onClick={() => {
                setMenuOpen(false);
                onOpenPricing();
              }}
              className="hidden lg:inline-flex"
            >
              <Tags className="h-3.5 w-3.5" />
              <span>{t('app.pricing')}</span>
            </Button>

            <Button
              variant="ghost"
              size="icon"
              onClick={onRefresh}
              disabled={loading}
              title={t('common.refresh')}
              aria-label={t('common.refresh')}
            >
              <RefreshCw className={`h-4 w-4 ${loading ? 'animate-spin' : ''}`} />
            </Button>

            <Button
              variant="ghost"
              size="sm"
              onClick={() => setMenuOpen((prev) => !prev)}
              title={t('app.accountSettings')}
              aria-label={t('app.accountSettings')}
              aria-expanded={menuOpen}
              aria-haspopup="menu"
              className="relative gap-1 px-2"
            >
              <User className="h-4 w-4" />
              <ChevronDown className="h-3 w-3 text-muted-foreground" />
              {hasUpdates && (
                <span
                  className="absolute right-1.5 top-1.5 h-1.5 w-1.5 rounded-full bg-amber-500 lg:hidden"
                  aria-hidden="true"
                />
              )}
            </Button>

            {menuOpen && (
              <div
                role="menu"
                className="absolute right-0 top-full z-40 mt-1.5 w-56 rounded-lg border border-border bg-card p-1.5 text-card-foreground shadow-lg"
              >
                <div className="mb-1 flex items-center justify-between gap-2 border-b border-border px-2.5 py-1.5">
                  <span className="min-w-0 truncate font-mono text-xs text-muted-foreground">
                    {userIdentity || roleLabel}
                  </span>
                  {userIdentity && (
                    <span className="shrink-0 rounded border border-border px-1.5 py-0.5 font-mono text-[10px] text-muted-foreground">
                      {roleLabel}
                    </span>
                  )}
                </div>

                <button
                  type="button"
                  role="menuitem"
                  onClick={() => {
                    setMenuOpen(false);
                    onOpenPricing();
                  }}
                  className="flex w-full cursor-pointer items-center gap-2 rounded-md px-2.5 py-2 text-left text-xs font-medium text-foreground outline-none hover:bg-muted focus-visible:bg-muted focus-visible:ring-2 focus-visible:ring-border-strong lg:hidden"
                >
                  <Tags className="h-3.5 w-3.5 text-muted-foreground" />
                  <span>{t('app.pricing')}</span>
                </button>

                <button
                  type="button"
                  role="menuitem"
                  onClick={() => {
                    setMenuOpen(false);
                    onOpenUpdates();
                  }}
                  className="flex w-full cursor-pointer items-center justify-between rounded-md px-2.5 py-2 text-left text-xs font-medium text-foreground outline-none hover:bg-muted focus-visible:bg-muted focus-visible:ring-2 focus-visible:ring-border-strong"
                >
                  <span className="flex items-center gap-2">
                    <ArrowUpCircle className="h-3.5 w-3.5 text-muted-foreground" />
                    <span>{t('app.updates')}</span>
                  </span>
                  {hasUpdates && (
                    <span
                      className="h-2 w-2 rounded-full bg-amber-500"
                      aria-hidden="true"
                    />
                  )}
                </button>

                <button
                  type="button"
                  role="menuitem"
                  onClick={() => {
                    setMenuOpen(false);
                    onOpenCurrency();
                  }}
                  className="flex w-full cursor-pointer items-center justify-between rounded-md px-2.5 py-2 text-left text-xs font-medium text-foreground outline-none hover:bg-muted focus-visible:bg-muted focus-visible:ring-2 focus-visible:ring-border-strong"
                >
                  <span className="flex items-center gap-2">
                    <Coins className="h-3.5 w-3.5 text-muted-foreground" />
                    <span>{t('currency.menuItem')}</span>
                  </span>
                  <span className="font-mono text-[11px] text-muted-foreground">
                    {symbol} {currency}
                  </span>
                </button>

                <button
                  type="button"
                  role="menuitem"
                  onClick={toggleLocale}
                  className="flex w-full cursor-pointer items-center justify-between rounded-md px-2.5 py-2 text-left text-xs font-medium text-foreground outline-none hover:bg-muted focus-visible:bg-muted focus-visible:ring-2 focus-visible:ring-border-strong"
                >
                  <span className="flex items-center gap-2">
                    <Languages className="h-3.5 w-3.5 text-muted-foreground" />
                    <span>{t('common.toggleLanguage')}</span>
                  </span>
                  <span className="font-mono text-[11px] text-muted-foreground">
                    {locale === 'zh' ? '中' : 'EN'}
                  </span>
                </button>

                <button
                  type="button"
                  role="menuitem"
                  onClick={toggleTheme}
                  className="flex w-full cursor-pointer items-center justify-between rounded-md px-2.5 py-2 text-left text-xs font-medium text-foreground outline-none hover:bg-muted focus-visible:bg-muted focus-visible:ring-2 focus-visible:ring-border-strong"
                >
                  <span className="flex items-center gap-2">
                    {theme === 'dark' ? (
                      <Sun className="h-3.5 w-3.5 text-muted-foreground" />
                    ) : (
                      <Moon className="h-3.5 w-3.5 text-muted-foreground" />
                    )}
                    <span>{t('common.toggleTheme')}</span>
                  </span>
                  <span className="text-[11px] text-muted-foreground">
                    {theme === 'dark' ? t('app.themeDark') : t('app.themeLight')}
                  </span>
                </button>

                {isAuthenticated && user?.id && (
                  <>
                    <button
                      type="button"
                      role="menuitem"
                      onClick={() => {
                        setMenuOpen(false);
                        onOpenNotifications();
                      }}
                      className="flex w-full cursor-pointer items-center gap-2 rounded-md px-2.5 py-2 text-left text-xs font-medium text-foreground outline-none hover:bg-muted focus-visible:bg-muted focus-visible:ring-2 focus-visible:ring-border-strong"
                    >
                      <Bell className="h-3.5 w-3.5 text-muted-foreground" />
                      <span>{t('notify.menuItem')}</span>
                    </button>
                    <button
                      type="button"
                      role="menuitem"
                      onClick={() => {
                        setMenuOpen(false);
                        onOpenCards();
                      }}
                      className="flex w-full cursor-pointer items-center gap-2 rounded-md px-2.5 py-2 text-left text-xs font-medium text-foreground outline-none hover:bg-muted focus-visible:bg-muted focus-visible:ring-2 focus-visible:ring-border-strong"
                    >
                      <IdCard className="h-3.5 w-3.5 text-muted-foreground" />
                      <span>{t('cards.title')}</span>
                    </button>
                  </>
                )}

                {isAuthenticated && user?.team_group && (
                  <button
                    type="button"
                    role="menuitem"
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
                    className="flex w-full cursor-pointer items-center justify-between rounded-md px-2.5 py-2 text-left text-xs font-medium text-foreground outline-none hover:bg-muted focus-visible:bg-muted focus-visible:ring-2 focus-visible:ring-border-strong disabled:cursor-not-allowed disabled:opacity-50"
                  >
                    <span className="flex items-center gap-2">
                      <Users className="h-3.5 w-3.5 text-muted-foreground" />
                      <span>{t('profile.shareTeamView')}</span>
                    </span>
                    <span className="text-[11px] text-muted-foreground">
                      {user.share_team_view ? t('profile.shareOn') : t('profile.shareOff')}
                    </span>
                  </button>
                )}

                <div className="my-1 border-t border-border" />

                {isGuest ? (
                  <button
                    type="button"
                    role="menuitem"
                    onClick={() => {
                      setMenuOpen(false);
                      onOpenLogin();
                    }}
                    className="flex w-full cursor-pointer items-center gap-2 rounded-md px-2.5 py-2 text-left text-xs font-medium text-foreground outline-none hover:bg-muted focus-visible:bg-muted focus-visible:ring-2 focus-visible:ring-border-strong"
                  >
                    <LogIn className="h-3.5 w-3.5 text-muted-foreground" />
                    <span>{t('app.adminLogin')}</span>
                  </button>
                ) : (
                  <button
                    type="button"
                    role="menuitem"
                    onClick={() => {
                      setMenuOpen(false);
                      logout();
                    }}
                    className="flex w-full cursor-pointer items-center gap-2 rounded-md px-2.5 py-2 text-left text-xs font-medium text-destructive outline-none hover:bg-muted focus-visible:bg-muted focus-visible:ring-2 focus-visible:ring-border-strong"
                  >
                    <LogOut className="h-3.5 w-3.5" />
                    <span>{t('app.signOut')}</span>
                  </button>
                )}
              </div>
            )}
          </div>
        </div>
      </header>

      {/* Mobile Sticky Secondary Tab Bar */}
      <nav
        aria-label={t('nav.tabsAria')}
        className="sticky top-12 z-30 flex md:hidden border-b border-border bg-card/90 backdrop-blur-md dark:bg-background/90"
      >
        <div
          role="tablist"
          aria-label={t('nav.tabsAria')}
          className="mx-auto grid w-full max-w-[1440px] grid-cols-3 px-2"
        >
          {NAV_TABS.map((tab, idx) => {
            const Icon = tab.icon;
            const isActive = activeTab === tab.id;
            return (
              <button
                key={tab.id}
                id={`dashboard-tab-mobile-${tab.id}`}
                type="button"
                role="tab"
                aria-selected={isActive}
                aria-controls={isActive ? `dashboard-tabpanel-${tab.id}` : undefined}
                tabIndex={isActive ? 0 : -1}
                onClick={() => onSelectTab(tab.id)}
                onKeyDown={(e) => handleTabKeyDown(e, idx)}
                className={`relative flex cursor-pointer items-center justify-center gap-1.5 px-2 py-2.5 text-xs font-medium transition-colors outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-border-strong ${
                  isActive
                    ? 'text-foreground'
                    : 'text-muted-foreground hover:text-foreground'
                }`}
              >
                <Icon className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
                <span className="truncate">{t(tab.labelKey)}</span>
                {tab.id === 'devices' && deviceCounts !== null && (
                  <span
                    className={`shrink-0 rounded-full px-1.5 py-0.5 font-mono text-[10px] leading-none tabular-nums ${
                      isActive
                        ? 'bg-muted text-foreground'
                        : 'bg-muted/70 text-muted-foreground'
                    }`}
                  >
                    {deviceCounts.online}/{deviceCounts.total}
                  </span>
                )}
                {isActive && (
                  <span
                    className="absolute inset-x-3 bottom-0 h-0.5 rounded-full bg-foreground"
                    aria-hidden="true"
                  />
                )}
              </button>
            );
          })}
        </div>
      </nav>
    </>
  );
}
