export const DEFAULT_ETAG_CACHE_MAX_ENTRIES = 64;

export function buildAnalyticsEtagKey(token: string | null | undefined, queryString: string): string {
  return `${token || 'guest'}|${queryString}`;
}

export class BoundedEtagCache {
  private readonly maxEntries: number;
  private readonly entries = new Map<string, string>();
  private _generation = 0;

  constructor(maxEntries = DEFAULT_ETAG_CACHE_MAX_ENTRIES) {
    this.maxEntries = Math.max(1, Math.floor(maxEntries));
  }

  get generation(): number {
    return this._generation;
  }

  get size(): number {
    return this.entries.size;
  }

  get(key: string): string | undefined {
    const value = this.entries.get(key);
    if (value === undefined) return undefined;
    // Refresh entry recency (LRU)
    this.entries.delete(key);
    this.entries.set(key, value);
    return value;
  }

  set(key: string, etag: string | null | undefined): void {
    const normalized = etag?.trim();
    if (!normalized) {
      this.entries.delete(key);
      return;
    }
    if (this.entries.has(key)) {
      this.entries.delete(key);
    } else if (this.entries.size >= this.maxEntries) {
      const oldestKey = this.entries.keys().next().value;
      if (oldestKey !== undefined) {
        this.entries.delete(oldestKey);
      }
    }
    this.entries.set(key, normalized);
  }

  delete(key: string): void {
    this.entries.delete(key);
  }

  clear(): void {
    this._generation++;
    this.entries.clear();
  }
}
