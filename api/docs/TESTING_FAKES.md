# Testing Fakes

FastBuild ships a fake for each capability that reaches outside the process. A test hands the fake
to the code under test, lets the code run, and asserts on what the fake saw: the jobs that were
queued, the prompts that were sent, the objects that were stored, the HTTP requests that were made.
No test needs to write its own double for these seams.

| Seam | Package | Stands in for |
| --- | --- | --- |
| Queue | `internal/capabilities/workflow/workflowtest` | a `workflow.Driver` behind a real `*workflow.QueueManager` |
| AI | `internal/capabilities/ai/aitest` | an `ai.Provider` behind a real `*ai.Manager` |
| Object storage | `internal/capabilities/storage/storagetest` | `storage.ObjectStore` and `storage.DirectTransferStore` |
| Outbound HTTP | `pkg/tracedhttp/tracedhttptest` | an `http.RoundTripper` |
| Time | `pkg/clocktest` | any `func() time.Time` seam |
| Durable workflows | `internal/capabilities/workflow/durable/durabletest` | see [DURABLE_WORKFLOWS.md](DURABLE_WORKFLOWS.md) |

The packages are named after `net/http/httptest`. Every fake:

- implements the same interface as the real adapter, checked at compile time;
- is safe for concurrent use and deterministic: no sleeping, no random IDs, no wall clock;
- takes the test's `testing.TB`, so its assertions report failures at the calling line;
- keeps the real component in front of it. The queue fake sits behind the real `QueueManager` and
  the AI fake behind the real `Manager`, so serialization, validation, and limits still run.

Production code must not import these packages. `tools/guards/check-api-boundaries.sh` rejects a
non-test import of any `...test` package under `internal/capabilities/` or `pkg/`.

None of the fakes touches a database. Code whose behavior depends on SQL is still tested against
disposable PostgreSQL.

## Clock

Every time seam in the API takes a `func() time.Time`. Pass `clock.Now` and move the clock by hand.

```go
clock := clocktest.New() // starts at clocktest.Epoch, 2026-01-01 UTC
store := lock.NewMemoryStore()
store.SetClock(clock.Now)

clock.Advance(31 * time.Second) // the lease has now expired
```

`clocktest.NewAt(t)` starts elsewhere and `Set` jumps to an absolute time. The queue and storage
fakes each own a clock in their `Clock` field; `WithClock` makes several fakes share one.

## Queue

`workflowtest.New` returns a recording driver behind its own `*workflow.QueueManager`. Give
`queue.Manager()` to the code under test. A push is recorded and nothing runs.

```go
func TestSignupQueuesAWelcomeEmail(t *testing.T) {
	queue := workflowtest.New(t)
	service := NewSignupService(queue.Manager())

	require.NoError(t, service.Register(ctx, "ada@example.com"))

	workflowtest.AssertPushed(queue, func(job *SendWelcomeEmail) bool {
		return job.To == "ada@example.com"
	})
	workflowtest.AssertNotPushed[*SendInvoice](queue)
	workflowtest.AssertPushedTimes[*SendWelcomeEmail](queue, 1)
}
```

The assertions take the job type the code dispatches, usually a pointer type. They return the
matching jobs as `Dispatch` values: `Job` is the decoded payload, and `Record` holds the queue,
task ID, delay, idempotency key, debounce options, and status. `queue.AssertNothingPushed()` and
`queue.AssertCount(n)` cover all job types; `queue.Jobs()`, `Pending()`, and `JobsOn(name)` return
the records for anything else.

The fake follows the durable driver's rules for the three special kinds of push:

| Push | What is recorded |
| --- | --- |
| Delayed (`JobWithDelay`, `Later`) | `Record.Delay`, and `Record.AvailableAt` on the fake's clock |
| Idempotent (`JobWithIdempotencyKey`) | one task per queue and key; a repeat with the same content returns the same task ID and raises `Record.Dispatches`; different content returns `workflow.ErrIdempotencyConflict` |
| Debounced (`JobWithDebounce`) | one pending task per queue and debounce key, holding the latest payload; `Record.Dispatches` counts the burst and `Record.AvailableAt` moves, capped by `DebounceMaxWait` |

To run what was recorded through the real handlers, register the job types and call `RunPending`.
It runs every pending job in push order, ignoring delays, including jobs that handlers dispatch
while it runs. `RunDue` runs only the jobs whose delay or debounce window has passed on the clock.

```go
queue := workflowtest.New(t)
queue.Manager().RegisterJobFactory(&SendWelcomeEmail{}, func() workflow.Job {
	return &SendWelcomeEmail{mailer: mailer} // a job with collaborators
})
queue.Register(&RecordSignup{}) // a job without

require.NoError(t, service.Register(ctx, "ada@example.com"))
ran, err := queue.RunPending(ctx)
require.NoError(t, err)

queue.Clock.Advance(time.Hour)
ran, err = queue.RunDue(ctx) // the reminder that was delayed by an hour
```

A batch is recorded with its jobs. `AssertBatched` finds it and `BatchJobs` decodes its jobs;
`AssertNothingBatched` covers the opposite. `RunPending` moves the batch along by the real rules: a
failure cancels it unless failures are allowed, skipped jobs get `StatusCanceled`, and the completion
job is pushed and run when the last job ended. Jobs of a paused queue stay pending.

```go
batch := queue.AssertBatched(func(b workflowtest.PushedBatch) bool { return b.Name == "import:7" })[0]
pages := workflowtest.BatchJobs[*ImportPage](queue, batch)
require.Len(t, pages, 3)

_, err := queue.RunPending(ctx)
require.NoError(t, err)
workflowtest.AssertPushedTimes[*FinishImport](queue, 1) // the completion job
```

A failed job is not retried. It keeps `StatusFailed` and its error, and `RunPending` returns the
joined errors. Other controls:

- `queue.FailPushes(err)` makes dispatches fail, to cover the error path.
- `workflowtest.WithAfterCommit(database.AfterCommit)` makes the fake transaction-aware like the
  process-local drivers: a push inside a transaction is recorded at commit and dropped on rollback.
- `workflowtest.Attach(t, manager)` installs the fake on an existing manager, such as
  `workflow.GlobalQueue()`, and restores the previous driver when the test ends.

## AI

`aitest.NewProvider` returns a scripted provider and `aitest.NewManager` puts it behind a real,
enabled `*ai.Manager` whose default model is `aitest.Model`. Replies are consumed in the order they
were queued. An `Always...` reply answers once the queue is empty.

```go
func TestSummaryUsesTheModelAnswer(t *testing.T) {
	provider := aitest.NewProvider(t).ReplyText("A short summary.")
	service := NewSummaryService(aitest.NewManager(t, provider))

	summary, err := service.Summarize(ctx, document)

	require.NoError(t, err)
	assert.Equal(t, "A short summary.", summary)
	requests := provider.TextRequests()
	require.Len(t, requests, 1)
	assert.Contains(t, requests[0].Instructions, "Summarize")
}
```

A call with nothing scripted fails the test and returns `aitest.ErrUnscripted`.
`provider.AssertScriptConsumed()` fails if a queued reply was never requested, and
`provider.AssertNoRequests()` proves the model was not called.

Streams are scripted chunk by chunk. `Delta`, `Completed`, `Incomplete`, and `StreamError` build
the chunks; `TextStream` builds a well-formed stream in one call.

```go
usage := ai.TokenUsage{InputTokens: 12, OutputTokens: 4, TotalTokens: 16}
provider.ReplyStream(aitest.Delta("Hel"), aitest.Delta("lo"), aitest.Completed(usage))

// A provider failure in the middle of a stream.
provider.ReplyStream(aitest.Delta("partial"), aitest.StreamError(ai.ErrInvalidProviderResponse))

// A request the provider rejects before any chunk.
provider.FailStream(&ai.ProviderError{Provider: "fake", StatusCode: 429, Retryable: true})
```

A scripted stream closes after its terminal chunk, as a real one does. The completion event gets
the request's model and a deterministic response ID (`resp_fake_1`, `resp_fake_2`, ...).

When the test must act while the stream is open, for example to cancel the request after the first
delta, use a live stream and feed it by hand:

```go
live := provider.ReplyLiveStream()
go handler.ServeHTTP(recorder, request)

live.Send(aitest.Delta("first"))
cancel()         // the client disconnects
<-live.Stopped() // the provider side saw the cancellation
```

The provider also implements embeddings and tool conversations:

```go
provider.ReplyEmbedding([]float32{1, 0}, []float32{0, 1}) // one vector per input
provider.AlwaysEmbed(8)                                    // stable vectors derived from the input text
provider.ReplyToolCalls(aitest.ToolCall("call_1", "lookup_order", `{"id":"o1"}`))
provider.ReplyTools(ai.ToolResponse{Text: "Your order shipped."})
```

This also drives `RunTools` and `ResumeTools`: queue one reply per model turn, then read the results
the model received from `provider.ToolRequests()`. A turn with calls gets a conversation state, and
the next turn must answer exactly those calls or fails with `ai.ErrToolResultsMismatch`. Give every
call in a conversation its own ID. `HangTools` queues a turn that answers only when the request ends,
for deadline and cancellation tests.

Text and tool replies report one token per byte unless the test sets `Usage`; `aitest.WithoutUsage()`
makes the provider report none. For `GenerateStructured`, queue the JSON with `ReplyText`, a refusal
with `FailText(ai.ErrRefused)`, and a truncated answer with
`ReplyTextResponse(ai.TextResponse{Text: "{", FinishReason: ai.FinishReasonMaxOutputTokens})`.

An outage is scripted with the errors a real provider produces, and `AssertAttempts` checks what a
[failover](AI.md#provider-failover) did:

```go
primary, backup := aitest.NewProvider(t), aitest.NewProvider(t, aitest.WithName("backup"))
primary.FailText(aitest.Status(503)) // or aitest.Unreachable(), aitest.RateLimited(2*time.Second)
backup.ReplyText("answer")

resp, err := aitest.NewManager(t, primary, backup).GenerateText(ctx, &ai.TextRequest{
	Input: "question", Fallbacks: []ai.Target{{Provider: "backup", Model: "b"}},
})

require.NoError(t, err)
aitest.AssertAttempts(t, resp.Attempts, "fake/fake-model unavailable", "backup/b answered")
```

`AlwaysFailText` keeps a provider down, and `HangText` and `HangStream` answer only when the request
ends. `manager.SetClock` moves the circuit breaker. `provider.AssertCacheMarked()` checks that every
request marked its [stable prefix](AI.md#prompt-caching).

`FailText`, `FailEmbedding`, and `FailTools` queue errors. `aitest.WithName("backup")` names a
second provider, and `aitest.NewManager(t, primary, backup)` registers both. Outside tests,
`(*ai.Manager).RegisterProvider` is the same seam a project uses to add its own provider.

## Object Storage

`storagetest.New` returns an in-memory `storage.ObjectStore`. It applies the real key validation,
rejects a body whose length differs from the declared size, returns `storage.ErrObjectNotFound`
for a missing object, and treats deleting a missing object as success.

```go
func TestAvatarUploadReplacesTheOldObject(t *testing.T) {
	objects := storagetest.New(t).Seed("avatars/7/old.png", oldPNG, "image/png")
	service := NewAvatarService(objects)

	require.NoError(t, service.Replace(ctx, 7, newPNG))

	objects.AssertDeleted("avatars/7/old.png")
	objects.AssertCount(1)
	stored := objects.AssertStored(objects.Keys()[0])
	assert.Equal(t, "image/png", stored.MediaType)
	assert.Equal(t, newPNG, stored.Body)
}
```

`AssertContent`, `AssertNotStored`, `Object`, `Keys`, and `DeletedKeys` read the state.
`Operations()` lists every call in order with its error, for tests that care about the sequence.
`Seed` arranges an object without recording an operation.

To cover a provider outage, script a failure for one operation:

```go
objects.FailNext(storagetest.OpPut, storage.ErrObjectStoreUnavailable)   // the next Put only
objects.FailAlways(storagetest.OpDelete, storage.ErrObjectStoreUnavailable) // until reset with nil
```

`storagetest.New` does not implement `storage.DirectTransferStore`, like the local adapter, so
code that checks for direct-transfer support takes its API-proxied path. `storagetest.NewDirect`
does, like R2: its grants have deterministic URLs on a host that never resolves, the
`content-type` header for uploads, and an expiry from the store's clock. Complete a direct upload
in a test with `Seed`. `storagetest.WithDriver(storage.DriverR2)` changes what `Driver()` reports.

## Outbound HTTP

`tracedhttptest.NewTransport` returns an `http.RoundTripper` that answers from stubs. Use it as an
`http.Client` transport directly, or as the base of `tracedhttp.NewTransport`. No request leaves
the process.

```go
func TestCheckoutCreatesAPaymentIntent(t *testing.T) {
	transport := tracedhttptest.NewTransport(t)
	transport.On(http.MethodPost, "https://api.payments.example/v1/intents").
		RespondJSON(http.StatusCreated, map[string]string{"id": "pi_1"})
	gateway := NewPaymentGateway(transport.Client())

	intent, err := gateway.CreateIntent(ctx, 4200)

	require.NoError(t, err)
	assert.Equal(t, "pi_1", intent.ID)
	sent := transport.AssertRequestedTimes(http.MethodPost, "/v1/intents", 1)
	assert.Equal(t, "Bearer test-key", sent[0].Header.Get("Authorization"))
	assert.JSONEq(t, `{"amount":4200}`, string(sent[0].Body))
}
```

A stub matches a method (`""` or `"*"` for any) and a URL pattern:

- a pattern that starts with `/` is compared with the request path on any host;
- any other pattern is compared with `scheme://host/path`;
- `*` matches any run of characters, and the query string is never part of the match.

A request that matches no stub fails the test and returns `tracedhttptest.ErrUnexpectedRequest`.
That is the default, so a test cannot reach an endpoint it did not expect. Call
`transport.Fallback(status, body)` to answer unmatched requests instead.

Stubs are tried in the order they were added, and a stub limited with `Once` or `Times` steps aside
when it is used up. A sequence of answers is therefore a sequence of stubs:

```go
transport.On(http.MethodPost, "/hooks").Respond(http.StatusServiceUnavailable, "busy").Times(2)
transport.On(http.MethodPost, "/hooks").Respond(http.StatusOK, "ok") // the third attempt succeeds
transport.On(http.MethodGet, "/slow").Fail(context.DeadlineExceeded)  // the round trip itself fails
```

`RespondWith` builds the response from the recorded request. `Requests()` and
`RequestsTo(method, pattern)` return what was received, including each complete body.
`AssertRequested`, `AssertNotRequested`, `AssertNoRequests`, and `AssertStubsCalled` cover the
usual checks. Failure messages print URLs without the query string, which can carry credentials.

The transport replaces only the transport. Code that guards outbound destinations in its dialer,
such as the webhook sender's private-address check, is not exercised by it; test that guard
against a real listener.
