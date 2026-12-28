import { getAuthErrorCode, getAuthErrorStatus } from '@/features/auth/utils/auth-failure';
import {
  PasskeyCeremonyError,
  type PasskeyCeremonyFailure,
} from '@/features/auth/utils/passkey-ceremony';
import { ApiErrorCode } from '@/http/codes';

/** Names a message under `auth.passkeyErrors`. */
export type PasskeyErrorKey =
  PasskeyCeremonyFailure | 'expired' | 'limitReached' | 'rateLimited' | 'rejected' | 'unavailable';

export function resolvePasskeyErrorKey(error: unknown): PasskeyErrorKey {
  if (error instanceof PasskeyCeremonyError) return error.reason;

  switch (getAuthErrorCode(error)) {
    case ApiErrorCode.AUTH_PASSKEY_CHALLENGE_INVALID:
      return 'expired';
    case ApiErrorCode.AUTH_INVALID_CREDENTIALS:
      return 'rejected';
    case ApiErrorCode.AUTH_PASSKEY_VERIFICATION_FAILED:
      return 'failed';
    case ApiErrorCode.AUTH_PASSKEY_ALREADY_REGISTERED:
      return 'alreadyRegistered';
    case ApiErrorCode.AUTH_PASSKEY_LIMIT_REACHED:
      return 'limitReached';
    default:
      return getAuthErrorStatus(error) === 429 ? 'rateLimited' : 'unavailable';
  }
}
