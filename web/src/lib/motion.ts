export type MotionDirection = 'expand' | 'collapse' | 'resize';

export const MOTION_EASING = 'cubic-bezier(0.22, 1, 0.36, 1)';
export const MOTION_EASING_BEZIER = [0.22, 1, 0.36, 1] as const;

export function clamp(value: number, min: number, max: number): number {
  if (!Number.isFinite(value)) return min;
  return Math.min(max, Math.max(min, value));
}

export function lerp(from: number, to: number, t: number): number {
  return from + (to - from) * t;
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
 * Evaluates a CSS cubic-bezier(x1, y1, x2, y2) timing function at progress x in [0, 1].
 * Uses Newton-Raphson iteration with bisection fallback for accuracy (< 1e-6).
 */
export function evalCubicBezier(
  x: number,
  x1: number,
  y1: number,
  x2: number,
  y2: number
): number {
  const clamped = clamp(x, 0, 1);
  if (clamped <= 0) return 0;
  if (clamped >= 1) return 1;

  const cx = 3 * x1;
  const bx = 3 * (x2 - x1) - cx;
  const ax = 1 - cx - bx;

  const cy = 3 * y1;
  const by = 3 * (y2 - y1) - cy;
  const ay = 1 - cy - by;

  const sampleX = (u: number) => ((ax * u + bx) * u + cx) * u;
  const sampleY = (u: number) => ((ay * u + by) * u + cy) * u;
  const sampleDerivX = (u: number) => (3 * ax * u + 2 * bx) * u + cx;

  // Solve sampleX(u) = clamped for u in [0, 1]
  let u = clamped;
  for (let i = 0; i < 6; i++) {
    const err = sampleX(u) - clamped;
    if (Math.abs(err) < 1e-6) break;
    const d = sampleDerivX(u);
    if (Math.abs(d) < 1e-6) break;
    u = clamp(u - err / d, 0, 1);
  }

  // Bisection fallback when Newton step didn't converge tightly
  if (Math.abs(sampleX(u) - clamped) >= 1e-5) {
    let lo = 0;
    let hi = 1;
    u = clamped;
    for (let i = 0; i < 16; i++) {
      const val = sampleX(u);
      if (Math.abs(val - clamped) < 1e-6) break;
      if (val < clamped) lo = u;
      else hi = u;
      u = (lo + hi) * 0.5;
    }
  }

  return clamp(sampleY(u), 0, 1);
}

/**
 * Exact evaluation of CSS `cubic-bezier(0.22, 1, 0.36, 1)` used across all
 * expand/collapse transitions so JS-driven frames match CSS transitions.
 */
export function easeOutDecel(t: number): number {
  const [x1, y1, x2, y2] = MOTION_EASING_BEZIER;
  return evalCubicBezier(t, x1, y1, x2, y2);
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
 * Respects `minScrollY` so collapsing never pushes an already-visible card
 * progressively lower on screen across repeated expand/collapse cycles.
 * Returns null when no upward adjustment is needed (or already at minScrollY).
 */
export function computeAnchorScrollY(
  currentScrollY: number,
  currentTop: number,
  anchorTop: number,
  tolerancePx = 0.25,
  minScrollY = 0
): number | null {
  if (
    !Number.isFinite(currentScrollY) ||
    !Number.isFinite(currentTop) ||
    !Number.isFinite(anchorTop)
  ) {
    return null;
  }
  const floorY = Math.max(0, Number.isFinite(minScrollY) ? minScrollY : 0);
  if (currentScrollY <= floorY + tolerancePx) return null;
  const delta = currentTop - anchorTop;
  if (delta >= -tolerancePx) return null;
  const nextY = Math.max(floorY, currentScrollY + delta);
  if (Math.abs(nextY - currentScrollY) <= tolerancePx) return null;
  return nextY;
}

/**
 * Clamps the effective animated height for a collapsible section nested inside
 * a bounded scroll container (`overflow-y: auto` + `maxHeight`) so neither
 * expanding nor collapsing wastes frames animating clipped off-screen content.
 */
export function computeClippedCollapsibleHeight(
  fullHeight: number,
  visibleSliceHeight: number,
  scrollTop = 0
): number {
  const safeFull = Math.max(0, Number.isFinite(fullHeight) ? fullHeight : 0);
  if (!Number.isFinite(visibleSliceHeight) || visibleSliceHeight <= 0) {
    return safeFull;
  }
  const safeScrollTop = Math.max(0, Number.isFinite(scrollTop) ? scrollTop : 0);
  // Keep enough height to cover both the currently visible slice and the scrolled
  // distance so scrolling back to 0 glides smoothly without revealing a blank gap.
  const effectiveVisible = visibleSliceHeight + safeScrollTop;
  if (safeFull <= effectiveVisible + 2) {
    return safeFull;
  }
  return effectiveVisible;
}

// ---------------------------------------------------------------------------
// Global layout transition coordinator (e.g. sidebar width transitions).
// Allows heavy ResizeObserver consumers like EChartBox to defer per-frame
// canvas redraws until the layout transition settles, without React re-renders.
// ---------------------------------------------------------------------------

let activeLayoutTransitions = 0;
const layoutTransitionEndListeners = new Set<() => void>();

export function isLayoutTransitioning(): boolean {
  return activeLayoutTransitions > 0;
}

export function subscribeLayoutTransitionEnd(listener: () => void): () => void {
  layoutTransitionEndListeners.add(listener);
  return () => {
    layoutTransitionEndListeners.delete(listener);
  };
}

export function beginLayoutTransition(): () => void {
  activeLayoutTransitions += 1;
  let ended = false;
  return () => {
    if (ended) return;
    ended = true;
    activeLayoutTransitions = Math.max(0, activeLayoutTransitions - 1);
    if (activeLayoutTransitions === 0) {
      layoutTransitionEndListeners.forEach((listener) => {
        try {
          listener();
        } catch {
          // ignore listener errors
        }
      });
    }
  };
}
