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

// Match Go strings.TrimSpace for both model aliases and filter chips.
// Unicode White_Space includes NEL and excludes BOM, unlike JS trim().
export function trimDimensionValue(value: string): string {
  return value.replace(/^\p{White_Space}+|\p{White_Space}+$/gu, '');
}

// Match Hub's NormalizeDisplayModel, including nested providers. Pricing-only
// fallbacks such as stripping -preview or -exp must not affect filters.
const MODEL_PROVIDER_PREFIXES = [
  'global.anthropic.', 'us.anthropic.', 'eu.anthropic.', 'apac.anthropic.',
  'global.openai.', 'us.openai.', 'eu.openai.',
  'global.google.', 'us.google.', 'eu.google.',
  'global.deepseek.', 'us.deepseek.', 'eu.deepseek.',
  'global.meta.', 'us.meta.', 'eu.meta.',
  'anthropic.', 'openai.', 'google.', 'deepseek.', 'meta.',
  'mistral.', 'cohere.', 'amazon.', 'bedrock.', 'vertex.',
];
const MODEL_DISPLAY_SUFFIX =
  /(?:[-@](?:\d{8}|\d{4}-\d{2}-\d{2})|-(?:xhigh|high|medium|low|minimal|tiered)|[-:](?:thinking|latest|free))$/;

export function canonicalFilterModel(raw: string): string {
  // Go uses simple lowercase. Avoid JS final sigma and dotted I expansion,
  // while keeping an explicit ς distinct from σ.
  let model = trimDimensionValue(raw).replace(/Σ/g, 'σ').replace(/İ/g, 'i').toLowerCase();
  if (!model) return '';
  const slash = model.lastIndexOf('/');
  if (slash >= 0 && slash < model.length - 1) model = model.slice(slash + 1);
  for (;;) {
    const previous = model;
    const prefix = MODEL_PROVIDER_PREFIXES.find((p) => model.length > p.length && model.startsWith(p));
    if (prefix) model = model.slice(prefix.length);
    let suffix;
    while ((suffix = MODEL_DISPLAY_SUFFIX.exec(model)) && suffix.index > 0) {
      model = model.slice(0, suffix.index);
    }
    model = trimDimensionValue(model);
    if (!model) return 'unknown';
    if (model === previous) return model;
  }
}

// Validate the entire selection before any of the capped dimension helpers run.
// For additive clicks, return just the clicked models so they can also be toggled off.
export function modelFilterValues(values: string[], selected?: ReadonlySet<string>): string[] | null {
  const models = new Set<string>();
  for (const value of values) {
    for (const part of value.split(',')) {
      const model = canonicalFilterModel(part);
      if (model) models.add(model);
    }
  }
  const count = selected
    ? new Set([...Array.from(selected, canonicalFilterModel).filter(Boolean), ...models]).size
    : models.size;
  return count > MAX_MULTI_FILTER_ITEMS ? null : [...models];
}

function normalizedDimension(key: string, raw?: string): string | null {
  if (key === 'model') return modelFilterValues([raw ?? ''])?.sort().join(',') ?? null;
  if (key === 'group') return splitValues(raw, MAX_MULTI_FILTER_ITEMS, fitsGroupLimit).sort().join(',');
  return joinDimensionValues(splitDimensionValues(raw));
}

function splitValues(raw: string | undefined, limit: number, accept?: (value: string) => boolean): string[] {
  if (!raw) return [];
  const seen = new Set<string>();
  const out: string[] = [];
  for (const part of raw.split(',')) {
    const trimmed = trimDimensionValue(part);
    if (!trimmed || seen.has(trimmed) || (accept && !accept(trimmed))) continue;
    seen.add(trimmed);
    out.push(trimmed);
    if (out.length >= limit) break;
  }
  return out;
}

export function splitDimensionValues(raw?: string): string[] {
  return splitValues(raw, MAX_MULTI_FILTER_ITEMS);
}

const MAX_GROUP_FILTER_BYTES = 128;
const groupEncoder = new TextEncoder();

function fitsGroupLimit(value: string): boolean {
  return groupEncoder.encode(value).length <= MAX_GROUP_FILTER_BYTES;
}

function normalizeGroups(names: string[]): string[] | null {
  if (names.length > MAX_MULTI_FILTER_ITEMS * 2) return null;
  const groups = new Set<string>();
  for (const name of names) {
    const value = trimDimensionValue(name);
    if (!value || !fitsGroupLimit(value)) return null;
    groups.add(value);
    if (groups.size > MAX_MULTI_FILTER_ITEMS) return null;
  }
  return [...groups].sort();
}

// A lone group is always legacy CSV, even when URLSearchParams encoded the
// separators as %2C. An empty first parameter marks subsequent names as literal.
export function parseGroupParams(values: string[]): string[] | null {
  if (values.length <= 1) {
    const csv = trimDimensionValue(values[0] ?? '');
    return csv ? normalizeGroups(csv.split(',', MAX_MULTI_FILTER_ITEMS * 2 + 1)) : [];
  }
  return values[0] === '' ? normalizeGroups(values.slice(1)) : null;
}

// Keep query equality string-based. A normalized CSV never starts with a comma,
// so only internally packed lists can take the JSON branch, never raw URL input.
function joinGroupValues(groups: string[]): string {
  return groups.some((name) => name.includes(',')) ? ',' + JSON.stringify(groups) : groups.join(',');
}

export function splitGroupValues(raw?: string): string[] {
  return raw?.startsWith(',[') ? JSON.parse(raw.slice(1)) : splitDimensionValues(raw);
}

// Interactive changes must detect overflow before the capped URL helpers run.
export function dimensionFilterValues(key: MultiDimensionKey, raw: string): string[] | null {
  if (key === 'group') return raw ? normalizeGroups([raw]) : [];
  if (key === 'model') return modelFilterValues([raw]);
  const values = splitValues(raw, MAX_MULTI_FILTER_ITEMS + 1);
  return values.length > MAX_MULTI_FILTER_ITEMS ? null : values;
}

export function joinDimensionValues(values: string[]): string {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const raw of values) {
    const trimmed = trimDimensionValue(raw);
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
      const normalized = normalizedDimension(key, values[0]);
      if (normalized) query[key] = normalized;
    } else if (key === 'group' && values.length > 1) {
      const groups = parseGroupParams(values);
      if (groups) query.group = joinGroupValues(groups);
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
  if (key === 'group') return setDimensionValues(selection, key, value ? [value] : []);
  const normalized = MULTI_DIMENSION_SET.has(key) ? normalizedDimension(key, value) : value;
  if (normalized === null) return selection;
  return applyDimension(selection, key, normalized);
}

function applyDimension(
  selection: AnalyticsQuery,
  key: MultiDimensionKey | 'project' | 'session',
  normalized: string
): AnalyticsQuery {
  const next = { ...selection };
  // The mobile drawer can edit a reset draft several times before applying it.
  if (isDimensionReset(selection)) dimensionResets.add(next);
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
  if (key === 'group') {
    const groups = normalizeGroups(values);
    return groups ? applyDimension(selection, key, joinGroupValues(groups)) : selection;
  }
  if (key === 'tool' || key === 'model') {
    // Expand before the capped join. Only an explicit empty list clears the filter.
    const expanded = dimensionFilterValues(key, values.join(','));
    if (!expanded || (values.length > 0 && !expanded.length)) return selection;
    return applyDimension(selection, key, joinDimensionValues(expanded));
  }
  return withDimension(selection, key, joinDimensionValues(values));
}

export function toggleDimensionValue(
  selection: AnalyticsQuery,
  key: MultiDimensionKey,
  value: string,
  additive = false
): AnalyticsQuery {
  if (key === 'tool' && value.includes(',')) return selection;
  const values = dimensionFilterValues(key, value);
  if (!values) return selection;
  if (!values.length) {
    if (additive || (value !== '' && (key === 'tool' || key === 'model'))) return selection;
    return withDimension(selection, key, '');
  }
  const current = key === 'group'
    ? splitGroupValues(selection.group)
    : dimensionFilterValues(key, selection[key] ?? '');
  if (!current) return selection;
  const allPresent = values.every((item) => current.includes(item));
  if (additive) {
    if (allPresent) {
      return setDimensionValues(
        selection,
        key,
        current.filter((item) => !values.includes(item))
      );
    }
    const merged = new Set([...current, ...values]);
    if (merged.size > MAX_MULTI_FILTER_ITEMS) return selection;
    return setDimensionValues(selection, key, [...merged]);
  }
  if (allPresent && current.length === values.length) {
    return setDimensionValues(selection, key, []);
  }
  return setDimensionValues(selection, key, values);
}

export function sameDimensions(a: AnalyticsQuery, b: AnalyticsQuery): boolean {
  return (
    DIMENSIONS.every((key) => a[key] === b[key]) &&
    a.project === b.project &&
    a.session === b.session
  );
}

// FilterBar passes only the resulting query. Distinguish an explicit reset
// from removing the last chip or switching to an equally empty guest preset.
const dimensionResets = new WeakSet<AnalyticsQuery>();

export function isDimensionReset(query: AnalyticsQuery): boolean {
  return dimensionResets.has(query);
}

export function clearDimensions(selection: AnalyticsQuery): AnalyticsQuery {
  const next = { ...selection };
  for (const key of DIMENSIONS) delete next[key];
  delete next.project;
  delete next.session;
  dimensionResets.add(next);
  return next;
}

export function guestAnalyticsQuery(query: AnalyticsQuery): AnalyticsQuery {
  const preset = ROLLING_RANGES.find((range) => range === query.range);
  if (preset && !query.compare && !query.project && !query.session && query.owner === undefined) {
    return query;
  }
  const next = withPreset(query, preset ?? '30d');
  delete next.compare;
  delete next.project;
  delete next.session;
  delete next.owner;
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
    if (key === 'group' && query.group?.startsWith(',[')) {
      params.append('group', '');
      for (const name of splitGroupValues(query.group)) params.append('group', name);
      continue;
    }
    const normalized = normalizedDimension(key, query[key]);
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
