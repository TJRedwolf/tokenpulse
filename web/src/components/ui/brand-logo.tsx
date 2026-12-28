import * as React from 'react';
import { cn } from '@/lib/utils';

export function BrandLogo({ className, ...props }: React.SVGProps<SVGSVGElement>) {
  const uid = React.useId().replace(/:/g, '');
  const bgId = `tp-bg-${uid}`;
  const rimId = `tp-rim-${uid}`;
  const glowId = `tp-glow-${uid}`;
  const topId = `tp-top-${uid}`;
  const botId = `tp-bot-${uid}`;
  const shapeId = `tp-shape-${uid}`;
  const cutId = `tp-cut-${uid}`;

  return (
    <svg
      viewBox="0 0 64 64"
      fill="none"
      xmlns="http://www.w3.org/2000/svg"
      aria-hidden="true"
      className={cn('h-5 w-5 shrink-0', className)}
      {...props}
    >
      <defs>
        <radialGradient id={bgId} cx="34%" cy="26%" r="74%">
          <stop offset="0%" stopColor="#11272b" />
          <stop offset="58%" stopColor="#091216" />
          <stop offset="100%" stopColor="#05090c" />
        </radialGradient>
        <linearGradient id={rimId} x1="8" y1="8" x2="56" y2="56" gradientUnits="userSpaceOnUse">
          <stop offset="0%" stopColor="#6ee7b7" />
          <stop offset="50%" stopColor="#10b981" />
          <stop offset="100%" stopColor="#22d3ee" />
        </linearGradient>
        <radialGradient id={glowId} cx="50%" cy="50%" r="50%">
          <stop offset="0%" stopColor="#14b8a6" stopOpacity="0.34" />
          <stop offset="100%" stopColor="#091216" stopOpacity="0" />
        </radialGradient>
        <linearGradient id={topId} x1="14" y1="12" x2="50" y2="36" gradientUnits="userSpaceOnUse">
          <stop offset="0%" stopColor="#6ee7b7" />
          <stop offset="52%" stopColor="#10b981" />
          <stop offset="100%" stopColor="#059669" />
        </linearGradient>
        <linearGradient id={botId} x1="14" y1="30" x2="50" y2="52" gradientUnits="userSpaceOnUse">
          <stop offset="0%" stopColor="#67e8f9" />
          <stop offset="55%" stopColor="#06b6d4" />
          <stop offset="100%" stopColor="#0284c7" />
        </linearGradient>
        <clipPath id={shapeId}>
          <path d="M29.4 13Q32 11.5 34.6 13L46.9 20.1Q49.5 21.6 49.5 24.6V39.4Q49.5 42.4 46.9 43.9L34.6 51Q32 52.5 29.4 51L17.1 43.9Q14.5 42.4 14.5 39.4V24.6Q14.5 21.6 17.1 20.1Z" />
        </clipPath>
        <mask id={cutId} maskUnits="userSpaceOnUse" x="0" y="0" width="64" height="64">
          <rect x="0" y="0" width="64" height="64" fill="#ffffff" />
          <path
            d="M8 32H19.5L25.5 20.5L35 43.5L40.5 32H56"
            stroke="#000000"
            strokeWidth="5.0"
            strokeLinecap="round"
            strokeLinejoin="round"
          />
        </mask>
      </defs>
      <circle cx="32" cy="32" r="29.5" fill={`url(#${bgId})`} />
      <circle cx="32" cy="32" r="28.6" stroke={`url(#${rimId})`} strokeWidth="1.8" />
      <circle cx="32" cy="32" r="22" fill={`url(#${glowId})`} />
      <g mask={`url(#${cutId})`}>
        <g clipPath={`url(#${shapeId})`}>
          <path d="M8 8H56V32H40.5L35 43.5L25.5 20.5L19.5 32H8Z" fill={`url(#${topId})`} />
          <path d="M8 32H19.5L25.5 20.5L35 43.5L40.5 32H56V56H8Z" fill={`url(#${botId})`} />
        </g>
      </g>
    </svg>
  );
}
