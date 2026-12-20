export const ACTIVE_UPDATE_STATUSES = new Set([
  'pending',
  'downloading',
  'applying',
  'restarting',
]);

export function isUpdateInProgress(status?: string): boolean {
  return Boolean(status && ACTIVE_UPDATE_STATUSES.has(status.trim()));
}

export interface ParsedSemver {
  major: number;
  minor: number;
  patch: number;
  prerelease: string[];
  gitCommits: number;
}

export function normalizeVersion(v?: string): string {
  if (!v) return '';
  return v.trim().replace(/^[vV]/, '');
}

function stripGitDescribeSuffix(s: string): { base: string; gitCommits: number } {
  let base = s;
  if (base.endsWith('-dirty') && base.length > '-dirty'.length) {
    base = base.slice(0, -'-dirty'.length);
  }

  const lastDash = base.lastIndexOf('-');
  if (lastDash <= 0) {
    return { base, gitCommits: 0 };
  }
  const hashPart = base.slice(lastDash + 1);
  if (
    hashPart.length < 5 ||
    (hashPart[0] !== 'g' && hashPart[0] !== 'G') ||
    !/^[0-9a-fA-F]+$/.test(hashPart.slice(1))
  ) {
    return { base, gitCommits: 0 };
  }

  const beforeHash = base.slice(0, lastDash);
  const prevDash = beforeHash.lastIndexOf('-');
  if (prevDash <= 0) {
    return { base, gitCommits: 0 };
  }
  const commitsPart = beforeHash.slice(prevDash + 1);
  if (!/^\d+$/.test(commitsPart)) {
    return { base, gitCommits: 0 };
  }
  const commits = Number(commitsPart);
  if (!Number.isSafeInteger(commits) || commits <= 0) {
    return { base, gitCommits: 0 };
  }

  return { base: beforeHash.slice(0, prevDash), gitCommits: commits };
}

export function parseSemver(raw?: string): ParsedSemver | null {
  const v = normalizeVersion(raw);
  if (!v || v.toLowerCase() === 'dev') return null;

  const plusIdx = v.indexOf('+');
  const withoutBuild = plusIdx >= 0 ? v.slice(0, plusIdx) : v;
  if (!withoutBuild) return null;

  const { base, gitCommits } = stripGitDescribeSuffix(withoutBuild);

  const dashIdx = base.indexOf('-');
  const core = dashIdx >= 0 ? base.slice(0, dashIdx) : base;
  let prerelease: string[] = [];
  if (dashIdx >= 0) {
    const pre = base.slice(dashIdx + 1);
    if (!pre) return null;
    prerelease = pre.split('.');
    if (prerelease.some((p) => p.length === 0)) return null;
  }

  const parts = core.split('.');
  if (parts.length !== 3) return null;
  const nums = parts.map((p) => (/^\d+$/.test(p) ? Number(p) : NaN));
  if (nums.some((n) => !Number.isSafeInteger(n))) return null;

  return {
    major: nums[0],
    minor: nums[1],
    patch: nums[2],
    prerelease,
    gitCommits,
  };
}

export function compareVersions(a?: string, b?: string): number {
  const pa = parseSemver(a);
  const pb = parseSemver(b);
  if (!pa && !pb) return 0;
  if (!pa) return -1;
  if (!pb) return 1;

  if (pa.major !== pb.major) return pa.major > pb.major ? 1 : -1;
  if (pa.minor !== pb.minor) return pa.minor > pb.minor ? 1 : -1;
  if (pa.patch !== pb.patch) return pa.patch > pb.patch ? 1 : -1;

  if (pa.prerelease.length === 0 && pb.prerelease.length === 0) {
    if (pa.gitCommits !== pb.gitCommits) return pa.gitCommits > pb.gitCommits ? 1 : -1;
    return 0;
  }
  if (pa.prerelease.length === 0) return 1;
  if (pb.prerelease.length === 0) return -1;

  const len = Math.max(pa.prerelease.length, pb.prerelease.length);
  for (let i = 0; i < len; i++) {
    const ia = pa.prerelease[i];
    const ib = pb.prerelease[i];
    if (ia === undefined) return -1;
    if (ib === undefined) return 1;
    const na = /^\d+$/.test(ia) ? Number(ia) : null;
    const nb = /^\d+$/.test(ib) ? Number(ib) : null;
    if (na !== null && nb !== null) {
      if (na !== nb) return na > nb ? 1 : -1;
    } else if (na !== null) {
      return -1;
    } else if (nb !== null) {
      return 1;
    } else if (ia !== ib) {
      return ia > ib ? 1 : -1;
    }
  }

  if (pa.gitCommits !== pb.gitCommits) return pa.gitCommits > pb.gitCommits ? 1 : -1;
  return 0;
}

export function isOutdatedVersion(current?: string, latest?: string): boolean {
  if (!parseSemver(latest)) return false;
  const trimmed = current?.trim() ?? '';
  if (!trimmed || trimmed.toLowerCase() === 'dev') return false;
  return compareVersions(latest, trimmed) > 0;
}

export function isUpToDateVersion(current?: string, latest?: string): boolean {
  if (!parseSemver(latest)) return false;
  const trimmed = current?.trim() ?? '';
  if (!trimmed || trimmed.toLowerCase() === 'dev') return false;
  if (!parseSemver(trimmed)) return false;
  return compareVersions(latest, trimmed) <= 0;
}

export function formatVersionLabel(v?: string): string {
  if (!v) return '—';
  const trimmed = v.trim();
  if (!trimmed) return '—';
  if (trimmed.toLowerCase() === 'dev') return 'dev';
  return trimmed.startsWith('v') || trimmed.startsWith('V') ? trimmed : `v${trimmed}`;
}

export type UpdateTaskBadgeKind =
  | 'pending'
  | 'downloading'
  | 'applying'
  | 'restarting'
  | 'failed'
  | 'unknown';

export type DeviceUpdateBadgeKind = UpdateTaskBadgeKind | 'outdated' | 'up_to_date';

export interface DeviceUpdateBadge {
  kind: DeviceUpdateBadgeKind;
  rawStatus?: string;
}

export type HubVersionBadgeKind = 'update_available' | 'up_to_date';

export type AgentsSummaryBadge =
  | { kind: 'outdated'; count: number }
  | { kind: 'all_up_to_date' };

export function resolveHubVersionBadge(
  hub?: { current_version?: string; update_available?: boolean } | null,
  latestVersion?: string
): HubVersionBadgeKind | null {
  if (hub?.update_available) {
    return 'update_available';
  }
  if (isUpToDateVersion(hub?.current_version, latestVersion)) {
    return 'up_to_date';
  }
  return null;
}

export function resolveHubTaskBadge(status?: string): DeviceUpdateBadge | null {
  const trimmed = status?.trim() ?? '';
  if (!trimmed || trimmed === 'succeeded') return null;
  if (
    trimmed === 'pending' ||
    trimmed === 'downloading' ||
    trimmed === 'applying' ||
    trimmed === 'restarting' ||
    trimmed === 'failed'
  ) {
    return { kind: trimmed };
  }
  return { kind: 'unknown', rawStatus: trimmed };
}

export function resolveDeviceUpdateBadge(
  device: { agent_version?: string; update_status?: string },
  latestVersion?: string
): DeviceUpdateBadge | null {
  const status = device.update_status?.trim() ?? '';
  if (
    status === 'pending' ||
    status === 'downloading' ||
    status === 'applying' ||
    status === 'restarting'
  ) {
    return { kind: status };
  }

  const upToDate = isUpToDateVersion(device.agent_version, latestVersion);
  if (status === 'failed') {
    return upToDate ? { kind: 'up_to_date' } : { kind: 'failed' };
  }
  if (status !== '' && status !== 'succeeded') {
    return { kind: 'unknown', rawStatus: status };
  }

  if (isOutdatedVersion(device.agent_version, latestVersion)) {
    return { kind: 'outdated' };
  }
  if (upToDate) {
    return { kind: 'up_to_date' };
  }
  return null;
}

export function resolveAgentsSummaryBadge(
  devices: ReadonlyArray<{ agent_version?: string; disabled?: boolean }>,
  latestVersion?: string,
  outdatedDevicesCount?: number
): AgentsSummaryBadge | null {
  const count = outdatedDevicesCount ?? 0;
  if (count > 0) {
    return { kind: 'outdated', count };
  }
  if (!parseSemver(latestVersion) || devices.length === 0) {
    return null;
  }
  const enabledDevices = devices.filter((d) => !d.disabled);
  if (enabledDevices.some((d) => isOutdatedVersion(d.agent_version, latestVersion))) {
    return null;
  }
  if (!enabledDevices.some((d) => isUpToDateVersion(d.agent_version, latestVersion))) {
    return null;
  }
  return { kind: 'all_up_to_date' };
}
