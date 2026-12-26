import type {
  ActivitySlot,
  AnalyticsPrevious,
  AnalyticsResponse,
  BudgetStatus,
  DeviceSummary,
  TimeseriesPoint,
  ToolModelBreakdown,
} from '@/types/api';
import {
  aggToBreakdown,
  dateSeed,
  emptyAgg,
  HOUR_WEIGHTS,
  jsonResp,
  mulberry32,
  PROJECTS,
  STREAMS,
  type AggBucket,
  type DemoState,
  type LedgerEntry,
} from './mockSeed';
import { renderDemoProfileCardSvg } from './profileCardSvg';

function calcEntryCost(state: DemoState, e: LedgerEntry) {
  const rate = state.pricingState.get(e.model);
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

function selectDayRange(state: DemoState, range: string, params: URLSearchParams) {
  const { dayRecords } = state;
  const len = dayRecords.length;
  const todayIsoWd = (new Date().getDay() + 6) % 7;
  const dayOfMonth = new Date().getDate();
  switch (range) {
    case '24h':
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
      const end = Math.max(1, len - (todayIsoWd + 1));
      return { startIdx: Math.max(0, end - 7), endIdx: end, hourly: false };
    }
    case 'this_month':
      return { startIdx: Math.max(0, len - dayOfMonth), endIdx: len, hourly: false };
    case 'last_month': {
      const end = Math.max(1, len - dayOfMonth);
      return { startIdx: Math.max(0, end - 30), endIdx: end, hourly: false };
    }
    case 'custom': {
      const from = (params.get('from') || '').slice(0, 10);
      const to = (params.get('to') || '').slice(0, 10);
      let s = dayRecords.findIndex((d) => d.dateKey >= from);
      if (s < 0) s = len - 30;
      let e = len;
      for (let i = len - 1; i >= s; i--) {
        if (dayRecords[i].dateKey <= to) {
          e = i + 1;
          break;
        }
      }
      if (e <= s) return { startIdx: len - 30, endIdx: len, hourly: false };
      return { startIdx: s, endIdx: e, hourly: e - s <= 2 };
    }
    default:
      return { startIdx: len - 30, endIdx: len, hourly: false };
  }
}

function buildEntryFilter(state: DemoState, params: URLSearchParams) {
  const split = (k: string) => {
    const v = params.get(k);
    return v ? v.split(',').map((s) => s.trim()).filter(Boolean) : [];
  };
  const tools = split('tool');
  const models = split('model');
  const devFilters = split('device');
  const groups = split('group');
  const tags = split('tag');
  const projects = split('project');
  const devMap = new Map(state.devices.map((d) => [d.id, d]));

  let projectScale = 1.0;
  let projectTools: Set<string> | null = null;
  if (projects.length) {
    const matched = PROJECTS.filter((p) => projects.includes(p.hash));
    if (matched.length) {
      projectScale = matched.reduce((s, p) => s + p.share, 0);
      projectTools = new Set(matched.flatMap((p) => p.tools));
    } else {
      projectScale = 0;
    }
  }

  const matches = (e: LedgerEntry): boolean => {
    if (tools.length && !tools.includes(e.tool)) return false;
    if (models.length && !models.includes(e.model)) return false;
    const dev = devMap.get(e.device);
    if (devFilters.length && !devFilters.includes(e.device) && !(dev && devFilters.includes(dev.name))) return false;
    if (groups.length && (!dev || !groups.includes(dev.group_name))) return false;
    if (tags.length && (!dev || !dev.tags.some((t) => tags.includes(t)))) return false;
    if (projectTools && !projectTools.has(e.tool)) return false;
    return true;
  };

  return { matches, scale: projectScale };
}

function scaleEntry(e: LedgerEntry, scale: number): LedgerEntry {
  if (scale >= 0.9999) return e;
  if (scale <= 0) return { ...e, inT: 0, outT: 0, crT: 0, cwT: 0, totT: 0, rec: 0 };
  const inT = Math.round(e.inT * scale);
  const outT = Math.round(e.outT * scale);
  const cwT = Math.round(e.cwT * scale);
  const totT = Math.round(e.totT * scale);
  const crT = Math.max(0, totT - inT - outT - cwT);
  return { ...e, inT, outT, crT, cwT, totT, rec: Math.max(1, Math.round(e.rec * scale)) };
}

function buildDeviceSummaries(
  state: DemoState,
  startIdx: number,
  endIdx: number,
  filter: { matches: (e: LedgerEntry) => boolean; scale: number },
  isAuthed: boolean
): DeviceSummary[] {
  const { dayRecords, devices, demoUser } = state;
  const now = Date.now();
  const todayDay = dayRecords[dayRecords.length - 1];
  const devTotals = new Map(devices.map((d) => [d.id, emptyAgg()]));
  const devToday = new Map(devices.map((d) => [d.id, emptyAgg()]));

  for (let i = startIdx; i < endIdx; i++) {
    for (const raw of dayRecords[i].entries) {
      if (!filter.matches(raw)) continue;
      const e = scaleEntry(raw, filter.scale);
      const agg = devTotals.get(e.device);
      if (agg) addToAgg(agg, e, calcEntryCost(state, e));
    }
  }
  for (const raw of todayDay.entries) {
    if (!filter.matches(raw)) continue;
    const e = scaleEntry(raw, filter.scale);
    const agg = devToday.get(e.device);
    if (agg) addToAgg(agg, e, calcEntryCost(state, e));
  }

  return devices.map((d) => {
    const agg = devTotals.get(d.id) ?? emptyAgg();
    const tAgg = devToday.get(d.id) ?? emptyAgg();
    const rng = mulberry32(dateSeed(todayDay.dateKey) + d.id.length * 193);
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
      cost_unavailable: agg.pricedT === 0 && agg.unpricedT > 0,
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

function aggregateWindow(
  state: DemoState,
  startIdx: number,
  endIdx: number,
  hourly: boolean,
  filter: { matches: (e: LedgerEntry) => boolean; scale: number },
  tz: string
) {
  const { dayRecords, devices, todayStart } = state;
  const totalAgg = emptyAgg();
  const byToolMap = new Map<string, AggBucket>();
  const byModelMap = new Map<string, AggBucket>();
  const byTMMap = new Map<string, { tool: string; model: string; agg: AggBucket }>();
  const unpricedMap = new Map<string, number>();
  const dayAggs: Array<{ date: Date; dateKey: string; isoWeekday: number; agg: AggBucket }> = [];
  const dayToolMap: Array<Map<string, { tok: number; cost: number }>> = [];
  const dayModelMap: Array<Map<string, { tok: number; cost: number }>> = [];

  for (let i = startIdx; i < endIdx; i++) {
    const day = dayRecords[i];
    const dAgg = emptyAgg();
    const dTools = new Map<string, { tok: number; cost: number }>();
    const dModels = new Map<string, { tok: number; cost: number }>();

    for (const raw of day.entries) {
      if (!filter.matches(raw)) continue;
      const e = scaleEntry(raw, filter.scale);
      if (e.totT <= 0) continue;
      const c = calcEntryCost(state, e);

      addToAgg(totalAgg, e, c);
      addToAgg(dAgg, e, c);

      let tBucket = byToolMap.get(e.tool);
      if (!tBucket) {
        tBucket = emptyAgg();
        byToolMap.set(e.tool, tBucket);
      }
      addToAgg(tBucket, e, c);

      let mBucket = byModelMap.get(e.model);
      if (!mBucket) {
        mBucket = emptyAgg();
        byModelMap.set(e.model, mBucket);
      }
      addToAgg(mBucket, e, c);

      const tmKey = `${e.tool}\u0000${e.model}`;
      let tmEntry = byTMMap.get(tmKey);
      if (!tmEntry) {
        tmEntry = { tool: e.tool, model: e.model, agg: emptyAgg() };
        byTMMap.set(tmKey, tmEntry);
      }
      addToAgg(tmEntry.agg, e, c);

      if (!c.priced) {
        unpricedMap.set(e.model, (unpricedMap.get(e.model) ?? 0) + e.totT);
      }

      const dt = dTools.get(e.tool) ?? { tok: 0, cost: 0 };
      dt.tok += e.totT;
      dt.cost += c.totalC;
      dTools.set(e.tool, dt);

      const dm = dModels.get(e.model) ?? { tok: 0, cost: 0 };
      dm.tok += e.totT;
      dm.cost += c.totalC;
      dModels.set(e.model, dm);
    }

    dayAggs.push({ date: day.date, dateKey: day.dateKey, isoWeekday: day.isoWeekday, agg: dAgg });
    dayToolMap.push(dTools);
    dayModelMap.push(dModels);
  }

  const byTool = [...byToolMap.entries()].map(([k, a]) => aggToBreakdown(k, a)).sort((a, b) => b.total_tokens - a.total_tokens);
  const byModel = [...byModelMap.entries()].map(([k, a]) => aggToBreakdown(k, a)).sort((a, b) => b.total_tokens - a.total_tokens);
  const topTools = byTool.slice(0, 6).map((x) => x.key);
  const topModels = byModel.slice(0, 6).map((x) => x.key);

  const timeseries: TimeseriesPoint[] = [];
  const toolSeriesPoints = new Map<string, Array<{ timestamp: string; total_tokens: number; cost_usd: number }>>(
    topTools.map((k) => [k, []])
  );
  const modelSeriesPoints = new Map<string, Array<{ timestamp: string; total_tokens: number; cost_usd: number }>>(
    topModels.map((k) => [k, []])
  );

  let periodFrom: string;
  let periodTo: string;

  if (hourly) {
    const refDay = dayAggs[dayAggs.length - 1];
    const curHour = new Date();
    curHour.setMinutes(0, 0, 0);
    const rng = mulberry32(dateSeed(refDay ? refDay.dateKey : '2026-12-23') + 9091);
    const slots: Array<{ ts: Date; w: number }> = [];
    let wSum = 0;
    for (let h = 0; h < 24; h++) {
      const ts = new Date(curHour.getTime() - (23 - h) * 3600000);
      const w = HOUR_WEIGHTS[ts.getHours()] * (0.45 + rng() * 1.1);
      wSum += w;
      slots.push({ ts, w });
    }
    periodFrom = slots[0].ts.toISOString();
    periodTo = new Date(slots[slots.length - 1].ts.getTime() + 3600000).toISOString();

    const base = refDay ? refDay.agg : emptyAgg();
    for (const sl of slots) {
      const frac = wSum > 0 ? sl.w / wSum : 1 / 24;
      const inT = Math.round(base.inT * frac);
      const outT = Math.round(base.outT * frac);
      const cwT = Math.round(base.cwT * frac);
      const totT = Math.round(base.totT * frac);
      const crT = Math.max(0, totT - inT - outT - cwT);
      const tsIso = sl.ts.toISOString();
      timeseries.push({
        timestamp: tsIso,
        input_tokens: inT,
        output_tokens: outT,
        cache_read_tokens: crT,
        cache_write_tokens: cwT,
        total_tokens: totT,
        cost_usd: base.totalC * frac,
        input_cost_usd: base.inC * frac,
        output_cost_usd: base.outC * frac,
        cache_read_cost_usd: base.crC * frac,
        cache_write_cost_usd: base.cwC * frac,
      });
      for (const tk of topTools) {
        const a = byToolMap.get(tk) ?? emptyAgg();
        const j = 0.65 + rng() * 0.7;
        toolSeriesPoints.get(tk)?.push({ timestamp: tsIso, total_tokens: Math.round(a.totT * frac * j), cost_usd: a.totalC * frac * j });
      }
      for (const mk of topModels) {
        const a = byModelMap.get(mk) ?? emptyAgg();
        const j = 0.65 + rng() * 0.7;
        modelSeriesPoints.get(mk)?.push({ timestamp: tsIso, total_tokens: Math.round(a.totT * frac * j), cost_usd: a.totalC * frac * j });
      }
    }
  } else {
    const firstDay = dayAggs[0];
    const lastDay = dayAggs[dayAggs.length - 1];
    periodFrom = firstDay ? firstDay.date.toISOString() : todayStart.toISOString();
    periodTo = lastDay ? new Date(lastDay.date.getTime() + 86400000).toISOString() : new Date().toISOString();

    for (let idx = 0; idx < dayAggs.length; idx++) {
      const { dateKey, agg } = dayAggs[idx];
      timeseries.push({
        timestamp: dateKey,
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
      });
      const dtMap = dayToolMap[idx];
      for (const tk of topTools) {
        const v = dtMap.get(tk) ?? { tok: 0, cost: 0 };
        toolSeriesPoints.get(tk)?.push({ timestamp: dateKey, total_tokens: v.tok, cost_usd: v.cost });
      }
      const dmMap = dayModelMap[idx];
      for (const mk of topModels) {
        const v = dmMap.get(mk) ?? { tok: 0, cost: 0 };
        modelSeriesPoints.get(mk)?.push({ timestamp: dateKey, total_tokens: v.tok, cost_usd: v.cost });
      }
    }
  }

  const dayCount = Math.max(1, endIdx - startIdx);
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
    cost_unavailable: totalAgg.totalC === 0 && totalAgg.unpricedT > 0,
    partial_cost: totalAgg.totalC > 0 && totalAgg.unpricedT > 0,
    record_count: totalAgg.rec,
    active_devices: activeDevices,
    cache_hit_rate: hitDenom > 0 ? totalAgg.crT / hitDenom : 0,
    cache_savings_usd: totalAgg.savC,
    burn_rate_tokens_per_hour: Math.round(totalAgg.totT / Math.max(1, dayCount * 24)),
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
      cost_unavailable: agg.pricedT === 0 && agg.unpricedT > 0,
      partial_cost: agg.pricedT > 0 && agg.unpricedT > 0,
      cache_savings_usd: agg.savC,
      record_count: agg.rec,
    }))
    .sort((a, b) => b.total_tokens - a.total_tokens);

  const coverage = {
    reported_tokens: 0,
    estimated_tokens: totalAgg.pricedT,
    unpriced_tokens: totalAgg.unpricedT,
    archived_tokens: 0,
    coverage_rate: totalAgg.totT > 0 ? totalAgg.pricedT / totalAgg.totT : 1,
    unpriced_models: [...unpricedMap.entries()]
      .map(([model, total_tokens]) => ({ model, total_tokens }))
      .sort((a, b) => b.total_tokens - a.total_tokens),
  };

  const wdTotals = Array.from({ length: 7 }, () => ({ tok: 0, cost: 0, rec: 0 }));
  for (const da of dayAggs) {
    wdTotals[da.isoWeekday].tok += da.agg.totT;
    wdTotals[da.isoWeekday].cost += da.agg.totalC;
    wdTotals[da.isoWeekday].rec += da.agg.rec;
  }
  const rhythmRng = mulberry32(dateSeed(dayAggs[dayAggs.length - 1]?.dateKey || '2026-12-23') + 3313 + byTool.length * 17);
  const activity_rhythm: ActivitySlot[] = [];
  for (let wd = 0; wd < 7; wd++) {
    const rawH = HOUR_WEIGHTS.map((w, h) => {
      const weekendShift = wd >= 5 && h >= 10 && h <= 16 ? 1.15 : 1.0;
      const lateNight = (wd === 4 || wd === 5) && h >= 22 ? 1.25 : 1.0;
      return w * weekendShift * lateNight * (0.65 + rhythmRng() * 0.72);
    });
    const hSum = rawH.reduce((a, b) => a + b, 0) || 1;
    for (let h = 0; h < 24; h++) {
      const frac = rawH[h] / hSum;
      activity_rhythm.push({
        weekday: wd,
        hour: h,
        total_tokens: Math.round(wdTotals[wd].tok * frac),
        cost_usd: wdTotals[wd].cost * frac,
        record_count: Math.round(wdTotals[wd].rec * frac),
      });
    }
  }

  return {
    kpi,
    timeseries,
    tool_timeseries: topTools.map((k) => ({ key: k, points: toolSeriesPoints.get(k) ?? [] })),
    model_timeseries: topModels.map((k) => ({ key: k, points: modelSeriesPoints.get(k) ?? [] })),
    by_tool: byTool,
    by_model: byModel,
    by_tool_model: byToolModel,
    activity_rhythm,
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

function buildAnalytics(state: DemoState, params: URLSearchParams, isAuthed: boolean): AnalyticsResponse {
  const { dayRecords, devices, demoUser } = state;
  const range = params.get('range') || '30d';
  const tz = params.get('tz') || 'Asia/Shanghai';
  const { startIdx, endIdx, hourly } = selectDayRange(state, range, params);
  const filter = buildEntryFilter(state, params);
  const cur = aggregateWindow(state, startIdx, endIdx, hourly, filter, tz);

  let previous: AnalyticsPrevious | undefined;
  if (params.get('compare') === 'previous' && isAuthed) {
    const span = Math.max(1, endIdx - startIdx);
    const prevEnd = startIdx;
    const prevStart = Math.max(0, prevEnd - span);
    if (prevEnd > prevStart) {
      const prev = aggregateWindow(state, prevStart, prevEnd, hourly, filter, tz);
      previous = {
        period: prev.period,
        kpi: prev.kpi,
        timeseries: prev.timeseries,
        available: true,
        pricing_coverage: prev.pricing_coverage,
      };
    }
  }

  const heatmap = dayRecords.slice(-365).map((day) => {
    const a = emptyAgg();
    for (const raw of day.entries) {
      if (!filter.matches(raw)) continue;
      const e = scaleEntry(raw, filter.scale);
      addToAgg(a, e, calcEntryCost(state, e));
    }
    return {
      date: day.dateKey,
      total_tokens: a.totT,
      cost_usd: a.totalC,
      record_count: a.rec,
    };
  });

  const by_project = PROJECTS.map((p) => {
    const pAgg = emptyAgg();
    for (const tm of cur.by_tool_model) {
      if (!p.tools.includes(tm.tool)) continue;
      const w = p.share / Math.max(0.25, p.tools.length * 0.28);
      const frac = Math.min(0.65, w);
      pAgg.inT += Math.round(tm.input_tokens * frac);
      pAgg.outT += Math.round(tm.output_tokens * frac);
      pAgg.crT += Math.round(tm.cache_read_tokens * frac);
      pAgg.cwT += Math.round(tm.cache_write_tokens * frac);
      pAgg.totT += Math.round(tm.total_tokens * frac);
      pAgg.totalC += tm.cost_usd * frac;
      pAgg.savC += (tm.cache_savings_usd ?? 0) * frac;
      pAgg.rec += Math.round(tm.record_count * frac);
      if (!tm.cost_unavailable) pAgg.pricedT += Math.round(tm.total_tokens * frac);
    }
    return aggToBreakdown(p.hash, pAgg);
  });
  const pSum = by_project.reduce((s, p) => s + p.total_tokens, 0) || 1;
  const pNorm = cur.kpi.total_tokens / pSum;
  for (const p of by_project) {
    p.input_tokens = Math.round(p.input_tokens * pNorm);
    p.output_tokens = Math.round(p.output_tokens * pNorm);
    p.cache_write_tokens = Math.round(p.cache_write_tokens * pNorm);
    p.total_tokens = Math.round(p.total_tokens * pNorm);
    p.cache_read_tokens = Math.max(0, p.total_tokens - p.input_tokens - p.output_tokens - p.cache_write_tokens);
    p.cost_usd = p.cost_usd * pNorm;
    p.cache_savings_usd = (p.cache_savings_usd ?? 0) * pNorm;
    p.record_count = Math.max(1, Math.round(p.record_count * pNorm));
  }
  by_project.sort((a, b) => b.total_tokens - a.total_tokens);

  const spanDays = Math.max(1, endIdx - startIdx);
  const topDevs = devices.filter((d) => d.online);
  const sessionHashes = [
    '9a4f2c81b3e07d56', '3e7d1a50c8b49f21', 'b81c4e93a0d62f78', '5d20f9a7e1c38b44',
    'f46b8d12c7a53e90', '1c9e7b34d2f80a65', '6e3a5c09f1b48d72', 'a08d2f65e4c19b37',
  ];
  const by_session = sessionHashes
    .map((key, idx) => {
      const dev = topDevs[idx % topDevs.length] ?? devices[0];
      const tool = cur.by_tool[idx % Math.max(1, cur.by_tool.length)]?.key ?? dev.tools[0];
      const share = Math.max(0.025, 0.11 - idx * 0.011);
      const tok = Math.round(cur.kpi.total_tokens * share);
      const avgRec = tool === 'antigravity' ? 165000 : tool === 'opencode' ? 185000 : 115000;
      const endOffsetHr = idx * Math.max(1, Math.round(Math.min(spanDays, 14) * 3.2));
      const durMin = 35 + ((idx * 29) % 140);
      const lastAt = new Date(Date.now() - endOffsetHr * 3600000);
      const firstAt = new Date(lastAt.getTime() - durMin * 60000);
      return {
        key,
        device_id: dev.id,
        tool,
        total_tokens: tok,
        record_count: Math.max(2, Math.round(tok / avgRec)),
        first_at: firstAt.toISOString(),
        last_at: lastAt.toISOString(),
      };
    })
    .filter((s) => s.total_tokens > 0);

  const by_device = buildDeviceSummaries(state, startIdx, endIdx, filter, isAuthed);
  const allDevices = buildDeviceSummaries(state, startIdx, endIdx, { matches: () => true, scale: 1 }, isAuthed);

  const by_owner = [
    {
      owner_id: demoUser.id,
      owner_name: demoUser.name ?? 'Alex',
      ...(isAuthed ? { email: demoUser.email, team_group: demoUser.team_group } : {}),
      device_count: devices.length,
      online_devices: devices.filter((d) => d.online).length,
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
    by_owner,
    by_project,
    by_session,
    ...(isAuthed
      ? {
          detail: {
            first_at: dayRecords[0].date.toISOString(),
            last_at: new Date().toISOString(),
            archived: false,
            projects_truncated: false,
            sessions_truncated: false,
            unidentified_session_tokens: Math.round(cur.kpi.total_tokens * 0.018),
          },
          pricing_coverage: cur.pricing_coverage,
        }
      : {}),
    by_device,
    heatmap,
    activity_rhythm: cur.activity_rhythm,
    filters: {
      tools: [...new Set(STREAMS.map((s) => s.tool))],
      models: [...new Set(STREAMS.map((s) => s.model))],
      devices: allDevices,
      groups: [...new Set(devices.map((d) => d.group_name))],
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
  const noFilter = { matches: () => true, scale: 1 };
  const now = new Date();
  return budgetsState
    .filter((b) => b.enabled)
    .map((b) => {
      const rangeName = b.period === 'day' ? 'today' : b.period === 'week' ? 'this_week' : 'this_month';
      const { startIdx, endIdx, hourly } = selectDayRange(state, rangeName, new URLSearchParams());
      const agg = aggregateWindow(state, startIdx, endIdx, hourly, noFilter, b.tz || 'Asia/Shanghai');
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
  const noFilter = { matches: () => true, scale: 1 };
  const range = params.get('range') || 'all';
  const allWin = aggregateWindow(state, 0, dayRecords.length, false, noFilter, 'Asia/Shanghai');
  const pickWin =
    range === '30d'
      ? aggregateWindow(state, dayRecords.length - 30, dayRecords.length, false, noFilter, 'Asia/Shanghai')
      : range === '365d'
        ? aggregateWindow(state, dayRecords.length - 365, dayRecords.length, false, noFilter, 'Asia/Shanghai')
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

  if (pathname === '/api/tokenpulse/analytics') {
    return jsonResp(buildAnalytics(state, params, isAuthed));
  }

  const data = buildAnalytics(state, params, isAuthed);
  if (params.get('format') === 'json') return jsonResp(data);
  const lines = ['date,input_tokens,output_tokens,cache_read_tokens,cache_write_tokens,total_tokens,cost_usd'];
  for (const pt of data.timeseries) {
    lines.push(
      `${pt.timestamp.slice(0, 10)},${pt.input_tokens},${pt.output_tokens},${pt.cache_read_tokens},${pt.cache_write_tokens},${pt.total_tokens},${pt.cost_usd.toFixed(4)}`
    );
  }
  return new Response(lines.join('\n'), { headers: { 'Content-Type': 'text/csv; charset=utf-8' } });
}
