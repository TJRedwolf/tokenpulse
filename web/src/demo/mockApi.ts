import type {
  ActivitySlot,
  AnalyticsPrevious,
  AnalyticsResponse,
  BreakdownItem,
  BudgetDTO,
  BudgetStatus,
  DeviceAlertDTO,
  DeviceHealthSummary,
  DeviceSummary,
  ModelPrice,
  NotificationChannelDTO,
  ProfilePageSettings,
  ReportScheduleDTO,
  TimeseriesPoint,
  ToolModelBreakdown,
  UserProfileResponse,
  UserRecord,
} from '@/types/api';

interface RateDef {
  input: number;
  output: number;
  cacheRead: number;
  cacheWrite: number;
  source: string;
  isOverride: boolean;
  updatedAt: string;
}

interface DeviceDef {
  id: string;
  name: string;
  os: string;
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

interface LedgerEntry {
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

interface DayRecord {
  date: Date;
  dateKey: string;
  isoWeekday: number;
  entries: LedgerEntry[];
}

interface AggBucket {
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

function mulberry32(seed: number): () => number {
  let a = seed | 0;
  return () => {
    a = (a + 0x6d2b79f5) | 0;
    let t = Math.imul(a ^ (a >>> 15), 1 | a);
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

function dateKeyInTZ(date: Date, tz?: string): string {
  try {
    const parts = new Intl.DateTimeFormat('en-CA', {
      timeZone: tz || 'Asia/Shanghai',
      year: 'numeric',
      month: '2-digit',
      day: '2-digit',
    }).formatToParts(date);
    const get = (k: string) => parts.find((p) => p.type === k)?.value ?? '00';
    return `${get('year')}-${get('month')}-${get('day')}`;
  } catch {
    return date.toISOString().slice(0, 10);
  }
}

function dateSeed(key: string): number {
  return Number(key.replace(/-/g, '')) || 20261223;
}

function fmtCompact(n: number): string {
  if (!Number.isFinite(n)) return '0';
  const abs = Math.abs(n);
  if (abs >= 1e9) return `${(n / 1e9).toFixed(2)}B`;
  if (abs >= 1e6) return `${(n / 1e6).toFixed(2)}M`;
  if (abs >= 1e3) return `${(n / 1e3).toFixed(1)}K`;
  return String(Math.round(n));
}

function escXml(str: string): string {
  return str
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&apos;');
}

// Realistic model pricing aligned with hub/pricing/pricing.go (USD per 1M tokens)
const BASE_PRICING: Record<string, Omit<RateDef, 'updatedAt'>> = {
  'claude-sonnet-4-5': { input: 3.0, output: 15.0, cacheRead: 0.3, cacheWrite: 3.75, source: 'litellm', isOverride: false },
  'claude-opus-4-5': { input: 5.0, output: 25.0, cacheRead: 0.5, cacheWrite: 6.25, source: 'litellm', isOverride: false },
  'claude-haiku-4-5': { input: 1.0, output: 5.0, cacheRead: 0.1, cacheWrite: 1.25, source: 'litellm', isOverride: false },
  'gpt-5.3-codex': { input: 1.75, output: 14.0, cacheRead: 0.175, cacheWrite: 0, source: 'litellm', isOverride: false },
  'gpt-5': { input: 1.25, output: 10.0, cacheRead: 0.125, cacheWrite: 0, source: 'litellm', isOverride: false },
  'gemini-2.5-pro': { input: 1.25, output: 10.0, cacheRead: 0.3125, cacheWrite: 0, source: 'litellm', isOverride: false },
  'gemini-2.5-flash': { input: 0.3, output: 2.5, cacheRead: 0.075, cacheWrite: 0, source: 'litellm', isOverride: false },
  'deepseek-v3.2': { input: 0.27, output: 1.1, cacheRead: 0.07, cacheWrite: 0, source: 'litellm', isOverride: false },
  'deepseek-reasoner': { input: 0.55, output: 2.19, cacheRead: 0.14, cacheWrite: 0, source: 'litellm', isOverride: false },
};

const STREAMS: StreamDef[] = [
  // macbook-pro
  { device: 'dev-macbook-pro', tool: 'claude-code', model: 'claude-sonnet-4-5', tier: 'premium', weight: 21.0, hitRate: 0.935, outRatio: 0.0078, cwRatio: 0.088, avgRec: 132000, ramp: [0.65, 1.12] },
  { device: 'dev-macbook-pro', tool: 'claude-code', model: 'claude-opus-4-5', tier: 'premium', weight: 6.5, hitRate: 0.91, outRatio: 0.0095, cwRatio: 0.115, avgRec: 145000, ramp: [0.3, 1.35] },
  { device: 'dev-macbook-pro', tool: 'claude-code', model: 'claude-haiku-4-5', tier: 'budget', weight: 4.0, hitRate: 0.915, outRatio: 0.011, cwRatio: 0.062, avgRec: 64000, ramp: [0.75, 1.05] },
  { device: 'dev-macbook-pro', tool: 'antigravity', model: 'gemini-2.5-pro', tier: 'mid', weight: 11.5, hitRate: 0.922, outRatio: 0.007, cwRatio: 0, avgRec: 174000, ramp: [0.22, 1.5] },
  { device: 'dev-macbook-pro', tool: 'antigravity', model: 'gemini-2.5-flash', tier: 'budget', weight: 6.2, hitRate: 0.938, outRatio: 0.0078, cwRatio: 0, avgRec: 152000, ramp: [0.25, 1.38] },
  { device: 'dev-macbook-pro', tool: 'codex', model: 'gpt-5.3-codex', tier: 'mid', weight: 8.0, hitRate: 0.872, outRatio: 0.0062, cwRatio: 0, avgRec: 108000, ramp: [0.38, 1.34] },
  { device: 'dev-macbook-pro', tool: 'cursor', model: 'claude-sonnet-4-5', tier: 'premium', weight: 3.8, hitRate: 0.848, outRatio: 0.0125, cwRatio: 0.048, avgRec: 74000, ramp: [1.3, 0.7] },
  { device: 'dev-macbook-pro', tool: 'cursor', model: 'gpt-5', tier: 'mid', weight: 2.1, hitRate: 0.818, outRatio: 0.0135, cwRatio: 0, avgRec: 68000, ramp: [1.2, 0.78] },

  // linux-devbox
  { device: 'dev-linux-devbox', tool: 'codex', model: 'gpt-5.3-codex', tier: 'mid', weight: 10.2, hitRate: 0.858, outRatio: 0.0058, cwRatio: 0, avgRec: 104000, ramp: [0.45, 1.28] },
  { device: 'dev-linux-devbox', tool: 'opencode', model: 'deepseek-v3.2', tier: 'budget', weight: 8.2, hitRate: 0.954, outRatio: 0.0062, cwRatio: 0, avgRec: 198000, ramp: [0.55, 1.26] },
  { device: 'dev-linux-devbox', tool: 'opencode', model: 'deepseek-reasoner', tier: 'budget', weight: 2.6, hitRate: 0.916, outRatio: 0.0102, cwRatio: 0, avgRec: 158000, ramp: [0.5, 1.15] },
  { device: 'dev-linux-devbox', tool: 'claude-code', model: 'claude-sonnet-4-5', tier: 'premium', weight: 4.0, hitRate: 0.93, outRatio: 0.0078, cwRatio: 0.088, avgRec: 126000, ramp: [0.7, 1.08] },
  { device: 'dev-linux-devbox', tool: 'gemini-cli', model: 'gemini-2.5-pro', tier: 'mid', weight: 3.0, hitRate: 0.77, outRatio: 0.0112, cwRatio: 0, avgRec: 86000, ramp: [0.85, 1.0] },
  { device: 'dev-linux-devbox', tool: 'opencode', model: 'ollama/qwen3-coder-32b', tier: 'budget', weight: 1.4, hitRate: 0.79, outRatio: 0.0155, cwRatio: 0, avgRec: 54000, ramp: [0.4, 1.25] },

  // tokyo-vps
  { device: 'dev-tokyo-vps', tool: 'opencode', model: 'deepseek-v3.2', tier: 'budget', weight: 4.8, hitRate: 0.944, outRatio: 0.0068, cwRatio: 0, avgRec: 186000, ramp: [0.6, 1.18] },
  { device: 'dev-tokyo-vps', tool: 'gemini-cli', model: 'gemini-2.5-flash', tier: 'budget', weight: 3.1, hitRate: 0.804, outRatio: 0.0115, cwRatio: 0, avgRec: 78000, ramp: [0.7, 1.1] },
  { device: 'dev-tokyo-vps', tool: 'codex', model: 'gpt-5', tier: 'mid', weight: 2.3, hitRate: 0.842, outRatio: 0.0082, cwRatio: 0, avgRec: 96000, ramp: [0.85, 0.95] },

  // windows-desktop (offline last 3 days)
  { device: 'dev-windows-pc', tool: 'cursor', model: 'claude-sonnet-4-5', tier: 'premium', weight: 2.0, hitRate: 0.845, outRatio: 0.013, cwRatio: 0.045, avgRec: 72000, ramp: [1.1, 0.85] },
  { device: 'dev-windows-pc', tool: 'cline', model: 'claude-sonnet-4-5', tier: 'premium', weight: 1.5, hitRate: 0.872, outRatio: 0.0095, cwRatio: 0.056, avgRec: 88000, ramp: [1.15, 0.8] },
  { device: 'dev-windows-pc', tool: 'cline', model: 'deepseek-v3.2', tier: 'budget', weight: 1.1, hitRate: 0.842, outRatio: 0.012, cwRatio: 0, avgRec: 82000, ramp: [0.9, 0.95] },
  { device: 'dev-windows-pc', tool: 'antigravity', model: 'gemini-2.5-flash', tier: 'budget', weight: 1.5, hitRate: 0.905, outRatio: 0.009, cwRatio: 0, avgRec: 132000, ramp: [0.35, 1.25] },
];

const PROJECTS = [
  { hash: '8f3a1c9e4b2d7051', share: 0.34, tools: ['claude-code', 'codex', 'antigravity'] },
  { hash: '4c7e2a19d8f03b62', share: 0.23, tools: ['codex', 'opencode', 'gemini-cli'] },
  { hash: 'c19b5f08a3e47d14', share: 0.17, tools: ['cursor', 'antigravity', 'claude-code'] },
  { hash: '7a04d6e29c1b5f83', share: 0.12, tools: ['opencode', 'claude-code', 'cline'] },
  { hash: 'e52c8b71f409a6d0', share: 0.09, tools: ['gemini-cli', 'codex', 'cursor'] },
  { hash: '2b91f3d70e84c5a9', share: 0.05, tools: ['cline', 'opencode'] },
];

const HOUR_WEIGHTS = [
  0.22, 0.1, 0.04, 0.02, 0.02, 0.03, 0.06, 0.14,
  0.42, 0.88, 1.15, 1.1, 0.58, 0.72, 1.18, 1.28,
  1.22, 1.05, 0.68, 0.55, 0.96, 1.14, 0.98, 0.62,
];

interface SkinPalette {
  bg: string;
  card: string;
  border: string;
  text: string;
  muted: string;
  accent: string;
}

const CARD_SKINS: Record<string, { dark: SkinPalette; light: SkinPalette }> = {
  default: {
    dark: { bg: '#0c0f14', card: '#141922', border: '#232a36', text: '#f4f4f5', muted: '#9ca3af', accent: '#10b981' },
    light: { bg: '#ffffff', card: '#f8fafc', border: '#e2e8f0', text: '#0f172a', muted: '#64748b', accent: '#059669' },
  },
  github: {
    dark: { bg: '#0d1117', card: '#161b22', border: '#30363d', text: '#e6edf3', muted: '#8b949e', accent: '#3fb950' },
    light: { bg: '#ffffff', card: '#f6f8fa', border: '#d0d7de', text: '#1f2328', muted: '#656d76', accent: '#1a7f37' },
  },
  tokyo: {
    dark: { bg: '#1a1b26', card: '#24283b', border: '#3b4261', text: '#c0caf5', muted: '#7aa2f7', accent: '#7dcfff' },
    light: { bg: '#e1e2e7', card: '#d5d6db', border: '#b4b5b9', text: '#3760bf', muted: '#6172b0', accent: '#007197' },
  },
  dracula: {
    dark: { bg: '#282a36', card: '#343746', border: '#44475a', text: '#f8f8f2', muted: '#bd93f9', accent: '#50fa7b' },
    light: { bg: '#f8f8f2', card: '#efefef', border: '#d4d4d8', text: '#282a36', muted: '#6272a4', accent: '#7c3aed' },
  },
  nord: {
    dark: { bg: '#2e3440', card: '#3b4252', border: '#4c566a', text: '#eceff4', muted: '#88c0d0', accent: '#8fbcbb' },
    light: { bg: '#eceff4', card: '#e5e9f0', border: '#d8dee9', text: '#2e3440', muted: '#4c566a', accent: '#5e81ac' },
  },
  catppuccin: {
    dark: { bg: '#1e1e2e', card: '#313244', border: '#45475a', text: '#cdd6f4', muted: '#a6adc8', accent: '#a6e3a1' },
    light: { bg: '#eff1f5', card: '#e6e9ef', border: '#ccd0da', text: '#4c4f69', muted: '#6c6f85', accent: '#40a02b' },
  },
};

function emptyAgg(): AggBucket {
  return {
    inT: 0, outT: 0, crT: 0, cwT: 0, totT: 0,
    inC: 0, outC: 0, crC: 0, cwC: 0, totalC: 0, savC: 0,
    rec: 0, pricedT: 0, unpricedT: 0,
  };
}

function aggToBreakdown(key: string, agg: AggBucket): BreakdownItem {
  return {
    key,
    input_tokens: agg.inT,
    output_tokens: agg.outT,
    cache_read_tokens: agg.crT,
    cache_write_tokens: agg.cwT,
    total_tokens: agg.totT,
    cost_usd: agg.totalC,
    cost_unavailable: agg.pricedT === 0 && agg.unpricedT > 0,
    cache_savings_usd: agg.savC,
    record_count: agg.rec,
  };
}

function jsonResp(data: unknown, status = 200): Response {
  return new Response(JSON.stringify(data), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

let installed = false;

export function installDemoMock(): void {
  if (installed) return;
  installed = true;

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
      tools: ['claude-code', 'codex', 'antigravity', 'cursor'],
      health: { status: 'ok', issue_count: 0, issue_codes: [] },
    },
    {
      id: 'dev-linux-devbox',
      name: 'linux-devbox',
      os: 'linux',
      arch: 'amd64',
      online: true,
      disabled: false,
      deploy_mode: 'docker',
      group_name: 'homelab',
      tags: ['docker', 'server'],
      lastSeenMinAgo: 2,
      agent_version: 'v0.5.2',
      tools: ['codex', 'opencode', 'claude-code', 'gemini-cli'],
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
      tags: ['vps', 'remote'],
      lastSeenMinAgo: 4,
      agent_version: 'v0.5.1',
      tools: ['opencode', 'gemini-cli', 'codex'],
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
      tools: ['cursor', 'cline', 'antigravity'],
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

  let publicPageState: ProfilePageSettings = {
    enabled: true,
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
    breakdown_range: '30d',
    show_cost: true,
    theme: 'dark',
    skin: 'default',
    accent: '',
    compact: false,
    hide_border: false,
    transparent_bg: false,
  };

  // Pre-generate 400 days of realistic bursty developer usage with natural off-days & vacations
  const todayStart = new Date();
  todayStart.setHours(0, 0, 0, 0);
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
    const d = new Date(todayStart.getTime() - daysAgo * 86400000);
    const dk = dateKeyInTZ(d, 'Asia/Shanghai');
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
        cwBase = st.cwRatio > 0 ? st.cwRatio * (1.35 + rng() * 0.55) : 0;
        outBase = st.outRatio * (1.15 + rng() * 0.45);
      } else if (regime === 'high_cache_cheap') {
        hitBase = Math.min(0.985, st.hitRate + (0.025 + rng() * 0.04));
        cwBase = st.cwRatio > 0 ? st.cwRatio * (0.45 + rng() * 0.3) : 0;
        outBase = st.outRatio * (0.7 + rng() * 0.3);
      } else {
        hitBase = Math.max(0.62, Math.min(0.98, st.hitRate + (rng() - 0.5) * 0.08));
        cwBase = st.cwRatio > 0 ? st.cwRatio * (0.75 + rng() * 0.5) : 0;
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

  function calcEntryCost(e: LedgerEntry) {
    const rate = pricingState.get(e.model);
    if (!rate) {
      return { priced: false, inC: 0, outC: 0, crC: 0, cwC: 0, totalC: 0, savC: 0 };
    }
    const inC = (e.inT / 1e6) * rate.input;
    const outC = (e.outT / 1e6) * rate.output;
    const crC = (e.crT / 1e6) * rate.cacheRead;
    const cwC = (e.cwT / 1e6) * rate.cacheWrite;
    const savC = Math.max(0, (e.crT / 1e6) * (rate.input - rate.cacheRead));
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

  function selectDayRange(range: string, params: URLSearchParams) {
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

  function buildEntryFilter(params: URLSearchParams) {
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
    const devMap = new Map(devices.map((d) => [d.id, d]));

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
    startIdx: number,
    endIdx: number,
    filter: { matches: (e: LedgerEntry) => boolean; scale: number },
    isAuthed: boolean
  ): DeviceSummary[] {
    const now = Date.now();
    const todayDay = dayRecords[dayRecords.length - 1];
    const devTotals = new Map(devices.map((d) => [d.id, emptyAgg()]));
    const devToday = new Map(devices.map((d) => [d.id, emptyAgg()]));

    for (let i = startIdx; i < endIdx; i++) {
      for (const raw of dayRecords[i].entries) {
        if (!filter.matches(raw)) continue;
        const e = scaleEntry(raw, filter.scale);
        const agg = devTotals.get(e.device);
        if (agg) addToAgg(agg, e, calcEntryCost(e));
      }
    }
    for (const raw of todayDay.entries) {
      if (!filter.matches(raw)) continue;
      const e = scaleEntry(raw, filter.scale);
      const agg = devToday.get(e.device);
      if (agg) addToAgg(agg, e, calcEntryCost(e));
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
    startIdx: number,
    endIdx: number,
    hourly: boolean,
    filter: { matches: (e: LedgerEntry) => boolean; scale: number },
    tz: string
  ) {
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
        const c = calcEntryCost(e);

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
    const hitDenom = totalAgg.crT + totalAgg.inT;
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
        cache_savings_usd: agg.savC,
        record_count: agg.rec,
      }))
      .sort((a, b) => b.total_tokens - a.total_tokens);

    const coverage = {
      reported_tokens: Math.round(totalAgg.pricedT * 0.42),
      estimated_tokens: Math.max(0, totalAgg.pricedT - Math.round(totalAgg.pricedT * 0.42)),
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

  function buildAnalytics(params: URLSearchParams, isAuthed: boolean): AnalyticsResponse {
    const range = params.get('range') || '30d';
    const tz = params.get('tz') || 'Asia/Shanghai';
    const { startIdx, endIdx, hourly } = selectDayRange(range, params);
    const filter = buildEntryFilter(params);
    const cur = aggregateWindow(startIdx, endIdx, hourly, filter, tz);

    let previous: AnalyticsPrevious | undefined;
    if (params.get('compare') === 'previous' && isAuthed) {
      const span = Math.max(1, endIdx - startIdx);
      const prevEnd = startIdx;
      const prevStart = Math.max(0, prevEnd - span);
      if (prevEnd > prevStart) {
        const prev = aggregateWindow(prevStart, prevEnd, hourly, filter, tz);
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
        addToAgg(a, e, calcEntryCost(e));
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

    const by_device = buildDeviceSummaries(startIdx, endIdx, filter, isAuthed);
    const allDevices = buildDeviceSummaries(startIdx, endIdx, { matches: () => true, scale: 1 }, isAuthed);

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
      limit: 260,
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
      limit: 120000000,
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

  function computeBudgetStatuses(): BudgetStatus[] {
    const noFilter = { matches: () => true, scale: 1 };
    const now = new Date();
    return budgetsState
      .filter((b) => b.enabled)
      .map((b) => {
        const rangeName = b.period === 'day' ? 'today' : b.period === 'week' ? 'this_week' : 'this_month';
        const { startIdx, endIdx, hourly } = selectDayRange(rangeName, new URLSearchParams());
        const agg = aggregateWindow(startIdx, endIdx, hourly, noFilter, b.tz || 'Asia/Shanghai');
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

  function renderDemoCardSvg(params: URLSearchParams): string {
    const kind = params.get('kind') || 'overview';
    const isEn = params.get('locale') === 'en';
    const rawSkin = params.get('skin') || 'default';
    const skinKey = rawSkin in CARD_SKINS ? rawSkin : 'default';
    const mode = params.get('theme') === 'light' ? 'light' : 'dark';
    const pal: SkinPalette = { ...CARD_SKINS[skinKey][mode] };
    const customAccent = params.get('accent');
    if (customAccent && /^[0-9a-fA-F]{6}$/.test(customAccent)) pal.accent = `#${customAccent}`;
    const hideBorder = params.get('hide_border') === '1';
    const transparent = params.get('bg') === 'transparent';
    const showCost = params.get('show_cost') === '1';
    const range = params.get('range') || 'all';
    const noFilter = { matches: () => true, scale: 1 };

    const allWin = aggregateWindow(0, dayRecords.length, false, noFilter, 'Asia/Shanghai');
    const w30 = aggregateWindow(dayRecords.length - 30, dayRecords.length, false, noFilter, 'Asia/Shanghai');
    const pickWin =
      range === '30d'
        ? w30
        : range === '365d'
          ? aggregateWindow(dayRecords.length - 365, dayRecords.length, false, noFilter, 'Asia/Shanghai')
          : allWin;

    const last365 = dayRecords.slice(-365);
    let activeDays = 0;
    let curStreak = 0;
    for (const d of last365) {
      if (d.entries.reduce((s, e) => s + e.totT, 0) > 0) activeDays++;
    }
    for (let i = last365.length - 1; i >= 0; i--) {
      if (last365[i].entries.reduce((s, e) => s + e.totT, 0) > 0) curStreak++;
      else if (i < last365.length - 1) break;
    }

    const hitPct = `${((allWin.kpi.cache_hit_rate ?? 0) * 100).toFixed(1)}%`;
    const bgFill = transparent ? 'none' : pal.bg;
    const strokeAttr = hideBorder ? 'none' : pal.border;

    if (kind === 'badge') {
      const metric = params.get('metric') || 'tokens';
      let val = `${fmtCompact(allWin.kpi.total_tokens)} tok`;
      if (metric === '30d') val = `${isEn ? '30d ' : '近30天 '}${fmtCompact(w30.kpi.total_tokens)}`;
      else if (metric === 'streak') val = `${isEn ? 'Streak ' : '连续 '}${curStreak}${isEn ? 'd' : ' 天'}`;
      else if (metric === 'active') val = `${isEn ? 'Active ' : '活跃 '}${activeDays}${isEn ? 'd' : ' 天'}`;
      const lw = 86;
      const rw = Math.max(96, val.length * 8 + 24);
      const tw = lw + rw;
      return `<svg xmlns="http://www.w3.org/2000/svg" width="${tw}" height="28" viewBox="0 0 ${tw} 28">
        <rect width="${tw}" height="28" rx="6" fill="${pal.card}" stroke="${strokeAttr}"/>
        <rect width="${lw}" height="28" rx="6" fill="${pal.bg}"/>
        <rect x="${lw - 6}" width="6" height="28" fill="${pal.bg}"/>
        <circle cx="14" cy="14" r="4" fill="${pal.accent}"/>
        <text x="24" y="18" fill="${pal.text}" font-family="system-ui,-apple-system,sans-serif" font-size="11.5" font-weight="600">TokenPulse</text>
        <text x="${lw + rw / 2}" y="18" text-anchor="middle" fill="${pal.accent}" font-family="ui-monospace,SFMono-Regular,monospace" font-size="11.5" font-weight="700">${escXml(val)}</text>
      </svg>`;
    }

    const W = 760;
    let H = 310;
    if (kind === 'stats') H = 190;
    else if (kind === 'heatmap') H = 195;
    else if (kind === 'trend') H = 220;
    else if (kind === 'tools' || kind === 'models') H = 250;

    const titleMap: Record<string, string> = {
      overview: isEn ? 'TokenPulse · Usage Overview' : 'TokenPulse · 综合用量总览',
      stats: isEn ? 'TokenPulse · Core Stats' : 'TokenPulse · 综合统计',
      heatmap: isEn ? 'TokenPulse · 365d Activity' : 'TokenPulse · 年度活跃热力图',
      trend: isEn ? 'TokenPulse · 30-Day Trend' : 'TokenPulse · 近 30 天趋势',
      tools: isEn ? 'TokenPulse · Top AI Tools' : 'TokenPulse · 常用 AI 工具',
      models: isEn ? 'TokenPulse · Top Models' : 'TokenPulse · 常用模型',
    };

    const header = `
      <circle cx="28" cy="28" r="5" fill="${pal.accent}"/>
      <text x="42" y="32" fill="${pal.text}" font-family="system-ui,-apple-system,sans-serif" font-size="14" font-weight="700">${escXml(titleMap[kind] || titleMap.overview)}</text>
      <text x="${W - 24}" y="32" text-anchor="end" fill="${pal.muted}" font-family="ui-monospace,monospace" font-size="11">${escXml(dateKeyInTZ(new Date(), 'Asia/Shanghai'))} · Demo</text>
    `;

    let body = '';
    if (kind === 'overview' || kind === 'stats') {
      const costText = showCost ? `~$${allWin.kpi.total_cost_usd.toFixed(0)}` : '';
      body += `
        <rect x="24" y="48" width="230" height="72" rx="10" fill="${pal.card}" stroke="${pal.border}"/>
        <text x="38" y="70" fill="${pal.muted}" font-family="system-ui,sans-serif" font-size="11">${isEn ? 'All-Time Tokens' : '累计 Token 消耗'}</text>
        <text x="38" y="102" fill="${pal.text}" font-family="ui-monospace,monospace" font-size="24" font-weight="700">${fmtCompact(allWin.kpi.total_tokens)}</text>
        <text x="240" y="70" text-anchor="end" fill="${pal.accent}" font-family="ui-monospace,monospace" font-size="11" font-weight="600">${isEn ? 'Hit ' : '缓存 '}${hitPct}</text>
        ${costText ? `<text x="240" y="102" text-anchor="end" fill="${pal.muted}" font-family="ui-monospace,monospace" font-size="11">${escXml(costText)}</text>` : ''}

        <rect x="268" y="48" width="146" height="72" rx="10" fill="${pal.card}" stroke="${pal.border}"/>
        <text x="282" y="70" fill="${pal.muted}" font-family="system-ui,sans-serif" font-size="11">${isEn ? '30d Tokens' : '近 30 天'}</text>
        <text x="282" y="102" fill="${pal.text}" font-family="ui-monospace,monospace" font-size="21" font-weight="700">${fmtCompact(w30.kpi.total_tokens)}</text>

        <rect x="428" y="48" width="146" height="72" rx="10" fill="${pal.card}" stroke="${pal.border}"/>
        <text x="442" y="70" fill="${pal.muted}" font-family="system-ui,sans-serif" font-size="11">${isEn ? 'Active Days (1y)' : '年度活跃'}</text>
        <text x="442" y="102" fill="${pal.text}" font-family="ui-monospace,monospace" font-size="21" font-weight="700">${activeDays}${isEn ? 'd' : ' 天'}</text>

        <rect x="588" y="48" width="148" height="72" rx="10" fill="${pal.card}" stroke="${pal.border}"/>
        <text x="602" y="70" fill="${pal.muted}" font-family="system-ui,sans-serif" font-size="11">${isEn ? 'Current Streak' : '当前连续'}</text>
        <text x="602" y="102" fill="${pal.accent}" font-family="ui-monospace,monospace" font-size="21" font-weight="700">${curStreak}${isEn ? 'd' : ' 天'}</text>
      `;
      if (kind === 'stats') {
        const tot = Math.max(1, allWin.kpi.total_tokens);
        const segs = [
          { k: isEn ? 'Cache Read' : '缓存读取', v: allWin.kpi.cache_read_tokens / tot, c: pal.accent },
          { k: isEn ? 'Input' : '常规输入', v: allWin.kpi.input_tokens / tot, c: '#38bdf8' },
          { k: isEn ? 'Cache Write' : '缓存写入', v: allWin.kpi.cache_write_tokens / tot, c: '#f59e0b' },
          { k: isEn ? 'Output' : '输出', v: allWin.kpi.output_tokens / tot, c: '#a855f7' },
        ];
        let x = 24;
        const barW = W - 48;
        body += '<g>';
        for (const s of segs) {
          const w = Math.max(4, Math.round(barW * s.v));
          body += `<rect x="${x}" y="138" width="${w - 2}" height="10" rx="3" fill="${s.c}"/>`;
          x += w;
        }
        segs.forEach((s, i) => {
          const lx = 24 + i * 178;
          body += `<circle cx="${lx + 5}" cy="166" r="4" fill="${s.c}"/><text x="${lx + 15}" y="170" fill="${pal.muted}" font-family="system-ui,sans-serif" font-size="11">${escXml(s.k)} ${(s.v * 100).toFixed(1)}%</text>`;
        });
        body += '</g>';
      } else {
        const max30 = Math.max(1, ...w30.timeseries.map((p) => p.total_tokens));
        body += `<rect x="24" y="132" width="384" height="92" rx="10" fill="${pal.card}" stroke="${pal.border}"/>`;
        body += `<text x="38" y="152" fill="${pal.muted}" font-family="system-ui,sans-serif" font-size="11">${isEn ? 'Last 30 Days' : '近 30 天趋势'}</text>`;
        w30.timeseries.forEach((pt, idx) => {
          const bh = pt.total_tokens <= 0 ? 2 : Math.max(4, Math.round((pt.total_tokens / max30) * 52));
          const bx = 38 + idx * 11.8;
          const by = 214 - bh;
          const op = pt.total_tokens <= 0 ? 0.12 : 0.45 + 0.55 * (pt.total_tokens / max30);
          body += `<rect x="${bx.toFixed(1)}" y="${by}" width="8.5" height="${bh}" rx="2" fill="${pal.accent}" opacity="${op.toFixed(2)}"/>`;
        });

        body += `<rect x="422" y="132" width="314" height="92" rx="10" fill="${pal.card}" stroke="${pal.border}"/>`;
        body += `<text x="436" y="152" fill="${pal.muted}" font-family="system-ui,sans-serif" font-size="11">${isEn ? 'Top Tools' : '常用工具'}</text>`;
        const top3 = pickWin.by_tool.slice(0, 3);
        const tTot = Math.max(1, pickWin.kpi.total_tokens);
        top3.forEach((item, idx) => {
          const yy = 171 + idx * 20;
          const pct = item.total_tokens / tTot;
          body += `<text x="436" y="${yy}" fill="${pal.text}" font-family="ui-monospace,monospace" font-size="11">${escXml(item.key)}</text>`;
          body += `<rect x="532" y="${yy - 8}" width="142" height="7" rx="3.5" fill="${pal.bg}"/>`;
          body += `<rect x="532" y="${yy - 8}" width="${Math.max(6, Math.round(142 * pct))}" height="7" rx="3.5" fill="${pal.accent}" opacity="${(1 - idx * 0.22).toFixed(2)}"/>`;
          body += `<text x="722" y="${yy}" text-anchor="end" fill="${pal.muted}" font-family="ui-monospace,monospace" font-size="10.5">${(pct * 100).toFixed(1)}%</text>`;
        });

        const slice = last365.slice(-260);
        const maxH = Math.max(1, ...slice.map((d) => d.entries.reduce((s, e) => s + e.totT, 0)));
        body += `<rect x="24" y="236" width="712" height="56" rx="10" fill="${pal.card}" stroke="${pal.border}"/>`;
        for (let col = 0; col < 52; col++) {
          for (let row = 0; row < 5; row++) {
            const d = slice[col * 5 + row];
            const v = d ? d.entries.reduce((s, e) => s + e.totT, 0) : 0;
            const op = v <= 0 ? 0.06 : 0.22 + 0.78 * Math.sqrt(v / maxH);
            body += `<rect x="${38 + col * 13.2}" y="${246 + row * 7.8}" width="9.6" height="5.8" rx="1.5" fill="${v <= 0 ? pal.muted : pal.accent}" opacity="${op.toFixed(2)}"/>`;
          }
        }
      }
    } else if (kind === 'trend') {
      const max30 = Math.max(1, ...w30.timeseries.map((p) => p.total_tokens));
      body += `<rect x="24" y="48" width="712" height="148" rx="10" fill="${pal.card}" stroke="${pal.border}"/>`;
      w30.timeseries.forEach((pt, idx) => {
        const bh = pt.total_tokens <= 0 ? 2 : Math.max(4, Math.round((pt.total_tokens / max30) * 104));
        const bx = 42 + idx * 22.8;
        const by = 176 - bh;
        const op = pt.total_tokens <= 0 ? 0.12 : 0.45 + 0.55 * (pt.total_tokens / max30);
        body += `<rect x="${bx.toFixed(1)}" y="${by}" width="15" height="${bh}" rx="3" fill="${pal.accent}" opacity="${op.toFixed(2)}"/>`;
      });
    } else if (kind === 'heatmap') {
      const maxH = Math.max(1, ...last365.map((d) => d.entries.reduce((s, e) => s + e.totT, 0)));
      body += `<rect x="24" y="48" width="712" height="122" rx="10" fill="${pal.card}" stroke="${pal.border}"/>`;
      for (let col = 0; col < 52; col++) {
        for (let row = 0; row < 7; row++) {
          const d = last365[col * 7 + row];
          const v = d ? d.entries.reduce((s, e) => s + e.totT, 0) : 0;
          const op = v <= 0 ? 0.08 : 0.22 + 0.78 * Math.sqrt(v / maxH);
          body += `<rect x="${40 + col * 13.1}" y="${64 + row * 13.2}" width="10" height="10" rx="2" fill="${v <= 0 ? pal.muted : pal.accent}" opacity="${op.toFixed(2)}"/>`;
        }
      }
    } else {
      const items = (kind === 'models' ? pickWin.by_model : pickWin.by_tool).slice(0, 6);
      const tot = Math.max(1, pickWin.kpi.total_tokens);
      body += `<rect x="24" y="48" width="712" height="180" rx="10" fill="${pal.card}" stroke="${pal.border}"/>`;
      items.forEach((item, idx) => {
        const yy = 76 + idx * 26;
        const pct = item.total_tokens / tot;
        body += `<text x="42" y="${yy}" fill="${pal.text}" font-family="ui-monospace,monospace" font-size="12">${escXml(item.key)}</text>`;
        body += `<rect x="235" y="${yy - 10}" width="370" height="9" rx="4.5" fill="${pal.bg}"/>`;
        body += `<rect x="235" y="${yy - 10}" width="${Math.max(8, Math.round(370 * pct))}" height="9" rx="4.5" fill="${pal.accent}" opacity="${(1 - idx * 0.12).toFixed(2)}"/>`;
        body += `<text x="718" y="${yy}" text-anchor="end" fill="${pal.muted}" font-family="ui-monospace,monospace" font-size="11.5">${fmtCompact(item.total_tokens)} (${(pct * 100).toFixed(1)}%)</text>`;
      });
    }

    return `<svg xmlns="http://www.w3.org/2000/svg" width="${W}" height="${H}" viewBox="0 0 ${W} ${H}">
      <rect width="${W}" height="${H}" rx="14" fill="${bgFill}" stroke="${strokeAttr}"/>
      ${header}
      ${body}
    </svg>`;
  }

  function getPricingList(): ModelPrice[] {
    return [...pricingState.entries()]
      .map(([model, r]) => ({
        id: `price-${model}`,
        model,
        input_cost_per_token: r.input / 1e6,
        output_cost_per_token: r.output / 1e6,
        cache_read_cost_per_token: r.cacheRead / 1e6,
        cache_read_price_set: true,
        cache_write_cost_per_token: r.cacheWrite / 1e6,
        source: r.source,
        is_override: r.isOverride,
        updated_at: r.updatedAt,
      }))
      .sort((a, b) => a.model.localeCompare(b.model));
  }

  function handleApi(
    method: string,
    pathname: string,
    params: URLSearchParams,
    isAuthed: boolean,
    body: Record<string, unknown>
  ): Response {
    if (pathname === '/api/tokenpulse/public-config') {
      return jsonResp({
        public_readonly: true,
        hub_version: 'v0.5.2',
        versioned_downloads: true,
        fx_rates: { CNY: 7.22, EUR: 0.92, JPY: 153.4, GBP: 0.79, HKD: 7.78, TWD: 32.4 },
        fx_sources: { CNY: 'ecb', EUR: 'ecb', JPY: 'ecb', GBP: 'ecb', HKD: 'ecb', TWD: 'ecb' },
        fx_updated_at: new Date().toISOString(),
        fx_sync_enabled: true,
      });
    }

    if ((pathname === '/api/tokenpulse/analytics' || pathname === '/api/tokenpulse/analytics/export') && !isAuthed) {
      const restrictedRange = ['today', 'yesterday', 'this_week', 'last_week', 'this_month', 'last_month', 'custom'].includes(
        params.get('range') || ''
      );
      if (restrictedRange || params.get('compare') || params.has('project') || params.has('session')) {
        return jsonResp({ message: 'Authentication required.' }, 401);
      }
    }

    if (pathname === '/api/tokenpulse/analytics') {
      return jsonResp(buildAnalytics(params, isAuthed));
    }

    if (pathname === '/api/tokenpulse/analytics/export') {
      const data = buildAnalytics(params, isAuthed);
      if (params.get('format') === 'json') return jsonResp(data);
      const lines = ['date,input_tokens,output_tokens,cache_read_tokens,cache_write_tokens,total_tokens,cost_usd'];
      for (const pt of data.timeseries) {
        lines.push(
          `${pt.timestamp.slice(0, 10)},${pt.input_tokens},${pt.output_tokens},${pt.cache_read_tokens},${pt.cache_write_tokens},${pt.total_tokens},${pt.cost_usd.toFixed(4)}`
        );
      }
      return new Response(lines.join('\n'), { headers: { 'Content-Type': 'text/csv; charset=utf-8' } });
    }

    if (pathname === '/api/tokenpulse/devices' && method === 'GET') {
      const now = Date.now();
      return jsonResp(
        devices.map((d) => ({
          id: d.id,
          name: d.name,
          owner: demoUser.id,
          group_name: d.group_name,
          tags: d.tags,
          os: d.os,
          arch: d.arch,
          agent_version: d.agent_version,
          active_tools: d.tools,
          last_seen: new Date(now - d.lastSeenMinAgo * 60000).toISOString(),
          online: d.online,
          disabled: d.disabled,
          deploy_mode: d.deploy_mode,
          can_self_update: d.deploy_mode === 'binary',
        }))
      );
    }

    if (pathname === '/api/tokenpulse/devices' && method === 'POST') {
      const newId = `dev-${Math.random().toString(36).slice(2, 8)}`;
      const created: DeviceDef = {
        id: newId,
        name: typeof body.name === 'string' && body.name ? body.name : 'new-device',
        os: 'linux',
        arch: 'amd64',
        online: true,
        disabled: false,
        deploy_mode: 'binary',
        group_name: typeof body.group_name === 'string' ? body.group_name : '',
        tags: Array.isArray(body.tags) ? body.tags.map(String) : [],
        lastSeenMinAgo: 0,
        agent_version: 'v0.5.2',
        tools: ['claude-code'],
        health: { status: 'ok', issue_count: 0, issue_codes: [] },
      };
      devices.push(created);
      return jsonResp({
        device_id: newId,
        device_token: `tp_dev_demo_${Math.random().toString(36).slice(2, 14)}`,
        name: created.name,
        group_name: created.group_name,
        tags: created.tags,
      });
    }

    const devMatch = pathname.match(/^\/api\/tokenpulse\/devices\/([^/]+)(\/.*)?$/);
    if (devMatch) {
      const id = decodeURIComponent(devMatch[1]);
      const sub = devMatch[2] || '';
      const dev = devices.find((d) => d.id === id);
      if (sub === '/health') {
        const now = Date.now();
        const mins = dev ? dev.lastSeenMinAgo : 1;
        return jsonResp({
          online: dev ? dev.online : true,
          disabled: dev ? dev.disabled : false,
          historical: false,
          last_seen_at: new Date(now - mins * 60000).toISOString(),
          received_at: new Date(now - mins * 60000).toISOString(),
          collection_health: {
            started_at: new Date(now - 9 * 86400000).toISOString(),
            heartbeat_interval_ms: 30000,
            shared_root_error: false,
            last_upload_at: new Date(now - mins * 60000).toISOString(),
            pending_records: 0,
            upload_failures: 0,
            tools: (dev ? dev.tools : ['claude-code']).map((tool) => ({
              tool,
              detected: true,
              readable: true,
              last_scan_at: new Date(now - mins * 60000).toISOString(),
              last_collected_at: new Date(now - (mins + 2) * 60000).toISOString(),
              read_errors: 0,
              parse_errors: 0,
              status: dev && !dev.online ? 'idle' : 'ok',
            })),
          },
        });
      }
      if (sub === '/rotate-token') {
        return jsonResp({ device_id: id, device_token: `tp_dev_demo_rotated_${Math.random().toString(36).slice(2, 10)}` });
      }
      if (sub === '/update') {
        if (dev) dev.agent_version = 'v0.5.2';
        return jsonResp({ ok: true, triggered: 1, skipped: 0, status: 'queued' });
      }
      if (method === 'PATCH' && dev) {
        if (typeof body.name === 'string') dev.name = body.name;
        if (typeof body.group_name === 'string') dev.group_name = body.group_name;
        if (Array.isArray(body.tags)) dev.tags = body.tags.map(String);
        if (typeof body.disabled === 'boolean') dev.disabled = body.disabled;
        return jsonResp({ id: dev.id, name: dev.name, online: dev.online, disabled: dev.disabled });
      }
      if (method === 'DELETE') {
        const idx = devices.findIndex((d) => d.id === id);
        if (idx >= 0) devices.splice(idx, 1);
        return new Response(null, { status: 204 });
      }
      return jsonResp({ id, name: dev ? dev.name : id, online: dev ? dev.online : true });
    }

    if (pathname === '/api/tokenpulse/pricing') {
      if (method === 'GET') return jsonResp(getPricingList());
      if (method === 'PUT' && typeof body.model === 'string' && body.model) {
        pricingState.set(body.model, {
          input: Number(body.input_cost_per_token || 0) * 1e6,
          output: Number(body.output_cost_per_token || 0) * 1e6,
          cacheRead: Number(body.cache_read_cost_per_token || 0) * 1e6,
          cacheWrite: Number(body.cache_write_cost_per_token || 0) * 1e6,
          source: 'manual',
          isOverride: true,
          updatedAt: new Date().toISOString(),
        });
        return jsonResp(getPricingList().find((p) => p.model === body.model));
      }
      if (method === 'DELETE') {
        const m = params.get('model');
        if (m && BASE_PRICING[m]) pricingState.set(m, { ...BASE_PRICING[m], updatedAt: new Date().toISOString() });
        else if (m) pricingState.delete(m);
        return new Response(null, { status: 204 });
      }
    }

    if (pathname === '/api/tokenpulse/pricing/sync') {
      return jsonResp({ ok: true, synced: pricingState.size, backfilled: 0 });
    }

    if (pathname === '/api/tokenpulse/updates' || pathname === '/api/tokenpulse/updates/check') {
      const outdated = devices.filter((d) => d.agent_version !== 'v0.5.2').length;
      return jsonResp({
        hub: {
          current_version: 'v0.5.2',
          latest_version: 'v0.5.2',
          update_available: false,
          deploy_mode: 'docker',
          can_self_update: false,
          webhook_enabled: true,
        },
        latest_release: {
          version: 'v0.5.2',
          tag_name: 'v0.5.2',
          name: 'v0.5.2 — Cost Breakdown & Semantic Palettes',
          body: 'Upgraded Token Split, Trend & Efficiency views with four-way cost attribution, semantic cache hit scales, and offline brand icons.',
          html_url: 'https://github.com/TJRedwolf/tokenpulse/releases/tag/v0.5.2',
          published_at: new Date(Date.now() - 2 * 86400000).toISOString(),
        },
        checked_at: new Date().toISOString(),
        check_enabled: true,
        outdated_devices: outdated,
      });
    }

    if (pathname.startsWith('/api/tokenpulse/updates/')) {
      for (const d of devices) d.agent_version = 'v0.5.2';
      return jsonResp({ ok: true, triggered: 1, skipped: 0, status: 'queued' });
    }

    if (pathname === '/api/tokenpulse/me') {
      if (method === 'PATCH') {
        if (typeof body.name === 'string') profileState.name = body.name;
        if (typeof body.share_team_view === 'boolean') profileState.share_team_view = body.share_team_view;
        if (body.project_aliases && typeof body.project_aliases === 'object') {
          profileState.project_aliases = body.project_aliases as Record<string, string>;
        }
      }
      return jsonResp(profileState);
    }

    if (pathname === '/api/tokenpulse/me/page') {
      if (method === 'PUT') {
        publicPageState = { ...publicPageState, ...(body as Partial<ProfilePageSettings>), enabled: true };
      } else if (method === 'DELETE') {
        publicPageState = { ...publicPageState, enabled: false };
      }
      return jsonResp(publicPageState);
    }

    if (pathname === '/api/tokenpulse/me/card.svg') {
      return new Response(renderDemoCardSvg(params), {
        headers: { 'Content-Type': 'image/svg+xml; charset=utf-8' },
      });
    }

    if (pathname === '/api/tokenpulse/fx/sync') {
      return jsonResp({
        fx_rates: { CNY: 7.22, EUR: 0.92, JPY: 153.4, GBP: 0.79, HKD: 7.78, TWD: 32.4 },
        fx_sources: { CNY: 'ecb', EUR: 'ecb', JPY: 'ecb', GBP: 'ecb', HKD: 'ecb', TWD: 'ecb' },
        fx_updated_at: new Date().toISOString(),
        fx_sync_enabled: true,
      });
    }

    if (pathname === '/api/tokenpulse/notify/budgets/status') {
      return jsonResp(isAuthed ? computeBudgetStatuses() : []);
    }
    if (pathname === '/api/tokenpulse/notify/budgets') {
      if (method === 'GET') return jsonResp(budgetsState);
      if (method === 'POST') {
        const item: BudgetDTO = {
          id: `bud-${Math.random().toString(36).slice(2, 8)}`,
          name: 'New Budget',
          scope: 'personal',
          metric: 'cost',
          period: 'month',
          limit: 200,
          thresholds: [80, 100],
          tz: 'Asia/Shanghai',
          locale: 'zh',
          channel_ids: [],
          enabled: true,
          ...(body as Partial<BudgetDTO>),
        };
        budgetsState.push(item);
        return jsonResp(item);
      }
    }
    const budM = pathname.match(/^\/api\/tokenpulse\/notify\/budgets\/([^/]+)$/);
    if (budM) {
      const id = decodeURIComponent(budM[1]);
      const idx = budgetsState.findIndex((b) => b.id === id);
      if (method === 'PATCH' && idx >= 0) {
        budgetsState[idx] = { ...budgetsState[idx], ...(body as Partial<BudgetDTO>) };
        return jsonResp(budgetsState[idx]);
      }
      if (method === 'DELETE') {
        if (idx >= 0) budgetsState.splice(idx, 1);
        return new Response(null, { status: 204 });
      }
    }

    if (pathname === '/api/tokenpulse/notify/channels') {
      if (method === 'GET') return jsonResp(notifyChannels);
      if (method === 'POST') {
        const item: NotificationChannelDTO = {
          id: `ch-${Math.random().toString(36).slice(2, 8)}`,
          name: typeof body.name === 'string' && body.name ? body.name : 'New Channel',
          type: (body.type as NotificationChannelDTO['type']) || 'webhook',
          url_masked: 'https://****/webhook',
          chat_id: typeof body.chat_id === 'string' ? body.chat_id : '',
          secret_set: Boolean(body.secret),
          enabled: body.enabled !== false,
          last_status: 'ok',
        };
        notifyChannels.push(item);
        return jsonResp(item);
      }
    }
    const chM = pathname.match(/^\/api\/tokenpulse\/notify\/channels\/([^/]+)(\/test)?$/);
    if (chM) {
      const id = decodeURIComponent(chM[1]);
      if (chM[2] === '/test') return jsonResp({ ok: true });
      const idx = notifyChannels.findIndex((c) => c.id === id);
      if (method === 'PATCH' && idx >= 0) {
        notifyChannels[idx] = { ...notifyChannels[idx], ...(body as Partial<NotificationChannelDTO>) };
        return jsonResp(notifyChannels[idx]);
      }
      if (method === 'DELETE') {
        if (idx >= 0) notifyChannels.splice(idx, 1);
        return new Response(null, { status: 204 });
      }
    }

    if (pathname === '/api/tokenpulse/notify/reports') {
      if (method === 'GET') return jsonResp(reportsState);
      if (method === 'POST') {
        const item: ReportScheduleDTO = {
          id: `rep-${Math.random().toString(36).slice(2, 8)}`,
          name: 'Scheduled Digest',
          scope: 'personal',
          frequency: 'weekly',
          hour: 9,
          weekday: 1,
          tz: 'Asia/Shanghai',
          include_cost: true,
          locale: 'zh',
          channel_ids: [],
          enabled: true,
          ...(body as Partial<ReportScheduleDTO>),
        };
        reportsState.push(item);
        return jsonResp(item);
      }
    }
    const repM = pathname.match(/^\/api\/tokenpulse\/notify\/reports\/([^/]+)(\/send)?$/);
    if (repM) {
      const id = decodeURIComponent(repM[1]);
      if (repM[2] === '/send') return jsonResp({ ok: true });
      const idx = reportsState.findIndex((r) => r.id === id);
      if (method === 'PATCH' && idx >= 0) {
        reportsState[idx] = { ...reportsState[idx], ...(body as Partial<ReportScheduleDTO>) };
        return jsonResp(reportsState[idx]);
      }
      if (method === 'DELETE') {
        if (idx >= 0) reportsState.splice(idx, 1);
        return new Response(null, { status: 204 });
      }
    }

    if (pathname === '/api/tokenpulse/notify/device-alerts') {
      if (method === 'GET') return jsonResp(deviceAlertsState);
      if (method === 'POST') {
        const item: DeviceAlertDTO = {
          id: `dalert-${Math.random().toString(36).slice(2, 8)}`,
          name: 'Device Health Alert',
          scope: 'personal',
          device_ids: [],
          offline_minutes: 30,
          notify_recovery: true,
          include_health_errors: true,
          tz: 'Asia/Shanghai',
          locale: 'zh',
          channel_ids: [],
          enabled: true,
          ...(body as Partial<DeviceAlertDTO>),
        };
        deviceAlertsState.push(item);
        return jsonResp(item);
      }
    }
    const daM = pathname.match(/^\/api\/tokenpulse\/notify\/device-alerts\/([^/]+)$/);
    if (daM) {
      const id = decodeURIComponent(daM[1]);
      const idx = deviceAlertsState.findIndex((a) => a.id === id);
      if (method === 'PATCH' && idx >= 0) {
        deviceAlertsState[idx] = { ...deviceAlertsState[idx], ...(body as Partial<DeviceAlertDTO>) };
        return jsonResp(deviceAlertsState[idx]);
      }
      if (method === 'DELETE') {
        if (idx >= 0) deviceAlertsState.splice(idx, 1);
        return new Response(null, { status: 204 });
      }
    }

    if (pathname === '/api/collections/users/auth-with-password') {
      const id = String(body.identity || '').trim().toLowerCase();
      const pw = String(body.password || '');
      if ((id === 'demo' || id === 'alex@tokenpulse.dev') && pw === 'demo') {
        return jsonResp({ token: 'demo-token', record: demoUser });
      }
      return jsonResp({ message: 'Authentication failed. Demo admin: demo / demo' }, 400);
    }

    if (pathname === '/api/collections/users/auth-refresh') {
      if (isAuthed) return jsonResp({ token: 'demo-token', record: demoUser });
      return jsonResp({ message: 'Authentication required.' }, 401);
    }

    return jsonResp({ ok: true });
  }

  // Default admin auto-login (sign out anytime in the sidebar to preview guest read-only mode)
  try {
    if (!localStorage.getItem('tokenpulse_auth_token')) {
      localStorage.setItem('tokenpulse_auth_token', 'demo-token');
      localStorage.setItem('tokenpulse_auth_user', JSON.stringify(demoUser));
    }
  } catch {
    // ignore storage errors in restricted contexts
  }

  const origFetch = window.fetch.bind(window);
  window.fetch = async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const rawUrl = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url;
    let parsed: URL;
    try {
      parsed = new URL(rawUrl, window.location.href);
    } catch {
      return origFetch(input, init);
    }
    if (!parsed.pathname.startsWith('/api/')) {
      return origFetch(input, init);
    }
    if (init?.signal?.aborted) {
      throw new DOMException('Aborted', 'AbortError');
    }
    const method = (init?.method ?? (input instanceof Request ? input.method : 'GET')).toUpperCase();
    const headers = new Headers(init?.headers ?? (input instanceof Request ? input.headers : undefined));
    const isAuthed = headers.get('Authorization') === 'Bearer demo-token';
    let body: Record<string, unknown> = {};
    if (typeof init?.body === 'string') {
      try {
        body = JSON.parse(init.body) as Record<string, unknown>;
      } catch {
        // ignore non-json payload
      }
    }
    await new Promise((r) => setTimeout(r, 30));
    if (init?.signal?.aborted) {
      throw new DOMException('Aborted', 'AbortError');
    }
    return handleApi(method, parsed.pathname, parsed.searchParams, isAuthed, body);
  };

  // Subtle floating demo pill
  const isEn = document.documentElement.lang === 'en';
  const badge = document.createElement('a');
  badge.href = 'https://github.com/TJRedwolf/tokenpulse';
  badge.target = '_blank';
  badge.rel = 'noreferrer';
  badge.textContent = isEn
    ? 'Live Demo · Admin (demo/demo) · GitHub ↗'
    : '在线演示 · 已自动登录管理员 (demo/demo) · GitHub ↗';
  badge.style.cssText =
    'position:fixed;right:14px;bottom:14px;z-index:9999;padding:6px 12px;border-radius:999px;background:rgba(24,24,27,.86);color:#fafafa;font-size:12px;text-decoration:none;border:1px solid rgba(255,255,255,.16);backdrop-filter:blur(8px);box-shadow:0 4px 16px rgba(0,0,0,.25)';
  const mountBadge = () => document.body?.appendChild(badge);
  if (document.body) mountBadge();
  else document.addEventListener('DOMContentLoaded', mountBadge);
}
