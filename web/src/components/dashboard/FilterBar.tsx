import * as React from 'react';
import {
  ChevronDown,
  ChevronRight,
  Coins,
  Download,
  FileJson,
  FileSpreadsheet,
  Filter,
  GitCompareArrows,
  RefreshCw,
} from 'lucide-react';
import { Button } from '@/components/ui/button';
import { MultiSelect } from '@/components/ui/multi-select';
import { useI18n } from '@/contexts/I18nContext';
import {
  MAX_MULTI_FILTER_ITEMS,
  ROLLING_RANGES,
  browserTimeZone,
  clearDimensions,
  formatPeriod,
  queryInZone,
  setDimensionValues,
  splitDimensionValues,
  splitGroupValues,
  withPreset,
  zonedDate,
} from '@/lib/analyticsQuery';
import type { AnalyticsPeriod, AnalyticsPrevious, AnalyticsQuery, FilterOptions } from '@/types/api';
import { ActiveFilterChips, buildActiveFilterChips } from './filter-bar/ActiveFilterChips';
import { DatePicker } from './filter-bar/DatePicker';
import { buildFilterDimensions } from './filter-bar/filterBarOptions';
import { MobileFilterDrawer } from './filter-bar/MobileFilterDrawer';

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
  const popoverRef = React.useRef<HTMLDivElement | null>(null);
  const exportRef = React.useRef<HTMLDivElement | null>(null);
  const rangeStripRef = React.useRef<HTMLDivElement | null>(null);

  const updateRangeScrollCue = React.useCallback(() => {
    const el = rangeStripRef.current;
    if (!el) return;
    setRangeCanScrollRight(el.scrollWidth - el.clientWidth - el.scrollLeft > 2);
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

  const selectedGroups = React.useMemo(() => splitGroupValues(query.group), [query.group]);
  const selectedTags = React.useMemo(() => splitDimensionValues(query.tag), [query.tag]);
  const selectedOwners = React.useMemo(() => splitDimensionValues(query.owner), [query.owner]);
  const selectedDevices = React.useMemo(() => splitDimensionValues(query.device), [query.device]);
  const selectedTools = React.useMemo(() => splitDimensionValues(query.tool), [query.tool]);
  const selectedModels = React.useMemo(() => splitDimensionValues(query.model), [query.model]);

  const {
    ownerMap,
    deviceNameMap,
    deviceMap,
    showGroup,
    showTag,
    showOwner,
    hasExtraDimensions,
    groupOptions,
    tagOptions,
    memberOptions,
    deviceOptions,
    toolOptions,
    modelOptions,
  } = buildFilterDimensions({
    filters,
    selectedGroups,
    selectedTags,
    selectedOwners,
    selectedDevices,
    selectedTools,
    selectedModels,
  });

  const activeChips = buildActiveFilterChips({
    query,
    selection,
    selectedGroups,
    selectedTags,
    selectedOwners,
    selectedDevices,
    selectedTools,
    selectedModels,
    ownerMap,
    deviceNameMap,
    deviceMap,
    projectAliases,
    onChange,
    t,
  });

  const activeSubFilterCount = activeChips.length;
  const hasActiveSubFilters = activeSubFilterCount > 0;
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

  const handleCloseDrawer = React.useCallback(() => {
    setDrawerOpen(false);
  }, []);

  const multiCommonProps = {
    searchPlaceholder: t('filter.search'),
    clearLabel: t('filter.clear'),
    selectAllLabel: t('filter.selectAll'),
    onlyLabel: t('filter.only'),
    applyLabel: t('filter.apply'),
    emptyLabel: t('filter.noMatches'),
    maxSelected: MAX_MULTI_FILTER_ITEMS,
  };

  const hasMeta = Boolean(period?.from || previous || query.tz);

  return (
    <>
      <div className="relative z-20 -mx-4 border-b border-border bg-background/88 px-4 py-2.5 backdrop-blur-md sm:-mx-7 sm:px-7 md:sticky md:top-0 md:py-3">
        {/* Row 1: Page Title & Period Meta + Unified Command Controls */}
        <div className="flex flex-col gap-2.5 xl:flex-row xl:items-center xl:justify-between xl:gap-4">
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
                    <MultiSelect
                      {...multiCommonProps}
                      aria-label={t('filter.deviceAria')}
                      placeholder={t('filter.allDevices')}
                      values={selectedDevices}
                      onValuesChange={(vals) => onChange(setDimensionValues(selection, 'device', vals))}
                      options={deviceOptions}
                      wrapperClassName="w-full"
                    />
                    <MultiSelect
                      {...multiCommonProps}
                      aria-label={t('filter.toolAria')}
                      placeholder={t('filter.allTools')}
                      values={selectedTools}
                      onValuesChange={(vals) => onChange(setDimensionValues(selection, 'tool', vals))}
                      options={toolOptions}
                      wrapperClassName="w-full"
                    />
                    <MultiSelect
                      {...multiCommonProps}
                      aria-label={t('filter.modelAria')}
                      placeholder={t('filter.allModels')}
                      values={selectedModels}
                      onValuesChange={(vals) => onChange(setDimensionValues(selection, 'model', vals))}
                      options={modelOptions}
                      dropdownAlign="left"
                      wrapperClassName="w-full"
                    />
                    {hasExtraDimensions && (
                      <div className="space-y-2.5 border-t border-border/70 pt-2.5">
                        {showGroup && (
                          <MultiSelect
                            {...multiCommonProps}
                            aria-label={t('filter.groupAria')}
                            placeholder={t('filter.allGroups')}
                            values={selectedGroups}
                            onValuesChange={(vals) => onChange(setDimensionValues(selection, 'group', vals))}
                            options={groupOptions}
                            wrapperClassName="w-full"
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
                            wrapperClassName="w-full"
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
                            wrapperClassName="w-full"
                          />
                        )}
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
                      <FileSpreadsheet className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
                      <span>{t('export.csv')}</span>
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
                      <FileJson className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
                      <span>{t('export.json')}</span>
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

        {/* Row 2: Active Filter Chips */}
        <ActiveFilterChips chips={activeChips} onReset={resetFilters} />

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
      <MobileFilterDrawer
        open={drawerOpen}
        onClose={handleCloseDrawer}
        draft={drawerDraft}
        onDraftChange={setDrawerDraft}
        onApply={onChange}
        showGroup={showGroup}
        showTag={showTag}
        showOwner={showOwner}
        groupOptions={groupOptions}
        tagOptions={tagOptions}
        memberOptions={memberOptions}
        deviceOptions={deviceOptions}
        toolOptions={toolOptions}
        modelOptions={modelOptions}
        searchPlaceholder={multiCommonProps.searchPlaceholder}
        clearLabel={multiCommonProps.clearLabel}
        selectAllLabel={multiCommonProps.selectAllLabel}
        emptyLabel={multiCommonProps.emptyLabel}
        maxSelected={multiCommonProps.maxSelected}
      />
    </>
  );
}
