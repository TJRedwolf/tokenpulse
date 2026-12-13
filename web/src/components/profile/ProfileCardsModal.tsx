import * as React from 'react';
import { Download, Loader2, Moon, Sun } from 'lucide-react';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { useI18n, type TranslationKey } from '@/contexts/I18nContext';
import { useTheme } from '@/contexts/ThemeContext';
import { ApiError, fetchProfileCard } from '@/lib/api';
import { cn, createSvgPreviewUrl } from '@/lib/utils';
import type { ProfileCardQuery } from '@/types/api';

export function ProfileCardsModal({ onOpenChange }: { onOpenChange: (open: boolean) => void }) {
  const { locale, t: translate } = useI18n();
  const { theme: dashboardTheme } = useTheme();
  const [theme, setTheme] = React.useState(dashboardTheme);
  const [kind, setKind] = React.useState<ProfileCardQuery['kind']>('stats');
  const [revision, setRevision] = React.useState(0);
  const tz = Intl.DateTimeFormat().resolvedOptions().timeZone;

  return (
    <Dialog open onOpenChange={onOpenChange}>
      <DialogContent className="max-w-3xl p-4 sm:p-6" onClose={() => onOpenChange(false)}>
        <DialogHeader>
          <DialogTitle>{translate('cards.title')}</DialogTitle>
          <DialogDescription className="leading-relaxed">{translate('cards.scope')}</DialogDescription>
        </DialogHeader>
        <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
          <div className="flex rounded-lg bg-muted p-1" role="group" aria-label={translate('cards.title')}>
            {(['stats', 'heatmap'] as const).map((option) => (
              <Button
                key={option}
                size="sm"
                variant="ghost"
                aria-pressed={kind === option}
                onClick={() => setKind(option)}
                className="h-7 px-2 aria-pressed:bg-card aria-pressed:text-foreground aria-pressed:shadow-xs sm:px-3"
              >
                {translate(`cards.${option}`)}
              </Button>
            ))}
          </div>
          <Button
            size="sm"
            variant="outline"
            title={translate('common.toggleTheme')}
            aria-label={translate('common.toggleTheme')}
            aria-pressed={theme === 'dark'}
            onClick={() => setTheme(theme === 'dark' ? 'light' : 'dark')}
          >
            {theme === 'dark' ? <Moon className="size-3.5" /> : <Sun className="size-3.5" />}
            <span className="hidden sm:inline">{translate(theme === 'dark' ? 'app.themeDark' : 'app.themeLight')}</span>
          </Button>
        </div>
        <CardPreview
          key={`${kind}:${theme}:${locale}:${tz}:${revision}`}
          kind={kind}
          theme={theme}
          locale={locale}
          tz={tz}
          onRetry={() => setRevision((value) => value + 1)}
        />
      </DialogContent>
    </Dialog>
  );
}

function CardPreview({ kind, theme, locale, tz, onRetry }: ProfileCardQuery & { onRetry: () => void }) {
  const { t: translate } = useI18n();
  const [url, setUrl] = React.useState<string>();
  const [loaded, setLoaded] = React.useState(false);
  const [error, setError] = React.useState<TranslationKey>();

  React.useEffect(() => {
    const controller = new AbortController();
    let objectUrl: string | undefined;
    fetchProfileCard({ kind, theme, locale, tz }, controller.signal)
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
  }, [kind, theme, locale, tz]);

  const ready = loaded && !error;
  return (
    <>
      <div className="relative grid min-h-40 items-center overflow-hidden rounded-xl bg-muted/60 sm:min-h-64 sm:p-3">
        {error ? (
          <div className="space-y-2 p-4 text-center text-xs" role="alert">
            <p>{translate(error)}</p>
            <Button size="sm" variant="outline" onClick={onRetry}>{translate('errorBoundary.retry')}</Button>
          </div>
        ) : (
          <>
            {!loaded && (
              <div role="status" className="absolute inset-0 flex items-center justify-center gap-2 text-xs text-muted-foreground">
                <Loader2 className="size-4 animate-spin" />
                {translate('cards.loading')}
              </div>
            )}
            {url && (
              <div className="min-w-0 overflow-x-auto">
                <img
                  alt={translate(`cards.${kind}`)}
                  src={url}
                  onLoad={() => setLoaded(true)}
                  onError={() => setError('cards.failed')}
                  className={cn('mx-auto w-full', kind === 'stats' ? 'max-w-[560px]' : 'min-w-[560px]', !loaded && 'invisible')}
                />
              </div>
            )}
          </>
        )}
      </div>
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
    </>
  );
}
