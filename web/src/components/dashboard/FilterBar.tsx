import { Filter, RotateCcw } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Select } from '@/components/ui/select';
import { useI18n, type TranslationKey } from '@/contexts/I18nContext';
import type { AnalyticsQuery, FilterOptions, TimeRange } from '@/types/api';

interface FilterBarProps {
  query: AnalyticsQuery;
  filters?: FilterOptions;
  onChange: (next: AnalyticsQuery) => void;
}

const TIME_RANGES: Array<{ value: TimeRange; labelKey: TranslationKey }> = [
  { value: '24h', labelKey: 'filter.range.24h' },
  { value: '7d', labelKey: 'filter.range.7d' },
  { value: '30d', labelKey: 'filter.range.30d' },
  { value: '90d', labelKey: 'filter.range.90d' },
  { value: '365d', labelKey: 'filter.range.365d' },
  { value: 'all', labelKey: 'filter.range.all' },
];

export function FilterBar({ query, filters, onChange }: FilterBarProps) {
  const { t } = useI18n();
  const devices = filters?.devices ?? [];
  const tools = filters?.tools ?? [];
  const models = filters?.models ?? [];

  const groups = Array.from(
    new Set([
      ...(filters?.groups ?? []),
      ...devices.map((d) => d.group_name).filter((g): g is string => Boolean(g)),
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

  const hasActiveSubFilters = Boolean(
    query.group || query.owner || query.device || query.tool || query.model
  );

  return (
    <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-border bg-card p-3 shadow-xs">
      {/* Time Range Pills */}
      <div className="flex items-center gap-1 rounded-md border border-border bg-muted p-0.5">
        {TIME_RANGES.map((r) => {
          const active = query.range === r.value;
          return (
            <button
              key={r.value}
              type="button"
              onClick={() => onChange({ ...query, range: r.value })}
              className={`rounded-sm px-2.5 py-1 text-xs font-medium transition-colors cursor-pointer ${
                active
                  ? 'bg-card text-foreground shadow-xs'
                  : 'text-muted-foreground hover:text-foreground'
              }`}
            >
              {t(r.labelKey)}
            </button>
          );
        })}
      </div>

      {/* Multi-Dimensional Selects */}
      <div className="flex flex-wrap items-center gap-2">
        <span className="inline-flex items-center gap-1 text-xs text-muted-foreground mr-1">
          <Filter className="h-3.5 w-3.5" />
          {t('filter.label')}
        </span>

        <Select
          aria-label={t('filter.groupAria')}
          value={query.group ?? ''}
          onValueChange={(val) => onChange({ ...query, group: val || undefined })}
          options={[
            { value: '', label: t('filter.allGroups') },
            ...groups.map((g) => ({ value: g, label: g })),
          ]}
        />

        <Select
          aria-label={t('filter.memberAria')}
          value={query.owner ?? ''}
          onValueChange={(val) => onChange({ ...query, owner: val || undefined })}
          options={[
            { value: '', label: t('filter.allMembers') },
            ...Array.from(ownerMap.entries()).map(([id, label]) => ({
              value: id,
              label,
            })),
          ]}
        />

        <Select
          aria-label={t('filter.deviceAria')}
          value={query.device ?? ''}
          onValueChange={(val) => onChange({ ...query, device: val || undefined })}
          options={[
            { value: '', label: t('filter.allDevices') },
            ...devices.map((d) => ({
              value: d.device_id,
              label: d.device_name || d.device_id,
            })),
          ]}
        />

        <Select
          aria-label={t('filter.toolAria')}
          value={query.tool ?? ''}
          onValueChange={(val) => onChange({ ...query, tool: val || undefined })}
          options={[
            { value: '', label: t('filter.allTools') },
            ...tools.map((tool) => ({ value: tool, label: tool })),
          ]}
        />

        <Select
          aria-label={t('filter.modelAria')}
          value={query.model ?? ''}
          onValueChange={(val) => onChange({ ...query, model: val || undefined })}
          options={[
            { value: '', label: t('filter.allModels') },
            ...models.map((m) => ({ value: m, label: m })),
          ]}
        />

        {hasActiveSubFilters && (
          <Button
            variant="ghost"
            size="sm"
            onClick={() => onChange({ range: query.range })}
            className="h-8 px-2 text-xs text-muted-foreground"
          >
            <RotateCcw className="h-3.5 w-3.5" />
            {t('filter.reset')}
          </Button>
        )}
      </div>
    </div>
  );
}
