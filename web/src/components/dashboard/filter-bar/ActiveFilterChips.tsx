import * as React from 'react';
import {
  ChevronRight,
  Folder,
  FolderGit2,
  MessageSquare,
  RotateCcw,
  Tag,
  User,
  X,
} from 'lucide-react';
import { ModelIcon, ToolIcon } from '@/components/icons/BrandIcon';
import { OsPlatformIcon } from '@/components/icons/PlatformIcon';
import { useI18n, type TranslationKey } from '@/contexts/I18nContext';
import {
  setDimensionValues,
  splitDimensionValues,
  withDimension,
  type MultiDimensionKey,
} from '@/lib/analyticsQuery';
import { resolveProjectFilterLabel } from '@/lib/projectAliases';
import type { AnalyticsQuery, DeviceSummary } from '@/types/api';

export type FilterChipKey =
  | 'group'
  | 'tag'
  | 'owner'
  | 'device'
  | 'tool'
  | 'model'
  | 'project'
  | 'session';

export interface FilterChip {
  id: string;
  key: FilterChipKey;
  prefix?: string;
  icon?: React.ReactNode;
  valueLabel: string;
  ariaLabel: string;
  onRemove: () => void;
}

interface BuildActiveFilterChipsParams {
  query: AnalyticsQuery;
  selection: AnalyticsQuery;
  selectedGroups: string[];
  selectedTags: string[];
  selectedOwners: string[];
  selectedDevices: string[];
  selectedTools: string[];
  selectedModels: string[];
  ownerMap: Map<string, string>;
  deviceNameMap: Map<string, string>;
  deviceMap?: Map<string, DeviceSummary>;
  projectAliases?: Record<string, string>;
  onChange: (next: AnalyticsQuery) => void;
  t: (key: TranslationKey, vars?: Record<string, string | number>) => string;
}

export function buildActiveFilterChips({
  query,
  selection,
  selectedGroups,
  selectedTags,
  selectedOwners,
  selectedDevices,
  selectedTools,
  selectedModels,
  ownerMap,
  deviceNameMap,
  deviceMap,
  projectAliases,
  onChange,
  t,
}: BuildActiveFilterChipsParams): FilterChip[] {
  const removeSingleValue = (key: MultiDimensionKey, val: string) => {
    const current = key === 'group' ? selectedGroups : splitDimensionValues(selection[key]);
    onChange(setDimensionValues(selection, key, current.filter((item) => item !== val)));
  };

  const activeChips: FilterChip[] = [];

  for (const val of selectedGroups) {
    const prefix = t('filter.chip.group');
    activeChips.push({
      id: `group:${val}`,
      key: 'group',
      prefix,
      icon: <Folder className="h-3 w-3 shrink-0 text-muted-foreground" aria-hidden="true" />,
      valueLabel: val,
      ariaLabel: `${prefix}: ${val}`,
      onRemove: () => removeSingleValue('group', val),
    });
  }
  for (const val of selectedTags) {
    const prefix = t('filter.chip.tag');
    const valueLabel = `#${val}`;
    activeChips.push({
      id: `tag:${val}`,
      key: 'tag',
      prefix,
      icon: <Tag className="h-3 w-3 shrink-0 text-muted-foreground" aria-hidden="true" />,
      valueLabel,
      ariaLabel: `${prefix}: ${valueLabel}`,
      onRemove: () => removeSingleValue('tag', val),
    });
  }
  for (const val of selectedOwners) {
    const prefix = t('filter.chip.owner');
    const valueLabel = ownerMap.get(val) ?? val;
    activeChips.push({
      id: `owner:${val}`,
      key: 'owner',
      prefix,
      icon: <User className="h-3 w-3 shrink-0 text-muted-foreground" aria-hidden="true" />,
      valueLabel,
      ariaLabel: `${prefix}: ${valueLabel}`,
      onRemove: () => removeSingleValue('owner', val),
    });
  }
  for (const val of selectedDevices) {
    const prefix = t('filter.chip.device');
    const valueLabel = deviceNameMap.get(val) ?? val;
    const dev = deviceMap?.get(val);
    activeChips.push({
      id: `device:${val}`,
      key: 'device',
      prefix,
      icon: (
        <OsPlatformIcon
          os={dev?.os}
          osDistro={dev?.os_distro}
          deployMode={dev?.deploy_mode}
          className="h-3 w-3"
        />
      ),
      valueLabel,
      ariaLabel: `${prefix}: ${valueLabel}`,
      onRemove: () => removeSingleValue('device', val),
    });
  }
  for (const val of selectedTools) {
    const prefix = t('filter.chip.tool');
    activeChips.push({
      id: `tool:${val}`,
      key: 'tool',
      prefix,
      icon: <ToolIcon tool={val} className="h-3 w-3" />,
      valueLabel: val,
      ariaLabel: `${prefix}: ${val}`,
      onRemove: () => removeSingleValue('tool', val),
    });
  }
  for (const val of selectedModels) {
    const prefix = t('filter.chip.model');
    activeChips.push({
      id: `model:${val}`,
      key: 'model',
      prefix,
      icon: <ModelIcon model={val} className="h-3 w-3" />,
      valueLabel: val,
      ariaLabel: `${prefix}: ${val}`,
      onRemove: () => removeSingleValue('model', val),
    });
  }
  if (query.project) {
    const resolved = resolveProjectFilterLabel(query.project, projectAliases ?? {});
    const projectIcon = (
      <FolderGit2 className="h-3 w-3 shrink-0 text-muted-foreground" aria-hidden="true" />
    );
    if (resolved.alias) {
      const prefix = t('filter.chip.project');
      const valueLabel =
        resolved.count > 1 ? `${resolved.alias} (${resolved.count})` : resolved.alias;
      activeChips.push({
        id: `project:${query.project}`,
        key: 'project',
        prefix,
        icon: projectIcon,
        valueLabel,
        ariaLabel: `${prefix}: ${valueLabel}`,
        onRemove: () => onChange(withDimension(selection, 'project', '')),
      });
    } else {
      const label =
        query.project === 'unknown'
          ? t('details.unknown')
          : resolved.count > 1
            ? t('filter.projectGroup', { count: resolved.count })
            : t('filter.project', { hash: (resolved.hashes[0] ?? query.project).slice(0, 8) });
      activeChips.push({
        id: `project:${query.project}`,
        key: 'project',
        icon: projectIcon,
        valueLabel: label,
        ariaLabel: label,
        onRemove: () => onChange(withDimension(selection, 'project', '')),
      });
    }
  }
  if (query.session) {
    const label = t('filter.session', { hash: query.session.slice(0, 8) });
    activeChips.push({
      id: `session:${query.session}`,
      key: 'session',
      icon: <MessageSquare className="h-3 w-3 shrink-0 text-muted-foreground" aria-hidden="true" />,
      valueLabel: label,
      ariaLabel: label,
      onRemove: () => onChange(withDimension(selection, 'session', '')),
    });
  }

  return activeChips;
}

export interface ActiveFilterChipsProps {
  chips: FilterChip[];
  onReset: () => void;
}

export function ActiveFilterChips({ chips, onReset }: ActiveFilterChipsProps) {
  const { t } = useI18n();
  const [chipsCanScrollRight, setChipsCanScrollRight] = React.useState(false);
  const chipsStripRef = React.useRef<HTMLDivElement | null>(null);
  const activeChipSignature = chips.map((chip) => chip.id).join('|');

  const updateChipsScrollCue = React.useCallback(() => {
    const el = chipsStripRef.current;
    if (!el) {
      setChipsCanScrollRight(false);
      return;
    }
    setChipsCanScrollRight(el.scrollWidth - el.clientWidth - el.scrollLeft > 2);
  }, []);

  React.useEffect(() => {
    updateChipsScrollCue();
    const el = chipsStripRef.current;
    if (!el) return;
    window.addEventListener('resize', updateChipsScrollCue);
    let observer: ResizeObserver | undefined;
    if (typeof ResizeObserver !== 'undefined') {
      observer = new ResizeObserver(updateChipsScrollCue);
      observer.observe(el);
    }
    return () => {
      window.removeEventListener('resize', updateChipsScrollCue);
      observer?.disconnect();
    };
  }, [updateChipsScrollCue, activeChipSignature, t]);

  if (chips.length === 0) return null;

  return (
    <div className="mt-2 flex items-center gap-1.5 md:mt-2.5 md:flex-wrap">
      <div className="relative min-w-0 flex-1 md:contents">
        <div
          ref={chipsStripRef}
          onScroll={updateChipsScrollCue}
          className="flex flex-nowrap items-center gap-1.5 overflow-x-auto py-0.5 no-scrollbar md:contents"
        >
          {chips.map((chip) => (
            <button
              key={chip.id}
              type="button"
              aria-label={t('filter.remove', { label: chip.ariaLabel })}
              onClick={chip.onRemove}
              className="inline-flex max-w-full shrink-0 cursor-pointer items-center gap-1.5 whitespace-nowrap rounded-lg border border-brand-border bg-brand-muted px-2.5 py-0.5 text-xs font-medium text-foreground transition-colors hover:bg-brand-muted/80 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong"
            >
              {chip.prefix && <span className="shrink-0 text-muted-foreground">{chip.prefix}</span>}
              {chip.icon}
              <span className="max-w-[160px] truncate sm:max-w-[180px]">{chip.valueLabel}</span>
              <X className="h-3 w-3 shrink-0 text-muted-foreground" aria-hidden />
            </button>
          ))}
        </div>
        {chipsCanScrollRight && (
          <span
            aria-hidden="true"
            className="pointer-events-none absolute inset-y-0 right-0 flex w-7 items-center justify-end bg-gradient-to-l from-background via-background/90 to-transparent pr-0.5 text-muted-foreground/80 md:hidden"
          >
            <ChevronRight className="h-3.5 w-3.5" />
          </span>
        )}
      </div>

      <button
        type="button"
        onClick={onReset}
        className="inline-flex shrink-0 cursor-pointer items-center gap-1 whitespace-nowrap rounded-md px-2 py-0.5 text-xs font-medium text-muted-foreground transition-colors hover:bg-surface-2 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong"
      >
        <RotateCcw className="h-3 w-3" aria-hidden />
        <span>{t('filter.clearAll')}</span>
      </button>

      <span className="ml-auto hidden text-[11px] text-muted-foreground lg:inline">
        {t('filter.drillHint')}
      </span>
    </div>
  );
}
