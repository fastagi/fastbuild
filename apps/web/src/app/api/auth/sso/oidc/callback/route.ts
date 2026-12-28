import {
  apiJsonBodyErrorResponse,
  apiValidationErrorResponse,
} from '@/app/api/_shared/error-response';
import { readJsonBody } from '@/app/api/_shared/json-body';
import { resolveAuthRoute } from '@/app/api/_shared/auth-route';
import { guardSameOriginMutation } from '@/app/api/_shared/mock-bff';
import { callbackSsoOidcWithGoApi } from '@/features/auth/server/auth-adapter-route';
import { privateAuthResponse } from '@/features/auth/server/auth-response';
import {
  mockSsoProviderNotFoundResponse,
  ssoCallbackSchema,
} from '@/features/auth/server/sso-flow';

export const runtime = 'nodejs';

export async function POST(request: Request) {
  return privateAuthResponse(await handleSsoCallback(request));
}

async function handleSsoCallback(request: Request) {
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

  const parsed = ssoCallbackSchema.safeParse(payload.data);
  if (!parsed.success) {
    return apiValidationErrorResponse('Invalid SSO callback payload', parsed.error);
  }

  if (resolution.backend === 'go-api') {
    return callbackSsoOidcWithGoApi(request, parsed.data);
  }

  return mockSsoProviderNotFoundResponse();
}
