import * as React from 'react';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { EChartBox, escapeHtml, type EChartsOption } from '@/components/charts/EChartBox';
import { useI18n } from '@/contexts/I18nContext';
import { useTheme } from '@/contexts/ThemeContext';
import { formatTokens, formatUSD } from '@/lib/utils';
import type { HeatmapDay } from '@/types/api';

interface ActivityHeatmapProps {
  data: HeatmapDay[];
}

export function ActivityHeatmap({ data }: ActivityHeatmapProps) {
  const { theme } = useTheme();
  const { locale, t } = useI18n();
  const isDark = theme === 'dark';

  const option = React.useMemo<EChartsOption>(() => {
    const end = new Date();
    end.setHours(0, 0, 0, 0);
    const start = new Date(end);
    start.setDate(end.getDate() - 364);

    const fmtDate = (d: Date) => {
      const y = d.getFullYear();
      const m = String(d.getMonth() + 1).padStart(2, '0');
      const day = String(d.getDate()).padStart(2, '0');
      return `${y}-${m}-${day}`;
    };
    const range: [string, string] = [fmtDate(start), fmtDate(end)];

    const dayMap = new Map<string, HeatmapDay>();
    let maxTokens = 0;
    for (const d of data) {
      dayMap.set(d.date.slice(0, 10), d);
      if (d.total_tokens > maxTokens) maxTokens = d.total_tokens;
    }

    const seriesData: Array<[string, number]> = [];
    const cursor = new Date(start);
    while (cursor <= end) {
      const key = fmtDate(cursor);
      const entry = dayMap.get(key);
      seriesData.push([key, entry?.total_tokens ?? 0]);
      cursor.setDate(cursor.getDate() + 1);
    }

    const effectiveMax = Math.max(maxTokens, 4);
    const t1 = Math.max(1, Math.round(effectiveMax * 0.25));
    const t2 = Math.max(t1 + 1, Math.round(effectiveMax * 0.5));
    const t3 = Math.max(t2 + 1, Math.round(effectiveMax * 0.75));

    const emptyCell = isDark ? '#161b24' : '#f1f5f9';
    const borderColor = isDark ? '#090b0f' : '#ffffff';
    const textColor = isDark ? '#94a3b8' : '#64748b';
    const gridLine = isDark ? '#1e2430' : '#e2e8f0';

    return {
      tooltip: {
        backgroundColor: isDark ? '#11141b' : '#ffffff',
        borderColor: gridLine,
        textStyle: { color: isDark ? '#f1f5f9' : '#0f172a', fontSize: 12 },
        formatter: (p: unknown) => {
          const [date, val] = (p as { value: [string, number] }).value;
          const entry = dayMap.get(date);
          return [
            `<b>${escapeHtml(date)}</b>`,
            `${t('common.tokens')}: ${formatTokens(val)}`,
            entry ? `${t('common.cost')}: ${formatUSD(entry.cost_usd)}` : '',
          ]
            .filter(Boolean)
            .join('<br/>');
        },
      },
      visualMap: {
        show: true,
        min: 0,
        max: effectiveMax,
        type: 'piecewise',
        orient: 'horizontal',
        right: 16,
        bottom: 0,
        textStyle: { color: textColor, fontSize: 10 },
        pieces: [
          { value: 0, color: emptyCell, label: '0' },
          { gt: 0, lte: t1, color: '#064e3b' },
          { gt: t1, lte: t2, color: '#047857' },
          { gt: t2, lte: t3, color: '#10b981' },
          { gt: t3, color: '#34d399' },
        ],
      },
      calendar: {
        top: 24,
        left: 34,
        right: 16,
        bottom: 36,
        cellSize: ['auto', 13],
        range,
        itemStyle: {
          borderWidth: 2,
          borderColor,
          color: emptyCell,
        },
        yearLabel: { show: false },
        monthLabel: { color: textColor, fontSize: 10, nameMap: locale === 'zh' ? 'ZH' : 'EN' },
        dayLabel: {
          color: textColor,
          fontSize: 10,
          firstDay: 1,
          nameMap: locale === 'zh' ? 'ZH' : 'EN',
        },
        splitLine: { show: false },
      },
      series: [
        {
          type: 'heatmap',
          coordinateSystem: 'calendar',
          data: seriesData,
        },
      ],
    };
  }, [data, isDark, locale, t]);

  return (
    <Card>
      <CardHeader>
        <CardTitle>{t('chart.heatmapTitle')}</CardTitle>
        <CardDescription>{t('chart.heatmapDesc')}</CardDescription>
      </CardHeader>
      <CardContent>
        <EChartBox option={option} height={175} />
      </CardContent>
    </Card>
  );
}
