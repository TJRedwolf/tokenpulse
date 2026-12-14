import * as React from 'react';
import { cn } from '@/lib/utils';

export function BrandLogo({ className, ...props }: React.SVGProps<SVGSVGElement>) {
  return (
    <svg
      viewBox="0 0 24 24"
      fill="none"
      xmlns="http://www.w3.org/2000/svg"
      aria-hidden="true"
      className={cn('h-5 w-5 shrink-0', className)}
      {...props}
    >
      <rect
        x="2"
        y="2"
        width="20"
        height="20"
        rx="5.5"
        className="fill-zinc-950 stroke-zinc-950 dark:fill-zinc-900 dark:stroke-zinc-700"
        strokeWidth="1.25"
      />
      <path
        d="M5.5 12.5H8.5L10.6 7.8L13.4 16.2L15.4 12.5H18.5"
        stroke="#10b981"
        strokeWidth="2.1"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
      <circle cx="10.6" cy="7.8" r="1.25" fill="#6ee7b7" />
    </svg>
  );
}
