import * as React from 'react';
import {
  computeAnchorScrollY,
  computeMotionDuration,
  easeOutDecel,
  MOTION_EASING,
  parseTranslateY,
} from '@/lib/motion';
import { cn } from '@/lib/utils';

interface SmoothHeightProps {
  children: React.ReactNode;
  className?: string;
  contentClassName?: string;
  durationMs?: number;
  /**
   * When provided, height animation only runs when this key changes (e.g. tab/view
   * switches), avoiding feedback loops with nested CollapsibleSection or table
   * collapse animations.
   */
  transitionKey?: string | number;
}

const CURTAIN_EXPAND_OFFSET_PX = -6;
const CURTAIN_COLLAPSE_OFFSET_PX = -4;

function prefersReducedMotion(): boolean {
  if (typeof window === 'undefined' || !window.matchMedia) return false;
  return window.matchMedia('(prefers-reduced-motion: reduce)').matches;
}

/**
 * Schedules a callback after the browser has committed and painted the locked
 * starting frame, preventing heavy DOM-mount frames from swallowing the start
 * of a CSS transition.
 */
function scheduleAfterPaint(callback: () => void): () => void {
  if (typeof window === 'undefined' || typeof window.requestAnimationFrame !== 'function') {
    const id = setTimeout(callback, 0);
    return () => clearTimeout(id);
  }
  let raf1 = 0;
  let raf2 = 0;
  raf1 = window.requestAnimationFrame(() => {
    raf1 = 0;
    raf2 = window.requestAnimationFrame(() => {
      raf2 = 0;
      callback();
    });
  });
  return () => {
    if (raf1) window.cancelAnimationFrame(raf1);
    if (raf2) window.cancelAnimationFrame(raf2);
  };
}

interface CollapseScrollAnchor {
  sync: () => void;
  stop: () => void;
}

let cancelActiveCollapseAnchor: (() => void) | null = null;

/**
 * Keeps a collapse/expand toggle button pinned at its pre-collapse viewport Y
 * while content above it shrinks, so the user's pointer stays right on the
 * button without jumping to an arbitrary page position. Stops automatically
 * when reaching scrollY=0, when the collapse finishes, or on manual user scroll.
 */
function createCollapseScrollAnchor(
  anchorEl: HTMLElement | null | undefined,
  animateFrames: boolean
): CollapseScrollAnchor | null {
  cancelActiveCollapseAnchor?.();
  cancelActiveCollapseAnchor = null;

  if (!anchorEl || typeof window === 'undefined' || window.scrollY <= 0) {
    return null;
  }

  const anchorTop = anchorEl.getBoundingClientRect().top;
  let active = true;
  let rafId = 0;

  const sync = () => {
    if (!active || !anchorEl.isConnected) return;
    const nextY = computeAnchorScrollY(
      window.scrollY,
      anchorEl.getBoundingClientRect().top,
      anchorTop
    );
    if (nextY !== null) {
      window.scrollTo(0, nextY);
    }
  };

  const stop = () => {
    if (!active) return;
    active = false;
    if (rafId) {
      window.cancelAnimationFrame(rafId);
      rafId = 0;
    }
    window.removeEventListener('wheel', stop);
    window.removeEventListener('touchstart', stop);
    window.removeEventListener('keydown', onKeyDown);
    if (cancelActiveCollapseAnchor === stop) {
      cancelActiveCollapseAnchor = null;
    }
  };

  const onKeyDown = (e: KeyboardEvent) => {
    if (
      e.key === 'ArrowUp' ||
      e.key === 'ArrowDown' ||
      e.key === 'PageUp' ||
      e.key === 'PageDown' ||
      e.key === 'Home' ||
      e.key === 'End' ||
      e.key === ' '
    ) {
      stop();
    }
  };

  window.addEventListener('wheel', stop, { passive: true });
  window.addEventListener('touchstart', stop, { passive: true });
  window.addEventListener('keydown', onKeyDown);
  cancelActiveCollapseAnchor = stop;

  if (animateFrames && typeof window.requestAnimationFrame === 'function') {
    const tick = () => {
      if (!active) return;
      sync();
      if (window.scrollY <= 0) {
        stop();
        return;
      }
      rafId = window.requestAnimationFrame(tick);
    };
    rafId = window.requestAnimationFrame(tick);
  }

  return { sync, stop };
}

/**
 * Smoothly animates a scroll container's scrollTop back to 0 in lockstep with
 * a collapse transition so scrollTop never fights against shrinking height.
 */
function animateScrollTopToZero(el: HTMLElement, durationMs: number): () => void {
  const startTop = el.scrollTop;
  if (startTop <= 1) return () => {};
  if (prefersReducedMotion() || typeof window.requestAnimationFrame !== 'function') {
    el.scrollTop = 0;
    return () => {};
  }

  // Finish slightly ahead of height hitting 0 so scrollTop never collides with maxScrollTop.
  const dur = Math.max(120, Math.round(durationMs * 0.85));
  let rafId = 0;
  let startTime: number | null = null;

  const cancel = () => {
    if (rafId) {
      window.cancelAnimationFrame(rafId);
      rafId = 0;
    }
  };

  const step = (now: number) => {
    if (startTime === null) startTime = now;
    const progress = Math.min(1, (now - startTime) / dur);
    const eased = easeOutDecel(progress);
    el.scrollTop = Math.max(0, startTop * (1 - eased));
    if (progress < 1) {
      rafId = window.requestAnimationFrame(step);
    } else {
      rafId = 0;
    }
  };

  rafId = window.requestAnimationFrame(step);
  return cancel;
}

/**
 * Smoothly animates vertical height changes of dynamic card sections without
 * keeping an explicit height or `overflow: hidden` once settled, so hover
 * tooltips, focus rings, and responsive width reflows stay unaffected.
 */
export function SmoothHeight({
  children,
  className,
  contentClassName,
  durationMs,
  transitionKey,
}: SmoothHeightProps) {
  const outerRef = React.useRef<HTMLDivElement | null>(null);
  const innerRef = React.useRef<HTMLDivElement | null>(null);
  const prevHeightRef = React.useRef<number | null>(null);
  const prevWidthRef = React.useRef<number | null>(null);
  const prevKeyRef = React.useRef<string | number | undefined>(transitionKey);
  const animatingRef = React.useRef(false);
  const timerRef = React.useRef<number | null>(null);
  const cancelFrameRef = React.useRef<(() => void) | null>(null);
  const keyedMode = transitionKey !== undefined;

  const clearStyles = React.useCallback((outer: HTMLDivElement, inner: HTMLDivElement) => {
    if (timerRef.current !== null) {
      window.clearTimeout(timerRef.current);
      timerRef.current = null;
    }
    cancelFrameRef.current?.();
    cancelFrameRef.current = null;
    animatingRef.current = false;
    outer.style.transition = '';
    outer.style.height = '';
    outer.style.overflow = '';
    outer.style.contain = '';
    inner.style.transition = '';
    inner.style.opacity = '';
    inner.style.willChange = '';
    prevHeightRef.current = inner.getBoundingClientRect().height;
    prevWidthRef.current = outer.getBoundingClientRect().width;
  }, []);

  const animateHeight = React.useCallback(
    (
      outer: HTMLDivElement,
      inner: HTMLDivElement,
      fromHeight: number,
      nextHeight: number,
      crossfadeContent: boolean
    ) => {
      if (timerRef.current !== null) {
        window.clearTimeout(timerRef.current);
        timerRef.current = null;
      }
      cancelFrameRef.current?.();
      cancelFrameRef.current = null;

      const delta = Math.abs(nextHeight - fromHeight);
      if (prefersReducedMotion()) {
        clearStyles(outer, inner);
        return;
      }

      if (delta <= 1) {
        if (!crossfadeContent) {
          clearStyles(outer, inner);
          return;
        }
        // Subtle content settle fade even when tab height happens to match.
        inner.style.transition = 'none';
        inner.style.opacity = '0.68';
        inner.style.willChange = 'opacity';
        cancelFrameRef.current = scheduleAfterPaint(() => {
          cancelFrameRef.current = null;
          inner.style.transition = 'opacity 160ms ease-out';
          inner.style.opacity = '1';
          timerRef.current = window.setTimeout(() => {
            clearStyles(outer, inner);
          }, 220);
        });
        prevHeightRef.current = nextHeight;
        return;
      }

      const dur = computeMotionDuration(delta, 'resize', durationMs);

      outer.style.transition = 'none';
      outer.style.height = `${fromHeight}px`;
      outer.style.overflow = 'hidden';
      outer.style.contain = 'layout';

      if (crossfadeContent) {
        inner.style.transition = 'none';
        inner.style.opacity = '0.68';
        inner.style.willChange = 'opacity';
      }

      animatingRef.current = true;
      prevHeightRef.current = nextHeight;

      cancelFrameRef.current = scheduleAfterPaint(() => {
        cancelFrameRef.current = null;
        const settledTarget = inner.getBoundingClientRect().height;
        outer.style.transition = `height ${dur}ms ${MOTION_EASING}`;
        outer.style.height = `${settledTarget}px`;
        prevHeightRef.current = settledTarget;

        if (crossfadeContent) {
          inner.style.transition = `opacity ${Math.min(180, Math.round(dur * 0.75))}ms ease-out`;
          inner.style.opacity = '1';
        }

        timerRef.current = window.setTimeout(() => {
          clearStyles(outer, inner);
        }, dur + 90);
      });
    },
    [durationMs, clearStyles]
  );

  React.useEffect(() => {
    const outer = outerRef.current;
    const inner = innerRef.current;
    if (!outer || !inner || typeof ResizeObserver === 'undefined') return;

    const handleTransitionEnd = (e: TransitionEvent) => {
      if (e.target !== outer || e.propertyName !== 'height') return;
      clearStyles(outer, inner);
    };

    outer.addEventListener('transitionend', handleTransitionEnd);

    const ro = new ResizeObserver(() => {
      const nextHeight = inner.getBoundingClientRect().height;
      const currentWidth = outer.getBoundingClientRect().width;

      if (prevHeightRef.current === null || prevWidthRef.current === null) {
        prevHeightRef.current = nextHeight;
        prevWidthRef.current = currentWidth;
        return;
      }

      if (Math.abs(currentWidth - prevWidthRef.current) > 1) {
        clearStyles(outer, inner);
        return;
      }

      if (keyedMode) {
        // In keyed mode, passively track idle height; only transitionKey changes animate.
        if (!animatingRef.current) {
          prevHeightRef.current = nextHeight;
        }
        return;
      }

      const fromHeight = animatingRef.current
        ? outer.getBoundingClientRect().height
        : prevHeightRef.current;
      prevWidthRef.current = currentWidth;
      animateHeight(outer, inner, fromHeight, nextHeight, false);
    });

    ro.observe(inner);

    return () => {
      outer.removeEventListener('transitionend', handleTransitionEnd);
      ro.disconnect();
      clearStyles(outer, inner);
    };
  }, [animateHeight, clearStyles, keyedMode]);

  React.useLayoutEffect(() => {
    if (!keyedMode) return;
    if (prevKeyRef.current === transitionKey) return;
    prevKeyRef.current = transitionKey;

    const outer = outerRef.current;
    const inner = innerRef.current;
    if (!outer || !inner) return;

    const fromHeight = animatingRef.current
      ? outer.getBoundingClientRect().height
      : (prevHeightRef.current ?? inner.getBoundingClientRect().height);
    const nextHeight = inner.getBoundingClientRect().height;
    prevWidthRef.current = outer.getBoundingClientRect().width;
    animateHeight(outer, inner, fromHeight, nextHeight, true);
  }, [transitionKey, keyedMode, animateHeight]);

  return (
    <div ref={outerRef} className={cn('min-w-0', className)}>
      <div ref={innerRef} className={cn('flow-root min-w-0', contentClassName)}>
        {children}
      </div>
    </div>
  );
}

interface CollapsibleSectionProps {
  open: boolean;
  children: React.ReactNode;
  className?: string;
  contentClassName?: string;
  durationMs?: number;
  /**
   * When this key changes while closing, reset immediately without running a
   * collapse animation so an outer SmoothHeight tab switch stays single-track.
   */
  resetKey?: string | number;
  /**
   * Optional scroll container whose scrollTop should glide back to 0 in sync
   * with the collapse animation.
   */
  scrollContainerRef?: React.RefObject<HTMLElement | null>;
  /**
   * Optional element below this section (typically the expand/collapse button)
   * to keep pinned under the user's pointer while collapsing.
   */
  anchorRef?: React.RefObject<HTMLElement | null>;
}

/**
 * True curtain-style expand/collapse container: keeps children mounted and
 * visible while folding shut, locks the start frame before starting the
 * transition on the next paint frame, seamlessly handles mid-flight reversals,
 * and keeps the wrapper locked at height 0 until React unmounts it.
 */
export function CollapsibleSection({
  open,
  children,
  className,
  contentClassName,
  durationMs,
  resetKey,
  scrollContainerRef,
  anchorRef,
}: CollapsibleSectionProps) {
  const [rendered, setRendered] = React.useState(open);
  if (open && !rendered) {
    setRendered(true);
  }

  const outerRef = React.useRef<HTMLDivElement | null>(null);
  const innerRef = React.useRef<HTMLDivElement | null>(null);
  const prevOpenRef = React.useRef(open);
  const prevResetKeyRef = React.useRef(resetKey);
  const timerRef = React.useRef<number | null>(null);
  const cancelFrameRef = React.useRef<(() => void) | null>(null);
  const cancelScrollRef = React.useRef<(() => void) | null>(null);
  const anchorHandleRef = React.useRef<CollapseScrollAnchor | null>(null);
  const cleanupListenerRef = React.useRef<(() => void) | null>(null);

  const cancelPending = React.useCallback((stopAnchor = true) => {
    if (timerRef.current !== null) {
      window.clearTimeout(timerRef.current);
      timerRef.current = null;
    }
    cancelFrameRef.current?.();
    cancelFrameRef.current = null;
    cancelScrollRef.current?.();
    cancelScrollRef.current = null;
    cleanupListenerRef.current?.();
    cleanupListenerRef.current = null;
    if (stopAnchor) {
      anchorHandleRef.current?.stop();
      anchorHandleRef.current = null;
    }
  }, []);

  // Final synchronous anchor sync right after collapsed content unmounts.
  React.useLayoutEffect(() => {
    if (rendered || open || !anchorHandleRef.current) return;
    anchorHandleRef.current.sync();
    anchorHandleRef.current.stop();
    anchorHandleRef.current = null;
  }, [rendered, open]);

  React.useLayoutEffect(() => {
    const wasOpen = prevOpenRef.current;
    const resetChanged = prevResetKeyRef.current !== resetKey;
    prevOpenRef.current = open;
    prevResetKeyRef.current = resetKey;

    if (wasOpen === open) return;

    cancelPending(true);

    const outer = outerRef.current;
    const inner = innerRef.current;
    const reduced = prefersReducedMotion();

    if (!outer || !inner || reduced || (!open && resetChanged)) {
      if (outer && inner && open) {
        outer.style.transition = '';
        outer.style.height = '';
        outer.style.overflow = '';
        outer.style.contain = '';
        inner.style.transition = '';
        inner.style.opacity = '';
        inner.style.transform = '';
        inner.style.willChange = '';
      }
      if (!open) {
        if (!resetChanged && reduced) {
          anchorHandleRef.current = createCollapseScrollAnchor(anchorRef?.current, false);
        }
        if (scrollContainerRef?.current) {
          scrollContainerRef.current.scrollTop = 0;
        }
        setRendered(false);
      }
      return;
    }

    if (open) {
      const fromHeight = outer.style.height ? outer.getBoundingClientRect().height : 0;
      const computedInner = window.getComputedStyle(inner);
      const fromOpacity =
        fromHeight > 0 ? Number.parseFloat(computedInner.opacity) || 0 : 0;
      const fromTranslateY =
        fromHeight > 0 ? parseTranslateY(computedInner.transform) : CURTAIN_EXPAND_OFFSET_PX;
      const initialTargetHeight = inner.getBoundingClientRect().height;

      outer.style.transition = 'none';
      outer.style.height = `${fromHeight}px`;
      outer.style.overflow = 'hidden';
      outer.style.contain = 'layout';

      inner.style.transition = 'none';
      inner.style.opacity = String(fromOpacity);
      inner.style.transform = `translate3d(0, ${fromTranslateY}px, 0)`;
      inner.style.willChange = 'transform, opacity';

      const finishOpen = () => {
        cancelPending();
        outer.style.transition = '';
        outer.style.height = '';
        outer.style.overflow = '';
        outer.style.contain = '';
        inner.style.transition = '';
        inner.style.opacity = '';
        inner.style.transform = '';
        inner.style.willChange = '';
      };

      cancelFrameRef.current = scheduleAfterPaint(() => {
        cancelFrameRef.current = null;
        const targetHeight = inner.getBoundingClientRect().height || initialTargetHeight;
        const dur = computeMotionDuration(Math.abs(targetHeight - fromHeight), 'expand', durationMs);

        if (Math.abs(targetHeight - fromHeight) <= 1) {
          finishOpen();
          return;
        }

        outer.style.transition = `height ${dur}ms ${MOTION_EASING}`;
        outer.style.height = `${targetHeight}px`;

        inner.style.transition = `opacity ${Math.round(dur * 0.85)}ms ease-out, transform ${dur}ms ${MOTION_EASING}`;
        inner.style.opacity = '1';
        inner.style.transform = 'translate3d(0, 0, 0)';

        const onEnd = (e: TransitionEvent) => {
          if (e.target !== outer || e.propertyName !== 'height') return;
          finishOpen();
        };
        outer.addEventListener('transitionend', onEnd);
        cleanupListenerRef.current = () => outer.removeEventListener('transitionend', onEnd);
        timerRef.current = window.setTimeout(finishOpen, dur + 90);
      });
    } else {
      const fromHeight = outer.getBoundingClientRect().height;
      if (fromHeight <= 1) {
        if (scrollContainerRef?.current) {
          scrollContainerRef.current.scrollTop = 0;
        }
        setRendered(false);
        return;
      }

      const computedInner = window.getComputedStyle(inner);
      const fromOpacity = Number.parseFloat(computedInner.opacity);
      const safeOpacity = Number.isFinite(fromOpacity) ? fromOpacity : 1;
      const fromTranslateY = parseTranslateY(computedInner.transform);

      outer.style.transition = 'none';
      outer.style.height = `${fromHeight}px`;
      outer.style.overflow = 'hidden';
      outer.style.contain = 'layout';

      inner.style.transition = 'none';
      inner.style.opacity = String(safeOpacity);
      inner.style.transform = `translate3d(0, ${fromTranslateY}px, 0)`;
      inner.style.willChange = 'transform, opacity';

      const dur = computeMotionDuration(fromHeight, 'collapse', durationMs);
      anchorHandleRef.current = createCollapseScrollAnchor(anchorRef?.current, true);

      const finishClose = () => {
        cancelPending(false);
        // Keep height: 0px / overflow: hidden / opacity: 0 intact until React
        // unmounts the wrapper so collapsed content never flashes back open.
        outer.style.transition = 'none';
        outer.style.height = '0px';
        outer.style.overflow = 'hidden';
        outer.style.contain = 'layout';
        inner.style.transition = 'none';
        inner.style.opacity = '0';
        inner.style.willChange = '';
        anchorHandleRef.current?.sync();
        if (scrollContainerRef?.current && scrollContainerRef.current.scrollTop > 0) {
          scrollContainerRef.current.scrollTop = 0;
        }
        setRendered(false);
      };

      cancelFrameRef.current = scheduleAfterPaint(() => {
        cancelFrameRef.current = null;
        outer.style.transition = `height ${dur}ms ${MOTION_EASING}`;
        outer.style.height = '0px';

        inner.style.transition = `opacity ${Math.round(dur * 0.65)}ms ease-out, transform ${Math.round(dur * 0.85)}ms ${MOTION_EASING}`;
        inner.style.opacity = '0';
        inner.style.transform = `translate3d(0, ${CURTAIN_COLLAPSE_OFFSET_PX}px, 0)`;

        if (scrollContainerRef?.current && scrollContainerRef.current.scrollTop > 0) {
          cancelScrollRef.current = animateScrollTopToZero(scrollContainerRef.current, dur);
        }

        const onEnd = (e: TransitionEvent) => {
          if (e.target !== outer || e.propertyName !== 'height') return;
          finishClose();
        };
        outer.addEventListener('transitionend', onEnd);
        cleanupListenerRef.current = () => outer.removeEventListener('transitionend', onEnd);
        timerRef.current = window.setTimeout(finishClose, dur + 90);
      });
    }
  }, [open, durationMs, resetKey, scrollContainerRef, anchorRef, cancelPending]);

  React.useEffect(() => () => cancelPending(true), [cancelPending]);

  if (!rendered) return null;

  return (
    <div ref={outerRef} className={cn('min-w-0', className)} aria-hidden={!open || undefined}>
      <div ref={innerRef} className={cn('flow-root min-w-0', contentClassName)}>
        {children}
      </div>
    </div>
  );
}

interface SmoothTableCollapseOptions {
  durationMs?: number;
  resetKey?: string | number;
  anchorRef?: React.RefObject<HTMLElement | null>;
}

/**
 * Smooth curtain expand/collapse for HTML <table> wrappers: keeps overflow <tr>
 * rows mounted while animating the wrapper by the exact net height of the
 * overflow rows (preserving horizontal scrollbars and borders), glides any
 * <tfoot> seamlessly along the moving bottom edge, softly fades overflow rows,
 * optionally keeps the toggle button pinned under the user's pointer while
 * collapsing, and only releases locked styles AFTER React commits sliced rows.
 */
export function useSmoothTableCollapse(
  expanded: boolean,
  defaultCount: number,
  totalCount: number,
  options: SmoothTableCollapseOptions = {}
) {
  const { durationMs, resetKey, anchorRef } = options;
  const containerRef = React.useRef<HTMLDivElement | null>(null);
  const [keepExpanded, setKeepExpanded] = React.useState(expanded);
  if (expanded && !keepExpanded) {
    setKeepExpanded(true);
  }
  const prevExpandedRef = React.useRef(expanded);
  const prevResetKeyRef = React.useRef(resetKey);
  const pendingStyleClearRef = React.useRef(false);
  const timerRef = React.useRef<number | null>(null);
  const cancelFrameRef = React.useRef<(() => void) | null>(null);
  const anchorHandleRef = React.useRef<CollapseScrollAnchor | null>(null);
  const cleanupListenerRef = React.useRef<(() => void) | null>(null);

  const cancelPending = React.useCallback((stopAnchor = true) => {
    if (timerRef.current !== null) {
      window.clearTimeout(timerRef.current);
      timerRef.current = null;
    }
    cancelFrameRef.current?.();
    cancelFrameRef.current = null;
    cleanupListenerRef.current?.();
    cleanupListenerRef.current = null;
    if (stopAnchor) {
      anchorHandleRef.current?.stop();
      anchorHandleRef.current = null;
    }
  }, []);

  const clearTableAnimStyles = React.useCallback((el: HTMLDivElement | null) => {
    if (!el) return;
    el.style.transition = '';
    el.style.height = '';
    el.style.overflow = '';
    el.style.contain = '';

    const tfoot = el.querySelector('tfoot') as HTMLElement | null;
    if (tfoot) {
      tfoot.style.transition = '';
      tfoot.style.transform = '';
      tfoot.style.position = '';
      tfoot.style.zIndex = '';
      tfoot.style.willChange = '';
    }

    const rows = el.querySelectorAll('tbody > tr');
    rows.forEach((node) => {
      const tr = node as HTMLElement;
      tr.style.transition = '';
      tr.style.opacity = '';
    });
  }, []);

  // Release locked collapse styles synchronously AFTER React has unmounted overflow rows.
  React.useLayoutEffect(() => {
    if (!pendingStyleClearRef.current || keepExpanded || expanded) return;
    pendingStyleClearRef.current = false;
    clearTableAnimStyles(containerRef.current);
    anchorHandleRef.current?.sync();
    anchorHandleRef.current?.stop();
    anchorHandleRef.current = null;
  }, [keepExpanded, expanded, clearTableAnimStyles]);

  React.useLayoutEffect(() => {
    const wasExpanded = prevExpandedRef.current;
    const resetChanged = prevResetKeyRef.current !== resetKey;
    prevExpandedRef.current = expanded;
    prevResetKeyRef.current = resetKey;

    if (totalCount <= defaultCount) {
      if (!expanded && keepExpanded) {
        cancelPending(true);
        pendingStyleClearRef.current = true;
        setKeepExpanded(false);
      }
      return;
    }
    if (wasExpanded === expanded) return;

    cancelPending(true);
    pendingStyleClearRef.current = false;

    const el = containerRef.current;
    const isHidden = !el || el.getClientRects().length === 0;
    const reduced = prefersReducedMotion();

    if (isHidden || reduced || (!expanded && resetChanged)) {
      if (el && expanded) {
        clearTableAnimStyles(el);
      }
      if (!expanded) {
        if (!isHidden && !resetChanged && reduced) {
          anchorHandleRef.current = createCollapseScrollAnchor(anchorRef?.current, false);
        }
        pendingStyleClearRef.current = true;
        setKeepExpanded(false);
      }
      return;
    }

    const table = el.querySelector('table');
    const bodyRows = el.querySelectorAll('tbody > tr');
    const cutoffRow = bodyRows[defaultCount - 1] as HTMLElement | undefined;
    const lastOverflowRow = bodyRows[bodyRows.length - 1] as HTMLElement | undefined;
    if (!table || !cutoffRow || !lastOverflowRow || bodyRows.length <= defaultCount) {
      if (!expanded) {
        pendingStyleClearRef.current = true;
        setKeepExpanded(false);
      }
      return;
    }

    // Measure natural full height from the table's scroll wrapper (includes horizontal
    // scrollbar and borders, unaffected by an active height lock on `el`).
    const naturalContentEl = table.parentElement ?? table;
    const fullHeight = naturalContentEl.getBoundingClientRect().height;
    const overflowHeight = Math.max(
      0,
      lastOverflowRow.getBoundingClientRect().bottom - cutoffRow.getBoundingClientRect().bottom
    );
    const collapsedHeight = Math.max(0, fullHeight - overflowHeight);

    if (overflowHeight <= 1) {
      if (!expanded) {
        pendingStyleClearRef.current = true;
        setKeepExpanded(false);
      } else {
        clearTableAnimStyles(el);
      }
      return;
    }

    const tfoot = table.querySelector('tfoot') as HTMLElement | null;
    const overflowRows: HTMLElement[] = [];
    for (let i = defaultCount; i < bodyRows.length; i++) {
      overflowRows.push(bodyRows[i] as HTMLElement);
    }

    if (expanded) {
      const wasLocked = Boolean(el.style.height);
      const fromHeight = wasLocked ? el.getBoundingClientRect().height : collapsedHeight;
      if (Math.abs(fullHeight - fromHeight) <= 1) {
        clearTableAnimStyles(el);
        return;
      }

      const startFootOffset = wasLocked
        ? -(fullHeight - fromHeight)
        : -overflowHeight;

      el.style.transition = 'none';
      el.style.height = `${fromHeight}px`;
      el.style.overflow = 'hidden';
      el.style.contain = 'layout';

      if (tfoot) {
        tfoot.style.transition = 'none';
        tfoot.style.position = 'relative';
        tfoot.style.zIndex = '15';
        tfoot.style.transform = `translate3d(0, ${startFootOffset}px, 0)`;
        tfoot.style.willChange = 'transform';
      }

      overflowRows.forEach((tr) => {
        const curOp = wasLocked ? (window.getComputedStyle(tr).opacity || '0') : '0';
        tr.style.transition = 'none';
        tr.style.opacity = curOp;
      });

      const dur = computeMotionDuration(Math.abs(fullHeight - fromHeight), 'expand', durationMs);

      const finish = () => {
        cancelPending();
        clearTableAnimStyles(el);
      };

      cancelFrameRef.current = scheduleAfterPaint(() => {
        cancelFrameRef.current = null;
        el.style.transition = `height ${dur}ms ${MOTION_EASING}`;
        el.style.height = `${fullHeight}px`;

        if (tfoot) {
          tfoot.style.transition = `transform ${dur}ms ${MOTION_EASING}`;
          tfoot.style.transform = 'translate3d(0, 0, 0)';
        }

        const fadeDur = Math.round(dur * 0.85);
        overflowRows.forEach((tr) => {
          tr.style.transition = `opacity ${fadeDur}ms ease-out`;
          tr.style.opacity = '1';
        });

        const onEnd = (e: TransitionEvent) => {
          if (e.target !== el || e.propertyName !== 'height') return;
          finish();
        };
        el.addEventListener('transitionend', onEnd);
        cleanupListenerRef.current = () => el.removeEventListener('transitionend', onEnd);
        timerRef.current = window.setTimeout(finish, dur + 90);
      });
    } else {
      const fromHeight = el.getBoundingClientRect().height;
      if (Math.abs(fromHeight - collapsedHeight) <= 1) {
        pendingStyleClearRef.current = true;
        setKeepExpanded(false);
        return;
      }

      const startFootOffset = el.style.height
        ? -(fullHeight - fromHeight)
        : 0;

      el.style.transition = 'none';
      el.style.height = `${fromHeight}px`;
      el.style.overflow = 'hidden';
      el.style.contain = 'layout';

      if (tfoot) {
        tfoot.style.transition = 'none';
        tfoot.style.position = 'relative';
        tfoot.style.zIndex = '15';
        tfoot.style.transform = `translate3d(0, ${startFootOffset}px, 0)`;
        tfoot.style.willChange = 'transform';
      }

      overflowRows.forEach((tr) => {
        const curOp = window.getComputedStyle(tr).opacity || '1';
        tr.style.transition = 'none';
        tr.style.opacity = curOp;
      });

      const dur = computeMotionDuration(Math.abs(fromHeight - collapsedHeight), 'collapse', durationMs);
      anchorHandleRef.current = createCollapseScrollAnchor(anchorRef?.current, true);

      const finish = () => {
        cancelPending(false);
        // Keep wrapper locked at collapsedHeight and footer at -overflowHeight
        // until React commits keepExpanded=false and unmounts overflow <tr> rows.
        el.style.transition = 'none';
        el.style.height = `${collapsedHeight}px`;
        el.style.overflow = 'hidden';
        el.style.contain = 'layout';
        if (tfoot) {
          tfoot.style.transition = 'none';
          tfoot.style.transform = `translate3d(0, ${-overflowHeight}px, 0)`;
          tfoot.style.willChange = '';
        }
        overflowRows.forEach((tr) => {
          tr.style.transition = 'none';
          tr.style.opacity = '0';
        });
        anchorHandleRef.current?.sync();
        pendingStyleClearRef.current = true;
        setKeepExpanded(false);
      };

      cancelFrameRef.current = scheduleAfterPaint(() => {
        cancelFrameRef.current = null;
        el.style.transition = `height ${dur}ms ${MOTION_EASING}`;
        el.style.height = `${collapsedHeight}px`;

        if (tfoot) {
          tfoot.style.transition = `transform ${dur}ms ${MOTION_EASING}`;
          tfoot.style.transform = `translate3d(0, ${-overflowHeight}px, 0)`;
        }

        const fadeDur = Math.round(dur * 0.65);
        overflowRows.forEach((tr) => {
          tr.style.transition = `opacity ${fadeDur}ms ease-out`;
          tr.style.opacity = '0';
        });

        const onEnd = (e: TransitionEvent) => {
          if (e.target !== el || e.propertyName !== 'height') return;
          finish();
        };
        el.addEventListener('transitionend', onEnd);
        cleanupListenerRef.current = () => el.removeEventListener('transitionend', onEnd);
        timerRef.current = window.setTimeout(finish, dur + 90);
      });
    }
  }, [expanded, defaultCount, totalCount, durationMs, resetKey, anchorRef, keepExpanded, cancelPending, clearTableAnimStyles]);

  React.useEffect(() => () => cancelPending(true), [cancelPending]);

  const renderedCount = expanded || keepExpanded ? totalCount : Math.min(defaultCount, totalCount);
  return { containerRef, renderedCount };
}
