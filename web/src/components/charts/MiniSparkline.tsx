import * as React from 'react';
import { cn } from '@/lib/utils';

export interface MiniSparklineProps {
  values: number[];
  color: string;
  height?: number;
  className?: string;
  ariaLabel?: string;
}

export function MiniSparkline({
  values,
  color,
  height = 34,
  className,
  ariaLabel,
}: MiniSparklineProps) {
  const gradId = React.useId().replace(/:/g, '');

  const normalized = React.useMemo(() => {
    if (!values || values.length === 0) return null;
    const finite = values.map((v) => (Number.isFinite(v) && v > 0 ? v : 0));
    const max = Math.max(...finite);
    const min = Math.min(...finite);
    if (max <= 0) {
      return { flat: true as const };
    }
    const width = 200;
    const topPad = 4;
    const bottomPad = 3;
    const span = max - min || max || 1;
    const pts = finite.map((v, i) => {
      const x = finite.length === 1 ? width : (i / (finite.length - 1)) * width;
      const y = height - bottomPad - ((v - min) / span) * (height - topPad - bottomPad);
      return [x, y] as const;
    });
    const linePath = pts
      .map(([x, y], i) => `${i === 0 ? 'M' : 'L'}${x.toFixed(1)} ${y.toFixed(1)}`)
      .join(' ');
    const areaPath = `${linePath} L${width} ${height} L0 ${height} Z`;
    const last = pts[pts.length - 1];
    return { flat: false as const, width, linePath, areaPath, last };
  }, [values, height]);

  if (!normalized) return null;

  return (
    <svg
      viewBox={`0 0 200 ${height}`}
      preserveAspectRatio="none"
      height={height}
      role={ariaLabel ? 'img' : undefined}
      aria-label={ariaLabel}
      aria-hidden={ariaLabel ? undefined : true}
      className={cn('block w-full overflow-visible', className)}
    >
      {normalized.flat ? (
        <line
          x1="0"
          y1={height - 3}
          x2="200"
          y2={height - 3}
          stroke={color}
          strokeOpacity="0.28"
          strokeWidth="1.2"
          vectorEffect="non-scaling-stroke"
        />
      ) : (
        <>
          <defs>
            <linearGradient id={gradId} x1="0" x2="0" y1="0" y2="1">
              <stop offset="0%" stopColor={color} stopOpacity="0.26" />
              <stop offset="100%" stopColor={color} stopOpacity="0" />
            </linearGradient>
          </defs>
          <path d={normalized.areaPath} fill={`url(#${gradId})`} />
          <path
            d={normalized.linePath}
            fill="none"
            stroke={color}
            strokeWidth="1.6"
            strokeLinejoin="round"
            strokeLinecap="round"
            vectorEffect="non-scaling-stroke"
          />
        </>
      )}
    </svg>
  );
}
