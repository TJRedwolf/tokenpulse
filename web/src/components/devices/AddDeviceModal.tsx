import * as React from 'react';
import { Check, Copy, Terminal } from 'lucide-react';
import { OsPlatformIcon } from '@/components/icons/PlatformIcon';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { useI18n } from '@/contexts/I18nContext';
import { createDevice } from '@/lib/api';
import { copyTextToClipboard } from '@/lib/clipboard';
import { resolveDockerHubUrl } from '@/lib/dockerHubUrl';
import { escapeYamlDoubleQuoted, quoteBashSingle, quotePowerShellSingle } from '@/lib/shellEscape';
import type { CreateDeviceResponse } from '@/types/api';

interface AddDeviceModalProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onCreated: () => void;
}

function generateWebhookToken(): string {
  if (typeof window === 'undefined' || !window.crypto?.getRandomValues) {
    return '';
  }
  const bytes = new Uint8Array(32);
  window.crypto.getRandomValues(bytes);
  return Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('');
}

function CopyBlock({ code }: { code: string }) {
  const { t } = useI18n();
  const [copied, setCopied] = React.useState(false);
  const [canScrollRight, setCanScrollRight] = React.useState(false);
  const preRef = React.useRef<HTMLPreElement | null>(null);
  const copyTimerRef = React.useRef<number | null>(null);

  React.useEffect(() => {
    return () => {
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current);
      }
    };
  }, []);

  const updateScrollCue = React.useCallback(() => {
    const el = preRef.current;
    if (!el) return;
    setCanScrollRight(el.scrollWidth - el.clientWidth - el.scrollLeft > 2);
  }, []);

  React.useEffect(() => {
    updateScrollCue();
    const el = preRef.current;
    if (!el) return;
    window.addEventListener('resize', updateScrollCue);
    let observer: ResizeObserver | undefined;
    if (typeof ResizeObserver !== 'undefined') {
      observer = new ResizeObserver(updateScrollCue);
      observer.observe(el);
    }
    return () => {
      window.removeEventListener('resize', updateScrollCue);
      observer?.disconnect();
    };
  }, [code, updateScrollCue]);

  async function handleCopy() {
    if (await copyTextToClipboard(code)) {
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current);
      }
      setCopied(true);
      copyTimerRef.current = window.setTimeout(() => {
        copyTimerRef.current = null;
        setCopied(false);
      }, 1800);
    }
  }

  return (
    <div className="relative overflow-hidden rounded-lg border border-border bg-muted/60">
      <Button
        variant="outline"
        size="sm"
        onClick={handleCopy}
        className="absolute right-2 top-2 z-10 h-7 bg-card/90 px-2 text-[11px] backdrop-blur-xs"
      >
        {copied ? (
          <>
            <Check className="h-3 w-3 text-emerald-500" />
            {t('common.copied')}
          </>
        ) : (
          <>
            <Copy className="h-3 w-3" />
            {t('common.copy')}
          </>
        )}
      </Button>
      <pre
        ref={preRef}
        onScroll={updateScrollCue}
        className="overflow-x-auto px-3 pt-3 pb-3.5 pr-20 text-[11px] leading-relaxed font-mono text-foreground"
      >
        {code}
      </pre>
      {canScrollRight && (
        <span
          aria-hidden="true"
          className="pointer-events-none absolute inset-y-0 right-0 w-7 bg-gradient-to-l from-muted/90 via-muted/60 to-transparent"
        />
      )}
    </div>
  );
}

export function AddDeviceModal({ open, onOpenChange, onCreated }: AddDeviceModalProps) {
  const { t } = useI18n();
  const idPrefix = React.useId();
  const hubUrl = typeof window !== 'undefined' ? window.location.origin : 'http://localhost:8090';
  const defaultDockerHub = resolveDockerHubUrl(hubUrl);
  const [name, setName] = React.useState('');
  const [groupName, setGroupName] = React.useState('');
  const [tagsInput, setTagsInput] = React.useState('');
  const [submitting, setSubmitting] = React.useState(false);
  const [error, setError] = React.useState<string | null>(null);
  const [created, setCreated] = React.useState<CreateDeviceResponse | null>(null);
  const [tab, setTab] = React.useState('docker');
  const [includeWatchtower, setIncludeWatchtower] = React.useState(false);
  const [webhookToken, setWebhookToken] = React.useState(generateWebhookToken);
  const [dockerHubUrl, setDockerHubUrl] = React.useState(defaultDockerHub.url);

  function resetAndClose() {
    if (submitting) return;
    setName('');
    setGroupName('');
    setTagsInput('');
    setError(null);
    setCreated(null);
    setTab('docker');
    setIncludeWatchtower(false);
    setWebhookToken(generateWebhookToken());
    setDockerHubUrl(defaultDockerHub.url);
    onOpenChange(false);
  }

  async function handleCreate(e: React.FormEvent) {
    e.preventDefault();
    if (submitting) return;
    setSubmitting(true);
    setError(null);
    try {
      const tags = tagsInput
        .split(',')
        .map((s) => s.trim())
        .filter(Boolean);
      const res = await createDevice({
        name: name.trim(),
        group_name: groupName.trim() || undefined,
        tags: tags.length > 0 ? tags : undefined,
      });
      setCreated(res);
      onCreated();
    } catch (err) {
      setError(err instanceof Error ? err.message : t('addDevice.createFailed'));
    } finally {
      setSubmitting(false);
    }
  }

  const deviceName = created?.name || name || 'my-workstation';
  const deviceToken = created?.device_token || '<DEVICE_TOKEN>';
  const effectiveDockerHubUrl = dockerHubUrl.trim() || defaultDockerHub.url;
  let effectiveDockerHost = '';
  try {
    effectiveDockerHost = new URL(effectiveDockerHubUrl).hostname.toLowerCase().replace(/^\[|\]$/g, '');
  } catch {
    // Keep an empty host for malformed user input; YAML escaping still protects the snippet.
  }
  const usesHostGateway = effectiveDockerHost === 'host.docker.internal';
  const yamlDockerHubUrl = escapeYamlDoubleQuoted(effectiveDockerHubUrl);
  const yamlDeviceToken = escapeYamlDoubleQuoted(deviceToken);
  const yamlDeviceName = escapeYamlDoubleQuoted(deviceName);
  const hostGatewayLines = usesHostGateway
    ? `    extra_hosts:
      - "host.docker.internal:host-gateway"
`
    : '';

  const composeYaml = includeWatchtower
    ? `services:
  tokenpulse-agent:
    image: ghcr.io/tjredwolf/tokenpulse-agent:latest
    container_name: tokenpulse-agent
${hostGatewayLines}    restart: unless-stopped
    read_only: true
    tmpfs:
      - /tmp
    security_opt:
      - no-new-privileges:true
    cap_drop:
      - ALL
    cap_add:
      - DAC_READ_SEARCH
    labels:
      - "com.centurylinklabs.watchtower.enable=true"
      - "com.centurylinklabs.watchtower.scope=tokenpulse-agent"
    environment:
      TOKENPULSE_URL: "${yamlDockerHubUrl}"
      TOKENPULSE_TOKEN: "${yamlDeviceToken}"
      TOKENPULSE_NAME: "${yamlDeviceName}"
      AGENT_HOST_HOME: "/host-home"
      TOKENPULSE_UPDATER_WEBHOOK_URL: "http://watchtower:8080/v1/update"
      TOKENPULSE_UPDATER_WEBHOOK_TOKEN: "${webhookToken}"
    volumes:
      - ~:/host-home:ro
      - agent_state:/var/lib/tokenpulse

  watchtower:
    image: containrrr/watchtower:1.7.1
    container_name: tokenpulse-agent-watchtower
    restart: unless-stopped
    security_opt:
      - no-new-privileges:true
    cap_drop:
      - ALL
    command: --http-api-update --label-enable --cleanup --no-startup-message --scope tokenpulse-agent
    environment:
      DOCKER_API_VERSION: "1.44"
      WATCHTOWER_HTTP_API_TOKEN: "${webhookToken}"
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock

volumes:
  agent_state:`
    : `services:
  tokenpulse-agent:
    image: ghcr.io/tjredwolf/tokenpulse-agent:latest
    container_name: tokenpulse-agent
${hostGatewayLines}    restart: unless-stopped
    read_only: true
    tmpfs:
      - /tmp
    security_opt:
      - no-new-privileges:true
    cap_drop:
      - ALL
    cap_add:
      - DAC_READ_SEARCH
    environment:
      TOKENPULSE_URL: "${yamlDockerHubUrl}"
      TOKENPULSE_TOKEN: "${yamlDeviceToken}"
      TOKENPULSE_NAME: "${yamlDeviceName}"
      AGENT_HOST_HOME: "/host-home"
    volumes:
      - ~:/host-home:ro
      - agent_state:/var/lib/tokenpulse

volumes:
  agent_state:`;

  const dockerComposeSnippet = `(
set -eu
umask 077
mkdir -p ~/tokenpulse-agent
cd ~/tokenpulse-agent
chmod 700 .
tmp=$(mktemp ./docker-compose.yml.XXXXXX)
trap 'rm -f "$tmp"' EXIT
cat > "$tmp" <<'EOF'
${composeYaml}
EOF
mv -f "$tmp" docker-compose.yml
docker compose pull && docker compose up -d
)`;

  const bashInstallSnippet = `curl -fsSL ${quoteBashSingle(`${hubUrl}/install.sh`)} | bash -s -- \\
  --url ${quoteBashSingle(hubUrl)} \\
  --token ${quoteBashSingle(deviceToken)} \\
  --name ${quoteBashSingle(deviceName)}`;

  const psInstallSnippet = `irm ${quotePowerShellSingle(`${hubUrl}/install.ps1`)} | iex;
Install-TokenPulseAgent -Url ${quotePowerShellSingle(hubUrl)} -Token ${quotePowerShellSingle(deviceToken)} -Name ${quotePowerShellSingle(deviceName)}`;

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next) resetAndClose();
        else onOpenChange(true);
      }}
    >
      <DialogContent className="max-w-2xl pb-7" onClose={resetAndClose}>
        <DialogHeader>
          <DialogTitle>{created ? t('addDevice.createdTitle') : t('addDevice.title')}</DialogTitle>
          <DialogDescription>
            {created ? t('addDevice.createdDesc') : t('addDevice.desc')}
          </DialogDescription>
        </DialogHeader>

        {!created ? (
          <form onSubmit={handleCreate} className="space-y-3">
            <div>
              <label htmlFor={`${idPrefix}-name`} className="mb-1 block text-xs font-medium">
                {t('addDevice.name')}
              </label>
              <Input
                id={`${idPrefix}-name`}
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder={t('addDevice.namePlaceholder')}
                required
              />
            </div>

            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <div>
                <label htmlFor={`${idPrefix}-group`} className="mb-1 block text-xs font-medium">
                  {t('addDevice.group')}
                </label>
                <Input
                  id={`${idPrefix}-group`}
                  value={groupName}
                  onChange={(e) => setGroupName(e.target.value)}
                  placeholder={t('addDevice.groupPlaceholder')}
                />
              </div>
              <div>
                <label htmlFor={`${idPrefix}-tags`} className="mb-1 block text-xs font-medium">
                  {t('addDevice.tags')}
                </label>
                <Input
                  id={`${idPrefix}-tags`}
                  value={tagsInput}
                  onChange={(e) => setTagsInput(e.target.value)}
                  placeholder={t('addDevice.tagsPlaceholder')}
                />
              </div>
            </div>

            {error && <p className="text-xs text-destructive">{error}</p>}

            <DialogFooter>
              <Button variant="outline" onClick={resetAndClose}>
                {t('common.cancel')}
              </Button>
              <Button type="submit" disabled={submitting || !name.trim()}>
                {submitting ? t('addDevice.generating') : t('addDevice.generate')}
              </Button>
            </DialogFooter>
          </form>
        ) : (
          <div className="space-y-4 pb-1">
            <div className="rounded-lg border border-amber-500/30 bg-amber-500/10 p-3 text-xs">
              <div className="font-semibold text-amber-700 dark:text-amber-400">
                {t('addDevice.oneTimeToken', { id: created.device_id })}
              </div>
              <div className="mt-1 font-mono break-all select-all text-foreground">
                {created.device_token}
              </div>
            </div>

            <Tabs value={tab} onValueChange={setTab}>
              <TabsList>
                <TabsTrigger value="docker" className="gap-1.5">
                  <OsPlatformIcon deployMode="docker" className="h-3.5 w-3.5" />
                  {t('addDevice.tabDocker')}
                </TabsTrigger>
                <TabsTrigger value="binary" className="gap-1.5">
                  <Terminal className="h-3.5 w-3.5" />
                  {t('addDevice.tabBinary')}
                </TabsTrigger>
              </TabsList>

              <TabsContent value="docker" className="space-y-2.5">
                <p className="text-xs text-muted-foreground">
                  {t('addDevice.dockerHint')}
                </p>
                {defaultDockerHub.usesHostGateway && effectiveDockerHubUrl === defaultDockerHub.url && (
                  <p className="text-xs text-emerald-700 dark:text-emerald-400">
                    {t('addDevice.dockerLocalHint')}
                  </p>
                )}
                <div className="space-y-1">
                  <label
                    htmlFor={`${idPrefix}-docker-hub-url`}
                    className="block text-xs font-medium text-foreground"
                  >
                    {t('addDevice.dockerHubUrl')}
                  </label>
                  <Input
                    id={`${idPrefix}-docker-hub-url`}
                    value={dockerHubUrl}
                    onChange={(e) => setDockerHubUrl(e.target.value)}
                    placeholder={defaultDockerHub.url}
                    spellCheck={false}
                    autoComplete="off"
                  />
                  <p className="text-[11px] text-muted-foreground">
                    {t('addDevice.dockerHubUrlHint')}
                  </p>
                </div>
                <label className="flex items-start gap-2 rounded-md border border-border bg-muted/30 p-2.5 cursor-pointer select-none">
                  <input
                    type="checkbox"
                    checked={includeWatchtower}
                    onChange={(e) => setIncludeWatchtower(e.target.checked)}
                    className="mt-0.5 h-3.5 w-3.5 rounded border-border accent-primary"
                  />
                  <div className="space-y-1">
                    <div className="text-xs font-medium text-foreground">
                      {t('addDevice.includeWatchtower')}
                    </div>
                    <div className="text-[11px] text-emerald-700 dark:text-emerald-400">
                      {t('addDevice.includeWatchtowerPros')}
                    </div>
                    <div className="text-[11px] text-amber-700 dark:text-amber-400">
                      {t('addDevice.includeWatchtowerCons')}
                    </div>
                  </div>
                </label>
                <CopyBlock code={dockerComposeSnippet} />
              </TabsContent>

              <TabsContent value="binary" className="space-y-3">
                <div>
                  <p className="mb-1.5 flex items-center gap-1.5 text-xs font-medium text-muted-foreground">
                    <OsPlatformIcon os="linux" className="h-3.5 w-3.5" />
                    <OsPlatformIcon os="darwin" className="h-3.5 w-3.5" />
                    <span>{t('addDevice.linuxMac')}</span>
                  </p>
                  <CopyBlock code={bashInstallSnippet} />
                </div>
                <div>
                  <p className="mb-1.5 flex items-center gap-1.5 text-xs font-medium text-muted-foreground">
                    <OsPlatformIcon os="windows" className="h-3.5 w-3.5" />
                    <span>{t('addDevice.windows')}</span>
                  </p>
                  <CopyBlock code={psInstallSnippet} />
                </div>
              </TabsContent>
            </Tabs>

            <DialogFooter>
              <Button onClick={resetAndClose}>{t('common.done')}</Button>
            </DialogFooter>
          </div>
        )}
      </DialogContent>
    </Dialog>
  );
}
