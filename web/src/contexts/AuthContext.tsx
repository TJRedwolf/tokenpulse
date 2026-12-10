import * as React from 'react';
import { ApiError, fetchPublicConfig, loginWithPassword, refreshAuth } from '@/lib/api';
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
  login: (identity: string, password: string) => Promise<void>;
  logout: () => void;
}

const AuthContext = React.createContext<AuthContextValue | null>(null);

export function AuthProvider({ children }: { children: React.ReactNode }) {
  const [token, setToken] = React.useState<string | null>(() => localStorage.getItem(TOKEN_KEY));
  const [user, setUser] = React.useState<UserRecord | null>(() => {
    const raw = localStorage.getItem(USER_KEY);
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

  const login = React.useCallback(async (identity: string, password: string) => {
    const res = await loginWithPassword(identity, password);
    localStorage.setItem(TOKEN_KEY, res.token);
    localStorage.setItem(USER_KEY, JSON.stringify(res.record));
    setToken(res.token);
    setUser(res.record);
  }, []);

  const logout = React.useCallback(() => {
    localStorage.removeItem(TOKEN_KEY);
    localStorage.removeItem(USER_KEY);
    setToken(null);
    setUser(null);
  }, []);

  React.useEffect(() => {
    let cancelled = false;
    fetchPublicConfig()
      .then((cfg) => {
        if (cancelled) return;
        setPublicReadOnly(Boolean(cfg.public_readonly));
        setHubVersion(cfg.hub_version);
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
    if (!localStorage.getItem(TOKEN_KEY)) return;
    let cancelled = false;
    refreshAuth()
      .then((res) => {
        if (cancelled) return;
        localStorage.setItem(TOKEN_KEY, res.token);
        localStorage.setItem(USER_KEY, JSON.stringify(res.record));
        setToken(res.token);
        setUser(res.record);
      })
      .catch((err) => {
        if (cancelled) return;
        if (err instanceof ApiError && err.status === 401) {
          logout();
        }
      });
    return () => {
      cancelled = true;
    };
  }, [logout]);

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
        login,
        logout,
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
