import { ArrowUpRight, Bell } from 'lucide-react';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { useCurrency } from '@/contexts/CurrencyContext';
import { useI18n, type TranslationKey } from '@/contexts/I18nContext';
import { budgetLevel, formatBudgetValue } from '@/lib/budget';
import { computeBudgetProjection } from '@/lib/dashboardMetrics';
import { cn } from '@/lib/utils';
import type { BudgetPeriod, BudgetStatus, NotifyScope } from '@/types/api';

interface BudgetProgressProps {
  statuses: BudgetStatus[];
  onManage?: () => void;
  stacked?: boolean;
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

export function BudgetProgress({ statuses, onManage, stacked = false }: BudgetProgressProps) {
  const { locale, t } = useI18n();
  const { symbol, rate, zeroDecimal } = useCurrency();

  if (statuses.length === 0) {
    return null;
  }

  const currency = { symbol, rate, zeroDecimal };
  const orderedStatuses = stacked
    ? [...statuses].sort((a, b) => b.ratio - a.ratio)
    : statuses;

  return (
    <section
      aria-label={t('budget.progressTitle')}
      className={cn(
        'flex flex-col rounded-2xl border border-border bg-card p-4 text-card-foreground shadow-[0_1px_2px_rgba(15,23,42,0.04)] dark:shadow-[inset_0_1px_0_0_rgba(255,255,255,0.035)] sm:px-5',
        stacked && 'flex-1'
      )}
    >
      <div className="mb-3 flex items-center justify-between gap-2">
        <div className="flex items-center gap-1.5 text-sm font-medium text-foreground">
          <Bell className="h-3.5 w-3.5 text-muted-foreground" aria-hidden="true" />
          <span>{t('budget.progressTitle')}</span>
          {stacked && statuses.length > 2 && (
            <span className="rounded-md bg-surface-3 px-1.5 py-0.5 font-mono text-[10.5px] text-muted-foreground tabular-nums">
              {statuses.length}
            </span>
          )}
        </div>
        {onManage && (
          <Button
            type="button"
            variant="ghost"
            size="sm"
            onClick={onManage}
            className="h-6 gap-1 px-2 text-xs text-muted-foreground hover:text-foreground"
          >
            <span>{t('budget.manage')}</span>
            <ArrowUpRight className="h-3.5 w-3.5" aria-hidden="true" />
          </Button>
        )}
      </div>

      <div
        className={cn(
          'grid grid-cols-1 gap-3',
          stacked && statuses.length === 1 && 'flex-1 content-center',
          stacked && statuses.length > 2 && 'max-h-[208px] overflow-y-auto pr-1',
          !stacked && statuses.length === 2 && 'md:grid-cols-2',
          !stacked && statuses.length >= 3 && 'md:grid-cols-2 xl:grid-cols-3'
        )}
      >
        {orderedStatuses.map((item) => {
          const level = budgetLevel(item.ratio);
          const pct = Math.max(0, item.ratio * 100);
          const barWidth = Math.min(100, pct);
          const costUnavailable = item.metric === 'cost' && Boolean(item.cost_unavailable);
          const partialCost = item.metric === 'cost' && Boolean(item.partial_cost);
          const usedStr = costUnavailable
            ? '—'
            : partialCost
              ? `≥${formatBudgetValue(item.metric, item.used, currency)}`
              : formatBudgetValue(item.metric, item.used, currency);
          const limitStr = formatBudgetValue(item.metric, item.limit, currency);
          const projection = costUnavailable
            ? { remainingDays: 0, projectedUsed: null, progressRatio: 0 }
            : computeBudgetProjection(item.used, item.period_start, item.period_end);
          const projectedStr =
            projection.projectedUsed !== null
              ? formatBudgetValue(item.metric, projection.projectedUsed, currency)
              : null;
          const tooltip = t('budget.periodTooltip', {
            start: formatShortDateTime(item.period_start, locale),
            end: formatShortDateTime(item.period_end, locale),
          });

          return (
            <div
              key={item.budget_id}
              title={tooltip}
              className="rounded-xl border border-border/75 bg-surface-2 px-3 py-2.5"
            >
              <div className="flex items-center justify-between gap-2">
                <div className="flex min-w-0 items-center gap-1.5">
                  <span className="truncate text-xs font-medium text-foreground">{item.name}</span>
                  <Badge variant="outline" className="shrink-0 whitespace-nowrap px-1.5 py-0 text-[10px]">
                    {t(PERIOD_KEY[item.period] ?? 'budget.periodMonth')}
                  </Badge>
                  {!stacked && (
                    <Badge variant="outline" className="shrink-0 whitespace-nowrap px-1.5 py-0 text-[10px]">
                      {t(SCOPE_KEY[item.scope] ?? 'notify.scopePersonal')}
                      {item.scope === 'team' && item.team_group ? `: ${item.team_group}` : ''}
                    </Badge>
                  )}
                </div>
                <span className="shrink-0 whitespace-nowrap font-mono text-xs font-medium text-foreground tabular-nums">
                  {usedStr} <span className="text-muted-foreground">/ {limitStr}</span>
                </span>
              </div>

              <div
                className="mt-2 h-1.5 w-full overflow-hidden rounded-full bg-surface-3"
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
                        : 'bg-brand-gradient'
                  )}
                  style={{ width: `${barWidth}%` }}
                />
              </div>

              <div className="mt-1.5 flex items-center justify-between gap-2 text-[11px] text-muted-foreground tabular-nums">
                <span className="whitespace-nowrap">
                  {projection.remainingDays > 0
                    ? t('overview.budgetRemainingDays', { days: projection.remainingDays })
                    : `${pct.toFixed(pct >= 100 ? 0 : 1)}%`}
                </span>
                <span className="truncate whitespace-nowrap font-mono">
                  {projectedStr
                    ? t('overview.budgetProjected', { value: projectedStr })
                    : item.approximate
                      ? t('budget.approximate')
                      : `${pct.toFixed(pct >= 100 ? 0 : 1)}%`}
                </span>
              </div>
            </div>
          );
        })}
      </div>
    </section>
  );
}
