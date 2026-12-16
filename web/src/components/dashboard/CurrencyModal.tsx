import * as React from 'react';
import { RefreshCw, RotateCcw } from 'lucide-react';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { CURRENCIES, useCurrency } from '@/contexts/CurrencyContext';
import { useI18n, type TranslationKey } from '@/contexts/I18nContext';
import { formatRateValue, parseCustomRate, resolveCurrency, type CurrencyCode } from '@/lib/currency';
import { cn, formatRelativeTime } from '@/lib/utils';

interface CurrencyModalProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}

export function CurrencyModal({ open, onOpenChange }: CurrencyModalProps) {
  const { t, locale } = useI18n();
  const {
    currency,
    rate,
    source,
    customRates,
    serverRates,
    serverSources,
    serverUpdatedAt,
    canRefreshRates,
    refreshingRates,
    refreshRates,
    setCurrency,
    setCustomRate,
    resetCustomRate,
  } = useCurrency();

  const [rateInput, setRateInput] = React.useState('');
  const [rateError, setRateError] = React.useState(false);
  const [syncError, setSyncError] = React.useState<string | null>(null);

  React.useEffect(() => {
    if (!open) return;
    setRateInput(formatRateValue(rate));
    setRateError(false);
    setSyncError(null);
  }, [open, currency, rate]);

  function handleSelect(code: CurrencyCode) {
    setCurrency(code);
    const next = resolveCurrency(code, customRates, serverRates, serverSources);
    setRateInput(formatRateValue(next.rate));
    setRateError(false);
  }

  function handleSaveRate(e: React.FormEvent) {
    e.preventDefault();
    if (currency === 'USD') {
      onOpenChange(false);
      return;
    }
    const parsed = parseCustomRate(rateInput);
    if (parsed === null) {
      setRateError(true);
      return;
    }
    setCustomRate(currency, parsed);
    setRateError(false);
  }

  async function handleRefresh() {
    setSyncError(null);
    try {
      await refreshRates();
    } catch {
      setSyncError(t('currency.refreshFailed'));
    }
  }

  const sourceLabel = t(`currency.source.${source}` as TranslationKey);

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-w-md p-5" onClose={() => onOpenChange(false)}>
        <DialogHeader>
          <DialogTitle>{t('currency.title')}</DialogTitle>
          <DialogDescription>{t('currency.desc')}</DialogDescription>
        </DialogHeader>

        {(serverUpdatedAt || canRefreshRates) && (
          <div className="mb-3 flex flex-wrap items-center justify-between gap-2 rounded-md border border-border/70 bg-muted/30 px-2.5 py-1.5 text-[11px] text-muted-foreground">
            <span>
              {serverUpdatedAt
                ? t('currency.updatedAt', { time: formatRelativeTime(serverUpdatedAt, locale) })
                : t('currency.source.builtin')}
            </span>
            {canRefreshRates && (
              <button
                type="button"
                disabled={refreshingRates}
                onClick={handleRefresh}
                className="inline-flex cursor-pointer items-center gap-1 rounded px-1.5 py-0.5 font-medium text-foreground transition-colors hover:bg-muted disabled:cursor-not-allowed disabled:opacity-50"
              >
                <RefreshCw className={cn('h-3 w-3', refreshingRates && 'animate-spin')} />
                <span>{refreshingRates ? t('currency.refreshing') : t('currency.refresh')}</span>
              </button>
            )}
          </div>
        )}

        {syncError && (
          <p role="alert" className="mb-2 text-[11px] text-destructive">
            {syncError}
          </p>
        )}

        <div className="grid grid-cols-2 gap-2 sm:grid-cols-3">
          {CURRENCIES.map((item) => {
            const active = currency === item.code;
            const resolved = resolveCurrency(item.code, customRates, serverRates, serverSources);
            return (
              <button
                key={item.code}
                type="button"
                aria-pressed={active}
                onClick={() => handleSelect(item.code)}
                className={cn(
                  'flex cursor-pointer flex-col items-start rounded-md border px-2.5 py-2 text-left transition-colors',
                  active
                    ? 'border-emerald-500/60 bg-emerald-500/10 text-foreground ring-1 ring-emerald-500/30'
                    : 'border-border bg-card text-foreground hover:bg-muted/60'
                )}
              >
                <div className="flex w-full items-center justify-between gap-1">
                  <span className="font-mono text-xs font-semibold">{item.code}</span>
                  <span className="font-mono text-xs text-muted-foreground">{item.symbol}</span>
                </div>
                <span className="mt-0.5 truncate text-[11px] text-muted-foreground">
                  {t(`currency.name.${item.code}` as TranslationKey)}
                </span>
                <span className="mt-1 font-mono text-[10px] text-muted-foreground tabular-nums">
                  {item.code === 'USD' ? '1 USD' : `1 USD = ${formatRateValue(resolved.rate)}`}
                </span>
              </button>
            );
          })}
        </div>

        {currency !== 'USD' && (
          <form onSubmit={handleSaveRate} className="mt-4 space-y-2 rounded-md border border-border bg-muted/30 p-3">
            <div className="flex items-center justify-between gap-2 text-xs">
              <span className="font-medium text-foreground">
                {t('currency.rateLabel', { code: currency })}
              </span>
              <span
                className={cn(
                  'rounded border px-1.5 py-0.5 text-[10px]',
                  source === 'live'
                    ? 'border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-400'
                    : 'border-border bg-card text-muted-foreground'
                )}
              >
                {sourceLabel}
              </span>
            </div>
            <div className="flex items-center gap-2">
              <span className="shrink-0 font-mono text-xs text-muted-foreground">1 USD =</span>
              <Input
                type="number"
                step="any"
                min="0.0001"
                max="1000000"
                value={rateInput}
                onChange={(e) => {
                  setRateInput(e.target.value);
                  setRateError(false);
                }}
                className="h-8 font-mono text-xs"
                aria-label={t('currency.rateLabel', { code: currency })}
              />
              <span className="shrink-0 font-mono text-xs text-muted-foreground">{currency}</span>
              <Button type="submit" size="sm" className="h-8 shrink-0">
                {t('common.save')}
              </Button>
            </div>
            {rateError && (
              <p role="alert" className="text-[11px] text-destructive">
                {t('currency.invalidRate')}
              </p>
            )}
            {source === 'custom' && (
              <button
                type="button"
                onClick={() => {
                  resetCustomRate(currency);
                  const fallback = resolveCurrency(currency, {}, serverRates, serverSources);
                  setRateInput(formatRateValue(fallback.rate));
                  setRateError(false);
                }}
                className="inline-flex cursor-pointer items-center gap-1 text-[11px] text-muted-foreground hover:text-foreground"
              >
                <RotateCcw className="h-3 w-3" />
                <span>{t('currency.resetRate')}</span>
              </button>
            )}
          </form>
        )}

        <p className="mt-3 text-[11px] text-muted-foreground">{t('currency.note')}</p>

        <DialogFooter>
          <Button size="sm" variant="outline" onClick={() => onOpenChange(false)}>
            {t('common.done')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
