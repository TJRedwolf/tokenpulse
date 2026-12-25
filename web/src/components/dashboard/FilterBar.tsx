import * as React from 'react';
import { CalendarDays, Check, ChevronDown, ChevronRight, Coins, Download, Filter, GitCompareArrows, RefreshCw, RotateCcw, Search, X } from 'lucide-react';
import { ModelIcon, ToolIcon } from '@/components/icons/BrandIcon';
import { Button } from '@/components/ui/button';
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { MultiSelect, type MultiSelectOption } from '@/components/ui/multi-select';
import { CollapsibleSection } from '@/components/ui/smooth-height';
import { useI18n } from '@/contexts/I18nContext';
import {
  CALENDAR_RANGES, FIRST_DATE, MAX_MULTI_FILTER_ITEMS, ROLLING_RANGES, browserTimeZone, clearDimensions,
  formatPeriod, queryInZone, setDimensionValues, splitDimensionValues, validDateRange, withDimension,
  withPreset, zonedDate, type MultiDimensionKey,
} from '@/lib/analyticsQuery';
import { resolveProjectFilterLabel } from '@/lib/projectAliases';
import type { AnalyticsPeriod, AnalyticsPrevious, AnalyticsQuery, FilterOptions } from '@/types/api';

export interface FilterBarProps {
  pageTitle?: string;
  selection: AnalyticsQuery;
  query: AnalyticsQuery;
  filters?: FilterOptions;
  projectAliases?: Record<string, string>;
  allowCalendar: boolean;
  showCompare?: boolean;
  period?: AnalyticsPeriod;
  previous?: AnalyticsPrevious;
  onChange: (next: AnalyticsQuery) => void;
  onExport?: (format: 'csv' | 'json') => void;
  exporting?: boolean;
  modalOpen?: boolean;
  currencyLabel?: string;
  onOpenCurrency?: () => void;
  onRefresh?: () => void;
  loading?: boolean;
  primaryAction?: React.ReactNode;
}

type FilterChipKey = 'group' | 'tag' | 'owner' | 'device' | 'tool' | 'model' | 'project' | 'session';

interface FilterChip {
  id: string;
  key: FilterChipKey;
  prefix?: string;
  icon?: React.ReactNode;
  valueLabel: string;
  ariaLabel: string;
  onRemove: () => void;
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
        className="h-8 shrink-0 whitespace-nowrap px-2.5 text-xs"
        onClick={() => {
          setFrom(query.from ?? today);
          setTo(query.to ?? today);
          setOpen(true);
        }}
      >
        <CalendarDays className="h-3.5 w-3.5 shrink-0" aria-hidden />
        <span>{active ? t(`filter.range.${query.range}`) : t('filter.range.custom')}</span>
        <ChevronDown className="h-3 w-3 shrink-0 opacity-75" aria-hidden />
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
              <Button
                key={range}
                size="sm"
                variant={range === query.range ? 'default' : 'outline'}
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
                <Input
                  type="date"
                  className="min-w-0 px-2"
                  min={FIRST_DATE}
                  max={today}
                  required
                  value={from}
                  onChange={(event) => setFrom(event.target.value)}
                />
              </label>
              <label className="min-w-0 space-y-1 text-xs">
                <span>{t('filter.to')}</span>
                <Input
                  type="date"
                  className="min-w-0 px-2"
                  min={from || FIRST_DATE}
                  max={today}
                  required
                  value={to}
                  onChange={(event) => setTo(event.target.value)}
                />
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

interface MobileDimensionSectionProps {
  title: string;
  options: MultiSelectOption[];
  values: string[];
  onValuesChange: (values: string[]) => void;
  defaultExpanded?: boolean;
  searchPlaceholder: string;
  clearLabel: string;
  selectAllLabel: string;
  emptyLabel: string;
  maxSelected: number;
}

function MobileDimensionSection({
  title,
  options,
  values,
  onValuesChange,
  defaultExpanded = false,
  searchPlaceholder,
  clearLabel,
  selectAllLabel,
  emptyLabel,
  maxSelected,
}: MobileDimensionSectionProps) {
  const [expanded, setExpanded] = React.useState(defaultExpanded || values.length > 0);
  const [search, setSearch] = React.useState('');
  const selectedSet = React.useMemo(() => new Set(values), [values]);
  const showSearch = options.length > 6;

  const filtered = React.useMemo(() => {
    const q = search.trim().toLowerCase();
    const matched = q
      ? options.filter(
          (opt) => opt.label.toLowerCase().includes(q) || opt.value.toLowerCase().includes(q)
        )
      : options;
    const pinned: MultiSelectOption[] = [];
    const rest: MultiSelectOption[] = [];
    for (const opt of matched) {
      if (selectedSet.has(opt.value)) pinned.push(opt);
      else rest.push(opt);
    }
    return [...pinned, ...rest];
  }, [options, search, selectedSet]);

  const toggle = (val: string) => {
    if (selectedSet.has(val)) {
      onValuesChange(values.filter((v) => v !== val));
    } else if (values.length < maxSelected) {
      onValuesChange([...values, val]);
    }
  };

  const selectAllFiltered = () => {
    const next = [...values];
    const set = new Set(values);
    for (const opt of filtered) {
      if (!set.has(opt.value) && next.length < maxSelected) {
        next.push(opt.value);
        set.add(opt.value);
      }
    }
    onValuesChange(next);
  };

  const canSelectMore = filtered.some(
    (opt) => !selectedSet.has(opt.value) && values.length < maxSelected
  );

  return (
    <div className="rounded-lg border border-border/80 bg-muted/20">
      <div className="flex items-center justify-between gap-2 px-3 py-2">
        <button
          type="button"
          aria-expanded={expanded}
          onClick={() => setExpanded((prev) => !prev)}
          className="flex min-w-0 flex-1 cursor-pointer items-center gap-2 text-left text-xs font-semibold text-foreground"
        >
          <ChevronDown
            className={`h-3.5 w-3.5 shrink-0 text-muted-foreground transition-transform ${
              expanded ? '' : '-rotate-90'
            }`}
            aria-hidden="true"
          />
          <span className="truncate">{title}</span>
          {values.length > 0 && (
            <span className="rounded bg-emerald-500/15 px-1.5 py-0.25 font-mono text-[10px] font-medium text-emerald-700 tabular-nums dark:text-emerald-400">
              {values.length}
            </span>
          )}
        </button>
        {values.length > 0 && (
          <button
            type="button"
            onClick={() => onValuesChange([])}
            className="shrink-0 cursor-pointer rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:text-foreground"
          >
            {clearLabel}
          </button>
        )}
      </div>

      <CollapsibleSection open={expanded}>
        <div className="border-t border-border/60 px-3 pb-3 pt-2.5">
          {showSearch && (
            <div className="mb-2 flex items-center gap-1.5">
              <div className="relative flex-1">
                <Search
                  className="pointer-events-none absolute left-2 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground"
                  aria-hidden="true"
                />
                <input
                  type="text"
                  value={search}
                  onChange={(e) => setSearch(e.target.value)}
                  placeholder={searchPlaceholder}
                  className="h-7 w-full rounded border border-border bg-background pl-7 pr-6 text-xs text-foreground placeholder:text-muted-foreground focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-border-strong"
                />
                {search && (
                  <button
                    type="button"
                    aria-label={clearLabel}
                    onClick={() => setSearch('')}
                    className="absolute right-2 top-1/2 -translate-y-1/2 cursor-pointer text-muted-foreground hover:text-foreground"
                  >
                    <X className="h-3 w-3" aria-hidden="true" />
                  </button>
                )}
              </div>
              {canSelectMore && (
                <button
                  type="button"
                  onClick={selectAllFiltered}
                  className="shrink-0 cursor-pointer rounded border border-border bg-card px-2 py-1 text-[11px] font-medium text-muted-foreground hover:text-foreground"
                >
                  {selectAllLabel}
                </button>
              )}
            </div>
          )}

          {filtered.length === 0 ? (
            <p className="py-1 text-xs text-muted-foreground">{emptyLabel}</p>
          ) : (
            <div className="flex flex-wrap gap-1.5">
              {filtered.map((opt) => {
                const isSelected = selectedSet.has(opt.value);
                const atLimit = !isSelected && values.length >= maxSelected;
                return (
                  <button
                    key={opt.value}
                    type="button"
                    aria-pressed={isSelected}
                    disabled={atLimit}
                    onClick={() => toggle(opt.value)}
                    className={`inline-flex max-w-full cursor-pointer items-center gap-1 rounded-md border px-2 py-1 text-xs transition-colors disabled:cursor-not-allowed disabled:opacity-45 ${
                      isSelected
                        ? 'border-emerald-500/60 bg-emerald-500/15 font-medium text-foreground'
                        : 'border-border bg-card text-muted-foreground hover:text-foreground'
                    }`}
                  >
                    {isSelected && (
                      <Check
                        className="h-3 w-3 shrink-0 text-emerald-600 dark:text-emerald-400"
                        aria-hidden="true"
                      />
                    )}
                    {opt.icon}
                    <span className="truncate">{opt.label}</span>
                  </button>
                );
              })}
            </div>
          )}
        </div>
      </CollapsibleSection>
    </div>
  );
}

export function FilterBar({
  pageTitle,
  selection,
  query,
  filters,
  projectAliases,
  allowCalendar,
  showCompare = true,
  period,
  previous,
  onChange,
  onExport,
  exporting,
  modalOpen,
  currencyLabel,
  onOpenCurrency,
  onRefresh,
  loading,
  primaryAction,
}: FilterBarProps) {
  const { t } = useI18n();
  const [drawerOpen, setDrawerOpen] = React.useState(false);
  const [drawerDraft, setDrawerDraft] = React.useState<AnalyticsQuery>(selection);
  const [popoverOpen, setPopoverOpen] = React.useState(false);
  const [exportMenuOpen, setExportMenuOpen] = React.useState(false);
  const [rangeCanScrollRight, setRangeCanScrollRight] = React.useState(false);
  const [chipsCanScrollRight, setChipsCanScrollRight] = React.useState(false);
  const popoverRef = React.useRef<HTMLDivElement | null>(null);
  const exportRef = React.useRef<HTMLDivElement | null>(null);
  const rangeStripRef = React.useRef<HTMLDivElement | null>(null);
  const chipsStripRef = React.useRef<HTMLDivElement | null>(null);
  const drawerRef = React.useRef<HTMLDivElement | null>(null);
  const drawerTitleId = React.useId();

  const updateRangeScrollCue = React.useCallback(() => {
    const el = rangeStripRef.current;
    if (!el) return;
    setRangeCanScrollRight(el.scrollWidth - el.clientWidth - el.scrollLeft > 2);
  }, []);

  const updateChipsScrollCue = React.useCallback(() => {
    const el = chipsStripRef.current;
    if (!el) {
      setChipsCanScrollRight(false);
      return;
    }
    setChipsCanScrollRight(el.scrollWidth - el.clientWidth - el.scrollLeft > 2);
  }, []);

  React.useEffect(() => {
    updateRangeScrollCue();
    const el = rangeStripRef.current;
    if (!el) return;
    window.addEventListener('resize', updateRangeScrollCue);
    let observer: ResizeObserver | undefined;
    if (typeof ResizeObserver !== 'undefined') {
      observer = new ResizeObserver(updateRangeScrollCue);
      observer.observe(el);
    }
    return () => {
      window.removeEventListener('resize', updateRangeScrollCue);
      observer?.disconnect();
    };
  }, [updateRangeScrollCue, t]);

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

  const deviceNameMap = new Map<string, string>();
  for (const d of devices) {
    deviceNameMap.set(d.device_id, d.device_name || d.device_id);
  }

  const selectedGroups = React.useMemo(() => splitDimensionValues(query.group), [query.group]);
  const selectedTags = React.useMemo(() => splitDimensionValues(query.tag), [query.tag]);
  const selectedOwners = React.useMemo(() => splitDimensionValues(query.owner), [query.owner]);
  const selectedDevices = React.useMemo(() => splitDimensionValues(query.device), [query.device]);
  const selectedTools = React.useMemo(() => splitDimensionValues(query.tool), [query.tool]);
  const selectedModels = React.useMemo(() => splitDimensionValues(query.model), [query.model]);

  const showGroup = groups.length > 0 || selectedGroups.length > 0;
  const showTag = tags.length > 0 || selectedTags.length > 0;
  const showOwner = ownerMap.size > 1 || selectedOwners.length > 0;
  const hasExtraDimensions = showGroup || showTag || showOwner;

  const removeSingleValue = (key: MultiDimensionKey, val: string) => {
    const current = splitDimensionValues(selection[key]);
    onChange(setDimensionValues(selection, key, current.filter((item) => item !== val)));
  };

  const activeChips: FilterChip[] = [];
  for (const val of selectedGroups) {
    const prefix = t('filter.chip.group');
    activeChips.push({
      id: `group:${val}`,
      key: 'group',
      prefix,
      valueLabel: val,
      ariaLabel: `${prefix}: ${val}`,
      onRemove: () => removeSingleValue('group', val),
    });
  }
  for (const val of selectedTags) {
    const prefix = t('filter.chip.tag');
    const valueLabel = `#${val}`;
    activeChips.push({
      id: `tag:${val}`,
      key: 'tag',
      prefix,
      valueLabel,
      ariaLabel: `${prefix}: ${valueLabel}`,
      onRemove: () => removeSingleValue('tag', val),
    });
  }
  for (const val of selectedOwners) {
    const prefix = t('filter.chip.owner');
    const valueLabel = ownerMap.get(val) ?? val;
    activeChips.push({
      id: `owner:${val}`,
      key: 'owner',
      prefix,
      valueLabel,
      ariaLabel: `${prefix}: ${valueLabel}`,
      onRemove: () => removeSingleValue('owner', val),
    });
  }
  for (const val of selectedDevices) {
    const prefix = t('filter.chip.device');
    const valueLabel = deviceNameMap.get(val) ?? val;
    activeChips.push({
      id: `device:${val}`,
      key: 'device',
      prefix,
      valueLabel,
      ariaLabel: `${prefix}: ${valueLabel}`,
      onRemove: () => removeSingleValue('device', val),
    });
  }
  for (const val of selectedTools) {
    const prefix = t('filter.chip.tool');
    activeChips.push({
      id: `tool:${val}`,
      key: 'tool',
      prefix,
      icon: <ToolIcon tool={val} className="h-3 w-3" />,
      valueLabel: val,
      ariaLabel: `${prefix}: ${val}`,
      onRemove: () => removeSingleValue('tool', val),
    });
  }
  for (const val of selectedModels) {
    const prefix = t('filter.chip.model');
    activeChips.push({
      id: `model:${val}`,
      key: 'model',
      prefix,
      icon: <ModelIcon model={val} className="h-3 w-3" />,
      valueLabel: val,
      ariaLabel: `${prefix}: ${val}`,
      onRemove: () => removeSingleValue('model', val),
    });
  }
  if (query.project) {
    const resolved = resolveProjectFilterLabel(query.project, projectAliases ?? {});
    if (resolved.alias) {
      const prefix = t('filter.chip.project');
      const valueLabel =
        resolved.count > 1 ? `${resolved.alias} (${resolved.count})` : resolved.alias;
      activeChips.push({
        id: `project:${query.project}`,
        key: 'project',
        prefix,
        valueLabel,
        ariaLabel: `${prefix}: ${valueLabel}`,
        onRemove: () => onChange(withDimension(selection, 'project', '')),
      });
    } else {
      const label =
        query.project === 'unknown'
          ? t('details.unknown')
          : resolved.count > 1
            ? t('filter.projectGroup', { count: resolved.count })
            : t('filter.project', { hash: (resolved.hashes[0] ?? query.project).slice(0, 8) });
      activeChips.push({
        id: `project:${query.project}`,
        key: 'project',
        valueLabel: label,
        ariaLabel: label,
        onRemove: () => onChange(withDimension(selection, 'project', '')),
      });
    }
  }
  if (query.session) {
    const label = t('filter.session', { hash: query.session.slice(0, 8) });
    activeChips.push({
      id: `session:${query.session}`,
      key: 'session',
      valueLabel: label,
      ariaLabel: label,
      onRemove: () => onChange(withDimension(selection, 'session', '')),
    });
  }

  const activeSubFilterCount = activeChips.length;
  const hasActiveSubFilters = activeSubFilterCount > 0;
  const activeChipSignature = activeChips.map((chip) => chip.id).join('|');

  React.useEffect(() => {
    updateChipsScrollCue();
    const el = chipsStripRef.current;
    if (!el) return;
    window.addEventListener('resize', updateChipsScrollCue);
    let observer: ResizeObserver | undefined;
    if (typeof ResizeObserver !== 'undefined') {
      observer = new ResizeObserver(updateChipsScrollCue);
      observer.observe(el);
    }
    return () => {
      window.removeEventListener('resize', updateChipsScrollCue);
      observer?.disconnect();
    };
  }, [updateChipsScrollCue, activeChipSignature, t]);
  const resetFilters = () => onChange(clearDimensions(selection));
  const compareDisabled = query.range === 'all';
  const compareActive = query.compare === 'previous' && !compareDisabled;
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
    if (modalOpen) {
      setPopoverOpen(false);
      setExportMenuOpen(false);
      setDrawerOpen(false);
    }
  }, [modalOpen]);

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
    if (!exportMenuOpen) return;
    const onPointerDown = (e: PointerEvent) => {
      if (exportRef.current && !exportRef.current.contains(e.target as Node)) {
        setExportMenuOpen(false);
      }
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setExportMenuOpen(false);
    };
    document.addEventListener('pointerdown', onPointerDown);
    window.addEventListener('keydown', onKeyDown);
    return () => {
      document.removeEventListener('pointerdown', onPointerDown);
      window.removeEventListener('keydown', onKeyDown);
    };
  }, [exportMenuOpen]);

  React.useEffect(() => {
    if (!drawerOpen) return;
    const prevOverflow = document.body.style.overflow;
    const prevActive = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    document.body.style.overflow = 'hidden';

    const focusablesSelector =
      'button:not([disabled]), [href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])';

    const rafId = window.requestAnimationFrame(() => {
      const root = drawerRef.current;
      if (!root) return;
      const focusables = root.querySelectorAll<HTMLElement>(focusablesSelector);
      if (focusables.length > 0) {
        focusables[0].focus();
      } else {
        root.focus();
      }
    });

    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        setDrawerOpen(false);
        return;
      }
      if (e.key === 'Tab' && drawerRef.current) {
        const focusables = Array.from(
          drawerRef.current.querySelectorAll<HTMLElement>(focusablesSelector)
        );
        if (focusables.length === 0) return;
        const first = focusables[0];
        const last = focusables[focusables.length - 1];
        if (e.shiftKey && document.activeElement === first) {
          e.preventDefault();
          last.focus();
        } else if (!e.shiftKey && document.activeElement === last) {
          e.preventDefault();
          first.focus();
        }
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => {
      window.cancelAnimationFrame(rafId);
      document.body.style.overflow = prevOverflow;
      window.removeEventListener('keydown', onKeyDown);
      prevActive?.focus();
    };
  }, [drawerOpen]);

  const withSelected = (
    opts: MultiSelectOption[],
    selected: string[],
    formatFallback: (val: string) => string = (val) => val,
    makeIcon?: (val: string) => React.ReactNode
  ): MultiSelectOption[] => {
    const existing = new Set(opts.map((o) => o.value));
    const missing = selected
      .filter((val) => !existing.has(val))
      .map((val) => ({
        value: val,
        label: formatFallback(val),
        ...(makeIcon ? { icon: makeIcon(val) } : {}),
      }));
    return missing.length > 0 ? [...opts, ...missing] : opts;
  };

  const groupOptions = withSelected(
    groups.map((g) => ({ value: g, label: g })),
    selectedGroups
  );
  const tagOptions = withSelected(
    tags.map((tag) => ({ value: tag, label: `#${tag}` })),
    selectedTags,
    (tag) => `#${tag}`
  );
  const memberOptions = withSelected(
    Array.from(ownerMap.entries()).map(([id, label]) => ({
      value: id,
      label,
    })),
    selectedOwners,
    (id) => ownerMap.get(id) ?? id
  );
  const deviceOptions = withSelected(
    devices.map((d) => ({
      value: d.device_id,
      label: d.device_name || d.device_id,
    })),
    selectedDevices,
    (id) => deviceNameMap.get(id) ?? id
  );
  const toolOptions = withSelected(
    tools.map((tool) => ({
      value: tool,
      label: tool,
      icon: <ToolIcon tool={tool} className="h-3.5 w-3.5" />,
    })),
    selectedTools,
    (val) => val,
    (val) => <ToolIcon tool={val} className="h-3.5 w-3.5" />
  );
  const modelOptions = withSelected(
    models.map((m) => ({
      value: m,
      label: m,
      icon: <ModelIcon model={m} className="h-3.5 w-3.5" />,
    })),
    selectedModels,
    (val) => val,
    (val) => <ModelIcon model={val} className="h-3.5 w-3.5" />
  );

  const renderRangePills = () => (
    <div className="relative min-w-0 flex-1 overflow-hidden rounded-md border border-border bg-muted md:flex-initial md:overflow-visible">
      <div
        ref={rangeStripRef}
        onScroll={updateRangeScrollCue}
        className="flex items-center gap-0.5 overflow-x-auto p-0.5 no-scrollbar md:overflow-visible"
      >
        {ROLLING_RANGES.map((range) => {
          const active = query.range === range;
          return (
            <button
              key={range}
              type="button"
              aria-pressed={active}
              onClick={() => onChange(withPreset(query, range))}
              className={`shrink-0 cursor-pointer whitespace-nowrap rounded-sm px-2.5 py-1 text-xs font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong ${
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
      {rangeCanScrollRight && (
        <span
          aria-hidden="true"
          className="pointer-events-none absolute inset-y-0 right-0 flex w-8 items-center justify-end bg-gradient-to-l from-muted via-muted/95 to-transparent pr-1 text-muted-foreground/80 md:hidden"
        >
          <ChevronRight className="h-3.5 w-3.5" />
        </span>
      )}
    </div>
  );

  const multiCommonProps = {
    searchPlaceholder: t('filter.search'),
    clearLabel: t('filter.clear'),
    selectAllLabel: t('filter.selectAll'),
    onlyLabel: t('filter.only'),
    applyLabel: t('filter.apply'),
    emptyLabel: t('filter.noMatches'),
    maxSelected: MAX_MULTI_FILTER_ITEMS,
  };

  const renderExtraSelects = (fullWidth?: boolean) => (
    <>
      {showGroup && (
        <MultiSelect
          {...multiCommonProps}
          aria-label={t('filter.groupAria')}
          placeholder={t('filter.allGroups')}
          values={selectedGroups}
          onValuesChange={(vals) => onChange(setDimensionValues(selection, 'group', vals))}
          options={groupOptions}
          wrapperClassName={fullWidth ? 'w-full' : 'min-w-0 max-w-[136px] 2xl:max-w-[152px]'}
        />
      )}

      {showTag && (
        <MultiSelect
          {...multiCommonProps}
          aria-label={t('filter.tagAria')}
          placeholder={t('filter.allTags')}
          values={selectedTags}
          onValuesChange={(vals) => onChange(setDimensionValues(selection, 'tag', vals))}
          options={tagOptions}
          wrapperClassName={fullWidth ? 'w-full' : 'min-w-0 max-w-[126px] 2xl:max-w-[144px]'}
        />
      )}

      {showOwner && (
        <MultiSelect
          {...multiCommonProps}
          aria-label={t('filter.memberAria')}
          placeholder={t('filter.allMembers')}
          values={selectedOwners}
          onValuesChange={(vals) => onChange(setDimensionValues(selection, 'owner', vals))}
          options={memberOptions}
          wrapperClassName={fullWidth ? 'w-full' : 'min-w-0 max-w-[136px] 2xl:max-w-[152px]'}
        />
      )}
    </>
  );

  const renderCoreSelects = (fullWidth?: boolean) => (
    <>
      <MultiSelect
        {...multiCommonProps}
        aria-label={t('filter.deviceAria')}
        placeholder={t('filter.allDevices')}
        values={selectedDevices}
        onValuesChange={(vals) => onChange(setDimensionValues(selection, 'device', vals))}
        options={deviceOptions}
        wrapperClassName={fullWidth ? 'w-full' : 'min-w-0 max-w-[116px] xl:max-w-[136px] 2xl:max-w-[156px]'}
      />

      <MultiSelect
        {...multiCommonProps}
        aria-label={t('filter.toolAria')}
        placeholder={t('filter.allTools')}
        values={selectedTools}
        onValuesChange={(vals) => onChange(setDimensionValues(selection, 'tool', vals))}
        options={toolOptions}
        wrapperClassName={fullWidth ? 'w-full' : 'min-w-0 max-w-[116px] xl:max-w-[136px] 2xl:max-w-[156px]'}
      />

      <MultiSelect
        {...multiCommonProps}
        aria-label={t('filter.modelAria')}
        placeholder={t('filter.allModels')}
        values={selectedModels}
        onValuesChange={(vals) => onChange(setDimensionValues(selection, 'model', vals))}
        options={modelOptions}
        dropdownAlign={fullWidth ? 'left' : 'right'}
        wrapperClassName={fullWidth ? 'w-full' : 'min-w-0 max-w-[124px] xl:max-w-[144px] 2xl:max-w-[164px]'}
      />
    </>
  );

  const hasMeta = Boolean(period?.from || previous || query.tz);

  return (
    <>
    <div className="relative z-20 -mx-4 border-b border-border bg-background/88 px-4 py-2.5 backdrop-blur-md sm:-mx-7 sm:px-7 md:sticky md:top-0 md:py-3">
      {/* Row 1: Page Title & Period Meta + Unified Command Controls */}
      <div className="flex flex-col gap-2.5 xl:flex-row xl:items-center xl:justify-between xl:gap-4">
        {/* Left: Page Title & Compact Period / Timezone Meta */}
        {(pageTitle || hasMeta) && (
          <div className="min-w-0 shrink-0">
            {pageTitle && (
              <h1 className="hidden truncate text-[18px] font-semibold leading-tight tracking-tight text-foreground md:block">
                {pageTitle}
              </h1>
            )}
            {hasMeta && (
              <div className="mt-0.5 flex flex-wrap items-center gap-x-2.5 gap-y-0.5 font-mono text-[11px] text-muted-foreground tabular-nums">
                {period?.from && <span>{formatPeriod(period)}</span>}
                {previous && (
                  <span className="text-muted-foreground/80">
                    {period?.from ? '· ' : ''}
                    {t('filter.previousPeriod')} {formatPeriod(previous.period)}
                  </span>
                )}
                {query.tz && (
                  <span>
                    {period?.from || previous ? '· ' : ''}
                    {query.tz}
                  </span>
                )}
                {query.tz && query.tz !== browserZone && (
                  <>
                    <button
                      type="button"
                      disabled={!localQuery}
                      className="cursor-pointer rounded font-sans underline underline-offset-2 enabled:hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong disabled:cursor-not-allowed disabled:opacity-50"
                      onClick={() => localQuery && onChange(localQuery)}
                    >
                      {t('filter.localZone')}
                    </button>
                    {!localQuery && (
                      <span className="font-sans">
                        {t('filter.localZoneDates', { today: zonedDate(Date.now(), browserZone) })}
                      </span>
                    )}
                  </>
                )}
              </div>
            )}
          </div>
        )}

        {/* Right: Time Presets + Compare + Unified Filters + Currency + Export + Refresh/Primary */}
        <div className="flex flex-wrap items-center gap-2 xl:ml-auto xl:justify-end">
          <div className="flex min-w-0 max-w-full items-center gap-1.5">
            {renderRangePills()}
            {allowCalendar && <DatePicker query={query} onChange={onChange} />}
          </div>

          {allowCalendar && showCompare && (
            <button
              type="button"
              aria-pressed={compareActive}
              disabled={compareDisabled}
              title={t('filter.compareTooltip')}
              onClick={() => onChange({ ...query, compare: compareActive ? undefined : 'previous' })}
              className={`inline-flex h-8 shrink-0 cursor-pointer items-center gap-1.5 whitespace-nowrap rounded-lg border px-2.5 text-xs font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong disabled:pointer-events-none disabled:opacity-50 ${
                compareActive
                  ? 'border-brand-border bg-brand-muted text-foreground'
                  : 'border-border bg-card text-muted-foreground hover:border-border-strong hover:text-foreground'
              }`}
            >
              <GitCompareArrows className="h-3.5 w-3.5 shrink-0" aria-hidden />
              <span>{t('filter.compare')}</span>
            </button>
          )}

          {/* Desktop (>=768px): Unified Filter Popover (all dimensions) */}
          <div ref={popoverRef} className="relative hidden md:block">
            <Button
              variant="outline"
              size="sm"
              onClick={() => {
                setExportMenuOpen(false);
                setPopoverOpen((prev) => !prev);
              }}
              aria-haspopup="dialog"
              aria-expanded={popoverOpen}
              className={`h-8 shrink-0 gap-1.5 rounded-lg px-2.5 text-xs ${
                activeSubFilterCount > 0 ? 'border-brand-border bg-brand-muted text-foreground' : 'bg-card'
              }`}
            >
              <Filter className="h-3.5 w-3.5" aria-hidden />
              <span>{t('filter.label')}</span>
              {activeSubFilterCount > 0 && (
                <span className="rounded bg-brand px-1.5 py-0.2 font-mono text-[10px] font-bold text-white tabular-nums dark:text-zinc-950">
                  {activeSubFilterCount}
                </span>
              )}
            </Button>

            {popoverOpen && (
              <div
                role="dialog"
                aria-label={t('filter.drawerTitle')}
                className="absolute right-0 top-full z-30 mt-2 w-80 rounded-xl border border-border bg-card p-3.5 text-card-foreground shadow-xl"
              >
                <div className="mb-2.5 flex items-center justify-between">
                  <span className="text-xs font-semibold">{t('filter.drawerTitle')}</span>
                  {hasActiveSubFilters && (
                    <button
                      type="button"
                      onClick={resetFilters}
                      className="cursor-pointer rounded px-1 text-[11px] text-muted-foreground hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                    >
                      {t('filter.reset')}
                    </button>
                  )}
                </div>
                <div className="space-y-2.5">
                  {renderCoreSelects(true)}
                  {hasExtraDimensions && (
                    <div className="space-y-2.5 border-t border-border/70 pt-2.5">
                      {renderExtraSelects(true)}
                    </div>
                  )}
                </div>
              </div>
            )}
          </div>

          {/* Mobile (<768px): Bottom Sheet Drawer trigger */}
          <Button
            variant="outline"
            size="sm"
            onClick={() => {
              setExportMenuOpen(false);
              setDrawerDraft(selection);
              setDrawerOpen(true);
            }}
            aria-haspopup="dialog"
            aria-expanded={drawerOpen}
            className={`h-8 shrink-0 gap-1.5 rounded-lg px-2.5 text-xs md:hidden ${
              activeSubFilterCount > 0 ? 'border-brand-border bg-brand-muted text-foreground' : 'bg-card'
            }`}
          >
            <Filter className="h-3.5 w-3.5" aria-hidden />
            <span>{t('filter.label')}</span>
            {activeSubFilterCount > 0 && (
              <span className="rounded bg-brand px-1.5 py-0.2 font-mono text-[10px] font-bold text-white tabular-nums dark:text-zinc-950">
                {activeSubFilterCount}
              </span>
            )}
          </Button>

          {/* Currency Quick Trigger */}
          {onOpenCurrency && currencyLabel && (
            <Button
              variant="outline"
              size="sm"
              onClick={onOpenCurrency}
              title={t('currency.title')}
              className="hidden h-8 shrink-0 gap-1.5 rounded-lg bg-card px-2.5 font-mono text-xs sm:inline-flex"
            >
              <Coins className="h-3.5 w-3.5 text-muted-foreground" aria-hidden />
              <span>{currencyLabel}</span>
            </Button>
          )}

          {/* Unified Export Dropdown */}
          {onExport && (
            <div ref={exportRef} className="relative">
              <Button
                variant="outline"
                size="sm"
                disabled={exporting}
                aria-haspopup="menu"
                aria-expanded={exportMenuOpen}
                onClick={() => {
                  setPopoverOpen(false);
                  setExportMenuOpen((prev) => !prev);
                }}
                className="h-8 shrink-0 gap-1.5 rounded-lg bg-card px-2.5 text-xs"
              >
                <Download className="h-3.5 w-3.5" aria-hidden />
                <span className="hidden sm:inline">{t('export.label')}</span>
                <ChevronDown className="h-3 w-3 text-muted-foreground" aria-hidden />
              </Button>

              {exportMenuOpen && (
                <div
                  role="menu"
                  className="absolute right-0 top-full z-30 mt-1.5 min-w-[144px] rounded-xl border border-border bg-card p-1 text-card-foreground shadow-xl"
                >
                  <button
                    type="button"
                    role="menuitem"
                    disabled={exporting}
                    onClick={() => {
                      setExportMenuOpen(false);
                      onExport('csv');
                    }}
                    className="flex w-full cursor-pointer items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-xs font-medium text-foreground outline-none hover:bg-surface-2 focus-visible:bg-surface-2 disabled:opacity-50"
                  >
                    {t('export.csv')}
                  </button>
                  <button
                    type="button"
                    role="menuitem"
                    disabled={exporting}
                    onClick={() => {
                      setExportMenuOpen(false);
                      onExport('json');
                    }}
                    className="flex w-full cursor-pointer items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-xs font-medium text-foreground outline-none hover:bg-surface-2 focus-visible:bg-surface-2 disabled:opacity-50"
                  >
                    {t('export.json')}
                  </button>
                </div>
              )}
            </div>
          )}

          {/* Manual Refresh Button */}
          {onRefresh && (
            <Button
              variant="outline"
              size="sm"
              onClick={onRefresh}
              disabled={loading}
              title={t('common.refresh')}
              aria-label={t('common.refresh')}
              className="h-8 w-8 shrink-0 rounded-lg bg-card p-0"
            >
              <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} aria-hidden />
            </Button>
          )}

          {primaryAction}
        </div>
      </div>

      {/* Row 2: Active Filter Chips (single-row horizontal scroll on narrow mobile screens, wrapping on desktop) */}
      {hasActiveSubFilters && (
        <div className="mt-2 flex items-center gap-1.5 md:mt-2.5 md:flex-wrap">
          <div className="relative min-w-0 flex-1 md:contents">
            <div
              ref={chipsStripRef}
              onScroll={updateChipsScrollCue}
              className="flex flex-nowrap items-center gap-1.5 overflow-x-auto py-0.5 no-scrollbar md:contents"
            >
              {activeChips.map((chip) => (
                <button
                  key={chip.id}
                  type="button"
                  aria-label={t('filter.remove', { label: chip.ariaLabel })}
                  onClick={chip.onRemove}
                  className="inline-flex max-w-full shrink-0 cursor-pointer items-center gap-1.5 whitespace-nowrap rounded-lg border border-brand-border bg-brand-muted px-2.5 py-0.5 text-xs font-medium text-foreground transition-colors hover:bg-brand-muted/80 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong"
                >
                  {chip.prefix && <span className="shrink-0 text-muted-foreground">{chip.prefix}</span>}
                  {chip.icon}
                  <span className="max-w-[160px] truncate sm:max-w-[180px]">{chip.valueLabel}</span>
                  <X className="h-3 w-3 shrink-0 text-muted-foreground" aria-hidden />
                </button>
              ))}
            </div>
            {chipsCanScrollRight && (
              <span
                aria-hidden="true"
                className="pointer-events-none absolute inset-y-0 right-0 flex w-7 items-center justify-end bg-gradient-to-l from-background via-background/90 to-transparent pr-0.5 text-muted-foreground/80 md:hidden"
              >
                <ChevronRight className="h-3.5 w-3.5" />
              </span>
            )}
          </div>

          <button
            type="button"
            onClick={resetFilters}
            className="inline-flex shrink-0 cursor-pointer items-center gap-1 whitespace-nowrap rounded-md px-2 py-0.5 text-xs font-medium text-muted-foreground transition-colors hover:bg-surface-2 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong"
          >
            <RotateCcw className="h-3 w-3" aria-hidden />
            <span>{t('filter.clearAll')}</span>
          </button>

          <span className="ml-auto hidden text-[11px] text-muted-foreground lg:inline">
            {t('filter.drillHint')}
          </span>
        </div>
      )}

      {/* Contextual Notices */}
      {compareActive && (
        <p className="mt-1.5 text-[11px] text-muted-foreground">
          {compareRule()} {t('filter.exportCurrent')}
        </p>
      )}
      {(query.project || query.session) && (
        <p className="mt-1.5 text-[11px] text-muted-foreground">{t('filter.retainedOnly')}</p>
      )}
      {(period?.approximate || previous?.period.approximate) && (
        <p className="mt-1.5 text-[11px] text-amber-700 dark:text-amber-400">{t('filter.approximate')}</p>
      )}
    </div>

    {/* Mobile Bottom Sheet Drawer (rendered outside the z-20 bar so z-50 stacks above MobileTopHeader/MobileBottomNav) */}
    {drawerOpen && (
      <div
        className="fixed inset-0 z-50 md:hidden"
        role="dialog"
        aria-modal="true"
        aria-labelledby={drawerTitleId}
      >
        <div
          className="fixed inset-0 bg-black/70 backdrop-blur-xs"
          onClick={() => setDrawerOpen(false)}
        />
        <div
          ref={drawerRef}
          tabIndex={-1}
          className="fixed inset-x-0 bottom-0 z-10 flex max-h-[85dvh] flex-col rounded-t-2xl border-t border-border bg-card text-card-foreground shadow-xl outline-none"
        >
          <div className="flex shrink-0 items-center justify-between border-b border-border/60 px-4 py-3.5">
            <h2 id={drawerTitleId} className="text-sm font-semibold">{t('filter.drawerTitle')}</h2>
            <button
              type="button"
              onClick={() => setDrawerOpen(false)}
              aria-label={t('common.close')}
              className="cursor-pointer rounded-md p-1 text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong"
            >
              <X className="h-4 w-4" aria-hidden />
            </button>
          </div>

          <div className="min-h-0 flex-1 space-y-2.5 overflow-y-auto overscroll-contain px-4 py-3">
            {showGroup && (
              <MobileDimensionSection
                title={t('filter.chip.group')}
                options={groupOptions}
                values={splitDimensionValues(drawerDraft.group)}
                onValuesChange={(vals) => setDrawerDraft((prev) => setDimensionValues(prev, 'group', vals))}
                {...multiCommonProps}
              />
            )}
            {showTag && (
              <MobileDimensionSection
                title={t('filter.chip.tag')}
                options={tagOptions}
                values={splitDimensionValues(drawerDraft.tag)}
                onValuesChange={(vals) => setDrawerDraft((prev) => setDimensionValues(prev, 'tag', vals))}
                {...multiCommonProps}
              />
            )}
            {showOwner && (
              <MobileDimensionSection
                title={t('filter.chip.owner')}
                options={memberOptions}
                values={splitDimensionValues(drawerDraft.owner)}
                onValuesChange={(vals) => setDrawerDraft((prev) => setDimensionValues(prev, 'owner', vals))}
                {...multiCommonProps}
              />
            )}
            <MobileDimensionSection
              title={t('filter.chip.device')}
              options={deviceOptions}
              values={splitDimensionValues(drawerDraft.device)}
              onValuesChange={(vals) => setDrawerDraft((prev) => setDimensionValues(prev, 'device', vals))}
              defaultExpanded
              {...multiCommonProps}
            />
            <MobileDimensionSection
              title={t('filter.chip.tool')}
              options={toolOptions}
              values={splitDimensionValues(drawerDraft.tool)}
              onValuesChange={(vals) => setDrawerDraft((prev) => setDimensionValues(prev, 'tool', vals))}
              defaultExpanded
              {...multiCommonProps}
            />
            <MobileDimensionSection
              title={t('filter.chip.model')}
              options={modelOptions}
              values={splitDimensionValues(drawerDraft.model)}
              onValuesChange={(vals) => setDrawerDraft((prev) => setDimensionValues(prev, 'model', vals))}
              defaultExpanded
              {...multiCommonProps}
            />
          </div>

          <div className="flex shrink-0 items-center gap-2 border-t border-border/60 bg-card px-4 py-3 pb-[max(1rem,env(safe-area-inset-bottom))]">
            <Button
              variant="outline"
              size="sm"
              onClick={() => setDrawerDraft((prev) => clearDimensions(prev))}
              disabled={
                !(
                  drawerDraft.group ||
                  drawerDraft.tag ||
                  drawerDraft.owner ||
                  drawerDraft.device ||
                  drawerDraft.tool ||
                  drawerDraft.model ||
                  drawerDraft.project ||
                  drawerDraft.session
                )
              }
              className="flex-1"
            >
              <RotateCcw className="h-3.5 w-3.5" aria-hidden />
              {t('filter.reset')}
            </Button>
            <Button
              variant="default"
              size="sm"
              onClick={() => {
                onChange(drawerDraft);
                setDrawerOpen(false);
              }}
              className="flex-1"
            >
              {t('filter.apply')}
            </Button>
          </div>
        </div>
      </div>
    )}
    </>
  );
}
