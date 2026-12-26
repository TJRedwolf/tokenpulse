import { cn } from '@/lib/utils';
import type { BreakdownMetric } from './helpers';

export interface MetricToggleProps {
  metric: BreakdownMetric;
  onChange: (next: BreakdownMetric) => void;
  tokensLabel: string;
  costLabel: string;
}

export function MetricToggle({
  metric,
  onChange,
  tokensLabel,
  costLabel,
}: MetricToggleProps) {
  return (
    <div className="inline-flex shrink-0 rounded-md border border-border bg-muted p-0.5 text-xs">
      <button
        type="button"
        aria-pressed={metric === 'tokens'}
        onClick={() => onChange('tokens')}
        className={cn(
          'rounded-sm px-2 py-0.5 font-medium transition-colors cursor-pointer',
          metric === 'tokens'
            ? 'bg-card font-semibold text-foreground shadow-xs ring-1 ring-border/70 dark:ring-white/10'
            : 'text-muted-foreground hover:text-foreground'
        )}
      >
        {tokensLabel}
      </button>
      <button
        type="button"
        aria-pressed={metric === 'cost'}
        onClick={() => onChange('cost')}
        className={cn(
          'rounded-sm px-2 py-0.5 font-medium transition-colors cursor-pointer',
          metric === 'cost'
            ? 'bg-card font-semibold text-foreground shadow-xs ring-1 ring-border/70 dark:ring-white/10'
            : 'text-muted-foreground hover:text-foreground'
        )}
      >
        {costLabel}
      </button>
    </div>
  );
}
