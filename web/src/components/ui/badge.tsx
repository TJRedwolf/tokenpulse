import * as React from 'react';
import { cn } from '@/lib/utils';

export interface BadgeProps extends React.HTMLAttributes<HTMLSpanElement> {
  variant?: 'default' | 'secondary' | 'outline' | 'success' | 'warning' | 'destructive';
}

const variantClasses: Record<NonNullable<BadgeProps['variant']>, string> = {
  default: 'border-border bg-muted/60 text-foreground',
  secondary: 'border-border bg-transparent text-muted-foreground',
  outline: 'border-border bg-transparent text-muted-foreground',
  success: 'border-emerald-500/25 bg-emerald-500/10 text-emerald-600 dark:text-emerald-400',
  warning: 'border-amber-500/25 bg-amber-500/10 text-amber-600 dark:text-amber-400',
  destructive: 'border-red-500/25 bg-red-500/10 text-red-600 dark:text-red-400',
};

export function Badge({ className, variant = 'secondary', ...props }: BadgeProps) {
  return (
    <span
      className={cn(
        'inline-flex items-center gap-1 rounded border px-1.5 py-0.5 text-[11px] font-medium leading-tight whitespace-nowrap',
        variantClasses[variant],
        className
      )}
      {...props}
    />
  );
}
