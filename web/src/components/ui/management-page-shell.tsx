import * as React from 'react';
import { cn } from '@/lib/utils';

export interface ManagementPageShellProps {
  title: string;
  description?: string;
  actions?: React.ReactNode;
  children: React.ReactNode;
  className?: string;
}

export function ManagementPageShell({
  title,
  description,
  actions,
  children,
  className,
}: ManagementPageShellProps) {
  return (
    <div className={cn('space-y-5', className)}>
      <header className="sticky top-0 z-20 -mx-4 border-b border-border bg-background/88 px-4 py-3.5 backdrop-blur-md sm:-mx-7 sm:px-7">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="min-w-0">
            <h1 className="truncate text-lg font-semibold tracking-tight text-foreground">
              {title}
            </h1>
            {description && (
              <p className="mt-0.5 text-xs leading-relaxed text-muted-foreground">
                {description}
              </p>
            )}
          </div>
          {actions && <div className="flex shrink-0 flex-wrap items-center gap-2">{actions}</div>}
        </div>
      </header>
      <div className="space-y-5">{children}</div>
    </div>
  );
}
