import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const jar = vi.hoisted(() => new Map<string, string>());
const setCookie = vi.hoisted(() => vi.fn());

vi.mock('next/headers', () => ({
  cookies: async () => ({
    get: (name: string) => (jar.has(name) ? { name, value: jar.get(name) } : undefined),
    set: (cookie: { name: string; value: string; maxAge?: number }) => {
      setCookie(cookie);
      if (cookie.maxAge === 0) jar.delete(cookie.name);
      else jar.set(cookie.name, cookie.value);
    },
  }),
  headers: async () => new Headers(),
}));

const token = Buffer.from('0123456789abcdef0123456789abcdef').toString('base64url');
const origin = 'https://app.example.com';
const upstreamStart = {
  authorize_url: 'https://github.com/login/oauth/authorize?state=the-state',
  state: 'the-state',
  browser_token: 'browser-secret',
  expires_in: 600,
};
const envelope = (data: unknown, status = 200) =>
  Response.json({ code: 0, message: 'success', data }, { status });

describe('provider sign-in and connection routes', () => {
  const fetchMock = vi.fn<typeof fetch>();

  beforeEach(() => {
    vi.resetModules();
    jar.clear();
    setCookie.mockReset();
    fetchMock.mockReset();
    vi.stubGlobal('fetch', fetchMock);
    vi.stubEnv('API_ADAPTER_ENABLED', 'true');
    vi.stubEnv('API_UPSTREAM_URL', 'https://api.example.com/v1');
    vi.stubEnv('NEXT_PUBLIC_API_URL', '/api');
    vi.stubEnv('NEXT_PUBLIC_APP_URL', origin);
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    vi.unstubAllEnvs();
    vi.resetModules();
  });

  function post(body: unknown, requestOrigin = origin) {
    const request = new Request(`${origin}/x`, { method: 'POST', body: JSON.stringify(body) });
    request.headers.set('origin', requestOrigin);
    request.headers.set('sec-fetch-site', requestOrigin === origin ? 'same-origin' : 'cross-site');
    return request;
  }

  const routes = async () => ({
    start: (await import('@/app/api/auth/sso/oidc/start/route')).POST,
    callback: (await import('@/app/api/auth/sso/oidc/callback/route')).POST,
    startConnection: (await import('@/app/api/auth/identities/authorizations/route')).POST,
    connect: (await import('@/app/api/auth/identities/route')).POST,
  });

  it('keeps the browser token in an HttpOnly cookie and out of the response', async () => {
    fetchMock.mockResolvedValueOnce(envelope(upstreamStart));
    const { start } = await routes();

    const response = await start(post({ provider: 'github', return_url: '/console/reports' }));

    expect(response.status).toBe(200);
    expect(response.headers.get('cache-control')).toBe('private, no-store');
    const body = await response.json();
    expect(body.data).toEqual({ authorize_url: upstreamStart.authorize_url });
    expect(setCookie).toHaveBeenCalledWith(
      expect.objectContaining({ httpOnly: true, sameSite: 'lax', path: '/', maxAge: 600 })
    );
    expect(JSON.parse(String(fetchMock.mock.calls[0][1]?.body))).toEqual({ provider: 'github' });
  });

  it('completes a sign-in only in the browser that started it, and only once', async () => {
    const { start, callback } = await routes();
    const answer = { code: 'the-code', state: 'the-state' };

    // Login CSRF: a victim opens the attacker's callback link without having started anything.
    expect((await callback(post(answer))).status).toBe(400);
    expect(fetchMock).not.toHaveBeenCalled();

    fetchMock.mockResolvedValueOnce(envelope(upstreamStart));
    await start(post({ provider: 'github' }));
    // A planted link does not end the flow that is open.
    const planted = await callback(post({ ...answer, state: 'attacker-state' }));
    expect((await planted.json()).error_code).toBe('AUTH.SSO_STATE_INVALID');

    fetchMock.mockResolvedValueOnce(
      envelope({
        access_token: token,
        token_type: 'Bearer',
        expires_in: 3600,
        user: { id: 7, username: 'ada', email: 'ada@example.com', nickname: 'Ada', status: 1 },
      })
    );
    const response = await callback(post(answer));
    expect(response.status).toBe(200);
    expect(await response.text()).not.toContain(token);
    const [url, init] = fetchMock.mock.calls[1];
    expect(String(url)).toBe('https://api.example.com/v1/auth/sso/oidc/callback');
    expect(JSON.parse(String(init?.body))).toEqual({
      ...answer,
      provider: 'github',
      browser_token: 'browser-secret',
    });

    expect((await callback(post(answer))).status).toBe(400);
    expect(fetchMock).toHaveBeenCalledTimes(2);
  });

  it('does not let a sign-in and a connection finish each other', async () => {
    jar.set('fastbuild_auth', token);
    const { start, callback, startConnection, connect } = await routes();
    const answer = { code: 'the-code', state: 'the-state' };

    fetchMock.mockResolvedValueOnce(envelope(upstreamStart));
    await start(post({ provider: 'github' }));
    expect((await connect(post(answer))).status).toBe(400);

    fetchMock.mockResolvedValueOnce(envelope(upstreamStart));
    const started = await startConnection(post({ provider: 'github' }));
    expect(await started.text()).not.toContain('browser-secret');
    expect((await callback(post(answer))).status).toBe(400);
    expect(fetchMock).toHaveBeenCalledTimes(2);

    fetchMock.mockResolvedValueOnce(envelope({ id: 1 }, 201));
    expect((await connect(post(answer))).status).toBe(201);
    const [url, init] = fetchMock.mock.calls[2];
    expect(String(url)).toBe('https://api.example.com/v1/auth/identities');
    expect(new Headers(init?.headers).get('authorization')).toBe(`Bearer ${token}`);
    expect(JSON.parse(String(init?.body)).browser_token).toBe('browser-secret');
  });

  it('refuses foreign origins, malformed ids, and an incomplete upstream answer', async () => {
    jar.set('fastbuild_auth', token);
    const all = await routes();
    for (const route of Object.values(all)) {
      expect((await route(post({}, 'https://evil.example'))).status).toBe(403);
    }
    const { DELETE } = await import('@/app/api/auth/identities/[identityId]/route');
    const params = Promise.resolve({ identityId: '1/../2' });
    expect((await DELETE(post({}), { params })).status).toBe(404);
    expect(fetchMock).not.toHaveBeenCalled();

    fetchMock.mockResolvedValueOnce(envelope({ ...upstreamStart, browser_token: '' }));
    expect((await all.startConnection(post({ provider: 'github' }))).status).toBe(503);
    expect(setCookie).not.toHaveBeenCalled();
  });
});
