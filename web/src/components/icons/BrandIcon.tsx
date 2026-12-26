import * as React from 'react';
import { Cpu, Terminal } from 'lucide-react';
import {
  resolveModelIconKey,
  resolveToolIconKey,
  scopeSvgIds,
  type SvgIconDef,
} from '@/lib/brandIcons';
import { MODEL_ICON_SVGS, TOOL_ICON_SVGS } from '@/lib/brandIconSvgs';
import { cn } from '@/lib/utils';

function InlineSvgGlyph({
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
      className={cn('h-3.5 w-3.5 shrink-0', className)}
      dangerouslySetInnerHTML={{ __html: html }}
    />
  );
}

export interface ModelIconProps {
  model?: string | null;
  family?: string | null;
  className?: string;
  showFallback?: boolean;
}

export function ModelIcon({
  model,
  family,
  className,
  showFallback = true,
}: ModelIconProps) {
  const key = resolveModelIconKey(model) ?? resolveModelIconKey(family);
  const def =
    key && Object.prototype.hasOwnProperty.call(MODEL_ICON_SVGS, key)
      ? MODEL_ICON_SVGS[key]
      : null;
  if (!def) {
    if (!showFallback) return null;
    return (
      <Cpu
        aria-hidden="true"
        className={cn('h-3.5 w-3.5 shrink-0 text-muted-foreground', className)}
      />
    );
  }
  return <InlineSvgGlyph def={def} className={className} />;
}

export interface ToolIconProps {
  tool?: string | null;
  className?: string;
  showFallback?: boolean;
}

export function ToolIcon({
  tool,
  className,
  showFallback = true,
}: ToolIconProps) {
  const key = resolveToolIconKey(tool);
  const def =
    key && Object.prototype.hasOwnProperty.call(TOOL_ICON_SVGS, key)
      ? TOOL_ICON_SVGS[key]
      : null;
  if (!def) {
    if (!showFallback) return null;
    return (
      <Terminal
        aria-hidden="true"
        className={cn('h-3.5 w-3.5 shrink-0 text-muted-foreground', className)}
      />
    );
  }
  return <InlineSvgGlyph def={def} className={className} />;
}
