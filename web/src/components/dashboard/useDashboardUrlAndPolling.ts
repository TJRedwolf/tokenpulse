import * as React from 'react';
import {
  canAccessTab,
  isManagementTab,
  parseTabFromSearch,
  type DashboardTab,
} from '@/lib/dashboardNav';
import { useAuth } from '@/contexts/AuthContext';
import { useI18n } from '@/contexts/I18nContext';
import { usePolling } from '@/hooks/usePolling';
import {
  ApiError,
  fetchAnalyticsConditional,
  fetchBudgetStatus,
  fetchProfile,
  fetchUpdates,
  updateProfile,
} from '@/lib/api';
import {
  buildAnalyticsParams,
  guestAnalyticsQuery,
  parseAnalyticsQuery,
} from '@/lib/analyticsQuery';
import { mergeProjectAliases, readProjectAliases, writeProjectAliases } from '@/lib/projectAliases';
import type {
  AnalyticsQuery,
  AnalyticsResponse,
  BudgetStatus,
  UpdatesResponse,
} from '@/types/api';

const REFRESH_INTERVALS = [30_000, 60_000, 0] as const;
const REFRESH_STORAGE_KEY = 'tokenpulse_refresh_interval_ms';

function getInitialRefreshInterval(): number {
  try {
    if (typeof window !== 'undefined') {
      const raw = localStorage.getItem(REFRESH_STORAGE_KEY);
      if (raw !== null && raw !== '') {
        const saved = Number(raw);
        if ((REFRESH_INTERVALS as readonly number[]).includes(saved)) {
          return saved;
        }
      }
    }
  } catch {
    // ignore storage errors
  }
  return 30_000;
}

function parseQueryFromUrl(): AnalyticsQuery {
  return parseAnalyticsQuery(typeof window === 'undefined' ? '' : window.location.search);
}

function parseTabFromUrl(isAuthenticated: boolean): DashboardTab {
  if (typeof window === 'undefined') return 'overview';
  return parseTabFromSearch(window.location.search, isAuthenticated);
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

export interface UseDashboardUrlAndPollingOptions {
  paused: boolean;
}

export function useDashboardUrlAndPolling({ paused }: UseDashboardUrlAndPollingOptions) {
  const { user, logout, isAuthenticated, isGuest } = useAuth();
  const { t } = useI18n();

  const tRef = React.useRef(t);
  React.useEffect(() => {
    tRef.current = t;
  }, [t]);

  const [selection, setQuery] = React.useState<AnalyticsQuery>(parseQueryFromUrl);
  const [stagedSelection, setStagedSelection] = React.useState<AnalyticsQuery | null>(null);
  const stagedSelectionRef = React.useRef<AnalyticsQuery | null>(null);
  const selectionRef = React.useRef(selection);
  selectionRef.current = selection;
  const [activeTab, setActiveTab] = React.useState<DashboardTab>(() =>
    parseTabFromUrl(isAuthenticated)
  );
  const restoringUrl = React.useRef(true);
  const urlTab = canAccessTab(activeTab, isAuthenticated) ? activeTab : 'overview';

  React.useEffect(() => {
    if (!canAccessTab(activeTab, isAuthenticated)) {
      restoringUrl.current = true;
      setActiveTab('overview');
    }
  }, [activeTab, isAuthenticated]);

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

  const [updatesInfo, setUpdatesInfo] = React.useState<UpdatesResponse | null>(null);
  const [budgetStatuses, setBudgetStatuses] = React.useState<BudgetStatus[]>([]);
  const [projectAliases, setProjectAliases] = React.useState<Record<string, string>>({});
  const projectAliasVersionRef = React.useRef(0);
  const profileAbortRef = React.useRef<AbortController | null>(null);

  const abortRef = React.useRef<AbortController | null>(null);
  const updatesAbortRef = React.useRef<AbortController | null>(null);
  const budgetAbortRef = React.useRef<AbortController | null>(null);

  const selectTab = React.useCallback(
    (tab: DashboardTab) => {
      if (!canAccessTab(tab, isAuthenticated)) {
        setActiveTab('overview');
        return;
      }
      setActiveTab(tab);
      if (typeof window !== 'undefined' && window.scrollY > 64) {
        window.scrollTo({ top: 0, behavior: 'smooth' });
      }
    },
    [isAuthenticated]
  );

  React.useEffect(() => {
    syncUrl(selection, urlTab, restoringUrl.current);
    restoringUrl.current = false;
  }, [selection, activeTab, urlTab]);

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
      setActiveTab(parseTabFromUrl(isAuthenticated));
    };
    window.addEventListener('popstate', onPopState);
    return () => window.removeEventListener('popstate', onPopState);
  }, [isAuthenticated]);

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
        if (abortRef.current !== controller || controller.signal.aborted) return;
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
        if (abortRef.current !== controller || controller.signal.aborted) {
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
        if (updatesAbortRef.current === controller && !controller.signal.aborted) {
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

  const loadBudgetStatusQuiet = React.useCallback(async () => {
    budgetAbortRef.current?.abort();
    if (!isAuthenticated || !user?.id) {
      setBudgetStatuses([]);
      return;
    }
    const controller = new AbortController();
    budgetAbortRef.current = controller;
    try {
      const res = await fetchBudgetStatus(controller.signal);
      if (budgetAbortRef.current === controller && !controller.signal.aborted) {
        setBudgetStatuses(res);
      }
    } catch {
      // non-blocking budget progress fetch
    }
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
        if (controller.signal.aborted || syncVersion !== projectAliasVersionRef.current) return;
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
    paused,
  });

  const pollingPaused = paused || refreshIntervalMs <= 0 || isManagementTab(activeTab);
  const pollingPausedRef = React.useRef(pollingPaused);
  pollingPausedRef.current = pollingPaused;
  const pollingRefreshRef = React.useRef<Promise<void> | null>(null);
  const refreshPollingData = React.useCallback(() => {
    if (pollingPausedRef.current || pollingRefreshRef.current) return;
    const refresh = Promise.all([
      loadAnalytics({ silent: true }),
      loadBudgetStatusQuiet(),
    ]).then(() => undefined);
    pollingRefreshRef.current = refresh;
    void refresh.finally(() => {
      if (pollingRefreshRef.current === refresh) {
        pollingRefreshRef.current = null;
      }
    });
  }, [loadAnalytics, loadBudgetStatusQuiet]);

  usePolling(
    refreshPollingData,
    {
      intervalMs: refreshIntervalMs,
      paused: pollingPaused,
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

  return {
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
  };
}
