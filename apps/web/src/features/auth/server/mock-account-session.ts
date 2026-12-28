import 'server-only';

import type { NextResponse } from 'next/server';

import { apiErrorResponse } from '@/app/api/_shared/error-response';
import { authenticateMockIdentity } from '@/features/auth/server/mock-identity';
import { getMockMfaStatus, isAcceptedMockMfaCode } from '@/features/auth/server/mock-mfa';
import { getSessionIssuedAt } from '@/features/auth/server/session';
import type {
  AccountSession,
  AuthUser,
  ReauthenticationRequest,
  ReauthenticationResponse,
} from '@/features/auth/types';
import { ApiErrorCode } from '@/http/codes';

const RECENT_AUTHENTICATION_WINDOW_MS = 15 * 60 * 1_000;
const HOUR_MS = 60 * 60 * 1_000;

/**
 * The mock cookie has no server-side session, so the other sessions are samples that can be ended
 * and confirmations are remembered per user rather than per session.
 */
const mockSessions = new Map<string, AccountSession[]>();
const confirmedAt = new Map<string, number>();

function sessionsOf(userId: string): AccountSession[] {
  const existing = mockSessions.get(userId);
  if (existing) return existing;

  const now = Date.now();
  const sample = (
    id: string,
    kind: AccountSession['kind'],
    device: string | null,
    createdHoursAgo: number,
    seenHoursAgo: number
  ): AccountSession => ({
    id,
    kind,
    current: id === 'mock-current',
    device,
    created_at: new Date(now - createdHoursAgo * HOUR_MS).toISOString(),
    last_seen_at: new Date(now - seenHoursAgo * HOUR_MS).toISOString(),
  });
  const sessions = [
    sample('mock-current', 'browser', 'Chrome · macOS', 0, 0),
    sample('mock-phone', 'native', 'iOS', 72, 3),
    sample('mock-office', 'browser', 'Edge · Windows', 240, 30),
  ];
  mockSessions.set(userId, sessions);
  return sessions;
}

export function listMockAccountSessions(userId: string): AccountSession[] {
  return sessionsOf(userId);
}

export function revokeMockAccountSession(userId: string, sessionId: string): boolean {
  const sessions = sessionsOf(userId);
  const remaining = sessions.filter(session => session.id !== sessionId);
  mockSessions.set(userId, remaining);
  return remaining.length < sessions.length;
}

export function revokeOtherMockAccountSessions(userId: string): number {
  const sessions = sessionsOf(userId);
  const remaining = sessions.filter(session => session.current);
  mockSessions.set(userId, remaining);
  return sessions.length - remaining.length;
}

export function reauthenticateMockSession(
  user: AuthUser,
  input: ReauthenticationRequest
): ReauthenticationResponse | 'mfa_required' | 'invalid_credentials' {
  const mfaEnabled = getMockMfaStatus(user.id).enabled;
  if (mfaEnabled && !input.code) return 'mfa_required';
  if (
    !authenticateMockIdentity(user.email, input.password) ||
    (mfaEnabled && !isAcceptedMockMfaCode(user.id, input.code ?? ''))
  ) {
    return 'invalid_credentials';
  }

  return confirmMockSession(user.id);
}

export function confirmMockSession(userId: string): ReauthenticationResponse {
  const now = Date.now();
  confirmedAt.set(userId, now);
  return {
    authenticated_at: new Date(now).toISOString(),
    valid_until: new Date(now + RECENT_AUTHENTICATION_WINDOW_MS).toISOString(),
  };
}

/** Mirrors the API: a sensitive action needs a sign-in or confirmation within the window. */
export async function requireRecentMockAuthentication(
  userId: string
): Promise<NextResponse | null> {
  const signedInAt = (await getSessionIssuedAt()) ?? 0;
  const latest = Math.max(signedInAt, confirmedAt.get(userId) ?? 0);
  if (Date.now() - latest <= RECENT_AUTHENTICATION_WINDOW_MS) return null;

  return apiErrorResponse({
    status: 403,
    errorCode: ApiErrorCode.AUTH_REAUTHENTICATION_REQUIRED,
    message: 'Confirm your identity to continue',
  });
}
