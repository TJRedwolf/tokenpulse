import { clsx, type ClassValue } from 'clsx';
import { twMerge } from 'tailwind-merge';
import type { ProfileCardQuery, ProfilePageSettings } from '../types/api.js';

export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs));
}

export function localDayAsUtcMs(date: Date): number {
  return Date.UTC(date.getFullYear(), date.getMonth(), date.getDate());
}

export function createSvgPreviewUrl(blob: Blob): string {
  if (!blob.size || blob.type.split(';', 1)[0].trim() !== 'image/svg+xml') {
    throw new Error('Invalid SVG response');
  }
  return URL.createObjectURL(blob);
}

export const profileUsername = /^[a-z0-9][a-z0-9_-]{2,31}$/;
export const profileCardKinds = ['overview', 'stats', 'heatmap', 'trend', 'tools', 'models', 'badge'] as const;
export const profileCardSkins = ['default', 'github', 'tokyo', 'dracula', 'nord', 'catppuccin'] as const;
export const profileCardRanges = ['all', '365d', '30d'] as const;
export const profileBadgeMetrics = ['tokens', '30d', 'streak', 'active'] as const;
export const defaultProfileBadgeMetrics = ['tokens', '30d', 'streak'] as const;

export function normalizeBadgeMetrics(raw?: readonly string[]): (typeof profileBadgeMetrics)[number][] {
  if (!raw || !raw.length) return [];
  const seen = new Set(raw);
  return profileBadgeMetrics.filter((metric) => seen.has(metric));
}

export function normalizeHexAccent(raw: string): string {
  const clean = raw.trim().replace(/^#/, '');
  return /^[0-9a-fA-F]{6}$/.test(clean) ? clean.toLowerCase() : '';
}

export function isValidHexAccent(raw: string): boolean {
  const trimmed = raw.trim();
  if (!trimmed) return true;
  return normalizeHexAccent(trimmed) !== '';
}

export async function renderSvgBlobToPngBlob(blob: Blob, scale = 2): Promise<Blob> {
  const svgUrl = createSvgPreviewUrl(blob);
  try {
    const img = await new Promise<HTMLImageElement>((resolve, reject) => {
      const el = new Image();
      el.decoding = 'async';
      el.onload = () => resolve(el);
      el.onerror = () => reject(new Error('Failed to load SVG for PNG conversion'));
      el.src = svgUrl;
    });
    let width = img.naturalWidth;
    let height = img.naturalHeight;
    if (!width || !height) {
      const svgText = await blob.text();
      const wMatch = /\bwidth="(\d+(?:\.\d+)?)"/.exec(svgText);
      const hMatch = /\bheight="(\d+(?:\.\d+)?)"/.exec(svgText);
      width = wMatch ? Number(wMatch[1]) : 760;
      height = hMatch ? Number(hMatch[1]) : 240;
    }
    const canvas = document.createElement('canvas');
    canvas.width = Math.max(1, Math.round(width * scale));
    canvas.height = Math.max(1, Math.round(height * scale));
    const ctx = canvas.getContext('2d');
    if (!ctx) throw new Error('Canvas 2D context unavailable');
    ctx.scale(scale, scale);
    ctx.drawImage(img, 0, 0, width, height);
    return await new Promise<Blob>((resolve, reject) => {
      canvas.toBlob((png) => {
        if (png) resolve(png);
        else reject(new Error('PNG export failed'));
      }, 'image/png');
    });
  } finally {
    URL.revokeObjectURL(svgUrl);
  }
}

export function isValidProfileWebsite(raw: string): boolean {
  const trimmed = raw.trim();
  if (!trimmed) return true;
  if (trimmed.length > 200 || /[\s\x00\\]/.test(trimmed)) return false;
  try {
    const parsed = new URL(trimmed);
    if (parsed.protocol !== 'https:' || parsed.username || parsed.password) return false;
    const host = parsed.hostname;
    if (!host || !host.includes('.') || host.startsWith('.') || host.endsWith('.')) return false;
    return true;
  } catch {
    return false;
  }
}

export function formatProfileWebsiteLabel(raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed) return '';
  try {
    const parsed = new URL(trimmed);
    return `${parsed.host}${parsed.pathname.replace(/\/+$/, '')}`;
  } catch {
    return trimmed;
  }
}

export function profileShareLinks(
  origin: string,
  page: ProfilePageSettings,
  {
    locale,
    theme,
    skin,
    accent,
    compact,
    metric,
    hide_border,
    transparent_bg,
  }: Pick<ProfileCardQuery, 'locale' | 'theme' | 'skin' | 'accent' | 'compact' | 'metric' | 'hide_border' | 'transparent_bg'>
) {
  const hasOwn = (key: PropertyKey) => Object.prototype.hasOwnProperty.call(page, key);
  if (!hasOwn('enabled') || !page.enabled || !hasOwn('username') || typeof page.username !== 'string' || !profileUsername.test(page.username)) return null;
  const kinds = profileCardKinds.filter((kind) => hasOwn(kind) && Boolean(page[kind]));
  if (!kinds.length) return null;
  let base: URL;
  try {
    base = new URL(`/u/${page.username}`, origin);
  } catch {
    return null;
  }
  if (base.protocol !== 'https:' && base.protocol !== 'http:') return null;
  const address = `${base.origin}${base.pathname}`;
  const activeSkin = skin && skin !== 'default' && profileCardSkins.includes(skin) ? skin : undefined;
  const activeMetric = metric && profileBadgeMetrics.includes(metric) ? metric : undefined;
  const activeAccent = accent ? normalizeHexAccent(accent) : '';
  const pageParams = theme === 'auto'
    ? new URLSearchParams({ locale })
    : new URLSearchParams({ locale, theme });
  if (activeSkin) pageParams.set('skin', activeSkin);
  if (activeAccent) pageParams.set('accent', activeAccent);
  const link = `${address}?${pageParams}`;
  const buildCardUrl = (kind: string, cardTheme?: 'dark' | 'light', badgeMetric?: string) => {
    const params = new URLSearchParams({ locale });
    if (cardTheme) params.set('theme', cardTheme);
    if (activeSkin) params.set('skin', activeSkin);
    if (activeAccent) params.set('accent', activeAccent);
    if (compact) params.set('compact', '1');
    if (kind === 'badge' && badgeMetric && badgeMetric !== 'tokens') params.set('metric', badgeMetric);
    if (hide_border) params.set('hide_border', '1');
    if (transparent_bg) params.set('bg', 'transparent');
    return `${address}/${kind}.svg?${params}`;
  };
  const escapeAttribute = (value: string) => value.replace(/&/g, '&amp;').replace(/"/g, '&quot;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
  const buildSingleEmbed = (kind: string, badgeMetric?: string) => {
    const widthAttr = kind === 'badge' ? '' : ' width="100%"';
    const alt = kind === 'badge' && badgeMetric && badgeMetric !== 'tokens'
      ? `TokenPulse ${kind} ${badgeMetric}`
      : `TokenPulse ${kind}`;
    const escapedAlt = escapeAttribute(alt);
    if (theme === 'auto') {
      const autoImage = buildCardUrl(kind, undefined, badgeMetric);
      const darkImage = buildCardUrl(kind, 'dark', badgeMetric);
      const lightImage = buildCardUrl(kind, 'light', badgeMetric);
      return {
        markdown: `[![${alt}](${autoImage})](${link})`,
        html: `<a href="${escapeAttribute(link)}"><picture><source media="(prefers-color-scheme: dark)" srcset="${escapeAttribute(darkImage)}"><source media="(prefers-color-scheme: light)" srcset="${escapeAttribute(lightImage)}"><img src="${escapeAttribute(autoImage)}" alt="${escapedAlt}"${widthAttr}></picture></a>`,
      };
    }
    const image = buildCardUrl(kind, theme, badgeMetric);
    return {
      markdown: `[![${alt}](${image})](${link})`,
      html: `<a href="${escapeAttribute(link)}"><img src="${escapeAttribute(image)}" alt="${escapedAlt}"${widthAttr}></a>`,
    };
  };
  const cards = kinds.map((kind) => {
    if (kind === 'badge') {
      const selectedMetrics = hasOwn('badge_metrics') ? normalizeBadgeMetrics(page.badge_metrics) : [];
      if (selectedMetrics.length > 0 && !activeMetric) {
        const embeds = selectedMetrics.map((m) => buildSingleEmbed('badge', m));
        return {
          kind,
          markdown: embeds.map((item) => item.markdown).join(' '),
          html: embeds.map((item) => item.html).join('\n'),
        };
      }
      const fallbackMetric = activeMetric ?? selectedMetrics[0] ?? 'tokens';
      return { kind, ...buildSingleEmbed('badge', fallbackMetric) };
    }
    return { kind, ...buildSingleEmbed(kind) };
  });
  return { link, cards };
}

export function formatTokens(n: number | undefined | null): string {
  if (n === undefined || n === null || !Number.isFinite(n)) return '0';
  const abs = Math.abs(n);
  if (abs >= 999_995_000) return `${(n / 1_000_000_000).toFixed(2)}B`;
  if (abs >= 999_950) return `${(n / 1_000_000).toFixed(2)}M`;
  if (abs >= 1_000) return `${(n / 1_000).toFixed(1)}K`;
  const rounded = Math.round(n);
  return Object.is(rounded, -0) ? '0' : rounded.toLocaleString('en-US');
}

export function formatUSD(n: number | undefined | null): string {
  if (n === undefined || n === null || !Number.isFinite(n)) return '$0.00';
  if (n === 0) return '$0.00';
  const sign = n < 0 ? '-' : '';
  const abs = Math.abs(n);
  if (abs < 0.01) {
    const precise = abs.toFixed(4);
    return Number(precise) === 0 ? '$0.00' : `${sign}$${precise}`;
  }
  return `${sign}$${abs.toLocaleString('en-US', {
    minimumFractionDigits: 2,
    maximumFractionDigits: 2,
  })}`;
}

export function formatPercent(n: number | undefined | null): string {
  const percent = typeof n === 'number' ? n * 100 : 0;
  return Number.isFinite(percent) ? `${percent.toFixed(1)}%` : '0.0%';
}

export function canViewDeviceHealth(userId: string | undefined, owner: string | undefined, isAdmin?: boolean): boolean {
  return Boolean(userId && (isAdmin || owner === userId));
}

export function deviceHealthState(data: {
  online: boolean;
  disabled: boolean;
  historical: boolean;
  collection_health?: { pending_records: number; upload_failures: number };
}) {
  const snapshot = data.collection_health;
  if (!snapshot) return 'unknown';
  if (data.historical || !data.online || data.disabled) return 'historical';
  if (snapshot.upload_failures === 0) return 'current';
  return snapshot.pending_records > 0 ? 'backlog' : 'unconfirmed';
}

export function formatRelativeTime(
  iso: string | undefined | null,
  locale: 'zh' | 'en' = 'zh'
): string {
  if (!iso) return locale === 'zh' ? '从未' : 'Never';
  const date = new Date(iso);
  const ts = date.getTime();
  if (Number.isNaN(ts)) return locale === 'zh' ? '未知' : 'Unknown';
  if (ts <= 0 || date.getUTCFullYear() <= 1) {
    return locale === 'zh' ? '从未' : 'Never';
  }
  const diffSec = Math.max(0, Math.floor((Date.now() - ts) / 1000));
  if (diffSec < 60) return locale === 'zh' ? `${diffSec}秒前` : `${diffSec}s ago`;
  if (diffSec < 3600) {
    const m = Math.floor(diffSec / 60);
    return locale === 'zh' ? `${m}分钟前` : `${m}m ago`;
  }
  if (diffSec < 86400) {
    const h = Math.floor(diffSec / 3600);
    return locale === 'zh' ? `${h}小时前` : `${h}h ago`;
  }
  const d = Math.floor(diffSec / 86400);
  return locale === 'zh' ? `${d}天前` : `${d}d ago`;
}
