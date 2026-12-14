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
export const profileCardKinds = ['stats', 'heatmap'] as const;

export function profileShareLinks(
  origin: string,
  page: ProfilePageSettings,
  { locale, theme }: Pick<ProfileCardQuery, 'locale' | 'theme'>
) {
  if (!page.enabled || !profileUsername.test(page.username)) return null;
  const kinds = profileCardKinds.filter((kind) => page[kind]);
  if (!kinds.length) return null;
  let base: URL;
  try {
    base = new URL(`/u/${page.username}`, origin);
  } catch {
    return null;
  }
  if (base.protocol !== 'https:' && base.protocol !== 'http:') return null;
  const address = `${base.origin}${base.pathname}`;
  const pageParams = theme === 'auto'
    ? new URLSearchParams({ locale })
    : new URLSearchParams({ locale, theme });
  const link = `${address}?${pageParams}`;
  const escapeAttribute = (value: string) => value.replace(/&/g, '&amp;').replace(/"/g, '&quot;').replace(/</g, '&lt;');
  const cards = kinds.map((kind) => {
    const image = `${address}/${kind}.svg?${pageParams}`;
    if (theme === 'auto') {
      const darkImage = `${address}/${kind}.svg?${new URLSearchParams({ locale, theme: 'dark' })}`;
      const lightImage = `${address}/${kind}.svg?${new URLSearchParams({ locale, theme: 'light' })}`;
      return {
        kind,
        markdown: `[![TokenPulse ${kind}](${image})](${link})`,
        html: `<a href="${escapeAttribute(link)}"><picture><source media="(prefers-color-scheme: dark)" srcset="${escapeAttribute(darkImage)}"><source media="(prefers-color-scheme: light)" srcset="${escapeAttribute(lightImage)}"><img src="${escapeAttribute(image)}" alt="TokenPulse ${kind}" width="100%"></picture></a>`,
      };
    }
    return {
      kind,
      markdown: `[![TokenPulse ${kind}](${image})](${link})`,
      html: `<a href="${escapeAttribute(link)}"><img src="${escapeAttribute(image)}" alt="TokenPulse ${kind}" width="100%"></a>`,
    };
  });
  return { link, cards };
}

export function formatTokens(n: number | undefined | null): string {
  if (n === undefined || n === null || Number.isNaN(n)) return '0';
  const abs = Math.abs(n);
  if (abs >= 999_995_000) return `${(n / 1_000_000_000).toFixed(2)}B`;
  if (abs >= 999_950) return `${(n / 1_000_000).toFixed(2)}M`;
  if (abs >= 1_000) return `${(n / 1_000).toFixed(1)}K`;
  return Math.round(n).toLocaleString('en-US');
}

export function formatUSD(n: number | undefined | null): string {
  if (n === undefined || n === null || Number.isNaN(n)) return '$0.00';
  if (n > 0 && n < 0.01) return `$${n.toFixed(4)}`;
  return `$${n.toLocaleString('en-US', {
    minimumFractionDigits: 2,
    maximumFractionDigits: 2,
  })}`;
}

export function formatPercent(n: number | undefined | null): string {
  if (n === undefined || n === null || Number.isNaN(n)) return '0.0%';
  return `${(n * 100).toFixed(1)}%`;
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
