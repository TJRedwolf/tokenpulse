import * as React from 'react';
import { Languages, Moon, Sun } from 'lucide-react';
import { BrandLogo } from '@/components/ui/brand-logo';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { useAuth } from '@/contexts/AuthContext';
import { useI18n } from '@/contexts/I18nContext';
import { useTheme } from '@/contexts/ThemeContext';

export function LoginView() {
  const { login } = useAuth();
  const { theme, toggleTheme } = useTheme();
  const { locale, toggleLocale, t } = useI18n();
  const [identity, setIdentity] = React.useState('');
  const [password, setPassword] = React.useState('');
  const [loading, setLoading] = React.useState(false);
  const [error, setError] = React.useState<string | null>(null);
  const idPrefix = React.useId();
  const identityId = `${idPrefix}-identity`;
  const passwordId = `${idPrefix}-password`;

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    if (loading) return;
    setLoading(true);
    setError(null);
    try {
      await login(identity.trim(), password);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('login.invalidCredentials'));
    } finally {
      setLoading(false);
    }
  }

  return (
    <div className="flex min-h-screen flex-col items-center justify-center bg-background p-4">
      <div className="absolute right-4 top-4 flex items-center gap-1">
        <Button
          variant="ghost"
          size="sm"
          onClick={toggleLocale}
          title={t('common.toggleLanguage')}
          className="gap-1 px-2 text-xs text-muted-foreground hover:text-foreground"
        >
          <Languages className="h-3.5 w-3.5" />
          <span>{locale === 'zh' ? '中' : 'EN'}</span>
        </Button>
        <Button
          variant="ghost"
          size="icon"
          onClick={toggleTheme}
          title={t('common.toggleTheme')}
          aria-label={t('common.toggleTheme')}
          className="text-muted-foreground hover:text-foreground"
        >
          {theme === 'dark' ? <Sun className="h-4 w-4" /> : <Moon className="h-4 w-4" />}
        </Button>
      </div>

      <Card className="w-full max-w-sm border-border bg-card shadow-none">
        <CardHeader className="space-y-1.5 text-center">
          <div className="flex items-center justify-center gap-2">
            <BrandLogo className="h-6 w-6" />
            <CardTitle className="text-lg tracking-tight">TokenPulse</CardTitle>
          </div>
          <CardDescription>{t('login.subtitle')}</CardDescription>
        </CardHeader>

        <CardContent>
          <form onSubmit={handleSubmit} className="space-y-3">
            <div>
              <label htmlFor={identityId} className="mb-1 block text-xs font-medium">
                {t('login.identity')}
              </label>
              <Input
                id={identityId}
                value={identity}
                onChange={(e) => setIdentity(e.target.value)}
                placeholder={t('login.identityPlaceholder')}
                autoComplete="username"
                required
              />
            </div>

            <div>
              <label htmlFor={passwordId} className="mb-1 block text-xs font-medium">
                {t('login.password')}
              </label>
              <Input
                id={passwordId}
                type="password"
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                placeholder="••••••••"
                autoComplete="current-password"
                required
              />
            </div>

            {error && (
              <div className="rounded-md border border-destructive/30 bg-destructive/10 px-3 py-2 text-xs text-destructive">
                {error}
              </div>
            )}

            <Button type="submit" className="w-full" disabled={loading}>
              {loading ? t('login.submitting') : t('login.submit')}
            </Button>
          </form>
        </CardContent>
      </Card>
    </div>
  );
}
