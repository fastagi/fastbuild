import { guardSameOriginMutation } from '@/app/api/_shared/mock-bff';
import { resolveAuthRoute } from '@/app/api/_shared/auth-route';
import { apiSuccessResponse } from '@/app/api/_shared/success-response';
import { privateAuthResponse } from '@/features/auth/server/auth-response';
import {
  finishMockPasskeyRegistration,
  listMockPasskeys,
  respondFromMock,
} from '@/features/auth/server/mock-passkey';
import { readPasskeyBody, requireMockUser } from '@/features/auth/server/passkey-route';
import { passkeyRegistrationSchema } from '@/features/auth/server/passkey-schema';
import { forwardAuthenticatedGoApi } from '@/server/api-adapter/authenticated-route';

export const runtime = 'nodejs';

export async function GET(request: Request) {
  return privateAuthResponse(await handleList(request));
}

async function handleList(request: Request) {
  const resolution = resolveAuthRoute();
  if (!resolution.available) return resolution.response;
  if (resolution.backend === 'go-api') {
    return forwardAuthenticatedGoApi(request, { method: 'GET', path: 'auth/passkeys' });
  }

  const session = await requireMockUser();
  return session.ok ? apiSuccessResponse(listMockPasskeys(session.user.id)) : session.response;
}

export async function POST(request: Request) {
  return privateAuthResponse(await handleCreate(request));
}

async function handleCreate(request: Request) {
  const resolution = resolveAuthRoute();
  if (!resolution.available) return resolution.response;

  const sameOriginGuard = guardSameOriginMutation(request);
  if (sameOriginGuard) return sameOriginGuard;
  const body = await readPasskeyBody(request, passkeyRegistrationSchema);
  if (!body.ok) return body.response;
  if (resolution.backend === 'go-api') {
    // The API names a passkey after the browser it was added from.
    return forwardAuthenticatedGoApi(request, {
      method: 'POST',
      path: 'auth/passkeys',
      body: body.data,
      forwardUserAgent: true,
    });
  }

  const session = await requireMockUser();
  if (!session.ok) return session.response;
  return respondFromMock(() =>
    apiSuccessResponse(finishMockPasskeyRegistration(session.user, body.data), { status: 201 })
  );
}
