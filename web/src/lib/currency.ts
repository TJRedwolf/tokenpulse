export type CurrencyCode = 'USD' | 'CNY' | 'EUR' | 'JPY' | 'GBP' | 'HKD' | 'TWD';

export interface CurrencyMeta {
  code: CurrencyCode;
  symbol: string;
  defaultRate: number;
  zeroDecimal: boolean;
}

export const CURRENCIES: readonly CurrencyMeta[] = [
  { code: 'USD', symbol: '$', defaultRate: 1, zeroDecimal: false },
  { code: 'CNY', symbol: '¥', defaultRate: 7.25, zeroDecimal: false },
  { code: 'EUR', symbol: '€', defaultRate: 0.92, zeroDecimal: false },
  { code: 'JPY', symbol: 'JP¥', defaultRate: 154, zeroDecimal: true },
  { code: 'GBP', symbol: '£', defaultRate: 0.79, zeroDecimal: false },
  { code: 'HKD', symbol: 'HK$', defaultRate: 7.78, zeroDecimal: false },
  { code: 'TWD', symbol: 'NT$', defaultRate: 32.5, zeroDecimal: true },
] as const;

const CURRENCY_BY_CODE = new Map<string, CurrencyMeta>(CURRENCIES.map((c) => [c.code, c]));

export function isCurrencyCode(value: unknown): value is CurrencyCode {
  return typeof value === 'string' && CURRENCY_BY_CODE.has(value);
}

export function getCurrencyMeta(code: CurrencyCode): CurrencyMeta {
  return CURRENCY_BY_CODE.get(code) ?? CURRENCIES[0];
}

export function isValidRate(rate: unknown): rate is number {
  return typeof rate === 'number' && Number.isFinite(rate) && rate > 0 && rate <= 1_000_000;
}

export function parseCustomRate(raw: string): number | null {
  const trimmed = raw.trim();
  if (!trimmed) return null;
  const num = Number(trimmed);
  return isValidRate(num) ? num : null;
}

export type RateSource = 'base' | 'builtin' | 'live' | 'server' | 'custom';

export interface ResolvedCurrency {
  code: CurrencyCode;
  symbol: string;
  rate: number;
  source: RateSource;
  zeroDecimal: boolean;
}

export function formatRateValue(rate: number): string {
  if (!Number.isFinite(rate) || rate <= 0) return '—';
  const rounded = Math.round(rate * 10000) / 10000;
  return String(rounded);
}

export function resolveCurrency(
  code: CurrencyCode,
  customRates?: Partial<Record<CurrencyCode, number>>,
  serverRates?: Record<string, number>,
  serverSources?: Record<string, string>
): ResolvedCurrency {
  const meta = getCurrencyMeta(code);
  if (meta.code === 'USD') {
    return {
      code: 'USD',
      symbol: meta.symbol,
      rate: 1,
      source: 'base',
      zeroDecimal: false,
    };
  }
  const custom = customRates?.[meta.code];
  if (isValidRate(custom)) {
    return {
      code: meta.code,
      symbol: meta.symbol,
      rate: custom,
      source: 'custom',
      zeroDecimal: meta.zeroDecimal,
    };
  }
  const server = serverRates?.[meta.code];
  if (isValidRate(server)) {
    const rawSource = serverSources?.[meta.code];
    return {
      code: meta.code,
      symbol: meta.symbol,
      rate: server,
      source: rawSource === 'live' ? 'live' : 'server',
      zeroDecimal: meta.zeroDecimal,
    };
  }
  return {
    code: meta.code,
    symbol: meta.symbol,
    rate: meta.defaultRate,
    source: 'builtin',
    zeroDecimal: meta.zeroDecimal,
  };
}

export function convertUSD(usd: number | undefined | null, rate: number): number {
  if (usd === undefined || usd === null || !Number.isFinite(usd)) return 0;
  return usd * (isValidRate(rate) ? rate : 1);
}

export function formatConvertedCurrency(
  amount: number | undefined | null,
  currency: Pick<ResolvedCurrency, 'symbol' | 'zeroDecimal'>
): string {
  const sym = currency.symbol;
  if (amount === undefined || amount === null || !Number.isFinite(amount)) {
    return currency.zeroDecimal ? `${sym}0` : `${sym}0.00`;
  }
  const neg = amount < 0;
  const abs = Math.abs(amount);
  const sign = neg ? '-' : '';

  if (abs === 0) {
    return currency.zeroDecimal ? `${sym}0` : `${sym}0.00`;
  }
  if (currency.zeroDecimal) {
    if (abs >= 1) {
      return `${sign}${sym}${Math.round(abs).toLocaleString('en-US')}`;
    }
    if (abs >= 0.01) {
      return `${sign}${sym}${abs.toFixed(2)}`;
    }
    return `${sign}${sym}${abs.toFixed(4)}`;
  }
  if (abs < 0.01) {
    return `${sign}${sym}${abs.toFixed(4)}`;
  }
  return `${sign}${sym}${abs.toLocaleString('en-US', {
    minimumFractionDigits: 2,
    maximumFractionDigits: 2,
  })}`;
}

export function formatCurrency(
  usd: number | undefined | null,
  currency: Pick<ResolvedCurrency, 'symbol' | 'rate' | 'zeroDecimal'>
): string {
  return formatConvertedCurrency(convertUSD(usd, currency.rate), currency);
}
