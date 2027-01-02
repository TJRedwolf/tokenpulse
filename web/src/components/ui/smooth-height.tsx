import * as React from 'react';
import { ChevronDown } from 'lucide-react';
import {
  computeAnchorScrollY,
  computeClippedCollapsibleHeight,
  computeMotionDuration,
  easeOutDecel,
  lerp,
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
const MAX_ANIMATED_TABLE_ROWS = 24;

function prefersReducedMotion(): boolean {
  if (typeof window === 'undefined' || !window.matchMedia) return false;
  return window.matchMedia('(prefers-reduced-motion: reduce)').matches;
}

function nowMs(): number {
  if (typeof performance !== 'undefined' && typeof performance.now === 'function') {
    return performance.now();
  }
  return Date.now();
}

interface MotionLoopOptions {
  durationMs: number;
  /**
   * Wait one animation frame before starting the clock so a heavy initial DOM
   * mount frame doesn't eat the beginning of an expand animation. Set to false
   * for collapses and mid-flight reversals for instant response.
   */
  deferFirstFrame?: boolean;
  onFrame: (eased: number, rawProgress: number) => void;
  onComplete: () => void;
}

/**
 * Single-timeline rAF animation driver so height, opacity, transform, inner
 * scrollTop, and window scroll anchoring all advance in exact lockstep within
 * the same paint frame (zero phase lag, zero transitionend races).
 */
function runMotionLoop({
  durationMs,
  deferFirstFrame = false,
  onFrame,
  onComplete,
}: MotionLoopOptions): () => void {
  if (
    durationMs <= 0 ||
    typeof window === 'undefined' ||
    typeof window.requestAnimationFrame !== 'function'
  ) {
    onFrame(1, 1);
    onComplete();
    return () => {};
  }

  let rafId = 0;
  let fallbackTimer: number | null = null;
  let finished = false;
  let startTime: number | null = deferFirstFrame ? null : nowMs();
  let waitingMountFrame = deferFirstFrame;

  const cleanup = () => {
    if (rafId) {
      window.cancelAnimationFrame(rafId);
      rafId = 0;
    }
    if (fallbackTimer !== null) {
      window.clearTimeout(fallbackTimer);
      fallbackTimer = null;
    }
  };

  const finishNow = () => {
    if (finished) return;
    finished = true;
    cleanup();
    onFrame(1, 1);
    onComplete();
  };

  const tick = (frameNow: number) => {
    if (finished) return;
    if (waitingMountFrame) {
      waitingMountFrame = false;
      startTime = frameNow;
      rafId = window.requestAnimationFrame(tick);
      return;
    }
    if (startTime === null) {
      startTime = frameNow;
    }
    const elapsed = Math.max(0, frameNow - startTime);
    const raw = Math.min(1, elapsed / durationMs);
    const eased = easeOutDecel(raw);
    onFrame(eased, raw);
    if (raw < 1) {
      rafId = window.requestAnimationFrame(tick);
    } else {
      finished = true;
      cleanup();
      onComplete();
    }
  };

  rafId = window.requestAnimationFrame(tick);
  fallbackTimer = window.setTimeout(finishNow, durationMs + 180);

  return () => {
    finished = true;
    cleanup();
  };
}

interface CollapseScrollAnchor {
  sync: () => void;
  stop: () => void;
}

let cancelActiveCollapseAnchor: (() => void) | null = null;
let overflowAnchorLockCount = 0;
let savedOverflowAnchor: string | null = null;

/**
 * Temporarily disables browser CSS scroll anchoring (`overflow-anchor: none`)
 * during collapse animations and React unmount commits so Chromium doesn't
 * silently shift window.scrollY and cause ratchet drift across repeated toggles.
 */
function acquireOverflowAnchorLock(): () => void {
  if (typeof document === 'undefined' || !document.documentElement) {
    return () => {};
  }
  const root = document.documentElement;
  if (overflowAnchorLockCount === 0) {
    savedOverflowAnchor = root.style.overflowAnchor;
    root.style.overflowAnchor = 'none';
  }
  overflowAnchorLockCount += 1;

  let released = false;
  return () => {
    if (released) return;
    released = true;
    overflowAnchorLockCount = Math.max(0, overflowAnchorLockCount - 1);
    if (overflowAnchorLockCount === 0 && savedOverflowAnchor !== null) {
      root.style.overflowAnchor = savedOverflowAnchor;
      savedOverflowAnchor = null;
    }
  };
}

const ANCHOR_TOP_BREATHING_PX = 24;

/**
 * Keeps a collapse/expand toggle button pinned at its pre-collapse viewport Y
 * ONLY when the collapsing subject has actually scrolled above the viewport
 * (`subjectTop < 0`). When the subject is already visible on screen, returns
 * null so repeated expand/collapse toggles never ratchet the card downward.
 */
function createCollapseScrollAnchor(
  anchorEl: HTMLElement | null | undefined,
  subjectEl?: HTMLElement | null
): CollapseScrollAnchor | null {
  cancelActiveCollapseAnchor?.();
  cancelActiveCollapseAnchor = null;

  if (!anchorEl || typeof window === 'undefined' || window.scrollY <= 0) {
    return null;
  }
  if (anchorEl.getClientRects().length === 0) {
    return null;
  }

  let minScrollY = 0;
  if (subjectEl) {
    if (subjectEl.getClientRects().length === 0) {
      return null;
    }
    const subjectTop = subjectEl.getBoundingClientRect().top;
    // Subject starts inside the viewport: user did not scroll past it, so do not
    // pull scrollY upward (which would push the card progressively lower each cycle).
    if (subjectTop >= 0) {
      return null;
    }
    minScrollY = Math.max(0, window.scrollY + subjectTop - ANCHOR_TOP_BREATHING_PX);
  }

  const anchorTop = anchorEl.getBoundingClientRect().top;
  let active = true;
  const releaseAnchorLock = acquireOverflowAnchorLock();

  const sync = () => {
    if (!active || !anchorEl.isConnected) return;
    if (window.scrollY <= minScrollY) {
      stop();
      return;
    }
    const nextY = computeAnchorScrollY(
      window.scrollY,
      anchorEl.getBoundingClientRect().top,
      anchorTop,
      0.25,
      minScrollY
    );
    if (nextY !== null) {
      window.scrollTo(0, nextY);
    }
  };

  const stop = () => {
    if (!active) return;
    active = false;
    window.removeEventListener('wheel', stop);
    window.removeEventListener('touchstart', stop);
    window.removeEventListener('pointerdown', stop);
    window.removeEventListener('keydown', onKeyDown);
    if (cancelActiveCollapseAnchor === stop) {
      cancelActiveCollapseAnchor = null;
    }
    releaseAnchorLock();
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
  window.addEventListener('pointerdown', stop, { passive: true });
  window.addEventListener('keydown', onKeyDown);
  cancelActiveCollapseAnchor = stop;

  return { sync, stop };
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
  const currentHeightRef = React.useRef<number | null>(null);
  const cancelLoopRef = React.useRef<(() => void) | null>(null);
  const keyedMode = transitionKey !== undefined;

  const clearStyles = React.useCallback((outer: HTMLDivElement, inner: HTMLDivElement) => {
    cancelLoopRef.current?.();
    cancelLoopRef.current = null;
    animatingRef.current = false;
    currentHeightRef.current = null;
    outer.style.height = '';
    outer.style.overflow = '';
    outer.style.contain = '';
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
      cancelLoopRef.current?.();
      cancelLoopRef.current = null;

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
        inner.style.opacity = '0.68';
        inner.style.willChange = 'opacity';
        animatingRef.current = true;
        prevHeightRef.current = nextHeight;

        cancelLoopRef.current = runMotionLoop({
          durationMs: 160,
          deferFirstFrame: false,
          onFrame: (eased) => {
            inner.style.opacity = String(lerp(0.68, 1, eased));
          },
          onComplete: () => {
            clearStyles(outer, inner);
          },
        });
        return;
      }

      const dur = computeMotionDuration(delta, 'resize', durationMs);

      outer.style.height = `${fromHeight}px`;
      outer.style.overflow = 'hidden';
      outer.style.contain = 'layout';
      currentHeightRef.current = fromHeight;

      if (crossfadeContent) {
        inner.style.opacity = '0.68';
        inner.style.willChange = 'opacity';
      }

      animatingRef.current = true;
      prevHeightRef.current = nextHeight;

      let targetHeight = nextHeight;
      let targetMeasured = false;

      cancelLoopRef.current = runMotionLoop({
        durationMs: dur,
        deferFirstFrame: crossfadeContent,
        onFrame: (eased, raw) => {
          if (!targetMeasured) {
            targetMeasured = true;
            const liveTarget = inner.getBoundingClientRect().height;
            if (liveTarget > 0) {
              targetHeight = liveTarget;
              prevHeightRef.current = liveTarget;
            }
          }
          const h = lerp(fromHeight, targetHeight, eased);
          currentHeightRef.current = h;
          outer.style.height = `${h}px`;
          if (crossfadeContent) {
            const fadeT = Math.min(1, raw / 0.75);
            inner.style.opacity = String(lerp(0.68, 1, easeOutDecel(fadeT)));
          }
        },
        onComplete: () => {
          clearStyles(outer, inner);
        },
      });
    },
    [durationMs, clearStyles]
  );

  React.useEffect(() => {
    const outer = outerRef.current;
    const inner = innerRef.current;
    if (!outer || !inner || typeof ResizeObserver === 'undefined') return;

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
        ? (currentHeightRef.current ?? outer.getBoundingClientRect().height)
        : prevHeightRef.current;
      prevWidthRef.current = currentWidth;
      animateHeight(outer, inner, fromHeight, nextHeight, false);
    });

    ro.observe(inner);

    return () => {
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
      ? (currentHeightRef.current ?? outer.getBoundingClientRect().height)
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
   * with the collapse animation and whose visible viewport clamps off-screen
   * height so clipped regions never animate invisibly.
   */
  scrollContainerRef?: React.RefObject<HTMLElement | null>;
  /**
   * Optional element below this section (typically the expand/collapse button)
   * to keep pinned under the user's pointer while collapsing.
   */
  anchorRef?: React.RefObject<HTMLElement | null>;
}

interface CollapsibleAnimState {
  active: boolean;
  height: number;
  opacity: number;
  translateY: number;
}

/**
 * True curtain-style expand/collapse container driven on a single rAF timeline:
 * - Instant collapse and mid-flight reversal without double-rAF lag
 * - Lockstep height, opacity, transform, inner scrollTop, and page scroll anchor
 * - Viewport-aware clamping when nested inside a max-height scroll container
 * - Automatic short-circuit when hidden (e.g. inactive responsive breakpoint)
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
  const cancelLoopRef = React.useRef<(() => void) | null>(null);
  const anchorHandleRef = React.useRef<CollapseScrollAnchor | null>(null);
  const releaseOverflowLockRef = React.useRef<(() => void) | null>(null);
  const animStateRef = React.useRef<CollapsibleAnimState>({
    active: false,
    height: 0,
    opacity: open ? 1 : 0,
    translateY: 0,
  });

  const cancelPending = React.useCallback((stopAnchor = true) => {
    cancelLoopRef.current?.();
    cancelLoopRef.current = null;
    animStateRef.current.active = false;
    if (stopAnchor) {
      anchorHandleRef.current?.stop();
      anchorHandleRef.current = null;
      releaseOverflowLockRef.current?.();
      releaseOverflowLockRef.current = null;
    }
  }, []);

  // Final synchronous anchor sync & post-paint overflow-anchor unlock right after collapsed content unmounts.
  React.useLayoutEffect(() => {
    if (rendered || open) return;
    if (anchorHandleRef.current) {
      anchorHandleRef.current.sync();
      anchorHandleRef.current.stop();
      anchorHandleRef.current = null;
    }
    if (releaseOverflowLockRef.current) {
      const release = releaseOverflowLockRef.current;
      releaseOverflowLockRef.current = null;
      if (typeof window !== 'undefined' && typeof window.requestAnimationFrame === 'function') {
        window.requestAnimationFrame(() => release());
      } else {
        release();
      }
    }
  }, [rendered, open]);

  React.useLayoutEffect(() => {
    const wasOpen = prevOpenRef.current;
    const resetChanged = prevResetKeyRef.current !== resetKey;
    prevOpenRef.current = open;
    prevResetKeyRef.current = resetKey;

    if (wasOpen === open) return;

    const wasAnimating = animStateRef.current.active;
    const prevState = { ...animStateRef.current };
    cancelPending(true);

    const outer = outerRef.current;
    const inner = innerRef.current;
    const isHidden = !outer || !inner || outer.getClientRects().length === 0;
    const reduced = prefersReducedMotion();

    if (isHidden || reduced || (!open && resetChanged)) {
      if (outer && inner && open) {
        outer.style.height = '';
        outer.style.overflow = '';
        outer.style.contain = '';
        inner.style.opacity = '';
        inner.style.transform = '';
        inner.style.willChange = '';
      }
      if (!open) {
        if (!isHidden && !resetChanged) {
          releaseOverflowLockRef.current = acquireOverflowAnchorLock();
          if (reduced) {
            anchorHandleRef.current = createCollapseScrollAnchor(
              anchorRef?.current,
              scrollContainerRef?.current ?? outer
            );
          }
        }
        if (scrollContainerRef?.current) {
          scrollContainerRef.current.scrollTop = 0;
        }
        animStateRef.current = { active: false, height: 0, opacity: 0, translateY: 0 };
        setRendered(false);
      } else {
        animStateRef.current = { active: false, height: 0, opacity: 1, translateY: 0 };
      }
      return;
    }

    const scrollContainer = scrollContainerRef?.current ?? null;

    if (open) {
      const fromHeight = wasAnimating ? prevState.height : 0;
      const fromOpacity = wasAnimating ? prevState.opacity : 0;
      const fromTranslateY = wasAnimating ? prevState.translateY : CURTAIN_EXPAND_OFFSET_PX;

      const fullTargetHeight = inner.getBoundingClientRect().height;
      let targetHeight = fullTargetHeight;

      // When expanding inside a bounded scroll container, animate only through the
      // visible slice (then release height to auto on completion) so tall overflow
      // lists don't rush past the fold in 30ms and spin invisibly for 300ms.
      if (scrollContainer && fullTargetHeight > 1) {
        const containerMaxHeight = Number.parseFloat(
          window.getComputedStyle(scrollContainer).maxHeight
        );
        if (Number.isFinite(containerMaxHeight) && containerMaxHeight > 0) {
          const containerRect = scrollContainer.getBoundingClientRect();
          const outerTopInContainer =
            outer.getBoundingClientRect().top - containerRect.top + scrollContainer.scrollTop;
          const remainingVisible = Math.max(0, containerMaxHeight - outerTopInContainer);
          if (remainingVisible > 0) {
            targetHeight = computeClippedCollapsibleHeight(
              fullTargetHeight,
              remainingVisible,
              scrollContainer.scrollTop
            );
          }
        }
      }

      if (Math.abs(targetHeight - fromHeight) <= 1) {
        outer.style.height = '';
        outer.style.overflow = '';
        outer.style.contain = '';
        inner.style.opacity = '';
        inner.style.transform = '';
        inner.style.willChange = '';
        animStateRef.current = { active: false, height: fullTargetHeight, opacity: 1, translateY: 0 };
        return;
      }

      outer.style.height = `${fromHeight}px`;
      outer.style.overflow = 'hidden';
      outer.style.contain = 'layout';

      inner.style.opacity = String(fromOpacity);
      inner.style.transform = `translate3d(0, ${fromTranslateY}px, 0)`;
      inner.style.willChange = 'transform, opacity';

      const dur = computeMotionDuration(Math.abs(targetHeight - fromHeight), 'expand', durationMs);
      animStateRef.current = {
        active: true,
        height: fromHeight,
        opacity: fromOpacity,
        translateY: fromTranslateY,
      };

      const finishOpen = () => {
        cancelPending();
        outer.style.height = '';
        outer.style.overflow = '';
        outer.style.contain = '';
        inner.style.opacity = '';
        inner.style.transform = '';
        inner.style.willChange = '';
        animStateRef.current = { active: false, height: fullTargetHeight, opacity: 1, translateY: 0 };
      };

      cancelLoopRef.current = runMotionLoop({
        durationMs: dur,
        // Defer 1 frame only on fresh mount; mid-flight reversals start immediately.
        deferFirstFrame: !wasAnimating,
        onFrame: (eased, raw) => {
          const curHeight = lerp(fromHeight, targetHeight, eased);
          const fadeEased = easeOutDecel(Math.min(1, raw / 0.85));
          const curOpacity = lerp(fromOpacity, 1, fadeEased);
          const curTranslateY = lerp(fromTranslateY, 0, eased);

          animStateRef.current = {
            active: true,
            height: curHeight,
            opacity: curOpacity,
            translateY: curTranslateY,
          };

          outer.style.height = `${curHeight}px`;
          inner.style.opacity = String(curOpacity);
          inner.style.transform = `translate3d(0, ${curTranslateY}px, 0)`;
        },
        onComplete: finishOpen,
      });
    } else {
      const measuredHeight = wasAnimating ? prevState.height : outer.getBoundingClientRect().height;
      if (measuredHeight <= 1) {
        if (scrollContainer) {
          scrollContainer.scrollTop = 0;
        }
        animStateRef.current = { active: false, height: 0, opacity: 0, translateY: 0 };
        setRendered(false);
        return;
      }

      const startScrollTop = scrollContainer ? scrollContainer.scrollTop : 0;
      let fromHeight = measuredHeight;

      // Clamp off-screen clipped tail before collapsing so the visible bottom
      // edge starts moving immediately instead of stalling behind faded blank space.
      if (scrollContainer) {
        const containerRect = scrollContainer.getBoundingClientRect();
        const outerRect = outer.getBoundingClientRect();
        const visibleSlice = Math.max(0, containerRect.bottom - Math.max(outerRect.top, containerRect.top));
        if (visibleSlice > 0) {
          fromHeight = computeClippedCollapsibleHeight(
            measuredHeight,
            visibleSlice,
            startScrollTop
          );
        }
      }

      const fromOpacity = wasAnimating ? prevState.opacity : 1;
      const fromTranslateY = wasAnimating ? prevState.translateY : 0;

      outer.style.height = `${fromHeight}px`;
      outer.style.overflow = 'hidden';
      outer.style.contain = 'layout';

      inner.style.opacity = String(fromOpacity);
      inner.style.transform = `translate3d(0, ${fromTranslateY}px, 0)`;
      inner.style.willChange = 'transform, opacity';

      const dur = computeMotionDuration(fromHeight, 'collapse', durationMs);
      releaseOverflowLockRef.current = acquireOverflowAnchorLock();
      anchorHandleRef.current = createCollapseScrollAnchor(
        anchorRef?.current,
        scrollContainer ?? outer
      );

      animStateRef.current = {
        active: true,
        height: fromHeight,
        opacity: fromOpacity,
        translateY: fromTranslateY,
      };

      const finishClose = () => {
        cancelPending(false);
        // Keep height: 0px / overflow: hidden / opacity: 0 intact until React
        // unmounts the wrapper so collapsed content never flashes back open.
        outer.style.height = '0px';
        outer.style.overflow = 'hidden';
        outer.style.contain = 'layout';
        inner.style.opacity = '0';
        inner.style.willChange = '';
        if (scrollContainer && scrollContainer.scrollTop > 0) {
          scrollContainer.scrollTop = 0;
        }
        anchorHandleRef.current?.sync();
        animStateRef.current = { active: false, height: 0, opacity: 0, translateY: 0 };
        setRendered(false);
      };

      cancelLoopRef.current = runMotionLoop({
        durationMs: dur,
        deferFirstFrame: false,
        onFrame: (eased, raw) => {
          const curHeight = lerp(fromHeight, 0, eased);
          const fadeEased = easeOutDecel(Math.min(1, raw / 0.65));
          const slideEased = easeOutDecel(Math.min(1, raw / 0.85));
          const curOpacity = lerp(fromOpacity, 0, fadeEased);
          const curTranslateY = lerp(fromTranslateY, CURTAIN_COLLAPSE_OFFSET_PX, slideEased);

          animStateRef.current = {
            active: true,
            height: curHeight,
            opacity: curOpacity,
            translateY: curTranslateY,
          };

          outer.style.height = `${curHeight}px`;
          inner.style.opacity = String(curOpacity);
          inner.style.transform = `translate3d(0, ${curTranslateY}px, 0)`;

          if (scrollContainer && startScrollTop > 1) {
            // Glide scrollTop to 0 slightly ahead of height reaching 0.
            const scrollEased = easeOutDecel(Math.min(1, raw / 0.85));
            scrollContainer.scrollTop = Math.max(0, startScrollTop * (1 - scrollEased));
          }

          // Synchronize scroll anchor in the same frame before paint (0 phase lag).
          anchorHandleRef.current?.sync();
        },
        onComplete: finishClose,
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

export interface SmoothDisclosureProps {
  summary: React.ReactNode;
  children: React.ReactNode;
  defaultOpen?: boolean;
  className?: string;
  summaryClassName?: string;
  contentClassName?: string;
  chevronClassName?: string;
}

/**
 * Accessible smooth replacement for native `<details>` with rotating chevron
 * and single-timeline CollapsibleSection animation.
 */
export function SmoothDisclosure({
  summary,
  children,
  defaultOpen = false,
  className,
  summaryClassName,
  contentClassName,
  chevronClassName,
}: SmoothDisclosureProps) {
  const [open, setOpen] = React.useState(defaultOpen);
  const contentId = React.useId();

  return (
    <div className={cn('min-w-0', className)}>
      <button
        type="button"
        aria-expanded={open}
        aria-controls={contentId}
        onClick={() => setOpen((prev) => !prev)}
        className={cn(
          'inline-flex max-w-full cursor-pointer items-center gap-1.5 text-left transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong rounded-sm',
          summaryClassName
        )}
      >
        <ChevronDown
          aria-hidden="true"
          className={cn(
            'h-3.5 w-3.5 shrink-0 text-muted-foreground transition-transform duration-200 ease-[cubic-bezier(0.22,1,0.36,1)]',
            !open && '-rotate-90',
            chevronClassName
          )}
        />
        <span className="min-w-0">{summary}</span>
      </button>
      <CollapsibleSection open={open} contentClassName={contentClassName}>
        <div id={contentId}>{children}</div>
      </CollapsibleSection>
    </div>
  );
}

interface SmoothTableCollapseOptions {
  durationMs?: number;
  resetKey?: string | number;
  anchorRef?: React.RefObject<HTMLElement | null>;
}

interface TableAnimState {
  active: boolean;
  height: number;
  opacity: number;
  footOffset: number;
}

/**
 * Smooth curtain expand/collapse for HTML <table> wrappers on a single rAF
 * timeline: keeps overflow <tr> rows mounted while animating wrapper height,
 * translates <tfoot> cells individually so sticky left-0 columns stay pinned
 * during horizontal scroll, avoids per-row getComputedStyle layout thrashing,
 * and synchronizes scroll anchoring in the same paint frame.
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
  const prevTotalCountRef = React.useRef(totalCount);
  const pendingStyleClearRef = React.useRef(false);
  const cancelLoopRef = React.useRef<(() => void) | null>(null);
  const anchorHandleRef = React.useRef<CollapseScrollAnchor | null>(null);
  const releaseOverflowLockRef = React.useRef<(() => void) | null>(null);
  const animStateRef = React.useRef<TableAnimState>({
    active: false,
    height: 0,
    opacity: expanded ? 1 : 0,
    footOffset: 0,
  });

  const cancelPending = React.useCallback((stopAnchor = true) => {
    cancelLoopRef.current?.();
    cancelLoopRef.current = null;
    animStateRef.current.active = false;
    if (stopAnchor) {
      anchorHandleRef.current?.stop();
      anchorHandleRef.current = null;
      releaseOverflowLockRef.current?.();
      releaseOverflowLockRef.current = null;
    }
  }, []);

  const clearTableAnimStyles = React.useCallback((el: HTMLDivElement | null) => {
    if (!el) return;
    el.style.height = '';
    el.style.overflow = '';
    el.style.contain = '';

    const tfoot = el.querySelector('tfoot') as HTMLElement | null;
    if (tfoot) {
      tfoot.style.zIndex = '';
      const cells = tfoot.querySelectorAll('tr > td, tr > th');
      cells.forEach((node) => {
        const cell = node as HTMLElement;
        cell.style.transform = '';
        cell.style.willChange = '';
        cell.style.zIndex = '';
      });
    }

    const rows = el.querySelectorAll('tbody > tr');
    rows.forEach((node) => {
      const tr = node as HTMLElement;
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
    if (releaseOverflowLockRef.current) {
      const release = releaseOverflowLockRef.current;
      releaseOverflowLockRef.current = null;
      if (typeof window !== 'undefined' && typeof window.requestAnimationFrame === 'function') {
        window.requestAnimationFrame(() => release());
      } else {
        release();
      }
    }
  }, [keepExpanded, expanded, clearTableAnimStyles]);

  React.useLayoutEffect(() => {
    const wasExpanded = prevExpandedRef.current;
    const resetChanged = prevResetKeyRef.current !== resetKey;
    const totalChanged = prevTotalCountRef.current !== totalCount;
    prevExpandedRef.current = expanded;
    prevResetKeyRef.current = resetKey;
    prevTotalCountRef.current = totalCount;

    if (totalCount <= defaultCount) {
      if (animStateRef.current.active) {
        cancelPending(true);
        clearTableAnimStyles(containerRef.current);
      }
      if (!expanded && keepExpanded) {
        cancelPending(true);
        pendingStyleClearRef.current = true;
        setKeepExpanded(false);
      }
      return;
    }

    // If data refreshed while an animation is in flight, release height locks
    // cleanly so the table settles to its new natural row count without clipping.
    if (wasExpanded === expanded) {
      if (totalChanged && animStateRef.current.active) {
        cancelPending(true);
        if (expanded) {
          clearTableAnimStyles(containerRef.current);
        } else {
          pendingStyleClearRef.current = true;
          setKeepExpanded(false);
        }
      }
      return;
    }

    const wasAnimating = animStateRef.current.active;
    const prevState = { ...animStateRef.current };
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
        if (!isHidden && !resetChanged) {
          releaseOverflowLockRef.current = acquireOverflowAnchorLock();
          if (reduced) {
            anchorHandleRef.current = createCollapseScrollAnchor(anchorRef?.current, el);
          }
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
    // Transform individual tfoot cells instead of <tfoot> itself so a `sticky left-0`
    // first column keeps its sticky containing block during horizontal scroll.
    const tfootCells: HTMLElement[] = tfoot
      ? (Array.from(tfoot.querySelectorAll('tr > td, tr > th')) as HTMLElement[])
      : [];

    const animatedOverflowRows: HTMLElement[] = [];
    const tailOverflowRows: HTMLElement[] = [];
    for (let i = defaultCount; i < bodyRows.length; i++) {
      const tr = bodyRows[i] as HTMLElement;
      if (animatedOverflowRows.length < MAX_ANIMATED_TABLE_ROWS) {
        animatedOverflowRows.push(tr);
      } else {
        tailOverflowRows.push(tr);
      }
    }

    const applyFootOffset = (offsetPx: number) => {
      if (tfootCells.length === 0) return;
      const transform = `translate3d(0, ${offsetPx}px, 0)`;
      for (let i = 0; i < tfootCells.length; i++) {
        tfootCells[i].style.transform = transform;
      }
    };

    const applyRowsOpacity = (op: number) => {
      const val = String(op);
      for (let i = 0; i < animatedOverflowRows.length; i++) {
        animatedOverflowRows[i].style.opacity = val;
      }
    };

    if (expanded) {
      const fromHeight = wasAnimating ? prevState.height : collapsedHeight;
      if (Math.abs(fullHeight - fromHeight) <= 1) {
        clearTableAnimStyles(el);
        return;
      }

      const startFootOffset = wasAnimating ? prevState.footOffset : -overflowHeight;
      const fromOpacity = wasAnimating ? prevState.opacity : 0;

      el.style.height = `${fromHeight}px`;
      el.style.overflow = 'hidden';
      el.style.contain = 'layout';

      if (tfootCells.length > 0) {
        for (let i = 0; i < tfootCells.length; i++) {
          tfootCells[i].style.willChange = 'transform';
          tfootCells[i].style.zIndex = i === 0 ? '20' : '15';
        }
        applyFootOffset(startFootOffset);
      }

      applyRowsOpacity(fromOpacity);
      for (let i = 0; i < tailOverflowRows.length; i++) {
        tailOverflowRows[i].style.opacity = '1';
      }

      const dur = computeMotionDuration(Math.abs(fullHeight - fromHeight), 'expand', durationMs);
      animStateRef.current = {
        active: true,
        height: fromHeight,
        opacity: fromOpacity,
        footOffset: startFootOffset,
      };

      const finish = () => {
        cancelPending();
        clearTableAnimStyles(el);
        animStateRef.current = { active: false, height: fullHeight, opacity: 1, footOffset: 0 };
      };

      cancelLoopRef.current = runMotionLoop({
        durationMs: dur,
        deferFirstFrame: !wasAnimating,
        onFrame: (eased, raw) => {
          const curHeight = lerp(fromHeight, fullHeight, eased);
          const curFootOffset = lerp(startFootOffset, 0, eased);
          const fadeEased = easeOutDecel(Math.min(1, raw / 0.85));
          const curOpacity = lerp(fromOpacity, 1, fadeEased);

          animStateRef.current = {
            active: true,
            height: curHeight,
            opacity: curOpacity,
            footOffset: curFootOffset,
          };

          el.style.height = `${curHeight}px`;
          applyFootOffset(curFootOffset);
          applyRowsOpacity(curOpacity);
        },
        onComplete: finish,
      });
    } else {
      const fromHeight = wasAnimating ? prevState.height : el.getBoundingClientRect().height;
      if (Math.abs(fromHeight - collapsedHeight) <= 1) {
        pendingStyleClearRef.current = true;
        setKeepExpanded(false);
        return;
      }

      const startFootOffset = wasAnimating ? prevState.footOffset : 0;
      const fromOpacity = wasAnimating ? prevState.opacity : 1;

      el.style.height = `${fromHeight}px`;
      el.style.overflow = 'hidden';
      el.style.contain = 'layout';

      if (tfootCells.length > 0) {
        for (let i = 0; i < tfootCells.length; i++) {
          tfootCells[i].style.willChange = 'transform';
          tfootCells[i].style.zIndex = i === 0 ? '20' : '15';
        }
        applyFootOffset(startFootOffset);
      }

      applyRowsOpacity(fromOpacity);
      for (let i = 0; i < tailOverflowRows.length; i++) {
        tailOverflowRows[i].style.opacity = '0';
      }

      const dur = computeMotionDuration(Math.abs(fromHeight - collapsedHeight), 'collapse', durationMs);
      releaseOverflowLockRef.current = acquireOverflowAnchorLock();
      anchorHandleRef.current = createCollapseScrollAnchor(anchorRef?.current, el);

      animStateRef.current = {
        active: true,
        height: fromHeight,
        opacity: fromOpacity,
        footOffset: startFootOffset,
      };

      const finish = () => {
        cancelPending(false);
        // Keep wrapper locked at collapsedHeight and footer cells at -overflowHeight
        // until React commits keepExpanded=false and unmounts overflow <tr> rows.
        el.style.height = `${collapsedHeight}px`;
        el.style.overflow = 'hidden';
        el.style.contain = 'layout';
        if (tfootCells.length > 0) {
          applyFootOffset(-overflowHeight);
          for (let i = 0; i < tfootCells.length; i++) {
            tfootCells[i].style.willChange = '';
          }
        }
        applyRowsOpacity(0);
        anchorHandleRef.current?.sync();
        animStateRef.current = {
          active: false,
          height: collapsedHeight,
          opacity: 0,
          footOffset: -overflowHeight,
        };
        pendingStyleClearRef.current = true;
        setKeepExpanded(false);
      };

      cancelLoopRef.current = runMotionLoop({
        durationMs: dur,
        deferFirstFrame: false,
        onFrame: (eased, raw) => {
          const curHeight = lerp(fromHeight, collapsedHeight, eased);
          const curFootOffset = lerp(startFootOffset, -overflowHeight, eased);
          const fadeEased = easeOutDecel(Math.min(1, raw / 0.65));
          const curOpacity = lerp(fromOpacity, 0, fadeEased);

          animStateRef.current = {
            active: true,
            height: curHeight,
            opacity: curOpacity,
            footOffset: curFootOffset,
          };

          el.style.height = `${curHeight}px`;
          applyFootOffset(curFootOffset);
          applyRowsOpacity(curOpacity);

          // Same-frame scroll anchoring before browser paint (0 phase lag).
          anchorHandleRef.current?.sync();
        },
        onComplete: finish,
      });
    }
  }, [expanded, defaultCount, totalCount, durationMs, resetKey, anchorRef, keepExpanded, cancelPending, clearTableAnimStyles]);

  React.useEffect(() => () => cancelPending(true), [cancelPending]);

  const renderedCount = expanded || keepExpanded ? totalCount : Math.min(defaultCount, totalCount);
  return { containerRef, renderedCount };
}
