import * as React from 'react';
import { Eye, EyeOff } from 'lucide-react';
import { EChartBox, escapeHtml, type EChartsOption } from '@/components/charts/EChartBox';
import { getChartTheme, getTooltipBase } from '@/components/charts/chartTheme';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card';
import { useCurrency } from '@/contexts/CurrencyContext';
import { useI18n } from '@/contexts/I18nContext';
import { useTheme } from '@/contexts/ThemeContext';
import { getTokenPalette } from '@/lib/tokenPalette';
import { cn, formatPercent, formatTokens } from '@/lib/utils';
import type { KPISummary } from '@/types/api';

interface TokenSplitCardProps {
  kpi?: KPISummary;
  expanded?: boolean;
}

type SplitMetric = 'cost' | 'tokens';

const SPLIT_METRIC_STORAGE_KEY = 'tokenpulse_token_split_metric';
const SPLIT_HIDE_CACHE_READ_STORAGE_KEY = 'tokenpulse_token_split_hide_cache_read';

function getInitialSplitMetric(): SplitMetric {
  try {
    if (typeof window !== 'undefined') {
      const saved = localStorage.getItem(SPLIT_METRIC_STORAGE_KEY);
      if (saved === 'cost' || saved === 'tokens') {
        return saved;
      }
    }
  } catch {
    // ignore storage errors
  }
  return 'cost';
}

function getInitialHideCacheRead(): boolean {
  try {
    if (typeof window !== 'undefined') {
      return localStorage.getItem(SPLIT_HIDE_CACHE_READ_STORAGE_KEY) === '1';
    }
  } catch {
    // ignore storage errors
  }
  return false;
}

export function TokenSplitCard({ kpi, expanded = false }: TokenSplitCardProps) {
  const { theme } = useTheme();
  const { t } = useI18n();
  const { formatCost } = useCurrency();
  const isDark = theme === 'dark';

  const [selectedMetric, setSelectedMetric] = React.useState<SplitMetric>(getInitialSplitMetric);
  const [hideCacheRead, setHideCacheRead] = React.useState<boolean>(getInitialHideCacheRead);

  const handleMetricChange = React.useCallback((next: SplitMetric) => {
    setSelectedMetric(next);
    try {
      localStorage.setItem(SPLIT_METRIC_STORAGE_KEY, next);
    } catch {
      // ignore storage errors
    }
  }, []);

  const toggleHideCacheRead = React.useCallback(() => {
    setHideCacheRead((prev) => {
      const next = !prev;
      try {
        localStorage.setItem(SPLIT_HIDE_CACHE_READ_STORAGE_KEY, next ? '1' : '0');
      } catch {
        // ignore storage errors
      }
      return next;
    });
  }, []);

  const input = kpi?.input_tokens ?? 0;
  const output = kpi?.output_tokens ?? 0;
  const cacheRead = kpi?.cache_read_tokens ?? 0;
  const cacheWrite = kpi?.cache_write_tokens ?? 0;
  const totalTokens = kpi?.total_tokens ?? input + output + cacheRead + cacheWrite;

  const inputCost = kpi?.input_cost_usd ?? 0;
  const outputCost = kpi?.output_cost_usd ?? 0;
  const cacheReadCost = kpi?.cache_read_cost_usd ?? 0;
  const cacheWriteCost = kpi?.cache_write_cost_usd ?? 0;
  const totalBreakdownCost = inputCost + outputCost + cacheReadCost + cacheWriteCost;
  const hasCostBreakdown = totalBreakdownCost > 0;

  const effectiveMetric: SplitMetric =
    selectedMetric === 'cost' && !hasCostBreakdown ? 'tokens' : selectedMetric;

  const nonCacheReadTokens = input + output + cacheWrite;
  const cacheDenom = input + cacheRead + cacheWrite;
  const cacheRate =
    kpi?.cache_hit_rate !== undefined
      ? kpi.cache_hit_rate
      : cacheDenom > 0
        ? cacheRead / cacheDenom
        : 0;
  const cacheSavings = kpi?.cache_savings_usd ?? 0;
  const totalCostUSD = kpi?.total_cost_usd ?? 0;
  const costDiffersFromTotal =
    hasCostBreakdown &&
    totalCostUSD > 0 &&
    Math.abs(totalBreakdownCost - totalCostUSD) / totalCostUSD > 0.01;

  const palette = React.useMemo(() => getTokenPalette(isDark), [isDark]);

  const rows = React.useMemo(() => {
    if (effectiveMetric === 'cost') {
      return [
        { key: 'output', name: t('chart.series.output'), value: outputCost, tokens: output, color: palette.output, hidden: false },
        { key: 'input', name: t('chart.series.input'), value: inputCost, tokens: input, color: palette.input, hidden: false },
        { key: 'cacheWrite', name: t('chart.series.cacheWrite'), value: cacheWriteCost, tokens: cacheWrite, color: palette.cacheWrite, hidden: false },
        { key: 'cacheRead', name: t('chart.series.cacheRead'), value: cacheReadCost, tokens: cacheRead, color: palette.cacheRead, hidden: false },
      ];
    }
    return [
      { key: 'cacheRead', name: t('chart.series.cacheRead'), value: cacheRead, tokens: cacheRead, color: palette.cacheRead, hidden: hideCacheRead },
      { key: 'input', name: t('chart.series.input'), value: input, tokens: input, color: palette.input, hidden: false },
      { key: 'output', name: t('chart.series.output'), value: output, tokens: output, color: palette.output, hidden: false },
      { key: 'cacheWrite', name: t('chart.series.cacheWrite'), value: cacheWrite, tokens: cacheWrite, color: palette.cacheWrite, hidden: false },
    ];
  }, [
    effectiveMetric,
    hideCacheRead,
    outputCost,
    inputCost,
    cacheWriteCost,
    cacheReadCost,
    input,
    output,
    cacheRead,
    cacheWrite,
    palette,
    t,
  ]);

  const activeItems = React.useMemo(() => rows.filter((item) => !item.hidden), [rows]);

  const activeTotal =
    effectiveMetric === 'cost'
      ? totalBreakdownCost
      : hideCacheRead
        ? nonCacheReadTokens
        : totalTokens;

  const formatPrimary = React.useCallback(
    (val: number) => (effectiveMetric === 'cost' ? formatCost(val) : formatTokens(val)),
    [effectiveMetric, formatCost]
  );

  const centerPrimary = formatPrimary(activeTotal);
  const centerSubLabel =
    effectiveMetric === 'cost'
      ? t('overview.tokenSplit.costCenter')
      : hideCacheRead
        ? t('overview.tokenSplit.exclCacheReadCenter')
        : 'Token';

  const option = React.useMemo<EChartsOption>(() => {
    const tooltipBase = getTooltipBase(getChartTheme(isDark));
    const seriesData =
      activeTotal > 0
        ? activeItems.map((item) => ({
            name: item.name,
            value: item.value,
            itemStyle: { color: item.color },
          }))
        : [
            {
              name: t('chart.trendEmpty'),
              value: 1,
              itemStyle: { color: isDark ? 'rgba(255,255,255,0.08)' : 'rgba(15,23,42,0.08)' },
            },
          ];
    return {
      tooltip: {
        ...tooltipBase,
        trigger: 'item',
        formatter: (params: unknown) => {
          const p = params as { name?: string; value?: number; color?: string; dataIndex?: number };
          if (activeTotal <= 0) return escapeHtml(t('chart.trendEmpty'));
          const val = Number(p.value ?? 0);
          const pct = activeTotal > 0 ? ((val / activeTotal) * 100).toFixed(1) : '0.0';
          const item = typeof p.dataIndex === 'number' ? activeItems[p.dataIndex] : undefined;
          const secondaryLine =
            effectiveMetric === 'cost' && item
              ? `<div style="margin-top:2px;font-family:var(--font-mono);font-size:11px;opacity:0.75;">${escapeHtml(formatTokens(item.tokens))} Token</div>`
              : '';
          return `<div style="font-size:12px;">
            <span style="display:inline-block;width:8px;height:8px;border-radius:2px;background:${escapeHtml(String(p.color ?? ''))};margin-right:6px;"></span>
            <strong>${escapeHtml(String(p.name ?? ''))}</strong>
            <div style="margin-top:4px;font-family:var(--font-mono);">${escapeHtml(formatPrimary(val))} (${pct}%)</div>
            ${secondaryLine}
          </div>`;
        },
      },
      series: [
        {
          type: 'pie',
          radius: ['66%', '88%'],
          center: ['50%', '50%'],
          avoidLabelOverlap: false,
          padAngle: activeTotal > 0 ? 2 : 0,
          itemStyle: { borderRadius: 4 },
          label: { show: false },
          emphasis: { scale: activeTotal > 0, scaleSize: 3 },
          data: seriesData,
        },
      ],
    };
  }, [isDark, activeItems, t, activeTotal, effectiveMetric, formatPrimary]);

  return (
    <Card className={expanded ? '@container flex h-full flex-col' : '@container'}>
      <CardHeader className="flex flex-row items-center justify-between gap-2 space-y-0 pb-2">
        <CardTitle className="truncate">{t('overview.tokenComposition')}</CardTitle>
        {hasCostBreakdown ? (
          <div className="inline-flex shrink-0 rounded-md border border-border bg-muted p-0.5 text-[11px]">
            {(['tokens', 'cost'] as const).map((m) => (
              <button
                key={m}
                type="button"
                aria-pressed={effectiveMetric === m}
                onClick={() => handleMetricChange(m)}
                className={cn(
                  'cursor-pointer rounded-sm px-2 py-0.5 font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong',
                  effectiveMetric === m
                    ? 'bg-card font-semibold text-foreground shadow-xs ring-1 ring-border/70 dark:ring-white/10'
                    : 'text-muted-foreground hover:text-foreground'
                )}
              >
                {t(m === 'cost' ? 'common.cost' : 'common.tokens')}
              </button>
            ))}
          </div>
        ) : (
          <span className="whitespace-nowrap font-mono text-[11px] text-muted-foreground tabular-nums">
            {t('kpi.cacheHitRate')} {formatPercent(cacheRate)}
          </span>
        )}
      </CardHeader>
      <CardContent className={expanded ? 'flex flex-1 flex-col justify-between gap-4' : 'space-y-3'}>
        <div
          className={
            expanded
              ? 'flex flex-1 flex-col items-center justify-center gap-5'
              : 'flex flex-col items-center gap-3.5 @[340px]:flex-row'
          }
        >
          <div
            className={
              expanded
                ? 'relative h-[148px] w-[148px] shrink-0'
                : 'relative h-[116px] w-[116px] shrink-0'
            }
          >
            <EChartBox
              option={option}
              height={expanded ? 148 : 116}
              ariaLabel={t('overview.tokenComposition')}
            />
            <div className="pointer-events-none absolute inset-0 flex flex-col items-center justify-center px-3 text-center">
              <span
                title={centerPrimary}
                className={
                  expanded
                    ? 'max-w-full truncate font-mono text-base font-semibold tracking-tight text-foreground tabular-nums'
                    : 'max-w-full truncate font-mono text-xs font-semibold tracking-tight text-foreground tabular-nums'
                }
              >
                {centerPrimary}
              </span>
              <span
                className="max-w-full truncate text-[10.5px] text-muted-foreground"
                title={
                  costDiffersFromTotal && effectiveMetric === 'cost'
                    ? t('overview.tokenSplit.estimatedByRates')
                    : undefined
                }
              >
                {centerSubLabel}
              </span>
            </div>
          </div>

          <div className={expanded ? 'w-full space-y-2.5 text-xs' : 'w-full min-w-0 flex-1 space-y-2 text-xs'}>
            {rows.map((item) => {
              const pct = !item.hidden && activeTotal > 0 ? (item.value / activeTotal) * 100 : 0;
              const isToggleableCacheRead = effectiveMetric === 'tokens' && item.key === 'cacheRead';
              const barWidth = item.hidden ? 0 : Math.max(pct, item.value > 0 ? 1.5 : 0);
              const content = (
                <>
                  <div className="flex items-center gap-1.5">
                    <span
                      className="h-2 w-2 shrink-0 rounded-[2px]"
                      style={{ backgroundColor: item.color }}
                      aria-hidden="true"
                    />
                    <span
                      className={cn(
                        'min-w-0 flex-1 truncate text-muted-foreground',
                        item.hidden && 'line-through'
                      )}
                    >
                      {item.name}
                    </span>
                    <span className="shrink-0 text-right font-mono text-[11px] text-muted-foreground">
                      {item.hidden ? '—' : `${pct.toFixed(1)}%`}
                    </span>
                    <span
                      className={cn(
                        'min-w-[56px] shrink-0 text-right font-mono font-medium text-foreground',
                        item.hidden && 'text-muted-foreground line-through'
                      )}
                    >
                      {formatPrimary(item.value)}
                    </span>
                  </div>
                  {expanded && (
                    <div className="h-1 w-full overflow-hidden rounded-full bg-surface-3">
                      <div
                        className="h-full rounded-full transition-all duration-300"
                        style={{
                          width: `${barWidth}%`,
                          backgroundColor: item.color,
                        }}
                      />
                    </div>
                  )}
                </>
              );

              if (isToggleableCacheRead) {
                return (
                  <button
                    key={item.key}
                    type="button"
                    aria-pressed={!item.hidden}
                    onClick={toggleHideCacheRead}
                    className={cn(
                      'block w-full cursor-pointer space-y-1 rounded-sm text-left tabular-nums transition-opacity focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong',
                      item.hidden ? 'opacity-45 hover:opacity-75' : 'hover:opacity-85'
                    )}
                    title={
                      item.hidden
                        ? t('overview.tokenSplit.showCacheRead')
                        : t('overview.tokenSplit.hideCacheRead')
                    }
                  >
                    {content}
                  </button>
                );
              }

              return (
                <div
                  key={item.key}
                  className="space-y-1 tabular-nums"
                  title={
                    effectiveMetric === 'cost'
                      ? `${item.name}: ${formatCost(item.value)} (${pct.toFixed(1)}%) · ${formatTokens(item.tokens)} Token`
                      : `${item.name}: ${formatTokens(item.value)} (${pct.toFixed(1)}%)`
                  }
                >
                  {content}
                </div>
              );
            })}
          </div>
        </div>

        <div className="flex min-h-[34px] flex-wrap items-center justify-between gap-x-2 gap-y-1.5 border-t border-border/70 pt-2 font-mono text-[11px] text-muted-foreground tabular-nums">
          <span>
            {t('kpi.cacheHitRate')} {formatPercent(cacheRate)}
          </span>
          {effectiveMetric === 'cost' ? (
            cacheSavings > 0 ? (
              <span className="text-emerald-700 dark:text-emerald-400">
                {t('kpi.estSavings', { amount: formatCost(cacheSavings) })}
              </span>
            ) : costDiffersFromTotal ? (
              <span>{t('overview.tokenSplit.estimatedByRates')}</span>
            ) : null
          ) : (
            <button
              type="button"
              aria-pressed={hideCacheRead}
              onClick={toggleHideCacheRead}
              className={cn(
                'inline-flex shrink-0 cursor-pointer items-center gap-1 rounded-md border px-2 py-0.5 font-sans text-[11px] font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong',
                hideCacheRead
                  ? 'border-emerald-500/40 bg-emerald-500/10 text-emerald-700 dark:text-emerald-400'
                  : 'border-border bg-transparent text-muted-foreground hover:bg-muted hover:text-foreground'
              )}
            >
              {hideCacheRead ? <Eye className="h-3 w-3" /> : <EyeOff className="h-3 w-3" />}
              <span>
                {hideCacheRead
                  ? t('overview.tokenSplit.showCacheRead')
                  : t('overview.tokenSplit.hideCacheRead')}
              </span>
            </button>
          )}
        </div>
      </CardContent>
    </Card>
  );
}
