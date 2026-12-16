import * as React from 'react';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { useI18n } from '@/contexts/I18nContext';
import {
  fetchBudgets,
  fetchNotificationChannels,
  fetchReportSchedules,
} from '@/lib/api';
import type {
  BudgetDTO,
  NotificationChannelDTO,
  ReportScheduleDTO,
} from '@/types/api';
import { BudgetsTab } from './BudgetsTab';
import { ChannelsTab } from './ChannelsTab';
import { ReportsTab } from './ReportsTab';

export type NotificationsTabKey = 'channels' | 'budgets' | 'reports';

interface NotificationsModalProps {
  open: boolean;
  initialTab?: NotificationsTabKey;
  onOpenChange: (open: boolean) => void;
  isAdmin: boolean;
  userTeamGroup?: string;
  userShareTeamView?: boolean;
  onBudgetsChanged?: () => void;
}

export function NotificationsModal({
  open,
  initialTab = 'budgets',
  onOpenChange,
  isAdmin,
  userTeamGroup,
  userShareTeamView,
  onBudgetsChanged,
}: NotificationsModalProps) {
  const { t } = useI18n();
  const [tab, setTab] = React.useState<string>(initialTab);
  const [channels, setChannels] = React.useState<NotificationChannelDTO[]>([]);
  const [budgets, setBudgets] = React.useState<BudgetDTO[]>([]);
  const [reports, setReports] = React.useState<ReportScheduleDTO[]>([]);
  const [loading, setLoading] = React.useState(false);
  const [loadError, setLoadError] = React.useState<string | null>(null);

  React.useEffect(() => {
    if (open) {
      setTab(initialTab);
    }
  }, [open, initialTab]);

  const loadAll = React.useCallback(async (signal?: AbortSignal) => {
    setLoading(true);
    setLoadError(null);
    try {
      const [ch, bg, rp] = await Promise.all([
        fetchNotificationChannels(signal),
        fetchBudgets(signal),
        fetchReportSchedules(signal),
      ]);
      if (signal?.aborted) return;
      setChannels(ch);
      setBudgets(bg);
      setReports(rp);
    } catch (err) {
      if (signal?.aborted) return;
      setLoadError(err instanceof Error ? err.message : t('notify.loadFailed'));
    } finally {
      if (!signal?.aborted) {
        setLoading(false);
      }
    }
  }, [t]);

  React.useEffect(() => {
    if (!open) return;
    const controller = new AbortController();
    void loadAll(controller.signal);
    return () => controller.abort();
  }, [open, loadAll]);

  const handleReloadAll = React.useCallback(async () => {
    await loadAll();
    onBudgetsChanged?.();
  }, [loadAll, onBudgetsChanged]);

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        className="max-h-[85vh] max-w-3xl overflow-y-auto p-4 sm:p-6"
        onClose={() => onOpenChange(false)}
      >
        <DialogHeader>
          <DialogTitle>{t('notify.title')}</DialogTitle>
          <DialogDescription className="leading-relaxed">
            {t('notify.desc')}
          </DialogDescription>
        </DialogHeader>

        {loadError && (
          <div className="rounded-md border border-destructive/30 bg-destructive/10 px-3 py-2 text-xs text-destructive">
            {loadError}
          </div>
        )}

        <Tabs value={tab} onValueChange={setTab} className="mt-2">
          <TabsList aria-label={t('notify.title')}>
            <TabsTrigger value="budgets">
              {t('notify.tabBudgets')} ({budgets.length})
            </TabsTrigger>
            <TabsTrigger value="reports">
              {t('notify.tabReports')} ({reports.length})
            </TabsTrigger>
            <TabsTrigger value="channels">
              {t('notify.tabChannels')} ({channels.length})
            </TabsTrigger>
          </TabsList>

          {loading && channels.length === 0 && budgets.length === 0 && reports.length === 0 ? (
            <div className="mt-4 space-y-2">
              <div className="h-14 animate-pulse rounded-lg bg-muted/60" />
              <div className="h-14 animate-pulse rounded-lg bg-muted/60" />
            </div>
          ) : (
            <>
              <TabsContent value="budgets">
                <BudgetsTab
                  budgets={budgets}
                  channels={channels}
                  isAdmin={isAdmin}
                  userTeamGroup={userTeamGroup}
                  userShareTeamView={userShareTeamView}
                  onReload={handleReloadAll}
                />
              </TabsContent>
              <TabsContent value="reports">
                <ReportsTab
                  reports={reports}
                  channels={channels}
                  isAdmin={isAdmin}
                  userTeamGroup={userTeamGroup}
                  userShareTeamView={userShareTeamView}
                  onReload={handleReloadAll}
                />
              </TabsContent>
              <TabsContent value="channels">
                <ChannelsTab channels={channels} onReload={handleReloadAll} />
              </TabsContent>
            </>
          )}
        </Tabs>
      </DialogContent>
    </Dialog>
  );
}
