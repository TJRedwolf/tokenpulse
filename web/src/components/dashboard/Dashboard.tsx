import * as React from 'react';
import { AnalyticsTab } from '@/components/dashboard/AnalyticsTab';
import { CurrencyModal } from '@/components/dashboard/CurrencyModal';
import {
  DashboardHeader,
  NAV_TABS,
} from '@/components/dashboard/DashboardHeader';
import {
  DeviceActionDialogs,
  type RotatedTokenInfo,
} from '@/components/dashboard/DeviceActionDialogs';
import { FilterBar } from '@/components/dashboard/FilterBar';
import { OverviewTab } from '@/components/dashboard/OverviewTab';
import { useDashboardUrlAndPolling } from '@/components/dashboard/useDashboardUrlAndPolling';
import { DeviceGrid } from '@/components/devices/DeviceGrid';
import { Button } from '@/components/ui/button';
import { ErrorBoundary } from '@/components/ui/error-boundary';
import { useAuth } from '@/contexts/AuthContext';
import { useI18n } from '@/contexts/I18nContext';
import {
  downloadAnalyticsExport,
  updateDevice,
} from '@/lib/api';
import {
  joinDimensionValues,
  MAX_MULTI_FILTER_ITEMS,
  setDimensionValues,
  splitDimensionValues,
  toggleDimensionValue,
} from '@/lib/analyticsQuery';
import { canViewDeviceHealth } from '@/lib/utils';
import type { DeviceSummary } from '@/types/api';

const AddDeviceModal = React.lazy(() =>
  import('@/components/devices/AddDeviceModal').then((m) => ({ default: m.AddDeviceModal }))
);
const EditDeviceModal = React.lazy(() =>
  import('@/components/devices/EditDeviceModal').then((m) => ({ default: m.EditDeviceModal }))
);
const DeviceHealthModal = React.lazy(() =>
  import('@/components/devices/DeviceHealthModal').then((m) => ({ default: m.DeviceHealthModal }))
);
const PricingModal = React.lazy(() =>
  import('@/components/pricing/PricingModal').then((m) => ({ default: m.PricingModal }))
);
const UpdatesModal = React.lazy(() =>
  import('@/components/updates/UpdatesModal').then((m) => ({ default: m.UpdatesModal }))
);
const LoginModal = React.lazy(() =>
  import('@/components/auth/LoginModal').then((m) => ({ default: m.LoginModal }))
);
const ProfileCardsModal = React.lazy(() =>
  import('@/components/profile/ProfileCardsModal').then((module) => ({ default: module.ProfileCardsModal }))
);
const NotificationsModal = React.lazy(() =>
  import('@/components/notifications/NotificationsModal').then((m) => ({
    default: m.NotificationsModal,
  }))
);

export function Dashboard() {
  const { user, isAuthenticated, isGuest, hubVersion } = useAuth();
  const { t } = useI18n();

  const [addOpen, setAddOpen] = React.useState(false);
  const [pricingOpen, setPricingOpen] = React.useState(false);
  const [pricingInitialModel, setPricingInitialModel] = React.useState<string | undefined>(undefined);
  const [currencyOpen, setCurrencyOpen] = React.useState(false);
  const [updatesOpen, setUpdatesOpen] = React.useState(false);
  const [exporting, setExporting] = React.useState(false);
  const [rotatedTokenInfo, setRotatedTokenInfo] = React.useState<RotatedTokenInfo | null>(null);
  const [rotatingDevice, setRotatingDevice] = React.useState<DeviceSummary | null>(null);
  const [loginModalOpen, setLoginModalOpen] = React.useState(false);
  const [cardsOpen, setCardsOpen] = React.useState(false);
  const [notificationsOpen, setNotificationsOpen] = React.useState(false);
  const [editingDevice, setEditingDevice] = React.useState<DeviceSummary | null>(null);
  const [healthDevice, setHealthDevice] = React.useState<DeviceSummary | null>(null);
  const [deletingDevice, setDeletingDevice] = React.useState<DeviceSummary | null>(null);
  const [deletedDeviceName, setDeletedDeviceName] = React.useState<string | null>(null);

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
    pricingOpen ||
    currencyOpen ||
    updatesOpen ||
    loginModalOpen ||
    cardsOpen ||
    notificationsOpen ||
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
    applyInteractiveQuery,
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

  const activeHealthDevice =
    healthDevice && canOpenHealthDevice
      ? data?.by_device.find((device) => device.device_id === healthDevice.device_id) ?? healthDevice
      : null;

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
    (models: string[], additive?: boolean) => {
      const normalized = splitDimensionValues(joinDimensionValues(models));
      if (normalized.length === 0) return;
      applyInteractiveQuery((prev) => {
        const current = splitDimensionValues(prev.model);
        const currentSet = new Set(current);
        const allPresent = normalized.every((m) => currentSet.has(m));
        if (additive) {
          if (allPresent) {
            const removeSet = new Set(normalized);
            return setDimensionValues(
              prev,
              'model',
              current.filter((m) => !removeSet.has(m))
            );
          }
          const merged = [...current];
          for (const m of normalized) {
            if (!currentSet.has(m) && merged.length < MAX_MULTI_FILTER_ITEMS) {
              merged.push(m);
              currentSet.add(m);
            }
          }
          return setDimensionValues(prev, 'model', merged);
        }
        if (allPresent && current.length === normalized.length) {
          return setDimensionValues(prev, 'model', []);
        }
        return setDimensionValues(prev, 'model', normalized);
      }, additive);
    },
    [applyInteractiveQuery]
  );

  const handleSelectToolModel = React.useCallback(
    (tool: string, models: string[], additive?: boolean) => {
      const normalizedModels = splitDimensionValues(joinDimensionValues(models));
      const trimmedTool = tool.trim();
      if (!trimmedTool || normalizedModels.length === 0) return;
      applyInteractiveQuery((prev) => {
        const curTools = splitDimensionValues(prev.tool);
        const curModels = splitDimensionValues(prev.model);
        const curToolSet = new Set(curTools);
        const curModelSet = new Set(curModels);
        const sameTool = curTools.length === 1 && curTools[0] === trimmedTool;
        const allModelsPresent = normalizedModels.every((m) => curModelSet.has(m));
        const exactMatch = sameTool && allModelsPresent && curModels.length === normalizedModels.length;

        if (additive) {
          let next = prev;
          if (!curToolSet.has(trimmedTool) && curTools.length < MAX_MULTI_FILTER_ITEMS) {
            next = setDimensionValues(next, 'tool', [...curTools, trimmedTool]);
          }
          if (allModelsPresent && curToolSet.has(trimmedTool)) {
            const removeSet = new Set(normalizedModels);
            next = setDimensionValues(
              next,
              'model',
              curModels.filter((m) => !removeSet.has(m))
            );
            return next;
          }
          const mergedModels = [...curModels];
          for (const m of normalizedModels) {
            if (!curModelSet.has(m) && mergedModels.length < MAX_MULTI_FILTER_ITEMS) {
              mergedModels.push(m);
              curModelSet.add(m);
            }
          }
          return setDimensionValues(next, 'model', mergedModels);
        }

        if (exactMatch) {
          let next = setDimensionValues(prev, 'tool', []);
          next = setDimensionValues(next, 'model', []);
          return next;
        }
        let next = setDimensionValues(prev, 'tool', [trimmedTool]);
        next = setDimensionValues(next, 'model', normalizedModels);
        return next;
      }, additive);
    },
    [applyInteractiveQuery]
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

  const handleSelectDevice = React.useCallback((deviceId: string, additive?: boolean) => {
    setQuery((prev) => toggleDimensionValue(prev, 'device', deviceId, additive));
  }, []);

  const handleDeviceDeleted = React.useCallback(
    (removedId: string) => {
      if (healthDevice?.device_id === removedId) {
        setHealthDevice(null);
      }
      const selectedDevices = splitDimensionValues(query.device);
      if (selectedDevices.includes(removedId)) {
        setQuery((prev) =>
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
    [healthDevice?.device_id, query.device, loadAnalytics]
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
  const activeTabMeta = NAV_TABS.find((tab) => tab.id === activeTab) ?? NAV_TABS[0];

  return (
    <div className="min-h-screen bg-background text-foreground">
      <DashboardHeader
        activeTab={activeTab}
        onSelectTab={selectTab}
        deviceCounts={deviceCounts}
        hasUpdates={hasUpdates}
        loading={loading}
        anyModalOpen={anyModalOpen}
        onRefresh={() => loadAnalytics()}
        onOpenUpdates={() => setUpdatesOpen(true)}
        onOpenCurrency={() => setCurrencyOpen(true)}
        onOpenPricing={() => setPricingOpen(true)}
        onOpenNotifications={() => setNotificationsOpen(true)}
        onOpenCards={() => setCardsOpen(true)}
        onOpenLogin={() => setLoginModalOpen(true)}
        onTeamShareUpdated={() => {
          setResult(null);
          setQuery((prev) => ({ ...prev }));
        }}
        onError={setError}
      />

      {/* Main Content */}
      <main className="mx-auto max-w-[1440px] space-y-4 px-4 pb-8 pt-3 sm:px-6">
        <ErrorBoundary onReset={() => loadAnalytics()}>
          <FilterBar
            selection={selection}
            query={query}
            filters={result?.data.filters}
            projectAliases={isAuthenticated ? projectAliases : undefined}
            period={isStale ? undefined : data?.period}
            previous={isStale ? undefined : data?.previous}
            allowCalendar={isAuthenticated}
            showCompare={activeTab !== 'devices'}
            onChange={setQuery}
            exporting={exporting}
            modalOpen={anyModalOpen}
            onExport={async (format) => {
              if (exporting) return;
              setExporting(true);
              try {
                await downloadAnalyticsExport(query, format);
              } catch (err) {
                setError(err instanceof Error ? err.message : t('export.failed'));
              } finally {
                setExporting(false);
              }
            }}
          />

          {isGuest && query !== selection && (
            <div className="flex items-center justify-between gap-3 rounded-lg border border-border bg-card px-4 py-2 text-xs">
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

          {error && (
            <div className="rounded-lg border border-destructive/30 bg-destructive/10 px-4 py-2.5 text-xs text-destructive">
              {error}
            </div>
          )}

          {partialHistory && (
            <p role="status" className="rounded-lg border border-amber-500/30 bg-amber-500/5 px-4 py-2 text-xs text-amber-700 dark:text-amber-400">
              {t(noRetainedRecords ? 'filter.noRetainedRecords' : 'filter.partialHistory')}
            </p>
          )}

          <div
            role="tabpanel"
            id={`dashboard-tabpanel-${activeTab}`}
            aria-label={t(activeTabMeta.labelKey)}
            className="space-y-4"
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
                  setPricingOpen(true);
                }}
                onManageBudgets={() => setNotificationsOpen(true)}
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

            {activeTab === 'devices' && (
              !result && loading ? (
                <div className="rounded-lg border border-border bg-card p-4 shadow-xs dark:shadow-none sm:px-5">
                  <div className="flex items-center justify-between gap-3">
                    <div className="flex items-center gap-2">
                      <div className="h-4 w-28 animate-pulse rounded bg-muted" />
                      <div className="h-4 w-24 animate-pulse rounded bg-muted/70" />
                    </div>
                    <div className="h-8 w-28 animate-pulse rounded-md bg-muted" />
                  </div>
                  <div className="mt-4 grid grid-cols-1 gap-3.5 md:grid-cols-2 xl:grid-cols-3 2xl:grid-cols-4">
                    {Array.from({ length: 4 }).map((_, i) => (
                      <div
                        key={i}
                        className="animate-pulse rounded-lg border border-border bg-background/50 p-4"
                      >
                        <div className="flex items-center justify-between gap-2">
                          <div className="h-4 w-28 rounded bg-muted" />
                          <div className="h-5 w-14 rounded-full bg-muted" />
                        </div>
                        <div className="mt-3 grid grid-cols-2 gap-2">
                          <div className="h-10 rounded bg-muted/60" />
                          <div className="h-10 rounded bg-muted/60" />
                        </div>
                        <div className="mt-3 h-3 w-3/4 rounded bg-muted/50" />
                        <div className="mt-3 flex gap-1.5">
                          <div className="h-5 w-16 rounded bg-muted/60" />
                          <div className="h-5 w-14 rounded bg-muted/60" />
                        </div>
                      </div>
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
                  onViewHealth={isAuthenticated ? setHealthDevice : undefined}
                  onSelectDevice={handleSelectDevice}
                  onAddDevice={() => {
                    if (isAuthenticated) {
                      setAddOpen(true);
                    }
                  }}
                  onEditDevice={(d) => {
                    if (isAuthenticated) setEditingDevice(d);
                  }}
                  onDeleteDevice={(d) => {
                    if (isAuthenticated) {
                      setDeletingDevice(d);
                    }
                  }}
                  onRotateToken={(d) => {
                    if (isAuthenticated) {
                      setRotatingDevice(d);
                    }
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
              )
            )}
          </div>
        </ErrorBoundary>

        <footer className="mt-8 flex flex-wrap items-center justify-between gap-2 border-t border-border/70 pt-4 font-mono text-[11px] text-muted-foreground">
          <span className="tabular-nums">
            TokenPulse{formattedVersion ? ` ${formattedVersion}` : ''}
          </span>
          <div className="flex flex-wrap items-center gap-2 tabular-nums">
            <button
              type="button"
              onClick={cycleRefreshInterval}
              title={t('footer.autoRefreshToggleTitle')}
              className="cursor-pointer rounded px-1.5 py-0.5 text-muted-foreground transition-colors hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-border-strong"
            >
              {refreshIntervalMs > 0
                ? t('footer.autoRefreshInterval', { seconds: refreshIntervalMs / 1000 })
                : t('footer.autoRefreshPaused')}
            </button>
            {lastSyncText && (
              <span>· {t('footer.lastSync', { time: lastSyncText })}</span>
            )}
            {syncError && (
              <span
                title={syncError}
                className="text-amber-700 dark:text-amber-400"
              >
                · {t('footer.syncFailed')}
              </span>
            )}
          </div>
        </footer>
      </main>

      {stagedSelection && (
        <div
          role="status"
          aria-live="polite"
          className="fixed bottom-5 left-1/2 z-40 flex -translate-x-1/2 items-center gap-2.5 rounded-full border border-emerald-500/45 bg-card/95 px-3.5 py-2 text-xs text-foreground shadow-lg backdrop-blur-sm"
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

      {/* Lazy-loaded Modals */}
      <ErrorBoundary
        onReset={() => {
          setAddOpen(false);
          setHealthDevice(null);
          setEditingDevice(null);
          setPricingOpen(false);
          setCurrencyOpen(false);
          setUpdatesOpen(false);
          setCardsOpen(false);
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

          {pricingOpen && (
            <PricingModal
              open={pricingOpen}
              onOpenChange={(open) => {
                setPricingOpen(open);
                if (!open) setPricingInitialModel(undefined);
              }}
              onUpdated={() => loadAnalytics()}
              canEdit={isAdmin}
              initialModel={pricingInitialModel}
            />
          )}

          {currencyOpen && (
            <CurrencyModal
              open={currencyOpen}
              onOpenChange={setCurrencyOpen}
            />
          )}

          {updatesOpen && (
            <UpdatesModal
              open={updatesOpen}
              onOpenChange={setUpdatesOpen}
              devices={data?.filters.devices ?? data?.by_device ?? []}
              isAdmin={isAdmin}
              currentUserId={user?.id}
              updatesInfo={updatesInfo}
              onUpdatesChange={setUpdatesInfo}
              onRefreshAnalytics={() => loadAnalytics()}
            />
          )}

          {isAuthenticated && user?.id && cardsOpen && (
            <ProfileCardsModal onOpenChange={setCardsOpen} />
          )}

          {isAuthenticated && user?.id && notificationsOpen && (
            <NotificationsModal
              open={notificationsOpen}
              onOpenChange={setNotificationsOpen}
              currentUserId={user.id}
              isAdmin={isAdmin}
              userTeamGroup={user?.team_group}
              userShareTeamView={user?.share_team_view}
              onBudgetsChanged={loadBudgetStatusQuiet}
            />
          )}

          {loginModalOpen && (
            <LoginModal
              open={loginModalOpen}
              onOpenChange={setLoginModalOpen}
            />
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
