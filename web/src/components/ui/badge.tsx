import * as React from 'react';
import { cn } from '@/lib/utils';

export interface BadgeProps extends React.HTMLAttributes<HTMLSpanElement> {
  variant?: 'default' | 'secondary' | 'outline' | 'success' | 'warning' | 'destructive';
}

const variantClasses: Record<NonNullable<BadgeProps['variant']>, string> = {
  default: 'bg-primary/15 text-primary border-primary/25',
  secondary: 'bg-muted text-muted-foreground border-border',
  outline: 'border-border text-foreground bg-transparent',
  success: 'bg-emerald-500/15 text-emerald-600 dark:text-emerald-400 border-emerald-500/25',
  warning: 'bg-amber-500/15 text-amber-600 dark:text-amber-400 border-amber-500/25',
  destructive: 'bg-red-500/15 text-red-600 dark:text-red-400 border-red-500/25',
};

export function Badge({ className, variant = 'secondary', ...props }: BadgeProps) {
  return (
    <span
      className={cn(
        'inline-flex items-center gap-1 rounded-md border px-2 py-0.5 text-[11px] font-medium leading-tight whitespace-nowrap',
        variantClasses[variant],
        className
      )}
      {...props}
    />
  );
}
