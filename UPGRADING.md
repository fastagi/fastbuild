# Upgrading FastBuild

This guide lists changes that a downstream fork must review when it pulls a newer FastBuild. Each entry
has an impact level:

- **High**: the fork fails to build, or behavior changes, until it acts.
- **Medium**: builds and runs, but a documented rule changed; code that follows the old rule should
  be updated.
- **Low**: cleanup that only matters if the fork used the affected code.

Newest changes come first. Merge the upstream branch, run `make check`, then work through the
entries in order.

## Unreleased — Shared token contract, locks, job batches, mail, realtime, key rotation, AI, feature flags, search

### High — Web legacy design tokens are renamed

Web, Admin, Desktop, and Desktop (Wails) now share `@fastbuild/tokens/tokens.css` (Soft Neutral
contract) and `@fastbuild/ui/theme.css` (the single Tailwind `@theme inline` mapping). Web's
`themes/primitives.css`, `light.css`, and `dark.css` and Admin's `src/styles/tokens.css` are
deleted; `apps/web/src/themes/index.css` keeps only the `web.theme` slot. Rename utilities (and
`var(--name)`) in fork code; the prefix (`bg-`, `text-`, `border-`, `ring-`, ...) stays:

| Old | New |
|---|---|
| `bg-canvas`, `surface-1` | `background` |
| `bg-surface`, `surface-2` | `card` |
| `bg-subtle`, `surface-3` | `sunken` |
| `text-main` | `foreground` |
| `text-subtle`, `text-muted` | `muted-foreground` |
| `text-on-brand` | `primary-foreground` |
| `border-main` | `border` |
| `border-subtle` | `stroke` |
| `border-strong` | `input` |
| `brand-panel`, `brand-panel-deep` | `primary` |
| `brand-panel-foreground` | `primary-foreground` |
| `brand-panel-action` | `secondary` |
| `brand-panel-action-foreground` | `secondary-foreground` |
| `error`, `error-subtle` | `danger`, `danger-subtle` |
| `highlight`, `highlight-subtle` | `brand`, `brand-subtle` |
| `primary-subtle` | `brand-subtle` |
| `primary-strong`, `primary-deeper` | `brand-strong` |
| `secondary-subtle` | `muted` |
| `secondary-deeper` | `border` |

The rename applies to the legacy `text-text-subtle` and `text-text-muted` utilities; the new
`text-subtle` utility (the `--subtle` token) is valid and is not flagged.

`text-success` and `text-warning` become `text-success-strong` and `text-warning-strong` so text
meets WCAG AA. `tools/guards/check-shared-tokens.py` (in `make governance`) fails on any legacy name.

### High — Custom themes must set the new tokens

A fork theme (or an older theme plugin) must set, in `:root` and `.dark`, every color and shadow
token defined on `:root` in `packages/tokens/css/tokens.css`, and every radius token in `:root`.
Font, ease, and motion tokens, and tokens whose value is a plain `var(--x)` alias such as
`--sidebar-primary`, are optional. Otherwise the app looks half-themed. The guard
(`check_theme_presets` in `tools/guards/check-shared-tokens.py`) enforces exactly this for plugin
presets. The groups, for illustration:

- Surfaces: `background`, `panel`, `card`, `sunken`, `surface`, `popover`, `muted`, `accent`,
  `secondary`, `primary`, `sidebar`, `material`, `material-strong`, `material-edge`,
  `material-shadow`.
- Text: `foreground`, `muted-foreground`, `subtle`, `card-foreground`, `popover-foreground`,
  `accent-foreground`, `secondary-foreground`, `primary-foreground`, `brand-foreground`,
  `destructive-foreground`, `sidebar-foreground`.
- Lines and focus: `border`, `stroke`, `hover`, `input`, `ring`, `sidebar-border`.
- Brand: `brand`, `brand-strong`, `brand-subtle`.
- Status: `success`, `success-strong`, `success-subtle`, `warning`, `warning-strong`,
  `warning-subtle`, `danger`, `danger-strong`, `danger-subtle`, `info`, `info-subtle`,
  `destructive`.
- Tones: `--tone-{gray,blue,green,amber,pink,violet,red}-bg` and `-fg`.
- Charts: `--chart-1` through `--chart-5` (utilities `bg-chart-1`, ...).
- Gradient and switch: `--primary-from`, `--primary-to`, `--primary-ring`, `--switch-off`.
- Radii (`:root` only): `--radius`, `--radius-panel`, `--radius-card`, `--radius-control`,
  `--radius-pill`.
- Shadows: `--shadow-card`, `--shadow-pop`, `--shadow-sheet`.

`theme-midnight`, `theme-enterprise`, and `theme-warm` are 0.2.0 (fastbuild 0.29.0); upgrade them.

`block-dashboard-stats`, `block-empty-state`, `block-onboarding-steps`, `block-pricing-table`, `block-settings-page`, and `knowledge-base` also moved to 0.2.0 (fastbuild 0.29.0) because their files use the new tokens; update installed copies with `plugin:update`.

### Medium — Admin uses `zod/mini`; Inter is self-hosted

Admin imports `zod/mini` instead of classic `zod` (a lint rule enforces it). Web and Admin add
`@fontsource-variable/inter` and import it in their entry; Desktop keeps the system font stack.

### Medium — `run-tiers.sh` moved; generic skills and the routing check are removed

`run-tiers.sh` is now `tools/dev/run-tiers.sh`; update CI steps and scripts that call
`.agents/skills/core/verification-before-completion/scripts/run-tiers.sh`. Make targets are
unchanged, except that `make skill-routing-check` no longer exists.

Twelve generic skills are deleted because agents already cover them: `code-review`,
`grill-before-build`, `log-papercut`, `pr-description-writer`, `systematic-debugging`,
`tdd-regression`, `verification-before-completion`, `architecture-principles`, `testing-strategy`,
`accessibility-audit`, `frontend-design`, and `web-perf`. A fork that edited one keeps its copy by
moving it to `.agents/skills/org/`. `.agents/skills/evals/` and `check-skill-routing.py` are gone;
delete fork routing cases.

### High — Queued mail needs a key and a running worker

Applies when mail is configured and `QUEUE_DRIVER=postgres`. Password-reset, welcome, and invitation
mail now goes through the workflow queue instead of being sent by the API process.

- Set `MAIL_QUEUE_ENCRYPTION_KEY` (at least 32 characters, for example `openssl rand -hex 32`) to the
  same value on the API and every worker. **Production does not start without it.**
- Run `fastbuild work` or `workflow:work` with the same mail settings as the API. Without a worker
  this mail is not sent.
- Deploy workers before the API. An old worker does not know the mail job and marks it failed.
- `workflow:work` now wires the whole application, so it needs the API's full configuration.

The `sync` and `memory` queues still send during the call and need no key. Existing `MAIL_FROM`,
`RESEND_API_KEY`, and `MAIL_REQUEST_TIMEOUT` values keep working.

New optional keys: `MAIL_DRIVER`, `MAIL_REPLY_TO`, `MAIL_SUPPORT_ADDRESS`, `MAIL_BASE_URL` (defaults
to `APP_URL`), `MAIL_DEFAULT_LOCALE`, `SMTP_HOST`, `SMTP_PORT`, `SMTP_USERNAME`, `SMTP_PASSWORD`, and
`SMTP_ENCRYPTION`. Messages show `APP_NAME` as the product name; check that it is the name customers
know. See `api/docs/MAIL.md`.

### High — The Go mail API changed

Only code that calls `email.Service` directly, or implements a mail interface, must change.

| Before | After |
|---|---|
| `SendEmail(ctx, to, subject, html)` | `Enqueue(ctx, mail.Message{...})`, or `SendTemplate` with a module-owned template |
| `SendEmailIdempotent(ctx, to, subject, html, key)` | `Deliver(ctx, mail.Message{..., IdempotencyKey: key})` |
| `SendPasswordResetEmail`, `SendWelcomeEmail` | Owned by the `user` starter; edit `internal/modules/user/mail_*.tmpl` |

- `organization.InvitationMailer.SendInvitation` also returns an `email.Disposition`.
- `ProviderError` has a `Temporary` field. Use it instead of comparing status codes: a 5xx is
  temporary over HTTP and permanent over SMTP.
- `testing.FakeMailer` has the same new methods. Read template inputs from `SentMail.Data` instead of
  `Token` and `Username`.

### Medium — Invitations can report `queued`

`email_send_status` has a new value, `queued`. A client that validates the enum strictly must accept
it; the FastBuild Web app does. Deploy Web before the API.

### Medium — Schedules need the `locks` table

Built-in schedules now hold a lease in the new `locks` table instead of a PostgreSQL session
advisory lock. Run migrations before starting `work` or `workflow:schedule:work`; without the
table every scheduled run fails and logs `schedule.run_failed`.

- `schedules.NewPostgresAdvisoryLocker` and `schedules.AdvisoryLockKey` are removed. Use
  `schedules.NewPostgresLeaseLocker`, or the lock capability directly (`api/docs/LOCK.md`).
- A worker that dies mid-run now blocks that schedule on other replicas for up to one minute.
- Workers no longer need a direct or session-mode connection.
- The old and the new lock do not exclude each other. During a rolling deploy a schedule can run
  once on an old worker and once on a new one in the same minute. Every built-in schedule is
  idempotent and bounded; stop old workers first if a custom schedule is not.

### Medium — The queue writes new `workflow_tasks` columns

Migration `2026_12_26_010000_add_workflow_task_debounce` adds two nullable columns and a partial
unique index to `workflow_tasks`. The new API and workers write those columns on every claim, so
run migrations before deploying them. A custom queue driver may add `PushTaskDebounced`; without
it a debounced job is dispatched normally.

### Medium — Every queue claim reads the batch and pause tables

Migrations `2026_12_27_030000_create_workflow_batches_table` and
`2026_12_27_040000_create_workflow_queue_pauses_table` add `workflow_batches`,
`workflow_queue_pauses`, two nullable columns, and a partial index on `workflow_tasks`. With
`QUEUE_DRIVER=postgres`, run them before deploying the new workers: without the tables every claim
fails and no job runs. The old release keeps working on the migrated schema.

While workers of the old release still run next to new ones:

- **They ignore a pause.** Pause a queue only when all its workers run the new release, or stop the
  old ones first.
- **They run batch jobs without counting them.** A new worker counts such a job within about 15
  seconds of its end, so batches still finish and dispatch their completion job once. Jobs of a
  canceled batch that could not be skipped can still run on an old worker, and
  `workflow.CurrentBatch` is not available there. Avoid dispatching batches until the old workers are
  gone if a job adds jobs to its batch.
- Rolling back to the old release leaves unfinished batches unfinished until new workers run again.

A test that builds the queue schema with `AutoMigrate(&workflow.TaskPO{})` must add
`&workflow.BatchPO{}` and `&workflow.QueuePausePO{}`, or run the migrations. `queue.go` is split into
several files of the same package; a fork that edited it reapplies the change in the file that now
holds the declaration.

### Medium — AI stream consumers must handle the completion event

A chunk from `GenerateTextStream` with `Kind == StreamEventCompleted` ends the stream.
`response.incomplete` no longer sets `Err`; check `Completion.FinishReason != "completed"`. A
custom `StreamingProvider` must emit a terminal chunk.

`MIDDLEWARE_STREAM_MAX_DURATION` is optional. Raise reverse-proxy read timeouts on streaming
paths to at least that value.

### Medium — MFA and webhook secrets are stored in a new format

MFA secrets and webhook signing secrets written by this release start with `fbk1.<key id>.`, so
that their encryption key can be rotated (`api/docs/KEY_ROTATION.md`). No migration and no
configuration change is required: existing rows keep decrypting with the same
`AUTH_MFA_ENCRYPTION_KEY` and `WEBHOOK_ENCRYPTION_KEY`.

- An earlier release cannot read the new format. During a rolling deploy, an old process
  answers `503` for an MFA enrollment, and cannot deliver to a webhook endpoint, that a new process
  just wrote. Finish the rollout before relying on either, and before running
  `fastbuild keys:reencrypt`. After a rollback, secrets written since the upgrade stay
  unreadable until you roll forward again.
- Existing rows are not rewritten by the upgrade. `fastbuild keys:reencrypt` converts them; you
  only need it when you rotate a key.
- `config.WebhookConfig` now holds a slice and is no longer comparable with `==`. Use
  `reflect.DeepEqual` if a fork compared it.
- A fork that called `crypto.NewAESEncryptorFromString` for its own stored data is unaffected.
  Move it to `crypto.NewKeyRing` to get rotation; the key ring reads what the encryptor wrote.

### Low — AI refusals, failed responses, and new fields

- `GenerateText` returns `ai.ErrRefused` when an OpenAI model declines, where it returned
  `ai.ErrEmptyResponseText`. A response OpenAI marks as failed is now an `*ai.ProviderError`. A
  stream that ends in a refusal has the finish reason `refusal` instead of `completed`. The
  `ai:chat` command exits with an error on such a stream.
- `TextRequest`, `TextResponse`, `ToolRequest`, `ToolResponse`, and `ToolResult` have new fields. Keyed
  literals are unaffected.
- `AI_DEFAULT_PROVIDER=anthropic` now names a built-in provider. A fork that registers its own
  adapter under that name keeps using it, because `RegisterProvider` replaces the built-in one.
- With `ANTHROPIC_API_KEY` set and AI enabled, `ANTHROPIC_BASE_URL` is validated at startup.
- A custom `ToolProvider` must report `Usage` to be used with `RunTools`.
- `aitest` fills `Usage`, `FinishReason`, and the state of a tool turn when a test leaves them empty.

### Low — AI failover and prompt caching

Both are off until you use them, and requests that do not are sent exactly as before.

- New optional keys: `AI_FALLBACKS` and `AI_FAILOVER_TIMEOUT`. A fallback provider receives the same
  prompts as the default one; list only providers approved for that data. If a caller sets its own
  deadline, lower `AI_REQUEST_TIMEOUT` so that a hanging provider leaves time for the next.
- `ai.TokenUsage`, `TextRequest`, `TextResponse`, `ToolRequest`, `ToolResponse`, `StreamCompletion`,
  `LoopRequest`, `LoopResult`, `ProviderError`, and `Config` have new fields. Keyed literals are
  unaffected. A test that compares a whole `TokenUsage` or `StreamCompletion` may need the cached token
  counts or `Provider`.
- A custom provider fails over if it returns `*ai.ProviderError` with the status, or wraps
  `ai.ErrProviderUnreachable` for a failed connection. It must send `Cache.Context` as part of the prompt
  if callers use it.
- A tool turn that OpenAI marks as failed is now an `*ai.ProviderError` instead of
  `ErrInvalidProviderResponse`.
- Runs waiting for approval resume unchanged. Finish the rollout before enabling either feature for runs
  that need approval: an earlier release cannot verify the new fields of such a run.

### Medium — Notification centers hold an event stream

Applies when the `notification` starter is enabled. Clients that keep polling are unaffected.

- Each API process that serves streams opens one PostgreSQL connection beyond `DB_MAX_OPEN_CONNS`.
- **If `DB_HOST` is a transaction-mode pooler such as PgBouncer, set `REALTIME_LISTEN_DSN`** to the
  same database without the pooler. Otherwise streams answer `503` and the Web app keeps polling.
- Proxies must not buffer `/api/notification-events` or `/v1/notification-events`. See
  `api/docs/REALTIME.md` for nginx settings and sizing. `REALTIME_DRIVER=disabled` turns streams off.
- Two error codes, `NOTIFICATION.STREAM_LIMIT_REACHED` and `NOTIFICATION.STREAM_CAPACITY_REACHED`, were
  added to the OpenAPI `ErrorCode` enum and the client code maps.
- `NotificationPublisher.Publish` called inside `database.RunInTransaction` now joins that
  transaction. Code that relied on the notification surviving a rollback must publish after it.
- `notification.NewRepository` and `notification.NewHandler` take new arguments, and
  `app.Application` has a `Realtime` field. Run `make wire`.

### Low — The `feature` starter is opt-in

Enable it with `OPTIONAL_STARTERS=organization,feature` for the API, migration, and seeder
processes, then run migrations. Four `FEATURE.*` error codes were added to the OpenAPI `ErrorCode`
enum and to the Web and Admin `ApiErrorCode` maps. A fork that hard-codes the optional starter
list must add `feature`.

### Medium — Deleting an account needs a recent sign-in

`DELETE /v1/users/account` now answers `403 AUTH.REAUTHENTICATION_REQUIRED` unless the session
comes from a sign-in within the last 15 minutes. Clients that offer account deletion handle the
code by confirming the user's identity (see the next entry) or sending them through sign-in, then
repeating the request. Sessions issued before this
release have no recorded sign-in time and always get the code once. Run the migrations before
deploying the new API: it reads `authentication_sessions.authenticated_at`.

### Medium — API key creation and disabling MFA need a recent sign-in or confirmation

`POST /v1/api-keys` and `POST /v1/auth/mfa/totp/disable` now answer
`403 AUTH.REAUTHENTICATION_REQUIRED` unless the session signed in or confirmed its identity within the
last 15 minutes.

- Clients handle the code by calling `POST /v1/auth/reauthentication` with `{ password, code? }` and
  repeating the request. Always offer signing in again too: accounts created through single sign-on
  have no password to confirm. The shipped Web app does both. The Admin console shows its generic
  error when disabling MFA from an old session.
- A script that creates API keys with a long-lived session must sign in first.
- A refused confirmation is `403 AUTH.INVALID_CREDENTIALS`, not `401`. Do not treat it as signed out.
- Run the migrations before deploying the new API: it reads and writes
  `authentication_sessions.device`.
- `PUT /v1/users/password` can answer `429 COMMON.RATE_LIMITED` after repeated wrong old passwords,
  and those attempts count towards the account's sign-in limit.
- `user.NewHandler` takes a `ReauthenticationService` as its last argument. Run `make wire`.
- A gateway that replaces the Web adapter must forward the browser's `User-Agent` on sign-in for the
  session list to show a device.

### Medium — Passkeys add three tables and an `AUTH_PASSKEY_*` configuration

Run `2026_12_28_000000_create_passkey_tables` before deploying the new API, **also when passkeys stay
off**: password reset, account deletion, SSO linking, and session cleanup use the tables.

- Passkeys are off by default. To turn them on, set `AUTH_PASSKEY_RP_ID` and `AUTH_PASSKEY_ORIGINS`;
  `AUTH_PASSKEY_RP_NAME`, `AUTH_PASSKEY_CHALLENGE_TTL`, and `AUTH_PASSKEY_MAX_PER_USER` are optional.
  Choose the RP ID carefully: changing it later makes every registered passkey unusable.
- `api/.env.example` holds `localhost` values. Replace or empty them in an environment copied from it;
  production does not start with an `http` origin.
- Passkey sign-in does not ask for a TOTP code. Leave passkeys off if a policy demands TOTP itself.
- A password reset deletes the user's passkeys; a password change keeps them.
- `user.NewHandler` takes a `*PasskeyService` as its last argument. Run `make wire`.
- A test that builds the user schema with `AutoMigrate` and deletes accounts, resets passwords, or prunes
  sessions must add `PasskeyUserHandlePO`, `PasskeyCredentialPO`, and `PasskeyChallengePO`.
- A Web gateway that sets its own `Permissions-Policy` must not disable `publickey-credentials-get` or
  `publickey-credentials-create`.

### Medium — Single sign-on resets accounts whose email was never proven

When a person arrives through an identity provider that verified their address, and a local account
with that email exists but is not linked to that identity, the account keeps its credentials only
if its email was proven: `users.email_verified_at` is set by a completed password reset and by
provisioning from a provider that verified the address. The migration marks accounts with a
completed reset. Any other account gets an unusable password and loses its sessions, MFA
enrollment, other linked identities, reset tokens and API keys; the audit log records
`sso_link_reset_unverified_credentials`. Such users sign in through the provider, or set a new
password with a reset.

**Accounts linked before this release are not repaired.** If you ran single sign-on together with
open registration, an account in `user_identities` may still hold a password, sessions, MFA or API
keys set by whoever registered the address first. Review accounts that were registered with a
password before their first identity link (`users.created_at` well before
`user_identities.created_at`), and reset their credentials.

A starter that issues its own long-lived credentials registers a `user.CredentialRevoker` when it
activates, as the API key starter does. `apikey.NewHandler` and `user.NewSSOService` take the
`user.CredentialRevocationPolicy`; run `make wire` if you construct them yourself.

## v0.28.0 — IPv6 rate limits, AI embeddings and tools, patched dependencies

### Medium — Rate limits count an IPv6 `/64` as one client

The global limit, `ByRoute`, `ByAPIKey` without a key, and the per-IP authentication limits key on
`ratelimit.ClientNetwork(c)`: the address for IPv4, the enclosing `/64` for IPv6. IPv4 clients see
no change. IPv6 clients on one shared network, such as an office, now share one budget, as clients
behind one IPv4 address always have.

- A custom limit keyed by `c.ClientIP()` still counts every IPv6 address separately. Switch its
  key function to `ratelimit.ClientNetwork`.
- The default per-network login limit rises from 20 to 60 attempts per 5 minutes to allow for
  shared networks. A fork that sets `AUTH_RATE_LIMIT_LOGIN_IP_MAX` keeps its value. Review other
  per-network limits you sized for one device per address.

### Low — JSON request bodies may nest at most 64 levels

`BodyLimit` rejects a deeper JSON body with `400 COMMON.INVALID_INPUT`. An endpoint that accepts
arbitrarily nested documents must take them as a file upload or a non-JSON media type.

### Low — Projects choose a desktop client

`make init-project` takes `DESKTOP=electron|wails|none` and keeps only that client. Without it a
project gets Electron, as before. `project:upgrade` treats a project whose `.fastbuild-project.json`
has no `desktop` value as an Electron project, so it does not receive `apps/desktop-wails/`.

SQLite is still not allowed for API data. `tools/guards/check-database-boundary.py` now exempts
`apps/desktop-wails/`, which stores a user's local data.

### Low — `config.go` is split into files of the same package

`api/internal/infra/config/config.go` keeps `Config`, `Load`, and every environment read. Defaults
moved to `defaults.go`, section structs to `types.go`, and validation to `validate.go`,
`validate_auth.go`, and `validate_services.go`. No name, default, or behavior changed, and imports
of the package are unaffected.

A fork that edited `config.go` will see merge conflicts where its change touched a moved
declaration. Reapply the change in the file that now holds the declaration; settings added inside
`Load` merge as before. A fork guard that reads `config.go` for a declaration should read the
package directory instead, as `tools/guards/check-*-boundary.py` now do.

### Medium — Go 1.26.12 is the minimum toolchain

`api/go.mod` and `apps/desktop-wails/go.mod` declare `go 1.26.12`, and `api/Dockerfile` pins the
matching builder image by digest. Install Go 1.26.12 or newer, or let the Go toolchain download it.
A fork that pins its own builder image should move it to 1.26.12 and update the digest in
`tools/guards/check-container-supply-chain.py` and `api/scripts/verify-container.sh`. Admin and Web
also gain `semver` overrides and patched vite; take the `pnpm-workspace.yaml` lines and reinstall. Web
also moves axios to `^1.22.0` and overrides `es-toolkit` and `parse5`.

## v0.27.2 — Patched `golang.org/x/net`

Use this release instead of v0.27.0 and v0.27.1, which were tagged but never published. Apply the
v0.27.1 and v0.27.0 entries below as well.

### Medium — Web and Admin images upgrade Alpine packages at build time

`apps/web/Dockerfile` and `apps/admin/Dockerfile` run `apk upgrade --no-cache` in the runtime stage,
and the Admin image installs Alpine's `nginx>=1.30.7-r0` over the nginx in its base image. The Node
base image is 22.23.5. A fork that edited either Dockerfile should take these lines; a fork that
builds without network access to the Alpine package mirror needs a mirror or its own patched base.

## v0.27.1 — Patched dependencies

### Medium — Go 1.26.11 is the minimum toolchain

`api/go.mod` declares `go 1.26.11`, and `api/Dockerfile` pins the matching builder image by digest.
Install Go 1.26.11 or newer, or let the Go toolchain download it. A fork that pins its own builder
image should move it to 1.26.11 and update the digest in
`tools/guards/check-container-supply-chain.py` and `api/scripts/verify-container.sh`.

### Low — New pnpm overrides

Each `pnpm-workspace.yaml` overrides `cross-spawn`, `minimatch`, `glob`, and `ws` to patched
versions. A fork that edited an overrides block should take these entries and regenerate its
lockfile with `pnpm install --lockfile-only`; `make dependency-scan` confirms the result.

## v0.27.0 — Layout, shared packages, MFA and SSO, durable workflows, and startup validation

### High — Web, Admin Console, and contracts moved under `apps/` and `packages/`

`web/`, `admin/`, and `contracts/` are now `apps/web/`, `apps/admin/`, and `packages/contracts/`.
`api/` stays at the repository root. Behavior is unchanged: the Go module path stays
`github.com/fastagi/fastbuild/api`, and each unit keeps its own lockfile and pnpm policies. A fork
adopts the layout before merging:

```bash
mkdir -p apps packages
git mv web apps/web
git mv admin apps/admin
git mv contracts packages/contracts
git commit -m "chore: move web, admin, and contracts under apps/ and packages/"
```

Then merge upstream so Git matches the renames, and update fork-only references the merge did not
touch: CI `working-directory`, path filters and cache paths, deploy scripts, editor settings, and
docs links. From `api/`, the contracts are `../packages/contracts/` and the apps are
`../apps/web/` and `../apps/admin/`; from an app, the contracts are `../../packages/contracts/` and
the API is `../../api/`.

`fastbuild project:upgrade` and `fastbuild plugin:add` look for `api/go.mod` and
`packages/contracts/openapi.yaml`, so run them only after the move. Registry plugin payloads keep
`files/api/...` and ship the rest under `files/apps/web/...`, `files/apps/admin/...`, and
`files/packages/contracts/...`; a project on an older release keeps reading the registry from its
own release tag and is unaffected until it upgrades.

### High — Web and Admin Console images need the `packages` build context

The build context is still the unit directory, but both Dockerfiles copy the shared packages from
a named context. Add `--build-context packages=../../packages` to every `docker buildx build`
(Compose: `additional_contexts`, as in `apps/web/docker-compose.yml`). The Web image runs from
`/app/apps/web`: move a Next.js cache mount to `/app/apps/web/.next/cache` and update any
hard-coded `server.js` path. A fork that adds a shared package to an app lists it in both
`pnpm-workspace.yaml` and the Dockerfile.

### High — Generated contract types moved to `@fastbuild/contract-types`

Replace imports of `@/http/generated/openapi` with `@fastbuild/contract-types/openapi`, in fork
features too. Each app needs `"@fastbuild/contract-types": "workspace:*"` and
`../../packages/contract-types` in its `pnpm-workspace.yaml`; run `pnpm install` in each app, then
`make sync`.

### High — Login can return an MFA challenge

A client that calls `POST /v1/login` directly must handle a `200` response with
`mfa_required: true` and no `access_token`, then post `{ challenge_token, code }` to
`POST /v1/auth/mfa/challenge/verify`. Nothing changes until a user enrolls, and enrollment needs
`AUTH_MFA_ENCRYPTION_KEY`.

Operator sign-in keeps its response shape. For an operator with TOTP enabled,
`POST /v1/operator/session` answers `401 AUTH.MFA_REQUIRED` until the request also carries `code`
(a TOTP or recovery code); a client must ask for the code and repeat the request with the same
credentials. The Admin Console already does this. See `packages/contracts/OPERATORS.md`.

### Medium — Three new migrations

Run migrations. `2026_11_24_000000_add_native_refresh_to_authentication_sessions` adds refresh
token columns, and `2026_11_24_010000_add_mfa_and_sso_tables` creates `user_mfa_methods`,
`user_mfa_recovery_codes`, `mfa_challenges`, `sso_oidc_states`, and `user_identities`; both belong
to the `user` starter. `2026_12_06_000000_create_workflow_runs_tables` creates the empty
`workflow_runs` and `workflow_run_steps` tables for every starter selection.

### Medium — New authentication configuration, all off or defaulted

| Variable | Default | Rule |
|---|---|---|
| `AUTH_NATIVE_ACCESS_TTL` | `15m` | 1m to 24h, at most `AUTH_SESSION_TTL` |
| `AUTH_MFA_ENCRYPTION_KEY` | empty (MFA unavailable) | at least 32 characters when set |
| `AUTH_MFA_ISSUER` | `APP_NAME`, else `FastBuild` | |
| `AUTH_MFA_CHALLENGE_TTL` | `5m` | 1m to 15m |
| `AUTH_SSO_OIDC_PROVIDERS` | empty (SSO off) | JSON array; `issuer` and `redirect_uri` are https in production |
| `AUTH_SSO_OIDC_STATE_TTL` | `10m` | 1m to 30m |
| `AUTH_SSO_OIDC_TIMEOUT` | `10s` | 1s to 30s |

An invalid value fails configuration validation at startup. See `api/.env.example` and
`packages/contracts/AUTHENTICATION.md`.

### Medium — `user` and application wiring changed

`user.ProvideService` takes a trailing `MFAService`, `user.NewHandler` takes trailing
`MFAService, SSOService`, and `user.ProviderSet` has new providers. `app.Application` has a new
`Workflows` field (`*durable.Engine`, nil without a database). Run `cd api && make wire`;
hand-written wiring or test fakes of the authentication service must add `NativeLogin`,
`NativeRefresh`, and `NativeLogout`. `domain.CredentialSignIn.SignIn` takes a
`secondFactor` argument after the password and can return `domain.ErrMFARequired` or
`domain.ErrMFAInvalidCode`; a fork that calls or fakes it must pass the code through.

### Medium — Startup stops on an invalid assembly

`fastbuild serve` and `cmd/server` now validate routes, named middleware, error mappings, permission
keys, and starter-owned migrations and seeders before listening, and exit non-zero with every
problem listed. A fork that started with a duplicate route, an unknown middleware name, a
conflicting error mapping, or a route guard on a key outside the permission catalog must fix it;
run `fastbuild doctor` to see the list. `bootstrap.NewHttpKernel` is now
`bootstrap.BuildHttpKernel`, which returns the problems, and `bootstrap.RegisterHTTPRoutes` is
`bootstrap.AssembleHTTPRoutes` (or `AssembleHTTPRouter` when the caller needs the router). See
`api/docs/CONFIGURATION.md#assembly-validation`.

### Medium — Async events and in-process jobs wait for the commit

Inside `database.RunInTransaction` or `RunInSavepoint`, the event bus starts async handlers and
`PublishAsync` deliveries, and the `sync` and `memory` queue drivers run a dispatched job, only
after the outermost commit; a rollback discards them. Code that relied on a handler or job running
before the transaction ended must do that work inline. Code that opens its own transaction with
`db.Transaction` and `database.ContextWithTransaction` is unchanged: its side effects still run
immediately. Move it to `database.RunInTransaction` to get the new behavior. See
`api/docs/DATABASE.md`.

### Medium — The scheduler now runs maintenance commands

With `SCHEDULER_ENABLED=true` (default `false`), `workflow:schedule:work` and `fastbuild work` run
`ratelimit:prune`, `auth-session:prune`, `workflow:prune`, `asset:prune`, `webhook:prune`, and
`usage:prune` for the starters and drivers in use; before this release the scheduler registered
nothing. A deployment that enables the scheduler and also keeps the maintenance CronJobs runs each
prune twice, which is harmless but redundant: drop one of the two. `audit:prune` is still manual.
`fastbuild work` is optional; `workflow:work`, `webhook:work`, and `notification:work` are
unchanged.

With a database, the scheduler also runs `workflow:runs:recover` every minute and
`workflow:runs:prune` hourly; both are single cheap statements while no durable workflow is in
use. See `api/docs/DURABLE_WORKFLOWS.md`.

### Medium — Radix is replaced by `@ui-sdk/react`

Fork components that import `@radix-ui/*` directly fail the guards, and those packages are no
longer installed. Use the `@/components/ui` wrappers or `@ui-sdk/react`. `Select` is a native
`<select>`: custom item content, and tests that open a Radix listbox, must change (see
`apps/admin/src/test/select.ts`).

### Medium — Scripts and guards moved to `tools/`

Root `scripts/` is removed. Update fork CI, hooks, and docs that call the old paths:
`scripts/dev.sh` is `tools/dev/dev.sh`; `container-security.sh`, `dependency-security.sh`, and
`validate-container-sbom.py` are under `tools/ci/`; `release-check.sh`, `verify-init-project.sh`,
and `verify-plugin.sh` are under `tools/scaffold/`. Guards moved from
`.agents/skills/fastbuild-framework-review/scripts/` to `tools/guards/` and `tools/scaffold/`.
Make target names are unchanged.

### Medium — Root skills moved into layers

`.agents/skills/<name>/` is now `.agents/skills/core/<name>/` or `.agents/skills/scaffold/<name>/`.
`run-tiers.sh` is at `.agents/skills/core/verification-before-completion/scripts/run-tiers.sh`;
update CI steps that call it. Move fork-owned skills to `.agents/skills/org/` or
`.agents/skills/domain/`, then run `cd api && go run ./cmd/fastbuild agent:sync`.

### Low — Route catalog is schema version 2 and the permission guard takes the catalog

`fastbuild route:list --format=json` reports `"schema_version": 2`, and a route object may carry an
optional `required_permission`. A consumer that validates the version 1 schema strictly must accept
the new version and field. `permission.NewGuard` takes the permission catalog as a second argument;
regenerate Wire output if your wiring constructs the guard. Routes may declare their key with
`RequirePermission(key)`; existing `guard.Require(key)` middleware keeps working.

### Low — Handlers may return a result or an error

`pkg/handler.Wrap` registers a `func(*gin.Context) (any, error)` handler and writes the shared
envelope for it. The permission starter's handlers use it with unchanged responses. Existing
`gin.HandlerFunc` handlers and the `pkg/handler` bind helpers are unchanged; nothing needs to move.

### Low — Feature tests can clone a migrated template

`CreatePostgresDatabase` is unchanged. A fork's own PostgreSQL tests may switch to
`CreatePostgresDatabaseFromTemplate` and call `RunWithPostgresCleanup` from `TestMain`; see
`api/docs/DATABASE.md`.

### Low — `make api-check` runs `wire-check` and `archlint`

A fork whose API code fails the `orgscope` or `ownedgo` analyzer now fails `make api-check`. Run
`cd api && make archlint` to see the findings.

### Low — CI triggers changed

`ci.yml` no longer runs on push to `main`. `e2e.yml` and `plugins.yml` run weekly and on demand;
`container.yml`, `web-container.yml`, `admin-container.yml`, and `perf.yml` run on demand only. A
fork whose branch protection requires those checks on pull requests must restore the triggers or
drop the requirement.

### Low — Desktop and mobile apps are optional

A fork that does not ship them may delete `apps/desktop` or `apps/mobile` together with its job
in `.github/workflows/ci.yml` and its `*-check` target in `Makefile`.

### Low — Maintainer documents moved to `docs/scaffold/`

Update links to `docs/ROADMAP.md`, `docs/VERSIONING.md`, `docs/BRANCHING_AND_RELEASES.md`, and
`docs/plans/`.

## v0.26.0 — Admin deployment, route boundaries, and observability

### Medium — Web devtools routes are off in production

`/styleguide` and `/i18n-test` now return 404 in production builds. A deployment that relied on
them sets `NEXT_PUBLIC_DEVTOOLS_ENABLED=true` at build time; development builds keep them on. A
fork that removed these routes can leave the flag unset.

### Low — Database metrics replace the unused connection gauges

With `METRICS_ENABLED=true`, `database.NewDB` installs the query metrics plugin and pool collector.
The never-recorded `SetDBConnections` gauges are removed; dashboards should read the new `db_*`
pool series in `api/docs/OBSERVABILITY.md`. Worker processes now export spans when tracing is
configured, so size the collector for them.

### Low — Admin list pages use `DataTable` and `Pagination`

`admin/src/components/layout/pager.tsx` and the `users.page`, `users.previous`, and `users.next`
keys are removed; use `@/components/ui/pagination` and the `common.*` keys. Custom list pages can
adopt `@/components/ui/data-table`.

### Low — Admin Console deployment and weekly CI

The Admin Console now ships `admin/Dockerfile` and `deploy/kubernetes/base/admin.yaml`; a fork that
hosts it elsewhere can ignore them, and one that deploys it sets `OPERATOR_ALLOWED_ORIGINS` as in
`admin/docs/DEPLOYMENT.md`. Scheduled workflows run weekly and draft pull requests skip CI; forks
that want nightly runs restore the `cron` lines.

## v0.25.0 — Plugin registry, lifecycle, and templates

### Scheduled — `plugin:list` becomes `command:list`

`plugin:list` lists external commands (`fastbuild-<name>` executables on `PATH`); the name now
belongs to registry plugins. Use `command:list`; the alias will be removed in a later minor release.

### Medium — New core migration for shared rate limiting

Run migrations: `2026_10_11_000000_create_rate_limit_buckets_table` creates an empty UNLOGGED table
for every starter selection. Nothing changes until `RATE_LIMIT_STORE=postgres` (which needs
`DB_ENABLED=true`); then size `DB_MAX_OPEN_CONNS` for one extra round trip per rate-limited request.
Code that calls `user.NewAuthAbuseGuard(cfg)` directly passes a `*ratelimit.Stores` (nil keeps the
process-local stores); regenerate Wire.

### Low — Slot markers in core files

`api/internal/infra/config/starters.go`, `api/internal/starter/defaults.go`, several Web files, and
both theme entry stylesheets now carry `fastbuild:slot` comments. Keep them: `plugin:add`,
`plugin:remove`, and `make:module` insert and remove lines there. If a merge drops one,
`plugin:slots` lists where it belongs.

### Low — Admin tokens moved to `tokens.css`

Custom Admin token edits in `admin/src/styles/globals.css` belong in
`admin/src/styles/tokens.css`, which `globals.css` imports before the `admin.theme` slot.

### Low — Plugin error codes live in their module

Error codes declared in `api/internal/modules/<name>/errors.go` count as API codes for the
error-contract check, and browser code lists no longer need codes owned by such modules. Add
`x-error-codes` to a contract fragment that introduces codes.

## v0.24.0 — Renamed to FastBuild; audit offset pages removed

### High — Luas is now FastBuild

The project moved to `fastagi/fastbuild` and every identifier changed with the name. GitHub
redirects the old repository URL, but code and configuration must use the new names:

| Area | Before | After |
|---|---|---|
| Go module | `github.com/zgiai/luas/api` | `github.com/fastagi/fastbuild/api` |
| CLI and image binary | `luas`, `/app/luas` | `fastbuild`, `/app/fastbuild` |
| Environment variable prefix | `LUAS_` (for example `LUAS_ENV_FILE`) | `FASTBUILD_` |
| Operator session cookie | `__Host-luas_operator` / `luas_operator` | `__Host-fastbuild_operator` / `fastbuild_operator` |
| New API key prefix | `luas_` | `fastbuild_` |
| Project marker | `.luas-project.json` | `.fastbuild-project.json` |
| Images and Kubernetes objects | `luas-api`, `luas-web`, `luas-*` | `fastbuild-api`, `fastbuild-web`, `fastbuild-*` |
| Default database and Compose project | `luas`, `luas-dev` | `fastbuild`, `fastbuild-dev` |
| Packages | `luas-web`, `luas-admin`, `@luas/contracts` | `fastbuild-web`, `fastbuild-admin`, `@fastbuild/contracts` |

A fork updates its Go imports (`go mod edit -module` plus a replace of the import prefix), renames
`LUAS_*` variables in every environment, and rebuilds its images. Operators sign in again because
the cookie name changed. Existing API keys keep working: lookup uses the key hash, and only keys
issued from now on carry the `fastbuild_` prefix. A local `make dev` stack starts with a fresh
database because the Compose project name changed; `make dev-reset` under the old checkout removes
the old one.


### High — Audit history endpoints return keyset pages only

As scheduled in v0.23.0, `GET /v1/audit-logs` and `GET /v1/operator/audit-logs` no longer accept
`page`; a request with it returns `400 COMMON.INVALID_INPUT`. Every response is a keyset page with
`meta.per_page`, `meta.has_more`, and `meta.next_cursor`, and no `total`, `last_page`, or `links`.
Omit `cursor` (or send it empty) for the newest page and pass `meta.next_cursor` back for older
ones. In Go, use `ListForUserAfter` and `ListAuditLogsAfter` (and `FindByUserIDAfter` and
`FindAllAfter` on the repository); the offset methods are removed from the audit service,
`domain.AuditLogQuery`, and `domain.AuditLogRepository`.

## v0.23.0 — Go 1.26, database pool defaults, audit cursor pages, and batched audit writes

### High — Build with Go 1.26.9

`api/go.mod` requires Go 1.26.9 and the API image builds on `golang:1.26.9-alpine3.24`. Go 1.25 no
longer receives security fixes. Install Go 1.26.9 or let `GOTOOLCHAIN=auto` fetch it, and use
golangci-lint 2.14.0 or newer: releases built with Go 1.25 refuse to lint a Go 1.26 module.

### Medium — TypeScript 6 in the browser shells

Web and Admin build with TypeScript 6. Admin no longer sets the deprecated `baseUrl`; its `@/*`
path alias resolves relative to the tsconfig file. Forks that added `baseUrl`-relative imports
should switch them to the alias.

### Scheduled — Offset pages on audit history endpoints

`page` on `GET /v1/audit-logs` and `GET /v1/operator/audit-logs` is deprecated and will be removed in a
later minor release: each offset page counts every matching record. Send `cursor` instead (empty for
the newest page) and pass `meta.next_cursor` back for older pages. Cursor responses have
`meta.per_page`, `meta.has_more`, and `meta.next_cursor`, and no `total`, `last_page`, or `links`, so
a client that shows "page X of Y" or a total count must switch to next/previous navigation. Sending
both `cursor` and `page` returns `400 COMMON.INVALID_INPUT`.

### Medium — Request audit records are written after the response

`AUDIT_WRITE_MODE` defaults to `async`: request audit records are queued and written in batches, so
reading audit history immediately after a write can miss that write for about 50 ms, and a process
killed without a graceful shutdown loses the records still queued. Tests that assert on audit
history right after a request should set `cfg.Audit.WriteMode = config.AuditWriteModeSync`, as the
feature test harness does. Set `AUDIT_WRITE_MODE=sync` in deployments that need every record
committed before the response. Code that implements `domain.AuditLogRepository` adds `CreateBatch`,
`FindByUserIDAfter`, and `FindAllAfter`; code that implements `domain.AuditLogQuery` adds
`ListAuditLogsAfter`.

### Low — Audit keyset index migration

`2026_10_10_000000_add_audit_user_keyset_index` builds `(user_id, id)` with `CREATE INDEX
CONCURRENTLY` and then drops the single-column `user_id` index, so it does not block audit writes;
on a large table it takes time proportional to the table size.


### Low — Idle database connections follow the open limit

`DB_MAX_IDLE_CONNS` defaults to `DB_MAX_OPEN_CONNS` (previously 10). Each process keeps up to its
open limit of connections between bursts until `DB_CONN_MAX_IDLE_TIME` (15 minutes) retires them,
so PostgreSQL may show more idle connections than before. The total is still bounded by the
`DB_MAX_OPEN_CONNS` budget you already sized per replica. Set `DB_MAX_IDLE_CONNS` explicitly to keep
the old behavior, and remove `DB_MAX_IDLE_CONNS=10` from env files copied from the old example.

## v0.22.0 — Deprecation removals, authentication hardening, and structured production logs

### Low — `ROLE.NOT_FOUND` removed

The deprecated `ROLE.NOT_FOUND` value is gone from the API, `contracts/openapi.yaml`, and the Web
and Admin code lists, as scheduled in v0.21.0. Match `PERMISSION.ROLE_NOT_FOUND` instead.

### Medium — Operators sign in again after the session audience migration

`2026_10_04_000000_add_audience_to_authentication_sessions` marks every existing session as a
public-login session, and the operator routes now accept only sessions issued by
`POST /v1/operator/session`. Operators are signed out of the Admin Console once after the
migration. Public sessions are unaffected. Code that implements `domain.CredentialSignIn` or calls
`SessionService.Issue` passes a `domain.SessionAudience`.

### Medium — Production operator cookie names keep `__Host-`

Configuration validation rejects a production `OPERATOR_SESSION_COOKIE_NAME` without the `__Host-`
prefix. Unset it to use `__Host-fastbuild_operator`, or rename the custom value.

### Low — Login throttling counts failures per account

`AUTH_RATE_LIMIT_LOGIN_SUBJECT_MAX` now counts failed sign-ins per account instead of every
attempt per submitted identifier, and a correct password resets it. Review the value if it was
raised to absorb legitimate repeated sign-ins. `AuthAbuseGuard.AllowLoginSubject` is removed; the
user service enforces the budget.

### Low — JSON logging covers database and `log/slog` output

With `LOG_JSON=true`, database errors and slow queries arrive as `database.query_failed` and
`database.slow_query` events with `sql`, `rows`, and `elapsed_ms` fields instead of colored text,
and the ASCII banner is gone. Update log queries or alerts that matched the old text. Code that
calls `log/slog` now reaches the configured logger outputs. Console output in development is
unchanged.

## 2026-10-04 — Complete OpenAPI contract and error alignment

### Medium — Body validation is 422, invalid input is 400

The API now follows the global contract in `contracts/README.md`:

- A request body that fails field validation (`binding` tags through `handler.BindJSON`) returns
  `422 COMMON.VALIDATION_FAILED` with `errors` keyed by JSON field name. Before, it returned
  `400 COMMON.INVALID_INPUT` without field errors.
- `domain.ErrInvalidInput` maps to `400 COMMON.INVALID_INPUT`; it was `422` with the same code.
- A path ID of `0` returns `400` from `handler.ParseID`. Before, some permission routes returned an
  empty response for it.
- A body over a starter's own size cap returns `413 COMMON.REQUEST_TOO_LARGE`, as the global limit
  already did. Handlers that decode bodies themselves use `handler.WriteBodyError`.
- `GET /v1/operator/organizations/:id/members` returns `404 ORGANIZATION.NOT_FOUND` for an unknown
  organization instead of an empty page.

Clients that branch on `error_code`, as the contract requires, need no change. A client that
treated every `400` from a form submission as a field error should read `errors` from the `422`.

### Medium — Browser clients bind their schemas to the OpenAPI contract

`web/src/http/contract.ts` and `admin/src/http/contract.ts` derive request and response bodies
from the generated OpenAPI operations, and each feature service asserts that its Zod schemas accept
every body the contract allows. `corepack pnpm type-check` now fails when a client schema and the
contract drift; fix the side that is wrong rather than removing the assertion.

The Web setting, usage, and webhook features no longer reject a response because the server's
code-owned catalog has entries the client does not render. They read every entry with a generic
schema, validate the entries they render exactly, and ignore the rest, so deploying an API with a
larger catalog before the Web build no longer breaks those pages. A fork that relied on the client
rejecting unknown entries must check that on the server instead.

### Low — Every operation is in `contracts/openapi.yaml`

All 92 operations are described, and `make contract-check` fails when a route has no description or
a description has no route. Regenerate the browser types with `make contract-generate` after a
contract change. The health report's `latency_ms` is now milliseconds, and its duplicate
`duration` field is gone.

## 2026-10-03 — Security review fixes

### Medium — User writes are column-scoped

`user` repository `Update` now writes only `nickname`, `avatar`, `phone`, and `bio` and returns
`USER.NOT_FOUND` for a deleted account; sign-in records `last_login` through the new `RecordLogin`.
Before, both wrote the whole row they had read, so a sign-in or profile update racing a password
change, operator disable, or account deletion could restore the old password hash, re-enable the
account, or undelete it. A fork that relied on `Update` to persist other columns must add a
dedicated repository command for them.

### Medium — Usernames cannot contain `@`, and email sign-in resolves to the email owner

Registration rejects a username that contains `@` (`422`). A login identifier that contains `@`
matches the email first. Before, the documented username precedence was not applied at all (the
lookup returned the lowest ID), so an account registered with another account's email as its
username could capture that account's sign-in. Existing usernames are not changed.

### Low — Operator routes reject foreign origins on reads

Every `/v1/operator` request that carries an `Origin` outside `OPERATOR_ALLOWED_ORIGINS` now fails
with `403 OPERATOR.ORIGIN_REJECTED`, not only unsafe methods. Same-origin reads, which send no
`Origin`, are unaffected. The operator cookie is `Secure` whenever every allowed origin is `https`.

### Low — Webhook targets in IPv6 transition ranges are rejected

IPv4-compatible (`::/96`), NAT64 (`64:ff9b::/96`, `64:ff9b:1::/48`), Teredo (`2001::/32`), and 6to4
(`2002::/16`) destinations fail with `WEBHOOK.INVALID_TARGET` unless private targets are explicitly
allowed.

## 2026-10-03 — Dependency security updates

### Medium — Toolchain and framework minimums raised

All open advisories are closed. A fork must pick up the same minimums:

- Go `1.25.13` (seven standard-library advisories in `1.25.12`); the API builder image is pinned to
  the matching digest in `api/Dockerfile`, `api/scripts/verify-container.sh`, and the container
  governance check.
- Next.js `16.3.8` and `eslint-config-next` `16.3.8` (three remote-code-execution advisories in
  `16.2.x`), axios `1.20.0`, vitest `4.1.11`.
- `google.golang.org/grpc` `1.83.2`, `golang.org/x/crypto` `0.55.0`, and OpenTelemetry `1.45.0`.
- The Web base image is Node `22.23.3` on Alpine 3.24 (OpenSSL fix), pinned by digest in
  `web/Dockerfile`, `web/scripts/verify-container.sh`, and the container governance check.
- pnpm overrides in all three `pnpm-workspace.yaml` files now force patched `sharp`, `undici`,
  `js-yaml`, `browserslist`, `baseline-browser-mapping`, `brace-expansion`, and `@humanfs/node`.

axios `1.20` changed its method return types; `web/src/http/request.ts` narrows the unwrapped
payload in one helper. A fork that calls `axios` instances with two explicit type arguments
(`get<T, T>`) should do the same.

## 2026-10-02 — Admin Console starter administration

### Low — Operator routes and screens for organizations, webhooks, and notifications

When `operator` is selected together with `organization`, `webhook`, or `notification`, the API now
serves read-mostly operator routes for that starter under `/v1/operator`
([`contracts/OPERATORS.md`](packages/contracts/OPERATORS.md)): an organization directory with members,
secret-free webhook endpoints, deliveries, and attempts with delivery replay, and the notification
delivery ledger without content. A deployment that selects those starters but must not expose them
to operators has to remove the mounts in `api/internal/modules/operator/routes.go`.

The Admin Console shows the matching screens only when `VITE_OPTIONAL_FEATURES` lists
`organization`, `webhook`, or `notification` in addition to `operator`. No migration.

### Low — `operator.NewHandler` takes a `Surfaces` struct

`operator.NewHandler(service, guard, cfg, settings)` became
`operator.NewHandler(service, guard, cfg, operator.Surfaces{...})`. Wire injects `Surfaces`; only a
fork that constructs the handler by hand must change the call.

## 2026-10-02 — Schema cleanup

### Low — `notification_preferences.user_id` loses its sequence default

Migration `2026_10_02_000000_drop_notification_preferences_user_id_sequence` drops the
`notification_preferences_user_id_seq` default left by the original `bigserial` definition. The
column is always the owning user's ID, so no application write used the sequence. Run migrations
with the `notification` starter selected; a fork that inserted preference rows without `user_id`
must now supply it.

## 2026-10-01 — Operations hardening

### Medium — CLI plugins no longer load from the current directory

`plugin:list` and plugin dispatch search only absolute `PATH` entries, and plugin names must match
`[a-z][a-z0-9-]*`. A plugin that lived only in the working directory must move onto `PATH`.

### Low — Durable task operations

New commands `workflow:tasks`, `workflow:retry`, `workflow:cancel`, and `workflow:prune` require
`QUEUE_DRIVER=postgres`. Finished tasks were never deleted before; schedule `workflow:prune`
(default retention 720h) to bound the `workflow_tasks` table.

## 2026-10-01 — Module ownership and generator

### Medium — Starters own their error mappings

`internal/bootstrap/domain_error_mappings.go` now maps only shared errors (not found, conflict,
invalid input, unavailable, authentication required, permission denied, legacy role). Each starter
maps its own errors in `error_mappings.go` through the new `assembly.ErrorModule` capability. A fork
that added mappings to the central file should move them into its starter's
`RegisterErrorMappings`; `registerDomainErrorMappings` now also takes the starter registry.

### Low — `make:module` generates a wired optional starter

The generator adds a starter manifest, error-mapping hook, `auth`-protected routes, and a frozen SQL
migration, and registers the starter constant and catalog entry. Generated packages drop underscores
(`blog_post` directory, `blogpost` package).

### Low — Test doubles and removed middleware

- `internal/infra/testing.FakeMailer` records email for any starter mail seam.
- The unused `internal/infra/middleware` CORS implementation was removed; the kernel uses
  `gin-contrib/cors`.

## 2026-10-01 — Platform operator starter

### Low — New optional `operator` starter

Opt-in only; nothing changes unless `operator` is added to `OPTIONAL_STARTERS`.

- Selecting it requires `OPERATOR_ALLOWED_ORIGINS` (exact Admin Console origins) and adds the
  `platform_operators` migration, `/v1/operator/*` routes, and `operator:grant`, `operator:revoke`,
  and `operator:list` commands. Grant the first operator with `fastbuild operator:grant <email>`.
- To require operator sign-in in the Admin Console, build it with `VITE_OPTIONAL_FEATURES=operator`
  and route the Admin origin's `/api/*` to the Go API on the same origin. Without the flag the
  console is unchanged.
- New error codes: `OPERATOR.FORBIDDEN`, `OPERATOR.ORIGIN_REJECTED`, `OPERATOR.CSRF_REJECTED`,
  `OPERATOR.TARGET_PROTECTED`. Clients that switch exhaustively on `error_code` should add them.
- `domain.CredentialSignIn` and `domain.SessionRevoker` are new user-starter seams; the public login
  now shares its credential check with operator sign-in without behavior change.
- `domain.UserAdministrator` is a new user-starter seam used by `/v1/operator/users`. Disabling an
  account through it revokes the account's sessions in the same transaction (reason
  `account_disabled`); ending sessions uses the new revocation reason `operator`.
- `domain.AuditLogRepository` gains `FindAll`, and `domain.AuditLogFilter` gains `UserID`, `From`, and
  `To`. Custom audit repositories must implement `FindAll` (newest first, `From` inclusive, `To`
  exclusive).
- The setting starter's `Handler` exposes `AppList`, `AppSet`, and `AppReset` for app-scoped settings.
  They perform no authorization; mount them only behind an authorizing starter such as `operator`.

## 2026-09-30 — Dead code and dialect cleanup

### High — Unused API packages removed

Removed with no production callers: `internal/infra/{queue,schedule,retry,http,lang,types,contracts}`,
`internal/infra/events/dispatcher.go` (global `SimpleDispatcher`), `pkg/{hash,utils,request,
resource,encryption,validation,support,events}`, and the `api/tests/unit` directory.

- Queue and scheduler code: import `internal/capabilities/workflow` directly. `queue.New()` is
  `workflow.NewQueueManager()`, `schedule.New()` is `workflow.NewScheduler()`, and
  `schedule.Global()` is `workflow.GlobalScheduler()`; other names are unchanged.
- `pkg/encryption`: use `internal/capabilities/crypto`.
- `pkg/events.Event`: use `events.BasicEvent` from `internal/infra/events`. The embedded field of
  `events.WrappedEvent` is now `BasicEvent`.
- Tests formerly in `tests/unit` now live beside their packages as `*_external_test.go`; CI targets
  (`test-race-critical`, `benchmark-workflow`) point at `./internal/capabilities/workflow`.
- `make governance` now rejects `support`, `utils`, `common`, and `helpers` packages under `pkg/`
  and `internal/infra/`.

### Medium — Schema builder is PostgreSQL-only

The MySQL grammar and the MySQL-only `ColumnDefinition.After` and `First` methods were removed.
`schema.NewGrammar` always returns the PostgreSQL grammar.

### Low — Deprecated registries and unused Web utilities removed

- `migrations.Default()`, `seeders.Default()`, and `seeders.RunDefault()` are gone; use
  `starter.DefaultMigrations()`, `starter.DefaultSeeders()`, or the configured variants.
- Web `src/utils` keeps only `cn`. The unused `string`, `date`, `object`, `array`, `validation`, and
  `event-bus` utilities and the `useEventBus` hook were removed.

### Scheduled — `ROLE.NOT_FOUND` error code

`ROLE.NOT_FOUND` is a deprecated legacy value in the public error-code enum and is no longer emitted
by any starter; access roles use `PERMISSION.ROLE_NOT_FOUND`. It will be removed from
`contracts/openapi.yaml` in a later release. Stop matching on it now.

## 2026-09-30 — API assembly hardening

### High — Released migrations frozen as SQL

Versioned migrations no longer call `AutoMigrate` on module persistence structs. Existing databases
need no action: migration names are unchanged and the schema is byte-identical.

- Write new migrations as SQL through `execStatements` or with the schema builder; never import
  `internal/modules` or `internal/capabilities` from `database/migrations`.
- `TestMigrationsProduceGoldenSchema` compares a fresh database with
  `database/migrations/testdata/schema.golden.sql`. When you add a migration, regenerate it with
  `FASTBUILD_UPDATE_GOLDEN_SCHEMA=1` and review the diff.

### High — Starter handlers injected as one struct

`starter.NewConfiguredRegistry`, `ConfiguredManifests`, `DefaultManifests`, and `OptionalManifests`
take a `*starter.Handlers` instead of positional handler parameters. Metadata-only callers pass
`nil`. A fork that added a starter adds one `Handlers` field and one manifest line, then runs
`make wire`.

### Medium — Starter names come from constants

Use `config.Starter*` constants and `cfg.Starters.Selected(name)` instead of string literals.
Add a constant and a `StarterNames()` entry for each new starter; a catalog test enforces the match.

### Medium — Removed domain event system and service locator

`internal/domain/{aggregate,events}.go` and `internal/infra/{container,lifecycle,pipeline,breaker}`
were removed. Publish events through the injected `events.EventBus`.

### Low — Wire drift check

CI runs `make wire-check`. Resolve `wire_gen.go` merge conflicts by running `make wire`, never by
hand. See `api/docs/adr/0014-wire-maintenance-posture.md`.
