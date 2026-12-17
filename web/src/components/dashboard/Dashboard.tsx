import * as React from 'react';
import {
  ArrowUpCircle,
  BarChart3,
  Bell,
  Check,
  ChevronDown,
  Coins,
  Container,
  Copy,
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
  Terminal,
  User,
  Users,
} from 'lucide-react';
import { ActivityHeatmap } from '@/components/dashboard/ActivityHeatmap';
import { BreakdownCharts } from '@/components/dashboard/BreakdownCharts';
import { BudgetProgress } from '@/components/dashboard/BudgetProgress';
import { CurrencyModal } from '@/components/dashboard/CurrencyModal';
import { EfficiencyPanel } from '@/components/dashboard/EfficiencyPanel';
import { FilterBar } from '@/components/dashboard/FilterBar';
import { KpiCards } from '@/components/dashboard/KpiCards';
import { TeamBreakdown } from '@/components/dashboard/TeamBreakdown';
import { TrendChart } from '@/components/dashboard/TrendChart';
import { ToolModelMatrix } from '@/components/dashboard/ToolModelMatrix';
import { UsageRhythm } from '@/components/dashboard/UsageRhythm';
import { DeviceGrid } from '@/components/devices/DeviceGrid';
import { BrandLogo } from '@/components/ui/brand-logo';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { ErrorBoundary } from '@/components/ui/error-boundary';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { useAuth } from '@/contexts/AuthContext';
import { useCurrency } from '@/contexts/CurrencyContext';
import { useI18n } from '@/contexts/I18nContext';
import { useTheme } from '@/contexts/ThemeContext';
import { usePolling } from '@/hooks/usePolling';
import {
  ApiError,
  deleteDevice,
  downloadAnalyticsExport,
  fetchAnalyticsConditional,
  fetchBudgetStatus,
  fetchProfile,
  fetchUpdates,
  rotateDeviceToken,
  updateDevice,
  updateProfile,
} from '@/lib/api';
import {
  buildAnalyticsParams,
  guestAnalyticsQuery,
  joinDimensionValues,
  MAX_MULTI_FILTER_ITEMS,
  parseAnalyticsQuery,
  setDimensionValues,
  splitDimensionValues,
  toggleDimensionValue,
} from '@/lib/analyticsQuery';
import { copyTextToClipboard } from '@/lib/clipboard';
import { mergeProjectAliases, readProjectAliases, writeProjectAliases } from '@/lib/projectAliases';
import { canViewDeviceHealth } from '@/lib/utils';
import type {
  AnalyticsQuery,
  AnalyticsResponse,
  BudgetStatus,
  DeviceSummary,
  UpdatesResponse,
} from '@/types/api';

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

const REFRESH_INTERVALS = [30_000, 60_000, 0] as const;
const REFRESH_STORAGE_KEY = 'tokenpulse_refresh_interval_ms';

function getInitialRefreshInterval(): number {
  try {
    if (typeof window !== 'undefined') {
      const saved = Number(localStorage.getItem(REFRESH_STORAGE_KEY));
      if ((REFRESH_INTERVALS as readonly number[]).includes(saved)) {
        return saved;
      }
    }
  } catch {
    // ignore storage errors
  }
  return 30_000;
}

type DashboardTab = 'overview' | 'analytics' | 'devices';

const NAV_TABS = [
  { id: 'overview', labelKey: 'nav.overview', icon: LayoutDashboard },
  { id: 'analytics', labelKey: 'nav.analytics', icon: BarChart3 },
  { id: 'devices', labelKey: 'nav.devices', icon: Server },
] as const;

function parseQueryFromUrl(): AnalyticsQuery {
  return parseAnalyticsQuery(typeof window === 'undefined' ? '' : window.location.search);
}

function parseTabFromUrl(): DashboardTab {
  if (typeof window === 'undefined') return 'overview';
  const tab = new URLSearchParams(window.location.search).get('tab');
  return tab === 'analytics' || tab === 'devices' ? tab : 'overview';
}

function syncUrl(query: AnalyticsQuery, tab: DashboardTab, replace: boolean) {
  const params = buildAnalyticsParams(query, 'url');
  if (tab !== 'overview') {
    params.set('tab', tab);
  }
  const qs = params.toString();
  const nextUrl = `${window.location.pathname}${qs ? `?${qs}` : ''}${window.location.hash}`;
  const currentUrl = `${window.location.pathname}${window.location.search}${window.location.hash}`;
  if (nextUrl !== currentUrl) {
    if (replace) window.history.replaceState(null, '', nextUrl);
    else window.history.pushState(null, '', nextUrl);
  }
}

export function Dashboard() {
  const { user, logout, patchUser, isAuthenticated, isGuest, hubVersion } = useAuth();
  const { currency, symbol } = useCurrency();
  const { theme, toggleTheme } = useTheme();
  const { locale, toggleLocale, t } = useI18n();

  const tRef = React.useRef(t);
  React.useEffect(() => {
    tRef.current = t;
  }, [t]);

  const [selection, setQuery] = React.useState<AnalyticsQuery>(parseQueryFromUrl);
  const [stagedSelection, setStagedSelection] = React.useState<AnalyticsQuery | null>(null);
  const stagedSelectionRef = React.useRef<AnalyticsQuery | null>(null);
  const selectionRef = React.useRef(selection);
  selectionRef.current = selection;
  const [activeTab, setActiveTab] = React.useState<DashboardTab>(parseTabFromUrl);
  const restoringUrl = React.useRef(true);
  const query = React.useMemo(
    () => (isGuest ? guestAnalyticsQuery(selection) : selection),
    [selection, isGuest]
  );
  const visualQuery = React.useMemo(
    () => (stagedSelection ? (isGuest ? guestAnalyticsQuery(stagedSelection) : stagedSelection) : query),
    [stagedSelection, isGuest, query]
  );
  const [result, setResult] = React.useState<{ query: AnalyticsQuery; data: AnalyticsResponse } | null>(null);
  const data = result?.data ?? null;
  const isStale = result !== null && result.query !== query;
  const dataQuery = result?.query ?? query;
  const drilling = Boolean(query.project || query.session);
  const dataDrilling = Boolean(dataQuery.project || dataQuery.session);
  const noRetainedRecords = !isStale && drilling && Boolean(data?.detail?.archived && !data.detail.first_at);
  const partialHistory = !isStale && drilling && Boolean(data?.detail?.archived || data?.detail?.previous_archived);
  const dataPartialHistory = dataDrilling && Boolean(data?.detail?.archived || data?.detail?.previous_archived);
  const [loading, setLoading] = React.useState(false);
  const [error, setError] = React.useState<string | null>(null);
  const [syncError, setSyncError] = React.useState<string | null>(null);
  const [lastSyncedAt, setLastSyncedAt] = React.useState<Date | null>(null);
  const [refreshIntervalMs, setRefreshIntervalMs] = React.useState<number>(getInitialRefreshInterval);
  const lastDataJsonRef = React.useRef<string | null>(null);

  const [addOpen, setAddOpen] = React.useState(false);
  const [pricingOpen, setPricingOpen] = React.useState(false);
  const [pricingInitialModel, setPricingInitialModel] = React.useState<string | undefined>(undefined);
  const [currencyOpen, setCurrencyOpen] = React.useState(false);
  const [updatesOpen, setUpdatesOpen] = React.useState(false);
  const [exporting, setExporting] = React.useState(false);
  const [rotatedTokenInfo, setRotatedTokenInfo] = React.useState<{
    deviceName: string;
    token: string;
  } | null>(null);
  const [rotatingDevice, setRotatingDevice] = React.useState<DeviceSummary | null>(null);
  const [rotating, setRotating] = React.useState(false);
  const [togglingTeamShare, setTogglingTeamShare] = React.useState(false);
  const [updatesInfo, setUpdatesInfo] = React.useState<UpdatesResponse | null>(null);
  const [loginModalOpen, setLoginModalOpen] = React.useState(false);
  const [cardsOpen, setCardsOpen] = React.useState(false);
  const [notificationsOpen, setNotificationsOpen] = React.useState(false);
  const [budgetStatuses, setBudgetStatuses] = React.useState<BudgetStatus[]>([]);
  const [projectAliases, setProjectAliases] = React.useState<Record<string, string>>({});
  const projectAliasVersionRef = React.useRef(0);
  const profileAbortRef = React.useRef<AbortController | null>(null);
  const [editingDevice, setEditingDevice] = React.useState<DeviceSummary | null>(null);
  const [healthDevice, setHealthDevice] = React.useState<DeviceSummary | null>(null);
  const [deletingDevice, setDeletingDevice] = React.useState<DeviceSummary | null>(null);
  const [deleting, setDeleting] = React.useState(false);
  const [deleteError, setDeleteError] = React.useState<string | null>(null);
  const [deletedDeviceName, setDeletedDeviceName] = React.useState<string | null>(null);
  const [uninstallTab, setUninstallTab] = React.useState('docker');
  const [copiedKey, setCopiedKey] = React.useState<string | null>(null);
  const [menuOpen, setMenuOpen] = React.useState(false);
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

  const role = (isGuest ? 'guest' : user?.role || 'member').toLowerCase();
  const isAdmin = isAuthenticated && role === 'admin';
  const activeHealthDevice =
    healthDevice && isAuthenticated && canViewDeviceHealth(user?.id, healthDevice.owner, isAdmin)
      ? data?.by_device.find((device) => device.device_id === healthDevice.device_id) ?? healthDevice
      : null;

  React.useEffect(() => {
    if (healthDevice && (!isAuthenticated || !canViewDeviceHealth(user?.id, healthDevice.owner, isAdmin))) {
      setHealthDevice(null);
    }
  }, [healthDevice, isAuthenticated, user?.id, isAdmin]);

  const anyModalOpen =
    addOpen ||
    pricingOpen ||
    currencyOpen ||
    updatesOpen ||
    loginModalOpen ||
    cardsOpen ||
    notificationsOpen ||
    Boolean(editingDevice) ||
    Boolean(activeHealthDevice) ||
    Boolean(deletingDevice) ||
    Boolean(deletedDeviceName) ||
    Boolean(rotatingDevice) ||
    Boolean(rotatedTokenInfo);

  React.useEffect(() => {
    if (anyModalOpen) {
      setMenuOpen(false);
    }
  }, [anyModalOpen]);

  const selectTab = React.useCallback((tab: DashboardTab) => {
    setActiveTab(tab);
    if (typeof window !== 'undefined' && window.scrollY > 64) {
      window.scrollTo({ top: 0, behavior: 'smooth' });
    }
  }, []);

  const abortRef = React.useRef<AbortController | null>(null);
  const updatesAbortRef = React.useRef<AbortController | null>(null);
  const budgetAbortRef = React.useRef<AbortController | null>(null);

  React.useEffect(() => {
    syncUrl(selection, activeTab, restoringUrl.current);
    restoringUrl.current = false;
  }, [selection, activeTab]);

  React.useEffect(() => {
    try {
      localStorage.setItem(REFRESH_STORAGE_KEY, String(refreshIntervalMs));
    } catch {
      // ignore storage errors
    }
  }, [refreshIntervalMs]);

  const cycleRefreshInterval = React.useCallback(() => {
    setRefreshIntervalMs((prev) => {
      const idx = REFRESH_INTERVALS.indexOf(prev as (typeof REFRESH_INTERVALS)[number]);
      return REFRESH_INTERVALS[(idx + 1) % REFRESH_INTERVALS.length];
    });
  }, []);

  React.useEffect(() => {
    const onPopState = () => {
      restoringUrl.current = true;
      setQuery(parseQueryFromUrl());
      setActiveTab(parseTabFromUrl());
    };
    window.addEventListener('popstate', onPopState);
    return () => window.removeEventListener('popstate', onPopState);
  }, []);

  const handleTabKeyDown = React.useCallback(
    (e: React.KeyboardEvent<HTMLButtonElement>, index: number) => {
      let nextIndex: number | null = null;
      if (e.key === 'ArrowRight') nextIndex = (index + 1) % NAV_TABS.length;
      else if (e.key === 'ArrowLeft') nextIndex = (index - 1 + NAV_TABS.length) % NAV_TABS.length;
      else if (e.key === 'Home') nextIndex = 0;
      else if (e.key === 'End') nextIndex = NAV_TABS.length - 1;
      if (nextIndex === null) return;
      e.preventDefault();
      selectTab(NAV_TABS[nextIndex].id);
      const tablist = e.currentTarget.closest('[role="tablist"]');
      const buttons = tablist?.querySelectorAll<HTMLButtonElement>('[role="tab"]');
      buttons?.[nextIndex]?.focus();
    },
    [selectTab]
  );

  const loadAnalytics = React.useCallback(
    async (options?: { silent?: boolean }) => {
      const silent = Boolean(options?.silent);
      abortRef.current?.abort();
      const controller = new AbortController();
      abortRef.current = controller;

      if (!silent) {
        setLoading(true);
        setError(null);
      }
      try {
        const res = await fetchAnalyticsConditional(query, controller.signal, {
          allowNotModified: silent && lastDataJsonRef.current !== null,
        });
        if (controller.signal.aborted) return;
        if (!res.notModified) {
          const serialized = JSON.stringify(res.data);
          if (serialized !== lastDataJsonRef.current) {
            lastDataJsonRef.current = serialized;
            setResult({ query, data: res.data });
          }
        }
        setError(null);
        setSyncError(null);
        setLastSyncedAt(new Date());
      } catch (err) {
        if (controller.signal.aborted) {
          return;
        }
        if (err instanceof ApiError && err.status === 401) {
          if (isAuthenticated) {
            logout();
          } else {
            setError(err.message);
          }
          return;
        }
        if (
          (err instanceof DOMException && err.name === 'AbortError') ||
          (err instanceof Error && err.name === 'AbortError')
        ) {
          return;
        }
        const msg =
          err instanceof ApiError && err.status === 408
            ? tRef.current('app.requestTimeout')
            : err instanceof Error
            ? err.message
            : tRef.current('app.loadFailed');
        if (silent && lastDataJsonRef.current !== null) {
          setSyncError(msg);
        } else {
          setError(msg);
        }
      } finally {
        if (abortRef.current === controller) {
          setLoading(false);
        }
      }
    },
    [query, isAuthenticated, logout]
  );

  React.useEffect(() => {
    lastDataJsonRef.current = null;
    loadAnalytics();
    return () => {
      abortRef.current?.abort();
    };
  }, [loadAnalytics]);

  const loadUpdatesQuiet = React.useCallback(() => {
    updatesAbortRef.current?.abort();
    const controller = new AbortController();
    updatesAbortRef.current = controller;
    fetchUpdates(controller.signal)
      .then((res) => {
        if (!controller.signal.aborted) {
          setUpdatesInfo(res);
        }
      })
      .catch(() => {
        // non-blocking update check for header badge
      });
  }, []);

  React.useEffect(() => {
    loadUpdatesQuiet();
    return () => {
      updatesAbortRef.current?.abort();
    };
  }, [isAuthenticated, loadUpdatesQuiet]);

  const loadBudgetStatusQuiet = React.useCallback(() => {
    budgetAbortRef.current?.abort();
    if (!isAuthenticated || !user?.id) {
      setBudgetStatuses([]);
      return;
    }
    const controller = new AbortController();
    budgetAbortRef.current = controller;
    fetchBudgetStatus(controller.signal)
      .then((res) => {
        if (!controller.signal.aborted) {
          setBudgetStatuses(res);
        }
      })
      .catch(() => {
        // non-blocking budget progress fetch
      });
  }, [isAuthenticated, user?.id]);

  React.useEffect(() => {
    loadBudgetStatusQuiet();
    return () => {
      budgetAbortRef.current?.abort();
    };
  }, [loadBudgetStatusQuiet, user?.share_team_view]);

  React.useEffect(() => {
    profileAbortRef.current?.abort();
    if (!isAuthenticated || !user?.id) {
      setProjectAliases({});
      return;
    }
    const userId = user.id;
    const syncVersion = ++projectAliasVersionRef.current;
    const localCached = readProjectAliases(userId);
    setProjectAliases(localCached);

    const controller = new AbortController();
    profileAbortRef.current = controller;

    (async () => {
      try {
        const profile = await fetchProfile(controller.signal);
        if (controller.signal.aborted || syncVersion !== projectAliasVersionRef.current) return;
        const serverAliases = profile.project_aliases ?? {};
        const { merged, toUpload } = mergeProjectAliases(serverAliases, localCached);
        let finalAliases = merged;
        if (Object.keys(toUpload).length > 0) {
          try {
            const updated = await updateProfile({ project_aliases: toUpload });
            if (controller.signal.aborted || syncVersion !== projectAliasVersionRef.current) return;
            finalAliases = updated.project_aliases ?? merged;
          } catch {
            // Keep merged aliases locally if one-time cloud migration fails transiently
          }
        }
        setProjectAliases(finalAliases);
        writeProjectAliases(userId, finalAliases);
      } catch {
        // Non-blocking profile fetch; keep localStorage fallback
      }
    })();

    return () => {
      controller.abort();
    };
  }, [isAuthenticated, user?.id]);

  usePolling(loadUpdatesQuiet, {
    intervalMs: 10 * 60 * 1000,
    paused: anyModalOpen,
  });

  usePolling(
    () => {
      loadAnalytics({ silent: true });
      loadBudgetStatusQuiet();
    },
    {
      intervalMs: refreshIntervalMs,
      paused: anyModalOpen || refreshIntervalMs <= 0,
      runOnVisible: true,
    }
  );

  const updateStagedSelection = React.useCallback((next: AnalyticsQuery | null) => {
    stagedSelectionRef.current = next;
    setStagedSelection(next);
  }, []);

  const commitStagedSelection = React.useCallback(() => {
    const pending = stagedSelectionRef.current;
    if (!pending) return;
    stagedSelectionRef.current = null;
    setStagedSelection(null);
    setQuery(pending);
  }, []);

  const applyInteractiveQuery = React.useCallback(
    (updater: (prev: AnalyticsQuery) => AnalyticsQuery, additive?: boolean) => {
      if (additive) {
        const base = stagedSelectionRef.current ?? selectionRef.current;
        updateStagedSelection(updater(base));
        return;
      }
      if (stagedSelectionRef.current) {
        stagedSelectionRef.current = null;
        setStagedSelection(null);
      }
      setQuery(updater);
    },
    [updateStagedSelection]
  );

  React.useEffect(() => {
    if (!stagedSelection) return;
    const onKeyUp = (e: KeyboardEvent) => {
      if (
        (e.key === 'Control' || e.key === 'Meta' || e.key === 'Shift') &&
        !e.ctrlKey &&
        !e.metaKey &&
        !e.shiftKey
      ) {
        commitStagedSelection();
      }
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault();
        updateStagedSelection(null);
      }
    };
    const onBlur = () => commitStagedSelection();
    window.addEventListener('keyup', onKeyUp);
    window.addEventListener('keydown', onKeyDown, true);
    window.addEventListener('blur', onBlur);
    return () => {
      window.removeEventListener('keyup', onKeyUp);
      window.removeEventListener('keydown', onKeyDown, true);
      window.removeEventListener('blur', onBlur);
    };
  }, [stagedSelection, commitStagedSelection, updateStagedSelection]);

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

  async function confirmDelete() {
    if (!deletingDevice) return;
    setDeleting(true);
    setDeleteError(null);
    const removedId = deletingDevice.device_id;
    const removedName = deletingDevice.device_name || deletingDevice.device_id;
    try {
      await deleteDevice(removedId);
      setDeletingDevice(null);
      if (healthDevice?.device_id === removedId) {
        setHealthDevice(null);
      }
      setUninstallTab(deletingDevice.deploy_mode === 'binary' ? 'binary' : 'docker');
      setCopiedKey(null);
      setDeletedDeviceName(removedName);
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
    } catch (err) {
      setDeleteError(err instanceof Error ? err.message : t('app.deleteFailed'));
    } finally {
      setDeleting(false);
    }
  }

  async function copyUninstallCmd(key: string, cmd: string) {
    if (await copyTextToClipboard(cmd)) {
      setCopiedKey(key);
      setTimeout(() => setCopiedKey((prev) => (prev === key ? null : prev)), 1800);
    }
  }

  const hasUpdates = Boolean(
    updatesInfo?.hub.update_available || (updatesInfo?.outdated_devices ?? 0) > 0
  );
  const roleLabel =
    role === 'admin' ? t('role.admin') : role === 'guest' ? t('role.guest') : t('role.member');
  const userIdentity = isAuthenticated ? user?.name || user?.email || user?.username : undefined;
  const displayVersion = updatesInfo?.hub.current_version || hubVersion;
  const formattedVersion = displayVersion
    ? /^[vV]/.test(displayVersion)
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
                    onClick={() => selectTab(tab.id)}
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
                  setUpdatesOpen(true);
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
                setCurrencyOpen(true);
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
                setPricingOpen(true);
              }}
              className="hidden lg:inline-flex"
            >
              <Tags className="h-3.5 w-3.5" />
              <span>{t('app.pricing')}</span>
            </Button>

            <Button
              variant="ghost"
              size="icon"
              onClick={() => loadAnalytics()}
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
                    setPricingOpen(true);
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
                    setUpdatesOpen(true);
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
                    setCurrencyOpen(true);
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
                        setNotificationsOpen(true);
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
                        setCardsOpen(true);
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
                        setResult(null);
                        setQuery((prev) => ({ ...prev }));
                      } catch (err) {
                        setError(err instanceof Error ? err.message : t('app.loadFailed'));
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
                      setLoginModalOpen(true);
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
                onClick={() => selectTab(tab.id)}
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
                onClick={() => {
                  setMenuOpen(false);
                  setLoginModalOpen(true);
                }}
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
              <>
                {!noRetainedRecords && (
                  <KpiCards
                    kpi={data?.kpi}
                    coverage={data?.pricing_coverage}
                    previous={isStale || partialHistory ? undefined : data?.previous}
                    devices={data?.by_device}
                    loading={loading && !result}
                    onOpenDevices={() => selectTab('devices')}
                    onAddModelPrice={
                      isAdmin
                        ? (model) => {
                            setPricingInitialModel(model);
                            setPricingOpen(true);
                          }
                        : undefined
                    }
                  />
                )}

                {!noRetainedRecords && isAuthenticated && user?.id && budgetStatuses.length > 0 && (
                  <BudgetProgress
                    statuses={budgetStatuses}
                    onManage={() => setNotificationsOpen(true)}
                  />
                )}

                {noRetainedRecords ? null : !result && loading ? (
                  <div className="space-y-4">
                    <div className="rounded-lg border border-border bg-card p-4 sm:px-5">
                      <div className="flex items-center justify-between gap-3">
                        <div className="h-4 w-40 animate-pulse rounded bg-muted" />
                        <div className="h-7 w-44 animate-pulse rounded-md bg-muted" />
                      </div>
                      <div className="mt-4 h-[280px] animate-pulse rounded-md bg-muted/60" />
                    </div>
                    <div className="grid grid-cols-1 gap-4 lg:grid-cols-12">
                      <div className="h-[320px] animate-pulse rounded-lg border border-border bg-card p-4 sm:px-5 lg:col-span-5">
                        <div className="h-4 w-32 rounded bg-muted" />
                        <div className="mt-6 h-56 rounded-md bg-muted/60" />
                      </div>
                      <div className="h-[320px] animate-pulse rounded-lg border border-border bg-card p-4 sm:px-5 lg:col-span-7">
                        <div className="h-4 w-32 rounded bg-muted" />
                        <div className="mt-6 h-56 rounded-md bg-muted/60" />
                      </div>
                    </div>
                    {!drilling && (
                      <div className="animate-pulse rounded-lg border border-border bg-card p-4 sm:px-5">
                        <div className="flex items-center justify-between gap-3">
                          <div className="h-4 w-44 rounded bg-muted" />
                          <div className="h-3.5 w-48 rounded bg-muted" />
                        </div>
                        <div className="mt-4 h-36 rounded-md bg-muted/60" />
                      </div>
                    )}
                  </div>
                ) : (
                  <>
                    <div id="usage-trend" className="scroll-mt-24 md:scroll-mt-16">
                      {query.session && (
                        <h2 className="mb-1.5 text-sm font-medium">
                          {t('filter.sessionTimeline', { hash: query.session.slice(0, 8) })}
                        </h2>
                      )}
                      <TrendChart
                        data={data?.timeseries ?? []}
                        toolTimeseries={data?.tool_timeseries ?? []}
                        modelTimeseries={data?.model_timeseries ?? []}
                        range={dataQuery.range}
                        period={data?.period}
                        previous={
                          partialHistory || dataPartialHistory || (isStale && query.compare !== 'previous')
                            ? undefined
                            : data?.previous
                        }
                        coverage={data?.pricing_coverage}
                        sparse={Boolean(dataDrilling && data?.detail?.archived)}
                      />
                    </div>

                    <BreakdownCharts
                      byTool={data?.by_tool ?? []}
                      byModel={data?.by_model ?? []}
                      selectedTool={visualQuery.tool}
                      selectedModel={visualQuery.model}
                      onSelectTool={handleSelectTool}
                      onSelectModel={handleSelectModel}
                      onSelectModels={handleSelectModels}
                    />

                    <TeamBreakdown
                      owners={data?.by_owner ?? []}
                      selectedOwner={visualQuery.owner}
                      onSelectOwner={handleSelectOwner}
                    />

                    {!drilling && (
                      <ActivityHeatmap
                        data={data?.heatmap ?? []}
                        tz={dataQuery.tz}
                        hasActiveFilters={Boolean(
                          dataQuery.group ||
                            dataQuery.tag ||
                            dataQuery.owner ||
                            dataQuery.device ||
                            dataQuery.tool ||
                            dataQuery.model
                        )}
                      />
                    )}
                  </>
                )}
              </>
            )}

            {activeTab === 'analytics' && (
              noRetainedRecords ? null : !result && loading ? (
                <div className="space-y-4">
                  <div className="animate-pulse rounded-lg border border-border bg-card p-4 sm:px-5">
                    <div className="flex items-center justify-between gap-3">
                      <div className="h-4 w-40 rounded bg-muted" />
                      <div className="h-7 w-36 rounded-md bg-muted" />
                    </div>
                    <div className="mt-4 grid grid-cols-2 gap-3 rounded-lg bg-muted/40 p-3 md:grid-cols-4">
                      {Array.from({ length: 4 }).map((_, i) => (
                        <div key={i} className="space-y-1.5">
                          <div className="h-3 w-20 rounded bg-muted" />
                          <div className="h-5 w-16 rounded bg-muted" />
                        </div>
                      ))}
                    </div>
                    <div className="mt-4 space-y-2.5">
                      {Array.from({ length: 4 }).map((_, i) => (
                        <div key={i} className="h-8 rounded bg-muted/50" />
                      ))}
                    </div>
                  </div>
                  <div className="animate-pulse rounded-lg border border-border bg-card p-4 sm:px-5">
                    <div className="flex items-center justify-between gap-3">
                      <div className="h-4 w-36 rounded bg-muted" />
                      <div className="h-7 w-32 rounded-md bg-muted" />
                    </div>
                    <div className="mt-4 grid grid-cols-1 gap-4 lg:grid-cols-12">
                      <div className="h-52 rounded-md bg-muted/60 lg:col-span-8" />
                      <div className="h-52 rounded-md bg-muted/60 lg:col-span-4" />
                    </div>
                  </div>
                  <div className="animate-pulse rounded-lg border border-border bg-card p-4 sm:px-5">
                    <div className="flex flex-wrap items-center justify-between gap-3">
                      <div className="h-4 w-44 rounded bg-muted" />
                      <div className="flex gap-2">
                        <div className="h-7 w-24 rounded-md bg-muted" />
                        <div className="h-7 w-36 rounded-md bg-muted" />
                      </div>
                    </div>
                    <div className="mt-4 grid grid-cols-1 gap-3 rounded-lg bg-muted/40 p-3 md:grid-cols-3">
                      {Array.from({ length: 3 }).map((_, i) => (
                        <div key={i} className="space-y-1.5">
                          <div className="h-3 w-24 rounded bg-muted" />
                          <div className="h-4 w-36 rounded bg-muted" />
                        </div>
                      ))}
                    </div>
                    <div className="mt-4 space-y-2">
                      {Array.from({ length: 4 }).map((_, i) => (
                        <div key={i} className="grid grid-cols-6 gap-2">
                          <div className="h-9 rounded bg-muted/50" />
                          <div className="h-9 rounded bg-muted/60" />
                          <div className="h-9 rounded bg-muted/40" />
                          <div className="h-9 rounded bg-muted/55" />
                          <div className="h-9 rounded bg-muted/45" />
                          <div className="h-9 rounded bg-muted/50" />
                        </div>
                      ))}
                    </div>
                  </div>
                </div>
              ) : (
                <>
                  <EfficiencyPanel
                    byModel={data?.by_model ?? []}
                    byTool={data?.by_tool ?? []}
                    kpi={data?.kpi}
                    coverage={data?.pricing_coverage}
                    selectedModel={visualQuery.model}
                    selectedTool={visualQuery.tool}
                    onSelectModel={handleSelectModel}
                    onSelectTool={handleSelectTool}
                  />

                  <UsageRhythm
                    data={data?.activity_rhythm ?? []}
                    period={data?.period}
                    tz={dataQuery.tz}
                  />

                  <ToolModelMatrix
                    items={data?.by_tool_model ?? []}
                    selectedTool={visualQuery.tool}
                    selectedModel={visualQuery.model}
                    onSelectToolModel={handleSelectToolModel}
                    onSelectTool={handleSelectTool}
                    onSelectModels={handleSelectModels}
                  />
                </>
              )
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
                      setMenuOpen(false);
                      setAddOpen(true);
                    }
                  }}
                  onEditDevice={(d) => {
                    if (isAuthenticated) setEditingDevice(d);
                  }}
                  onDeleteDevice={(d) => {
                    if (isAuthenticated) {
                      setDeleteError(null);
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

      <Dialog
        open={Boolean(deletingDevice)}
        onOpenChange={(open) => {
          if (!open) {
            setDeletingDevice(null);
            setDeleteError(null);
          }
        }}
      >
        <DialogContent
          onClose={() => {
            setDeletingDevice(null);
            setDeleteError(null);
          }}
        >
          <DialogHeader>
            <DialogTitle>{t('app.deleteDeviceTitle')}</DialogTitle>
            <DialogDescription>
              {t('app.deleteDeviceConfirmPrefix')}
              <span className="font-semibold text-foreground">
                {deletingDevice?.device_name || deletingDevice?.device_id}
              </span>
              {t('app.deleteDeviceConfirmSuffix')}
            </DialogDescription>
          </DialogHeader>
          {deleteError && (
            <div className="rounded-md border border-destructive/30 bg-destructive/10 px-3 py-2 text-xs text-destructive">
              {deleteError}
            </div>
          )}
          <DialogFooter>
            <Button
              variant="outline"
              onClick={() => {
                setDeletingDevice(null);
                setDeleteError(null);
              }}
            >
              {t('common.cancel')}
            </Button>
            <Button variant="destructive" onClick={confirmDelete} disabled={deleting}>
              {deleting ? t('common.deleting') : t('common.delete')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <Dialog
        open={Boolean(deletedDeviceName)}
        onOpenChange={(open) => {
          if (!open) setDeletedDeviceName(null);
        }}
      >
        <DialogContent className="max-w-2xl" onClose={() => setDeletedDeviceName(null)}>
          <DialogHeader>
            <DialogTitle>{t('app.deleteDeviceDoneTitle')}</DialogTitle>
            <DialogDescription>
              {t('app.deleteDeviceDoneDesc', { name: deletedDeviceName ?? '' })}
            </DialogDescription>
          </DialogHeader>
          <Tabs value={uninstallTab} onValueChange={setUninstallTab}>
            <TabsList>
              <TabsTrigger value="docker" className="gap-1.5">
                <Container className="h-3.5 w-3.5" />
                {t('app.uninstallDocker')}
              </TabsTrigger>
              <TabsTrigger value="binary" className="gap-1.5">
                <Terminal className="h-3.5 w-3.5" />
                {t('app.uninstallBinary')}
              </TabsTrigger>
            </TabsList>

            <TabsContent value="docker" className="space-y-3">
              {[
                {
                  key: 'docker-unix',
                  label: t('addDevice.linuxMac'),
                  cmd: 'C=tokenpulse-agent; DIR="$(docker inspect "$C" --format \'{{index .Config.Labels "com.docker.compose.project.working_dir"}}\' 2>/dev/null)"; FILES="$(docker inspect "$C" --format \'{{index .Config.Labels "com.docker.compose.project.config_files"}}\' 2>/dev/null)"; SVC="$(docker inspect "$C" --format \'{{index .Config.Labels "com.docker.compose.service"}}\' 2>/dev/null)"; if [ -n "$DIR" ] && [ -d "$DIR" ] && [ -n "$SVC" ]; then (cd "$DIR" && COMPOSE_PATH_SEPARATOR=, COMPOSE_FILE="$FILES" docker compose rm -sfv "$SVC"); else docker rm -f "$C"; fi; [ -d ~/tokenpulse-agent ] && rm -rf ~/tokenpulse-agent',
                },
                {
                  key: 'docker-win',
                  label: t('addDevice.windows'),
                  cmd: '$c = \'tokenpulse-agent\'; $dir = docker inspect $c --format \'{{index .Config.Labels "com.docker.compose.project.working_dir"}}\' 2>$null; $files = docker inspect $c --format \'{{index .Config.Labels "com.docker.compose.project.config_files"}}\' 2>$null; $svc = docker inspect $c --format \'{{index .Config.Labels "com.docker.compose.service"}}\' 2>$null; if ($dir -and (Test-Path $dir) -and $svc) { Push-Location $dir; $env:COMPOSE_PATH_SEPARATOR = \',\'; if ($files) { $env:COMPOSE_FILE = $files }; docker compose rm -sfv $svc; Pop-Location } else { docker rm -f $c }; if (Test-Path "$HOME\\tokenpulse-agent") { Remove-Item -Recurse -Force "$HOME\\tokenpulse-agent" -ErrorAction SilentlyContinue }',
                },
              ].map((item) => (
                <div key={item.key} className="min-w-0 space-y-1.5">
                  <div className="flex items-center justify-between gap-2">
                    <p className="text-xs font-medium text-muted-foreground">{item.label}</p>
                    <Button
                      variant="outline"
                      size="sm"
                      onClick={() => copyUninstallCmd(item.key, item.cmd)}
                      className="h-7 shrink-0 whitespace-nowrap px-2 text-[11px]"
                    >
                      {copiedKey === item.key ? (
                        <>
                          <Check className="h-3 w-3 text-emerald-500" />
                          {t('common.copied')}
                        </>
                      ) : (
                        <>
                          <Copy className="h-3 w-3" />
                          {t('common.copy')}
                        </>
                      )}
                    </Button>
                  </div>
                  <pre className="w-full max-w-full overflow-x-auto rounded-lg border border-border bg-muted/60 p-3 text-[11px] leading-relaxed font-mono text-foreground">
                    {item.cmd}
                  </pre>
                </div>
              ))}
            </TabsContent>

            <TabsContent value="binary" className="space-y-3">
              {[
                {
                  key: 'unix',
                  label: t('addDevice.linuxMac'),
                  cmd: 'command -v systemctl >/dev/null 2>&1 && { systemctl --user disable --now tokenpulse-agent 2>/dev/null || true; [ -f /etc/systemd/system/tokenpulse-agent.service ] && (sudo systemctl disable --now tokenpulse-agent 2>/dev/null || systemctl disable --now tokenpulse-agent 2>/dev/null || true); }; command -v launchctl >/dev/null 2>&1 && { launchctl bootout "gui/$(id -u)/com.tjredwolf.tokenpulse-agent" 2>/dev/null || true; launchctl unload ~/Library/LaunchAgents/com.tjredwolf.tokenpulse-agent.plist ~/Library/LaunchAgents/com.tokenpulse.agent.plist 2>/dev/null || true; }; rm -f ~/.config/systemd/user/tokenpulse-agent.service ~/Library/LaunchAgents/com.tjredwolf.tokenpulse-agent.plist ~/Library/LaunchAgents/com.tokenpulse.agent.plist ~/.local/bin/tokenpulse-agent; [ -f /etc/systemd/system/tokenpulse-agent.service ] && (sudo rm -f /etc/systemd/system/tokenpulse-agent.service && sudo systemctl daemon-reload 2>/dev/null || true); [ -f /usr/local/bin/tokenpulse-agent ] && (rm -f /usr/local/bin/tokenpulse-agent 2>/dev/null || sudo rm -f /usr/local/bin/tokenpulse-agent || true); rm -rf ~/.config/tokenpulse ~/.local/state/tokenpulse',
                },
                {
                  key: 'win',
                  label: t('addDevice.windows'),
                  cmd: 'Stop-ScheduledTask -TaskName "TokenPulseAgent" -ErrorAction SilentlyContinue; Unregister-ScheduledTask -TaskName "TokenPulseAgent" -Confirm:$false -ErrorAction SilentlyContinue; Stop-Process -Name "tokenpulse-agent" -Force -ErrorAction SilentlyContinue; [Environment]::SetEnvironmentVariable("TOKENPULSE_WINDOWS_TASK_NAME", $null, "User"); Remove-Item -Recurse -Force "$env:LOCALAPPDATA\\Programs\\tokenpulse", "$env:LOCALAPPDATA\\tokenpulse", "$env:USERPROFILE\\.config\\tokenpulse", "$env:USERPROFILE\\.local\\state\\tokenpulse" -ErrorAction SilentlyContinue',
                },
              ].map((item) => (
                <div key={item.key} className="min-w-0 space-y-1.5">
                  <div className="flex items-center justify-between gap-2">
                    <p className="text-xs font-medium text-muted-foreground">{item.label}</p>
                    <Button
                      variant="outline"
                      size="sm"
                      onClick={() => copyUninstallCmd(item.key, item.cmd)}
                      className="h-7 shrink-0 whitespace-nowrap px-2 text-[11px]"
                    >
                      {copiedKey === item.key ? (
                        <>
                          <Check className="h-3 w-3 text-emerald-500" />
                          {t('common.copied')}
                        </>
                      ) : (
                        <>
                          <Copy className="h-3 w-3" />
                          {t('common.copy')}
                        </>
                      )}
                    </Button>
                  </div>
                  <pre className="w-full max-w-full overflow-x-auto rounded-lg border border-border bg-muted/60 p-3 text-[11px] leading-relaxed font-mono text-foreground">
                    {item.cmd}
                  </pre>
                </div>
              ))}
            </TabsContent>
          </Tabs>
          <DialogFooter>
            <Button onClick={() => setDeletedDeviceName(null)}>{t('common.done')}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* Rotate Device Token Confirmation Dialog */}
      <Dialog
        open={Boolean(rotatingDevice)}
        onOpenChange={(open) => {
          if (!open && !rotating) setRotatingDevice(null);
        }}
      >
        <DialogContent
          className="max-w-md"
          onClose={() => {
            if (!rotating) setRotatingDevice(null);
          }}
        >
          <DialogHeader>
            <DialogTitle>{t('device.rotatePromptTitle')}</DialogTitle>
            <DialogDescription>
              {t('device.rotatePromptDesc', {
                name: rotatingDevice?.device_name || rotatingDevice?.device_id || '',
              })}
            </DialogDescription>
          </DialogHeader>
          <p className="rounded-md border border-amber-500/30 bg-amber-500/5 px-3 py-2 text-xs leading-relaxed text-amber-800 dark:text-amber-300">
            {t('device.rotateHint')}
          </p>
          <DialogFooter>
            <Button
              variant="outline"
              disabled={rotating}
              onClick={() => setRotatingDevice(null)}
            >
              {t('common.cancel')}
            </Button>
            <Button
              disabled={rotating}
              onClick={async () => {
                if (!rotatingDevice || rotating) return;
                setRotating(true);
                try {
                  const res = await rotateDeviceToken(rotatingDevice.device_id);
                  const deviceName = rotatingDevice.device_name || rotatingDevice.device_id;
                  setRotatingDevice(null);
                  setRotatedTokenInfo({
                    deviceName,
                    token: res.device_token,
                  });
                } catch (err) {
                  setRotatingDevice(null);
                  setError(err instanceof Error ? err.message : t('device.rotateFailed'));
                } finally {
                  setRotating(false);
                }
              }}
            >
              {t('device.rotateToken')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* Rotated Device Token One-Time Display Dialog */}
      <Dialog
        open={Boolean(rotatedTokenInfo)}
        onOpenChange={(open) => {
          if (!open) setRotatedTokenInfo(null);
        }}
      >
        <DialogContent
          className="max-w-lg"
          onClose={() => setRotatedTokenInfo(null)}
        >
          <DialogHeader>
            <DialogTitle>{t('device.rotateConfirmTitle')}</DialogTitle>
            <DialogDescription>
              {rotatedTokenInfo?.deviceName ? `${rotatedTokenInfo.deviceName} — ` : ''}
              {t('device.rotateConfirmDesc')}
            </DialogDescription>
          </DialogHeader>
          {rotatedTokenInfo && (
            <div className="relative rounded-lg border border-border bg-muted/60 p-3">
              <Button
                variant="outline"
                size="sm"
                onClick={() => copyUninstallCmd('rotated-token', rotatedTokenInfo.token)}
                className="absolute right-2 top-2 h-7 px-2 text-[11px]"
              >
                {copiedKey === 'rotated-token' ? (
                  <>
                    <Check className="h-3 w-3 text-emerald-500" />
                    {t('common.copied')}
                  </>
                ) : (
                  <>
                    <Copy className="h-3 w-3" />
                    {t('common.copy')}
                  </>
                )}
              </Button>
              <pre className="overflow-x-auto pr-16 text-xs leading-relaxed font-mono text-foreground">
                {rotatedTokenInfo.token}
              </pre>
            </div>
          )}
          <DialogFooter>
            <Button onClick={() => setRotatedTokenInfo(null)}>{t('common.done')}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
