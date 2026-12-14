import * as React from 'react';
import {
  CURRENCIES,
  convertUSD,
  formatConvertedCurrency,
  formatCurrency,
  isCurrencyCode,
  isValidRate,
  resolveCurrency,
  type CurrencyCode,
  type RateSource,
} from '@/lib/currency';

const CURRENCY_STORAGE_KEY = 'tokenpulse_currency';
const RATES_STORAGE_KEY = 'tokenpulse_currency_rates';

type CustomRates = Partial<Record<CurrencyCode, number>>;

function readStoredCurrency(): CurrencyCode {
  try {
    if (typeof window !== 'undefined') {
      const saved = localStorage.getItem(CURRENCY_STORAGE_KEY);
      if (isCurrencyCode(saved)) return saved;
    }
  } catch {
    // ignore storage errors
  }
  return 'USD';
}

function readStoredCustomRates(): CustomRates {
  try {
    if (typeof window !== 'undefined') {
      const raw = localStorage.getItem(RATES_STORAGE_KEY);
      if (!raw) return {};
      const parsed = JSON.parse(raw) as Record<string, unknown>;
      const out: CustomRates = {};
      for (const [k, v] of Object.entries(parsed)) {
        if (isCurrencyCode(k) && k !== 'USD' && isValidRate(v)) {
          out[k] = v;
        }
      }
      return out;
    }
  } catch {
    // ignore storage errors
  }
  return {};
}

interface CurrencyContextValue {
  currency: CurrencyCode;
  symbol: string;
  rate: number;
  source: RateSource;
  zeroDecimal: boolean;
  customRates: CustomRates;
  serverRates?: Record<string, number>;
  setCurrency: (code: CurrencyCode) => void;
  setCustomRate: (code: CurrencyCode, rate: number) => void;
  resetCustomRate: (code: CurrencyCode) => void;
  convertCost: (usd: number | undefined | null) => number;
  formatCost: (usd: number | undefined | null) => string;
  formatConvertedCost: (convertedAmount: number | undefined | null) => string;
}

const CurrencyContext = React.createContext<CurrencyContextValue | null>(null);

export function CurrencyProvider({
  children,
  serverRates,
}: {
  children: React.ReactNode;
  serverRates?: Record<string, number>;
}) {
  const [currency, setCurrencyState] = React.useState<CurrencyCode>(readStoredCurrency);
  const [customRates, setCustomRates] = React.useState<CustomRates>(readStoredCustomRates);

  const setCurrency = React.useCallback((code: CurrencyCode) => {
    setCurrencyState(code);
    try {
      localStorage.setItem(CURRENCY_STORAGE_KEY, code);
    } catch {
      // ignore storage errors
    }
  }, []);

  const setCustomRate = React.useCallback((code: CurrencyCode, rate: number) => {
    if (code === 'USD' || !isValidRate(rate)) return;
    setCustomRates((prev) => {
      const next: CustomRates = { ...prev, [code]: rate };
      try {
        localStorage.setItem(RATES_STORAGE_KEY, JSON.stringify(next));
      } catch {
        // ignore storage errors
      }
      return next;
    });
  }, []);

  const resetCustomRate = React.useCallback((code: CurrencyCode) => {
    setCustomRates((prev) => {
      if (!(code in prev)) return prev;
      const next: CustomRates = { ...prev };
      delete next[code];
      try {
        localStorage.setItem(RATES_STORAGE_KEY, JSON.stringify(next));
      } catch {
        // ignore storage errors
      }
      return next;
    });
  }, []);

  const resolved = React.useMemo(
    () => resolveCurrency(currency, customRates, serverRates),
    [currency, customRates, serverRates]
  );

  const convertCost = React.useCallback(
    (usd: number | undefined | null) => convertUSD(usd, resolved.rate),
    [resolved.rate]
  );

  const formatCost = React.useCallback(
    (usd: number | undefined | null) => formatCurrency(usd, resolved),
    [resolved]
  );

  const formatConvertedCost = React.useCallback(
    (amount: number | undefined | null) => formatConvertedCurrency(amount, resolved),
    [resolved]
  );

  const value = React.useMemo<CurrencyContextValue>(
    () => ({
      currency: resolved.code,
      symbol: resolved.symbol,
      rate: resolved.rate,
      source: resolved.source,
      zeroDecimal: resolved.zeroDecimal,
      customRates,
      serverRates,
      setCurrency,
      setCustomRate,
      resetCustomRate,
      convertCost,
      formatCost,
      formatConvertedCost,
    }),
    [resolved, customRates, serverRates, setCurrency, setCustomRate, resetCustomRate, convertCost, formatCost, formatConvertedCost]
  );

  return <CurrencyContext.Provider value={value}>{children}</CurrencyContext.Provider>;
}

export function useCurrency(): CurrencyContextValue {
  const ctx = React.useContext(CurrencyContext);
  if (!ctx) {
    throw new Error('useCurrency must be used within CurrencyProvider');
  }
  return ctx;
}

export { CURRENCIES };
