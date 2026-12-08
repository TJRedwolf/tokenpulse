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
import { createDevice } from '@/lib/api';
import type { CreateDeviceResponse } from '@/types/api';

interface AddDeviceModalProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onCreated: () => void;
}

function CopyBlock({ code }: { code: string }) {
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
            Copied
          </>
        ) : (
          <>
            <Copy className="h-3 w-3" />
            Copy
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
      setError(err instanceof Error ? err.message : 'Failed to create device');
    } finally {
      setSubmitting(false);
    }
  }

  const deviceName = created?.name || name || 'my-workstation';
  const deviceToken = created?.device_token || '<DEVICE_TOKEN>';

  const dockerComposeSnippet = `services:
  tokenpulse-agent:
    image: ghcr.io/tjredwolf/tokenpulse-agent:latest
    container_name: tokenpulse-agent
    restart: unless-stopped
    environment:
      TOKENPULSE_URL: "${hubUrl}"
      TOKENPULSE_TOKEN: "${deviceToken}"
      TOKENPULSE_NAME: "${deviceName}"
      AGENT_SCAN_ROOTS: "/scan/claude,/scan/codex,/scan/gemini,/scan/opencode"
    volumes:
      - ~/.claude:/scan/claude:ro
      - ~/.codex:/scan/codex:ro
      - ~/.gemini:/scan/gemini:ro
      - ~/.config/opencode:/scan/opencode:ro`;

  const bashInstallSnippet = `curl -fsSL ${hubUrl}/install.sh | bash -s -- \\
  --url "${hubUrl}" \\
  --token "${deviceToken}" \\
  --name "${deviceName}"`;

  const psInstallSnippet = `irm https://raw.githubusercontent.com/TJRedwolf/tokenpulse/main/scripts/install.ps1 | iex; \\
Install-TokenPulseAgent -Url "${hubUrl}" -Token "${deviceToken}" -Name "${deviceName}"`;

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
          <DialogTitle>{created ? 'Device Registered' : 'Add New Device'}</DialogTitle>
          <DialogDescription>
            {created
              ? 'Save this one-time device token now — it will not be shown again.'
              : 'Create a device credential to connect a workstation, laptop, or server agent.'}
          </DialogDescription>
        </DialogHeader>

        {!created ? (
          <form onSubmit={handleCreate} className="space-y-3">
            <div>
              <label className="mb-1 block text-xs font-medium">Device Name</label>
              <Input
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="e.g. MacBook Pro M3, Dev Server"
                required
              />
            </div>

            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <div>
                <label className="mb-1 block text-xs font-medium">Group (optional)</label>
                <Input
                  value={groupName}
                  onChange={(e) => setGroupName(e.target.value)}
                  placeholder="e.g. engineering"
                />
              </div>
              <div>
                <label className="mb-1 block text-xs font-medium">Tags (optional)</label>
                <Input
                  value={tagsInput}
                  onChange={(e) => setTagsInput(e.target.value)}
                  placeholder="e.g. macos, primary"
                />
              </div>
            </div>

            {error && <p className="text-xs text-destructive">{error}</p>}

            <DialogFooter>
              <Button variant="outline" onClick={resetAndClose}>
                Cancel
              </Button>
              <Button type="submit" disabled={submitting || !name.trim()}>
                {submitting ? 'Generating...' : 'Generate Device Token'}
              </Button>
            </DialogFooter>
          </form>
        ) : (
          <div className="space-y-4">
            <div className="rounded-lg border border-amber-500/30 bg-amber-500/10 p-3 text-xs">
              <div className="font-semibold text-amber-600 dark:text-amber-400">
                One-time Device Token ({created.device_id})
              </div>
              <div className="mt-1 font-mono break-all select-all text-foreground">
                {created.device_token}
              </div>
            </div>

            <Tabs value={tab} onValueChange={setTab}>
              <TabsList>
                <TabsTrigger value="docker" className="gap-1.5">
                  <Container className="h-3.5 w-3.5" />
                  Docker Compose
                </TabsTrigger>
                <TabsTrigger value="binary" className="gap-1.5">
                  <Terminal className="h-3.5 w-3.5" />
                  One-Line Binary Install
                </TabsTrigger>
              </TabsList>

              <TabsContent value="docker" className="space-y-2">
                <p className="text-xs text-muted-foreground">
                  Save as <code className="font-mono">docker-compose.yml</code> and run{' '}
                  <code className="font-mono">docker compose up -d</code>:
                </p>
                <CopyBlock code={dockerComposeSnippet} />
              </TabsContent>

              <TabsContent value="binary" className="space-y-3">
                <div>
                  <p className="mb-1.5 text-xs font-medium text-muted-foreground">
                    Linux / macOS (systemd / launchd):
                  </p>
                  <CopyBlock code={bashInstallSnippet} />
                </div>
                <div>
                  <p className="mb-1.5 text-xs font-medium text-muted-foreground">
                    Windows (PowerShell):
                  </p>
                  <CopyBlock code={psInstallSnippet} />
                </div>
              </TabsContent>
            </Tabs>

            <DialogFooter>
              <Button onClick={resetAndClose}>Done</Button>
            </DialogFooter>
          </div>
        )}
      </DialogContent>
    </Dialog>
  );
}
