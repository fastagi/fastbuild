# ADR 0016: Lease Lock Capability

- Status: Accepted
- Date: 2026-12-26
- Relates to: [ADR 0012](0012-cache-capability-boundary.md) decision on `Add`

## Context

The only cross-replica lock was a PostgreSQL session advisory lock inside
`internal/bootstrap/schedules`. Modules could not use it, it held one pool connection for the whole
run, and it did not work through a transaction-mode pooler. ADR 0012 states that cache `Add` is not
a lock and lists what a lock must define: ownership tokens, bounded leases, compare-and-delete
release, renewal, fencing, and outage rules.

## Decision

1. `internal/capabilities/lock` owns the API (`Manager`, `Held`, `Store`) and an in-process store.
   `internal/infra/lock` owns the PostgreSQL store. Modules depend on the capability.
2. **Lease.** Every lock has a TTL between 100 ms and 24 hours. There is no lock without expiry.
3. **Ownership.** Each acquisition gets a random 128-bit owner. Renew and release match on name and
   owner, so a stale holder can neither extend nor free a lock it lost.
4. **Atomicity and time source.** Acquire, renew, and release are one statement each, evaluated on
   the database clock (`statement_timestamp()`).
5. **Renewal never revives.** Renewing an expired lease returns `ErrLost`, even when nobody else
   took the lock. The holder may already have overrun its exclusion window.
6. **Fencing.** One sequence issues a token per acquisition. Tokens grow across holders and across
   release and re-acquire of the same name.
7. **Durability.** The `locks` table is logged, unlike `rate_limit_buckets`. Losing rows after a
   crash would admit a second holder.
8. **Transactions.** Lock statements run on the pool, never in the caller's transaction.
9. **Outage behavior.** A store error is returned to the caller; nothing falls back to a local
   lock. `TryRun` cancels the work when a renewal reports the lease lost, or when renewals have
   failed for a full TTL.
10. **Cleanup.** Each process deletes at most 500 expired rows once a minute, triggered by an
    acquisition. No long-lived goroutine exists.
11. Built-in schedules use this capability with a one-minute renewed lease and the name
    `schedule:<name>`. The advisory locker is removed.

## Consequences

- Workers no longer need a direct or session-mode connection, or a spare pool connection per
  running schedule.
- A replica that dies mid-run blocks that schedule on other replicas for up to one minute. The
  advisory lock was freed as soon as the session ended.
- Schedules need the `locks` table: migrations must run before workers start.
- A lease cannot stop a paused holder from writing late. Callers that need that guarantee pass the
  fencing token to the storage they write to.

## Not decided

A Redis store, waiting queues, shared locks, and a metrics surface are left until a consumer
needs them.
