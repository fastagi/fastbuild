import { apiErrorResponse } from '@/app/api/_shared/error-response';
import { resolveAuthRoute } from '@/app/api/_shared/auth-route';
import { guardSameOriginMutation } from '@/app/api/_shared/mock-bff';
import { apiSuccessResponse } from '@/app/api/_shared/success-response';
import { privateAuthResponse } from '@/features/auth/server/auth-response';
import {
  requireRecentMockAuthentication,
  revokeOtherMockAccountSessions,
} from '@/features/auth/server/mock-account-session';
import { getSessionUser } from '@/features/auth/server/session';
import { ApiErrorCode } from '@/http/codes';
import { forwardAuthenticatedGoApi } from '@/server/api-adapter/authenticated-route';

export const runtime = 'nodejs';

export async function DELETE(request: Request) {
  return privateAuthResponse(await handleRevokeOtherSessions(request));
}

async function handleRevokeOtherSessions(request: Request) {
  const resolution = resolveAuthRoute();
  if (!resolution.available) {
    return resolution.response;
  }

  const sameOriginGuard = guardSameOriginMutation(request);
  if (sameOriginGuard) {
    return sameOriginGuard;
  }

  if (resolution.backend === 'go-api') {
    return forwardAuthenticatedGoApi(request, { method: 'DELETE', path: 'auth/sessions/others' });
  }

  const user = await getSessionUser();
  if (!user) {
    return apiErrorResponse({
      status: 401,
      errorCode: ApiErrorCode.AUTH_UNAUTHORIZED,
      message: 'Authentication required',
    });
  }
  const recentAuthenticationGuard = await requireRecentMockAuthentication(user.id);
  if (recentAuthenticationGuard) {
    return recentAuthenticationGuard;
  }

  return apiSuccessResponse({ revoked_count: revokeOtherMockAccountSessions(user.id) });
}
