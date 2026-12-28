import request from '@/http';
import type {
  AccountSession,
  AuthResponse,
  ConnectedIdentity,
  LoginRequest,
  LoginResult,
  LogoutResponse,
  MfaChallengeVerifyRequest,
  MfaCodeRequest,
  MfaStatusResponse,
  MfaTotpDisableResponse,
  MfaTotpEnrollResponse,
  MfaTotpVerifyResponse,
  Passkey,
  PasskeyAssertion,
  PasskeyAssertionOptions,
  PasskeyRegistration,
  PasskeyRegistrationOptions,
  PasskeyStatus,
  ReauthenticationRequest,
  ReauthenticationResponse,
  RegisterRequest,
  RevokeOtherSessionsResponse,
  SsoOidcCallbackRequest,
  SsoOidcStartRequest,
  SsoOidcStartResponse,
  SsoProviderSummary,
} from '@/features/auth/types';
import {
  isAccountSessionList,
  isAuthResponse,
  isConnectedIdentity,
  isConnectedIdentityList,
  isLoginResult,
  isLogoutResponse,
  isMfaStatusResponse,
  isMfaTotpDisableResponse,
  isMfaTotpEnrollResponse,
  isMfaTotpVerifyResponse,
  isPasskey,
  isPasskeyAssertionOptions,
  isPasskeyList,
  isPasskeyRegistrationOptions,
  isPasskeyStatus,
  isReauthenticationResponse,
  isRevokeOtherSessionsResponse,
  isSsoOidcStartResponse,
  isSsoProviderList,
} from '@/features/auth/utils/auth-response';
import { ClientErrorCode } from '@/http/codes';
import { ApiError } from '@/http/request';

async function validateResponse<T>(
  requestPromise: Promise<unknown>,
  isValid: (value: unknown) => value is T,
  contractName: string
): Promise<T> {
  const response = await requestPromise;

  if (!isValid(response)) {
    throw new ApiError(`Invalid ${contractName} response`, ClientErrorCode.INVALID_RESPONSE);
  }

  return response;
}

export const authService = {
  login: (data: LoginRequest) =>
    validateResponse<LoginResult>(
      request.post<unknown, LoginRequest>('/auth/login', data),
      isLoginResult,
      'login'
    ),

  register: (data: RegisterRequest) =>
    validateResponse<LoginResult>(
      request.post<unknown, RegisterRequest>('/auth/register', data),
      isLoginResult,
      'registration'
    ),

  me: () =>
    validateResponse<AuthResponse>(
      request.get<unknown>('/auth/me'),
      isAuthResponse,
      'current-session'
    ),

  logout: () =>
    validateResponse<LogoutResponse>(
      request.post<unknown, undefined>('/auth/logout'),
      isLogoutResponse,
      'logout'
    ),

  getMfaStatus: () =>
    validateResponse<MfaStatusResponse>(
      request.get<unknown>('/auth/mfa/status'),
      isMfaStatusResponse,
      'mfa-status'
    ),

  enrollMfaTotp: () =>
    validateResponse<MfaTotpEnrollResponse>(
      request.post<unknown, undefined>('/auth/mfa/totp/enroll'),
      isMfaTotpEnrollResponse,
      'mfa-totp-enroll'
    ),

  verifyMfaTotp: (data: MfaCodeRequest) =>
    validateResponse<MfaTotpVerifyResponse>(
      request.post<unknown, MfaCodeRequest>('/auth/mfa/totp/verify', data),
      isMfaTotpVerifyResponse,
      'mfa-totp-verify'
    ),

  disableMfaTotp: (data: MfaCodeRequest) =>
    validateResponse<MfaTotpDisableResponse>(
      request.post<unknown, MfaCodeRequest>('/auth/mfa/totp/disable', data),
      isMfaTotpDisableResponse,
      'mfa-totp-disable'
    ),

  verifyMfaChallenge: (data: MfaChallengeVerifyRequest) =>
    validateResponse<AuthResponse>(
      request.post<unknown, MfaChallengeVerifyRequest>('/auth/mfa/challenge/verify', data),
      isAuthResponse,
      'mfa-challenge-verify'
    ),

  listSessions: () =>
    validateResponse<AccountSession[]>(
      request.get<unknown>('/auth/sessions'),
      isAccountSessionList,
      'account-sessions'
    ),

  revokeSession: (sessionId: string) =>
    request.delete<void>(`/auth/sessions/${encodeURIComponent(sessionId)}`),

  revokeOtherSessions: () =>
    validateResponse<RevokeOtherSessionsResponse>(
      request.delete<unknown>('/auth/sessions/others'),
      isRevokeOtherSessionsResponse,
      'revoke-other-sessions'
    ),

  reauthenticate: (data: ReauthenticationRequest) =>
    validateResponse<ReauthenticationResponse>(
      request.post<unknown, ReauthenticationRequest>('/auth/reauthentication', data),
      isReauthenticationResponse,
      'reauthentication'
    ),

  getPasskeyStatus: () =>
    validateResponse<PasskeyStatus>(
      request.get<unknown>('/auth/passkeys/status'),
      isPasskeyStatus,
      'passkey-status'
    ),

  beginPasskeyLogin: () =>
    validateResponse<PasskeyAssertionOptions>(
      request.post<unknown, undefined>('/auth/passkeys/login/options'),
      isPasskeyAssertionOptions,
      'passkey-login-options'
    ),

  loginWithPasskey: (data: PasskeyAssertion) =>
    validateResponse<AuthResponse>(
      request.post<unknown, PasskeyAssertion>('/auth/passkeys/login', data),
      isAuthResponse,
      'passkey-login'
    ),

  listPasskeys: () =>
    validateResponse<Passkey[]>(request.get<unknown>('/auth/passkeys'), isPasskeyList, 'passkeys'),

  beginPasskeyRegistration: () =>
    validateResponse<PasskeyRegistrationOptions>(
      request.post<unknown, undefined>('/auth/passkeys/registration/options'),
      isPasskeyRegistrationOptions,
      'passkey-registration-options'
    ),

  createPasskey: (data: PasskeyRegistration) =>
    validateResponse<Passkey>(
      request.post<unknown, PasskeyRegistration>('/auth/passkeys', data),
      isPasskey,
      'passkey'
    ),

  renamePasskey: (id: number, name: string) =>
    validateResponse<Passkey>(
      request.patch<unknown, { name: string }>(`/auth/passkeys/${id}`, { name }),
      isPasskey,
      'passkey'
    ),

  deletePasskey: (id: number) => request.delete<void>(`/auth/passkeys/${id}`),

  beginPasskeyReauthentication: () =>
    validateResponse<PasskeyAssertionOptions>(
      request.post<unknown, undefined>('/auth/reauthentication/passkey/options'),
      isPasskeyAssertionOptions,
      'passkey-reauthentication-options'
    ),

  reauthenticateWithPasskey: (data: PasskeyAssertion) =>
    validateResponse<ReauthenticationResponse>(
      request.post<unknown, PasskeyAssertion>('/auth/reauthentication/passkey', data),
      isReauthenticationResponse,
      'reauthentication'
    ),

  listSsoProviders: () =>
    validateResponse<SsoProviderSummary[]>(
      request.get<unknown>('/auth/sso/providers'),
      isSsoProviderList,
      'sso-providers'
    ),

  startSsoOidc: (data: SsoOidcStartRequest) =>
    validateResponse<SsoOidcStartResponse>(
      request.post<unknown, SsoOidcStartRequest>('/auth/sso/oidc/start', data),
      isSsoOidcStartResponse,
      'sso-oidc-start'
    ),

  callbackSsoOidc: (data: SsoOidcCallbackRequest) =>
    validateResponse<LoginResult>(
      request.post<unknown, SsoOidcCallbackRequest>('/auth/sso/oidc/callback', data),
      isLoginResult,
      'sso-oidc-callback'
    ),

  listIdentities: () =>
    validateResponse<ConnectedIdentity[]>(
      request.get<unknown>('/auth/identities'),
      isConnectedIdentityList,
      'identity-list'
    ),

  startIdentityConnection: (provider: string) =>
    validateResponse<SsoOidcStartResponse>(
      request.post<unknown, SsoOidcStartRequest>('/auth/identities/authorizations', { provider }),
      isSsoOidcStartResponse,
      'identity-connection-start'
    ),

  connectIdentity: (data: SsoOidcCallbackRequest) =>
    validateResponse<ConnectedIdentity>(
      request.post<unknown, SsoOidcCallbackRequest>('/auth/identities', data),
      isConnectedIdentity,
      'identity'
    ),

  disconnectIdentity: (id: number) => request.delete<void>(`/auth/identities/${id}`),
};

export type AuthService = typeof authService;
