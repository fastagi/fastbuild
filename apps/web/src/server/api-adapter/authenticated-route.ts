import 'server-only';

import { NextResponse } from 'next/server';

import { apiErrorResponse } from '@/app/api/_shared/error-response';
import { serverEnv } from '@/config/server-env';
import { clearApiSessionCookie, getApiSessionToken } from '@/features/auth/server/api-session';
import { ApiErrorCode } from '@/http/codes';
import { eventStreamResponse } from '@/server/http/event-stream-response';
import { privateNoStoreHeaders } from '@/server/http/private-response';
import { GoApiClient, type GoApiError, type GoApiMethod } from './go-api-client';

interface AuthenticatedGoApiRequest {
  method: GoApiMethod;
  path: string;
  accessToken?: string;
  body?: unknown;
  organizationId?: string;
  ifMatch?: string;
  ifNoneMatch?: string;
  idempotencyKey?: string;
  forwardUserAgent?: boolean;
  searchParams?: URLSearchParams;
  fieldMap?: Readonly<Record<string, string>>;
}

let client: GoApiClient | undefined;

export async function forwardAuthenticatedGoApi(
  request: Request,
  options: AuthenticatedGoApiRequest
): Promise<NextResponse> {
  const upstream = await resolveUpstream(options.accessToken);
  if (!upstream.available) return upstream.response;
  const result = await upstream.client.request({
    ...options,
    accessToken: upstream.accessToken,
    incomingHeaders: request.headers,
    signal: request.signal,
  });

  if (!result.ok) return rejectedResponse(result.error);

  const headers = authenticatedResponseHeaders(result.data.responseHeaders, result.data.requestId);
  if (result.data.envelope === null) {
    return new NextResponse(null, { status: result.data.status, headers });
  }
  return NextResponse.json(result.data.envelope, {
    status: result.data.status,
    headers,
  });
}

/** Relay one Go API event stream. The browser never sees the token that opened it. */
export async function forwardAuthenticatedGoApiEventStream(
  request: Request,
  options: { path: string; accessToken?: string }
): Promise<NextResponse> {
  const upstream = await resolveUpstream(options.accessToken);
  if (!upstream.available) return upstream.response;
  const result = await upstream.client.openEventStream({
    path: options.path,
    accessToken: upstream.accessToken,
    incomingHeaders: request.headers,
    signal: request.signal,
  });
  if (!result.ok) return rejectedResponse(result.error);
  return eventStreamResponse(result.data.body, result.data.requestId);
}

type UpstreamResolution =
  | { available: true; client: GoApiClient; accessToken: string }
  | { available: false; response: NextResponse };

async function resolveUpstream(candidate: string | undefined): Promise<UpstreamResolution> {
  const accessToken = candidate ?? (await getApiSessionToken());
  if (!accessToken) {
    return unavailable({
      status: 401,
      errorCode: ApiErrorCode.AUTH_UNAUTHORIZED,
      message: 'Authentication required',
      headers: authenticatedResponseHeaders(),
    });
  }
  if (!serverEnv.API_UPSTREAM_URL) {
    return unavailable({
      status: 503,
      errorCode: ApiErrorCode.COMMON_SERVICE_UNAVAILABLE,
      message: 'API adapter is unavailable',
      headers: authenticatedResponseHeaders(),
    });
  }

  client ??= new GoApiClient({
    apiUrl: serverEnv.API_UPSTREAM_URL,
    timeoutMs: serverEnv.API_UPSTREAM_TIMEOUT_MS,
    maxResponseBytes: serverEnv.API_UPSTREAM_MAX_RESPONSE_BYTES,
    clientIpHeader: serverEnv.API_CLIENT_IP_HEADER,
  });
  return { available: true, client, accessToken };
}

function unavailable(error: Parameters<typeof apiErrorResponse>[0]): UpstreamResolution {
  return { available: false, response: apiErrorResponse(error) };
}

async function rejectedResponse(error: GoApiError): Promise<NextResponse> {
  if (error.status === 401) {
    await clearApiSessionCookie();
  }
  return goApiErrorResponse(error);
}

function goApiErrorResponse(error: GoApiError): NextResponse {
  const message =
    error.cause === 'timeout'
      ? 'API request timed out'
      : error.cause === 'unavailable'
        ? 'API service unavailable'
        : genericUpstreamMessage(error.status);

  return apiErrorResponse({
    status: error.status,
    errorCode: error.errorCode,
    message,
    errors: error.fieldErrors,
    requestId: error.requestId,
    headers: authenticatedResponseHeaders(error.responseHeaders, error.requestId),
  });
}

function genericUpstreamMessage(status: number): string {
  if (status === 401) return 'Authentication required';
  if (status === 403) return 'Operation forbidden';
  if (status === 404) return 'Resource not found';
  if (status === 409) return 'Resource state conflict';
  if (status === 412) return 'Resource version conflict';
  if (status === 428) return 'Resource version required';
  if (status === 400 || status === 422) return 'Invalid API input';
  if (status === 429) return 'Too many requests';
  return 'API service unavailable';
}

function authenticatedResponseHeaders(
  upstream: Record<string, string> | undefined = undefined,
  requestId?: string
): Headers {
  const headers = privateNoStoreHeaders(upstream, ['Cookie']);
  if (requestId) {
    headers.set('x-request-id', requestId);
  }
  return headers;
}
