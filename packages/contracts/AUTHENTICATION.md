# Authentication Contracts

FastBuild currently ships two authentication boundaries. They share the global HTTP envelope and
`error_code` vocabulary, but their paths, credentials, user DTOs, and session ownership are not
interchangeable.

The Admin Console is a client of the browser auth contract only when a same-origin browser gateway or
explicit Go browser-session adapter implements that contract. Static JavaScript is not a third
credential authority.

## Browser Auth Contract

The Web feature service and development mock BFF use a browser-oriented, same-origin contract:

| Operation | Browser endpoint | Request | Successful `data` |
|---|---|---|---|
| Login | `POST /api/auth/login` | `{ email, password }` | `{ user: { id, email, name } }` |
| Register | `POST /api/auth/register` | `{ name, email, password }` | `{ user: { id, email, name } }` |
| Current session | `GET /api/auth/me` | none | `{ user: { id, email, name } }` |
| Logout | `POST /api/auth/logout` | none | `{ success: true }` |

The browser user view deliberately has no `role` or permission field. The optional permission
starter is organization-scoped and resolves current grants through its own context endpoint;
assigning `admin`, `member`, or global permissions to the auth user view would invent authorization
meaning that the Go API cannot prove.

The development implementation owns an HttpOnly signed mock cookie. The production adapter owns a
separate HttpOnly API-token cookie. Unsafe operations must reject cross-origin browser requests
before reading a body or mutating state.

## Go API User Starter Contract

The Go `user` starter exposes server-side authentication-session endpoints under `/v1`:

| Operation | API endpoint | Request | Successful `data` |
|---|---|---|---|
| Login | `POST /v1/login` | `{ username, password }` | `{ access_token, token_type: "Bearer", expires_in, user }` |
| Logout | `POST /v1/logout` | Bearer session token | `{ success: true }` |
| Register | `POST /v1/register` | `{ username, password, email, nickname?, phone? }` | API user |
| Request password reset | `POST /v1/password/reset` | `{ email }` | Generic message |
| Confirm password reset | `POST /v1/password/reset/confirm` | `{ token, new_password }` | Generic message |
| Profile | `GET /v1/users/profile` | Bearer token | API user |
| Update profile | `PUT /v1/users/profile` | `{ nickname?, avatar?, phone?, bio? }` | API user |
| Change password | `PUT /v1/users/password` | `{ old_password, new_password }` | `{ message }`; every session is revoked, including the presented one |
| Delete account | `DELETE /v1/users/account` | Bearer token with a [recent identity check](#recent-authentication) | No content (`204`) |
| List own sessions | `GET /v1/auth/sessions` | Bearer token | `[{ id, kind, current, device, created_at, last_seen_at }]` |
| End one own session | `DELETE /v1/auth/sessions/{session_id}` | Bearer token | No content (`204`) |
| End all other sessions | `DELETE /v1/auth/sessions/others` | Bearer token with a [recent identity check](#recent-authentication) | `{ revoked_count }` |
| Confirm identity | `POST /v1/auth/reauthentication` | `{ password, code? }` | `{ authenticated_at, valid_until }` |

`access_token` is an opaque, cryptographically random session credential. It is not a JWT and has
no client-readable claims. The API stores only its SHA-256 hash and resolves identity, account
status, revocation, absolute expiry, and idle expiry from current persistence on every protected
request. `expires_in` is the number of whole seconds remaining until the absolute session expiry;
the server remains authoritative if an idle timeout or security event ends the session earlier.

API keys remain the default machine-to-machine credential. Authentication sessions represent one
signed-in user session and must not be reused as API-key scope, organization role, or permission
evidence.

### Session Lifecycle

- A successful login creates one new session with at least 256 bits of CSPRNG entropy. Plaintext
  session credentials exist only in the login response and caller custody; persistence, logs,
  traces, audit metadata, and errors contain neither plaintext nor a reversible value.
- The default absolute lifetime is 30 days and the default idle timeout is 7 days. Activity is
  touched at a bounded interval so authentication adds one indexed read per request without adding
  one write per request. Both limits are enforced server-side.
- `POST /v1/logout` revokes the presented session before returning success. A revoked, expired, or
  unknown credential receives `401 AUTH.UNAUTHORIZED` on later requests.
- Password change, successful password reset, account disablement, and account deletion invalidate
  existing access. Password change and reset revoke every session for that user in the same
  database transaction as the password update.
- Disabled accounts receive `403 AUTH.ACCOUNT_DISABLED` even when their session has not otherwise
  expired. Session persistence failures fail closed as `503 COMMON.SERVICE_UNAVAILABLE` rather than
  accepting an unverifiable credential.
- Revoked and expired rows are retained for a bounded operational window and pruned by the shipped
  operator command. The session row deliberately stores no IP address, raw user agent, or provider
  payload. It stores one coarse device label, described below.

### Own Sessions

- The list holds the caller's active sessions only: `browser` (cookie custody in the Web server),
  `native` (a token family; its access token may have expired while it can still be refreshed), and
  `operator` (the operator console). The presented session is first, then the most recently used,
  at most 100.
- `id` is a non-secret name for the session. It stays the same when a native session is refreshed,
  as do `created_at` and `device`. Token hashes and internal row IDs are never returned.
- `device` is a label the API derives from `User-Agent` at sign-in, such as `Chrome · macOS`: browser
  family and platform from a fixed list, no versions, at most 40 characters, `null` when unknown.
  The raw header and the IP address are not stored. The label is a hint the client controls, not
  evidence, and is deleted with the session row after `AUTH_SESSION_RETENTION`.
- Ending a session is immediate: its access token, its refresh token, and a refresh in flight stop
  working, and its open event streams close at their next session check. An unknown, already ended,
  or foreign `id` returns the same `404 COMMON.NOT_FOUND`. Ending one session needs no identity
  check, so a user can end a suspicious one at once; ending all others does.
- If two sessions end all others at the same time, one succeeds and the other receives
  `401 AUTH.UNAUTHORIZED`.

### Recent Authentication

Deleting the account, creating an API key, disabling MFA, adding or deleting a passkey,
connecting or disconnecting a sign-in provider, and ending all other sessions need a session that signed in or confirmed its identity within the last 15 minutes. An older session
receives `403 AUTH.REAUTHENTICATION_REQUIRED`; the client confirms and repeats the request.

- `POST /v1/auth/reauthentication` checks the password and, while MFA is enabled, a TOTP or recovery
  code. It renews only the presented session. Refreshing a native session does not.
- A wrong password and a wrong code return the same `403 AUTH.INVALID_CREDENTIALS`. The status is
  `403`, not `401`, because the session is still valid and clients treat `401` as signed out. A
  missing code returns `403 AUTH.MFA_REQUIRED` before the password is examined.
- A [passkey](#passkeys-webauthn) confirms in place of the password and code.
- An account created through single sign-on has no usable password. Confirming with one always fails
  like a wrong password. Such a user confirms with a passkey, or signs in again, which also counts as
  recent; clients always offer the latter.
- Codes are single-use. After confirming with a TOTP code, disabling MFA needs the next code.
- API keys and refresh tokens cannot confirm and cannot reach the guarded operations.

Session policy is restart-scoped typed configuration:

```dotenv
AUTH_SESSION_TTL=720h
AUTH_SESSION_IDLE_TIMEOUT=168h
AUTH_SESSION_TOUCH_INTERVAL=5m
AUTH_SESSION_RETENTION=720h
```

`JWT_SECRET` and `JWT_EXPIRE_DAYS` no longer configure user authentication. This is an intentional
security-breaking migration: deploying the session migration invalidates previously issued
stateless JWTs, so existing users sign in again. FastBuild does not silently keep the old seven-day
unrevocable path beside the new authority.

The API user uses numeric identity and backend fields such as `username`, `nickname`, and
`status`. It does not directly emit the Web shell's `name` view.

A new `username` is 3-50 characters and must not contain `@`; registration rejects one that does
with `422 COMMON.VALIDATION_FAILED`. The login `username` field accepts a username or an email. A
value that contains `@` resolves to the account that owns that email before any account whose
legacy username equals it, so one account cannot capture another account's email sign-in.

### Public Failure Semantics

- Unknown identifiers, wrong passwords, and disabled accounts all return HTTP `401` with
  `AUTH.INVALID_CREDENTIALS`. The service performs a bcrypt comparison against a fixed dummy hash
  when no account exists, so the missing-account path does not skip the dominant password work.
- Password-reset requests return the same success body for known and unknown email addresses.
  The account lookup, token storage, and mail delivery run after the response on a bounded
  background task, so neither the body nor the response time depends on whether the account
  exists. Failures are logged internally. A delivery in flight when the process stops is lost;
  the user requests another reset.
- Registration currently preserves `USER.USERNAME_ALREADY_EXISTS` and
  `USER.EMAIL_ALREADY_EXISTS` for starter UX. This is a deliberate usability tradeoff: products
  with a stricter identity-enumeration threat model should replace those conflicts with one generic
  response or add an out-of-band registration flow.

### Abuse Protection

Production enables endpoint-specific authentication limits by default. Login and password-reset
flows use independent per-IP and normalized/hashed per-subject buckets; registration and reset
confirmation have their own route quotas.

The login subject budget counts failed sign-ins per account. It is keyed by the resolved account,
so the username and the email of one account share it, and by the normalized identifier when no
account matches, so unknown identifiers are throttled the same way. Each attempt takes one unit
before the password check and a correct password clears the account's budget, so a user signing in
normally never spends it. Once the budget is spent, even the right password returns `429` until
the window ends; this bounds online guessing at the cost of letting an attacker hold one known
account at the limit, which the per-IP quota and gateway controls must keep expensive. Confirming an identity and
the `old_password` check of a password change spend the same account budget, so holding a session
gives no extra guesses; confirming also shares the login per-IP quota. An auth limit always returns HTTP `429` with
`COMMON.RATE_LIMITED`, and does not reveal which bucket fired or expose quota counters.

IP identity is accepted from forwarding headers only when the direct upstream matches
`SERVER_TRUSTED_PROXIES`. The default trusts no proxies, so a client cannot rotate a spoofed
`X-Forwarded-For` value to evade quotas.

The built-in stores are bounded and process-local. Each auth rule retains at most
`AUTH_RATE_LIMIT_MAX_BUCKETS_PER_RULE` active identity buckets (default 10,000), then evicts the
least recently used bucket. Multi-replica production deployments must provide equivalent distributed
enforcement: `RATE_LIMIT_STORE=postgres` shares every auth quota across replicas through PostgreSQL,
or the gateway/WAF or an explicitly assembled shared limiter can enforce it. FastBuild does not ship
a built-in Redis rate-limit driver, and a shared implementation must not silently fall back to
independent per-process buckets. When the shared store fails, every policy keeps the canonical `429`
+ `COMMON.RATE_LIMITED` response shape for denials. These quotas are a starter baseline, not a substitute for MFA,
breached-credential checks, adaptive bot controls, or product-specific account recovery policy.

Reset delivery is deliberately not durable: a queue payload would store the plaintext token. At
most 32 deliveries run per process; requests beyond that are dropped and logged, well above what
the reset quotas admit.

## Production API Adapter

FastBuild ships a same-origin Web adapter with explicit route handlers for the Go `user` starter and
enabled optional starter features. Set browser requests to the same-origin `/api` route, enable the
adapter on the Web server, and configure its private Go API base URL:

```dotenv
NEXT_PUBLIC_API_URL=/api
API_ADAPTER_ENABLED=true
API_UPSTREAM_URL=http://api:8025/v1
API_UPSTREAM_TIMEOUT_MS=5000
API_UPSTREAM_MAX_RESPONSE_BYTES=1048576
API_CLIENT_IP_HEADER=x-real-ip
```

`API_UPSTREAM_URL` and `API_CLIENT_IP_HEADER` are server-only. The adapter calls only fixed paths
owned by checked-in Route Handlers; it is not an arbitrary proxy. Production startup rejects an
enabled adapter without a same-origin browser target, private upstream configuration, or an
explicit ingress-owned client-IP header. Upstream response bodies are rejected above
`API_UPSTREAM_MAX_RESPONSE_BYTES` before JSON parsing.

The former auth-only environment names remain accepted as deprecated aliases for one migration
window. Setting a canonical and deprecated name to different values fails startup. New deployments
and documentation must use the `API_*` names because the adapter now serves more than auth.

### Operation Mapping

| Browser operation | Adapter behavior |
|---|---|
| Login | Sends `{ username: email, password }` to `POST /v1/login`, validates the envelope/opaque credential/user, then sets the API session cookie. |
| Register | Sends a non-identifying generated username plus `{ email, nickname: name, password }` to `POST /v1/register`, then logs in by email and sets the cookie. |
| Current session | Reads the server-only opaque session cookie, sends `Authorization: Bearer ...` to `GET /v1/users/profile`, and maps the API user to `{ id, email, name }`. |
| Own sessions | `GET /api/auth/sessions`, `DELETE /api/auth/sessions/:id`, and `DELETE /api/auth/sessions/others` call the same `/v1` paths with the cookie credential. |
| Confirm identity | `POST /api/auth/reauthentication` sends `{ password, code? }` to `POST /v1/auth/reauthentication`; the cookie does not change. |
| Passkeys | `GET /api/auth/passkeys/status`, `POST /api/auth/passkeys/login/options`, `GET` and `POST /api/auth/passkeys`, `POST /api/auth/passkeys/registration/options`, `PATCH` and `DELETE /api/auth/passkeys/:id`, and `POST /api/auth/reauthentication/passkey` with `/options` call the same `/v1` paths. |
| Passkey sign-in | `POST /api/auth/passkeys/login` sends `{ challenge_token, credential }` to `POST /v1/auth/passkeys/login`, sets the API session cookie, and returns `{ user }` only. |
| Provider sign-in | `GET /api/auth/sso/providers` lists providers. `POST /api/auth/sso/oidc/start` sends `{ provider, return_url? }`, keeps `state` and `browser_token` in a short-lived HttpOnly cookie, and returns `{ authorize_url }` only. `POST /api/auth/sso/oidc/callback` sends `{ code, state }`, adds the rest from the cookie, and answers like login. |
| Connected accounts | `GET /api/auth/identities` and `DELETE /api/auth/identities/:id` call the same `/v1` paths. `POST /api/auth/identities/authorizations` and `POST /api/auth/identities` use the same cookie as provider sign-in. |
| Logout | Sends the opaque credential to `POST /v1/logout`, then expires the exact-scope cookie. An upstream `401` is idempotent success because the server session is already absent; an availability failure is reported while local credential custody is still removed. |

The generated username has the form `user_<random-id>` and exists only to satisfy the API starter's
current account model. Browser identity remains email-based. Registration accepts a 2-50 character
name, an email up to 100 characters, and an 8-50 character password so the adapter cannot accept a
payload that the Go DTO rejects.

Registration and automatic login are two upstream calls, not one transaction. If registration
succeeds and login then times out or becomes unavailable, the account remains created; the user can
recover through the normal login flow. Products requiring atomic account creation plus session
issuance should add that capability to the API contract instead of hiding compensation in Web.

### Session And Security Semantics

- Production stores the opaque bearer token in `__Host-fastbuild_auth`; non-production uses `fastbuild_auth`.
  The cookie is HttpOnly, `Secure` in production, `SameSite=Lax`, `Path=/`, has no `Domain`, and
  expires no later than the API-owned `expires_in` lifetime. Browser code never receives the token.
- The Web adapter validates only the bounded opaque credential shape and positive `expires_in`
  value before accepting login success. It does not decode identity or authorization claims from
  the credential; the Go API resolves current session and account state from persistence.
- Login, registration, and logout require exact same-origin browser mutations. The adapter forwards
  no incoming cookies, authorization headers, or arbitrary paths to Go. The allowed browser origin
  comes from validated `NEXT_PUBLIC_APP_URL`, not a proxy-normalized internal request URL.
- `API_CLIENT_IP_HEADER` names the ingress-owned header from which one validated IP is forwarded as
  `X-Forwarded-For`; missing, malformed, or comma-separated values are not forwarded. The Go API
  must trust only the Web adapter network through
  `SERVER_TRUSTED_PROXIES`; this preserves endpoint-specific source-IP and subject quotas without
  trusting a browser-supplied forwarding chain. Configure the ingress to overwrite a single-value
  header such as `X-Real-IP`; do not pass an appended forwarding chain into this setting.
- Sign-in operations and adding a passkey also forward `User-Agent`, bounded to 512 printable ASCII
  characters, so the API can derive the device label. No other operation forwards it.
- Canonical upstream status, `error_code`, field ownership, `request_id`, and rate-limit headers are
  preserved. Backend messages and field messages are replaced with adapter-owned generic text;
  `nickname` validation ownership maps to the browser `name` field and generated `username` errors
  are not exposed as user input.
- Every `/api/auth/*` success, validation failure, same-origin rejection, authentication failure,
  and backend-availability response sets `Cache-Control: private, no-store` and varies on `Cookie`.
  The shared response boundary merges existing `Vary`, request-ID, and rate-limit headers instead
  of replacing them. Authenticated browser responses must never rely on framework dynamism alone
  as a cache policy.
- Timeout, network, malformed-envelope, malformed-user, and malformed-token failures become
  `503 COMMON.TIMEOUT` or `503 COMMON.SERVICE_UNAVAILABLE`, never a false unauthenticated session.
- A missing, revoked, idle-expired, absolute-expired, or rejected token becomes
  `401 AUTH.UNAUTHORIZED`. A disabled API user becomes
  `403 AUTH.ACCOUNT_DISABLED`. Availability failures remain retryable and do not redirect to login.

## Admin Console Authentication Boundary

`apps/admin/` has no server runtime, private environment, or Route Handler. A protected production Admin Console
therefore requires a same-origin `/api` origin that implements the Browser Auth Contract while
keeping the opaque Go API session credential outside browser JavaScript.

The gateway or Go browser adapter owns:

- an HttpOnly, Secure, appropriately scoped browser cookie;
- exact Origin and CSRF enforcement for unsafe methods;
- fixed operation-to-upstream mappings rather than a caller-controlled proxy;
- bounded timeouts, request/response bodies, and safe header forwarding;
- canonical status, `error_code`, field ownership, and `request_id` mapping;
- logout/revocation behavior that removes both upstream and browser credential custody.

The Go `/v1/login` `access_token` must not be stored in `localStorage`, `sessionStorage`, IndexedDB,
Zustand persistence, TanStack Query persistence, a URL, or an analytics/logging surface. A
client-side route guard is UX only and does not replace API authorization.

The optional `operator` starter is the shipped Go browser adapter for platform operators: it issues
an HttpOnly `SameSite=Strict` cookie session with exact-Origin and CSRF enforcement. See
[`OPERATORS.md`](OPERATORS.md). Other Admin Console audiences still need their own reviewed
gateway.

## Native-Client Auth Contract

Native desktop and mobile clients (Electron, Tauri, React Native, Expo, iOS, Android) do not run
behind a same-origin browser cookie adapter and must not reuse long-lived single-token browser
sessions. Instead, the Go `user` starter exposes a dedicated native-client token-pair surface under
`/v1/auth/native/*` backed by the same revocable `authentication_sessions` persistence:

| Operation | API endpoint | Request | Successful `data` |
|---|---|---|---|
| Native login | `POST /v1/auth/native/login` | `{ username, password }` | `{ access_token, token_type: "Bearer", expires_in, refresh_token, refresh_expires_in, user }` |
| Refresh session | `POST /v1/auth/native/refresh` | `{ refresh_token }` | `{ access_token, token_type: "Bearer", expires_in, refresh_token, refresh_expires_in, user }` |
| Native logout | `POST /v1/auth/native/logout` | `{ refresh_token }` | `{ success: true }` |

### Native Token Lifecycle & Security Semantics

- **Short-lived access token**: `access_token` is an opaque 256-bit CSPRNG credential stored only by
  its SHA-256 hash. Its default lifetime is 15 minutes (`AUTH_NATIVE_ACCESS_TTL=15m`), bounded by
  the session family's remaining absolute lifetime. Native clients send it via
  `Authorization: Bearer <access_token>` to all protected `/v1/*` endpoints.
- **Single-use rotating refresh token**: `refresh_token` is a separate opaque 256-bit CSPRNG
  credential stored only by its SHA-256 hash (`refresh_token_hash`), never accepted as a Bearer
  access token. Its absolute ceiling is `AUTH_SESSION_TTL` (default 30 days). Every call to
  `POST /v1/auth/native/refresh` atomically revokes the presented refresh token (and its paired
  access token) and issues a brand-new `(access_token, refresh_token)` pair in the same session
  family.
- **Replay / reuse detection**: presenting an already-rotated refresh token immediately revokes
  every active session in that token family (`refresh_reuse`) and returns `401 AUTH.UNAUTHORIZED`,
  forcing the client to re-authenticate.
- **Revocation & account security events**: `POST /v1/auth/native/logout` revokes the entire token
  family idempotently (even if the short-lived `access_token` has already expired). Calling
  `POST /v1/logout` with a native Bearer `access_token` also revokes its family. Password change,
  password reset, account disablement, and account deletion revoke every native session and refresh
  token in the same transaction.
- **Client storage boundary**: native clients must keep `refresh_token` in OS-level secure storage
  (Keychain, Windows Credential Manager, Android Keystore, or `expo-secure-store`) and keep
  `access_token` in memory or secure storage. Browser apps (`apps/web`, `apps/admin`) must continue
  using the HttpOnly cookie Browser Auth Contract rather than `/v1/auth/native/*`.
- **Abuse protection**: `/v1/auth/native/login` shares the per-IP and per-account sign-in failure
  budgets with `/v1/login`. `/v1/auth/native/refresh` and `/v1/auth/native/logout` enforce per-IP
  rate limits, and refresh also enforces per-token-hash subject limits.

```dotenv
AUTH_NATIVE_ACCESS_TTL=15m
```

## Multi-Factor Authentication (TOTP + Recovery Codes)

The Go `user` starter provides RFC 6238 TOTP multi-factor authentication with one-time SHA-256-hashed recovery codes under `/v1/auth/mfa/*`:

| Operation | API endpoint | Auth | Request | Successful `data` |
|---|---|---|---|---|
| MFA status | `GET /v1/auth/mfa/status` | Bearer | none | `{ enabled, method, remaining_recovery_codes, enrolled_at? }` |
| Start TOTP enrollment | `POST /v1/auth/mfa/totp/enroll` | Bearer | none | `{ secret, otpauth_uri, issuer, account_name }` |
| Verify & activate TOTP | `POST /v1/auth/mfa/totp/verify` | Bearer | `{ code }` | `{ enabled: true, recovery_codes }` |
| Disable TOTP | `POST /v1/auth/mfa/totp/disable` | Bearer with a [recent identity check](#recent-authentication) | `{ code }` | `{ enabled: false }` |
| Verify login challenge | `POST /v1/auth/mfa/challenge/verify` | Public | `{ challenge_token, code }` | Session or native token pair |

### MFA Security Semantics

- **RFC 6238 TOTP**: 160-bit CSPRNG secret encoded as unpadded base32, HMAC-SHA1, 30-second time step, 6 digits, constant-time comparison across a ±1 step window. Replaying a code from the same or earlier time step is rejected via persisted `last_used_step`.
- **Encryption at rest**: Pending and active TOTP secrets are encrypted with AES-256-GCM using `AUTH_MFA_ENCRYPTION_KEY`. If `AUTH_MFA_ENCRYPTION_KEY` is unset, enrollment and verification fail closed with `503 COMMON.SERVICE_UNAVAILABLE`. The key is rotated without re-enrolling users by listing the old key in `AUTH_MFA_PREVIOUS_ENCRYPTION_KEYS`; a stored secret that no configured key decrypts fails closed with the same `503`. See `api/docs/KEY_ROTATION.md`.
- **One-time recovery codes**: Activating TOTP generates 8 single-use recovery codes returned once in plaintext and stored only as SHA-256 hashes. Each code is consumed atomically on use.
- **Challenge flow**: When an account with active MFA signs in via `POST /v1/login`, `POST /v1/auth/native/login`, or `POST /v1/auth/sso/oidc/callback`, the API creates a single-use, time-bounded `mfa_challenges` record (stored only by SHA-256 hash) and returns `{ mfa_required: true, challenge_token, challenge_expires_in, method: "totp" }`. Submitting `{ challenge_token, code }` to `POST /v1/auth/mfa/challenge/verify` atomically consumes the challenge and issues the appropriate revocable session (or native token pair if initiated from native login). Operator sign-in does not use a challenge: it takes the code in the sign-in request and answers `401 AUTH.MFA_REQUIRED` when it is missing; see [`OPERATORS.md`](OPERATORS.md).
- **Telemetry redaction**: Secrets, TOTP codes, recovery codes, and raw challenge tokens are never logged, traced, or recorded in audit metadata.

```dotenv
AUTH_MFA_ENCRYPTION_KEY=
AUTH_MFA_ISSUER=FastBuild
AUTH_MFA_CHALLENGE_TTL=5m
```

## Passkeys (WebAuthn)

A passkey signs a user in without an email, a password, or a code, and confirms their identity.
Passkeys are off until the API names a relying party:

| Operation | API endpoint | Auth | Request | Successful `data` |
|---|---|---|---|---|
| Are passkeys on | `GET /v1/auth/passkeys/status` | Public | none | `{ enabled }` |
| Start sign-in | `POST /v1/auth/passkeys/login/options` | Public | none | `{ challenge_token, expires_in, public_key }` |
| Sign in | `POST /v1/auth/passkeys/login` | Public | `{ challenge_token, credential }` | Same as login |
| Native sign-in | `POST /v1/auth/native/passkeys/login` | Public | `{ challenge_token, credential }` | Same as native login |
| List own passkeys | `GET /v1/auth/passkeys` | Bearer | none | `[{ id, name, synced, created_at, last_used_at }]` |
| Start registration | `POST /v1/auth/passkeys/registration/options` | Bearer with a [recent identity check](#recent-authentication) | none | `{ challenge_token, expires_in, public_key }` |
| Register | `POST /v1/auth/passkeys` | Bearer | `{ challenge_token, name?, credential }` | Passkey (`201`) |
| Rename | `PATCH /v1/auth/passkeys/{id}` | Bearer | `{ name }` | Passkey |
| Delete | `DELETE /v1/auth/passkeys/{id}` | Bearer with a [recent identity check](#recent-authentication) | none | No content (`204`) |
| Start confirming identity | `POST /v1/auth/reauthentication/passkey/options` | Bearer | none | `{ challenge_token, expires_in, public_key }` |
| Confirm identity | `POST /v1/auth/reauthentication/passkey` | Bearer | `{ challenge_token, credential }` | `{ authenticated_at, valid_until }` |

`public_key` is the WebAuthn options object in its JSON form: pass it to
`PublicKeyCredential.parseCreationOptionsFromJSON()` or `parseRequestOptionsFromJSON()`. `credential`
is what `toJSON()` returns for the browser's answer.

### Passkey Security Semantics

- **Multi-factor by itself.** The API requires user verification (fingerprint, face, or PIN) in every
  ceremony. A passkey is therefore something the user has plus something they are or know, so passkey
  sign-in never asks for a TOTP code, also when MFA is enabled.
- **One use per challenge.** A challenge is stored by the server, expires after
  `AUTH_PASSKEY_CHALLENGE_TTL`, and is bound to one purpose and, for registering and confirming, to the
  user and session that started. The first answer uses it up, accepted or not. An unknown, used,
  expired, or foreign one returns `400 AUTH.PASSKEY_CHALLENGE_INVALID`: start again.
- **No account enumeration.** Starting a sign-in takes no identifier and lists no credential. An
  unknown or deleted passkey, a failed proof, a suspected copy, and a disabled or deleted account all
  return the same `401 AUTH.INVALID_CREDENTIALS`; so does a wrong password. Confirming returns
  `403 AUTH.INVALID_CREDENTIALS`, because the session is still valid.
- **Suspected copies.** If an authenticator that counts its uses reports a count that did not grow, the
  sign-in or confirmation is refused, the event is logged and audited, and the passkey stays. Synced
  passkeys report zero every time and are not affected.
- **Limits.** Sign-in and confirmation share the login per-IP quota. A user holds at most
  `AUTH_PASSKEY_MAX_PER_USER` passkeys; more return `409 AUTH.PASSKEY_LIMIT_REACHED`. A credential that
  is already registered returns `409 AUTH.PASSKEY_ALREADY_REGISTERED`, and an answer that fails
  verification during registration `400 AUTH.PASSKEY_VERIFICATION_FAILED`.
- **Own passkeys only.** An unknown and a foreign id return the same `404 COMMON.NOT_FOUND`.
- **Deleting the last one** is allowed while the password, a connected identity, or a password reset to a
  proven address still signs the user in, and `409 AUTH.LAST_SIGN_IN_METHOD` otherwise. Clients warn before
  the last one is deleted.
- **When the account changes.** A password reset deletes all passkeys, because a reset recovers an
  account someone else may have entered. A password change keeps them. Disabling an account blocks them
  and enabling it restores them. Deleting the account, and the first single sign-on to an account whose
  email was never proven, delete them.
- **Off.** While passkeys are off, `status` answers `{ enabled: false }` and every other operation
  `404 AUTH.PASSKEYS_DISABLED`.
- Challenges, public keys, credential ids, and user handles are never logged or audited.

Native clients can use the same operations, but the API accepts web origins only. See
`api/docs/AUTHENTICATION.md` for what a native app additionally needs.

```dotenv
AUTH_PASSKEY_RP_ID=
AUTH_PASSKEY_RP_NAME=
AUTH_PASSKEY_ORIGINS=
AUTH_PASSKEY_CHALLENGE_TTL=5m
AUTH_PASSKEY_MAX_PER_USER=10
```

## Sign-In Providers

Users sign in with Google, GitHub, Microsoft, or a configured OpenID Connect provider, and connect these
identities to their account. Every provider is off by default.

| Operation | API endpoint | Auth | Request | Successful `data` |
|---|---|---|---|---|
| List enabled providers | `GET /v1/auth/sso/providers` | Public | none | `[{ slug, name, kind }]` |
| Start sign-in | `POST /v1/auth/sso/oidc/start` | Public | `{ provider, redirect_uri? }` | `{ authorize_url, state, browser_token, expires_in }` |
| Complete sign-in | `POST /v1/auth/sso/oidc/callback` | Public | `{ provider, code, state, browser_token }` | Session or MFA challenge |
| List own identities | `GET /v1/auth/identities` | Bearer | none | `[{ id, provider, provider_name, provider_kind, available, label, created_at, last_used_at }]` |
| Start connecting | `POST /v1/auth/identities/authorizations` | Bearer with a [recent identity check](#recent-authentication) | `{ provider, redirect_uri? }` | Same as start sign-in |
| Connect | `POST /v1/auth/identities` | Bearer | `{ provider, code, state, browser_token }` | Identity (`201`) |
| Disconnect | `DELETE /v1/auth/identities/{id}` | Bearer with a [recent identity check](#recent-authentication) | none | No content (`204`) |

`kind` is `google`, `github`, `microsoft`, or `oidc`. The same two sign-in endpoints serve GitHub, which
uses OAuth 2 instead of OpenID Connect.

### Provider Security Semantics

- **Bound to the browser.** The client keeps `browser_token` with the browser that started the flow, out of
  URLs and page scripts, and sends it to complete the flow. Without it, anyone could finish their own flow
  in someone else's browser and sign them in to a foreign account. The bundled Web app uses an HttpOnly
  cookie.
- **One use, one purpose.** `state` expires after `AUTH_SSO_OIDC_STATE_TTL` and is stored as a hash. A
  sign-in state cannot connect and a connect state cannot sign in; a connect state also works only for the
  account and session that started it. Any mismatch is `AUTH.SSO_STATE_INVALID` and leaves the state
  usable by its owner.
- **Verified identity.** The API uses PKCE `S256`, checks signature, issuer, audience, expiry, and nonce of
  an ID token, and for Microsoft the tenant. A failed check, a cancelled code, and an unreachable provider
  are all `AUTH.SSO_EXCHANGE_FAILED`. These two codes have status `401` for sign-in and `400` for
  connecting, where the session is still valid.
- **Existing accounts.** A linked identity always signs in to its account. A new identity links to the
  account with the same address only when the provider vouches for the address: Google for Gmail and
  Workspace, GitHub for the primary verified address, a configured provider with `email_verified`,
  Microsoft never. If the account's own address was never proven, it loses its password, sessions, MFA
  enrollment, passkeys, other identities, and API keys at that moment. Otherwise the answer is
  `409 AUTH.SSO_LINK_REQUIRED`, which names no address or account: sign in another way and connect.
- **New accounts** need an address; without one the answer is `403 AUTH.SSO_EMAIL_REQUIRED`.
- **Connecting** ignores the address. An identity of another account is `409 AUTH.IDENTITY_ALREADY_LINKED`,
  a second identity of one provider `409 AUTH.IDENTITY_PROVIDER_CONNECTED`. Connecting the same identity
  again changes nothing.
- **Disconnecting**, like deleting a passkey, is `409 AUTH.LAST_SIGN_IN_METHOD` when it would leave no
  usable password, passkey, identity, or password reset to a proven address.
- **Own identities only.** An unknown and a foreign id return the same `404 COMMON.NOT_FOUND`. `label` is a
  masked address or a public user name.
- An unknown or disabled provider is `404 AUTH.SSO_PROVIDER_NOT_FOUND`, a disabled account
  `403 AUTH.ACCOUNT_DISABLED`. An account with MFA gets a challenge instead of a session. All of these
  operations except list and disconnect share the login per-IP quota.
- Client secrets, codes, tokens, subjects, and addresses are never returned, logged, or audited.

```dotenv
AUTH_SOCIAL_REDIRECT_URI=
AUTH_GOOGLE_CLIENT_ID=
AUTH_GOOGLE_CLIENT_SECRET=
AUTH_GITHUB_CLIENT_ID=
AUTH_GITHUB_CLIENT_SECRET=
AUTH_MICROSOFT_CLIENT_ID=
AUTH_MICROSOFT_CLIENT_SECRET=
AUTH_MICROSOFT_TENANT=
AUTH_SSO_OIDC_PROVIDERS=
AUTH_SSO_OIDC_STATE_TTL=10m
AUTH_SSO_OIDC_TIMEOUT=10s
```
