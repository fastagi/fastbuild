import 'server-only';

import type { NextResponse } from 'next/server';
import type { z } from 'zod';

import {
  apiErrorResponse,
  apiJsonBodyErrorResponse,
  apiValidationErrorResponse,
} from '@/app/api/_shared/error-response';
import { readJsonBody } from '@/app/api/_shared/json-body';
import { getSessionUser } from '@/features/auth/server/session';
import type { AuthUser } from '@/features/auth/types';
import { ApiErrorCode } from '@/http/codes';

type Rejected = { ok: false; response: NextResponse };

export async function readPasskeyBody<T>(
  request: Request,
  schema: z.ZodType<T>
): Promise<{ ok: true; data: T } | Rejected> {
  const payload = await readJsonBody(request);
  if (!payload.ok) return { ok: false, response: apiJsonBodyErrorResponse(payload.error) };

  const parsed = schema.safeParse(payload.data);
  if (!parsed.success) {
    return {
      ok: false,
      response: apiValidationErrorResponse('Invalid passkey payload', parsed.error),
    };
  }
  return { ok: true, data: parsed.data };
}

export async function requireMockUser(): Promise<{ ok: true; user: AuthUser } | Rejected> {
  const user = await getSessionUser();
  if (user) return { ok: true, user };
  return {
    ok: false,
    response: apiErrorResponse({
      status: 401,
      errorCode: ApiErrorCode.AUTH_UNAUTHORIZED,
      message: 'Authentication required',
    }),
  };
}
