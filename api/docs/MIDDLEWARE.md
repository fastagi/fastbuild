# HTTP Middleware Catalog

This catalog names the HTTP middleware that belongs to the FastBuild API core, the default starter set, optional route/starter behavior, and the deployment layer.

Use this document when changing `api/internal/bootstrap/http.go`, adding starter-owned middleware, or deciding whether a cross-cutting concern should become part of the default scaffold.

## Ownership

| Owner | Meaning | Examples |
|---|---|---|
| Core default | Always part of the API HTTP kernel or enabled by safe production defaults. | request ID, recovery, security headers, body limit, timeout, CORS, production rate limit |
| Core opt-in | Core operational behavior with explicit runtime configuration. | Prometheus request instrumentation and `/metrics` |
| Starter-owned | Registered by a default or optional starter because it needs starter dependencies or domain rules. | authentication-session auth, authentication abuse guard, API key auth, audit logging |
| Route/starter opt-in | Available in the scaffold, but only specific routes or starters should choose it. | compression, version middleware, custom throttles, streaming routes |
| Deployment-owned | Better handled by the gateway, CDN, WAF, load balancer, or hosting platform. | global compression, distributed rate limits, TLS termination, bot protection |

## Default Kernel

`api/internal/bootstrap/http.go` wires the core HTTP middleware in this order:

1. `RequestID`
2. `GinLogger`
3. `Recovery`
4. `metrics.Middleware` when `METRICS_ENABLED=true`
5. `Helmet`
6. `BodyLimit`
7. `Timeout`
8. `CORS`
9. `RateLimit` when enabled

Order matters:

- `RequestID` runs before anything that might log or emit an error response.
- `Recovery` wraps later middleware and routes.
- `metrics.Middleware` is absent when metrics are disabled, avoiding per-request instrumentation overhead.
- `Helmet`, `BodyLimit`, and `Timeout` protect every request.
- `CORS` runs before `RateLimit` so browser preflight requests do not consume rate limit quota.
- `RateLimit` runs before routes and after CORS. Health and metrics paths are skipped by default.

## HTTP Transport Guardrails

Transport limits belong to the core HTTP server, before the Gin middleware chain. The default
process binds only to `127.0.0.1`; Docker surfaces explicitly opt into `0.0.0.0`. `SERVER_HOST`
therefore controls the real socket bind address and must not be treated as display-only metadata.

| Setting | Default | Purpose |
|---|---:|---|
| `SERVER_READ_HEADER_TIMEOUT` | 10 seconds | Bounds slow request-header delivery. |
| `SERVER_READ_TIMEOUT` | 60 seconds | Bounds reading the complete request, including its body. |
| `SERVER_WRITE_TIMEOUT` | 190 seconds | Outlives the 180-second cooperative request deadline so its error can be written. A route declared streaming moves this deadline to its own limit. |
| `SERVER_IDLE_TIMEOUT` | 120 seconds | Bounds idle keep-alive connections. |
| `SERVER_MAX_HEADER_BYTES` | 65536 bytes | Bounds request-header memory. |

Negative transport values fail configuration validation. A positive `SERVER_WRITE_TIMEOUT` must
exceed `MIDDLEWARE_REQUEST_TIMEOUT`; `0` explicitly disables the Go server write deadline and should
only be used when a deployment proxy owns that limit. A streaming endpoint does not need it: see
[Streaming Routes](#streaming-routes). Oversized or incomplete
requests can be rejected by the Go transport before Gin, so they do not use the JSON error envelope.

## Default Guardrails

| Middleware | Default behavior | Contract |
|---|---|---|
| `Helmet` | Sends baseline security headers. | Response headers only. |
| `BodyLimit` | Limits request bodies to `MIDDLEWARE_BODY_LIMIT_MB`, default 10 MB. For a JSON body, or one with no `Content-Type`, it also stops reading once arrays and objects nest more than 64 levels deep. | `413` + `COMMON.REQUEST_TOO_LARGE`; `400` + `COMMON.INVALID_INPUT` for nesting. |
| `Timeout` | Adds a cooperative request context deadline from `MIDDLEWARE_REQUEST_TIMEOUT`, default 180 seconds. A route declared with `Streaming` uses `MIDDLEWARE_STREAM_MAX_DURATION` instead. | `503` + `COMMON.TIMEOUT` when the handler respects context and has not written a response. |
| `CORS` | Allows configured browser origins. Production must use explicit origins. | CORS headers and preflight handling. |
| `RateLimit` | Enabled by default only when `APP_ENV=production`; default `600` requests per minute per client network (the address for IPv4, the enclosing `/64` for IPv6, because one IPv6 customer controls a whole `/64`), with at most 10,000 active process-local buckets, or one budget shared by every replica with `RATE_LIMIT_STORE=postgres`. | `429` + `COMMON.RATE_LIMITED`, `Retry-After`, and `X-RateLimit-*` headers. |
| `Metrics` | Enabled by default outside production and disabled by default in production. Unmatched routes share the bounded `unmatched` path label. | Prometheus text endpoint at `/metrics` when enabled. |

Environment knobs:

```bash
SERVER_HOST=127.0.0.1
SERVER_READ_TIMEOUT=60
SERVER_READ_HEADER_TIMEOUT=10
SERVER_WRITE_TIMEOUT=190
SERVER_IDLE_TIMEOUT=120
SERVER_MAX_HEADER_BYTES=65536
MIDDLEWARE_REQUEST_TIMEOUT=180
MIDDLEWARE_STREAM_MAX_DURATION=10m
MIDDLEWARE_BODY_LIMIT_MB=10
MIDDLEWARE_RATE_LIMIT_ENABLED=true
MIDDLEWARE_RATE_LIMIT_MAX=600
MIDDLEWARE_RATE_LIMIT_WINDOW=1m
MIDDLEWARE_RATE_LIMIT_MAX_BUCKETS=10000
MIDDLEWARE_RATE_LIMIT_SKIP_PATHS=/health,/health/live,/health/ready,/metrics,/v1/health
METRICS_ENABLED=true
```

## Streaming Routes

A response that is delivered over minutes, such as Server-Sent Events, cannot live under the
180-second request deadline or the 190-second server write deadline. A route opts out of both by
wrapping its handler, and gets one bounded limit of its own:

```go
r.GET("/reports/:id/events", middleware.Streaming(cfg.Middleware.StreamMaxDuration, handler.Wrap(h.Events)))
```

| Behavior | Detail |
|---|---|
| Limit | `MIDDLEWARE_STREAM_MAX_DURATION`, default `10m`, accepted range `1s`-`1h`. A zero, negative, or larger value passed to `Streaming` falls back to the default; no route can be unbounded. |
| Request context | Ends at the limit, when the client disconnects, or when the server starts shutting down. The global request deadline no longer applies to it. |
| Write deadline | Moved to the limit plus 10 seconds, so the terminal event can still be written. |
| Shutdown | `SIGTERM` ends open streams immediately with a terminal `COMMON.SERVICE_UNAVAILABLE` event; ordinary requests keep draining. |
| Compression | `Compress` passes a streaming route through untouched, and also any `text/event-stream` response or one that already set `Content-Encoding` (`NoCompress`). |
| Nothing written | A streaming handler that reaches its limit without writing gets `503` + `COMMON.TIMEOUT`. |

`Streaming` wraps the handler instead of being passed to `Route.Middleware`, because route guards
return before the handler runs and the limit must stay in force while it streams. Other guards
(authentication, permissions, rate limits) still run first.

Write the stream with `handler.StreamSSE` (`pkg/handler`). It sets `Content-Type:
text/event-stream`, `Cache-Control: no-cache`, and `X-Accel-Buffering: no`, flushes every event,
sends a `: keep-alive` comment after 15 idle seconds, and stops when the request context ends. It
returns an error before writing anything when the route is not declared streaming or the
connection cannot flush, so the client still receives the JSON error envelope. After the first
byte a failure is reported by the terminal `error` event defined in
[the shared contract](../../packages/contracts/README.md#streaming-responses), and the real error
is logged as `http.stream_failed`.

Set `SSEOptions.WriteTimeout` on a long-lived stream. A client that stops reading then fails the
write after that time instead of holding the handler until the stream limit.

A reverse proxy in front of the API needs its own read timeout raised to at least the stream
limit for these paths. See [AI.md](AI.md#streaming-over-http) for streaming an AI response.

## Proxy Trust Boundary

The kernel calls Gin's `SetTrustedProxies` before installing middleware. With the default empty
`SERVER_TRUSTED_PROXIES`, `ClientIP()` uses the direct network peer and ignores
`X-Forwarded-For`/`X-Real-IP`. This makes IP-based logging and rate limits resistant to spoofed
forwarding headers.

Set `SERVER_TRUSTED_PROXIES` only to the exact load balancer, ingress, or private proxy IPs/CIDRs
that append or sanitize forwarding headers:

```bash
SERVER_TRUSTED_PROXIES=10.20.0.0/16,192.0.2.10
```

Invalid values and trust-all networks (`0.0.0.0/0`, `::/0`) fail configuration validation. The
optional `RealIP` middleware follows the same deny-by-default rule when used by downstream apps.

## Operational Routes

- `/health/live` and `/health/ready` are always registered for deployment orchestration.
- `/metrics` is registered only when `METRICS_ENABLED=true`. Production deployments must restrict it with network policy, a gateway, or a private listener.
- The previous `/monitor` dashboard and `/swagger` route are not default surfaces. They were removed because the monitor depended on an unassembled global container and no generated Swagger contract existed.
- `fastbuild route:list --format=json` inventories core and starter routes through the server's real registration seam; see [ROUTE_DISCOVERY.md](ROUTE_DISCOVERY.md). It is a topology catalog, not an inferred OpenAPI contract.
- The machine-readable HTTP contract is [`../../packages/contracts/openapi.yaml`](../../packages/contracts/openapi.yaml), validated by `make contract-check`; it is published as a file, not served as a route. A dedicated management listener would be a separate verified slice.

## Starter-Owned Middleware

Starter-owned middleware is registered through the starter registry, not the core HTTP kernel.

| Middleware | Owner | Why |
|---|---|---|
| Authentication-session auth | `user` starter | Resolves current hash-only session and account state from persistence. |
| Authentication abuse guard | `user` starter | Public login, registration, and reset operations need endpoint-specific per-IP and per-subject quotas. |
| API key auth | `apikey` starter | Needs API key hashing, lookup, expiry, and revocation rules. |
| Audit logging | `audit` starter | Needs audit persistence and starter-specific write-side behavior. |

Keep starter-owned middleware route-scoped or starter-scoped. Do not move it into the core kernel just because many routes use it.

API key authentication reads `X-API-Key`, validates only the stored SHA-256 hash, and places the
owner plus normalized scopes in request context. Scope authorization is an additional route decision:

```go
route := r.GET("/models", handler)
route.Middleware(apikey.RequireScopes("models:read"))
```

Apply `RequireScopes` after the named `api_key` middleware. It requires every configured scope,
honors only the explicit `*` wildcard, returns `PERMISSION.DENIED` when a key is too narrow, and
panics during route assembly for invalid scope configuration. These scopes attenuate a user-owned
credential; they are not organization roles or generalized RBAC. See
[`../../packages/contracts/API_KEYS.md`](../../packages/contracts/API_KEYS.md).

Organization permissions are declared, not attached as middleware:

```go
scoped.WithMiddleware("auth", "organization_context")
scoped.GET("/projects", h.List).RequirePermission(ProjectsRead)
```

`RequirePermission` takes a typed `domain.PermissionKey`: an untyped string literal does not
compile, and a malformed key panics where it is declared. The key is recorded as route metadata and
the `permission` starter's guard enforces it after route constraints and before `Route.Middleware`
guards and the handler. `Router.RequirePermission` sets the key for routes registered afterwards on
that group and its child groups; a route's own declaration replaces it. `routes.Setup` validates
every declaration and panics on a key missing from the catalog, a missing `auth` or
`organization_context` middleware, a `Match` or `Any` route (which cannot be guarded), or a declaration
without the `permission` starter. A route whose guard was never resolved answers
`503 COMMON.SERVICE_UNAVAILABLE`. Declare the key on the route and keep the service's `Authorize`
call. See
[`../../packages/contracts/PERMISSIONS.md`](../../packages/contracts/PERMISSIONS.md).

The authentication guard is enabled by default in production and disabled by default elsewhere.
It uses separate buckets per endpoint, then independent source-IP and normalized/hashed subject
buckets where configured. A single `IP+subject` combined key is intentionally avoided because it
does not stop one source from sweeping accounts or many sources from targeting one account.
The login subject budget is enforced in the sign-in service rather than as middleware: it is keyed
by the resolved account and only failed attempts consume it.
Sensitive auth responses return the canonical `429` + `COMMON.RATE_LIMITED` envelope without
quota diagnostics or a bucket-specific reason.

```bash
AUTH_RATE_LIMIT_ENABLED=true
AUTH_RATE_LIMIT_MAX_BUCKETS_PER_RULE=10000
AUTH_RATE_LIMIT_LOGIN_IP_MAX=60
AUTH_RATE_LIMIT_LOGIN_IP_WINDOW=5m
AUTH_RATE_LIMIT_LOGIN_SUBJECT_MAX=10
AUTH_RATE_LIMIT_LOGIN_SUBJECT_WINDOW=15m
AUTH_RATE_LIMIT_PASSWORD_RESET_IP_MAX=10
AUTH_RATE_LIMIT_PASSWORD_RESET_IP_WINDOW=1h
AUTH_RATE_LIMIT_PASSWORD_RESET_SUBJECT_MAX=3
AUTH_RATE_LIMIT_PASSWORD_RESET_SUBJECT_WINDOW=1h
```

By default each store is a bounded, process-local fixed-window limiter. Expired buckets are removed
on the request path; no rule starts a cleanup goroutine. At the configured cardinality ceiling, the
least recently used bucket is evicted to keep attacker-controlled identity churn from growing memory
without bound. With N replicas every budget is enforced N times, so the memory store is a
single-replica baseline, not a distributed security control.

### Shared PostgreSQL Store

`RATE_LIMIT_STORE=postgres` moves the global limiter and every authentication quota (per-IP,
per-subject, and the login failure budget with its reset on success) to one shared budget per key
across replicas, without Redis or new infrastructure:

- **Algorithm.** Each decision is one atomic `INSERT ... ON CONFLICT DO UPDATE ... RETURNING` on the
  `rate_limit_buckets` table, evaluated on the database clock. Fixed-window semantics match the
  memory store: the same `allowed`, `remaining`, and reset values, and a window ending exactly now
  has expired. Denied hits saturate at `max + 1`, so a flood never grows the counter.
- **Key privacy.** Rows store only `SHA-256(rule name, window, key)`; raw client IPs, account
  identifiers, and reset tokens are never persisted. The window is part of the digest, so changing a
  window starts fresh buckets.
- **Table lifecycle.** The core migration creates an `UNLOGGED` table: counters skip WAL, which
  keeps the per-request write cheap, and a database crash or failover only resets the current
  windows. Unlogged tables are not replicated to standbys, so a promoted replica starts empty. Each
  process deletes at most 1,000 expired rows every 10 seconds (sooner while a backlog remains) in a
  short-lived single-flight goroutine; `fastbuild ratelimit:prune [--batch=1000] [--max-batches=100]`
  is the explicit operator equivalent. Unlike the memory store there is no cardinality cap: a
  distributed attacker with many source IPs adds one small row per IP per window until it expires.
- **Latency.** Every rate-limited request pays one PostgreSQL round trip (about 0.4-0.6 ms per
  serial decision against local Docker PostgreSQL in `BenchmarkPostgresStoreTake`, versus about
  45 ns in memory) and holds a pooled connection for it. Size `DB_MAX_OPEN_CONNS` for that load.
  Requests for one hot key serialize on its row lock.
- **Outage policy.** `RATE_LIMIT_STORE_TIMEOUT` (default `50ms`, at most `1s`) bounds each decision.
  When the database errors or exceeds it, `RATE_LIMIT_STORE_FAILURE` decides: `local` (default)
  enforces the same rule against a bounded process-local bucket, so limits degrade to per-replica
  instead of disappearing or rejecting healthy traffic; `open` allows; `closed` denies with the
  normal `429` + `COMMON.RATE_LIMITED` and `Retry-After: 1`. Fallbacks are never silent: each one
  increments `rate_limit_store_failures_total{rule,reason,decision}` and a
  `ratelimit.store_unavailable` warning is logged at most once per 10 seconds per process with the
  suppressed count.

FastBuild does not ship a built-in Redis rate-limit driver, and the Redis cache adapter does not
activate one. A shared store must never silently fall back to independent per-process buckets: the
`local` policy does so explicitly, observably, and only while the database is failing. See
[ADR 0015](adr/0015-shared-postgresql-rate-limit-store.md).

A shared PostgreSQL limiter protects application budgets; it does not absorb volumetric attacks.
Every request it evaluates has already reached the API and costs a database write. Keep a
gateway/WAF/CDN limit in front for flood protection, bot management, and per-route edge budgets.
Per-IP limiting is still only one layer; downstream products should add MFA, risk signals, and
graduated challenges for their threat model.

## Opt-In Middleware

| Middleware | Preferred owner | Reason |
|---|---|---|
| `Compress` | Deployment/CDN first; route/starter opt-in second | Global API compression can duplicate CDN behavior and changes response encoding. |
| `VersionMiddleware` | Route group | API versioning is a contract boundary, not a global transport default. |
| Custom throttles | Route/starter | Some routes need stricter limits than the default production guardrail. |

## Performance Baseline

Run the representative steady-state middleware benchmark before and after changing the core chain:

```bash
make benchmark-http
```

The benchmark sends a `GET` to a parameterized route through request ID, Helmet, body limit,
cooperative timeout, and CORS middleware. It runs the same path with Prometheus instrumentation
disabled and enabled. Logging, tracing, rate limiting, network I/O, and handler serialization are
excluded, and request/response shells are reused between iterations, so the comparison stays focused
on steady-state middleware work owned by the kernel.

The API test suite also guards a steady-state allocation budget of at most `21 allocs/request` for
both variants. The budget deliberately leaves headroom above the current `18 allocs/request` and is
stable across repeated runs on the pinned Go toolchain. Nanosecond timings are measurement evidence,
not a CI service-level objective; compare them on the same host and toolchain.

Changes to local quota accounting should also run the focused limiter benchmark:

```bash
make benchmark-rate-limit
```

It measures allowed and denied hot identities separately from adversarial identity churn at a
1,024-bucket ceiling. Report same-host `ns/op`, `B/op`, and `allocs/op`; the churn case includes one
new bounded LRU entry per request after warm-up and is intentionally more expensive than a hot key.

## Change Checklist

Before moving middleware between categories:

1. Decide the owner: core default, starter-owned, route/starter opt-in, or deployment-owned.
2. Update this catalog and any affected README entry.
3. If response behavior changes, update `../../packages/contracts/README.md`.
4. Add or update tests at the public seam:
   - default kernel behavior: `api/internal/bootstrap/http_test.go`
   - middleware contract behavior: the middleware package's own tests
   - configuration defaults: `api/internal/infra/config`
5. Run targeted tests and `golangci-lint run ./...`.
6. Run `make benchmark-http` when the core chain or request metrics change, and report before/after
   timing, bytes, and allocations from the same machine.

## Client Identity For Limits

Key any limit that counts by client address with `ratelimit.ClientNetwork(c)`, not `c.ClientIP()`.
It returns the IPv4 address unchanged and the `/64` network for IPv6, so a client cannot get a fresh
budget by rotating through the addresses of its own allocation. The global limit, `ByRoute`,
`ByAPIKey` (when the header is absent), and the per-IP authentication abuse limits already use it.
