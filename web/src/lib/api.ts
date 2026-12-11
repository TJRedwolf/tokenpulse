import type {
  AnalyticsQuery,
  AnalyticsResponse,
  AuthResponse,
  CreateDeviceRequest,
  CreateDeviceResponse,
  DeviceRecord,
  ModelPrice,
  PublicConfigResponse,
  TriggerUpdateResponse,
  UpdateDeviceRequest,
  UpdatePriceRequest,
  UpdatesResponse,
} from '@/types/api';

const TOKEN_KEY = 'tokenpulse_auth_token';

export class ApiError extends Error {
  status: number;
  constructor(status: number, message: string) {
    super(message);
    this.status = status;
  }
}

export class RequestTimeoutError extends Error {
  constructor(message = 'Request timed out') {
    super(message);
    this.name = 'RequestTimeoutError';
  }
}

export function getStoredToken(): string | null {
  return localStorage.getItem(TOKEN_KEY);
}

type RequestOptions = RequestInit & {
  auth?: boolean;
  timeoutMs?: number;
};

async function request<T>(path: string, init: RequestOptions = {}): Promise<T> {
  const { auth = true, timeoutMs = 20000, signal: callerSignal, ...fetchInit } = init;
  const token = auth ? getStoredToken() : null;
  const headers = new Headers(fetchInit.headers);
  if (!headers.has('Content-Type') && fetchInit.body) {
    headers.set('Content-Type', 'application/json');
  }
  if (token) {
    headers.set('Authorization', `Bearer ${token}`);
  }

  let timedOut = false;
  const timeoutCtrl = new AbortController();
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
    if (!res.ok) {
      let msg = `Request failed (${res.status})`;
      try {
        const data = (await res.json()) as { message?: string; error?: string };
        msg = data.message || data.error || msg;
      } catch {
        // ignore non-json error body
      }
      throw new ApiError(res.status, msg);
    }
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
      throw new RequestTimeoutError();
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

export async function fetchAnalytics(
  query: AnalyticsQuery,
  signal?: AbortSignal
): Promise<AnalyticsResponse> {
  const params = new URLSearchParams();
  params.set('range', query.range);
  if (query.group) params.set('group', query.group);
  if (query.owner) params.set('owner', query.owner);
  if (query.device) params.set('device', query.device);
  if (query.tool) params.set('tool', query.tool);
  if (query.model) params.set('model', query.model);
  return request<AnalyticsResponse>(`/api/tokenpulse/analytics?${params.toString()}`, {
    signal,
  });
}

export async function fetchDevices(): Promise<DeviceRecord[]> {
  const data = await request<DeviceRecord[] | { devices?: DeviceRecord[]; items?: DeviceRecord[] }>(
    '/api/tokenpulse/devices'
  );
  if (Array.isArray(data)) return data;
  return data.devices ?? data.items ?? [];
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
