import * as React from 'react';
import { Bell, Server } from 'lucide-react';
import { scopeSvgIds, type SvgIconDef } from '@/lib/brandIcons';
import {
  CHANNEL_ICON_SVGS,
  OS_PLATFORM_ICON_SVGS,
  resolveChannelIconKey,
  resolveOsPlatformIconKey,
} from '@/lib/platformIconSvgs';
import { cn } from '@/lib/utils';

function InlinePlatformSvg({
  def,
  className,
}: {
  def: SvgIconDef;
  className?: string;
}) {
  const uid = React.useId();
  const html = React.useMemo(() => scopeSvgIds(def.body, uid), [def.body, uid]);
  return (
    <svg
      xmlns="http://www.w3.org/2000/svg"
      viewBox={def.viewBox}
      fill={def.fill ?? 'none'}
      fillRule={def.fillRule}
      aria-hidden="true"
      focusable="false"
      className={cn('h-4 w-4 shrink-0', className)}
      dangerouslySetInnerHTML={{ __html: html }}
    />
  );
}

export interface ChannelIconProps {
  type?: string | null;
  className?: string;
}

export function ChannelIcon({ type, className }: ChannelIconProps) {
  const key = resolveChannelIconKey(type);
  const def = key ? CHANNEL_ICON_SVGS[key] : null;
  if (!def) {
    return (
      <Bell
        aria-hidden="true"
        className={cn('h-4 w-4 shrink-0 text-muted-foreground', className)}
      />
    );
  }
  return <InlinePlatformSvg def={def} className={className} />;
}

export interface OsPlatformIconProps {
  os?: string | null;
  osDistro?: string | null;
  deployMode?: string | null;
  showDockerBadge?: boolean;
  className?: string;
}

export function OsPlatformIcon({
  os,
  osDistro,
  deployMode,
  showDockerBadge = false,
  className,
}: OsPlatformIconProps) {
  const key = resolveOsPlatformIconKey(os, deployMode, osDistro);
  const def = key ? OS_PLATFORM_ICON_SVGS[key] : null;
  const isDockerOverlay =
    showDockerBadge &&
    deployMode?.trim().toLowerCase() === 'docker' &&
    key !== 'docker';

  const mainGlyph = def ? (
    <InlinePlatformSvg def={def} className={cn('text-foreground/85', className)} />
  ) : (
    <Server
      aria-hidden="true"
      className={cn('h-4 w-4 shrink-0 text-foreground/80', className)}
    />
  );

  if (!isDockerOverlay) {
    return mainGlyph;
  }

  return (
    <span className="relative inline-flex shrink-0 items-center justify-center">
      {mainGlyph}
      <span
        aria-hidden="true"
        className="absolute -bottom-1.5 -right-1.5 flex h-3.5 w-3.5 items-center justify-center rounded-full border border-border bg-card shadow-2xs"
      >
        <InlinePlatformSvg def={OS_PLATFORM_ICON_SVGS.docker} className="h-2.5 w-2.5" />
      </span>
    </span>
  );
}
