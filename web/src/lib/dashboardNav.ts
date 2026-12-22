export type MonitoringTab = 'overview' | 'analytics' | 'devices';
export type ManagementTab = 'notifications' | 'pricing' | 'updates' | 'cards';
export type DashboardTab = MonitoringTab | ManagementTab;

export const MONITORING_TABS: readonly MonitoringTab[] = ['overview', 'analytics', 'devices'];
export const MANAGEMENT_TABS: readonly ManagementTab[] = [
  'notifications',
  'pricing',
  'updates',
  'cards',
];
export const AUTH_ONLY_TABS: ReadonlySet<DashboardTab> = new Set<DashboardTab>([
  'notifications',
  'cards',
]);

const ALL_TABS: ReadonlySet<string> = new Set<string>([...MONITORING_TABS, ...MANAGEMENT_TABS]);

export function isMonitoringTab(tab: DashboardTab): tab is MonitoringTab {
  return tab === 'overview' || tab === 'analytics' || tab === 'devices';
}

export function isManagementTab(tab: DashboardTab): tab is ManagementTab {
  return !isMonitoringTab(tab);
}

export function canAccessTab(tab: DashboardTab, isAuthenticated: boolean): boolean {
  if (!isAuthenticated && AUTH_ONLY_TABS.has(tab)) {
    return false;
  }
  return true;
}

export function parseTabFromSearch(search: string, isAuthenticated: boolean): DashboardTab {
  const params = new URLSearchParams(search);
  const raw = params.get('tab');
  if (!raw || !ALL_TABS.has(raw)) {
    return 'overview';
  }
  const tab = raw as DashboardTab;
  return canAccessTab(tab, isAuthenticated) ? tab : 'overview';
}
