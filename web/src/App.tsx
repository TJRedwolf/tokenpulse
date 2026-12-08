import * as React from 'react';
import { Activity, DollarSign, LogOut, Moon, RefreshCw, Sun } from 'lucide-react';
import { LoginView } from '@/components/auth/LoginView';
import { ActivityHeatmap } from '@/components/dashboard/ActivityHeatmap';
import { BreakdownCharts } from '@/components/dashboard/BreakdownCharts';
import { FilterBar } from '@/components/dashboard/FilterBar';
import { KpiCards } from '@/components/dashboard/KpiCards';
import { TrendChart } from '@/components/dashboard/TrendChart';
import { AddDeviceModal } from '@/components/devices/AddDeviceModal';
import { DeviceGrid } from '@/components/devices/DeviceGrid';
import { EditDeviceModal } from '@/components/devices/EditDeviceModal';
import { PricingModal } from '@/components/pricing/PricingModal';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { AuthProvider, useAuth } from '@/contexts/AuthContext';
import { ThemeProvider, useTheme } from '@/contexts/ThemeContext';
import { ApiError, deleteDevice, fetchAnalytics } from '@/lib/api';
import type { AnalyticsQuery, AnalyticsResponse, DeviceSummary } from '@/types/api';

function Dashboard() {
  const { user, logout } = useAuth();
  const { theme, toggleTheme } = useTheme();

  const [query, setQuery] = React.useState<AnalyticsQuery>({ range: '30d' });
  const [data, setData] = React.useState<AnalyticsResponse | null>(null);
  const [loading, setLoading] = React.useState(false);
  const [error, setError] = React.useState<string | null>(null);

  const [addOpen, setAddOpen] = React.useState(false);
  const [pricingOpen, setPricingOpen] = React.useState(false);
  const [editingDevice, setEditingDevice] = React.useState<DeviceSummary | null>(null);
  const [deletingDevice, setDeletingDevice] = React.useState<DeviceSummary | null>(null);
  const [deleting, setDeleting] = React.useState(false);

  const loadAnalytics = React.useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const res = await fetchAnalytics(query);
      setData(res);
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        logout();
        return;
      }
      setError(err instanceof Error ? err.message : 'Failed to load analytics');
    } finally {
      setLoading(false);
    }
  }, [query, logout]);

  React.useEffect(() => {
    loadAnalytics();
  }, [loadAnalytics]);

  React.useEffect(() => {
    const timer = setInterval(loadAnalytics, 30_000);
    return () => clearInterval(timer);
  }, [loadAnalytics]);

  async function confirmDelete() {
    if (!deletingDevice) return;
    setDeleting(true);
    try {
      await deleteDevice(deletingDevice.device_id);
      setDeletingDevice(null);
      loadAnalytics();
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to delete device');
    } finally {
      setDeleting(false);
    }
  }

  const role = user?.role || 'member';

  return (
    <div className="min-h-screen bg-background text-foreground">
      {/* Top Bar */}
      <header className="sticky top-0 z-30 border-b border-border bg-card/85 backdrop-blur-md">
        <div className="mx-auto flex h-14 max-w-7xl items-center justify-between px-4 sm:px-6">
          <div className="flex items-center gap-2.5">
            <div className="flex h-8 w-8 items-center justify-center rounded-md bg-primary/15 text-primary">
              <Activity className="h-4 w-4" />
            </div>
            <span className="text-sm font-bold tracking-tight">TokenPulse</span>
            <Badge variant={role === 'admin' ? 'default' : 'secondary'} className="ml-1">
              {role}
            </Badge>
          </div>

          <div className="flex items-center gap-2">
            <span className="hidden text-xs text-muted-foreground sm:inline">
              {user?.name || user?.email || user?.username}
            </span>

            <Button variant="outline" size="sm" onClick={() => setPricingOpen(true)}>
              <DollarSign className="h-3.5 w-3.5" />
              <span className="hidden sm:inline">Pricing</span>
            </Button>

            <Button
              variant="outline"
              size="icon"
              onClick={loadAnalytics}
              disabled={loading}
              title="Refresh"
            >
              <RefreshCw className={`h-4 w-4 ${loading ? 'animate-spin' : ''}`} />
            </Button>

            <Button variant="outline" size="icon" onClick={toggleTheme} title="Toggle theme">
              {theme === 'dark' ? <Sun className="h-4 w-4" /> : <Moon className="h-4 w-4" />}
            </Button>

            <Button variant="ghost" size="icon" onClick={logout} title="Sign out">
              <LogOut className="h-4 w-4" />
            </Button>
          </div>
        </div>
      </header>

      {/* Main Content */}
      <main className="mx-auto max-w-7xl space-y-5 px-4 py-6 sm:px-6">
        <FilterBar query={query} filters={data?.filters} onChange={setQuery} />

        {error && (
          <div className="rounded-lg border border-destructive/30 bg-destructive/10 px-4 py-2.5 text-xs text-destructive">
            {error}
          </div>
        )}

        <KpiCards kpi={data?.kpi} devices={data?.by_device} />

        <TrendChart data={data?.timeseries ?? []} />

        <BreakdownCharts byTool={data?.by_tool ?? []} byModel={data?.by_model ?? []} />

        <ActivityHeatmap data={data?.heatmap ?? []} />

        <DeviceGrid
          devices={data?.by_device ?? []}
          onAddDevice={() => setAddOpen(true)}
          onEditDevice={(d) => setEditingDevice(d)}
          onDeleteDevice={(d) => setDeletingDevice(d)}
        />
      </main>

      {/* Modals */}
      <AddDeviceModal
        open={addOpen}
        onOpenChange={setAddOpen}
        onCreated={loadAnalytics}
      />

      <EditDeviceModal
        device={editingDevice}
        open={Boolean(editingDevice)}
        onOpenChange={(open) => {
          if (!open) setEditingDevice(null);
        }}
        onSaved={loadAnalytics}
      />

      <PricingModal
        open={pricingOpen}
        onOpenChange={setPricingOpen}
        onUpdated={loadAnalytics}
      />

      <Dialog
        open={Boolean(deletingDevice)}
        onOpenChange={(open) => {
          if (!open) setDeletingDevice(null);
        }}
      >
        <DialogContent onClose={() => setDeletingDevice(null)}>
          <DialogHeader>
            <DialogTitle>Delete Device</DialogTitle>
            <DialogDescription>
              Are you sure you want to remove{' '}
              <span className="font-semibold text-foreground">
                {deletingDevice?.device_name || deletingDevice?.device_id}
              </span>
              ? Its agent token will be revoked immediately.
            </DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button variant="outline" onClick={() => setDeletingDevice(null)}>
              Cancel
            </Button>
            <Button variant="destructive" onClick={confirmDelete} disabled={deleting}>
              {deleting ? 'Deleting...' : 'Delete'}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}

function AppRouter() {
  const { isAuthenticated } = useAuth();
  return isAuthenticated ? <Dashboard /> : <LoginView />;
}

export function App() {
  return (
    <ThemeProvider>
      <AuthProvider>
        <AppRouter />
      </AuthProvider>
    </ThemeProvider>
  );
}

export default App;
