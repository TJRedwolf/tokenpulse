import { ChevronDown, ChevronRight, Clock, ExternalLink, ScrollText, Tag } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { useI18n } from '@/contexts/I18nContext';
import { formatVersionLabel } from '@/lib/updateStatus';
import { formatRelativeTime } from '@/lib/utils';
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

  return (
    <section className="rounded-lg border border-border bg-card p-4">
      <div className="flex items-center gap-2">
        <span className="flex h-7 w-7 shrink-0 items-center justify-center rounded-lg bg-violet-500/12 text-violet-600 dark:text-violet-400">
          <ScrollText className="h-4 w-4" aria-hidden="true" />
        </span>
        <h3 className="text-sm font-semibold">{t('updates.changelogSection')}</h3>
      </div>
      {releases.length === 0 ? (
        <p className="mt-2 text-xs text-muted-foreground">{t('updates.noChangelog')}</p>
      ) : (
        <div className="mt-3 space-y-4">
          {(showOlderReleases ? releases : releases.slice(0, 1)).map((rel) => (
            <div
              key={rel.tag_name || rel.version}
              className="border-t border-border pt-3 first:border-t-0 first:pt-0"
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
          ))}
          {releases.length > 1 && (
            <div className="border-t border-border pt-3">
              <Button
                type="button"
                variant="ghost"
                size="sm"
                onClick={onToggleOlderReleases}
                className="h-7 px-2 text-xs text-muted-foreground hover:text-foreground"
              >
                {showOlderReleases ? (
                  <ChevronDown className="h-3.5 w-3.5" />
                ) : (
                  <ChevronRight className="h-3.5 w-3.5" />
                )}
                {showOlderReleases
                  ? t('updates.hideOlderReleases')
                  : t('updates.showOlderReleases', { count: releases.length - 1 })}
              </Button>
            </div>
          )}
        </div>
      )}
    </section>
  );
}
