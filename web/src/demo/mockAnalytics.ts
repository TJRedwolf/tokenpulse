import { parseGroupParams, splitDimensionValues, trimDimensionValue, zonedDate } from '@/lib/analyticsQuery';
import type {
  AnalyticsPrevious,
  AnalyticsResponse,
  BudgetStatus,
  DeviceSummary,
  TimeseriesPoint,
  ToolModelBreakdown,
} from '@/types/api';
import {
  activityRhythm,
  canonicalDisplayModel,
  compareKeys,
  dimensionSeries,
  displayTool,
  sessionLedger,
  splitEntry,
  trendBucket,
  weightedShares,
} from './analyticsAggregation';
import {
  aggToBreakdown,
  costFlags,
  dateSeed,
  emptyAgg,
  HOUR_WEIGHTS,
  inQueryCalendar,
  jsonResp,
  mulberry32,
  PROJECTS,
  STREAMS,
  type AggBucket,
  type DemoState,
  type LedgerEntry,
  type LedgerHour,
} from './mockSeed';
import { renderDemoProfileCardSvg } from './profileCardSvg';

function calcEntryCost(state: DemoState, e: LedgerEntry, displayModel?: string) {
  const rate = state.pricingState.get(e.model) ?? state.pricingState.get(displayModel ?? canonicalDisplayModel(e.model));
  if (!rate) {
    return { priced: false, inC: 0, outC: 0, crC: 0, cwC: 0, totalC: 0, savC: 0 };
  }
  const effectiveCacheRead =
    rate.cacheReadPriceSet === false && rate.cacheRead <= 0 ? rate.input * 0.25 : rate.cacheRead;
  const inC = (e.inT / 1e6) * rate.input;
  const outC = (e.outT / 1e6) * rate.output;
  const crC = (e.crT / 1e6) * effectiveCacheRead;
  const cwC = (e.cwT / 1e6) * rate.cacheWrite;
  const savC = Math.max(0, (e.crT / 1e6) * (rate.input - effectiveCacheRead));
  return { priced: true, inC, outC, crC, cwC, totalC: inC + outC + crC + cwC, savC };
}

function addToAgg(agg: AggBucket, e: LedgerEntry, c: ReturnType<typeof calcEntryCost>): void {
  agg.inT += e.inT;
  agg.outT += e.outT;
  agg.crT += e.crT;
  agg.cwT += e.cwT;
  agg.totT += e.totT;
  agg.rec += e.rec;
  if (c.priced) {
    agg.pricedT += e.totT;
    agg.inC += c.inC;
    agg.outC += c.outC;
    agg.crC += c.crC;
    agg.cwC += c.cwC;
    agg.totalC += c.totalC;
    agg.savC += c.savC;
  } else {
    agg.unpricedT += e.totT;
  }
}

// Find the first instant of the calendar day, including zones that skip midnight.
function startOfZonedDay(dateKey: string, tz: string): string {
  const utc = Date.parse(dateKey);
  let low = utc - 86400000;
  let high = utc + 86400000;
  while (low < high) {
    const mid = Math.floor((low + high) / 2);
    if (zonedDate(mid, tz) < dateKey) low = mid + 1;
    else high = mid;
  }
  return new Date(low).toISOString();
}

function nextDate(dateKey: string): string {
  return new Date(Date.parse(dateKey) + 86400000).toISOString().slice(0, 10);
}

function selectDayRange(state: DemoState, range: string, params: URLSearchParams, tz: string) {
  const { dayRecords } = state;
  const len = dayRecords.length;
  const todayIsoWd = dayRecords[len - 1]?.isoWeekday ?? 0;
  const dayIndex = (key: string) => {
    const index = dayRecords.findIndex((day) => day.dateKey >= key);
    return index < 0 ? len : index;
  };
  switch (range) {
    case '24h': {
      const end = new Date();
      const minute = new Intl.DateTimeFormat('en', { timeZone: tz, minute: 'numeric' }).format(end);
      end.setUTCMinutes(end.getUTCMinutes() - Number(minute) + 60, 0, 0);
      const toMs = end.getTime();
      const fromMs = toMs - 86400000;
      const previousMs = fromMs - 86400000;
      const from = new Date(fromMs).toISOString();
      // Adjacent windows can share a source day, even on a DST transition.
      const firstDay = (ms: number) => dayIndex(zonedDate(ms, tz));
      const afterLastDay = (ms: number) => dayIndex(nextDate(zonedDate(ms - 1, tz)));
      return {
        startIdx: firstDay(fromMs), endIdx: afterLastDay(toMs), hourly: true,
        previousStartIdx: firstDay(previousMs), previousEndIdx: afterLastDay(fromMs),
        bounds: { from, to: end.toISOString(), rolling: true },
        previousBounds: { from: new Date(previousMs).toISOString(), to: from, rolling: true },
      };
    }
    case 'today':
      return { startIdx: len - 1, endIdx: len, hourly: true };
    case 'yesterday':
      return { startIdx: len - 2, endIdx: len - 1, hourly: true };
    case '7d':
      return { startIdx: len - 7, endIdx: len, hourly: false };
    case '30d':
      return { startIdx: len - 30, endIdx: len, hourly: false };
    case '90d':
      return { startIdx: len - 90, endIdx: len, hourly: false };
    case '365d':
      return { startIdx: len - 365, endIdx: len, hourly: false };
    case 'all':
      return { startIdx: 0, endIdx: len, hourly: false };
    case 'this_week':
      return { startIdx: Math.max(0, len - (todayIsoWd + 1)), endIdx: len, hourly: false };
    case 'last_week': {
      const end = Math.max(0, len - (todayIsoWd + 1));
      return { startIdx: Math.max(0, end - 7), endIdx: end, hourly: false };
    }
    case 'this_month':
    case 'last_month': {
      const today = zonedDate(Date.now(), tz);
      const [year, month] = today.split('-').map(Number);
      // Compare calendar keys so each month has its own length, even across DST and New Year.
      const monthStart = (monthsAgo: number) => {
        const first = new Date(Date.UTC(year, month - 1 - monthsAgo, 1)).toISOString().slice(0, 10);
        return { index: dayIndex(first), iso: startOfZonedDay(first, tz) };
      };
      const end = monthStart(0);
      if (range === 'this_month') {
        return {
          startIdx: end.index, endIdx: dayIndex(nextDate(today)), hourly: false,
          bounds: { from: end.iso, to: startOfZonedDay(nextDate(today), tz) },
        };
      }
      const start = monthStart(1);
      const previous = monthStart(2);
      return {
        startIdx: start.index, endIdx: end.index, previousStartIdx: previous.index, hourly: false,
        bounds: { from: start.iso, to: end.iso },
        previousBounds: { from: previous.iso, to: start.iso },
      };
    }
    case 'custom': {
      const from = (params.get('from') || '').slice(0, 10);
      const to = (params.get('to') || '').slice(0, 10);
      const first = Date.parse(from);
      if (from > to || !Number.isFinite(first) || !Number.isFinite(Date.parse(to))) {
        return { startIdx: len - 30, endIdx: len, hourly: false };
      }
      // Count calendar days before applying the time zone or clipping to the ledger.
      const end = nextDate(to);
      const span = Date.parse(end) - first;
      const previous = new Date(first - span).toISOString().slice(0, 10);
      const start = startOfZonedDay(from, tz);
      return {
        startIdx: dayIndex(from), endIdx: dayIndex(end), previousStartIdx: dayIndex(previous),
        hourly: span <= 2 * 86400000,
        bounds: { from: start, to: startOfZonedDay(end, tz) },
        previousBounds: { from: startOfZonedDay(previous, tz), to: start },
      };
    }
    default:
      return { startIdx: len - 30, endIdx: len, hourly: false };
  }
}

function dayHours(dateKey: string, tz: string, clock: Intl.DateTimeFormat) {
  const start = Date.parse(startOfZonedDay(dateKey, tz));
  const end = Date.parse(startOfZonedDay(nextDate(dateKey), tz));
  const hours: (LedgerHour & { all: LedgerEntry[] })[] = [];
  for (let ms = start; ms < end; ms += 3600000) {
    hours.push({ ms, hour: Number(clock.format(ms)), entries: [], all: [] });
  }
  const rng = mulberry32(dateSeed(dateKey) + 9091);
  const shares = weightedShares(hours.map(({ hour }) => HOUR_WEIGHTS[hour] * (0.45 + rng() * 1.1)));
  return { hours, shares, end };
}

function literalPattern(names: string[]): RegExp | null {
  if (!names.length) return null;
  // Match strings.EqualFold with Unicode simple folding (/iu). Each alternative
  // is one literal value, including punctuation and embedded group commas.
  const literals = names.map((name) => name.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'));
  return new RegExp(`^(?:${literals.join('|')})$`, 'iu');
}

function buildProjectLedger(
  state: DemoState, params: URLSearchParams, startIdx: number, endIdx: number, hourlyStartIdx: number,
  tz: string, groupFilter: RegExp | null, rolling?: { from: string; to: string }
) {
  const split = (k: string) => {
    const v = params.get(k);
    return v ? v.split(',').map((s) => s.trim()).filter(Boolean) : [];
  };
  const tools = split('tool');
  const models = split('model');
  const canonicalModels = new Set(models.map(canonicalDisplayModel));
  const devFilters = splitDimensionValues(params.get('device') ?? '');
  const tagFilter = literalPattern(splitDimensionValues(params.get('tag') ?? ''));
  const projects = new Set(split('project'));
  const hasDeviceFilter = Boolean(groupFilter || devFilters.length || tagFilter);
  const devices = state.devices.filter((d) =>
    (!groupFilter || groupFilter.test(trimDimensionValue(d.group_name ?? ''))) &&
    (!devFilters.length || devFilters.includes(d.id)) &&
    (!tagFilter || d.tags.some((tag) => tagFilter.test(trimDimensionValue(tag))))
  );
  const deviceIds = new Set(devices.map((d) => d.id));

  const matches = (e: LedgerEntry): boolean => {
    if (tools.length && !tools.includes(displayTool(e.tool))) return false;
    if (models.length && !models.includes(e.model.trim()) && !canonicalModels.has(canonicalDisplayModel(e.model))) return false;
    return !hasDeviceFilter || deviceIds.has(e.device);
  };

  const selected = PROJECTS.map((p) => !projects.size || projects.has(p.hash));
  const allProjects = selected.every(Boolean);
  const totals = PROJECTS.map(emptyAgg);
  const activity = Array.from({ length: 7 * 24 }, emptyAgg);
  const clock = new Intl.DateTimeFormat('en', { timeZone: tz, hour: 'numeric', hourCycle: 'h23' });
  const sessions = sessionLedger();
  const rollingDevices = rolling && {
    from: Date.parse(rolling.from), to: Date.parse(rolling.to),
    all: [] as LedgerEntry[], filtered: [] as LedgerEntry[],
  };
  const sharesByTool = new Map<string, ReturnType<typeof weightedShares>>();
  const dayRecords = state.dayRecords.map((day, index) => {
    const inWindow = index >= startIdx && index < endIdx;
    const keepHours = index >= hourlyStartIdx && index < endIdx;
    const allocation = keepHours || (inWindow && day.entries.length) ? dayHours(day.dateKey, tz, clock) : undefined;
    const includeAllDevices = inWindow && !!rollingDevices;
    // Price complete daily rows once to avoid accumulating fractional cost rounding errors.
    const keepWhole = allProjects && !keepHours;
    const entries: LedgerEntry[] = [];
    for (const raw of day.entries) {
      if (!raw.totT) continue;
      const matched = matches(raw);
      if (!matched && !includeAllDevices) continue;
      if (keepWhole) {
        entries.push(raw);
        if (!inWindow) continue;
      }
      const tool = displayTool(raw.tool);
      let shares = sharesByTool.get(tool);
      if (!shares) {
        const weights = PROJECTS.map((p) => p.tools.includes(tool)
          ? Math.min(0.65, p.share / Math.max(0.25, p.tools.length * 0.28))
          : 0);
        shares = weightedShares(weights.some(Boolean) ? weights : PROJECTS.map((p) => p.share));
        sharesByTool.set(tool, shares);
      }
      // Allocate before filtering so a project's tokens, records and cost never depend on its peers.
      for (const [i, part] of splitEntry(raw, shares).entries()) {
        const include = matched && selected[i];
        if (!part.totT || (!include && !includeAllDevices)) continue;
        if (include && !keepWhole) entries.push(part);
        if (allocation) {
          // Split the entire local day before clipping. Keep the original model for pricing.
          for (const [j, piece] of splitEntry(part, allocation.shares).entries()) {
            if (!piece.totT) continue;
            const hour = allocation.hours[j];
            if (include) hour.entries.push({ ...piece, projectIndex: i });
            if (includeAllDevices) hour.all.push(piece);
          }
        }
        if (inWindow && !rollingDevices) {
          addToAgg(totals[i], part, calcEntryCost(state, part));
        }
      }
    }
    if (allocation && inWindow) {
      // Use the same real hours for both trend granularities. A repeated local hour
      // contributes twice to one slot, but retains distinct instants for sessions.
      for (const hour of allocation.hours) {
        if (rollingDevices && (hour.ms < rollingDevices.from || hour.ms >= rollingDevices.to)) continue;
        rollingDevices?.all.push(...hour.all);
        const slot = activity[day.isoWeekday * 24 + hour.hour];
        const end = Math.min(hour.ms + 3600000, allocation.end, rollingDevices?.to ?? Infinity);
        for (const entry of hour.entries) {
          const cost = calcEntryCost(state, entry);
          addToAgg(slot, entry, cost);
          sessions.add(entry, hour.ms, end);
          if (rollingDevices) {
            rollingDevices.filtered.push(entry);
            addToAgg(totals[entry.projectIndex], entry, cost);
          }
        }
      }
    }
    return { ...day, entries, hours: keepHours ? allocation?.hours : undefined };
  });
  const by_project = PROJECTS.map((p, i) => aggToBreakdown(p.hash, totals[i]))
    .filter((_, i) => selected[i])
    .sort((a, b) => b.total_tokens - a.total_tokens);
  return { ledger: { ...state, devices, dayRecords }, hasDeviceFilter, by_project, activity, rollingDevices, sessions };
}

function buildDeviceSummaries(
  state: DemoState,
  startIdx: number,
  endIdx: number,
  isAuthed: boolean,
  rollingEntries?: LedgerEntry[]
): DeviceSummary[] {
  const { dayRecords, devices, demoUser } = state;
  const now = Date.now();
  const todayDay = dayRecords[dayRecords.length - 1];
  const devTotals = new Map(devices.map((d) => [d.id, emptyAgg()]));
  const devToday = new Map(devices.map((d) => [d.id, emptyAgg()]));

  const sources = rollingEntries ? [{ entries: rollingEntries }] : dayRecords.slice(startIdx, endIdx);
  for (const { entries } of sources) {
    for (const e of entries) {
      const agg = devTotals.get(e.device);
      if (agg) addToAgg(agg, e, calcEntryCost(state, e));
    }
  }
  for (const e of todayDay?.entries ?? []) {
    const agg = devToday.get(e.device);
    if (agg) addToAgg(agg, e, calcEntryCost(state, e));
  }

  return devices.map((d) => {
    const agg = devTotals.get(d.id) ?? emptyAgg();
    const tAgg = devToday.get(d.id) ?? emptyAgg();
    const rng = mulberry32(dateSeed(todayDay?.dateKey ?? state.todayStart.toISOString().slice(0, 10)) + d.id.length * 193);
    const rawSp = HOUR_WEIGHTS.map((w) => (d.online ? w * (0.55 + rng() * 0.9) : 0));
    const spSum = rawSp.reduce((a, b) => a + b, 0) || 1;
    const sparkline_24h = rawSp.map((w) => (d.online ? Math.round((tAgg.totT * w) / spSum) : 0));

    const base: DeviceSummary = {
      device_id: d.id,
      device_name: d.name,
      online: d.online,
      disabled: d.disabled,
      total_tokens: agg.totT,
      cost_usd: agg.totalC,
      ...costFlags(agg),
      today_tokens: d.online ? tAgg.totT : 0,
      today_cost_usd: d.online ? tAgg.totalC : 0,
      active_tools: d.tools,
      group_name: d.group_name,
      tags: d.tags,
      sparkline_24h,
    };
    if (isAuthed) {
      return {
        ...base,
        os: d.os,
        os_distro: d.os_distro,
        arch: d.arch,
        agent_version: d.agent_version,
        last_seen_at: new Date(now - d.lastSeenMinAgo * 60000).toISOString(),
        owner: demoUser.id,
        owner_name: demoUser.name,
        deploy_mode: d.deploy_mode,
        can_self_update: d.deploy_mode === 'binary',
        health_summary: d.health,
      };
    }
    return base;
  });
}

function bucketFor(map: Map<string, AggBucket>, key: string): AggBucket {
  let bucket = map.get(key);
  if (!bucket) {
    bucket = emptyAgg();
    map.set(key, bucket);
  }
  return bucket;
}

function rankedBreakdown(map: Map<string, AggBucket>) {
  return [...map].map(([key, agg]) => aggToBreakdown(key, agg))
    .sort((a, b) => b.total_tokens - a.total_tokens || compareKeys(a.key, b.key));
}

function aggregateWindow(
  state: DemoState,
  startIdx: number,
  endIdx: number,
  hourly: boolean,
  tz: string,
  bounds?: { from: string; to: string; rolling?: boolean }
) {
  const { dayRecords, devices, todayStart } = state;
  const totalAgg = emptyAgg();
  const byToolMap = new Map<string, AggBucket>();
  const byModelMap = new Map<string, AggBucket>();
  const byTMMap = new Map<string, { tool: string; model: string; agg: AggBucket }>();
  const unpricedMap = new Map<string, number>();
  const days = dayRecords.slice(startIdx, endIdx);
  const lastDay = days[days.length - 1];

  const periodFrom = bounds?.from ?? (days.length ? startOfZonedDay(days[0].dateKey, tz) : todayStart.toISOString());
  const periodTo = bounds?.to ?? (lastDay ? startOfZonedDay(nextDate(lastDay.dateKey), tz) : new Date().toISOString());
  const fromMs = Date.parse(periodFrom);
  const toMs = Date.parse(periodTo);
  const trend: ReturnType<typeof trendBucket>[] = [];
  if (bounds?.rolling) {
    for (let ms = fromMs; ms < toMs; ms += 3600000) {
      trend.push(trendBucket(new Date(ms).toISOString()));
    }
  }

  function collect(entries: LedgerEntry[], bucket: ReturnType<typeof trendBucket>) {
    for (const entry of entries) {
      if (entry.totT <= 0) continue;
      const tool = displayTool(entry.tool);
      const model = canonicalDisplayModel(entry.model);
      const tmKey = `${tool}\u0000${model}`;
      let tm = byTMMap.get(tmKey);
      if (!tm) {
        tm = { tool, model, agg: emptyAgg() };
        byTMMap.set(tmKey, tm);
      }
      const cost = calcEntryCost(state, entry, model);
      addToAgg(totalAgg, entry, cost);
      addToAgg(bucketFor(byToolMap, tool), entry, cost);
      addToAgg(bucketFor(byModelMap, model), entry, cost);
      addToAgg(tm.agg, entry, cost);
      addToAgg(bucket.total, entry, cost);
      addToAgg(bucketFor(bucket.tools, tool), entry, cost);
      addToAgg(bucketFor(bucket.models, model), entry, cost);
      if (!cost.priced) {
        unpricedMap.set(entry.model, (unpricedMap.get(entry.model) ?? 0) + entry.totT);
      }
    }
  }

  for (const day of days) {
    if (!hourly || !day.hours) {
      const bucket = trendBucket(day.dateKey);
      trend.push(bucket);
      collect(day.entries, bucket);
      continue;
    }
    for (const [j, { ms, entries }] of day.hours.entries()) {
      if (ms < fromMs || ms >= toMs) continue;
      // A two-day custom trend pairs adjacent hours while activity stays hourly.
      if (!bounds?.rolling && j % days.length === 0) trend.push(trendBucket(new Date(ms).toISOString()));
      const index = bounds?.rolling ? Math.floor((ms - fromMs) / 3600000) : trend.length - 1;
      collect(entries, trend[index]);
    }
  }

  const byTool = rankedBreakdown(byToolMap);
  const byModel = rankedBreakdown(byModelMap);
  const buckets = totalAgg.totT > 0 ? trend : [];
  const timeseries: TimeseriesPoint[] = buckets.map(({ timestamp, total }) => ({
    timestamp,
    input_tokens: total.inT,
    output_tokens: total.outT,
    cache_read_tokens: total.crT,
    cache_write_tokens: total.cwT,
    total_tokens: total.totT,
    cost_usd: total.totalC,
    input_cost_usd: total.inC,
    output_cost_usd: total.outC,
    cache_read_cost_usd: total.crC,
    cache_write_cost_usd: total.cwC,
    cost_unavailable: costFlags(total).cost_unavailable,
  }));

  const durationHours = (toMs - fromMs) / 3600000;
  const hitDenom = totalAgg.crT + totalAgg.inT + totalAgg.cwT;
  const activeDevices = devices.filter((d) => d.online && !d.disabled).length;
  const kpi = {
    total_tokens: totalAgg.totT,
    input_tokens: totalAgg.inT,
    output_tokens: totalAgg.outT,
    cache_read_tokens: totalAgg.crT,
    cache_write_tokens: totalAgg.cwT,
    total_cost_usd: totalAgg.totalC,
    input_cost_usd: totalAgg.inC,
    output_cost_usd: totalAgg.outC,
    cache_read_cost_usd: totalAgg.crC,
    cache_write_cost_usd: totalAgg.cwC,
    ...costFlags(totalAgg),
    record_count: totalAgg.rec,
    active_devices: activeDevices,
    cache_hit_rate: hitDenom > 0 ? totalAgg.crT / hitDenom : 0,
    cache_savings_usd: totalAgg.savC,
    burn_rate_tokens_per_hour: Math.round(totalAgg.totT / Math.max(1, durationHours)),
  };

  const byToolModel: ToolModelBreakdown[] = [...byTMMap.values()]
    .map(({ tool, model, agg }) => ({
      tool,
      model,
      input_tokens: agg.inT,
      output_tokens: agg.outT,
      cache_read_tokens: agg.crT,
      cache_write_tokens: agg.cwT,
      total_tokens: agg.totT,
      cost_usd: agg.totalC,
      input_cost_usd: agg.inC,
      output_cost_usd: agg.outC,
      cache_read_cost_usd: agg.crC,
      cache_write_cost_usd: agg.cwC,
      ...costFlags(agg),
      cache_savings_usd: agg.savC,
      record_count: agg.rec,
    }))
    .sort((a, b) => b.total_tokens - a.total_tokens || compareKeys(a.tool, b.tool) || compareKeys(a.model, b.model));

  const coverage = {
    reported_tokens: 0,
    estimated_tokens: totalAgg.pricedT,
    unpriced_tokens: totalAgg.unpricedT,
    archived_tokens: 0,
    coverage_rate: totalAgg.totT > 0 ? totalAgg.pricedT / totalAgg.totT : null,
    unpriced_models: [...unpricedMap.entries()]
      .map(([model, total_tokens]) => ({ model, total_tokens }))
      .sort((a, b) => b.total_tokens - a.total_tokens || compareKeys(a.model, b.model)),
  };

  return {
    kpi,
    timeseries,
    tool_timeseries: dimensionSeries(byTool, buckets, 'tools'),
    model_timeseries: dimensionSeries(byModel, buckets, 'models'),
    by_tool: byTool,
    by_model: byModel,
    by_tool_model: byToolModel,
    pricing_coverage: coverage,
    period: {
      from: periodFrom,
      to: periodTo,
      tz,
      bucket: (hourly ? 'hour' : 'day') as 'hour' | 'day',
      approximate: false,
    },
  };
}

function buildAnalytics(
  seed: DemoState, params: URLSearchParams, isAuthed: boolean, groupNames: string[]
): AnalyticsResponse {
  const range = params.get('range') || '30d';
  const tz = params.get('tz') || 'Asia/Shanghai';
  const state = inQueryCalendar(seed, tz);
  const { dayRecords, devices, demoUser } = state;
  const teamGroup = isAuthed ? trimDimensionValue(demoUser.team_group ?? '') : '';
  const groupOptions = new Set(devices.map((d) => trimDimensionValue(d.group_name ?? '')).filter(Boolean));
  if (teamGroup) groupOptions.add(teamGroup);
  const groups = literalPattern(groupNames);
  // The demo has one owner. A match on their visible team includes all devices.
  const deviceGroupFilter = teamGroup && groups?.test(teamGroup) ? null : groups;
  const window = selectDayRange(state, range, params, tz);
  const endIdx = Math.max(0, Math.min(dayRecords.length, window.endIdx));
  const startIdx = Math.max(0, Math.min(endIdx, window.startIdx));
  const compare = params.get('compare') === 'previous' && isAuthed;
  const prevStart = window.previousStartIdx ?? Math.max(0, startIdx - Math.max(1, endIdx - startIdx));
  const hourlyStartIdx = window.hourly ? (compare ? prevStart : startIdx) : endIdx;
  const { ledger, hasDeviceFilter, by_project, activity, rollingDevices, sessions } = buildProjectLedger(
    state, params, startIdx, endIdx, hourlyStartIdx, tz, deviceGroupFilter, range === '24h' ? window.bounds : undefined
  );
  const cur = aggregateWindow(ledger, startIdx, endIdx, window.hourly, tz, window.bounds);

  let previous: AnalyticsPrevious | undefined;
  if (compare) {
    const prevEnd = window.previousEndIdx ?? startIdx;
    if (prevEnd > prevStart || ((range === 'custom' || range === '24h') && window.previousBounds)) {
      const prev = aggregateWindow(ledger, prevStart, prevEnd, window.hourly, tz, window.previousBounds);
      previous = {
        period: prev.period,
        kpi: prev.kpi,
        timeseries: prev.timeseries,
        available: prevEnd > prevStart,
        pricing_coverage: prev.pricing_coverage,
      };
    }
  }

  const heatmap = ledger.dayRecords.slice(-365).map((day) => {
    const a = emptyAgg();
    for (const e of day.entries) {
      addToAgg(a, e, calcEntryCost(state, e));
    }
    return {
      date: day.dateKey,
      total_tokens: a.totT,
      cost_usd: a.totalC,
      record_count: a.rec,
    };
  });

  const by_device = buildDeviceSummaries(ledger, startIdx, endIdx, isAuthed, rollingDevices?.filtered);
  const allDevices = buildDeviceSummaries(state, startIdx, endIdx, isAuthed, rollingDevices?.all);
  const { by_session, unidentified, bounds } = sessions.breakdown();

  const by_owner = [
    {
      owner_id: demoUser.id,
      owner_name: demoUser.name ?? 'Alex',
      ...(isAuthed ? { email: demoUser.email, team_group: demoUser.team_group } : {}),
      device_count: ledger.devices.length,
      online_devices: cur.kpi.active_devices,
      input_tokens: cur.kpi.input_tokens,
      output_tokens: cur.kpi.output_tokens,
      cache_read_tokens: cur.kpi.cache_read_tokens,
      cache_write_tokens: cur.kpi.cache_write_tokens,
      total_tokens: cur.kpi.total_tokens,
      cost_usd: cur.kpi.total_cost_usd,
      cache_savings_usd: cur.kpi.cache_savings_usd,
      record_count: cur.kpi.record_count,
    },
  ];

  return {
    period: cur.period,
    ...(previous ? { previous } : {}),
    kpi: cur.kpi,
    timeseries: cur.timeseries,
    tool_timeseries: cur.tool_timeseries,
    model_timeseries: cur.model_timeseries,
    by_tool: cur.by_tool,
    by_model: cur.by_model,
    by_tool_model: cur.by_tool_model,
    ...(!hasDeviceFilter || ledger.devices.length ? { by_owner } : {}),
    by_project,
    by_session,
    ...(isAuthed
      ? {
          detail: {
            ...bounds,
            archived: false,
            projects_truncated: false,
            sessions_truncated: false,
            unidentified_session_tokens: unidentified,
          },
          pricing_coverage: cur.pricing_coverage,
        }
      : {}),
    by_device,
    heatmap,
    activity_rhythm: cur.kpi.total_tokens ? activityRhythm(activity) : [],
    filters: {
      tools: [...new Set(STREAMS.map((s) => displayTool(s.tool)))].sort(compareKeys),
      models: [...new Set(STREAMS.map((s) => canonicalDisplayModel(s.model)))].sort(compareKeys),
      devices: allDevices,
      groups: [...groupOptions].sort(compareKeys),
      tags: [...new Set(devices.flatMap((d) => d.tags))],
      owners: [
        {
          id: demoUser.id,
          label: demoUser.name,
          name: demoUser.name,
          ...(isAuthed ? { email: demoUser.email, team_group: demoUser.team_group } : {}),
        },
      ],
    },
  };
}

export function computeBudgetStatuses(state: DemoState): BudgetStatus[] {
  const { budgetsState, todayStart } = state;
  const now = new Date();
  return budgetsState
    .filter((b) => b.enabled)
    .map((b) => {
      const rangeName = b.period === 'day' ? 'today' : b.period === 'week' ? 'this_week' : 'this_month';
      const tz = b.tz || 'Asia/Shanghai';
      const calendar = inQueryCalendar(state, tz);
      const { startIdx, endIdx } = selectDayRange(calendar, rangeName, new URLSearchParams(), tz);
      // Budget checks only consume whole-day totals.
      const agg = aggregateWindow(calendar, startIdx, endIdx, false, tz);
      const used = b.metric === 'cost' ? Number(agg.kpi.total_cost_usd.toFixed(2)) : agg.kpi.total_tokens;
      const ratio = b.limit > 0 ? used / b.limit : 0;

      let pStart = new Date(todayStart);
      let pEnd = new Date(todayStart.getTime() + 86400000);
      if (b.period === 'week') {
        const wd = (now.getDay() + 6) % 7;
        pStart = new Date(todayStart.getTime() - wd * 86400000);
        pEnd = new Date(pStart.getTime() + 7 * 86400000);
      } else if (b.period === 'month') {
        pStart = new Date(now.getFullYear(), now.getMonth(), 1);
        pEnd = new Date(now.getFullYear(), now.getMonth() + 1, 1);
      }
      return {
        budget_id: b.id,
        name: b.name,
        scope: b.scope,
        team_group: b.team_group,
        metric: b.metric,
        period: b.period,
        limit: b.limit,
        used,
        ratio,
        period_start: pStart.toISOString(),
        period_end: pEnd.toISOString(),
        approximate: false,
      };
    });
}

export function renderDemoCardSvg(state: DemoState, params: URLSearchParams): string {
  const { dayRecords } = state;
  const range = params.get('range') || 'all';
  const allWin = aggregateWindow(state, 0, dayRecords.length, false, 'Asia/Shanghai');
  const pickWin =
    range === '30d'
      ? aggregateWindow(state, dayRecords.length - 30, dayRecords.length, false, 'Asia/Shanghai')
      : range === '365d'
        ? aggregateWindow(state, dayRecords.length - 365, dayRecords.length, false, 'Asia/Shanghai')
        : allWin;

  const last365 = dayRecords.slice(-365);
  const days = last365.map((d) => d.entries.reduce((s, e) => s + e.totT, 0));
  let activeDays = 0;
  let curStreak = 0;
  let maxStreak = 0;
  let run = 0;
  for (const v of days) {
    if (v > 0) {
      activeDays++;
      run++;
      if (run > maxStreak) maxStreak = run;
    } else {
      run = 0;
    }
  }
  for (let i = days.length - 1; i >= 0; i--) {
    if (days[i] > 0) curStreak++;
    else if (i < days.length - 1) break;
  }

  const rawTheme = params.get('theme');
  const theme = rawTheme === 'light' || rawTheme === 'dark' ? rawTheme : 'auto';
  const endDate = last365[last365.length - 1].date;

  return renderDemoProfileCardSvg(
    {
      kind: params.get('kind') || 'overview',
      locale: params.get('locale') === 'en' ? 'en' : 'zh',
      theme,
      skin: params.get('skin') || 'default',
      accent: params.get('accent') || '',
      compact: params.get('compact') === '1',
      hideBorder: params.get('hide_border') === '1',
      transparentBg: params.get('bg') === 'transparent',
      showCost: params.get('show_cost') === '1',
      range,
      metric: params.get('metric') || 'tokens',
    },
    {
      firstDay: last365[0].date,
      days,
      totalTokens: allWin.kpi.total_tokens,
      inputTokens: allWin.kpi.input_tokens,
      outputTokens: allWin.kpi.output_tokens,
      cacheReadTokens: allWin.kpi.cache_read_tokens,
      cacheWriteTokens: allWin.kpi.cache_write_tokens,
      totalCostUSD: allWin.kpi.total_cost_usd,
      activeDays,
      currentStreak: curStreak,
      longestStreak: maxStreak,
    },
    {
      endDate,
      totalTokens: pickWin.kpi.total_tokens,
      items: pickWin.by_tool.map((t) => ({ name: t.key, tokens: t.total_tokens })),
    },
    {
      endDate,
      totalTokens: pickWin.kpi.total_tokens,
      items: pickWin.by_model.map((m) => ({ name: m.key, tokens: m.total_tokens })),
    }
  );
}

export function handleAnalyticsRequest(
  state: DemoState,
  pathname: string,
  params: URLSearchParams,
  isAuthed: boolean
): Response | null {
  if (pathname !== '/api/tokenpulse/analytics' && pathname !== '/api/tokenpulse/analytics/export') {
    return null;
  }

  if (!isAuthed) {
    const restrictedRange = ['today', 'yesterday', 'this_week', 'last_week', 'this_month', 'last_month', 'custom'].includes(
      params.get('range') || ''
    );
    if (restrictedRange || params.get('compare') || params.has('project') || params.has('session')) {
      return jsonResp({ message: 'Authentication required.' }, 401);
    }
  }

  const groups = parseGroupParams(params.getAll('group'));
  if (!groups) return jsonResp({ message: 'Invalid group filter.' }, 400);
  const data = buildAnalytics(state, params, isAuthed, groups);
  if (pathname === '/api/tokenpulse/analytics' || params.get('format') === 'json') return jsonResp(data);
  const lines = ['date,input_tokens,output_tokens,cache_read_tokens,cache_write_tokens,total_tokens,cost_usd'];
  for (const pt of data.timeseries) {
    lines.push(
      `${pt.timestamp.slice(0, 10)},${pt.input_tokens},${pt.output_tokens},${pt.cache_read_tokens},${pt.cache_write_tokens},${pt.total_tokens},${pt.cost_usd.toFixed(4)}`
    );
  }
  return new Response(lines.join('\n'), { headers: { 'Content-Type': 'text/csv; charset=utf-8' } });
}
