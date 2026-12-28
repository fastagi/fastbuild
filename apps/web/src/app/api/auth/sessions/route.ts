import { apiErrorResponse } from '@/app/api/_shared/error-response';
import { resolveAuthRoute } from '@/app/api/_shared/auth-route';
import { apiSuccessResponse } from '@/app/api/_shared/success-response';
import { privateAuthResponse } from '@/features/auth/server/auth-response';
import { listMockAccountSessions } from '@/features/auth/server/mock-account-session';
import { getSessionUser } from '@/features/auth/server/session';
import { ApiErrorCode } from '@/http/codes';
import { forwardAuthenticatedGoApi } from '@/server/api-adapter/authenticated-route';

export const runtime = 'nodejs';

export async function GET(request: Request) {
  return privateAuthResponse(await handleListSessions(request));
}

async function handleListSessions(request: Request) {
  const resolution = resolveAuthRoute();
  if (!resolution.available) {
    return resolution.response;
  }
  if (resolution.backend === 'go-api') {
    return forwardAuthenticatedGoApi(request, { method: 'GET', path: 'auth/sessions' });
  }

  const user = await getSessionUser();
  if (!user) {
    return apiErrorResponse({
      status: 401,
      errorCode: ApiErrorCode.AUTH_UNAUTHORIZED,
      message: 'Authentication required',
    });
  }

  return apiSuccessResponse(listMockAccountSessions(user.id));
}
