import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const cookieStore = vi.hoisted(() => ({ get: vi.fn(), set: vi.fn() }));

vi.mock('next/headers', () => ({
  cookies: async () => cookieStore,
  headers: async () => new Headers(),
}));

const token = Buffer.from('0123456789abcdef0123456789abcdef').toString('base64url');
const origin = 'https://app.example.com';
const answer = {
  challenge_token: 'challenge',
  credential: {
    id: 'credential',
    rawId: 'credential',
    type: 'public-key',
    clientExtensionResults: {},
    response: { clientDataJSON: 'e30' },
  },
};

describe('passkey routes with the Go API adapter', () => {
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
    result.headers.set('origin', requestOrigin);
    result.headers.set('sec-fetch-site', requestOrigin === origin ? 'same-origin' : 'cross-site');
    result.headers.set('user-agent', 'Mozilla/5.0 Chrome/142.0');
    return result;
  }

  it('signs in without ever returning the API token to the browser', async () => {
    fetchMock.mockResolvedValueOnce(
      Response.json({
        code: 0,
        message: 'success',
        data: {
          access_token: token,
          token_type: 'Bearer',
          expires_in: 3600,
          user: { id: 7, username: 'ada', email: 'ada@example.com', nickname: 'Ada', status: 1 },
        },
      })
    );
    const { POST } = await import('@/app/api/auth/passkeys/login/route');

    const response = await POST(request('/api/auth/passkeys/login', 'POST', answer));

    expect(response.status).toBe(200);
    expect(response.headers.get('cache-control')).toBe('private, no-store');
    expect(await response.text()).not.toContain(token);
    expect(cookieStore.set).toHaveBeenCalledWith(
      expect.objectContaining({ value: token, httpOnly: true })
    );
    const [url, init] = fetchMock.mock.calls[0];
    expect(String(url)).toBe('https://api.example.com/v1/auth/passkeys/login');
    expect(JSON.parse(String(init?.body))).toEqual(answer);
    expect(new Headers(init?.headers).get('authorization')).toBeNull();
  });

  it('registers with the session credential and the device user agent', async () => {
    fetchMock.mockResolvedValueOnce(Response.json({ code: 0, message: 'success', data: {} }));
    const { POST } = await import('@/app/api/auth/passkeys/route');

    await POST(request('/api/auth/passkeys', 'POST', answer));

    const headers = new Headers(fetchMock.mock.calls[0][1]?.headers);
    expect(headers.get('authorization')).toBe(`Bearer ${token}`);
    expect(headers.get('user-agent')).toContain('Chrome');
  });

  it('rejects foreign origins, malformed ids, and malformed answers locally', async () => {
    const login = await import('@/app/api/auth/passkeys/login/route');
    const begin = await import('@/app/api/auth/passkeys/login/options/route');
    const item = await import('@/app/api/auth/passkeys/[passkeyId]/route');
    const evil = 'https://evil.example';

    expect((await login.POST(request('/x', 'POST', answer, evil))).status).toBe(403);
    expect((await begin.POST(request('/x', 'POST', undefined, evil))).status).toBe(403);
    expect((await login.POST(request('/x', 'POST', { challenge_token: 'x' }))).status).toBe(422);
    const params = Promise.resolve({ passkeyId: '1/../2' });
    expect((await item.DELETE(request('/x', 'DELETE'), { params })).status).toBe(404);
    expect(fetchMock).not.toHaveBeenCalled();
  });
});
