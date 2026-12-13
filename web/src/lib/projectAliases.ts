import { MAX_PROJECTS } from './analyticsQuery.js';
import type { BreakdownItem } from '../types/api.js';

export const MAX_ALIAS_LENGTH = 48;
const PROJECT_HASH = /^[0-9a-f]{16}$/;
type Aliases = Record<string, string>;

export function projectAliasKey(userId: string) {
  return `tokenpulse.projectAliases.${userId}`;
}

export function updateProjectAliases(aliases: Aliases, edits: Record<string, unknown>): Aliases | null {
  const next = { ...aliases };
  for (const [hash, value] of Object.entries(edits)) {
    if (!PROJECT_HASH.test(hash) || typeof value !== 'string' || value.length > MAX_ALIAS_LENGTH) continue;
    const name = value.trim();
    if (name) next[hash] = name;
    else delete next[hash];
  }
  const counts = new Map<string, number>();
  for (const name of Object.values(next)) {
    const count = (counts.get(name) ?? 0) + 1;
    if (count > MAX_PROJECTS) return null;
    counts.set(name, count);
  }
  return next;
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
