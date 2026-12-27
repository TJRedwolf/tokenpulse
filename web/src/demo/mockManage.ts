import type {
  BudgetDTO,
  DeviceAlertDTO,
  ModelPrice,
  NotificationChannelDTO,
  ProfilePageSettings,
  ReportScheduleDTO,
} from '@/types/api';
import { computeBudgetStatuses, renderDemoCardSvg } from './mockAnalytics';
import { BASE_PRICING, jsonResp, type DemoState, type DeviceDef } from './mockSeed';

function getPricingList(state: DemoState): ModelPrice[] {
  return [...state.pricingState.entries()]
    .map(([model, r]) => ({
      id: `price-${model}`,
      model,
      input_cost_per_token: r.input / 1e6,
      output_cost_per_token: r.output / 1e6,
      cache_read_cost_per_token: r.cacheRead / 1e6,
      cache_read_price_set: r.cacheReadPriceSet !== false || r.cacheRead > 0,
      cache_write_cost_per_token: r.cacheWrite / 1e6,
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
    const newId = `dev-${Math.random().toString(36).slice(2, 8)}`;
    const created: DeviceDef = {
      id: newId,
      name: typeof body.name === 'string' && body.name ? body.name : 'new-device',
      os: 'linux',
      arch: 'amd64',
      online: true,
      disabled: false,
      deploy_mode: 'binary',
      group_name: typeof body.group_name === 'string' ? body.group_name : '',
      tags: Array.isArray(body.tags) ? body.tags.map(String) : [],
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
  if (sub === '/health') {
    const now = Date.now();
    const mins = dev ? dev.lastSeenMinAgo : 1;
    return jsonResp({
      online: dev ? dev.online : true,
      disabled: dev ? dev.disabled : false,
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
        tools: (dev ? dev.tools : ['claude-code']).map((tool) => ({
          tool,
          detected: true,
          readable: true,
          last_scan_at: new Date(now - mins * 60000).toISOString(),
          last_collected_at: new Date(now - (mins + 2) * 60000).toISOString(),
          read_errors: 0,
          parse_errors: 0,
          status: dev && !dev.online ? 'idle' : 'ok',
        })),
      },
    });
  }
  if (sub === '/rotate-token') {
    return jsonResp({ device_id: id, device_token: `tp_dev_demo_rotated_${Math.random().toString(36).slice(2, 10)}` });
  }
  if (sub === '/update') {
    if (dev) dev.agent_version = 'v0.5.2';
    return jsonResp({ ok: true, triggered: 1, skipped: 0, status: 'pending' });
  }
  if (method === 'PATCH' && dev) {
    if (typeof body.name === 'string') dev.name = body.name;
    if (typeof body.group_name === 'string') dev.group_name = body.group_name;
    if (Array.isArray(body.tags)) dev.tags = body.tags.map(String);
    if (typeof body.disabled === 'boolean') {
      dev.disabled = body.disabled;
      // A disabled device never reports as online; re-enabling reflects recent heartbeat freshness.
      dev.online = !body.disabled && dev.lastSeenMinAgo <= 5;
    }
    return jsonResp({ id: dev.id, name: dev.name, online: dev.online, disabled: dev.disabled });
  }
  if (method === 'DELETE') {
    const idx = devices.findIndex((d) => d.id === id);
    if (idx >= 0) devices.splice(idx, 1);
    return new Response(null, { status: 204 });
  }
  return jsonResp({ id, name: dev ? dev.name : id, online: dev ? dev.online : true });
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
    if (method === 'PUT' && typeof body.model === 'string' && body.model) {
      const cacheReadPerM = Number(body.cache_read_cost_per_token || 0) * 1e6;
      pricingState.set(body.model, {
        input: Number(body.input_cost_per_token || 0) * 1e6,
        output: Number(body.output_cost_per_token || 0) * 1e6,
        cacheRead: cacheReadPerM,
        cacheReadPriceSet: Boolean(body.cache_read_price_set) || cacheReadPerM > 0,
        cacheWrite: Number(body.cache_write_cost_per_token || 0) * 1e6,
        source: 'manual',
        isOverride: true,
        updatedAt: new Date().toISOString(),
      });
      return jsonResp(getPricingList(state).find((p) => p.model === body.model));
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
      if (typeof body.name === 'string') profileState.name = body.name;
      if (typeof body.share_team_view === 'boolean') profileState.share_team_view = body.share_team_view;
      if (body.project_aliases && typeof body.project_aliases === 'object') {
        profileState.project_aliases = body.project_aliases as Record<string, string>;
      }
    }
    return jsonResp(profileState);
  }

  if (pathname === '/api/tokenpulse/me/page') {
    if (method === 'PUT') {
      state.publicPageState = { ...state.publicPageState, ...(body as Partial<ProfilePageSettings>), enabled: true };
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
        ...(body as Partial<BudgetDTO>),
      };
      budgetsState.push(item);
      return jsonResp(item);
    }
  }
  const budM = pathname.match(/^\/api\/tokenpulse\/notify\/budgets\/([^/]+)$/);
  if (budM) {
    const id = decodeURIComponent(budM[1]);
    const idx = budgetsState.findIndex((b) => b.id === id);
    if (method === 'PATCH' && idx >= 0) {
      budgetsState[idx] = { ...budgetsState[idx], ...(body as Partial<BudgetDTO>) };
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
      const item: NotificationChannelDTO = {
        id: `ch-${Math.random().toString(36).slice(2, 8)}`,
        name: typeof body.name === 'string' && body.name ? body.name : 'New Channel',
        type: (body.type as NotificationChannelDTO['type']) || 'webhook',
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
      notifyChannels[idx] = { ...notifyChannels[idx], ...(body as Partial<NotificationChannelDTO>) };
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
        ...(body as Partial<ReportScheduleDTO>),
      };
      reportsState.push(item);
      return jsonResp(item);
    }
  }
  const repM = pathname.match(/^\/api\/tokenpulse\/notify\/reports\/([^/]+)(\/send)?$/);
  if (repM) {
    const id = decodeURIComponent(repM[1]);
    if (repM[2] === '/send') return jsonResp({ ok: true });
    const idx = reportsState.findIndex((r) => r.id === id);
    if (method === 'PATCH' && idx >= 0) {
      reportsState[idx] = { ...reportsState[idx], ...(body as Partial<ReportScheduleDTO>) };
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
        ...(body as Partial<DeviceAlertDTO>),
      };
      deviceAlertsState.push(item);
      return jsonResp(item);
    }
  }
  const daM = pathname.match(/^\/api\/tokenpulse\/notify\/device-alerts\/([^/]+)$/);
  if (daM) {
    const id = decodeURIComponent(daM[1]);
    const idx = deviceAlertsState.findIndex((a) => a.id === id);
    if (method === 'PATCH' && idx >= 0) {
      deviceAlertsState[idx] = { ...deviceAlertsState[idx], ...(body as Partial<DeviceAlertDTO>) };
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
