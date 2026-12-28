import { z } from 'zod';

import {
  apiErrorResponse,
  apiJsonBodyErrorResponse,
  apiValidationErrorResponse,
} from '@/app/api/_shared/error-response';
import { readJsonBody } from '@/app/api/_shared/json-body';
import { resolveAuthRoute } from '@/app/api/_shared/auth-route';
import { guardSameOriginMutation } from '@/app/api/_shared/mock-bff';
import { apiSuccessResponse } from '@/app/api/_shared/success-response';
import { privateAuthResponse } from '@/features/auth/server/auth-response';
import { reauthenticateMockSession } from '@/features/auth/server/mock-account-session';
import { getSessionUser } from '@/features/auth/server/session';
import { ApiErrorCode } from '@/http/codes';
import { forwardAuthenticatedGoApi } from '@/server/api-adapter/authenticated-route';

const reauthenticationSchema = z.object({
  password: z.string().min(1).max(128),
  code: z.string().trim().min(6).max(32).optional(),
});

export const runtime = 'nodejs';

export async function POST(request: Request) {
  return privateAuthResponse(await handleReauthentication(request));
}

async function handleReauthentication(request: Request) {
  const resolution = resolveAuthRoute();
  if (!resolution.available) {
    return resolution.response;
  }

  const sameOriginGuard = guardSameOriginMutation(request);
  if (sameOriginGuard) {
    return sameOriginGuard;
  }

  const payload = await readJsonBody(request);
  if (!payload.ok) {
    return apiJsonBodyErrorResponse(payload.error);
  }
  const parsed = reauthenticationSchema.safeParse(payload.data);
  if (!parsed.success) {
    return apiValidationErrorResponse('Invalid confirmation payload', parsed.error);
  }

  if (resolution.backend === 'go-api') {
    return forwardAuthenticatedGoApi(request, {
      method: 'POST',
      path: 'auth/reauthentication',
      body: parsed.data,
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

  const result = reauthenticateMockSession(user, parsed.data);
  if (result === 'mfa_required' || result === 'invalid_credentials') {
    return apiErrorResponse({
      status: 403,
      errorCode:
        result === 'mfa_required'
          ? ApiErrorCode.AUTH_MFA_REQUIRED
          : ApiErrorCode.AUTH_INVALID_CREDENTIALS,
      message: 'Identity was not confirmed',
    });
  }

  return apiSuccessResponse(result);
}
