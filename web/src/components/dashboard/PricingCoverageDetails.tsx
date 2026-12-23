import { useState } from 'react';
import { ChevronRight, Plus } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Dialog, DialogContent, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import { useI18n } from '@/contexts/I18nContext';
import { cn, formatPercent } from '@/lib/utils';
import type { PricingCoverage } from '@/types/api';

function coverageLabel(coverage: PricingCoverage): string {
  const rate = coverage.coverage_rate;
  if (rate === null) return '—';
  if (rate >= 0.9995 && coverage.unpriced_tokens > 0) return '>99.9%';
  if (rate > 0 && rate < 0.0005) return '<0.1%';
  return formatPercent(rate);
}

export function PricingCoverageDetails({
  coverage,
  onAddModelPrice,
}: {
  coverage: PricingCoverage;
  onAddModelPrice?: (model: string) => void;
}) {
  const { locale, t: translate } = useI18n();
  const [open, setOpen] = useState(false);
  const retained = coverage.reported_tokens + coverage.estimated_tokens + coverage.unpriced_tokens;
  const parts = [
    ...(coverage.reported_tokens > 0
      ? [{ label: translate('coverage.reported'), tokens: coverage.reported_tokens, color: 'bg-emerald-500' }]
      : []),
    { label: translate('coverage.estimated'), tokens: coverage.estimated_tokens, color: 'bg-sky-500' },
    { label: translate('coverage.unpriced'), tokens: coverage.unpriced_tokens, color: 'bg-amber-500' },
  ];
  const title = `${translate(coverage.archived_tokens ? 'coverage.retained' : 'coverage.title')} ${coverageLabel(coverage)}`;

  return (
    <>
      <button
        type="button"
        aria-haspopup="dialog"
        aria-expanded={open}
        onClick={() => setOpen(true)}
        className={cn(
          'mt-1 inline-flex max-w-full cursor-pointer items-center gap-0.5 rounded-sm py-1 text-left text-[11px] font-medium tabular-nums hover:underline focus-visible:ring-2 focus-visible:ring-border-strong',
          coverage.unpriced_tokens > 0 ? 'text-amber-700 dark:text-amber-400' : 'text-muted-foreground hover:text-foreground'
        )}
      >
        {title}
        <ChevronRight className="h-3 w-3 shrink-0" aria-hidden />
      </button>
      {open && (
        <Dialog open onOpenChange={setOpen}>
          <DialogContent className="space-y-4 p-4 text-xs leading-relaxed sm:p-6" onClose={() => setOpen(false)}>
            <DialogHeader>
              <DialogTitle className="leading-snug">{title}</DialogTitle>
              <p className="text-muted-foreground">
                {retained > 0 ? translate('coverage.basis', { count: retained.toLocaleString(locale) }) : translate('coverage.noDetails')}
              </p>
            </DialogHeader>
            {retained > 0 && (
              <div>
                <div className="mb-3 flex h-2 overflow-hidden rounded-full" aria-hidden>
                  {parts.map(({ label, tokens, color }) => (
                    <span key={label} className={color} style={{ width: `${(tokens / retained) * 100}%` }} />
                  ))}
                </div>
                <dl className="space-y-2">
                  {parts.map(({ label, tokens, color }) => (
                    <div key={label} className="flex flex-wrap items-center justify-between gap-x-3">
                      <dt className="flex items-center gap-2">
                        <span className={cn('size-2 shrink-0 rounded-full', color)} aria-hidden />
                        {label}
                      </dt>
                      <dd className="font-mono tabular-nums">{tokens.toLocaleString(locale)}</dd>
                    </div>
                  ))}
                </dl>
              </div>
            )}
            {coverage.archived_tokens > 0 && (
              <p className="rounded-md bg-muted p-3 text-muted-foreground">
                {translate('coverage.archived', { count: coverage.archived_tokens.toLocaleString(locale) })}
              </p>
            )}
            {coverage.unpriced_models.length > 0 && (
              <section className="space-y-1.5 border-t border-border pt-4">
                <h3 className="font-semibold">{translate('coverage.models')}</h3>
                <p className="text-muted-foreground">{translate('coverage.warning')}</p>
                <ul className="divide-y divide-border">
                  {coverage.unpriced_models.map(({ model, total_tokens }) => (
                    <li key={model} className="flex flex-wrap items-center justify-between gap-2 py-2 font-mono tabular-nums">
                      <span className="min-w-0 flex-1 break-all">{model}</span>
                      <div className="flex shrink-0 items-center gap-2">
                        <span>{total_tokens.toLocaleString(locale)}</span>
                        {onAddModelPrice && (
                          <Button
                            type="button"
                            size="sm"
                            variant="outline"
                            className="h-6 gap-1 px-2 font-sans text-[11px]"
                            onClick={() => {
                              setOpen(false);
                              onAddModelPrice(model);
                            }}
                          >
                            <Plus className="h-3 w-3" />
                            {translate('coverage.addPrice')}
                          </Button>
                        )}
                      </div>
                    </li>
                  ))}
                </ul>
              </section>
            )}
          </DialogContent>
        </Dialog>
      )}
    </>
  );
}
