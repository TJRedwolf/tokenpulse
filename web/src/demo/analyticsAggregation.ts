import type { ActivitySlot, BreakdownItem, DimensionSeries, SessionUsage } from '@/types/api';
import { costFlags, emptyAgg, type AggBucket, type LedgerEntry } from './mockSeed';

// Mirror hub/pricing.NormalizeDisplayModel, including its narrower list of display suffixes.
const providerPrefix = /^(?:(?:(?:global|us|eu)\.)?(?:anthropic|openai|google|deepseek|meta)|apac\.anthropic|mistral|cohere|amazon|bedrock|vertex)\.(?=.)/;
const displaySuffix = /(?:[-@](?:\d{8}|\d{4}-\d{2}-\d{2})|-(?:xhigh|high|medium|low|minimal|tiered)|[-:](?:thinking|latest|free))$/;

export function canonicalDisplayModel(raw: string): string {
  let model = raw.trim().toLowerCase();
  // Repeat until the display name is stable, including nested provider prefixes.
  for (;;) {
    const slash = model.lastIndexOf('/');
    const name = slash >= 0 && slash + 1 < model.length ? model.slice(slash + 1) : model;
    const base = name.replace(providerPrefix, '');
    const next = (base.replace(displaySuffix, '') || base).trim();
    if (next === model) return model || 'unknown';
    model = next;
  }
}

export function displayTool(raw: string): string {
  return raw.trim() || 'unknown';
}

export function compareKeys(a: string, b: string): number {
  return a < b ? -1 : a > b ? 1 : 0;
}

// Round cumulative boundaries so each integer component is distributed exactly once.
export function weightedShares(weights: number[]) {
  const total = weights.reduce((sum, w) => sum + w, 0) || 1;
  let cumulative = 0;
  return weights.map((weight) => {
    const from = cumulative / total;
    cumulative += weight;
    const to = cumulative / total;
    return (value: number) => Math.round(value * to) - Math.round(value * from);
  });
}

export function splitEntry(entry: LedgerEntry, shares: ReturnType<typeof weightedShares>): LedgerEntry[] {
  const totals = shares.map((share) => share(entry.totT));
  const records = weightedShares(totals);
  const remaining = [entry.inT, entry.outT, entry.crT, entry.cwT];
  const fractions = [0, 0, 0, 0];
  let left = entry.totT;
  return totals.map((totT, i) => {
    if (!totT) return { ...entry, inT: 0, outT: 0, crT: 0, cwT: 0, totT, rec: 0 };

    // Fill each integer quota from the remaining components by largest remainder.
    // A zero component can never receive a rounding unit.
    const counts = [0, 0, 0, 0];
    let extra = totT;
    for (let j = 0; j < remaining.length; j++) {
      const exact = remaining[j] * totT / left;
      counts[j] = Math.floor(exact);
      extra -= counts[j];
      fractions[j] = counts[j] < remaining[j] ? exact - counts[j] : -1;
    }
    // Scan four components instead of allocating and sorting indexes for every hour.
    // A strict comparison preserves the original component order on ties.
    while (extra > 0) {
      let best = 0;
      for (let j = 1; j < fractions.length; j++) {
        if (fractions[j] > fractions[best]) best = j;
      }
      counts[best]++;
      fractions[best] = -1;
      extra--;
    }
    for (let j = 0; j < counts.length; j++) remaining[j] -= counts[j];
    left -= totT;
    const [inT, outT, crT, cwT] = counts;
    return { ...entry, inT, outT, crT, cwT, totT, rec: records[i](entry.rec) };
  });
}

export function trendBucket(timestamp: string) {
  return {
    timestamp,
    total: emptyAgg(),
    tools: new Map<string, AggBucket>(),
    models: new Map<string, AggBucket>(),
  };
}

export function dimensionSeries(
  ranked: BreakdownItem[],
  buckets: ReturnType<typeof trendBucket>[],
  dimension: 'tools' | 'models'
): DimensionSeries[] {
  const keys = ranked.map((item) => item.key);
  // During folding, a real __other__ key shares the final bucket, even if ranked in the top six.
  const visible = keys.length > 7 ? keys.slice(0, 6).filter((key) => key !== '__other__') : keys;
  const groups = visible.map((key) => [key]);
  if (keys.length > 7) groups.push(keys.filter((key) => !visible.includes(key)));
  return groups.map((members) => ({
    key: members.length > 1 ? '__other__' : members[0],
    points: buckets.map((bucket) => {
      let total_tokens = 0;
      let totalC = 0;
      let unpricedT = 0;
      for (const key of members) {
        const agg = bucket[dimension].get(key);
        if (!agg) continue;
        total_tokens += agg.totT;
        totalC += agg.totalC;
        unpricedT += agg.unpricedT;
      }
      return {
        timestamp: bucket.timestamp,
        total_tokens,
        cost_usd: totalC,
        cost_unavailable: costFlags({ totalC, unpricedT }).cost_unavailable,
      };
    }),
  }));
}

export function activityRhythm(slots: AggBucket[]): ActivitySlot[] {
  return slots.map((slot, i) => ({
    weekday: Math.floor(i / 24),
    hour: i % 24,
    total_tokens: slot.pricedT + slot.unpricedT,
    cost_usd: slot.totalC,
    cost_unavailable: costFlags(slot).cost_unavailable,
    record_count: slot.rec,
  }));
}

interface SessionGroup {
  tool: string;
  device: string;
  tokens: number;
  records: number;
  hours: { start: number; end: number }[];
}

export function sessionLedger() {
  const groups = new Map<string, SessionGroup>();

  function add(entry: LedgerEntry, start: number, end: number) {
    const tool = displayTool(entry.tool);
    const key = `${tool}\u0000${entry.device}`;
    let group = groups.get(key);
    if (!group) {
      group = { tool, device: entry.device, tokens: 0, records: 0, hours: [] };
      groups.set(key, group);
    }
    group.tokens += entry.totT;
    group.records += entry.rec;
    const { hours } = group;
    if (entry.rec && hours[hours.length - 1]?.start !== start) hours.push({ start, end });
  }

  function breakdown() {
    const hashes = [
      '9a4f2c81b3e07d56', '3e7d1a50c8b49f21', 'b81c4e93a0d62f78', '5d20f9a7e1c38b44',
      'f46b8d12c7a53e90', '1c9e7b34d2f80a65', '6e3a5c09f1b48d72', 'a08d2f65e4c19b37',
    ];
    let unidentified = 0;
    const quotas: (SessionGroup & { count: number })[] = [];
    for (const group of groups.values()) {
      const missing = group.records ? Math.round(group.tokens * 0.018) : group.tokens;
      unidentified += missing;
      if (group.records) quotas.push({ ...group, tokens: group.tokens - missing, count: 1 });
    }
    // Cover every recorded tool/device pair, then fill the usual eight demo rows.
    for (let i = quotas.length; i < hashes.length; i++) {
      const candidates = quotas.filter((q) => q.count < Math.min(q.records, q.tokens));
      if (!candidates.length) break;
      candidates.sort((a, b) => b.records / (b.count + 1) - a.records / (a.count + 1));
      candidates[0].count++;
    }

    const by_session: SessionUsage[] = [];
    const now = Date.now();
    let firstAt = Infinity;
    let lastAt = -Infinity;
    for (const { tool, device, tokens, records, count, hours } of quotas) {
      const elapsed = hours.filter((h) => h.start <= now);
      const active = elapsed.length ? elapsed : hours;
      const shares = weightedShares(Array.from({ length: count }, (_, i) => 10 - i));
      for (const [i, share] of shares.entries()) {
        const record_count = 1 + share(records - count);
        const hour = active[Math.floor((i + 0.5) * active.length / count)];
        const end = elapsed.length ? Math.min(hour.end - 1, now) : hour.end - 1;
        const first = hour.start + Math.floor((end - hour.start) * i / count);
        const last = record_count === 1 ? first : hour.start + Math.floor((end - hour.start) * (i + 1) / count);
        firstAt = Math.min(firstAt, first);
        lastAt = Math.max(lastAt, last);
        const index = by_session.length;
        by_session.push({
          key: hashes[index] ?? index.toString(16).padStart(16, '0'),
          device_id: device,
          tool,
          total_tokens: 1 + share(tokens - count),
          record_count,
          first_at: new Date(first).toISOString(),
          last_at: new Date(last).toISOString(),
        });
      }
    }
    by_session.sort((a, b) => b.total_tokens - a.total_tokens || compareKeys(a.key, b.key));
    const bounds = by_session.length
      ? { first_at: new Date(firstAt).toISOString(), last_at: new Date(lastAt).toISOString() }
      : {};
    return { by_session, unidentified, bounds };
  }

  return { add, breakdown };
}
