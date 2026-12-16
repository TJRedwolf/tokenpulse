import type { AnalyticsPeriod, AnalyticsQuery, TimeRange } from '../types/api.js';

export const ROLLING_RANGES = ['24h', '7d', '30d', '90d', '365d', 'all'] as const;
export const CALENDAR_RANGES = [
  'today', 'yesterday', 'this_week', 'last_week', 'this_month', 'last_month',
] as const;
export const FIRST_DATE = '1970-01-01';
export const MAX_PROJECTS = 32;
export const MAX_MULTI_FILTER_ITEMS = 16;

const RANGES = new Set<TimeRange>([...ROLLING_RANGES, ...CALENDAR_RANGES, 'custom']);
const DIMENSIONS = ['group', 'tag', 'owner', 'device', 'tool', 'model'] as const;
const MULTI_DIMENSION_SET = new Set<string>(DIMENSIONS);
const HASH = /^[0-9a-f]{16}$/;

export type MultiDimensionKey = (typeof DIMENSIONS)[number];

export function splitDimensionValues(raw?: string): string[] {
  if (!raw) return [];
  const seen = new Set<string>();
  const out: string[] = [];
  for (const part of raw.split(',')) {
    const trimmed = part.trim();
    if (!trimmed || seen.has(trimmed)) continue;
    seen.add(trimmed);
    out.push(trimmed);
    if (out.length >= MAX_MULTI_FILTER_ITEMS) break;
  }
  return out;
}

export function joinDimensionValues(values: string[]): string {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const raw of values) {
    const trimmed = raw.trim();
    if (!trimmed || seen.has(trimmed)) continue;
    seen.add(trimmed);
    out.push(trimmed);
    if (out.length >= MAX_MULTI_FILTER_ITEMS) break;
  }
  out.sort((a, b) => (a < b ? -1 : a > b ? 1 : 0));
  return out.join(',');
}

function validProjects(value: string) {
  if (value === 'unknown') return true;
  const hashes = value.split(',');
  return hashes.length <= MAX_PROJECTS && hashes.every((hash) => HASH.test(hash));
}

export function browserTimeZone(): string {
  const zone = Intl.DateTimeFormat().resolvedOptions().timeZone;
  return zone && /^[A-Za-z]/.test(zone) ? zone : 'UTC';
}

function ianaZone(zone: string | null): string | null {
  if (!zone || !/^[A-Za-z]/.test(zone)) return null;
  try {
    return new Intl.DateTimeFormat('en', { timeZone: zone }).resolvedOptions().timeZone;
  } catch {
    return null;
  }
}

let dayFormatter: Intl.DateTimeFormat | undefined;
let formatterZone: string | undefined;

export function zonedDate(ms: number, tz?: string): string {
  if (!dayFormatter || formatterZone !== tz) {
    dayFormatter = new Intl.DateTimeFormat('sv-SE', { timeZone: tz });
    formatterZone = tz;
  }
  return dayFormatter.format(ms);
}

export function formatPeriod(period: AnalyticsPeriod): string {
  if (!period.from) return '';
  const { tz } = period;
  const start = Date.parse(period.from);
  const end = Date.parse(period.to);
  const startDay = zonedDate(start, tz);
  const clock = new Intl.DateTimeFormat('en-GB', {
    timeZone: tz, hour: '2-digit', minute: '2-digit', hourCycle: 'h23',
  });
  if (end <= start) return `${startDay} ${clock.format(start)}`;
  const lastDay = zonedDate(end - 1, tz);
  const startTime = clock.format(start);
  const first = startTime === '00:00' ? startDay : `${startDay} ${startTime}`;
  const last = zonedDate(end, tz) === lastDay ? `${lastDay} ${clock.format(end)}` : lastDay;
  return first === last ? first : `${first} – ${last}`;
}

function validDate(value: string): boolean {
  if (!/^\d{4}-\d{2}-\d{2}$/.test(value)) return false;
  const day = new Date(value);
  return Number.isFinite(day.getTime()) && day.toISOString().slice(0, 10) === value;
}

export function validDateRange(from: string, to: string, today: string): boolean {
  return from >= FIRST_DATE && from <= to && to <= today && validDate(from) && validDate(to);
}

export function queryInZone(query: AnalyticsQuery, zone: string, now = Date.now()): AnalyticsQuery | null {
  const tz = ianaZone(zone);
  if (!tz) return null;
  if (query.range === 'custom' && !validDateRange(query.from ?? '', query.to ?? '', zonedDate(now, tz))) {
    return null;
  }
  return { ...query, tz };
}

export function parseAnalyticsQuery(search: string, now = Date.now()): AnalyticsQuery {
  const params = new URLSearchParams(search);
  const tz = ianaZone(params.get('tz')) ?? browserTimeZone();
  const range = params.get('range') as TimeRange | null;
  const query: AnalyticsQuery = { range: range && RANGES.has(range) ? range : '30d', tz };
  if (query.range === 'custom') {
    const from = params.get('from') ?? '';
    const to = params.get('to') ?? '';
    if (validDateRange(from, to, zonedDate(now, tz))) {
      query.from = from;
      query.to = to;
    } else {
      query.range = '30d';
    }
  }
  if (query.range !== 'all' && params.get('compare') === 'previous') query.compare = 'previous';
  for (const key of DIMENSIONS) {
    const values = params.getAll(key);
    if (values.length === 1) {
      const normalized = joinDimensionValues(splitDimensionValues(values[0]));
      if (normalized) query[key] = normalized;
    }
  }
  const projects = params.getAll('project');
  const sessions = params.getAll('session');
  if (projects.length === 1 && validProjects(projects[0])) query.project = projects[0];
  if (
    sessions.length === 1 &&
    splitDimensionValues(query.device).length === 1 &&
    splitDimensionValues(query.tool).length === 1 &&
    HASH.test(sessions[0])
  ) {
    query.session = sessions[0];
  }
  return query;
}

export function withPreset(query: AnalyticsQuery, range: Exclude<TimeRange, 'custom'>): AnalyticsQuery {
  const next = { ...query, range };
  delete next.from;
  delete next.to;
  if (range === 'all') delete next.compare;
  return next;
}

export function withDimension(
  selection: AnalyticsQuery,
  key: MultiDimensionKey | 'project' | 'session',
  value: string
): AnalyticsQuery {
  const next = { ...selection };
  const normalized = MULTI_DIMENSION_SET.has(key)
    ? joinDimensionValues(splitDimensionValues(value))
    : value;
  if ((key === 'device' || key === 'tool') && normalized !== (selection[key] ?? '')) {
    delete next.session;
  }
  if (normalized) next[key] = normalized;
  else delete next[key];
  if (
    next.session &&
    (splitDimensionValues(next.device).length !== 1 || splitDimensionValues(next.tool).length !== 1)
  ) {
    delete next.session;
  }
  return next;
}

export function setDimensionValues(
  selection: AnalyticsQuery,
  key: MultiDimensionKey,
  values: string[]
): AnalyticsQuery {
  return withDimension(selection, key, joinDimensionValues(values));
}

export function toggleDimensionValue(
  selection: AnalyticsQuery,
  key: MultiDimensionKey,
  value: string,
  additive = false
): AnalyticsQuery {
  const trimmed = value.trim();
  if (!trimmed) return withDimension(selection, key, '');
  const current = splitDimensionValues(selection[key]);
  if (additive) {
    if (current.includes(trimmed)) {
      return setDimensionValues(
        selection,
        key,
        current.filter((item) => item !== trimmed)
      );
    }
    if (current.length >= MAX_MULTI_FILTER_ITEMS) {
      return selection;
    }
    return setDimensionValues(selection, key, [...current, trimmed]);
  }
  if (current.length === 1 && current[0] === trimmed) {
    return setDimensionValues(selection, key, []);
  }
  return setDimensionValues(selection, key, [trimmed]);
}

export function clearDimensions(selection: AnalyticsQuery): AnalyticsQuery {
  const next = { ...selection };
  for (const key of DIMENSIONS) delete next[key];
  delete next.project;
  delete next.session;
  return next;
}

export function guestAnalyticsQuery(query: AnalyticsQuery): AnalyticsQuery {
  const preset = ROLLING_RANGES.find((range) => range === query.range);
  if (preset && !query.compare && !query.project && !query.session) return query;
  const next = withPreset(query, preset ?? '30d');
  delete next.compare;
  delete next.project;
  delete next.session;
  return next;
}

export function buildAnalyticsParams(query: AnalyticsQuery, target: 'url' | 'api' | 'export' = 'api') {
  const params = new URLSearchParams();
  if (target !== 'url' || query.range !== '30d') params.set('range', query.range);
  if (query.range === 'custom' && query.from && query.to) {
    params.set('from', query.from);
    params.set('to', query.to);
  }
  if (target !== 'export' && query.range !== 'all' && query.compare) params.set('compare', query.compare);
  if (query.tz) params.set('tz', ianaZone(query.tz) ?? browserTimeZone());
  for (const key of DIMENSIONS) {
    const normalized = joinDimensionValues(splitDimensionValues(query[key]));
    if (normalized) params.set(key, normalized);
  }
  if (query.project && validProjects(query.project)) params.set('project', query.project);
  if (
    query.session &&
    splitDimensionValues(query.device).length === 1 &&
    splitDimensionValues(query.tool).length === 1 &&
    HASH.test(query.session)
  ) {
    params.set('session', query.session);
  }
  return params;
}
