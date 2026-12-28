import * as React from 'react';
import { useCurrency } from '@/contexts/CurrencyContext';
import { useTheme } from '@/contexts/ThemeContext';
import { splitDimensionValues } from '@/lib/analyticsQuery';
import { hasMissingCost, knownCost } from '@/lib/costAggregation';
import type { BreakdownItem } from '@/types/api';
import {
  DEFAULT_MODEL_LIST_MAX_HEIGHT,
  type BreakdownMetric,
  type FormatItemCostFn,
  type ModelViewMode,
} from './breakdown-charts/helpers';
import { ModelBreakdownCard } from './breakdown-charts/ModelBreakdownCard';
import { ToolBreakdownCard } from './breakdown-charts/ToolBreakdownCard';

export interface BreakdownChartsProps {
  byTool: BreakdownItem[];
  byModel: BreakdownItem[];
  selectedTool?: string;
  selectedModel?: string;
  onSelectTool?: (tool: string, additive?: boolean) => void;
  onSelectModel?: (model: string, additive?: boolean) => void;
  onSelectModels?: (models: string[], additive?: boolean) => void;
}

export function BreakdownCharts({
  byTool,
  byModel,
  selectedTool,
  selectedModel,
  onSelectTool,
  onSelectModel,
  onSelectModels,
}: BreakdownChartsProps) {
  const { theme } = useTheme();
  const { formatCost } = useCurrency();
  const isDark = theme === 'dark';

  const formatSubtotal = React.useCallback(
    (amount: number, incomplete: boolean): string => {
      if (!incomplete) return formatCost(amount);
      return amount > 0 ? `≥${formatCost(amount)}` : '—';
    },
    [formatCost]
  );

  const formatItemCost = React.useCallback<FormatItemCostFn>(
    (item) => formatSubtotal(knownCost(item), hasMissingCost(item)),
    [formatSubtotal]
  );

  const formatToolSubtotal = React.useCallback(
    (amount: number, incomplete: boolean) =>
      formatSubtotal(amount, incomplete || byTool.some(hasMissingCost)),
    [byTool, formatSubtotal]
  );

  const [toolMetric, setToolMetric] = React.useState<BreakdownMetric>('tokens');
  const [modelMetric, setModelMetric] = React.useState<BreakdownMetric>('tokens');
  const [modelView, setModelView] = React.useState<ModelViewMode>('model');
  const [showOtherDetails, setShowOtherDetails] = React.useState(false);
  const [showAllModels, setShowAllModels] = React.useState(false);
  const [canScrollModelsDown, setCanScrollModelsDown] = React.useState(false);
  const [modelListMaxHeight, setModelListMaxHeight] = React.useState(DEFAULT_MODEL_LIST_MAX_HEIGHT);
  const toolCardRef = React.useRef<HTMLDivElement | null>(null);
  const modelCardRef = React.useRef<HTMLDivElement | null>(null);
  const [toolNaturalContentEl, setToolNaturalContentEl] = React.useState<HTMLDivElement | null>(null);
  const modelListScrollRef = React.useRef<HTMLDivElement | null>(null);
  const toggleModelsBtnRef = React.useRef<HTMLButtonElement | null>(null);
  const [modelListScrollEl, setModelListScrollEl] = React.useState<HTMLDivElement | null>(null);

  const attachModelListScrollRef = React.useCallback((el: HTMLDivElement | null) => {
    modelListScrollRef.current = el;
    setModelListScrollEl(el);
  }, []);

  const updateModelListScrollHint = React.useCallback(() => {
    const el = modelListScrollRef.current;
    if (!el) {
      setCanScrollModelsDown(false);
      return;
    }
    const remaining = el.scrollHeight - el.clientHeight - el.scrollTop;
    setCanScrollModelsDown(remaining > 6);
  }, []);

  const updateModelListMaxHeight = React.useCallback(() => {
    const toolCard = toolCardRef.current;
    const modelCard = modelCardRef.current;
    const listEl = modelListScrollRef.current;
    if (!toolCard || !modelCard || !toolNaturalContentEl || !listEl) {
      setModelListMaxHeight(DEFAULT_MODEL_LIST_MAX_HEIGHT);
      return;
    }
    const toolCardRect = toolCard.getBoundingClientRect();
    const modelCardRect = modelCard.getBoundingClientRect();
    if (Math.abs(toolCardRect.top - modelCardRect.top) > 8) {
      setModelListMaxHeight(DEFAULT_MODEL_LIST_MAX_HEIGHT);
      return;
    }
    const toolBottom = toolNaturalContentEl.getBoundingClientRect().bottom;
    const listTop = listEl.getBoundingClientRect().top;
    const toggleReserve = toggleModelsBtnRef.current
      ? toggleModelsBtnRef.current.getBoundingClientRect().height + 8
      : 0;
    const available = Math.floor(toolBottom - listTop - toggleReserve);
    const next = Math.max(DEFAULT_MODEL_LIST_MAX_HEIGHT, available);
    setModelListMaxHeight((prev) => (Math.abs(prev - next) <= 1 ? prev : next));
  }, [toolNaturalContentEl]);

  React.useEffect(() => {
    if (!toolNaturalContentEl || !modelListScrollEl) {
      setModelListMaxHeight(DEFAULT_MODEL_LIST_MAX_HEIGHT);
      return;
    }
    updateModelListMaxHeight();
    window.addEventListener('resize', updateModelListMaxHeight);
    let ro: ResizeObserver | undefined;
    if (typeof ResizeObserver !== 'undefined') {
      ro = new ResizeObserver(updateModelListMaxHeight);
      ro.observe(toolNaturalContentEl);
      if (toolCardRef.current) ro.observe(toolCardRef.current);
      if (modelCardRef.current) ro.observe(modelCardRef.current);
    }
    return () => {
      window.removeEventListener('resize', updateModelListMaxHeight);
      ro?.disconnect();
    };
  }, [toolNaturalContentEl, modelListScrollEl, modelView, showOtherDetails, updateModelListMaxHeight]);

  React.useEffect(() => {
    if (!modelListScrollEl) {
      setCanScrollModelsDown(false);
      return;
    }
    updateModelListScrollHint();
    const ro = new ResizeObserver(updateModelListScrollHint);
    ro.observe(modelListScrollEl);
    for (const child of Array.from(modelListScrollEl.children)) {
      ro.observe(child);
    }
    return () => ro.disconnect();
  }, [modelListScrollEl, modelView, showAllModels, modelListMaxHeight, updateModelListScrollHint]);

  const handleToggleAllModels = React.useCallback(() => {
    setShowAllModels((prev) => !prev);
  }, []);

  const handleToggleOtherDetails = React.useCallback(() => {
    setShowOtherDetails((prev) => !prev);
  }, []);

  const handleModelViewChange = React.useCallback((next: ModelViewMode) => {
    setModelView(next);
    setShowAllModels(false);
  }, []);

  const selectedTools = React.useMemo(
    () => new Set(splitDimensionValues(selectedTool)),
    [selectedTool]
  );
  const selectedModels = React.useMemo(
    () => new Set(splitDimensionValues(selectedModel)),
    [selectedModel]
  );

  return (
    <div className="grid grid-cols-1 gap-4 xl:grid-cols-12 xl:items-stretch">
      <ToolBreakdownCard
        cardRef={toolCardRef}
        onNaturalContentEl={setToolNaturalContentEl}
        byTool={byTool}
        selectedTools={selectedTools}
        isDark={isDark}
        toolMetric={toolMetric}
        onToolMetricChange={setToolMetric}
        showOtherDetails={showOtherDetails}
        onToggleOtherDetails={handleToggleOtherDetails}
        formatSubtotal={formatToolSubtotal}
        formatItemCost={formatItemCost}
        onSelectTool={onSelectTool}
      />

      <ModelBreakdownCard
        cardRef={modelCardRef}
        modelListScrollRef={modelListScrollRef}
        attachModelListScrollRef={attachModelListScrollRef}
        toggleModelsBtnRef={toggleModelsBtnRef}
        onScrollList={updateModelListScrollHint}
        canScrollModelsDown={canScrollModelsDown}
        modelListMaxHeight={modelListMaxHeight}
        byModel={byModel}
        selectedModels={selectedModels}
        isDark={isDark}
        modelView={modelView}
        onModelViewChange={handleModelViewChange}
        modelMetric={modelMetric}
        onModelMetricChange={setModelMetric}
        showAllModels={showAllModels}
        onToggleAllModels={handleToggleAllModels}
        formatItemCost={formatItemCost}
        onSelectModel={onSelectModel}
        onSelectModels={onSelectModels}
      />
    </div>
  );
}
