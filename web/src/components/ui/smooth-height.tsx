import * as React from 'react';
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

const DEFAULT_DURATION_MS = 240;
const EASING = 'cubic-bezier(0.22, 1, 0.36, 1)';
const STICKY_HEADER_CLEARANCE_PX = 88;

function prefersReducedMotion(): boolean {
  if (typeof window === 'undefined' || !window.matchMedia) return false;
  return window.matchMedia('(prefers-reduced-motion: reduce)').matches;
}

/**
 * When collapsing an expanded card whose header has been scrolled above the
 * viewport, smoothly brings the card header back into comfortable view below
 * the sticky top bar. Leaves scroll untouched if the header is already visible.
 */
export function scrollCardIntoViewOnCollapse(cardEl: HTMLElement | null): void {
  if (!cardEl || typeof window === 'undefined') return;
  const rect = cardEl.getBoundingClientRect();
  if (rect.top < STICKY_HEADER_CLEARANCE_PX - 8) {
    window.scrollTo({
      top: Math.max(0, window.scrollY + rect.top - STICKY_HEADER_CLEARANCE_PX),
      behavior: prefersReducedMotion() ? 'auto' : 'smooth',
    });
  }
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
  durationMs = DEFAULT_DURATION_MS,
  transitionKey,
}: SmoothHeightProps) {
  const outerRef = React.useRef<HTMLDivElement | null>(null);
  const innerRef = React.useRef<HTMLDivElement | null>(null);
  const prevHeightRef = React.useRef<number | null>(null);
  const prevWidthRef = React.useRef<number | null>(null);
  const prevKeyRef = React.useRef<string | number | undefined>(transitionKey);
  const animatingRef = React.useRef(false);
  const timerRef = React.useRef<number | null>(null);
  const keyedMode = transitionKey !== undefined;

  const animateHeight = React.useCallback(
    (outer: HTMLDivElement, inner: HTMLDivElement, fromHeight: number, nextHeight: number) => {
      if (timerRef.current !== null) {
        window.clearTimeout(timerRef.current);
        timerRef.current = null;
      }
      if (Math.abs(nextHeight - fromHeight) <= 1 || prefersReducedMotion()) {
        animatingRef.current = false;
        outer.style.transition = '';
        outer.style.height = '';
        outer.style.overflow = '';
        prevHeightRef.current = nextHeight;
        return;
      }

      outer.style.transition = 'none';
      outer.style.height = `${fromHeight}px`;
      outer.style.overflow = 'hidden';
      outer.style.willChange = 'height';
      void outer.offsetHeight;
      outer.style.transition = `height ${durationMs}ms ${EASING}`;
      outer.style.height = `${nextHeight}px`;
      animatingRef.current = true;
      prevHeightRef.current = nextHeight;

      timerRef.current = window.setTimeout(() => {
        timerRef.current = null;
        animatingRef.current = false;
        outer.style.transition = '';
        outer.style.height = '';
        outer.style.overflow = '';
        outer.style.willChange = '';
        prevHeightRef.current = inner.getBoundingClientRect().height;
        prevWidthRef.current = outer.getBoundingClientRect().width;
      }, durationMs + 80);
    },
    [durationMs]
  );

  React.useEffect(() => {
    const outer = outerRef.current;
    const inner = innerRef.current;
    if (!outer || !inner || typeof ResizeObserver === 'undefined') return;

    const resetStyles = () => {
      if (timerRef.current !== null) {
        window.clearTimeout(timerRef.current);
        timerRef.current = null;
      }
      animatingRef.current = false;
      outer.style.transition = '';
      outer.style.height = '';
      outer.style.overflow = '';
      outer.style.willChange = '';
      prevHeightRef.current = inner.getBoundingClientRect().height;
      prevWidthRef.current = outer.getBoundingClientRect().width;
    };

    const handleTransitionEnd = (e: TransitionEvent) => {
      if (e.target !== outer || e.propertyName !== 'height') return;
      resetStyles();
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
        resetStyles();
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
      animateHeight(outer, inner, fromHeight, nextHeight);
    });

    ro.observe(inner);

    return () => {
      if (timerRef.current !== null) {
        window.clearTimeout(timerRef.current);
        timerRef.current = null;
      }
      outer.removeEventListener('transitionend', handleTransitionEnd);
      ro.disconnect();
      outer.style.transition = '';
      outer.style.height = '';
      outer.style.overflow = '';
      animatingRef.current = false;
    };
  }, [animateHeight, keyedMode]);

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
    animateHeight(outer, inner, fromHeight, nextHeight);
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
}

/**
 * True curtain-style expand/collapse container: keeps children mounted and
 * visible while folding shut, and keeps the wrapper locked at height 0 /
 * opacity 0 until React unmounts it so collapsing never flashes back open.
 */
export function CollapsibleSection({
  open,
  children,
  className,
  contentClassName,
  durationMs = DEFAULT_DURATION_MS,
}: CollapsibleSectionProps) {
  const [rendered, setRendered] = React.useState(open);
  if (open && !rendered) {
    setRendered(true);
  }

  const outerRef = React.useRef<HTMLDivElement | null>(null);
  const innerRef = React.useRef<HTMLDivElement | null>(null);
  const prevOpenRef = React.useRef(open);
  const timerRef = React.useRef<number | null>(null);
  const cleanupListenerRef = React.useRef<(() => void) | null>(null);

  React.useLayoutEffect(() => {
    const wasOpen = prevOpenRef.current;
    prevOpenRef.current = open;
    if (wasOpen === open) return;

    if (timerRef.current !== null) {
      window.clearTimeout(timerRef.current);
      timerRef.current = null;
    }
    cleanupListenerRef.current?.();
    cleanupListenerRef.current = null;

    const outer = outerRef.current;
    const inner = innerRef.current;

    if (!outer || !inner || prefersReducedMotion()) {
      if (outer && open) {
        outer.style.transition = '';
        outer.style.height = '';
        outer.style.opacity = '';
        outer.style.overflow = '';
      }
      if (!open) setRendered(false);
      return;
    }

    if (open) {
      const fromHeight = outer.style.height ? outer.getBoundingClientRect().height : 0;
      const targetHeight = inner.getBoundingClientRect().height;
      outer.style.transition = 'none';
      outer.style.height = `${fromHeight}px`;
      outer.style.opacity = fromHeight > 0 ? outer.style.opacity || '1' : '0';
      outer.style.overflow = 'hidden';
      outer.style.willChange = 'height, opacity';
      void outer.offsetHeight;
      outer.style.transition = `height ${durationMs}ms ${EASING}, opacity ${Math.round(durationMs * 0.85)}ms ease-out`;
      outer.style.height = `${targetHeight}px`;
      outer.style.opacity = '1';

      const finishOpen = () => {
        if (timerRef.current !== null) {
          window.clearTimeout(timerRef.current);
          timerRef.current = null;
        }
        cleanupListenerRef.current?.();
        cleanupListenerRef.current = null;
        outer.style.transition = '';
        outer.style.height = '';
        outer.style.opacity = '';
        outer.style.overflow = '';
        outer.style.willChange = '';
      };
      const onEnd = (e: TransitionEvent) => {
        if (e.target !== outer || e.propertyName !== 'height') return;
        finishOpen();
      };
      outer.addEventListener('transitionend', onEnd);
      cleanupListenerRef.current = () => outer.removeEventListener('transitionend', onEnd);
      timerRef.current = window.setTimeout(finishOpen, durationMs + 80);
    } else {
      const fromHeight = outer.getBoundingClientRect().height;
      if (fromHeight <= 1) {
        setRendered(false);
        return;
      }
      outer.style.transition = 'none';
      outer.style.height = `${fromHeight}px`;
      outer.style.opacity = '1';
      outer.style.overflow = 'hidden';
      outer.style.willChange = 'height, opacity';
      void outer.offsetHeight;
      outer.style.transition = `height ${durationMs}ms ${EASING}, opacity ${Math.round(durationMs * 0.75)}ms ease-out`;
      outer.style.height = '0px';
      outer.style.opacity = '0';

      const finishClose = () => {
        if (timerRef.current !== null) {
          window.clearTimeout(timerRef.current);
          timerRef.current = null;
        }
        cleanupListenerRef.current?.();
        cleanupListenerRef.current = null;
        // Keep height: 0px / opacity: 0 / overflow: hidden intact until React unmounts
        // the wrapper so the collapsed content can never flash back open for a frame.
        outer.style.transition = 'none';
        outer.style.height = '0px';
        outer.style.opacity = '0';
        outer.style.overflow = 'hidden';
        outer.style.willChange = '';
        setRendered(false);
      };
      const onEnd = (e: TransitionEvent) => {
        if (e.target !== outer || e.propertyName !== 'height') return;
        finishClose();
      };
      outer.addEventListener('transitionend', onEnd);
      cleanupListenerRef.current = () => outer.removeEventListener('transitionend', onEnd);
      timerRef.current = window.setTimeout(finishClose, durationMs + 80);
    }
  }, [open, durationMs]);

  React.useEffect(() => {
    return () => {
      if (timerRef.current !== null) {
        window.clearTimeout(timerRef.current);
      }
      cleanupListenerRef.current?.();
    };
  }, []);

  if (!rendered) return null;

  return (
    <div ref={outerRef} className={cn('min-w-0', className)} aria-hidden={!open || undefined}>
      <div ref={innerRef} className={cn('flow-root min-w-0', contentClassName)}>
        {children}
      </div>
    </div>
  );
}

/**
 * Smooth curtain expand/collapse for HTML <table> wrappers: keeps overflow <tr>
 * rows mounted while animating the table wrapper down to the exact bottom edge
 * of row `defaultCount`, and only releases the locked height AFTER React has
 * committed the sliced rows so collapsing never flashes full height for a frame.
 */
export function useSmoothTableCollapse(
  expanded: boolean,
  defaultCount: number,
  totalCount: number,
  durationMs = DEFAULT_DURATION_MS
) {
  const containerRef = React.useRef<HTMLDivElement | null>(null);
  const [keepExpanded, setKeepExpanded] = React.useState(expanded);
  if (expanded && !keepExpanded) {
    setKeepExpanded(true);
  }
  const prevExpandedRef = React.useRef(expanded);
  const pendingStyleClearRef = React.useRef(false);
  const timerRef = React.useRef<number | null>(null);
  const cleanupListenerRef = React.useRef<(() => void) | null>(null);

  // Release locked collapse styles synchronously AFTER React has unmounted overflow rows.
  React.useLayoutEffect(() => {
    if (!pendingStyleClearRef.current || keepExpanded || expanded) return;
    pendingStyleClearRef.current = false;
    const el = containerRef.current;
    if (el) {
      el.style.transition = '';
      el.style.height = '';
      el.style.overflowY = '';
      el.style.willChange = '';
    }
  }, [keepExpanded, expanded]);

  React.useLayoutEffect(() => {
    const wasExpanded = prevExpandedRef.current;
    prevExpandedRef.current = expanded;

    if (totalCount <= defaultCount) {
      if (!expanded && keepExpanded) {
        pendingStyleClearRef.current = true;
        setKeepExpanded(false);
      }
      return;
    }
    if (wasExpanded === expanded) return;

    if (timerRef.current !== null) {
      window.clearTimeout(timerRef.current);
      timerRef.current = null;
    }
    cleanupListenerRef.current?.();
    cleanupListenerRef.current = null;
    pendingStyleClearRef.current = false;

    const el = containerRef.current;
    if (!el || prefersReducedMotion()) {
      if (el && expanded) {
        el.style.transition = '';
        el.style.height = '';
        el.style.overflowY = '';
      }
      if (!expanded) {
        pendingStyleClearRef.current = true;
        setKeepExpanded(false);
      }
      return;
    }

    const bodyRows = el.querySelectorAll('tbody > tr');
    const cutoffRow = bodyRows[defaultCount - 1] as HTMLElement | undefined;
    if (!cutoffRow) {
      if (!expanded) {
        pendingStyleClearRef.current = true;
        setKeepExpanded(false);
      }
      return;
    }

    const containerTop = el.getBoundingClientRect().top;
    const tfoot = el.querySelector('tfoot') as HTMLElement | null;
    const tfootHeight = tfoot ? tfoot.getBoundingClientRect().height : 0;
    const collapsedHeight = Math.max(
      0,
      cutoffRow.getBoundingClientRect().bottom - containerTop + tfootHeight
    );
    const fullHeight = el.scrollHeight;

    if (expanded) {
      const fromHeight = el.style.height ? el.getBoundingClientRect().height : collapsedHeight;
      if (Math.abs(fullHeight - fromHeight) <= 1) {
        el.style.transition = '';
        el.style.height = '';
        el.style.overflowY = '';
        return;
      }
      el.style.transition = 'none';
      el.style.height = `${fromHeight}px`;
      el.style.overflowY = 'hidden';
      el.style.willChange = 'height';
      void el.offsetHeight;
      el.style.transition = `height ${durationMs}ms ${EASING}`;
      el.style.height = `${fullHeight}px`;

      const finish = () => {
        if (timerRef.current !== null) {
          window.clearTimeout(timerRef.current);
          timerRef.current = null;
        }
        cleanupListenerRef.current?.();
        cleanupListenerRef.current = null;
        el.style.transition = '';
        el.style.height = '';
        el.style.overflowY = '';
        el.style.willChange = '';
      };
      const onEnd = (e: TransitionEvent) => {
        if (e.target !== el || e.propertyName !== 'height') return;
        finish();
      };
      el.addEventListener('transitionend', onEnd);
      cleanupListenerRef.current = () => el.removeEventListener('transitionend', onEnd);
      timerRef.current = window.setTimeout(finish, durationMs + 80);
    } else {
      const fromHeight = el.getBoundingClientRect().height;
      if (Math.abs(fromHeight - collapsedHeight) <= 1) {
        pendingStyleClearRef.current = true;
        setKeepExpanded(false);
        return;
      }
      el.style.transition = 'none';
      el.style.height = `${fromHeight}px`;
      el.style.overflowY = 'hidden';
      el.style.willChange = 'height';
      void el.offsetHeight;
      el.style.transition = `height ${durationMs}ms ${EASING}`;
      el.style.height = `${collapsedHeight}px`;

      const finish = () => {
        if (timerRef.current !== null) {
          window.clearTimeout(timerRef.current);
          timerRef.current = null;
        }
        cleanupListenerRef.current?.();
        cleanupListenerRef.current = null;
        // Keep height locked at collapsedHeight + overflowY hidden until React
        // commits keepExpanded=false and removes the overflow <tr> rows.
        el.style.transition = 'none';
        el.style.height = `${collapsedHeight}px`;
        el.style.overflowY = 'hidden';
        el.style.willChange = '';
        pendingStyleClearRef.current = true;
        setKeepExpanded(false);
      };
      const onEnd = (e: TransitionEvent) => {
        if (e.target !== el || e.propertyName !== 'height') return;
        finish();
      };
      el.addEventListener('transitionend', onEnd);
      cleanupListenerRef.current = () => el.removeEventListener('transitionend', onEnd);
      timerRef.current = window.setTimeout(finish, durationMs + 80);
    }
  }, [expanded, defaultCount, totalCount, durationMs, keepExpanded]);

  React.useEffect(() => {
    return () => {
      if (timerRef.current !== null) {
        window.clearTimeout(timerRef.current);
      }
      cleanupListenerRef.current?.();
    };
  }, []);

  const renderedCount = expanded || keepExpanded ? totalCount : Math.min(defaultCount, totalCount);
  return { containerRef, renderedCount };
}
