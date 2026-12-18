import type { MatrixMetric, MatrixThresholdMode } from '../../../lib/toolModelMatrix.js';

export interface HeatVisualStyle {
  backgroundColor?: string;
  borderColor?: string;
}

export const CACHE_RATE_TIER_LABELS = [
  '< 50%',
  '50% – 75%',
  '75% – 90%',
  '90% – 94%',
  '≥ 94%',
] as const;

export function getCacheRateTierIndex(rate: number): 0 | 1 | 2 | 3 | 4 {
  if (rate < 0.5) return 0;
  if (rate < 0.75) return 1;
  if (rate < 0.9) return 2;
  if (rate < 0.94) return 3;
  return 4;
}

export function getCacheRateTierStyle(rate: number, isDark: boolean): HeatVisualStyle {
  const tier = getCacheRateTierIndex(rate);
  if (isDark) {
    switch (tier) {
      case 0: // <50%: Rose Red
        return {
          backgroundColor: 'rgba(244, 63, 94, 0.22)',
          borderColor: 'rgba(251, 113, 133, 0.45)',
        };
      case 1: // 50-75%: Orange
        return {
          backgroundColor: 'rgba(249, 115, 22, 0.22)',
          borderColor: 'rgba(251, 146, 60, 0.48)',
        };
      case 2: // 75-90%: Bright Yellow / Gold
        return {
          backgroundColor: 'rgba(234, 179, 8, 0.16)',
          borderColor: 'rgba(250, 204, 21, 0.42)',
        };
      case 3: // 90-94%: Soft Light Green (calm, low saturation)
        return {
          backgroundColor: 'rgba(16, 185, 129, 0.11)',
          borderColor: 'rgba(52, 211, 153, 0.30)',
        };
      case 4: // >=94%: Vivid Saturated Emerald Green (Best!)
        return {
          backgroundColor: 'rgba(16, 185, 129, 0.48)',
          borderColor: 'rgba(52, 211, 153, 0.85)',
        };
    }
  }
  switch (tier) {
    case 0: // <50%: Rose Red
      return {
        backgroundColor: 'rgba(225, 29, 72, 0.12)',
        borderColor: 'rgba(225, 29, 72, 0.32)',
      };
    case 1: // 50-75%: Orange
      return {
        backgroundColor: 'rgba(234, 88, 12, 0.14)',
        borderColor: 'rgba(234, 88, 12, 0.36)',
      };
    case 2: // 75-90%: Bright Yellow / Gold
      return {
        backgroundColor: 'rgba(234, 179, 8, 0.16)',
        borderColor: 'rgba(202, 138, 4, 0.40)',
      };
    case 3: // 90-94%: Soft Light Green
      return {
        backgroundColor: 'rgba(16, 185, 129, 0.10)',
        borderColor: 'rgba(16, 185, 129, 0.28)',
      };
    case 4: // >=94%: Vivid Saturated Emerald Green (Best!)
      return {
        backgroundColor: 'rgba(5, 150, 105, 0.36)',
        borderColor: 'rgba(5, 150, 105, 0.72)',
      };
  }
}

export function getCacheRateTextClass(rate: number | null): string {
  if (rate === null) return 'text-foreground';
  switch (getCacheRateTierIndex(rate)) {
    case 0:
      return 'text-rose-700 dark:text-rose-300';
    case 1:
      return 'text-orange-700 dark:text-orange-300';
    case 2:
      return 'text-yellow-800 dark:text-yellow-300';
    case 3:
      return 'text-emerald-700 dark:text-emerald-300';
    case 4:
      return 'text-emerald-950 dark:text-white';
  }
}

export function getCacheRateBarClass(rate: number | null): string {
  if (rate === null) return 'bg-muted-foreground/30';
  switch (getCacheRateTierIndex(rate)) {
    case 0:
      return 'bg-rose-500/85 dark:bg-rose-400/90';
    case 1:
      return 'bg-orange-500/85 dark:bg-orange-400/90';
    case 2:
      return 'bg-yellow-500/85 dark:bg-yellow-400/85';
    case 3:
      return 'bg-emerald-500/55 dark:bg-emerald-400/55';
    case 4:
      return 'bg-emerald-600 dark:bg-emerald-400';
  }
}

export function getIntensityTierIndex(intensity: number): 0 | 1 | 2 | 3 | 4 {
  if (intensity < 0.12) return 0;
  if (intensity < 0.21) return 1;
  if (intensity < 0.45) return 2;
  if (intensity < 0.78) return 3;
  return 4;
}

export function getCostTierStyle(intensity: number, isDark: boolean): HeatVisualStyle {
  const tier = getIntensityTierIndex(intensity);
  if (isDark) {
    switch (tier) {
      case 0:
        return {
          backgroundColor: 'rgba(245, 158, 11, 0.06)',
          borderColor: 'rgba(251, 191, 36, 0.16)',
        };
      case 1:
        return {
          backgroundColor: 'rgba(245, 158, 11, 0.11)',
          borderColor: 'rgba(251, 191, 36, 0.28)',
        };
      case 2:
        return {
          backgroundColor: 'rgba(245, 158, 11, 0.20)',
          borderColor: 'rgba(251, 191, 36, 0.44)',
        };
      case 3:
        return {
          backgroundColor: 'rgba(245, 158, 11, 0.34)',
          borderColor: 'rgba(251, 191, 36, 0.66)',
        };
      case 4:
        return {
          backgroundColor: 'rgba(217, 119, 6, 0.56)',
          borderColor: 'rgba(251, 191, 36, 0.90)',
        };
    }
  }
  switch (tier) {
    case 0:
      return {
        backgroundColor: 'rgba(217, 119, 6, 0.05)',
        borderColor: 'rgba(217, 119, 6, 0.16)',
      };
    case 1:
      return {
        backgroundColor: 'rgba(217, 119, 6, 0.10)',
        borderColor: 'rgba(217, 119, 6, 0.26)',
      };
    case 2:
      return {
        backgroundColor: 'rgba(217, 119, 6, 0.17)',
        borderColor: 'rgba(217, 119, 6, 0.38)',
      };
    case 3:
      return {
        backgroundColor: 'rgba(217, 119, 6, 0.27)',
        borderColor: 'rgba(217, 119, 6, 0.54)',
      };
    case 4:
      return {
        backgroundColor: 'rgba(217, 119, 6, 0.40)',
        borderColor: 'rgba(180, 83, 9, 0.74)',
      };
  }
}

export function getTokensTierStyle(intensity: number, isDark: boolean): HeatVisualStyle {
  const tier = getIntensityTierIndex(intensity);
  if (isDark) {
    switch (tier) {
      case 0:
        return {
          backgroundColor: 'rgba(56, 189, 248, 0.06)',
          borderColor: 'rgba(56, 189, 248, 0.16)',
        };
      case 1:
        return {
          backgroundColor: 'rgba(56, 189, 248, 0.11)',
          borderColor: 'rgba(56, 189, 248, 0.28)',
        };
      case 2:
        return {
          backgroundColor: 'rgba(56, 189, 248, 0.20)',
          borderColor: 'rgba(56, 189, 248, 0.44)',
        };
      case 3:
        return {
          backgroundColor: 'rgba(14, 165, 233, 0.34)',
          borderColor: 'rgba(56, 189, 248, 0.66)',
        };
      case 4:
        return {
          backgroundColor: 'rgba(2, 132, 199, 0.56)',
          borderColor: 'rgba(56, 189, 248, 0.90)',
        };
    }
  }
  switch (tier) {
    case 0:
      return {
        backgroundColor: 'rgba(2, 132, 199, 0.05)',
        borderColor: 'rgba(2, 132, 199, 0.16)',
      };
    case 1:
      return {
        backgroundColor: 'rgba(2, 132, 199, 0.10)',
        borderColor: 'rgba(2, 132, 199, 0.26)',
      };
    case 2:
      return {
        backgroundColor: 'rgba(2, 132, 199, 0.17)',
        borderColor: 'rgba(2, 132, 199, 0.38)',
      };
    case 3:
      return {
        backgroundColor: 'rgba(2, 132, 199, 0.27)',
        borderColor: 'rgba(2, 132, 199, 0.54)',
      };
    case 4:
      return {
        backgroundColor: 'rgba(2, 132, 199, 0.38)',
        borderColor: 'rgba(3, 105, 161, 0.74)',
      };
  }
}

export function getMetricValueTextClass(
  metric: MatrixMetric,
  intensity: number,
  unavailable: boolean,
  cacheHitRate?: number | null
): string {
  if (unavailable) return 'text-muted-foreground';
  if (metric === 'cache_rate') return getCacheRateTextClass(cacheHitRate ?? null);
  const tier = getIntensityTierIndex(intensity);
  if (metric === 'cost') {
    switch (tier) {
      case 0:
        return 'text-foreground/85';
      case 1:
        return 'text-amber-800 dark:text-amber-200/90';
      case 2:
        return 'text-amber-900 dark:text-amber-300';
      case 3:
        return 'text-amber-950 dark:text-amber-100';
      case 4:
        return 'text-amber-950 dark:text-white';
    }
  }
  switch (tier) {
    case 0:
      return 'text-foreground/85';
    case 1:
      return 'text-sky-800 dark:text-sky-200/90';
    case 2:
      return 'text-sky-900 dark:text-sky-300';
    case 3:
      return 'text-sky-950 dark:text-sky-100';
    case 4:
      return 'text-sky-950 dark:text-white';
  }
}

export function getMetricTierBarClass(
  metric: MatrixMetric,
  intensity: number,
  cacheHitRate?: number | null
): string {
  if (metric === 'cache_rate') return getCacheRateBarClass(cacheHitRate ?? null);
  const tier = getIntensityTierIndex(intensity);
  if (metric === 'cost') {
    switch (tier) {
      case 0:
        return 'bg-amber-500/35 dark:bg-amber-400/35';
      case 1:
        return 'bg-amber-500/50 dark:bg-amber-400/50';
      case 2:
        return 'bg-amber-500/70 dark:bg-amber-400/70';
      case 3:
        return 'bg-amber-500/90 dark:bg-amber-400/90';
      case 4:
        return 'bg-amber-600 dark:bg-amber-300';
    }
  }
  switch (tier) {
    case 0:
      return 'bg-sky-500/35 dark:bg-sky-400/35';
    case 1:
      return 'bg-sky-500/50 dark:bg-sky-400/50';
    case 2:
      return 'bg-sky-500/70 dark:bg-sky-400/70';
    case 3:
      return 'bg-sky-500/90 dark:bg-sky-400/90';
    case 4:
      return 'bg-sky-600 dark:bg-sky-300';
  }
}

export function getHeatStyle(
  metric: MatrixMetric,
  intensity: number,
  isDark: boolean,
  unavailable: boolean,
  cacheHitRate?: number | null
): HeatVisualStyle {
  if (unavailable) return {};
  if (metric === 'cache_rate') {
    if (cacheHitRate === null || cacheHitRate === undefined) return {};
    return getCacheRateTierStyle(cacheHitRate, isDark);
  }
  if (intensity <= 0) return {};
  if (metric === 'cost') return getCostTierStyle(intensity, isDark);
  return getTokensTierStyle(intensity, isDark);
}

export function getMetricAccentClass(metric: MatrixMetric): string {
  if (metric === 'cost') return 'text-amber-700 dark:text-amber-400';
  if (metric === 'tokens') return 'text-sky-700 dark:text-sky-400';
  return 'text-emerald-700 dark:text-emerald-400';
}

export function formatSharePercent(share: number): string {
  return `${(share * 100).toFixed(1)}%`;
}

export function formatThresholdOption(
  mode: MatrixThresholdMode,
  value: number,
  allLabel: string,
  recordsLabel: (count: number) => string
): string {
  if (value <= 0) return allLabel;
  if (mode === 'records') return recordsLabel(value);
  if (value >= 1_000_000) return `≥${value / 1_000_000}M`;
  if (value >= 1_000) return `≥${value / 1_000}K`;
  return `≥${value}`;
}
