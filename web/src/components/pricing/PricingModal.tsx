import * as React from 'react';
import { Pencil, Search, Check, X, RefreshCw, Plus, RotateCcw } from 'lucide-react';
import { ModelIcon } from '@/components/icons/BrandIcon';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { ManagementPageShell } from '@/components/ui/management-page-shell';
import { Input } from '@/components/ui/input';
import { useI18n } from '@/contexts/I18nContext';
import { fetchPricing, resetPricing, syncPricing, updatePricing } from '@/lib/api';
import type { ModelPrice } from '@/types/api';

export interface PricingPageProps {
  onUpdated?: () => void;
  canEdit?: boolean;
  initialModel?: string;
}

const PAGE_SIZE = 100;

function perMillion(perToken: number, factor = 1): string {
  const price = perToken * 1_000_000 * factor;
  const rounded = price.toFixed(4).replace(/\.?0+$/, '');
  if (price === 0 || rounded !== '0') return rounded;
  return factor === 1 ? editPerMillion(perToken) : String(price);
}

function editPerMillion(perToken: number): string {
  const [digits, exponent = '0'] = String(perToken).split('e');
  return String(Number(`${digits}e${Number(exponent) + 6}`));
}

// Canonical decimal per token. Check the limit before rounding to binary64.
function perTokenDecimal(raw: string): string | null {
  const match = /^([+-]?)(\d*)(?:\.(\d*))?(?:e([+-]?\d+))?$/i.exec(raw.trim());
  if (!match || (!match[2] && !match[3])) return null;
  const [, sign, whole, fraction = '', exponent = '0'] = match;
  const digits = (whole + fraction).replace(/^0+/, '');
  if (!digits) return '0';
  if (sign === '-') return null;

  const point = digits.length - fraction.length + Number(exponent) - 6;
  let end = digits.length;
  while (digits[end - 1] === '0') end--;
  const significant = digits.slice(0, end);
  if (point > 1 || (point === 1 && significant !== '1')) return null;
  return `${significant}e${point - end}`;
}

function parseNonNegative(raw: string, original?: number): number {
  const decimal = perTokenDecimal(raw);
  if (decimal === null) return NaN;
  if (original !== undefined && decimal === perTokenDecimal(editPerMillion(original))) return original;
  const value = Number(decimal);
  // Never silently convert a positive cache rate into an explicit free rate.
  return value === 0 && decimal !== '0' ? NaN : value;
}

function hasCacheReadPrice(p: ModelPrice): boolean {
  return Boolean(p.cache_read_price_set || p.cache_read_cost_per_token > 0);
}

function samePrice(a: ModelPrice, b: ModelPrice): boolean {
  return a.model === b.model && a.id === b.id && a.updated_at === b.updated_at &&
    a.is_override === b.is_override && a.source === b.source &&
    a.input_cost_per_token === b.input_cost_per_token &&
    a.output_cost_per_token === b.output_cost_per_token &&
    a.cache_read_cost_per_token === b.cache_read_cost_per_token &&
    hasCacheReadPrice(a) === hasCacheReadPrice(b) &&
    a.cache_write_cost_per_token === b.cache_write_cost_per_token;
}

export function PricingPage({
  onUpdated,
  canEdit = true,
  initialModel,
}: PricingPageProps) {
  const { t } = useI18n();
  const [prices, setPrices] = React.useState<ModelPrice[]>([]);
  const [loading, setLoading] = React.useState(false);
  const loadSeq = React.useRef(0);
  const [search, setSearch] = React.useState('');
  const [visibleCount, setVisibleCount] = React.useState(PAGE_SIZE);
  const [error, setError] = React.useState<string | null>(null);

  const [editingPrice, setEditingPrice] = React.useState<ModelPrice | null>(null);
  const [inPerM, setInPerM] = React.useState('');
  const [outPerM, setOutPerM] = React.useState('');
  const [cacheReadPerM, setCacheReadPerM] = React.useState('');
  const [cacheWritePerM, setCacheWritePerM] = React.useState('');
  const [saving, setSaving] = React.useState(false);

  const [syncing, setSyncing] = React.useState(false);
  const busy = saving || loading || syncing;
  const [notice, setNotice] = React.useState<string | null>(null);
  const [addingNew, setAddingNew] = React.useState(false);
  const [newModelName, setNewModelName] = React.useState('');
  const [newInPerM, setNewInPerM] = React.useState('');
  const [newOutPerM, setNewOutPerM] = React.useState('');
  const [newCacheReadPerM, setNewCacheReadPerM] = React.useState('');
  const [newCacheWritePerM, setNewCacheWritePerM] = React.useState('');

  const load = React.useCallback(async () => {
    const requestId = ++loadSeq.current;
    setLoading(true);
    setError(null);
    try {
      const list = await fetchPricing();
      if (requestId !== loadSeq.current) return;
      setPrices(list);
      setEditingPrice((current) =>
        current && list.some((p) => samePrice(p, current)) ? current : null
      );
    } catch (err) {
      if (requestId !== loadSeq.current) return;
      setError(err instanceof Error ? err.message : t('pricing.loadFailed'));
    } finally {
      if (requestId === loadSeq.current) setLoading(false);
    }
  }, [t]);

  React.useEffect(() => {
    void load();
  }, [load]);

  React.useEffect(() => {
    if (canEdit && initialModel) {
      setAddingNew(true);
      setNewModelName(initialModel);
      setSearch('');
    }
  }, [canEdit, initialModel]);

  React.useEffect(() => {
    setVisibleCount(PAGE_SIZE);
  }, [search]);

  function startEdit(p: ModelPrice) {
    if (!canEdit || busy) return;
    // A fresh snapshot also identifies this particular edit of the row.
    setEditingPrice({ ...p });
    setInPerM(editPerMillion(p.input_cost_per_token));
    setOutPerM(editPerMillion(p.output_cost_per_token));
    setCacheReadPerM(hasCacheReadPrice(p) ? editPerMillion(p.cache_read_cost_per_token) : '');
    setCacheWritePerM(editPerMillion(p.cache_write_cost_per_token));
  }

  async function saveEdit() {
    if (!canEdit || busy || !editingPrice) return;
    const { model } = editingPrice;
    const parsedIn = parseNonNegative(inPerM, editingPrice.input_cost_per_token);
    const parsedOut = parseNonNegative(outPerM, editingPrice.output_cost_per_token);
    const hasCachePrice = cacheReadPerM.trim() !== '';
    const parsedCacheRead = hasCachePrice
      ? parseNonNegative(cacheReadPerM, editingPrice.cache_read_cost_per_token) : 0;
    const parsedCacheWrite = cacheWritePerM.trim() === ''
      ? 0 : parseNonNegative(cacheWritePerM, editingPrice.cache_write_cost_per_token);

    if (![parsedIn, parsedOut, parsedCacheRead, parsedCacheWrite].every(Number.isFinite)) {
      setError(t('pricing.invalidPrice'));
      return;
    }

    setSaving(true);
    setError(null);
    try {
      const updated = await updatePricing({
        model,
        input_cost_per_token: parsedIn,
        output_cost_per_token: parsedOut,
        cache_read_cost_per_token: parsedCacheRead,
        cache_read_price_set: hasCachePrice,
        cache_write_cost_per_token: parsedCacheWrite,
        is_override: true,
      });
      setPrices((prev) => prev.map((item) => (item.model === model ? updated : item)));
      setEditingPrice((current) => current === editingPrice ? null : current);
      onUpdated?.();
    } catch (err) {
      setError(err instanceof Error ? err.message : t('pricing.saveFailed'));
    } finally {
      setSaving(false);
    }
  }

  async function handleSyncLiteLLM() {
    if (!canEdit || busy) return;
    setSyncing(true);
    setError(null);
    setNotice(null);
    try {
      const res = await syncPricing();
      setNotice(t('pricing.syncSuccess', { synced: res.synced, backfilled: res.backfilled }));
      await load();
      onUpdated?.();
    } catch (err) {
      setError(err instanceof Error ? err.message : t('pricing.loadFailed'));
    } finally {
      setSyncing(false);
    }
  }

  async function handleResetOverride(model: string) {
    if (!canEdit || busy) return;
    setSaving(true);
    setError(null);
    setNotice(null);
    try {
      await resetPricing(model);
      await load();
      onUpdated?.();
    } catch (err) {
      setError(err instanceof Error ? err.message : t('pricing.resetFailed'));
    } finally {
      setSaving(false);
    }
  }

  async function handleAddCustomModel(e: React.FormEvent) {
    e.preventDefault();
    if (!canEdit || busy) return;
    const model = newModelName.trim();
    if (!model) {
      setError(t('pricing.invalidPrice'));
      return;
    }
    const parsedIn = parseNonNegative(newInPerM);
    const parsedOut = parseNonNegative(newOutPerM);
    const hasCachePrice = newCacheReadPerM.trim() !== '';
    const parsedCacheRead = hasCachePrice ? parseNonNegative(newCacheReadPerM) : 0;
    const parsedCacheWrite =
      newCacheWritePerM.trim() === '' ? 0 : parseNonNegative(newCacheWritePerM);
    if (![parsedIn, parsedOut, parsedCacheRead, parsedCacheWrite].every(Number.isFinite)) {
      setError(t('pricing.invalidPrice'));
      return;
    }
    setSaving(true);
    setError(null);
    setNotice(null);
    try {
      await updatePricing({
        model,
        input_cost_per_token: parsedIn,
        output_cost_per_token: parsedOut,
        cache_read_cost_per_token: parsedCacheRead,
        cache_read_price_set: hasCachePrice,
        cache_write_cost_per_token: parsedCacheWrite,
        is_override: true,
      });
      setAddingNew(false);
      setNewModelName('');
      setNewInPerM('');
      setNewOutPerM('');
      setNewCacheReadPerM('');
      setNewCacheWritePerM('');
      await load();
      onUpdated?.();
    } catch (err) {
      setError(err instanceof Error ? err.message : t('pricing.saveFailed'));
    } finally {
      setSaving(false);
    }
  }

  const filtered = React.useMemo(() => {
    const q = search.trim().toLowerCase();
    if (!q) return prices;
    return prices.filter((p) => p.model.toLowerCase().includes(q));
  }, [prices, search]);

  const visibleItems = filtered.slice(0, visibleCount);
  const hasMore = visibleItems.length < filtered.length;
  const colCount = canEdit ? 7 : 6;

  return (
    <ManagementPageShell
      title={t('pricing.title')}
      description={t('pricing.desc')}
      actions={
        <>
          {canEdit && (
            <>
              <Button
                variant="outline"
                size="sm"
                onClick={() => setAddingNew((prev) => !prev)}
                disabled={busy}
              >
                <Plus className="h-3.5 w-3.5" />
                {t('pricing.addCustom')}
              </Button>
              <Button
                variant="outline"
                size="sm"
                onClick={handleSyncLiteLLM}
                disabled={busy}
              >
                <RefreshCw className={`h-3.5 w-3.5 ${syncing ? 'animate-spin' : ''}`} />
                {syncing ? t('pricing.syncing') : t('pricing.syncLitellm')}
              </Button>
            </>
          )}
          <Button variant="outline" size="sm" onClick={load} disabled={busy}>
            {t('common.refresh')}
          </Button>
        </>
      }
    >
      <div className="rounded-2xl border border-border bg-card p-4 sm:p-6">
        <div className="mb-3 flex flex-wrap items-center gap-2">
          <div className="relative min-w-[200px] max-w-md flex-1">
            <Search className="pointer-events-none absolute left-2.5 top-2.5 h-4 w-4 text-muted-foreground" />
            <Input
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder={t('pricing.searchPlaceholder')}
              className="pl-8"
            />
          </div>
          <span className="ml-auto font-mono text-xs text-muted-foreground tabular-nums">
            {t('pricing.showingCount', {
              visible: visibleItems.length,
              total: filtered.length,
            })}
          </span>
        </div>

        {canEdit && addingNew && (
          <form
            onSubmit={handleAddCustomModel}
            className="mb-3 grid grid-cols-2 gap-2 rounded-lg border border-border bg-muted/40 p-3 sm:grid-cols-5"
          >
            <Input
              value={newModelName}
              disabled={saving}
              onChange={(e) => setNewModelName(e.target.value)}
              placeholder={t('pricing.addModelPlaceholder')}
              aria-label={t('pricing.colModel')}
              className="col-span-2 h-8 text-xs font-mono sm:col-span-5"
              required
            />
            <Input
              value={newInPerM}
              disabled={saving}
              onChange={(e) => setNewInPerM(e.target.value)}
              placeholder={t('pricing.colInput')}
              aria-label={t('pricing.colInput')}
              className="h-8 text-xs"
              required
            />
            <Input
              value={newOutPerM}
              disabled={saving}
              onChange={(e) => setNewOutPerM(e.target.value)}
              placeholder={t('pricing.colOutput')}
              aria-label={t('pricing.colOutput')}
              className="h-8 text-xs"
              required
            />
            <Input
              value={newCacheReadPerM}
              disabled={saving}
              onChange={(e) => setNewCacheReadPerM(e.target.value)}
              placeholder={t('pricing.colCacheRead')}
              aria-label={t('pricing.colCacheRead')}
              className="h-8 text-xs"
            />
            <Input
              value={newCacheWritePerM}
              disabled={saving}
              onChange={(e) => setNewCacheWritePerM(e.target.value)}
              placeholder={t('pricing.colCacheWrite')}
              aria-label={t('pricing.colCacheWrite')}
              className="h-8 text-xs"
            />
            <div className="col-span-2 flex items-center gap-1 sm:col-span-1">
              <Button type="submit" size="sm" className="h-8 flex-1 text-xs" disabled={busy}>
                {t('common.save')}
              </Button>
              <Button
                type="button"
                variant="ghost"
                size="icon"
                className="h-8 w-8"
                disabled={busy}
                onClick={() => setAddingNew(false)}
                title={t('common.cancel')}
                aria-label={t('common.cancel')}
              >
                <X className="h-3.5 w-3.5" />
              </Button>
            </div>
          </form>
        )}

        <p className="mb-3 text-xs text-muted-foreground">{t('pricing.overrideScope')}</p>

        {notice && <p className="mb-2 text-xs text-emerald-700 dark:text-emerald-400">{notice}</p>}
        {error && <p className="mb-2 text-xs text-destructive">{error}</p>}

        <div className="overflow-x-auto rounded-xl border border-border">
          {/* Mobile Card List (<md): show all 4 prices and edit controls without horizontal table scrolling */}
          <div className="divide-y divide-border md:hidden">
            {loading && prices.length === 0 ? (
              <div className="px-3 py-8 text-center text-xs text-muted-foreground">
                {t('pricing.loading')}
              </div>
            ) : filtered.length === 0 ? (
              <div className="px-3 py-8 text-center text-xs text-muted-foreground">
                {t('pricing.empty')}
              </div>
            ) : (
              visibleItems.map((p) => {
                const isEditing = canEdit && editingPrice?.model === p.model;
                return (
                  <div key={p.model} className="space-y-2 p-3 text-xs">
                    <div className="flex items-start justify-between gap-2">
                      <div className="min-w-0 flex-1 space-y-1">
                        <div className="flex items-start gap-1.5 break-all font-mono font-medium text-foreground">
                          <ModelIcon model={p.model} className="mt-0.5 h-3.5 w-3.5" />
                          <span>{p.model}</span>
                        </div>
                        <div>
                          {p.is_override ? (
                            <Badge variant="warning">{t('pricing.override')}</Badge>
                          ) : (
                            <Badge variant="secondary">{p.source || 'litellm'}</Badge>
                          )}
                        </div>
                      </div>
                      {canEdit && (
                        <div className="flex shrink-0 items-center gap-1">
                          {isEditing ? (
                            <>
                              <Button
                                size="icon"
                                variant="ghost"
                                className="h-7 w-7 text-emerald-700 dark:text-emerald-400"
                                disabled={busy}
                                onClick={saveEdit}
                                title={t('common.save')}
                                aria-label={t('common.save')}
                              >
                                <Check className="h-3.5 w-3.5" />
                              </Button>
                              <Button
                                size="icon"
                                variant="ghost"
                                className="h-7 w-7"
                                disabled={busy}
                                onClick={() => setEditingPrice(null)}
                                title={t('pricing.cancelEdit')}
                                aria-label={t('pricing.cancelEdit')}
                              >
                                <X className="h-3.5 w-3.5" />
                              </Button>
                            </>
                          ) : (
                            <>
                              <Button
                                size="icon"
                                variant="ghost"
                                className="h-7 w-7"
                                disabled={busy}
                                onClick={() => startEdit(p)}
                                title={t('pricing.overrideRate')}
                                aria-label={t('pricing.overrideRate')}
                              >
                                <Pencil className="h-3.5 w-3.5" />
                              </Button>
                              {p.is_override && (
                                <Button
                                  size="icon"
                                  variant="ghost"
                                  className="h-7 w-7 text-muted-foreground hover:text-destructive"
                                  disabled={busy}
                                  onClick={() => handleResetOverride(p.model)}
                                  title={t('pricing.resetOverride')}
                                  aria-label={t('pricing.resetOverride')}
                                >
                                  <RotateCcw className="h-3.5 w-3.5" />
                                </Button>
                              )}
                            </>
                          )}
                        </div>
                      )}
                    </div>

                    <div className="grid grid-cols-2 gap-2 rounded-md bg-muted/40 p-2 font-mono tabular-nums">
                      <div>
                        <span className="block font-sans text-[10px] text-muted-foreground">
                          {t('pricing.colInput')}
                        </span>
                        {isEditing ? (
                          <Input
                            value={inPerM}
                            disabled={saving}
                            onChange={(e) => setInPerM(e.target.value)}
                            aria-label={`${p.model} ${t('pricing.colInput')}`}
                            className="mt-0.5 h-7 text-xs"
                          />
                        ) : (
                          <span>${perMillion(p.input_cost_per_token)}</span>
                        )}
                      </div>
                      <div>
                        <span className="block font-sans text-[10px] text-muted-foreground">
                          {t('pricing.colOutput')}
                        </span>
                        {isEditing ? (
                          <Input
                            value={outPerM}
                            disabled={saving}
                            onChange={(e) => setOutPerM(e.target.value)}
                            aria-label={`${p.model} ${t('pricing.colOutput')}`}
                            className="mt-0.5 h-7 text-xs"
                          />
                        ) : (
                          <span>${perMillion(p.output_cost_per_token)}</span>
                        )}
                      </div>
                      <div>
                        <span className="block font-sans text-[10px] text-muted-foreground">
                          {t('pricing.colCacheRead')}
                        </span>
                        {isEditing ? (
                          <Input
                            value={cacheReadPerM}
                            disabled={saving}
                            placeholder={t('pricing.cacheEstimate')}
                            onChange={(e) => setCacheReadPerM(e.target.value)}
                            aria-label={`${p.model} ${t('pricing.colCacheRead')}`}
                            className="mt-0.5 h-7 text-xs"
                          />
                        ) : hasCacheReadPrice(p) ? (
                          <span>${perMillion(p.cache_read_cost_per_token)}</span>
                        ) : (
                          <span title={t('pricing.cacheEstimate')}>
                            ≈${perMillion(p.input_cost_per_token, 0.25)}
                          </span>
                        )}
                      </div>
                      <div>
                        <span className="block font-sans text-[10px] text-muted-foreground">
                          {t('pricing.colCacheWrite')}
                        </span>
                        {isEditing ? (
                          <Input
                            value={cacheWritePerM}
                            disabled={saving}
                            onChange={(e) => setCacheWritePerM(e.target.value)}
                            aria-label={`${p.model} ${t('pricing.colCacheWrite')}`}
                            className="mt-0.5 h-7 text-xs"
                          />
                        ) : (
                          <span>${perMillion(p.cache_write_cost_per_token)}</span>
                        )}
                      </div>
                    </div>
                  </div>
                );
              })
            )}
          </div>

          <table className="hidden w-full min-w-[680px] text-left text-xs md:table">
            <thead className="sticky top-0 z-10 border-b border-border bg-muted/95 text-muted-foreground backdrop-blur-xs">
              <tr>
                <th className="whitespace-nowrap px-3 py-2 font-medium">{t('pricing.colModel')}</th>
                <th className="whitespace-nowrap px-3 py-2 text-right font-medium">{t('pricing.colInput')}</th>
                <th className="whitespace-nowrap px-3 py-2 text-right font-medium">{t('pricing.colOutput')}</th>
                <th className="whitespace-nowrap px-3 py-2 text-right font-medium">{t('pricing.colCacheRead')}</th>
                <th className="whitespace-nowrap px-3 py-2 text-right font-medium">{t('pricing.colCacheWrite')}</th>
                <th className="whitespace-nowrap px-3 py-2 font-medium">{t('pricing.colSource')}</th>
                {canEdit && (
                  <th className="whitespace-nowrap px-3 py-2 text-right font-medium">{t('pricing.colAction')}</th>
                )}
              </tr>
            </thead>
            <tbody className="divide-y divide-border">
              {loading && prices.length === 0 ? (
                <tr>
                  <td colSpan={colCount} className="px-3 py-8 text-center text-muted-foreground">
                    {t('pricing.loading')}
                  </td>
                </tr>
              ) : filtered.length === 0 ? (
                <tr>
                  <td colSpan={colCount} className="px-3 py-8 text-center text-muted-foreground">
                    {t('pricing.empty')}
                  </td>
                </tr>
              ) : (
                visibleItems.map((p) => {
                  const isEditing = canEdit && editingPrice?.model === p.model;
                  return (
                    <tr key={p.model} className="hover:bg-accent/40">
                      <td className="px-3 py-2 font-mono font-medium">
                        <span className="inline-flex items-center gap-2">
                          <ModelIcon model={p.model} className="h-3.5 w-3.5" />
                          <span>{p.model}</span>
                        </span>
                      </td>
                      <td className="px-3 py-2 text-right font-mono tabular-nums">
                        {isEditing ? (
                          <Input
                            value={inPerM}
                            disabled={saving}
                            onChange={(e) => setInPerM(e.target.value)}
                            aria-label={`${p.model} ${t('pricing.colInput')}`}
                            className="ml-auto h-7 w-20 text-right text-xs"
                          />
                        ) : (
                          `$${perMillion(p.input_cost_per_token)}`
                        )}
                      </td>
                      <td className="px-3 py-2 text-right font-mono tabular-nums">
                        {isEditing ? (
                          <Input
                            value={outPerM}
                            disabled={saving}
                            onChange={(e) => setOutPerM(e.target.value)}
                            aria-label={`${p.model} ${t('pricing.colOutput')}`}
                            className="ml-auto h-7 w-20 text-right text-xs"
                          />
                        ) : (
                          `$${perMillion(p.output_cost_per_token)}`
                        )}
                      </td>
                      <td className="px-3 py-2 text-right font-mono tabular-nums">
                        {isEditing ? (
                          <Input
                            value={cacheReadPerM}
                            disabled={saving}
                            placeholder={t('pricing.cacheEstimate')}
                            onChange={(e) => setCacheReadPerM(e.target.value)}
                            aria-label={`${p.model} ${t('pricing.colCacheRead')}`}
                            className="ml-auto h-7 w-20 text-right text-xs"
                          />
                        ) : (
                          hasCacheReadPrice(p) ? `$${perMillion(p.cache_read_cost_per_token)}` : (
                            <span title={t('pricing.cacheEstimate')}>≈${perMillion(p.input_cost_per_token, 0.25)}</span>
                          )
                        )}
                      </td>
                      <td className="px-3 py-2 text-right font-mono tabular-nums">
                        {isEditing ? (
                          <Input
                            value={cacheWritePerM}
                            disabled={saving}
                            onChange={(e) => setCacheWritePerM(e.target.value)}
                            aria-label={`${p.model} ${t('pricing.colCacheWrite')}`}
                            className="ml-auto h-7 w-20 text-right text-xs"
                          />
                        ) : (
                          `$${perMillion(p.cache_write_cost_per_token)}`
                        )}
                      </td>
                      <td className="px-3 py-2">
                        {p.is_override ? (
                          <Badge variant="warning">{t('pricing.override')}</Badge>
                        ) : (
                          <Badge variant="secondary">{p.source || 'litellm'}</Badge>
                        )}
                      </td>
                      {canEdit && (
                        <td className="px-3 py-2 text-right">
                          {isEditing ? (
                            <div className="inline-flex items-center gap-1">
                              <Button
                                size="icon"
                                variant="ghost"
                                className="h-7 w-7 text-emerald-700 dark:text-emerald-400"
                                disabled={busy}
                                onClick={saveEdit}
                                title={t('common.save')}
                                aria-label={t('common.save')}
                              >
                                <Check className="h-3.5 w-3.5" />
                              </Button>
                              <Button
                                size="icon"
                                variant="ghost"
                                className="h-7 w-7"
                                disabled={busy}
                                onClick={() => setEditingPrice(null)}
                                title={t('pricing.cancelEdit')}
                                aria-label={t('pricing.cancelEdit')}
                              >
                                <X className="h-3.5 w-3.5" />
                              </Button>
                            </div>
                          ) : (
                            <div className="inline-flex items-center gap-1">
                              <Button
                                size="icon"
                                variant="ghost"
                                className="h-7 w-7"
                                disabled={busy}
                                onClick={() => startEdit(p)}
                                title={t('pricing.overrideRate')}
                                aria-label={t('pricing.overrideRate')}
                              >
                                <Pencil className="h-3.5 w-3.5" />
                              </Button>
                              {p.is_override && (
                                <Button
                                  size="icon"
                                  variant="ghost"
                                  className="h-7 w-7 text-muted-foreground hover:text-destructive"
                                  disabled={busy}
                                  onClick={() => handleResetOverride(p.model)}
                                  title={t('pricing.resetOverride')}
                                  aria-label={t('pricing.resetOverride')}
                                >
                                  <RotateCcw className="h-3.5 w-3.5" />
                                </Button>
                              )}
                            </div>
                          )}
                        </td>
                      )}
                    </tr>
                  );
                })
              )}
            </tbody>
          </table>
        </div>

        {filtered.length > 0 && hasMore && (
          <div className="mt-4 flex items-center justify-between text-xs text-muted-foreground">
            <span>
              {t('pricing.showingCount', {
                visible: visibleItems.length,
                total: filtered.length,
              })}
            </span>
            <Button
              variant="outline"
              size="sm"
              onClick={() => setVisibleCount((prev) => prev + PAGE_SIZE)}
            >
              {t('pricing.showMore')}
            </Button>
          </div>
        )}
      </div>
    </ManagementPageShell>
  );
}
