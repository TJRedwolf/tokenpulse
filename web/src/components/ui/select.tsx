import * as React from 'react';
import { Check, ChevronDown } from 'lucide-react';
import { cn } from '@/lib/utils';

export interface SelectOption {
  value: string;
  label: string;
}

export interface SelectProps
  extends Omit<React.ButtonHTMLAttributes<HTMLButtonElement>, 'onChange' | 'value'> {
  options: SelectOption[];
  value?: string;
  defaultValue?: string;
  onValueChange?: (value: string) => void;
  wrapperClassName?: string;
}

export const Select = React.forwardRef<HTMLButtonElement, SelectProps>(
  (
    {
      className,
      wrapperClassName,
      options,
      value,
      defaultValue,
      onValueChange,
      disabled,
      onClick,
      onKeyDown,
      ...props
    },
    ref
  ) => {
    const [uncontrolledValue, setUncontrolledValue] = React.useState(
      defaultValue ?? options[0]?.value ?? ''
    );
    const currentValue = value !== undefined ? value : uncontrolledValue;
    const [open, setOpen] = React.useState(false);
    const [activeIndex, setActiveIndex] = React.useState(-1);
    const rootRef = React.useRef<HTMLDivElement | null>(null);
    const triggerRef = React.useRef<HTMLButtonElement | null>(null);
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

    const selectedIndex = React.useMemo(
      () => options.findIndex((opt) => opt.value === currentValue),
      [options, currentValue]
    );
    const selectedOption = selectedIndex >= 0 ? options[selectedIndex] : options[0];

    React.useEffect(() => {
      if (!open) return;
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
    }, [open]);

    React.useEffect(() => {
      if (disabled && open) {
        setOpen(false);
      }
    }, [disabled, open]);

    const selectOption = (opt: SelectOption) => {
      if (value === undefined) {
        setUncontrolledValue(opt.value);
      }
      if (opt.value !== currentValue) {
        onValueChange?.(opt.value);
      }
      setOpen(false);
      triggerRef.current?.focus();
    };

    const openWithIndex = (idx: number) => {
      if (disabled || options.length === 0) return;
      setActiveIndex(Math.max(0, Math.min(options.length - 1, idx)));
      setOpen(true);
    };

    return (
      <div ref={rootRef} className={cn('relative inline-flex items-center', wrapperClassName)}>
        <button
          ref={setTriggerRef}
          type="button"
          role="combobox"
          aria-expanded={open}
          aria-haspopup="listbox"
          aria-controls={open ? listId : undefined}
          disabled={disabled}
          onClick={(e) => {
            onClick?.(e);
            if (e.defaultPrevented || disabled) return;
            if (open) {
              setOpen(false);
            } else {
              openWithIndex(selectedIndex >= 0 ? selectedIndex : 0);
            }
          }}
          onKeyDown={(e) => {
            onKeyDown?.(e);
            if (e.defaultPrevented || disabled) return;
            if (e.key === 'ArrowDown') {
              e.preventDefault();
              if (!open) {
                openWithIndex(selectedIndex >= 0 ? selectedIndex : 0);
              } else {
                setActiveIndex((prev) => (prev + 1) % Math.max(options.length, 1));
              }
            } else if (e.key === 'ArrowUp') {
              e.preventDefault();
              if (!open) {
                openWithIndex(selectedIndex >= 0 ? selectedIndex : options.length - 1);
              } else {
                setActiveIndex(
                  (prev) => (prev - 1 + Math.max(options.length, 1)) % Math.max(options.length, 1)
                );
              }
            } else if (e.key === 'Home' && open) {
              e.preventDefault();
              setActiveIndex(0);
            } else if (e.key === 'End' && open) {
              e.preventDefault();
              setActiveIndex(Math.max(0, options.length - 1));
            } else if ((e.key === 'Enter' || e.key === ' ') && open) {
              e.preventDefault();
              const target = options[activeIndex];
              if (target) selectOption(target);
            }
          }}
          className={cn(
            'flex h-8 w-full cursor-pointer items-center justify-between gap-1.5 rounded-md border border-border bg-transparent pl-2.5 pr-2 text-left text-xs font-medium text-foreground transition-colors hover:bg-muted/60 focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-border-strong disabled:cursor-not-allowed disabled:opacity-50',
            className
          )}
          {...props}
        >
          <span className="min-w-0 flex-1 truncate">{selectedOption?.label ?? ''}</span>
          <ChevronDown
            className={cn(
              'h-3.5 w-3.5 shrink-0 text-muted-foreground transition-transform duration-150',
              open && 'rotate-180'
            )}
            aria-hidden="true"
          />
        </button>

        {open && options.length > 0 && (
          <div
            id={listId}
            role="listbox"
            className="absolute left-0 top-full z-50 mt-1 max-h-60 min-w-full overflow-y-auto rounded-md border border-border bg-card p-1 text-card-foreground shadow-lg"
          >
            {options.map((opt, idx) => {
              const isSelected = opt.value === currentValue;
              const isActive = idx === activeIndex;
              return (
                <button
                  key={opt.value}
                  type="button"
                  role="option"
                  aria-selected={isSelected}
                  onMouseEnter={() => setActiveIndex(idx)}
                  onClick={() => selectOption(opt)}
                  className={cn(
                    'flex w-full cursor-pointer items-center justify-between gap-2 rounded px-2 py-1.5 text-left text-xs transition-colors outline-none',
                    isSelected
                      ? 'bg-muted/80 font-medium text-foreground'
                      : 'text-foreground/90 hover:bg-muted/60',
                    isActive && !isSelected && 'bg-muted/60'
                  )}
                >
                  <span className="min-w-0 flex-1 truncate">{opt.label}</span>
                  {isSelected && (
                    <Check className="h-3.5 w-3.5 shrink-0 text-emerald-600 dark:text-emerald-400" aria-hidden="true" />
                  )}
                </button>
              );
            })}
          </div>
        )}
      </div>
    );
  }
);
Select.displayName = 'Select';
