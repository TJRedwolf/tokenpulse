import * as React from 'react';
import { Eye, EyeOff, Languages, Laptop, Lock, Moon, ShieldCheck, Sun } from 'lucide-react';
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
  const [showPassword, setShowPassword] = React.useState(false);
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
    <div className="bg-telemetry-backdrop relative flex min-h-screen flex-col items-center justify-center bg-background p-4">
      <div className="absolute right-4 top-4 inline-flex items-center gap-0.5 rounded-lg border border-border bg-card/85 p-0.5 shadow-2xs backdrop-blur-xs">
        <Button
          variant="ghost"
          size="sm"
          onClick={toggleLocale}
          title={t('common.toggleLanguage')}
          className="h-7 gap-1 px-2 text-xs text-muted-foreground hover:text-foreground"
        >
          <Languages className="h-3.5 w-3.5" />
          <span>{locale === 'zh' ? '中' : 'EN'}</span>
        </Button>
        <span aria-hidden="true" className="h-3.5 w-px bg-border" />
        <Button
          variant="ghost"
          size="icon"
          onClick={toggleTheme}
          title={t('common.toggleTheme')}
          aria-label={t('common.toggleTheme')}
          className="h-7 w-7 text-muted-foreground hover:text-foreground"
        >
          {theme === 'dark' ? <Sun className="h-3.5 w-3.5" /> : <Moon className="h-3.5 w-3.5" />}
        </Button>
      </div>

      <div className="w-full max-w-sm space-y-4">
        <Card className="w-full border-border bg-card/95 shadow-sm backdrop-blur-xs dark:bg-card/90 dark:shadow-[inset_0_1px_0_0_rgba(255,255,255,0.05),0_12px_32px_rgba(0,0,0,0.45)]">
          <CardHeader className="space-y-1.5 pb-3 pt-6 text-center">
            <div className="flex items-center justify-center gap-2.5">
              <BrandLogo className="h-6 w-6" />
              <CardTitle className="text-lg font-semibold tracking-tight">TokenPulse</CardTitle>
            </div>
            <CardDescription>{t('login.subtitle')}</CardDescription>
          </CardHeader>

          <CardContent className="pb-6">
            <form onSubmit={handleSubmit} className="space-y-3.5">
              <div>
                <label htmlFor={identityId} className="mb-1.5 block text-xs font-medium text-foreground/90">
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
                <label htmlFor={passwordId} className="mb-1.5 block text-xs font-medium text-foreground/90">
                  {t('login.password')}
                </label>
                <div className="relative">
                  <Input
                    id={passwordId}
                    type={showPassword ? 'text' : 'password'}
                    value={password}
                    onChange={(e) => setPassword(e.target.value)}
                    placeholder="••••••••"
                    autoComplete="current-password"
                    className="pr-9"
                    required
                  />
                  <button
                    type="button"
                    onClick={() => setShowPassword((prev) => !prev)}
                    aria-label={showPassword ? t('login.hidePassword') : t('login.showPassword')}
                    title={showPassword ? t('login.hidePassword') : t('login.showPassword')}
                    className="absolute right-1.5 top-1/2 -translate-y-1/2 cursor-pointer rounded p-1 text-muted-foreground transition-colors hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                  >
                    {showPassword ? <EyeOff className="h-3.5 w-3.5" /> : <Eye className="h-3.5 w-3.5" />}
                  </button>
                </div>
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

        <div className="flex flex-wrap items-center justify-center gap-x-3 gap-y-1 text-[11px] text-muted-foreground/85">
          <span className="inline-flex items-center gap-1">
            <ShieldCheck className="h-3 w-3 text-brand" aria-hidden="true" />
            <span>{t('login.trustReadOnly')}</span>
          </span>
          <span aria-hidden="true" className="opacity-45">·</span>
          <span className="inline-flex items-center gap-1">
            <Lock className="h-3 w-3 text-brand" aria-hidden="true" />
            <span>{t('login.trustPrivacy')}</span>
          </span>
          <span aria-hidden="true" className="opacity-45">·</span>
          <span className="inline-flex items-center gap-1">
            <Laptop className="h-3 w-3 text-brand" aria-hidden="true" />
            <span>{t('login.trustMultiDevice')}</span>
          </span>
        </div>
      </div>
    </div>
  );
}
