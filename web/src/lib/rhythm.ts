import type { ActivitySlot, AnalyticsPeriod } from '../types/api.js';

export type RhythmMetric = 'tokens' | 'cost';

export interface RhythmBucket {
  key: number;
  totalTokens: number;
  costUSD: number;
  partialCost: boolean;
  costUnavailable: boolean;
  recordCount: number;
  value: number;
  share: number;
}

export interface RhythmGroupSummary {
  totalTokens: number;
  costUSD: number;
  partialCost: boolean;
  costUnavailable: boolean;
  value: number;
  share: number;
}

export interface RhythmSummary {
  metric: RhythmMetric;
  hasData: boolean;
  hasKnownCost: boolean;
  hasPartialCost: boolean;
  totalTokens: number;
  totalCostUSD: number;
  totalRecords: number;
  metricTotal: number;
  slotMap: Map<string, ActivitySlot>;
  byHour: RhythmBucket[];
  byWeekday: RhythmBucket[];
  timeBands: RhythmBucket[];
  weekdayGroup: RhythmGroupSummary;
  weekendGroup: RhythmGroupSummary;
  peakSlot: ActivitySlot | null;
  peakHour: RhythmBucket | null;
  peakWeekday: RhythmBucket | null;
  maxSlotValue: number;
  thresholds: readonly [number, number, number];
}

// 167 hours (7 days minus 1 hour) avoids falsely flagging a 7-day calendar week that crosses a 23h DST spring-forward day.
const FULL_WEEK_MIN_MS = 167 * 60 * 60 * 1000;

export function slotKey(weekday: number, hour: number): string {
  return `${weekday}:${hour}`;
}

export function isoWeekdayToJsDay(weekday: number): number {
  return ((weekday % 7) + 7 + 1) % 7;
}

export function formatHourRange(hour: number): string {
  const start = String(hour).padStart(2, '0');
  const end = String(hour + 1).padStart(2, '0');
  return `${start}:00–${end}:00`;
}

export function isShortRhythmPeriod(period?: Pick<AnalyticsPeriod, 'from' | 'to'>): boolean {
  if (!period?.from || !period?.to) return false;
  const fromMs = Date.parse(period.from);
  const toMs = Date.parse(period.to);
  if (!Number.isFinite(fromMs) || !Number.isFinite(toMs) || toMs <= fromMs) return false;
  return toMs - fromMs < FULL_WEEK_MIN_MS;
}

function knownSlotCost(slot: ActivitySlot): number {
  return slot.cost_unavailable ? 0 : Math.max(0, slot.cost_usd);
}

function slotMetricValue(slot: ActivitySlot, metric: RhythmMetric): number {
  return metric === 'tokens' ? Math.max(0, slot.total_tokens) : knownSlotCost(slot);
}

export function computeRhythmThresholds(
  values: number[],
  metric: RhythmMetric
): readonly [number, number, number] {
  const positive = values.filter((v) => v > 0 && Number.isFinite(v)).sort((a, b) => a - b);
  if (positive.length === 0) {
    return metric === 'cost' ? [0.25, 0.5, 0.75] : [1, 2, 3];
  }

  const maxVal = positive[positive.length - 1];

  if (metric === 'tokens') {
    const effectiveMax = Math.max(maxVal, 4);
    const computeLog = (): readonly [number, number, number] => {
      const minPos = Math.max(1, positive[0]);
      const logMin = Math.log1p(minPos);
      const logMax = Math.log1p(effectiveMax);
      const span = Math.max(logMax - logMin, 1);
      const a = Math.max(1, Math.round(Math.expm1(logMin + span * 0.25)));
      const b = Math.max(a + 1, Math.round(Math.expm1(logMin + span * 0.55)));
      const c = Math.max(b + 1, Math.round(Math.expm1(logMin + span * 0.85)));
      return [a, b, c];
    };

    if (positive.length >= 4) {
      const quantile = (q: number) => {
        const idx = Math.min(positive.length - 1, Math.floor((positive.length - 1) * q));
        return Math.round(positive[idx]);
      };
      const t1 = Math.max(1, quantile(0.25));
      const t2 = Math.max(t1 + 1, quantile(0.5));
      const t3 = Math.max(t2 + 1, quantile(0.85));
      if (t3 < effectiveMax) {
        return [t1, t2, t3];
      }
    }
    return computeLog();
  }

  // Cost metric (floating-point USD): preserve precision for micro-costs.
  if (positive.length >= 4) {
    const quantile = (q: number) => {
      const idx = Math.min(positive.length - 1, Math.floor((positive.length - 1) * q));
      return positive[idx];
    };
    const t1 = quantile(0.25);
    const t2 = quantile(0.5);
    const t3 = quantile(0.85);
    if (t1 > 0 && t2 > t1 && t3 > t2 && t3 < maxVal) {
      return [t1, t2, t3];
    }
  }

  const minPos = positive[0];
  if (maxVal <= minPos) {
    return [maxVal * 0.25, maxVal * 0.5, maxVal * 0.75];
  }
  const logMin = Math.log1p(minPos * 100);
  const logMax = Math.log1p(maxVal * 100);
  const span = logMax - logMin;
  if (span <= 0) {
    return [maxVal * 0.25, maxVal * 0.5, maxVal * 0.75];
  }
  const a = Math.expm1(logMin + span * 0.25) / 100;
  const b = Math.expm1(logMin + span * 0.55) / 100;
  const c = Math.expm1(logMin + span * 0.85) / 100;
  if (a > 0 && b > a && c > b) {
    return [a, b, c];
  }
  return [maxVal * 0.25, maxVal * 0.5, maxVal * 0.75];
}

function emptyBucket(key: number): RhythmBucket {
  return {
    key,
    totalTokens: 0,
    costUSD: 0,
    partialCost: false,
    costUnavailable: false,
    recordCount: 0,
    value: 0,
    share: 0,
  };
}

function addSlotToBucket(bucket: RhythmBucket, slot: ActivitySlot) {
  bucket.totalTokens += Math.max(0, slot.total_tokens);
  bucket.recordCount += Math.max(0, slot.record_count);
  if (slot.cost_unavailable) {
    bucket.partialCost = true;
  } else {
    bucket.costUSD += Math.max(0, slot.cost_usd);
  }
}

function finalizeBucket(bucket: RhythmBucket, metric: RhythmMetric, metricTotal: number) {
  bucket.costUnavailable = bucket.partialCost && bucket.costUSD === 0;
  bucket.value = metric === 'tokens' ? bucket.totalTokens : bucket.costUSD;
  bucket.share = metricTotal > 0 ? bucket.value / metricTotal : 0;
}

export function summarizeRhythm(slots: ActivitySlot[], metric: RhythmMetric): RhythmSummary {
  const slotMap = new Map<string, ActivitySlot>();
  const byHour = Array.from({ length: 24 }, (_, hour) => emptyBucket(hour));
  const byWeekday = Array.from({ length: 7 }, (_, day) => emptyBucket(day));
  const timeBands = Array.from({ length: 4 }, (_, band) => emptyBucket(band));

  const weekdayAcc = emptyBucket(0);
  const weekendAcc = emptyBucket(1);

  let totalTokens = 0;
  let totalCostUSD = 0;
  let totalRecords = 0;
  let hasPartialCost = false;
  let hasKnownCost = false;
  let maxSlotValue = 0;
  let peakSlot: ActivitySlot | null = null;
  const positiveSlotValues: number[] = [];

  for (const raw of slots) {
    if (
      !Number.isInteger(raw.weekday) ||
      raw.weekday < 0 ||
      raw.weekday > 6 ||
      !Number.isInteger(raw.hour) ||
      raw.hour < 0 ||
      raw.hour > 23
    ) {
      continue;
    }

    const key = slotKey(raw.weekday, raw.hour);
    const existing = slotMap.get(key);
    const merged: ActivitySlot = existing
      ? {
          weekday: raw.weekday,
          hour: raw.hour,
          total_tokens: existing.total_tokens + raw.total_tokens,
          cost_usd: (existing.cost_unavailable ? 0 : existing.cost_usd) + (raw.cost_unavailable ? 0 : raw.cost_usd),
          cost_unavailable:
            (Boolean(existing.cost_unavailable) || Boolean(raw.cost_unavailable)) &&
            (existing.cost_unavailable ? 0 : existing.cost_usd) + (raw.cost_unavailable ? 0 : raw.cost_usd) === 0,
          record_count: existing.record_count + raw.record_count,
        }
      : { ...raw };
    slotMap.set(key, merged);
  }

  for (const slot of slotMap.values()) {
    totalTokens += Math.max(0, slot.total_tokens);
    totalRecords += Math.max(0, slot.record_count);
    if (slot.cost_unavailable) {
      hasPartialCost = true;
    } else {
      hasKnownCost = true;
      totalCostUSD += Math.max(0, slot.cost_usd);
    }

    addSlotToBucket(byHour[slot.hour], slot);
    addSlotToBucket(byWeekday[slot.weekday], slot);
    addSlotToBucket(timeBands[Math.floor(slot.hour / 6)], slot);
    if (slot.weekday < 5) {
      addSlotToBucket(weekdayAcc, slot);
    } else {
      addSlotToBucket(weekendAcc, slot);
    }

    const val = slotMetricValue(slot, metric);
    if (val > 0) {
      positiveSlotValues.push(val);
      if (
        val > maxSlotValue ||
        (val === maxSlotValue &&
          peakSlot &&
          (slot.weekday < peakSlot.weekday ||
            (slot.weekday === peakSlot.weekday && slot.hour < peakSlot.hour)))
      ) {
        maxSlotValue = val;
        peakSlot = slot;
      }
    }
  }

  const metricTotal = metric === 'tokens' ? totalTokens : totalCostUSD;

  for (const bucket of byHour) finalizeBucket(bucket, metric, metricTotal);
  for (const bucket of byWeekday) finalizeBucket(bucket, metric, metricTotal);
  for (const bucket of timeBands) finalizeBucket(bucket, metric, metricTotal);
  finalizeBucket(weekdayAcc, metric, metricTotal);
  finalizeBucket(weekendAcc, metric, metricTotal);

  const pickPeak = (buckets: RhythmBucket[]): RhythmBucket | null => {
    let best: RhythmBucket | null = null;
    for (const bucket of buckets) {
      if (bucket.value > 0 && (!best || bucket.value > best.value)) {
        best = bucket;
      }
    }
    return best;
  };

  return {
    metric,
    hasData: totalTokens > 0 || totalRecords > 0,
    hasKnownCost,
    hasPartialCost,
    totalTokens,
    totalCostUSD,
    totalRecords,
    metricTotal,
    slotMap,
    byHour,
    byWeekday,
    timeBands,
    weekdayGroup: {
      totalTokens: weekdayAcc.totalTokens,
      costUSD: weekdayAcc.costUSD,
      partialCost: weekdayAcc.partialCost,
      costUnavailable: weekdayAcc.costUnavailable,
      value: weekdayAcc.value,
      share: weekdayAcc.share,
    },
    weekendGroup: {
      totalTokens: weekendAcc.totalTokens,
      costUSD: weekendAcc.costUSD,
      partialCost: weekendAcc.partialCost,
      costUnavailable: weekendAcc.costUnavailable,
      value: weekendAcc.value,
      share: weekendAcc.share,
    },
    peakSlot,
    peakHour: pickPeak(byHour),
    peakWeekday: pickPeak(byWeekday),
    maxSlotValue,
    thresholds: computeRhythmThresholds(positiveSlotValues, metric),
  };
}
