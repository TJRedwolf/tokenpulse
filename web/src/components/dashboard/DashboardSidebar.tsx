import * as React from 'react';
import {
  ArrowUpCircle,
  BadgeDollarSign,
  Bell,
  ChartSpline,
  IdCard,
  Languages,
  LayoutDashboard,
  LogIn,
  LogOut,
  Moon,
  PanelLeftClose,
  PanelLeftOpen,
  Search,
  Server,
  Sun,
  Users,
} from 'lucide-react';
import { BrandLogo } from '@/components/ui/brand-logo';
import { useAuth } from '@/contexts/AuthContext';
import { useI18n, type TranslationKey } from '@/contexts/I18nContext';
import { useTheme } from '@/contexts/ThemeContext';
import { updateProfile } from '@/lib/api';
import { canAccessTab, type DashboardTab } from '@/lib/dashboardNav';
import { beginLayoutTransition } from '@/lib/motion';
import { cn } from '@/lib/utils';

export interface NavItemDef {
  id: DashboardTab;
  labelKey: TranslationKey;
  icon: React.ComponentType<{ className?: string }>;
  section: 'monitor' | 'manage';
}

export const SIDEBAR_NAV_ITEMS: readonly NavItemDef[] = [
  { id: 'overview', labelKey: 'nav.overview', icon: LayoutDashboard, section: 'monitor' },
  { id: 'analytics', labelKey: 'nav.analytics', icon: ChartSpline, section: 'monitor' },
  { id: 'devices', labelKey: 'nav.devices', icon: Server, section: 'monitor' },
  { id: 'notifications', labelKey: 'notify.menuItem', icon: Bell, section: 'manage' },
  { id: 'pricing', labelKey: 'app.pricing', icon: BadgeDollarSign, section: 'manage' },
  { id: 'updates', labelKey: 'app.updates', icon: ArrowUpCircle, section: 'manage' },
  { id: 'cards', labelKey: 'cards.title', icon: IdCard, section: 'manage' },
];

export interface DashboardSidebarProps {
  activeTab: DashboardTab;
  onSelectTab: (tab: DashboardTab) => void;
  collapsed: boolean;
  onToggleCollapsed: () => void;
  deviceCounts: { online: number; total: number } | null;
  hasUpdates: boolean;
  formattedVersion: string;
  refreshIntervalMs: number;
  onCycleRefreshInterval: () => void;
  lastSyncText: string;
  syncError: string | null;
  tz?: string;
  onOpenCommandPalette: () => void;
  onOpenLogin: () => void;
  onTeamShareUpdated: () => void;
  onError: (msg: string) => void;
}

function getInitials(name?: string): string {
  if (!name) return 'TP';
  const trimmed = name.trim();
  if (!trimmed) return 'TP';
  const parts = trimmed.split(/\s+/);
  if (parts.length >= 2) {
    return (parts[0][0] + parts[1][0]).toUpperCase();
  }
  return trimmed.slice(0, 2).toUpperCase();
}

export function DashboardSidebar({
  activeTab,
  onSelectTab,
  collapsed,
  onToggleCollapsed,
  deviceCounts,
  hasUpdates,
  formattedVersion,
  refreshIntervalMs,
  onCycleRefreshInterval,
  lastSyncText,
  syncError,
  tz,
  onOpenCommandPalette,
  onOpenLogin,
  onTeamShareUpdated,
  onError,
}: DashboardSidebarProps) {
  const { user, logout, patchUser, isAuthenticated, isGuest } = useAuth();
  const { theme, toggleTheme } = useTheme();
  const { locale, toggleLocale, t } = useI18n();

  const [accountOpen, setAccountOpen] = React.useState(false);
  const [togglingTeamShare, setTogglingTeamShare] = React.useState(false);
  const accountRef = React.useRef<HTMLDivElement | null>(null);
  const asideRef = React.useRef<HTMLElement | null>(null);
  const prevCollapsedRef = React.useRef(collapsed);
  const endLayoutTransitionRef = React.useRef<(() => void) | null>(null);
  const layoutTimerRef = React.useRef<number | null>(null);

  const settleSidebarTransition = React.useCallback(() => {
    if (layoutTimerRef.current !== null) {
      window.clearTimeout(layoutTimerRef.current);
      layoutTimerRef.current = null;
    }
    endLayoutTransitionRef.current?.();
    endLayoutTransitionRef.current = null;
  }, []);

  React.useLayoutEffect(() => {
    if (prevCollapsedRef.current === collapsed) return;
    prevCollapsedRef.current = collapsed;

    settleSidebarTransition();

    const reduced =
      typeof window !== 'undefined' &&
      typeof window.matchMedia === 'function' &&
      window.matchMedia('(prefers-reduced-motion: reduce)').matches;
    if (reduced) return;

    endLayoutTransitionRef.current = beginLayoutTransition();
    layoutTimerRef.current = window.setTimeout(settleSidebarTransition, 280);
  }, [collapsed, settleSidebarTransition]);

  React.useEffect(() => () => settleSidebarTransition(), [settleSidebarTransition]);

  React.useEffect(() => {
    if (!accountOpen) return;
    const onPointerDown = (e: PointerEvent) => {
      if (accountRef.current && !accountRef.current.contains(e.target as Node)) {
        setAccountOpen(false);
      }
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setAccountOpen(false);
    };
    document.addEventListener('pointerdown', onPointerDown);
    window.addEventListener('keydown', onKeyDown);
    return () => {
      document.removeEventListener('pointerdown', onPointerDown);
      window.removeEventListener('keydown', onKeyDown);
    };
  }, [accountOpen]);

  const visibleItems = React.useMemo(
    () => SIDEBAR_NAV_ITEMS.filter((item) => canAccessTab(item.id, isAuthenticated)),
    [isAuthenticated]
  );
  const monitorItems = visibleItems.filter((i) => i.section === 'monitor');
  const manageItems = visibleItems.filter((i) => i.section === 'manage');

  const role = (isGuest ? 'guest' : user?.role || 'member').toLowerCase();
  const roleLabel =
    role === 'admin' ? t('role.admin') : role === 'guest' ? t('role.guest') : t('role.member');
  const displayName = isAuthenticated
    ? user?.name || user?.username || user?.email || t('role.member')
    : t('role.guest');
  const roleSub = user?.team_group ? `${roleLabel} · ${user.team_group}` : roleLabel;

  const isMac =
    typeof navigator !== 'undefined' && /Mac|iPhone|iPad|iPod/i.test(navigator.platform || '');
  const shortcutLabel = isMac ? '⌘K' : 'Ctrl K';
  const shortVersion = React.useMemo(() => {
    if (!formattedVersion) return '';
    const match = formattedVersion.match(/^v?\d+\.\d+(?:\.\d+)?/);
    return match ? match[0] : formattedVersion;
  }, [formattedVersion]);

  const renderNavButton = (item: NavItemDef) => {
    const Icon = item.icon;
    const isActive = activeTab === item.id;
    return (
      <div key={item.id} className="relative">
        {isActive && (
          <span
            aria-hidden="true"
            className="pointer-events-none absolute -left-2.5 top-2 bottom-2 w-[3px] rounded-r-full bg-brand-gradient-v"
          />
        )}
        <button
          id={`dashboard-tab-desktop-${item.id}`}
          type="button"
          role="tab"
          aria-selected={isActive}
          aria-controls={isActive ? `dashboard-tabpanel-${item.id}` : undefined}
          title={collapsed ? t(item.labelKey) : undefined}
          onClick={() => onSelectTab(item.id)}
          className={cn(
            'group relative flex h-9 w-full cursor-pointer items-center overflow-hidden rounded-lg pl-3 pr-2.5 text-[13px] transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong',
            isActive
              ? 'bg-surface-3 font-medium text-foreground'
              : 'text-muted-foreground hover:bg-surface-2 hover:text-foreground'
          )}
        >
          <span
            className={cn(
              'flex h-6 w-6 shrink-0 items-center justify-center rounded-md transition-colors',
              isActive
                ? 'bg-brand-muted text-brand'
                : 'text-muted-foreground group-hover:text-foreground'
            )}
          >
            <Icon className="h-4 w-4 shrink-0" />
          </span>
          <span
            aria-hidden={collapsed || undefined}
            className={cn(
              'min-w-0 flex-1 truncate whitespace-nowrap text-left transition-[opacity,margin] duration-200 ease-[cubic-bezier(0.22,1,0.36,1)]',
              collapsed ? 'ml-0 opacity-0 pointer-events-none' : 'ml-2.5 opacity-100'
            )}
          >
            {t(item.labelKey)}
          </span>
          {item.id === 'devices' && deviceCounts && (
            <span
              aria-hidden={collapsed || undefined}
              className={cn(
                'shrink-0 font-mono text-[11px] text-muted-foreground tabular-nums transition-opacity duration-150',
                collapsed ? 'w-0 overflow-hidden opacity-0' : 'ml-1.5 opacity-100'
              )}
            >
              {deviceCounts.online}/{deviceCounts.total}
            </span>
          )}
          {item.id === 'updates' && hasUpdates && (
            <span
              aria-label={t('updates.updateAvailable')}
              className={cn(
                'h-2 w-2 shrink-0 rounded-full bg-amber-500 shadow-[0_0_0_3px_rgba(245,158,11,0.18)]',
                collapsed ? 'absolute right-2 top-2' : 'ml-1.5'
              )}
            />
          )}
        </button>
      </div>
    );
  };

  const syncIntervalText =
    refreshIntervalMs > 0 ? `${refreshIntervalMs / 1000}s` : t('nav.syncPausedShort');

  return (
    <aside
      ref={asideRef}
      aria-label={t('nav.tabsAria')}
      onTransitionEnd={(e) => {
        if (e.target === asideRef.current && e.propertyName === 'width') {
          settleSidebarTransition();
        }
      }}
      className={cn(
        'sticky top-0 hidden h-screen shrink-0 flex-col border-r border-border bg-side px-2.5 py-3.5 transition-[width] duration-[220ms] ease-[cubic-bezier(0.22,1,0.36,1)] md:flex',
        collapsed ? 'w-[68px]' : 'w-[236px]'
      )}
    >
      {/* Brand Header: fixed single-row height so nav items stay pinned vertically */}
      <div className="mb-3 flex h-8 items-center overflow-hidden">
        {collapsed ? (
          <button
            type="button"
            onClick={onToggleCollapsed}
            title={t('nav.expandSidebar')}
            aria-label={t('nav.expandSidebar')}
            className="group relative flex h-8 w-full cursor-pointer items-center pl-3 rounded-lg transition-colors hover:bg-surface-2 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong"
          >
            <span className="relative flex h-6 w-6 shrink-0 items-center justify-center">
              <BrandLogo className="h-6 w-6 shrink-0 transition-[opacity,transform] duration-150 group-hover:scale-90 group-hover:opacity-0 group-focus-visible:scale-90 group-focus-visible:opacity-0" />
              <PanelLeftOpen
                aria-hidden="true"
                className="absolute h-4 w-4 scale-90 text-foreground opacity-0 transition-[opacity,transform] duration-150 group-hover:scale-100 group-hover:opacity-100 group-focus-visible:scale-100 group-focus-visible:opacity-100"
              />
            </span>
          </button>
        ) : (
          <div className="flex min-w-0 flex-1 items-center gap-2 pl-3 pr-0.5">
            <button
              type="button"
              onClick={() => onSelectTab('overview')}
              className="flex min-w-0 shrink-0 cursor-pointer items-center gap-2 rounded-lg text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong"
            >
              <BrandLogo className="h-6 w-6 shrink-0" />
              <span className="whitespace-nowrap text-[15px] font-semibold tracking-tight text-foreground">
                TokenPulse
              </span>
            </button>
            {shortVersion && (
              <span
                title={formattedVersion}
                className="max-w-[60px] shrink-0 truncate rounded-md border border-border bg-card px-1.5 py-0.5 font-mono text-[10px] text-muted-foreground tabular-nums"
              >
                {shortVersion}
              </span>
            )}
            <button
              type="button"
              onClick={onToggleCollapsed}
              title={t('nav.collapseSidebar')}
              aria-label={t('nav.collapseSidebar')}
              className="ml-auto flex h-7 w-7 shrink-0 cursor-pointer items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-surface-2 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong"
            >
              <PanelLeftClose className="h-3.5 w-3.5" />
            </button>
          </div>
        )}
      </div>

      {/* Command Palette Trigger */}
      <button
        type="button"
        onClick={onOpenCommandPalette}
        title={t('cmd.triggerPlaceholder')}
        className="mb-3.5 flex h-8 w-full cursor-pointer items-center overflow-hidden rounded-lg border border-border bg-card pl-3 pr-2.5 text-xs text-muted-foreground transition-colors hover:border-border-strong hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong"
      >
        <span className="flex h-6 w-6 shrink-0 items-center justify-center">
          <Search className="h-3.5 w-3.5 shrink-0" />
        </span>
        <span
          aria-hidden={collapsed || undefined}
          className={cn(
            'min-w-0 flex-1 truncate whitespace-nowrap text-left transition-[opacity,margin] duration-200 ease-[cubic-bezier(0.22,1,0.36,1)]',
            collapsed ? 'ml-0 opacity-0 pointer-events-none' : 'ml-2 opacity-100'
          )}
        >
          {t('cmd.triggerPlaceholder')}
        </span>
        <kbd
          aria-hidden={collapsed || undefined}
          className={cn(
            'shrink-0 whitespace-nowrap rounded border border-border bg-surface-2 px-1.5 py-0.5 font-mono text-[10px] text-muted-foreground transition-opacity duration-150',
            collapsed ? 'w-0 overflow-hidden border-0 px-0 opacity-0' : 'ml-1.5 opacity-100'
          )}
        >
          {shortcutLabel}
        </kbd>
      </button>

      {/* Navigation Sections */}
      <div role="tablist" aria-orientation="vertical" className="flex-1 space-y-4 overflow-y-auto no-scrollbar">
        <div>
          <div className="relative flex h-6 items-center px-3">
            <span
              aria-hidden={collapsed || undefined}
              className={cn(
                'truncate whitespace-nowrap text-[11px] font-medium tracking-wide text-muted-foreground/80 transition-opacity duration-150',
                collapsed ? 'opacity-0 pointer-events-none' : 'opacity-100'
              )}
            >
              {t('nav.sectionMonitor')}
            </span>
            <span
              aria-hidden="true"
              className={cn(
                'pointer-events-none absolute left-1/2 h-px w-5 -translate-x-1/2 bg-border transition-opacity duration-150',
                collapsed ? 'opacity-100' : 'opacity-0'
              )}
            />
          </div>
          <div className="space-y-0.5">{monitorItems.map(renderNavButton)}</div>
        </div>

        <div>
          <div className="relative flex h-6 items-center px-3">
            <span
              aria-hidden={collapsed || undefined}
              className={cn(
                'truncate whitespace-nowrap text-[11px] font-medium tracking-wide text-muted-foreground/80 transition-opacity duration-150',
                collapsed ? 'opacity-0 pointer-events-none' : 'opacity-100'
              )}
            >
              {t('nav.sectionManage')}
            </span>
            <span
              aria-hidden="true"
              className={cn(
                'pointer-events-none absolute left-1/2 h-px w-5 -translate-x-1/2 bg-border transition-opacity duration-150',
                collapsed ? 'opacity-100' : 'opacity-0'
              )}
            />
          </div>
          <div className="space-y-0.5">{manageItems.map(renderNavButton)}</div>
        </div>
      </div>

      {/* Footer: Sync Status + User Controls */}
      <div className="mt-3 space-y-2.5 border-t border-border/70 pt-3">
        {!collapsed ? (
          <button
            type="button"
            onClick={onCycleRefreshInterval}
            title={t('footer.autoRefreshToggleTitle')}
            className="w-full cursor-pointer overflow-hidden rounded-xl border border-border bg-card px-3 py-2.5 text-left transition-colors hover:border-border-strong focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong"
          >
            <div className="flex items-center gap-2 whitespace-nowrap text-xs">
              <span
                className={cn(
                  'h-2 w-2 shrink-0 rounded-full',
                  syncError
                    ? 'bg-amber-500 shadow-[0_0_0_3px_rgba(245,158,11,0.18)]'
                    : refreshIntervalMs > 0
                      ? 'bg-brand shadow-[0_0_0_3px_var(--brand-muted)]'
                      : 'bg-muted-foreground/50'
                )}
              />
              <span className="truncate font-medium text-foreground">
                {syncError
                  ? t('footer.syncFailed')
                  : refreshIntervalMs > 0
                    ? t('nav.liveSync')
                    : t('footer.autoRefreshPaused')}
              </span>
              <span className="ml-auto font-mono text-[11px] text-muted-foreground tabular-nums">
                {syncIntervalText}
              </span>
            </div>
            {(lastSyncText || tz) && (
              <div className="mt-1 flex items-center justify-between gap-2 whitespace-nowrap font-mono text-[10.5px] text-muted-foreground tabular-nums">
                {lastSyncText && <span className="shrink-0">{lastSyncText}</span>}
                {tz && <span className="min-w-0 truncate text-right">{tz}</span>}
              </div>
            )}
          </button>
        ) : (
          <button
            type="button"
            onClick={onCycleRefreshInterval}
            title={`${t('footer.autoRefreshToggleTitle')} (${syncIntervalText})`}
            className="flex h-8 w-full cursor-pointer items-center justify-center rounded-lg border border-border bg-card transition-colors hover:border-border-strong focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong"
          >
            <span
              className={cn(
                'h-2 w-2 rounded-full',
                syncError
                  ? 'bg-amber-500'
                  : refreshIntervalMs > 0
                    ? 'bg-brand'
                    : 'bg-muted-foreground/50'
              )}
            />
          </button>
        )}

        {/* User Profile Row + Account Popover */}
        <div ref={accountRef} className="relative">
          <div className="flex items-center overflow-hidden rounded-xl py-1">
            <button
              type="button"
              onClick={() => setAccountOpen((prev) => !prev)}
              aria-haspopup="menu"
              aria-expanded={accountOpen}
              title={t('app.accountSettings')}
              className="flex min-w-0 flex-1 cursor-pointer items-center overflow-hidden rounded-lg py-1 pl-2.5 pr-1 text-left transition-colors hover:bg-surface-2 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong"
            >
              <span className="bg-brand-gradient flex h-7 w-7 shrink-0 items-center justify-center rounded-full text-[11px] font-semibold text-white">
                {getInitials(displayName)}
              </span>
              <span
                aria-hidden={collapsed || undefined}
                className={cn(
                  'min-w-0 flex-1 whitespace-nowrap leading-tight transition-[opacity,margin] duration-200 ease-[cubic-bezier(0.22,1,0.36,1)]',
                  collapsed ? 'ml-0 opacity-0 pointer-events-none' : 'ml-2.5 opacity-100'
                )}
              >
                <span className="block truncate text-xs font-medium text-foreground">
                  {displayName}
                </span>
                <span className="block truncate text-[10.5px] text-muted-foreground">
                  {roleSub}
                </span>
              </span>
            </button>

            <div
              aria-hidden={collapsed || undefined}
              className={cn(
                'flex shrink-0 items-center gap-0.5 overflow-hidden transition-[opacity,max-width,margin] duration-200 ease-[cubic-bezier(0.22,1,0.36,1)]',
                collapsed ? 'ml-0 max-w-0 opacity-0 pointer-events-none' : 'ml-1 max-w-[64px] opacity-100'
              )}
            >
              <button
                type="button"
                tabIndex={collapsed ? -1 : undefined}
                onClick={toggleLocale}
                title={t('common.toggleLanguage')}
                aria-label={t('common.toggleLanguage')}
                className="flex h-7 w-7 cursor-pointer items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-surface-2 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong"
              >
                <Languages className="h-3.5 w-3.5" />
              </button>
              <button
                type="button"
                tabIndex={collapsed ? -1 : undefined}
                onClick={toggleTheme}
                title={t('common.toggleTheme')}
                aria-label={t('common.toggleTheme')}
                className="flex h-7 w-7 cursor-pointer items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-surface-2 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong"
              >
                {theme === 'dark' ? <Sun className="h-3.5 w-3.5" /> : <Moon className="h-3.5 w-3.5" />}
              </button>
            </div>
          </div>

          {accountOpen && (
            <div
              role="menu"
              className="tp-popover-enter-up absolute bottom-full left-0 z-50 mb-2 w-56 rounded-xl border border-border bg-card p-1.5 text-card-foreground shadow-xl"
            >
              <div className="px-2.5 py-1.5">
                <div className="truncate text-xs font-medium text-foreground">{displayName}</div>
                {isAuthenticated && user?.email && user.email !== displayName && (
                  <div className="truncate text-[11px] text-muted-foreground">{user.email}</div>
                )}
                <div className="mt-0.5 text-[10.5px] text-muted-foreground">{roleSub}</div>
              </div>
              <div className="my-1 border-t border-border" />

              {collapsed && (
                <>
                  <button
                    type="button"
                    role="menuitem"
                    onClick={toggleLocale}
                    className="flex w-full cursor-pointer items-center justify-between rounded-md px-2.5 py-2 text-left text-xs font-medium text-foreground hover:bg-surface-2"
                  >
                    <span className="flex items-center gap-2">
                      <Languages className="h-3.5 w-3.5 text-muted-foreground" />
                      <span>{t('common.toggleLanguage')}</span>
                    </span>
                    <span className="font-mono text-[11px] text-muted-foreground">
                      {locale === 'zh' ? '中文' : 'EN'}
                    </span>
                  </button>
                  <button
                    type="button"
                    role="menuitem"
                    onClick={toggleTheme}
                    className="flex w-full cursor-pointer items-center justify-between rounded-md px-2.5 py-2 text-left text-xs font-medium text-foreground hover:bg-surface-2"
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
                  className="flex w-full cursor-pointer items-center justify-between rounded-md px-2.5 py-2 text-left text-xs font-medium text-foreground hover:bg-surface-2 disabled:opacity-50"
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

              {isGuest ? (
                <button
                  type="button"
                  role="menuitem"
                  onClick={() => {
                    setAccountOpen(false);
                    onOpenLogin();
                  }}
                  className="flex w-full cursor-pointer items-center gap-2 rounded-md px-2.5 py-2 text-left text-xs font-medium text-foreground hover:bg-surface-2"
                >
                  <LogIn className="h-3.5 w-3.5 text-muted-foreground" />
                  <span>{t('app.adminLogin')}</span>
                </button>
              ) : (
                <button
                  type="button"
                  role="menuitem"
                  onClick={() => {
                    setAccountOpen(false);
                    logout();
                  }}
                  className="flex w-full cursor-pointer items-center gap-2 rounded-md px-2.5 py-2 text-left text-xs font-medium text-destructive hover:bg-surface-2"
                >
                  <LogOut className="h-3.5 w-3.5" />
                  <span>{t('app.signOut')}</span>
                </button>
              )}
            </div>
          )}
        </div>
      </div>
    </aside>
  );
}
