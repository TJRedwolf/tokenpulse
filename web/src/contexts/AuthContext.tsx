import * as React from 'react';
import {
  ApiError,
  clearAnalyticsEtagCache,
  fetchPublicConfig,
  loginWithPassword,
  refreshAuth,
  safeStorage,
} from '@/lib/api';
import { projectAliasKey } from '@/lib/projectAliases';
import type { UserRecord } from '@/types/api';

const TOKEN_KEY = 'tokenpulse_auth_token';
const USER_KEY = 'tokenpulse_auth_user';

interface AuthContextValue {
  token: string | null;
  user: UserRecord | null;
  isAuthenticated: boolean;
  publicReadOnly: boolean;
  configLoaded: boolean;
  isGuest: boolean;
  hubVersion?: string;
  fxRates?: Record<string, number>;
  fxSources?: Record<string, string>;
  fxUpdatedAt?: string;
  fxSyncEnabled?: boolean;
  login: (identity: string, password: string) => Promise<void>;
  logout: () => void;
  patchUser: (patch: Partial<UserRecord>) => void;
}

const AuthContext = React.createContext<AuthContextValue | null>(null);

export function AuthProvider({ children }: { children: React.ReactNode }) {
  const [token, setToken] = React.useState<string | null>(() => safeStorage.getItem(TOKEN_KEY));
  const [user, setUser] = React.useState<UserRecord | null>(() => {
    const raw = safeStorage.getItem(USER_KEY);
    if (!raw) return null;
    try {
      return JSON.parse(raw) as UserRecord;
    } catch {
      return null;
    }
  });
  const [publicReadOnly, setPublicReadOnly] = React.useState(false);
  const [configLoaded, setConfigLoaded] = React.useState(false);
  const [hubVersion, setHubVersion] = React.useState<string | undefined>(undefined);
  const [fxRates, setFxRates] = React.useState<Record<string, number> | undefined>(undefined);
  const [fxSources, setFxSources] = React.useState<Record<string, string> | undefined>(undefined);
  const [fxUpdatedAt, setFxUpdatedAt] = React.useState<string | undefined>(undefined);
  const [fxSyncEnabled, setFxSyncEnabled] = React.useState<boolean | undefined>(undefined);
  const sessionGeneration = React.useRef(0);
  const userIdRef = React.useRef<string | null>(user?.id ?? null);

  React.useEffect(() => {
    userIdRef.current = user?.id ?? null;
  }, [user]);

  const login = React.useCallback(async (identity: string, password: string) => {
    const generation = ++sessionGeneration.current;
    const res = await loginWithPassword(identity, password);
    if (sessionGeneration.current !== generation) return;
    clearAnalyticsEtagCache();
    safeStorage.setItem(TOKEN_KEY, res.token);
    safeStorage.setItem(USER_KEY, JSON.stringify(res.record));
    userIdRef.current = res.record.id;
    setToken(res.token);
    setUser(res.record);
  }, []);

  const logout = React.useCallback(() => {
    sessionGeneration.current++;
    clearAnalyticsEtagCache();
    const userIds = new Set<string>();
    if (userIdRef.current) {
      userIds.add(userIdRef.current);
    }
    const rawUser = safeStorage.getItem(USER_KEY);
    if (rawUser) {
      try {
        const parsed = JSON.parse(rawUser) as { id?: unknown };
        if (typeof parsed?.id === 'string' && parsed.id) {
          userIds.add(parsed.id);
        }
      } catch {
        // Ignore malformed cached user payload during logout cleanup.
      }
    }
    for (const id of userIds) {
      safeStorage.removeItem(projectAliasKey(id));
    }
    safeStorage.removeItem(TOKEN_KEY);
    safeStorage.removeItem(USER_KEY);
    userIdRef.current = null;
    setToken(null);
    setUser(null);
  }, []);

  const patchUser = React.useCallback((patch: Partial<UserRecord>) => {
    setUser((prev) => {
      if (!prev) return prev;
      const next = { ...prev, ...patch };
      safeStorage.setItem(USER_KEY, JSON.stringify(next));
      return next;
    });
  }, []);

  React.useEffect(() => {
    let cancelled = false;
    fetchPublicConfig()
      .then((cfg) => {
        if (cancelled) return;
        setPublicReadOnly(Boolean(cfg.public_readonly));
        setHubVersion(cfg.hub_version);
        setFxRates(cfg.fx_rates);
        setFxSources(cfg.fx_sources);
        setFxUpdatedAt(cfg.fx_updated_at);
        setFxSyncEnabled(cfg.fx_sync_enabled);
      })
      .catch(() => {
        if (cancelled) return;
        setPublicReadOnly(false);
      })
      .finally(() => {
        if (!cancelled) {
          setConfigLoaded(true);
        }
      });
    return () => {
      cancelled = true;
    };
  }, []);

  React.useEffect(() => {
    const originalToken = safeStorage.getItem(TOKEN_KEY);
    if (!originalToken) return;
    const generation = sessionGeneration.current;
    let cancelled = false;
    const isCurrent = () => !cancelled && generation === sessionGeneration.current &&
      safeStorage.getItem(TOKEN_KEY) === originalToken;
    refreshAuth()
      .then((res) => {
        if (!isCurrent()) return;
        if (res.token !== originalToken) {
          clearAnalyticsEtagCache();
        }
        safeStorage.setItem(TOKEN_KEY, res.token);
        safeStorage.setItem(USER_KEY, JSON.stringify(res.record));
        userIdRef.current = res.record.id;
        setToken(res.token);
        setUser(res.record);
      })
      .catch((err) => {
        if (!isCurrent()) return;
        if (err instanceof ApiError && err.status === 401) {
          logout();
        }
      });
    return () => {
      cancelled = true;
    };
  }, [logout]);

  // Synchronize sign-in / sign-out across browser tabs via storage events.
  React.useEffect(() => {
    const onStorage = (e: StorageEvent) => {
      if (e.key === TOKEN_KEY) {
        sessionGeneration.current++;
        clearAnalyticsEtagCache();
        setToken(e.newValue);
        if (!e.newValue) {
          setUser(null);
        }
      } else if (e.key === null) {
        sessionGeneration.current++;
        clearAnalyticsEtagCache();
        userIdRef.current = null;
        setToken(null);
        setUser(null);
      } else if (e.key === USER_KEY) {
        if (!e.newValue) {
          setUser(null);
        } else {
          try {
            setUser(JSON.parse(e.newValue) as UserRecord);
          } catch {
            setUser(null);
          }
        }
      }
    };
    window.addEventListener('storage', onStorage);
    return () => window.removeEventListener('storage', onStorage);
  }, []);

  const isAuthenticated = Boolean(token);
  const isGuest = !isAuthenticated && publicReadOnly;

  return (
    <AuthContext.Provider
      value={{
        token,
        user,
        isAuthenticated,
        publicReadOnly,
        configLoaded,
        isGuest,
        hubVersion,
        fxRates,
        fxSources,
        fxUpdatedAt,
        fxSyncEnabled,
        login,
        logout,
        patchUser,
      }}
    >
      {children}
    </AuthContext.Provider>
  );
}

export function useAuth() {
  const ctx = React.useContext(AuthContext);
  if (!ctx) throw new Error('useAuth must be used within AuthProvider');
  return ctx;
}
