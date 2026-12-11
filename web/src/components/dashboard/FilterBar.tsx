import * as React from 'react';
import { Download, Filter, RotateCcw, X } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Select } from '@/components/ui/select';
import { useI18n, type TranslationKey } from '@/contexts/I18nContext';
import type { AnalyticsQuery, FilterOptions, TimeRange } from '@/types/api';

interface FilterBarProps {
  query: AnalyticsQuery;
  filters?: FilterOptions;
  onChange: (next: AnalyticsQuery) => void;
  onExport?: (format: 'csv' | 'json') => void;
  exporting?: boolean;
}

const TIME_RANGES: Array<{ value: TimeRange; labelKey: TranslationKey }> = [
  { value: '24h', labelKey: 'filter.range.24h' },
  { value: '7d', labelKey: 'filter.range.7d' },
  { value: '30d', labelKey: 'filter.range.30d' },
  { value: '90d', labelKey: 'filter.range.90d' },
  { value: '365d', labelKey: 'filter.range.365d' },
  { value: 'all', labelKey: 'filter.range.all' },
];

export function FilterBar({ query, filters, onChange, onExport, exporting }: FilterBarProps) {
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
  ].filter(Boolean).length;
  const hasActiveSubFilters = activeSubFilterCount > 0;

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
      {TIME_RANGES.map((r) => {
        const active = query.range === r.value;
        return (
          <button
            key={r.value}
            type="button"
            onClick={() => onChange({ ...query, range: r.value })}
            className={`shrink-0 whitespace-nowrap rounded-sm px-2.5 py-1 text-xs font-medium transition-colors cursor-pointer ${
              active
                ? 'bg-card font-semibold text-foreground shadow-xs ring-1 ring-border/70 dark:ring-white/10'
                : 'text-muted-foreground hover:text-foreground'
            }`}
          >
            {t(r.labelKey)}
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
          onValueChange={(val) => onChange({ ...query, group: val || undefined })}
          options={groupOptions}
          wrapperClassName={fullWidth ? 'w-full' : 'max-w-[160px]'}
        />
      )}

      {showTag && (
        <Select
          aria-label={t('filter.tagAria')}
          value={query.tag ?? ''}
          onValueChange={(val) => onChange({ ...query, tag: val || undefined })}
          options={tagOptions}
          wrapperClassName={fullWidth ? 'w-full' : 'max-w-[140px]'}
        />
      )}

      {showOwner && (
        <Select
          aria-label={t('filter.memberAria')}
          value={query.owner ?? ''}
          onValueChange={(val) => onChange({ ...query, owner: val || undefined })}
          options={memberOptions}
          wrapperClassName={fullWidth ? 'w-full' : 'max-w-[160px]'}
        />
      )}

      <Select
        aria-label={t('filter.deviceAria')}
        value={query.device ?? ''}
        onValueChange={(val) => onChange({ ...query, device: val || undefined })}
        options={deviceOptions}
        wrapperClassName={fullWidth ? 'w-full' : 'max-w-[160px]'}
      />

      <Select
        aria-label={t('filter.toolAria')}
        value={query.tool ?? ''}
        onValueChange={(val) => onChange({ ...query, tool: val || undefined })}
        options={toolOptions}
        wrapperClassName={fullWidth ? 'w-full' : 'max-w-[160px]'}
      />

      <Select
        aria-label={t('filter.modelAria')}
        value={query.model ?? ''}
        onValueChange={(val) => onChange({ ...query, model: val || undefined })}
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
              onClick={() => onChange({ range: query.range })}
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
              onClick={() => onChange({ range: query.range })}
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
                    onClick={() => onChange({ range: query.range })}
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
                onClick={() => onChange({ range: query.range })}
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
