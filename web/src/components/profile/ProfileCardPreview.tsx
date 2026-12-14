import * as React from 'react';
import { Download, Loader2 } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { DialogFooter } from '@/components/ui/dialog';
import { useI18n, type TranslationKey } from '@/contexts/I18nContext';
import { ApiError, fetchProfileCard } from '@/lib/api';
import { cn, createSvgPreviewUrl } from '@/lib/utils';
import type { ProfileCardQuery } from '@/types/api';

type PreviewProps = ProfileCardQuery & {
  download?: boolean;
  onReadyChange?: (kind: ProfileCardQuery['kind'], ready: boolean) => void;
};

export function ProfileCardPreview(props: PreviewProps) {
  const [revision, setRevision] = React.useState(0);
  const { kind, theme, locale, tz, range, show_cost, hide_border, transparent_bg } = props;
  const cacheKey = `${kind}:${theme}:${locale}:${tz}:${range ?? ''}:${show_cost ? 1 : 0}:${hide_border ? 1 : 0}:${transparent_bg ? 1 : 0}:${revision}`;
  return <CardPreview key={cacheKey} {...props} onRetry={() => setRevision((value) => value + 1)} />;
}

function CardPreview({
  kind,
  theme,
  locale,
  tz,
  range,
  show_cost,
  hide_border,
  transparent_bg,
  download,
  onReadyChange,
  onRetry,
}: PreviewProps & { onRetry: () => void }) {
  const { t: translate } = useI18n();
  const [url, setUrl] = React.useState<string>();
  const [loaded, setLoaded] = React.useState(false);
  const [error, setError] = React.useState<TranslationKey>();

  React.useEffect(() => {
    const controller = new AbortController();
    let objectUrl: string | undefined;
    fetchProfileCard({ kind, theme, locale, tz, range, show_cost, hide_border, transparent_bg }, controller.signal)
      .then((blob) => {
        if (controller.signal.aborted) return;
        objectUrl = createSvgPreviewUrl(blob);
        setUrl(objectUrl);
      })
      .catch((reason) => {
        if (controller.signal.aborted) return;
        setError(reason instanceof ApiError && reason.status === 408 ? 'app.requestTimeout' : 'cards.failed');
      });
    return () => {
      controller.abort();
      if (objectUrl) URL.revokeObjectURL(objectUrl);
    };
  }, [kind, theme, locale, tz, range, show_cost, hide_border, transparent_bg]);

  const ready = loaded && !error;
  React.useLayoutEffect(() => {
    if (!ready || !onReadyChange) return;
    onReadyChange(kind, true);
    return () => onReadyChange(kind, false);
  }, [kind, onReadyChange, ready]);

  return (
    <>
      <div className={cn('relative grid items-center overflow-hidden rounded-xl',
        download ? 'min-h-40 bg-muted/60 sm:min-h-64 sm:p-3' : !ready && 'min-h-24')}>
        {error ? (
          <div className="space-y-2 p-4 text-center text-xs" role="alert">
            <p>{translate(error)}</p>
            <Button size="sm" variant="outline" onClick={onRetry}>{translate('errorBoundary.retry')}</Button>
          </div>
        ) : (
          <>
            {!loaded && (
              <div role="status" className="absolute inset-0 flex items-center justify-center gap-2 text-xs">
                <Loader2 className="size-4 animate-spin" />
                {translate('cards.loading')}
              </div>
            )}
            {url && (
              <div className="min-w-0">
                <img
                  alt={translate(`cards.${kind}`)}
                  src={url}
                  onLoad={() => setLoaded(true)}
                  onError={() => setError('cards.failed')}
                  className={cn('mx-auto block w-full max-w-[760px]', !loaded && 'invisible')}
                />
              </div>
            )}
          </>
        )}
      </div>
      {download && (
        <DialogFooter className="mt-3 flex-wrap items-start justify-between gap-3">
          <details className="min-w-0 flex-1 basis-56 text-xs leading-relaxed text-muted-foreground">
            <summary className="cursor-pointer break-words py-2 hover:text-foreground">{translate('cards.rules', { tz })}</summary>
            <p>{translate('cards.activity')}</p>
            <p className="mt-1.5">{translate('cards.archive')}</p>
          </details>
          <a
            href={ready ? url : undefined}
            download={`tokenpulse-${kind}.svg`}
            aria-disabled={!ready}
            className="inline-flex h-9 w-full items-center justify-center gap-1.5 rounded-md bg-primary px-4 text-sm font-medium text-primary-foreground hover:opacity-90 aria-disabled:pointer-events-none aria-disabled:opacity-50 sm:w-auto"
          >
            <Download className="size-4" />
            {translate('cards.export')}
          </a>
        </DialogFooter>
      )}
    </>
  );
}
