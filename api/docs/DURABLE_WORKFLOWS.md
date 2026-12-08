# Durable Workflows

A durable workflow is a Go function made of named steps that runs to its end across restarts,
deploys, retries, long sleeps, and waits for outside events. Use it for a task with several side
effects that must each happen once, or a task that has to wait: a multi-step AI job, an approval,
a webhook callback, a follow-up a week later.

It is a technical capability in `internal/capabilities/workflow/durable`. It has no HTTP surface;
a module that shows a run to a user owns that route and its authorization. For a single
background job, use the [workflow queue](WORKFLOW.md) directly.

## How A Run Executes

Every advance of a run is one queue job. The worker calls the workflow function from the top:

1. A step that already has a recorded result returns it and does not run.
2. The first step without a result runs. Its result is stored, and the function continues.
3. When the run must wait (`Sleep`, `Token.Wait`, a retry backoff), the step call returns
   `durable.ErrSuspended`, the function returns it, and the job ends. A later job calls the
   function from the top again.

Nothing is held in memory while a run waits. A run that sleeps for a week is one row in
`workflow_runs` and one delayed row in `workflow_tasks`.

Because the function is called again on every advance, code outside a step runs many times. Put
everything with an effect inside a step, and also everything that can differ between two calls:
the current time, random values, and reads of data that changes.

## Writing A Workflow

Register each workflow once at start-up, in every process that runs queue workers. The engine is
`app.Application.Workflows`; inject `*durable.Engine` into the module that owns the workflow.

```go
type ReportRequest struct{ Topic string `json:"topic"` }
type Review struct{ Approved bool `json:"approved"` }

reports := durable.Register(engine, "research-report",
	func(run *durable.Run, in ReportRequest) (string, error) {
		draft, err := durable.Do(run, "draft", func(ctx context.Context) (string, error) {
			return model.Draft(ctx, in.Topic) // retried with backoff on error
		})
		if err != nil {
			return "", err
		}

		review, err := durable.NewToken[Review](run, "review", 72*time.Hour)
		if err != nil {
			return "", err
		}
		if _, err = durable.Do(run, "ask-reviewer", func(ctx context.Context) (bool, error) {
			return true, mailer.AskForReview(ctx, review.ID(), draft)
		}); err != nil {
			return "", err
		}
		decision, err := review.Wait(run) // the run waits here, for up to three days
		if errors.Is(err, durable.ErrWaitTimedOut) {
			return "expired", nil
		}
		if err != nil {
			return "", err
		}
		if !decision.Approved {
			return "rejected", nil
		}

		if err = durable.Sleep(run, "embargo", 24*time.Hour); err != nil {
			return "", err
		}
		return durable.Do(run, "publish", func(ctx context.Context) (string, error) {
			step, _ := durable.CurrentStep(ctx)
			return publisher.Publish(ctx, step.IdempotencyKey, draft)
		})
	})
```

The complete version of this example compiles and runs as `Example` in
`internal/capabilities/workflow/durable/example_test.go`.

Rules for the function:

- **Return every error a step call gives you**, including `ErrSuspended`. The one exception is a
  `*durable.StepError` you choose to handle (see [Failure](#failure-and-retry)). The engine has
  already recorded a suspension, so a function that ignores it and keeps going only gets the
  same error from every later step call.
- **Step names are unique within a run.** Using a name twice fails the run with
  `durable.ErrDuplicateStep`. In a loop, put the index in the name: `fmt.Sprintf("page-%d", i)`.
- **Steps run one after another.** A `*durable.Run` is used from the workflow function's own
  goroutine; there is no parallel fan-out.
- **Results are JSON.** A result type must survive `json.Marshal` and `json.Unmarshal`. The value
  `Do` returns is always the decoded stored JSON, also the first time, so both paths see the same
  thing. Keep results small; store large data elsewhere and return its key.
- **A step must finish within `QUEUE_WORKER_TIMEOUT`** (60s by default), because the queue job
  that carries it has that limit. Raise the timeout for slow model calls, or split the work.

### Starting

```go
runID, err := reports.Start(ctx, ReportRequest{Topic: "pricing"})
runID, created, err := reports.StartOnce(ctx, "report:"+orderID, ReportRequest{Topic: "pricing"})
out, status, err := reports.Result(ctx, runID)
```

- Inside `database.RunInTransaction`, `Start` writes the run and its queue job in that
  transaction: both exist only if it commits. Start a workflow in the same transaction as the
  business row it belongs to.
- `StartOnce` is idempotent by key, unique per workflow name. The first call creates the run.
  Later calls return the same run ID and `created=false`, write nothing, and ignore their input.
  The key is remembered until the run is pruned.
- `durable.OnQueue("slow")` puts a run's jobs on another queue. A worker must consume that queue.

### Steps and idempotency

A step runs **at least once**. If the worker dies after the step's side effect and before the
result is stored, the step runs again. `durable.CurrentStep(ctx)` gives the step function a
`StepInfo` whose `IdempotencyKey` (`<run-id>:<step-name>`) is the same on every attempt. Pass it
to the system the step calls so a repeated attempt has no second effect.

### Sleeping

`durable.Sleep(run, name, d)` records the wake-up time the first time the run reaches it, so a
restart does not extend the sleep. The run is `sleeping` and a delayed queue job wakes it.

### Waiting for an outside event

A token is a single-value slot.

```go
token, err := durable.NewToken[Review](run, "review", 72*time.Hour) // deadline fixed here
// ... hand token.ID() to the outside party in a step ...
decision, err := token.Wait(run)
```

The code that receives the event resumes the run:

```go
result, err := durable.Resume(ctx, engine, tokenID, Review{Approved: true})
```

| Result | Meaning |
|---|---|
| `durable.ResumeDelivered` | The value was stored; the run continues with it |
| `durable.ResumeClosed` | The token no longer accepts a value: already resumed, timed out, or its run finished. The first value stays |
| `durable.ResumeNotFound` | No token has this ID |

- Inside `database.RunInTransaction`, `Resume` takes effect only when the transaction commits.
- A value delivered before the run reaches `Wait` is kept; `Wait` returns it without waiting.
- A webhook receiver can treat `ResumeDelivered` and `ResumeClosed` as handled, so a redelivered
  callback is harmless.
- The type passed to `Resume` must be the token's type; the value travels as JSON.
- A token ID is a random UUID and is safe in a callback URL, but it is not a credential.
  Authenticate the caller before calling `Resume`.
- After the deadline, `Wait` returns `durable.ErrWaitTimedOut`. The function decides what a
  timeout means.

### Failure and retry

| What happens | Result |
|---|---|
| A step returns an error | The step is retried: 3 attempts, waiting 1s then 2s, by default. Between attempts the run is `sleeping` |
| A step returns `durable.Fatal(err)`, or uses its last attempt | The step is recorded as failed. `Do` returns a `*durable.StepError` |
| The function returns an error | The run is `failed`. The error text and the failed step are stored |
| A step or the function panics | Same as returning an error with the panic text |

Set a policy per step with
`durable.WithRetry(durable.RetryPolicy{MaxAttempts: 5, InitialBackoff: 2 * time.Second, MaxBackoff: time.Minute, Multiplier: 2})`.
Attempts are counted when they start, so a step that kills its worker every time still fails
after `MaxAttempts`. A worker shutdown in the middle of an attempt does not count.

A function may handle a `*durable.StepError` instead of returning it, for example to run a
compensating step. A later advance gets an equal `StepError` from the record; the original error
value (`errors.Is` against your own sentinel) is only available in the advance that saw it, so
branch on the step, not on the wrapped error.

Stored error text is limited to 2,000 characters and is shown by `workflow:runs:show`. Do not put
secrets in step errors.

### Cancel

`engine.Cancel(ctx, runID)` makes an idle run `canceled` at once. A run that a worker is
advancing gets a cancel request: its context is canceled at the next heartbeat, its next
checkpoint is refused, and it becomes `canceled`. A step that is already running may still
finish its side effect.

## Changing Workflow Code

Runs outlive deploys, so a run started by old code continues with new code. Steps are matched by
name:

| Change | Effect on runs in flight |
|---|---|
| Add a step | Safe. A run past that point never sees it; a run before it runs it |
| Remove a step | Safe. Its record is ignored |
| Rename a step | The step **runs again** under the new name |
| Reorder independent steps | Safe |
| Change a step's result type | The stored JSON must still decode into the new type. If it does not, the run fails with `durable.ErrResultDecode`; fix the type and retry the run |
| Change a step's kind under the same name (step, sleep, token) | The run fails with `durable.ErrStepKindChanged` |
| Change a sleep's duration or a token's timeout | Applies to runs that have not reached it. A recorded wake-up time or deadline is kept |
| Rename or remove a workflow | Its unfinished runs stay `pending` and are retried every few minutes. Keep the old name registered until they finish, or cancel them |

When a change is not compatible, register the new logic under a new workflow name (`report-v2`)
and leave the old one registered until its runs finish. During a rolling deploy, a worker that
does not know a workflow yet hands the run back; it is not failed.

## Guarantees And Limits

- **One advance at a time.** A worker takes a lease on the run with a fencing token before it
  calls the function, and every write checks that lease in the same transaction. If a worker
  stalls past its lease (`QUEUE_LEASE_DURATION`, renewed by a heartbeat), another worker takes
  over and the stalled worker's writes are refused.
- **At-least-once steps, exactly-once results.** A step may run more than once; its recorded
  result is written once and never changes.
- **No lost wake-ups.** A run and the queue job that advances it are written in one transaction.
  As a second line, the `workflow:runs:recover` schedule re-enqueues any unfinished run that has
  been due, or whose lease has been expired, for two minutes.
- **`QUEUE_DRIVER=postgres` in production.** Runs always live in PostgreSQL and need
  `DB_ENABLED=true`. With the `memory` driver a restart loses queued wake-ups, and with `sync` a
  delayed wake-up is not scheduled at all; in both cases recovery starts the run late. Without a
  database `app.Application.Workflows` is nil and every call returns `durable.ErrUnavailable`.
- **Run the scheduler.** Recovery and pruning are built-in schedules
  ([WORKFLOW.md](WORKFLOW.md#built-in-schedules)); they need `SCHEDULER_ENABLED=true`
  (`fastbuild work` or `workflow:schedule:work`).
- One advance runs steps for at most half of `QUEUE_WORKER_TIMEOUT`, then continues in a new job.
- Not included: parallel steps, child workflows, signals other than single-value tokens, queries
  into a running function, and metrics. Structured log events are listed below.

## Operating Runs

Inputs, results, and token values are never printed.

| Command | Effect |
|---|---|
| `workflow:runs [--workflow=name] [--status=failed] [--limit=50]` | List runs, newest first (limit 1–200) |
| `workflow:runs:show <run-id>` | Show one run and its steps: status, attempts, wake-up times, error text |
| `workflow:runs:retry <run-id>` | Return a **failed** run to `pending`. The step that failed runs again with a fresh attempt budget; completed steps keep their results |
| `workflow:runs:cancel <run-id>` | Cancel an unfinished run |
| `workflow:runs:prune [--older-than=720h] [--batch=1000]` | Delete finished runs and their steps past the cutoff, in one bounded batch (at most 10,000) |
| `workflow:runs:recover [--batch=500]` | Re-enqueue runs whose wake-up was lost |

Statuses: `pending` (a job is due), `running` (a worker holds the lease), `sleeping`, `waiting`
(for a token), and the final `completed`, `failed`, `canceled`. A run that stays `running` after
its worker died is picked up by recovery once its lease expires.

`workflow:runs:recover` (every minute) and `workflow:runs:prune` (hourly at :37, 720h retention)
run as built-in schedules whenever the database is enabled.

Log events: `workflow.run_started`, `workflow.run_completed`, `workflow.run_failed`,
`workflow.run_canceled`, `workflow.step_retry_scheduled`, `workflow.run_lease_lost`,
`workflow.runs_recovered`, `workflow.runs_pruned`, `workflow.run_retried`. They carry the
workflow name, run ID, and step name, never data.

`workflow:tasks` and the other task commands still show the queue jobs (`DurableRunAdvance`)
underneath. Any number of jobs may exist for one run; a job that cannot take the run's lease
does nothing.

## Testing A Workflow

`durabletest` is an in-memory engine with a clock the test controls. It needs no PostgreSQL and
never sleeps.

```go
func TestReportIsPublishedAfterApproval(t *testing.T) {
	h := durabletest.New(t)
	reports := durable.Register(h.Engine, "research-report", researchReport(deps))

	runID, err := reports.Start(context.Background(), ReportRequest{Topic: "pricing"})
	require.NoError(t, err)
	h.RunDue()                                   // run everything that is due now
	require.Equal(t, durable.StatusWaiting, h.Status(runID))

	// ... find the token in h.Engine.Get(...).Steps and call durable.Resume ...
	h.AdvanceTime(24 * time.Hour)                // move the clock, then run what became due
}
```

The in-memory engine has the engine's full behavior except durability and database
transactions: a `Start` or `Resume` applies at once, also inside a transaction. Behavior that
depends on PostgreSQL (rollback, two workers, crashes) is covered by the capability's own
`*_postgres_test.go` files.

## Verification

```bash
go test -race ./internal/capabilities/workflow/...
FASTBUILD_TEST_POSTGRES_DSN='postgres://...' go test -race ./internal/capabilities/workflow/... -run Postgres
FASTBUILD_TEST_POSTGRES_DSN='postgres://...' go test -race ./internal/infra -run DurableWorkflows
```
