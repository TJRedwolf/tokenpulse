import * as React from 'react';
import { ChevronDown } from 'lucide-react';
import { ModelIcon } from '@/components/icons/BrandIcon';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card';
import { CollapsibleSection, SmoothHeight } from '@/components/ui/smooth-height';
import { useI18n } from '@/contexts/I18nContext';
import { finalizeCostFlags, hasMissingCost, knownCost, mergeCostTotals } from '@/lib/costAggregation';
import {
  aggregateModelsByFamily,
  getModelFamily,
  type FamilyBreakdownItem,
} from '@/lib/modelFamily';
import { cn, formatTokens } from '@/lib/utils';
import type { BreakdownItem } from '@/types/api';
import {
  DEFAULT_MODEL_LIST_MAX_HEIGHT,
  DEFAULT_VISIBLE_MODELS,
  type BreakdownMetric,
  type FormatItemCostFn,
  type ModelViewMode,
} from './helpers';
import { MetricToggle } from './MetricToggle';

type ModelRow = BreakdownItem | FamilyBreakdownItem;
type ModelTotal = { value: number; partial: boolean };

function compareRows(left: ModelRow, right: ModelRow, metric: BreakdownMetric): number {
  if (metric === 'cost') {
    if (Boolean(left.cost_unavailable) !== Boolean(right.cost_unavailable)) {
      return left.cost_unavailable ? 1 : -1;
    }
    const cost = knownCost(right) - knownCost(left);
    if (cost) return cost;
  }
  const leftKey = 'key' in left ? left.key : left.family;
  const rightKey = 'key' in right ? right.key : right.family;
  return (
    right.total_tokens - left.total_tokens || (leftKey < rightKey ? -1 : leftKey > rightKey ? 1 : 0)
  );
}

function modelShare(item: ModelRow, metric: BreakdownMetric, total: ModelTotal) {
  const val = metric === 'tokens' ? item.total_tokens : knownCost(item);
  const pct = total.value > 0 ? (val / total.value) * 100 : 0;
  const share =
    metric === 'cost' && item.cost_unavailable
      ? '—'
      : `${pct.toFixed(1)}%${total.partial ? '*' : ''}`;
  return { val, pct, share };
}

interface FamilyBreakdownRowProps {
  fam: FamilyBreakdownItem;
  modelMetric: BreakdownMetric;
  modelTotal: ModelTotal;
  isDark: boolean;
  selectedModels: Set<string>;
  formatItemCost: FormatItemCostFn;
  onSelectModel?: (model: string, additive?: boolean) => void;
  onSelectModels?: (models: string[], additive?: boolean) => void;
}

function FamilyBreakdownRow({
  fam,
  modelMetric,
  modelTotal,
  isDark,
  selectedModels,
  formatItemCost,
  onSelectModel,
  onSelectModels,
}: FamilyBreakdownRowProps) {
  const { t } = useI18n();
  const { val, pct, share } = modelShare(fam, modelMetric, modelTotal);
  const costText = formatItemCost(fam);
  const tokensText = formatTokens(fam.total_tokens);
  const allSelected =
    fam.models.length > 0 && fam.models.every((m) => selectedModels.has(m));
  const someSelected =
    !allSelected && fam.models.some((m) => selectedModels.has(m));
  const canDrill = Boolean(onSelectModels || onSelectModel);

  return (
    <button
      type="button"
      aria-pressed={allSelected}
      title={`${fam.family} (${t('chart.familyModelCount', { count: fam.models.length })}) · ${tokensText} · ${costText}`}
      onClick={(e) => {
        const additive = e.ctrlKey || e.metaKey || e.shiftKey;
        if (onSelectModels) {
          onSelectModels(fam.models, additive);
        } else if (fam.models.length === 1) {
          onSelectModel?.(fam.models[0], additive);
        }
      }}
      className={cn(
        'group flex w-full items-stretch gap-2.5 rounded-md px-2.5 py-1.5 text-left transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong',
        canDrill ? 'cursor-pointer hover:bg-muted/60' : 'cursor-default',
        allSelected &&
          'bg-emerald-500/10 ring-1 ring-emerald-500/40 hover:bg-emerald-500/15',
        someSelected &&
          'bg-emerald-500/5 ring-1 ring-emerald-500/25 hover:bg-emerald-500/10'
      )}
    >
      <span
        className="w-0.5 shrink-0 self-stretch rounded-full"
        style={{ backgroundColor: fam.color }}
        aria-hidden="true"
      />
      <div className="min-w-0 flex-1">
        <div className="mb-1.5 flex items-baseline justify-between gap-3">
          <span className="flex min-w-0 items-center gap-2">
            <ModelIcon family={fam.family} className="h-3.5 w-3.5" />
            <span className="truncate text-xs font-medium text-foreground">
              {fam.family}
            </span>
            <span className="shrink-0 rounded border border-border/80 bg-muted/60 px-1.5 py-0.25 font-mono text-[10px] text-muted-foreground tabular-nums">
              {t('chart.familyModelCount', { count: fam.models.length })}
            </span>
          </span>
          <span className="flex shrink-0 items-center gap-2 font-mono text-xs tabular-nums">
            <span className="hidden text-[11px] text-muted-foreground sm:inline">
              {modelMetric === 'tokens' ? costText : tokensText}
            </span>
            <span className="font-medium text-foreground">
              {modelMetric === 'tokens' ? tokensText : costText}
            </span>
            <span
              className="w-12 text-right text-muted-foreground"
              title={modelTotal.partial && !fam.cost_unavailable ? t('kpi.partialCost') : undefined}
            >
              {share}
            </span>
          </span>
        </div>
        <div className="h-1.5 w-full overflow-hidden rounded-full bg-track">
          <div
            className="h-full rounded-full transition-all duration-300 group-hover:opacity-100"
            style={{
              width: `${Math.min(100, Math.max(pct, val > 0 ? 1.5 : 0))}%`,
              backgroundColor: fam.color,
              opacity: isDark ? 0.8 : 0.85,
            }}
          />
        </div>
      </div>
    </button>
  );
}

interface ModelBreakdownRowProps {
  item: BreakdownItem;
  modelMetric: BreakdownMetric;
  modelTotal: ModelTotal;
  isDark: boolean;
  selectedModels: Set<string>;
  formatItemCost: FormatItemCostFn;
  onSelectModel?: (model: string, additive?: boolean) => void;
}

function ModelBreakdownRow({
  item,
  modelMetric,
  modelTotal,
  isDark,
  selectedModels,
  formatItemCost,
  onSelectModel,
}: ModelBreakdownRowProps) {
  const { t } = useI18n();
  const { val, pct, share } = modelShare(item, modelMetric, modelTotal);
  const costText = formatItemCost(item);
  const tokensText = formatTokens(item.total_tokens);
  const { family, color: familyColor } = getModelFamily(item.key, isDark);
  const isSelected = selectedModels.has(item.key);

  return (
    <button
      type="button"
      aria-pressed={isSelected}
      title={`${item.label || item.key} (${t('chart.modelFamilyTooltip', { family })}) · ${tokensText} · ${costText}`}
      onClick={(e) => onSelectModel?.(item.key, e.ctrlKey || e.metaKey || e.shiftKey)}
      className={cn(
        'group flex w-full items-stretch gap-2.5 rounded-md px-2.5 py-1.5 text-left transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong',
        onSelectModel ? 'cursor-pointer hover:bg-muted/60' : 'cursor-default',
        isSelected &&
          'bg-emerald-500/10 ring-1 ring-emerald-500/40 hover:bg-emerald-500/15'
      )}
    >
      <span
        className="w-0.5 shrink-0 self-stretch rounded-full"
        style={{ backgroundColor: familyColor }}
        title={t('chart.modelFamilyTooltip', { family })}
        aria-hidden="true"
      />
      <div className="min-w-0 flex-1">
        <div className="mb-1.5 flex items-baseline justify-between gap-3">
          <span className="flex min-w-0 items-center gap-1.5">
            <ModelIcon model={item.key} family={family} className="h-3.5 w-3.5" />
            <span className="truncate font-mono text-xs text-foreground">
              {item.label || item.key}
            </span>
          </span>
          <span className="flex shrink-0 items-center gap-2 font-mono text-xs tabular-nums">
            <span className="hidden text-[11px] text-muted-foreground sm:inline">
              {modelMetric === 'tokens' ? costText : tokensText}
            </span>
            <span className="font-medium text-foreground">
              {modelMetric === 'tokens' ? tokensText : costText}
            </span>
            <span
              className="w-12 text-right text-muted-foreground"
              title={modelTotal.partial && !item.cost_unavailable ? t('kpi.partialCost') : undefined}
            >
              {share}
            </span>
          </span>
        </div>
        <div className="h-1.5 w-full overflow-hidden rounded-full bg-track">
          <div
            className="h-full rounded-full transition-all duration-300 group-hover:opacity-100"
            style={{
              width: `${Math.min(100, Math.max(pct, val > 0 ? 1.5 : 0))}%`,
              backgroundColor: familyColor,
              opacity: isDark ? 0.8 : 0.85,
            }}
          />
        </div>
      </div>
    </button>
  );
}

export interface ModelBreakdownCardProps {
  cardRef: React.RefObject<HTMLDivElement | null>;
  modelListScrollRef: React.RefObject<HTMLDivElement | null>;
  attachModelListScrollRef: (el: HTMLDivElement | null) => void;
  toggleModelsBtnRef: React.RefObject<HTMLButtonElement | null>;
  onScrollList: () => void;
  canScrollModelsDown: boolean;
  byModel: BreakdownItem[];
  selectedModels: Set<string>;
  isDark: boolean;
  modelView: ModelViewMode;
  onModelViewChange: (next: ModelViewMode) => void;
  modelMetric: BreakdownMetric;
  onModelMetricChange: (next: BreakdownMetric) => void;
  showAllModels: boolean;
  onToggleAllModels: () => void;
  formatItemCost: FormatItemCostFn;
  onSelectModel?: (model: string, additive?: boolean) => void;
  onSelectModels?: (models: string[], additive?: boolean) => void;
}

export function ModelBreakdownCard({
  cardRef,
  modelListScrollRef,
  attachModelListScrollRef,
  toggleModelsBtnRef,
  onScrollList,
  canScrollModelsDown,
  byModel,
  selectedModels,
  isDark,
  modelView,
  onModelViewChange,
  modelMetric,
  onModelMetricChange,
  showAllModels,
  onToggleAllModels,
  formatItemCost,
  onSelectModel,
  onSelectModels,
}: ModelBreakdownCardProps) {
  const { t } = useI18n();

  const sortedModels = React.useMemo(() => {
    const rows = byModel.map((item) =>
      modelMetric === 'cost' && hasMissingCost(item)
        ? { ...item, ...finalizeCostFlags(knownCost(item), true) }
        : item
    );
    return rows.sort((left, right) => compareRows(left, right, modelMetric));
  }, [byModel, modelMetric]);

  const primaryModels = React.useMemo(
    () => sortedModels.slice(0, DEFAULT_VISIBLE_MODELS),
    [sortedModels]
  );
  const overflowModels = React.useMemo(
    () => sortedModels.slice(DEFAULT_VISIBLE_MODELS),
    [sortedModels]
  );

  const sortedFamilies = React.useMemo(() => {
    const families = aggregateModelsByFamily(byModel, isDark);
    return families.sort((left, right) => compareRows(left, right, modelMetric));
  }, [byModel, isDark, modelMetric]);

  const primaryFamilies = React.useMemo(
    () => sortedFamilies.slice(0, DEFAULT_VISIBLE_MODELS),
    [sortedFamilies]
  );
  const overflowFamilies = React.useMemo(
    () => sortedFamilies.slice(DEFAULT_VISIBLE_MODELS),
    [sortedFamilies]
  );

  const modelTotal = React.useMemo(() => {
    if (modelMetric === 'tokens') {
      return { value: byModel.reduce((sum, item) => sum + item.total_tokens, 0), partial: false };
    }
    const costs = mergeCostTotals(byModel);
    return { value: costs.cost_usd, partial: costs.partial_cost };
  }, [byModel, modelMetric]);

  const hasOverflow =
    modelView === 'family' ? overflowFamilies.length > 0 : overflowModels.length > 0;
  const totalCount = modelView === 'family' ? sortedFamilies.length : sortedModels.length;

  return (
    <Card ref={cardRef} className="flex min-w-0 flex-col xl:col-span-7">
      <CardHeader className="flex flex-row flex-wrap items-center justify-between gap-2 space-y-0 pb-3">
        <CardTitle>{t('chart.modelTitle')}</CardTitle>
        <div className="flex items-center gap-1.5">
          <div className="inline-flex shrink-0 rounded-md border border-border bg-muted p-0.5 text-xs">
            {(['model', 'family'] as const).map((view) => (
              <button
                key={view}
                type="button"
                aria-pressed={modelView === view}
                onClick={() => onModelViewChange(view)}
                className={cn(
                  'rounded-sm px-2 py-0.5 font-medium transition-colors cursor-pointer',
                  modelView === view
                    ? 'bg-card font-semibold text-foreground shadow-xs ring-1 ring-border/70 dark:ring-white/10'
                    : 'text-muted-foreground hover:text-foreground'
                )}
              >
                {t(`chart.modelView.${view}`)}
              </button>
            ))}
          </div>
          <MetricToggle
            metric={modelMetric}
            onChange={onModelMetricChange}
            tokensLabel={t('common.tokens')}
            costLabel={t('common.cost')}
          />
        </div>
      </CardHeader>
      <CardContent className="flex flex-1 flex-col">
        {byModel.length === 0 ? (
          <div className="flex h-[248px] items-center justify-center text-xs text-muted-foreground">
            {t('chart.modelEmpty')}
          </div>
        ) : (
          <SmoothHeight
            transitionKey={modelView}
            className="flex flex-1 flex-col"
            contentClassName="flex flex-1 flex-col"
          >
            <div className="flex flex-1 flex-col">
              <div className="relative">
                <div
                  ref={attachModelListScrollRef}
                  onScroll={onScrollList}
                  style={{ maxHeight: `var(--model-list-max-h, ${DEFAULT_MODEL_LIST_MAX_HEIGHT}px)` }}
                  className={cn(
                    'overflow-y-auto',
                    hasOverflow && 'pr-1 [scrollbar-gutter:stable]'
                  )}
                >
                  <div className="space-y-1.5">
                    {modelView === 'family'
                      ? primaryFamilies.map((fam) => (
                          <FamilyBreakdownRow
                            key={fam.family}
                            fam={fam}
                            modelMetric={modelMetric}
                            modelTotal={modelTotal}
                            isDark={isDark}
                            selectedModels={selectedModels}
                            formatItemCost={formatItemCost}
                            onSelectModel={onSelectModel}
                            onSelectModels={onSelectModels}
                          />
                        ))
                      : primaryModels.map((item) => (
                          <ModelBreakdownRow
                            key={item.key}
                            item={item}
                            modelMetric={modelMetric}
                            modelTotal={modelTotal}
                            isDark={isDark}
                            selectedModels={selectedModels}
                            formatItemCost={formatItemCost}
                            onSelectModel={onSelectModel}
                          />
                        ))}
                  </div>

                  {hasOverflow && (
                    <CollapsibleSection
                      open={showAllModels}
                      resetKey={modelView}
                      scrollContainerRef={modelListScrollRef}
                      anchorRef={toggleModelsBtnRef}
                      contentClassName="space-y-1.5 pt-1.5"
                    >
                      {modelView === 'family'
                        ? overflowFamilies.map((fam) => (
                            <FamilyBreakdownRow
                              key={fam.family}
                              fam={fam}
                              modelMetric={modelMetric}
                              modelTotal={modelTotal}
                              isDark={isDark}
                              selectedModels={selectedModels}
                              formatItemCost={formatItemCost}
                              onSelectModel={onSelectModel}
                              onSelectModels={onSelectModels}
                            />
                          ))
                        : overflowModels.map((item) => (
                            <ModelBreakdownRow
                              key={item.key}
                              item={item}
                              modelMetric={modelMetric}
                              modelTotal={modelTotal}
                              isDark={isDark}
                              selectedModels={selectedModels}
                              formatItemCost={formatItemCost}
                              onSelectModel={onSelectModel}
                            />
                          ))}
                    </CollapsibleSection>
                  )}
                </div>
                <div
                  aria-hidden="true"
                  className={cn(
                    'pointer-events-none absolute inset-x-0 bottom-0 h-8 bg-gradient-to-t from-card via-card/75 to-transparent transition-opacity duration-200',
                    showAllModels && canScrollModelsDown ? 'opacity-100' : 'opacity-0'
                  )}
                />
              </div>

              {hasOverflow && (
                <button
                  ref={toggleModelsBtnRef}
                  type="button"
                  aria-expanded={showAllModels}
                  onClick={onToggleAllModels}
                  className="mt-2 inline-flex w-full cursor-pointer items-center justify-center gap-1 rounded-md border border-transparent pt-2 pb-1 text-[11px] font-medium text-muted-foreground transition-colors hover:border-border/60 hover:bg-muted/50 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong"
                >
                  <ChevronDown
                    aria-hidden="true"
                    className={cn(
                      'h-3.5 w-3.5 transition-transform duration-200 ease-[cubic-bezier(0.22,1,0.36,1)]',
                      showAllModels && 'rotate-180'
                    )}
                  />
                  <span>
                    {showAllModels
                      ? t('chart.showLessModels')
                      : t('chart.showAllModels', { count: totalCount })}
                  </span>
                </button>
              )}
            </div>
          </SmoothHeight>
        )}
      </CardContent>
    </Card>
  );
}
