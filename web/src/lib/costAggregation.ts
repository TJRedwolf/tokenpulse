export interface CostInput {
  cost_usd: number;
  cost_unavailable?: boolean;
  partial_cost?: boolean;
  partialCost?: boolean;
  cache_savings_usd?: number;
}

export interface CostFlags {
  cost_unavailable: boolean;
  partial_cost: boolean;
}

export interface CostTotals extends CostFlags {
  cost_usd: number;
  cache_savings_usd: number;
}

function finiteOrZero(value: number): number {
  return Number.isFinite(value) ? value : 0;
}

export function knownCost(item: CostInput): number {
  // 缺价标记只描述完整性，不能抹掉已知金额。
  return finiteOrZero(item.cost_usd);
}

export function hasMissingCost(item: CostInput): boolean {
  return Boolean(item.cost_unavailable || item.partial_cost || item.partialCost);
}

export function finalizeCostFlags(knownCost: number, hasMissing: boolean): CostFlags {
  const amount = finiteOrZero(knownCost);
  return {
    cost_unavailable: hasMissing && amount === 0,
    partial_cost: hasMissing && amount > 0,
  };
}

export function mergeCostTotals(items: readonly CostInput[]): CostTotals {
  let cost = 0;
  let savings = 0;
  let hasMissing = false;
  for (const item of items) {
    cost += knownCost(item);
    savings += finiteOrZero(item.cache_savings_usd ?? 0);
    hasMissing ||= hasMissingCost(item);
  }
  return {
    cost_usd: finiteOrZero(cost),
    cache_savings_usd: finiteOrZero(savings),
    ...finalizeCostFlags(cost, hasMissing),
  };
}
