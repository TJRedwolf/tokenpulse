import * as React from 'react';

interface UsePollingOptions {
  /** Polling interval in milliseconds; <= 0 disables interval polling. */
  intervalMs: number;
  /** When true, interval and visibility-triggered runs are paused. */
  paused?: boolean;
  /** Whether to invoke callback when the document becomes visible again. */
  runOnVisible?: boolean;
}

export function usePolling(
  callback: () => void,
  { intervalMs, paused = false, runOnVisible = false }: UsePollingOptions
) {
  const callbackRef = React.useRef(callback);
  const pausedRef = React.useRef(paused);

  React.useEffect(() => {
    callbackRef.current = callback;
  }, [callback]);

  React.useEffect(() => {
    pausedRef.current = paused;
  }, [paused]);

  React.useEffect(() => {
    if (intervalMs <= 0) return;
    const timer = window.setInterval(() => {
      if (document.hidden || pausedRef.current) return;
      callbackRef.current();
    }, intervalMs);
    return () => window.clearInterval(timer);
  }, [intervalMs]);

  React.useEffect(() => {
    if (!runOnVisible) return;
    const onVisibilityChange = () => {
      if (!document.hidden && !pausedRef.current) {
        callbackRef.current();
      }
    };
    document.addEventListener('visibilitychange', onVisibilityChange);
    return () => document.removeEventListener('visibilitychange', onVisibilityChange);
  }, [runOnVisible]);
}
