import * as React from 'react';
import { Pencil } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card';
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { useI18n } from '@/contexts/I18nContext';
import { MAX_PROJECTS, withDimension } from '@/lib/analyticsQuery';
import {
  groupProjects, MAX_ALIAS_LENGTH, projectAliasKey, readProjectAliases, updateProjectAliases,
} from '@/lib/projectAliases';
import { formatTokens } from '@/lib/utils';
import type { AnalyticsQuery, AnalyticsResponse } from '@/types/api';

interface UsageDetailsProps {
  data: AnalyticsResponse;
  query: AnalyticsQuery;
  userId: string;
  onChange: (next: AnalyticsQuery) => void;
}

const rowClass = 'flex min-w-0 flex-1 cursor-pointer items-center justify-between gap-3 rounded-md p-2 text-left text-xs hover:bg-muted/60 aria-pressed:bg-emerald-500/10 aria-pressed:ring-1 aria-pressed:ring-inset aria-pressed:ring-emerald-500/40';

function Projects({ data, query, userId, onChange }: UsageDetailsProps) {
  const { t: translate } = useI18n();
  const [aliases, setAliases] = React.useState(() => readProjectAliases(userId));
  const [editingHashes, setEditingHashes] = React.useState<string[] | null>(null);
  const [error, setError] = React.useState<'details.limit' | 'details.storageError'>();
  const userIdRef = React.useRef(userId);
  React.useEffect(() => {
    if (userIdRef.current === userId) return;
    userIdRef.current = userId;
    setAliases(readProjectAliases(userId));
    setEditingHashes(null);
    setError(undefined);
  }, [userId]);
  const rows = groupProjects(data.by_project ?? [], aliases);
  const selected = query.project?.split(',').sort().join(',');
  const listId = React.useId();

  function save(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!editingHashes?.length) return;
    const form = new FormData(event.currentTarget);
    const edits = Object.fromEntries(editingHashes.map((hash) => [hash, form.get(hash)]));
    const next = updateProjectAliases(readProjectAliases(userId), edits);
    if (!next) {
      setError('details.limit');
      return;
    }
    try {
      localStorage.setItem(projectAliasKey(userId), JSON.stringify(next));
      setAliases(next);
      setEditingHashes(null);
    } catch {
      setError('details.storageError');
    }
  }

  return (
    <section className="min-w-0">
      <h4 className="mb-1 text-xs font-medium">{translate('details.projects')}</h4>
      <p className="mb-2 text-[11px] text-muted-foreground">{translate('details.projectHint')}</p>
      <div className="max-h-72 space-y-1 overflow-y-auto">
        {rows.map(({ hashes, alias, tokens }) => {
          const key = hashes.join(',');
          const label = key === 'unknown' ? translate('details.unknown') : alias || key;
          const active = selected === key;
          return (
            <div key={key} className="flex items-center gap-1">
              <button type="button" className={rowClass} aria-pressed={active}
                onClick={() => onChange(withDimension(query, 'project', active ? '' : key))}
              >
                <span className="min-w-0 truncate" title={label}>
                  <bdi>{label}</bdi>
                  {alias && <span className="ml-2 font-mono text-[11px] text-muted-foreground">
                    {hashes.length > 1 ? translate('details.merged', { count: hashes.length }) : key.slice(0, 8)}
                  </span>}
                </span>
                <span className="shrink-0 font-mono tabular-nums" title={tokens.toLocaleString()}>{formatTokens(tokens)}</span>
              </button>
              {key === 'unknown' ? <span className="w-8" /> : (
                <Button variant="ghost" size="icon" aria-haspopup="dialog" title={translate('details.alias')}
                  aria-label={`${translate('details.alias')} · ${label}`}
                  onClick={() => { setError(undefined); setEditingHashes([...hashes]); }}
                >
                  <Pencil className="h-3.5 w-3.5" />
                </Button>
              )}
            </div>
          );
        })}
      </div>
      {data.detail?.projects_truncated && <p className="mt-2 text-[11px] text-muted-foreground">{translate('details.projectLimit')}</p>}
      <Dialog open={Boolean(editingHashes)} onOpenChange={(open) => { if (!open) setEditingHashes(null); }}>
        <DialogContent className="max-w-sm p-5" onClose={() => setEditingHashes(null)}>
          <DialogHeader>
            <DialogTitle>{translate('details.alias')}</DialogTitle>
            <DialogDescription>{translate('details.aliasHint')}</DialogDescription>
          </DialogHeader>
          <form onSubmit={save} autoComplete="off">
            <datalist id={listId}>
              {rows.map(({ alias }) => alias && <option key={alias} value={alias} />)}
            </datalist>
            <div className="space-y-3">
              {editingHashes?.map((hash) => (
                <label key={hash} className="block space-y-1 text-xs">
                  <span className="font-mono">{hash}</span>
                  <Input name={hash} defaultValue={aliases[hash]} list={listId} maxLength={MAX_ALIAS_LENGTH} spellCheck={false} />
                </label>
              ))}
            </div>
            {error && <p role="alert" className="mt-2 text-xs text-destructive">{translate(error, { count: MAX_PROJECTS })}</p>}
            <DialogFooter>
              <Button variant="outline" size="sm" onClick={() => setEditingHashes(null)}>{translate('common.cancel')}</Button>
              <Button type="submit" size="sm">{translate('common.save')}</Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
    </section>
  );
}

export function UsageDetails(props: UsageDetailsProps) {
  const { data, query, userId, onChange } = props;
  const { t: translate, locale } = useI18n();
  const { detail, by_session: sessions = [] } = data;
  if (!userId || !detail) return null;
  const devices = new Map(data.by_device.map((device) => [device.device_id, device.device_name]));
  const time = new Intl.DateTimeFormat(locale, {
    timeZone: query.tz, year: 'numeric', month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit', hourCycle: 'h23',
  });
  function interval(first: string, last: string) {
    const start = time.format(Date.parse(first));
    const end = time.format(Date.parse(last));
    return start === end ? start : `${start} – ${end}`;
  }

  return (
    <Card>
      <CardHeader className="gap-1">
        <CardTitle>{translate('details.title')}</CardTitle>
        {detail.first_at && detail.last_at && (
          <p className="text-xs text-muted-foreground">
            {translate('details.period', { range: interval(detail.first_at, detail.last_at) })} · {query.tz}
          </p>
        )}
        {detail.archived && <p className="text-xs text-amber-700 dark:text-amber-400">{translate('details.archived')}</p>}
      </CardHeader>
      <CardContent>
        {!detail.first_at ? (
          <p className="text-xs text-muted-foreground">{translate('details.empty')}</p>
        ) : (
          <div className="grid grid-cols-1 gap-5 lg:grid-cols-2">
            <Projects key={userId} {...props} />
            <section className="min-w-0">
              <h4 className="mb-1 text-xs font-medium">{translate('details.sessions')}</h4>
              <p className="mb-2 text-[11px] text-muted-foreground">{translate('details.sessionHint')}</p>
              <div className="max-h-72 space-y-1 overflow-y-auto">
                {sessions.map((item) => {
                  const active = query.session === item.key && query.device === item.device_id && query.tool === item.tool;
                  return (
                    <button type="button" key={`${item.device_id}:${item.tool}:${item.key}`} aria-pressed={active}
                      className={`${rowClass} w-full`}
                      onClick={() => {
                        onChange(active ? withDimension(query, 'session', '')
                          : { ...query, session: item.key, device: item.device_id, tool: item.tool });
                        if (!active) document.getElementById('usage-trend')?.scrollIntoView({ block: 'start' });
                      }}
                    >
                      <span className="min-w-0">
                        <span className="block truncate">
                          <span className="font-mono" title={item.key}>{item.key.slice(0, 8)}</span>
                          {' · '}{item.tool} · {devices.get(item.device_id) || translate('common.unknown')}
                        </span>
                        <span className="mt-0.5 block text-[11px] text-muted-foreground">{interval(item.first_at, item.last_at)}</span>
                      </span>
                      <span className="shrink-0 font-mono tabular-nums" title={item.total_tokens.toLocaleString()}>{formatTokens(item.total_tokens)}</span>
                    </button>
                  );
                })}
              </div>
              {!sessions.length && <p className="text-xs text-muted-foreground">{translate('details.noSessions')}</p>}
              {detail.sessions_truncated && <p className="mt-2 text-[11px] text-muted-foreground">{translate('details.sessionLimit')}</p>}
              {detail.unidentified_session_tokens > 0 && (
                <p className="mt-2 text-[11px] text-muted-foreground">
                  {translate('details.noSessionId', { tokens: formatTokens(detail.unidentified_session_tokens) })}
                </p>
              )}
            </section>
          </div>
        )}
      </CardContent>
    </Card>
  );
}
