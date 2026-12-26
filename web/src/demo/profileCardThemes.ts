export interface CardPalette {
  background: string;
  surface: string;
  border: string;
  surfaceBorder: string;
  track: string;
  ink: string;
  muted: string;
  accent: string;
  accentInk: string;
  badgeLeftBg: string;
  badgeLeftInk: string;
  scale: [string, string, string, string, string];
  series: [string, string, string, string, string, string];
  composition: [string, string, string, string];
}

export interface DemoCardActivity {
  firstDay: Date;
  days: number[]; // length 365
  totalTokens: number;
  inputTokens: number;
  outputTokens: number;
  cacheReadTokens: number;
  cacheWriteTokens: number;
  totalCostUSD: number;
  activeDays: number;
  currentStreak: number;
  longestStreak: number;
}

export interface DemoBreakdownItem {
  name: string;
  tokens: number;
  other?: boolean;
}

export interface DemoCardBreakdown {
  endDate: Date;
  totalTokens: number;
  items: DemoBreakdownItem[];
}

export interface DemoCardOptions {
  kind: string;
  locale: 'zh' | 'en';
  theme: 'auto' | 'light' | 'dark';
  skin: string;
  accent: string;
  compact: boolean;
  hideBorder: boolean;
  transparentBg: boolean;
  showCost: boolean;
  range: string;
  metric: string;
}

export const CARD_W = 760;
export const TREND_DAYS = 30;
export const FONT_STACK =
  "-apple-system, BlinkMacSystemFont, 'Segoe UI', 'PingFang SC', 'Hiragino Sans GB', 'Microsoft YaHei', system-ui, sans-serif";

export const PROFILE_SKINS: Record<string, { light: CardPalette; dark: CardPalette }> = {
  default: {
    light: {
      background: '#ffffff',
      surface: '#f8fafc',
      border: '#dfe3e8',
      surfaceBorder: '#e5e9ef',
      track: '#eef2f6',
      ink: '#18181b',
      muted: '#596473',
      accent: '#047857',
      accentInk: '#ffffff',
      badgeLeftBg: '#f4f4f5',
      badgeLeftInk: '#18181b',
      scale: ['#ebedf0', '#a7f3d0', '#42d9a0', '#10a873', '#047857'],
      series: ['#059669', '#2563eb', '#d97706', '#7c3aed', '#db2777', '#94a3b8'],
      composition: ['#2563eb', '#059669', '#7c3aed', '#d97706'],
    },
    dark: {
      background: '#111113',
      surface: '#18181b',
      border: '#303037',
      surfaceBorder: '#27272e',
      track: '#232329',
      ink: '#fafafa',
      muted: '#a1a1aa',
      accent: '#34d399',
      accentInk: '#052e16',
      badgeLeftBg: '#202024',
      badgeLeftInk: '#f4f4f5',
      scale: ['#27272a', '#064e3b', '#047857', '#10b981', '#6ee7b7'],
      series: ['#34d399', '#60a5fa', '#fbbf24', '#a78bfa', '#f472b6', '#71717a'],
      composition: ['#60a5fa', '#34d399', '#a78bfa', '#fbbf24'],
    },
  },
  github: {
    light: {
      background: '#ffffff',
      surface: '#f6f8fa',
      border: '#d0d7de',
      surfaceBorder: '#d8dee4',
      track: '#eaeef2',
      ink: '#1f2328',
      muted: '#59636e',
      accent: '#1a7f37',
      accentInk: '#ffffff',
      badgeLeftBg: '#f6f8fa',
      badgeLeftInk: '#1f2328',
      scale: ['#ebedf0', '#9be9a8', '#40c463', '#30a14e', '#216e39'],
      series: ['#1f883d', '#0969da', '#9a6700', '#8250df', '#bf3989', '#6e7781'],
      composition: ['#0969da', '#1a7f37', '#8250df', '#9a6700'],
    },
    dark: {
      background: '#0d1117',
      surface: '#161b22',
      border: '#30363d',
      surfaceBorder: '#21262d',
      track: '#21262d',
      ink: '#e6edf3',
      muted: '#8b949e',
      accent: '#3fb950',
      accentInk: '#041f0b',
      badgeLeftBg: '#161b22',
      badgeLeftInk: '#e6edf3',
      scale: ['#161b22', '#0e4429', '#006d32', '#26a641', '#39d353'],
      series: ['#3fb950', '#58a6ff', '#d29922', '#bc8cff', '#f778ba', '#8b949e'],
      composition: ['#58a6ff', '#3fb950', '#bc8cff', '#d29922'],
    },
  },
  tokyo: {
    light: {
      background: '#e1e2e7',
      surface: '#d5d6db',
      border: '#b4b5b9',
      surfaceBorder: '#c4c6cd',
      track: '#cbccd1',
      ink: '#3760bf',
      muted: '#6172b0',
      accent: '#2e7de9',
      accentInk: '#ffffff',
      badgeLeftBg: '#d5d6db',
      badgeLeftInk: '#3760bf',
      scale: ['#cbccd1', '#a8c5f0', '#76a7ee', '#4b8ceb', '#2e7de9'],
      series: ['#2e7de9', '#587539', '#8c6c3e', '#9854f1', '#f52a65', '#6172b0'],
      composition: ['#2e7de9', '#587539', '#9854f1', '#8c6c3e'],
    },
    dark: {
      background: '#1a1b26',
      surface: '#24283b',
      border: '#3b4261',
      surfaceBorder: '#2f3549',
      track: '#292e42',
      ink: '#c0caf5',
      muted: '#7aa2f7',
      accent: '#7dcfff',
      accentInk: '#15161e',
      badgeLeftBg: '#24283b',
      badgeLeftInk: '#c0caf5',
      scale: ['#292e42', '#283b5c', '#3d59a1', '#5da3e8', '#7dcfff'],
      series: ['#7aa2f7', '#9ece6a', '#e0af68', '#bb9af7', '#f7768e', '#565f89'],
      composition: ['#7aa2f7', '#9ece6a', '#bb9af7', '#e0af68'],
    },
  },
  dracula: {
    light: {
      background: '#f8f8f2',
      surface: '#efefea',
      border: '#d5d3dc',
      surfaceBorder: '#dfdde6',
      track: '#e6e4ed',
      ink: '#282a36',
      muted: '#6272a4',
      accent: '#7c3aed',
      accentInk: '#ffffff',
      badgeLeftBg: '#eceaf2',
      badgeLeftInk: '#282a36',
      scale: ['#e6e4ed', '#ddd6fe', '#c4b5fd', '#a78bfa', '#7c3aed'],
      series: ['#7c3aed', '#db2777', '#059669', '#d97706', '#0284c7', '#6272a4'],
      composition: ['#0284c7', '#059669', '#7c3aed', '#d97706'],
    },
    dark: {
      background: '#282a36',
      surface: '#313444',
      border: '#44475a',
      surfaceBorder: '#3b3e50',
      track: '#3a3d4e',
      ink: '#f8f8f2',
      muted: '#9ea8c9',
      accent: '#bd93f9',
      accentInk: '#1e1f29',
      badgeLeftBg: '#343746',
      badgeLeftInk: '#f8f8f2',
      scale: ['#3a3d4e', '#4e3f72', '#6e56a4', '#9575d6', '#bd93f9'],
      series: ['#bd93f9', '#ff79c6', '#50fa7b', '#ffb86c', '#8be9fd', '#6272a4'],
      composition: ['#8be9fd', '#50fa7b', '#bd93f9', '#ffb86c'],
    },
  },
  nord: {
    light: {
      background: '#eceff4',
      surface: '#e5e9f0',
      border: '#d8dee9',
      surfaceBorder: '#cfd6e4',
      track: '#d8dee9',
      ink: '#2e3440',
      muted: '#4c566a',
      accent: '#5e81ac',
      accentInk: '#ffffff',
      badgeLeftBg: '#e5e9f0',
      badgeLeftInk: '#2e3440',
      scale: ['#d8dee9', '#bdd1e2', '#9bb8d3', '#7b9dc0', '#5e81ac'],
      series: ['#5e81ac', '#81a1c1', '#a3be8c', '#b48ead', '#d08770', '#4c566a'],
      composition: ['#5e81ac', '#6f9660', '#9c6f95', '#c4795d'],
    },
    dark: {
      background: '#2e3440',
      surface: '#3b4252',
      border: '#4c566a',
      surfaceBorder: '#434c5e',
      track: '#434c5e',
      ink: '#eceff4',
      muted: '#a5b1c2',
      accent: '#88c0d0',
      accentInk: '#242933',
      badgeLeftBg: '#3b4252',
      badgeLeftInk: '#eceff4',
      scale: ['#3b4252', '#3b5668', '#4f7a90', '#6ba0b4', '#88c0d0'],
      series: ['#88c0d0', '#81a1c1', '#a3be8c', '#b48ead', '#ebcb8b', '#7b88a1'],
      composition: ['#81a1c1', '#a3be8c', '#b48ead', '#ebcb8b'],
    },
  },
  catppuccin: {
    light: {
      background: '#eff1f5',
      surface: '#e6e9ef',
      border: '#ccd0da',
      surfaceBorder: '#d6dae4',
      track: '#dce0e8',
      ink: '#4c4f69',
      muted: '#6c6f85',
      accent: '#179299',
      accentInk: '#ffffff',
      badgeLeftBg: '#e6e9ef',
      badgeLeftInk: '#4c4f69',
      scale: ['#dce0e8', '#a4d8d8', '#6cc2c2', '#3ca9ae', '#179299'],
      series: ['#179299', '#1e66f5', '#df8e1d', '#8839ef', '#ea76cb', '#8c8fa1'],
      composition: ['#1e66f5', '#40a02b', '#8839ef', '#df8e1d'],
    },
    dark: {
      background: '#1e1e2e',
      surface: '#262637',
      border: '#45475a',
      surfaceBorder: '#313244',
      track: '#313244',
      ink: '#cdd6f4',
      muted: '#a6adc8',
      accent: '#94e2d5',
      accentInk: '#11111b',
      badgeLeftBg: '#262637',
      badgeLeftInk: '#cdd6f4',
      scale: ['#313244', '#2b5058', '#417f84', '#64b2ae', '#94e2d5'],
      series: ['#94e2d5', '#89b4fa', '#f9e2af', '#cba6f7', '#f5c2e7', '#7f849c'],
      composition: ['#89b4fa', '#a6e3a1', '#cba6f7', '#f9e2af'],
    },
  },
};

function parseHexRGB(hex: string): [number, number, number] | null {
  const clean = hex.replace(/^#/, '');
  if (!/^[0-9a-fA-F]{6}$/.test(clean)) return null;
  const v = Number.parseInt(clean, 16);
  return [(v >> 16) & 0xff, (v >> 8) & 0xff, v & 0xff];
}

function blendHex(fromHex: string, toHex: string, t: number): string {
  const a = parseHexRGB(fromHex);
  const b = parseHexRGB(toHex);
  if (!a || !b) return toHex;
  const ch = (i: number) =>
    Math.max(0, Math.min(255, Math.round(a[i] + (b[i] - a[i]) * t)))
      .toString(16)
      .padStart(2, '0');
  return `#${ch(0)}${ch(1)}${ch(2)}`;
}

function contrastInk(hex: string): string {
  const rgb = parseHexRGB(hex);
  if (!rgb) return '#ffffff';
  const lum = 0.299 * rgb[0] + 0.587 * rgb[1] + 0.114 * rgb[2];
  return lum >= 160 ? '#111113' : '#ffffff';
}

export function applyAccent(base: CardPalette, accentHex: string, isDark: boolean): CardPalette {
  if (!/^[0-9a-fA-F]{6}$/.test(accentHex)) return base;
  const color = `#${accentHex.toLowerCase()}`;
  const out: CardPalette = {
    ...base,
    scale: [...base.scale],
    series: [...base.series],
    composition: [...base.composition],
    accent: color,
    accentInk: contrastInk(color),
  };
  out.series[0] = color;
  if (isDark) {
    out.scale[1] = blendHex(base.scale[0], color, 0.3);
    out.scale[2] = blendHex(base.scale[0], color, 0.55);
    out.scale[3] = blendHex(base.scale[0], color, 0.8);
    out.scale[4] = color;
  } else {
    out.scale[1] = blendHex(base.background, color, 0.24);
    out.scale[2] = blendHex(base.background, color, 0.48);
    out.scale[3] = blendHex(base.background, color, 0.74);
    out.scale[4] = color;
  }
  return out;
}

export function esc(s: string): string {
  return s
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}

export function fmtCommas(v: number): string {
  return Math.round(v).toLocaleString('en-US');
}

export function fmtCompact(v: number): string {
  if (v >= 999_995_000) return `${(v / 1_000_000_000).toFixed(2)}B`;
  if (v >= 999_950) return `${(v / 1_000_000).toFixed(2)}M`;
  if (v >= 1_000) return `${(v / 1_000).toFixed(1)}K`;
  return String(Math.round(v));
}

export function fmtUSD(cost: number): string {
  if (!Number.isFinite(cost) || cost <= 0) return '$0.00';
  if (cost < 0.01) return `$${cost.toFixed(4)}`;
  return `$${cost.toLocaleString('en-US', { minimumFractionDigits: 2, maximumFractionDigits: 2 })}`;
}

export function fmtDateYMD(d: Date): string {
  const y = d.getFullYear();
  const m = String(d.getMonth() + 1).padStart(2, '0');
  const day = String(d.getDate()).padStart(2, '0');
  return `${y}-${m}-${day}`;
}

export function fmtDateMD(d: Date): string {
  return `${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`;
}

export function addDays(d: Date, days: number): Date {
  const next = new Date(d.getTime());
  next.setDate(next.getDate() + days);
  return next;
}

export function truncateLabel(raw: string, maxUnits: number): string {
  let out = '';
  let units = 0;
  for (const ch of raw) {
    const step = ch.codePointAt(0)! > 0x7f ? 2 : 1;
    if (units + step > maxUnits) return `${out}…`;
    out += ch;
    units += step;
  }
  return raw;
}

export function estimateTextPx(raw: string, fontSize: number): number {
  let units = 0;
  for (const ch of raw) {
    const cp = ch.codePointAt(0)!;
    if (cp > 0x7f) units += 1.02;
    else if (' .:,!ilI|'.includes(ch)) units += 0.34;
    else if ('mwMW%'.includes(ch)) units += 0.82;
    else if (ch >= 'A' && ch <= 'Z') units += 0.68;
    else if (ch >= '0' && ch <= '9') units += 0.62;
    else units += 0.56;
  }
  return Math.ceil(units * fontSize);
}

export function collapseItems(items: DemoBreakdownItem[], limit: number): DemoBreakdownItem[] {
  if (items.length <= limit) return items;
  const out = items.slice(0, limit - 1);
  const rest = items.slice(limit - 1).reduce((s, it) => s + it.tokens, 0);
  if (rest > 0) out.push({ name: 'Other', tokens: rest, other: true });
  return out;
}
