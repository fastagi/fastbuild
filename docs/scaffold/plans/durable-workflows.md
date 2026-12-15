# Durable Workflows

Status: implementation plan for the durable-workflow layer on the PostgreSQL workflow queue.

Plan standard: [BUSINESS_IMPLEMENTATION_PLAN_STANDARD.md](../../BUSINESS_IMPLEMENTATION_PLAN_STANDARD.md).
Builds on [runtime-after-commit-unified-worker-test-templates.md](runtime-after-commit-unified-worker-test-templates.md)
(`database.RunInTransaction`, `fastbuild work`, built-in schedules).

## 1. Executive Summary and Scope

**Capability.** A starter module describes a long task as an ordinary Go function made of named
steps. The framework runs it to the end across process restarts, deploys, retries, sleeps of any
length, and waits for an outside event, without holding anything in memory while it waits.

**Problem.** The queue runs one job at most a few times and forgets it. An AI product needs tasks
that take many steps (model calls, tool calls), stop for a human approval or a webhook callback,
and follow up days later. Written as plain queue jobs, each of those needs a hand-made state
table, and a crash between two side effects repeats or loses work.

**In scope.** Start and start-once, named checkpointed steps with per-step retry, durable sleep,
single-value tokens that wait for an outside event with a timeout, transactional resume, cancel,
recorded status and failure, recovery of runs whose wake-up was lost, pruning, operator commands,
an in-memory engine for unit tests, and documentation of the rules for changing workflow code.

**Non-goals.** No HTTP API and no UI. No parallel step fan-out, no child workflows, no signals
other than single-value tokens, no queries into a running handler, no cron-started workflows
(a schedule may call `Start`), no saga or compensation helper (a handler may catch a step error
and run its own compensating steps), no per-tenant fairness, no metrics beyond structured logs,
no exactly-once side effects (steps are at-least-once and get a stable idempotency key).

**Affected deployable units.** `api/` only. No contract under `packages/contracts/` changes.

**Success signal.** The PostgreSQL tests in section 12 pass, including under `-race`, and a
worked example compiles and runs as a test.

## 2. Actors and Access Surfaces

| Actor | Goal | Entry points | Read scope | Mutation scope | Approval | Denial |
|---|---|---|---|---|---|---|
| Starter module code | Run a long task reliably | Go API of `internal/capabilities/workflow/durable` | Runs it started (by ID) | Start, start-once, resume a token, cancel | None | Go sentinel errors; no HTTP |
| Queue worker (`work`, `workflow:work`) | Advance runs | `DurableRunAdvance` queue job | Run and its steps | Lease, checkpoints, status | None | Job error, queue retry |
| Scheduler | Repair and clean up | `workflow:runs:recover`, `workflow:runs:prune` schedules | Run rows | Re-enqueue wake-ups, delete finished runs | None | Logged `schedule.run_failed` |
| Operator | Diagnose and repair | `workflow:runs`, `workflow:runs:show`, `:retry`, `:cancel`, `:prune`, `:recover` | All runs; never inputs or results | Retry a failed run, cancel, prune | Shell access to the deployment | Command error text |

There is no end-user surface. A module that exposes a run to a user owns that route, its
authorization, and its tenant check; this capability stores no tenant column and makes no
authorization decision. Token IDs are random UUIDs and are safe to place in a callback URL, but
the module that accepts the callback still authenticates the caller.

## 3. End-to-End Workflows

Execution model: every advance of a run is one queue job. The worker calls the workflow handler
from the top. A step that already has a recorded result returns it without running. The first
step without a result runs, its result is checkpointed, and the handler continues. When the run
must wait, the job ends; a later job calls the handler from the top again.

```text
module            engine                 workflow_runs / steps        queue            worker
  | Start(in) ----> | insert run (pending) ----------> |                 |                |
  |                 | enqueue DurableRunAdvance -------------------------> |                |
  | <--- run ID --- | (one transaction with the caller's writes)          |                |
  |                 |                                  |                 | claim job ---> |
  |                 | <-------------------------------------- Advance(run) ------------- |
  |                 | claim run lease (fencing+1) ---> |                 |                |
  |                 | handler from top: recorded steps return, next step runs            |
  |                 | checkpoint step (fenced) ------> |                 |                |
  |                 | Sleep: suspend + delayed job ---> | --------------> |                |
  |                 | (job ends; nothing in memory)    |                 | ... later ...  |
  |                 | <-------------------------------------- Advance(run) ------------- |
  |                 | finish completed/failed (fenced) |                 |                |
```

1. **Start.** Precondition: the workflow name is registered on the engine. The input is encoded as
   JSON. One transaction inserts the run as `pending` and enqueues the advance job. Inside
   `database.RunInTransaction` both follow the caller's commit or rollback. Returns the run ID.
2. **Start-once.** Same, with an idempotency key unique per workflow name. A second call returns
   the first run's ID and `created=false`, writes nothing, and enqueues nothing.
3. **Step.** `Do(run, name, fn)` counts the attempt, runs `fn`, and stores the JSON result under
   the run's lease. On error it retries with backoff by suspending the run; a fatal error or an
   exhausted budget records the step as `failed` and returns a `StepError` to the handler.
4. **Sleep.** `Sleep(run, name, d)` records the wake time, suspends the run as `sleeping`, and
   enqueues a delayed job in the same transaction.
5. **Wait.** `NewToken` records a pending token with a deadline. `Token.Wait` returns the value if
   it already arrived, returns `ErrWaitTimedOut` after the deadline, and otherwise suspends the
   run as `waiting` until the deadline.
6. **Resume.** `Resume(ctx, engine, tokenID, value)` stores the value on a pending token and, when
   the run is waiting, enqueues an advance job; inside `database.RunInTransaction` it takes
   effect only on commit. It reports `delivered`, `closed`, or `not found`.
7. **Cancel.** An idle run becomes `canceled` at once. A run being advanced gets a cancel request;
   its handler context is canceled at the next heartbeat and no later checkpoint is accepted.
8. **Finish.** The handler's return value becomes the JSON output (`completed`), or its error
   becomes the recorded failure (`failed`) with the step that caused it.
9. **Operator retry.** A failed run returns to `pending`; the step named as the cause is cleared
   so it runs again, and every completed step keeps its result.

Rejection and recovery paths are in sections 6 and 9.

## 4. Module Decomposition

| Module | Responsibility | Inputs | Outputs | Data ownership | Dependencies | Consumers | Priority |
|---|---|---|---|---|---|---|---|
| `internal/capabilities/workflow/durable` | Run lifecycle, step checkpoints, leases, tokens, recovery, pruning | Go API calls, `DurableRunAdvance` jobs | Run and step rows, queue jobs, log events | Sole writer of `workflow_runs`, `workflow_run_steps` | `internal/capabilities/workflow` (queue), GORM | Starter modules, schedules, CLI | 1 |
| `internal/capabilities/workflow/durable/durabletest` | In-memory engine with a controllable clock for unit tests | Test code | Engine | None | `durable` | Module tests | 2 |
| `internal/capabilities/workflow` (existing) | Queue; gains a job factory and a driver clock | — | — | `workflow_tasks` (unchanged) | — | `durable` | 1 |
| `internal/infra` provider | Builds the engine from the startup snapshot | Config, database | `*durable.Engine` on `app.Application` | None | `durable`, `database` | Wire graph | 1 |
| `internal/bootstrap/schedules` | Registers recovery and pruning | Scheduler ticks | Calls engine | None | Engine | `work`, schedule commands | 2 |
| `internal/infra/console/commands` | Operator commands | CLI arguments | Tables, log events | None | Engine | Operators | 2 |

**Why a capability and not a plugin or starter.** It owns no route and no product rule
(`api/AGENTS.md`: a technical capability without product ownership). It needs fenced writes in
the same transaction as queue rows, so it sits next to the queue. Its tables are a core-owned
migration like `workflow_tasks`, because any starter may depend on it and a starter-owned table
would force that starter into every deployment. The package is a sub-package so the queue package
does not grow, and `capabilities/` import rules hold: it imports only the queue package and
third-party libraries. The composition root injects transactions, the same way the queue gets them.

**Exclusions.** The capability does not authorize callers, does not know tenants, does not publish
events, and does not deliver webhooks or notifications (their ledgers stay as they are, ADR 0009).

## 5. Domain Model and Persistence

Vocabulary: a **workflow** is a registered name plus a handler. A **run** is one execution with
one input. A **step** is a named unit inside a run; its kind is `step` (runs code), `sleep`, or
`wait` (a token). An **advance** is one call of the handler under a lease.

### `workflow_runs` (owner: `durable`)

| Column | Type | Notes |
|---|---|---|
| `id` | uuid PK | Generated by the engine |
| `workflow` | varchar(128) not null | Registered name; immutable |
| `queue` | varchar(128) not null | Queue that carries this run's jobs; immutable |
| `idempotency_key` | varchar(128) null | Start-once key |
| `status` | varchar(20) not null | Check: `pending`, `running`, `sleeping`, `waiting`, `completed`, `failed`, `canceled` |
| `input` | jsonb not null | Immutable |
| `output` | jsonb null | Set when completed |
| `failed_step` | varchar(128) not null default '' | Step whose error failed the run, if any |
| `error_message` | varchar(2000) not null default '' | Truncated failure text |
| `wake_at` | timestamptz null | When an advance job is due; null when terminal |
| `lease_token` | varchar(64) not null default '' | Owner of the current advance |
| `lease_expires_at` | timestamptz null | |
| `fencing_token` | bigint not null default 0 | Increases on every claim |
| `advances` | bigint not null default 0 | Claims so far, for diagnosis |
| `cancel_requested_at` | timestamptz null | |
| `created_at`, `updated_at` | timestamptz not null | |
| `finished_at` | timestamptz null | Set on a terminal status |

Indexes: unique `(workflow, idempotency_key)` where the key is not null; `(status, wake_at)` for
recovery; `(finished_at)` where not null for pruning; `(created_at)` for listing.

### `workflow_run_steps` (owner: `durable`)

| Column | Type | Notes |
|---|---|---|
| `id` | uuid PK | For a `wait` step this is the token ID |
| `run_id` | uuid not null | FK to `workflow_runs(id)` on delete cascade |
| `name` | varchar(128) not null | Unique within the run: unique `(run_id, name)` |
| `kind` | varchar(10) not null | Check: `step`, `sleep`, `wait` |
| `status` | varchar(20) not null | Check: `pending`, `completed`, `failed`, `timed_out` |
| `attempts` | bigint not null default 0 | Started attempts of a `step` |
| `result` | jsonb null | Step result or token value |
| `error_message` | varchar(2000) not null default '' | Last error of a `step` |
| `wake_at` | timestamptz null | Retry not before / sleep end / wait deadline |
| `created_at`, `updated_at` | timestamptz not null | |

Retention: finished runs are deleted with their steps by `workflow:runs:prune` (default 720h after
`finished_at`, batch 1,000). Unfinished runs are never pruned. No soft delete, no seed data.
Migration `2026_12_06_000000_create_workflow_runs_tables` is expand-only frozen SQL; `Down` drops
both tables. It is registered in `coreMigrations`. No backfill.

### Invariants

1. A step name is unique within a run. Using a name twice in one advance fails the run with
   `ErrDuplicateStep`. A name recorded with another kind fails the run with `ErrStepKindChanged`.
2. A completed step never runs again. Its stored JSON is the value every later advance sees; the
   first execution also returns the value decoded from that JSON, so both see the same thing.
3. Only the holder of the current lease writes a checkpoint, suspension, or final status. Every
   such write checks `lease_token` and `fencing_token` in the same transaction.
4. At most one advance of a run is in flight. A claim succeeds only when no unexpired lease exists.
5. A terminal run never changes, except `failed` to `pending` by operator retry.
6. A step's idempotency key is `<run-id>:<step-name>` and is the same on every attempt.
7. A token accepts at most one value. The first resume wins.
8. A run that is not terminal always has a way forward: a queued job, a live lease, or a `wake_at`
   the recovery sweep will act on.

## 6. State Machine

Run status:

| From | Event | To | Guard |
|---|---|---|---|
| — | Start | `pending` | Workflow registered |
| `pending`, `sleeping`, `waiting`, `running` (lease expired) | Claim | `running` | `wake_at` due, no cancel request |
| `running` | Sleep or step backoff | `sleeping` | Lease held |
| `running` | Token wait | `waiting` | Lease held and the token is still pending |
| `running` | Advance budget used, shutdown, or unknown workflow | `pending` | Lease held |
| `running` | Handler returns a value | `completed` | Lease held, no cancel request |
| `running` | Handler returns an error, or a fatal engine error | `failed` | Lease held, no cancel request |
| `pending`, `sleeping`, `waiting` | Cancel | `canceled` | — |
| `running` | Cancel | `running` + cancel request, then `canceled` | Next fenced write or expired lease |
| `failed` | Operator retry | `pending` | — |

`completed` and `canceled` are final. Step status: `pending` to `completed`, `failed`, or
`timed_out`; operator retry deletes the one `failed` step named by `failed_step`.

## 7. HTTP Contract

Not applicable: the capability has no HTTP surface, adds no route, and changes no file under
`packages/contracts/`. No stable `error_code` is added; callers receive the Go sentinel errors
below and a module that exposes them maps them to its own `error_code` values.

Public Go API (package `durable`):

```go
func Register[In, Out any](e *Engine, name string, fn func(run *Run, in In) (Out, error)) *Workflow[In, Out]
func (w *Workflow[In, Out]) Start(ctx context.Context, in In, opts ...StartOption) (runID string, err error)
func (w *Workflow[In, Out]) StartOnce(ctx context.Context, key string, in In, opts ...StartOption) (runID string, created bool, err error)
func (w *Workflow[In, Out]) Result(ctx context.Context, runID string) (out Out, status Status, err error)

func Do[T any](run *Run, name string, fn func(ctx context.Context) (T, error), opts ...StepOption) (T, error)
func Sleep(run *Run, name string, d time.Duration) error
func NewToken[T any](run *Run, name string, timeout time.Duration) (Token[T], error)
func (t Token[T]) ID() string
func (t Token[T]) Wait(run *Run) (T, error)
func Resume[T any](ctx context.Context, e *Engine, tokenID string, value T) (ResumeResult, error)

func Fatal(err error) error                       // never retried
func WithRetry(policy RetryPolicy) StepOption     // MaxAttempts, InitialBackoff, MaxBackoff, Multiplier
func CurrentStep(ctx context.Context) (StepInfo, bool) // RunID, Name, Attempt, IdempotencyKey

func (e *Engine) Cancel(ctx context.Context, runID string) error
func (e *Engine) Get(ctx context.Context, runID string) (RunDetail, error)
func (e *Engine) List(ctx context.Context, filter ListFilter) ([]RunSummary, error)
func (e *Engine) Retry(ctx context.Context, runID string) error
func (e *Engine) Recover(ctx context.Context, limit int) (int, error)
func (e *Engine) Prune(ctx context.Context, before time.Time, batch int) (int64, error)
func (e *Engine) Advance(ctx context.Context, runID string) error
```

Errors: `ErrSuspended` (returned by `Do`, `Sleep`, `Wait` when the advance must end; the handler
returns it), `ErrWaitTimedOut`, `ErrDuplicateStep`, `ErrStepKindChanged`, `ErrResultDecode`,
`ErrWorkflowNotRegistered`, `ErrRunNotFound`, `ErrRunNotRetryable`, `ErrRunFinished`,
`ErrUnavailable` (no database), and `*StepError` (a step failed for good).

Behavioral pseudocode for the mutations:

```text
COMMAND Start(workflow, input, key?)
  VALIDATE workflow registered, input encodes as JSON, key length <= 128
  BEGIN TRANSACTION (join the caller's when present, under a savepoint)
    INSERT workflow_runs (pending, wake_at = now) ON CONFLICT (workflow, idempotency_key) DO NOTHING
    IF no row inserted: LOAD existing id; RETURN (id, created = false)
    ENQUEUE DurableRunAdvance(run id) on the run's queue
  COMMIT
  RETURN (id, created = true)

COMMAND Advance(run id)
  finalize canceled when a cancel request exists and no lease is live
  CLAIM: UPDATE workflow_runs SET status = running, lease, fencing_token + 1
         WHERE id AND not terminal AND wake_at <= now AND cancel_requested_at IS NULL
           AND (no lease OR lease expired)
  IF not claimed: RETURN nil (finished, busy, or not due)
  IF workflow not registered: release to pending; RETURN ErrWorkflowNotRegistered
  LOAD steps; start heartbeat; call handler from the top
  each checkpoint: BEGIN TRANSACTION; fenced UPDATE of the run row; upsert step; COMMIT
  suspend: BEGIN TRANSACTION; fenced UPDATE (status, wake_at, lease cleared); upsert step;
           ENQUEUE delayed DurableRunAdvance; COMMIT
  finish: fenced UPDATE (completed + output | failed + failed_step + error_message)
  RETURN nil

COMMAND Resume(token id, value)
  BEGIN TRANSACTION (join the caller's when present, under a savepoint)
    LOAD step WHERE id = token AND kind = wait; IF missing RETURN not found
    UPDATE workflow_runs SET wake_at = now when waiting WHERE id = run AND not terminal (row lock)
    IF no row: RETURN closed
    UPDATE step SET completed, result = value WHERE id = token AND status = pending
    IF no row: RETURN closed
    IF the run was waiting: ENQUEUE DurableRunAdvance(run id)
  COMMIT
  RETURN delivered

COMMAND Cancel(run id)
  BEGIN TRANSACTION
    UPDATE workflow_runs SET cancel_requested_at = now,
      status = canceled when no live lease WHERE id AND not terminal
  COMMIT
  RETURN nil, ErrRunFinished, or ErrRunNotFound
```

## 8. Authorization

Not applicable inside the capability: it has no caller identity. The module that calls `Start`,
`Resume`, or `Cancel` authorizes its own caller first and stores any tenant reference in the
workflow input or its own tables. Operator commands rely on deployment shell access, like the
existing `workflow:*` commands.

## 9. Asynchronous Work, Events, Concurrency, and Recovery

| Work | Trigger | Idempotency | Retry | Recovery |
|---|---|---|---|---|
| `DurableRunAdvance` job | Start, suspend, resume, retry, recovery | Any number of jobs per run is safe: an advance without a claim does nothing | Queue retries a job that returns an error (5 attempts) | Recovery sweep |
| `workflow:runs:recover` | Every minute, advisory lock | Re-enqueue is harmless | Next tick | — |
| `workflow:runs:prune` | Hourly at :37, advisory lock | Delete is idempotent | Next tick | One-shot command with a larger batch |

No domain event is published and no outbox is added: the queue row written in the same
transaction is the outbox.

**Two workers, one run.** Duplicate jobs for one run are normal (resume plus timeout, recovery).
The claim is a single conditional `UPDATE`; the loser sees no row and returns. The winner's lease
is extended by a heartbeat every third of the lease and at every checkpoint. If a worker stalls
past its lease, another worker claims with a higher fencing token and the stalled worker's next
write matches no row; it stops with no further writes. Its in-flight step may still finish its
side effect, which is why steps are at-least-once.

**Crash between a step and the next advance.** The checkpoint is committed, the lease expires,
recovery re-enqueues, the next advance returns the recorded result and continues.

**Crash after a side effect and before the checkpoint.** The step has a counted attempt and no
result, so it runs again with the same idempotency key. Step code passes that key to the system
it calls. A step whose last allowed attempt never finished is recorded as failed.

**Resume racing a wait.** Resume and the suspending advance both lock the run row before touching
the token step. Either the resume commits first and the advance sees the value and continues, or
the suspension commits first and the resume sees `waiting` and enqueues a job.

**Resume before the wait is reached.** The value is stored on the token; `Wait` returns it without
suspending.

**Lost wake-up.** A run is recoverable when it is not terminal and either its lease expired more
than the grace period ago (`running`) or its `wake_at` passed more than the grace period ago
(other states). Recovery sets it to `pending`, `wake_at = now`, and enqueues a job, for at most
`limit` runs per sweep. Default grace: 2 minutes.

**Unknown workflow name.** A worker running older code releases the run and returns an error so a
newer worker can take it. The run is never failed for this reason.

**Shutdown.** A canceled job context ends the advance without recording a step failure; the
counted attempt is refunded and the run returns to `pending`.

**Failure behavior summary.**

| Failure | Result |
|---|---|
| Step returns an error | Retry with backoff until `MaxAttempts` (default 3; 1s, doubling, cap 5m) |
| Step returns `Fatal(err)` or exhausts attempts | Step `failed`; `Do` returns `*StepError`; the handler may handle it or return it |
| Handler returns an error | Run `failed`; `error_message` and `failed_step` recorded |
| Handler or step panics | Recovered; treated as an error with the panic text |
| Step result does not decode into the current type | Run `failed` with `ErrResultDecode` (fix the code, then retry the run) |
| Token wait passes its deadline | `Wait` returns `ErrWaitTimedOut`; the handler decides |
| Queue job fails five times | Task `failed` in the queue; the run is picked up by recovery |
| Queue driver is `sync` or `memory` | Runs still live in PostgreSQL; delayed wake-ups under `sync` are left to recovery; production uses `postgres` |

## 10. Security, Privacy, and Operations

- Inputs, step results, and token values are application data. Operator commands never print
  them; they print names, statuses, counts, times, and error text.
- Error text is stored (2,000 characters) and shown by `workflow:runs:show`. Step code must not
  put secrets in error messages, as with any logged error.
- Token IDs are unguessable but are not credentials; the receiving module authenticates callbacks.
- No audit entry is written by the capability. The operator commands log
  `workflow.run_retried`, `workflow.run_canceled`, `workflow.runs_pruned`, `workflow.runs_recovered`.
- Engine log events: `workflow.run_started`, `workflow.run_completed`, `workflow.run_failed`,
  `workflow.run_canceled`, `workflow.step_retry_scheduled`, `workflow.run_lease_lost`.
  Labels are workflow name, run ID, and step name; never data.
- Bounds: list limit 200, prune batch 10,000, recovery batch 500, names and keys 128 characters,
  one advance yields after half the worker timeout, a step must finish within the worker timeout.
- Rollout: the migration only adds tables. Old binaries ignore them. Rollback: `Down` drops both
  tables; runs in flight are lost, so drain or cancel them first.

### Versioning rules across deploys

Steps match by name. Adding a step is safe: a run that is past that point never sees it, a run
that has not reached it runs it. Renaming a step runs it again under the new name. Removing a
step leaves an unused record. Reordering steps is safe when they do not depend on each other. A
changed result type must still decode the JSON stored by the old code. Changing a step's kind
under the same name fails the run. Workflow names are stored; rename a workflow only after its
runs finish.

## 11. Browser Surface

Not applicable: no Web or Admin change.

## 12. Test and Verification Strategy

PostgreSQL tests (`*_postgres_test.go`, controllable clock, real queue rows):

| Proof | Test |
|---|---|
| Completed steps are not re-run after a crash between a checkpoint and the next advance | `TestPostgresCompletedStepsAreNotRerunAfterCrash` |
| Crash after the side effect, before the checkpoint, re-runs with the same idempotency key | `TestPostgresCrashBeforeCheckpointRerunsWithSameIdempotencyKey` |
| Sleep survives a worker restart | `TestPostgresSleepSurvivesWorkerRestart` |
| Wait and resume; resume before wait; timeout | `TestPostgresWaitResume*` |
| Resume inside a rolled-back transaction has no effect | `TestPostgresResumeRollsBackWithTransaction` |
| Start-once; start inside a transaction | `TestPostgresStartOnce`, `TestPostgresStartFollowsTransaction` |
| Cancel idle and running | `TestPostgresCancel*` |
| Two workers racing on one run | `TestPostgresConcurrentAdvanceRunsStepOnce`, `TestPostgresStaleLeaseCannotCheckpoint` |
| Lost wake-up recovery | `TestPostgresRecoverReenqueuesLostWakeUp` |
| Retry from the failed step | `TestPostgresRetryResumesFromFailedStep` |
| Retry with backoff, fatal, duplicate name, prune | named tests in the same file |

Also: the same engine behaviors against the in-memory store, the worked example as `Example`
tests, a composition test in `internal/infra` that runs the real migration, real
`database.RunInTransaction`, and a real queue worker, schedule and CLI unit tests, and the golden
schema.

Commands: targeted `go test` and `go test -race` on the new packages with
`FASTBUILD_TEST_POSTGRES_DSN`, tier 1 for edited packages, `make wire-check`,
`make route-catalog-check`, the golden schema test, root `make governance`.

## 13. Delivery Plan

1. Plan (this file).
2. Migration, golden schema, core registration.
3. Queue additions (job factory, driver clock), engine, PostgreSQL store, memory store, typed API,
   tests.
4. Provider on `app.Application`, schedules, operator commands, tests.
5. Documentation (`api/docs/DURABLE_WORKFLOWS.md`, links from `WORKFLOW.md` and `api/AGENTS.md`),
   `CHANGELOG.md`.

Each slice leaves its own tests passing.

## 14. Acceptance Criteria

- Every row of the proof table in section 12 passes against PostgreSQL 16, and the new packages
  pass `go test -race`.
- A workflow started inside a rolled-back transaction does not exist; one started inside a
  committed transaction runs.
- `workflow:schedule:list` shows `workflow:runs:recover` and `workflow:runs:prune`.
- `workflow:runs`, `workflow:runs:show`, `workflow:runs:retry`, `workflow:runs:cancel`,
  `workflow:runs:prune`, and `workflow:runs:recover` exist and never print inputs or results.
- No route is added (`make route-catalog-check` unchanged) and `make governance` passes.

## 15. Open Decisions

None blocking. Recorded assumptions, all reversible:

- Recovery grace of 2 minutes and a one-minute sweep; both are constants that can become settings.
- One advance may run several steps and yields after half of `QUEUE_WORKER_TIMEOUT`.
- Retention of finished runs matches finished tasks (720h).
- No metrics yet; log events only.

## 16. Readiness

readiness: READY WITH RECORDED ASSUMPTIONS
