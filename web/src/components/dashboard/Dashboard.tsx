import * as React from 'react';
import { Plus } from 'lucide-react';
import { AnalyticsTab } from '@/components/dashboard/AnalyticsTab';
import { CommandPalette } from '@/components/dashboard/CommandPalette';
import { CurrencyModal } from '@/components/dashboard/CurrencyModal';
import { DashboardSidebar, SIDEBAR_NAV_ITEMS } from '@/components/dashboard/DashboardSidebar';
import {
  DeviceActionDialogs,
  type RotatedTokenInfo,
} from '@/components/dashboard/DeviceActionDialogs';
import { FilterBar } from '@/components/dashboard/FilterBar';
import { MobileBottomNav } from '@/components/dashboard/MobileBottomNav';
import { OverviewTab } from '@/components/dashboard/OverviewTab';
import { useDashboardUrlAndPolling } from '@/components/dashboard/useDashboardUrlAndPolling';
import { DeviceGrid } from '@/components/devices/DeviceGrid';
import { Button } from '@/components/ui/button';
import { ErrorBoundary } from '@/components/ui/error-boundary';
import { useAuth } from '@/contexts/AuthContext';
import { useCurrency } from '@/contexts/CurrencyContext';
import { useI18n } from '@/contexts/I18nContext';
import { downloadAnalyticsExport, updateDevice } from '@/lib/api';
import {
  clearDimensions,
  dimensionFilterValues,
  guestAnalyticsQuery,
  isDimensionReset,
  MAX_MULTI_FILTER_ITEMS,
  modelFilterValues,
  type MultiDimensionKey,
  sameDimensions,
  setDimensionValues,
  splitDimensionValues,
  toggleDimensionValue,
} from '@/lib/analyticsQuery';
import { isMonitoringTab } from '@/lib/dashboardNav';
import { canViewDeviceHealth } from '@/lib/utils';
import type { AnalyticsQuery, DeviceSummary } from '@/types/api';

const AddDeviceModal = React.lazy(() =>
  import('@/components/devices/AddDeviceModal').then((m) => ({ default: m.AddDeviceModal }))
);
const EditDeviceModal = React.lazy(() =>
  import('@/components/devices/EditDeviceModal').then((m) => ({ default: m.EditDeviceModal }))
);
const DeviceHealthModal = React.lazy(() =>
  import('@/components/devices/DeviceHealthModal').then((m) => ({ default: m.DeviceHealthModal }))
);
const PricingPage = React.lazy(() =>
  import('@/components/pricing/PricingModal').then((m) => ({ default: m.PricingPage }))
);
const UpdatesPage = React.lazy(() =>
  import('@/components/updates/UpdatesModal').then((m) => ({ default: m.UpdatesPage }))
);
const LoginModal = React.lazy(() =>
  import('@/components/auth/LoginModal').then((m) => ({ default: m.LoginModal }))
);
const ProfileCardsPage = React.lazy(() =>
  import('@/components/profile/ProfileCardsModal').then((m) => ({ default: m.ProfileCardsPage }))
);
const NotificationsPage = React.lazy(() =>
  import('@/components/notifications/NotificationsModal').then((m) => ({
    default: m.NotificationsPage,
  }))
);

const SIDEBAR_COLLAPSED_KEY = 'tokenpulse_sidebar_collapsed';

function readGuestOwner(): string | undefined {
  const owner = typeof window !== 'undefined' && window.history.state?.tokenpulseGuestOwner;
  return typeof owner === 'string' ? owner : undefined;
}

function readInitialSidebarCollapsed(): boolean {
  try {
    return typeof window !== 'undefined' && localStorage.getItem(SIDEBAR_COLLAPSED_KEY) === '1';
  } catch {
    return false;
  }
}

export function Dashboard() {
  const { user, isAuthenticated, isGuest, hubVersion } = useAuth();
  const { currency, symbol } = useCurrency();
  const { t } = useI18n();

  const [sidebarCollapsed, setSidebarCollapsed] = React.useState<boolean>(readInitialSidebarCollapsed);
  const [commandOpen, setCommandOpen] = React.useState(false);

  const [addOpen, setAddOpen] = React.useState(false);
  const [pricingInitialModel, setPricingInitialModel] = React.useState<string | undefined>(undefined);
  const [currencyOpen, setCurrencyOpen] = React.useState(false);
  const [exporting, setExporting] = React.useState(false);
  const [rotatedTokenInfo, setRotatedTokenInfo] = React.useState<RotatedTokenInfo | null>(null);
  const [rotatingDevice, setRotatingDevice] = React.useState<DeviceSummary | null>(null);
  const [loginModalOpen, setLoginModalOpen] = React.useState(false);
  const [editingDevice, setEditingDevice] = React.useState<DeviceSummary | null>(null);
  const [healthDevice, setHealthDevice] = React.useState<DeviceSummary | null>(null);
  const [deletingDevice, setDeletingDevice] = React.useState<DeviceSummary | null>(null);
  const [deletedDeviceName, setDeletedDeviceName] = React.useState<string | null>(null);

  const toggleSidebarCollapsed = React.useCallback(() => {
    setSidebarCollapsed((prev) => {
      const next = !prev;
      try {
        localStorage.setItem(SIDEBAR_COLLAPSED_KEY, next ? '1' : '0');
      } catch {
        // ignore storage errors
      }
      return next;
    });
  }, []);

  const role = (isGuest ? 'guest' : user?.role || 'member').toLowerCase();
  const isAdmin = isAuthenticated && role === 'admin';
  const canOpenHealthDevice = Boolean(
    healthDevice && isAuthenticated && canViewDeviceHealth(user?.id, healthDevice.owner, isAdmin)
  );

  React.useEffect(() => {
    if (healthDevice && !canOpenHealthDevice) {
      setHealthDevice(null);
    }
  }, [healthDevice, canOpenHealthDevice]);

  const anyModalOpen =
    addOpen ||
    currencyOpen ||
    loginModalOpen ||
    commandOpen ||
    Boolean(editingDevice) ||
    canOpenHealthDevice ||
    Boolean(deletingDevice) ||
    Boolean(deletedDeviceName) ||
    Boolean(rotatingDevice) ||
    Boolean(rotatedTokenInfo);

  const {
    selection,
    setQuery,
    stagedSelection,
    updateStagedSelection,
    commitStagedSelection,
    applyInteractiveQuery: applyQuery,
    activeTab,
    selectTab,
    query,
    visualQuery,
    result,
    setResult,
    data,
    isStale,
    dataQuery,
    drilling,
    dataDrilling,
    noRetainedRecords,
    partialHistory,
    dataPartialHistory,
    loading,
    error,
    setError,
    syncError,
    lastSyncedAt,
    refreshIntervalMs,
    cycleRefreshInterval,
    updatesInfo,
    setUpdatesInfo,
    budgetStatuses,
    projectAliases,
    loadAnalytics,
    loadBudgetStatusQuiet,
  } = useDashboardUrlAndPolling({ paused: anyModalOpen });

  // Login remounts Dashboard. Keep the original owner on the history entry while
  // the URL and guest requests use the remaining filters.
  const [guestOwner, setGuestOwner] = React.useState(readGuestOwner);
  if (isGuest && selection.owner !== undefined) {
    const { owner, ...visible } = selection;
    setGuestOwner(owner);
    setQuery(visible);
  } else if (isAuthenticated && guestOwner !== undefined) {
    setGuestOwner(undefined);
    if (!selection.owner) {
      setQuery(setDimensionValues(selection, 'owner', splitDimensionValues(guestOwner)));
    }
  }

  React.useEffect(() => {
    const restoreOwner = () => setGuestOwner(readGuestOwner());
    window.addEventListener('popstate', restoreOwner);
    return () => window.removeEventListener('popstate', restoreOwner);
  }, []);

  // URL sync creates a new history entry on filter or tab changes.
  React.useEffect(() => {
    if (!isGuest || readGuestOwner() === guestOwner) return;
    const state = { ...window.history.state };
    if (guestOwner) state.tokenpulseGuestOwner = guestOwner;
    else delete state.tokenpulseGuestOwner;
    window.history.replaceState(state, '');
  }, [isGuest, guestOwner, selection, activeTab]);

  const refreshAnalyticsSilently = React.useCallback(() => {
    void loadAnalytics({ silent: true });
  }, [loadAnalytics]);

  const activeHealthDevice =
    healthDevice && canOpenHealthDevice
      ? data?.by_device.find((device) => device.device_id === healthDevice.device_id) ?? healthDevice
      : null;

  const applyInteractiveQuery = React.useCallback(
    (update: (prev: AnalyticsQuery) => AnalyticsQuery, additive?: boolean) => {
      const base = additive && stagedSelection ? stagedSelection : selection;
      const next = update(base);
      // Reject before applyQuery clears any pending modifier selection.
      if (next === base) return;
      if (additive) updateStagedSelection(next);
      else applyQuery((prev) => (prev === base ? next : update(prev)));
    },
    [applyQuery, selection, stagedSelection, updateStagedSelection]
  );

  const handleFilterChange = React.useCallback(
    (next: AnalyticsQuery) => {
      if (next === selection) return;
      if (isDimensionReset(next)) {
        if (isGuest) setGuestOwner(undefined);
        // Commit the draft without carrying its reset marker into later edits.
        applyQuery(() => ({ ...next }));
        return;
      }
      // A guest preset can match the fallback even when the raw range changes.
      const { range, from, to, tz, compare } = next;
      const dateChanged =
        range !== selection.range || from !== selection.from || to !== selection.to || tz !== selection.tz;
      // Repeated presets copy the visible query, which omits guest comparison and drill-down filters.
      if (!dateChanged && compare === query.compare && sameDimensions(query, next)) return;
      const timeChanged = dateChanged || compare !== selection.compare;
      const timeOnly = timeChanged && sameDimensions(query, isGuest ? guestAnalyticsQuery(next) : next);
      if (stagedSelection) {
        if (timeOnly) {
          const staged = { ...stagedSelection, range, from, to, tz, compare };
          updateStagedSelection(isGuest ? guestAnalyticsQuery(staged) : staged);
        } else {
          updateStagedSelection(null);
        }
      }
      // Preserve committed drill-down filters for login, never in the guest draft.
      setQuery(isGuest && timeOnly ? { ...selection, range, from, to, tz, compare } : next);
    },
    [applyQuery, isGuest, query, selection, setQuery, stagedSelection, updateStagedSelection]
  );

  const handleCommandFilter = (key: MultiDimensionKey, value: string) => {
    if (key === 'tool' && value.includes(',')) return;
    const next = setDimensionValues(selection, key, [value]);
    if (next === selection) return;
    // Re-selecting the current value is still an explicit dimension choice.
    applyQuery(() => next);
    if (!isMonitoringTab(activeTab)) selectTab('overview');
  };

  const handleSelectTool = React.useCallback(
    (tool: string, additive?: boolean) => {
      applyInteractiveQuery((prev) => toggleDimensionValue(prev, 'tool', tool, additive), additive);
    },
    [applyInteractiveQuery]
  );

  const handleSelectModel = React.useCallback(
    (model: string, additive?: boolean) => {
      applyInteractiveQuery((prev) => toggleDimensionValue(prev, 'model', model, additive), additive);
    },
    [applyInteractiveQuery]
  );

  const handleSelectModels = React.useCallback(
    (models: string[], additive?: boolean, requestedTools: string[] = []) => {
      const normalized = modelFilterValues(models);
      if (!normalized?.length) return;

      applyInteractiveQuery((prev) => {
        const current = modelFilterValues([prev.model ?? '']);
        if (!current) return prev;
        const tools = dimensionFilterValues('tool', prev.tool ?? '');
        if (!tools) return prev;
        const hasTools = requestedTools.every((tool) => tools.includes(tool));
        const allPresent = hasTools && normalized.every((model) => current.includes(model));

        if (additive) {
          if (allPresent) {
            return setDimensionValues(prev, 'model', current.filter((m) => !normalized.includes(m)));
          }
          const mergedTools = new Set([...tools, ...requestedTools]);
          if (mergedTools.size > MAX_MULTI_FILTER_ITEMS) return prev;
          // A rejected model union must leave the tool and session untouched too.
          const next = setDimensionValues(prev, 'model', [...current, ...normalized]);
          if (next === prev || hasTools) return next;
          return setDimensionValues(next, 'tool', [...mergedTools]);
        }

        const exactMatch =
          allPresent && current.length === normalized.length &&
          (!requestedTools.length || tools.length === requestedTools.length);
        const next = requestedTools.length
          ? setDimensionValues(prev, 'tool', exactMatch ? [] : requestedTools)
          : prev;
        return setDimensionValues(next, 'model', exactMatch ? [] : normalized);
      }, additive);
    },
    [applyInteractiveQuery]
  );

  const handleSelectToolModel = React.useCallback(
    (tool: string, models: string[], additive?: boolean) => {
      if (tool.includes(',')) return;
      const tools = dimensionFilterValues('tool', tool);
      if (tools?.length) handleSelectModels(models, additive, tools);
    },
    [handleSelectModels]
  );

  const handleSelectOwner = React.useCallback(
    (ownerId: string, additive?: boolean) => {
      applyInteractiveQuery(
        (prev) => toggleDimensionValue(prev, 'owner', ownerId, additive),
        additive
      );
    },
    [applyInteractiveQuery]
  );

  const handleSelectDevice = React.useCallback(
    (deviceId: string, additive?: boolean) => {
      const next = toggleDimensionValue(selection, 'device', deviceId, additive);
      if (next !== selection) handleFilterChange(next);
    },
    [handleFilterChange, selection]
  );

  const handleDeviceDeleted = React.useCallback(
    (removedId: string) => {
      if (healthDevice?.device_id === removedId) {
        setHealthDevice(null);
      }
      const selectedDevices = splitDimensionValues(query.device);
      if (selectedDevices.includes(removedId)) {
        applyQuery((prev) =>
          setDimensionValues(
            prev,
            'device',
            splitDimensionValues(prev.device).filter((id) => id !== removedId)
          )
        );
      } else {
        loadAnalytics();
      }
    },
    [healthDevice?.device_id, query.device, loadAnalytics, applyQuery]
  );

  const handleExport = React.useCallback(
    async (format: 'csv' | 'json') => {
      if (exporting) return;
      setExporting(true);
      try {
        await downloadAnalyticsExport(query, format);
      } catch (err) {
        setError(err instanceof Error ? err.message : t('export.failed'));
      } finally {
        setExporting(false);
      }
    },
    [exporting, query, setError, t]
  );

  const hasUpdates = Boolean(
    updatesInfo?.hub.update_available || (updatesInfo?.outdated_devices ?? 0) > 0
  );
  const displayVersion = updatesInfo?.hub.current_version || hubVersion;
  const formattedVersion = displayVersion
    ? displayVersion.toLowerCase() === 'dev'
      ? 'dev'
      : /^[vV]/.test(displayVersion)
        ? displayVersion
        : `v${displayVersion}`
    : '';
  const lastSyncText = lastSyncedAt
    ? lastSyncedAt.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit' })
    : '';
  const deviceCounts = React.useMemo(() => {
    if (!data) return null;
    const total = data.by_device.length;
    const online = data.by_device.filter((d) => d.online).length;
    return { online, total };
  }, [data]);

  const activeNavMeta = SIDEBAR_NAV_ITEMS.find((tab) => tab.id === activeTab) ?? SIDEBAR_NAV_ITEMS[0];
  const activeTitle = t(activeNavMeta.labelKey);
  const showMonitoringBar = isMonitoringTab(activeTab);
  const hasActiveFilters = Boolean(
    (isGuest && guestOwner) ||
    selection.group ||
      selection.tag ||
      selection.owner ||
      selection.device ||
      selection.tool ||
      selection.model ||
      selection.project ||
      selection.session
  );

  return (
    <div className="min-h-screen bg-background text-foreground md:flex">
      <DashboardSidebar
        activeTab={activeTab}
        onSelectTab={(tab) => {
          if (tab !== 'pricing') setPricingInitialModel(undefined);
          selectTab(tab);
        }}
        collapsed={sidebarCollapsed}
        onToggleCollapsed={toggleSidebarCollapsed}
        deviceCounts={deviceCounts}
        hasUpdates={hasUpdates}
        formattedVersion={formattedVersion}
        refreshIntervalMs={refreshIntervalMs}
        onCycleRefreshInterval={cycleRefreshInterval}
        lastSyncText={lastSyncText}
        syncError={syncError}
        tz={query.tz}
        onOpenCommandPalette={() => setCommandOpen(true)}
        onOpenLogin={() => setLoginModalOpen(true)}
        onTeamShareUpdated={() => {
          setResult(null);
          setQuery((prev) => ({ ...prev }));
        }}
        onError={setError}
      />

      <div className="min-w-0 flex-1">
        <MobileBottomNav
          activeTab={activeTab}
          activeTitle={activeTitle}
          onSelectTab={(tab) => {
            if (tab !== 'pricing') setPricingInitialModel(undefined);
            selectTab(tab);
          }}
          hasUpdates={hasUpdates}
          formattedVersion={formattedVersion}
          refreshIntervalMs={refreshIntervalMs}
          onCycleRefreshInterval={cycleRefreshInterval}
          lastSyncText={lastSyncText}
          onOpenCommandPalette={() => setCommandOpen(true)}
          onOpenCurrency={() => setCurrencyOpen(true)}
          onOpenLogin={() => setLoginModalOpen(true)}
          onTeamShareUpdated={() => {
            setResult(null);
            setQuery((prev) => ({ ...prev }));
          }}
          onError={setError}
        />

        <main className="mx-auto max-w-[1600px] px-4 pb-24 sm:px-7 md:pb-10">
          <ErrorBoundary onReset={() => loadAnalytics()}>
            {showMonitoringBar && (
              <FilterBar
                pageTitle={activeTitle}
                selection={selection}
                query={query}
                filters={result?.data.filters}
                projectAliases={isAuthenticated ? projectAliases : undefined}
                period={isStale ? undefined : data?.period}
                previous={isStale ? undefined : data?.previous}
                allowCalendar={isAuthenticated}
                showCompare={activeTab !== 'devices'}
                onChange={handleFilterChange}
                exporting={exporting}
                modalOpen={anyModalOpen}
                currencyLabel={`${symbol} ${currency}`}
                onOpenCurrency={() => setCurrencyOpen(true)}
                onRefresh={() => loadAnalytics()}
                loading={loading}
                onExport={activeTab !== 'devices' ? handleExport : undefined}
                primaryAction={
                  activeTab === 'devices' && isAuthenticated ? (
                    <Button
                      size="sm"
                      onClick={() => setAddOpen(true)}
                      className="h-8 gap-1.5 rounded-lg bg-brand px-3 text-xs font-semibold text-white hover:bg-brand/90 dark:text-zinc-950"
                    >
                      <Plus className="h-3.5 w-3.5" />
                      <span>{t('device.addDevice')}</span>
                    </Button>
                  ) : undefined
                }
              />
            )}

            <div className={showMonitoringBar ? 'mt-5 space-y-5' : ''}>
              {showMonitoringBar && isGuest && query !== selection && (
                <div className="flex items-center justify-between gap-3 rounded-xl border border-border bg-card px-4 py-2.5 text-xs">
                  <span>{t('filter.dateLogin')}</span>
                  <Button
                    size="sm"
                    className="shrink-0"
                    onClick={() => setLoginModalOpen(true)}
                  >
                    {t('login.submit')}
                  </Button>
                </div>
              )}

              {showMonitoringBar && error && (
                <div className="rounded-xl border border-destructive/30 bg-destructive/10 px-4 py-2.5 text-xs text-destructive">
                  {error}
                </div>
              )}

              {showMonitoringBar && partialHistory && (
                <p
                  role="status"
                  className="rounded-xl border border-amber-500/30 bg-amber-500/5 px-4 py-2 text-xs text-amber-700 dark:text-amber-400"
                >
                  {t(noRetainedRecords ? 'filter.noRetainedRecords' : 'filter.partialHistory')}
                </p>
              )}

              <div
                role="tabpanel"
                id={`dashboard-tabpanel-${activeTab}`}
                aria-label={activeTitle}
                className="space-y-5"
              >
                {activeTab === 'overview' && (
                  <OverviewTab
                    data={data}
                    hasResult={Boolean(result)}
                    loading={loading}
                    isStale={isStale}
                    query={query}
                    dataQuery={dataQuery}
                    visualQuery={visualQuery}
                    drilling={drilling}
                    dataDrilling={dataDrilling}
                    noRetainedRecords={noRetainedRecords}
                    partialHistory={partialHistory}
                    dataPartialHistory={dataPartialHistory}
                    isAuthenticated={isAuthenticated}
                    isAdmin={isAdmin}
                    hasUserId={Boolean(user?.id)}
                    budgetStatuses={budgetStatuses}
                    onOpenDevices={() => selectTab('devices')}
                    onAddModelPrice={(model) => {
                      setPricingInitialModel(model);
                      selectTab('pricing');
                    }}
                    onManageBudgets={() => selectTab('notifications')}
                    onSelectTool={handleSelectTool}
                    onSelectModel={handleSelectModel}
                    onSelectModels={handleSelectModels}
                    onSelectOwner={handleSelectOwner}
                  />
                )}

                {activeTab === 'analytics' && (
                  <AnalyticsTab
                    data={data}
                    hasResult={Boolean(result)}
                    loading={loading}
                    noRetainedRecords={noRetainedRecords}
                    dataQuery={dataQuery}
                    visualQuery={visualQuery}
                    onSelectModel={handleSelectModel}
                    onSelectTool={handleSelectTool}
                    onSelectToolModel={handleSelectToolModel}
                    onSelectModels={handleSelectModels}
                  />
                )}

                {activeTab === 'devices' &&
                  (!result && loading ? (
                    <div className="space-y-4">
                      <div className="grid grid-cols-2 gap-4 xl:grid-cols-4">
                        {Array.from({ length: 4 }).map((_, i) => (
                          <div key={i} className="h-20 animate-pulse rounded-2xl border border-border bg-card" />
                        ))}
                      </div>
                      <div className="grid grid-cols-1 gap-4 lg:grid-cols-2 2xl:grid-cols-3">
                        {Array.from({ length: 3 }).map((_, i) => (
                          <div key={i} className="h-60 animate-pulse rounded-2xl border border-border bg-card" />
                        ))}
                      </div>
                    </div>
                  ) : (
                    <DeviceGrid
                      devices={data?.by_device ?? []}
                      byTool={data?.by_tool ?? []}
                      selectedDeviceId={query.device}
                      currentUserId={user?.id}
                      isAdmin={isAdmin}
                      canAdd={isAuthenticated}
                      latestVersion={updatesInfo?.latest_release?.tag_name}
                      onOpenUpdates={() => selectTab('updates')}
                      onViewHealth={isAuthenticated ? setHealthDevice : undefined}
                      onSelectDevice={handleSelectDevice}
                      onAddDevice={() => {
                        if (isAuthenticated) setAddOpen(true);
                      }}
                      onEditDevice={(d) => {
                        if (isAuthenticated) setEditingDevice(d);
                      }}
                      onDeleteDevice={(d) => {
                        if (isAuthenticated) setDeletingDevice(d);
                      }}
                      onRotateToken={(d) => {
                        if (isAuthenticated) setRotatingDevice(d);
                      }}
                      onToggleDisabled={async (d) => {
                        if (!isAuthenticated) return;
                        try {
                          await updateDevice(d.device_id, { disabled: !d.disabled });
                          loadAnalytics();
                        } catch (err) {
                          setError(err instanceof Error ? err.message : t('device.toggleFailed'));
                        }
                      }}
                    />
                  ))}

                <React.Suspense
                  fallback={
                    <div className="space-y-4 py-6">
                      <div className="h-12 w-64 animate-pulse rounded-xl bg-muted/60" />
                      <div className="h-64 animate-pulse rounded-2xl border border-border bg-card" />
                    </div>
                  }
                >
                  {activeTab === 'notifications' && isAuthenticated && user?.id && (
                    <NotificationsPage
                      currentUserId={user.id}
                      isAdmin={isAdmin}
                      userTeamGroup={user?.team_group}
                      userShareTeamView={user?.share_team_view}
                      onBudgetsChanged={loadBudgetStatusQuiet}
                    />
                  )}

                  {activeTab === 'pricing' && (
                    <PricingPage
                      onUpdated={() => loadAnalytics()}
                      canEdit={isAdmin}
                      initialModel={pricingInitialModel}
                    />
                  )}

                  {activeTab === 'updates' && (
                    <UpdatesPage
                      devices={data?.filters.devices ?? data?.by_device ?? []}
                      isAdmin={isAdmin}
                      currentUserId={user?.id}
                      updatesInfo={updatesInfo}
                      onUpdatesChange={setUpdatesInfo}
                      onRefreshAnalytics={refreshAnalyticsSilently}
                    />
                  )}

                  {activeTab === 'cards' && isAuthenticated && user?.id && <ProfileCardsPage />}
                </React.Suspense>
              </div>
            </div>
          </ErrorBoundary>
        </main>
      </div>

      {stagedSelection && (
        <div
          role="status"
          aria-live="polite"
          className="fixed bottom-20 left-1/2 z-40 flex -translate-x-1/2 items-center gap-2.5 rounded-full border border-emerald-500/45 bg-card/95 px-3.5 py-2 text-xs text-foreground shadow-lg backdrop-blur-sm md:bottom-5"
        >
          <span className="h-2 w-2 shrink-0 rounded-full bg-emerald-500" aria-hidden="true" />
          <span className="whitespace-nowrap font-medium">
            {t('filter.multiSelectStaging', {
              count:
                splitDimensionValues(stagedSelection.tool).length +
                splitDimensionValues(stagedSelection.model).length +
                splitDimensionValues(stagedSelection.owner).length +
                splitDimensionValues(stagedSelection.device).length,
            })}
          </span>
          <Button
            type="button"
            size="sm"
            className="h-6 rounded-full px-2.5 text-[11px]"
            onClick={commitStagedSelection}
          >
            {t('filter.apply')}
          </Button>
          <button
            type="button"
            onClick={() => updateStagedSelection(null)}
            className="cursor-pointer rounded-full px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
          >
            {t('common.cancel')}
          </button>
        </div>
      )}

      {/* Command Palette (⌘K) */}
      <CommandPalette
        open={commandOpen}
        onOpenChange={setCommandOpen}
        filters={result?.data.filters}
        hasActiveFilters={hasActiveFilters}
        onSelectTab={(tab) => {
          if (tab !== 'pricing') setPricingInitialModel(undefined);
          selectTab(tab);
        }}
        onFilterTool={(tool) => handleCommandFilter('tool', tool)}
        onFilterModel={(model) => handleCommandFilter('model', model)}
        onFilterDevice={(deviceId) => handleCommandFilter('device', deviceId)}
        onFilterGroup={(group) => handleCommandFilter('group', group)}
        onClearFilters={() => handleFilterChange(clearDimensions(selection))}
        onAddDevice={isAuthenticated ? () => setAddOpen(true) : undefined}
        onRefresh={() => loadAnalytics()}
        onOpenCurrency={() => setCurrencyOpen(true)}
        onExport={handleExport}
      />

      {/* Lightweight Action Modals */}
      <ErrorBoundary
        onReset={() => {
          setAddOpen(false);
          setHealthDevice(null);
          setEditingDevice(null);
          setCurrencyOpen(false);
          setLoginModalOpen(false);
        }}
      >
        <React.Suspense fallback={null}>
          {addOpen && (
            <AddDeviceModal
              open={addOpen}
              onOpenChange={setAddOpen}
              onCreated={() => loadAnalytics()}
            />
          )}

          {activeHealthDevice && (
            <DeviceHealthModal
              key={activeHealthDevice.device_id}
              device={activeHealthDevice}
              onClose={() => setHealthDevice(null)}
            />
          )}

          {editingDevice && (
            <EditDeviceModal
              device={editingDevice}
              open={Boolean(editingDevice)}
              onOpenChange={(open) => {
                if (!open) setEditingDevice(null);
              }}
              onSaved={() => loadAnalytics()}
            />
          )}

          {currencyOpen && (
            <CurrencyModal open={currencyOpen} onOpenChange={setCurrencyOpen} />
          )}

          {loginModalOpen && (
            <LoginModal open={loginModalOpen} onOpenChange={setLoginModalOpen} />
          )}
        </React.Suspense>
      </ErrorBoundary>

      <DeviceActionDialogs
        deletingDevice={deletingDevice}
        onDeletingDeviceChange={setDeletingDevice}
        deletedDeviceName={deletedDeviceName}
        onDeletedDeviceNameChange={setDeletedDeviceName}
        onDeviceDeleted={handleDeviceDeleted}
        rotatingDevice={rotatingDevice}
        onRotatingDeviceChange={setRotatingDevice}
        rotatedTokenInfo={rotatedTokenInfo}
        onRotatedTokenInfoChange={setRotatedTokenInfo}
        onError={setError}
      />
    </div>
  );
}
