import * as React from 'react';
import { RotateCcw, X } from 'lucide-react';
import { Button } from '@/components/ui/button';
import type { MultiSelectOption } from '@/components/ui/multi-select';
import { useI18n } from '@/contexts/I18nContext';
import { clearDimensions, setDimensionValues, splitDimensionValues, splitGroupValues } from '@/lib/analyticsQuery';
import type { AnalyticsQuery } from '@/types/api';
import { MobileDimensionSection } from './MobileDimensionSection';

export interface MobileFilterDrawerProps {
  open: boolean;
  onClose: () => void;
  draft: AnalyticsQuery;
  onDraftChange: React.Dispatch<React.SetStateAction<AnalyticsQuery>>;
  onApply: (next: AnalyticsQuery) => void;
  showGroup: boolean;
  showTag: boolean;
  showOwner: boolean;
  groupOptions: MultiSelectOption[];
  tagOptions: MultiSelectOption[];
  memberOptions: MultiSelectOption[];
  deviceOptions: MultiSelectOption[];
  toolOptions: MultiSelectOption[];
  modelOptions: MultiSelectOption[];
  searchPlaceholder: string;
  clearLabel: string;
  selectAllLabel: string;
  emptyLabel: string;
  maxSelected: number;
}

export function MobileFilterDrawer({
  open,
  onClose,
  draft,
  onDraftChange,
  onApply,
  showGroup,
  showTag,
  showOwner,
  groupOptions,
  tagOptions,
  memberOptions,
  deviceOptions,
  toolOptions,
  modelOptions,
  searchPlaceholder,
  clearLabel,
  selectAllLabel,
  emptyLabel,
  maxSelected,
}: MobileFilterDrawerProps) {
  const { t } = useI18n();
  const drawerRef = React.useRef<HTMLDivElement | null>(null);
  const onCloseRef = React.useRef(onClose);
  onCloseRef.current = onClose;
  const drawerTitleId = React.useId();

  React.useEffect(() => {
    if (!open) return;
    const prevOverflow = document.body.style.overflow;
    const prevActive = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    document.body.style.overflow = 'hidden';

    const focusablesSelector =
      'button:not([disabled]), [href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])';

    const rafId = window.requestAnimationFrame(() => {
      const root = drawerRef.current;
      if (!root) return;
      const focusables = root.querySelectorAll<HTMLElement>(focusablesSelector);
      if (focusables.length > 0) {
        focusables[0].focus();
      } else {
        root.focus();
      }
    });

    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        onCloseRef.current();
        return;
      }
      if (e.key === 'Tab' && drawerRef.current) {
        const focusables = Array.from(
          drawerRef.current.querySelectorAll<HTMLElement>(focusablesSelector)
        );
        if (focusables.length === 0) return;
        const first = focusables[0];
        const last = focusables[focusables.length - 1];
        if (e.shiftKey && document.activeElement === first) {
          e.preventDefault();
          last.focus();
        } else if (!e.shiftKey && document.activeElement === last) {
          e.preventDefault();
          first.focus();
        }
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => {
      window.cancelAnimationFrame(rafId);
      document.body.style.overflow = prevOverflow;
      window.removeEventListener('keydown', onKeyDown);
      prevActive?.focus();
    };
  }, [open]);

  if (!open) return null;

  const sectionCommonProps = {
    searchPlaceholder,
    clearLabel,
    selectAllLabel,
    emptyLabel,
    maxSelected,
  };

  return (
    <div
      className="fixed inset-0 z-50 md:hidden"
      role="dialog"
      aria-modal="true"
      aria-labelledby={drawerTitleId}
    >
      <div
        className="fixed inset-0 bg-black/70 backdrop-blur-xs"
        onClick={onClose}
      />
      <div
        ref={drawerRef}
        tabIndex={-1}
        className="fixed inset-x-0 bottom-0 z-10 flex max-h-[85dvh] flex-col rounded-t-2xl border-t border-border bg-card text-card-foreground shadow-xl outline-none"
      >
        <div className="flex shrink-0 items-center justify-between border-b border-border/60 px-4 py-3.5">
          <h2 id={drawerTitleId} className="text-sm font-semibold">{t('filter.drawerTitle')}</h2>
          <button
            type="button"
            onClick={onClose}
            aria-label={t('common.close')}
            className="cursor-pointer rounded-md p-1 text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-border-strong"
          >
            <X className="h-4 w-4" aria-hidden />
          </button>
        </div>

        <div className="min-h-0 flex-1 space-y-2.5 overflow-y-auto overscroll-contain px-4 py-3">
          {showGroup && (
            <MobileDimensionSection
              title={t('filter.chip.group')}
              options={groupOptions}
              values={splitGroupValues(draft.group)}
              onValuesChange={(vals) => onDraftChange((prev) => setDimensionValues(prev, 'group', vals))}
              {...sectionCommonProps}
            />
          )}
          {showTag && (
            <MobileDimensionSection
              title={t('filter.chip.tag')}
              options={tagOptions}
              values={splitDimensionValues(draft.tag)}
              onValuesChange={(vals) => onDraftChange((prev) => setDimensionValues(prev, 'tag', vals))}
              {...sectionCommonProps}
            />
          )}
          {showOwner && (
            <MobileDimensionSection
              title={t('filter.chip.owner')}
              options={memberOptions}
              values={splitDimensionValues(draft.owner)}
              onValuesChange={(vals) => onDraftChange((prev) => setDimensionValues(prev, 'owner', vals))}
              {...sectionCommonProps}
            />
          )}
          <MobileDimensionSection
            title={t('filter.chip.device')}
            options={deviceOptions}
            values={splitDimensionValues(draft.device)}
            onValuesChange={(vals) => onDraftChange((prev) => setDimensionValues(prev, 'device', vals))}
            defaultExpanded
            {...sectionCommonProps}
          />
          <MobileDimensionSection
            title={t('filter.chip.tool')}
            options={toolOptions}
            values={splitDimensionValues(draft.tool)}
            onValuesChange={(vals) => onDraftChange((prev) => setDimensionValues(prev, 'tool', vals))}
            defaultExpanded
            {...sectionCommonProps}
          />
          <MobileDimensionSection
            title={t('filter.chip.model')}
            options={modelOptions}
            values={splitDimensionValues(draft.model)}
            onValuesChange={(vals) => onDraftChange((prev) => setDimensionValues(prev, 'model', vals))}
            defaultExpanded
            {...sectionCommonProps}
          />
        </div>

        <div className="flex shrink-0 items-center gap-2 border-t border-border/60 bg-card px-4 py-3 pb-[max(1rem,env(safe-area-inset-bottom))]">
          <Button
            variant="outline"
            size="sm"
            onClick={() => onDraftChange((prev) => clearDimensions(prev))}
            disabled={
              !(
                draft.group ||
                draft.tag ||
                draft.owner ||
                draft.device ||
                draft.tool ||
                draft.model ||
                draft.project ||
                draft.session
              )
            }
            className="flex-1"
          >
            <RotateCcw className="h-3.5 w-3.5" aria-hidden />
            {t('filter.reset')}
          </Button>
          <Button
            variant="default"
            size="sm"
            onClick={() => {
              onApply(draft);
              onClose();
            }}
            className="flex-1"
          >
            {t('filter.apply')}
          </Button>
        </div>
      </div>
    </div>
  );
}
