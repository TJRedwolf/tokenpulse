import * as React from 'react';
import { ModelIcon, ToolIcon } from '@/components/icons/BrandIcon';
import type { MultiSelectOption } from '@/components/ui/multi-select';
import type { FilterOptions } from '@/types/api';

function withSelected(
  opts: MultiSelectOption[],
  selected: string[],
  formatFallback: (val: string) => string = (val) => val,
  makeIcon?: (val: string) => React.ReactNode
): MultiSelectOption[] {
  const existing = new Set(opts.map((o) => o.value));
  const missing = selected
    .filter((val) => !existing.has(val))
    .map((val) => ({
      value: val,
      label: formatFallback(val),
      ...(makeIcon ? { icon: makeIcon(val) } : {}),
    }));
  return missing.length > 0 ? [...opts, ...missing] : opts;
}

export interface BuildFilterDimensionOptionsParams {
  filters?: FilterOptions;
  selectedGroups: string[];
  selectedTags: string[];
  selectedOwners: string[];
  selectedDevices: string[];
  selectedTools: string[];
  selectedModels: string[];
}

export interface BuiltFilterDimensions {
  ownerMap: Map<string, string>;
  deviceNameMap: Map<string, string>;
  showGroup: boolean;
  showTag: boolean;
  showOwner: boolean;
  hasExtraDimensions: boolean;
  groupOptions: MultiSelectOption[];
  tagOptions: MultiSelectOption[];
  memberOptions: MultiSelectOption[];
  deviceOptions: MultiSelectOption[];
  toolOptions: MultiSelectOption[];
  modelOptions: MultiSelectOption[];
}

export function buildFilterDimensions({
  filters,
  selectedGroups,
  selectedTags,
  selectedOwners,
  selectedDevices,
  selectedTools,
  selectedModels,
}: BuildFilterDimensionOptionsParams): BuiltFilterDimensions {
  const devices = filters?.devices ?? [];
  const tools = filters?.tools ?? [];
  const models = filters?.models ?? [];

  const groups = Array.from(
    new Set([
      ...(filters?.groups ?? []),
      ...devices.map((d) => d.group_name).filter((g): g is string => Boolean(g)),
    ])
  ).sort();

  const tags = Array.from(
    new Set([
      ...(filters?.tags ?? []),
      ...devices.flatMap((d) => d.tags ?? []).filter((tag): tag is string => Boolean(tag)),
    ])
  ).sort();

  const ownerMap = new Map<string, string>();
  for (const o of filters?.owners ?? []) {
    if (typeof o === 'string') {
      ownerMap.set(o, o);
    } else if (o?.id) {
      ownerMap.set(o.id, o.label || o.name || o.email || o.id);
    }
  }
  for (const d of devices) {
    if (d.owner && !ownerMap.has(d.owner)) {
      ownerMap.set(d.owner, d.owner_name || d.owner);
    }
  }

  const deviceNameMap = new Map<string, string>();
  for (const d of devices) {
    deviceNameMap.set(d.device_id, d.device_name || d.device_id);
  }

  const showGroup = groups.length > 0 || selectedGroups.length > 0;
  const showTag = tags.length > 0 || selectedTags.length > 0;
  const showOwner = ownerMap.size > 1 || selectedOwners.length > 0;
  const hasExtraDimensions = showGroup || showTag || showOwner;

  const groupOptions = withSelected(
    groups.map((g) => ({ value: g, label: g })),
    selectedGroups
  );
  const tagOptions = withSelected(
    tags.map((tag) => ({ value: tag, label: `#${tag}` })),
    selectedTags,
    (tag) => `#${tag}`
  );
  const memberOptions = withSelected(
    Array.from(ownerMap.entries()).map(([id, label]) => ({
      value: id,
      label,
    })),
    selectedOwners,
    (id) => ownerMap.get(id) ?? id
  );
  const deviceOptions = withSelected(
    devices.map((d) => ({
      value: d.device_id,
      label: d.device_name || d.device_id,
    })),
    selectedDevices,
    (id) => deviceNameMap.get(id) ?? id
  );
  const toolOptions = withSelected(
    tools.map((tool) => ({
      value: tool,
      label: tool,
      icon: <ToolIcon tool={tool} className="h-3.5 w-3.5" />,
    })),
    selectedTools,
    (val) => val,
    (val) => <ToolIcon tool={val} className="h-3.5 w-3.5" />
  );
  const modelOptions = withSelected(
    models.map((m) => ({
      value: m,
      label: m,
      icon: <ModelIcon model={m} className="h-3.5 w-3.5" />,
    })),
    selectedModels,
    (val) => val,
    (val) => <ModelIcon model={val} className="h-3.5 w-3.5" />
  );

  return {
    ownerMap,
    deviceNameMap,
    showGroup,
    showTag,
    showOwner,
    hasExtraDimensions,
    groupOptions,
    tagOptions,
    memberOptions,
    deviceOptions,
    toolOptions,
    modelOptions,
  };
}
