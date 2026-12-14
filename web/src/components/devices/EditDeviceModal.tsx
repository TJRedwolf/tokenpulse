import * as React from 'react';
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
import { useI18n } from '@/contexts/I18nContext';
import { updateDevice } from '@/lib/api';
import type { DeviceSummary } from '@/types/api';

interface EditDeviceModalProps {
  device: DeviceSummary | null;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onSaved: () => void;
}

export function EditDeviceModal({ device, open, onOpenChange, onSaved }: EditDeviceModalProps) {
  const { t } = useI18n();
  const idPrefix = React.useId();
  const [name, setName] = React.useState('');
  const [groupName, setGroupName] = React.useState('');
  const [tagsInput, setTagsInput] = React.useState('');
  const [saving, setSaving] = React.useState(false);
  const [error, setError] = React.useState<string | null>(null);

  React.useEffect(() => {
    if (device) {
      setName(device.device_name || '');
      setGroupName(device.group_name || '');
      setTagsInput((device.tags ?? []).join(', '));
      setError(null);
    }
  }, [device]);

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    if (!device || saving) return;
    setSaving(true);
    setError(null);
    try {
      const tags = tagsInput
        .split(',')
        .map((s) => s.trim())
        .filter(Boolean);
      await updateDevice(device.device_id, {
        name: name.trim(),
        group_name: groupName.trim(),
        tags,
      });
      onSaved();
      onOpenChange(false);
    } catch (err) {
      setError(err instanceof Error ? err.message : t('editDevice.updateFailed'));
    } finally {
      setSaving(false);
    }
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent onClose={() => onOpenChange(false)}>
        <DialogHeader>
          <DialogTitle>{t('editDevice.title')}</DialogTitle>
          <DialogDescription>{t('editDevice.desc')}</DialogDescription>
        </DialogHeader>

        <form onSubmit={handleSubmit} className="space-y-3">
          <div>
            <label htmlFor={`${idPrefix}-name`} className="mb-1 block text-xs font-medium">
              {t('editDevice.name')}
            </label>
            <Input
              id={`${idPrefix}-name`}
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder={t('editDevice.namePlaceholder')}
              required
            />
          </div>

          <div>
            <label htmlFor={`${idPrefix}-group`} className="mb-1 block text-xs font-medium">
              {t('editDevice.group')}
            </label>
            <Input
              id={`${idPrefix}-group`}
              value={groupName}
              onChange={(e) => setGroupName(e.target.value)}
              placeholder={t('editDevice.groupPlaceholder')}
            />
          </div>

          <div>
            <label htmlFor={`${idPrefix}-tags`} className="mb-1 block text-xs font-medium">
              {t('editDevice.tags')}
            </label>
            <Input
              id={`${idPrefix}-tags`}
              value={tagsInput}
              onChange={(e) => setTagsInput(e.target.value)}
              placeholder={t('editDevice.tagsPlaceholder')}
            />
          </div>

          {error && <p className="text-xs text-destructive">{error}</p>}

          <DialogFooter>
            <Button variant="outline" onClick={() => onOpenChange(false)}>
              {t('common.cancel')}
            </Button>
            <Button type="submit" disabled={saving || !name.trim()}>
              {saving ? t('common.saving') : t('editDevice.save')}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
