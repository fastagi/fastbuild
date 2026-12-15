# Runtime Plan: After-Commit Side Effects, Unified Worker, Test Database Templates

Reduced plan per [BUSINESS_IMPLEMENTATION_PLAN_STANDARD.md](../../BUSINESS_IMPLEMENTATION_PLAN_STANDARD.md) §1.
No public HTTP contract, authorization rule, or table changes. Only `api/` changes, plus deployment
docs and manifests.

## Why

Three framework gaps, found while comparing FastBuild with another full-stack Go framework:

1. A side effect started inside a database transaction (async event handler, queued job) can run
   even when the transaction rolls back, or before its rows are visible.
2. A full deployment needs one process per worker (`workflow:work`, `webhook:work`,
   `notification:work`) plus one external cron entry per `*:prune` command. The in-app scheduler
   exists but registers nothing.
3. Each feature test creates a database and runs every migration, which dominates API test time.

## Workstream A — Transaction-aware side effects

Owner: `api/internal/infra/database`, `api/internal/infra/events`, `api/internal/capabilities/workflow`.

- Add one transaction owner helper that binds the transaction to the context, collects after-commit
  hooks, runs them once after the outermost commit, and discards them on rollback.
- Add `AfterCommit(ctx, fn)`: defer `fn` when `ctx` carries a transaction, otherwise run it now.
- Move the two existing transaction owners (`modules/user/repository.go`,
  `modules/permission/repository.go`) onto the helper.
- Event bus: async handlers and `PublishAsync` wait for commit when published with a transaction
  context. Synchronous handlers keep running in the caller's transaction.
- Queue: the PostgreSQL driver already inserts through the context transaction. The `sync` and
  `memory` drivers defer the push until after commit, through an after-commit function injected in
  `QueueRuntimeConfig` (`capabilities/workflow` keeps importing only `pkg/`).
- Fix found on the way: bind the queue payload as text so enqueue works under `simple_protocol`,
  the default query mode.

Acceptance:

- A rolled-back transaction runs no hook, no async handler, and leaves no queued task.
- A committed transaction runs each hook exactly once, after the rows are visible on another
  connection.
- Nested owners share the outermost transaction's hooks.
- Outside a transaction, behavior is unchanged.

## Workstream B — One worker process and built-in schedules

Owner: `api/internal/infra/console/commands`, `api/internal/bootstrap/operatorcommands`, `deploy/`.

- Add `fastbuild work`: one process that runs the queue worker, the scheduler loop, and the webhook
  and notification delivery loops for the starters that are selected. `--only=` narrows it.
  One loop failing stops the process with a non-zero exit so the supervisor restarts it.
- Register built-in schedules for the bounded prune operations (`auth-session`, `ratelimit`,
  `asset`, `webhook`, `usage`, `workflow`). `audit:prune` stays manual: its retention is a
  compliance decision.
- A scheduled prune takes a PostgreSQL advisory lock so only one replica runs it.
- Existing commands, flags, and Kubernetes components keep working. Delivery ledgers (webhook
  outbox, notification deliveries) are not moved onto the generic queue: they already commit with
  the business write and own replay and auto-disable behavior (ADR 0009).
- Add a Kubernetes component for the single-worker deployment and update `DEPLOYMENT.md`,
  `WORKFLOW.md`.

Acceptance:

- `fastbuild work --only=...` rejects unknown names and unselected starters with a clear error.
- With all loops enabled, SIGTERM stops every loop within the configured timeout and exits zero.
- Each schedule is listed by a command and can be disabled with `SCHEDULER_ENABLED=false`.
- Two processes running the same due prune execute it once.

## Workstream C — Migrated database templates for tests

Owner: `api/internal/infra/testing`, `api/tests/feature`.

- Build one migrated template database per test process and starter selection, then create each
  test database with `CREATE DATABASE ... TEMPLATE ...`. Isolation stays one database per test, so
  no existing test changes meaning.
- Remove templates at process end and reap stale `fastbuild_*` test databases left by killed runs.
- Record the feature suite's wall time before and after.

Acceptance:

- `go test ./tests/feature/...` passes with the same test count and is measurably faster.
  Measured: 3.8s to 2.75s for 13 tests. The remaining cost is bcrypt in the user starter, not
  the database, and is out of scope here.
- Tests that validate migrations themselves still run real migrations.
- No test database or template remains after a normal run.

## Verification

Each workstream: focused `go test` for the edited packages against disposable PostgreSQL, then
`run-tiers.sh 1` for its scope. After integration: `make wire-check`, `make route-catalog-check`,
`make test`, `make test-race-critical` (lifecycle changed), and `make governance` once.

## Out of scope

Durable multi-step workflows (planned next, depends on A and B), declarative route permissions,
handler signature changes.
