import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const cookieStore = vi.hoisted(() => ({ get: vi.fn(), set: vi.fn() }));

vi.mock('next/headers', () => ({
  cookies: async () => cookieStore,
  headers: async () => new Headers(),
}));

const token = Buffer.from('0123456789abcdef0123456789abcdef').toString('base64url');
const origin = 'https://app.example.com';

describe('account session routes with the Go API adapter', () => {
  const fetchMock = vi.fn<typeof fetch>();

  beforeEach(() => {
    vi.resetModules();
    fetchMock.mockReset();
    vi.stubGlobal('fetch', fetchMock);
    cookieStore.get.mockReset().mockReturnValue({ value: token });
    cookieStore.set.mockReset();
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

  function request(path: string, method: string, body?: unknown, requestOrigin = origin) {
    const result = new Request(`${origin}${path}`, {
      method,
      ...(body === undefined ? {} : { body: JSON.stringify(body) }),
    });
    // The Request constructor drops these browser-owned headers.
    result.headers.set('origin', requestOrigin);
    result.headers.set('sec-fetch-site', requestOrigin === origin ? 'same-origin' : 'cross-site');
    result.headers.set('user-agent', 'Mozilla/5.0 Chrome/142.0');
    return result;
  }

  function upstreamCall() {
    const [url, init] = fetchMock.mock.calls[0];
    return { url: String(url), init, headers: new Headers(init?.headers) };
  }

  it('lists sessions with the cookie credential and never returns it', async () => {
    fetchMock.mockResolvedValueOnce(Response.json({ code: 0, message: 'success', data: [] }));
    const { GET } = await import('@/app/api/auth/sessions/route');

    const response = await GET(request('/api/auth/sessions', 'GET'));

    expect(response.status).toBe(200);
    expect(response.headers.get('cache-control')).toBe('private, no-store');
    expect(await response.text()).not.toContain(token);
    const { url, headers } = upstreamCall();
    expect(url).toBe('https://api.example.com/v1/auth/sessions');
    expect(headers.get('authorization')).toBe(`Bearer ${token}`);
    expect(headers.get('user-agent')).toBeNull();
  });

  it('ends one session through a fixed path and rejects a malformed id locally', async () => {
    fetchMock.mockResolvedValueOnce(new Response(null, { status: 204 }));
    const { DELETE } = await import('@/app/api/auth/sessions/[sessionId]/route');
    const context = (sessionId: string) => ({ params: Promise.resolve({ sessionId }) });

    const response = await DELETE(request('/api/auth/sessions/abc', 'DELETE'), context('abc'));
    expect(response.status).toBe(204);
    expect(upstreamCall().url).toBe('https://api.example.com/v1/auth/sessions/abc');

    const malformed = await DELETE(
      request('/api/auth/sessions/x', 'DELETE'),
      context('../../users/account')
    );
    expect(malformed.status).toBe(404);
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it('keeps the cookie when a confirmation is refused', async () => {
    fetchMock.mockResolvedValueOnce(
      Response.json(
        { code: 403, error_code: 'AUTH.INVALID_CREDENTIALS', message: 'raw detail' },
        { status: 403 }
      )
    );
    const { POST } = await import('@/app/api/auth/reauthentication/route');

    const response = await POST(
      request('/api/auth/reauthentication', 'POST', { password: 'wrong' })
    );

    expect(response.status).toBe(403);
    await expect(response.json()).resolves.toMatchObject({
      error_code: 'AUTH.INVALID_CREDENTIALS',
      message: 'Operation forbidden',
    });
    expect(cookieStore.set).not.toHaveBeenCalled();
    expect(upstreamCall().init?.body).toBe(JSON.stringify({ password: 'wrong' }));
  });

  it('rejects cross-origin mutations before calling the API', async () => {
    const others = await import('@/app/api/auth/sessions/others/route');
    const reauthentication = await import('@/app/api/auth/reauthentication/route');
    const evil = 'https://evil.example';

    for (const response of [
      await others.DELETE(request('/api/auth/sessions/others', 'DELETE', undefined, evil)),
      await reauthentication.POST(
        request('/api/auth/reauthentication', 'POST', { password: 'x' }, evil)
      ),
    ]) {
      expect(response.status).toBe(403);
    }
    expect(fetchMock).not.toHaveBeenCalled();
  });
});
