import { Activity, Cpu, DollarSign, Zap } from 'lucide-react';
import { Card, CardContent } from '@/components/ui/card';
import { useI18n } from '@/contexts/I18nContext';
import { formatPercent, formatTokens, formatUSD } from '@/lib/utils';
import type { DeviceSummary, KPISummary } from '@/types/api';

interface KpiCardsProps {
  kpi?: KPISummary;
  devices?: DeviceSummary[];
}

export function KpiCards({ kpi, devices = [] }: KpiCardsProps) {
  const { t } = useI18n();
  const totalTokens = kpi?.total_tokens ?? 0;
  const inputTokens = kpi?.input_tokens ?? 0;
  const outputTokens = kpi?.output_tokens ?? 0;
  const cacheRead = kpi?.cache_read_tokens ?? 0;
  const totalCost = kpi?.total_cost_usd ?? 0;

  const computedCacheRate =
    kpi?.cache_hit_rate !== undefined
      ? kpi.cache_hit_rate
      : inputTokens + cacheRead > 0
      ? (cacheRead / (inputTokens + cacheRead)) * 100
      : 0;

  const cacheSavings = kpi?.cache_savings_usd ?? 0;
  const onlineCount = devices.filter((d) => d.online).length || (kpi?.active_devices ?? 0);
  const totalDeviceCount = devices.length || (kpi?.active_devices ?? 0);
  const burnRate = kpi?.burn_rate_tokens_per_hour ?? 0;

  const cards = [
    {
      title: t('kpi.totalTokens'),
      value: formatTokens(totalTokens),
      sub: t('kpi.inOut', { in: formatTokens(inputTokens), out: formatTokens(outputTokens) }),
      icon: Cpu,
      accent: 'text-blue-500',
    },
    {
      title: t('kpi.apiCost'),
      value: formatUSD(totalCost),
      sub: t('kpi.recordsCount', { count: (kpi?.record_count ?? 0).toLocaleString() }),
      icon: DollarSign,
      accent: 'text-emerald-500',
    },
    {
      title: t('kpi.cacheHitRate'),
      value: formatPercent(computedCacheRate),
      sub: t('kpi.estSavings', { amount: formatUSD(cacheSavings) }),
      icon: Zap,
      accent: 'text-amber-500',
    },
    {
      title: t('kpi.onlineDevicesBurn'),
      value: `${onlineCount} / ${totalDeviceCount}`,
      sub: t('kpi.burnRate', { rate: formatTokens(Math.round(burnRate)) }),
      icon: Activity,
      accent: 'text-violet-500',
    },
  ];

  return (
    <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 xl:grid-cols-4">
      {cards.map((c) => {
        const Icon = c.icon;
        return (
          <Card key={c.title}>
            <CardContent className="p-4">
              <div className="flex items-center justify-between">
                <span className="text-xs font-medium text-muted-foreground">{c.title}</span>
                <Icon className={`h-4 w-4 ${c.accent}`} />
              </div>
              <div className="mt-2 text-2xl font-bold tracking-tight tabular-nums">
                {c.value}
              </div>
              <div className="mt-1 text-xs text-muted-foreground tabular-nums">{c.sub}</div>
            </CardContent>
          </Card>
        );
      })}
    </div>
  );
}
