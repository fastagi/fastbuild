import 'server-only';

import { cookies } from 'next/headers';
import type { NextResponse } from 'next/server';
import { z } from 'zod';

import { apiErrorResponse } from '@/app/api/_shared/error-response';
import { apiSuccessResponse } from '@/app/api/_shared/success-response';
import { env } from '@/config/env';
import type { SsoFlowPurpose, UpstreamSsoStart } from '@/features/auth/types';
import { ApiErrorCode } from '@/http/codes';

const MAX_FLOW_SECONDS = 60 * 60;

const flowSchema = z.object({
  provider: z.string().min(1).max(64),
  purpose: z.enum(['sign_in', 'connect']),
  state: z.string().min(1).max(256),
  browserToken: z.string().min(1).max(256),
  returnUrl: z.string().max(1024).nullable(),
});

export type SsoFlow = z.infer<typeof flowSchema>;

export const ssoStartSchema = z.object({
  provider: z.string().trim().min(1).max(64),
  return_url: z.string().max(1024).optional(),
});

export const ssoCallbackSchema = z.object({
  code: z.string().trim().min(1).max(2048),
  state: z.string().trim().min(1).max(256),
});

function cookieOptions(maxAge: number) {
  const production = env.NODE_ENV === 'production';
  return {
    name: production ? '__Host-fastbuild_sso' : 'fastbuild_sso',
    httpOnly: true,
    // Lax, because the provider returns the browser with a cross-site navigation.
    sameSite: 'lax' as const,
    secure: production,
    path: '/',
    maxAge,
  };
}

/**
 * Remembers in this browser alone which flow it started, and tells the page only where to go. A
 * callback in any other browser has no such cookie, so nobody can be signed in to, or connected
 * with, an account someone else chose. One flow is kept: starting another replaces it.
 */
export async function beginSsoFlow(
  start: UpstreamSsoStart,
  flow: { provider: string; purpose: SsoFlowPurpose; returnUrl?: string }
): Promise<NextResponse> {
  const value: SsoFlow = {
    provider: flow.provider,
    purpose: flow.purpose,
    state: start.state,
    browserToken: start.browser_token,
    returnUrl: flow.returnUrl ?? null,
  };
  const store = await cookies();
  store.set({
    ...cookieOptions(Math.min(Math.floor(start.expires_in), MAX_FLOW_SECONDS)),
    value: JSON.stringify(value),
  });
  return apiSuccessResponse({ authorize_url: start.authorize_url });
}

export async function readSsoFlow(): Promise<SsoFlow | null> {
  const raw = (await cookies()).get(cookieOptions(0).name)?.value;
  if (!raw) return null;
  try {
    const parsed = flowSchema.safeParse(JSON.parse(raw));
    return parsed.success ? parsed.data : null;
  } catch {
    return null;
  }
}

/**
 * Takes the flow this browser started for `purpose`. A callback that does not match it is refused
 * and leaves the flow in place, so a planted link cannot end it.
 */
export async function takeSsoFlow(state: string, purpose: SsoFlowPurpose): Promise<SsoFlow | null> {
  const flow = await readSsoFlow();
  if (!flow || flow.state !== state || flow.purpose !== purpose) return null;
  (await cookies()).set({ ...cookieOptions(0), value: '', expires: new Date(0) });
  return flow;
}

export function ssoStateInvalidResponse(): NextResponse {
  return apiErrorResponse({
    status: 400,
    errorCode: ApiErrorCode.AUTH_SSO_STATE_INVALID,
    message: 'The sign-in request is unknown or has expired',
  });
}

/** The mock BFF offers no provider: a real one would have to know this application. */
export function mockSsoProviderNotFoundResponse(): NextResponse {
  return apiErrorResponse({
    status: 404,
    errorCode: ApiErrorCode.AUTH_SSO_PROVIDER_NOT_FOUND,
    message: 'SSO provider not found',
  });
}
