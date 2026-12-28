# Authentication Sessions

The default `user` starter owns browser-user authentication for the Go API. Its HTTP contract is
[`../../packages/contracts/AUTHENTICATION.md`](../../packages/contracts/AUTHENTICATION.md); this document owns the API
implementation, operations, and replacement boundary.

## Credential Model

A successful login creates one authentication session and returns a 32-byte CSPRNG credential as
unpadded base64url. The plaintext exists only in the login response and caller custody. Persistence
stores its SHA-256 hash, a random non-semantic session ID, user ownership, absolute and idle expiry,
last activity, and terminal revocation metadata.

The credential is opaque. It contains no identity, organization, role, permission, or expiry claim.
Every protected request resolves current session and account state from persistence through
`domain.SessionAuthenticator`. API keys remain the machine-to-machine credential; do not use user
sessions as API key scopes or service credentials.

## Lifecycle

- Login creates a separate session without invalidating other devices.
- Authentication fails closed with `503 COMMON.SERVICE_UNAVAILABLE` when session state cannot be
  verified. Unknown, revoked, idle-expired, and absolute-expired credentials return
  `401 AUTH.UNAUTHORIZED`.
- A disabled account returns `403 AUTH.ACCOUNT_DISABLED` and revokes all current sessions. Account
  deletion also revokes sessions inside the account transaction.
- Password change and successful password reset update the password hash and revoke every existing
  session in the same database transaction, the presented one included: a password change is what a
  user does when an account may be compromised, and it leaves one simple rule. The caller signs in
  again. Checking the old password spends the sign-in failure budget of the account.
- `POST /v1/logout` revokes only the presented session before returning success.
- Activity extends idle expiry at the configured touch interval. This keeps authentication to one
  indexed read on every request while avoiding one write per request.

The session row deliberately stores no IP address, raw user agent, browser fingerprint, plaintext
credential, or provider payload. Downstream products may add reviewed device policy, but must define
retention, user visibility, proxy trust, and privacy ownership first.

`authentication_sessions.device` is the one device fact stored: a label of at most 40 characters such
as `Chrome · macOS`, chosen from the fixed list in `session_device.go` when the session signs in.
Versions and unknown values are never kept. Only the owner sees it, in their session list. It is
deleted with the row, so `AUTH_SESSION_RETENTION` bounds it. Browser sign-in goes through the Web
server, which forwards `User-Agent` for sign-in only.

## Own Sessions

`GET /v1/auth/sessions`, `DELETE /v1/auth/sessions/{session_id}`, and
`DELETE /v1/auth/sessions/others` let a user see and end their own sessions, operator console
sessions included. The public ID of a native session is its family ID, so it survives refreshes; the
others use the row ID. Every query is scoped to the signed-in user, and an unknown, ended, or foreign
ID is the same `404 COMMON.NOT_FOUND`.

Everything that ends sessions, and native refresh, first locks the owner's `users` row
(`lockUserSessions`). Without it, a refresh that inserts a successor row while the session is being
ended would leave that successor alive. Ending all others also re-checks the presented session under
the lock, so two sessions ending each other leave exactly one. Keep new revocation paths behind the
same lock. Open streams re-check their session through `domain.SessionVerifier`.

## Recent Authentication

`RequireRecentAuthentication()` guards a route whose effect outlives the session or locks the owner
out. It passes only when the session's `authenticated_at` is at most 15 minutes old, and is applied
after `auth`, so API keys never reach it.

| Guarded | Why |
|---|---|
| `DELETE /v1/users/account` | Irreversible |
| `POST /v1/api-keys` | A key outlives the session that made it |
| `POST /v1/auth/mfa/totp/disable` | Removes a protection |
| `POST /v1/auth/passkeys/registration/options` | A passkey outlives the session that added it |
| `DELETE /v1/auth/passkeys/{id}` | Removes a way to sign in |
| `POST /v1/auth/identities/authorizations` | A connected account outlives the session that added it |
| `DELETE /v1/auth/identities/{id}` | Removes a way to sign in |
| `DELETE /v1/auth/sessions/others` | A stolen session could lock the owner out of every device |

Ending a single session and revoking an API key are not guarded: they only take access away, and a
user who sees something suspicious must be able to act at once. Changing the password already
requires the old one.

`POST /v1/auth/reauthentication` checks the password and, while MFA is enabled, a TOTP or recovery
code, then renews `authenticated_at` for the presented session only.
`POST /v1/auth/reauthentication/passkey` does the same with a passkey. Native refresh never renews it.

- A wrong password, a wrong code, and an account without a usable password return the same
  `403 AUTH.INVALID_CREDENTIALS` after the same hash comparison. A missing code returns
  `403 AUTH.MFA_REQUIRED` before the password is examined.
- Attempts spend the account's sign-in failure budget and the login per-IP quota, so a stolen session
  gives no extra guesses. The cost is the one sign-in already has: someone who spends the budget
  holds the account at the limit until the window ends.
- Every outcome is audited as `reauthenticate`, without the password or code.
- Accounts created through SSO hold an unusable random password hash and are marked with
  `users.password_unusable`; the response does not reveal it. They cannot confirm with a password. They confirm with a passkey, or sign in again, which also
  counts as recent. Offer the latter in every client.

## Passkeys

`PasskeyService` implements the WebAuthn ceremonies over `github.com/go-webauthn/webauthn`, which
verifies challenge, origin, RP ID, user presence, user verification, and signature. The contract is in
[`../../packages/contracts/AUTHENTICATION.md`](../../packages/contracts/AUTHENTICATION.md#passkeys-webauthn).

### Configuration

```dotenv
AUTH_PASSKEY_RP_ID=example.com
AUTH_PASSKEY_RP_NAME=Example
AUTH_PASSKEY_ORIGINS=https://app.example.com
AUTH_PASSKEY_CHALLENGE_TTL=5m
AUTH_PASSKEY_MAX_PER_USER=10
```

An empty RP ID turns passkeys off. The RP ID is a domain without scheme or port; every origin must be
that domain or a subdomain of it, and `https` in production. A wildcard, a public suffix, or an origin
that does not match stops startup. **Choose the RP ID once:** passkeys are bound to it, so changing it
makes every registered passkey unusable. Use the registrable domain (`example.com`) if more than one
subdomain will sign users in, and only if you trust every host below it.

### Storage

| Table | Holds |
|---|---|
| `passkey_user_handles` | One random handle per user. The authenticator stores it, so it is neither the user ID nor the email |
| `passkey_credentials` | Credential ID, public key, sign count, transports, AAGUID, backup flags, name, and created and last-used times |
| `passkey_challenges` | Open ceremonies: a token hash, purpose, user and session binding, and expiry |

The attestation is not requested or stored: it would identify device models and no policy uses it. A
finished ceremony deletes its challenge; abandoned ones are removed by the same `auth-session:prune`
schedule as sessions, at most one batch per run, and are not part of the count it prints.

### Decisions

- A challenge is used up in its own committed transaction before the answer is verified, so a wrong
  answer cannot be retried and concurrent answers have one winner.
- Sign-in holds the owner's `users` row lock from the lookup until the session exists, like every path
  that ends sessions. A password reset, deletion, or disabling cannot be overtaken by a sign-in.
- There is no per-account failure budget: a signature cannot be guessed, and a budget would let anyone
  lock an owner out. The login per-IP quota still applies.
- WebAuthn leaves the reaction to a sign count that did not grow to the relying party and calls it a
  signal, not proof. FastBuild refuses that sign-in, keeps the stored count and the passkey, logs
  `user.passkey_clone_suspected`, and audits `reason=clone_suspected`. Zero after zero is normal for
  synced passkeys.
- Finishing a registration does not repeat the recent-authentication check: the challenge could only be
  started with one, and is bound to that session. A native refresh in between changes the session, so
  the user starts again.

| Event | Passkeys | Why |
|---|---|---|
| Password change | Kept | The owner proved the password; passkeys are not derived from it. The user removes unknown ones in the list |
| Password reset | Deleted, with open ceremonies | Recovery must remove what an intruder added |
| First SSO link, email never proven | Deleted, with the handle | Whoever registered the address first may have added them |
| Account disabled | Kept, but refused | Enabling the account restores them |
| Account deleted | Deleted, with the handle | |
| Last passkey deleted | Allowed if [another way in](#the-last-way-in) remains | |

Audit records use the target type `passkey` and the operations `passkey_register`, `passkey_rename`,
`passkey_delete`, `passkey_sign_in`, and `passkey_confirm`, without credential IDs or keys.

### Native Apps

Not implemented. `POST /v1/auth/native/passkeys/login` issues a native token pair, but only web
origins are accepted. A native app additionally needs:

- iOS and macOS: an `apple-app-site-association` file with `webcredentials` on the RP ID's domain and the
  associated-domains entitlement. The origin is `https://<RP ID>`, so list it in `AUTH_PASSKEY_ORIGINS`.
- Android: `/.well-known/assetlinks.json` with the signing certificate. The origin is
  `android:apk-key-hash:<hash>`, which startup validation rejects today; accept it as an exact value,
  never a pattern.

## Sign-In Providers

`SSOService` signs users in through Google, GitHub, Microsoft, and any OpenID Connect provider, and
connects those identities to existing accounts. The contract is in
[`../../packages/contracts/AUTHENTICATION.md`](../../packages/contracts/AUTHENTICATION.md#sign-in-providers).

### Setting Up A Provider

```dotenv
AUTH_SOCIAL_REDIRECT_URI=https://app.example.com/auth/sso/callback
AUTH_GOOGLE_CLIENT_ID=...
AUTH_GOOGLE_CLIENT_SECRET=...
```

1. Create a web client in the provider's console: a Google OAuth client, a GitHub OAuth app, or a
   Microsoft Entra app registration with the *Web* platform.
2. Register `AUTH_SOCIAL_REDIRECT_URI` there, character for character. The Web app serves
   `/auth/sso/callback`.
3. Set the client ID and secret, and for Microsoft optionally `AUTH_MICROSOFT_TENANT`, then restart.

A provider without a client ID is off. An ID without a secret, a missing redirect URI, a tenant that is
not `common`, `organizations`, `consumers`, or a GUID, or a slug in `AUTH_SSO_OIDC_PROVIDERS` that an
enabled built-in provider uses stops startup. A client secret expires at Microsoft; note its date.

| | Google | GitHub | Microsoft |
|---|---|---|---|
| Protocol | OpenID Connect | OAuth 2 and the REST API | OpenID Connect |
| Scopes | `openid email profile` | `user:email` | `openid email profile` |
| Subject | `sub` | Numeric user ID | `tid` and `oid` |
| Address counts as proven | `email_verified`, and `@gmail.com` or a Workspace (`hd`) account | Primary and verified | Never |

- **GitHub** has no ID token. The proof is that the code was redeemed with the client secret and this
  flow's PKCE verifier. The access token is used for two requests, then dropped; it is never stored or
  logged. The login name is a label only: it can be renamed and taken by someone else.
- **Microsoft** puts the tenant in the issuer. The API requires `iss` to be exactly the issuer of the
  token's own `tid`, `tid` to be allowed by the configured audience, and the signing key to be published
  for that issuer.
- Provider requests time out after `AUTH_SSO_OIDC_TIMEOUT`, read at most 1 MiB, and never follow a
  redirect while they carry a secret, code, or token.

### Who May Reach An Existing Account

An identity that is already linked signs in. Otherwise the address decides:

| Address from the provider | No account has it | An account has it |
|---|---|---|
| Proven | New account, address proven | Linked. If the account never proved the address, every earlier credential is discarded first |
| Not proven | New account, address not proven | `409 AUTH.SSO_LINK_REQUIRED`, nothing changes |
| Missing | `403 AUTH.SSO_EMAIL_REQUIRED` | |

A Microsoft tenant administrator can give a user any address, including someone else's. Treating it as
proven would hand over the account that uses it ("nOAuth"), so Microsoft never links by address. The
person signs in the usual way and connects the account in the settings. The answer names neither the
address nor an account.

A generic provider is trusted when it sends `email_verified: true`. Set `disable_email_linking` for one
whose users or administrators choose addresses freely; a generic entry for Microsoft Entra ID needs it if
the tenant emits that claim.

### Binding A Flow

`state` alone does not show that the browser finishing a flow started it: an attacker can send a victim
a callback link that signs them in to the attacker's account. Starting a flow therefore also returns a
`browser_token`. Its hash is stored with the state, and completing the flow needs both. The Web app keeps
the token in an HttpOnly cookie. A connect flow is also bound to the account and session, and neither kind
can finish the other. A refused callback does not spend the state.

`sso_oidc_states` holds open flows; `auth-session:prune` removes expired ones, one batch per run.

### The Last Way In

Disconnecting an identity and deleting a passkey are refused with `409 AUTH.LAST_SIGN_IN_METHOD` unless at
least one of these remains afterwards:

- a password the user knows (`users.password_unusable` is false);
- a password reset by email: mail is configured and the user has proven the address;
- a passkey, while passkeys are on;
- an identity whose provider is on.

The check runs after the removal in the same transaction, under the account's row lock, so two removals at
once cannot both succeed. An unproven address does not count, because it may be mistyped or belong to
someone else. Turning a provider or mail off is not checked: configure mail before you remove a provider.

### Decisions

| Event | Identities | Why |
|---|---|---|
| Password change | Kept | The owner proved the password |
| Password reset | Linked by a proven address: kept. Connected by hand, or created with an unproven address: deleted, with open flows | Recovery must remove what an intruder added |
| First link by a proven address, account address never proven | Others deleted | Whoever registered the address first may have added them |
| Account disabled | Kept, but refused | Enabling the account restores them |
| Account deleted | Deleted, with open flows | |
| Disconnected | Sessions stay | Sessions do not record which credential opened them |

- An account holds at most one connected identity per provider. An identity belongs to one account and
  never moves; its owner disconnects it first.
- A TOTP code is still asked for after a provider sign-in.
- Migrated identities count as linked by a proven address only if the account's address was proven.
  `password_unusable` is set for every account that had an identity and never finished a password reset.
  A user who does know their password clears it by changing the password.

Audit records use the target types `user` (`sso_link`, `sso_link_reset_unverified_credentials`) and
`identity` (`identity_connect`, `identity_disconnect`), without subjects or addresses.

## Policy And Cleanup

```dotenv
AUTH_SESSION_TTL=720h
AUTH_SESSION_IDLE_TIMEOUT=168h
AUTH_SESSION_TOUCH_INTERVAL=5m
AUTH_SESSION_RETENTION=720h
```

Run cleanup repeatedly from a scheduler or one-shot job:

```bash
/app/fastbuild auth-session:prune --batch=500
```

The command removes only revoked or expired rows beyond the configured retention cutoff, processes
at most 10,000 rows per invocation, and prints only a count. It never prints session IDs, token
hashes, users, or revocation details. Zero retention permits cleanup after a session becomes
terminal; it does not remove active sessions.

## Deployment And Upgrade

Apply `2026_04_27_000003_create_authentication_sessions_table` before deploying code that issues
opaque sessions. The table is additive, so the prior application can run during migration. The new
application intentionally rejects `JWT_SECRET` and `JWT_EXPIRE_DAYS` and does not accept previously
issued JWTs. Users sign in again after the upgrade.

Apply `2026_12_27_050000_add_device_to_authentication_sessions` before deploying the code that lists
sessions. It adds a nullable column; sessions that signed in earlier show no device.

Apply `2026_12_28_000000_create_passkey_tables` before deploying the code that uses it, also when
passkeys stay off: password reset, account deletion, SSO linking, and session cleanup touch the tables.

Apply `2026_12_28_010000_add_social_identity_columns` before deploying the code that uses it, also when
every provider stays off. It adds columns with defaults, so the prior application keeps running.

Rolling the application back does not make old JWTs recoverable. A rollback requires the prior
binary and its prior secret configuration; newly issued opaque credentials are unknown to that
binary. The additive session table may remain during an application rollback and should be dropped
only after the rollback window and retention decision are closed.

## Replacement Boundary

High-scale or identity-provider-backed products may replace `domain.SessionAuthenticator` and
`domain.AuthenticationSessionMaintainer` while preserving public error semantics and server-only
browser custody. A replacement must retain immediate revocation, current account-state checks,
bounded credentials, fail-closed availability behavior, and password-event invalidation. Do not
restore long-lived stateless user JWTs as an undocumented compatibility path.

## Verification

```bash
go test ./internal/modules/user ./database/migrations
go test -race ./internal/modules/user
go run ./cmd/fastbuild auth-session:prune --batch=1
```

Cross-boundary verification also runs the Web adapter tests listed in
[`../../apps/web/docs/AUTHENTICATION.md`](../../apps/web/docs/AUTHENTICATION.md).
