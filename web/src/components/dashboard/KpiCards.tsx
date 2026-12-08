import { useI18n } from '@/contexts/I18nContext';
import { formatPercent, formatTokens, formatUSD } from '@/lib/utils';
import type { DeviceSummary, KPISummary } from '@/types/api';

interface KpiCardsProps {
  kpi?: KPISummary;
  devices?: DeviceSummary[];
  loading?: boolean;
}

export function KpiCards({ kpi, devices = [], loading = false }: KpiCardsProps) {
  const { t } = useI18n();

  if (loading) {
    return (
      <div className="grid grid-cols-2 gap-px overflow-hidden rounded-lg border border-border bg-border md:grid-cols-4">
        {Array.from({ length: 4 }).map((_, i) => (
          <div key={i} className="bg-card p-3.5 sm:p-4">
            <div className="h-3.5 w-20 animate-pulse rounded bg-muted" />
            <div className="mt-2.5 h-7 w-24 animate-pulse rounded bg-muted" />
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

  const cards = [
    {
      title: t('kpi.totalTokens'),
      value: formatTokens(totalTokens),
      sub: t('kpi.inOut', { in: formatTokens(inputTokens), out: formatTokens(outputTokens) }),
    },
    {
      title: t('kpi.apiCost'),
      value: formatUSD(totalCost),
      sub: t('kpi.recordsCount', { count: (kpi?.record_count ?? 0).toLocaleString() }),
    },
    {
      title: t('kpi.cacheHitRate'),
      value: formatPercent(computedCacheRate),
      sub: t('kpi.estSavings', { amount: formatUSD(cacheSavings) }),
    },
    {
      title: t('kpi.onlineDevicesBurn'),
      value: `${onlineCount} / ${totalDeviceCount}`,
      sub: t('kpi.burnRate', { rate: formatTokens(Math.round(burnRate)) }),
    },
  ];

  return (
    <div className="grid grid-cols-2 gap-px overflow-hidden rounded-lg border border-border bg-border md:grid-cols-4">
      {cards.map((c) => (
        <div key={c.title} className="bg-card p-3.5 sm:p-4">
          <div className="truncate text-xs font-medium text-muted-foreground">{c.title}</div>
          <div className="mt-1.5 font-mono text-xl font-bold tracking-tight tabular-nums sm:text-2xl">
            {c.value}
          </div>
          <div className="mt-1 truncate font-mono text-[11px] text-muted-foreground tabular-nums">
            {c.sub}
          </div>
        </div>
      ))}
    </div>
  );
}
