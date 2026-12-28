import * as React from 'react';
import { CalendarClock, Gauge, Send, ShieldAlert } from 'lucide-react';
import { ManagementPageShell } from '@/components/ui/management-page-shell';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { useI18n } from '@/contexts/I18nContext';
import {
  fetchBudgets,
  fetchDeviceAlerts,
  fetchDevices,
  fetchNotificationChannels,
  fetchReportSchedules,
} from '@/lib/api';
import type {
  BudgetDTO,
  DeviceAlertDTO,
  DeviceRecord,
  NotificationChannelDTO,
  ReportScheduleDTO,
} from '@/types/api';
import { BudgetsTab } from './BudgetsTab';
import { ChannelsTab } from './ChannelsTab';
import { DeviceAlertsTab } from './DeviceAlertsTab';
import { ReportsTab } from './ReportsTab';

export type NotificationsTabKey = 'channels' | 'budgets' | 'reports' | 'deviceAlerts';

export interface NotificationsPageProps {
  initialTab?: NotificationsTabKey;
  currentUserId: string;
  isAdmin: boolean;
  userTeamGroup?: string;
  userShareTeamView?: boolean;
  onBudgetsChanged?: () => void;
}

export function NotificationsPage({
  initialTab = 'budgets',
  currentUserId,
  isAdmin,
  userTeamGroup,
  userShareTeamView,
  onBudgetsChanged,
}: NotificationsPageProps) {
  const { t } = useI18n();
  const [tab, setTab] = React.useState<string>(initialTab);
  const [channels, setChannels] = React.useState<NotificationChannelDTO[]>([]);
  const [budgets, setBudgets] = React.useState<BudgetDTO[]>([]);
  const [reports, setReports] = React.useState<ReportScheduleDTO[]>([]);
  const [deviceAlerts, setDeviceAlerts] = React.useState<DeviceAlertDTO[]>([]);
  const [devices, setDevices] = React.useState<DeviceRecord[]>([]);
  const [loading, setLoading] = React.useState(false);
  const [loadError, setLoadError] = React.useState<string | null>(null);

  React.useEffect(() => {
    setTab(initialTab);
  }, [initialTab]);

  const loadAll = React.useCallback(async (signal?: AbortSignal) => {
    setLoading(true);
    setLoadError(null);
    try {
      const [ch, bg, rp, da, dv] = await Promise.all([
        fetchNotificationChannels(signal),
        fetchBudgets(signal),
        fetchReportSchedules(signal),
        fetchDeviceAlerts(signal),
        fetchDevices(signal).catch(() => [] as DeviceRecord[]),
      ]);
      if (signal?.aborted) return;
      setChannels(ch);
      setBudgets(bg);
      setReports(rp);
      setDeviceAlerts(da);
      setDevices(dv);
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
    const controller = new AbortController();
    void loadAll(controller.signal);
    return () => controller.abort();
  }, [loadAll]);

  const handleReloadAll = React.useCallback(async () => {
    await loadAll();
    onBudgetsChanged?.();
  }, [loadAll, onBudgetsChanged]);

  return (
    <ManagementPageShell title={t('notify.title')} description={t('notify.desc')}>
      {loadError && (
        <div className="rounded-xl border border-destructive/30 bg-destructive/10 px-4 py-2.5 text-xs text-destructive">
          {loadError}
        </div>
      )}

      <div className="rounded-2xl border border-border bg-card p-4 sm:p-6">
        <Tabs value={tab} onValueChange={setTab}>
          <TabsList aria-label={t('notify.title')} className="h-auto flex-wrap gap-0.5">
            <TabsTrigger value="budgets" className="gap-1.5">
              <Gauge className="h-3.5 w-3.5" aria-hidden="true" />
              <span>{t('notify.tabBudgets')} ({budgets.length})</span>
            </TabsTrigger>
            <TabsTrigger value="reports" className="gap-1.5">
              <CalendarClock className="h-3.5 w-3.5" aria-hidden="true" />
              <span>{t('notify.tabReports')} ({reports.length})</span>
            </TabsTrigger>
            <TabsTrigger value="deviceAlerts" className="gap-1.5">
              <ShieldAlert className="h-3.5 w-3.5" aria-hidden="true" />
              <span>{t('notify.tabDeviceAlerts')} ({deviceAlerts.length})</span>
            </TabsTrigger>
            <TabsTrigger value="channels" className="gap-1.5">
              <Send className="h-3.5 w-3.5" aria-hidden="true" />
              <span>{t('notify.tabChannels')} ({channels.length})</span>
            </TabsTrigger>
          </TabsList>

          {loading &&
          channels.length === 0 &&
          budgets.length === 0 &&
          reports.length === 0 &&
          deviceAlerts.length === 0 ? (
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
              <TabsContent value="deviceAlerts">
                <DeviceAlertsTab
                  alerts={deviceAlerts}
                  channels={channels}
                  devices={devices}
                  currentUserId={currentUserId}
                  isAdmin={isAdmin}
                  onReload={handleReloadAll}
                />
              </TabsContent>
              <TabsContent value="channels">
                <ChannelsTab channels={channels} onReload={handleReloadAll} />
              </TabsContent>
            </>
          )}
        </Tabs>
      </div>
    </ManagementPageShell>
  );
}
