import * as React from 'react';
import { CalendarDays, ChevronDown, Download, Filter, RotateCcw, X } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { Select } from '@/components/ui/select';
import { useI18n } from '@/contexts/I18nContext';
import {
  CALENDAR_RANGES, FIRST_DATE, ROLLING_RANGES, browserTimeZone, clearDimensions, formatPeriod, queryInZone,
  validDateRange, withDimension, withPreset, zonedDate,
} from '@/lib/analyticsQuery';
import type { AnalyticsPeriod, AnalyticsPrevious, AnalyticsQuery, FilterOptions } from '@/types/api';

interface FilterBarProps {
  selection: AnalyticsQuery;
  query: AnalyticsQuery;
  filters?: FilterOptions;
  allowCalendar: boolean;
  period?: AnalyticsPeriod;
  previous?: AnalyticsPrevious;
  onChange: (next: AnalyticsQuery) => void;
  onExport?: (format: 'csv' | 'json') => void;
  exporting?: boolean;
}

function DatePicker({ query, onChange }: Pick<FilterBarProps, 'query' | 'onChange'>) {
  const { t } = useI18n();
  const [open, setOpen] = React.useState(false);
  const [from, setFrom] = React.useState('');
  const [to, setTo] = React.useState('');
  const today = zonedDate(Date.now(), query.tz);
  const valid = validDateRange(from, to, today);
  const active = !ROLLING_RANGES.some((range) => range === query.range);
  return (
    <>
      <Button
        size="sm"
        variant={active ? 'default' : 'outline'}
        aria-haspopup="dialog"
        aria-expanded={open}
        onClick={() => {
          setFrom(query.from ?? today);
          setTo(query.to ?? today);
          setOpen(true);
        }}
      >
        <CalendarDays className="h-3.5 w-3.5" />
        {active ? t(`filter.range.${query.range}`) : t('filter.range.custom')}
        <ChevronDown className="h-3.5 w-3.5" />
      </Button>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent
          className="max-w-sm p-5 max-sm:fixed max-sm:inset-x-0 max-sm:bottom-0 max-sm:max-w-none max-sm:rounded-b-none"
          onClose={() => setOpen(false)}
        >
          <DialogHeader>
            <DialogTitle>{t('filter.dateTitle')}</DialogTitle>
            <p className="text-xs text-muted-foreground">{query.tz} · {t('filter.weekStart')}</p>
          </DialogHeader>
          <div className="mb-4 grid grid-cols-2 gap-2">
            {CALENDAR_RANGES.map((range) => (
              <Button key={range} size="sm" variant={range === query.range ? 'default' : 'outline'}
                onClick={() => {
                  onChange(withPreset(query, range));
                  setOpen(false);
                }}
              >
                {t(`filter.range.${range}`)}
              </Button>
            ))}
          </div>
          <form onSubmit={(event) => {
            event.preventDefault();
            if (!valid) return;
            onChange({ ...query, range: 'custom', from, to });
            setOpen(false);
          }}>
            <div className="grid gap-2 min-[370px]:grid-cols-2">
              <label className="min-w-0 space-y-1 text-xs">
                <span>{t('filter.from')}</span>
                <Input type="date" className="min-w-0 px-2" min={FIRST_DATE} max={today} required
                  value={from} onChange={(event) => setFrom(event.target.value)} />
              </label>
              <label className="min-w-0 space-y-1 text-xs">
                <span>{t('filter.to')}</span>
                <Input type="date" className="min-w-0 px-2" min={from || FIRST_DATE} max={today} required
                  value={to} onChange={(event) => setTo(event.target.value)} />
              </label>
            </div>
            {!valid && <p role="alert" className="mt-2 text-xs text-destructive">{t('filter.invalidDates')}</p>}
            <DialogFooter>
              <Button variant="outline" size="sm" onClick={() => setOpen(false)}>{t('common.cancel')}</Button>
              <Button size="sm" type="submit" disabled={!valid}>{t('filter.applyDates')}</Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
    </>
  );
}

export function FilterBar({
  selection, query, filters, allowCalendar, period, previous, onChange, onExport, exporting,
}: FilterBarProps) {
  const { t } = useI18n();
  const [drawerOpen, setDrawerOpen] = React.useState(false);
  const [popoverOpen, setPopoverOpen] = React.useState(false);
  const popoverRef = React.useRef<HTMLDivElement | null>(null);

  const devices = filters?.devices ?? [];
  const tools = filters?.tools ?? [];
  const models = filters?.models ?? [];

  const groups = Array.from(
    new Set([
      ...(filters?.groups ?? []),
      ...devices.map((d) => d.group_name).filter((g): g is string => Boolean(g)),
    ])
  ).sort();

  const tags = Array.from(
    new Set([
      ...(filters?.tags ?? []),
      ...devices.flatMap((d) => d.tags ?? []).filter((tag): tag is string => Boolean(tag)),
    ])
  ).sort();

  const ownerMap = new Map<string, string>();
  for (const o of filters?.owners ?? []) {
    if (typeof o === 'string') {
      ownerMap.set(o, o);
    } else if (o?.id) {
      ownerMap.set(o.id, o.label || o.name || o.email || o.id);
    }
  }
  for (const d of devices) {
    if (d.owner && !ownerMap.has(d.owner)) {
      ownerMap.set(d.owner, d.owner_name || d.owner);
    }
  }

  const showGroup = groups.length > 0 || Boolean(query.group);
  const showTag = tags.length > 0 || Boolean(query.tag);
  const showOwner = ownerMap.size > 1 || Boolean(query.owner);

  const activeSubFilterCount = [
    query.group,
    query.tag,
    query.owner,
    query.device,
    query.tool,
    query.model,
    query.project,
    query.session,
  ].filter(Boolean).length;
  const hasActiveSubFilters = activeSubFilterCount > 0;
  const resetFilters = () => onChange(clearDimensions(selection));
  const browserZone = browserTimeZone();
  const zoneSource = allowCalendar ? selection : query;
  const localQuery = zoneSource.tz === browserZone ? zoneSource : queryInZone(zoneSource, browserZone);
  const compareRule = () => {
    switch (query.range) {
      case 'today': return t('filter.compareDay');
      case 'this_week': return t('filter.compareWeek');
      case 'this_month': return t('filter.compareMonth');
      case 'yesterday':
      case 'last_week':
      case 'last_month': return t('filter.compareFull');
      case 'custom': return t('filter.compareCustom');
      default: return t('filter.compareRolling');
    }
  };

  React.useEffect(() => {
    if (!popoverOpen) return;
    const onPointerDown = (e: PointerEvent) => {
      if (popoverRef.current && !popoverRef.current.contains(e.target as Node)) {
        setPopoverOpen(false);
      }
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setPopoverOpen(false);
    };
    document.addEventListener('pointerdown', onPointerDown);
    window.addEventListener('keydown', onKeyDown);
    return () => {
      document.removeEventListener('pointerdown', onPointerDown);
      window.removeEventListener('keydown', onKeyDown);
    };
  }, [popoverOpen]);

  React.useEffect(() => {
    if (!drawerOpen) return;
    const prevOverflow = document.body.style.overflow;
    document.body.style.overflow = 'hidden';
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setDrawerOpen(false);
    };
    window.addEventListener('keydown', onKeyDown);
    return () => {
      document.body.style.overflow = prevOverflow;
      window.removeEventListener('keydown', onKeyDown);
    };
  }, [drawerOpen]);

  const withSelected = (
    opts: Array<{ value: string; label: string }>,
    selected?: string
  ) => {
    if (!selected || opts.some((o) => o.value === selected)) return opts;
    return [...opts, { value: selected, label: selected }];
  };

  const groupOptions = withSelected(
    [{ value: '', label: t('filter.allGroups') }, ...groups.map((g) => ({ value: g, label: g }))],
    query.group
  );
  const tagOptions = withSelected(
    [{ value: '', label: t('filter.allTags') }, ...tags.map((tag) => ({ value: tag, label: `#${tag}` }))],
    query.tag
  );
  const memberOptions = withSelected(
    [
      { value: '', label: t('filter.allMembers') },
      ...Array.from(ownerMap.entries()).map(([id, label]) => ({
        value: id,
        label,
      })),
    ],
    query.owner
  );
  const deviceOptions = withSelected(
    [
      { value: '', label: t('filter.allDevices') },
      ...devices.map((d) => ({
        value: d.device_id,
        label: d.device_name || d.device_id,
      })),
    ],
    query.device
  );
  const toolOptions = withSelected(
    [{ value: '', label: t('filter.allTools') }, ...tools.map((tool) => ({ value: tool, label: tool }))],
    query.tool
  );
  const modelOptions = withSelected(
    [{ value: '', label: t('filter.allModels') }, ...models.map((m) => ({ value: m, label: m }))],
    query.model
  );

  const renderRangePills = (scrollable?: boolean) => (
    <div
      className={`flex items-center gap-1 rounded-md border border-border bg-muted p-0.5 ${
        scrollable ? 'min-w-0 flex-1 overflow-x-auto no-scrollbar' : ''
      }`}
    >
      {ROLLING_RANGES.map((range) => {
        const active = query.range === range;
        return (
          <button
            key={range}
            type="button"
            aria-pressed={active}
            onClick={() => onChange(withPreset(query, range))}
            className={`shrink-0 whitespace-nowrap rounded-sm px-2.5 py-1 text-xs font-medium transition-colors cursor-pointer ${
              active
                ? 'bg-card font-semibold text-foreground shadow-xs ring-1 ring-border/70 dark:ring-white/10'
                : 'text-muted-foreground hover:text-foreground'
            }`}
          >
            {t(`filter.range.${range}`)}
          </button>
        );
      })}
    </div>
  );

  const renderSelects = (fullWidth?: boolean) => (
    <>
      {showGroup && (
        <Select
          aria-label={t('filter.groupAria')}
          value={query.group ?? ''}
          onValueChange={(val) => onChange(withDimension(selection, 'group', val))}
          options={groupOptions}
          wrapperClassName={fullWidth ? 'w-full' : 'max-w-[160px]'}
        />
      )}

      {showTag && (
        <Select
          aria-label={t('filter.tagAria')}
          value={query.tag ?? ''}
          onValueChange={(val) => onChange(withDimension(selection, 'tag', val))}
          options={tagOptions}
          wrapperClassName={fullWidth ? 'w-full' : 'max-w-[140px]'}
        />
      )}

      {showOwner && (
        <Select
          aria-label={t('filter.memberAria')}
          value={query.owner ?? ''}
          onValueChange={(val) => onChange(withDimension(selection, 'owner', val))}
          options={memberOptions}
          wrapperClassName={fullWidth ? 'w-full' : 'max-w-[160px]'}
        />
      )}

      <Select
        aria-label={t('filter.deviceAria')}
        value={query.device ?? ''}
        onValueChange={(val) => onChange(withDimension(selection, 'device', val))}
        options={deviceOptions}
        wrapperClassName={fullWidth ? 'w-full' : 'max-w-[160px]'}
      />

      <Select
        aria-label={t('filter.toolAria')}
        value={query.tool ?? ''}
        onValueChange={(val) => onChange(withDimension(selection, 'tool', val))}
        options={toolOptions}
        wrapperClassName={fullWidth ? 'w-full' : 'max-w-[160px]'}
      />

      <Select
        aria-label={t('filter.modelAria')}
        value={query.model ?? ''}
        onValueChange={(val) => onChange(withDimension(selection, 'model', val))}
        options={modelOptions}
        wrapperClassName={fullWidth ? 'w-full' : 'max-w-[160px]'}
      />
    </>
  );

  return (
    <div className="border-b border-border pb-3">
      {/* Wide Desktop Toolbar (>=1280px) */}
      <div className="hidden xl:flex items-center justify-between gap-3">
        {renderRangePills(false)}

        <div className="flex flex-wrap items-center justify-end gap-2">
          {renderSelects(false)}

          {hasActiveSubFilters && (
            <Button
              variant="ghost"
              size="sm"
              onClick={resetFilters}
              className="h-8 px-2 text-xs text-muted-foreground"
            >
              <RotateCcw className="h-3.5 w-3.5" />
              {t('filter.reset')}
            </Button>
          )}

          {onExport && (
            <div className="inline-flex items-center gap-1">
              <Button
                variant="outline"
                size="sm"
                disabled={exporting}
                onClick={() => onExport('csv')}
                className="h-8 bg-card px-2 text-xs"
                title={t('export.csv')}
              >
                <Download className="h-3.5 w-3.5" />
                <span>CSV</span>
              </Button>
              <Button
                variant="outline"
                size="sm"
                disabled={exporting}
                onClick={() => onExport('json')}
                className="h-8 bg-card px-2 text-xs"
                title={t('export.json')}
              >
                <span>JSON</span>
              </Button>
            </div>
          )}
        </div>
      </div>

      {/* Medium Desktop Toolbar (768px - 1279px, prevents crushing at 1024-1280px) */}
      <div className="hidden md:flex xl:hidden items-center justify-between gap-3">
        {renderRangePills(false)}

        <div ref={popoverRef} className="relative flex items-center gap-2">
          {hasActiveSubFilters && (
            <Button
              variant="ghost"
              size="sm"
              onClick={resetFilters}
              className="h-8 px-2 text-xs text-muted-foreground"
            >
              <RotateCcw className="h-3.5 w-3.5" />
              {t('filter.reset')}
            </Button>
          )}

          {onExport && (
            <div className="inline-flex items-center gap-1">
              <Button
                variant="outline"
                size="sm"
                disabled={exporting}
                onClick={() => onExport('csv')}
                className="h-8 bg-card px-2 text-xs"
                title={t('export.csv')}
              >
                <Download className="h-3.5 w-3.5" />
                <span>CSV</span>
              </Button>
              <Button
                variant="outline"
                size="sm"
                disabled={exporting}
                onClick={() => onExport('json')}
                className="h-8 bg-card px-2 text-xs"
                title={t('export.json')}
              >
                <span>JSON</span>
              </Button>
            </div>
          )}

          <Button
            variant="outline"
            size="sm"
            onClick={() => setPopoverOpen((prev) => !prev)}
            aria-expanded={popoverOpen}
            className="h-8 shrink-0 gap-1.5 bg-card px-2.5 text-xs"
          >
            <Filter className="h-3.5 w-3.5" />
            <span>{t('filter.label')}</span>
            {activeSubFilterCount > 0 && (
              <span className="rounded bg-muted px-1.5 py-0.5 font-mono text-[10px] text-foreground tabular-nums">
                {activeSubFilterCount}
              </span>
            )}
          </Button>

          {popoverOpen && (
            <div className="absolute right-0 top-full z-40 mt-2 w-72 rounded-lg border border-border bg-card p-3 text-card-foreground shadow-lg">
              <div className="mb-2.5 flex items-center justify-between">
                <span className="text-xs font-semibold">{t('filter.drawerTitle')}</span>
                {hasActiveSubFilters && (
                  <button
                    type="button"
                    onClick={resetFilters}
                    className="text-[11px] text-muted-foreground hover:text-foreground cursor-pointer"
                  >
                    {t('filter.reset')}
                  </button>
                )}
              </div>
              <div className="space-y-2">{renderSelects(true)}</div>
            </div>
          )}
        </div>
      </div>

      {/* Mobile Toolbar (<768px) */}
      <div className="flex md:hidden items-center gap-2">
        {renderRangePills(true)}

        <Button
          variant="outline"
          size="sm"
          onClick={() => setDrawerOpen(true)}
          className="h-8 shrink-0 gap-1.5 bg-card px-2.5 text-xs"
        >
          <Filter className="h-3.5 w-3.5" />
          <span>{t('filter.label')}</span>
          {activeSubFilterCount > 0 && (
            <span className="rounded bg-muted px-1.5 py-0.5 font-mono text-[10px] text-foreground tabular-nums">
              {activeSubFilterCount}
            </span>
          )}
        </Button>
      </div>

      <div className="mt-2 flex flex-wrap items-center gap-x-4 gap-y-2 text-xs">
        {allowCalendar && (
          <>
            <DatePicker query={query} onChange={onChange} />
            <label className="flex cursor-pointer items-center gap-1.5 has-disabled:cursor-default has-disabled:opacity-50">
              <input type="checkbox" className="accent-primary" disabled={query.range === 'all'}
                checked={query.compare === 'previous'}
                onChange={(event) => onChange({ ...query, compare: event.target.checked ? 'previous' : undefined })}
              />
              {t('filter.compare')}
            </label>
          </>
        )}
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-muted-foreground tabular-nums">
          {period?.from && <span>{t('filter.currentPeriod')} {formatPeriod(period)}</span>}
          {previous && <span>{t('filter.previousPeriod')} {formatPeriod(previous.period)}</span>}
          <span>{query.tz}</span>
          {query.tz !== browserZone && (
            <>
              <button type="button" disabled={!localQuery}
                className="cursor-pointer underline underline-offset-2 enabled:hover:text-foreground disabled:cursor-not-allowed disabled:opacity-50"
                onClick={() => localQuery && onChange(localQuery)}>
                {t('filter.localZone')}
              </button>
              {!localQuery && (
                <span>{t('filter.localZoneDates', { today: zonedDate(Date.now(), browserZone) })}</span>
              )}
            </>
          )}
        </div>
      </div>
      {query.compare && (
        <p className="mt-1.5 text-xs text-muted-foreground">{compareRule()} {t('filter.exportCurrent')}</p>
      )}
      {(query.project || query.session) && (
        <div className="mt-2 flex flex-wrap items-center gap-2 text-xs">
          {(['project', 'session'] as const).map((dimension) => {
            const value = query[dimension];
            if (!value) return null;
            const count = value.split(',').length;
            const label = value === 'unknown' ? t('details.unknown') : count > 1 ? t('filter.projectGroup', { count })
              : t(dimension === 'project' ? 'filter.project' : 'filter.session', { hash: value.slice(0, 8) });
            return (
              <button key={dimension} type="button" aria-label={t('filter.remove', { label })}
                className="inline-flex cursor-pointer items-center gap-1 rounded-md border border-border bg-muted px-2 py-1 hover:border-border-strong"
                onClick={() => onChange(withDimension(selection, dimension, ''))}>
                {label}<X className="h-3 w-3" aria-hidden />
              </button>
            );
          })}
          <span className="text-muted-foreground">{t('filter.retainedOnly')}</span>
        </div>
      )}
      {(period?.approximate || previous?.period.approximate) && (
        <p className="mt-1.5 text-xs text-amber-700 dark:text-amber-400">{t('filter.approximate')}</p>
      )}

      {/* Mobile Bottom Sheet Drawer */}
      {drawerOpen && (
        <div
          className="fixed inset-0 z-50 md:hidden"
          role="dialog"
          aria-modal="true"
          aria-label={t('filter.drawerTitle')}
        >
          <div
            className="fixed inset-0 bg-black/70 backdrop-blur-xs"
            onClick={() => setDrawerOpen(false)}
          />
          <div className="fixed inset-x-0 bottom-0 z-10 max-h-[85vh] overflow-y-auto rounded-t-2xl border-t border-border bg-card p-4 pb-6 text-card-foreground shadow-xl">
            <div className="mb-4 flex items-center justify-between">
              <h2 className="text-sm font-semibold">{t('filter.drawerTitle')}</h2>
              <button
                type="button"
                onClick={() => setDrawerOpen(false)}
                aria-label="Close"
                className="rounded-md p-1 text-muted-foreground hover:bg-muted hover:text-foreground cursor-pointer"
              >
                <X className="h-4 w-4" />
              </button>
            </div>

            <div className="space-y-2.5">{renderSelects(true)}</div>

            <div className="mt-5 flex items-center gap-2">
              <Button
                variant="outline"
                size="sm"
                onClick={resetFilters}
                disabled={!hasActiveSubFilters}
                className="flex-1"
              >
                <RotateCcw className="h-3.5 w-3.5" />
                {t('filter.reset')}
              </Button>
              <Button
                variant="default"
                size="sm"
                onClick={() => setDrawerOpen(false)}
                className="flex-1"
              >
                {t('filter.apply')}
              </Button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
