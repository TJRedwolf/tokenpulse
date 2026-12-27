import { handleAnalyticsRequest } from './mockAnalytics';
import { handleManageRequest } from './mockManage';
import { createDemoState, jsonResp, type DemoState } from './mockSeed';

let installed = false;

function handleApi(
  state: DemoState,
  method: string,
  pathname: string,
  params: URLSearchParams,
  isAuthed: boolean,
  body: Record<string, unknown>
): Response {
  if (pathname === '/api/tokenpulse/public-config') {
    return jsonResp({
      public_readonly: true,
      hub_version: 'v0.5.2',
      versioned_downloads: true,
      fx_rates: { CNY: 7.22, EUR: 0.92, JPY: 153.4, GBP: 0.79, HKD: 7.78, TWD: 32.4 },
      fx_sources: { CNY: 'live', EUR: 'live', JPY: 'live', GBP: 'live', HKD: 'live', TWD: 'live' },
      fx_updated_at: new Date().toISOString(),
      fx_sync_enabled: true,
    });
  }

  return (
    handleAnalyticsRequest(state, pathname, params, isAuthed) ??
    handleManageRequest(state, method, pathname, params, isAuthed, body) ??
    jsonResp({ ok: true })
  );
}

export function installDemoMock(): void {
  if (installed) return;
  installed = true;

  const state = createDemoState();

  // Default admin auto-login (sign out anytime in the sidebar to preview guest read-only mode)
  try {
    if (!localStorage.getItem('tokenpulse_auth_token')) {
      localStorage.setItem('tokenpulse_auth_token', 'demo-token');
      localStorage.setItem('tokenpulse_auth_user', JSON.stringify(state.demoUser));
    }
  } catch {
    // ignore storage errors in restricted contexts
  }

  const origFetch = window.fetch.bind(window);
  window.fetch = async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const rawUrl = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url;
    let parsed: URL;
    try {
      parsed = new URL(rawUrl, window.location.href);
    } catch {
      return origFetch(input, init);
    }
    if (!parsed.pathname.startsWith('/api/')) {
      return origFetch(input, init);
    }
    if (init?.signal?.aborted) {
      throw new DOMException('Aborted', 'AbortError');
    }
    const method = (init?.method ?? (input instanceof Request ? input.method : 'GET')).toUpperCase();
    const headers = new Headers(init?.headers ?? (input instanceof Request ? input.headers : undefined));
    const isAuthed = headers.get('Authorization') === 'Bearer demo-token';
    let body: Record<string, unknown> = {};
    if (typeof init?.body === 'string') {
      try {
        body = JSON.parse(init.body) as Record<string, unknown>;
      } catch {
        // ignore non-json payload
      }
    }
    await new Promise((r) => setTimeout(r, 30));
    if (init?.signal?.aborted) {
      throw new DOMException('Aborted', 'AbortError');
    }
    return handleApi(state, method, parsed.pathname, parsed.searchParams, isAuthed, body);
  };
}
