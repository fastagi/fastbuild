import { resolveAuthRoute } from '@/app/api/_shared/auth-route';
import { guardSameOriginMutation } from '@/app/api/_shared/mock-bff';
import { apiSuccessResponse } from '@/app/api/_shared/success-response';
import { privateAuthResponse } from '@/features/auth/server/auth-response';
import { confirmMockSession } from '@/features/auth/server/mock-account-session';
import { finishMockPasskeyAssertion, respondFromMock } from '@/features/auth/server/mock-passkey';
import { readPasskeyBody, requireMockUser } from '@/features/auth/server/passkey-route';
import { passkeyAssertionSchema } from '@/features/auth/server/passkey-schema';
import { forwardAuthenticatedGoApi } from '@/server/api-adapter/authenticated-route';

export const runtime = 'nodejs';

export async function POST(request: Request) {
  return privateAuthResponse(await handleConfirm(request));
}

async function handleConfirm(request: Request) {
  const resolution = resolveAuthRoute();
  if (!resolution.available) return resolution.response;

  const sameOriginGuard = guardSameOriginMutation(request);
  if (sameOriginGuard) return sameOriginGuard;
  const body = await readPasskeyBody(request, passkeyAssertionSchema);
  if (!body.ok) return body.response;
  if (resolution.backend === 'go-api') {
    return forwardAuthenticatedGoApi(request, {
      method: 'POST',
      path: 'auth/reauthentication/passkey',
      body: body.data,
    });
  }

  const session = await requireMockUser();
  if (!session.ok) return session.response;
  return respondFromMock(() => {
    finishMockPasskeyAssertion(body.data, session.user);
    return apiSuccessResponse(confirmMockSession(session.user.id));
  });
}
