import * as React from 'react';
import { CheckCircle2, Pencil, Plus, Send, Trash2, XCircle } from 'lucide-react';
import { ChannelIcon } from '@/components/icons/PlatformIcon';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Select } from '@/components/ui/select';
import { useI18n, type TranslationKey } from '@/contexts/I18nContext';
import {
  createNotificationChannel,
  deleteNotificationChannel,
  testNotificationChannel,
  updateNotificationChannel,
} from '@/lib/api';
import type { NotificationChannelDTO, NotificationChannelType } from '@/types/api';

interface ChannelsTabProps {
  channels: NotificationChannelDTO[];
  onReload: () => Promise<void>;
}

const CHANNEL_TYPE_LABEL: Record<NotificationChannelType, TranslationKey> = {
  webhook: 'notify.typeWebhook',
  telegram: 'notify.typeTelegram',
  feishu: 'notify.typeFeishu',
  wecom: 'notify.typeWeCom',
  dingtalk: 'notify.typeDingTalk',
  discord: 'notify.typeDiscord',
};

const CHANNEL_URL_PLACEHOLDER: Record<Exclude<NotificationChannelType, 'telegram'>, TranslationKey> = {
  webhook: 'notify.webhookUrlPlaceholder',
  feishu: 'notify.feishuUrlPlaceholder',
  wecom: 'notify.wecomUrlPlaceholder',
  dingtalk: 'notify.dingtalkUrlPlaceholder',
  discord: 'notify.discordUrlPlaceholder',
};

function supportsOptionalSecret(t: NotificationChannelType): boolean {
  return t === 'webhook' || t === 'feishu' || t === 'dingtalk';
}

export function ChannelsTab({ channels, onReload }: ChannelsTabProps) {
  const { t } = useI18n();
  const [editing, setEditing] = React.useState<NotificationChannelDTO | null>(null);
  const [creating, setCreating] = React.useState(false);

  const [name, setName] = React.useState('');
  const [type, setType] = React.useState<NotificationChannelType>('webhook');
  const [url, setUrl] = React.useState('');
  const [chatId, setChatId] = React.useState('');
  const [secret, setSecret] = React.useState('');
  const [clearSecret, setClearSecret] = React.useState(false);
  const [enabled, setEnabled] = React.useState(true);

  const [saving, setSaving] = React.useState(false);
  const [error, setError] = React.useState<string | null>(null);
  const [testingId, setTestingId] = React.useState<string | null>(null);
  const [testNotice, setTestNotice] = React.useState<{ id: string; ok: boolean; text: string } | null>(null);
  const [confirmDeleteId, setConfirmDeleteId] = React.useState<string | null>(null);

  const formOpen = creating || editing !== null;

  const openCreate = () => {
    setEditing(null);
    setCreating(true);
    setName('');
    setType('webhook');
    setUrl('');
    setChatId('');
    setSecret('');
    setClearSecret(false);
    setEnabled(true);
    setError(null);
  };

  const openEdit = (ch: NotificationChannelDTO) => {
    setCreating(false);
    setEditing(ch);
    setName(ch.name);
    setType(ch.type);
    setUrl('');
    setChatId(ch.chat_id ?? '');
    setSecret('');
    setClearSecret(false);
    setEnabled(ch.enabled);
    setError(null);
  };

  const closeForm = () => {
    setCreating(false);
    setEditing(null);
    setError(null);
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setSaving(true);
    setError(null);
    try {
      if (editing) {
        const payload: Parameters<typeof updateNotificationChannel>[1] = {
          name: name.trim(),
          enabled,
        };
        if (editing.type === 'telegram') {
          payload.chat_id = chatId.trim();
        } else if (url.trim() !== '') {
          payload.url = url.trim();
        }
        if (editing.type === 'telegram' || supportsOptionalSecret(editing.type)) {
          if (clearSecret && editing.type !== 'telegram') {
            payload.secret = '';
          } else if (secret.trim() !== '') {
            payload.secret = secret.trim();
          }
        }
        await updateNotificationChannel(editing.id, payload);
      } else {
        const allowSecret = type === 'telegram' || supportsOptionalSecret(type);
        await createNotificationChannel({
          name: name.trim(),
          type,
          url: type === 'telegram' ? undefined : url.trim(),
          chat_id: type === 'telegram' ? chatId.trim() : undefined,
          secret: allowSecret && secret.trim() !== '' ? secret.trim() : undefined,
          enabled,
        });
      }
      closeForm();
      await onReload();
    } catch (err) {
      setError(err instanceof Error ? err.message : t('notify.saveFailed'));
    } finally {
      setSaving(false);
    }
  };

  const handleToggleEnabled = async (ch: NotificationChannelDTO) => {
    setError(null);
    try {
      await updateNotificationChannel(ch.id, { enabled: !ch.enabled });
      await onReload();
    } catch (err) {
      setError(err instanceof Error ? err.message : t('notify.saveFailed'));
    }
  };

  const handleDelete = async (id: string) => {
    setError(null);
    try {
      await deleteNotificationChannel(id);
      setConfirmDeleteId(null);
      await onReload();
    } catch (err) {
      setError(err instanceof Error ? err.message : t('notify.deleteFailed'));
    }
  };

  const handleTest = async (ch: NotificationChannelDTO) => {
    setTestingId(ch.id);
    setTestNotice(null);
    try {
      const res = await testNotificationChannel(ch.id);
      setTestNotice({
        id: ch.id,
        ok: res.ok,
        text: res.ok
          ? t('notify.testOk')
          : t('notify.testFailed', { error: res.error || t('common.unknown') }),
      });
      await onReload();
    } catch (err) {
      setTestNotice({
        id: ch.id,
        ok: false,
        text: t('notify.testFailed', {
          error: err instanceof Error ? err.message : t('common.unknown'),
        }),
      });
    } finally {
      setTestingId(null);
    }
  };

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="text-xs text-muted-foreground">{t('notify.ssrfNote')}</p>
        {!formOpen && (
          <Button type="button" size="sm" onClick={openCreate} className="gap-1.5">
            <Plus className="h-3.5 w-3.5" />
            <span>{t('notify.channelAdd')}</span>
          </Button>
        )}
      </div>

      {error && (
        <div className="rounded-md border border-destructive/30 bg-destructive/10 px-3 py-2 text-xs text-destructive">
          {error}
        </div>
      )}

      {formOpen && (
        <form
          onSubmit={handleSubmit}
          className="space-y-3 rounded-lg border border-border bg-muted/30 p-3.5"
        >
          <div className="text-xs font-semibold text-foreground">
            {editing ? t('notify.channelEdit') : t('notify.channelAdd')}
          </div>

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <label className="space-y-1">
              <span className="text-xs font-medium text-muted-foreground">
                {t('notify.channelName')}
              </span>
              <Input
                required
                maxLength={64}
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder={t('notify.channelNamePlaceholder')}
              />
            </label>

            <div className="space-y-1">
              <span className="flex items-center gap-1.5 text-xs font-medium text-muted-foreground">
                <ChannelIcon type={type} className="h-3.5 w-3.5" />
                <span>{t('notify.channelType')}</span>
              </span>
              <Select
                wrapperClassName="w-full"
                className="w-full"
                disabled={Boolean(editing)}
                value={type}
                onValueChange={(v) => {
                  const nextType = v as NotificationChannelType;
                  setType(nextType);
                  if (nextType !== 'telegram' && !supportsOptionalSecret(nextType)) {
                    setSecret('');
                    setClearSecret(false);
                  }
                }}
                options={[
                  { value: 'webhook', label: t('notify.typeWebhook') },
                  { value: 'telegram', label: t('notify.typeTelegram') },
                  { value: 'feishu', label: t('notify.typeFeishu') },
                  { value: 'wecom', label: t('notify.typeWeCom') },
                  { value: 'dingtalk', label: t('notify.typeDingTalk') },
                  { value: 'discord', label: t('notify.typeDiscord') },
                ]}
              />
            </div>
          </div>

          {type === 'telegram' ? (
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <label className="space-y-1">
                <span className="text-xs font-medium text-muted-foreground">
                  {t('notify.chatId')}
                </span>
                <Input
                  required
                  maxLength={64}
                  value={chatId}
                  onChange={(e) => setChatId(e.target.value)}
                  placeholder={t('notify.chatIdPlaceholder')}
                />
              </label>

              <label className="space-y-1">
                <span className="text-xs font-medium text-muted-foreground">
                  {t('notify.botToken')}
                </span>
                <Input
                  type="password"
                  autoComplete="new-password"
                  required={!editing}
                  maxLength={256}
                  value={secret}
                  onChange={(e) => setSecret(e.target.value)}
                  placeholder={
                    editing?.secret_set
                      ? t('notify.secretPlaceholderKeep')
                      : t('notify.secretPlaceholderNew')
                  }
                />
              </label>
            </div>
          ) : (
            <div className="space-y-3">
              <label className="block space-y-1">
                <span className="text-xs font-medium text-muted-foreground">
                  {t('notify.webhookUrl')}
                </span>
                <Input
                  type="url"
                  required={!editing}
                  maxLength={512}
                  value={url}
                  onChange={(e) => setUrl(e.target.value)}
                  placeholder={
                    editing?.url_masked
                      ? `${editing.url_masked} (${t('notify.secretPlaceholderKeep')})`
                      : t(CHANNEL_URL_PLACEHOLDER[type])
                  }
                />
              </label>

              {supportsOptionalSecret(type) && (
                <div className="space-y-1.5">
                  <label className="block space-y-1">
                    <span className="text-xs font-medium text-muted-foreground">
                      {type === 'feishu'
                        ? t('notify.feishuSecret')
                        : type === 'dingtalk'
                          ? t('notify.dingtalkSecret')
                          : t('notify.hmacSecret')}
                    </span>
                    <Input
                      type="password"
                      autoComplete="new-password"
                      disabled={clearSecret}
                      maxLength={256}
                      value={secret}
                      onChange={(e) => setSecret(e.target.value)}
                      placeholder={
                        editing?.secret_set
                          ? t('notify.secretPlaceholderKeep')
                          : t('notify.secretPlaceholderNew')
                      }
                    />
                  </label>
                  {editing?.secret_set && (
                    <label className="inline-flex cursor-pointer items-center gap-1.5 text-xs text-muted-foreground">
                      <input
                        type="checkbox"
                        checked={clearSecret}
                        onChange={(e) => {
                          setClearSecret(e.target.checked);
                          if (e.target.checked) setSecret('');
                        }}
                      />
                      <span>{t('notify.secretClear')}</span>
                    </label>
                  )}
                </div>
              )}
            </div>
          )}

          <div className="flex flex-wrap items-center justify-between gap-2 pt-1">
            <label className="inline-flex cursor-pointer items-center gap-1.5 text-xs text-foreground">
              <input
                type="checkbox"
                checked={enabled}
                onChange={(e) => setEnabled(e.target.checked)}
              />
              <span>{t('notify.enabled')}</span>
            </label>

            <div className="flex items-center gap-2">
              <Button type="button" size="sm" variant="outline" onClick={closeForm} disabled={saving}>
                {t('common.cancel')}
              </Button>
              <Button type="submit" size="sm" disabled={saving}>
                {saving ? t('common.saving') : t('common.save')}
              </Button>
            </div>
          </div>
        </form>
      )}

      {channels.length === 0 && !formOpen ? (
        <div className="rounded-lg border border-dashed border-border px-4 py-6 text-center text-xs text-muted-foreground">
          {t('notify.channelEmpty')}
        </div>
      ) : (
        <div className="space-y-2">
          {channels.map((ch) => (
            <div
              key={ch.id}
              className="rounded-lg border border-border bg-card px-3.5 py-2.5 text-xs"
            >
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex min-w-0 items-start gap-2.5">
                  <span className="mt-0.5 flex h-8 w-8 shrink-0 items-center justify-center rounded-lg border border-border/70 bg-surface-2">
                    <ChannelIcon type={ch.type} className="h-4 w-4" />
                  </span>
                  <div className="min-w-0 space-y-1">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span className="font-medium text-foreground">{ch.name}</span>
                      <Badge variant="outline" className="text-[10px]">
                        {t(CHANNEL_TYPE_LABEL[ch.type] ?? 'notify.typeWebhook')}
                      </Badge>
                      <Badge
                        variant={ch.enabled ? 'secondary' : 'outline'}
                        className="text-[10px]"
                      >
                        {ch.enabled ? t('notify.enabled') : t('notify.disabled')}
                      </Badge>
                      {ch.secret_set && (
                        <Badge variant="outline" className="text-[10px]">
                          {t('notify.secretSet')}
                        </Badge>
                      )}
                      {ch.last_status === 'ok' && (
                        <span className="inline-flex items-center gap-1 text-[11px] text-emerald-600 dark:text-emerald-400">
                          <CheckCircle2 className="h-3 w-3" />
                          {t('notify.statusOk')}
                        </span>
                      )}
                      {ch.last_status === 'error' && (
                        <span
                          className="inline-flex items-center gap-1 text-[11px] text-rose-600 dark:text-rose-400"
                          title={ch.last_error}
                        >
                          <XCircle className="h-3 w-3" />
                          {t('notify.statusError')}
                        </span>
                      )}
                    </div>
                    <div className="truncate font-mono text-[11px] text-muted-foreground">
                      {ch.type === 'telegram' ? `chat_id: ${ch.chat_id || '-'}` : ch.url_masked || '-'}
                    </div>
                    {ch.last_error && (
                      <div className="text-[11px] text-rose-600 dark:text-rose-400">
                        {ch.last_error}
                      </div>
                    )}
                    {testNotice?.id === ch.id && (
                      <div
                        className={
                          testNotice.ok
                            ? 'text-[11px] text-emerald-600 dark:text-emerald-400'
                            : 'text-[11px] text-rose-600 dark:text-rose-400'
                        }
                      >
                        {testNotice.text}
                      </div>
                    )}
                  </div>
                </div>

                <div className="flex shrink-0 flex-wrap items-center gap-1">
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    disabled={testingId === ch.id}
                    onClick={() => handleTest(ch)}
                    className="h-7 gap-1 px-2 text-[11px]"
                  >
                    <Send className="h-3 w-3" />
                    <span>{testingId === ch.id ? t('notify.testing') : t('notify.test')}</span>
                  </Button>
                  <Button
                    type="button"
                    size="sm"
                    variant="ghost"
                    onClick={() => handleToggleEnabled(ch)}
                    className="h-7 px-2 text-[11px]"
                  >
                    {ch.enabled ? t('notify.disable') : t('notify.enable')}
                  </Button>
                  <Button
                    type="button"
                    size="sm"
                    variant="ghost"
                    onClick={() => openEdit(ch)}
                    aria-label={t('notify.edit')}
                    className="h-7 px-2"
                  >
                    <Pencil className="h-3.5 w-3.5" />
                  </Button>
                  {confirmDeleteId === ch.id ? (
                    <Button
                      type="button"
                      size="sm"
                      variant="destructive"
                      onClick={() => handleDelete(ch.id)}
                      className="h-7 px-2 text-[11px]"
                    >
                      {t('notify.confirmDelete')}
                    </Button>
                  ) : (
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      onClick={() => setConfirmDeleteId(ch.id)}
                      aria-label={t('common.delete')}
                      className="h-7 px-2 text-destructive hover:text-destructive"
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                    </Button>
                  )}
                </div>
              </div>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}
