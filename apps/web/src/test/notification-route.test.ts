import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const cookieStore = vi.hoisted(() => ({ get: vi.fn(), set: vi.fn() }));
const getSessionUser = vi.hoisted(() => vi.fn());

vi.mock('next/headers', () => ({
  cookies: async () => cookieStore,
  headers: async () => new Headers(),
}));
vi.mock('@/features/auth/server/session', async importOriginal => {
  const original = await importOriginal<typeof import('@/features/auth/server/session')>();
  return { ...original, getSessionUser };
});

const originalEnv = { ...process.env };
const managedKeys = [
  'API_ADAPTER_ENABLED',
  'API_UPSTREAM_MAX_RESPONSE_BYTES',
  'API_UPSTREAM_TIMEOUT_MS',
  'API_UPSTREAM_URL',
  'MOCK_BFF_ENABLED',
  'NEXT_PUBLIC_API_URL',
  'NEXT_PUBLIC_APP_URL',
  'NEXT_PUBLIC_OPTIONAL_FEATURES',
] as const;

describe('notification browser route boundary', () => {
  let fetchMock: ReturnType<typeof vi.fn<typeof fetch>>;

  beforeEach(() => {
    vi.resetModules();
    fetchMock = vi.fn<typeof fetch>();
    vi.stubGlobal('fetch', fetchMock);
    cookieStore.get.mockReset();
    cookieStore.set.mockReset();
    getSessionUser.mockReset();
    process.env.NEXT_PUBLIC_API_URL = '/api';
    process.env.NEXT_PUBLIC_APP_URL = 'https://app.example.com';
    process.env.NEXT_PUBLIC_OPTIONAL_FEATURES = 'notification';
    process.env.API_UPSTREAM_TIMEOUT_MS = '5000';
    process.env.API_UPSTREAM_MAX_RESPONSE_BYTES = '1048576';
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    vi.resetModules();
    for (const key of managedKeys) {
      delete process.env[key];
      if (originalEnv[key] !== undefined) process.env[key] = originalEnv[key];
    }
  });

  it('lists, reads, marks through, and replaces preferences in mock mode', async () => {
    process.env.MOCK_BFF_ENABLED = 'true';
    getSessionUser.mockResolvedValue(mockUser('demo-admin'));
    const route = await import('@/features/notification/server/notification-route');

    const listedResponse = await route.listNotificationsRoute(request('/api/notifications'));
    const listed = await listedResponse.json();
    const newestId = listed.data[0].id as number;
    expect(listedResponse.status).toBe(200);
    expect(listed.data).toHaveLength(2);
    expect(listed.data[0].is_read).toBe(false);

    const updatedResponse = await route.replaceNotificationReadStateRoute(
      request(`/api/notifications/${newestId}`, {
        method: 'PATCH',
        body: JSON.stringify({ is_read: true }),
      }),
      String(newestId)
    );
    await expect(updatedResponse.json()).resolves.toMatchObject({
      data: { id: newestId, is_read: true },
    });

    const markedResponse = await route.markNotificationsReadRoute(
      request('/api/notification-read-state', {
        method: 'PUT',
        body: JSON.stringify({ through_id: newestId }),
      })
    );
    await expect(markedResponse.json()).resolves.toMatchObject({
      data: { unread_count: 0 },
    });

    const preferenceResponse = await route.replaceNotificationPreferenceRoute(
      request('/api/notification-preferences', {
        method: 'PUT',
        body: JSON.stringify({ in_app_enabled: true, email_enabled: false }),
      })
    );
    await expect(preferenceResponse.json()).resolves.toMatchObject({
      data: { in_app_enabled: true, email_enabled: false },
    });
  });

  it('does not reveal another mock user notification', async () => {
    process.env.MOCK_BFF_ENABLED = 'true';
    getSessionUser.mockResolvedValue(mockUser('alice'));
    const route = await import('@/features/notification/server/notification-route');
    const listed = await (await route.listNotificationsRoute(request('/api/notifications'))).json();
    const notificationId = listed.data[0].id as number;

    getSessionUser.mockResolvedValue(mockUser('bob'));
    const response = await route.replaceNotificationReadStateRoute(
      request(`/api/notifications/${notificationId}`, {
        method: 'PATCH',
        body: JSON.stringify({ is_read: true }),
      }),
      String(notificationId)
    );

    expect(response.status).toBe(404);
    await expect(response.json()).resolves.toMatchObject({
      error_code: 'NOTIFICATION.NOT_FOUND',
    });
  });

  it('rejects cross-origin writes before authentication or body parsing', async () => {
    process.env.MOCK_BFF_ENABLED = 'true';
    const route = await import('@/features/notification/server/notification-route');
    const response = await route.replaceNotificationPreferenceRoute(
      request('/api/notification-preferences', {
        method: 'PUT',
        origin: 'https://evil.example',
        body: '{',
      })
    );

    expect(response.status).toBe(403);
    expect(getSessionUser).not.toHaveBeenCalled();
  });

  it('rejects an invalid list filter instead of silently widening it', async () => {
    process.env.MOCK_BFF_ENABLED = 'true';
    getSessionUser.mockResolvedValue(mockUser('demo-admin'));
    const { listNotificationsRoute } = await import(
      '@/features/notification/server/notification-route'
    );
    const response = await listNotificationsRoute(
      request('/api/notifications?status=everything')
    );

    expect(response.status).toBe(400);
    await expect(response.json()).resolves.toMatchObject({
      error_code: 'COMMON.INVALID_INPUT',
    });
  });

  it('checks feature availability before authentication', async () => {
    process.env.NEXT_PUBLIC_OPTIONAL_FEATURES = '';
    process.env.MOCK_BFF_ENABLED = 'true';
    const { listNotificationsRoute } = await import(
      '@/features/notification/server/notification-route'
    );
    const response = await listNotificationsRoute(request('/api/notifications'));

    expect(response.status).toBe(503);
    expect(getSessionUser).not.toHaveBeenCalled();
  });

  it('forwards only fixed production notification paths and canonical query values', async () => {
    process.env.API_ADAPTER_ENABLED = 'true';
    process.env.API_UPSTREAM_URL = 'https://api.example.com/v1';
    cookieStore.get.mockReturnValue({ value: opaqueCredential() });
    fetchMock
      .mockResolvedValueOnce(Response.json(pageEnvelope([])))
      .mockResolvedValueOnce(Response.json({
        code: 0,
        message: 'success',
        data: { in_app_enabled: true, email_enabled: true },
      }));
    const route = await import('@/features/notification/server/notification-route');

    await route.listNotificationsRoute(
      request('/api/notifications?page=2&per_page=25&status=unread&ignored=value')
    );
    await route.getNotificationPreferenceRoute(request('/api/notification-preferences'));

    expect(String(fetchMock.mock.calls[0][0])).toBe(
      'https://api.example.com/v1/notifications?page=2&per_page=25&status=unread'
    );
    expect(String(fetchMock.mock.calls[1][0])).toBe(
      'https://api.example.com/v1/notification-preferences'
    );
    expect(new Headers(fetchMock.mock.calls[0][1]?.headers).get('authorization')).toBe(
      `Bearer ${opaqueCredential()}`
    );
  });

  it('relays the production event stream without exposing the API session', async () => {
    configureGoApi();
    const { stream, cancelled } = upstreamEvents('event: snapshot\ndata: {"unread_count":1}\n\n');
    fetchMock.mockResolvedValueOnce(
      new Response(stream, {
        headers: {
          'content-type': 'text/event-stream',
          'cache-control': 'no-cache',
          'set-cookie': 'upstream=secret',
          'x-request-id': 'req-stream-1',
        },
      })
    );
    const { GET } = await import('@/app/api/notification-events/route');

    const response = await GET(request('/api/notification-events?topic=other'));

    expect(response.status).toBe(200);
    expect(response.headers.get('content-type')).toBe('text/event-stream');
    // `no-transform` stops Next.js from compressing, and so buffering, the stream.
    expect(response.headers.get('cache-control')).toBe('private, no-store, no-transform');
    expect(response.headers.get('x-accel-buffering')).toBe('no');
    expect(response.headers.get('vary')).toBe('Cookie');
    expect(response.headers.get('x-request-id')).toBe('req-stream-1');
    expect(response.headers.get('set-cookie')).toBeNull();
    const [url, init] = fetchMock.mock.calls[0];
    expect(String(url)).toBe('https://api.example.com/v1/notification-events');
    const headers = new Headers(init?.headers);
    expect(headers.get('authorization')).toBe(`Bearer ${opaqueCredential()}`);
    expect(headers.get('accept')).toBe('text/event-stream');

    const reader = response.body!.getReader();
    expect(await readText(reader)).toBe('event: snapshot\ndata: {"unread_count":1}\n\n');
    await reader.cancel();
    expect(cancelled).toHaveBeenCalled();
  });

  it('closes the upstream stream when the browser goes away', async () => {
    configureGoApi();
    fetchMock.mockResolvedValueOnce(
      new Response(upstreamEvents('').stream, { headers: { 'content-type': 'text/event-stream' } })
    );
    const { getNotificationEventsRoute } =
      await import('@/features/notification/server/notification-route');
    const browser = new AbortController();

    await getNotificationEventsRoute(
      new Request('https://app.example.com/api/notification-events', { signal: browser.signal })
    );
    const upstreamSignal = fetchMock.mock.calls[0][1]?.signal;
    expect(upstreamSignal?.aborted).toBe(false);
    browser.abort();
    expect(upstreamSignal?.aborted).toBe(true);
  });

  it('does not limit an open stream to the upstream response timeout', async () => {
    process.env.API_UPSTREAM_TIMEOUT_MS = '100';
    configureGoApi();
    fetchMock.mockResolvedValueOnce(
      new Response(upstreamEvents('').stream, { headers: { 'content-type': 'text/event-stream' } })
    );
    const { getNotificationEventsRoute } =
      await import('@/features/notification/server/notification-route');

    await getNotificationEventsRoute(request('/api/notification-events'));
    await new Promise(resolve => setTimeout(resolve, 200));
    expect(fetchMock.mock.calls[0][1]?.signal?.aborted).toBe(false);
  });

  it('keeps stream refusals as stable errors and drops a rejected session', async () => {
    configureGoApi();
    const { getNotificationEventsRoute } =
      await import('@/features/notification/server/notification-route');

    fetchMock.mockResolvedValueOnce(
      Response.json(
        { code: 429, error_code: 'NOTIFICATION.STREAM_LIMIT_REACHED', message: 'internal' },
        { status: 429, headers: { 'retry-after': '30' } }
      )
    );
    const limited = await getNotificationEventsRoute(request('/api/notification-events'));
    expect(limited.status).toBe(429);
    expect(limited.headers.get('retry-after')).toBe('30');
    await expect(limited.json()).resolves.toMatchObject({
      error_code: 'NOTIFICATION.STREAM_LIMIT_REACHED',
      message: 'Too many requests',
    });

    fetchMock.mockResolvedValueOnce(Response.json({ code: 0, message: 'success', data: {} }));
    const notAStream = await getNotificationEventsRoute(request('/api/notification-events'));
    expect(notAStream.status).toBe(503);
    expect(cookieStore.set).not.toHaveBeenCalled();

    fetchMock.mockResolvedValueOnce(
      Response.json({ code: 401, error_code: 'AUTH.UNAUTHORIZED', message: '' }, { status: 401 })
    );
    const rejected = await getNotificationEventsRoute(request('/api/notification-events'));
    expect(rejected.status).toBe(401);
    expect(cookieStore.set).toHaveBeenCalled();
  });

  it('streams only the mock user own changes and stops with the request', async () => {
    process.env.MOCK_BFF_ENABLED = 'true';
    getSessionUser.mockResolvedValue(mockUser('alice'));
    const route = await import('@/features/notification/server/notification-route');
    const { mockNotificationStore } =
      await import('@/features/notification/server/mock-notification-store');
    const alice = mockUser('alice');
    const bob = mockUser('bob');
    const browser = new AbortController();

    const response = await route.getNotificationEventsRoute(
      new Request('https://app.example.com/api/notification-events', { signal: browser.signal })
    );
    const reader = response.body!.getReader();
    expect(await readText(reader)).toBe('event: snapshot\ndata: {"unread_count":1}\n\n');

    const bobId = mockNotificationStore.list(bob, 1, 10, 'all').items[0].id;
    const aliceId = mockNotificationStore.list(alice, 1, 10, 'all').items[0].id;
    mockNotificationStore.replaceReadState(bob, bobId, true);
    mockNotificationStore.replaceReadState(alice, aliceId, true);
    expect(await readText(reader)).toBe(
      `event: changed\ndata: {"type":"updated","notification_id":${aliceId}}\n\n`
    );

    browser.abort();
    await expect(reader.read()).resolves.toMatchObject({ done: true });
    mockNotificationStore.replaceReadState(alice, aliceId, false);
  });

  it('requires a session before opening a stream', async () => {
    process.env.MOCK_BFF_ENABLED = 'true';
    getSessionUser.mockResolvedValue(null);
    const { getNotificationEventsRoute } =
      await import('@/features/notification/server/notification-route');
    const response = await getNotificationEventsRoute(request('/api/notification-events'));
    expect(response.status).toBe(401);
  });
});

function configureGoApi(): void {
  process.env.API_ADAPTER_ENABLED = 'true';
  process.env.API_UPSTREAM_URL = 'https://api.example.com/v1';
  cookieStore.get.mockReturnValue({ value: opaqueCredential() });
}

/** An event stream that stays open after its first bytes, as the API's does. */
function upstreamEvents(text: string) {
  const cancelled = vi.fn();
  const stream = new ReadableStream<Uint8Array>({
    start: controller => controller.enqueue(new TextEncoder().encode(text)),
    cancel: cancelled,
  });
  return { stream, cancelled };
}

async function readText(reader: ReadableStreamDefaultReader<Uint8Array>): Promise<string> {
  const { value } = await reader.read();
  return new TextDecoder().decode(value);
}

function request(
  path: string,
  options: { method?: string; body?: string; origin?: string } = {}
): Request {
  const result = new Request(`https://app.example.com${path}`, {
    method: options.method ?? 'GET',
    body: options.body,
  });
  if (options.body) result.headers.set('content-type', 'application/json');
  if (options.origin) {
    result.headers.set('origin', options.origin);
    result.headers.set('sec-fetch-site', 'cross-site');
  }
  return result;
}

function mockUser(id: string) {
  return { id, email: `${id}@example.com`, name: id };
}

function opaqueCredential(): string {
  return 'A'.repeat(43);
}

function pageEnvelope(data: unknown[]) {
  return {
    code: 0,
    message: 'success',
    data,
    meta: {
      current_page: 1,
      per_page: 10,
      total: data.length,
      last_page: 1,
      from: data.length ? 1 : 0,
      to: data.length,
    },
    links: { first: '', last: '', prev: null, next: null },
  };
}
