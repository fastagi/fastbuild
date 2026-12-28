import 'server-only';

import type { NextResponse } from 'next/server';

import { apiErrorResponse } from '@/app/api/_shared/error-response';
import {
  beginSsoFlow,
  ssoStateInvalidResponse,
  takeSsoFlow,
} from '@/features/auth/server/sso-flow';
import type { SsoOidcCallbackRequest } from '@/features/auth/types';
import { isUpstreamSsoStart } from '@/features/auth/utils/auth-response';
import { ApiErrorCode } from '@/http/codes';
import { forwardAuthenticatedGoApi } from '@/server/api-adapter/authenticated-route';

/** Starts a connection. The state and browser token stay on this side of the BFF. */
export async function startIdentityConnectionWithGoApi(
  request: Request,
  provider: string
): Promise<NextResponse> {
  const upstream = await forwardAuthenticatedGoApi(request, {
    method: 'POST',
    path: 'auth/identities/authorizations',
    body: { provider },
  });
  if (!upstream.ok) return upstream;

  const envelope = (await upstream.json()) as { data?: unknown } | null;
  if (!isUpstreamSsoStart(envelope?.data)) {
    return apiErrorResponse({
      status: 503,
      errorCode: ApiErrorCode.COMMON_SERVICE_UNAVAILABLE,
      message: 'API service unavailable',
    });
  }
  return beginSsoFlow(envelope.data, { provider, purpose: 'connect' });
}

export async function connectIdentityWithGoApi(
  request: Request,
  input: SsoOidcCallbackRequest
): Promise<NextResponse> {
  const flow = await takeSsoFlow(input.state, 'connect');
  if (!flow) return ssoStateInvalidResponse();

  return forwardAuthenticatedGoApi(request, {
    method: 'POST',
    path: 'auth/identities',
    body: { ...input, provider: flow.provider, browser_token: flow.browserToken },
  });
}
