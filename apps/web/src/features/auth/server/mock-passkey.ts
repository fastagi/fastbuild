import 'server-only';

import { randomBytes } from 'node:crypto';
import type { NextResponse } from 'next/server';

import { apiErrorResponse } from '@/app/api/_shared/error-response';
import type {
  AuthUser,
  Passkey,
  PasskeyAssertion,
  PasskeyAssertionOptions,
  PasskeyRegistration,
  PasskeyRegistrationOptions,
} from '@/features/auth/types';
import { ApiErrorCode, type ApiErrorCodeValue } from '@/http/codes';

/**
 * Passkeys for the development mock. It issues real ceremony options and checks the challenge and
 * the credential id, but NOT the signature, origin, or user verification: only the Go API does
 * that. The mock identity is public demo data, so nothing here protects an account.
 */
interface MockPasskey extends Passkey {
  credentialId: string;
  user: AuthUser;
}

interface MockChallenge {
  purpose: 'register' | 'sign_in' | 'confirm';
  userId: string | null;
  challenge: string;
  expiresAt: number;
}

const CHALLENGE_TTL_SECONDS = 300;
const MAX_CHALLENGES = 200;
const MAX_PASSKEYS = 10;

let nextId = 1;
const passkeys = new Map<number, MockPasskey>();
const challenges = new Map<string, MockChallenge>();

export class MockPasskeyError extends Error {
  constructor(
    readonly status: number,
    readonly errorCode: ApiErrorCodeValue
  ) {
    super('Mock passkey request rejected');
  }

  toResponse(): NextResponse {
    return apiErrorResponse({
      status: this.status,
      errorCode: this.errorCode,
      message: 'The passkey request was rejected',
    });
  }
}

function passkeysOf(userId: string): MockPasskey[] {
  return [...passkeys.values()].filter(passkey => passkey.user.id === userId).reverse();
}

function toPublic({ id, name, synced, created_at, last_used_at }: MockPasskey): Passkey {
  return { id, name, synced, created_at, last_used_at };
}

function relyingPartyId(request: Request): string {
  return new URL(request.headers.get('origin') ?? request.url).hostname;
}

function openChallenge(purpose: MockChallenge['purpose'], userId: string | null) {
  const token = randomBytes(32).toString('base64url');
  const challenge = randomBytes(32).toString('base64url');
  const oldest = challenges.keys().next().value;
  if (challenges.size >= MAX_CHALLENGES && oldest) challenges.delete(oldest);
  challenges.set(token, {
    purpose,
    userId,
    challenge,
    expiresAt: Date.now() + CHALLENGE_TTL_SECONDS * 1_000,
  });
  return { challenge, envelope: { challenge_token: token, expires_in: CHALLENGE_TTL_SECONDS } };
}

function consumeChallenge(
  token: string,
  purpose: MockChallenge['purpose'],
  userId: string | null,
  clientDataJSON: unknown
): void {
  const record = challenges.get(token);
  if (!record || record.purpose !== purpose || record.userId !== userId) {
    throw new MockPasskeyError(400, ApiErrorCode.AUTH_PASSKEY_CHALLENGE_INVALID);
  }
  challenges.delete(token);
  if (record.expiresAt <= Date.now() || clientChallenge(clientDataJSON) !== record.challenge) {
    throw new MockPasskeyError(400, ApiErrorCode.AUTH_PASSKEY_CHALLENGE_INVALID);
  }
}

function clientChallenge(clientDataJSON: unknown): unknown {
  if (typeof clientDataJSON !== 'string') return undefined;
  try {
    const parsed: unknown = JSON.parse(Buffer.from(clientDataJSON, 'base64url').toString('utf8'));
    return typeof parsed === 'object' && parsed !== null && 'challenge' in parsed
      ? parsed.challenge
      : undefined;
  } catch {
    return undefined;
  }
}

export function listMockPasskeys(userId: string): Passkey[] {
  return passkeysOf(userId).map(toPublic);
}

export function beginMockPasskeyRegistration(
  request: Request,
  user: AuthUser
): PasskeyRegistrationOptions {
  const existing = passkeysOf(user.id);
  if (existing.length >= MAX_PASSKEYS) {
    throw new MockPasskeyError(409, ApiErrorCode.AUTH_PASSKEY_LIMIT_REACHED);
  }
  const { challenge, envelope } = openChallenge('register', user.id);
  return {
    ...envelope,
    public_key: {
      challenge,
      rp: { id: relyingPartyId(request), name: 'FastBuild' },
      user: {
        id: Buffer.from(`mock:${user.id}`).toString('base64url'),
        name: user.email,
        displayName: user.name,
      },
      pubKeyCredParams: [
        { type: 'public-key', alg: -8 },
        { type: 'public-key', alg: -7 },
        { type: 'public-key', alg: -257 },
      ],
      timeout: CHALLENGE_TTL_SECONDS * 1_000,
      excludeCredentials: existing.map(passkey => ({
        type: 'public-key',
        id: passkey.credentialId,
      })),
      authenticatorSelection: {
        requireResidentKey: true,
        residentKey: 'required',
        userVerification: 'required',
      },
      attestation: 'none',
    },
  };
}

export function finishMockPasskeyRegistration(user: AuthUser, input: PasskeyRegistration): Passkey {
  consumeChallenge(
    input.challenge_token,
    'register',
    user.id,
    input.credential.response.clientDataJSON
  );
  if ([...passkeys.values()].some(passkey => passkey.credentialId === input.credential.id)) {
    throw new MockPasskeyError(409, ApiErrorCode.AUTH_PASSKEY_ALREADY_REGISTERED);
  }
  const passkey: MockPasskey = {
    id: nextId++,
    name: input.name ?? 'Passkey',
    synced: false,
    created_at: new Date().toISOString(),
    last_used_at: null,
    credentialId: input.credential.id,
    user,
  };
  passkeys.set(passkey.id, passkey);
  return toPublic(passkey);
}

export function renameMockPasskey(userId: string, id: number, name: string): Passkey {
  const passkey = ownPasskey(userId, id);
  passkey.name = name;
  return toPublic(passkey);
}

export function deleteMockPasskey(userId: string, id: number): void {
  passkeys.delete(ownPasskey(userId, id).id);
}

function ownPasskey(userId: string, id: number): MockPasskey {
  const passkey = passkeys.get(id);
  if (!passkey || passkey.user.id !== userId) {
    throw new MockPasskeyError(404, ApiErrorCode.COMMON_NOT_FOUND);
  }
  return passkey;
}

/** Without a user it starts a sign-in, which names no credential. */
export function beginMockPasskeyAssertion(
  request: Request,
  user: AuthUser | null
): PasskeyAssertionOptions {
  const existing = user ? passkeysOf(user.id) : [];
  if (user && existing.length === 0) {
    throw new MockPasskeyError(404, ApiErrorCode.COMMON_NOT_FOUND);
  }
  const { challenge, envelope } = openChallenge(user ? 'confirm' : 'sign_in', user?.id ?? null);
  return {
    ...envelope,
    public_key: {
      challenge,
      rpId: relyingPartyId(request),
      timeout: CHALLENGE_TTL_SECONDS * 1_000,
      userVerification: 'required',
      ...(user
        ? { allowCredentials: existing.map(({ credentialId: id }) => ({ type: 'public-key', id })) }
        : {}),
    },
  };
}

export function finishMockPasskeyAssertion(
  input: PasskeyAssertion,
  user: AuthUser | null
): AuthUser {
  consumeChallenge(
    input.challenge_token,
    user ? 'confirm' : 'sign_in',
    user?.id ?? null,
    input.credential.response.clientDataJSON
  );
  const passkey = [...passkeys.values()].find(item => item.credentialId === input.credential.id);
  if (!passkey || (user && passkey.user.id !== user.id)) {
    throw new MockPasskeyError(user ? 403 : 401, ApiErrorCode.AUTH_INVALID_CREDENTIALS);
  }
  passkey.last_used_at = new Date().toISOString();
  return { ...passkey.user };
}

/** Runs one mock operation and turns its rejection into the API's error envelope. */
export async function respondFromMock(
  operation: () => NextResponse | Promise<NextResponse>
): Promise<NextResponse> {
  try {
    return await operation();
  } catch (error) {
    if (error instanceof MockPasskeyError) return error.toResponse();
    throw error;
  }
}
