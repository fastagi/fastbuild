import { resolveAuthRoute } from '@/app/api/_shared/auth-route';
import { guardSameOriginMutation } from '@/app/api/_shared/mock-bff';
import { apiSuccessResponse } from '@/app/api/_shared/success-response';
import { clearApiSessionCookie } from '@/features/auth/server/api-session';
import { loginWithPasskeyThroughGoApi } from '@/features/auth/server/auth-adapter-route';
import { privateAuthResponse } from '@/features/auth/server/auth-response';
import { finishMockPasskeyAssertion, respondFromMock } from '@/features/auth/server/mock-passkey';
import { readPasskeyBody } from '@/features/auth/server/passkey-route';
import { passkeyAssertionSchema } from '@/features/auth/server/passkey-schema';
import { setSessionCookie } from '@/features/auth/server/session';

export const runtime = 'nodejs';

export async function POST(request: Request) {
  return privateAuthResponse(await handleLogin(request));
}

async function handleLogin(request: Request) {
  const resolution = resolveAuthRoute();
  if (!resolution.available) return resolution.response;

  const sameOriginGuard = guardSameOriginMutation(request);
  if (sameOriginGuard) return sameOriginGuard;
  const body = await readPasskeyBody(request, passkeyAssertionSchema);
  if (!body.ok) return body.response;

  if (resolution.backend === 'go-api') {
    return loginWithPasskeyThroughGoApi(request, body.data);
  }
  return respondFromMock(async () => {
    const user = finishMockPasskeyAssertion(body.data, null);
    await clearApiSessionCookie();
    await setSessionCookie(user);
    return apiSuccessResponse({ user });
  });
}
