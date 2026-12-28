import {
  apiJsonBodyErrorResponse,
  apiValidationErrorResponse,
} from '@/app/api/_shared/error-response';
import { resolveAuthRoute } from '@/app/api/_shared/auth-route';
import { readJsonBody } from '@/app/api/_shared/json-body';
import { guardSameOriginMutation } from '@/app/api/_shared/mock-bff';
import { privateAuthResponse } from '@/features/auth/server/auth-response';
import { startIdentityConnectionWithGoApi } from '@/features/auth/server/identity-route';
import { requireRecentMockAuthentication } from '@/features/auth/server/mock-account-session';
import { requireMockUser } from '@/features/auth/server/passkey-route';
import { mockSsoProviderNotFoundResponse, ssoStartSchema } from '@/features/auth/server/sso-flow';

export const runtime = 'nodejs';

export async function POST(request: Request) {
  return privateAuthResponse(await handleStart(request));
}

async function handleStart(request: Request) {
  const resolution = resolveAuthRoute();
  if (!resolution.available) return resolution.response;

  const sameOriginGuard = guardSameOriginMutation(request);
  if (sameOriginGuard) return sameOriginGuard;
  const payload = await readJsonBody(request);
  if (!payload.ok) return apiJsonBodyErrorResponse(payload.error);
  const parsed = ssoStartSchema.safeParse(payload.data);
  if (!parsed.success) {
    return apiValidationErrorResponse('Invalid connection payload', parsed.error);
  }
  if (resolution.backend === 'go-api') {
    return startIdentityConnectionWithGoApi(request, parsed.data.provider);
  }

  const session = await requireMockUser();
  if (!session.ok) return session.response;
  const recentAuthenticationGuard = await requireRecentMockAuthentication(session.user.id);
  return recentAuthenticationGuard ?? mockSsoProviderNotFoundResponse();
}
