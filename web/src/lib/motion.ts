export type MotionDirection = 'expand' | 'collapse' | 'resize';

export const MOTION_EASING = 'cubic-bezier(0.22, 1, 0.36, 1)';

export function clamp(value: number, min: number, max: number): number {
  if (!Number.isFinite(value)) return min;
  return Math.min(max, Math.max(min, value));
}

/**
 * Distance-adaptive duration in milliseconds so short (1-2 rows) and tall
 * (15+ rows) expand/collapse transitions feel consistent in visual velocity.
 * Collapse runs slightly brisker than expand for snappier dismissal.
 */
export function computeMotionDuration(
  deltaPx: number,
  direction: MotionDirection = 'expand',
  overrideMs?: number
): number {
  if (overrideMs !== undefined && Number.isFinite(overrideMs)) {
    return Math.max(0, Math.round(overrideMs));
  }
  const dist = Math.max(0, Number.isFinite(deltaPx) ? Math.abs(deltaPx) : 0);
  if (direction === 'resize') {
    return Math.round(clamp(160 + Math.sqrt(dist) * 7, 190, 320));
  }
  const expandMs = clamp(165 + Math.sqrt(dist) * 7.5, 200, 360);
  if (direction === 'collapse') {
    return Math.round(clamp(expandMs * 0.86, 175, 310));
  }
  return Math.round(expandMs);
}

/**
 * Smooth ease-out curve closely tracking CSS `cubic-bezier(0.22, 1, 0.36, 1)`.
 */
export function easeOutDecel(t: number): number {
  const x = clamp(t, 0, 1);
  return 1 - Math.pow(1 - x, 3.5);
}

/**
 * Parses the Y translation (in px) from a computed CSS `transform` value
 * (`none`, `matrix(...)`, or `matrix3d(...)`).
 */
export function parseTranslateY(transform: string | null | undefined): number {
  if (!transform || transform === 'none') return 0;
  const m3d = transform.match(/^matrix3d\((.+)\)$/);
  if (m3d) {
    const parts = m3d[1].split(',').map((s) => Number.parseFloat(s.trim()));
    return parts.length >= 14 && Number.isFinite(parts[13]) ? parts[13] : 0;
  }
  const m2d = transform.match(/^matrix\((.+)\)$/);
  if (m2d) {
    const parts = m2d[1].split(',').map((s) => Number.parseFloat(s.trim()));
    return parts.length >= 6 && Number.isFinite(parts[5]) ? parts[5] : 0;
  }
  return 0;
}

/**
 * Computes the next window scrollY needed to keep a collapse/expand toggle
 * button pinned at its pre-collapse viewport Y while content above it shrinks.
 * Returns null when no upward adjustment is needed (or already at page top).
 */
export function computeAnchorScrollY(
  currentScrollY: number,
  currentTop: number,
  anchorTop: number,
  tolerancePx = 0.25
): number | null {
  if (
    !Number.isFinite(currentScrollY) ||
    !Number.isFinite(currentTop) ||
    !Number.isFinite(anchorTop)
  ) {
    return null;
  }
  if (currentScrollY <= 0) return null;
  const delta = currentTop - anchorTop;
  if (delta >= -tolerancePx) return null;
  const nextY = Math.max(0, currentScrollY + delta);
  if (Math.abs(nextY - currentScrollY) <= tolerancePx) return null;
  return nextY;
}
