# Database Runtime

FastBuild treats the database connection as core runtime infrastructure. `internal/infra/database` owns
GORM construction, the process-wide `database/sql` pool, startup readiness, diagnostics, and
shutdown. Each starter still owns its tables, migrations, transactions, query shape, ordering, and
pagination semantics. Text search predicates and their index SQL are described in
[SEARCH.md](SEARCH.md).

## Dialect Authority

PostgreSQL is the only relational database compatibility target for FastBuild. SQLite runtime code,
drivers, dependencies, DSNs, dialect branches, fixtures, migrations, and tests must remain absent.
GORM portability and an in-memory database pass do not prove PostgreSQL query, constraint,
transaction, locking, index, or migration behavior.

Keep pure service tests database-free through existing seams and test doubles. Tests that exercise
SQL behavior use an isolated schema in a caller-supplied disposable PostgreSQL database, following
the `FASTBUILD_TEST_POSTGRES_DSN` profile below.

## Supported Versions

FastBuild 1.0 targets PostgreSQL 15, 16, 17, and 18 on their latest minor releases. PostgreSQL 16 runs
the complete API CI gate; a focused compatibility matrix runs migrations, repositories,
transactions, locks, and durable tasks on 15, 17, and 18. PostgreSQL 14 is intentionally outside the
1.0 support window because its community support ends in November 2026. Support follows upstream
security maintenance rather than an unbounded "or later" promise. Review the
[PostgreSQL versioning policy](https://www.postgresql.org/support/versioning/) when updating this
matrix.

```bash
FASTBUILD_TEST_POSTGRES_DSN='postgres://user:password@127.0.0.1:5432/fastbuild_test?sslmode=disable' \
  make test-postgres-compatibility
```

## Typed Configuration

The database settings are parsed once by `internal/infra/config` and validated before GORM creates
resources:

| Variable | Default | Runtime contract |
|---|---:|---|
| `DB_DRIVER` | `postgres` | Exact `postgres` is required; every other value fails validation. |
| `DB_MAX_OPEN_CONNS` | `100` | Positive and finite; zero cannot silently enable an unlimited pool. |
| `DB_MAX_IDLE_CONNS` | `DB_MAX_OPEN_CONNS` | Zero through `DB_MAX_OPEN_CONNS`. Keeping it at the open limit avoids reconnecting (TCP, TLS, SCRAM) whenever concurrency dips; `DB_CONN_MAX_IDLE_TIME` still retires unused connections. |
| `DB_QUERY_EXEC_MODE` | `simple_protocol` | `simple_protocol`, `cache_statement`, `cache_describe`, or `describe_exec`; see [Query execution mode](#query-execution-mode). |
| `DB_CONN_MAX_IDLE_TIME` | `15m` | Positive and no longer than connection lifetime. |
| `DB_CONN_MAX_LIFETIME` | `1h` | Positive maximum reuse age. |
| `DB_CONNECT_TIMEOUT` | `5s` | Positive startup connection and ping deadline. |
| `DB_SLOW_THRESHOLD` | `1s` | Positive slow-query logging threshold. |

Duration values should use Go units such as `500ms`, `15m`, or `1h`. Legacy integer values remain
accepted as seconds for `DB_CONN_MAX_LIFETIME` and the other database duration fields, but new
deployments should use units. Malformed integers, booleans, and durations fail loading even when the
database is disabled, so a typo cannot silently select a default.

PostgreSQL additionally requires a host, port, database, username, password, timezone, and one of
the supported `sslmode` values. Production rejects `disable`, `allow`, and `prefer`; use `require`,
`verify-ca`, or preferably `verify-full` with deployment-owned trust material. Local Compose remains
explicitly non-TLS because its traffic stays inside the local development stack.

## Connection And Pool Ownership

PostgreSQL settings are encoded as a connection URI rather than interpolated into a keyword string.
This preserves spaces and reserved characters in credentials and database names, handles IPv6, and
keeps the DSN out of errors and logs. The URI includes `application_name`, `connect_timeout`,
`sslmode`, and `timezone`.

GORM automatic ping is disabled. FastBuild applies the finite pool policy first, then performs exactly one
`PingContext` with `DB_CONNECT_TIMEOUT`. A failed ping closes the newly created pool before startup
returns an error. The HTTP kernel closes the long-lived shared pool after request draining and trace
shutdown.

Lost connections need no application retry code. The `pgx` driver pings a pooled connection that has
been idle for more than one second before handing it out, and `database/sql` discards a connection
the driver reports as bad and repeats the statement on another one when nothing was sent yet. A
connection that drops in the middle of a statement returns its error to the caller, and a statement
inside a transaction is never repeated. Do not add a blanket retry around writes: a write that
committed before the connection dropped would be applied twice.

Do not enable GORM `PrepareStmt` or `SkipDefaultTransaction` globally without a transaction audit
and measurements against the deployment's pooler mode. GORM write transactions protect
consistency; a local latency win is not enough to remove them across all starters.

## Transactions And After-Commit Side Effects

A transaction has one owner. Own it with `database.RunInTransaction(ctx, db, fn)`: it begins a GORM
transaction, binds it to the context passed to `fn`, commits when `fn` returns nil, and rolls back
on an error or panic. Repositories called with that context join it through
`database.ResolveContextDB`. Never let the callback context escape `fn`.

| Call | With no transaction in `ctx` | With a transaction already in `ctx` |
|---|---|---|
| `RunInTransaction` | Begins and owns one | Joins it as-is: same context, no savepoint; a returned error rolls nothing back by itself |
| `RunInSavepoint` | Begins and owns one | Runs under a savepoint: an error rolls back only the inner work and its hooks |

A side effect that leaves the transaction (an email, a webhook call, a cache invalidation, an
in-process job, an asynchronous event handler) must not start before the commit, or it can act on
rows that are later rolled back or not yet visible. Start it with `database.AfterCommit(ctx, fn)`:

- Inside an owned transaction `fn` waits for the **outermost** commit. Hooks run once, in
  registration order, on the committing goroutine, after the rows are visible to other connections.
- A rollback, a panic, or a failed commit discards every hook. A rolled-back savepoint discards the
  hooks registered inside it.
- A hook receives a context that keeps request values, carries no transaction, and is not canceled
  with the request. A panicking hook is recovered and logged as
  `database.after_commit_hook_panicked`; later hooks still run.
- Outside a transaction `fn` runs immediately with the caller's context.
- A transaction bound only with the low-level `database.ContextWithTransaction` has no owner that
  could run hooks, so `AfterCommit` runs `fn` immediately there instead of dropping it. Move such
  an owner to `RunInTransaction` to get the deferral.

A hook runs after the commit and cannot fail it, and a process crash between the commit and the hook
loses the hook. Work that must not be lost belongs in a row written inside the transaction: enqueue
it on the `postgres` workflow driver (see [WORKFLOW.md](WORKFLOW.md)), which joins the context
transaction.

The injected `events.EventBus` and the workflow queue use the same mechanism:

- `Publish` with a transaction context runs synchronously subscribed handlers inline, inside the
  transaction, and starts `WithAsync` handlers only after the commit. `PublishAsync` delivers
  entirely after the commit. A rollback drops both. A delivery whose transaction commits after the
  bus was shut down is dropped and logged as `events.deferred_delivery_dropped`.
- Queue behavior per driver is described in [WORKFLOW.md](WORKFLOW.md#transactional-enqueue).

### Query Execution Mode

`DB_QUERY_EXEC_MODE` selects how pgx sends queries. The default, `simple_protocol`, sends each query
as text in one round trip. It works behind every pooler mode, including PgBouncer transaction
pooling, and caches nothing.

`cache_statement` prepares each distinct query once per connection and reuses the plan. Measured on
the starter read paths, it cut median latency by about 30% and raised throughput by 15–40%. It has
one cost that matters for rolling deployments: a migration that changes a table's columns
invalidates every cached `SELECT *` plan, and **the first such query on each pooled connection
fails** (`cached plan must not change result type`) before pgx drops the plan. With 100 pooled
connections, an old replica can fail up to 100 requests while a migration runs. Choose it only when:

- migrations run in a maintenance window, or replicas restart after each migration before serving;
- every pooler between the API and PostgreSQL supports prepared statements (PgBouncer 1.21+ with
  `max_prepared_statements`, or session pooling).

`cache_describe` and `describe_exec` trade some of the gain for fewer cached plans; they need the
same pooler support.

## Starter Query Baseline

The default user repository is the representative database profile:

- `FindAll` selects only response-owned columns, excluding password hashes and soft-delete metadata,
  then uses `COUNT(*) OVER()` and `ORDER BY users.id DESC` to return a normal page and its total in
  one application SQL statement. An empty or out-of-range page runs one fallback count so the
  existing total contract remains accurate.
- `Create` remains one application SQL statement and keeps GORM's default transaction behavior.
- Statement counts describe SQL emitted through GORM and exclude transaction-control protocol such
  as `BEGIN` and `COMMIT`.

The profile creates a generated schema in a caller-supplied disposable PostgreSQL database, migrates
and seeds only that schema, then closes its pool and drops the schema with `CASCADE`. The database
role therefore needs temporary schema create/drop permission. It never truncates or migrates the
caller's existing schemas.

```bash
FASTBUILD_TEST_POSTGRES_DSN='postgres://user:password@127.0.0.1:5432/fastbuild_profile?sslmode=disable' \
  make benchmark-database
```

The command checks the production `NewDB` path, exact query shape, 200-sample p95 profile, Go
allocations, and five two-second benchmark runs. Host, network, PostgreSQL state, and dataset size
affect latency. Query-count assertions are regression guards; timings and allocations are comparison
evidence until repeated CI data justifies a portable budget.

## Operations

Watch `database/sql.DBStats`, especially connection wait count/duration and idle/lifetime closures,
alongside PostgreSQL saturation. `DB_MAX_OPEN_CONNS` is per process: multiply it by the maximum API,
worker, and command replicas before comparing it with server or pooler capacity. Raising the number
without capacity evidence can move queuing from the process into PostgreSQL and make tail latency
worse.

The readiness checker pings with its caller deadline. A disabled or unavailable database remains
down for readiness rather than being reported as healthy. Database errors and DSNs must never be
returned in public HTTP responses.

Architecture rationale is recorded in
[`adr/0013-database-runtime-and-query-baseline.md`](adr/0013-database-runtime-and-query-baseline.md).
