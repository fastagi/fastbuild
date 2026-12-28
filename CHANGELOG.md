# Changelog

Notable changes to FastBuild. Downstream migration steps for each change are in
[`UPGRADING.md`](UPGRADING.md); the long-running quality record is in
[`docs/scaffold/FRAMEWORK_QUALITY_ROADMAP.md`](docs/scaffold/FRAMEWORK_QUALITY_ROADMAP.md).

## Unreleased

### Added

- **Shared token contract and theme.** `@fastbuild/tokens` defines the Soft Neutral contract
  (neutral surfaces, Rhine blue brand, tone pairs, radii, shadows, motion, Inter and CJK font stack)
  in CSS, TypeScript, and React Native form, and `@fastbuild/ui/theme.css` is the one Tailwind
  `@theme inline` mapping. Web, the Admin Console, and both desktop clients import them; Web's legacy
  token names are renamed and `tools/guards/check-shared-tokens.py` keeps them out. The three theme
  plugins and six blocks that use the tokens move to 0.2.0. See `UPGRADING.md`.
- **Admin Console uses `zod/mini`**, which keeps application JavaScript under its bundle budget.
- **Lease locks across replicas.** `internal/capabilities/lock` gives modules a named lock with an
  owner, a bounded lease, renewal, and a fencing token, backed by a new `locks` table. `TryRun`
  holds and renews the lock while a function runs and cancels it if the lease is lost. See
  `api/docs/LOCK.md` and ADR 0016.
- **Debounced jobs.** A job that implements `JobWithDebounce` collapses dispatches sharing a queue
  and debounce key into one pending task carrying the latest payload, with an optional
  `DebounceMaxWait` cap. The merge is one atomic upsert that joins the caller's transaction on
  `postgres`, is process-local on `memory`, and is not applied on `sync`.
- **Streamed AI responses over HTTP.** AI streams end with a completion event carrying token
  usage, the response ID, and the finish reason. `handler.StreamSSE` and `aistream.SSE` write
  Server-Sent Events with keep-alives and a terminal `error` event that never carries provider
  text. `middleware.Streaming` gives a route its own bounded limit,
  `MIDDLEWARE_STREAM_MAX_DURATION` (default 10 minutes), and `*ai.Manager` is available through
  Wire.
- **Feature flags.** The optional `feature` starter adds code-defined boolean flags with
  deterministic percentage rollout and app, organization, and user overrides, read through
  `domain.FeatureReader`. Management routes live under `/v1/feature-flags` and
  `/v1/operator/feature-flags`. See `api/docs/FEATURE_FLAGS.md` and ADR 0017.
- **Test fakes for the capabilities.** `workflowtest` records queue pushes, including delayed,
  idempotent, and debounced ones, and runs them through their real handlers. `aitest` scripts text
  replies, stream chunks with the completion event and mid-stream errors, embeddings, and tool
  turns, and records requests. `storagetest` is an in-memory object store, `tracedhttptest` an
  HTTP transport stubbed by method and URL pattern that fails the test on an unexpected request,
  and `clocktest` a clock a test moves by hand. `(*ai.Manager).RegisterProvider` and
  `(*workflow.QueueManager).DecodeJob` are the new seams behind them, and the boundary guard
  rejects a production import of a test-support package. See `api/docs/TESTING_FAKES.md`.
- **Mail templates, SMTP, and durable delivery.** Mail now sends through Resend or SMTP
  (`MAIL_DRIVER`), or to the log in development. Each starter owns its HTML and text templates in
  English and Simplified Chinese, chosen from the reader's `Accept-Language`, and the product name,
  footer contact, and links come from configuration. With `QUEUE_DRIVER=postgres`, password-reset,
  welcome, and invitation mail is queued, sealed with `MAIL_QUEUE_ENCRYPTION_KEY`, and retried by a
  worker. See `api/docs/MAIL.md`.
- **Anthropic provider.** `AI_DEFAULT_PROVIDER=anthropic` with `ANTHROPIC_API_KEY` uses the Anthropic
  Messages API for text, streaming with the completion event, and tool turns, over the same bounded,
  traced transport as OpenAI. With both keys set, a request can select either. Anthropic offers no
  embeddings, so `Embed` returns `ErrEmbeddingUnsupported`. See `api/docs/AI.md`.
- **Structured AI output.** `TextRequest.OutputSchema` carries a JSON Schema to each provider's
  native mechanism. `ai.GenerateStructured[T]` checks the answer against the schema, decodes it, and
  returns distinct errors for a refusal, a truncated answer, and a mismatch.
- **Bounded AI tool loop.** `(*ai.Manager).RunTools` runs model turns and tools until the model
  answers, within limits on turns, tool calls, time, and tokens, with arguments checked against each
  tool's schema. A tool marked `RequiresApproval` stops the run and returns a serializable state;
  `ResumeTools` continues it with decisions bound to exact calls. Storing that state is the
  caller's job.
- **AI output limit and usage.** `TextRequest` and `ToolRequest` accept `MaxOutputTokens`.
  `TextResponse` reports `FinishReason` and `Usage`, and `ToolResponse` reports `Usage`.
- **AI provider failover.** `AI_FALLBACKS`, or `Fallbacks` on a request, lists up to three
  `provider/model` targets that are asked in order when the first is temporarily unavailable: a failed
  connection, a timeout, or a 408, 429, or 5xx. It is off by default. A stream fails over only before its
  first text, a tool conversation only on its first turn, and embeddings never. Responses report the
  target that answered and every attempt, each move is logged and traced without content,
  `AI_FAILOVER_TIMEOUT` bounds the whole call, and a circuit breaker skips a provider that is down. See
  `api/docs/AI.md`.
- **AI prompt caching.** `Cache` on text, tool, and loop requests marks the tools, instructions, and an
  optional leading context as a reusable prefix: Anthropic receives `cache_control` breakpoints, and
  OpenAI a cacheable message order and `prompt_cache_key`. `TokenUsage` reports `CachedInputTokens` and
  `CacheWriteTokens` as parts of `InputTokens`.
- **Job batches.** `DispatchBatch` dispatches jobs as one named batch, tracks total, pending,
  succeeded, failed, and skipped jobs, and dispatches a completion job once when all have ended, on
  success only or always. The first permanent failure cancels the batch unless failures are allowed;
  `CancelBatch` skips waiting jobs; a job adds more jobs to its own batch through `CurrentBatch`. On
  `postgres` the counters commit with the task that ended. `memory` and the `workflowtest` fake follow
  the same rules; `sync` returns `ErrBatchUnsupported`.
- **Pausing a queue.** `workflow:pause <queue>`, with an optional end time, stops every replica from
  taking tasks of a queue while running tasks finish and dispatches are accepted. `workflow:resume`
  and `workflow:paused` complete it, and `PauseQueue`, `ResumeQueue`, and `PausedQueues` do the same
  from code. See `api/docs/WORKFLOW.md`.
- **PostgreSQL search helper.** `internal/infra/database/search` builds an escaped
  case-insensitive substring match, and a `websearch_to_tsquery` full-text match and rank over a
  generated `tsvector` column with an optional substring fallback for Chinese and Japanese. It
  returns migration SQL for the column, its GIN index, and an optional `pg_trgm` index. The
  operator user and organization lists use it with unchanged behavior. See `api/docs/SEARCH.md`.
- **Encryption key rotation.** `AUTH_MFA_PREVIOUS_ENCRYPTION_KEYS` and
  `WEBHOOK_PREVIOUS_ENCRYPTION_KEYS` keep retired keys readable while `AUTH_MFA_ENCRYPTION_KEY`
  and `WEBHOOK_ENCRYPTION_KEY` encrypt everything new. `fastbuild keys:reencrypt` moves stored
  MFA and webhook secrets to the current key in batches while the API serves traffic, and is safe
  to interrupt and repeat. `crypto.KeyRing` is the shared implementation. Until now, replacing the
  MFA key made every enrolled user's MFA unusable. See `api/docs/KEY_ROTATION.md`.
- **Realtime notifications.** `GET /v1/notification-events` streams change hints for the signed-in
  user's notifications as Server-Sent Events, whichever API replica made the change, and the Web
  notification center refreshes from it instead of polling every minute. Hints travel over
  PostgreSQL LISTEN/NOTIFY through the new product-neutral `internal/capabilities/realtime`, are sent
  only on commit, and carry no content. Streams have per-user and per-process limits, and end when
  their session does. `handler.SSEOptions.WriteTimeout` drops a client that stops reading. See
  `api/docs/REALTIME.md`.
- **Users see and end their own sessions.** `GET /v1/auth/sessions` lists a user's active browser,
  native, and operator sessions with a coarse device label such as `Chrome · macOS`;
  `DELETE /v1/auth/sessions/{session_id}` ends one and `DELETE /v1/auth/sessions/others` ends all but
  the current one, effective immediately for access tokens, refresh tokens, and open streams. The raw
  user agent and the IP address are not stored. The Web security settings show the list.
- **Confirming an identity without signing out.** `POST /v1/auth/reauthentication` checks the password,
  and the second factor when MFA is enabled, and lets the presented session perform sensitive actions
  for 15 minutes. `user.RequireRecentAuthentication()` guards a route, and the Web hook
  `useReauthentication` asks for the password and repeats the blocked action.
- **Passkeys.** Users add WebAuthn passkeys in the security settings, sign in with one without typing an
  email (from a button or the email field's autofill list), and confirm their identity with one, which
  also works for accounts that only use single sign-on. User verification is required, so a passkey
  replaces the TOTP step. Off until `AUTH_PASSKEY_RP_ID` and `AUTH_PASSKEY_ORIGINS` are set. Native apps
  are documented but not supported yet. See `api/docs/AUTHENTICATION.md`.

### Changed

- **`make dev` starts on a busy machine.** An unset port falls forward from its default to the next
  free one and the chosen URLs are printed; a port set through `FASTBUILD_*_PORT` must still be
  free. A database container that is already running keeps its port.
- `make dev` runs `fastbuild work` next to the API with `SCHEDULER_ENABLED=true`, so queue jobs,
  durable workflow runs, schedules, and webhook and notification deliveries are processed locally.
  It also sets a local-only `AUTH_MFA_ENCRYPTION_KEY`, so TOTP enrollment works out of the box.
- **Faster agent checks and fewer skills.** `make agent-check` no longer walks `node_modules` or
  local agent worktrees. Twelve generic skills and the skill routing check are removed, leaving 20
  FastBuild-specific skills; `run-tiers.sh` moves to `tools/dev/`. See `UPGRADING.md`.
- **Stored MFA and webhook secrets carry a key identifier.** New ciphertexts are written as
  `fbk1.<key id>.<base64>`, still AES-256-GCM with a random nonce. Ciphertexts written by earlier
  releases keep decrypting and need no migration, but an earlier release cannot read the new
  format.
- **Schedules hold a lease instead of an advisory lock.** Built-in schedules no longer take a
  PostgreSQL session advisory lock on a dedicated connection. Workers now run through a
  transaction-mode pooler and need no spare pool connection per running schedule.
- **`queue.go` is split into files of the same package.** Job types, driver seams, global helpers,
  and the sync and memory drivers have their own files. No name or behavior changed.
- **An incomplete AI stream is a completion, not an error.** OpenAI's `response.incomplete` now
  ends the stream with its reason, such as `max_output_tokens`. A stream that ends without a
  completion event is an error.
- **An AI refusal has its own error.** When the model declines, `GenerateText` and
  `GenerateWithTools` return `ai.ErrRefused`, and a stream finishes with the reason `refusal`.
- **The Go mail API is template-based.** `email.Service` replaces `SendEmail`,
  `SendEmailIdempotent`, `SendPasswordResetEmail`, and `SendWelcomeEmail` with `SendTemplate`,
  `Enqueue`, `DeliverTemplate`, and `Deliver`.
- **An invitation can report `email_send_status: queued`.** The value was added to the OpenAPI
  contract and the Web app.
- **Publishing a notification joins the caller's transaction.** Notification publication and
  read-state changes made inside `database.RunInTransaction` now commit or roll back with it. They
  used to commit on their own.

### Fixed

- **Expired sign-in state is pruned.** `auth-session:prune`, the command and the hourly schedule,
  also deletes expired `mfa_challenges` and `sso_oidc_states` rows, up to one batch of each. They
  are single-use and cannot be redeemed once expired. `AuthenticationSessionMaintainer` gains
  `PruneExpiredSignInState`; a downstream implementation of that interface must add it.
- The recovery-code placeholder in Web, the Admin Console, and the desktop client shows the issued
  format, `XXXXX-XXXXX`, instead of `XXXX-XXXX`.
- `fastbuild doctor` no longer prints "Database initialization skipped (DB_ENABLED=false)" while
  the database is enabled; the line came from the offline copy assembled for validation.
- Admin Console, Web, and desktop unit tests pass on Node.js 25 and later. Those versions define a
  global `localStorage` that is `undefined` without `--localstorage-file` and hid the test DOM's
  storage; Vitest now starts workers with `--no-experimental-webstorage`. `make dev` says when Node.js
  is outside the supported 22 and 24 LTS lines.
- `make dev` no longer fails with `corepack: command not found` on Node.js 25 and later, which ship
  without Corepack; it uses the `pnpm` on `PATH`.
- **`workflow:work` could not run jobs with dependencies.** The stand-alone queue worker did not wire
  the application, so it failed durable workflow runs as an unknown job type. It now wires the
  application as `work` does.
- **`NoCompress` sent gzip under `Content-Encoding: identity`.** The compression middleware now
  decides at the first write and leaves such responses, and event streams, uncompressed.

### Security

- **A first single sign-on no longer inherits credentials set by whoever registered the address.**
  Linking an identity to an existing account whose email was never proven now replaces that
  account's password and removes its sessions, MFA enrollment, other linked identities, reset
  tokens and API keys in the same transaction. Before, someone could register with another person's address and keep signing in
  with their own password after that person arrived through single sign-on. Accounts that
  completed a password reset, or were created by a provider that verified the address, count as
  proven. See `UPGRADING.md` for accounts linked before this release.
- **Deleting an account needs a sign-in from the last 15 minutes.** `DELETE /v1/users/account`
  answers `403 AUTH.REAUTHENTICATION_REQUIRED` for an older session, so a stolen session cannot
  delete the account. Refreshing a native session does not count as signing in.
- **Creating an API key and disabling MFA need a recent sign-in or confirmation.** Both answer
  `403 AUTH.REAUTHENTICATION_REQUIRED` for an older session, so a stolen session cannot leave a
  lasting credential behind or remove the second factor.
- **A native refresh could outlive the end of its session.** A refresh running at the same moment as a
  sign-out, a password change, or an operator revocation could leave its new tokens valid. They now
  wait for each other.
- **Changing a password limits guesses of the old one.** The check spends the same failure budget as
  signing in and answers `429` once it is spent.

## v0.28.0 — 2026-12-23

Embeddings and tool calling for the AI capability, rate limits that hold against IPv6 address
rotation, and patches for the advisories the release scan reported after v0.27.2.

### Added

- **Offline desktop app.** `apps/desktop-wails/` is a Go and Wails v3 app with SQLite, the OS
  credential store, a tray, and a loopback server, built on the shared UI packages.
  `make init-project DESKTOP=electron|wails|none` selects the client a project keeps.
- **Embeddings (API).** `ai.Manager.Embed` returns one vector per input text through the optional
  `EmbeddingProvider` seam, implemented by the built-in OpenAI adapter. The model is always
  explicit, a batch holds at most 96 texts so its vectors fit the response limit, and a response
  that does not align with the inputs fails instead of returning misordered vectors. See `api/docs/AI.md`.
- **Tool calling (API).** `ai.Manager.GenerateWithTools` runs one turn of a tool conversation through
  the optional `ToolProvider` seam, implemented by the built-in OpenAI adapter. The capability
  never runs a tool: the caller executes and authorizes each call and passes the results back with
  the opaque conversation state. Calls to tools that were not offered, or with malformed
  arguments, are rejected.
- **Cache tracing (API).** `tracing.TraceCache` wraps any `cache.Store` with one span per operation
  (`cache.get`, `cache.set`, ...) carrying the adapter label and hit or miss. Keys and values are
  never exported.

### Changed

- **`config.go` is split by role (API).** The 1,600-line file is now `config.go` (loading),
  `defaults.go`, `types.go`, and three `validate*.go` files in the same package. Nothing was
  renamed and no behavior changed. Forks that edited the file: see `UPGRADING.md`.

### Security

- **Rate limits count an IPv6 `/64` as one client (API).** The global limit, `ByRoute`, `ByAPIKey`
  without a key, and the per-IP authentication abuse limits now key on
  `ratelimit.ClientNetwork(c)`: the address for IPv4, the enclosing `/64` for IPv6. A client could
  previously get a fresh budget from every address in its own allocation. Custom limits keyed by
  `c.ClientIP()` should switch to it.
- **The default per-network login limit rises from 20 to 60 attempts per 5 minutes (API).** People
  on one office or campus network share one IPv4 address or one IPv6 `/64`, and so one budget. The
  per-account limit of 10 attempts per 15 minutes is unchanged. Set `AUTH_RATE_LIMIT_LOGIN_IP_MAX`
  to keep the old value.
- **JSON request bodies may nest at most 64 levels (API).** `BodyLimit` stops reading a JSON body,
  or one with no `Content-Type`, that nests arrays and objects deeper, and the request gets
  `400 COMMON.INVALID_INPUT`. It applies to every decoder, including handlers that decode the body
  themselves.
- **Go 1.26.12 and `golang.org/x/net` 0.64.0.** `api/go.mod`, `apps/desktop-wails/go.mod`, the API
  builder image, and its pinned digest move from 1.26.11 (GO-2026-7037, GO-2026-7039, GO-2026-7049,
  GO-2026-7051, GO-2026-7052). `golang.org/x/net` moves from 0.62.0 (GO-2026-7052).
- **vite and semver.** Admin resolves vite 8.3.7 and Web vite 7.3.8 (GHSA-p4f5-76q4-ffq7). Both
  apps override `semver` to 6.3.2 and 7.8.6 (GHSA-rfgr-cjwv-66j6).
- **axios, es-toolkit, and parse5 (Web).** axios moves to 1.23.0 (GHSA-26pv-57r2-4g6r,
  GHSA-6746-99mh-37fc). Overrides pin es-toolkit 1.53.1 (GHSA-mc5p-3gj7-h877) and parse5 8.1.1
  (GHSA-wp8c-jm64-5g84).

## v0.27.2 — 2026-12-07

The v0.27.0 and v0.27.1 tags exist, but neither release was published: the release workflow
stopped at a vulnerability scan each time. This is the first published release of the v0.27 line.

### Security

- **`golang.org/x/net` 0.62.0.** Moves from 0.60.0, which the API image scan flagged for a
  denial of service in `golang.org/x/net/html` (CVE-2026-78661).
- **Web and Admin images take current Alpine packages.** Both runtime stages run
  `apk upgrade --no-cache` before apk is removed, which picks up patched `busybox`, OpenSSL,
  `musl`, and `zlib`. The Node base image moves from 22.23.3 to 22.23.5.
- **Admin image runs Alpine's nginx 1.30.8.** The pinned `nginx-unprivileged` 1.30.6 base has open
  nginx advisories (four critical) and no patched upstream image, so the Dockerfile installs
  `nginx>=1.30.7-r0` from Alpine over it.

### Changed

- Web and Admin images are no longer determined by the base digest alone: the same commit built on
  a later day can contain newer Alpine packages. The release scan and SBOM record what shipped.

## v0.27.1 — 2026-12-07

The v0.27.0 release was not published: the dependency scan in the release workflow found the
advisories below. This version patches them; it was tagged but not published either, see v0.27.2.

### Security

- **Go 1.26.11.** `api/go.mod`, the API builder image, and its pinned digest move from 1.26.10 to
  1.26.11, which fixes a standard-library advisory (GO-2026-6859).
- **OpenTelemetry 1.47.0.** `go.opentelemetry.io/otel`, `otel/sdk`, `otel/trace`, and the OTLP and
  stdout trace exporters move from 1.46.0 (GO-2026-6974).
- **npm overrides.** Every app and `packages/contracts` now resolve `cross-spawn` 7.1.1,
  `minimatch` 11.0.10, `glob` 14.0.6, and `ws` 8.23.0 through `pnpm-workspace.yaml` overrides.

### Changed

- README: describes the five apps, the eleven starters, the runtime, the shared contract, the
  coding-agent tooling, and the security defaults.

## v0.27.0 — 2026-12-06

### Added

- **TOTP multi-factor authentication (API).** The `user` starter adds `GET /v1/auth/mfa/status`,
  `POST /v1/auth/mfa/totp/enroll`, `/totp/verify`, `/totp/disable`, and the public
  `POST /v1/auth/mfa/challenge/verify`. Secrets are encrypted with `AUTH_MFA_ENCRYPTION_KEY`; MFA is
  unavailable until it is set. Activation returns eight single-use recovery codes. See
  `packages/contracts/AUTHENTICATION.md`.
- **Enterprise OIDC single sign-on (API).** `GET /v1/auth/sso/providers`,
  `POST /v1/auth/sso/oidc/start`, and `POST /v1/auth/sso/oidc/callback` sign in through the
  providers in `AUTH_SSO_OIDC_PROVIDERS` (empty by default), with PKCE and single-use state.
- **Native-client token pairs (API).** `POST /v1/auth/native/login`, `/refresh`, and `/logout`
  issue a short access token (`AUTH_NATIVE_ACCESS_TTL`, default `15m`) and a rotating refresh token
  stored only as a hash.
- **Operator sign-in second factor (API, Admin Console).** `POST /v1/operator/session` accepts an
  optional `code`. For an operator with TOTP enabled it answers `401 AUTH.MFA_REQUIRED` without the
  code and `401 AUTH.MFA_INVALID_CODE` with a wrong one, and issues the session only with a valid
  TOTP or recovery code. The Admin Console asks for the code and repeats sign-in. See
  `packages/contracts/OPERATORS.md`.
- Error codes `AUTH.MFA_REQUIRED`, `AUTH.MFA_INVALID_CODE`, `AUTH.MFA_CHALLENGE_INVALID`,
  `AUTH.MFA_ALREADY_ENABLED`, `AUTH.MFA_NOT_ENABLED`, `AUTH.SSO_PROVIDER_NOT_FOUND`, `AUTH.SSO_STATE_INVALID`, and
  `AUTH.SSO_EXCHANGE_FAILED`.
- Web: an MFA step and SSO provider buttons on sign-in and a TOTP panel in console settings. Admin
  Console: an MFA step on sign-in and an MFA card in preferences. See Known limitations below.
- **Shared packages.** `packages/config`, `packages/tokens`, `packages/core`,
  `packages/api-client`, `packages/ui`, and `packages/contract-types`. Each app lists the packages
  it uses in its own `pnpm-workspace.yaml`; there is no root workspace.
  `tools/guards/check-import-direction.py` keeps apps from importing each other and packages from
  importing apps or forming cycles.
- **Desktop client.** `apps/desktop` is an Electron + Vite + React 19 app with tokens in the OS
  keychain and an MFA challenge at sign-in.
- **Mobile client.** `apps/mobile` is an Expo Router + NativeWind app with tokens in
  `expo-secure-store`.
- `make desktop-check` and `make mobile-check`, with `Desktop` and `Mobile` jobs in `ci.yml`.
  `make check` does not include them.
- `make sync` regenerates every derived artifact (Wire graph, OpenAPI fragments, contract types,
  starter catalog, golden schema) and `make sync-check` fails when one is stale.
  `make verify-changed` runs the narrowest checks for the changed files. See `docs/CI.md`.
- `fastbuild agent:sync` generates `.claude/CLAUDE.md`, `.cursor/rules/fastbuild.mdc`, and
  `.codex/instructions.md` from `.agents/config.yaml`, and `fastbuild context --changed` lists
  changed files, impacted units, contracts, and verification commands.
- `make:module --scope=organization` generates an organization-confined starter with isolation
  tests, and `make:feature <name> --web` writes its tested Web feature.
- `make archlint` (API) runs the `orgscope` and `ownedgo` analyzers; `make api-check` and CI run it.
- **Error-returning handlers (API).** `pkg/handler.Wrap` registers a
  `func(*gin.Context) (any, error)` handler and writes the shared envelope for it. The permission
  starter's handlers use it. See `api/docs/ADDING_MODULE.md`.
- **Durable workflows (API).** `internal/capabilities/workflow/durable` runs a Go function made of
  named steps to its end across restarts, deploys, and long waits, on the PostgreSQL queue. A
  finished step is never run again; a step retries with backoff and gets a stable idempotency key;
  `Sleep` and typed tokens (`NewToken`, `Wait`, `Resume`) wait without holding a worker; `Start`,
  `StartOnce`, and `Resume` follow `database.RunInTransaction`. Runs are leased with fencing
  tokens, recovered by the `workflow:runs:recover` schedule, pruned by `workflow:runs:prune`, and
  operated with `workflow:runs`, `:show`, `:retry`, `:cancel`, `:prune`, and `:recover`.
  `durabletest` is an in-memory engine for unit tests. There is no HTTP surface. See
  `api/docs/DURABLE_WORKFLOWS.md`.
- `workflow.QueueManager.RegisterJobFactory` lets a queue job carry dependencies without a global,
  and `workflow.WithClock` gives the PostgreSQL queue driver a controllable clock for tests.
- **Assembly validation at startup.** `fastbuild serve`, `cmd/server`, `fastbuild doctor`, and
  `route:list` run one pass over routes, named middleware, error mappings, permission keys, and
  starter-owned migrations and seeders, and report every problem together with a stable code, the
  owning starter, and a fix hint. `serve` exits before listening; `doctor --format=json` emits the
  same list. See `api/docs/CONFIGURATION.md#assembly-validation`.
- **Agent documentation entry point.** `docs/README.md` maps each scope to its `AGENTS.md`
  authority map, and `fastbuild mcp` gains read-only `docs_list`, `docs_read`, `route_catalog`, and
  `command_list` tools. `docs_read` reads documentation only and refuses paths that leave the
  project.
- `upgrading-fastbuild` skill for `project:upgrade`, `UPGRADING.md`, and the plugin lock file, and
  `admin-contract-data` skill for contract-bound Admin Console services.
- End-to-end coverage for the main Web and Admin Console flows (registration, organizations,
  webhook endpoints, API keys, assets, command palette, audit details, route errors), WCAG AA checks
  with axe in light and dark mode, and screenshot comparison at phone and desktop widths.
- **Phone layouts.** The Web console has a navigation drawer, reachable tabs, and larger touch
  targets. Admin Console tables become cards below `sm`, and audit and delivery filters collapse.
- **Failure states.** Web gets a translated root 404, and Admin Console list errors show a retry and
  the API `request_id`. Unknown console routes in both shells keep the navigation.
- Web `PageContainer`, `PageHeader`, `EmptyState`, `ResponsiveTable`, and `UserAvatar` primitives;
  Admin Console `Button` `loading` prop and `StatusBadge` `metadata` variant.
- **One worker process.** `fastbuild work` runs the queue worker, the scheduler, and the webhook
  and notification delivery loops of the selected starters in one process, with `--only` to narrow
  the set. A failed or panicking loop stops the process so its supervisor restarts it.
  `workflow:work`, `webhook:work`, and `notification:work` are unchanged.
- **Built-in maintenance schedules.** With `SCHEDULER_ENABLED=true`, the scheduler runs
  `ratelimit:prune`, `auth-session:prune`, `workflow:prune`, `asset:prune`, `webhook:prune`, and
  `usage:prune` for the starters and drivers in use, one replica at a time through a PostgreSQL
  advisory lock. `workflow:schedule:list` shows them. `audit:prune` stays manual. See
  `api/docs/WORKFLOW.md`.
- `deploy/kubernetes/components/unified-worker` and `overlays/example-single-worker` deploy the
  single worker as an alternative to the per-worker components and maintenance CronJobs.
- `workflow:schedule:run` and `workflow:schedule:work` wire the application and register the
  built-in schedules; before, no schedule was registered and they did nothing.
- **Transaction-aware side effects (API).** `database.RunInTransaction` and `RunInSavepoint` own a
  transaction and run `database.AfterCommit` hooks once after the outermost commit; a rollback
  discards them. The event bus starts async handlers and `PublishAsync` deliveries only after the
  publisher's transaction commits, and the `sync` and `memory` queue drivers hold a job dispatched
  inside a transaction until then. See `api/docs/DATABASE.md` and `api/docs/WORKFLOW.md`.
- **Route-declared permissions.** A route or group states its permission key with
  `RequirePermission(key)`. The `permission` starter's guard enforces it before the handler, route
  assembly rejects an unknown key or a route missing `auth` or `organization_context`, and the key
  appears as `required_permission` in `route:list` and as `x-required-permission` in
  `openapi.yaml`, which `check:routes` compares. The permission starter's routes declare their keys.
  A bad declaration is reported by assembly validation as `permission.declaration_invalid`.

### Changed

- **Faster PostgreSQL tests.** API feature tests clone each test's database from a template that
  the production migration path fills once per process and starter selection
  (`CreatePostgresDatabaseFromTemplate`), instead of migrating every database. Isolation is still
  one database per test. Test helpers share one maintenance pool, and stale `fastbuild_*` test
  databases, templates, and schemas left by killed runs are reaped after one hour.
- The route catalog is schema version 2: route objects may carry `required_permission`.
- `POST /v1/login` returns `mfa_required` with a challenge token instead of a session when the
  account has TOTP enabled. Native login and the SSO callback do the same.
- **Web and Admin Console primitives use `@ui-sdk/react`** instead of `@radix-ui/*`. The
  `components/ui` wrappers keep their API; `Select` renders a native `<select>`.
- **One copy of the generated contract types.** `packages/contracts` generates `openapi.ts` into
  `packages/contract-types`; Web and Admin Console import `@fastbuild/contract-types/openapi`.
- Web and Admin Console images take the shared packages through a named BuildKit context
  (`--build-context packages=../../packages`).
- **Tooling layout.** Root `scripts/` and the guard scripts moved to `tools/dev/`, `tools/ci/`,
  `tools/guards/`, and `tools/scaffold/`.
- **Skill layers.** Root skills live under `.agents/skills/core/`, `scaffold/`, `org/`, and
  `domain/`. `project:init` removes `registry/`, `tools/scaffold/`, `.agents/skills/scaffold/`, and
  `docs/scaffold/`.
- Maintainer documents moved to `docs/scaffold/`.
- **Leaner CI by default.** Merges to `main` no longer rerun the suite; end-to-end and plugin
  checks run weekly and on demand instead of on pull requests; container and performance checks run
  on demand, and `release.yml` still builds and scans every image. See `docs/CI.md`.
- **Repository layout.** `web/` and `admin/` moved to `apps/`, and `contracts/` moved to
  `packages/contracts/`; `api/` stays at the root. Paths in CI, scripts, docs, skills, and registry
  payloads follow the move; behavior, the Go module path, and per-unit lockfiles are unchanged.
- Sign-in and registration validate inline and state the password rule. Registration takes optional
  legal links through `RegisterForm`'s `legalLinks` prop; the disabled GitHub button is gone.
- The Admin Console overview leads with API, Database, and Failed deliveries. Users rows show name
  and email first, with their actions in a row menu.
- App settings ask before a reset and keep the draft and conflict error after a refetch.

### Fixed

- The PostgreSQL workflow queue could not enqueue or retry a task under `simple_protocol`, the
  default `DB_QUERY_EXEC_MODE`: the JSON payload was sent as `bytea` and rejected by the `jsonb`
  column. The payload is now bound as text.
- Web `max-w-*` utilities and dialog sizes use Tailwind's scale; a theme override had made them far
  too wide.
- Dark mode: brand panels are readable, Web menu highlights and skeletons are visible, and the
  Admin Console destructive button meets AA and no longer paints light first.
- Web focus rings meet 3:1, reduced motion is honored, and enter and exit animations run again.
- The Web console shows each user's initials instead of a shared placeholder avatar, and its
  greeting uses their name.
- Asset uploads work under `make dev` with the real API: it now sets `APP_URL` to the Web origin,
  and the Next.js development server forwards `/v1/asset-transfers/<token>` to the API.
- `POST /v1/webhook-endpoints` returns `422 WEBHOOK.INVALID_TARGET` for a host that does not exist
  instead of a 500.
- Patched `follow-redirects`, `seroval`, `glob`, and `minimatch` for new advisories. The `minimatch` 3
  copies in the ESLint toolchain carry a time-boxed exception in `osv-scanner.toml`.
- Web upgrades `next` and `eslint-config-next` from 16.4.1 to 16.4.5 for seven Next.js advisories
  (GHSA-pc58-hwjq-p385, GHSA-rhh4-g77r-r9qj, GHSA-vvgp-ww4w-46vf, GHSA-mfr8-8qww-v76h,
  GHSA-vc7v-qv4w-wrv8, GHSA-7qx7-33qx-rqx2, GHSA-f3mh-rxg3-f5g2). `pnpm build` no longer stops with
  `SecurityFatalError`.
- `make dev` prints why a migration, seed, or operator grant failed instead of exiting silently.
- The Web asset upload input has an accessible name.
- Admin Console: a `401` in the middle of a session redirects to `/login` with a return path.
- Web registration no longer requires the terms checkbox when no legal links are configured.

### Known limitations

- The Admin Console MFA card in preferences calls the user-session `/v1/auth/mfa/*` endpoints,
  which the operator cookie session cannot reach, so it shows its fallback. Operators enable or
  disable TOTP on their account from the Web app.
- Web has no page that receives the identity provider's redirect, so OIDC sign-in cannot complete
  from the Web UI. The API endpoints and the Web route handlers are in place.
- Expired `mfa_challenges` and `sso_oidc_states` rows are not pruned.

## v0.26.0 — 2026-10-25

### Added

- **Route boundaries.** The Admin Console router renders a translated error page with the API
  `request_id`, a retry, and a link home instead of a blank screen, plus a pending skeleton;
  signed-out errors return to sign-in. The Web console has its own `error.tsx`, `loading.tsx`, and
  `not-found.tsx` inside the console shell.
- **Database metrics and worker tracing.** With `METRICS_ENABLED=true`, a GORM plugin records
  `db_queries_total` and `db_query_duration_seconds` by operation and bounded table label (never SQL
  text or values), and a scrape-time collector reports `sql.DBStats` pool gauges. `workflow:work`,
  `workflow:schedule:work`, `notification:work`, and `webhook:work` start tracing like the HTTP
  server and continue queued `traceparent`s. Outbound AI, webhook, and R2 calls get client spans
  through `pkg/tracedhttp`, which records no URL, host, path, query, or headers and propagates no
  trace context to third parties. See `api/docs/OBSERVABILITY.md`.
- **Admin Console interactions.** A command palette (⌘K / Ctrl+K) shares one navigation list with
  the sidebar; audit rows expand to resource, target, result, and request with a copyable request
  ID, and applied filters show as removable chips; notification deliveries show status tiles and an
  opt-in 30-second refresh; the overview shows failed deliveries; unsaved app-setting edits are
  highlighted; sign-in has a password reveal and a Caps Lock warning.
- Shared Admin `DataTable` (with optional expandable detail rows) and `Pagination` components
  replace the hand-built tables and pager on every list page.
- The Admin Console has a deployment path: `admin/Dockerfile` builds a digest-pinned, non-root,
  read-only nginx image with SPA deep-link fallback, immutable hashed-asset caching, browser
  security headers, and a same-origin `/api` proxy to the API. `deploy/kubernetes/base/admin.yaml`
  deploys it, the example overlay selects the `operator` starter with `OPERATOR_ALLOWED_ORIGINS`,
  and `admin-container.yml` and the release workflow verify and scan the image.
  `admin/docs/DEPLOYMENT.md` documents both container and object-storage/CDN hosting.

### Changed

- Web devtools routes (`/styleguide`, `/i18n-test`) return 404 in production builds unless
  `NEXT_PUBLIC_DEVTOOLS_ENABLED=true`; the proxy rewrites them before any sign-in redirect, and the
  console hides their links. The unused `dashboard-stats`, `dashboard-chart`, and
  `activity-timeline` console components are removed.
- `/v1/health` is registered by the health package instead of a duplicate handler in
  `routes/api.go`; its response and OpenAPI operation are unchanged.
- CI runs less often: scheduled workflows run weekly on Monday instead of nightly, and draft pull
  requests run no checks until they are marked ready for review (see `docs/CI.md`).

### Fixed

- An OpenAI stream that hits `http.Client.Timeout` mid-body is classified as
  `context.DeadlineExceeded`.
- The Admin Console's recommended CSP blocked the toast library's runtime stylesheet; `style-src`
  now allows inline styles while scripts stay `'self'` only.

## v0.25.1 — 2026-10-12

### Fixed

- Projects created with `make init-project` pass their own checks again: the README no longer links
  the removed `registry/`, the registry fragment check and the registry tests skip without it, and
  the plugin fixture keeps the scaffold's module path.
- `api/.gitignore` ignored every path named `fastbuild` or `server`, including the `cmd/fastbuild`
  and `cmd/server` sources; the rules now match only the built binaries.

### Added

- `scripts/verify-init-project.sh` and the **Initialized project** CI job initialize a copy of the
  scaffold and run its governance, contract, and API checks.

## v0.25.0 — 2026-10-12

### Added

- **Plugin registry.** Reviewed capabilities distributed as source: `plugin:search` and
  `plugin:info` (with `--format=json` for agents), `plugin:add` (checksum-verified, atomic with
  rollback, `--dry-run`, imports rewritten to the project's module), `plugin:status`, and
  `plugin:index` for maintainers. Installs are recorded in `fastbuild.plugins.lock`. Projects created
  with `make init-project` install from the FastBuild release they started from.
- **`knowledge-base` plugin**, the first official plugin: organization knowledge articles with
  full-text search and substring search that works for Chinese.
- **`plugin-integration` skill** that teaches coding agents to find, install, integrate, and verify
  plugins.
- Every official plugin is installed into a copy of the API, built, and tested in tier 1, and its
  contract fragment is merged and linted by `make contract-check`.
- [`docs/scaffold/VISION.md`](docs/scaffold/VISION.md), [`docs/scaffold/ROADMAP.md`](docs/scaffold/ROADMAP.md), and the
  [plugin registry plan](docs/scaffold/plans/plugin-registry.md).
- **Slots and the plugin lifecycle.** Core files mark named extension points
  (`fastbuild:slot <name>`, listed by `plugin:slots`); plugins and `make:module` edit core files only
  there. The lock file records every file checksum, slot line, and contract addition, so
  `plugin:update` replaces untouched files and merges edited ones three ways, `plugin:remove` restores
  core files and `openapi.yaml` byte for byte, and `plugin:doctor` reports unfinished integration.
  `plugin:pack` copies edits back into the registry for plugin authors.
- **Plugin kinds and templates.** Plugins are `feature`, `theme` (one at a time), `block`, or
  `template`; a template installs a set of plugins together or not at all, and
  `make init-project TEMPLATE=<name>` starts a project from one.
- **Official plugins:** `tags` and `comments` (organization-scoped, with code-owned resource-type
  seams, If-Match concurrency, and audit without content; comments notify @mentions through the
  notification starter); themes `theme-enterprise`, `theme-warm`, and `theme-midnight` for Web and
  Admin; blocks `block-dashboard-stats`, `block-data-table`, `block-settings-page`,
  `block-pricing-table`, `block-empty-state`, `block-auth-card`, `block-onboarding-steps`, and
  `block-landing-hero`; templates `knowledge-portal`, `saas-app`, and `internal-tool`.
- **`project:upgrade --to=<release>`** merges a newer FastBuild release into an initialized project:
  untouched files are replaced, edited ones merged three ways, local deletions kept, and both releases
  adapted to the project's module path and identity first.
- **`fastbuild mcp`** serves read-only project and plugin tools to coding agents over the Model
  Context Protocol. `plugin:search` understands sentences in any language and filters by `--kind`;
  `registry/evals/search-cases.tsv` holds the plugin-selection evaluation.
- **Community registries.** Any GitHub repository with a `registry/` can be a source; sources other
  than FastBuild releases and local directories need `--trust`.
- **Shared rate limiting.** `RATE_LIMIT_STORE=postgres` shares the global and authentication budgets
  across replicas through an UNLOGGED table with one atomic upsert per decision and hashed keys;
  `RATE_LIMIT_STORE_TIMEOUT` and `RATE_LIMIT_STORE_FAILURE=local|open|closed` control outages, and
  `ratelimit:prune` removes expired buckets (ADR 0015).
- **Plugins workflow** and `scripts/verify-plugin.sh`: every official plugin is installed into a copy
  of the checkout, integrated, built and tested on each half it touches, checked by `plugin:doctor`,
  and removed, on registry changes and nightly. Web registry items are type-checked, linted, and
  tested by `pnpm lint`; theme presets pass the Web and Admin contrast guards.
- `FASTBUILD_IGNORE_ENV_FILES=true` skips every env file layer for tools.
- The 1.0 compatibility promise in [`docs/scaffold/VERSIONING.md`](docs/scaffold/VERSIONING.md).

### Changed

- `merge-fragment` accepts `x-error-codes`, appended to the `ErrorCode` enum; the error-contract
  check counts error codes declared in a module's `errors.go`, so plugins never edit core files.
- `make init-project` removes `registry/` from new projects.
- Admin Console design tokens moved to `admin/src/styles/tokens.css`; the default muted and
  destructive text colors are slightly darker to meet WCAG AA contrast.
- Commands with `--format=json` no longer print a completion line after the JSON.
- CI runs only the checks a pull request can break; Node 24, PostgreSQL 15/17/18, containers,
  end-to-end, and the plugin matrix run after merge and nightly (see `docs/CI.md`). The unused
  `dev`/`dev-c` deployment sync workflow is removed, and no workflow writes to branches.
- The tracked-artifact check keeps the scaffold free of installed plugins and rejects unmerged
  `*.fastbuild-new` files and unresolved update conflict markers.

### Deprecated

- `plugin:list`, which lists external CLI commands, is renamed `command:list`; the old name remains
  an alias until a later minor release.

## v0.24.0 — 2026-10-11

### Changed

- **Luas is now FastBuild**, maintained at [`fastagi/fastbuild`](https://github.com/fastagi/fastbuild).
  The Go module is `github.com/fastagi/fastbuild/api`, the CLI is `fastbuild`, environment
  variables use the `FASTBUILD_` prefix, and API keys start with `fastbuild_`. See `UPGRADING.md`
  for the full mapping.

### Removed

- Offset pages (`page`) on `GET /v1/audit-logs` and `GET /v1/operator/audit-logs`, deprecated in
  v0.23.0. Both endpoints return keyset pages only; a `page` parameter returns
  `400 COMMON.INVALID_INPUT`. The Go `ListForUser`, `ListAuditLogs`, `FindByUserID`, and `FindAll`
  audit methods are gone with them.

## v0.23.0 — 2026-10-10

### Added

- `DB_QUERY_EXEC_MODE` opts into pgx statement caching (`cache_statement`) for deployments that
  migrate in a maintenance window; the default stays `simple_protocol`. See `api/docs/DATABASE.md`.
- `SERVER_DIAGNOSTICS_ADDR` serves Go runtime profiles on a separate loopback-only listener; off by
  default.
- Cursor pages for `GET /v1/audit-logs` and `GET /v1/operator/audit-logs`: send `cursor` (empty for
  the newest page) and follow `meta.next_cursor`. They skip the per-page `COUNT(*)`; on a million
  audit rows the first page served about 38 times more requests and deep pages fell from up to
  0.5 s to about 2 ms. The Admin Console audit page uses them.
- `AUDIT_WRITE_MODE` (`async` by default, or `sync`) and a `ShutdownModule` assembly seam that the
  HTTP kernel calls after draining requests and before closing the database.
- The nightly k6 baseline seeds one million audit rows and budgets keyset history reads.

### Changed

- Request audit records are written in batches after the response by default, raising write-request
  throughput 50–70%. A record can take about 50 ms to appear in history; graceful shutdown writes
  every queued record.
- The `(user_id, id)` audit index replaces the single-column `user_id` index.
- TypeScript 6 in Web and Admin; lucide-react 1.x; React 19.3 and the Admin TanStack, i18next, and
  Zod minor updates; `x/crypto`, `x/sync`, and `gin-contrib/cors` updates unlocked by Go 1.26.
  golangci-lint 2.14.0 in CI.
- `DB_MAX_IDLE_CONNS` now defaults to `DB_MAX_OPEN_CONNS` instead of 10. The small idle pool
  reopened PostgreSQL connections whenever concurrency dipped; under load, p99 latency on the
  starter read paths fell from about 100 ms to about 10–20 ms and throughput rose about 40%.

### Security

- Go 1.26.9 replaces Go 1.25.13, which no longer receives fixes, closing 13 standard-library
  advisories (html/template, net/http, and others); `golang.org/x/net` 0.60.0 closes four more.
- `seroval` 1.6.3 (critical and high advisories, reached through TanStack Query devtools) and
  `source-map-js` 1.2.2 are pinned through pnpm overrides.

### Deprecated

- Offset pages (`page`) on `GET /v1/audit-logs` and `GET /v1/operator/audit-logs`; use `cursor`.

### Fixed

- Profile, profile update, and password change answered any database failure with
  `404 USER.NOT_FOUND`; only a missing account does now, and other failures are server errors.

## v0.22.0 — 2026-10-04

### Added

- `make init-project` (`fastbuild project:init`) renames a fresh scaffold copy: Go module path, package
  and Compose project names, display name, repository URL, and the default starter selection for the
  API, Web, Admin, and `make dev`. It records the source version in `.fastbuild-project.json`.

- Tag-driven releases: pushing `vX.Y.Z` runs `release.yml`, which requires the tag on `main` with
  a changelog section, builds and scans both images, attests the dependency and image SBOMs, and
  publishes the GitHub release. `make release-check VERSION=vX.Y.Z` verifies `main` before tagging.
- [`docs/scaffold/VERSIONING.md`](docs/scaffold/VERSIONING.md) defines version numbers and the deprecation process.
- [`deploy/kubernetes`](deploy/kubernetes/README.md): a hardened kustomize reference baseline for
  the API, workflow worker, Web, the pre-deploy migration job, and per-starter workers and
  retention CronJobs, validated against Kubernetes 1.30.
- `make perf` and a nightly `perf.yml` run a k6 baseline against a release build and PostgreSQL,
  failing when login, readiness, profile, API key, or audit log reads leave their p95 budgets; see
  [`api/docs/PERFORMANCE.md`](api/docs/PERFORMANCE.md).
- `make:module` writes an OpenAPI fragment for the generated routes; `corepack pnpm
  merge-fragment` adds it to `contracts/openapi.yaml` without reformatting the file, so a new
  starter passes the two-way route check without hand-written contract entries.
- The starter table in `api/internal/modules/README.md` and the skill index are generated from the
  starter manifests and skill metadata (`make starter-catalog`,
  `render-skill-index.py --write`), and checks fail when either drifts.
- A Web Playwright smoke test signs in through the API adapter; `e2e.yml` runs it next to the
  Admin Console suite.
- An `api/.env.example` drift test fails when configuration reads a variable the example omits.

### Changed

- The starter-catalog and migration-review checks read the Go module path from `api/go.mod`, so
  they keep working after a rename.
- With `LOG_JSON=true`, every API log line is JSON: GORM query errors and slow queries are
  structured (`database.query_failed`, `database.slow_query`), `log/slog` records go through the
  platform logger, the start-up banner is suppressed, and server and worker start lines are
  structured events.

### Security

- The login subject budget counts failed sign-ins per account: a correct password clears it and
  the username and email of one account share it.
- Sessions record their sign-in audience; operator routes reject sessions from the public login.
- Password-reset lookup and delivery run after the response, so its timing no longer reveals
  whether an account exists.
- A production operator cookie name must keep the `__Host-` prefix; plugin discovery times out.

### Fixed

- The workflow worker's PostgreSQL queue metrics no longer stop reporting while the queue is
  empty; a NULL oldest-task timestamp failed the scan.

### Removed

- The deprecated `ROLE.NOT_FOUND` error code, announced in v0.21.0; access roles use
  `PERMISSION.ROLE_NOT_FOUND`.

## v0.21.1 — 2026-10-04

### Fixed

- The Web BFF answered an invalid notification filter with `422 COMMON.VALIDATION_FAILED`; it now
  returns `400 COMMON.INVALID_INPUT`, as the API does.
- The API Compose verification rolled back only the newest migration and so checked the wrong
  table once the workflow-task migration was added; it now rolls back through the starter's own
  migration. The Container workflow passes again.

## v0.21.0 — 2026-10-04

The first release since v0.20.0. It turns the Admin Console into an operator console, makes every
HTTP operation machine-checkable, and adds a one-command local stack.

### Added

- **One-command development.** `make dev` starts PostgreSQL in Docker and runs the API, the Web
  application, and the Admin Console on the host with every optional starter, migrations, seed data,
  and a seeded platform operator. A dev container covers Codespaces and local containers.
- **Platform operator console.** The optional `operator` starter issues an HttpOnly Admin session
  with Origin and CSRF enforcement. Operators manage users, read the global audit log, edit app
  settings, and see system status, and, with the matching starters, inspect organizations and
  members, diagnose and replay webhook deliveries, and review the notification delivery ledger.
- **Complete OpenAPI contract.** All 92 operations are described; the route check fails in both
  directions, and Web and Admin assert at compile time that their schemas accept every documented
  body.
- **End-to-end tests.** Playwright drives the Admin Console against the real API; CI starts the
  stack with `make dev`.
- **Durable task operations** (`workflow:tasks`, `retry`, `cancel`, `prune`), PostgreSQL durable
  tasks, `make:module` generating a wired starter, starter-owned error mappings, a shared
  `FakeMailer`, starter selection commands, bounded audit retention, and a static TanStack Admin
  shell.

### Changed

- Body validation failures return `422 COMMON.VALIDATION_FAILED` with field errors; invalid input
  and zero IDs return `400`, as the global contract always stated.
- Released migrations are frozen SQL checked against a golden schema; `make wire-check` guards the
  generated Wire graph.
- The Web setting, usage, and webhook pages tolerate a larger server catalog instead of failing.
- PostgreSQL is the only database; CI verifies PostgreSQL 15 through 18.
- Dependabot runs monthly with grouped security updates; CI cancels superseded runs.

### Security

- Next.js 16.3.8 (three remote-code-execution advisories), Go 1.25.13, grpc 1.83.2,
  `golang.org/x/crypto` 0.55.0, patched transitive npm packages, and a patched Web base image;
  `make dependency-scan` and the image scans report no open findings.
- User profile and sign-in writes are column-scoped, so a racing write can no longer restore an old
  password, re-enable a disabled account, or undelete one.
- Email sign-in resolves to the email owner, and new usernames cannot contain `@`.
- Operator routes reject foreign origins on every method; webhook targets in IPv6 transition ranges
  are rejected; CLI plugins load only from `PATH`.

### Removed

- Unused API packages (`pkg/support`, `pkg/utils`, legacy infra wrappers), the MySQL grammar, the
  domain event system and service locator, and obsolete examples.
