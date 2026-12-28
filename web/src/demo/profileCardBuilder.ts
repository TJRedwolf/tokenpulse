import { resolveModelIconKey, resolveToolIconKey, scopeSvgIds, type SvgIconDef } from '@/lib/brandIcons';
import { MODEL_ICON_SVGS, TOOL_ICON_SVGS } from '@/lib/brandIconSvgs';
import {
  applyAccent,
  esc,
  FONT_STACK,
  PROFILE_SKINS,
  type CardPalette,
  type DemoCardActivity,
  type DemoCardOptions,
} from './profileCardThemes';

function finiteOrZero(value: number): number {
  return Number.isFinite(value) ? value : 0;
}

function positiveFiniteOrZero(value: number): number {
  return Number.isFinite(value) && value > 0 ? value : 0;
}

function safeTokenParts(act: DemoCardActivity): [number, number, number, number] {
  return [
    positiveFiniteOrZero(act.inputTokens),
    positiveFiniteOrZero(act.outputTokens),
    positiveFiniteOrZero(act.cacheReadTokens),
    positiveFiniteOrZero(act.cacheWriteTokens),
  ];
}

export class SvgBuilder {
  private buf: string[] = [];
  pal: CardPalette;
  lightPal: CardPalette;
  darkPal: CardPalette;
  zh: boolean;
  auto: boolean;
  compact: boolean;
  transparentBg: boolean;

  constructor(opts: DemoCardOptions) {
    const skinKey = typeof opts.skin === 'string' && Object.prototype.hasOwnProperty.call(PROFILE_SKINS, opts.skin)
      ? opts.skin
      : PROFILE_SKINS.default;
    const skin = typeof skinKey === 'string' ? PROFILE_SKINS[skinKey] : PROFILE_SKINS.default;
    const theme = opts.theme === 'dark' || opts.theme === 'light' || opts.theme === 'auto' ? opts.theme : 'auto';
    const accent = typeof opts.accent === 'string' && /^[0-9a-fA-F]{6}$/.test(opts.accent) ? opts.accent : '';
    this.lightPal = applyAccent(skin.light, accent, false);
    this.darkPal = applyAccent(skin.dark, accent, true);
    this.pal = theme === 'dark' ? this.darkPal : this.lightPal;
    this.zh = opts.locale === 'zh';
    this.auto = theme === 'auto';
    this.compact = opts.compact === true;
    this.transparentBg = opts.transparentBg === true;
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
    const safeValue = typeof value === 'string' ? value : String(value ?? '');
    const safeAnchor = anchor === 'middle' || anchor === 'end' ? anchor : 'start';
    this.write(
      `<text x="${finiteOrZero(x)}" y="${finiteOrZero(y)}" font-size="${finiteOrZero(size)}" font-weight="${finiteOrZero(weight)}" fill="${color}"${this.cls(themeClass, numeric)} text-anchor="${safeAnchor}">${esc(safeValue)}</text>`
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
      `<svg x="24" y="${logoY}" width="22" height="22" viewBox="0 0 64 64" fill="none"><defs><radialGradient id="tp-logo-bg" cx="34%" cy="26%" r="74%"><stop offset="0%" stop-color="#11272b"/><stop offset="58%" stop-color="#091216"/><stop offset="100%" stop-color="#05090c"/></radialGradient><linearGradient id="tp-logo-rim" x1="8" y1="8" x2="56" y2="56" gradientUnits="userSpaceOnUse"><stop offset="0%" stop-color="#6ee7b7"/><stop offset="50%" stop-color="#10b981"/><stop offset="100%" stop-color="#22d3ee"/></linearGradient><radialGradient id="tp-logo-glow" cx="50%" cy="50%" r="50%"><stop offset="0%" stop-color="#14b8a6" stop-opacity="0.34"/><stop offset="100%" stop-color="#091216" stop-opacity="0"/></radialGradient><linearGradient id="tp-logo-top" x1="14" y1="12" x2="50" y2="36" gradientUnits="userSpaceOnUse"><stop offset="0%" stop-color="#6ee7b7"/><stop offset="52%" stop-color="#10b981"/><stop offset="100%" stop-color="#059669"/></linearGradient><linearGradient id="tp-logo-bot" x1="14" y1="30" x2="50" y2="52" gradientUnits="userSpaceOnUse"><stop offset="0%" stop-color="#67e8f9"/><stop offset="55%" stop-color="#06b6d4"/><stop offset="100%" stop-color="#0284c7"/></linearGradient><clipPath id="tp-logo-shape"><path d="M29.4 13Q32 11.5 34.6 13L46.9 20.1Q49.5 21.6 49.5 24.6V39.4Q49.5 42.4 46.9 43.9L34.6 51Q32 52.5 29.4 51L17.1 43.9Q14.5 42.4 14.5 39.4V24.6Q14.5 21.6 17.1 20.1Z"/></clipPath><mask id="tp-logo-cut" maskUnits="userSpaceOnUse" x="0" y="0" width="64" height="64"><rect x="0" y="0" width="64" height="64" fill="#ffffff"/><path d="M8 32H19.5L25.5 20.5L35 43.5L40.5 32H56" stroke="#000000" stroke-width="5.0" stroke-linecap="round" stroke-linejoin="round"/></mask></defs><circle cx="32" cy="32" r="29.5" fill="url(#tp-logo-bg)"/><circle cx="32" cy="32" r="28.6" stroke="url(#tp-logo-rim)" stroke-width="1.8"/><circle cx="32" cy="32" r="22" fill="url(#tp-logo-glow)"/><g mask="url(#tp-logo-cut)"><g clip-path="url(#tp-logo-shape)"><path d="M8 8H56V32H40.5L35 43.5L25.5 20.5L19.5 32H8Z" fill="url(#tp-logo-top)"/><path d="M8 32H19.5L25.5 20.5L35 43.5L40.5 32H56V56H8Z" fill="url(#tp-logo-bot)"/></g></g></svg>`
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
    if (key && Object.prototype.hasOwnProperty.call(TOOL_ICON_SVGS, key)) {
      this.renderBrandIcon(x, y, size, TOOL_ICON_SVGS[key], scope);
    }
  }

  renderModelIcon(x: number, y: number, size: number, model: string, scope: string): void {
    const key = resolveModelIconKey(model);
    if (key && Object.prototype.hasOwnProperty.call(MODEL_ICON_SVGS, key)) {
      this.renderBrandIcon(x, y, size, MODEL_ICON_SVGS[key], scope);
    }
  }

  renderCompositionBar(clipId: string, x: number, y: number, w: number, h: number, act: DemoCardActivity): void {
    const safeX = finiteOrZero(x);
    const safeY = finiteOrZero(y);
    const safeW = positiveFiniteOrZero(w);
    const safeH = positiveFiniteOrZero(h);
    const rx = Math.floor(safeH / 2);
    this.write(`<defs><clipPath id="${clipId}"><rect x="${safeX}" y="${safeY}" width="${safeW}" height="${safeH}" rx="${rx}"/></clipPath></defs>`);
    this.write(`<g clip-path="url(#${clipId})">`);
    this.write(`<rect x="${safeX}" y="${safeY}" width="${safeW}" height="${safeH}" fill="${this.pal.track}"${this.cls('track-fill')}/>`);
    const parts = safeTokenParts(act);
    const maxPart = Math.max(...parts);
    const scaledParts = maxPart > 0 ? parts.map((v) => v / maxPart) : parts;
    const sum = scaledParts.reduce((s, v) => s + v, 0);
    const activeCount = parts.filter((v) => v > 0).length;
    if (sum > 0 && safeW > 0) {
      let cx = safeX;
      let seen = 0;
      scaledParts.forEach((v, i) => {
        if (v <= 0) return;
        seen++;
        let segW: number;
        if (seen === activeCount) {
          segW = safeX + safeW - cx;
        } else {
          const remaining = (activeCount - seen) * 3;
          const maxAllowed = safeX + safeW - cx - remaining;
          segW = Math.max(3, Math.min(maxAllowed, Math.round((v / sum) * safeW)));
        }
        if (segW > 0) {
          this.write(`<rect x="${cx}" y="${safeY}" width="${segW}" height="${safeH}" fill="${this.pal.composition[i]}"${this.cls(`m${i}`)}/>`);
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

export function cacheHit(act: DemoCardActivity): number | null {
  const [input, , cacheRead, cacheWrite] = safeTokenParts(act);
  const maxPart = Math.max(input, cacheRead, cacheWrite);
  if (maxPart <= 0) return null;
  const denom = input / maxPart + cacheRead / maxPart + cacheWrite / maxPart;
  return denom > 0 ? (cacheRead / maxPart) / denom : null;
}
