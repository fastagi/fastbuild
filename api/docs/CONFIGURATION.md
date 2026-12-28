# Configuration

FastBuild uses one typed configuration authority: [`internal/infra/config.Config`](../internal/infra/config/config.go).
Environment files are inputs to that startup snapshot; they are not a second configuration API.

The package is one authority split across files by role:

| File | Holds |
|---|---|
| `config.go` | `Config`, `Load`, and every environment read |
| `defaults.go` | Default values |
| `types.go` | The typed section structs |
| `validate.go` | Startup validation: server, queue, rate limits |
| `validate_mail.go` | Validation for the mail driver, brand, SMTP, and queue key |
| `validate_auth.go` | Validation for authentication, single sign-on, and operator sign-in |
| `social.go` | Built-in sign-in providers and their validation |
| `validate_services.go` | Validation for AI, object storage, assets, and webhooks |
| `starters.go` | Starter names |

Only `config.go` imports `pkg/env`; a guard enforces it. Add a setting by reading it in `Load`,
typing it in `types.go`, and validating it in the matching `validate*.go` file.

## Authority And Lifecycle

1. A process calls `config.Load()` during bootstrap.
2. `pkg/env` resolves process variables and optional environment files.
3. `config.Load()` converts those strings into typed fields and validates cross-field invariants.
4. Bootstrap gives that same `*config.Config` pointer to logging and the Wire dependency graph.
5. The snapshot remains fixed for the lifetime of that process.

New runtime code should receive `*config.Config` or a smaller capability-owned typed config through
dependency injection. `config.GlobalConfig` remains a read-only compatibility surface for existing
middleware and the welcome route; do not make new features depend on it.

`config.Use()` exists for tests and alternate bootstraps that already hold a fully constructed
configuration. `config.LoadFresh()` exists for tests and one-shot diagnostics. Neither function
rebuilds already constructed services.

`config.LoadAIConfig()` is the capability-scoped loader for `ai:chat`; it returns the same typed
`AIConfig` used by the full snapshot without requiring unrelated database or authentication-session settings. Runtime
packages still do not read environment variables directly. It also applies the same enablement,
endpoint, timeout, and byte-limit validation as the full application loader.

## Precedence

From highest to lowest:

1. Process environment variables supplied by the shell, container runtime, or orchestrator.
2. The file explicitly selected by process variable `FASTBUILD_ENV_FILE`.
3. `.env.<APP_ENV>.local`.
4. `.env.local`.
5. `.env.<APP_ENV>`.
6. `.env`.
7. Defaults in `config.Load()`.

An explicitly present process value, including an empty string, wins over every file value.
`FASTBUILD_IGNORE_ENV_FILES=true` in the process environment skips layers 2–6, so tools such as the
contract route check assemble the application from explicit values only.
`APP_ENV` file selection is resolved from the process environment first, then `FASTBUILD_ENV_FILE`, then
the base `.env`. `GO_ENV` and `GIN_MODE` are accepted as fallback inputs and normalized to the same
application environment. Environment-specific and local files cannot change the identity after file
selection, so the loaded file set and production defaults cannot disagree.

`LoadFresh()` removes values injected by the previous file snapshot before resolving the layers
again. If application or test code changed one of those values at runtime, the changed process value
is preserved as the new highest-priority input. Missing optional files are normal, while malformed
files and a missing explicitly selected `FASTBUILD_ENV_FILE` fail typed configuration loading.

`production`, `prod`, and `release` are equivalent production aliases. Without explicit overrides,
they disable application debug output and local file logging, select Gin release mode, emit JSON logs
to stdout, enable the scaffold rate-limit guardrails, and keep metrics disabled.

## Restart, Not Hot Reload

Configuration changes require a process restart. Watching `.env` and mutating a global key/value map
would leave database pools, HTTP servers, clients, middleware, and workers on different snapshots.
FastBuild therefore does not expose runtime configuration watching. `make air` rebuilds and restarts the
development process, which creates a complete new dependency graph.

## Database Runtime Policy

Database configuration is a strict subsection of the startup snapshot. PostgreSQL is the only
relational database compatibility target for runtime, migrations, repositories, and integration
tests. SQLite adapters and tests must remain absent. `DB_DRIVER` must be `postgres`, pool limits must
remain finite and internally coherent, and connection idle, lifetime, startup timeout, and
slow-query durations must be positive. Database durations prefer unit-bearing values such as `15m`
and `1h`; legacy integer seconds remain accepted for compatibility. Malformed values fail instead
of silently selecting defaults.

Production PostgreSQL requires `DB_SSLMODE=require`, `verify-ca`, or `verify-full`. The runtime
percent-encodes credentials into a URI, applies the pool policy before a single deadline-bound ping,
and closes a failed startup pool. Complete configuration, lifecycle, query-baseline, and benchmark
guidance lives in [`DATABASE.md`](DATABASE.md).

## Optional Starter Activation

`OPTIONAL_STARTERS` is a comma-separated, additive list of canonical starter names. The default is
empty; `audit`, `apikey`, and `user` remain active without being named. Available values are
`organization`, `permission`, `notification`, `asset`, `setting`, `usage`, `webhook`, and
`operator`; permission, setting, usage, and webhook explicitly depend on organization, while
notification, asset, and operator can be selected independently:

```dotenv
OPTIONAL_STARTERS=organization,permission
ORGANIZATION_INVITATION_TTL=168h
# or: OPTIONAL_STARTERS=notification
# or: OPTIONAL_STARTERS=asset
# or: OPTIONAL_STARTERS=organization,setting
# or: OPTIONAL_STARTERS=organization,usage
# or: OPTIONAL_STARTERS=organization,webhook
```

Selection is resolved through `internal/starter` from the same typed configuration snapshot used by
Wire. Unknown names, duplicates, non-lowercase names, default starter names, missing dependencies,
and dependency cycles fail before server startup or CLI database work. Dependency order is resolved
deterministically. HTTP routes, runtime hooks, migrations, and seeders consume the same selection;
do not maintain a second starter list in a command or deployment script.

The operator CLI reads the same catalog without initializing the database or HTTP application:

```bash
go run ./cmd/fastbuild starter:list
go run ./cmd/fastbuild starter:list --format=json
go run ./cmd/fastbuild starter:enable permission --dry-run
go run ./cmd/fastbuild starter:enable permission
go run ./cmd/fastbuild starter:check
go run ./cmd/fastbuild starter:disable organization --cascade
```

`starter:enable` adds transitive dependencies. `starter:disable` protects selected dependents unless
`--cascade` is explicit. Both commands support `--env-file`, write with an atomic same-directory
replacement, and refuse to modify `.env.example`. When the target `.env` does not exist, its sibling
`.env.example` is used as the initial template. The JSON catalog is schema-versioned for external
project tooling.

All API replicas, migration jobs, and seeder jobs for one environment must receive the same value.
Changing it requires a deployment and, when enabling a persistence-owning starter, its pre-deploy
migration. It is not a per-request flag and must not be toggled independently across replicas.

`ORGANIZATION_INVITATION_TTL` controls the lifetime of one-time invitation tokens and defaults to
`168h` (7 days). It must be positive when `organization` is selected. Invitation expiry is evaluated
against this immutable startup policy; changing the value affects newly created invitations only and
requires a process restart like every other configuration change.

## Authentication Session Policy

The default `user` starter issues opaque server-side authentication sessions. Policy is typed and
restart-scoped; no JWT signing key or browser-readable claim is involved:

| Variable | Default | Validation |
|---|---:|---|
| `AUTH_SESSION_TTL` | `720h` | Absolute lifetime, 15 minutes through 180 days |
| `AUTH_SESSION_IDLE_TIMEOUT` | `168h` | Inactivity lifetime, 5 minutes through the absolute TTL |
| `AUTH_SESSION_TOUCH_INTERVAL` | `5m` | Activity-write throttle, positive, no more than one hour or the idle timeout |
| `AUTH_SESSION_RETENTION` | `720h` | Terminal-row retention, zero through 365 days |

Passkeys are off until a relying party is configured. See
[`AUTHENTICATION.md`](AUTHENTICATION.md#passkeys):

| Variable | Default | Validation |
|---|---:|---|
| `AUTH_PASSKEY_RP_ID` | empty | Domain without scheme or port, not a public suffix; `localhost` outside production |
| `AUTH_PASSKEY_RP_NAME` | `APP_NAME` | Name shown by the browser |
| `AUTH_PASSKEY_ORIGINS` | empty | Required with an RP ID. Comma-separated exact origins on that domain, no wildcards, `https` in production |
| `AUTH_PASSKEY_CHALLENGE_TTL` | `5m` | 1 through 10 minutes |
| `AUTH_PASSKEY_MAX_PER_USER` | `10` | 1 through 50 |

Sign-in providers are off until configured. See
[`AUTHENTICATION.md`](AUTHENTICATION.md#sign-in-providers):

| Variable | Default | Validation |
|---|---:|---|
| `AUTH_SOCIAL_REDIRECT_URI` | empty | Required once a built-in provider is on. No query, fragment, or credentials; `https` in production |
| `AUTH_GOOGLE_CLIENT_ID`, `AUTH_GOOGLE_CLIENT_SECRET` | empty | Both or neither |
| `AUTH_GITHUB_CLIENT_ID`, `AUTH_GITHUB_CLIENT_SECRET` | empty | Both or neither |
| `AUTH_MICROSOFT_CLIENT_ID`, `AUTH_MICROSOFT_CLIENT_SECRET` | empty | Both or neither |
| `AUTH_MICROSOFT_TENANT` | `common` | `common`, `organizations`, `consumers`, or a tenant GUID; requires the Microsoft client |
| `AUTH_SSO_OIDC_PROVIDERS` | empty | JSON array of other OpenID Connect providers; a slug may not repeat or match an enabled built-in provider |
| `AUTH_SSO_OIDC_STATE_TTL` | `10m` | Lifetime of an open flow, for every provider |
| `AUTH_SSO_OIDC_TIMEOUT` | `10s` | Limit of one provider request, for every provider |

The API remains authoritative even when a browser cookie has a longer local lifetime: revocation,
idle expiry, account state, password security events, and persistence availability are checked on
every protected request. Run `fastbuild auth-session:prune --batch=500` as a bounded scheduled job.

`JWT_SECRET` and `JWT_EXPIRE_DAYS` are retired keys. A non-empty legacy value fails startup instead
of creating the false impression that stateless JWTs are still accepted. See
[`AUTHENTICATION.md`](AUTHENTICATION.md) for the breaking migration and rollback boundary.

## Rate-Limit Resource Policy

The production-default global and authentication limiters are process-local fixed-window stores.
`MIDDLEWARE_RATE_LIMIT_MAX_BUCKETS` caps active client-IP buckets for the global store;
`AUTH_RATE_LIMIT_MAX_BUCKETS_PER_RULE` caps each endpoint/dimension store. Both default to 10,000
and must be positive when their limiter is enabled. Reaching the cap evicts the least recently used
bucket, bounding memory while preserving hot abusive identities. With N replicas, process-local
stores admit up to N times every configured budget.

| Key | Default | Meaning |
|---|---|---|
| `RATE_LIMIT_STORE` | `memory` | `memory` keeps per-replica buckets; `postgres` shares one budget per key across replicas through the `rate_limit_buckets` table and requires `DB_ENABLED=true` plus migrations |
| `RATE_LIMIT_STORE_TIMEOUT` | `50ms` | Budget for one shared decision, greater than 0 and at most `1s`; checked only for `postgres` |
| `RATE_LIMIT_STORE_FAILURE` | `local` | Decision when PostgreSQL errors or times out: `local` enforces a process-local budget, `open` allows, `closed` denies with `429`; checked only for `postgres` |

The shared store costs one PostgreSQL round trip and one pooled connection per rate-limited request,
stores only SHA-256 key digests, and needs no cleanup job: each process deletes bounded batches of
expired rows opportunistically, and `fastbuild ratelimit:prune` does the same on demand. The
`MAX_BUCKETS` keys still bound the `local` fallback buckets. See
[`MIDDLEWARE.md`](MIDDLEWARE.md#shared-postgresql-store) for the algorithm, outage metrics, and why a
gateway/WAF remains the flood-protection layer.

There is no automatic Redis activation. The removed `REDIS_HOST`, `REDIS_PORT`, `REDIS_PASSWORD`,
and `REDIS_DB` keys had no assembled runtime consumer and therefore violated the typed configuration
authority. The generic Redis cache adapter remains available for explicit downstream composition;
it receives a borrowed client and typed adapter config directly, does not read environment variables,
and is documented in [`CACHE.md`](CACHE.md). It is not a rate-limit driver. Multi-replica rate
limiting uses `RATE_LIMIT_STORE=postgres` or the gateway/WAF.

## Platform Operator Configuration

Selecting `operator` requires `OPERATOR_ALLOWED_ORIGINS`: the exact Admin Console origins
(`scheme://host[:port]`, comma separated, no wildcards or paths, `https` in production). Unsafe
operator requests must carry one of these origins. `OPERATOR_SESSION_COOKIE_NAME` optionally renames
the session cookie; the default is `__Host-fastbuild_operator` in production and `fastbuild_operator` elsewhere,
and the `__Host-` prefix is rejected outside production because it requires a `Secure` cookie. See
[`../../packages/contracts/OPERATORS.md`](../../packages/contracts/OPERATORS.md).

## Outbound Webhook Configuration

Selecting `webhook` requires `WEBHOOK_ENCRYPTION_KEY` with at least 32 characters. It protects
endpoint signing secrets at rest and must be supplied from the deployment secret store. Keep the
same key available to HTTP replicas, workers, replay/prune jobs, and migration-safe rollback windows.
To change it, list the old key in `WEBHOOK_PREVIOUS_ENCRYPTION_KEYS` and follow
[KEY_ROTATION.md](KEY_ROTATION.md); replacing the key without that makes existing endpoints unreadable.
`AUTH_MFA_ENCRYPTION_KEY` and `AUTH_MFA_PREVIOUS_ENCRYPTION_KEYS` rotate the same way. A
previous-key list is comma-separated, holds at most 8 keys of at least 32 characters each, and is
rejected at startup when it has an empty or repeated entry or its current key is unset.

`WEBHOOK_REQUEST_TIMEOUT` bounds each receiver call and defaults to `15s` with a hard maximum of
`30s`. `WEBHOOK_MAX_RESPONSE_BYTES` bounds response draining and defaults to 65,536 bytes. Responses
are never persisted. `WEBHOOK_SECRET_OVERLAP` controls the previous-secret signing window and
defaults to `24h`; `WEBHOOK_EVENT_RETENTION` controls terminal replay history and defaults to `720h`
(30 days). Startup rejects values outside the documented safety bounds.

`WEBHOOK_ALLOW_INSECURE_HTTP` and `WEBHOOK_ALLOW_PRIVATE_TARGETS` exist only for local verification.
Production rejects either override. Local Compose enables them so its isolated verifier can dispatch
to the API container itself; downstream production deployments should also enforce outbound network
policy independently of application validation. See [`WEBHOOKS.md`](WEBHOOKS.md).

## AI Capability Configuration

`AI_ENABLED` defaults to `false`. Enabling it requires an explicit `AI_DEFAULT_MODEL` and the secret
for the selected registered provider; FastBuild intentionally does not choose a model whose behavior and
availability can change independently of the scaffold. `AI_DEFAULT_PROVIDER` is
`openai` or `anthropic` and requires `OPENAI_API_KEY` or `ANTHROPIC_API_KEY`. Setting both keys makes
both providers available. For each provider with a key, `OPENAI_BASE_URL` or `ANTHROPIC_BASE_URL` must
be an absolute HTTP(S) URL without credentials, query, or fragment, and production requires HTTPS.
`ANTHROPIC_BASE_URL` must not end in `/v1`, which the adapter adds. Startup errors name the key and
never its value.

`AI_FALLBACKS` is empty by default. It lists up to three comma-separated `provider/model` pairs that
are asked in order when the default provider and model are temporarily unavailable, for example
`anthropic/claude-opus-5-6`. The model is everything after the first slash. Each provider needs its API
key, and an entry may not repeat another or the default. `AI_FAILOVER_TIMEOUT` bounds the whole call:
`0`, the default, is twice `AI_REQUEST_TIMEOUT`; otherwise it must be at least `AI_REQUEST_TIMEOUT` and
no more than `30m`. See [Provider Failover](AI.md#provider-failover).

`AI_REQUEST_TIMEOUT` defaults to `120s` and bounds both a one-shot request and the complete lifetime
of a streaming session. `AI_MAX_INPUT_BYTES`, `AI_MAX_RESPONSE_BYTES`, and
`AI_MAX_STREAM_EVENT_BYTES` default to 1 MiB, 4 MiB, and 1 MiB respectively. Typed startup validation
keeps each value inside its documented hard range and ensures the stream-event cap cannot exceed the
response cap. See [`AI.md`](AI.md) for transport, privacy, error, retry, and product-boundary rules.

## Streaming Route Configuration

`MIDDLEWARE_STREAM_MAX_DURATION` defaults to `10m` and bounds a route declared with
`middleware.Streaming`, in place of `MIDDLEWARE_REQUEST_TIMEOUT` and `SERVER_WRITE_TIMEOUT`. Startup
validation accepts `1s` to `1h`; `0` selects the default, so a streaming route is never unbounded.
An AI stream also ends at `AI_REQUEST_TIMEOUT`, whichever comes first. See
[`MIDDLEWARE.md`](MIDDLEWARE.md#streaming-routes).

## Realtime Configuration

`REALTIME_DRIVER` selects how change hints reach event streams: `postgres` (default, all replicas),
`memory` (one process), or `disabled`. `REALTIME_LISTEN_DSN` is a secret `postgres://` URL, needed
only when `DB_HOST` is a transaction-mode pooler; production requires a TLS-requiring `sslmode` in
it. `REALTIME_MAX_STREAMS` (`1000`) and `REALTIME_MAX_STREAMS_PER_USER` (`10`) apply per API process,
and `REALTIME_SESSION_CHECK_INTERVAL` (`30s`) accepts `1s` to `5m`. See [`REALTIME.md`](REALTIME.md).

## Object Storage And Asset Configuration

`OBJECT_STORAGE_DRIVER` selects the provider-neutral object adapter. It defaults to `disabled`,
except that selecting `asset` outside production defaults it to `local`. A production process with
the asset starter fails validation unless the driver is explicitly `r2`; container-local storage is
never a production fallback.

The local driver uses `OBJECT_STORAGE_LOCAL_ROOT` and is intended for private development data only.
The R2 driver requires the all-or-none group `R2_ACCESS_KEY_ID`, `R2_SECRET_ACCESS_KEY`,
`R2_BUCKET`, `R2_REGION`, and `R2_ENDPOINT`. Production requires an HTTPS endpoint.
`OBJECT_STORAGE_REQUEST_TIMEOUT` bounds provider operations and defaults to `30s`.

The local asset adapter additionally requires a purpose-specific `ASSET_TRANSFER_SIGNING_KEY` of at
least 32 characters. R2 uses provider-owned presigning and does not consume that local key. Asset
policy is independently typed through `ASSET_MAX_BYTES`, `ASSET_UPLOAD_GRANT_TTL`,
`ASSET_DOWNLOAD_GRANT_TTL`, and `ASSET_PENDING_TTL`. Size and lifetime bounds fail startup rather
than weakening upload or cleanup behavior. See [`ASSETS.md`](ASSETS.md) for the storage boundary,
CORS/lifecycle deployment responsibilities, and privacy rules.

## Mail Configuration

`MAIL_DRIVER` selects `resend`, `smtp`, or `log`. Empty selects `resend` when `RESEND_API_KEY` is set
and disables mail otherwise. `MAIL_FROM` and the driver's own settings must be complete, or startup
fails instead of silently skipping delivery. `MAIL_REQUEST_TIMEOUT` is a duration such as `3s`; it
defaults to `10s`, must be positive, and bounds each delivery attempt.

In production, `MAIL_QUEUE_ENCRYPTION_KEY` (at least 32 characters) is required when mail is
configured and `QUEUE_DRIVER=postgres`. Production rejects `MAIL_DRIVER=log` and
`SMTP_ENCRYPTION=none`. See [`MAIL.md`](MAIL.md) for every key, templates, and delivery behavior.

## Secrets And Deployment

FastBuild does not serialize a configuration cache. A cache would duplicate database
credentials, provider keys, and other secrets on disk while bypassing the deployment platform's
secret lifecycle. Production images also do not contain `.env` or `.env.example`; inject required
values through the runtime or a mounted secret source.

Keep `.env.example` as the schema of available keys and safe local examples. It is not a claim that
every deployment must set every key. Required and conditional values belong in typed validation.

Local file logging is intentionally simple. Production should use structured stdout and let the
runtime platform own collection, retention, rotation, and compression; FastBuild does not advertise
in-process rotation or a storage sink that does not actually persist records.

## Adding A Key

1. Add the typed field to `Config` or the owning nested config.
2. Read it once in `config.Load()` with an explicit default.
3. Add validation for unsafe or contradictory combinations.
4. Document it in `.env.example` without a real secret.
5. Pass a smaller typed configuration into the owning capability when practical.
6. Add loading and validation tests, including production behavior when relevant.

Do not add dot-notation string accessors, parallel dynamic repositories, or package-specific calls to
`os.Getenv` for runtime settings.

## Doctor

Run the diagnostic from the API directory:

```bash
cd api && go run ./cmd/fastbuild doctor
```

Use `--env-example=/path/to/.env.example` for a downstream schema. Doctor rejects malformed or
duplicate declarations, runs the same typed configuration validation as bootstrap, and reports
security-sensitive combinations. Provider model IDs are treated as provider-owned opaque values;
FastBuild only checks whether the selected provider has a built-in adapter and its required connection
settings.

Doctor also runs the assembly validation described below and prints the same problem list `serve`
would print. It builds the application with the database disabled, so it stays read-only and needs
no database. `--format=json` writes one `fastbuild.doctor_report` document to stdout (`ok`, `checks`,
and `problems`, each problem with `code`, `owner`, `message`, and `hint`); the failure summary goes
to stderr and the exit status is non-zero when any check fails.

```bash
cd api && go run ./cmd/fastbuild doctor --format=json | jq '.problems'
```

## Assembly Validation

`fastbuild serve` and `cmd/server` validate how the application is assembled before running startup
migrations, starting the queue, or listening. Every problem is collected in one pass
(`bootstrap.AssembleHTTPRoutes`), printed together, and the process exits non-zero without serving.
`fastbuild doctor` and `route:list` use the same pass, so `make route-catalog-check` fails in CI on
the same problems. The pass needs neither the network nor the database and adds well under a
millisecond to startup (`go test ./internal/bootstrap -bench AssemblyValidation`).

Each problem carries a stable `code`, the `owner` (a starter name or `core`), a message, and a fix
hint:

| Code | Meaning |
|---|---|
| `route.duplicate` | The same method and path is registered twice. |
| `route.ambiguous` | Two routes differ only by a parameter name. |
| `route.conflict` | The HTTP engine rejected the path, such as a wildcard or core-route collision. |
| `route.duplicate_name` | Two routes share one route name. |
| `middleware.unregistered` | A route group applies a named middleware no active starter registered. |
| `middleware.duplicate` | Two registrations claim one middleware name. |
| `error.code_unknown` | An error mapping uses a code in a domain-owned namespace (`USER.*`, `AUTH.*`, ...) that `internal/domain/error_codes.go` does not declare. |
| `error.code_duplicate` | Two constants in `internal/domain/error_codes.go` share one code. |
| `error.code_malformed` | A mapped code is not UPPERCASE dotted segments. |
| `error.status_invalid` | An error mapping uses a status outside 4xx/5xx. |
| `error.mapping_conflict` | One error is mapped to two different responses. |
| `permission.key_unknown` | A route guard requires a permission key absent from the catalog. |
| `permission.declaration_invalid` | A route declares a required permission that cannot be enforced: the key is not in the catalog, no enforcer is registered, the route lacks the middleware the enforcer needs, or it is registered with `Match` or `Any`. |
| `starter.asset_unknown` | A starter lists a migration or seeder that is not registered. |
| `starter.asset_duplicate_owner` | Two owners list the same migration or seeder. |
| `starter.asset_unowned` | A registered migration or seeder has no owner and would never run. |
| `starter.selection_invalid` | Doctor only: the starter selection or dependency graph is invalid. |
| `assembly.unavailable` | Doctor only: the dependency graph could not be built for validation. |

Starter selection, dependency, and manifest errors that prevent the dependency graph from being
built still stop startup at the first error, before this pass can run.

A module adds its own checks by implementing `assembly.PreflightModule`. A starter or plugin may
keep codes for a namespace of its own (for example `TAG.*`) as constants in its module; codes in a
namespace the domain catalog already uses must be declared there. A new code in
`internal/domain/error_codes.go` must also be added to `domain.ErrorCodes()`; a unit test enforces
this.

## Verification

```bash
go test ./pkg/env -run '^TestEnv_'
go test ./internal/infra/config ./internal/infra/email ./internal/infra/storage ./internal/infra/console/commands
go test -race ./pkg/env ./internal/infra/config ./internal/infra/email ./internal/infra/storage ./internal/infra/console/commands
```
