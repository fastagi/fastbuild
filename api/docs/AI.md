# AI Capability

FastBuild ships a provider-neutral technical capability at
[`internal/capabilities/ai`](../internal/capabilities/ai). It owns bounded provider execution. It is
not an AI product starter and does not own prompts, conversations, runs, evaluations, billing,
routes, persistence, permissions, or user workflows.

## Ownership Boundary

The capability owns:

- one-shot text generation through `Provider`, optionally as JSON matching a schema;
- optional incremental text delivery through `StreamingProvider`, ending with the provider's
  response ID, finish reason, and token usage;
- optional text embeddings through `EmbeddingProvider`;
- optional tool calling through `ToolProvider`, one turn at a time or as a bounded loop that can
  stop for approval;
- provider selection, request defaults, and optional failover through `Manager`;
- marking a stable prompt prefix for the provider's cache;
- input, timeout, response, stream-event, redirect, and transport limits;
- stable Go error categories that do not expose provider response bodies.

A downstream AI workspace or other product module owns:

- prompt templates and version history;
- conversation and message persistence;
- durable run state, retries, cancellation, and idempotency;
- the tools themselves and the authorization of each call;
- storing a run that waits for approval, who may decide, and when it expires;
- token and cost attribution, budgets, quotas, and billing;
- evaluation datasets and results;
- authorization, audit events, retention, moderation, and user-facing HTTP contracts.

Do not add those product concepts to `internal/capabilities/ai`. Build an optional starter that calls
the capability and composes the existing workflow, usage, organization, permission, and audit seams.

## Configuration

The capability is disabled by default. Enabling it requires an explicit provider, explicit provider-
owned model ID, and provider secret. FastBuild deliberately has no fast-moving default model.

| Key | Default | Validation when enabled |
|---|---:|---|
| `AI_ENABLED` | `false` | Must be `true` before provider calls are available |
| `AI_DEFAULT_PROVIDER` | `openai` | `openai` or `anthropic` |
| `AI_DEFAULT_MODEL` | empty | Required; 1-256 bytes without whitespace or control characters |
| `AI_REQUEST_TIMEOUT` | `120s` | Greater than zero and no more than `15m` |
| `AI_FALLBACKS` | empty | Up to three comma-separated `provider/model`, each with its API key; see [Provider Failover](#provider-failover) |
| `AI_FAILOVER_TIMEOUT` | `0` | `0` is twice `AI_REQUEST_TIMEOUT`; otherwise at least that timeout and no more than `30m` |
| `AI_MAX_INPUT_BYTES` | `1048576` | 1 KiB-16 MiB for input, instructions, cached context, and output schema |
| `AI_MAX_RESPONSE_BYTES` | `4194304` | 1 KiB-32 MiB after HTTP decompression |
| `AI_MAX_STREAM_EVENT_BYTES` | `1048576` | 1 KiB-4 MiB and no larger than the response limit |
| `OPENAI_API_KEY` | empty | Required when the default provider is `openai` |
| `OPENAI_BASE_URL` | `https://api.openai.com/v1` | Absolute HTTP(S), no credentials/query/fragment; HTTPS in production |
| `ANTHROPIC_API_KEY` | empty | Required when the default provider is `anthropic` |
| `ANTHROPIC_BASE_URL` | `https://api.anthropic.com` | As above, and without the `/v1` that the adapter adds |

A provider is registered when its key is set, so both can be used in one process:
`AI_DEFAULT_PROVIDER` answers requests that name none, and `TextRequest.Provider` selects the other.
`AI_DEFAULT_MODEL` belongs to the default provider; name a `Model` too when selecting the other one.
The base URL is validated for every provider that has a key.

`config.Load()` and the capability-scoped `config.LoadAIConfig()` enforce the same invariants. All
values are immutable for the process lifetime; changing them requires restart.

## Built-In Providers

| | `openai` | `anthropic` |
|---|---|---|
| API | Responses | Messages, version `2026-10-21` |
| Text, streaming, tool turns, structured output | Yes | Yes |
| Embeddings | Yes | No: `ErrEmbeddingUnsupported` |
| `ReasoningEffort` | `reasoning.effort` | `output_config.effort` |
| `MaxOutputTokens` of zero | Provider default | 16,000, because the API requires a limit |

Model IDs are the provider's own, for example `claude-opus-5-6`; check the provider's model list
rather than copying one from here. Reasoning counts against `MaxOutputTokens` on both.

## Request Contract

`TextRequest` is intentionally small and provider-neutral:

- `Input` is required.
- `Input` plus `Instructions` must fit `AI_MAX_INPUT_BYTES` and contain valid UTF-8.
- `Provider` and `Model` are opaque identifiers, not framework enums.
- `ReasoningEffort` is an optional provider-owned identifier. FastBuild validates its shape but does not
  freeze a model-specific value list that would become stale.
- `MaxOutputTokens` is optional and bounds the generated tokens, up to 1,000,000. The model may
  allow less.
- `OutputSchema` is optional and asks for JSON; see [Structured Output](#structured-output).
- `Fallbacks` is optional; see [Provider Failover](#provider-failover).
- `Cache` is optional and marks a repeated prefix; see [Prompt Caching](#prompt-caching).

The manager trims surrounding whitespace, applies configured defaults, validates the request, and
rejects invalid input before any provider call. Provider adapters repeat the safety validation so a
direct adapter call cannot bypass the limits.

`TextResponse.FinishReason` has the same meaning as for a
[stream](#streaming-and-retry-semantics): anything but `completed` means `Text` was cut short.
`Usage` is nil when the provider reported no token counts. When the model declines, `GenerateText`
and a tool turn fail with `ErrRefused`; a stream, which may already have sent text, ends with the
finish reason `refusal`.

`TextResponse.ProviderResponseID` is explicitly provider-owned. A downstream starter must generate
its own conversation, message, and run IDs rather than treating the provider identifier as a domain
identity.

## Provider Failover

A call can ask another provider or model when the first is temporarily unavailable. It is off until
`AI_FALLBACKS` or a request's `Fallbacks` names one:

```go
resp, err := manager.GenerateText(ctx, &ai.TextRequest{
    Input:     question,
    Fallbacks: []ai.Target{{Provider: "anthropic", Model: "claude-opus-5-6"}},
})
// resp.Provider and resp.Model answered; resp.Attempts lists every target tried.
```

`Fallbacks` left nil uses `AI_FALLBACKS`, but only for a request to the default provider and model. An
empty, non-nil slice turns failover off for one request. A fallback that could never answer, such as
one that is not registered, fails with `ErrInvalidFallback` before anything is sent.

| Failure | Next target is tried |
|---|---|
| Connection refused, reset, or dropped before the answer was complete | Yes |
| Status 408, 429, or 5xx, or the same reported inside a response | Yes |
| `AI_REQUEST_TIMEOUT` passed while the caller was still waiting | Yes |
| Any other status: invalid request, authentication, permission, unknown model | No |
| Refusal, truncated or malformed answer, `ErrOutputMismatch` | No |
| Blocked redirect or untrusted certificate | No |
| The caller canceled, or its deadline passed | No |

- **Every other field is sent unchanged.** Choose fallbacks that accept the request's
  `ReasoningEffort`, `MaxOutputTokens`, and `OutputSchema`. A fallback's provider receives the same
  prompts, so list only providers allowed to process that data.
- **Failover can cost twice.** A provider that timed out may have finished and billed the request.
  `Usage` covers the answering attempt only.
- **Bounds.** Each target is asked once. `AI_REQUEST_TIMEOUT` bounds each attempt and
  `AI_FAILOVER_TIMEOUT` the whole call. A caller's own deadline ends everything, so keep
  `AI_REQUEST_TIMEOUT` well below it, or a provider that hangs leaves no time for the next.
- **`Retry-After`** never delays the move to another target. When all have failed, the call waits once
  and asks again the target that is ready first, only if the caller has a deadline, the wait ends
  before it, and it is at most 10 seconds. A tool loop always has a deadline, its `MaxDuration`.
- **Streams** fail over until the first text delta is delivered. After that, a failure ends the stream.
  `Completion.Provider` and `Completion.Attempts` say who answered.
- **Tool conversations** fail over on their first turn only. The state belongs to the provider that
  answered it, including signed reasoning, so `RunTools` and `ResumeTools` stay on that target and a
  later outage ends the run. Resume with the original request, or name the target that answered. With
  `GenerateWithTools`, send later turns to `resp.Target()`.
- **Embeddings never fail over**, because vectors from different models are not comparable.

When more than one target was tried or skipped, the error is a `FailoverError` with the `Attempts`. It
unwraps to the last failure, so existing `errors.Is` and `errors.As` checks keep working.

Each move logs `ai.failover` with the operation, both targets, the reason, and the status, and adds an
event with the same name to the current span, without model names. Neither contains prompts or answers. To
count failovers, use `Attempt.Outcome` as the label, which has a fixed set of values, and not the model.

### Circuit Breaker

After five attempts in a row find a provider unreachable, timed out, or failing with a 5xx, calls with
fallbacks skip it for 30 seconds, so an outage does not cost a full timeout each time. One call then
tries it again. The skipped target appears in `Attempts` as `circuit_open`. If every provider is
skipped, the one due first is asked anyway. A 429 does not count, since the provider is up.

The state is kept per provider, not per model, and per process. Calls without fallbacks ignore it.

## Prompt Caching

Providers can keep the processed form of a repeated prompt prefix and charge less to read it again.
`Cache` marks what stays the same:

```go
resp, err := manager.GenerateText(ctx, &ai.TextRequest{
    Instructions: instructions,
    Cache:        &ai.PromptCache{Context: handbook, Key: "handbook-v3"},
    Input:        question, // changes from request to request, so it comes last
})
// resp.Usage.CachedInputTokens were read from the cache, CacheWriteTokens written to it.
```

The marked prefix is the tools, `Instructions`, and the optional `Context`, in that order. `Context` is
sent as user content, not as instructions. In a tool conversation the turns so far are marked too, and
`Context` is sent on the first turn only. Use an empty `&ai.PromptCache{}` when instructions and tools
are all there is to cache. A different byte anywhere in the prefix makes everything after it new, so keep
dates, user names, and request IDs out of it.

| | `openai` | `anthropic` |
|---|---|---|
| Without `Cache` | The provider still caches by itself where it can | Nothing is cached |
| With `Cache` | Instructions and context become the leading messages, so they form a reusable prefix | `cache_control` breakpoints after the instructions (or last tool) and context, and at the end of a tool conversation |
| `Key` | Sent as `prompt_cache_key` | Not sent; the API has no such field |
| Smallest prefix cached | 1,024 tokens from GPT-5.6; varies before | 512 to 4,096 tokens, depending on the model |
| Lifetime | At least 30 minutes from GPT-5.6; before that, minutes of inactivity up to 24 hours | 5 minutes, renewed by each read |
| Price of writing | 1.25 times input from GPT-5.6; free before | 1.25 times input |

These provider facts were checked in December 2026 and change; see
[OpenAI](https://developers.openai.com/api/docs/guides/prompt-caching) and
[Anthropic](https://platform.claude.com/docs/en/build-with-claude/prompt-caching). A prefix that is too
small is processed normally, without an error. Marking a prefix that is never repeated costs more than
not marking it.

**Cached content is retained by the provider** for that lifetime, in processed form. FastBuild stores
nothing and cannot delete it early. Check that this fits your data-retention terms before marking personal
or confidential content. Entries are not shared between provider organizations, but all your customers
share yours: `Key` groups requests and is not an access control. It reaches the provider, so use an
opaque value of at most 64 bytes without personal data.

`TokenUsage.InputTokens` is all input for both providers, and `CachedInputTokens` and
`CacheWriteTokens` are parts of it, never additional. Anthropic reports the parts separately and the
adapter adds them up; OpenAI already includes them. Price the parts at their own rates. The
[tool loop](#tool-loop) counts cached input in full against `MaxTokens`, which bounds work and not cost.

## Structured Output

`GenerateStructured` asks for JSON that matches a schema and decodes it into a Go value:

```go
type Invoice struct {
    Number string `json:"number"`
    Cents  int64  `json:"cents"`
}

invoice, resp, err := ai.GenerateStructured[Invoice](ctx, manager, &ai.TextRequest{
    Input: document,
    OutputSchema: &ai.OutputSchema{Name: "invoice", Schema: json.RawMessage(`{
        "type": "object",
        "properties": {"number": {"type": "string"}, "cents": {"type": "integer"}},
        "required": ["number", "cents"],
        "additionalProperties": false
    }`)},
})
```

| Error | Meaning |
|---|---|
| `ErrInvalidOutputSchema` | The schema is unusable. Nothing was sent. |
| `ErrRefused` | The model or a content filter declined. |
| `ErrOutputTruncated` | The answer was cut short. Raise `MaxOutputTokens` or ask for less. |
| `ErrOutputMismatch` | The answer is not JSON, breaks the schema, or does not fit the Go type. |

Each adapter uses the provider's own mechanism (`text.format` for OpenAI with `strict`,
`output_config.format` for Anthropic), and the answer is checked again here. No error contains
generated text. A matching value is well formed, not true: check it against your own rules.

Providers accept only part of JSON Schema. For a schema that works with both, set
`"additionalProperties": false` on every object, list every property in `required` and use a
`["string", "null"]` type for an optional one, and leave out recursion and ranges such as `minimum`
or `maxLength`. A schema the provider does not accept fails as a `ProviderError` with status 400.

`OutputSchema` also works on `GenerateText` and `GenerateTextStream`, which return the JSON text
without checking it.

### Checked JSON Schema Keywords

`GenerateStructured` and the tool loop check values themselves. They support `type`, `enum`, `const`,
`properties`, `required`, `additionalProperties`, `items`, `anyOf`, `allOf`, `oneOf`, `minimum`,
`maximum`, `exclusiveMinimum`, `exclusiveMaximum`, `multipleOf`, `minLength`, `maxLength`, `pattern`
(Go syntax), `minItems`, `maxItems`, `uniqueItems`, and `$ref` to `#` or to the root `$defs`.
`format` is an annotation and is not checked. Any other keyword is an error before the provider is
called, so a constraint is never silently ignored.

A property whose name differs from a declared one only by case is rejected, because Go's JSON
decoder would take it for the declared one.

## Embeddings

`Manager.Embed` returns one vector per input text, in input order. The built-in OpenAI adapter
implements it against the embeddings endpoint; a provider that does not returns
`ErrEmbeddingUnsupported`.

- `Model` is required. An embedding model is not the text model in `AI_DEFAULT_MODEL`, and the
  capability does not guess one.
- `Inputs` holds 1 to 96 non-blank texts whose combined size fits `AI_MAX_INPUT_BYTES`. They are
  sent unchanged, because surrounding whitespace can be meaningful to an embedding. The batch limit
  comes from the response: a vector of 3,072 values is about 34 KiB of JSON, and 96 of them fit the
  default 4 MiB `AI_MAX_RESPONSE_BYTES`. Embed a large corpus as many batches from a workflow task.
- `Dimensions` is optional; zero keeps the model's native size. When it is set, a batch whose
  vectors cannot fit the response limit fails with `ErrTooManyInputs` before the provider is called.
- A response that does not cover every input exactly once, or whose vectors are empty, differ in
  size, or differ from the requested size, fails with `ErrInvalidProviderResponse` instead of
  returning misaligned vectors.

Embeddings never fail over to another provider or model, whatever `AI_FALLBACKS` says.

The capability does not store vectors or search them. Vectors from different models or sizes are
not comparable, so a module that persists them must store the model and size beside each vector and
re-embed its corpus when either changes. `EmbeddingResponse.InputTokens` is the provider's count for
usage attribution, which stays with the calling module.

## Tool Calling

`Manager.GenerateWithTools` runs one turn of a conversation in which the model may ask for tools.
It describes the tools to the model and returns what it asked for, without running anything; a
provider without the seam returns `ErrToolsUnsupported`. Use it when the caller needs its own
control flow, and the [tool loop](#tool-loop) otherwise.

```go
resp, err := manager.GenerateWithTools(ctx, &ai.ToolRequest{Input: question, Tools: tools})
for err == nil && len(resp.Calls) > 0 && turns < maxTurns {
    results := runAuthorized(ctx, resp.Calls) // the caller's code
    resp, err = manager.GenerateWithTools(ctx, &ai.ToolRequest{
        Tools: tools, State: resp.State, Results: results,
    })
    turns++
}
```

- A `Tool` has a name matching `^[a-zA-Z0-9_-]{1,128}$`, a description, and a JSON Schema object
  for its arguments. A request offers 1 to 64 uniquely named tools.
- The first turn sets `Input`. Each later turn sends the previous response's `State` and exactly
  one `ToolResult` per pending call; skipped, repeated, or unknown call IDs fail with
  `ErrToolResultsMismatch` before any provider call.
- Set `ToolResult.IsError` when the tool failed. Anthropic receives it as a flag; OpenAI has no
  such field, so `Output` must say so as well.
- Keep `Instructions` and `Tools` the same for the whole conversation: a provider may reject a
  conversation that changed under signed reasoning.
- `State` is opaque and provider-owned. It contains the conversation so far, so store it with the
  same care as the conversation, and never accept it from an untrusted client: a client that can
  edit it can put words in the model's or a tool's mouth.
- Input, instructions, cached context, tool definitions, state, and results together must fit
  `AI_MAX_INPUT_BYTES`. State grows every turn, so a long conversation ends with
  `ErrInputTooLarge`; cap the turn count well before that.
- A response is rejected with `ErrInvalidProviderResponse` when it is incomplete, calls a tool that
  was not offered, repeats or omits a call ID, or carries arguments that are not a JSON object.

`ToolCall.Arguments` is written by the model, which may have read untrusted text. Passing the
checks above only means the call is well formed. Before running a tool, validate the arguments
against the tool's own rules and check that the current user may perform the action; treat a tool
that changes data as if the user had typed the arguments themselves, or require confirmation.

## Tool Loop

`Manager.RunTools` repeats that turn until the model answers: it asks the model, runs the tools it
calls, and returns the results.

```go
result, err := manager.RunTools(ctx, &ai.LoopRequest{
    Input:        question,
    Instructions: instructions,
    Tools: []ai.LoopTool{{
        Tool: ai.Tool{Name: "lookup_order", Description: "Find one of the user's orders", Parameters: schema},
        Run: func(ctx context.Context, call ai.ToolCall) (string, error) {
            return orders.Lookup(ctx, userID, call.Arguments) // authorizes userID
        },
    }},
    OnToolError: func(ctx context.Context, call ai.ToolCall, err error) { /* log it */ },
})
```

- Arguments are checked against the tool's `Parameters` first, using the
  [keywords above](#checked-json-schema-keywords). A call that fails is not run, and the model is
  told why. `Run` receives the checked value and still has to authorize the action.
- The calls of one turn run one after another, in the model's order.
- An error from `Run` reaches the model as "The tool failed.", because its text can expose
  internals. Return `*ai.ToolError` for a message meant for the model. A panic is an error too.
  `OnToolError` sees the original of each.
- `Run` must stop when its context ends. The loop stops waiting for a tool that does not, but
  cannot stop its goroutine, and the tool may still take effect.

| Limit | Default | Maximum | Bounds |
|---|---:|---:|---|
| `MaxTurns` | 8 | 64 | Requests to the model |
| `MaxToolCalls` | 32 | 256 | Calls the model requests, including rejected and denied ones |
| `MaxDuration` | 5m | 1h | Running time; waiting for approval does not count |
| `ToolTimeout` | 30s | 15m | One call; `LoopTool.Timeout` overrides it |
| `MaxTokens` | 200,000 | 10,000,000 | Input plus output tokens over all turns |
| `MaxResultBytes` | 64 KiB | 1 MiB | One tool result; a longer one is cut and marked |

Reaching one of the first three or `MaxTokens` ends the run with a `LoopLimitError`
(`errors.Is(err, ai.ErrLoopLimit)`). Limits are checked before a turn's tools run, so no tool acts
when the turns, calls, or tokens for reading its result are already used up. `AI_REQUEST_TIMEOUT`
still bounds each turn. `AI_MAX_INPUT_BYTES` bounds the conversation; results that push it over fail
the next turn with `ErrInputTooLarge`, after their tools ran, so keep `MaxResultBytes` well below it.
`MaxOutputTokens` applies to each turn and is 16,000 when zero, whichever the provider.

`MaxTokens` relies on the provider's counts. Each turn's output is capped to what is left after
the previous input is sent again, so a run can pass the limit only by the input added since then. A
provider that reports no usage fails with `ErrUsageUnavailable`.

A run that started returns its `LoopResult` next to the error, with turns, calls, and usage so far.
Tools may have run by then: do not repeat a failed run without considering what they did.

### Approval

Set `RequiresApproval` on a tool a person must agree to. When a turn calls one, nothing in that turn
runs, and `LoopResult.Pending` holds the conversation and the calls. Store it as JSON, show the
person each call's `Name` and `Arguments`, and continue with their decisions:

```go
result, err = manager.ResumeTools(ctx, sameRequest, pending, []ai.ApprovalDecision{
    {CallID: call.ID, Fingerprint: call.Fingerprint, Approve: true},
})
```

- Every call with `NeedsApproval` needs a decision. A missing one fails with `ErrApprovalRequired`;
  a repeated or unknown one, or one whose `Fingerprint` does not belong to the call, with
  `ErrApprovalMismatch`. Nothing has run in either case.
- The fingerprint covers the call ID, tool, arguments, and conversation. Take it from what the
  person was shown, not from the stored state at the time of the decision.
- A denied call never runs. The model reads that it was denied, with the optional `Reason`, and may
  answer or try something else, which needs its own approval.
- Limits cover the whole run: turns, calls, tokens, and running time carry over.
- A `PendingRun` that was changed, or a request with other tools, instructions, effort, provider,
  or model, or with `Cache` added or removed, fails with `ErrInvalidToolState`. A deploy that changes a tool's definition therefore
  ends the runs waiting on it.

The capability has no table, route, or user interface for this. The caller owns:

- **Storage.** A pending run contains the conversation. Keep it on the server, scope it to its
  owner, and expire it. `StateKey` authenticates it with HMAC-SHA-256 and is required, with at
  least 32 random bytes, as soon as one tool needs approval; without it the run fails with
  `ErrStateKeyRequired`. Changing the key ends the runs waiting on it.
- **Resuming once.** Within one resume a call runs at most once, but the capability cannot know that
  a state was resumed before. Claim the stored row atomically, such as with `DELETE ... RETURNING`,
  before calling `ResumeTools`.
- **Authorization.** Check that the person deciding may do so, and authorize again in `Run`, since
  time has passed.

## Transport And Privacy

Each built-in adapter uses one reusable HTTP client, from the same code, with:

- caller cancellation plus a total timeout for both one-shot and complete streaming sessions;
- bounded dialing, TLS handshake, response-header wait, and 64 KiB response headers;
- TLS 1.2 minimum, HTTP/2 support, connection reuse, and standard enterprise proxy discovery;
- redirect rejection so an authenticated request cannot silently move to another endpoint;
- a 4 MiB default one-shot body cap and 1 MiB default SSE event-line cap.

Provider response bodies and provider-supplied error messages never enter returned errors. HTTP
failures return `ProviderError`, which carries only the provider name, status code, retryable
classification, and the `RetryAfter` the provider asked for. A connection that failed or broke matches
`ErrProviderUnreachable`. Callers can use `errors.Is(err, ErrProviderRequestFailed)` and `errors.As` instead of
parsing human text. This is a Go capability error contract, not a public HTTP `error_code` contract.

The adapters do not log prompts, instructions, generated text, API keys, or raw provider bodies.
Higher layers must preserve that privacy boundary in logs, traces, audit metadata, and exception
reporting.

## Streaming And Retry Semantics

`Manager.GenerateTextStream` returns a channel of `StreamChunk`. A stream is zero or more text
deltas followed by exactly one terminal chunk, after which the channel closes:

| `Kind` | Carries | Meaning |
|---|---|---|
| `StreamEventDelta` (zero value) | `Delta` | Incremental text. |
| `StreamEventCompleted` | `Completion` | The response ended. `ProviderResponseID`, `Provider`, `Model`, `FinishReason`, `Usage` (nil when the provider reported no token counts), and `Attempts`. |
| `StreamEventError` | `Err` | The stream failed. Text already received is incomplete. |

`FinishReason` is `completed` for a normal end. When the provider cuts a response short it is the
reason: `max_output_tokens` when the output limit was reached, `refusal` when the model declined,
and otherwise the provider's own, such as `content_filter` or `model_context_window_exceeded`, or
`incomplete` when none was given. Treat any value other than `completed` as an early end. `Usage` is the provider's
count; attribution and billing stay with the caller.

The configured request timeout covers the entire stream, including callers that pass
`context.Background()`. Cancelling the context stops the provider request and closes the channel.
A stream that ends without a completion — a provider failure, a malformed, oversized, or truncated
event, a bare `[DONE]`, a timeout — surfaces a terminal error, never a clean close. The terminal
event repeats the whole response, so a response larger than `AI_MAX_STREAM_EVENT_BYTES` fails at
its end; raise that limit for long outputs.

## Streaming Over HTTP

The capability owns no route. A module that exposes a stream composes three pieces:

```go
// routes.go: the route gets its own bounded limit instead of the global request timeout.
r.POST("/drafts/:id/suggestions", middleware.Streaming(cfg.Middleware.StreamMaxDuration, handler.Wrap(h.Suggest)))

// handler.go
func (h *Handler) Suggest(c *gin.Context) (any, error) {
    var req SuggestRequest
    if err := handler.DecodeJSON(c, &req); err != nil {
        return nil, err
    }
    chunks, err := h.ai.GenerateTextStream(c.Request.Context(), &ai.TextRequest{Input: req.Prompt})
    if err != nil {
        return nil, handler.Fail("Generation failed", err) // nothing sent yet: JSON error envelope
    }
    return nil, aistream.SSE(c, chunks, aistream.Options{OnChunk: h.recordUsage})
}
```

- `infra.NewAIManager` provides `*ai.Manager` through Wire; add it to the handler's constructor.
- `middleware.Streaming` is described in [MIDDLEWARE.md](MIDDLEWARE.md#streaming-routes). The
  stream ends at the earlier of `MIDDLEWARE_STREAM_MAX_DURATION` and `AI_REQUEST_TIMEOUT`.
- `aistream.SSE` (`internal/infra/aistream`) writes `delta` events (`{"text":"..."}`), then one
  `completed` event (`provider_response_id`, `model`, `finish_reason`, `usage`), or the terminal
  `error` event defined in
  [the shared contract](../../packages/contracts/README.md#streaming-responses). The provider's
  error text is logged and never sent.
- Pass the request context to `GenerateTextStream`: a client that disconnects then stops the
  provider request. The completion, and with it the usage, is not delivered for an abandoned
  stream; a module that must account for those tokens owns that policy.
- `OnChunk` sees every chunk before it is sent. Use it to collect the text and record usage.

Conversations, chat routes, message persistence, and billing remain outside this scaffold.

FastBuild does not automatically retry generation. Retrying after a timeout or partial stream can create
duplicate work and cost, and a transport failure does not prove the provider did not execute the
request. Configured [fallbacks](#provider-failover) are the one exception, and accept that cost to
survive an outage. A durable product workflow must define its own idempotency, attempt ledger, partial-output
policy, and provider-specific retry budget.

Streaming partial output is also harder to moderate than a completed response. Any downstream route
that exposes deltas to users owns moderation and policy enforcement before adopting this seam.

## Adding A Provider

1. Implement `Provider`; implement `StreamingProvider` only when the adapter has real stream support.
2. Add provider-specific typed secrets/endpoints to `AIConfig` and register the adapter in
   `NewManager`. A project-owned adapter can instead be added with `Manager.RegisterProvider`
   while the manager is assembled, before it serves requests.
3. Extend startup validation and `doctor` checks. Do not read environment variables in the adapter.
4. Build a new adapter in this package on `providerClient`, which applies the timeout, redirect,
   byte-limit, tracing, and error-privacy rules. An adapter elsewhere must provide them itself.
   Map a refusal to `ErrRefused` and an output limit to `FinishReasonMaxOutputTokens`, report
   `Usage` on tool turns, and honor `OutputSchema` or reject it. Failover relies on the status code or
   `Retryable` of a `ProviderError`, and on `ErrProviderUnreachable`. Count cached input inside
   `InputTokens`. `Cache` may be ignored, but its `Context` must be sent, because it is part of the prompt.
5. Add `httptest` coverage for success, provider status, oversized responses, redirects, timeout,
   malformed/truncated streams, and response-body privacy.
6. Update this document and the AI boundary governance script.

## Testing Code That Calls The Capability

`aitest` provides a scripted provider behind a real `Manager`, so a caller is tested without HTTP:
queued text replies, stream chunks with the completion event and mid-stream errors, outages,
embeddings, tool turns, and the recorded requests. See [TESTING_FAKES.md](TESTING_FAKES.md#ai).

## Verification

```bash
cd api
go test ./internal/capabilities/ai ./internal/infra/config ./internal/infra/console/commands
go test -race ./internal/capabilities/ai
```

The OpenAI adapter follows the official [Responses API reference](https://developers.openai.com/api/reference/resources/responses/methods/create)
and [streaming event guidance](https://developers.openai.com/api/docs/guides/streaming-responses).
Terminal events (`response.completed`, `response.incomplete`, `response.failed`, `error`) and the
`response.usage` fields are read as the
[streaming events reference](https://developers.openai.com/api/reference/resources/responses/streaming-events)
defines them.

The Anthropic adapter follows the [Messages API reference](https://platform.claude.com/docs/en/api/messages),
[streaming](https://platform.claude.com/docs/en/build-with-claude/streaming),
[stop reasons](https://platform.claude.com/docs/en/build-with-claude/handling-stop-reasons), and
[structured outputs](https://platform.claude.com/docs/en/build-with-claude/structured-outputs).
