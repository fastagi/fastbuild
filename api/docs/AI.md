# AI Capability

FastBuild ships a provider-neutral technical capability at
[`internal/capabilities/ai`](../internal/capabilities/ai). It owns bounded provider execution. It is
not an AI product starter and does not own prompts, conversations, runs, evaluations, billing,
routes, persistence, permissions, or user workflows.

## Ownership Boundary

The capability owns:

- one-shot text generation through `Provider`;
- optional incremental text delivery through `StreamingProvider`, ending with the provider's
  response ID, finish reason, and token usage;
- optional text embeddings through `EmbeddingProvider`;
- optional single-turn tool calling through `ToolProvider`;
- provider selection and request defaults through `Manager`;
- input, timeout, response, stream-event, redirect, and transport limits;
- stable Go error categories that do not expose provider response bodies.

A downstream AI workspace or other product module owns:

- prompt templates and version history;
- conversation and message persistence;
- durable run state, retries, cancellation, and idempotency;
- running tools, authorizing each call, and limiting how many turns a conversation may take;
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
| `AI_DEFAULT_PROVIDER` | `openai` | Must name a provider registered by this scaffold |
| `AI_DEFAULT_MODEL` | empty | Required; 1-256 bytes without whitespace or control characters |
| `AI_REQUEST_TIMEOUT` | `120s` | Greater than zero and no more than `15m` |
| `AI_MAX_INPUT_BYTES` | `1048576` | 1 KiB-16 MiB for input plus instructions |
| `AI_MAX_RESPONSE_BYTES` | `4194304` | 1 KiB-32 MiB after HTTP decompression |
| `AI_MAX_STREAM_EVENT_BYTES` | `1048576` | 1 KiB-4 MiB and no larger than the response limit |
| `OPENAI_API_KEY` | empty | Required for the built-in OpenAI provider |
| `OPENAI_BASE_URL` | `https://api.openai.com/v1` | Absolute HTTP(S), no credentials/query/fragment; HTTPS in production |

`config.Load()` and the capability-scoped `config.LoadAIConfig()` enforce the same invariants. All
values are immutable for the process lifetime; changing them requires restart.

## Request Contract

`TextRequest` is intentionally small and provider-neutral:

- `Input` is required.
- `Input` plus `Instructions` must fit `AI_MAX_INPUT_BYTES` and contain valid UTF-8.
- `Provider` and `Model` are opaque identifiers, not framework enums.
- `ReasoningEffort` is an optional provider-owned identifier. FastBuild validates its shape but does not
  freeze a model-specific value list that would become stale.

The manager trims surrounding whitespace, applies configured defaults, validates the request, and
rejects invalid input before any provider call. Provider adapters repeat the safety validation so a
direct adapter call cannot bypass the limits.

`TextResponse.ProviderResponseID` is explicitly provider-owned. A downstream starter must generate
its own conversation, message, and run IDs rather than treating the provider identifier as a domain
identity.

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

The capability does not store vectors or search them. Vectors from different models or sizes are
not comparable, so a module that persists them must store the model and size beside each vector and
re-embed its corpus when either changes. `EmbeddingResponse.InputTokens` is the provider's count for
usage attribution, which stays with the calling module.

## Tool Calling

`Manager.GenerateWithTools` runs one turn of a conversation in which the model may ask for tools.
The capability describes the tools to the model and returns what it asked for. It never runs a
tool and never loops; a provider without the seam returns `ErrToolsUnsupported`.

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
- `State` is opaque and provider-owned. It contains the conversation so far, so store it with the
  same care as the conversation, and never accept it from an untrusted client: a client that can
  edit it can put words in the model's or a tool's mouth.
- Input, instructions, tool definitions, state, and results together must fit
  `AI_MAX_INPUT_BYTES`. State grows every turn, so a long conversation ends with
  `ErrInputTooLarge`; cap the turn count well before that.
- A response is rejected with `ErrInvalidProviderResponse` when it is incomplete, calls a tool that
  was not offered, repeats or omits a call ID, or carries arguments that are not a JSON object.

`ToolCall.Arguments` is written by the model, which may have read untrusted text. Passing the
checks above only means the call is well formed. Before running a tool, validate the arguments
against the tool's own rules and check that the current user may perform the action; treat a tool
that changes data as if the user had typed the arguments themselves, or require confirmation.

## Transport And Privacy

The built-in OpenAI Responses adapter uses one reusable HTTP client with:

- caller cancellation plus a total timeout for both one-shot and complete streaming sessions;
- bounded dialing, TLS handshake, response-header wait, and 64 KiB response headers;
- TLS 1.2 minimum, HTTP/2 support, connection reuse, and standard enterprise proxy discovery;
- redirect rejection so an authenticated request cannot silently move to another endpoint;
- a 4 MiB default one-shot body cap and 1 MiB default SSE event-line cap.

Provider response bodies and provider-supplied error messages never enter returned errors. HTTP
failures return `ProviderError`, which carries only the provider name, status code, and retryable
classification. Callers can use `errors.Is(err, ErrProviderRequestFailed)` and `errors.As` instead of
parsing human text. This is a Go capability error contract, not a public HTTP `error_code` contract.

The adapter does not log prompts, instructions, generated text, API keys, or raw provider bodies.
Higher layers must preserve that privacy boundary in logs, traces, audit metadata, and exception
reporting.

## Streaming And Retry Semantics

`Manager.GenerateTextStream` returns a channel of `StreamChunk`. A stream is zero or more text
deltas followed by exactly one terminal chunk, after which the channel closes:

| `Kind` | Carries | Meaning |
|---|---|---|
| `StreamEventDelta` (zero value) | `Delta` | Incremental text. |
| `StreamEventCompleted` | `Completion` | The response ended. `ProviderResponseID`, `Model`, `FinishReason`, and `Usage` (nil when the provider reported no token counts). |
| `StreamEventError` | `Err` | The stream failed. Text already received is incomplete. |

`FinishReason` is `completed` for a normal end. When the provider cuts a response short it is the
provider's own reason, such as `max_output_tokens` or `content_filter`, or `incomplete` when none
was given. Treat any value other than `completed` as an early end. `Usage` is the provider's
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
request. A durable product workflow must define its own idempotency, attempt ledger, partial-output
policy, and provider-specific retry budget.

Streaming partial output is also harder to moderate than a completed response. Any downstream route
that exposes deltas to users owns moderation and policy enforcement before adopting this seam.

## Adding A Provider

1. Implement `Provider`; implement `StreamingProvider` only when the adapter has real stream support.
2. Add provider-specific typed secrets/endpoints to `AIConfig` and register the adapter in
   `NewManager`. A project-owned adapter can instead be added with `Manager.RegisterProvider`
   while the manager is assembled, before it serves requests.
3. Extend startup validation and `doctor` checks. Do not read environment variables in the adapter.
4. Apply the same timeout, redirect, byte-limit, error privacy, and request-validation contract.
5. Add `httptest` coverage for success, provider status, oversized responses, redirects, timeout,
   malformed/truncated streams, and response-body privacy.
6. Update this document and the AI boundary governance script.

## Testing Code That Calls The Capability

`aitest` provides a scripted provider behind a real `Manager`, so a caller is tested without HTTP:
queued text replies, stream chunks with the completion event and mid-stream errors, embeddings,
tool turns, and the recorded requests. See [TESTING_FAKES.md](TESTING_FAKES.md#ai).

## Verification

```bash
cd api
go test ./internal/capabilities/ai ./internal/infra/config ./internal/infra/console/commands
go test -race ./internal/capabilities/ai
```

The adapter follows the official [Responses API reference](https://developers.openai.com/api/reference/resources/responses/methods/create)
and [streaming event guidance](https://developers.openai.com/api/docs/guides/streaming-responses).
Terminal events (`response.completed`, `response.incomplete`, `response.failed`, `error`) and the
`response.usage` fields are read as the
[streaming events reference](https://developers.openai.com/api/reference/resources/responses/streaming-events)
defines them.
