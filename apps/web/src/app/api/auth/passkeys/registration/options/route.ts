import { resolveAuthRoute } from '@/app/api/_shared/auth-route';
import { guardSameOriginMutation } from '@/app/api/_shared/mock-bff';
import { apiSuccessResponse } from '@/app/api/_shared/success-response';
import { privateAuthResponse } from '@/features/auth/server/auth-response';
import { requireRecentMockAuthentication } from '@/features/auth/server/mock-account-session';
import { beginMockPasskeyRegistration, respondFromMock } from '@/features/auth/server/mock-passkey';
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
      path: 'auth/passkeys/registration/options',
    });
  }

  const session = await requireMockUser();
  if (!session.ok) return session.response;
  const recentAuthenticationGuard = await requireRecentMockAuthentication(session.user.id);
  if (recentAuthenticationGuard) return recentAuthenticationGuard;
  return respondFromMock(() =>
    apiSuccessResponse(beginMockPasskeyRegistration(request, session.user))
  );
}
