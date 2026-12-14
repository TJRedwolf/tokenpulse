import type {
  AnalyticsPeriod,
  AnalyticsPrevious,
  DimensionSeries,
  PricingCoverage,
  TimeRange,
  TimeseriesPoint,
} from '../types/api.js';
import { FIRST_DATE, zonedDate } from './analyticsQuery.js';

const MINUTE_MS = 60_000;
const HOUR_MS = 60 * MINUTE_MS;
const DAY_MS = 24 * HOUR_MS;
const MAX_HOURLY_BUCKETS = 4000;

function hasCompletePricing(coverage?: PricingCoverage): boolean {
  return coverage?.coverage_rate === 1 && coverage.unpriced_tokens === 0 && coverage.archived_tokens === 0;
}

export function canCompareCosts(current?: PricingCoverage, previous?: AnalyticsPrevious): boolean {
  return !!previous?.available && hasCompletePricing(current) && hasCompletePricing(previous.pricing_coverage);
}

export function formatChange(
  current: number,
  previous: number | undefined,
  format: (value: number) => string,
  withPercent = true
): string | undefined {
  if (previous === undefined) return undefined;
  const delta = current - previous;
  const sign = delta > 0 ? '+' : delta < 0 ? '-' : '';
  const amount = `${sign}${format(Math.abs(delta))}`;
  if (!withPercent || previous === 0) return amount;
  const percent = Math.abs(delta / previous) * 100;
  return Number.isFinite(percent) ? `${amount} (${sign}${percent.toFixed(1)}%)` : amount;
}

function emptyPoint(timestamp: string): TimeseriesPoint {
  return {
    timestamp,
    input_tokens: 0,
    output_tokens: 0,
    cache_read_tokens: 0,
    cache_write_tokens: 0,
    total_tokens: 0,
    cost_usd: 0,
  };
}

export interface TrendBucket {
  slot: number;
  axisLabel: string;
  tooltipLabel: string;
  point: TimeseriesPoint;
}

function localHourStart(ms: number, clock: Intl.DateTimeFormat): number {
  const localTime = clock.format(ms);
  const minute = Number(localTime.slice(3, 5));
  const offset = localTime.slice(5);
  let start = (Math.floor(ms / MINUTE_MS) - minute) * MINUTE_MS;
  while (start + MINUTE_MS <= ms && clock.format(start).slice(5) !== offset) {
    start += MINUTE_MS;
  }
  return start;
}

export function trendBuckets(
  data: TimeseriesPoint[],
  period?: AnalyticsPeriod,
  range?: TimeRange,
  sparse = false
): TrendBucket[] {
  if (!data.length) return [];
  const hourly = period ? period.bucket === 'hour' : data[0].timestamp.length > 10;
  const clock = new Intl.DateTimeFormat('en-GB', {
    timeZone: period?.tz,
    hour: '2-digit', minute: '2-digit', hourCycle: 'h23', timeZoneName: 'shortOffset',
  });
  const points = new Map(data.map((point) => [Date.parse(point.timestamp), point]));
  const first = period?.from ? Date.parse(period.from) : Date.parse(data[0].timestamp);
  const last = period ? Date.parse(period.to) - 1 : Date.parse(data[data.length - 1].timestamp);
  const localDay = (ms: number) => Date.parse(zonedDate(ms, period?.tz));
  const firstDay = !period?.from && !hourly ? first : localDay(first);
  const step = hourly ? HOUR_MS : DAY_MS;
  const start = hourly ? first : firstDay;
  const end = hourly ? last : localDay(last);
  const maxBuckets = hourly ? MAX_HOURLY_BUCKETS : (localDay(Date.now()) - Date.parse(FIRST_DATE)) / DAY_MS + 1;
  const keys = new Set(points.keys());
  if (!sparse && period?.from && (end - start) / step < maxBuckets) {
    let cursor = end;
    while (cursor >= start) {
      const bucketStart = hourly ? localHourStart(cursor, clock) : cursor;
      keys.add(bucketStart);
      cursor = bucketStart - (hourly ? 1 : DAY_MS);
    }
  }

  const showYear = range === '365d' || range === 'all' || end - start >= 365 * DAY_MS;
  let previousSlot: number | undefined;
  return Array.from(keys).sort((left, right) => left - right).map((ms, index) => {
    const iso = new Date(ms).toISOString();
    const date = hourly ? zonedDate(ms, period?.tz) : iso.slice(0, 10);
    const point = points.get(ms) ?? emptyPoint(hourly ? iso : date);
    const dayOffset = Date.parse(date) - firstDay;
    if (!hourly) {
      const fullYear = showYear || date.endsWith('-01-01');
      return { slot: dayOffset, axisLabel: fullYear ? date : date.slice(5), tooltipLabel: date, point };
    }
    const time = clock.format(ms);
    const hour = Number(time.slice(0, 2));
    let slot = range === '24h' ? index : dayOffset + hour * HOUR_MS;
    if (previousSlot === slot) slot++;
    previousSlot = slot;
    return { slot, axisLabel: `${date.slice(5)} ${time.slice(0, 5)}`, tooltipLabel: `${date} ${time}`, point };
  });
}

export function alignPeriods(current: TrendBucket[], previous: TrendBucket[]) {
  const currentBySlot = new Map(current.map((bucket) => [bucket.slot, bucket]));
  const previousBySlot = new Map(previous.map((bucket) => [bucket.slot, bucket]));
  const slots = new Set([...currentBySlot.keys(), ...previousBySlot.keys()]);
  return Array.from(slots).sort((left, right) => left - right).map((slot) => ({
    current: currentBySlot.get(slot),
    previous: previousBySlot.get(slot),
  }));
}

export interface AlignedDimensionSeries {
  key: string;
  label: string;
  values: number[];
  unavailable: boolean[];
  total: number;
}

export function alignDimensionSeries(
  buckets: TrendBucket[],
  series: DimensionSeries[],
  metric: 'tokens' | 'cost'
): AlignedDimensionSeries[] {
  if (!buckets.length || !series.length) return [];
  const timeIndex = new Map<number, number>();
  buckets.forEach((b, idx) => {
    const ms = Date.parse(b.point.timestamp);
    if (Number.isFinite(ms)) {
      timeIndex.set(ms, idx);
    }
  });

  return series.map((item) => {
    const values = new Array<number>(buckets.length).fill(0);
    const unavailable = new Array<boolean>(buckets.length).fill(false);
    let total = 0;
    for (const pt of item.points) {
      const idx = timeIndex.get(Date.parse(pt.timestamp));
      if (idx === undefined) continue;
      if (metric === 'tokens') {
        values[idx] += pt.total_tokens;
        total += pt.total_tokens;
      } else if (pt.cost_unavailable) {
        unavailable[idx] = true;
      } else {
        values[idx] += pt.cost_usd;
        total += pt.cost_usd;
      }
    }
    return {
      key: item.key,
      label: item.label || item.key,
      values,
      unavailable,
      total,
    };
  });
}
