import * as React from 'react';
import { Check, ChevronDown, Search, X } from 'lucide-react';
import type { MultiSelectOption } from '@/components/ui/multi-select';
import { CollapsibleSection } from '@/components/ui/smooth-height';

export interface MobileDimensionSectionProps {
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

export function MobileDimensionSection({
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
            className={`h-3.5 w-3.5 shrink-0 text-muted-foreground transition-transform duration-200 ease-[cubic-bezier(0.22,1,0.36,1)] ${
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
