import type {
  AccountSession,
  AuthResponse,
  ConnectedIdentity,
  LoginResult,
  LogoutResponse,
  MfaChallengeResponse,
  MfaStatusResponse,
  MfaTotpDisableResponse,
  MfaTotpEnrollResponse,
  MfaTotpVerifyResponse,
  Passkey,
  PasskeyAssertionOptions,
  PasskeyRegistrationOptions,
  PasskeyStatus,
  ReauthenticationResponse,
  RevokeOtherSessionsResponse,
  SsoOidcStartResponse,
  SsoProviderSummary,
  UpstreamSsoStart,
} from '@/features/auth/types';
import { isAuthUser } from '@/features/auth/utils/auth-user';

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null;
}

function isNonEmptyString(value: unknown): value is string {
  return typeof value === 'string' && value.trim().length > 0;
}

export function isAuthResponse(value: unknown): value is AuthResponse {
  return isRecord(value) && isAuthUser(value.user);
}

export function isMfaChallengeResponse(value: unknown): value is MfaChallengeResponse {
  return (
    isRecord(value) &&
    value.mfa_required === true &&
    isNonEmptyString(value.challenge_token) &&
    typeof value.challenge_expires_in === 'number' &&
    value.challenge_expires_in > 0 &&
    isNonEmptyString(value.method)
  );
}

export function isLoginResult(value: unknown): value is LoginResult {
  return isAuthResponse(value) || isMfaChallengeResponse(value);
}

export function isLogoutResponse(value: unknown): value is LogoutResponse {
  return isRecord(value) && value.success === true;
}

export function isMfaStatusResponse(value: unknown): value is MfaStatusResponse {
  return (
    isRecord(value) &&
    typeof value.enabled === 'boolean' &&
    typeof value.method === 'string' &&
    typeof value.remaining_recovery_codes === 'number' &&
    value.remaining_recovery_codes >= 0 &&
    (value.enrolled_at === undefined || typeof value.enrolled_at === 'string')
  );
}

export function isMfaTotpEnrollResponse(value: unknown): value is MfaTotpEnrollResponse {
  return (
    isRecord(value) &&
    isNonEmptyString(value.secret) &&
    isNonEmptyString(value.otpauth_uri) &&
    isNonEmptyString(value.issuer) &&
    isNonEmptyString(value.account_name)
  );
}

export function isMfaTotpVerifyResponse(value: unknown): value is MfaTotpVerifyResponse {
  return (
    isRecord(value) &&
    value.enabled === true &&
    Array.isArray(value.recovery_codes) &&
    value.recovery_codes.every(code => isNonEmptyString(code))
  );
}

export function isMfaTotpDisableResponse(value: unknown): value is MfaTotpDisableResponse {
  return isRecord(value) && value.enabled === false;
}

function isTimestamp(value: unknown): value is string {
  return typeof value === 'string' && !Number.isNaN(Date.parse(value));
}

const accountSessionKinds: readonly unknown[] = ['browser', 'native', 'operator'];

export function isAccountSessionList(value: unknown): value is AccountSession[] {
  return (
    Array.isArray(value) &&
    value.every(
      item =>
        isRecord(item) &&
        isNonEmptyString(item.id) &&
        accountSessionKinds.includes(item.kind) &&
        typeof item.current === 'boolean' &&
        (item.device === null || typeof item.device === 'string') &&
        isTimestamp(item.created_at) &&
        isTimestamp(item.last_seen_at)
    )
  );
}

export function isRevokeOtherSessionsResponse(
  value: unknown
): value is RevokeOtherSessionsResponse {
  return isRecord(value) && Number.isSafeInteger(value.revoked_count);
}

export function isReauthenticationResponse(value: unknown): value is ReauthenticationResponse {
  return isRecord(value) && isTimestamp(value.authenticated_at) && isTimestamp(value.valid_until);
}

export function isPasskeyStatus(value: unknown): value is PasskeyStatus {
  return isRecord(value) && typeof value.enabled === 'boolean';
}

export function isPasskey(value: unknown): value is Passkey {
  return (
    isRecord(value) &&
    Number.isSafeInteger(value.id) &&
    isNonEmptyString(value.name) &&
    typeof value.synced === 'boolean' &&
    isTimestamp(value.created_at) &&
    (value.last_used_at === null || isTimestamp(value.last_used_at))
  );
}

export function isPasskeyList(value: unknown): value is Passkey[] {
  return Array.isArray(value) && value.every(isPasskey);
}

function isPasskeyCeremony(value: unknown): value is { public_key: Record<string, unknown> } {
  return (
    isRecord(value) &&
    isNonEmptyString(value.challenge_token) &&
    typeof value.expires_in === 'number' &&
    value.expires_in > 0 &&
    isRecord(value.public_key) &&
    isNonEmptyString(value.public_key.challenge)
  );
}

export function isPasskeyAssertionOptions(value: unknown): value is PasskeyAssertionOptions {
  return isPasskeyCeremony(value) && isNonEmptyString(value.public_key.rpId);
}

export function isPasskeyRegistrationOptions(value: unknown): value is PasskeyRegistrationOptions {
  return (
    isPasskeyCeremony(value) &&
    isRecord(value.public_key.rp) &&
    isRecord(value.public_key.user) &&
    isNonEmptyString(value.public_key.user.id) &&
    Array.isArray(value.public_key.pubKeyCredParams)
  );
}

const ssoProviderKinds: readonly unknown[] = ['google', 'github', 'microsoft', 'oidc'];

export function isConnectedIdentity(value: unknown): value is ConnectedIdentity {
  return (
    isRecord(value) &&
    Number.isSafeInteger(value.id) &&
    isNonEmptyString(value.provider) &&
    isNonEmptyString(value.provider_name) &&
    ssoProviderKinds.includes(value.provider_kind) &&
    typeof value.available === 'boolean' &&
    typeof value.label === 'string' &&
    isTimestamp(value.created_at) &&
    (value.last_used_at === null || isTimestamp(value.last_used_at))
  );
}

export function isConnectedIdentityList(value: unknown): value is ConnectedIdentity[] {
  return Array.isArray(value) && value.every(isConnectedIdentity);
}

export function isSsoProviderList(value: unknown): value is SsoProviderSummary[] {
  return (
    Array.isArray(value) &&
    value.every(
      item =>
        isRecord(item) &&
        isNonEmptyString(item.slug) &&
        isNonEmptyString(item.name) &&
        ssoProviderKinds.includes(item.kind)
    )
  );
}

export function isSsoOidcStartResponse(value: unknown): value is SsoOidcStartResponse {
  return (
    isRecord(value) &&
    typeof value.authorize_url === 'string' &&
    /^https?:\/\//.test(value.authorize_url)
  );
}

export function isUpstreamSsoStart(value: unknown): value is UpstreamSsoStart {
  return (
    isRecord(value) &&
    isSsoOidcStartResponse(value) &&
    isNonEmptyString(value.state) &&
    isNonEmptyString(value.browser_token) &&
    typeof value.expires_in === 'number' &&
    value.expires_in >= 1
  );
}
