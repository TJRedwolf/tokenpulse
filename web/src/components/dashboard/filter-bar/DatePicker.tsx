import * as React from 'react';
import { CalendarDays, ChevronDown } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { useI18n } from '@/contexts/I18nContext';
import {
  CALENDAR_RANGES,
  FIRST_DATE,
  ROLLING_RANGES,
  validDateRange,
  withPreset,
  zonedDate,
} from '@/lib/analyticsQuery';
import type { AnalyticsQuery } from '@/types/api';

export interface DatePickerProps {
  query: AnalyticsQuery;
  onChange: (next: AnalyticsQuery) => void;
}

export function DatePicker({ query, onChange }: DatePickerProps) {
  const { t } = useI18n();
  const [open, setOpen] = React.useState(false);
  const [from, setFrom] = React.useState('');
  const [to, setTo] = React.useState('');
  const today = zonedDate(Date.now(), query.tz);
  const valid = validDateRange(from, to, today);
  const active = !ROLLING_RANGES.some((range) => range === query.range);
  return (
    <>
      <Button
        size="sm"
        variant={active ? 'default' : 'outline'}
        aria-haspopup="dialog"
        aria-expanded={open}
        className="h-8 shrink-0 whitespace-nowrap px-2.5 text-xs"
        onClick={() => {
          setFrom(query.from ?? today);
          setTo(query.to ?? today);
          setOpen(true);
        }}
      >
        <CalendarDays className="h-3.5 w-3.5 shrink-0" aria-hidden />
        <span>{active ? t(`filter.range.${query.range}`) : t('filter.range.custom')}</span>
        <ChevronDown className="h-3 w-3 shrink-0 opacity-75" aria-hidden />
      </Button>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent
          className="max-w-sm p-5 max-sm:fixed max-sm:inset-x-0 max-sm:bottom-0 max-sm:max-w-none max-sm:rounded-b-none"
          onClose={() => setOpen(false)}
        >
          <DialogHeader>
            <DialogTitle>{t('filter.dateTitle')}</DialogTitle>
            <p className="text-xs text-muted-foreground">{query.tz} · {t('filter.weekStart')}</p>
          </DialogHeader>
          <div className="mb-4 grid grid-cols-2 gap-2">
            {CALENDAR_RANGES.map((range) => (
              <Button
                key={range}
                size="sm"
                variant={range === query.range ? 'default' : 'outline'}
                onClick={() => {
                  onChange(withPreset(query, range));
                  setOpen(false);
                }}
              >
                {t(`filter.range.${range}`)}
              </Button>
            ))}
          </div>
          <form
            onSubmit={(event) => {
              event.preventDefault();
              if (!valid) return;
              onChange({ ...query, range: 'custom', from, to });
              setOpen(false);
            }}
          >
            <div className="grid gap-2 min-[370px]:grid-cols-2">
              <label className="min-w-0 space-y-1 text-xs">
                <span>{t('filter.from')}</span>
                <Input
                  type="date"
                  className="min-w-0 px-2"
                  min={FIRST_DATE}
                  max={today}
                  required
                  value={from}
                  onChange={(event) => setFrom(event.target.value)}
                />
              </label>
              <label className="min-w-0 space-y-1 text-xs">
                <span>{t('filter.to')}</span>
                <Input
                  type="date"
                  className="min-w-0 px-2"
                  min={from || FIRST_DATE}
                  max={today}
                  required
                  value={to}
                  onChange={(event) => setTo(event.target.value)}
                />
              </label>
            </div>
            {!valid && <p role="alert" className="mt-2 text-xs text-destructive">{t('filter.invalidDates')}</p>}
            <DialogFooter>
              <Button variant="outline" size="sm" onClick={() => setOpen(false)}>{t('common.cancel')}</Button>
              <Button size="sm" type="submit" disabled={!valid}>{t('filter.applyDates')}</Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
    </>
  );
}
