import * as React from 'react';
import { ArrowUpRight } from 'lucide-react';
import { useCurrency } from '@/contexts/CurrencyContext';
import { useI18n } from '@/contexts/I18nContext';
import { canCompareCosts, formatChange } from '@/lib/trend';
import { formatPercent, formatTokens } from '@/lib/utils';
import type { AnalyticsPrevious, DeviceSummary, KPISummary, PricingCoverage } from '@/types/api';
import { PricingCoverageDetails } from './PricingCoverageDetails';

interface KpiCardsProps {
  kpi?: KPISummary;
  devices?: DeviceSummary[];
  loading?: boolean;
  previous?: AnalyticsPrevious;
  coverage?: PricingCoverage;
  onOpenDevices?: () => void;
  onAddModelPrice?: (model: string) => void;
}

export function KpiCards({
  kpi,
  devices = [],
  loading = false,
  previous,
  coverage,
  onOpenDevices,
  onAddModelPrice,
}: KpiCardsProps) {
  const { t } = useI18n();
  const { formatCost } = useCurrency();
  const tokenBreakdownId = React.useId();

  if (loading) {
    const skeletonBorders = [
      'border-b border-r border-border lg:border-b-0',
      'border-b border-border lg:border-b-0 lg:border-r',
      'border-r border-border',
      '',
    ];
    return (
      <div className="grid grid-cols-2 overflow-hidden rounded-lg border border-border bg-card shadow-xs dark:shadow-none lg:grid-cols-4">
        {skeletonBorders.map((borderCls, i) => (
          <div key={i} className={`p-4 sm:px-5 sm:py-4 ${borderCls}`}>
            <div className="h-3.5 w-20 animate-pulse rounded bg-muted" />
            <div className="mt-2.5 h-7 w-24 animate-pulse rounded bg-muted lg:h-8" />
            <div className="mt-2 h-3 w-32 animate-pulse rounded bg-muted" />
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
  const missingPrices = Boolean(coverage?.unpriced_tokens);
  const unknownCost = totalCost === 0 && (missingPrices || Boolean(coverage?.archived_tokens));

  const cacheDenom = inputTokens + cacheRead + cacheWrite;
  const computedCacheRate =
    kpi?.cache_hit_rate !== undefined
      ? kpi.cache_hit_rate
      : cacheDenom > 0
      ? cacheRead / cacheDenom
      : 0;

  const cacheSavings = kpi?.cache_savings_usd ?? 0;
  const onlineCount = devices.filter((d) => d.online).length;
  const totalDeviceCount = devices.length;
  const burnRate = kpi?.burn_rate_tokens_per_hour ?? 0;

  const regularTokens = inputTokens + outputTokens;
  const cacheTokens = cacheRead + cacheWrite;
  const cacheSharePct = totalTokens > 0 ? Math.min(100, Math.max(0, (cacheTokens / totalTokens) * 100)) : 0;
  const regularSharePct = totalTokens > 0 ? Math.max(0, 100 - cacheSharePct) : 0;
  const cacheHitPct = Math.min(100, Math.max(0, computedCacheRate * 100));
  const prior = previous?.available && kpi?.record_count ? previous.kpi : undefined;
  const priorCacheRate = prior && prior.input_tokens + prior.cache_read_tokens + prior.cache_write_tokens > 0
    ? prior.cache_hit_rate
    : undefined;
  const change = (value?: string, rate = false) => previous && (
    <div className="mt-1.5 break-words text-[11px] tabular-nums text-muted-foreground">
      {value ? t(rate ? 'kpi.rateChange' : 'kpi.change', { value }) : t('kpi.insufficient')}
    </div>
  );

  const tokenSubtitle = t('kpi.regularCache', {
    regular: formatTokens(regularTokens),
    cache: formatTokens(cacheTokens),
  });
  const recordsSubtitle = t('kpi.recordsCount', {
    count: (kpi?.record_count ?? 0).toLocaleString('en-US'),
  });
  const savingsSubtitle = t('kpi.estSavings', { amount: formatCost(cacheSavings) });
  const burnSubtitle = t('kpi.burnRateAvg', { rate: formatTokens(Math.round(burnRate)) });

  const devicesCardContent = (
    <>
      <div className="flex w-full items-center justify-between gap-2">
        <div className="min-w-0 truncate text-xs font-medium text-muted-foreground">
          {t('kpi.onlineDevicesBurn')}
        </div>
        {onOpenDevices && (
          <span className="inline-flex shrink-0 items-center gap-0.5 text-[11px] font-medium text-muted-foreground/75 transition-colors group-hover:text-foreground group-focus-visible:text-foreground">
            <span className="sr-only xl:not-sr-only">{t('kpi.viewDevices')}</span>
            <ArrowUpRight
              className="h-3.5 w-3.5 transition-transform duration-150 group-hover:translate-x-0.5 group-hover:-translate-y-0.5"
              aria-hidden="true"
            />
          </span>
        )}
      </div>
      <div className="mt-1.5 flex items-center gap-2 font-mono text-xl font-bold tracking-tight text-foreground tabular-nums sm:text-2xl lg:text-[26px] lg:leading-8">
        <span
          className={`h-2 w-2 shrink-0 rounded-full ${
            onlineCount > 0
              ? 'bg-emerald-500 shadow-[0_0_8px_rgba(16,185,129,0.55)]'
              : 'bg-zinc-400 dark:bg-zinc-600'
          }`}
          aria-hidden="true"
        />
        <span>
          {onlineCount} / {totalDeviceCount}
        </span>
      </div>
      <div
        title={burnSubtitle}
        className="mt-1 w-full font-mono text-[11px] leading-snug text-muted-foreground tabular-nums sm:truncate"
      >
        {burnSubtitle}
      </div>
      {change(formatChange(burnRate, prior?.burn_rate_tokens_per_hour, formatTokens), true)}
    </>
  );

  return (
    <div className="grid grid-cols-2 rounded-lg border border-border bg-card shadow-[0_1px_2px_rgba(0,0,0,0.04)] dark:shadow-[inset_0_1px_0_0_rgba(255,255,255,0.04)] lg:grid-cols-4">
      {/* Card 1: Total Tokens with 4-item breakdown tooltip (hover + keyboard/touch focus) */}
      <div
        tabIndex={0}
        aria-describedby={tokenBreakdownId}
        className="group relative rounded-tl-lg border-b border-r border-border p-4 outline-none transition-colors hover:bg-muted/25 focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring sm:px-5 sm:py-4 lg:rounded-bl-lg lg:border-b-0"
      >
        <div className="truncate text-xs font-medium text-muted-foreground">
          {t('kpi.totalTokens')}
        </div>
        <div className="mt-1.5 font-mono text-xl font-bold tracking-tight text-foreground tabular-nums sm:text-2xl lg:text-[26px] lg:leading-8">
          {formatTokens(totalTokens)}
        </div>
        <div
          title={tokenSubtitle}
          className="mt-1 flex flex-col gap-0.5 font-mono text-[11px] leading-snug text-muted-foreground tabular-nums sm:flex-row sm:items-center sm:gap-x-1.5 sm:truncate"
        >
          <span className="whitespace-nowrap">
            {t('kpi.regularSegment', { value: formatTokens(regularTokens) })}
          </span>
          <span aria-hidden="true" className="hidden opacity-60 sm:inline">·</span>
          <span className="whitespace-nowrap">
            {t('kpi.cacheSegment', { value: formatTokens(cacheTokens) })}
          </span>
        </div>
        {totalTokens > 0 && (
          <div
            aria-hidden="true"
            className="mt-2 flex h-1 w-full overflow-hidden rounded-full bg-track"
          >
            {regularSharePct > 0 && (
              <span
                className="h-full bg-slate-500/75 dark:bg-slate-400/80"
                style={{ width: `${Math.max(regularSharePct, 2)}%` }}
              />
            )}
            {cacheSharePct > 0 && (
              <span
                className="h-full bg-teal-600/85 dark:bg-teal-400/85"
                style={{ width: `${Math.max(cacheSharePct, 2)}%` }}
              />
            )}
          </div>
        )}
        {change(formatChange(totalTokens, prior?.total_tokens, formatTokens))}

        <div
          id={tokenBreakdownId}
          role="tooltip"
          className="pointer-events-none invisible absolute left-2 top-full z-20 mt-1.5 w-56 rounded-lg border border-border bg-card p-2.5 text-card-foreground opacity-0 shadow-lg transition-all duration-150 group-hover:visible group-hover:opacity-100 group-focus-within:visible group-focus-within:opacity-100"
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
              <span className="font-medium text-emerald-700 dark:text-emerald-400">
                {formatTokens(cacheRead)}
              </span>
            </div>
            <div className="flex items-center justify-between gap-3">
              <span className="text-muted-foreground">{t('chart.series.cacheWrite')}</span>
              <span className="font-medium text-cyan-700 dark:text-cyan-400">
                {formatTokens(cacheWrite)}
              </span>
            </div>
          </div>
        </div>
      </div>

      {/* Card 2: API Equivalent Cost */}
      <div className="rounded-tr-lg border-b border-border p-4 sm:px-5 sm:py-4 lg:rounded-tr-none lg:border-b-0 lg:border-r">
        <div className="truncate text-xs font-medium text-muted-foreground">
          {t(missingPrices && !unknownCost ? 'kpi.partialCost' : 'kpi.apiCost')}
        </div>
        <div className="mt-1.5 font-mono text-xl font-bold tracking-tight text-foreground tabular-nums sm:text-2xl lg:text-[26px] lg:leading-8">
          {unknownCost ? '—' : formatCost(totalCost)}
        </div>
        <div
          title={recordsSubtitle}
          className="mt-1 truncate font-mono text-[11px] text-muted-foreground tabular-nums"
        >
          {recordsSubtitle}
        </div>
        {coverage && (
          <PricingCoverageDetails coverage={coverage} onAddModelPrice={onAddModelPrice} />
        )}
        {change(canCompareCosts(coverage, previous) ? formatChange(totalCost, prior?.total_cost_usd, formatCost) : undefined)}
      </div>

      {/* Card 3: Cache Hit Rate */}
      <div className="rounded-bl-lg border-r border-border p-4 sm:px-5 sm:py-4 lg:rounded-bl-none">
        <div className="truncate text-xs font-medium text-muted-foreground">
          {t('kpi.cacheHitRate')}
        </div>
        <div className="mt-1.5 font-mono text-xl font-bold tracking-tight text-foreground tabular-nums sm:text-2xl lg:text-[26px] lg:leading-8">
          {formatPercent(computedCacheRate)}
        </div>
        <div
          title={savingsSubtitle}
          className={`mt-1 truncate font-mono text-[11px] tabular-nums ${
            cacheSavings > 0
              ? 'font-medium text-emerald-700 dark:text-emerald-400'
              : 'text-muted-foreground'
          }`}
        >
          {savingsSubtitle}
        </div>
        {cacheDenom > 0 && (
          <div
            aria-hidden="true"
            className="mt-2 h-1 w-full overflow-hidden rounded-full bg-track"
          >
            <div
              className="h-full rounded-full bg-emerald-500/80 transition-all dark:bg-emerald-400/85"
              style={{ width: `${Math.max(cacheHitPct, computedCacheRate > 0 ? 2 : 0)}%` }}
            />
          </div>
        )}
        {change(formatChange(
          computedCacheRate,
          cacheDenom > 0 ? priorCacheRate : undefined,
          (delta) => t('kpi.points', { value: (delta * 100).toFixed(1) }),
          false
        ))}
      </div>

      {/* Card 4: Online Devices / Burn Rate */}
      {onOpenDevices ? (
        <button
          type="button"
          onClick={onOpenDevices}
          title={t('kpi.viewDevices')}
          className="group flex w-full cursor-pointer flex-col justify-start rounded-br-lg p-4 text-left outline-none transition-colors hover:bg-muted/45 focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-border-strong sm:px-5 sm:py-4 lg:rounded-tr-lg"
        >
          {devicesCardContent}
        </button>
      ) : (
        <div className="rounded-br-lg p-4 sm:px-5 sm:py-4 lg:rounded-tr-lg">
          {devicesCardContent}
        </div>
      )}
    </div>
  );
}
