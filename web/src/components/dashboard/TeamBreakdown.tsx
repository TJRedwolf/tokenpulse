import * as React from 'react';
import { Users } from 'lucide-react';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card';
import { useCurrency } from '@/contexts/CurrencyContext';
import { useI18n } from '@/contexts/I18nContext';
import { useTheme } from '@/contexts/ThemeContext';
import { splitDimensionValues } from '@/lib/analyticsQuery';
import { TOOL_PALETTE_DARK, TOOL_PALETTE_LIGHT } from '@/lib/modelFamily';
import { cn, formatPercent, formatTokens } from '@/lib/utils';
import type { OwnerSummary } from '@/types/api';

interface TeamBreakdownProps {
  owners: OwnerSummary[];
  selectedOwner?: string;
  onSelectOwner?: (ownerId: string, additive?: boolean) => void;
}

type Metric = 'tokens' | 'cost';

function knownCost(owner: OwnerSummary): number {
  return owner.cost_unavailable ? 0 : owner.cost_usd;
}

export function TeamBreakdown({ owners, selectedOwner, onSelectOwner }: TeamBreakdownProps) {
  const { theme } = useTheme();
  const { t } = useI18n();
  const { formatCost } = useCurrency();
  const isDark = theme === 'dark';
  const [metric, setMetric] = React.useState<Metric>('tokens');

  const sorted = React.useMemo(
    () =>
      [...owners].sort((a, b) =>
        metric === 'tokens'
          ? b.total_tokens - a.total_tokens || a.owner_name.localeCompare(b.owner_name)
          : knownCost(b) - knownCost(a) || b.total_tokens - a.total_tokens
      ),
    [owners, metric]
  );

  const totalValue = React.useMemo(
    () => sorted.reduce((sum, o) => sum + (metric === 'tokens' ? o.total_tokens : knownCost(o)), 0),
    [sorted, metric]
  );

  if (owners.length <= 1 && !selectedOwner) {
    return null;
  }

  const selectedOwners = React.useMemo(
    () => new Set(splitDimensionValues(selectedOwner)),
    [selectedOwner]
  );

  const palette = isDark ? TOOL_PALETTE_DARK : TOOL_PALETTE_LIGHT;

  return (
    <Card>
      <CardHeader className="flex flex-row items-center justify-between gap-3 space-y-0 pb-3">
        <div className="flex items-center gap-2">
          <Users className="h-4 w-4 text-muted-foreground" />
          <CardTitle>{t('team.title')}</CardTitle>
          <span className="rounded border border-border bg-muted/60 px-1.5 py-0.5 font-mono text-[10px] text-muted-foreground tabular-nums">
            {t('team.memberCount', { count: owners.length })}
          </span>
        </div>

        <div className="inline-flex shrink-0 rounded-md border border-border bg-muted p-0.5 text-xs">
          {(['tokens', 'cost'] as const).map((key) => (
            <button
              key={key}
              type="button"
              aria-pressed={metric === key}
              onClick={() => setMetric(key)}
              className={cn(
                'cursor-pointer rounded-sm px-2 py-0.5 font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong',
                metric === key
                  ? 'bg-card font-semibold text-foreground shadow-xs ring-1 ring-border/70 dark:ring-white/10'
                  : 'text-muted-foreground hover:text-foreground'
              )}
            >
              {t(key === 'tokens' ? 'common.tokens' : 'common.cost')}
            </button>
          ))}
        </div>
      </CardHeader>

      <CardContent>
        <div className="space-y-2">
          {sorted.map((owner, idx) => {
            const val = metric === 'tokens' ? owner.total_tokens : knownCost(owner);
            const pct = totalValue > 0 ? (val / totalValue) * 100 : 0;
            const isSelected = selectedOwners.has(owner.owner_id);
            const barColor = palette[idx % palette.length];
            const costText = owner.cost_unavailable ? '—' : formatCost(owner.cost_usd);
            const primaryText = metric === 'tokens' ? formatTokens(owner.total_tokens) : costText;
            const secondaryText = metric === 'tokens' ? costText : formatTokens(owner.total_tokens);
            const cacheDenom = owner.input_tokens + owner.cache_read_tokens + owner.cache_write_tokens;
            const cacheRate = cacheDenom > 0 && owner.cache_read_tokens > 0 ? owner.cache_read_tokens / cacheDenom : null;

            return (
              <button
                key={owner.owner_id}
                type="button"
                aria-pressed={isSelected}
                onClick={(e) => onSelectOwner?.(owner.owner_id, e.ctrlKey || e.metaKey || e.shiftKey)}
                className={cn(
                  'group flex w-full items-stretch gap-2.5 rounded-md px-2 py-1.5 text-left transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong',
                  onSelectOwner ? 'cursor-pointer hover:bg-muted/60' : 'cursor-default',
                  isSelected && 'bg-emerald-500/10 ring-1 ring-emerald-500/40 hover:bg-emerald-500/15'
                )}
              >
                <span
                  className="w-0.5 shrink-0 self-stretch rounded-full"
                  style={{ backgroundColor: barColor }}
                  aria-hidden="true"
                />
                <div className="min-w-0 flex-1">
                  <div className="mb-1 flex items-center justify-between gap-2">
                    <div className="flex min-w-0 flex-1 flex-wrap items-center gap-x-1.5 gap-y-0.5">
                      <span
                        title={owner.owner_name}
                        className="truncate text-xs font-medium text-foreground"
                      >
                        {owner.owner_name}
                      </span>
                      {owner.team_group && (
                        <span className="max-w-full truncate rounded border border-border bg-muted/60 px-1.5 py-0.25 text-[10px] text-muted-foreground">
                          {owner.team_group}
                        </span>
                      )}
                      {owner.device_count > 0 && (
                        <span className="whitespace-nowrap font-mono text-[10px] text-muted-foreground tabular-nums">
                          {t('team.devicesOnline', {
                            online: owner.online_devices,
                            total: owner.device_count,
                          })}
                        </span>
                      )}
                      {cacheRate !== null && (
                        <span className="hidden whitespace-nowrap rounded bg-emerald-500/10 px-1.5 py-0.25 font-mono text-[10px] text-emerald-700 dark:text-emerald-400 sm:inline">
                          {t('team.cacheRate', { pct: formatPercent(cacheRate) })}
                        </span>
                      )}
                    </div>

                    <span className="flex shrink-0 items-center gap-2 whitespace-nowrap font-mono text-xs tabular-nums">
                      <span className="hidden text-[11px] text-muted-foreground sm:inline">
                        {secondaryText}
                      </span>
                      <span className="font-medium text-foreground">{primaryText}</span>
                      <span className="w-11 text-right text-muted-foreground sm:w-12">
                        {metric === 'cost' && owner.cost_unavailable ? '—' : `${pct.toFixed(1)}%`}
                      </span>
                    </span>
                  </div>

                  <div className="h-1.5 w-full overflow-hidden rounded-full bg-track">
                    <div
                      className="h-full rounded-full transition-all duration-300"
                      style={{
                        width: `${Math.min(100, Math.max(pct, val > 0 ? 1.5 : 0))}%`,
                        backgroundColor: barColor,
                        opacity: isDark ? 0.85 : 0.9,
                      }}
                    />
                  </div>
                </div>
              </button>
            );
          })}
        </div>
      </CardContent>
    </Card>
  );
}
