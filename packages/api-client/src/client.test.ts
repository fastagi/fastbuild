import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import { ApiError, ERROR_CODES } from '@fastbuild/core';
import { createFastBuildClient, MemoryTokenStore } from './index.ts';

function jsonResponse(body: unknown, status = 200, headers: Record<string, string> = {}): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'content-type': 'application/json', ...headers },
  });
}

describe('@fastbuild/api-client cookie mode', () => {
  it('sends credentials include, unwraps envelopes, and recovers from CSRF rejection', async () => {
    let csrf = 'stale-csrf';
    const seenHeaders: string[] = [];
    let calls = 0;

    const client = createFastBuildClient({
      baseUrl: 'https://api.fastbuild.local',
      authMode: 'cookie',
      getCsrfToken: () => csrf,
      onCsrfRejected: async () => {
        csrf = 'fresh-csrf';
      },
      fetch: async (_input, init) => {
        calls += 1;
        assert.equal(init?.credentials, 'include');
        const headers = new Headers(init?.headers);
        seenHeaders.push(headers.get('x-csrf-token') ?? '');

        if (calls === 1) {
          return jsonResponse(
            { code: 403, error_code: ERROR_CODES.OPERATOR_CSRF_REJECTED, message: 'Invalid CSRF' },
            403,
          );
        }
        return jsonResponse({ code: 0, message: 'success', data: { ok: true } });
      },
    });

    const result = await client.post<{ ok: boolean }>('/v1/operator/action', { a: 1 });
    assert.deepEqual(result, { ok: true });
    assert.deepEqual(seenHeaders, ['stale-csrf', 'fresh-csrf']);
  });

  it('supports raw health endpoints without envelope unwrapping', async () => {
    const client = createFastBuildClient({
      baseUrl: 'https://api.fastbuild.local',
      fetch: async () => jsonResponse({ status: 'ok', version: 'v1' }),
    });

    const health = await client.health.v1();
    assert.deepEqual(health, { status: 'ok', version: 'v1' });
  });
});

describe('@fastbuild/api-client bearer mode', () => {
  it('rotates refresh tokens once across concurrent 401 requests and retries', async () => {
    const store = new MemoryTokenStore();
    store.setTokens({ accessToken: 'expired-access', refreshToken: 'refresh-1' });

    let refreshCalls = 0;
    const client = createFastBuildClient({
      baseUrl: 'https://api.fastbuild.local',
      authMode: 'bearer',
      tokenStore: store,
      fetch: async (input, init) => {
        const url = String(input);
        assert.equal(init?.credentials, 'omit');

        if (url.endsWith('/v1/auth/native/refresh')) {
          refreshCalls += 1;
          const body = JSON.parse(String(init?.body)) as { refresh_token: string };
          assert.equal(body.refresh_token, 'refresh-1');
          return jsonResponse({
            code: 0,
            message: 'success',
            data: {
              access_token: 'fresh-access',
              refresh_token: 'refresh-2',
              token_type: 'Bearer',
              expires_in: 900,
              user: {
                id: 1,
                username: 'alex',
                email: 'alex@example.com',
                status: 1,
                created_at: '2026-01-01T00:00:00Z',
                updated_at: '2026-01-01T00:00:00Z',
              },
            },
          });
        }

        const auth = new Headers(init?.headers).get('authorization');
        if (auth === 'Bearer expired-access') {
          return jsonResponse(
            { code: 401, error_code: ERROR_CODES.AUTH_UNAUTHORIZED, message: 'Expired' },
            401,
          );
        }

        assert.equal(auth, 'Bearer fresh-access');
        return jsonResponse({ code: 0, message: 'success', data: { path: url } });
      },
    });

    const [first, second] = await Promise.all([
      client.get<{ path: string }>('/v1/users/profile'),
      client.get<{ path: string }>('/v1/users/profile'),
    ]);

    assert.equal(refreshCalls, 1);
    assert.ok(first.path.endsWith('/v1/users/profile'));
    assert.ok(second.path.endsWith('/v1/users/profile'));
    assert.equal(store.getTokens()?.accessToken, 'fresh-access');
    assert.equal(store.getTokens()?.refreshToken, 'refresh-2');
  });

  it('clears tokens and notifies onUnauthorized when refresh fails', async () => {
    const store = new MemoryTokenStore();
    store.setTokens({ accessToken: 'expired-access', refreshToken: 'bad-refresh' });
    let unauthorizedCalled = false;

    const client = createFastBuildClient({
      baseUrl: 'https://api.fastbuild.local',
      authMode: 'bearer',
      tokenStore: store,
      onUnauthorized: () => {
        unauthorizedCalled = true;
      },
      fetch: async () =>
        jsonResponse(
          { code: 401, error_code: ERROR_CODES.AUTH_UNAUTHORIZED, message: 'Invalid' },
          401,
        ),
    });

    await assert.rejects(
      () => client.user.profile(),
      (err: unknown) => err instanceof ApiError && err.errorCode === ERROR_CODES.AUTH_UNAUTHORIZED,
    );
    assert.equal(unauthorizedCalled, true);
    assert.equal(store.getTokens(), null);
  });
});

describe('@fastbuild/api-client MFA and SSO methods', () => {
  it('calls MFA status, enroll, verify, disable, and challenge verify endpoints', async () => {
    const store = new MemoryTokenStore();
    store.setTokens({ accessToken: 'active-token' });
    const seen: Array<{ method: string; path: string }> = [];

    const client = createFastBuildClient({
      baseUrl: 'https://api.fastbuild.local',
      authMode: 'bearer',
      tokenStore: store,
      fetch: async (input, init) => {
        const url = new URL(String(input));
        seen.push({ method: init?.method ?? 'GET', path: url.pathname });
        switch (url.pathname) {
          case '/v1/auth/mfa/status':
            return jsonResponse({
              code: 0,
              message: 'success',
              data: { enabled: false, method: '', remaining_recovery_codes: 0 },
            });
          case '/v1/auth/mfa/totp/enroll':
            return jsonResponse({
              code: 0,
              message: 'success',
              data: {
                secret: 'JBSWY3DPEHPK3PXP',
                otpauth_uri: 'otpauth://totp/FastBuild:a@b.com?secret=JBSWY3DPEHPK3PXP',
                issuer: 'FastBuild',
                account_name: 'a@b.com',
              },
            });
          case '/v1/auth/mfa/totp/verify':
            return jsonResponse({
              code: 0,
              message: 'success',
              data: { enabled: true, recovery_codes: ['AAAAA-BBBBB'] },
            });
          case '/v1/auth/mfa/totp/disable':
            return jsonResponse({
              code: 0,
              message: 'success',
              data: { enabled: false },
            });
          case '/v1/auth/mfa/challenge/verify':
            return jsonResponse({
              code: 0,
              message: 'success',
              data: {
                access_token: 'mfa-session-access',
                refresh_token: 'mfa-session-refresh',
                token_type: 'Bearer',
                expires_in: 900,
                user: {
                  id: 1,
                  username: 'alice',
                  email: 'alice@example.com',
                  status: 1,
                  created_at: '2026-01-01T00:00:00Z',
                  updated_at: '2026-01-01T00:00:00Z',
                },
              },
            });
          default:
            return jsonResponse({ code: 404, error_code: 'COMMON.NOT_FOUND', message: 'Not found' }, 404);
        }
      },
    });

    const status = await client.auth.mfa.status();
    assert.equal(status.enabled, false);
    const enroll = await client.auth.mfa.enrollTotp();
    assert.equal(enroll.issuer, 'FastBuild');
    const verified = await client.auth.mfa.verifyTotp({ code: '123456' });
    assert.equal(verified.enabled, true);
    const disabled = await client.auth.mfa.disableTotp({ code: '123456' });
    assert.equal(disabled.enabled, false);
    const session = await client.auth.mfa.verifyChallenge({
      challenge_token: 'challenge-1',
      code: '123456',
    });
    assert.equal(session.access_token, 'mfa-session-access');
    assert.equal(store.getTokens()?.accessToken, 'mfa-session-access');
    assert.equal(store.getTokens()?.refreshToken, 'mfa-session-refresh');
    assert.deepEqual(seen, [
      { method: 'GET', path: '/v1/auth/mfa/status' },
      { method: 'POST', path: '/v1/auth/mfa/totp/enroll' },
      { method: 'POST', path: '/v1/auth/mfa/totp/verify' },
      { method: 'POST', path: '/v1/auth/mfa/totp/disable' },
      { method: 'POST', path: '/v1/auth/mfa/challenge/verify' },
    ]);
  });

  it('calls SSO providers, startOidc, and callbackOidc endpoints', async () => {
    const store = new MemoryTokenStore();
    const client = createFastBuildClient({
      baseUrl: 'https://api.fastbuild.local',
      authMode: 'bearer',
      tokenStore: store,
      fetch: async (input) => {
        const url = new URL(String(input));
        switch (url.pathname) {
          case '/v1/auth/sso/providers':
            return jsonResponse({
              code: 0,
              message: 'success',
              data: [{ slug: 'okta', name: 'Okta', kind: 'oidc' }],
            });
          case '/v1/auth/sso/oidc/start':
            return jsonResponse({
              code: 0,
              message: 'success',
              data: {
                authorize_url: 'https://idp.example.com/authorize?state=s1',
                state: 's1',
                browser_token: 'b1',
                expires_in: 600,
              },
            });
          case '/v1/auth/sso/oidc/callback':
            return jsonResponse({
              code: 0,
              message: 'success',
              data: {
                access_token: 'sso-access-token',
                token_type: 'Bearer',
                expires_in: 3600,
                user: {
                  id: 9,
                  username: 'sso_user',
                  email: 'sso@example.com',
                  status: 1,
                  created_at: '2026-01-01T00:00:00Z',
                  updated_at: '2026-01-01T00:00:00Z',
                },
              },
            });
          default:
            return jsonResponse({ code: 404, error_code: 'COMMON.NOT_FOUND', message: 'Not found' }, 404);
        }
      },
    });

    const providers = await client.auth.sso.providers();
    assert.deepEqual(providers, [{ slug: 'okta', name: 'Okta', kind: 'oidc' }]);
    const started = await client.auth.sso.startOidc({ provider: 'okta' });
    assert.equal(started.state, 's1');
    const cb = await client.auth.sso.callbackOidc({
      provider: 'okta',
      code: 'c1',
      state: 's1',
      browser_token: started.browser_token,
    });
    assert.ok('access_token' in cb);
    assert.equal(store.getTokens()?.accessToken, 'sso-access-token');
  });

  it('lists and ends own sessions and keeps the tokens when a confirmation is refused', async () => {
    const store = new MemoryTokenStore();
    store.setTokens({ accessToken: 'access', refreshToken: 'refresh' });
    const seen: Array<{ method: string; path: string; body?: unknown }> = [];
    const client = createFastBuildClient({
      baseUrl: 'https://api.fastbuild.local',
      authMode: 'bearer',
      tokenStore: store,
      fetch: async (input, init) => {
        const path = new URL(String(input)).pathname;
        const method = init?.method ?? 'GET';
        const body: unknown = typeof init?.body === 'string' ? JSON.parse(init.body) : undefined;
        seen.push({ method, path, ...(body === undefined ? {} : { body }) });
        if (method === 'GET') return jsonResponse({ code: 0, message: 'success', data: [] });
        if (path === '/v1/auth/sessions/others') {
          return jsonResponse({ code: 0, message: 'success', data: { revoked_count: 2 } });
        }
        if (method === 'DELETE') return new Response(null, { status: 204 });
        return jsonResponse(
          { code: 403, error_code: 'AUTH.INVALID_CREDENTIALS', message: 'Invalid credentials' },
          403,
        );
      },
    });

    assert.deepEqual(await client.auth.sessions.list(), []);
    await client.auth.sessions.revoke('a/b');
    assert.deepEqual(await client.auth.sessions.revokeOthers(), { revoked_count: 2 });
    await assert.rejects(
      client.auth.reauthenticate({ password: 'wrong' }),
      (error: unknown) => error instanceof ApiError && error.errorCode === 'AUTH.INVALID_CREDENTIALS',
    );
    assert.deepEqual(seen, [
      { method: 'GET', path: '/v1/auth/sessions' },
      { method: 'DELETE', path: '/v1/auth/sessions/a%2Fb' },
      { method: 'DELETE', path: '/v1/auth/sessions/others' },
      { method: 'POST', path: '/v1/auth/reauthentication', body: { password: 'wrong' } },
    ]);
    assert.equal(store.getTokens()?.accessToken, 'access');
  });
});
