import * as React from 'react';
import { Check, ChevronDown, Search, X } from 'lucide-react';
import { cn } from '@/lib/utils';

export interface MultiSelectOption {
  value: string;
  label: string;
}

export interface MultiSelectProps
  extends Omit<React.ButtonHTMLAttributes<HTMLButtonElement>, 'onChange' | 'value'> {
  options: MultiSelectOption[];
  values: string[];
  onValuesChange: (values: string[]) => void;
  placeholder: string;
  searchPlaceholder?: string;
  clearLabel?: string;
  emptyLabel?: string;
  maxSelected?: number;
  wrapperClassName?: string;
  dropdownAlign?: 'left' | 'right';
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
    const rootRef = React.useRef<HTMLDivElement | null>(null);
    const triggerRef = React.useRef<HTMLButtonElement | null>(null);
    const searchInputRef = React.useRef<HTMLInputElement | null>(null);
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

    const selectedSet = React.useMemo(() => new Set(values), [values]);
    const labelMap = React.useMemo(() => {
      const map = new Map<string, string>();
      for (const opt of options) {
        map.set(opt.value, opt.label);
      }
      return map;
    }, [options]);

    const showSearch = options.length > 6;
    const filteredOptions = React.useMemo(() => {
      const q = search.trim().toLowerCase();
      if (!q) return options;
      return options.filter(
        (opt) => opt.label.toLowerCase().includes(q) || opt.value.toLowerCase().includes(q)
      );
    }, [options, search]);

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
          setOpen(false);
        }
      };
      const onWindowKeyDown = (e: KeyboardEvent) => {
        if (e.key === 'Escape') {
          e.stopPropagation();
          setOpen(false);
          triggerRef.current?.focus();
        }
      };
      document.addEventListener('pointerdown', onPointerDown);
      window.addEventListener('keydown', onWindowKeyDown, true);
      return () => {
        document.removeEventListener('pointerdown', onPointerDown);
        window.removeEventListener('keydown', onWindowKeyDown, true);
      };
    }, [open, showSearch]);

    React.useEffect(() => {
      if (disabled && open) {
        setOpen(false);
      }
    }, [disabled, open]);

    const toggleOption = (val: string) => {
      if (selectedSet.has(val)) {
        onValuesChange(values.filter((v) => v !== val));
      } else if (values.length < maxSelected) {
        onValuesChange([...values, val]);
      }
    };

    const selectedLabels = values.map((v) => labelMap.get(v) ?? v);
    const summaryText = values.length === 0 ? placeholder : selectedLabels[0];
    const extraCount = values.length > 1 ? values.length - 1 : 0;

    return (
      <div ref={rootRef} className={cn('relative inline-flex items-center', wrapperClassName)}>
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
            setOpen((prev) => !prev);
          }}
          onKeyDown={(e) => {
            onKeyDown?.(e);
            if (e.defaultPrevented || disabled) return;
            if (e.key === 'ArrowDown') {
              e.preventDefault();
              if (!open) {
                setOpen(true);
                setActiveIndex(0);
              } else if (filteredOptions.length > 0) {
                setActiveIndex((prev) => (prev + 1) % filteredOptions.length);
              }
            } else if (e.key === 'ArrowUp') {
              e.preventDefault();
              if (!open) {
                setOpen(true);
                setActiveIndex(Math.max(0, filteredOptions.length - 1));
              } else if (filteredOptions.length > 0) {
                setActiveIndex((prev) => (prev - 1 + filteredOptions.length) % filteredOptions.length);
              }
            } else if ((e.key === 'Enter' || e.key === ' ') && open && !showSearch) {
              e.preventDefault();
              const target = filteredOptions[activeIndex];
              if (target) toggleOption(target.value);
            }
          }}
          className={cn(
            'flex h-8 w-full cursor-pointer items-center justify-between gap-1.5 rounded-md border border-border bg-transparent pl-2.5 pr-2 text-left text-xs font-medium text-foreground transition-colors hover:bg-muted/60 focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-border-strong disabled:cursor-not-allowed disabled:opacity-50',
            values.length > 0 && 'border-border-strong bg-muted/45',
            className
          )}
          {...props}
        >
          <span className="flex min-w-0 flex-1 items-center gap-1">
            <span className="min-w-0 truncate">{summaryText}</span>
            {extraCount > 0 && (
              <span className="shrink-0 rounded bg-card px-1 py-0.25 font-mono text-[10px] leading-tight text-foreground ring-1 ring-border/70 tabular-nums">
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

        {open && (
          <div
            className={cn(
              'absolute top-full z-50 mt-1 min-w-[210px] max-w-[280px] rounded-md border border-border bg-card p-1 text-card-foreground shadow-lg',
              wrapperClassName?.includes('w-full') ? 'left-0 right-0 max-w-none' : dropdownAlign === 'right' ? 'right-0' : 'left-0'
            )}
          >
            {showSearch && (
              <div className="relative mb-1 px-0.5 pt-0.5">
                <Search
                  className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground"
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
                    if (e.key === 'ArrowDown' && filteredOptions.length > 0) {
                      e.preventDefault();
                      setActiveIndex((prev) => (prev + 1) % filteredOptions.length);
                    } else if (e.key === 'ArrowUp' && filteredOptions.length > 0) {
                      e.preventDefault();
                      setActiveIndex((prev) => (prev - 1 + filteredOptions.length) % filteredOptions.length);
                    } else if (e.key === 'Enter' && activeIndex >= 0) {
                      const target = filteredOptions[activeIndex];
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

            {values.length > 0 && (
              <div className="mb-1 flex items-center justify-between border-b border-border/60 px-2 pb-1 pt-0.5 text-[11px] text-muted-foreground">
                <span className="font-mono tabular-nums">
                  {values.length}/{maxSelected}
                </span>
                <button
                  type="button"
                  onClick={() => onValuesChange([])}
                  className="cursor-pointer rounded px-1 text-[11px] font-medium text-muted-foreground hover:text-foreground focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-border-strong"
                >
                  {clearLabel}
                </button>
              </div>
            )}

            <div
              id={listId}
              role="listbox"
              aria-multiselectable="true"
              className="max-h-56 overflow-y-auto"
            >
              {filteredOptions.length === 0 ? (
                <div className="px-2 py-3 text-center text-xs text-muted-foreground">
                  {emptyLabel}
                </div>
              ) : (
                filteredOptions.map((opt, idx) => {
                  const isSelected = selectedSet.has(opt.value);
                  const isActive = idx === activeIndex;
                  const atLimit = !isSelected && values.length >= maxSelected;
                  return (
                    <button
                      key={opt.value}
                      type="button"
                      role="option"
                      aria-selected={isSelected}
                      disabled={atLimit}
                      onMouseEnter={() => setActiveIndex(idx)}
                      onClick={() => toggleOption(opt.value)}
                      className={cn(
                        'flex w-full cursor-pointer items-center gap-2 rounded px-2 py-1.5 text-left text-xs transition-colors outline-none disabled:cursor-not-allowed disabled:opacity-45',
                        isSelected
                          ? 'bg-muted/80 font-medium text-foreground'
                          : 'text-foreground/90 hover:bg-muted/60',
                        isActive && !isSelected && 'bg-muted/60'
                      )}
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
                      <span className="min-w-0 flex-1 truncate" title={opt.label}>
                        {opt.label}
                      </span>
                    </button>
                  );
                })
              )}
            </div>
          </div>
        )}
      </div>
    );
  }
);
MultiSelect.displayName = 'MultiSelect';
