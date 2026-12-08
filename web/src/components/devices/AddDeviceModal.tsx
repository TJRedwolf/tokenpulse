import * as React from 'react';
import { Check, Copy, Terminal, Container } from 'lucide-react';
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
import type { CreateDeviceResponse } from '@/types/api';

interface AddDeviceModalProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onCreated: () => void;
}

function escapeYamlDoubleQuoted(value: string): string {
  return value
    .replace(/\\/g, '\\\\')
    .replace(/"/g, '\\"')
    .replace(/\$/g, () => '$$')
    .replace(/\r/g, '\\r')
    .replace(/\n/g, '\\n');
}

function quoteBashSingle(value: string): string {
  const sanitized = value.replace(/[\r\n\0]+/g, ' ');
  return `'${sanitized.replace(/'/g, `'\\''`)}'`;
}

function quotePowerShellSingle(value: string): string {
  const sanitized = value
    .replace(/[\r\n]+/g, ' ')
    .replace(/[\u0000-\u001f\u007f]/g, '');
  const escaped = sanitized.replace(/['\u2018\u2019\u201a\u201b]/g, (ch) => ch + ch);
  return `'${escaped}'`;
}

function CopyBlock({ code }: { code: string }) {
  const { t } = useI18n();
  const [copied, setCopied] = React.useState(false);

  async function handleCopy() {
    try {
      await navigator.clipboard.writeText(code);
      setCopied(true);
      setTimeout(() => setCopied(false), 1800);
    } catch {
      // ignore clipboard errors in restricted contexts
    }
  }

  return (
    <div className="relative rounded-lg border border-border bg-muted/60 p-3">
      <Button
        variant="outline"
        size="sm"
        onClick={handleCopy}
        className="absolute right-2 top-2 h-7 px-2 text-[11px]"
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
      <pre className="overflow-x-auto pr-16 text-[11px] leading-relaxed font-mono text-foreground">
        {code}
      </pre>
    </div>
  );
}

export function AddDeviceModal({ open, onOpenChange, onCreated }: AddDeviceModalProps) {
  const { t } = useI18n();
  const [name, setName] = React.useState('');
  const [groupName, setGroupName] = React.useState('');
  const [tagsInput, setTagsInput] = React.useState('');
  const [submitting, setSubmitting] = React.useState(false);
  const [error, setError] = React.useState<string | null>(null);
  const [created, setCreated] = React.useState<CreateDeviceResponse | null>(null);
  const [tab, setTab] = React.useState('docker');

  const hubUrl = typeof window !== 'undefined' ? window.location.origin : 'http://localhost:8090';

  function resetAndClose() {
    setName('');
    setGroupName('');
    setTagsInput('');
    setError(null);
    setCreated(null);
    setTab('docker');
    onOpenChange(false);
  }

  async function handleCreate(e: React.FormEvent) {
    e.preventDefault();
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
  const yamlHubUrl = escapeYamlDoubleQuoted(hubUrl);
  const yamlDeviceToken = escapeYamlDoubleQuoted(deviceToken);
  const yamlDeviceName = escapeYamlDoubleQuoted(deviceName);

  const dockerComposeSnippet = `mkdir -p ~/tokenpulse-agent && cd ~/tokenpulse-agent && cat > docker-compose.yml <<'EOF'
services:
  tokenpulse-agent:
    image: ghcr.io/tjredwolf/tokenpulse-agent:latest
    container_name: tokenpulse-agent
    restart: unless-stopped
    environment:
      TOKENPULSE_URL: "${yamlHubUrl}"
      TOKENPULSE_TOKEN: "${yamlDeviceToken}"
      TOKENPULSE_NAME: "${yamlDeviceName}"
      AGENT_HOST_HOME: "/host-home"
    volumes:
      - ~:/host-home:ro
      - agent_state:/var/lib/tokenpulse

volumes:
  agent_state:
EOF
docker compose pull && docker compose up -d`;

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
      <DialogContent className="max-w-2xl" onClose={resetAndClose}>
        <DialogHeader>
          <DialogTitle>{created ? t('addDevice.createdTitle') : t('addDevice.title')}</DialogTitle>
          <DialogDescription>
            {created ? t('addDevice.createdDesc') : t('addDevice.desc')}
          </DialogDescription>
        </DialogHeader>

        {!created ? (
          <form onSubmit={handleCreate} className="space-y-3">
            <div>
              <label className="mb-1 block text-xs font-medium">{t('addDevice.name')}</label>
              <Input
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder={t('addDevice.namePlaceholder')}
                required
              />
            </div>

            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <div>
                <label className="mb-1 block text-xs font-medium">{t('addDevice.group')}</label>
                <Input
                  value={groupName}
                  onChange={(e) => setGroupName(e.target.value)}
                  placeholder={t('addDevice.groupPlaceholder')}
                />
              </div>
              <div>
                <label className="mb-1 block text-xs font-medium">{t('addDevice.tags')}</label>
                <Input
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
          <div className="space-y-4">
            <div className="rounded-lg border border-amber-500/30 bg-amber-500/10 p-3 text-xs">
              <div className="font-semibold text-amber-600 dark:text-amber-400">
                {t('addDevice.oneTimeToken', { id: created.device_id })}
              </div>
              <div className="mt-1 font-mono break-all select-all text-foreground">
                {created.device_token}
              </div>
            </div>

            <Tabs value={tab} onValueChange={setTab}>
              <TabsList>
                <TabsTrigger value="docker" className="gap-1.5">
                  <Container className="h-3.5 w-3.5" />
                  {t('addDevice.tabDocker')}
                </TabsTrigger>
                <TabsTrigger value="binary" className="gap-1.5">
                  <Terminal className="h-3.5 w-3.5" />
                  {t('addDevice.tabBinary')}
                </TabsTrigger>
              </TabsList>

              <TabsContent value="docker" className="space-y-2">
                <p className="text-xs text-muted-foreground">
                  {t('addDevice.dockerHint')}
                </p>
                <CopyBlock code={dockerComposeSnippet} />
              </TabsContent>

              <TabsContent value="binary" className="space-y-3">
                <div>
                  <p className="mb-1.5 text-xs font-medium text-muted-foreground">
                    {t('addDevice.linuxMac')}
                  </p>
                  <CopyBlock code={bashInstallSnippet} />
                </div>
                <div>
                  <p className="mb-1.5 text-xs font-medium text-muted-foreground">
                    {t('addDevice.windows')}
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
