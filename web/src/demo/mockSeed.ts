import { browserTimeZone, zonedDate } from '@/lib/analyticsQuery';
import type {
  BreakdownItem,
  BudgetDTO,
  DeviceAlertDTO,
  DeviceHealthSummary,
  NotificationChannelDTO,
  ProfilePageSettings,
  ReportScheduleDTO,
  UserProfileResponse,
  UserRecord,
} from '@/types/api';

interface RateDef {
  input: number;
  output: number;
  cacheRead: number;
  cacheReadPriceSet?: boolean;
  cacheWrite: number;
  source: string;
  isOverride: boolean;
  updatedAt: string;
}

export interface DeviceDef {
  id: string;
  name: string;
  os: string;
  os_distro?: string;
  arch: string;
  online: boolean;
  disabled: boolean;
  deploy_mode: 'docker' | 'binary';
  group_name: string;
  tags: string[];
  lastSeenMinAgo: number;
  agent_version: string;
  tools: string[];
  health: DeviceHealthSummary;
}

interface StreamDef {
  device: string;
  tool: string;
  model: string;
  tier: 'premium' | 'mid' | 'budget';
  weight: number;
  hitRate: number;
  outRatio: number;
  cwRatio: number;
  avgRec: number;
  ramp: [number, number];
}

export interface LedgerEntry {
  device: string;
  tool: string;
  model: string;
  inT: number;
  outT: number;
  crT: number;
  cwT: number;
  totT: number;
  rec: number;
}

export interface LedgerHour {
  ms: number;
  hour: number;
  entries: (LedgerEntry & { projectIndex: number })[];
}

interface DayRecord {
  date: Date;
  dateKey: string;
  isoWeekday: number;
  entries: LedgerEntry[];
  // Query-local project allocations shared by adjacent hourly windows.
  hours?: LedgerHour[];
}

export interface AggBucket {
  inT: number;
  outT: number;
  crT: number;
  cwT: number;
  totT: number;
  inC: number;
  outC: number;
  crC: number;
  cwC: number;
  totalC: number;
  savC: number;
  rec: number;
  pricedT: number;
  unpricedT: number;
}

export interface DemoState {
  seedCalendar?: { instant: number; dateKey: string };
  todayStart: Date;
  dayRecords: DayRecord[];
  pricingState: Map<string, RateDef>;
  devices: DeviceDef[];
  demoUser: UserRecord;
  profileState: UserProfileResponse;
  publicPageState: ProfilePageSettings;
  notifyChannels: NotificationChannelDTO[];
  budgetsState: BudgetDTO[];
  reportsState: ReportScheduleDTO[];
  deviceAlertsState: DeviceAlertDTO[];
}

export function mulberry32(seed: number): () => number {
  let a = seed | 0;
  return () => {
    a = (a + 0x6d2b79f5) | 0;
    let t = Math.imul(a ^ (a >>> 15), 1 | a);
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

// Seed rows represent calendar days relative to the instant the demo was opened.
// Shift the calendar once, since projecting each midnight separately can repeat a day at DST.
export function inQueryCalendar(state: DemoState, tz: string): DemoState {
  const { seedCalendar } = state;
  if (!seedCalendar) return state;
  const shift = Date.parse(zonedDate(seedCalendar.instant, tz)) - Date.parse(seedCalendar.dateKey);
  if (!shift) return state;
  const dayRecords = state.dayRecords.map((day) => {
    const date = new Date(Date.parse(day.dateKey) + shift);
    return { ...day, dateKey: date.toISOString().slice(0, 10), isoWeekday: (date.getUTCDay() + 6) % 7 };
  });
  return { ...state, dayRecords };
}

export function dateSeed(key: string): number {
  return Number(key.replace(/-/g, '')) || 20261223;
}

// Realistic model pricing aligned with hub/pricing/pricing.go (USD per 1M tokens)
export const BASE_PRICING: Record<string, Omit<RateDef, 'updatedAt'>> = {
  'claude-sonnet-4-5': { input: 3.0, output: 15.0, cacheRead: 0.3, cacheWrite: 3.75, source: 'litellm', isOverride: false },
  'claude-opus-4-5': { input: 5.0, output: 25.0, cacheRead: 0.5, cacheWrite: 6.25, source: 'litellm', isOverride: false },
  'claude-haiku-4-5': { input: 1.0, output: 5.0, cacheRead: 0.1, cacheWrite: 1.25, source: 'litellm', isOverride: false },
  'claude-sonnet-4': { input: 3.0, output: 15.0, cacheRead: 0.3, cacheWrite: 3.75, source: 'litellm', isOverride: false },
  'gpt-5.3-codex': { input: 1.75, output: 14.0, cacheRead: 0.175, cacheWrite: 0, source: 'litellm', isOverride: false },
  'gpt-5': { input: 1.25, output: 10.0, cacheRead: 0.125, cacheWrite: 0, source: 'litellm', isOverride: false },
  'gpt-5-mini': { input: 0.25, output: 2.0, cacheRead: 0.025, cacheWrite: 0, source: 'litellm', isOverride: false },
  'o4-mini': { input: 1.1, output: 4.4, cacheRead: 0.275, cacheWrite: 0, source: 'litellm', isOverride: false },
  'gemini-2.5-pro': { input: 1.25, output: 10.0, cacheRead: 0.3125, cacheWrite: 0, source: 'litellm', isOverride: false },
  'gemini-2.5-flash': { input: 0.3, output: 2.5, cacheRead: 0.075, cacheWrite: 0, source: 'litellm', isOverride: false },
  'gemini-3-pro': { input: 2.0, output: 12.0, cacheRead: 0.2, cacheWrite: 0, source: 'litellm', isOverride: false },
  'deepseek-v3.2': { input: 0.27, output: 1.1, cacheRead: 0.07, cacheWrite: 0, source: 'litellm', isOverride: false },
  'deepseek-reasoner': { input: 0.55, output: 2.19, cacheRead: 0.14, cacheWrite: 0, source: 'litellm', isOverride: false },
  'qwen3-coder-plus': { input: 0.4, output: 1.6, cacheRead: 0.08, cacheWrite: 0, source: 'litellm', isOverride: false },
  'kimi-k2': { input: 0.6, output: 2.5, cacheRead: 0.15, cacheWrite: 0, source: 'litellm', isOverride: false },
  'glm-4.7': { input: 0.5, output: 2.0, cacheRead: 0.1, cacheWrite: 0, source: 'litellm', isOverride: false },
  'minimax-m1': { input: 0.4, output: 2.2, cacheRead: 0.08, cacheWrite: 0, source: 'litellm', isOverride: false },
  'grok-3-mini': { input: 0.3, output: 0.5, cacheRead: 0.075, cacheWrite: 0, source: 'litellm', isOverride: false },
  'llama-4-maverick': { input: 0.22, output: 0.88, cacheRead: 0.05, cacheWrite: 0, source: 'litellm', isOverride: false },
};

export const STREAMS: StreamDef[] = [
  // macbook-pro
  { device: 'dev-macbook-pro', tool: 'claude-code', model: 'claude-sonnet-4-5', tier: 'premium', weight: 21.0, hitRate: 0.935, outRatio: 0.0078, cwRatio: 0.0038, avgRec: 132000, ramp: [0.65, 1.12] },
  { device: 'dev-macbook-pro', tool: 'claude-code', model: 'claude-opus-4-5', tier: 'premium', weight: 6.5, hitRate: 0.91, outRatio: 0.0095, cwRatio: 0.0052, avgRec: 145000, ramp: [0.3, 1.35] },
  { device: 'dev-macbook-pro', tool: 'claude-code', model: 'claude-haiku-4-5', tier: 'budget', weight: 4.0, hitRate: 0.915, outRatio: 0.011, cwRatio: 0.0025, avgRec: 64000, ramp: [0.75, 1.05] },
  { device: 'dev-macbook-pro', tool: 'claude-code', model: 'claude-sonnet-4', tier: 'premium', weight: 2.4, hitRate: 0.89, outRatio: 0.0085, cwRatio: 0.003, avgRec: 118000, ramp: [1.35, 0.55] },
  { device: 'dev-macbook-pro', tool: 'antigravity', model: 'gemini-2.5-pro', tier: 'mid', weight: 11.5, hitRate: 0.922, outRatio: 0.007, cwRatio: 0, avgRec: 174000, ramp: [0.22, 1.5] },
  { device: 'dev-macbook-pro', tool: 'antigravity', model: 'gemini-2.5-flash', tier: 'budget', weight: 6.2, hitRate: 0.938, outRatio: 0.0078, cwRatio: 0, avgRec: 152000, ramp: [0.25, 1.38] },
  { device: 'dev-macbook-pro', tool: 'antigravity', model: 'gemini-3-pro', tier: 'mid', weight: 3.4, hitRate: 0.904, outRatio: 0.0074, cwRatio: 0, avgRec: 162000, ramp: [0.15, 1.55] },
  { device: 'dev-macbook-pro', tool: 'codex', model: 'gpt-5.3-codex', tier: 'mid', weight: 8.0, hitRate: 0.872, outRatio: 0.0062, cwRatio: 0, avgRec: 108000, ramp: [0.38, 1.34] },
  { device: 'dev-macbook-pro', tool: 'codex', model: 'o4-mini', tier: 'budget', weight: 2.2, hitRate: 0.84, outRatio: 0.0105, cwRatio: 0, avgRec: 78000, ramp: [0.6, 1.1] },
  { device: 'dev-macbook-pro', tool: 'cursor', model: 'claude-sonnet-4-5', tier: 'premium', weight: 3.8, hitRate: 0.848, outRatio: 0.0125, cwRatio: 0.0022, avgRec: 74000, ramp: [1.3, 0.7] },
  { device: 'dev-macbook-pro', tool: 'cursor', model: 'gpt-5', tier: 'mid', weight: 2.1, hitRate: 0.818, outRatio: 0.0135, cwRatio: 0, avgRec: 68000, ramp: [1.2, 0.78] },
  { device: 'dev-macbook-pro', tool: 'cursor', model: 'gpt-5-mini', tier: 'budget', weight: 1.8, hitRate: 0.826, outRatio: 0.014, cwRatio: 0, avgRec: 52000, ramp: [0.8, 1.05] },
  { device: 'dev-macbook-pro', tool: 'zed', model: 'claude-sonnet-4-5', tier: 'premium', weight: 1.5, hitRate: 0.865, outRatio: 0.009, cwRatio: 0.002, avgRec: 82000, ramp: [0.7, 1.15] },
  { device: 'dev-macbook-pro', tool: 'zed', model: 'gemini-2.5-flash', tier: 'budget', weight: 1.2, hitRate: 0.84, outRatio: 0.011, cwRatio: 0, avgRec: 66000, ramp: [0.65, 1.1] },
  { device: 'dev-macbook-pro', tool: 'copilot', model: 'gpt-5-mini', tier: 'budget', weight: 1.6, hitRate: 0.78, outRatio: 0.016, cwRatio: 0, avgRec: 46000, ramp: [0.9, 1.0] },
  { device: 'dev-macbook-pro', tool: 'copilot', model: 'claude-haiku-4-5', tier: 'budget', weight: 1.1, hitRate: 0.81, outRatio: 0.013, cwRatio: 0.0018, avgRec: 54000, ramp: [0.85, 1.05] },
  { device: 'dev-macbook-pro', tool: 'kiro', model: 'claude-sonnet-4', tier: 'premium', weight: 1.3, hitRate: 0.885, outRatio: 0.0092, cwRatio: 0.0026, avgRec: 94000, ramp: [0.4, 1.25] },

  // linux-devbox
  { device: 'dev-linux-devbox', tool: 'codex', model: 'gpt-5.3-codex', tier: 'mid', weight: 10.2, hitRate: 0.858, outRatio: 0.0058, cwRatio: 0, avgRec: 104000, ramp: [0.45, 1.28] },
  { device: 'dev-linux-devbox', tool: 'opencode', model: 'deepseek-v3.2', tier: 'budget', weight: 8.2, hitRate: 0.954, outRatio: 0.0062, cwRatio: 0, avgRec: 198000, ramp: [0.55, 1.26] },
  { device: 'dev-linux-devbox', tool: 'opencode', model: 'deepseek-reasoner', tier: 'budget', weight: 2.6, hitRate: 0.916, outRatio: 0.0102, cwRatio: 0, avgRec: 158000, ramp: [0.5, 1.15] },
  { device: 'dev-linux-devbox', tool: 'opencode', model: 'qwen3-coder-plus', tier: 'budget', weight: 2.4, hitRate: 0.928, outRatio: 0.0088, cwRatio: 0, avgRec: 138000, ramp: [0.45, 1.3] },
  { device: 'dev-linux-devbox', tool: 'opencode', model: 'kimi-k2', tier: 'budget', weight: 1.9, hitRate: 0.902, outRatio: 0.0094, cwRatio: 0, avgRec: 124000, ramp: [0.35, 1.32] },
  { device: 'dev-linux-devbox', tool: 'opencode', model: 'ollama/qwen3-coder-32b', tier: 'budget', weight: 1.4, hitRate: 0.79, outRatio: 0.0155, cwRatio: 0, avgRec: 54000, ramp: [0.4, 1.25] },
  { device: 'dev-linux-devbox', tool: 'claude-code', model: 'claude-sonnet-4-5', tier: 'premium', weight: 4.0, hitRate: 0.93, outRatio: 0.0078, cwRatio: 0.0034, avgRec: 126000, ramp: [0.7, 1.08] },
  { device: 'dev-linux-devbox', tool: 'gemini-cli', model: 'gemini-2.5-pro', tier: 'mid', weight: 3.0, hitRate: 0.77, outRatio: 0.0112, cwRatio: 0, avgRec: 86000, ramp: [0.85, 1.0] },
  { device: 'dev-linux-devbox', tool: 'kimi', model: 'kimi-k2', tier: 'budget', weight: 1.8, hitRate: 0.912, outRatio: 0.0085, cwRatio: 0, avgRec: 116000, ramp: [0.3, 1.4] },
  { device: 'dev-linux-devbox', tool: 'goose', model: 'glm-4.7', tier: 'budget', weight: 1.3, hitRate: 0.86, outRatio: 0.011, cwRatio: 0, avgRec: 92000, ramp: [0.5, 1.2] },
  { device: 'dev-linux-devbox', tool: 'goose', model: 'llama-4-maverick', tier: 'budget', weight: 1.0, hitRate: 0.74, outRatio: 0.0145, cwRatio: 0, avgRec: 64000, ramp: [0.4, 1.15] },
  { device: 'dev-linux-devbox', tool: 'openclaw', model: 'minimax-m1', tier: 'budget', weight: 1.4, hitRate: 0.89, outRatio: 0.0098, cwRatio: 0, avgRec: 112000, ramp: [0.25, 1.38] },
  { device: 'dev-linux-devbox', tool: 'openclaw', model: 'deepseek-v3.2', tier: 'budget', weight: 1.1, hitRate: 0.91, outRatio: 0.0082, cwRatio: 0, avgRec: 120000, ramp: [0.3, 1.3] },

  // tokyo-vps
  { device: 'dev-tokyo-vps', tool: 'opencode', model: 'deepseek-v3.2', tier: 'budget', weight: 4.8, hitRate: 0.944, outRatio: 0.0068, cwRatio: 0, avgRec: 186000, ramp: [0.6, 1.18] },
  { device: 'dev-tokyo-vps', tool: 'gemini-cli', model: 'gemini-2.5-flash', tier: 'budget', weight: 3.1, hitRate: 0.804, outRatio: 0.0115, cwRatio: 0, avgRec: 78000, ramp: [0.7, 1.1] },
  { device: 'dev-tokyo-vps', tool: 'codex', model: 'gpt-5', tier: 'mid', weight: 2.3, hitRate: 0.842, outRatio: 0.0082, cwRatio: 0, avgRec: 96000, ramp: [0.85, 0.95] },
  { device: 'dev-tokyo-vps', tool: 'grok', model: 'grok-3-mini', tier: 'budget', weight: 1.2, hitRate: 0.72, outRatio: 0.015, cwRatio: 0, avgRec: 58000, ramp: [0.45, 1.2] },
  { device: 'dev-tokyo-vps', tool: 'pi', model: 'glm-4.7', tier: 'budget', weight: 1.0, hitRate: 0.83, outRatio: 0.012, cwRatio: 0, avgRec: 74000, ramp: [0.35, 1.25] },

  // windows-desktop (offline last 3 days)
  { device: 'dev-windows-pc', tool: 'cursor', model: 'claude-sonnet-4-5', tier: 'premium', weight: 2.0, hitRate: 0.845, outRatio: 0.013, cwRatio: 0.002, avgRec: 72000, ramp: [1.1, 0.85] },
  { device: 'dev-windows-pc', tool: 'cline', model: 'claude-sonnet-4-5', tier: 'premium', weight: 1.5, hitRate: 0.872, outRatio: 0.0095, cwRatio: 0.0025, avgRec: 88000, ramp: [1.15, 0.8] },
  { device: 'dev-windows-pc', tool: 'cline', model: 'deepseek-v3.2', tier: 'budget', weight: 1.1, hitRate: 0.842, outRatio: 0.012, cwRatio: 0, avgRec: 82000, ramp: [0.9, 0.95] },
  { device: 'dev-windows-pc', tool: 'roo-code', model: 'qwen3-coder-plus', tier: 'budget', weight: 1.4, hitRate: 0.885, outRatio: 0.0102, cwRatio: 0, avgRec: 96000, ramp: [0.8, 1.1] },
  { device: 'dev-windows-pc', tool: 'roo-code', model: 'claude-sonnet-4-5', tier: 'premium', weight: 1.1, hitRate: 0.86, outRatio: 0.0096, cwRatio: 0.0022, avgRec: 84000, ramp: [0.9, 1.0] },
  { device: 'dev-windows-pc', tool: 'kilocode', model: 'minimax-m1', tier: 'budget', weight: 1.2, hitRate: 0.85, outRatio: 0.0115, cwRatio: 0, avgRec: 78000, ramp: [0.5, 1.2] },
  { device: 'dev-windows-pc', tool: 'antigravity', model: 'gemini-2.5-flash', tier: 'budget', weight: 1.5, hitRate: 0.905, outRatio: 0.009, cwRatio: 0, avgRec: 132000, ramp: [0.35, 1.25] },
];

export const PROJECTS = [
  { hash: '8f3a1c9e4b2d7051', share: 0.34, tools: ['claude-code', 'codex', 'antigravity'] },
  { hash: '4c7e2a19d8f03b62', share: 0.23, tools: ['codex', 'opencode', 'gemini-cli'] },
  { hash: 'c19b5f08a3e47d14', share: 0.17, tools: ['cursor', 'antigravity', 'claude-code'] },
  { hash: '7a04d6e29c1b5f83', share: 0.12, tools: ['opencode', 'claude-code', 'cline'] },
  { hash: 'e52c8b71f409a6d0', share: 0.09, tools: ['gemini-cli', 'codex', 'cursor'] },
  { hash: '2b91f3d70e84c5a9', share: 0.05, tools: ['cline', 'opencode'] },
];

export const HOUR_WEIGHTS = [
  0.22, 0.1, 0.04, 0.02, 0.02, 0.03, 0.06, 0.14,
  0.42, 0.88, 1.15, 1.1, 0.58, 0.72, 1.18, 1.28,
  1.22, 1.05, 0.68, 0.55, 0.96, 1.14, 0.98, 0.62,
];

export function emptyAgg(): AggBucket {
  return {
    inT: 0, outT: 0, crT: 0, cwT: 0, totT: 0,
    inC: 0, outC: 0, crC: 0, cwC: 0, totalC: 0, savC: 0,
    rec: 0, pricedT: 0, unpricedT: 0,
  };
}

export function costFlags({ unpricedT, totalC }: Pick<AggBucket, 'unpricedT' | 'totalC'>) {
  const hasMissing = unpricedT > 0;
  return {
    cost_unavailable: hasMissing && totalC === 0,
    partial_cost: hasMissing && totalC > 0,
  };
}

export function aggToBreakdown(key: string, agg: AggBucket): BreakdownItem {
  return {
    key,
    input_tokens: agg.inT,
    output_tokens: agg.outT,
    cache_read_tokens: agg.crT,
    cache_write_tokens: agg.cwT,
    total_tokens: agg.totT,
    cost_usd: agg.totalC,
    ...costFlags(agg),
    cache_savings_usd: agg.savC,
    record_count: agg.rec,
  };
}

export function jsonResp(data: unknown, status = 200): Response {
  return new Response(JSON.stringify(data), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

function generateDayRecords(todayStart: Date, tz: string): DayRecord[] {
  // Pre-generate 400 days of realistic bursty developer usage with natural off-days & vacations
  const totalDays = 400;
  const dayRecords: DayRecord[] = [];

  const vacationBlocks: Array<[number, number]> = [
    [325, 331],
    [232, 236],
    [164, 166],
    [82, 87],
    [41, 43],
  ];
  const isVacation = (daysAgo: number) => vacationBlocks.some(([a, b]) => daysAgo >= a && daysAgo <= b);

  let sprintEnergy = 0.7;
  let lastWasOff: boolean = false;

  for (let idx = 0; idx < totalDays; idx++) {
    const daysAgo = totalDays - 1 - idx;
    const d = new Date(todayStart);
    d.setDate(d.getDate() - daysAgo);
    const dk = zonedDate(d.getTime(), tz);
    const rng = mulberry32(dateSeed(dk) ^ 0x9e3779b1);
    const isoWd = (d.getDay() + 6) % 7;
    const progress = idx / (totalDays - 1);

    sprintEnergy = 0.52 * sprintEnergy + 0.48 * (0.25 + rng() * 1.35);

    let isOff = false;
    if (daysAgo === 0) {
      isOff = false;
    } else if (daysAgo === 8) {
      isOff = true;
    } else if (daysAgo === 19 || daysAgo === 25 || daysAgo === 26) {
      isOff = true;
    } else if (daysAgo <= 7) {
      isOff = false;
    } else if (isVacation(daysAgo)) {
      isOff = rng() < 0.88;
    } else if (isoWd === 6) {
      isOff = rng() < 0.68;
    } else if (isoWd === 5) {
      isOff = rng() < 0.48;
    } else {
      const wkOffProb: number = (lastWasOff ? 0.24 : 0.12) * (1.2 - 0.3 * progress);
      isOff = rng() < wkOffProb;
    }
    lastWasOff = isOff;

    if (isOff) {
      dayRecords.push({ date: d, dateKey: dk, isoWeekday: isoWd, entries: [] });
      continue;
    }

    const adoptionScale = 4.2e6 + 9.2e6 * Math.pow(progress, 1.15);
    const u = rng();
    let intensity: number;
    if (u < 0.22) intensity = 0.08 + rng() * 0.2;
    else if (u < 0.64) intensity = 0.4 + rng() * 0.7;
    else if (u < 0.87) intensity = 1.15 + rng() * 0.95;
    else intensity = 2.3 + rng() * 1.6;

    const wkndMult = isoWd >= 5 ? (rng() < 0.22 ? 1.05 : 0.35 + rng() * 0.45) : 1.0;

    let forcedRegime: 'expensive' | 'high_cache_cheap' | 'balanced' | null = null;
    if (daysAgo === 10) {
      intensity = 3.25 + rng() * 0.45;
      forcedRegime = 'expensive';
    } else if (daysAgo === 5) {
      intensity = 2.75 + rng() * 0.35;
      forcedRegime = 'high_cache_cheap';
    } else if (daysAgo === 15) {
      intensity = 2.15 + rng() * 0.35;
      forcedRegime = 'balanced';
    } else if (daysAgo === 2) {
      intensity = 2.35 + rng() * 0.35;
      forcedRegime = 'high_cache_cheap';
    }

    let todayFactor = 1.0;
    if (daysAgo === 0) {
      const hr = new Date().getHours();
      todayFactor = Math.max(0.22, Math.min(0.88, (hr - 6) / 16));
      intensity = 0.75 + rng() * 0.65;
    }

    const dayTarget = Math.max(
      120000,
      Math.round(adoptionScale * intensity * (0.75 + 0.35 * sprintEnergy) * wkndMult * todayFactor)
    );

    const rReg = rng();
    const regime = forcedRegime ?? (rReg < 0.2 ? 'expensive' : rReg < 0.52 ? 'high_cache_cheap' : 'balanced');
    const toolKeys = ['claude-code', 'codex', 'antigravity', 'cursor', 'gemini-cli', 'opencode', 'cline'];
    const focusTool = toolKeys[Math.floor(rng() * 5)];

    const rawWeights = STREAMS.map((st) => {
      if (st.device === 'dev-windows-pc' && daysAgo < 3) return 0;
      const rampW = st.ramp[0] + (st.ramp[1] - st.ramp[0]) * progress;
      const idleChance = intensity < 0.35 ? 0.58 : st.weight < 3.5 ? 0.45 : 0.16;
      if (rng() < idleChance) return 0;

      let regimeBoost = 1.0;
      if (regime === 'expensive') {
        regimeBoost = st.tier === 'premium' ? 3.4 : st.tier === 'mid' ? 0.75 : 0.22;
      } else if (regime === 'high_cache_cheap') {
        regimeBoost = st.tier === 'budget' ? 3.2 : st.tier === 'mid' ? 1.55 : 0.24;
      }

      const focusBoost = st.tool === focusTool ? 1.75 : 1.0;
      const jitter = Math.exp((rng() + rng() - 1.0) * 0.78);
      return st.weight * rampW * regimeBoost * focusBoost * jitter;
    });

    if (rawWeights.every((w) => w <= 0)) {
      rawWeights[0] = 10;
      rawWeights[3] = 6;
    }

    const sumW = rawWeights.reduce((a, b) => a + b, 0);
    const entries: LedgerEntry[] = [];
    for (let i = 0; i < STREAMS.length; i++) {
      if (rawWeights[i] <= 0) continue;
      const st = STREAMS[i];
      const totT = Math.round(dayTarget * (rawWeights[i] / sumW));
      if (totT < 8000) continue;

      let hitBase = st.hitRate;
      let cwBase = st.cwRatio;
      let outBase = st.outRatio;
      if (regime === 'expensive') {
        hitBase = Math.max(0.68, st.hitRate - (0.08 + rng() * 0.1));
        cwBase = st.cwRatio > 0 ? st.cwRatio * (0.9 + rng() * 1.1) : 0;
        outBase = st.outRatio * (1.15 + rng() * 0.45);
      } else if (regime === 'high_cache_cheap') {
        hitBase = Math.min(0.985, st.hitRate + (0.025 + rng() * 0.04));
        cwBase = st.cwRatio > 0 ? st.cwRatio * (0.25 + rng() * 0.45) : 0;
        outBase = st.outRatio * (0.7 + rng() * 0.3);
      } else {
        hitBase = Math.max(0.62, Math.min(0.98, st.hitRate + (rng() - 0.5) * 0.08));
        cwBase = st.cwRatio > 0 ? st.cwRatio * (0.4 + rng() * 1.15) : 0;
        outBase = st.outRatio * (0.8 + rng() * 0.4);
      }

      const rem = Math.max(0.05, 1 - outBase - cwBase);
      const outT = Math.round(totT * outBase);
      const cwT = Math.round(totT * cwBase);
      const inT = Math.round(totT * rem * (1 - hitBase));
      const crT = Math.max(0, totT - inT - outT - cwT);
      const rec = Math.max(1, Math.round(totT / (st.avgRec * (0.82 + rng() * 0.38))));
      entries.push({ device: st.device, tool: st.tool, model: st.model, inT, outT, crT, cwT, totT, rec });
    }
    dayRecords.push({ date: d, dateKey: dk, isoWeekday: isoWd, entries });
  }

  return dayRecords;
}

export function createDemoState(): DemoState {
  const pricingState = new Map<string, RateDef>(
    Object.entries(BASE_PRICING).map(([model, r]) => [model, { ...r, updatedAt: new Date().toISOString() }])
  );

  const devices: DeviceDef[] = [
    {
      id: 'dev-macbook-pro',
      name: 'macbook-pro',
      os: 'darwin',
      arch: 'arm64',
      online: true,
      disabled: false,
      deploy_mode: 'binary',
      group_name: 'workstation',
      tags: ['macos', 'primary'],
      lastSeenMinAgo: 1,
      agent_version: 'v0.5.2',
      tools: ['claude-code', 'codex', 'antigravity', 'cursor', 'zed', 'copilot', 'kiro'],
      health: { status: 'ok', issue_count: 0, issue_codes: [] },
    },
    {
      id: 'dev-linux-devbox',
      name: 'linux-devbox',
      os: 'linux',
      os_distro: 'ubuntu',
      arch: 'amd64',
      online: true,
      disabled: false,
      deploy_mode: 'binary',
      group_name: 'homelab',
      tags: ['ubuntu', 'server'],
      lastSeenMinAgo: 2,
      agent_version: 'v0.5.2',
      tools: ['codex', 'opencode', 'claude-code', 'gemini-cli', 'kimi', 'goose', 'openclaw'],
      health: { status: 'ok', issue_count: 0, issue_codes: [] },
    },
    {
      id: 'dev-tokyo-vps',
      name: 'tokyo-vps',
      os: 'linux',
      arch: 'arm64',
      online: true,
      disabled: false,
      deploy_mode: 'docker',
      group_name: 'cloud',
      tags: ['vps', 'docker', 'remote'],
      lastSeenMinAgo: 4,
      agent_version: 'v0.5.1',
      tools: ['opencode', 'gemini-cli', 'codex', 'grok', 'pi'],
      health: { status: 'ok', issue_count: 0, issue_codes: [] },
    },
    {
      id: 'dev-windows-pc',
      name: 'windows-desktop',
      os: 'windows',
      arch: 'amd64',
      online: false,
      disabled: false,
      deploy_mode: 'binary',
      group_name: 'workstation',
      tags: ['windows', 'home'],
      lastSeenMinAgo: 3740,
      agent_version: 'v0.5.2',
      tools: ['cursor', 'cline', 'roo-code', 'kilocode', 'antigravity'],
      health: { status: 'warning', issue_count: 1, issue_codes: ['offline'] },
    },
  ];

  const demoUser: UserRecord = {
    id: 'user-demo-admin',
    email: 'alex@tokenpulse.dev',
    username: 'demo',
    name: 'Alex',
    role: 'admin',
    team_group: 'core',
    share_team_view: true,
  };

  const profileState: UserProfileResponse = {
    id: demoUser.id,
    email: demoUser.email,
    name: demoUser.name,
    role: 'admin',
    team_group: demoUser.team_group,
    share_team_view: true,
    project_aliases: {
      '8f3a1c9e4b2d7051': 'tokenpulse-core',
      '4c7e2a19d8f03b62': 'edge-gateway',
      'c19b5f08a3e47d14': 'web-studio',
    },
  };

  const publicPageState: ProfilePageSettings = {
    enabled: false,
    username: 'alex',
    nickname: 'Alex',
    bio: 'Building self-hosted developer tools & AI coding workflows.',
    website: 'https://github.com/TJRedwolf/tokenpulse',
    tz: 'Asia/Shanghai',
    overview: true,
    stats: true,
    heatmap: true,
    tools: true,
    models: true,
    trend: true,
    badge: true,
    badge_metrics: ['tokens', '30d', 'streak'],
    breakdown_range: 'all',
    show_cost: false,
    theme: 'auto',
    skin: 'default',
    accent: '',
    compact: false,
    hide_border: false,
    transparent_bg: false,
  };

  const seededAt = Date.now();
  const tz = browserTimeZone();
  const todayStart = new Date(seededAt);
  todayStart.setHours(0, 0, 0, 0);
  const dayRecords = generateDayRecords(todayStart, tz);

  // Interactive Notification / Budget / Report / Device-Alert State
  const notifyChannels: NotificationChannelDTO[] = [
    {
      id: 'ch-telegram-main',
      name: 'Telegram 个人告警',
      type: 'telegram',
      chat_id: '-1002849102',
      secret_set: true,
      enabled: true,
      last_status: 'ok',
      last_sent_at: new Date(Date.now() - 4 * 3600000).toISOString(),
    },
    {
      id: 'ch-feishu-dev',
      name: '飞书研发效率群',
      type: 'feishu',
      url_masked: 'https://open.feishu.cn/open-apis/bot/v2/hook/****9a3f',
      secret_set: true,
      enabled: true,
      last_status: 'ok',
      last_sent_at: new Date(Date.now() - 26 * 3600000).toISOString(),
    },
  ];

  const budgetsState: BudgetDTO[] = [
    {
      id: 'bud-monthly-cost',
      name: '月度 API 等效成本预算',
      scope: 'personal',
      metric: 'cost',
      period: 'month',
      limit: 360,
      thresholds: [80, 100],
      tz: 'Asia/Shanghai',
      locale: 'zh',
      channel_ids: ['ch-telegram-main', 'ch-feishu-dev'],
      enabled: true,
    },
    {
      id: 'bud-weekly-tokens',
      name: '每周 Token 配额预警',
      scope: 'personal',
      metric: 'tokens',
      period: 'week',
      limit: 160000000,
      thresholds: [75, 100],
      tz: 'Asia/Shanghai',
      locale: 'zh',
      channel_ids: ['ch-telegram-main'],
      enabled: true,
    },
  ];

  const reportsState: ReportScheduleDTO[] = [
    {
      id: 'rep-weekly-digest',
      name: '每周一上午用量摘要',
      scope: 'personal',
      frequency: 'weekly',
      hour: 9,
      weekday: 1,
      tz: 'Asia/Shanghai',
      include_cost: true,
      locale: 'zh',
      channel_ids: ['ch-telegram-main', 'ch-feishu-dev'],
      enabled: true,
      last_sent_at: new Date(Date.now() - 3 * 86400000).toISOString(),
    },
  ];

  const deviceAlertsState: DeviceAlertDTO[] = [
    {
      id: 'dalert-workstations',
      name: '主力开发机离线与采集异常',
      scope: 'personal',
      device_ids: ['dev-macbook-pro', 'dev-linux-devbox'],
      offline_minutes: 30,
      notify_recovery: true,
      include_health_errors: true,
      tz: 'Asia/Shanghai',
      locale: 'zh',
      channel_ids: ['ch-telegram-main'],
      enabled: true,
    },
  ];

  return {
    seedCalendar: { instant: seededAt, dateKey: zonedDate(seededAt, tz) },
    todayStart,
    dayRecords,
    pricingState,
    devices,
    demoUser,
    profileState,
    publicPageState,
    notifyChannels,
    budgetsState,
    reportsState,
    deviceAlertsState,
  };
}
