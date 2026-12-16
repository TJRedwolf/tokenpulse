import type { BudgetMetric } from '../types/api.js';
import { formatCurrency, type ResolvedCurrency } from './currency.js';
import { formatTokens } from './utils.js';

export type BudgetLevel = 'ok' | 'warn' | 'over';

export function budgetLevel(ratio: number): BudgetLevel {
  if (!Number.isFinite(ratio) || ratio < 0.8) {
    return 'ok';
  }
  if (ratio < 1) {
    return 'warn';
  }
  return 'over';
}

export function formatBudgetValue(
  metric: BudgetMetric,
  value: number,
  currency: Pick<ResolvedCurrency, 'symbol' | 'rate' | 'zeroDecimal'>
): string {
  if (metric === 'cost') {
    return formatCurrency(value, currency);
  }
  return formatTokens(Math.round(Number.isFinite(value) ? value : 0));
}

export function normalizeThresholds(input: readonly number[] | string): number[] {
  const nums =
    typeof input === 'string'
      ? input
          .split(/[,，\s]+/)
          .map((part) => part.trim())
          .filter(Boolean)
          .map((part) => Number(part))
      : [...input];

  const seen = new Set<number>();
  const valid: number[] = [];
  for (const n of nums) {
    if (!Number.isInteger(n) || n < 1 || n > 200) continue;
    if (seen.has(n)) continue;
    seen.add(n);
    valid.push(n);
  }
  valid.sort((a, b) => a - b);
  return valid.slice(0, 5);
}
