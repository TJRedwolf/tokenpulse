import * as React from 'react';
import { ArrowUpRight, Coins, Database, Layers, Zap } from 'lucide-react';
import { MiniSparkline } from '@/components/charts/MiniSparkline';
import { useCurrency } from '@/contexts/CurrencyContext';
import { useI18n } from '@/contexts/I18nContext';
import { useTheme } from '@/contexts/ThemeContext';
import { budgetLevel } from '@/lib/budget';
import { canCompareCosts, formatChange } from '@/lib/trend';
import { cn, formatPercent, formatTokens } from '@/lib/utils';
import type {
  AnalyticsPrevious,
  BudgetStatus,
  DeviceSummary,
  KPISummary,
  PricingCoverage,
  TimeseriesPoint,
} from '@/types/api';
import { PricingCoverageDetails } from './PricingCoverageDetails';

interface KpiCardsProps {
  kpi?: KPISummary;
  devices?: DeviceSummary[];
  timeseries?: TimeseriesPoint[];
  budgetStatuses?: BudgetStatus[];
  loading?: boolean;
  previous?: AnalyticsPrevious;
  coverage?: PricingCoverage;
  onOpenDevices?: () => void;
  onAddModelPrice?: (model: string) => void;
}

function DeltaPill({
  current,
  prior,
  text,
  higherIsGood,
}: {
  current: number;
  prior?: number;
  text?: string;
  higherIsGood: boolean;
}) {
  if (!text || prior === undefined || !Number.isFinite(prior)) return null;
  const diff = current - prior;
  const isNeutral = Math.abs(diff) < 1e-9;
  const isPositive = diff > 0;
  const isGood = isNeutral ? null : higherIsGood ? isPositive : !isPositive;
  const shortText = text.split(' ')[0] ?? text;

  return (
    <span
      title={text}
      className={cn(
        'inline-flex shrink-0 items-center rounded-md px-1.5 py-0.5 font-mono text-[11px] font-semibold tabular-nums',
        isGood === true
          ? 'bg-emerald-500/12 text-up'
          : isGood === false
            ? 'bg-rose-500/12 text-down'
            : 'bg-surface-3 text-muted-foreground'
      )}
    >
      {shortText}
    </span>
  );
}

export function KpiCards({
  kpi,
  devices = [],
  timeseries = [],
  budgetStatuses = [],
  loading = false,
  previous,
  coverage,
  onOpenDevices,
  onAddModelPrice,
}: KpiCardsProps) {
  const { t } = useI18n();
  const { theme } = useTheme();
  const { formatCost } = useCurrency();
  const isDark = theme === 'dark';
  const tokenBreakdownId = React.useId();

  const tokenSpark = React.useMemo(() => timeseries.map((p) => p.total_tokens), [timeseries]);
  const costSpark = React.useMemo(() => timeseries.map((p) => p.cost_usd), [timeseries]);
  const cacheSpark = React.useMemo(
    () =>
      timeseries.map((p) => {
        const denom = p.input_tokens + p.cache_read_tokens + p.cache_write_tokens;
        return denom > 0 ? (p.cache_read_tokens / denom) * 100 : 0;
      }),
    [timeseries]
  );

  const burnSpark24h = React.useMemo(() => {
    const totals = new Array<number>(24).fill(0);
    let hasAny = false;
    for (const d of devices) {
      if (!d.sparkline_24h || d.sparkline_24h.length === 0) continue;
      for (let i = 0; i < Math.min(24, d.sparkline_24h.length); i++) {
        const v = d.sparkline_24h[i] ?? 0;
        if (v > 0) {
          totals[i] += v;
          hasAny = true;
        }
      }
    }
    return hasAny ? totals : [];
  }, [devices]);

  if (loading) {
    return (
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 md:grid-cols-1 lg:grid-cols-2 xl:grid-cols-4">
        {Array.from({ length: 4 }).map((_, i) => (
          <div key={i} className="rounded-2xl border border-border bg-card p-4">
            <div className="h-4 w-24 animate-pulse rounded bg-muted" />
            <div className="mt-3 h-7 w-28 animate-pulse rounded bg-muted" />
            <div className="mt-2.5 h-3 w-36 animate-pulse rounded bg-muted/70" />
            <div className="mt-3 h-7 w-full animate-pulse rounded bg-muted/50" />
          </div>
        ))}
      </div>
    );
  }

  const totalTokens = kpi?.total_tokens ?? 0;
  const inputTokens = kpi?.input_tokens ?? 0;
  const outputTokens = kpi?.output_tokens ?? 0;
  const cacheRead = kpi?.cache_read_tokens ?? 0;
  const cacheWrite = kpi?.cache_write_tokens ?? 0;
  const totalCost = kpi?.total_cost_usd ?? 0;
  const unknownCost =
    kpi?.cost_unavailable !== undefined
      ? kpi.cost_unavailable
      : totalCost === 0 && (Boolean(coverage?.unpriced_tokens) || Boolean(coverage?.archived_tokens));
  const missingPrices =
    Boolean(kpi?.partial_cost) ||
    Boolean(coverage?.unpriced_tokens) ||
    (unknownCost && totalTokens > 0);

  const cacheDenom = inputTokens + cacheRead + cacheWrite;
  const computedCacheRate =
    kpi?.cache_hit_rate !== undefined
      ? kpi.cache_hit_rate
      : cacheDenom > 0
        ? cacheRead / cacheDenom
        : 0;

  const cacheSavings = kpi?.cache_savings_usd ?? 0;
  const onlineDevices = devices.filter((d) => d.online);
  const onlineCount = onlineDevices.length;
  const totalDeviceCount = devices.length;
  const burnRate = kpi?.burn_rate_tokens_per_hour ?? 0;

  const regularTokens = inputTokens + outputTokens;
  const cacheTokens = cacheRead + cacheWrite;
  const prior = previous?.available && kpi?.record_count ? previous.kpi : undefined;
  const priorCacheRate =
    prior && prior.input_tokens + prior.cache_read_tokens + prior.cache_write_tokens > 0
      ? prior.cache_hit_rate
      : undefined;

  const tokenChange = formatChange(totalTokens, prior?.total_tokens, formatTokens);
  const costChange = canCompareCosts(coverage, previous)
    ? formatChange(totalCost, prior?.total_cost_usd, formatCost)
    : undefined;
  const cacheChange = formatChange(
    computedCacheRate,
    cacheDenom > 0 ? priorCacheRate : undefined,
    (delta) => t('kpi.points', { value: (delta * 100).toFixed(1) }),
    false
  );
  const burnChange = formatChange(burnRate, prior?.burn_rate_tokens_per_hour, formatTokens);

  const primaryBudget = budgetStatuses.find((b) => b.metric === 'cost') ?? budgetStatuses[0];
  const primaryBudgetPct = primaryBudget ? Math.min(100, Math.max(0, primaryBudget.ratio * 100)) : 0;
  const primaryBudgetLevel = primaryBudget ? budgetLevel(primaryBudget.ratio) : 'ok';

  const recordsSubtitle = t('kpi.recordsCount', {
    count: (kpi?.record_count ?? 0).toLocaleString('en-US'),
  });
  const savingsSubtitle = t('kpi.estSavings', { amount: formatCost(cacheSavings) });
  const burnSubtitle = t('kpi.burnRateAvg', { rate: formatTokens(Math.round(burnRate)) });

  const cardShell =
    'relative flex flex-col justify-between overflow-hidden rounded-2xl border border-border bg-card px-4 pt-3.5 pb-3 text-card-foreground shadow-[0_1px_2px_rgba(15,23,42,0.04)] dark:shadow-[inset_0_1px_0_0_rgba(255,255,255,0.035)]';

  const devicesCardInner = (
    <>
      <div>
        <div className="flex items-center justify-between gap-2">
          <div className="flex min-w-0 items-center gap-2 text-xs font-medium text-muted-foreground">
            <span className="flex h-5 w-5 shrink-0 items-center justify-center rounded-md bg-surface-3 text-foreground/80">
              <Zap className="h-3 w-3" />
            </span>
            <span className="truncate">{t('kpi.onlineDevicesBurn')}</span>
          </div>
          {onOpenDevices && (
            <ArrowUpRight className="h-3.5 w-3.5 shrink-0 text-muted-foreground transition-transform group-hover:translate-x-0.5 group-hover:-translate-y-0.5 group-hover:text-foreground" />
          )}
        </div>

        <div className="mt-2.5 flex flex-wrap items-baseline gap-2">
          <span className="whitespace-nowrap font-mono text-[22px] font-semibold leading-none tracking-tight text-foreground tabular-nums 2xl:text-[26px]">
            {onlineCount}
            <span className="text-base font-normal text-muted-foreground 2xl:text-lg"> / {totalDeviceCount}</span>
          </span>
          <span className="whitespace-nowrap font-mono text-xs text-muted-foreground tabular-nums">
            {formatTokens(Math.round(burnRate))}/h
          </span>
          {previous && (
            <DeltaPill
              current={burnRate}
              prior={prior?.burn_rate_tokens_per_hour}
              text={burnChange}
              higherIsGood
            />
          )}
        </div>

        <div className="mt-2 flex flex-wrap items-center gap-x-2.5 gap-y-1 font-mono text-[11px] text-muted-foreground">
          {onlineDevices.length > 0 ? (
            onlineDevices.slice(0, 2).map((d) => (
              <span
                key={d.device_id}
                className={cn(
                  'inline-flex items-center gap-1.5',
                  onlineDevices.length === 1 ? 'min-w-0 max-w-full' : 'max-w-[140px]'
                )}
              >
                <span className="h-1.5 w-1.5 shrink-0 rounded-full bg-brand shadow-[0_0_6px_var(--brand)]" />
                <span className="truncate">{d.device_name || d.device_id}</span>
              </span>
            ))
          ) : (
            <span className="truncate">{burnSubtitle}</span>
          )}
        </div>
      </div>

      <div className="-mx-4 -mb-3 mt-2.5" title={t('device.sparkline24h')}>
        <MiniSparkline
          values={burnSpark24h.length > 1 ? burnSpark24h : [0, 0]}
          color={isDark ? '#a78bfa' : '#7c3aed'}
          height={30}
          ariaLabel={t('device.sparkline24h')}
        />
      </div>
    </>
  );

  return (
    <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 xl:grid-cols-4">
      {/* Card 1: Total Tokens */}
      <div
        tabIndex={0}
        aria-describedby={tokenBreakdownId}
        className={cn(
          cardShell,
          'group overflow-visible outline-none transition-colors hover:border-border-strong focus-visible:ring-2 focus-visible:ring-ring'
        )}
      >
        <div>
          <div className="flex items-center gap-2 text-xs font-medium text-muted-foreground">
            <span className="flex h-5 w-5 shrink-0 items-center justify-center rounded-md bg-surface-3 text-foreground/80">
              <Layers className="h-3 w-3" />
            </span>
            <span className="truncate">{t('kpi.totalTokens')}</span>
          </div>

          <div className="mt-2.5 flex flex-wrap items-baseline gap-2">
            <span className="whitespace-nowrap font-mono text-[22px] font-semibold leading-none tracking-tight text-foreground tabular-nums 2xl:text-[26px]">
              {formatTokens(totalTokens)}
            </span>
            {previous && (
              <DeltaPill
                current={totalTokens}
                prior={prior?.total_tokens}
                text={tokenChange}
                higherIsGood
              />
            )}
          </div>

          <div className="mt-2 flex flex-wrap items-center gap-x-2.5 gap-y-0.5 font-mono text-[11px] text-muted-foreground tabular-nums">
            <span>{t('kpi.regularSegment', { value: formatTokens(regularTokens) })}</span>
            <span>{t('kpi.cacheSegment', { value: formatTokens(cacheTokens) })}</span>
          </div>
        </div>

        {tokenSpark.length > 1 && (
          <div className="-mx-4 -mb-3 mt-2.5 overflow-hidden rounded-b-2xl">
            <MiniSparkline
              values={tokenSpark}
              color={isDark ? '#10b981' : '#059669'}
              height={30}
            />
          </div>
        )}

        <div
          id={tokenBreakdownId}
          role="tooltip"
          className="pointer-events-none invisible absolute left-2 top-full z-30 mt-1.5 w-56 rounded-xl border border-border-strong bg-card p-3 text-card-foreground opacity-0 shadow-xl transition-all duration-150 group-hover:visible group-hover:opacity-100 group-focus-within:visible group-focus-within:opacity-100"
        >
          <div className="mb-1.5 border-b border-border pb-1 text-[11px] font-medium text-muted-foreground">
            {t('kpi.tokenBreakdown')}
          </div>
          <div className="space-y-1 font-mono text-[11px] tabular-nums">
            <div className="flex items-center justify-between gap-3">
              <span className="text-muted-foreground">{t('chart.series.input')}</span>
              <span className="font-medium text-foreground">{formatTokens(inputTokens)}</span>
            </div>
            <div className="flex items-center justify-between gap-3">
              <span className="text-muted-foreground">{t('chart.series.output')}</span>
              <span className="font-medium text-foreground">{formatTokens(outputTokens)}</span>
            </div>
            <div className="flex items-center justify-between gap-3">
              <span className="text-muted-foreground">{t('chart.series.cacheRead')}</span>
              <span className="font-medium text-up">{formatTokens(cacheRead)}</span>
            </div>
            <div className="flex items-center justify-between gap-3">
              <span className="text-muted-foreground">{t('chart.series.cacheWrite')}</span>
              <span className="font-medium text-violet-500 dark:text-violet-400">
                {formatTokens(cacheWrite)}
              </span>
            </div>
          </div>
        </div>
      </div>

      {/* Card 2: API Equivalent Cost */}
      <div className={cardShell}>
        <div>
          <div className="flex items-center gap-2 text-xs font-medium text-muted-foreground">
            <span className="flex h-5 w-5 shrink-0 items-center justify-center rounded-md bg-surface-3 text-foreground/80">
              <Coins className="h-3 w-3" />
            </span>
            <span className="truncate">
              {t(missingPrices && !unknownCost ? 'kpi.partialCost' : 'kpi.apiCost')}
            </span>
          </div>

          <div className="mt-2.5 flex flex-wrap items-baseline gap-2">
            <span className="whitespace-nowrap font-mono text-[22px] font-semibold leading-none tracking-tight text-foreground tabular-nums 2xl:text-[26px]">
              {unknownCost ? '—' : formatCost(totalCost)}
            </span>
            {previous && (
              <DeltaPill
                current={totalCost}
                prior={prior?.total_cost_usd}
                text={costChange}
                higherIsGood={false}
              />
            )}
          </div>

          {primaryBudget ? (
            <div className="mt-2 flex items-center gap-2 text-[11px] text-muted-foreground">
              <span className="shrink-0 truncate max-w-[84px]" title={primaryBudget.name}>
                {primaryBudget.name}
              </span>
              <div className="h-1.5 flex-1 overflow-hidden rounded-full bg-surface-3">
                <div
                  className={cn(
                    'h-full rounded-full transition-all',
                    primaryBudgetLevel === 'over'
                      ? 'bg-rose-500'
                      : primaryBudgetLevel === 'warn'
                        ? 'bg-amber-500'
                        : 'bg-brand'
                  )}
                  style={{ width: `${primaryBudgetPct}%` }}
                />
              </div>
              <span className="shrink-0 font-mono tabular-nums">
                {Math.round(primaryBudget.ratio * 100)}%
              </span>
            </div>
          ) : (
            <div className="mt-2 truncate font-mono text-[11px] text-muted-foreground tabular-nums">
              {recordsSubtitle}
            </div>
          )}

          {coverage && (
            <PricingCoverageDetails coverage={coverage} onAddModelPrice={onAddModelPrice} />
          )}
        </div>

        {costSpark.length > 1 && (
          <div className="-mx-4 -mb-3 mt-2.5">
            <MiniSparkline
              values={costSpark}
              color={isDark ? '#f5a524' : '#d97706'}
              height={30}
            />
          </div>
        )}
      </div>

      {/* Card 3: Cache Hit Rate */}
      <div className={cardShell}>
        <div>
          <div className="flex items-center gap-2 text-xs font-medium text-muted-foreground">
            <span className="flex h-5 w-5 shrink-0 items-center justify-center rounded-md bg-surface-3 text-foreground/80">
              <Database className="h-3 w-3" />
            </span>
            <span className="truncate">{t('kpi.cacheHitRate')}</span>
          </div>

          <div className="mt-2.5 flex flex-wrap items-baseline gap-2">
            <span className="whitespace-nowrap font-mono text-[22px] font-semibold leading-none tracking-tight text-foreground tabular-nums 2xl:text-[26px]">
              {formatPercent(computedCacheRate)}
            </span>
            {previous && (
              <DeltaPill
                current={computedCacheRate}
                prior={cacheDenom > 0 ? priorCacheRate : undefined}
                text={cacheChange}
                higherIsGood
              />
            )}
          </div>

          <div
            title={savingsSubtitle}
            className={cn(
              'mt-2 truncate font-mono text-[11px] tabular-nums',
              cacheSavings > 0 ? 'font-medium text-up' : 'text-muted-foreground'
            )}
          >
            {savingsSubtitle}
          </div>
        </div>

        {cacheSpark.length > 1 && (
          <div className="-mx-4 -mb-3 mt-2.5">
            <MiniSparkline
              values={cacheSpark}
              color={isDark ? '#38bdf8' : '#0284c7'}
              height={30}
            />
          </div>
        )}
      </div>

      {/* Card 4: Online Devices / Burn Rate */}
      {onOpenDevices ? (
        <button
          type="button"
          onClick={onOpenDevices}
          title={t('kpi.viewDevices')}
          className={cn(
            cardShell,
            'group cursor-pointer text-left outline-none transition-colors hover:border-border-strong focus-visible:ring-2 focus-visible:ring-ring'
          )}
        >
          {devicesCardInner}
        </button>
      ) : (
        <div className={cardShell}>{devicesCardInner}</div>
      )}
    </div>
  );
}
