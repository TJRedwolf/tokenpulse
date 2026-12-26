import type { BreakdownItem, DimensionSeries, SeriesPoint } from '../types/api.js';

export const TOOL_PALETTE_DARK = [
  '#60a5fa',
  '#a78bfa',
  '#f472b6',
  '#fbbf24',
  '#34d399',
  '#22d3ee',
  '#fb923c',
];

export const TOOL_PALETTE_LIGHT = [
  '#2563eb',
  '#7c3aed',
  '#db2777',
  '#d97706',
  '#059669',
  '#0891b2',
  '#ea580c',
];

export type ModelFamilyName =
  | 'Claude'
  | 'OpenAI'
  | 'Gemini'
  | 'DeepSeek'
  | 'Qwen'
  | 'GLM'
  | 'Kimi'
  | 'MiniMax'
  | 'Grok'
  | 'Doubao'
  | 'Mistral'
  | 'Llama'
  | 'Other';

const FAMILY_COLORS: Record<ModelFamilyName, { dark: string; light: string }> = {
  Claude: { dark: '#f59e0b', light: '#d97706' },
  OpenAI: { dark: '#10b981', light: '#059669' },
  Gemini: { dark: '#38bdf8', light: '#0284c7' },
  DeepSeek: { dark: '#818cf8', light: '#4f46e5' },
  Qwen: { dark: '#a78bfa', light: '#7c3aed' },
  GLM: { dark: '#2dd4bf', light: '#0d9488' },
  Kimi: { dark: '#fb7185', light: '#e11d48' },
  MiniMax: { dark: '#f472b6', light: '#db2777' },
  Grok: { dark: '#facc15', light: '#ca8a04' },
  Doubao: { dark: '#fb923c', light: '#ea580c' },
  Mistral: { dark: '#60a5fa', light: '#2563eb' },
  Llama: { dark: '#c084fc', light: '#9333ea' },
  Other: { dark: '#71717a', light: '#6b7280' },
};

export function getFamilyColor(family: string, isDark: boolean): string {
  const entry = Object.prototype.hasOwnProperty.call(FAMILY_COLORS, family)
    ? FAMILY_COLORS[family as ModelFamilyName]
    : FAMILY_COLORS.Other;
  return isDark ? entry.dark : entry.light;
}

export function getModelFamily(model: string, isDark: boolean): { family: ModelFamilyName; color: string } {
  const lower = model.toLowerCase();
  let family: ModelFamilyName = 'Other';
  if (
    lower.includes('claude') ||
    lower.includes('anthropic') ||
    /(^|[/:_.-])(sonnet|opus|haiku)($|[-_.:/0-9])/.test(lower)
  ) {
    family = 'Claude';
  } else if (
    lower.includes('gpt') ||
    lower.includes('openai') ||
    lower.includes('chatgpt') ||
    lower.includes('codex') ||
    /(^|[/:_.-])o[134]($|[-_.:/])/.test(lower)
  ) {
    family = 'OpenAI';
  } else if (lower.includes('gemini') || lower.includes('gemma')) {
    family = 'Gemini';
  } else if (lower.includes('deepseek')) {
    family = 'DeepSeek';
  } else if (
    lower.includes('qwen') ||
    lower.includes('qwq') ||
    lower.includes('tongyi') ||
    /(^|[/:_.-])qvq($|[-_.:/0-9])/.test(lower)
  ) {
    family = 'Qwen';
  } else if (
    lower.includes('glm') ||
    lower.includes('zhipu') ||
    lower.includes('chatglm') ||
    lower.includes('codegeex') ||
    /(^|[/:_.-])z-?ai\//.test(lower)
  ) {
    family = 'GLM';
  } else if (lower.includes('kimi') || lower.includes('moonshot')) {
    family = 'Kimi';
  } else if (lower.includes('minimax') || lower.includes('abab')) {
    family = 'MiniMax';
  } else if (lower.includes('grok') || lower.includes('xai') || lower.includes('x-ai')) {
    family = 'Grok';
  } else if (
    lower.includes('doubao') ||
    lower.includes('bytedance') ||
    lower.includes('skylark') ||
    lower.includes('volcengine') ||
    /(^|[/:_.-])seed[-_.:0-9]/.test(lower)
  ) {
    family = 'Doubao';
  } else if (
    lower.includes('mistral') ||
    lower.includes('mixtral') ||
    lower.includes('codestral') ||
    lower.includes('pixtral') ||
    lower.includes('devstral') ||
    lower.includes('ministral') ||
    lower.includes('magistral')
  ) {
    family = 'Mistral';
  } else if (/(^|[^o])llama/.test(lower)) {
    family = 'Llama';
  }
  return { family, color: getFamilyColor(family, isDark) };
}

export interface FamilyBreakdownItem {
  family: ModelFamilyName;
  color: string;
  models: string[];
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
  total_tokens: number;
  cost_usd: number;
  cost_unavailable: boolean;
  partialCost: boolean;
  cache_savings_usd: number;
  record_count: number;
}

export function aggregateModelsByFamily(
  byModel: BreakdownItem[],
  isDark: boolean
): FamilyBreakdownItem[] {
  const groups = new Map<
    ModelFamilyName,
    {
      item: FamilyBreakdownItem;
      modelSet: Set<string>;
      hasUnavailable: boolean;
    }
  >();

  for (const model of byModel) {
    const { family, color } = getModelFamily(model.key, isDark);
    let entry = groups.get(family);
    if (!entry) {
      entry = {
        item: {
          family,
          color,
          models: [],
          input_tokens: 0,
          output_tokens: 0,
          cache_read_tokens: 0,
          cache_write_tokens: 0,
          total_tokens: 0,
          cost_usd: 0,
          cost_unavailable: false,
          partialCost: false,
          cache_savings_usd: 0,
          record_count: 0,
        },
        modelSet: new Set<string>(),
        hasUnavailable: false,
      };
      groups.set(family, entry);
    }
    if (!entry.modelSet.has(model.key)) {
      entry.modelSet.add(model.key);
      entry.item.models.push(model.key);
    }
    entry.item.input_tokens += model.input_tokens;
    entry.item.output_tokens += model.output_tokens;
    entry.item.cache_read_tokens += model.cache_read_tokens;
    entry.item.cache_write_tokens += model.cache_write_tokens;
    entry.item.total_tokens += model.total_tokens;
    entry.item.cache_savings_usd += model.cache_savings_usd ?? 0;
    entry.item.record_count += model.record_count;
    if (model.cost_unavailable) {
      entry.hasUnavailable = true;
    } else {
      entry.item.cost_usd += model.cost_usd;
    }
  }

  const rows: FamilyBreakdownItem[] = [];
  for (const { item, hasUnavailable } of groups.values()) {
    item.partialCost = hasUnavailable;
    item.cost_unavailable = hasUnavailable && item.cost_usd === 0;
    rows.push(item);
  }

  return rows.sort(
    (left, right) => right.total_tokens - left.total_tokens || left.family.localeCompare(right.family)
  );
}

const OTHER_SERIES_KEY = '__other__';

export function aggregateModelSeriesByFamily(
  series: DimensionSeries[],
  isDark: boolean
): DimensionSeries[] {
  const familyBuckets = new Map<
    string,
    {
      key: string;
      label: string;
      totalTokens: number;
      points: Map<string, { total_tokens: number; cost_usd: number; hasUnavailable: boolean }>;
    }
  >();

  for (const item of series) {
    const isOther = item.key === OTHER_SERIES_KEY;
    const key = isOther ? OTHER_SERIES_KEY : getModelFamily(item.key, isDark).family;
    const label = isOther ? item.label || OTHER_SERIES_KEY : key;
    let bucket = familyBuckets.get(key);
    if (!bucket) {
      bucket = { key, label, totalTokens: 0, points: new Map() };
      familyBuckets.set(key, bucket);
    }
    for (const pt of item.points) {
      let agg = bucket.points.get(pt.timestamp);
      if (!agg) {
        agg = { total_tokens: 0, cost_usd: 0, hasUnavailable: false };
        bucket.points.set(pt.timestamp, agg);
      }
      agg.total_tokens += pt.total_tokens;
      bucket.totalTokens += pt.total_tokens;
      if (pt.cost_unavailable) {
        agg.hasUnavailable = true;
      } else {
        agg.cost_usd += pt.cost_usd;
      }
    }
  }

  const result: Array<{ series: DimensionSeries; totalTokens: number }> = [];
  for (const bucket of familyBuckets.values()) {
    const points: SeriesPoint[] = Array.from(bucket.points.entries())
      .sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0))
      .map(([timestamp, agg]) => ({
        timestamp,
        total_tokens: agg.total_tokens,
        cost_usd: agg.cost_usd,
        cost_unavailable: agg.hasUnavailable && agg.cost_usd === 0,
      }));
    result.push({
      series: { key: bucket.key, label: bucket.label, points },
      totalTokens: bucket.totalTokens,
    });
  }

  result.sort((a, b) => {
    if (a.series.key === OTHER_SERIES_KEY) return 1;
    if (b.series.key === OTHER_SERIES_KEY) return -1;
    return b.totalTokens - a.totalTokens || a.series.key.localeCompare(b.series.key);
  });

  return result.map((entry) => entry.series);
}
