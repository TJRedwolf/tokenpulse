import type { TranslationKey } from '@/contexts/I18nContext';
import { isOutdatedVersion } from '@/lib/updateStatus';
import type { DeviceSummary } from '@/types/api';

export type StatusFilter = 'all' | 'online' | 'offline' | 'disabled' | 'attention';
export type SortKey = 'range' | 'today' | 'name' | 'last_seen';
export type ViewMode = 'grid' | 'list';

export const MAX_VISIBLE_TOOLS = 4;

export interface DeviceCounts {
  online: number;
  offline: number;
  disabled: number;
  attention: number;
  updatable: number;
  healthIssues: number;
  hasAnyHealthVisibility: boolean;
}

export interface TodayCostSummary {
  total: number;
  unavailable: boolean;
  partial: boolean;
}

export function formatAgentVersion(v?: string): string {
  if (!v) return '';
  const trimmed = v.trim();
  if (!trimmed) return '';
  if (trimmed.toLowerCase() === 'dev') return 'dev';
  return /^[vV]/.test(trimmed) ? trimmed : `v${trimmed}`;
}

export function hasHealthIssue(d: DeviceSummary): boolean {
  const s = d.health_summary?.status;
  return s === 'error' || s === 'warning';
}

export function deviceNeedsAttention(d: DeviceSummary, latestVersion?: string): boolean {
  if (d.disabled) return false;
  if (hasHealthIssue(d)) return true;
  if (d.update_status === 'failed') return true;
  if (latestVersion && isOutdatedVersion(d.agent_version, latestVersion)) return true;
  if (!d.online && Boolean(d.last_seen_at)) return true;
  return false;
}

export function computeTodayCostSummary(devices: DeviceSummary[]): TodayCostSummary {
  let total = 0;
  let hasIncomplete = false;
  for (const d of devices) {
    if (d.today_cost_unavailable) {
      hasIncomplete = true;
    } else {
      total += d.today_cost_usd || 0;
      if (d.today_partial_cost) {
        hasIncomplete = true;
      }
    }
  }
  return {
    total,
    unavailable: hasIncomplete && total === 0,
    partial: hasIncomplete && total > 0,
  };
}

export function computeDeviceCounts(devices: DeviceSummary[], latestVersion?: string): DeviceCounts {
  let online = 0;
  let offline = 0;
  let disabled = 0;
  let attention = 0;
  let updatable = 0;
  let healthIssues = 0;
  let hasAnyHealthVisibility = false;

  for (const d of devices) {
    if (d.disabled) {
      disabled++;
    } else if (d.online) {
      online++;
    } else {
      offline++;
    }
    if (deviceNeedsAttention(d, latestVersion)) attention++;
    if (!d.disabled && latestVersion && isOutdatedVersion(d.agent_version, latestVersion)) {
      updatable++;
    }
    if (d.health_summary) {
      hasAnyHealthVisibility = true;
      if (hasHealthIssue(d)) healthIssues++;
    }
  }
  return { online, offline, disabled, attention, updatable, healthIssues, hasAnyHealthVisibility };
}

export function filterAndSortDevices(
  devices: DeviceSummary[],
  search: string,
  statusFilter: StatusFilter,
  sortBy: SortKey,
  latestVersion?: string
): DeviceSummary[] {
  const q = search.trim().toLowerCase();
  const list = devices.filter((d) => {
    if (statusFilter === 'online' && (!d.online || d.disabled)) return false;
    if (statusFilter === 'offline' && (d.online || d.disabled)) return false;
    if (statusFilter === 'disabled' && !d.disabled) return false;
    if (statusFilter === 'attention' && !deviceNeedsAttention(d, latestVersion)) return false;
    if (q) {
      const hay = [
        d.device_name,
        d.device_id,
        d.group_name,
        d.owner_name,
        d.os,
        d.os_distro,
        ...(d.tags ?? []),
        ...(d.active_tools ?? []),
      ]
        .filter(Boolean)
        .join(' ')
        .toLowerCase();
      if (!hay.includes(q)) return false;
    }
    return true;
  });

  const sorted = [...list];
  sorted.sort((a, b) => {
    if (sortBy === 'today') {
      const diff = (b.today_tokens ?? 0) - (a.today_tokens ?? 0);
      if (diff !== 0) return diff;
    } else if (sortBy === 'name') {
      return (a.device_name || a.device_id).localeCompare(b.device_name || b.device_id);
    } else if (sortBy === 'last_seen') {
      const ta = a.last_seen_at ? Date.parse(a.last_seen_at) : 0;
      const tb = b.last_seen_at ? Date.parse(b.last_seen_at) : 0;
      if (tb !== ta) return tb - ta;
    } else {
      const diff = (b.total_tokens || 0) - (a.total_tokens || 0);
      if (diff !== 0) return diff;
    }
    return (a.device_name || a.device_id).localeCompare(b.device_name || b.device_id);
  });
  return sorted;
}

export function buildDeviceHostMeta(
  device: DeviceSummary,
  t: (key: TranslationKey) => string
): string {
  const deployLabel =
    device.deploy_mode === 'docker'
      ? t('device.deployDocker')
      : device.deploy_mode === 'binary'
        ? t('device.deployBinary')
        : '';
  return [device.os_distro || device.os, device.arch, formatAgentVersion(device.agent_version), deployLabel]
    .filter(Boolean)
    .join(' · ');
}
