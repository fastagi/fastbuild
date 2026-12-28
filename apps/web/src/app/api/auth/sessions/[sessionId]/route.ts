import { apiErrorResponse } from '@/app/api/_shared/error-response';
import { resolveAuthRoute } from '@/app/api/_shared/auth-route';
import { guardSameOriginMutation } from '@/app/api/_shared/mock-bff';
import { apiNoContentResponse } from '@/app/api/_shared/success-response';
import { privateAuthResponse } from '@/features/auth/server/auth-response';
import { revokeMockAccountSession } from '@/features/auth/server/mock-account-session';
import { getSessionUser } from '@/features/auth/server/session';
import { ApiErrorCode } from '@/http/codes';
import { forwardAuthenticatedGoApi } from '@/server/api-adapter/authenticated-route';

const sessionIdPattern = /^[A-Za-z0-9_-]{1,64}$/;

export const runtime = 'nodejs';

interface RouteContext {
  params: Promise<{ sessionId: string }>;
}

export async function DELETE(request: Request, context: RouteContext) {
  const { sessionId } = await context.params;
  return privateAuthResponse(await handleRevokeSession(request, sessionId));
}

async function handleRevokeSession(request: Request, sessionId: string) {
  const resolution = resolveAuthRoute();
  if (!resolution.available) {
    return resolution.response;
  }

  const sameOriginGuard = guardSameOriginMutation(request);
  if (sameOriginGuard) {
    return sameOriginGuard;
  }

  if (!sessionIdPattern.test(sessionId)) {
    return sessionNotFound();
  }
  if (resolution.backend === 'go-api') {
    return forwardAuthenticatedGoApi(request, {
      method: 'DELETE',
      path: `auth/sessions/${sessionId}`,
    });
  }

  const user = await getSessionUser();
  if (!user) {
    return apiErrorResponse({
      status: 401,
      errorCode: ApiErrorCode.AUTH_UNAUTHORIZED,
      message: 'Authentication required',
    });
  }

  return revokeMockAccountSession(user.id, sessionId) ? apiNoContentResponse() : sessionNotFound();
}

function sessionNotFound() {
  return apiErrorResponse({
    status: 404,
    errorCode: ApiErrorCode.COMMON_NOT_FOUND,
    message: 'Session not found',
  });
}
