import * as React from 'react';
import { RotateCcw } from 'lucide-react';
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
import { parseCustomRate, resolveCurrency, type CurrencyCode } from '@/lib/currency';
import { cn } from '@/lib/utils';

interface CurrencyModalProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}

export function CurrencyModal({ open, onOpenChange }: CurrencyModalProps) {
  const { t } = useI18n();
  const {
    currency,
    rate,
    source,
    customRates,
    serverRates,
    setCurrency,
    setCustomRate,
    resetCustomRate,
  } = useCurrency();

  const [rateInput, setRateInput] = React.useState('');
  const [rateError, setRateError] = React.useState(false);

  React.useEffect(() => {
    if (!open) return;
    setRateInput(String(rate));
    setRateError(false);
  }, [open, currency, rate]);

  function handleSelect(code: CurrencyCode) {
    setCurrency(code);
    const next = resolveCurrency(code, customRates, serverRates);
    setRateInput(String(next.rate));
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

  const sourceLabel = t(`currency.source.${source}` as TranslationKey);

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-w-md p-5" onClose={() => onOpenChange(false)}>
        <DialogHeader>
          <DialogTitle>{t('currency.title')}</DialogTitle>
          <DialogDescription>{t('currency.desc')}</DialogDescription>
        </DialogHeader>

        <div className="grid grid-cols-2 gap-2 sm:grid-cols-3">
          {CURRENCIES.map((item) => {
            const active = currency === item.code;
            const resolved = resolveCurrency(item.code, customRates, serverRates);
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
                  {item.code === 'USD' ? '1 USD' : `1 USD = ${resolved.rate}`}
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
              <span className="rounded border border-border bg-card px-1.5 py-0.5 text-[10px] text-muted-foreground">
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
                  const fallback = resolveCurrency(currency, {}, serverRates);
                  setRateInput(String(fallback.rate));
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
