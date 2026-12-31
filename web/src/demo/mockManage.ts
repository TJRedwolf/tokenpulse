import type {
  BudgetDTO,
  DeviceAlertDTO,
  ModelPrice,
  NotificationChannelDTO,
  ReportScheduleDTO,
} from '@/types/api';
import { normalizeThresholds } from '../lib/budget';
import { profileUsername } from '../lib/utils';
import { computeBudgetStatuses, renderDemoCardSvg } from './mockAnalytics';
import { BASE_PRICING, jsonResp, type DemoState, type DeviceDef } from './mockSeed';

type FieldValidator = (value: unknown) => boolean;

const PROFILE_PAGE_FIELDS = [
  'username', 'nickname', 'bio', 'website', 'tz', 'overview', 'stats', 'heatmap', 'tools', 'models', 'trend', 'badge',
  'badge_metrics', 'breakdown_range', 'show_cost', 'theme', 'skin', 'accent', 'compact', 'hide_border', 'transparent_bg',
] as const;
const PROFILE_SKINS = new Set(['default', 'github', 'tokyo', 'dracula', 'nord', 'catppuccin', '']);
const CARD_RANGES = new Set(['all', '365d', '30d']);
const CARD_THEMES = new Set(['auto', 'light', 'dark', '']);
const BADGE_METRICS = new Set(['tokens', '30d', 'streak', 'active']);
const CHANNEL_TYPES = new Set(['webhook', 'telegram', 'feishu', 'wecom', 'dingtalk', 'discord']);
const NOTIFY_SCOPES = new Set(['personal', 'team', 'global']);
const BUDGET_METRICS = new Set(['tokens', 'cost']);
const BUDGET_PERIODS = new Set(['day', 'week', 'month']);
const REPORT_FREQUENCIES = new Set(['daily', 'weekly', 'monthly']);
const DEVICE_ALERT_SCOPES = new Set(['personal', 'global']);

function hasOwn(value: Record<string, unknown>, key: string): boolean {
  return Object.prototype.hasOwnProperty.call(value, key);
}

function isPlainObject(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function isString(value: unknown): value is string {
  return typeof value === 'string';
}

function isNonEmptyString(value: unknown): value is string {
  return isString(value) && value.trim().length > 0;
}

function isFiniteNonNegative(value: unknown): value is number {
  return typeof value === 'number' && Number.isFinite(value) && value >= 0;
}

function isTokenPrice(value: unknown): boolean {
  return isFiniteNonNegative(value) && value <= 1;
}

function isStringArray(value: unknown): value is string[] {
  return Array.isArray(value) && value.every((item) => typeof item === 'string');
}

function isStringArrayMax(value: unknown, max: number): value is string[] {
  return isStringArray(value) && value.length <= max;
}

function isIntegerBetween(value: unknown, min: number, max: number): value is number {
  return typeof value === 'number' && Number.isInteger(value) && value >= min && value <= max;
}

function isBudgetThresholds(value: unknown): value is number[] {
  return Array.isArray(value)
    && value.length > 0
    && value.every((item) => isIntegerBetween(item, 1, 200))
    && new Set(value).size <= 5;
}

function isStringMap(value: unknown): value is Record<string, string> {
  return isPlainObject(value) && Object.values(value).every((item) => typeof item === 'string');
}

function isEnum(set: Set<string>): FieldValidator {
  return (value) => typeof value === 'string' && set.has(value);
}

function invalidField(field: string): Response {
  return jsonResp({ message: `Invalid ${field}.` }, 400);
}

function validateFields(body: Record<string, unknown>, fields: Record<string, FieldValidator>): Response | null {
  for (const [field, validator] of Object.entries(fields)) {
    if (hasOwn(body, field) && !validator(body[field])) return invalidField(field);
  }
  return null;
}

function copyAllowedFields<T extends object>(current: T, body: Record<string, unknown>, fields: readonly string[]): T {
  const next = { ...current } as T;
  for (const field of fields) {
    if (hasOwn(body, field)) {
      const value = body[field];
      (next as Record<string, unknown>)[field] = Array.isArray(value) ? [...value] : value;
    }
  }
  return next;
}

function isValidAccent(value: unknown): boolean {
  return value === '' || (typeof value === 'string' && /^[0-9a-fA-F]{6}$/.test(value));
}

const stringOrEmpty = (value: unknown, fallback: string): string => (typeof value === 'string' ? value.trim() : fallback);

// Analytics uses per-million rates. Keep manual API values alongside them to
// avoid a second rounding when returning the price to the editor.
type DemoRate = (typeof BASE_PRICING)[string] & {
  updatedAt: string;
  perToken?: Pick<ModelPrice,
    'input_cost_per_token' | 'output_cost_per_token' | 'cache_read_cost_per_token' | 'cache_write_cost_per_token'
  >;
};

function getPricingList(state: DemoState): ModelPrice[] {
  return [...state.pricingState.entries()]
    .map(([model, r]: [string, DemoRate]) => ({
      id: `price-${model}`,
      model,
      ...(r.perToken ?? {
        input_cost_per_token: r.input / 1e6,
        output_cost_per_token: r.output / 1e6,
        cache_read_cost_per_token: r.cacheRead / 1e6,
        cache_write_cost_per_token: r.cacheWrite / 1e6,
      }),
      cache_read_price_set: r.cacheReadPriceSet !== false || r.cacheRead > 0,
      source: r.source,
      is_override: r.isOverride,
      updated_at: r.updatedAt,
    }))
    .sort((a, b) => a.model.localeCompare(b.model));
}

function handleDevicesRequest(
  state: DemoState,
  method: string,
  pathname: string,
  body: Record<string, unknown>
): Response | null {
  const { devices, demoUser } = state;

  if (pathname === '/api/tokenpulse/devices' && method === 'GET') {
    const now = Date.now();
    return jsonResp(
      devices.map((d) => ({
        id: d.id,
        name: d.name,
        owner: demoUser.id,
        group_name: d.group_name,
        tags: d.tags,
        os: d.os,
        os_distro: d.os_distro,
        arch: d.arch,
        agent_version: d.agent_version,
        active_tools: d.tools,
        last_seen: new Date(now - d.lastSeenMinAgo * 60000).toISOString(),
        online: d.online,
        disabled: d.disabled,
        deploy_mode: d.deploy_mode,
        can_self_update: d.deploy_mode === 'binary',
      }))
    );
  }

  if (pathname === '/api/tokenpulse/devices' && method === 'POST') {
    const invalid = validateFields(body, {
      name: isNonEmptyString,
      group_name: isString,
      tags: isStringArray,
    });
    if (invalid) return invalid;
    const newId = `dev-${Math.random().toString(36).slice(2, 8)}`;
    const created: DeviceDef = {
      id: newId,
      name: stringOrEmpty(body.name, 'new-device'),
      os: 'linux',
      arch: 'amd64',
      online: true,
      disabled: false,
      deploy_mode: 'binary',
      group_name: typeof body.group_name === 'string' ? body.group_name.trim() : '',
      tags: Array.isArray(body.tags) ? [...body.tags] : [],
      lastSeenMinAgo: 0,
      agent_version: 'v0.5.2',
      tools: ['claude-code'],
      health: { status: 'ok', issue_count: 0, issue_codes: [] },
    };
    devices.push(created);
    return jsonResp({
      device_id: newId,
      device_token: `tp_dev_demo_${Math.random().toString(36).slice(2, 14)}`,
      name: created.name,
      group_name: created.group_name,
      tags: created.tags,
    });
  }

  const devMatch = pathname.match(/^\/api\/tokenpulse\/devices\/([^/]+)(\/.*)?$/);
  if (!devMatch) return null;

  const id = decodeURIComponent(devMatch[1]);
  const sub = devMatch[2] || '';
  const dev = devices.find((d) => d.id === id);
  if (!dev) return jsonResp({ message: 'Device not found.' }, 404);
  if (sub === '/health') {
    if (method !== 'GET') return jsonResp({ message: 'Device not found.' }, 404);
    const now = Date.now();
    const mins = dev.lastSeenMinAgo;
    return jsonResp({
      online: dev.online,
      disabled: dev.disabled,
      historical: false,
      last_seen_at: new Date(now - mins * 60000).toISOString(),
      received_at: new Date(now - mins * 60000).toISOString(),
      collection_health: {
        started_at: new Date(now - 9 * 86400000).toISOString(),
        heartbeat_interval_ms: 30000,
        shared_root_error: false,
        last_upload_at: new Date(now - mins * 60000).toISOString(),
        pending_records: 0,
        upload_failures: 0,
        tools: dev.tools.map((tool) => ({
          tool,
          detected: true,
          readable: true,
          last_scan_at: new Date(now - mins * 60000).toISOString(),
          last_collected_at: new Date(now - (mins + 2) * 60000).toISOString(),
          read_errors: 0,
          parse_errors: 0,
          status: !dev.online ? 'idle' : 'ok',
        })),
      },
    });
  }
  if (sub === '/rotate-token') {
    if (method !== 'POST') return jsonResp({ message: 'Device not found.' }, 404);
    return jsonResp({ device_id: id, device_token: `tp_dev_demo_rotated_${Math.random().toString(36).slice(2, 10)}` });
  }
  if (sub === '/update') {
    if (method !== 'POST') return jsonResp({ message: 'Device not found.' }, 404);
    dev.agent_version = 'v0.5.2';
    return jsonResp({ ok: true, triggered: 1, skipped: 0, status: 'pending' });
  }
  if (sub === '' && method === 'PATCH') {
    const invalid = validateFields(body, {
      name: isNonEmptyString,
      group_name: isString,
      tags: isStringArray,
      disabled: (value) => typeof value === 'boolean',
    });
    if (invalid) return invalid;
    if (typeof body.name === 'string') dev.name = body.name.trim();
    if (typeof body.group_name === 'string') dev.group_name = body.group_name.trim();
    if (Array.isArray(body.tags)) dev.tags = [...body.tags];
    if (typeof body.disabled === 'boolean') {
      dev.disabled = body.disabled;
      // A disabled device never reports as online; re-enabling reflects recent heartbeat freshness.
      dev.online = !body.disabled && dev.lastSeenMinAgo <= 5;
    }
    return jsonResp({ id: dev.id, name: dev.name, online: dev.online, disabled: dev.disabled });
  }
  if (sub === '' && method === 'DELETE') {
    const idx = devices.findIndex((d) => d.id === id);
    if (idx >= 0) devices.splice(idx, 1);
    for (const day of state.dayRecords) {
      day.entries = day.entries.filter((entry) => entry.device !== id);
    }
    return new Response(null, { status: 204 });
  }
  if (sub !== '' || method !== 'GET') return jsonResp({ message: 'Device not found.' }, 404);
  return jsonResp({ id, name: dev.name, online: dev.online });
}

function handlePricingAndUpdatesRequest(
  state: DemoState,
  method: string,
  pathname: string,
  params: URLSearchParams,
  isAuthed: boolean,
  body: Record<string, unknown>
): Response | null {
  const { pricingState, devices } = state;

  if (pathname === '/api/tokenpulse/pricing') {
    if (method === 'GET') return jsonResp(getPricingList(state));
    if (method === 'PUT') {
      const invalid = validateFields(body, {
        model: isNonEmptyString,
        input_cost_per_token: isTokenPrice,
        output_cost_per_token: isTokenPrice,
        cache_read_cost_per_token: isTokenPrice,
        cache_read_price_set: (value) => typeof value === 'boolean',
        cache_write_cost_per_token: isTokenPrice,
      });
      if (invalid || !isNonEmptyString(body.model)) return invalid ?? invalidField('model');
      const model = body.model.trim();
      const inputPerToken = typeof body.input_cost_per_token === 'number' ? body.input_cost_per_token : 0;
      const outputPerToken = typeof body.output_cost_per_token === 'number' ? body.output_cost_per_token : 0;
      const cacheReadPerToken = typeof body.cache_read_cost_per_token === 'number' ? body.cache_read_cost_per_token : 0;
      const cacheWritePerToken = typeof body.cache_write_cost_per_token === 'number' ? body.cache_write_cost_per_token : 0;
      const rate: DemoRate = {
        perToken: {
          input_cost_per_token: inputPerToken,
          output_cost_per_token: outputPerToken,
          cache_read_cost_per_token: cacheReadPerToken,
          cache_write_cost_per_token: cacheWritePerToken,
        },
        input: inputPerToken * 1e6,
        output: outputPerToken * 1e6,
        cacheRead: cacheReadPerToken * 1e6,
        cacheReadPriceSet: Boolean(body.cache_read_price_set) || cacheReadPerToken > 0,
        cacheWrite: cacheWritePerToken * 1e6,
        source: 'manual',
        isOverride: true,
        updatedAt: new Date().toISOString(),
      };
      pricingState.set(model, rate);
      return jsonResp(getPricingList(state).find((p) => p.model === model));
    }
    if (method === 'DELETE') {
      const m = params.get('model');
      if (m && BASE_PRICING[m]) pricingState.set(m, { ...BASE_PRICING[m], updatedAt: new Date().toISOString() });
      else if (m) pricingState.delete(m);
      return new Response(null, { status: 204 });
    }
  }

  if (pathname === '/api/tokenpulse/pricing/sync') {
    return jsonResp({ ok: true, synced: pricingState.size, backfilled: 0 });
  }

  if (pathname === '/api/tokenpulse/updates' || pathname === '/api/tokenpulse/updates/check') {
    // Guests get the redacted view the Hub serves: no deploy/webhook details, no device counts.
    const outdated = isAuthed ? devices.filter((d) => d.agent_version !== 'v0.5.2').length : 0;
    return jsonResp({
      hub: {
        current_version: 'v0.5.2',
        latest_version: 'v0.5.2',
        update_available: false,
        deploy_mode: isAuthed ? 'docker' : '',
        can_self_update: false,
        webhook_enabled: isAuthed,
      },
      latest_release: {
        version: 'v0.5.2',
        tag_name: 'v0.5.2',
        name: 'v0.5.2 — Cost Breakdown & Semantic Palettes',
        body: 'Upgraded Token Split, Trend & Efficiency views with four-way cost attribution, semantic cache hit scales, and offline brand icons.',
        html_url: 'https://github.com/TJRedwolf/tokenpulse/releases/tag/v0.5.2',
        published_at: new Date(Date.now() - 2 * 86400000).toISOString(),
      },
      checked_at: new Date().toISOString(),
      check_enabled: true,
      outdated_devices: outdated,
    });
  }

  if (pathname.startsWith('/api/tokenpulse/updates/')) {
    for (const d of devices) d.agent_version = 'v0.5.2';
    return jsonResp({ ok: true, triggered: 1, skipped: 0, status: 'pending' });
  }

  if (pathname === '/api/tokenpulse/fx/sync') {
    return jsonResp({
      fx_rates: { CNY: 7.22, EUR: 0.92, JPY: 153.4, GBP: 0.79, HKD: 7.78, TWD: 32.4 },
      fx_sources: { CNY: 'live', EUR: 'live', JPY: 'live', GBP: 'live', HKD: 'live', TWD: 'live' },
      fx_updated_at: new Date().toISOString(),
      fx_sync_enabled: true,
    });
  }

  return null;
}

function handleProfileAndAuthRequest(
  state: DemoState,
  method: string,
  pathname: string,
  params: URLSearchParams,
  isAuthed: boolean,
  body: Record<string, unknown>
): Response | null {
  const { demoUser, profileState } = state;

  if (pathname === '/api/tokenpulse/me') {
    if (method === 'PATCH') {
      const invalid = validateFields(body, {
        name: isString,
        share_team_view: (value) => typeof value === 'boolean',
        project_aliases: isStringMap,
      });
      if (invalid) return invalid;
      if (typeof body.name === 'string') profileState.name = body.name.trim();
      if (typeof body.share_team_view === 'boolean') profileState.share_team_view = body.share_team_view;
      if (isStringMap(body.project_aliases)) profileState.project_aliases = { ...body.project_aliases };
    }
    return jsonResp(profileState);
  }

  if (pathname === '/api/tokenpulse/me/page') {
    if (method === 'PUT') {
      const invalid = validateFields(body, {
        username: (value) => typeof value === 'string' && profileUsername.test(value),
        nickname: isString,
        bio: isString,
        website: isString,
        tz: isNonEmptyString,
        overview: (value) => typeof value === 'boolean',
        stats: (value) => typeof value === 'boolean',
        heatmap: (value) => typeof value === 'boolean',
        tools: (value) => typeof value === 'boolean',
        models: (value) => typeof value === 'boolean',
        trend: (value) => typeof value === 'boolean',
        badge: (value) => typeof value === 'boolean',
        badge_metrics: (value) => isStringArray(value) && value.every((item) => BADGE_METRICS.has(item)),
        breakdown_range: isEnum(CARD_RANGES),
        show_cost: (value) => typeof value === 'boolean',
        theme: isEnum(CARD_THEMES),
        skin: isEnum(PROFILE_SKINS),
        accent: isValidAccent,
        compact: (value) => typeof value === 'boolean',
        hide_border: (value) => typeof value === 'boolean',
        transparent_bg: (value) => typeof value === 'boolean',
      });
      if (invalid) return invalid;
      state.publicPageState = {
        ...copyAllowedFields(state.publicPageState, body, PROFILE_PAGE_FIELDS),
        enabled: true,
      };
    } else if (method === 'DELETE') {
      state.publicPageState = { ...state.publicPageState, enabled: false };
    }
    return jsonResp(state.publicPageState);
  }

  if (pathname === '/api/tokenpulse/me/card.svg') {
    return new Response(renderDemoCardSvg(state, params), {
      headers: { 'Content-Type': 'image/svg+xml; charset=utf-8' },
    });
  }

  if (pathname === '/api/collections/users/auth-with-password') {
    const id = String(body.identity || '').trim().toLowerCase();
    const pw = String(body.password || '');
    if ((id === 'demo' || id === 'alex@tokenpulse.dev') && pw === 'demo') {
      return jsonResp({ token: 'demo-token', record: demoUser });
    }
    return jsonResp({ message: 'Authentication failed. Demo admin: demo / demo' }, 400);
  }

  if (pathname === '/api/collections/users/auth-refresh') {
    if (isAuthed) return jsonResp({ token: 'demo-token', record: demoUser });
    return jsonResp({ message: 'Authentication required.' }, 401);
  }

  return null;
}

function handleNotifyRequest(
  state: DemoState,
  method: string,
  pathname: string,
  isAuthed: boolean,
  body: Record<string, unknown>
): Response | null {
  const { budgetsState, notifyChannels, reportsState, deviceAlertsState } = state;

  if (pathname === '/api/tokenpulse/notify/budgets/status') {
    return jsonResp(isAuthed ? computeBudgetStatuses(state) : []);
  }
  if (pathname === '/api/tokenpulse/notify/budgets') {
    if (method === 'GET') return jsonResp(budgetsState);
    if (method === 'POST') {
      const invalid = validateFields(body, {
        name: isNonEmptyString,
        scope: isEnum(NOTIFY_SCOPES),
        team_group: isString,
        metric: isEnum(BUDGET_METRICS),
        period: isEnum(BUDGET_PERIODS),
        limit: isFiniteNonNegative,
        thresholds: isBudgetThresholds,
        tz: isNonEmptyString,
        locale: isEnum(new Set(['zh', 'en'])),
        channel_ids: (value) => isStringArrayMax(value, 10),
        enabled: (value) => typeof value === 'boolean',
      });
      if (invalid) return invalid;
      const item: BudgetDTO = {
        id: `bud-${Math.random().toString(36).slice(2, 8)}`,
        name: 'New Budget',
        scope: 'personal',
        metric: 'cost',
        period: 'month',
        limit: 200,
        thresholds: [80, 100],
        tz: 'Asia/Shanghai',
        locale: 'zh',
        channel_ids: [],
        enabled: true,
      };
      const budgetBody = isBudgetThresholds(body.thresholds)
        ? { ...body, thresholds: normalizeThresholds(body.thresholds) }
        : body;
      const created = copyAllowedFields(item, budgetBody, ['name', 'scope', 'team_group', 'metric', 'period', 'limit', 'thresholds', 'tz', 'locale', 'channel_ids', 'enabled']);
      budgetsState.push(created);
      return jsonResp(created);
    }
  }
  const budM = pathname.match(/^\/api\/tokenpulse\/notify\/budgets\/([^/]+)$/);
  if (budM) {
    const id = decodeURIComponent(budM[1]);
    const idx = budgetsState.findIndex((b) => b.id === id);
    if (method === 'PATCH' && idx >= 0) {
      const invalid = validateFields(body, {
        name: isNonEmptyString,
        scope: isEnum(NOTIFY_SCOPES),
        team_group: isString,
        metric: isEnum(BUDGET_METRICS),
        period: isEnum(BUDGET_PERIODS),
        limit: isFiniteNonNegative,
        thresholds: isBudgetThresholds,
        tz: isNonEmptyString,
        locale: isEnum(new Set(['zh', 'en'])),
        channel_ids: (value) => isStringArrayMax(value, 10),
        enabled: (value) => typeof value === 'boolean',
      });
      if (invalid) return invalid;
      const budgetBody = isBudgetThresholds(body.thresholds)
        ? { ...body, thresholds: normalizeThresholds(body.thresholds) }
        : body;
      budgetsState[idx] = copyAllowedFields(budgetsState[idx], budgetBody, ['name', 'scope', 'team_group', 'metric', 'period', 'limit', 'thresholds', 'tz', 'locale', 'channel_ids', 'enabled']);
      return jsonResp(budgetsState[idx]);
    }
    if (method === 'DELETE') {
      if (idx >= 0) budgetsState.splice(idx, 1);
      return new Response(null, { status: 204 });
    }
  }

  if (pathname === '/api/tokenpulse/notify/channels') {
    if (method === 'GET') return jsonResp(notifyChannels);
    if (method === 'POST') {
      const invalid = validateFields(body, {
        name: isNonEmptyString,
        type: isEnum(CHANNEL_TYPES),
        url: isString,
        chat_id: isString,
        secret: isString,
        enabled: (value) => typeof value === 'boolean',
      });
      if (invalid) return invalid;
      const item: NotificationChannelDTO = {
        id: `ch-${Math.random().toString(36).slice(2, 8)}`,
        name: stringOrEmpty(body.name, 'New Channel'),
        type: (typeof body.type === 'string' ? body.type : 'webhook') as NotificationChannelDTO['type'],
        url_masked: 'https://****/webhook',
        chat_id: typeof body.chat_id === 'string' ? body.chat_id : '',
        secret_set: Boolean(body.secret),
        enabled: body.enabled !== false,
        last_status: 'ok',
      };
      notifyChannels.push(item);
      return jsonResp(item);
    }
  }
  const chM = pathname.match(/^\/api\/tokenpulse\/notify\/channels\/([^/]+)(\/test)?$/);
  if (chM) {
    const id = decodeURIComponent(chM[1]);
    if (chM[2] === '/test') return jsonResp({ ok: true });
    const idx = notifyChannels.findIndex((c) => c.id === id);
    if (method === 'PATCH' && idx >= 0) {
      const invalid = validateFields(body, {
        name: isNonEmptyString,
        type: isEnum(CHANNEL_TYPES),
        url: isString,
        chat_id: isString,
        secret: isString,
        enabled: (value) => typeof value === 'boolean',
      });
      if (invalid) return invalid;
      notifyChannels[idx] = copyAllowedFields(notifyChannels[idx], body, ['name', 'type', 'chat_id', 'enabled']);
      if (hasOwn(body, 'secret')) notifyChannels[idx].secret_set = true;
      return jsonResp(notifyChannels[idx]);
    }
    if (method === 'DELETE') {
      if (idx >= 0) notifyChannels.splice(idx, 1);
      return new Response(null, { status: 204 });
    }
  }

  if (pathname === '/api/tokenpulse/notify/reports') {
    if (method === 'GET') return jsonResp(reportsState);
    if (method === 'POST') {
      const invalid = validateFields(body, {
        name: isNonEmptyString,
        scope: isEnum(NOTIFY_SCOPES),
        team_group: isString,
        frequency: isEnum(REPORT_FREQUENCIES),
        hour: (value) => isIntegerBetween(value, 0, 23),
        weekday: (value) => isIntegerBetween(value, 1, 7),
        month_day: (value) => isIntegerBetween(value, 1, 28),
        tz: isNonEmptyString,
        include_cost: (value) => typeof value === 'boolean',
        locale: isEnum(new Set(['zh', 'en'])),
        channel_ids: (value) => isStringArrayMax(value, 10),
        enabled: (value) => typeof value === 'boolean',
      });
      if (invalid) return invalid;
      const item: ReportScheduleDTO = {
        id: `rep-${Math.random().toString(36).slice(2, 8)}`,
        name: 'Scheduled Digest',
        scope: 'personal',
        frequency: 'weekly',
        hour: 9,
        weekday: 1,
        tz: 'Asia/Shanghai',
        include_cost: true,
        locale: 'zh',
        channel_ids: [],
        enabled: true,
      };
      const created = copyAllowedFields(item, body, ['name', 'scope', 'team_group', 'frequency', 'hour', 'weekday', 'month_day', 'tz', 'include_cost', 'locale', 'channel_ids', 'enabled']);
      reportsState.push(created);
      return jsonResp(created);
    }
  }
  const repM = pathname.match(/^\/api\/tokenpulse\/notify\/reports\/([^/]+)(\/send)?$/);
  if (repM) {
    const id = decodeURIComponent(repM[1]);
    if (repM[2] === '/send') return jsonResp({ ok: true });
    const idx = reportsState.findIndex((r) => r.id === id);
    if (method === 'PATCH' && idx >= 0) {
      const invalid = validateFields(body, {
        name: isNonEmptyString,
        scope: isEnum(NOTIFY_SCOPES),
        team_group: isString,
        frequency: isEnum(REPORT_FREQUENCIES),
        hour: (value) => isIntegerBetween(value, 0, 23),
        weekday: (value) => isIntegerBetween(value, 1, 7),
        month_day: (value) => isIntegerBetween(value, 1, 28),
        tz: isNonEmptyString,
        include_cost: (value) => typeof value === 'boolean',
        locale: isEnum(new Set(['zh', 'en'])),
        channel_ids: (value) => isStringArrayMax(value, 10),
        enabled: (value) => typeof value === 'boolean',
      });
      if (invalid) return invalid;
      reportsState[idx] = copyAllowedFields(reportsState[idx], body, ['name', 'scope', 'team_group', 'frequency', 'hour', 'weekday', 'month_day', 'tz', 'include_cost', 'locale', 'channel_ids', 'enabled']);
      return jsonResp(reportsState[idx]);
    }
    if (method === 'DELETE') {
      if (idx >= 0) reportsState.splice(idx, 1);
      return new Response(null, { status: 204 });
    }
  }

  if (pathname === '/api/tokenpulse/notify/device-alerts') {
    if (method === 'GET') return jsonResp(deviceAlertsState);
    if (method === 'POST') {
      const invalid = validateFields(body, {
        name: isNonEmptyString,
        scope: isEnum(DEVICE_ALERT_SCOPES),
        device_ids: (value) => isStringArray(value) && value.length <= 50,
        offline_minutes: (value) => isIntegerBetween(value, 5, 1440),
        notify_recovery: (value) => typeof value === 'boolean',
        include_health_errors: (value) => typeof value === 'boolean',
        tz: isNonEmptyString,
        locale: isEnum(new Set(['zh', 'en'])),
        channel_ids: (value) => isStringArrayMax(value, 10),
        enabled: (value) => typeof value === 'boolean',
      });
      if (invalid) return invalid;
      const item: DeviceAlertDTO = {
        id: `dalert-${Math.random().toString(36).slice(2, 8)}`,
        name: 'Device Health Alert',
        scope: 'personal',
        device_ids: [],
        offline_minutes: 30,
        notify_recovery: true,
        include_health_errors: true,
        tz: 'Asia/Shanghai',
        locale: 'zh',
        channel_ids: [],
        enabled: true,
      };
      const created = copyAllowedFields(item, body, ['name', 'scope', 'device_ids', 'offline_minutes', 'notify_recovery', 'include_health_errors', 'tz', 'locale', 'channel_ids', 'enabled']);
      deviceAlertsState.push(created);
      return jsonResp(created);
    }
  }
  const daM = pathname.match(/^\/api\/tokenpulse\/notify\/device-alerts\/([^/]+)$/);
  if (daM) {
    const id = decodeURIComponent(daM[1]);
    const idx = deviceAlertsState.findIndex((a) => a.id === id);
    if (method === 'PATCH' && idx >= 0) {
      const invalid = validateFields(body, {
        name: isNonEmptyString,
        scope: isEnum(DEVICE_ALERT_SCOPES),
        device_ids: (value) => isStringArray(value) && value.length <= 50,
        offline_minutes: (value) => isIntegerBetween(value, 5, 1440),
        notify_recovery: (value) => typeof value === 'boolean',
        include_health_errors: (value) => typeof value === 'boolean',
        tz: isNonEmptyString,
        locale: isEnum(new Set(['zh', 'en'])),
        channel_ids: (value) => isStringArrayMax(value, 10),
        enabled: (value) => typeof value === 'boolean',
      });
      if (invalid) return invalid;
      deviceAlertsState[idx] = copyAllowedFields(deviceAlertsState[idx], body, ['name', 'scope', 'device_ids', 'offline_minutes', 'notify_recovery', 'include_health_errors', 'tz', 'locale', 'channel_ids', 'enabled']);
      return jsonResp(deviceAlertsState[idx]);
    }
    if (method === 'DELETE') {
      if (idx >= 0) deviceAlertsState.splice(idx, 1);
      return new Response(null, { status: 204 });
    }
  }

  return null;
}

export function handleManageRequest(
  state: DemoState,
  method: string,
  pathname: string,
  params: URLSearchParams,
  isAuthed: boolean,
  body: Record<string, unknown>
): Response | null {
  return (
    handleDevicesRequest(state, method, pathname, body) ??
    handlePricingAndUpdatesRequest(state, method, pathname, params, isAuthed, body) ??
    handleProfileAndAuthRequest(state, method, pathname, params, isAuthed, body) ??
    handleNotifyRequest(state, method, pathname, isAuthed, body)
  );
}
