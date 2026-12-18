import * as React from 'react';
import { zh, type TranslationKey } from '../i18n/zh.js';
import { en } from '../i18n/en.js';

export type { TranslationKey };
export type Locale = 'zh' | 'en';

const LOCALE_STORAGE_KEY = 'tokenpulse_locale';

const DICTS: Record<Locale, Record<TranslationKey, string>> = { zh, en };

interface I18nContextValue {
  locale: Locale;
  setLocale: (next: Locale) => void;
  toggleLocale: () => void;
  t: (key: TranslationKey, vars?: Record<string, string | number>) => string;
}

const I18nContext = React.createContext<I18nContextValue | null>(null);

function getInitialLocale(): Locale {
  if (typeof window !== 'undefined') {
    try {
      const stored = window.localStorage.getItem(LOCALE_STORAGE_KEY);
      if (stored === 'zh' || stored === 'en') return stored;
    } catch {
      // ignore storage errors in restricted environments
    }
  }
  return 'zh';
}

export function I18nProvider({ children }: { children: React.ReactNode }) {
  const [locale, setLocaleState] = React.useState<Locale>(getInitialLocale);

  React.useEffect(() => {
    document.documentElement.lang = locale === 'zh' ? 'zh-CN' : 'en';
    document.title = DICTS[locale]['app.title'];
    try {
      window.localStorage.setItem(LOCALE_STORAGE_KEY, locale);
    } catch {
      // ignore storage errors in restricted environments
    }
  }, [locale]);

  const setLocale = React.useCallback((next: Locale) => setLocaleState(next), []);
  const toggleLocale = React.useCallback(
    () => setLocaleState((prev) => (prev === 'zh' ? 'en' : 'zh')),
    []
  );

  const t = React.useCallback(
    (key: TranslationKey, vars?: Record<string, string | number>) => {
      let text = DICTS[locale][key] ?? DICTS.en[key] ?? key;
      if (vars) {
        for (const [k, v] of Object.entries(vars)) {
          text = text.split(`{${k}}`).join(String(v));
        }
      }
      return text;
    },
    [locale]
  );

  const value = React.useMemo(
    () => ({ locale, setLocale, toggleLocale, t }),
    [locale, setLocale, toggleLocale, t]
  );

  return (
    <I18nContext.Provider value={value}>
      {children}
    </I18nContext.Provider>
  );
}

export function useI18n() {
  const ctx = React.useContext(I18nContext);
  if (!ctx) {
    throw new Error('useI18n must be used within I18nProvider');
  }
  return ctx;
}
