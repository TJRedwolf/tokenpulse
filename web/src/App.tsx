import * as React from 'react';
import { Activity } from 'lucide-react';
import { LoginView } from '@/components/auth/LoginView';
import { AuthProvider, useAuth } from '@/contexts/AuthContext';
import { CurrencyProvider } from '@/contexts/CurrencyContext';
import { I18nProvider } from '@/contexts/I18nContext';
import { ThemeProvider } from '@/contexts/ThemeContext';

const Dashboard = React.lazy(() =>
  import('@/components/dashboard/Dashboard').then((m) => ({ default: m.Dashboard }))
);

function LoadingScreen() {
  return (
    <div className="flex min-h-screen items-center justify-center bg-background">
      <Activity className="h-5 w-5 animate-pulse text-muted-foreground" />
    </div>
  );
}

function AppRouter() {
  const {
    user,
    isAuthenticated,
    publicReadOnly,
    configLoaded,
    fxRates,
    fxSources,
    fxUpdatedAt,
    fxSyncEnabled,
  } = useAuth();
  if (!isAuthenticated && !configLoaded) {
    return <LoadingScreen />;
  }
  if (isAuthenticated || publicReadOnly) {
    return (
      <CurrencyProvider
        serverRates={fxRates}
        serverSources={fxSources}
        serverUpdatedAt={fxUpdatedAt}
        fxSyncEnabled={fxSyncEnabled}
        canRefresh={isAuthenticated}
      >
        <React.Suspense fallback={<LoadingScreen />}>
          <Dashboard key={isAuthenticated ? `user:${user?.id ?? ''}` : 'guest'} />
        </React.Suspense>
      </CurrencyProvider>
    );
  }
  return <LoginView />;
}

export function App() {
  return (
    <I18nProvider>
      <ThemeProvider>
        <AuthProvider>
          <AppRouter />
        </AuthProvider>
      </ThemeProvider>
    </I18nProvider>
  );
}

export default App;
