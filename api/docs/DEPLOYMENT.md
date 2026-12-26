# Container and Deployment Contract

FastBuild provides a production-oriented API image and a local Compose stack. It does not choose a
cloud, registry, rollout controller, secret store, or migration orchestrator for downstream apps.

## Surface Ownership

| Surface | Owner | Contract |
|---|---|---|
| `Dockerfile` | API core | Builds the production image and defines runtime-safe defaults. |
| `docker-compose.yml` | Local development | Runs the API and PostgreSQL on loopback with replaceable local credentials. |
| `scripts/verify-container.sh` | Verification | Builds with reviewed material evidence and exercises the production image contract. |
| `scripts/verify-compose.sh` | Verification | Rebuilds the local worktree or reuses one explicitly verified image, then exercises PostgreSQL and startup. |
| `.github/workflows/container.yml` | CI | Runs the same container verifier when API or container sources change. |
| `fastbuild work` | API core | Runs the queue worker, built-in schedules, and selected delivery loops in one process. |
| `fastbuild notification:work` | Optional notification starter | Processes durable email deliveries with bounded database leases. |
| `fastbuild webhook:work` | Optional webhook starter | Processes signed outbound deliveries with bounded network calls and database leases. |
| [`deploy/kubernetes`](../../deploy/kubernetes/README.md) | Example | Hardened kustomize reference for the API, workers, retention jobs, migration job, and Web. |
| Production deployment manifests | Downstream app | Own secrets, network policy, replicas, migrations, rollout, and rollback. |

## Production Image

The image uses a multi-stage Go build and the distroless non-root runtime. The Dockerfile frontend,
Go builder, and distroless runtime use exact readable versions plus immutable multi-platform digests.
OCI labels carry the source, exact revision, version, and runtime-base digest. The image deliberately
does not copy `.env.example` or any `.env` file. Missing production configuration must fail at startup
rather than silently falling back to development values.

Image defaults:

```text
APP_ENV=production
APP_DEBUG=false
SERVER_MODE=release
SERVER_HOST=0.0.0.0
LOG_LEVEL=info
LOG_STDOUT=true
LOG_FILE_ENABLED=false
LOG_JSON=true
```

The image health check executes `/app/fastbuild health:check`, which probes
`http://127.0.0.1:${SERVER_PORT}/health/live` with a two-second deadline. Override the target only
with `HEALTHCHECK_URL` when the process genuinely listens elsewhere.

Build and verify the complete runtime contract:

```bash
make container-check
make compose-check
```

The verifier uses Buildx maximal metadata and requires the reviewed Dockerfile, builder, and runtime
digests in the BuildKit material set. It also checks OCI identity labels, the non-root user, image
health configuration, liveness, database-disabled readiness, JSON request logs on stdout, absence of
`/app/.env`, and a zero exit code after SIGTERM. Image-level SBOM, vulnerability, secret, EOL, and
downstream signing semantics live in [`../../docs/CONTAINER_SECURITY.md`](../../docs/CONTAINER_SECURITY.md).
Standalone `make compose-check` always rebuilds the current worktree so a stale local tag cannot
produce a false green result. In CI, the Compose verifier receives the explicit image tag built and
checked by the immediately preceding container step; a missing explicit image fails instead of
silently building a different artifact. It then starts PostgreSQL on random loopback ports, runs the
explicit local migration opt-in, waits for readiness, and completes a real starter registration.
When `OPTIONAL_STARTERS` contains `organization`, the same check also exercises PostgreSQL-backed
organization creation plus invitation create, duplicate conflict, list, revoke, and replacement
semantics without requiring an external email provider. It verifies the active organization CORS
preflight, required-header error, owner resolution, non-member non-disclosure, and current member
role against PostgreSQL. It then creates registered-user membership
fixtures and exercises the PII-minimized member directory, owner-only role mutation, account-delete
guard, admin removal, previous-owner leave, and a concurrent two-request ownership transfer. The
transfer gate requires exactly one `200`, one `403`, one persisted owner, and the previous owner
demoted to `admin`. A second concurrency gate races account deletion against organization creation;
either operation may win, but their status pair must be `201/409` or `204/404`, and a direct
PostgreSQL check must find zero memberships attached to soft-deleted users.
When `OPTIONAL_STARTERS` contains `notification`, the verifier also creates two isolated users,
inserts an internal publication with in-app and email deliveries, and exercises list, unread status,
channel validation, cross-user non-disclosure, preferences, and high-water read state over HTTP. It
runs one worker batch without provider credentials and requires the stable terminal result
`EMAIL.NOT_CONFIGURED`, verifies that no recipient or provider-response columns exist, rolls all
three notification tables down, reapplies them, and confirms the HTTP surface recovers.
When `OPTIONAL_STARTERS` contains `asset`, the verifier creates an upload intent, transfers bounded
bytes through the local token adapter, completes inspection, downloads and compares the attachment,
deletes it, verifies post-delete non-disclosure, and exercises the asset migration down/up cycle.
When it contains `organization,setting`, the verifier exercises public ETag revalidation, private
user/organization reads, strong versioned set/reset behavior, account cleanup, and migration
rollback/reapply. When it contains `organization,usage`, the verifier races exact replays and
hard-quota consumers, requires one accepted consume and durable denials at the limit, verifies
private user/organization summaries, account cleanup, receipt pruning, and migration rollback/reapply.
When it contains `organization,webhook`, the verifier creates a secret-bearing endpoint, proves
subsequent lists are secret-free, queues an idempotent fixed test event, dispatches one real local
HTTP attempt through the worker, verifies the minimized terminal ledger, and exercises the webhook
migration rollback/reapply cycle. The local receiver intentionally returns a non-success status; the
check proves transport and persistence behavior without pretending to validate an external consumer.

## Local Compose

`docker-compose.yml` is a development convenience, not a production manifest. It exposes API and
PostgreSQL ports on `127.0.0.1` by default, uses visibly local-only credentials, disables the optional
AI provider, and explicitly starts the single local API process with `fastbuild serve --migrate` after
PostgreSQL becomes healthy. This local opt-in is not the production migration strategy.

```bash
docker compose up --build --wait
docker compose down
```

Override local ports with `FASTBUILD_API_PORT` and `FASTBUILD_DB_PORT`. Override the local database credential
with `FASTBUILD_DB_PASSWORD`. Compose supplies a visibly local-only asset transfer key when the asset
starter is selected. Set `OPTIONAL_STARTERS=organization` to exercise the optional
ownership kernel, `OPTIONAL_STARTERS=notification` for notification persistence and HTTP state, or
`OPTIONAL_STARTERS=asset` for the private asset lifecycle using local object storage. Use
`OPTIONAL_STARTERS=organization,setting` for typed preferences or
`OPTIONAL_STARTERS=organization,usage` for trusted metering and quota checks. Use
`OPTIONAL_STARTERS=organization,webhook` for outbound delivery; Compose supplies a visibly local
encryption key and enables insecure/private targets only inside this development stack. The API
process and its local startup migration receive the same starter selection.
`ORGANIZATION_INVITATION_TTL` is forwarded to the API container and defaults to `168h`.
`docker compose down --volumes` also deletes local database data.

## Production Inputs

A downstream production deployment must inject at least:

- `CORS_ALLOW_ORIGINS`: explicit production browser origins.
- `CORS_ALLOW_HEADERS`: retain `Authorization` and `Organization-Id` when a cross-origin browser
  calls active-organization routes; FastBuild includes both in its default allow-list.
- `DB_DRIVER`, `DB_HOST`, `DB_PORT`, `DB_NAME`, `DB_USERNAME`, `DB_PASSWORD`, and a TLS-requiring
  `DB_SSLMODE` when the default database-backed starters remain installed. Budget
  `DB_MAX_OPEN_CONNS` per API, worker, and command replica against PostgreSQL or pooler capacity;
  see [`DATABASE.md`](DATABASE.md). Each API process that serves event streams holds one more
  connection, which cannot use a transaction-mode pooler; see [`REALTIME.md`](REALTIME.md).
- `SERVER_TRUSTED_PROXIES`: only exact ingress/load-balancer IPs or CIDRs when forwarding headers are
  trusted.
- `OPTIONAL_STARTERS`: one identical additive selection for every API replica, migration job, and
  seeder job, plus notification workers and asset cleanup jobs when selected. Omit or set empty when
  no optional starter is enabled.
- Authentication policy when the defaults do not match product requirements:
  `AUTH_SESSION_TTL`, `AUTH_SESSION_IDLE_TIMEOUT`, `AUTH_SESSION_TOUCH_INTERVAL`, and
  `AUTH_SESSION_RETENTION`. Schedule `fastbuild auth-session:prune --batch=500`, or run
  `fastbuild work` with `SCHEDULER_ENABLED=true`; no authentication signing secret exists.
- Audit retention policy: choose a reviewed cutoff from legal, privacy, security, and storage
  requirements, then schedule bounded `fastbuild audit:prune --before=<RFC3339> --batch=500` runs. FastBuild
  never selects or applies a universal audit retention period automatically.
- Asset deployments: `OBJECT_STORAGE_DRIVER=r2` plus the complete R2 secret group, exact provider
  CORS rules for browser PUT/GET, and a short lifecycle rule for `asset-uploads/`. Do not use a
  container filesystem as durable production storage.
- Mail deployments: a complete mail driver and, with `QUEUE_DRIVER=postgres`, a strong
  `MAIL_QUEUE_ENCRYPTION_KEY` and at least one queue worker (`work` or `workflow:work`) with the same
  mail settings. Password-reset, welcome, and invitation mail is delivered by that worker. See
  [`MAIL.md`](MAIL.md).
- Webhook deployments: a strong `WEBHOOK_ENCRYPTION_KEY`, dedicated worker replicas, restricted
  outbound egress, DNS/connection monitoring, and terminal-failure alerting. Never enable insecure
  HTTP or private targets in production.

Keep secrets in the deployment platform's secret store, not in the image, Compose file, repository,
command history, build arguments, or BuildKit metadata. Use secret mounts for build-only credentials.
Keep `/health/live` as the process liveness signal and `/health/ready` as the
traffic-readiness signal. The Docker image health check intentionally uses liveness so a temporary
database outage does not create a restart loop; an orchestrator should remove unready replicas from
traffic based on readiness.

Production logs belong on structured stdout. Collection, retention, rotation, compression, and
external storage are deployment responsibilities; the local file handler is not a production log
shipping system. See [`CONFIGURATION.md`](CONFIGURATION.md) for the typed configuration lifecycle
and [`DATABASE.md`](DATABASE.md) for database startup, pool, TLS, and query measurement ownership.

Run schema migration as an explicit pre-deploy job using the same image and production environment:

```bash
docker run --rm --entrypoint /app/fastbuild <runtime-env-arguments> <image> migrate --force
```

Do not run migrations independently in every application replica. The downstream deployment owns
serialization, failure handling, and rollback policy. Database mutation commands derive production
mode from the validated configuration snapshot; `db:migrate`, `db:rollback`, `db:reset`, and
`db:fresh` require an explicit `--force` in production. `serve --migrate` is rejected in production
because startup replicas are not a migration serialization mechanism. A mismatch in
`OPTIONAL_STARTERS` between the pre-deploy job and serving replicas is a deployment contract
violation: it can produce routes without tables or tables without owning runtime behavior.

## Worker Topology

Background work is the queue worker, the scheduler, and the delivery loops of the selected
starters. The same image runs it in either of two topologies.

| | Single worker | Separate workers |
|---|---|---|
| Processes | One `fastbuild work` | `workflow:work`, `notification:work`, `webhook:work`, plus scheduled prune jobs |
| Retention | Built-in schedules inside the worker (`SCHEDULER_ENABLED=true`) | External cron or CronJobs running the `*:prune` commands |
| Choose it when | The deployment is small and one process per concern is overhead | Delivery volume, egress policy, or resource limits differ per loop and each must scale or fail on its own |
| Kubernetes | `components/unified-worker` | `base/worker.yaml` with `components/{notification,webhook,asset,maintenance}` |

```bash
SCHEDULER_ENABLED=true /app/fastbuild work
```

`work` runs only the loops the configuration supports and logs them as `work.started`; see
[`WORKFLOW.md`](WORKFLOW.md#unified-worker) for `--only`, the shutdown contract, and the schedule
table. It needs the same database, secrets, and `OPTIONAL_STARTERS` snapshot as the HTTP replicas,
including the email, webhook, and object-storage settings of every selected starter. Give its
container a termination grace period longer than `QUEUE_WORKER_TIMEOUT` plus 15 seconds, and
restart it when it exits non-zero: one failed loop stops the whole process on purpose.

`work` may run with more than one replica. Row leases keep the queue and delivery loops safe, and
each scheduled prune holds a lease from the [lock capability](LOCK.md), so only one replica runs
it at a time. The lease needs the `locks` table, so run migrations before starting workers.

The topologies can be mixed while migrating. Running `work` together with the separate workers or
the maintenance CronJobs is harmless, because every loop is lease-based and every prune is
idempotent and bounded, but it is redundant: remove one side once the other is verified. Audit
retention is never scheduled in either topology.

The sections below describe each loop and job; they apply to both topologies.

## Notification Worker

When `notification` is selected and any publication requests the `email` channel, deploy the same
image as a separate long-running worker, or let `fastbuild work` run the same loop:

```bash
/app/fastbuild notification:work --batch=25 --poll=2s
```

Workers require the same database, email secrets, and `OPTIONAL_STARTERS` snapshot as HTTP replicas.
They may scale horizontally because row leases and lease-token completion prevent concurrent owners
from completing the same attempt. Provider calls are not readiness dependencies for the API
process. Monitor worker exits, terminal failure-code counts, oldest pending age, and processing rows
past lease expiry without logging recipients or notification content. Graceful `SIGTERM` stops new
batches and lets the current provider call obey its bounded context. See
[`NOTIFICATIONS.md`](NOTIFICATIONS.md) for retry, privacy, and removal semantics.

## Asset Cleanup Job

When `asset` is selected, run the same image periodically as a bounded cleanup job, unless
`fastbuild work` already runs the `asset:prune` schedule:

```bash
/app/fastbuild asset:prune --batch=100
```

The job requires the same database, R2 secrets, object-storage policy, and `OPTIONAL_STARTERS`
snapshot as HTTP replicas. Provider lifecycle rules on `asset-uploads/` remain defense in depth.
Monitor nonzero failed counts and oldest pending age without logging filenames, object keys, signed
URLs, checksums, or content. See [`ASSETS.md`](ASSETS.md) for lifecycle, recovery, and removal.

## Webhook Worker And Retention

When `webhook` is selected, deploy the same image as a separate long-running worker, or let
`fastbuild work` run the same loop:

```bash
/app/fastbuild webhook:work --batch=25 --poll=2s
```

Workers require the same database, encryption key, delivery policy, and `OPTIONAL_STARTERS` snapshot
as HTTP replicas. Row leases and lease-token completion allow horizontal scaling, while endpoint DNS
resolution and bounded receiver calls happen outside claim transactions. Restrict worker egress at
the deployment boundary and monitor oldest pending age, lease expiry, retry/terminal failure codes,
and automatic endpoint disables without logging URLs, DNS answers, payloads, secrets, signatures,
response bodies, or free-form network errors.

Run retention as a bounded scheduled job, unless `fastbuild work` already runs the
`webhook:prune` schedule:

```bash
/app/fastbuild webhook:prune
```

Operator replay is explicit through `webhook:replay`; automatic retries and replay preserve the
original message ID. See [`WEBHOOKS.md`](WEBHOOKS.md) for signing, retry, SSRF, privacy, rotation,
and removal semantics.

## Change Checklist

When changing container behavior:

1. Keep image defaults production-safe and Compose defaults local-only.
2. Do not copy environment files or credentials into the image.
3. Keep `health:check`, the Docker `HEALTHCHECK`, and actual health routes aligned.
4. Keep request logs visible through container stdout when file logging is disabled.
5. Run `make container-check`, the root image scan/SBOM commands, `docker compose config --quiet`, and
   the normal API verification tier.
6. Run `make compose-check` when Compose, migrations, database startup, or default starters change.
7. Keep digest, material-expectation, OCI-label, CI evidence, and governance updates in one review.
