import { resolveAuthRoute } from '@/app/api/_shared/auth-route';
import { guardSameOriginMutation } from '@/app/api/_shared/mock-bff';
import { apiNotFoundResponse } from '@/app/api/_shared/error-response';
import { apiNoContentResponse, apiSuccessResponse } from '@/app/api/_shared/success-response';
import { privateAuthResponse } from '@/features/auth/server/auth-response';
import { requireRecentMockAuthentication } from '@/features/auth/server/mock-account-session';
import {
  deleteMockPasskey,
  renameMockPasskey,
  respondFromMock,
} from '@/features/auth/server/mock-passkey';
import { readPasskeyBody, requireMockUser } from '@/features/auth/server/passkey-route';
import { passkeyRenameSchema } from '@/features/auth/server/passkey-schema';
import { forwardAuthenticatedGoApi } from '@/server/api-adapter/authenticated-route';

const passkeyIdPattern = /^[1-9]\d{0,15}$/;

export const runtime = 'nodejs';

interface RouteContext {
  params: Promise<{ passkeyId: string }>;
}

export async function PATCH(request: Request, context: RouteContext) {
  const { passkeyId } = await context.params;
  return privateAuthResponse(await handleRename(request, passkeyId));
}

async function handleRename(request: Request, passkeyId: string) {
  const resolution = resolveAuthRoute();
  if (!resolution.available) return resolution.response;

  const sameOriginGuard = guardSameOriginMutation(request);
  if (sameOriginGuard) return sameOriginGuard;
  if (!passkeyIdPattern.test(passkeyId)) return apiNotFoundResponse('Passkey not found');
  const body = await readPasskeyBody(request, passkeyRenameSchema);
  if (!body.ok) return body.response;
  if (resolution.backend === 'go-api') {
    return forwardAuthenticatedGoApi(request, {
      method: 'PATCH',
      path: `auth/passkeys/${passkeyId}`,
      body: body.data,
    });
  }

  const session = await requireMockUser();
  if (!session.ok) return session.response;
  return respondFromMock(() =>
    apiSuccessResponse(renameMockPasskey(session.user.id, Number(passkeyId), body.data.name))
  );
}

export async function DELETE(request: Request, context: RouteContext) {
  const { passkeyId } = await context.params;
  return privateAuthResponse(await handleDelete(request, passkeyId));
}

async function handleDelete(request: Request, passkeyId: string) {
  const resolution = resolveAuthRoute();
  if (!resolution.available) return resolution.response;

  const sameOriginGuard = guardSameOriginMutation(request);
  if (sameOriginGuard) return sameOriginGuard;
  if (!passkeyIdPattern.test(passkeyId)) return apiNotFoundResponse('Passkey not found');
  if (resolution.backend === 'go-api') {
    return forwardAuthenticatedGoApi(request, {
      method: 'DELETE',
      path: `auth/passkeys/${passkeyId}`,
    });
  }

  const session = await requireMockUser();
  if (!session.ok) return session.response;
  const recentAuthenticationGuard = await requireRecentMockAuthentication(session.user.id);
  if (recentAuthenticationGuard) return recentAuthenticationGuard;
  return respondFromMock(() => {
    deleteMockPasskey(session.user.id, Number(passkeyId));
    return apiNoContentResponse();
  });
}
