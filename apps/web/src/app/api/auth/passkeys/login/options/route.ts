import { resolveAuthRoute } from '@/app/api/_shared/auth-route';
import { guardSameOriginMutation } from '@/app/api/_shared/mock-bff';
import { apiSuccessResponse } from '@/app/api/_shared/success-response';
import { privateAuthResponse } from '@/features/auth/server/auth-response';
import { beginMockPasskeyAssertion, respondFromMock } from '@/features/auth/server/mock-passkey';
import { forwardPublicGoApi } from '@/server/api-adapter/public-route';

export const runtime = 'nodejs';

export async function POST(request: Request) {
  return privateAuthResponse(await handleBegin(request));
}

async function handleBegin(request: Request) {
  const resolution = resolveAuthRoute();
  if (!resolution.available) return resolution.response;

  const sameOriginGuard = guardSameOriginMutation(request);
  if (sameOriginGuard) return sameOriginGuard;
  if (resolution.backend === 'go-api') {
    return forwardPublicGoApi(request, { method: 'POST', path: 'auth/passkeys/login/options' });
  }
  return respondFromMock(() => apiSuccessResponse(beginMockPasskeyAssertion(request, null)));
}
