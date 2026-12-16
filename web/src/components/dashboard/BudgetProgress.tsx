import { Bell, Settings2 } from 'lucide-react';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { useCurrency } from '@/contexts/CurrencyContext';
import { useI18n, type TranslationKey } from '@/contexts/I18nContext';
import { budgetLevel, formatBudgetValue } from '@/lib/budget';
import { cn } from '@/lib/utils';
import type { BudgetPeriod, BudgetStatus, NotifyScope } from '@/types/api';

interface BudgetProgressProps {
  statuses: BudgetStatus[];
  onManage?: () => void;
}

const SCOPE_KEY: Record<NotifyScope, TranslationKey> = {
  personal: 'notify.scopePersonal',
  team: 'notify.scopeTeam',
  global: 'notify.scopeGlobal',
};

const PERIOD_KEY: Record<BudgetPeriod, TranslationKey> = {
  day: 'budget.periodDay',
  week: 'budget.periodWeek',
  month: 'budget.periodMonth',
};

function formatShortDateTime(iso: string, locale: string): string {
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return iso;
  return new Intl.DateTimeFormat(locale === 'zh' ? 'zh-CN' : 'en-US', {
    month: 'short',
    day: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
  }).format(date);
}

export function BudgetProgress({ statuses, onManage }: BudgetProgressProps) {
  const { locale, t } = useI18n();
  const { symbol, rate, zeroDecimal } = useCurrency();

  if (statuses.length === 0) {
    return null;
  }

  const currency = { symbol, rate, zeroDecimal };

  return (
    <section
      aria-label={t('budget.progressTitle')}
      className="rounded-lg border border-border bg-card px-4 py-3 text-card-foreground shadow-2xs"
    >
      <div className="mb-2.5 flex items-center justify-between gap-2">
        <div className="flex items-center gap-1.5 text-xs font-medium text-muted-foreground">
          <Bell className="h-3.5 w-3.5" aria-hidden="true" />
          <span>{t('budget.progressTitle')}</span>
        </div>
        {onManage && (
          <Button
            type="button"
            variant="ghost"
            size="sm"
            onClick={onManage}
            className="h-6 gap-1 px-2 text-[11px] text-muted-foreground hover:text-foreground"
          >
            <Settings2 className="h-3 w-3" aria-hidden="true" />
            <span>{t('budget.manage')}</span>
          </Button>
        )}
      </div>

      <div
        className={cn(
          'grid grid-cols-1 gap-3',
          statuses.length === 2 && 'md:grid-cols-2',
          statuses.length >= 3 && 'md:grid-cols-2 xl:grid-cols-3'
        )}
      >
        {statuses.map((item) => {
          const level = budgetLevel(item.ratio);
          const pct = Math.max(0, item.ratio * 100);
          const barWidth = Math.min(100, pct);
          const usedStr = formatBudgetValue(item.metric, item.used, currency);
          const limitStr = formatBudgetValue(item.metric, item.limit, currency);
          const tooltip = t('budget.periodTooltip', {
            start: formatShortDateTime(item.period_start, locale),
            end: formatShortDateTime(item.period_end, locale),
          });

          return (
            <div
              key={item.budget_id}
              title={tooltip}
              className="rounded-md border border-border/70 bg-background/60 px-3 py-2"
            >
              <div className="flex items-center justify-between gap-2">
                <div className="flex min-w-0 items-center gap-1.5">
                  <span className="truncate text-xs font-medium text-foreground">{item.name}</span>
                  <Badge variant="outline" className="shrink-0 px-1.5 py-0 text-[10px]">
                    {t(SCOPE_KEY[item.scope] ?? 'notify.scopePersonal')}
                    {item.scope === 'team' && item.team_group ? `: ${item.team_group}` : ''}
                  </Badge>
                  <Badge variant="outline" className="shrink-0 px-1.5 py-0 text-[10px]">
                    {t(PERIOD_KEY[item.period] ?? 'budget.periodMonth')}
                  </Badge>
                </div>
                <span
                  className={cn(
                    'shrink-0 font-mono text-xs font-semibold tabular-nums',
                    level === 'over'
                      ? 'text-rose-600 dark:text-rose-400'
                      : level === 'warn'
                      ? 'text-amber-600 dark:text-amber-400'
                      : 'text-emerald-600 dark:text-emerald-400'
                  )}
                >
                  {pct.toFixed(pct >= 100 ? 0 : 1)}%
                </span>
              </div>

              <div
                className="mt-1.5 h-1.5 w-full overflow-hidden rounded-full bg-muted"
                role="progressbar"
                aria-label={item.name}
                aria-valuenow={Math.round(pct)}
                aria-valuemin={0}
                aria-valuemax={100}
              >
                <div
                  className={cn(
                    'h-full rounded-full transition-all',
                    level === 'over'
                      ? 'bg-rose-500 dark:bg-rose-400'
                      : level === 'warn'
                      ? 'bg-amber-500 dark:bg-amber-400'
                      : 'bg-emerald-500 dark:bg-emerald-400'
                  )}
                  style={{ width: `${barWidth}%` }}
                />
              </div>

              <div className="mt-1.5 flex items-center justify-between gap-2 font-mono text-[11px] text-muted-foreground tabular-nums">
                <span>
                  {usedStr} / {limitStr}
                </span>
                {item.approximate && (
                  <span className="font-sans text-[10px] text-muted-foreground/80">
                    {t('budget.approximate')}
                  </span>
                )}
              </div>
            </div>
          );
        })}
      </div>
    </section>
  );
}
