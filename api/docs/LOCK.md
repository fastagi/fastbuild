# Locks

`internal/capabilities/lock` gives modules a named lock that holds across API and worker replicas.
Use it when exactly one holder may do something at a time: a scheduled job, an import, a
per-customer rebuild.

A lock is a **lease**. It has an owner, an expiry, and a fencing token:

- Only the holder can renew or release it.
- When the holder does not finish or renew before the expiry, another caller may take the lock.
- The fencing token grows every time the lock changes holder.

## Use

```go
ran, err := locks.TryRun(ctx, "invoice-export:"+organizationID, time.Minute,
    func(ctx context.Context, held *lock.Held) error {
        return export(ctx, organizationID)
    })
```

`TryRun` returns `false` without running the function when another holder owns the lock. While the
function runs, the lease is renewed three times per TTL. If a renewal finds the lease gone, the
function's context is canceled with `lock.ErrLost` as its cause and `TryRun` returns `lock.ErrLost`.
When renewals fail without an answer, for example because the database is unreachable, the context
is canceled no later than the lease can have expired, measured on the local clock from when the
last successful acquire or renew was sent.

| Call | Behavior |
|---|---|
| `TryAcquire(ctx, name, ttl)` | Takes the lock if it is free. Does not wait. |
| `Acquire(ctx, name, ttl, wait)` | Polls until the lock is free or `wait` ends, then returns `lock.ErrNotAcquired`. |
| `TryRun(ctx, name, ttl, fn)` | Takes the lock, renews it while `fn` runs, releases it afterwards. |
| `Held.Renew(ctx)` | Extends the lease. Returns `lock.ErrLost` when it expired or was taken. |
| `Held.Release(ctx)` | Frees the lock. Runs even when `ctx` is already canceled. |
| `Held.Token()` | The fencing token of this lease. |

A name is 1 to 200 bytes. A TTL is between 100 ms and 24 hours. Put the scope in the name: a lock
that protects one organization's data carries the organization ID.

## Choosing a TTL

The TTL is how long other callers wait after a holder dies without releasing. With `TryRun`, pick
a TTL of a few times the longest pause you expect from the process and the database; the work
itself may run longer because the lease is renewed. With `TryAcquire` and no renewal, the TTL must
exceed the longest run.

## What a lease does not guarantee

A holder that pauses longer than its TTL (a long garbage-collection pause, a frozen container, a
network partition) can still be running after another holder took the lock. `TryRun` cancels the
context, but code that ignores the context keeps going.

When a late write must never be applied, pass `Held.Token()` to the system that stores the result
and have it reject a token lower than the last one it accepted:

```sql
UPDATE exports SET body = $1, lock_token = $2
WHERE id = $3 AND lock_token <= $2
```

## Stores

| Store | Package | Use |
|---|---|---|
| PostgreSQL | `internal/infra/lock` | Default for any deployment with a database. |
| Memory | `internal/capabilities/lock` | Tests and single-process tools. Does not coordinate replicas. |

The PostgreSQL store keeps one row per held lock in the `locks` table:

- Acquiring is one `INSERT ... ON CONFLICT DO UPDATE ... WHERE expires_at <= statement_timestamp()`.
  Expiry is decided on the database clock, so replicas with skewed clocks agree.
- Statements run on the connection pool, outside the caller's transaction. Other replicas see a
  lock immediately, and rolling back the caller's transaction does not free it.
- It holds no connection while the lock is held and works through a transaction-mode pooler.
- Fencing tokens come from one sequence, so a token keeps growing for a name after its row was
  released.
- The table is logged. An unlogged table is emptied after a crash, which would give a lock to a
  second holder while the first is still running.
- Each process deletes a bounded batch of abandoned leases at most once a minute.

## Not included

- Automatic waiting queues or fairness. `Acquire` polls; callers are served in no fixed order.
- Shared (read) locks and re-entrant locks. Each acquisition has its own owner.
- A Redis store. Redis is not part of the default runtime.

The cache `Add` operation is not a lock; see [CACHE.md](CACHE.md).

Design record: [ADR 0016](adr/0016-lease-lock-capability.md).
