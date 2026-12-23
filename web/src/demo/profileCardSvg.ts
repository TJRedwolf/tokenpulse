import { resolveModelIconKey, resolveToolIconKey, scopeSvgIds, type SvgIconDef } from '@/lib/brandIcons';
import { MODEL_ICON_SVGS, TOOL_ICON_SVGS } from '@/lib/brandIconSvgs';

interface CardPalette {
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

const CARD_W = 760;
const TREND_DAYS = 30;
const FONT_STACK =
  "-apple-system, BlinkMacSystemFont, 'Segoe UI', 'PingFang SC', 'Hiragino Sans GB', 'Microsoft YaHei', system-ui, sans-serif";

const PROFILE_SKINS: Record<string, { light: CardPalette; dark: CardPalette }> = {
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

function applyAccent(base: CardPalette, accentHex: string, isDark: boolean): CardPalette {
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

function esc(s: string): string {
  return s
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}

function fmtCommas(v: number): string {
  return Math.round(v).toLocaleString('en-US');
}

function fmtCompact(v: number): string {
  if (v >= 999_995_000) return `${(v / 1_000_000_000).toFixed(2)}B`;
  if (v >= 999_950) return `${(v / 1_000_000).toFixed(2)}M`;
  if (v >= 1_000) return `${(v / 1_000).toFixed(1)}K`;
  return String(Math.round(v));
}

function fmtUSD(cost: number): string {
  if (!Number.isFinite(cost) || cost <= 0) return '$0.00';
  if (cost < 0.01) return `$${cost.toFixed(4)}`;
  return `$${cost.toLocaleString('en-US', { minimumFractionDigits: 2, maximumFractionDigits: 2 })}`;
}

function fmtDateYMD(d: Date): string {
  const y = d.getFullYear();
  const m = String(d.getMonth() + 1).padStart(2, '0');
  const day = String(d.getDate()).padStart(2, '0');
  return `${y}-${m}-${day}`;
}

function fmtDateMD(d: Date): string {
  return `${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`;
}

function addDays(d: Date, days: number): Date {
  const next = new Date(d.getTime());
  next.setDate(next.getDate() + days);
  return next;
}

function truncateLabel(raw: string, maxUnits: number): string {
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

function estimateTextPx(raw: string, fontSize: number): number {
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

function collapseItems(items: DemoBreakdownItem[], limit: number): DemoBreakdownItem[] {
  if (items.length <= limit) return items;
  const out = items.slice(0, limit - 1);
  const rest = items.slice(limit - 1).reduce((s, it) => s + it.tokens, 0);
  if (rest > 0) out.push({ name: 'Other', tokens: rest, other: true });
  return out;
}

class SvgBuilder {
  private buf: string[] = [];
  pal: CardPalette;
  lightPal: CardPalette;
  darkPal: CardPalette;
  zh: boolean;
  auto: boolean;
  compact: boolean;
  transparentBg: boolean;

  constructor(opts: DemoCardOptions) {
    const skin = PROFILE_SKINS[opts.skin] ?? PROFILE_SKINS.default;
    this.lightPal = applyAccent(skin.light, opts.accent, false);
    this.darkPal = applyAccent(skin.dark, opts.accent, true);
    this.pal = opts.theme === 'dark' ? this.darkPal : this.lightPal;
    this.zh = opts.locale === 'zh';
    this.auto = opts.theme === 'auto';
    this.compact = opts.compact;
    this.transparentBg = opts.transparentBg;
  }

  label(zh: string, en: string): string {
    return this.zh ? zh : en;
  }

  write(s: string): void {
    this.buf.push(s);
  }

  toString(): string {
    return this.buf.join('');
  }

  cls(themeClass: string, numeric = false): string {
    const parts: string[] = [];
    if (this.auto && themeClass) parts.push(themeClass);
    if (numeric) parts.push('num');
    return parts.length ? ` class="${parts.join(' ')}"` : '';
  }

  text(
    x: number,
    y: number,
    size: number,
    weight: number,
    color: string,
    themeClass: string,
    numeric: boolean,
    anchor: 'start' | 'middle' | 'end',
    value: string
  ): void {
    this.write(
      `<text x="${x}" y="${y}" font-size="${size}" font-weight="${weight}" fill="${color}"${this.cls(themeClass, numeric)} text-anchor="${anchor}">${esc(value)}</text>`
    );
  }

  surfaceRect(x: number, y: number, w: number, h: number, rx: number): void {
    const fill = this.transparentBg ? 'none' : this.pal.surface;
    const cls = this.transparentBg ? 'surface-stroke' : 'surface-fill surface-stroke';
    this.write(
      `<rect x="${x}" y="${y}" width="${w}" height="${h}" rx="${rx}" fill="${fill}" stroke="${this.pal.surfaceBorder}"${this.cls(cls)}/>`
    );
  }

  writeStyles(): void {
    if (!this.auto) {
      this.write('<style>.num{font-variant-numeric:tabular-nums}</style>');
      return;
    }
    const vars = (p: CardPalette) =>
      `--bg:${p.background};--surface:${p.surface};--border:${p.border};--sborder:${p.surfaceBorder};--track:${p.track};--ink:${p.ink};--muted:${p.muted};--accent:${p.accent};--aink:${p.accentInk};--blbg:${p.badgeLeftBg};--blink:${p.badgeLeftInk};` +
      p.scale.map((c, i) => `--s${i}:${c}`).join(';') +
      ';' +
      p.series.map((c, i) => `--c${i}:${c}`).join(';') +
      ';' +
      p.composition.map((c, i) => `--m${i}:${c}`).join(';');
    this.write(
      `<style>:root{color-scheme:light dark;${vars(this.lightPal)}}@media (prefers-color-scheme:dark){:root{${vars(this.darkPal)}}}.num{font-variant-numeric:tabular-nums}.bg-fill{fill:var(--bg)}.bg-stroke{stroke:var(--border)}.surface-fill{fill:var(--surface)}.surface-stroke{stroke:var(--sborder)}.track-fill{fill:var(--track)}.divider{stroke:var(--border)}.accent-stroke{stroke:var(--accent)}.ink{fill:var(--ink)}.muted{fill:var(--muted)}.icon-ink{color:var(--ink)}.accent{fill:var(--accent)}.accent-ink{fill:var(--aink)}.blbg{fill:var(--blbg)}.blink{fill:var(--blink)}.s0{fill:var(--s0)}.s1{fill:var(--s1)}.s2{fill:var(--s2)}.s3{fill:var(--s3)}.s4{fill:var(--s4)}.c0{fill:var(--c0)}.c1{fill:var(--c1)}.c2{fill:var(--c2)}.c3{fill:var(--c3)}.c4{fill:var(--c4)}.c5{fill:var(--c5)}.m0{fill:var(--m0)}.m1{fill:var(--m1)}.m2{fill:var(--m2)}.m3{fill:var(--m3)}</style>`
    );
  }

  startCard(width: number, height: number, title: string, rightMeta: string, opts: DemoCardOptions): void {
    this.write(
      `<svg xmlns="http://www.w3.org/2000/svg" width="${width}" height="${height}" viewBox="0 0 ${width} ${height}" preserveAspectRatio="xMidYMid meet" role="img" font-family="${FONT_STACK}"><title>TokenPulse · ${esc(title)}</title>`
    );
    this.writeStyles();
    const bgFill = opts.transparentBg ? 'none' : this.pal.background;
    const bgStroke = opts.hideBorder ? 'none' : this.pal.border;
    const bgClasses: string[] = [];
    if (!opts.transparentBg) bgClasses.push('bg-fill');
    if (!opts.hideBorder) bgClasses.push('bg-stroke');
    this.write(
      `<rect x="0.5" y="0.5" width="${width - 1}" height="${height - 1}" rx="16" fill="${bgFill}" stroke="${bgStroke}"${this.cls(bgClasses.join(' '))}/>`
    );

    const logoY = this.compact ? 12 : 16;
    const textY = this.compact ? 28 : 32;
    const dividerY = this.compact ? 42 : 50;
    this.write(
      `<g transform="translate(24,${logoY})"><rect x="1" y="1" width="20" height="20" rx="5.5" fill="#18181b" stroke="#3f3f46" stroke-width="1.25"/><path d="M4.8 11.5H7.6L9.6 7L12.4 15L14.3 11.5H17.2" stroke="${this.pal.accent}" stroke-width="2" stroke-linejoin="round" stroke-linecap="round" fill="none"${this.cls('accent-stroke')}/><circle cx="9.6" cy="7" r="1.2" fill="${this.pal.accent}"${this.cls('accent')}/></g>`
    );
    this.text(54, textY, 16, 700, this.pal.ink, 'ink', false, 'start', 'TokenPulse');
    this.write(
      `<line x1="152" y1="${textY - 12}" x2="152" y2="${textY + 2}" stroke="${this.pal.border}"${this.cls('divider')} opacity="0.7"/>`
    );
    this.text(164, textY, 14, 600, this.pal.muted, 'muted', false, 'start', title);
    this.text(width - 24, textY, 12, 500, this.pal.muted, 'muted', true, 'end', rightMeta);
    this.write(
      `<path d="M24 ${dividerY}H${width - 24}" stroke="${this.pal.border}"${this.cls('divider')} opacity="0.65"/>`
    );
  }

  renderBrandIcon(x: number, y: number, size: number, def: SvgIconDef | undefined, scope: string): void {
    if (!def) return;
    const body = scopeSvgIds(def.body, scope);
    const fillAttr = def.fill ? ` fill="${def.fill}"` : ' fill="none"';
    const ruleAttr = def.fillRule ? ` fill-rule="${def.fillRule}"` : '';
    const colorAttr = this.auto ? '' : ` style="color:${this.pal.ink}"`;
    this.write(
      `<svg x="${x}" y="${y}" width="${size}" height="${size}" viewBox="${def.viewBox}"${fillAttr}${ruleAttr}${colorAttr}${this.cls('icon-ink')}>${body}</svg>`
    );
  }

  renderToolIcon(x: number, y: number, size: number, tool: string, scope: string): void {
    const key = resolveToolIconKey(tool);
    if (key) this.renderBrandIcon(x, y, size, TOOL_ICON_SVGS[key], scope);
  }

  renderModelIcon(x: number, y: number, size: number, model: string, scope: string): void {
    const key = resolveModelIconKey(model);
    if (key) this.renderBrandIcon(x, y, size, MODEL_ICON_SVGS[key], scope);
  }

  renderCompositionBar(clipId: string, x: number, y: number, w: number, h: number, act: DemoCardActivity): void {
    const rx = Math.floor(h / 2);
    this.write(`<defs><clipPath id="${clipId}"><rect x="${x}" y="${y}" width="${w}" height="${h}" rx="${rx}"/></clipPath></defs>`);
    this.write(`<g clip-path="url(#${clipId})">`);
    this.write(`<rect x="${x}" y="${y}" width="${w}" height="${h}" fill="${this.pal.track}"${this.cls('track-fill')}/>`);
    const parts = [act.inputTokens, act.outputTokens, act.cacheReadTokens, act.cacheWriteTokens];
    const sum = parts.reduce((s, v) => s + (v > 0 ? v : 0), 0);
    const activeCount = parts.filter((v) => v > 0).length;
    if (sum > 0) {
      let cx = x;
      let seen = 0;
      parts.forEach((v, i) => {
        if (v <= 0) return;
        seen++;
        let segW: number;
        if (seen === activeCount) {
          segW = x + w - cx;
        } else {
          const remaining = (activeCount - seen) * 3;
          const maxAllowed = x + w - cx - remaining;
          segW = Math.max(3, Math.min(maxAllowed, Math.round((v / sum) * w)));
        }
        if (segW > 0) {
          this.write(`<rect x="${cx}" y="${y}" width="${segW}" height="${h}" fill="${this.pal.composition[i]}"${this.cls(`m${i}`)}/>`);
          cx += segW;
        }
      });
    }
    this.write('</g>');
  }

  periodLabel(period: string): string {
    if (period === '365d') return this.label('近 365 天', 'Last 365 days');
    if (period === '30d') return this.label('近 30 天', 'Last 30 days');
    return this.label('全部时间', 'All time');
  }
}

function cacheHit(act: DemoCardActivity): number | null {
  const denom = act.inputTokens + act.cacheReadTokens;
  return denom > 0 ? act.cacheReadTokens / denom : null;
}

function renderBadge(opts: DemoCardOptions, act: DemoCardActivity): string {
  const c = new SvgBuilder(opts);
  const last30 = act.days.slice(-TREND_DAYS).reduce((s, v) => s + v, 0);
  let leftText = 'TokenPulse';
  let rightText = `${fmtCompact(act.totalTokens)}${c.label(' Token', ' tokens')}`;
  if (opts.metric === '30d') {
    leftText = c.label('近 30 天', 'TokenPulse 30d');
    rightText = fmtCompact(last30);
  } else if (opts.metric === 'streak') {
    leftText = c.label('连续活跃', 'AI Streak');
    rightText = c.label(`${act.currentStreak} 天`, `${act.currentStreak}d`);
  } else if (opts.metric === 'active') {
    leftText = c.label('年度活跃', 'Active Days');
    rightText = c.label(`${act.activeDays} 天`, `${act.activeDays}/365`);
  }

  const height = c.compact ? 22 : 28;
  const fontSize = c.compact ? 11 : 12;
  const padX = c.compact ? 8 : 10;
  const iconBlock = c.compact ? 18 : 22;
  const baseline = c.compact ? 15 : 18;
  const rx = c.compact ? 5 : 6;

  const leftW = iconBlock + estimateTextPx(leftText, fontSize) + padX;
  const rightW = padX + estimateTextPx(rightText, fontSize) + padX;
  const totalW = leftW + rightW;

  c.write(
    `<svg xmlns="http://www.w3.org/2000/svg" width="${totalW}" height="${height}" viewBox="0 0 ${totalW} ${height}" preserveAspectRatio="xMidYMid meet" role="img" font-family="${FONT_STACK}"><title>${esc(`${leftText}: ${rightText}`)}</title>`
  );
  c.writeStyles();
  c.write(`<defs><clipPath id="tp-badge-clip"><rect width="${totalW}" height="${height}" rx="${rx}"/></clipPath></defs><g clip-path="url(#tp-badge-clip)">`);
  if (!opts.transparentBg) {
    c.write(`<rect width="${leftW}" height="${height}" fill="${c.pal.badgeLeftBg}"${c.cls('blbg')}/>`);
  }
  c.write(`<rect x="${leftW}" width="${rightW}" height="${height}" fill="${c.pal.accent}"${c.cls('accent')}/></g>`);
  if (!opts.hideBorder) {
    c.write(`<rect x="0.5" y="0.5" width="${totalW - 1}" height="${height - 1}" rx="${rx}" fill="none" stroke="${c.pal.border}"${c.cls('bg-stroke')}/>`);
  }
  if (c.compact) {
    c.write(`<g transform="translate(6,5)"><path d="M0.5 6H2.8L4.3 2.5L6.5 9.5L8 6H10.3" stroke="${c.pal.accent}" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" fill="none"${c.cls('accent-stroke')}/></g>`);
  } else {
    c.write(`<g transform="translate(7,7)"><path d="M0.5 7H3.2L5 2.8L7.6 11.2L9.4 7H12.2" stroke="${c.pal.accent}" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" fill="none"${c.cls('accent-stroke')}/></g>`);
  }
  c.text(c.compact ? iconBlock + 1 : iconBlock, baseline, fontSize, 600, c.pal.badgeLeftInk, 'blink', false, 'start', leftText);
  c.text(Math.round(leftW + rightW / 2), baseline, fontSize, 700, c.pal.accentInk, 'accent-ink', true, 'middle', rightText);
  c.write('</svg>');
  return c.toString();
}

export function renderDemoProfileCardSvg(
  opts: DemoCardOptions,
  act: DemoCardActivity,
  toolsBreakdown: DemoCardBreakdown,
  modelsBreakdown: DemoCardBreakdown
): string {
  if (opts.kind === 'badge') return renderBadge(opts, act);

  const c = new SvgBuilder(opts);
  const endDate = addDays(act.firstDay, act.days.length - 1);
  const endStr = fmtDateYMD(endDate);

  if (opts.kind === 'heatmap') {
    const h = c.compact ? 192 : 216;
    c.startCard(CARD_W, h, c.label('365 天活跃热力图', '365-day activity'), `${fmtDateYMD(act.firstDay)} – ${endStr}`, opts);
    const gridX = 48;
    const gridY = c.compact ? 66 : 82;
    const monthY = c.compact ? 58 : 72;
    const footerY = c.compact ? 176 : 197;
    const legendY = c.compact ? 166 : 187;

    [c.label('一', 'Mon'), c.label('三', 'Wed'), c.label('五', 'Fri')].forEach((wd, idx) => {
      c.text(gridX - 8, gridY + idx * 2 * 13 + 9, 11, 500, c.pal.muted, 'muted', false, 'end', wd);
    });

    const peak = Math.max(0, ...act.days);
    const firstWd = (act.firstDay.getDay() + 6) % 7;
    const monthNames = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];
    let lastMonthX = -36;
    const maxMonthX = CARD_W - 52;
    act.days.forEach((tokens, idx) => {
      const cell = firstWd + idx;
      const left = gridX + Math.floor(cell / 7) * 13;
      const top = gridY + (cell % 7) * 13;
      const d = addDays(act.firstDay, idx);
      if (d.getDate() === 1) {
        const lx = Math.min(left, maxMonthX);
        if (lx - lastMonthX >= 36) {
          c.text(lx, monthY, 11, 500, c.pal.muted, 'muted', false, 'start', c.label(`${d.getMonth() + 1}月`, monthNames[d.getMonth()]));
          lastMonthX = lx;
        }
      }
      const level = tokens > 0 && peak > 0 ? Math.min(4, Math.ceil(4 * Math.sqrt(tokens / peak))) : 0;
      const tip = `${fmtDateYMD(d)}: ${fmtCompact(tokens)}`;
      c.write(`<rect x="${left}" y="${top}" width="11" height="11" rx="2" fill="${c.pal.scale[level]}"${c.cls(`s${level}`)}><title>${esc(tip)}</title></rect>`);
    });

    c.text(
      24,
      footerY,
      12,
      500,
      c.pal.muted,
      'muted',
      true,
      'start',
      c.label(`活跃 ${act.activeDays} 天 · 最长连续 ${act.longestStreak} 天`, `Active ${act.activeDays} days · Best streak ${act.longestStreak}d`)
    );
    c.text(613, footerY, 11, 500, c.pal.muted, 'muted', false, 'end', c.label('少', 'Less'));
    c.pal.scale.forEach((col, i) => {
      c.write(`<rect x="${622 + i * 13}" y="${legendY}" width="11" height="11" rx="2" fill="${col}"${c.cls(`s${i}`)}/>`);
    });
    c.text(694, footerY, 11, 500, c.pal.muted, 'muted', false, 'start', c.label('多', 'More'));
    c.write('</svg>');
    return c.toString();
  }

  if (opts.kind === 'trend') {
    const h = c.compact ? 216 : 254;
    const start30 = addDays(act.firstDay, act.days.length - TREND_DAYS);
    c.startCard(CARD_W, h, c.label('近 30 天用量趋势', '30-day usage trend'), `${fmtDateYMD(start30)} – ${endStr}`, opts);
    const days = act.days.slice(-TREND_DAYS);
    let total = 0;
    let peak = 0;
    let peakIdx = -1;
    let active30 = 0;
    days.forEach((v, i) => {
      total += v;
      if (v > 0) active30++;
      if (v > peak) {
        peak = v;
        peakIdx = i;
      }
    });
    const avg = Math.round(total / TREND_DAYS);

    const kpiTop = c.compact ? 50 : 60;
    const kpiH = c.compact ? 40 : 48;
    const labelY = c.compact ? 65 : 78;
    const valY = c.compact ? 83 : 99;
    const chartTop = c.compact ? 108 : 130;
    const baselineY = c.compact ? 180 : 214;
    const dateY = c.compact ? 199 : 234;
    const maxBarH = baselineY - chartTop;

    c.write('<g>');
    for (let i = 0; i < 3; i++) c.surfaceRect(24 + i * 242, kpiTop, 228, kpiH, 10);
    c.write('</g>');

    c.text(38, labelY, 11, 500, c.pal.muted, 'muted', false, 'start', c.label('近 30 天总计', '30-day total'));
    c.text(238, labelY, 11, 500, c.pal.muted, 'muted', true, 'end', c.label(`${active30}/30天活跃`, `${active30}/30d active`));
    c.text(38, valY, 18, 700, c.pal.accent, 'accent', true, 'start', fmtCompact(total));
    c.text(280, labelY, 11, 500, c.pal.muted, 'muted', false, 'start', c.label('日均用量', 'Daily average'));
    c.text(280, valY, 18, 600, c.pal.ink, 'ink', true, 'start', fmtCompact(avg));
    c.text(522, labelY, 11, 500, c.pal.muted, 'muted', false, 'start', c.label('单日峰值', 'Daily peak'));
    const peakText = peak > 0 && peakIdx >= 0 ? `${fmtCompact(peak)} (${fmtDateMD(addDays(start30, peakIdx))})` : '0';
    c.text(522, valY, 18, 600, c.pal.ink, 'ink', true, 'start', peakText);

    const chartLeft = 56;
    const chartRight = 736;
    const step = 23;
    const barW = 13;
    const midY = Math.round(chartTop + maxBarH / 2);
    c.write(`<path d="M${chartLeft} ${chartTop}H${chartRight}" stroke="${c.pal.border}"${c.cls('divider')} stroke-dasharray="3 4" opacity="0.5"/>`);
    c.write(`<path d="M${chartLeft} ${midY}H${chartRight}" stroke="${c.pal.border}"${c.cls('divider')} stroke-dasharray="3 4" opacity="0.5"/>`);
    c.write(`<path d="M${chartLeft} ${baselineY}H${chartRight}" stroke="${c.pal.border}"${c.cls('divider')}/>`);

    if (peak > 0) {
      c.text(chartLeft - 6, chartTop + 3, 10, 500, c.pal.muted, 'muted', true, 'end', fmtCompact(peak));
      c.text(chartLeft - 6, midY + 3, 10, 500, c.pal.muted, 'muted', true, 'end', fmtCompact(peak / 2));
    }
    c.text(chartLeft - 6, baselineY + 3, 10, 500, c.pal.muted, 'muted', true, 'end', '0');

    days.forEach((tokens, i) => {
      const x = chartLeft + i * step;
      const tip = `${fmtDateYMD(addDays(start30, i))}: ${fmtCompact(tokens)}`;
      if (tokens <= 0 || peak <= 0) {
        c.write(`<rect x="${x}" y="${baselineY - 2}" width="${barW}" height="2" rx="1" fill="${c.pal.scale[0]}"${c.cls('s0')}><title>${esc(tip)}</title></rect>`);
        return;
      }
      const bh = Math.max(4, Math.round((tokens / peak) * maxBarH));
      const isPeak = tokens === peak;
      c.write(
        `<rect x="${x}" y="${baselineY - bh}" width="${barW}" height="${bh}" rx="3" fill="${isPeak ? c.pal.accent : c.pal.scale[2]}"${c.cls(isPeak ? 'accent' : 's2')}><title>${esc(tip)}</title></rect>`
      );
    });

    if (peak > 0) {
      let winSum = 0;
      const maPts: string[] = [];
      days.forEach((tokens, i) => {
        winSum += tokens;
        const winLen = i >= 7 ? 7 : i + 1;
        if (i >= 7) winSum -= days[i - 7];
        const cx = chartLeft + i * step + barW / 2;
        const cy = baselineY - (winSum / winLen / peak) * maxBarH;
        maPts.push(`${i === 0 ? 'M' : 'L'}${cx.toFixed(1)} ${cy.toFixed(1)}`);
      });
      c.write(`<path d="${maPts.join('')}" fill="none" stroke="${c.pal.accent}" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" opacity="0.9"${c.cls('accent-stroke')}/>`);
      if (peakIdx >= 0) {
        c.write(`<circle cx="${(chartLeft + peakIdx * step + barW / 2).toFixed(1)}" cy="${chartTop}" r="3" fill="${c.pal.accent}"${c.cls('accent')}/>`);
      }
    }

    for (const idx of [0, 7, 14, 21, TREND_DAYS - 1]) {
      const anchor = idx === 0 ? 'start' : idx === TREND_DAYS - 1 ? 'end' : 'middle';
      const x = idx === 0 ? chartLeft : idx === TREND_DAYS - 1 ? chartRight : chartLeft + idx * step + Math.floor(barW / 2);
      c.text(x, dateY, 11, 500, c.pal.muted, 'muted', true, anchor, fmtDateMD(addDays(start30, idx)));
    }
    c.write('</svg>');
    return c.toString();
  }

  if (opts.kind === 'tools' || opts.kind === 'models') {
    const bd = opts.kind === 'models' ? modelsBreakdown : toolsBreakdown;
    const items = collapseItems(bd.items, 6);
    const title = opts.kind === 'models' ? c.label('常用模型', 'Top AI models') : c.label('常用 AI 工具', 'Top AI tools');
    const rightMeta = `${c.periodLabel(opts.range)} · ${c.label('截至 ', 'As of ')}${fmtDateYMD(bd.endDate)}`;
    const h = items.length === 0 ? (c.compact ? 132 : 152) : c.compact ? 82 + items.length * 24 + 28 : 98 + items.length * 30 + 34;
    c.startCard(CARD_W, h, title, rightMeta, opts);

    if (bd.totalTokens > 0 && items.length > 0) {
      const barX = 24;
      const barW = 712;
      const barY = c.compact ? 54 : 64;
      const barH = c.compact ? 8 : 10;
      const rowStartY = c.compact ? 82 : 98;
      const rowStep = c.compact ? 24 : 30;
      const nameSize = c.compact ? 12 : 13;
      const statSize = c.compact ? 11 : 12;

      const clipId = `tp-${opts.kind}-bar`;
      c.write(`<defs><clipPath id="${clipId}"><rect x="${barX}" y="${barY}" width="${barW}" height="${barH}" rx="${Math.floor(barH / 2)}"/></clipPath></defs><g clip-path="url(#${clipId})">`);
      let cx = barX;
      items.forEach((it, i) => {
        const ci = it.other ? c.pal.series.length - 1 : Math.min(i, c.pal.series.length - 1);
        let segW: number;
        if (i === items.length - 1) segW = barX + barW - cx;
        else {
          const remaining = (items.length - 1 - i) * 4;
          segW = Math.max(4, Math.min(barX + barW - cx - remaining, Math.round((it.tokens / bd.totalTokens) * barW)));
        }
        if (segW > 0) {
          c.write(`<rect x="${cx}" y="${barY}" width="${segW}" height="${barH}" fill="${c.pal.series[ci]}"${c.cls(`c${ci}`)}/>`);
          cx += segW;
        }
      });
      c.write('</g>');

      const trackX = 316;
      const trackW = 280;
      items.forEach((it, i) => {
        const ci = it.other ? c.pal.series.length - 1 : Math.min(i, c.pal.series.length - 1);
        const rowY = rowStartY + i * rowStep;
        const name = it.other ? c.label('其他', 'Other') : it.name;
        const pct = (it.tokens * 100) / bd.totalTokens;
        const fillW = Math.max(4, Math.round((it.tokens / bd.totalTokens) * trackW));
        const tip = `${name}: ${pct.toFixed(1)}% (${fmtCompact(it.tokens)})`;
        c.write(`<circle cx="28" cy="${rowY - 4}" r="3.5" fill="${c.pal.series[ci]}"${c.cls(`c${ci}`)}/>`);
        let labelX = 40;
        let maxChars = 34;
        if (!it.other) {
          const iconSize = c.compact ? 12 : 14;
          const iconY = c.compact ? rowY - 10 : rowY - 12;
          labelX = c.compact ? 54 : 57;
          maxChars = 31;
          const scope = `${opts.kind}-${i}`;
          if (opts.kind === 'tools') c.renderToolIcon(38, iconY, iconSize, it.name, scope);
          else c.renderModelIcon(38, iconY, iconSize, it.name, scope);
        }
        c.text(labelX, rowY, nameSize, 600, c.pal.ink, 'ink', false, 'start', truncateLabel(name, maxChars));
        c.write(
          `<g><rect x="${trackX}" y="${rowY - 9}" width="${trackW}" height="8" rx="4" fill="${c.pal.track}"${c.cls('track-fill')}/><rect x="${trackX}" y="${rowY - 9}" width="${fillW}" height="8" rx="4" fill="${c.pal.series[ci]}"${c.cls(`c${ci}`)}><title>${esc(tip)}</title></rect></g>`
        );
        c.text(736, rowY, statSize, 500, c.pal.muted, 'muted', true, 'end', `${pct.toFixed(1)}% · ${fmtCompact(it.tokens)}`);
      });
      const footerY = rowStartY + items.length * rowStep + 12;
      c.text(24, footerY, 12, 500, c.pal.muted, 'muted', true, 'start', c.label(`合计 ${fmtCommas(bd.totalTokens)} Token`, `Total ${fmtCommas(bd.totalTokens)} tokens`));
    }
    c.write('</svg>');
    return c.toString();
  }

  if (opts.kind === 'stats') {
    const h = c.compact ? 224 : 294;
    c.startCard(CARD_W, h, c.label('个人用量统计', 'Personal usage'), `${c.label('截至 ', 'As of ')}${endStr}`, opts);
    const total = fmtCommas(act.totalTokens);
    const last30 = act.days.slice(-TREND_DAYS).reduce((s, v) => s + v, 0);
    const hr = cacheHit(act);
    const metrics = [
      { label: c.label('活跃天数', 'Active days'), days: act.activeDays },
      { label: c.label('当前连续天数', 'Current streak'), days: act.currentStreak },
      { label: c.label('最长连续天数', 'Longest streak'), days: act.longestStreak },
    ];
    const unit = c.label('天', 'days');

    if (c.compact) {
      c.text(24, 64, 12, 500, c.pal.muted, 'muted', false, 'start', c.label('累计 Token', 'All-time tokens'));
      c.text(24, 98, Math.min(32, Math.floor((opts.showCost ? 560 : 900) / total.length)), 700, c.pal.accent, 'accent', true, 'start', total);
      if (opts.showCost) {
        const costText = fmtUSD(act.totalCostUSD);
        c.write(`<line x1="484" y1="54" x2="484" y2="104" stroke="${c.pal.border}"${c.cls('divider')} opacity="0.7"/>`);
        c.text(504, 64, 12, 500, c.pal.muted, 'muted', false, 'start', c.label('估算费用', 'Est. cost'));
        c.text(504, 98, Math.min(28, Math.floor(320 / costText.length)), 700, c.pal.ink, 'ink', true, 'start', costText);
      }
      c.renderCompositionBar('tp-stats-comp', 24, 118, 560, 7, act);
      const hitLabel = hr !== null ? c.label(`缓存命中 ${(hr * 100).toFixed(1)}%`, `Cache ${(hr * 100).toFixed(1)}%`) : c.label('缓存命中 —', 'Cache —');
      c.text(736, 125, 11, 600, c.pal.muted, 'muted', true, 'end', hitLabel);
      c.write('<g>');
      for (let i = 0; i < 3; i++) c.surfaceRect(24 + i * 242, 144, 228, 60, 10);
      c.write('</g>');
      metrics.forEach((m, idx) => {
        const left = 24 + idx * 242;
        const vs = String(m.days);
        c.text(left + 14, 165, 12, 500, c.pal.muted, 'muted', false, 'start', m.label);
        c.text(left + 14, 193, 22, 700, c.pal.ink, 'ink', true, 'start', vs);
        c.text(left + 14 + estimateTextPx(vs, 22) + 5, 192, 11, 500, c.pal.muted, 'muted', false, 'start', unit);
      });
    } else {
      c.text(24, 74, 13, 500, c.pal.muted, 'muted', false, 'start', c.label('累计 Token', 'All-time tokens'));
      c.text(24, 114, Math.min(38, Math.floor((opts.showCost ? 640 : 1040) / total.length)), 700, c.pal.accent, 'accent', true, 'start', total);
      c.text(24, 134, 12, 500, c.pal.muted, 'muted', true, 'start', c.label(`近 30 天 ${fmtCompact(last30)} · 近 365 天活跃概览`, `Last 30d: ${fmtCompact(last30)} · 365-day activity`));
      if (opts.showCost) {
        const costText = fmtUSD(act.totalCostUSD);
        c.write(`<line x1="484" y1="64" x2="484" y2="136" stroke="${c.pal.border}"${c.cls('divider')} opacity="0.7"/>`);
        c.text(504, 74, 13, 500, c.pal.muted, 'muted', false, 'start', c.label('估算费用', 'Est. cost'));
        c.text(504, 114, Math.min(34, Math.floor(340 / costText.length)), 700, c.pal.ink, 'ink', true, 'start', costText);
        c.text(504, 134, 12, 500, c.pal.muted, 'muted', false, 'start', c.label('参考估值 (USD)', 'Estimated (USD)'));
      }
      c.text(24, 160, 12, 500, c.pal.muted, 'muted', false, 'start', c.label('Token 构成', 'Token composition'));
      const hitLabel = hr !== null ? c.label(`缓存命中率 ${(hr * 100).toFixed(1)}%`, `Cache hit ${(hr * 100).toFixed(1)}%`) : c.label('缓存命中率 —', 'Cache hit —');
      c.text(736, 160, 12, 600, c.pal.accent, 'accent', true, 'end', hitLabel);
      c.renderCompositionBar('tp-stats-comp', 24, 168, 712, 8, act);
      const compItems = [
        { label: c.label('输入', 'Input'), val: act.inputTokens },
        { label: c.label('输出', 'Output'), val: act.outputTokens },
        { label: c.label('缓存读取', 'Cache Read'), val: act.cacheReadTokens },
        { label: c.label('缓存写入', 'Cache Write'), val: act.cacheWriteTokens },
      ];
      compItems.forEach((it, i) => {
        const x = 24 + i * 180;
        c.write(`<circle cx="${x + 4}" cy="190" r="3.5" fill="${c.pal.composition[i]}"${c.cls(`m${i}`)}/>`);
        c.text(x + 13, 194, 11, 500, c.pal.muted, 'muted', true, 'start', `${it.label} ${fmtCompact(it.val)}`);
      });
      c.write('<g>');
      for (let i = 0; i < 3; i++) c.surfaceRect(24 + i * 242, 208, 228, 66, 10);
      c.write('</g>');
      metrics.forEach((m, idx) => {
        const left = 24 + idx * 242;
        const vs = String(m.days);
        c.text(left + 16, 231, 12, 500, c.pal.muted, 'muted', false, 'start', m.label);
        c.text(left + 16, 261, 24, 700, c.pal.ink, 'ink', true, 'start', vs);
        c.text(left + 16 + estimateTextPx(vs, 24) + 6, 260, 12, 500, c.pal.muted, 'muted', false, 'start', unit);
      });
    }
    c.write('</svg>');
    return c.toString();
  }

  // Overview Bento Card (default)
  const h = c.compact ? 296 : 442;
  c.startCard(CARD_W, h, c.label('综合用量总览', 'Usage overview'), `${c.label('截至 ', 'As of ')}${endStr}`, opts);
  const kpiTop = c.compact ? 52 : 62;
  const kpiH = c.compact ? 62 : 70;
  const row2Top = c.compact ? 124 : 144;
  const row2H = c.compact ? 152 : 140;

  c.write('<g>');
  c.surfaceRect(24, kpiTop, 392, kpiH, 10);
  for (let i = 0; i < 3; i++) c.surfaceRect(428 + i * 106, kpiTop, 96, kpiH, 10);
  c.surfaceRect(24, row2Top, 356, row2H, 10);
  c.surfaceRect(392, row2Top, 344, row2H, 10);
  if (!c.compact) c.surfaceRect(24, 296, 712, 126, 10);
  c.write('</g>');

  c.text(38, kpiTop + 21, 12, 500, c.pal.muted, 'muted', false, 'start', c.label('累计 Token', 'All-time tokens'));
  const hr = cacheHit(act);
  if (hr !== null) {
    c.text(402, kpiTop + 21, 11, 600, c.pal.accent, 'accent', true, 'end', c.label(`缓存命中 ${(hr * 100).toFixed(1)}%`, `Cache ${(hr * 100).toFixed(1)}%`));
  }

  const totalText = fmtCommas(act.totalTokens);
  if (opts.showCost) {
    c.text(38, kpiTop + 53, 25, 700, c.pal.accent, 'accent', true, 'start', fmtCompact(act.totalTokens));
    c.write(`<line x1="184" y1="${kpiTop + 14}" x2="184" y2="${kpiTop + kpiH - 12}" stroke="${c.pal.border}"${c.cls('divider')} opacity="0.65"/>`);
    const costText = fmtUSD(act.totalCostUSD);
    c.text(198, kpiTop + 21, 12, 500, c.pal.muted, 'muted', false, 'start', c.label('估算费用', 'Est. cost'));
    c.text(198, kpiTop + 53, Math.min(23, Math.floor(220 / costText.length)), 700, c.pal.ink, 'ink', true, 'start', costText);
  } else {
    c.text(38, kpiTop + 53, Math.min(28, Math.floor(520 / totalText.length)), 700, c.pal.accent, 'accent', true, 'start', totalText);
  }

  const miniMetrics = [
    { label: c.label('活跃天数', 'Active'), val: act.activeDays },
    { label: c.label('当前连续', 'Streak'), val: act.currentStreak },
    { label: c.label('最长连续', 'Best'), val: act.longestStreak },
  ];
  miniMetrics.forEach((m, i) => {
    const tx = 428 + i * 106;
    const vs = String(m.val);
    c.text(tx + 12, kpiTop + 22, 11, 500, c.pal.muted, 'muted', false, 'start', m.label);
    c.text(tx + 12, kpiTop + 52, 22, 700, c.pal.ink, 'ink', true, 'start', vs);
    const unitX = Math.min(tx + 74, tx + 12 + estimateTextPx(vs, 22) + 5);
    c.text(unitX, kpiTop + 51, 11, 500, c.pal.muted, 'muted', false, 'start', c.label('天', 'd'));
  });

  // Row 2 Left: 30d mini trend + composition bar
  const days30 = act.days.slice(-TREND_DAYS);
  const total30 = days30.reduce((s, v) => s + v, 0);
  const peak30 = Math.max(0, ...days30);
  c.text(38, row2Top + 22, 12, 600, c.pal.ink, 'ink', false, 'start', c.label('近 30 天趋势', '30-day trend'));
  c.text(366, row2Top + 22, 12, 600, c.pal.accent, 'accent', true, 'end', fmtCompact(total30));

  const sparkBaseY = c.compact ? row2Top + 86 : row2Top + 80;
  const sparkMaxH = c.compact ? 48 : 44;
  c.write(`<path d="M38 ${sparkBaseY}H366" stroke="${c.pal.border}"${c.cls('divider')} opacity="0.6"/><g>`);
  days30.forEach((tokens, i) => {
    const bx = 38 + i * 11;
    if (tokens <= 0 || peak30 <= 0) {
      c.write(`<rect x="${bx}" y="${sparkBaseY - 2}" width="7" height="2" rx="1" fill="${c.pal.scale[0]}"${c.cls('s0')}/>`);
      return;
    }
    const bh = Math.max(3, Math.round((tokens / peak30) * sparkMaxH));
    const isPeak = tokens === peak30;
    c.write(`<rect x="${bx}" y="${sparkBaseY - bh}" width="7" height="${bh}" rx="2" fill="${isPeak ? c.pal.accent : c.pal.scale[2]}"${c.cls(isPeak ? 'accent' : 's2')}/>`);
  });
  c.write('</g>');

  const compLabelY = c.compact ? row2Top + 104 : row2Top + 98;
  const compBarY = c.compact ? row2Top + 111 : row2Top + 105;
  c.text(38, compLabelY, 10, 500, c.pal.muted, 'muted', false, 'start', c.label('全量 Token 构成', 'All-time composition'));
  c.renderCompositionBar('tp-overview-comp', 38, compBarY, 328, 7, act);
  const shortComp = [
    { label: c.label('入', 'In'), val: act.inputTokens },
    { label: c.label('出', 'Out'), val: act.outputTokens },
    { label: c.label('读缓', 'CR'), val: act.cacheReadTokens },
    { label: c.label('写缓', 'CW'), val: act.cacheWriteTokens },
  ];
  shortComp.forEach((it, i) => {
    const lx = 38 + i * 83;
    c.write(`<circle cx="${lx + 3}" cy="${compBarY + 18}" r="3" fill="${c.pal.composition[i]}"${c.cls(`m${i}`)}/>`);
    c.text(lx + 10, compBarY + 21, 10, 500, c.pal.muted, 'muted', true, 'start', `${it.label} ${fmtCompact(it.val)}`);
  });

  // Row 2 Right: Top 4 AI tools with real brand icons
  c.text(406, row2Top + 22, 12, 600, c.pal.ink, 'ink', false, 'start', c.label('常用 AI 工具', 'Top AI tools'));
  c.text(722, row2Top + 22, 11, 500, c.pal.muted, 'muted', false, 'end', c.periodLabel(opts.range));
  const topTools = collapseItems(toolsBreakdown.items, 4);
  if (toolsBreakdown.totalTokens > 0 && topTools.length > 0) {
    const rowStart = c.compact ? row2Top + 50 : row2Top + 48;
    const rowStep = c.compact ? 26 : 24;
    topTools.forEach((it, i) => {
      const ci = it.other ? c.pal.series.length - 1 : Math.min(i, c.pal.series.length - 1);
      const ry = rowStart + i * rowStep;
      const name = it.other ? c.label('其他', 'Other') : it.name;
      const pct = (it.tokens * 100) / toolsBreakdown.totalTokens;
      const fillW = Math.max(4, Math.round((it.tokens / toolsBreakdown.totalTokens) * 110));
      if (it.other) {
        c.write(`<circle cx="413" cy="${ry - 4}" r="3.5" fill="${c.pal.series[ci]}"${c.cls(`c${ci}`)}/>`);
      } else {
        c.renderToolIcon(406, ry - 11, 14, it.name, `ov-${i}`);
      }
      c.text(425, ry, 12, 600, c.pal.ink, 'ink', false, 'start', truncateLabel(name, 15));
      c.write(
        `<g><rect x="556" y="${ry - 8}" width="110" height="7" rx="3.5" fill="${c.pal.track}"${c.cls('track-fill')}/><rect x="556" y="${ry - 8}" width="${fillW}" height="7" rx="3.5" fill="${c.pal.series[ci]}"${c.cls(`c${ci}`)}/></g>`
      );
      c.text(722, ry, 11, 500, c.pal.muted, 'muted', true, 'end', `${pct.toFixed(1)}%`);
    });
  }

  // Row 3: Full 53-week x 7-day heatmap strip (standard mode)
  if (!c.compact) {
    c.text(38, 316, 12, 600, c.pal.ink, 'ink', false, 'start', c.label('近 365 天活跃分布', '365-day activity'));
    const boxesEnd = c.zh ? 706 : 692;
    const boxesStart = boxesEnd - 53;
    c.text(boxesStart - 7, 316, 10, 500, c.pal.muted, 'muted', false, 'end', c.label('少', 'Less'));
    c.write('<g>');
    c.pal.scale.forEach((col, i) => {
      c.write(`<rect x="${boxesStart + i * 11}" y="308" width="9" height="9" rx="2" fill="${col}"${c.cls(`s${i}`)}/>`);
    });
    c.write('</g>');
    c.text(722, 316, 10, 500, c.pal.muted, 'muted', false, 'end', c.label('多', 'More'));

    const peakYear = Math.max(0, ...act.days);
    const firstWd = (act.firstDay.getDay() + 6) % 7;
    c.write('<g>');
    act.days.forEach((tokens, idx) => {
      const cell = firstWd + idx;
      const left = 36 + Math.floor(cell / 7) * 13;
      const top = 326 + (cell % 7) * 12;
      const level = tokens > 0 && peakYear > 0 ? Math.min(4, Math.ceil(4 * Math.sqrt(tokens / peakYear))) : 0;
      c.write(`<rect x="${left}" y="${top}" width="10" height="10" rx="2" fill="${c.pal.scale[level]}"${c.cls(`s${level}`)}/>`);
    });
    c.write('</g>');
  }

  c.write('</svg>');
  return c.toString();
}
