import { resolveAuthRoute } from '@/app/api/_shared/auth-route';
import { guardSameOriginMutation } from '@/app/api/_shared/mock-bff';
import { apiSuccessResponse } from '@/app/api/_shared/success-response';
import { privateAuthResponse } from '@/features/auth/server/auth-response';
import { beginMockPasskeyAssertion, respondFromMock } from '@/features/auth/server/mock-passkey';
import { requireMockUser } from '@/features/auth/server/passkey-route';
import { forwardAuthenticatedGoApi } from '@/server/api-adapter/authenticated-route';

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
    return forwardAuthenticatedGoApi(request, {
      method: 'POST',
      path: 'auth/reauthentication/passkey/options',
    });
  }

  const session = await requireMockUser();
  if (!session.ok) return session.response;
  return respondFromMock(() =>
    apiSuccessResponse(beginMockPasskeyAssertion(request, session.user))
  );
}
