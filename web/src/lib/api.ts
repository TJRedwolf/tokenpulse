import { buildAnalyticsParams } from '@/lib/analyticsQuery';
import { BoundedEtagCache, buildAnalyticsEtagKey } from '@/lib/etagCache';
import type {
  AnalyticsQuery,
  AnalyticsResponse,
  AuthResponse,
  BudgetDTO,
  BudgetStatus,
  CreateDeviceRequest,
  CreateDeviceResponse,
  DeviceAlertDTO,
  DeviceHealthResponse,
  DeviceRecord,
  ModelPrice,
  NotificationActionResponse,
  NotificationChannelDTO,
  ProfileCardQuery,
  ProfilePageSettings,
  PublicConfigResponse,
  ReportScheduleDTO,
  RotateDeviceTokenResponse,
  SyncFXResponse,
  SyncPricingResponse,
  TriggerUpdateResponse,
  UpdateDeviceRequest,
  UpdatePriceRequest,
  UpdateProfileRequest,
  UpdatesResponse,
  UpsertBudgetRequest,
  UpsertDeviceAlertRequest,
  UpsertNotificationChannelRequest,
  UpsertReportScheduleRequest,
  UserProfileResponse,
} from '@/types/api';

const TOKEN_KEY = 'tokenpulse_auth_token';

export class ApiError extends Error {
  status: number;
  constructor(status: number, message: string) {
    super(message);
    this.status = status;
  }
}

/**
 * localStorage wrapper that never throws (storage disabled, quota exceeded,
 * sandboxed iframes, Safari private mode, ...). Reads fall back to null and
 * writes/removals become no-ops.
 */
export const safeStorage = {
  getItem(key: string): string | null {
    try {
      return localStorage.getItem(key);
    } catch {
      return null;
    }
  },
  setItem(key: string, value: string): void {
    try {
      localStorage.setItem(key, value);
    } catch {
      // storage unavailable: keep session in memory only
    }
  },
  removeItem(key: string): void {
    try {
      localStorage.removeItem(key);
    } catch {
      // storage unavailable
    }
  },
};

export function getStoredToken(): string | null {
  return safeStorage.getItem(TOKEN_KEY);
}

type RequestOptions = RequestInit & {
  auth?: boolean;
  timeoutMs?: number;
  allowNotModified?: boolean;
  authToken?: string | null;
};

async function request<T>(
  path: string,
  init: RequestOptions = {},
  readBody?: (response: Response) => Promise<T>
): Promise<T> {
  const {
    auth = true,
    timeoutMs = 20000,
    allowNotModified = false,
    authToken,
    signal: callerSignal,
    ...fetchInit
  } = init;
  const token = auth ? (authToken !== undefined ? authToken : getStoredToken()) : null;
  const headers = new Headers(fetchInit.headers);
  if (!headers.has('Content-Type') && fetchInit.body) {
    headers.set('Content-Type', 'application/json');
  }
  if (token) {
    headers.set('Authorization', `Bearer ${token}`);
  }

  const timeoutCtrl = new AbortController();
  let timedOut = false;
  const timerId = window.setTimeout(() => {
    timedOut = true;
    timeoutCtrl.abort();
  }, timeoutMs);
  const onCallerAbort = () => timeoutCtrl.abort();
  if (callerSignal) {
    if (callerSignal.aborted) {
      timeoutCtrl.abort();
    } else {
      callerSignal.addEventListener('abort', onCallerAbort, { once: true });
    }
  }

  try {
    const res = await fetch(path, { ...fetchInit, headers, signal: timeoutCtrl.signal });
    if (!res.ok && !(allowNotModified && res.status === 304)) {
      let msg = `Request failed (${res.status})`;
      try {
        const data = (await res.json()) as { message?: string; error?: string };
        msg = data.message || data.error || msg;
      } catch {
        // ignore non-json error body
      }
      throw new ApiError(res.status, msg);
    }
    if (readBody) return await readBody(res);
    if (res.status === 204) {
      return undefined as T;
    }
    try {
      return (await res.json()) as T;
    } catch {
      throw new ApiError(res.status, 'Invalid JSON response');
    }
  } catch (err) {
    if (timedOut && !callerSignal?.aborted) {
      throw new ApiError(408, 'Request timed out');
    }
    throw err;
  } finally {
    window.clearTimeout(timerId);
    if (callerSignal) {
      callerSignal.removeEventListener('abort', onCallerAbort);
    }
  }
}

export async function fetchPublicConfig(): Promise<PublicConfigResponse> {
  return request<PublicConfigResponse>('/api/tokenpulse/public-config', {
    auth: false,
    timeoutMs: 5000,
  });
}

export async function syncFXRates(): Promise<SyncFXResponse> {
  return request<SyncFXResponse>('/api/tokenpulse/fx/sync', {
    method: 'POST',
    timeoutMs: 15000,
  });
}

export async function loginWithPassword(
  identity: string,
  password: string
): Promise<AuthResponse> {
  return request<AuthResponse>('/api/collections/users/auth-with-password', {
    method: 'POST',
    auth: false,
    body: JSON.stringify({ identity, password }),
  });
}

export async function refreshAuth(): Promise<AuthResponse> {
  return request<AuthResponse>('/api/collections/users/auth-refresh', {
    method: 'POST',
  });
}

const analyticsEtagCache = new BoundedEtagCache();

export function clearAnalyticsEtagCache(): void {
  analyticsEtagCache.clear();
}

export type AnalyticsFetchResult =
  | { notModified: true }
  | { notModified: false; data: AnalyticsResponse };

export async function fetchAnalyticsConditional(
  query: AnalyticsQuery,
  signal?: AbortSignal,
  options?: { allowNotModified?: boolean }
): Promise<AnalyticsFetchResult> {
  const params = buildAnalyticsParams(query);
  const queryString = params.toString();
  const token = getStoredToken();
  const cacheKey = buildAnalyticsEtagKey(token, queryString);
  const startGeneration = analyticsEtagCache.generation;
  const cachedEtag = options?.allowNotModified ? analyticsEtagCache.get(cacheKey) : undefined;
  const conditional = Boolean(cachedEtag);
  const headers = new Headers();
  if (cachedEtag) {
    headers.set('If-None-Match', cachedEtag);
  }

  return request<AnalyticsFetchResult>(
    `/api/tokenpulse/analytics?${queryString}`,
    {
      cache: 'no-store',
      signal,
      headers,
      allowNotModified: conditional,
      authToken: token,
    },
    async (res) => {
      const canUpdateCache =
        analyticsEtagCache.generation === startGeneration && getStoredToken() === token;
      if (res.status === 304) {
        const refreshedEtag = res.headers.get('ETag');
        if (canUpdateCache && refreshedEtag) {
          analyticsEtagCache.set(cacheKey, refreshedEtag);
        }
        return { notModified: true as const };
      }
      let data: AnalyticsResponse;
      try {
        data = (await res.json()) as AnalyticsResponse;
      } catch {
        throw new ApiError(res.status, 'Invalid JSON response');
      }
      if (canUpdateCache) {
        analyticsEtagCache.set(cacheKey, res.headers.get('ETag'));
      }
      return { notModified: false as const, data };
    }
  );
}

export async function fetchAnalytics(
  query: AnalyticsQuery,
  signal?: AbortSignal
): Promise<AnalyticsResponse> {
  const res = await fetchAnalyticsConditional(query, signal, { allowNotModified: false });
  if (res.notModified) {
    throw new ApiError(304, 'Unexpected 304 Not Modified');
  }
  return res.data;
}

export async function downloadAnalyticsExport(
  query: AnalyticsQuery,
  format: 'csv' | 'json'
): Promise<void> {
  const params = buildAnalyticsParams(query, 'export');
  params.set('format', format);
  const blob = await request<Blob>(
    `/api/tokenpulse/analytics/export?${params.toString()}`,
    { timeoutMs: 60000 },
    (res) => res.blob()
  );
  const url = URL.createObjectURL(blob);
  const a = document.createElement('a');
  const stamp = new Date().toISOString().slice(0, 10);
  a.href = url;
  a.download = `tokenpulse-report-${stamp}.${format}`;
  document.body.appendChild(a);
  a.click();
  a.remove();
  window.setTimeout(() => URL.revokeObjectURL(url), 1000);
}

export async function fetchDevices(signal?: AbortSignal): Promise<DeviceRecord[]> {
  const data = await request<DeviceRecord[] | { devices?: DeviceRecord[]; items?: DeviceRecord[] }>(
    '/api/tokenpulse/devices',
    { cache: 'no-store', signal }
  );
  if (Array.isArray(data)) return data;
  return data.devices ?? data.items ?? [];
}

export async function fetchDeviceHealth(id: string, signal: AbortSignal): Promise<DeviceHealthResponse> {
  return request<DeviceHealthResponse>(`/api/tokenpulse/devices/${encodeURIComponent(id)}/health`, {
    cache: 'no-store',
    signal,
  });
}

export async function createDevice(payload: CreateDeviceRequest): Promise<CreateDeviceResponse> {
  return request<CreateDeviceResponse>('/api/tokenpulse/devices', {
    method: 'POST',
    body: JSON.stringify(payload),
  });
}

export async function updateDevice(id: string, payload: UpdateDeviceRequest): Promise<DeviceRecord> {
  return request<DeviceRecord>(`/api/tokenpulse/devices/${encodeURIComponent(id)}`, {
    method: 'PATCH',
    body: JSON.stringify(payload),
  });
}

export async function deleteDevice(id: string): Promise<void> {
  await request<void>(`/api/tokenpulse/devices/${encodeURIComponent(id)}`, {
    method: 'DELETE',
  });
}

export async function rotateDeviceToken(id: string): Promise<RotateDeviceTokenResponse> {
  return request<RotateDeviceTokenResponse>(
    `/api/tokenpulse/devices/${encodeURIComponent(id)}/rotate-token`,
    { method: 'POST' }
  );
}

export async function fetchProfile(signal?: AbortSignal): Promise<UserProfileResponse> {
  return request<UserProfileResponse>('/api/tokenpulse/me', {
    cache: 'no-store',
    signal,
  });
}

export async function updateProfile(payload: UpdateProfileRequest): Promise<UserProfileResponse> {
  return request<UserProfileResponse>('/api/tokenpulse/me', {
    method: 'PATCH',
    body: JSON.stringify(payload),
  });
}

export function fetchProfileCard(
  { kind, tz, locale, theme, skin, accent, compact, metric, range, show_cost, hide_border, transparent_bg }: ProfileCardQuery,
  signal: AbortSignal
): Promise<Blob> {
  const params = new URLSearchParams({ kind, tz, locale, theme });
  if (skin && skin !== 'default') {
    params.set('skin', skin);
  }
  if (accent && /^[0-9a-fA-F]{6}$/.test(accent)) {
    params.set('accent', accent.toLowerCase());
  }
  if (compact) {
    params.set('compact', '1');
  }
  if (kind === 'badge' && metric && metric !== 'tokens') {
    params.set('metric', metric);
  }
  if ((kind === 'tools' || kind === 'models' || kind === 'overview') && range) {
    params.set('range', range);
  }
  if ((kind === 'stats' || kind === 'overview') && show_cost) {
    params.set('show_cost', '1');
  }
  if (hide_border) {
    params.set('hide_border', '1');
  }
  if (transparent_bg) {
    params.set('bg', 'transparent');
  }
  return request<Blob>(
    `/api/tokenpulse/me/card.svg?${params}`,
    { signal, headers: { Accept: 'image/svg+xml' }, cache: 'no-store', referrerPolicy: 'no-referrer' },
    (response) => response.blob()
  );
}

const profilePagePath = '/api/tokenpulse/me/page';

export function fetchProfilePage(signal: AbortSignal): Promise<ProfilePageSettings> {
  return request<ProfilePageSettings>(profilePagePath, { cache: 'no-store', signal });
}

export function publishProfilePage(settings: ProfilePageSettings): Promise<ProfilePageSettings> {
  return request<ProfilePageSettings>(profilePagePath, {
    method: 'PUT',
    body: JSON.stringify({ ...settings, enabled: true }),
  });
}

export function unpublishProfilePage(): Promise<ProfilePageSettings> {
  return request<ProfilePageSettings>(profilePagePath, { method: 'DELETE' });
}

export async function fetchPricing(): Promise<ModelPrice[]> {
  const data = await request<ModelPrice[] | { prices?: ModelPrice[]; items?: ModelPrice[] }>(
    '/api/tokenpulse/pricing'
  );
  if (Array.isArray(data)) return data;
  return data.prices ?? data.items ?? [];
}

export async function updatePricing(payload: UpdatePriceRequest): Promise<ModelPrice> {
  return request<ModelPrice>('/api/tokenpulse/pricing', {
    method: 'PUT',
    body: JSON.stringify(payload),
  });
}

export async function syncPricing(): Promise<SyncPricingResponse> {
  return request<SyncPricingResponse>('/api/tokenpulse/pricing/sync', {
    method: 'POST',
    timeoutMs: 30000,
  });
}

export async function resetPricing(model: string): Promise<void> {
  const params = new URLSearchParams({ model });
  await request<void>(`/api/tokenpulse/pricing?${params.toString()}`, {
    method: 'DELETE',
  });
}

export async function fetchUpdates(signal?: AbortSignal): Promise<UpdatesResponse> {
  return request<UpdatesResponse>('/api/tokenpulse/updates', { signal });
}

export async function checkUpdates(): Promise<UpdatesResponse> {
  return request<UpdatesResponse>('/api/tokenpulse/updates/check', {
    method: 'POST',
  });
}

export async function triggerHubUpdate(targetVersion?: string): Promise<TriggerUpdateResponse> {
  return request<TriggerUpdateResponse>('/api/tokenpulse/updates/hub', {
    method: 'POST',
    body: JSON.stringify(targetVersion ? { target_version: targetVersion } : {}),
  });
}

export async function triggerDeviceUpdate(
  deviceId: string,
  targetVersion?: string
): Promise<TriggerUpdateResponse> {
  return request<TriggerUpdateResponse>(
    `/api/tokenpulse/devices/${encodeURIComponent(deviceId)}/update`,
    {
      method: 'POST',
      body: JSON.stringify(targetVersion ? { target_version: targetVersion } : {}),
    }
  );
}

export async function triggerAllAgentsUpdate(
  targetVersion?: string
): Promise<TriggerUpdateResponse> {
  return request<TriggerUpdateResponse>('/api/tokenpulse/updates/agents', {
    method: 'POST',
    body: JSON.stringify(targetVersion ? { target_version: targetVersion } : {}),
  });
}

// --- Notifications, Budgets & Scheduled Reports ---

export async function fetchNotificationChannels(
  signal?: AbortSignal
): Promise<NotificationChannelDTO[]> {
  return request<NotificationChannelDTO[]>('/api/tokenpulse/notify/channels', {
    cache: 'no-store',
    signal,
  });
}

export async function createNotificationChannel(
  payload: UpsertNotificationChannelRequest
): Promise<NotificationChannelDTO> {
  return request<NotificationChannelDTO>('/api/tokenpulse/notify/channels', {
    method: 'POST',
    body: JSON.stringify(payload),
  });
}

export async function updateNotificationChannel(
  id: string,
  payload: UpsertNotificationChannelRequest
): Promise<NotificationChannelDTO> {
  return request<NotificationChannelDTO>(
    `/api/tokenpulse/notify/channels/${encodeURIComponent(id)}`,
    {
      method: 'PATCH',
      body: JSON.stringify(payload),
    }
  );
}

export async function deleteNotificationChannel(id: string): Promise<void> {
  await request<void>(`/api/tokenpulse/notify/channels/${encodeURIComponent(id)}`, {
    method: 'DELETE',
  });
}

export async function testNotificationChannel(
  id: string
): Promise<NotificationActionResponse> {
  return request<NotificationActionResponse>(
    `/api/tokenpulse/notify/channels/${encodeURIComponent(id)}/test`,
    { method: 'POST' }
  );
}

export async function fetchBudgets(signal?: AbortSignal): Promise<BudgetDTO[]> {
  return request<BudgetDTO[]>('/api/tokenpulse/notify/budgets', {
    cache: 'no-store',
    signal,
  });
}

export async function createBudget(payload: UpsertBudgetRequest): Promise<BudgetDTO> {
  return request<BudgetDTO>('/api/tokenpulse/notify/budgets', {
    method: 'POST',
    body: JSON.stringify(payload),
  });
}

export async function updateBudget(
  id: string,
  payload: UpsertBudgetRequest
): Promise<BudgetDTO> {
  return request<BudgetDTO>(`/api/tokenpulse/notify/budgets/${encodeURIComponent(id)}`, {
    method: 'PATCH',
    body: JSON.stringify(payload),
  });
}

export async function deleteBudget(id: string): Promise<void> {
  await request<void>(`/api/tokenpulse/notify/budgets/${encodeURIComponent(id)}`, {
    method: 'DELETE',
  });
}

export async function fetchBudgetStatus(signal?: AbortSignal): Promise<BudgetStatus[]> {
  return request<BudgetStatus[]>('/api/tokenpulse/notify/budgets/status', {
    cache: 'no-store',
    signal,
  });
}

export async function fetchReportSchedules(
  signal?: AbortSignal
): Promise<ReportScheduleDTO[]> {
  return request<ReportScheduleDTO[]>('/api/tokenpulse/notify/reports', {
    cache: 'no-store',
    signal,
  });
}

export async function createReportSchedule(
  payload: UpsertReportScheduleRequest
): Promise<ReportScheduleDTO> {
  return request<ReportScheduleDTO>('/api/tokenpulse/notify/reports', {
    method: 'POST',
    body: JSON.stringify(payload),
  });
}

export async function updateReportSchedule(
  id: string,
  payload: UpsertReportScheduleRequest
): Promise<ReportScheduleDTO> {
  return request<ReportScheduleDTO>(
    `/api/tokenpulse/notify/reports/${encodeURIComponent(id)}`,
    {
      method: 'PATCH',
      body: JSON.stringify(payload),
    }
  );
}

export async function deleteReportSchedule(id: string): Promise<void> {
  await request<void>(`/api/tokenpulse/notify/reports/${encodeURIComponent(id)}`, {
    method: 'DELETE',
  });
}

export async function sendReportScheduleNow(
  id: string
): Promise<NotificationActionResponse> {
  return request<NotificationActionResponse>(
    `/api/tokenpulse/notify/reports/${encodeURIComponent(id)}/send`,
    { method: 'POST' }
  );
}

export async function fetchDeviceAlerts(signal?: AbortSignal): Promise<DeviceAlertDTO[]> {
  return request<DeviceAlertDTO[]>('/api/tokenpulse/notify/device-alerts', {
    cache: 'no-store',
    signal,
  });
}

export async function createDeviceAlert(
  payload: UpsertDeviceAlertRequest
): Promise<DeviceAlertDTO> {
  return request<DeviceAlertDTO>('/api/tokenpulse/notify/device-alerts', {
    method: 'POST',
    body: JSON.stringify(payload),
  });
}

export async function updateDeviceAlert(
  id: string,
  payload: UpsertDeviceAlertRequest
): Promise<DeviceAlertDTO> {
  return request<DeviceAlertDTO>(
    `/api/tokenpulse/notify/device-alerts/${encodeURIComponent(id)}`,
    {
      method: 'PATCH',
      body: JSON.stringify(payload),
    }
  );
}

export async function deleteDeviceAlert(id: string): Promise<void> {
  await request<void>(`/api/tokenpulse/notify/device-alerts/${encodeURIComponent(id)}`, {
    method: 'DELETE',
  });
}
