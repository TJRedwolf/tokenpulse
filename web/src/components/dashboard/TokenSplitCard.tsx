import * as React from 'react';
import { EChartBox, escapeHtml, type EChartsOption } from '@/components/charts/EChartBox';
import { getChartTheme, getTooltipBase } from '@/components/charts/chartTheme';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card';
import { useI18n } from '@/contexts/I18nContext';
import { useTheme } from '@/contexts/ThemeContext';
import { formatPercent, formatTokens } from '@/lib/utils';
import type { KPISummary } from '@/types/api';

interface TokenSplitCardProps {
  kpi?: KPISummary;
  expanded?: boolean;
}

export function TokenSplitCard({ kpi, expanded = false }: TokenSplitCardProps) {
  const { theme } = useTheme();
  const { t } = useI18n();
  const isDark = theme === 'dark';

  const input = kpi?.input_tokens ?? 0;
  const output = kpi?.output_tokens ?? 0;
  const cacheRead = kpi?.cache_read_tokens ?? 0;
  const cacheWrite = kpi?.cache_write_tokens ?? 0;
  const total = kpi?.total_tokens ?? input + output + cacheRead + cacheWrite;

  const cacheDenom = input + cacheRead + cacheWrite;
  const cacheRate =
    kpi?.cache_hit_rate !== undefined
      ? kpi.cache_hit_rate
      : cacheDenom > 0
        ? cacheRead / cacheDenom
        : 0;

  const items = React.useMemo(
    () => [
      { key: 'cacheRead', name: t('chart.series.cacheRead'), value: cacheRead, color: isDark ? '#10b981' : '#059669' },
      { key: 'cacheWrite', name: t('chart.series.cacheWrite'), value: cacheWrite, color: isDark ? '#a78bfa' : '#7c3aed' },
      { key: 'input', name: t('chart.series.input'), value: input, color: isDark ? '#7c8aa0' : '#64748b' },
      { key: 'output', name: t('chart.series.output'), value: output, color: isDark ? '#38bdf8' : '#0284c7' },
    ],
    [cacheRead, cacheWrite, input, output, isDark, t]
  );

  const option = React.useMemo<EChartsOption>(() => {
    const tooltipBase = getTooltipBase(getChartTheme(isDark));
    const seriesData =
      total > 0
        ? items.map((item) => ({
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
          const p = params as { name?: string; value?: number; color?: string };
          if (total <= 0) return escapeHtml(t('chart.trendEmpty'));
          const val = Number(p.value ?? 0);
          const pct = total > 0 ? ((val / total) * 100).toFixed(1) : '0.0';
          return `<div style="font-size:12px;">
            <span style="display:inline-block;width:8px;height:8px;border-radius:2px;background:${escapeHtml(String(p.color ?? ''))};margin-right:6px;"></span>
            <strong>${escapeHtml(String(p.name ?? ''))}</strong>
            <div style="margin-top:4px;font-family:var(--font-mono);">${escapeHtml(formatTokens(val))} (${pct}%)</div>
          </div>`;
        },
      },
      series: [
        {
          type: 'pie',
          radius: ['66%', '88%'],
          center: ['50%', '50%'],
          avoidLabelOverlap: false,
          padAngle: total > 0 ? 2 : 0,
          itemStyle: { borderRadius: 4 },
          label: { show: false },
          emphasis: { scale: total > 0, scaleSize: 3 },
          data: seriesData,
        },
      ],
    };
  }, [isDark, items, t, total]);

  const regularTokens = input + output;
  const cacheTokens = cacheRead + cacheWrite;

  return (
    <Card className={expanded ? '@container flex h-full flex-col' : '@container'}>
      <CardHeader className="flex flex-row items-center justify-between space-y-0 pb-2">
        <CardTitle>{t('overview.tokenComposition')}</CardTitle>
        <span className="whitespace-nowrap font-mono text-[11px] text-muted-foreground tabular-nums">
          {t('kpi.cacheHitRate')} {formatPercent(cacheRate)}
        </span>
      </CardHeader>
      <CardContent className={expanded ? 'flex flex-1 flex-col justify-between gap-4' : undefined}>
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
            <div className="pointer-events-none absolute inset-0 flex flex-col items-center justify-center text-center">
              <span
                className={
                  expanded
                    ? 'font-mono text-lg font-semibold tracking-tight text-foreground tabular-nums'
                    : 'font-mono text-sm font-semibold tracking-tight text-foreground tabular-nums'
                }
              >
                {formatTokens(total)}
              </span>
              <span className="text-[10.5px] text-muted-foreground">Token</span>
            </div>
          </div>

          <div className={expanded ? 'w-full space-y-2.5 text-xs' : 'w-full min-w-0 flex-1 space-y-2 text-xs'}>
            {items.map((item) => {
              const pct = total > 0 ? (item.value / total) * 100 : 0;
              return (
                <div key={item.key} className="space-y-1 tabular-nums">
                  <div className="flex items-center gap-1.5">
                    <span
                      className="h-2 w-2 shrink-0 rounded-[2px]"
                      style={{ backgroundColor: item.color }}
                      aria-hidden="true"
                    />
                    <span className="min-w-0 flex-1 whitespace-nowrap text-muted-foreground">
                      {item.name}
                    </span>
                    <span className="shrink-0 text-right font-mono text-[11px] text-muted-foreground">
                      {pct.toFixed(1)}%
                    </span>
                    <span className="min-w-[48px] shrink-0 text-right font-mono font-medium text-foreground">
                      {formatTokens(item.value)}
                    </span>
                  </div>
                  {expanded && (
                    <div className="h-1 w-full overflow-hidden rounded-full bg-surface-3">
                      <div
                        className="h-full rounded-full transition-all"
                        style={{
                          width: `${Math.max(pct, item.value > 0 ? 1.5 : 0)}%`,
                          backgroundColor: item.color,
                        }}
                      />
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        </div>

        {expanded && (
          <div className="flex items-center justify-between gap-2 border-t border-border/70 pt-2.5 font-mono text-[11px] text-muted-foreground tabular-nums">
            <span>{t('kpi.regularSegment', { value: formatTokens(regularTokens) })}</span>
            <span>{t('kpi.cacheSegment', { value: formatTokens(cacheTokens) })}</span>
          </div>
        )}
      </CardContent>
    </Card>
  );
}
