import * as React from 'react';
import { Check, Container, Copy, Terminal } from 'lucide-react';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { useI18n } from '@/contexts/I18nContext';
import { deleteDevice, rotateDeviceToken } from '@/lib/api';
import { copyTextToClipboard } from '@/lib/clipboard';
import type { DeviceSummary } from '@/types/api';

export interface RotatedTokenInfo {
  deviceName: string;
  token: string;
}

export interface DeviceActionDialogsProps {
  deletingDevice: DeviceSummary | null;
  onDeletingDeviceChange: (device: DeviceSummary | null) => void;
  deletedDeviceName: string | null;
  onDeletedDeviceNameChange: (name: string | null) => void;
  onDeviceDeleted: (deviceId: string) => void;
  rotatingDevice: DeviceSummary | null;
  onRotatingDeviceChange: (device: DeviceSummary | null) => void;
  rotatedTokenInfo: RotatedTokenInfo | null;
  onRotatedTokenInfoChange: (info: RotatedTokenInfo | null) => void;
  onError: (msg: string) => void;
}

export function DeviceActionDialogs({
  deletingDevice,
  onDeletingDeviceChange,
  deletedDeviceName,
  onDeletedDeviceNameChange,
  onDeviceDeleted,
  rotatingDevice,
  onRotatingDeviceChange,
  rotatedTokenInfo,
  onRotatedTokenInfoChange,
  onError,
}: DeviceActionDialogsProps) {
  const { t } = useI18n();

  const [deleting, setDeleting] = React.useState(false);
  const [deleteError, setDeleteError] = React.useState<string | null>(null);
  const [uninstallTab, setUninstallTab] = React.useState('docker');
  const [copiedKey, setCopiedKey] = React.useState<string | null>(null);
  const [rotating, setRotating] = React.useState(false);

  React.useEffect(() => {
    if (deletingDevice) {
      setDeleteError(null);
    }
  }, [deletingDevice]);

  async function confirmDelete() {
    if (!deletingDevice) return;
    setDeleting(true);
    setDeleteError(null);
    const removedId = deletingDevice.device_id;
    const removedName = deletingDevice.device_name || deletingDevice.device_id;
    const deployMode = deletingDevice.deploy_mode;
    try {
      await deleteDevice(removedId);
      onDeletingDeviceChange(null);
      setUninstallTab(deployMode === 'binary' ? 'binary' : 'docker');
      setCopiedKey(null);
      onDeletedDeviceNameChange(removedName);
      onDeviceDeleted(removedId);
    } catch (err) {
      setDeleteError(err instanceof Error ? err.message : t('app.deleteFailed'));
    } finally {
      setDeleting(false);
    }
  }

  async function copyUninstallCmd(key: string, cmd: string) {
    if (await copyTextToClipboard(cmd)) {
      setCopiedKey(key);
      setTimeout(() => setCopiedKey((prev) => (prev === key ? null : prev)), 1800);
    }
  }

  return (
    <>
      <Dialog
        open={Boolean(deletingDevice)}
        onOpenChange={(open) => {
          if (!open) {
            onDeletingDeviceChange(null);
            setDeleteError(null);
          }
        }}
      >
        <DialogContent
          onClose={() => {
            onDeletingDeviceChange(null);
            setDeleteError(null);
          }}
        >
          <DialogHeader>
            <DialogTitle>{t('app.deleteDeviceTitle')}</DialogTitle>
            <DialogDescription>
              {t('app.deleteDeviceConfirmPrefix')}
              <span className="font-semibold text-foreground">
                {deletingDevice?.device_name || deletingDevice?.device_id}
              </span>
              {t('app.deleteDeviceConfirmSuffix')}
            </DialogDescription>
          </DialogHeader>
          {deleteError && (
            <div className="rounded-md border border-destructive/30 bg-destructive/10 px-3 py-2 text-xs text-destructive">
              {deleteError}
            </div>
          )}
          <DialogFooter>
            <Button
              variant="outline"
              onClick={() => {
                onDeletingDeviceChange(null);
                setDeleteError(null);
              }}
            >
              {t('common.cancel')}
            </Button>
            <Button variant="destructive" onClick={confirmDelete} disabled={deleting}>
              {deleting ? t('common.deleting') : t('common.delete')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <Dialog
        open={Boolean(deletedDeviceName)}
        onOpenChange={(open) => {
          if (!open) onDeletedDeviceNameChange(null);
        }}
      >
        <DialogContent className="max-w-2xl" onClose={() => onDeletedDeviceNameChange(null)}>
          <DialogHeader>
            <DialogTitle>{t('app.deleteDeviceDoneTitle')}</DialogTitle>
            <DialogDescription>
              {t('app.deleteDeviceDoneDesc', { name: deletedDeviceName ?? '' })}
            </DialogDescription>
          </DialogHeader>
          <Tabs value={uninstallTab} onValueChange={setUninstallTab}>
            <TabsList>
              <TabsTrigger value="docker" className="gap-1.5">
                <Container className="h-3.5 w-3.5" />
                {t('app.uninstallDocker')}
              </TabsTrigger>
              <TabsTrigger value="binary" className="gap-1.5">
                <Terminal className="h-3.5 w-3.5" />
                {t('app.uninstallBinary')}
              </TabsTrigger>
            </TabsList>

            <TabsContent value="docker" className="space-y-3">
              {[
                {
                  key: 'docker-unix',
                  label: t('addDevice.linuxMac'),
                  cmd: 'C=tokenpulse-agent; DIR="$(docker inspect "$C" --format \'{{index .Config.Labels "com.docker.compose.project.working_dir"}}\' 2>/dev/null)"; FILES="$(docker inspect "$C" --format \'{{index .Config.Labels "com.docker.compose.project.config_files"}}\' 2>/dev/null)"; SVC="$(docker inspect "$C" --format \'{{index .Config.Labels "com.docker.compose.service"}}\' 2>/dev/null)"; if [ -n "$DIR" ] && [ -d "$DIR" ] && [ -n "$SVC" ]; then (cd "$DIR" && COMPOSE_PATH_SEPARATOR=, COMPOSE_FILE="$FILES" docker compose rm -sfv "$SVC"); else docker rm -f "$C"; fi; [ -d ~/tokenpulse-agent ] && rm -rf ~/tokenpulse-agent',
                },
                {
                  key: 'docker-win',
                  label: t('addDevice.windows'),
                  cmd: '$c = \'tokenpulse-agent\'; $dir = docker inspect $c --format \'{{index .Config.Labels "com.docker.compose.project.working_dir"}}\' 2>$null; $files = docker inspect $c --format \'{{index .Config.Labels "com.docker.compose.project.config_files"}}\' 2>$null; $svc = docker inspect $c --format \'{{index .Config.Labels "com.docker.compose.service"}}\' 2>$null; if ($dir -and (Test-Path $dir) -and $svc) { Push-Location $dir; $env:COMPOSE_PATH_SEPARATOR = \',\'; if ($files) { $env:COMPOSE_FILE = $files }; docker compose rm -sfv $svc; Pop-Location } else { docker rm -f $c }; if (Test-Path "$HOME\\tokenpulse-agent") { Remove-Item -Recurse -Force "$HOME\\tokenpulse-agent" -ErrorAction SilentlyContinue }',
                },
              ].map((item) => (
                <div key={item.key} className="min-w-0 space-y-1.5">
                  <div className="flex items-center justify-between gap-2">
                    <p className="text-xs font-medium text-muted-foreground">{item.label}</p>
                    <Button
                      variant="outline"
                      size="sm"
                      onClick={() => copyUninstallCmd(item.key, item.cmd)}
                      className="h-7 shrink-0 whitespace-nowrap px-2 text-[11px]"
                    >
                      {copiedKey === item.key ? (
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
                  </div>
                  <pre className="w-full max-w-full overflow-x-auto rounded-lg border border-border bg-muted/60 p-3 text-[11px] leading-relaxed font-mono text-foreground">
                    {item.cmd}
                  </pre>
                </div>
              ))}
            </TabsContent>

            <TabsContent value="binary" className="space-y-3">
              {[
                {
                  key: 'unix',
                  label: t('addDevice.linuxMac'),
                  cmd: 'command -v systemctl >/dev/null 2>&1 && { systemctl --user disable --now tokenpulse-agent 2>/dev/null || true; [ -f /etc/systemd/system/tokenpulse-agent.service ] && (sudo systemctl disable --now tokenpulse-agent 2>/dev/null || systemctl disable --now tokenpulse-agent 2>/dev/null || true); }; command -v launchctl >/dev/null 2>&1 && { launchctl bootout "gui/$(id -u)/com.tjredwolf.tokenpulse-agent" 2>/dev/null || true; launchctl unload ~/Library/LaunchAgents/com.tjredwolf.tokenpulse-agent.plist ~/Library/LaunchAgents/com.tokenpulse.agent.plist 2>/dev/null || true; }; rm -f ~/.config/systemd/user/tokenpulse-agent.service ~/Library/LaunchAgents/com.tjredwolf.tokenpulse-agent.plist ~/Library/LaunchAgents/com.tokenpulse.agent.plist ~/.local/bin/tokenpulse-agent; [ -f /etc/systemd/system/tokenpulse-agent.service ] && (sudo rm -f /etc/systemd/system/tokenpulse-agent.service && sudo systemctl daemon-reload 2>/dev/null || true); [ -f /usr/local/bin/tokenpulse-agent ] && (rm -f /usr/local/bin/tokenpulse-agent 2>/dev/null || sudo rm -f /usr/local/bin/tokenpulse-agent || true); rm -rf ~/.config/tokenpulse ~/.local/state/tokenpulse',
                },
                {
                  key: 'win',
                  label: t('addDevice.windows'),
                  cmd: 'Stop-ScheduledTask -TaskName "TokenPulseAgent" -ErrorAction SilentlyContinue; Unregister-ScheduledTask -TaskName "TokenPulseAgent" -Confirm:$false -ErrorAction SilentlyContinue; Stop-Process -Name "tokenpulse-agent" -Force -ErrorAction SilentlyContinue; [Environment]::SetEnvironmentVariable("TOKENPULSE_WINDOWS_TASK_NAME", $null, "User"); Remove-Item -Recurse -Force "$env:LOCALAPPDATA\\Programs\\tokenpulse", "$env:LOCALAPPDATA\\tokenpulse", "$env:USERPROFILE\\.config\\tokenpulse", "$env:USERPROFILE\\.local\\state\\tokenpulse" -ErrorAction SilentlyContinue',
                },
              ].map((item) => (
                <div key={item.key} className="min-w-0 space-y-1.5">
                  <div className="flex items-center justify-between gap-2">
                    <p className="text-xs font-medium text-muted-foreground">{item.label}</p>
                    <Button
                      variant="outline"
                      size="sm"
                      onClick={() => copyUninstallCmd(item.key, item.cmd)}
                      className="h-7 shrink-0 whitespace-nowrap px-2 text-[11px]"
                    >
                      {copiedKey === item.key ? (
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
                  </div>
                  <pre className="w-full max-w-full overflow-x-auto rounded-lg border border-border bg-muted/60 p-3 text-[11px] leading-relaxed font-mono text-foreground">
                    {item.cmd}
                  </pre>
                </div>
              ))}
            </TabsContent>
          </Tabs>
          <DialogFooter>
            <Button onClick={() => onDeletedDeviceNameChange(null)}>{t('common.done')}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* Rotate Device Token Confirmation Dialog */}
      <Dialog
        open={Boolean(rotatingDevice)}
        onOpenChange={(open) => {
          if (!open && !rotating) onRotatingDeviceChange(null);
        }}
      >
        <DialogContent
          className="max-w-md"
          onClose={() => {
            if (!rotating) onRotatingDeviceChange(null);
          }}
        >
          <DialogHeader>
            <DialogTitle>{t('device.rotatePromptTitle')}</DialogTitle>
            <DialogDescription>
              {t('device.rotatePromptDesc', {
                name: rotatingDevice?.device_name || rotatingDevice?.device_id || '',
              })}
            </DialogDescription>
          </DialogHeader>
          <p className="rounded-md border border-amber-500/30 bg-amber-500/5 px-3 py-2 text-xs leading-relaxed text-amber-800 dark:text-amber-300">
            {t('device.rotateHint')}
          </p>
          <DialogFooter>
            <Button
              variant="outline"
              disabled={rotating}
              onClick={() => onRotatingDeviceChange(null)}
            >
              {t('common.cancel')}
            </Button>
            <Button
              disabled={rotating}
              onClick={async () => {
                if (!rotatingDevice || rotating) return;
                setRotating(true);
                try {
                  const res = await rotateDeviceToken(rotatingDevice.device_id);
                  const deviceName = rotatingDevice.device_name || rotatingDevice.device_id;
                  onRotatingDeviceChange(null);
                  onRotatedTokenInfoChange({
                    deviceName,
                    token: res.device_token,
                  });
                } catch (err) {
                  onRotatingDeviceChange(null);
                  onError(err instanceof Error ? err.message : t('device.rotateFailed'));
                } finally {
                  setRotating(false);
                }
              }}
            >
              {t('device.rotateToken')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* Rotated Device Token One-Time Display Dialog */}
      <Dialog
        open={Boolean(rotatedTokenInfo)}
        onOpenChange={(open) => {
          if (!open) onRotatedTokenInfoChange(null);
        }}
      >
        <DialogContent
          className="max-w-lg"
          onClose={() => onRotatedTokenInfoChange(null)}
        >
          <DialogHeader>
            <DialogTitle>{t('device.rotateConfirmTitle')}</DialogTitle>
            <DialogDescription>
              {rotatedTokenInfo?.deviceName ? `${rotatedTokenInfo.deviceName} — ` : ''}
              {t('device.rotateConfirmDesc')}
            </DialogDescription>
          </DialogHeader>
          {rotatedTokenInfo && (
            <div className="relative rounded-lg border border-border bg-muted/60 p-3">
              <Button
                variant="outline"
                size="sm"
                onClick={() => copyUninstallCmd('rotated-token', rotatedTokenInfo.token)}
                className="absolute right-2 top-2 h-7 px-2 text-[11px]"
              >
                {copiedKey === 'rotated-token' ? (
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
              <pre className="overflow-x-auto pr-16 text-xs leading-relaxed font-mono text-foreground">
                {rotatedTokenInfo.token}
              </pre>
            </div>
          )}
          <DialogFooter>
            <Button onClick={() => onRotatedTokenInfoChange(null)}>{t('common.done')}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}
