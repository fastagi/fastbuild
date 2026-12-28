# Workflow Queue Capability

The workflow queue is a reusable technical capability. It remains independent of product modules
and supports both lightweight local execution and PostgreSQL-backed durable workers.

The implementation lives in `internal/capabilities/workflow`; there is no separate queue or
scheduler package.

A task with several steps, a long sleep, or a wait for an outside event belongs in a durable
workflow, which runs on this queue: see [DURABLE_WORKFLOWS.md](DURABLE_WORKFLOWS.md).

## Driver Matrix

| Driver | Execution | Persistence | Intended use |
|---|---|---|---|
| `sync` | Runs the job in the caller | None | Local development, tests, simple inline work |
| `memory` | Bounded FIFO consumed by workers | Process memory only | Local async development and single-process prototypes |
| `postgres` | Leased worker execution | PostgreSQL | Durable production tasks and horizontally scaled workers |

Both drivers honor cancellation while waiting for a delayed dispatch. The memory driver also honors
context cancellation while blocked on a full or empty queue.

## Transactional Enqueue

A job dispatched with a context that carries a database transaction (one owned by
`database.RunInTransaction`, see [DATABASE.md](DATABASE.md#transactions-and-after-commit-side-effects))
follows that transaction:

| Driver | Inside a transaction | On rollback |
|---|---|---|
| `postgres` | The `workflow_tasks` row and the idempotency lookup use the caller's transaction, so the task commits atomically with the business write and is invisible to workers until then | The row never exists |
| `memory` | The push (or the start of the delay) waits for the commit | The job is dropped |
| `sync` | The job executes after the commit, outside the transaction | The job never runs |

- Only `postgres` is atomic with the business write. For `sync` and `memory` a crash between the
  commit and the deferred push loses the job, which matches their non-durable contract.
- A deferred `sync` or `memory` dispatch returns nil before the push happens. A later failure, such
  as a `sync` job's handler error or a closed driver, cannot reach the caller and is logged as
  `workflow.deferred_enqueue_failed`. A deferred `memory` push into a full queue waits on the
  committing goroutine until a worker frees a slot or the driver closes; the request deadline no
  longer bounds it.
- An idempotency-key collision inside a transaction does not abort it: the insert runs under a
  savepoint, and the existing task ID (or `ErrIdempotencyConflict`) is returned as usual.
- Without a transaction in the context every driver behaves as before.

The capability does not import the database package. The composition root injects both behaviors
through `workflow.QueueRuntimeConfig`: `TransactionResolver` (`database.TransactionFromContext`) for
the `postgres` driver and `AfterCommit` (`database.AfterCommit`) for `sync` and `memory`. Leaving a
field nil keeps the non-transactional behavior. Drivers constructed directly take
`workflow.WithTransactionResolver` and `workflow.WithAfterCommit`.

## Debounced Jobs

A job that implements `JobWithDebounce` collapses a burst of dispatches into one run, for example
one reindex after many edits of the same document:

```go
func (j *ReindexDocument) DebounceKey() string            { return "document:" + j.DocumentID }
func (j *ReindexDocument) DebounceFor() time.Duration     { return 30 * time.Second }
func (j *ReindexDocument) DebounceMaxWait() time.Duration { return 5 * time.Minute } // 0 = no cap
```

- **One waiting task.** Dispatches that share a queue and a debounce key while the task is still
  waiting keep one pending task. Each dispatch replaces its payload, attempt budget, and trace
  context with the latest, and `DispatchTask` returns the ID of that one task.
- **Timing.** The task runs `DebounceFor` after the latest dispatch. With `DebounceMaxWait` above
  zero it runs no later than that long after the first dispatch of the burst:
  `available_at = min(now + DebounceFor, first dispatch + DebounceMaxWait)`. Without a cap a key
  that is dispatched more often than `DebounceFor` never runs.
- **A claimed task has left the burst.** A claim releases the debounce key, so the next dispatch
  creates a new pending task. The running task, its payload, its attempt count, and its retry time
  are never changed by a later dispatch. A task waiting for a retry, an expired lease, or an
  operator `workflow:retry` is likewise never merged into, so the same key can run again next to
  it; a handler that must not overlap itself still needs its own lock.
- **Rejected combinations.** Dispatch returns `ErrInvalidDebounce` for a job that also declares a
  non-blank idempotency key or a positive `Delay`, for a key longer than 128 bytes, for a
  `DebounceFor` that is not positive, and for a negative `DebounceMaxWait`. A blank key dispatches
  the job normally. `Later` and `LaterTo` take an explicit delay and do not debounce.

| Driver | Behavior |
|---|---|
| `postgres` | One atomic upsert on the partial unique index `idx_workflow_tasks_queue_debounce`, which covers pending rows that still hold their key. It joins the caller's transaction like any enqueue and is correct across replicas. Times come from the driver clock (`workflow.WithClock`) |
| `memory` | One waiting delivery per queue and key in the process; the latest payload is pushed when the window ends. A waiting delivery takes one slot of the delayed-delivery budget, outlives the dispatching request context, and is dropped when the driver closes |
| `sync` | No debounce: every dispatch runs immediately in the caller |

On `postgres`, a dispatch made inside a transaction holds the key until that transaction ends:
other dispatches of the same queue and key wait for it, and a rollback leaves the waiting task as
it was. Transactions that dispatch several debounce keys should do so in a consistent order.

## Job Batches

A batch is a named set of jobs that is tracked as one unit and can dispatch one more job when all of
them have ended:

```go
batchID, err := queue.DispatchBatch(ctx, workflow.BatchOptions{
	Name:         "import:" + importID,
	Queue:        "imports",                       // for jobs that name no queue; default queue if empty
	Completion:   &FinishImport{ImportID: importID},
	CompletionOn: workflow.BatchAlways,            // default: workflow.BatchOnSuccess
}, pages...)

batch, err := queue.FindBatch(ctx, batchID) // Total, Pending, Succeeded, Failed, Skipped, Progress()
err = queue.CancelBatch(ctx, batchID)
```

- **What is counted.** `Total = Pending + Succeeded + Failed + Skipped`. A job stays pending through
  its retries and is counted once, when it ends: it succeeded, failed for good, or was skipped
  because it or its batch was canceled (or its queue was cleared).
- **Failures.** The first permanent failure cancels the batch. With `AllowFailures` the other jobs
  keep running.
- **Completion job.** It is dispatched once, when the last job has ended. `BatchOnSuccess` requires
  every job to have succeeded, so one failure suppresses it also with `AllowFailures`; `BatchAlways`
  dispatches it whatever the outcome. It cannot declare a delay, an idempotency key, or a debounce
  key. Like every job it runs at least once. A batch without jobs finishes, successfully, at once.
- **Cancellation.** Once `CancelBatch` has returned, no job of the batch starts. Waiting and delayed
  jobs, and jobs waiting for a retry, are skipped; running jobs finish and are counted, and a failed
  attempt is not retried. Canceling twice succeeds; canceling a finished batch returns
  `ErrBatchFinished`.
- **Adding jobs.** Inside a handler, `workflow.CurrentBatch(ctx)` returns the job's own batch with
  `Add`, `Find`, and `Cancel`. The calling job is still pending, so the batch cannot finish before
  the added jobs are in it. `AddToBatch` from elsewhere returns `ErrBatchFinished` or
  `ErrBatchCanceled` when it comes too late.

```go
func (j *ListPages) Handle(ctx context.Context) error {
	batch, _ := workflow.CurrentBatch(ctx)
	return batch.Add(ctx, pagesOf(j.ImportID)...) // idempotency keys make a retried Add harmless
}
```

Added jobs exist as soon as `Add` returns. A handler that adds jobs and then fails adds them again on
its next attempt, unless they carry idempotency keys: a key that already belongs to the same batch
with the same content adds nothing. A key held by a task outside the batch returns
`ErrIdempotencyConflict`, and nothing is dispatched. A debounced job is rejected with
`ErrInvalidBatch`.

| Driver | Behavior |
|---|---|
| `postgres` | `workflow_batches` holds the counters. The batch and its tasks join the caller's transaction. The end of a task, the batch counters, and the insert of the completion task commit together under the batch's row lock, so redelivery and concurrent last jobs count once |
| `memory` | The same rules within one process; nothing survives it. `DispatchBatch` waits for room in a full queue, and if it gives up the batch is canceled without a completion job. `Add` waits the same way, so a handler on the queue's only worker cannot add more jobs than the queue has room for. The latest 1,000 finished batches stay readable |
| `sync` | Not supported: every batch call returns `ErrBatchUnsupported` |

On `postgres`:

- `AddToBatch` locks the batch row until the surrounding transaction ends, and the batch's jobs wait
  for that lock when they end. Keep such a transaction short, and do not call `CancelBatch` in it:
  that call uses its own connection and would wait for the lock.
- A task that a claim dead-letters after its last lease expired is counted by that claim. A task that
  ended without being counted, such as one finished by a worker of an older release, is counted by
  a sweep that each worker process runs at most every 15 seconds.
- `workflow:retry` of a failed batch task puts it back into its batch while the batch is running.
  When the batch has finished or was canceled, its result stands and the task runs on its own.

## Pausing A Queue

`PauseQueue(ctx, queue, until)` stops workers from taking jobs of one queue; `ResumeQueue` lets them
continue. Running jobs finish, and dispatches to the queue are still accepted. A zero `until` pauses
until `ResumeQueue`; otherwise workers continue by themselves at that time. Both calls are idempotent,
pausing again replaces the end time, and `PausedQueues` lists what is paused now.

Once `PauseQueue` has returned no job of the queue starts, so an operator can wait for the running
ones to finish and then rely on the queue being still. On `postgres` the state is one row in
`workflow_queue_pauses` and applies to every replica. A claim reads it in the claim query, after
taking a transaction-scoped shared advisory lock that a pause takes exclusively. On `memory` a pause
covers the process. On `sync` the calls return `ErrQueuePauseUnsupported`.

A pause also holds [durable workflow](DURABLE_WORKFLOWS.md) runs on that queue.
`workflow_queue_lag_seconds` keeps growing while a queue is paused.

## Memory Driver Contract

- `NewMemoryDriver(n)` creates a bounded FIFO for each queue name. Values below one are normalized
  to a capacity of one.
- Pending delayed deliveries share a driver-wide budget of `n`. When that budget is full,
  `PushDelayed` applies backpressure until a slot opens, its context is canceled, or the driver
  closes. This prevents unbounded timer goroutine growth.
- A successful `Push` or `PushDelayed` transfers ownership of the payload slice to the driver. The
  caller must not modify or reuse that slice afterward. `QueueManager` dispatches freshly serialized
  payloads and already satisfies this rule.
- `PushDelayed` is process-local scheduling. A request-scoped context cancels the pending delivery
  when that request ends; use an application-lifecycle context when work should outlive a request.
- `Clear` removes jobs present at its synchronization point. Concurrent pushes that complete later
  may add new jobs after `Clear` returns.
- `Close` is concurrent-safe and idempotent. It rejects new operations, cancels pending delayed
  deliveries, wakes blocked producers and consumers, waits for in-flight operations to exit, then
  releases queued payloads.
- Every operation started after closure returns `ErrDriverClosed`. A worker exits when its driver is
  closed.

The memory driver does not provide durability, cross-process coordination, acknowledgements,
visibility timeouts, a dead-letter queue, or recovery after process termination. Delivery is
at-most-once after `Pop`: a process crash can lose queued or running work.

## PostgreSQL Driver Contract

Set `QUEUE_DRIVER=postgres`, run migrations, and start one or more workers with
`fastbuild workflow:work`. Producers and workers may run in different replicas. The worker wires the
full application, so it needs the same configuration as the API.

- Dispatch writes a `workflow_tasks` ledger row before returning.
- Delayed tasks become claimable at `available_at`.
- `FOR UPDATE SKIP LOCKED` allows replicas to claim distinct tasks without a coordinator.
- Every claim receives a random lease token and an increasing fencing token. Completion, retry,
  failure, and cancellation reject stale ownership.
- Heartbeats renew active leases and deliver cooperative cancellation through the job context.
- Expired leases are reclaimed. A final expired attempt moves to `failed` for dead-letter
  inspection instead of remaining stuck in `processing`.
- Jobs implementing `JobWithIdempotencyKey` are unique within a queue. Reusing a key with the same
  semantic payload succeeds; reuse with different content returns `ErrIdempotencyConflict`.
- OpenTelemetry `traceparent` and `tracestate` values are stored with the serialized job and restored
  before execution.
- `workflow_queue_tasks{queue,state}` and `workflow_queue_lag_seconds{queue}` expose bounded queue
  depth, failure, active-work, and lag signals.

PostgreSQL remains the only relational database target. The durable driver requires neither Redis
nor a separate broker.

```bash
QUEUE_DRIVER=postgres ./bin/fastbuild migrate
QUEUE_DRIVER=postgres ./bin/fastbuild workflow:work --queue=default --concurrency=4
```

Keep `QUEUE_LEASE_DURATION` greater than `QUEUE_WORKER_TIMEOUT`. The heartbeat interval must be
shorter than the lease duration. Handler side effects still need their own idempotency key because
reliable queues provide at-least-once execution around process failure.

## Unified Worker

`fastbuild work` runs every background loop in one process, so a small deployment needs one
worker instead of one process per concern:

| Loop | Runs | Same loop as |
|---|---|---|
| `queue` | When `QUEUE_DRIVER` is `memory` or `postgres` | `workflow:work` |
| `schedule` | When `SCHEDULER_ENABLED=true` | `workflow:schedule:work` |
| `webhook` | When the `webhook` starter is selected | `webhook:work` |
| `notification` | When the `notification` starter is selected | `notification:work` |

```bash
QUEUE_DRIVER=postgres SCHEDULER_ENABLED=true ./bin/fastbuild work
./bin/fastbuild work --only=queue,schedule --queue=default --concurrency=4
```

- Without `--only`, a loop the configuration cannot run is skipped and logged as
  `work.loop_skipped`; `work.started` lists the loops that run. With `--only`, an unknown name or a
  loop the configuration cannot run is an error before anything starts.
- Configuration loads once, the application is wired once, and tracing starts once. The delivery
  loops use the `webhook:work` and `notification:work` defaults (`--batch=25 --poll=2s`).
- `SIGINT` or `SIGTERM` cancels every loop. The process waits for in-flight work for
  `QUEUE_WORKER_TIMEOUT` plus 15 seconds and exits 0.
- A loop that returns an error, panics, or stops before shutdown cancels the other loops, and the
  process exits non-zero so its supervisor restarts it.

Webhook and notification deliveries are not moved onto the workflow queue. Their ledgers commit
with the business write and own retry, replay, and automatic disablement
([ADR 0009](adr/0009-outbound-webhook-delivery-boundary.md)); `work` only changes which process
runs their loops. `workflow:work`, `webhook:work`, and `notification:work` remain available for
deployments that scale each loop on its own; see [DEPLOYMENT.md](DEPLOYMENT.md#worker-topology).

## Built-In Schedules

The scheduler registers one schedule per bounded maintenance operation. Each runs the same
operation as the one-shot command of the same name, with that command's default batch and
retention. Times are UTC.

| Schedule | Cadence | One run | Owner | Enabled when |
|---|---|---|---|---|
| `ratelimit:prune` | Hourly at :05 | Deletes expired shared buckets, up to 100 batches of 1,000 | Rate-limit store | `RATE_LIMIT_STORE=postgres` |
| `auth-session:prune` | Hourly at :17 | Deletes up to 500 terminal sessions older than `AUTH_SESSION_RETENTION`, and up to 500 expired MFA challenges and 500 expired OIDC states | `user` starter | `DB_ENABLED=true` |
| `workflow:prune` | Hourly at :27 | Deletes up to 1,000 finished tasks and up to 1,000 finished [batches](#job-batches) older than 720h | Workflow queue | `QUEUE_DRIVER=postgres` |
| `workflow:runs:recover` | Every minute | Re-enqueues up to 500 [durable workflow](DURABLE_WORKFLOWS.md) runs whose wake-up was lost | Durable workflows | `DB_ENABLED=true` |
| `workflow:runs:prune` | Hourly at :37 | Deletes up to 1,000 finished workflow runs older than 720h | Durable workflows | `DB_ENABLED=true` |
| `asset:prune` | Every 15 minutes | Cleans up to 100 abandoned uploads and deleted objects | `asset` starter | `asset` in `OPTIONAL_STARTERS` |
| `webhook:prune` | Daily at 03:37 | Deletes terminal history older than `WEBHOOK_EVENT_RETENTION` | `webhook` starter | `webhook` in `OPTIONAL_STARTERS` |
| `usage:prune` | Daily at 03:47 | Deletes finalized receipts older than 90 days | `usage` starter | `usage` in `OPTIONAL_STARTERS` |

`audit:prune` has no schedule. Audit retention is a compliance decision, so an operator passes the
cutoff explicitly.

`fastbuild workflow:schedule:list` prints this table for the current configuration, including
which schedules are enabled. It needs no database.

Schedules are registered in one place, `schedules.RegisterBuiltin` in
`internal/bootstrap/schedules`. `work` calls it when `SCHEDULER_ENABLED=true`;
`workflow:schedule:work` and `workflow:schedule:run` call it whenever they are invoked. A disabled
schedule is not registered.

- **One runner across replicas.** Before a run, the scheduler takes a one-minute lease named
  `schedule:<name>` from the [lock capability](LOCK.md), renews it while the run lasts, and
  releases it afterwards. A replica that does not get the lock skips the run and logs
  `schedule.run_skipped` at debug level. The lease lives in the `locks` table, holds no connection,
  and works through a transaction-mode pooler. A replica that dies mid-run blocks that schedule
  elsewhere for up to one minute. The lock prevents concurrent runs; two replicas whose clocks
  tick at different seconds of the same minute can each run once, which is safe because every
  operation is idempotent and bounded.
- **Bounded runs.** A run processes one command-sized batch, is limited to five minutes, never
  overlaps itself, and runs in its own goroutine so a slow prune does not delay another schedule.
  A backlog larger than the hourly batch drains over later runs, or immediately with the one-shot
  command and a larger `--batch`.
- **Logs.** `schedule.registered` lists the registered schedules at start-up. Each run logs
  `schedule.run_completed` or `schedule.run_failed`, next to the operation's own event such as
  `workflow.tasks_pruned`. A failed run does not stop the worker; the next due time retries.
- **Audit.** The webhook and usage schedules write the same system audit entry as their commands.

To add a schedule downstream, add a `Definition` to `schedules.Builtin` with a staggered cadence
and a `Run` function that calls an existing bounded operation.

## Worker Lifecycle

`Worker.Stop` interrupts an empty-queue wait and retry sleep, cancels the worker run context, and
waits for worker goroutines to exit. `Stop` can be called more than once. A typical shutdown order is:

1. Stop accepting new dispatch requests.
2. Cancel the application or worker context.
3. Call `Worker.Stop` and wait for active workers.
4. Call `Driver.Close` to cancel delayed deliveries and release memory.

The CLI workers (`work` and `workflow:work`) already use a signal-aware parent context for
`SIGINT` and `SIGTERM`.

## Operating Durable Tasks

With `QUEUE_DRIVER=postgres`, operators inspect and repair tasks from the CLI. Payloads are never
printed; the payload hash identifies duplicates.

| Command | Effect |
|---|---|
| `workflow:tasks [--queue=name] [--status=failed] [--limit=50]` | List tasks newest first (limit 1–200) |
| `workflow:retry <task-id>` | Return a **failed** task to `pending` with a fresh attempt budget; other states are rejected. The last failure code is kept until the task finishes again |
| `workflow:cancel <task-id>` | Cancel a pending task, or ask a running task to stop at its next checkpoint |
| `workflow:prune [--older-than=720h] [--batch=1000]` | Delete completed, failed, and canceled tasks last updated before the cutoff, oldest first, in one bounded batch (at most 10,000). Pending and processing tasks are never pruned. The same call deletes up to as many [job batches](#job-batches) that finished before the cutoff |
| `workflow:pause <queue> [--for=30m \| --until=<RFC 3339>]` | [Pause a queue](#pausing-a-queue) on every worker, or change when its pause ends |
| `workflow:resume <queue>` | Resume a paused queue; a queue that is not paused is left alone |
| `workflow:paused` | List paused queues with their start and end |

Retry, cancel, prune, pause, and resume emit structured `workflow.task_retried`,
`workflow.task_canceled`, `workflow.tasks_pruned`, `workflow.queue_paused`, and
`workflow.queue_resumed` log events. `workflow:prune` runs hourly as a
[built-in schedule](#built-in-schedules) when the scheduler is on; otherwise schedule it like the
other retention commands. Repeat it while it reports a full batch.

## Jobs With Dependencies

A worker builds a job from its registered type and decodes the queued JSON into it, so a job
registered with `RegisterJob` can only reach collaborators through globals. Register a factory
instead when a job needs them:

```go
manager.RegisterJobFactory(&SendDigest{}, func() workflow.Job {
	return &SendDigest{mailer: mailer} // unexported fields are not serialized
})
```

The factory returns the instance the queued data is decoded into. Dispatch stays the same.

## Custom Drivers

Downstream applications may implement `workflow.Driver` or `workflow.DurableDriver` for a
specialized broker. Preserve these observable behaviors:

- context-aware push, delayed push, and pop operations;
- stable closed-driver errors;
- idempotent resource closure;
- explicit retry, acknowledgement, and dead-letter semantics;
- for [debounced jobs](#debounced-jobs), a method
  `PushTaskDebounced(ctx, queue, payload, workflow.DebounceOptions) (string, error)`; a driver
  without it receives every dispatch as an ordinary push;
- for [job batches](#job-batches), `workflow.BatchDriver`, and `workflow.BatchTaskTracker` when the
  driver has no leases; without it a batch dispatch returns `ErrBatchUnsupported`. `MemoryBatches` is
  a ready ledger for a process-local driver;
- for [pausing](#pausing-a-queue), `workflow.QueuePauser`; without it a pause returns
  `ErrQueuePauseUnsupported`;
- queue depth and failure observability without high-cardinality labels.

Do not present `QUEUE_DRIVER=memory` as horizontally scalable. Every API or worker process owns an
independent queue, so producers and consumers in different replicas cannot see one another's jobs.

## Verification

`workflow.WithClock` gives the PostgreSQL driver a controllable clock, so a test can make a
delayed task due without sleeping. Code that only dispatches jobs is tested with the recording
`workflowtest` driver instead; see [TESTING_FAKES.md](TESTING_FAKES.md#queue).

```bash
make test-race-critical
make benchmark-workflow
go test -race ./internal/bootstrap/schedules ./internal/bootstrap/operatorcommands
FASTBUILD_TEST_POSTGRES_DSN='postgres://...' go test ./internal/bootstrap/schedules -run Postgres
FASTBUILD_TEST_POSTGRES_DSN='postgres://...' go test ./internal/capabilities/workflow -run Postgres
go test ./...
```
