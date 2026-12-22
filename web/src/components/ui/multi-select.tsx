import * as React from 'react';
import { Check, ChevronDown, Search, X } from 'lucide-react';
import { cn } from '@/lib/utils';

export interface MultiSelectOption {
  value: string;
  label: string;
  icon?: React.ReactNode;
}

export interface MultiSelectProps
  extends Omit<React.ButtonHTMLAttributes<HTMLButtonElement>, 'onChange' | 'value'> {
  options: MultiSelectOption[];
  values: string[];
  onValuesChange: (values: string[]) => void;
  placeholder: string;
  searchPlaceholder?: string;
  clearLabel?: string;
  selectAllLabel?: string;
  onlyLabel?: string;
  applyLabel?: string;
  emptyLabel?: string;
  maxSelected?: number;
  wrapperClassName?: string;
  dropdownAlign?: 'left' | 'right';
}

function sameSelection(a: string[], b: string[]): boolean {
  if (a.length !== b.length) return false;
  const setA = new Set(a);
  return b.every((v) => setA.has(v));
}

export const MultiSelect = React.forwardRef<HTMLButtonElement, MultiSelectProps>(
  (
    {
      className,
      wrapperClassName,
      options,
      values,
      onValuesChange,
      placeholder,
      searchPlaceholder = 'Search...',
      clearLabel = 'Clear',
      selectAllLabel = 'Select all',
      onlyLabel = 'Only',
      applyLabel = 'Apply',
      emptyLabel = 'No matches',
      maxSelected = 16,
      dropdownAlign = 'left',
      disabled,
      onClick,
      onKeyDown,
      ...props
    },
    ref
  ) => {
    const [open, setOpen] = React.useState(false);
    const [search, setSearch] = React.useState('');
    const [activeIndex, setActiveIndex] = React.useState(-1);
    const [draftValues, setDraftValues] = React.useState<string[]>(values);
    const [pinnedAtOpen, setPinnedAtOpen] = React.useState<Set<string>>(() => new Set());

    const rootRef = React.useRef<HTMLDivElement | null>(null);
    const triggerRef = React.useRef<HTMLButtonElement | null>(null);
    const searchInputRef = React.useRef<HTMLInputElement | null>(null);
    const draftRef = React.useRef<string[]>(values);
    const valuesRef = React.useRef<string[]>(values);
    const onValuesChangeRef = React.useRef(onValuesChange);
    draftRef.current = draftValues;
    valuesRef.current = values;
    onValuesChangeRef.current = onValuesChange;

    const listId = React.useId();

    const setTriggerRef = React.useCallback(
      (node: HTMLButtonElement | null) => {
        triggerRef.current = node;
        if (typeof ref === 'function') {
          ref(node);
        } else if (ref) {
          ref.current = node;
        }
      },
      [ref]
    );

    const openDropdown = React.useCallback(() => {
      setDraftValues(valuesRef.current);
      draftRef.current = valuesRef.current;
      setPinnedAtOpen(new Set(valuesRef.current));
      setOpen(true);
    }, []);

    const commitAndClose = React.useCallback(() => {
      setOpen(false);
      if (!sameSelection(draftRef.current, valuesRef.current)) {
        onValuesChangeRef.current(draftRef.current);
      }
    }, []);

    const cancelAndClose = React.useCallback(() => {
      setOpen(false);
      setDraftValues(valuesRef.current);
      draftRef.current = valuesRef.current;
    }, []);

    React.useEffect(() => {
      if (!open) {
        setDraftValues(values);
      }
    }, [values, open]);

    const draftSet = React.useMemo(() => new Set(draftValues), [draftValues]);
    const labelMap = React.useMemo(() => {
      const map = new Map<string, string>();
      for (const opt of options) {
        map.set(opt.value, opt.label);
      }
      return map;
    }, [options]);

    const showSearch = options.length > 5;
    const orderedOptions = React.useMemo(() => {
      const q = search.trim().toLowerCase();
      const matched = q
        ? options.filter(
            (opt) => opt.label.toLowerCase().includes(q) || opt.value.toLowerCase().includes(q)
          )
        : options;
      if (pinnedAtOpen.size === 0) return matched;
      const pinned: MultiSelectOption[] = [];
      const rest: MultiSelectOption[] = [];
      for (const opt of matched) {
        if (pinnedAtOpen.has(opt.value)) pinned.push(opt);
        else rest.push(opt);
      }
      return [...pinned, ...rest];
    }, [options, search, pinnedAtOpen]);

    React.useEffect(() => {
      if (!open) {
        setSearch('');
        setActiveIndex(-1);
        return;
      }
      if (showSearch) {
        window.requestAnimationFrame(() => searchInputRef.current?.focus());
      }
      const onPointerDown = (e: PointerEvent) => {
        if (rootRef.current && !rootRef.current.contains(e.target as Node)) {
          commitAndClose();
        }
      };
      const onWindowKeyDown = (e: KeyboardEvent) => {
        if (e.key === 'Escape') {
          e.stopPropagation();
          cancelAndClose();
          triggerRef.current?.focus();
        }
      };
      document.addEventListener('pointerdown', onPointerDown);
      window.addEventListener('keydown', onWindowKeyDown, true);
      return () => {
        document.removeEventListener('pointerdown', onPointerDown);
        window.removeEventListener('keydown', onWindowKeyDown, true);
      };
    }, [open, showSearch, commitAndClose, cancelAndClose]);

    React.useEffect(() => {
      if (disabled && open) {
        cancelAndClose();
      }
    }, [disabled, open, cancelAndClose]);

    const toggleOption = (val: string) => {
      setDraftValues((prev) => {
        const next = prev.includes(val)
          ? prev.filter((v) => v !== val)
          : prev.length < maxSelected
            ? [...prev, val]
            : prev;
        draftRef.current = next;
        return next;
      });
    };

    const selectOnlyOption = (val: string) => {
      const next = [val];
      draftRef.current = next;
      setDraftValues(next);
      setOpen(false);
      if (!sameSelection(next, valuesRef.current)) {
        onValuesChangeRef.current(next);
      }
    };

    const selectAllFiltered = () => {
      setDraftValues((prev) => {
        const next = [...prev];
        const set = new Set(prev);
        for (const opt of orderedOptions) {
          if (!set.has(opt.value) && next.length < maxSelected) {
            next.push(opt.value);
            set.add(opt.value);
          }
        }
        draftRef.current = next;
        return next;
      });
    };

    const clearDraft = () => {
      draftRef.current = [];
      setDraftValues([]);
    };

    const hasDraftChanges = open && !sameSelection(draftValues, values);
    const activeValues = open ? draftValues : values;
    const selectedLabels = activeValues.map((v) => labelMap.get(v) ?? v);
    const firstSelectedOption =
      activeValues.length > 0 ? options.find((opt) => opt.value === activeValues[0]) : undefined;
    const summaryText = activeValues.length === 0 ? placeholder : selectedLabels[0];
    const extraCount = activeValues.length > 1 ? activeValues.length - 1 : 0;
    const canSelectMoreFiltered = orderedOptions.some(
      (opt) => !draftSet.has(opt.value) && draftValues.length < maxSelected
    );

    return (
      <div ref={rootRef} className={cn('relative inline-flex items-center', wrapperClassName)}>
        <div
          className={cn(
            'flex h-8 w-full items-center rounded-md border border-border bg-transparent transition-colors focus-within:ring-1 focus-within:ring-border-strong hover:bg-muted/60',
            activeValues.length > 0 && 'border-emerald-500/45 bg-emerald-500/5 hover:bg-emerald-500/10',
            disabled && 'pointer-events-none opacity-50'
          )}
        >
          <button
            ref={setTriggerRef}
            type="button"
            role="combobox"
            aria-expanded={open}
            aria-haspopup="listbox"
            aria-controls={open ? listId : undefined}
            title={selectedLabels.length > 0 ? selectedLabels.join(', ') : placeholder}
            disabled={disabled}
            onClick={(e) => {
              onClick?.(e);
              if (e.defaultPrevented || disabled) return;
              if (open) commitAndClose();
              else openDropdown();
            }}
            onKeyDown={(e) => {
              onKeyDown?.(e);
              if (e.defaultPrevented || disabled) return;
              if (e.key === 'ArrowDown') {
                e.preventDefault();
                if (!open) {
                  openDropdown();
                  setActiveIndex(0);
                } else if (orderedOptions.length > 0) {
                  setActiveIndex((prev) => (prev + 1) % orderedOptions.length);
                }
              } else if (e.key === 'ArrowUp') {
                e.preventDefault();
                if (!open) {
                  openDropdown();
                  setActiveIndex(Math.max(0, orderedOptions.length - 1));
                } else if (orderedOptions.length > 0) {
                  setActiveIndex(
                    (prev) => (prev - 1 + orderedOptions.length) % orderedOptions.length
                  );
                }
              } else if ((e.key === 'Enter' || e.key === ' ') && open && !showSearch) {
                e.preventDefault();
                const target = orderedOptions[activeIndex];
                if (target) toggleOption(target.value);
              }
            }}
            className={cn(
              'flex h-full min-w-0 flex-1 cursor-pointer items-center justify-between gap-1.5 pl-2.5 pr-1.5 text-left text-xs font-medium text-foreground focus-visible:outline-none',
              values.length === 0 && 'pr-2',
              className
            )}
            {...props}
          >
            <span className="flex min-w-0 flex-1 items-center gap-1.5">
              {firstSelectedOption?.icon}
              <span className="min-w-0 truncate">{summaryText}</span>
              {extraCount > 0 && (
                <span className="shrink-0 rounded bg-emerald-500/15 px-1 py-0.25 font-mono text-[10px] leading-tight text-emerald-700 tabular-nums dark:text-emerald-400">
                  +{extraCount}
                </span>
              )}
            </span>
            <ChevronDown
              className={cn(
                'h-3.5 w-3.5 shrink-0 text-muted-foreground transition-transform duration-150',
                open && 'rotate-180'
              )}
              aria-hidden="true"
            />
          </button>

          {values.length > 0 && !open && (
            <button
              type="button"
              aria-label={`${clearLabel} ${placeholder}`}
              title={clearLabel}
              onClick={() => onValuesChange([])}
              className="mr-1 flex h-5 w-5 shrink-0 cursor-pointer items-center justify-center rounded text-muted-foreground transition-colors hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-border-strong"
            >
              <X className="h-3 w-3" aria-hidden="true" />
            </button>
          )}
        </div>

        {open && (
          <div
            className={cn(
              'absolute top-full z-50 mt-1 min-w-[240px] max-w-[320px] rounded-md border border-border bg-card p-1.5 text-card-foreground shadow-lg',
              wrapperClassName?.includes('w-full')
                ? 'left-0 right-0 max-w-none'
                : dropdownAlign === 'right'
                  ? 'right-0'
                  : 'left-0'
            )}
          >
            {showSearch && (
              <div className="relative mb-1.5">
                <Search
                  className="pointer-events-none absolute left-2 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground"
                  aria-hidden="true"
                />
                <input
                  ref={searchInputRef}
                  type="text"
                  value={search}
                  onChange={(e) => {
                    setSearch(e.target.value);
                    setActiveIndex(0);
                  }}
                  onKeyDown={(e) => {
                    if (e.key === 'ArrowDown' && orderedOptions.length > 0) {
                      e.preventDefault();
                      setActiveIndex((prev) => (prev + 1) % orderedOptions.length);
                    } else if (e.key === 'ArrowUp' && orderedOptions.length > 0) {
                      e.preventDefault();
                      setActiveIndex(
                        (prev) => (prev - 1 + orderedOptions.length) % orderedOptions.length
                      );
                    } else if (e.key === 'Enter' && activeIndex >= 0) {
                      const target = orderedOptions[activeIndex];
                      if (target) {
                        e.preventDefault();
                        toggleOption(target.value);
                      }
                    }
                  }}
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
            )}

            <div className="mb-1 flex items-center justify-between gap-2 border-b border-border/60 px-1.5 pb-1 text-[11px] text-muted-foreground">
              <span className="font-mono tabular-nums">
                {draftValues.length}/{maxSelected}
              </span>
              <div className="flex items-center gap-2">
                {canSelectMoreFiltered && (
                  <button
                    type="button"
                    onClick={selectAllFiltered}
                    className="cursor-pointer rounded px-1 font-medium text-muted-foreground hover:text-foreground focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-border-strong"
                  >
                    {selectAllLabel}
                  </button>
                )}
                {draftValues.length > 0 && (
                  <button
                    type="button"
                    onClick={clearDraft}
                    className="cursor-pointer rounded px-1 font-medium text-muted-foreground hover:text-foreground focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-border-strong"
                  >
                    {clearLabel}
                  </button>
                )}
              </div>
            </div>

            <div
              id={listId}
              role="listbox"
              aria-multiselectable="true"
              className="max-h-60 space-y-0.5 overflow-y-auto"
            >
              {orderedOptions.length === 0 ? (
                <div className="px-2 py-3 text-center text-xs text-muted-foreground">
                  {emptyLabel}
                </div>
              ) : (
                orderedOptions.map((opt, idx) => {
                  const isSelected = draftSet.has(opt.value);
                  const isActive = idx === activeIndex;
                  const atLimit = !isSelected && draftValues.length >= maxSelected;
                  return (
                    <div
                      key={opt.value}
                      onMouseEnter={() => setActiveIndex(idx)}
                      className={cn(
                        'group/opt flex items-center gap-1 rounded border border-transparent transition-colors',
                        isSelected
                          ? 'border-emerald-500/35 bg-emerald-500/10'
                          : isActive
                            ? 'bg-muted/60'
                            : 'hover:bg-muted/60'
                      )}
                    >
                      <button
                        type="button"
                        role="option"
                        aria-selected={isSelected}
                        disabled={atLimit}
                        onClick={() => toggleOption(opt.value)}
                        className="flex min-w-0 flex-1 cursor-pointer items-center gap-2 px-2 py-1.5 text-left text-xs text-foreground outline-none disabled:cursor-not-allowed disabled:opacity-45"
                      >
                        <span
                          className={cn(
                            'flex h-3.5 w-3.5 shrink-0 items-center justify-center rounded-[3px] border transition-colors',
                            isSelected
                              ? 'border-emerald-600 bg-emerald-600 text-white dark:border-emerald-500 dark:bg-emerald-500'
                              : 'border-border-strong bg-background'
                          )}
                          aria-hidden="true"
                        >
                          {isSelected && <Check className="h-2.5 w-2.5 stroke-[3]" />}
                        </span>
                        {opt.icon}
                        <span
                          className={cn('min-w-0 flex-1 truncate', isSelected && 'font-medium')}
                          title={opt.label}
                        >
                          {opt.label}
                        </span>
                      </button>

                      {orderedOptions.length > 1 && (
                        <button
                          type="button"
                          onClick={() => selectOnlyOption(opt.value)}
                          className="mr-1 shrink-0 cursor-pointer rounded px-1.5 py-0.5 text-[10px] font-medium text-muted-foreground opacity-0 transition-opacity hover:bg-card hover:text-foreground focus-visible:opacity-100 group-hover/opt:opacity-100"
                        >
                          {onlyLabel}
                        </button>
                      )}
                    </div>
                  );
                })
              )}
            </div>

            <div className="mt-1.5 flex items-center justify-end gap-1.5 border-t border-border/60 pt-1.5">
              <button
                type="button"
                onClick={commitAndClose}
                className={cn(
                  'cursor-pointer rounded px-2.5 py-1 text-[11px] font-medium transition-colors focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-border-strong',
                  hasDraftChanges
                    ? 'bg-emerald-600 text-white hover:bg-emerald-500 dark:bg-emerald-500 dark:text-zinc-950 dark:hover:bg-emerald-400'
                    : 'bg-muted text-foreground hover:bg-muted/80'
                )}
              >
                {applyLabel}
              </button>
            </div>
          </div>
        )}
      </div>
    );
  }
);
MultiSelect.displayName = 'MultiSelect';
