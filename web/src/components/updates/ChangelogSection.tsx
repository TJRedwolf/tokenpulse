import * as React from 'react';
import { ChevronDown, Clock, ExternalLink, ScrollText, Tag } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { CollapsibleSection } from '@/components/ui/smooth-height';
import { useI18n } from '@/contexts/I18nContext';
import { formatVersionLabel } from '@/lib/updateStatus';
import { cn, formatRelativeTime } from '@/lib/utils';
import type { ReleaseNoteDTO } from '@/types/api';
import { isSafeHttpUrl, SafeMarkdown } from './SafeMarkdown';

export interface ChangelogSectionProps {
  releases: ReleaseNoteDTO[];
  showOlderReleases: boolean;
  onToggleOlderReleases: () => void;
}

export function ChangelogSection({
  releases,
  showOlderReleases,
  onToggleOlderReleases,
}: ChangelogSectionProps) {
  const { locale, t } = useI18n();
  const toggleBtnRef = React.useRef<HTMLButtonElement | null>(null);
  const latestRelease = releases[0];
  const olderReleases = React.useMemo(() => releases.slice(1), [releases]);

  const renderRelease = (rel: ReleaseNoteDTO, withTopBorder: boolean) => (
    <div
      key={rel.tag_name || rel.version}
      className={cn(withTopBorder && 'border-t border-border pt-3')}
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <span className="inline-flex items-center gap-1 font-mono text-xs font-semibold text-foreground">
            <Tag className="h-3 w-3 text-muted-foreground" aria-hidden="true" />
            <span>{rel.tag_name || formatVersionLabel(rel.version)}</span>
          </span>
          {rel.name && rel.name !== rel.tag_name && (
            <span className="text-xs text-muted-foreground">{rel.name}</span>
          )}
        </div>
        <div className="flex items-center gap-3 text-[11px] text-muted-foreground">
          {rel.published_at && (
            <span className="inline-flex items-center gap-1">
              <Clock className="h-3 w-3" aria-hidden="true" />
              <span>{formatRelativeTime(rel.published_at, locale)}</span>
            </span>
          )}
          {rel.html_url && isSafeHttpUrl(rel.html_url) && (
            <a
              href={rel.html_url}
              target="_blank"
              rel="noopener noreferrer"
              className="inline-flex items-center gap-1 text-primary hover:underline"
            >
              {t('updates.viewOnGithub')}
              <ExternalLink className="h-3 w-3" />
            </a>
          )}
        </div>
      </div>
      {rel.body && (
        <div className="mt-2">
          <SafeMarkdown content={rel.body} />
        </div>
      )}
    </div>
  );

  return (
    <section className="rounded-lg border border-border bg-card p-4">
      <div className="flex items-center gap-2">
        <span className="flex h-7 w-7 shrink-0 items-center justify-center rounded-lg bg-violet-500/12 text-violet-600 dark:text-violet-400">
          <ScrollText className="h-4 w-4" aria-hidden="true" />
        </span>
        <h3 className="text-sm font-semibold">{t('updates.changelogSection')}</h3>
      </div>
      {!latestRelease ? (
        <p className="mt-2 text-xs text-muted-foreground">{t('updates.noChangelog')}</p>
      ) : (
        <div className="mt-3">
          {renderRelease(latestRelease, false)}
          {olderReleases.length > 0 && (
            <>
              <CollapsibleSection
                open={showOlderReleases}
                anchorRef={toggleBtnRef}
                contentClassName="space-y-4 pt-4"
              >
                {olderReleases.map((rel) => renderRelease(rel, true))}
              </CollapsibleSection>
              <div className="mt-4 border-t border-border pt-3">
                <Button
                  ref={toggleBtnRef}
                  type="button"
                  variant="ghost"
                  size="sm"
                  aria-expanded={showOlderReleases}
                  onClick={onToggleOlderReleases}
                  className="h-7 px-2 text-xs text-muted-foreground hover:text-foreground"
                >
                  <ChevronDown
                    aria-hidden="true"
                    className={cn(
                      'h-3.5 w-3.5 transition-transform duration-200 ease-[cubic-bezier(0.22,1,0.36,1)]',
                      !showOlderReleases && '-rotate-90'
                    )}
                  />
                  {showOlderReleases
                    ? t('updates.hideOlderReleases')
                    : t('updates.showOlderReleases', { count: olderReleases.length })}
                </Button>
              </div>
            </>
          )}
        </div>
      )}
    </section>
  );
}
