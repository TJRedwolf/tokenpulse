import { MAX_PROJECTS } from './analyticsQuery.js';
import type { BreakdownItem } from '../types/api.js';

export const MAX_ALIAS_LENGTH = 48;
export const MAX_PROJECT_ALIASES = 128;
const PROJECT_HASH = /^[0-9a-f]{16}$/;
const CONTROL_CHAR = /[\x00-\x1f\x7f]/;
type Aliases = Record<string, string>;

export type ProjectAliasUpdateResult =
  | { aliases: Aliases }
  | { error: 'group_limit' | 'total_limit' };

export function projectAliasKey(userId: string) {
  return `tokenpulse.projectAliases.${userId}`;
}

export function isValidAliasValue(value: string): boolean {
  const trimmed = value.trim();
  if (!trimmed) return true;
  if (CONTROL_CHAR.test(trimmed)) return false;
  return Array.from(trimmed).length <= MAX_ALIAS_LENGTH;
}

function normalizeAliasEntry(hash: string, value: unknown): string | null | undefined {
  if (!PROJECT_HASH.test(hash) || typeof value !== 'string') return undefined;
  const name = value.trim();
  if (!name) return null;
  if (CONTROL_CHAR.test(name) || Array.from(name).length > MAX_ALIAS_LENGTH) return undefined;
  return name;
}

export function validateProjectAliasUpdate(
  aliases: Aliases,
  edits: Record<string, unknown>
): ProjectAliasUpdateResult {
  const next: Aliases = {};
  for (const [hash, value] of Object.entries(aliases)) {
    const normalized = normalizeAliasEntry(hash, value);
    if (typeof normalized === 'string') {
      next[hash] = normalized;
    }
  }
  for (const [hash, value] of Object.entries(edits)) {
    const normalized = normalizeAliasEntry(hash, value);
    if (normalized === undefined) continue;
    if (normalized === null) {
      delete next[hash];
    } else {
      next[hash] = normalized;
    }
  }
  if (Object.keys(next).length > MAX_PROJECT_ALIASES) {
    return { error: 'total_limit' };
  }
  const counts = new Map<string, number>();
  for (const name of Object.values(next)) {
    const count = (counts.get(name) ?? 0) + 1;
    if (count > MAX_PROJECTS) return { error: 'group_limit' };
    counts.set(name, count);
  }
  return { aliases: next };
}

export function updateProjectAliases(aliases: Aliases, edits: Record<string, unknown>): Aliases | null {
  const result = validateProjectAliasUpdate(aliases, edits);
  return 'aliases' in result ? result.aliases : null;
}

export function readProjectAliases(userId: string): Aliases {
  try {
    const parsed = JSON.parse(localStorage.getItem(projectAliasKey(userId)) ?? '{}');
    if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
      return updateProjectAliases({}, parsed) ?? {};
    }
  } catch {
    return {};
  }
  return {};
}

export function writeProjectAliases(userId: string, aliases: Aliases): boolean {
  try {
    localStorage.setItem(projectAliasKey(userId), JSON.stringify(aliases));
    return true;
  } catch {
    return false;
  }
}

export function mergeProjectAliases(
  server: Record<string, string>,
  local: Record<string, string>
): { merged: Aliases; toUpload: Aliases } {
  const merged: Aliases = {};
  const toUpload: Aliases = {};
  const counts = new Map<string, number>();
  let total = 0;

  for (const [hash, value] of Object.entries(server ?? {})) {
    if (total >= MAX_PROJECT_ALIASES) break;
    const normalized = normalizeAliasEntry(hash, value);
    if (typeof normalized !== 'string') continue;
    const count = counts.get(normalized) ?? 0;
    if (count >= MAX_PROJECTS) continue;
    merged[hash] = normalized;
    counts.set(normalized, count + 1);
    total++;
  }

  for (const [hash, value] of Object.entries(local ?? {})) {
    if (total >= MAX_PROJECT_ALIASES) break;
    if (Object.prototype.hasOwnProperty.call(merged, hash)) continue;
    const normalized = normalizeAliasEntry(hash, value);
    if (typeof normalized !== 'string') continue;
    const count = counts.get(normalized) ?? 0;
    if (count >= MAX_PROJECTS) continue;
    merged[hash] = normalized;
    toUpload[hash] = normalized;
    counts.set(normalized, count + 1);
    total++;
  }

  return { merged, toUpload };
}

export function resolveProjectFilterLabel(
  projectParam: string,
  aliases: Record<string, string>
): { alias?: string; count: number; hashes: string[] } {
  const seen = new Set<string>();
  const hashes: string[] = [];
  for (const part of projectParam.split(',')) {
    const trimmed = part.trim();
    if (!trimmed || seen.has(trimmed)) continue;
    seen.add(trimmed);
    hashes.push(trimmed);
  }
  if (hashes.length === 0) {
    return { count: 0, hashes };
  }
  let sharedAlias: string | undefined;
  for (const hash of hashes) {
    if (!PROJECT_HASH.test(hash)) {
      return { count: hashes.length, hashes };
    }
    const candidate = aliases[hash]?.trim();
    if (!candidate) {
      return { count: hashes.length, hashes };
    }
    if (sharedAlias === undefined) {
      sharedAlias = candidate;
    } else if (sharedAlias !== candidate) {
      return { count: hashes.length, hashes };
    }
  }
  return { alias: sharedAlias, count: hashes.length, hashes };
}

interface ProjectGroup {
  hashes: string[];
  alias?: string;
  tokens: number;
}

export function groupProjects(projects: BreakdownItem[], aliases: Aliases) {
  const groups = new Map<string, ProjectGroup>();
  for (const { key, total_tokens } of projects) {
    if (key !== 'unknown' && !PROJECT_HASH.test(key)) continue;
    const alias = key === 'unknown' ? undefined : aliases[key];
    const id = alias ? `alias:${alias}` : key;
    const group: ProjectGroup = groups.get(id) ?? { hashes: [], alias, tokens: 0 };
    group.hashes.push(key);
    group.tokens += total_tokens;
    groups.set(id, group);
  }
  const rows = Array.from(groups.values());
  for (const row of rows) row.hashes.sort();
  return rows.sort((left, right) => right.tokens - left.tokens);
}
