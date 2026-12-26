import { escapeHtml, type EChartsOption } from '@/components/charts/EChartBox';
import { getChartTheme, getTooltipBase } from '@/components/charts/chartTheme';
import type { TranslationKey } from '@/contexts/I18nContext';
import { formatTokens } from '@/lib/utils';
import type { BreakdownItem } from '@/types/api';

export type BreakdownMetric = 'tokens' | 'cost';
export type ModelViewMode = 'model' | 'family';

export interface DisplayToolItem extends BreakdownItem {
  partialCost?: boolean;
}

export type FormatItemCostFn = (item: {
  cost_usd: number;
  cost_unavailable?: boolean;
  partialCost?: boolean;
}) => string;

export const OTHER_KEY = '__other__';
export const DEFAULT_VISIBLE_MODELS = 6;
export const DEFAULT_MODEL_LIST_MAX_HEIGHT = 372;

export function knownCost(item: BreakdownItem): number {
  return item.cost_unavailable ? 0 : item.cost_usd;
}

export function groupToolBreakdown(
  byTool: BreakdownItem[],
  toolMetric: BreakdownMetric,
  totalToolValue: number,
  t: (key: TranslationKey, vars?: Record<string, string | number>) => string
): { displayTools: DisplayToolItem[]; tailTools: BreakdownItem[] } {
  const sorted = [...byTool].sort((left, right) =>
    toolMetric === 'tokens'
      ? right.total_tokens - left.total_tokens
      : knownCost(right) - knownCost(left)
  );
  if (sorted.length <= 1 || totalToolValue <= 0) {
    return { displayTools: sorted, tailTools: [] };
  }
  const main: BreakdownItem[] = [];
  const tail: BreakdownItem[] = [];
  for (const item of sorted) {
    const val = toolMetric === 'tokens' ? item.total_tokens : knownCost(item);
    const pct = (val / totalToolValue) * 100;
    if (pct >= 1 && main.length < 6) {
      main.push(item);
    } else {
      tail.push(item);
    }
  }
  if (main.length === 0) {
    return { displayTools: sorted.slice(0, 6), tailTools: sorted.slice(6) };
  }
  if (tail.length === 0) {
    return { displayTools: main, tailTools: [] };
  }
  if (tail.length === 1) {
    return { displayTools: [...main, tail[0]], tailTools: [] };
  }
  const otherCost = tail.reduce((sum, item) => sum + knownCost(item), 0);
  const partialCost = tail.some((item) => item.cost_unavailable);
  const otherAgg: DisplayToolItem = {
    key: OTHER_KEY,
    label: t('chart.otherToolsCount', { count: tail.length }),
    input_tokens: tail.reduce((s, i) => s + i.input_tokens, 0),
    output_tokens: tail.reduce((s, i) => s + i.output_tokens, 0),
    cache_read_tokens: tail.reduce((s, i) => s + i.cache_read_tokens, 0),
    cache_write_tokens: tail.reduce((s, i) => s + i.cache_write_tokens, 0),
    total_tokens: tail.reduce((s, i) => s + i.total_tokens, 0),
    cost_usd: otherCost,
    cost_unavailable: partialCost && otherCost === 0,
    partialCost,
    record_count: tail.reduce((s, i) => s + i.record_count, 0),
  };
  return { displayTools: [...main, otherAgg], tailTools: tail };
}

export interface BuildToolPieOptionParams {
  displayTools: DisplayToolItem[];
  tailTools: BreakdownItem[];
  toolColors: string[];
  isDark: boolean;
  toolMetric: BreakdownMetric;
  t: (key: TranslationKey, vars?: Record<string, string | number>) => string;
  formatItemCost: FormatItemCostFn;
}

export function buildToolPieOption({
  displayTools,
  tailTools,
  toolColors,
  isDark,
  toolMetric,
  t,
  formatItemCost,
}: BuildToolPieOptionParams): EChartsOption {
  const chartTheme = getChartTheme(isDark);
  const { surfaceBg: borderColor, tooltipBorder } = chartTheme;

  return {
    tooltip: {
      ...getTooltipBase(chartTheme),
      trigger: 'item',
      formatter: (p: unknown) => {
        const item = p as { name: string; value: number; percent: number; dataIndex: number };
        const row = displayTools[item.dataIndex];
        const pct = Number.isFinite(item.percent) ? item.percent : 0;
        const tokensText = row ? formatTokens(row.total_tokens) : formatTokens(item.value);
        const costText = row ? formatItemCost(row) : '—';
        const lines = [
          `<b>${escapeHtml(item.name)}</b>`,
          `${escapeHtml(t('common.tokens'))}: ${escapeHtml(tokensText)}${toolMetric === 'tokens' ? ` (${pct}%)` : ''}`,
          `${escapeHtml(t('common.cost'))}: ${escapeHtml(costText)}${toolMetric === 'cost' && row && !row.cost_unavailable ? ` (${pct}%)` : ''}`,
        ];
        if (row?.key === OTHER_KEY && tailTools.length > 0) {
          const preview = tailTools
            .slice(0, 5)
            .map((tl) => {
              const tv = toolMetric === 'tokens' ? formatTokens(tl.total_tokens) : formatItemCost(tl);
              return `${escapeHtml(tl.label || tl.key)}: ${escapeHtml(tv)}`;
            })
            .join('<br/>');
          lines.push(
            `<div style="margin-top:4px;padding-top:4px;border-top:1px solid ${tooltipBorder};font-size:11px;opacity:0.85">${preview}${tailTools.length > 5 ? '<br/>…' : ''}</div>`
          );
        }
        return lines.join('<br/>');
      },
    },
    legend: { show: false },
    color: toolColors,
    series: [
      {
        name: 'Tool',
        type: 'pie',
        stillShowZeroSum: false,
        radius: ['68%', '84%'],
        center: ['50%', '50%'],
        avoidLabelOverlap: true,
        itemStyle: { borderRadius: 2, borderColor, borderWidth: 2 },
        label: { show: false },
        data: displayTools.map((item) => ({
          name: item.label || item.key,
          value: toolMetric === 'tokens' ? item.total_tokens : knownCost(item),
        })),
      },
    ],
  };
}
