import * as React from 'react';
import { Check, Code2, Download, ImageDown, Loader2 } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { DialogFooter } from '@/components/ui/dialog';
import { SmoothDisclosure } from '@/components/ui/smooth-height';
import { useI18n, type TranslationKey } from '@/contexts/I18nContext';
import { ApiError, fetchProfileCard } from '@/lib/api';
import { copyTextToClipboard } from '@/lib/clipboard';
import { cn, createSvgPreviewUrl, renderSvgBlobToPngBlob } from '@/lib/utils';
import type { ProfileCardQuery } from '@/types/api';

type PreviewProps = ProfileCardQuery & {
  download?: boolean;
  previewKey?: string;
  onReadyChange?: (key: string, ready: boolean) => void;
};

const checkerboardStyle: React.CSSProperties = {
  backgroundImage: 'repeating-conic-gradient(rgba(128, 128, 128, 0.16) 0% 25%, transparent 0% 50%)',
  backgroundSize: '16px 16px',
};

const rateLimitBackoffsMs = [350, 750, 1300];

function waitAbortable(ms: number, signal: AbortSignal): Promise<void> {
  return new Promise((resolve, reject) => {
    if (signal.aborted) {
      reject(new DOMException('Aborted', 'AbortError'));
      return;
    }
    const timer = window.setTimeout(() => {
      signal.removeEventListener('abort', onAbort);
      resolve();
    }, ms);
    const onAbort = () => {
      window.clearTimeout(timer);
      reject(new DOMException('Aborted', 'AbortError'));
    };
    signal.addEventListener('abort', onAbort, { once: true });
  });
}

async function fetchProfileCardWithRetry(query: ProfileCardQuery, signal: AbortSignal): Promise<Blob> {
  let attempt = 0;
  for (;;) {
    try {
      return await fetchProfileCard(query, signal);
    } catch (reason) {
      if (signal.aborted) throw reason;
      const isRateLimited = reason instanceof ApiError && reason.status === 429;
      if (!isRateLimited || attempt >= rateLimitBackoffsMs.length) {
        throw reason;
      }
      await waitAbortable(rateLimitBackoffsMs[attempt], signal);
      attempt++;
    }
  }
}

export function ProfileCardPreview(props: PreviewProps) {
  const {
    kind,
    theme,
    locale,
    tz,
    skin,
    accent,
    compact,
    metric,
    range,
    show_cost,
    hide_border,
    transparent_bg,
    download,
    previewKey,
    onReadyChange,
  } = props;
  const { t: translate } = useI18n();
  const [revision, setRevision] = React.useState(0);
  const [url, setUrl] = React.useState<string>();
  const [svgBlob, setSvgBlob] = React.useState<Blob>();
  const [loading, setLoading] = React.useState(true);
  const [imgLoaded, setImgLoaded] = React.useState(false);
  const [error, setError] = React.useState<TranslationKey>();
  const [copyState, setCopyState] = React.useState(false);
  const [exportingPng, setExportingPng] = React.useState(false);
  const [pngError, setPngError] = React.useState(false);
  const activeUrlRef = React.useRef<string | undefined>(undefined);
  const hasLoadedOnceRef = React.useRef(false);

  const readyKey = previewKey ?? (kind === 'badge' && metric ? `badge:${metric}` : kind);

  React.useEffect(() => {
    const controller = new AbortController();
    setLoading(true);
    setError(undefined);
    const delayMs = hasLoadedOnceRef.current ? 100 : 0;

    (async () => {
      try {
        if (delayMs > 0) {
          await waitAbortable(delayMs, controller.signal);
        }
        const blob = await fetchProfileCardWithRetry(
          { kind, theme, locale, tz, skin, accent, compact, metric, range, show_cost, hide_border, transparent_bg },
          controller.signal
        );
        if (controller.signal.aborted) return;
        const nextUrl = createSvgPreviewUrl(blob);
        const prevUrl = activeUrlRef.current;
        activeUrlRef.current = nextUrl;
        hasLoadedOnceRef.current = true;
        setImgLoaded(false);
        setSvgBlob(blob);
        setUrl(nextUrl);
        setLoading(false);
        if (prevUrl) {
          window.setTimeout(() => URL.revokeObjectURL(prevUrl), 500);
        }
      } catch (reason) {
        if (controller.signal.aborted) return;
        setLoading(false);
        setError(reason instanceof ApiError && reason.status === 408 ? 'app.requestTimeout' : 'cards.failed');
      }
    })();

    return () => {
      controller.abort();
    };
  }, [kind, theme, locale, tz, skin, accent, compact, metric, range, show_cost, hide_border, transparent_bg, revision]);

  React.useEffect(() => {
    return () => {
      if (activeUrlRef.current) {
        URL.revokeObjectURL(activeUrlRef.current);
        activeUrlRef.current = undefined;
      }
    };
  }, []);

  React.useEffect(() => {
    if (!copyState) return;
    const timer = window.setTimeout(() => setCopyState(false), 1800);
    return () => window.clearTimeout(timer);
  }, [copyState]);

  const ready = !loading && imgLoaded && !error && Boolean(url);
  React.useLayoutEffect(() => {
    if (!onReadyChange) return;
    onReadyChange(readyKey, ready);
    return () => onReadyChange(readyKey, false);
  }, [readyKey, onReadyChange, ready]);

  const fileStem = kind === 'badge' && metric ? `tokenpulse-badge-${metric}` : `tokenpulse-${kind}`;

  async function handleCopySvg() {
    if (!svgBlob || !ready) return;
    try {
      const source = await svgBlob.text();
      const ok = await copyTextToClipboard(source);
      if (ok) setCopyState(true);
    } catch {
      // ignore clipboard errors
    }
  }

  async function handleExportPng() {
    if (!svgBlob || !ready || exportingPng) return;
    setPngError(false);
    setExportingPng(true);
    try {
      const pngBlob = await renderSvgBlobToPngBlob(svgBlob, 2);
      const pngUrl = URL.createObjectURL(pngBlob);
      const anchor = document.createElement('a');
      anchor.href = pngUrl;
      anchor.download = `${fileStem}.png`;
      document.body.appendChild(anchor);
      anchor.click();
      anchor.remove();
      window.setTimeout(() => URL.revokeObjectURL(pngUrl), 1000);
    } catch {
      setPngError(true);
    } finally {
      setExportingPng(false);
    }
  }

  const isBadge = kind === 'badge';

  return (
    <>
      <div
        style={transparent_bg ? checkerboardStyle : undefined}
        className={cn(
          'relative grid items-center overflow-hidden rounded-xl',
          download
            ? cn(
                isBadge ? 'min-h-24 p-4' : 'min-h-36 sm:min-h-52 sm:p-2.5',
                !transparent_bg && 'bg-muted/60',
                transparent_bg && 'border border-dashed border-border'
              )
            : !url && (isBadge ? 'min-h-7 min-w-24' : 'min-h-24')
        )}
      >
        {error ? (
          <div className="space-y-2 p-4 text-center text-xs" role="alert">
            <p>{translate(error)}</p>
            <Button size="sm" variant="outline" onClick={() => setRevision((value) => value + 1)}>
              {translate('errorBoundary.retry')}
            </Button>
          </div>
        ) : (
          <>
            {(loading || !imgLoaded) && (
              <div
                role="status"
                className={cn(
                  'pointer-events-none absolute inset-0 z-10 flex items-center justify-center gap-2 text-xs',
                  url && 'bg-background/25 backdrop-blur-[1px]'
                )}
              >
                <Loader2 className="size-4 animate-spin" />
                {!isBadge && translate('cards.loading')}
              </div>
            )}
            {url && (
              <div className={cn('min-w-0', isBadge && 'flex justify-center')}>
                <img
                  alt={translate(`cards.${kind}`)}
                  src={url}
                  onLoad={() => setImgLoaded(true)}
                  onError={() => setError('cards.failed')}
                  className={cn(
                    'block transition-opacity duration-150',
                    isBadge
                      ? 'h-auto w-auto max-w-full'
                      : download
                        ? 'mx-auto h-auto max-h-[46vh] w-auto max-w-full object-contain'
                        : 'mx-auto w-full max-w-[760px]',
                    loading && 'opacity-65'
                  )}
                />
              </div>
            )}
          </>
        )}
      </div>
      {download && (
        <DialogFooter className="sticky bottom-0 z-10 -mx-4 mt-3 flex-wrap items-start justify-between gap-2.5 border-t border-border/80 bg-card/95 px-4 pt-2.5 pb-1 backdrop-blur-xs sm:-mx-6 sm:px-6">
          <SmoothDisclosure
            summary={translate('cards.rules', { tz })}
            className="min-w-0 flex-1 basis-48 text-xs leading-relaxed text-muted-foreground"
            summaryClassName="break-words py-1.5 hover:text-foreground"
            contentClassName="space-y-1.5 pt-0.5 pb-1"
          >
            <p>{translate('cards.activity')}</p>
            <p>{translate('cards.archive')}</p>
          </SmoothDisclosure>
          <div className="flex w-full flex-wrap items-center justify-end gap-2 sm:w-auto">
            {pngError && <span role="alert" className="w-full text-right text-xs text-destructive">{translate('cards.pngFailed')}</span>}
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={!ready}
              onClick={handleCopySvg}
              className="h-9 flex-1 gap-1.5 whitespace-nowrap px-2.5 text-xs sm:flex-none sm:px-3"
            >
              {copyState ? <Check className="size-3.5 shrink-0" /> : <Code2 className="size-3.5 shrink-0" />}
              {copyState ? translate('common.copied') : translate('cards.copySvg')}
            </Button>
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={!ready || exportingPng}
              onClick={handleExportPng}
              className="h-9 flex-1 gap-1.5 whitespace-nowrap px-2.5 text-xs sm:flex-none sm:px-3"
            >
              {exportingPng ? <Loader2 className="size-3.5 shrink-0 animate-spin" /> : <ImageDown className="size-3.5 shrink-0" />}
              {exportingPng ? translate('cards.exportingPng') : translate('cards.exportPng')}
            </Button>
            <a
              href={ready ? url : undefined}
              download={`${fileStem}.svg`}
              aria-disabled={!ready}
              className="inline-flex h-9 flex-1 items-center justify-center gap-1.5 whitespace-nowrap rounded-md bg-primary px-3 text-xs font-medium text-primary-foreground hover:opacity-90 aria-disabled:pointer-events-none aria-disabled:opacity-50 sm:flex-none sm:px-4 sm:text-sm"
            >
              <Download className="size-3.5 shrink-0" />
              {translate('cards.export')}
            </a>
          </div>
        </DialogFooter>
      )}
    </>
  );
}
