import {
  apiJsonBodyErrorResponse,
  apiValidationErrorResponse,
} from '@/app/api/_shared/error-response';
import { resolveAuthRoute } from '@/app/api/_shared/auth-route';
import { readJsonBody } from '@/app/api/_shared/json-body';
import { guardSameOriginMutation } from '@/app/api/_shared/mock-bff';
import { apiSuccessResponse } from '@/app/api/_shared/success-response';
import { privateAuthResponse } from '@/features/auth/server/auth-response';
import { connectIdentityWithGoApi } from '@/features/auth/server/identity-route';
import { requireMockUser } from '@/features/auth/server/passkey-route';
import { ssoCallbackSchema, ssoStateInvalidResponse } from '@/features/auth/server/sso-flow';
import { forwardAuthenticatedGoApi } from '@/server/api-adapter/authenticated-route';

export const runtime = 'nodejs';

export async function GET(request: Request) {
  return privateAuthResponse(await handleList(request));
}

async function handleList(request: Request) {
  const resolution = resolveAuthRoute();
  if (!resolution.available) return resolution.response;
  if (resolution.backend === 'go-api') {
    return forwardAuthenticatedGoApi(request, { method: 'GET', path: 'auth/identities' });
  }

  const session = await requireMockUser();
  return session.ok ? apiSuccessResponse([]) : session.response;
}

export async function POST(request: Request) {
  return privateAuthResponse(await handleConnect(request));
}

async function handleConnect(request: Request) {
  const resolution = resolveAuthRoute();
  if (!resolution.available) return resolution.response;

  const sameOriginGuard = guardSameOriginMutation(request);
  if (sameOriginGuard) return sameOriginGuard;
  const payload = await readJsonBody(request);
  if (!payload.ok) return apiJsonBodyErrorResponse(payload.error);
  const parsed = ssoCallbackSchema.safeParse(payload.data);
  if (!parsed.success) {
    return apiValidationErrorResponse('Invalid connection payload', parsed.error);
  }
  if (resolution.backend === 'go-api') return connectIdentityWithGoApi(request, parsed.data);

  const session = await requireMockUser();
  return session.ok ? ssoStateInvalidResponse() : session.response;
}
