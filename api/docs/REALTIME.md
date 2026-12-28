# Realtime Hints

`internal/capabilities/realtime` tells connected clients that something changed, on whichever API
replica they are connected to. The notification starter uses it for
`GET /v1/notification-events`; other starters can use it the same way.

A message is a hint, not data: a topic, an event type, and an ID. The receiver reads the current
state through its ordinary, authorized endpoint. Messages can be lost and are never stored, so
nothing may depend on receiving one. For work that must happen, use a queue
([`WORKFLOW.md`](WORKFLOW.md)).

## Using It

```go
// In a repository, inside or outside a transaction.
err := publisher.Publish(ctx, realtime.Message{
	Topic: "invoices:org:42", Type: "updated", ID: "1042",
})

// In a streaming handler.
subscription, err := subscriber.Subscribe(ctx, "invoices:org:42")
defer subscription.Close()
for event := range subscription.Events() {
	if event.Resync {
		// Events may be missing. Send the client the current state.
	}
}
```

- Inject `realtime.Publisher` or `realtime.Subscriber`. Wire binds both to the configured broker.
- **Build a topic from the authenticated identity, never from request input.** The topic is the only
  thing that keeps one user's events from another.
- Topic, type, and ID allow only short identifiers, so a title or an email address is rejected
  with `ErrInvalidMessage`. This also keeps a message far below PostgreSQL's 8000-byte limit.
- Publishing in a transaction (`database.RunInTransaction`) delivers on commit and nothing on
  rollback, including a rollback to a savepoint. Publish with the context of that transaction.
- Subscribe before you read the state you send first. A change in between then arrives as an event.
- In tests use `realtime.NewMemory()`, with `realtime.WithAfterCommit(database.AfterCommit)` when the
  code under test publishes in a transaction.

## Delivery

| Situation | What a subscriber sees |
|---|---|
| Normal | Every message for its topic, in commit order, on every replica |
| It reads too slowly (more than 32 unread events) | The unread events are replaced by one `Resync` |
| The LISTEN connection was lost and is back | One `Resync` |
| The broker shuts down | The channel closes |

A slow subscriber never delays another one. The PostgreSQL broker holds **one** LISTEN connection
per process, opened by the first subscription. A process that only publishes, such as a worker or a
command, opens none. Lost connections are retried after 0.5 to 30 seconds with jitter. While there is
no connection, open subscriptions stay open and new ones fail with `ErrUnavailable` after 3 seconds.

After connecting, the broker sends itself a notification through the main pool and waits for it.
A connection that accepts `LISTEN` but receives nothing is therefore treated as unavailable instead
of looking healthy.

## Configuration

| Key | Default | Meaning |
|---|---|---|
| `REALTIME_DRIVER` | `postgres` | `postgres` reaches every replica. `memory` reaches one process only. `disabled` refuses streams, and clients poll. |
| `REALTIME_LISTEN_DSN` | empty | `postgres://` URL for the LISTEN connection. Empty uses the `DB_*` settings. It is a secret. |
| `REALTIME_MAX_STREAMS` | `1000` | Open streams per API process |
| `REALTIME_MAX_STREAMS_PER_USER` | `10` | Open streams per user per API process |
| `REALTIME_SESSION_CHECK_INTERVAL` | `30s` | How often a stream re-checks its session, `1s` to `5m` |

`MIDDLEWARE_STREAM_MAX_DURATION` bounds one stream (see
[`MIDDLEWARE.md`](MIDDLEWARE.md#streaming-routes)). Without a database the broker is disabled.

### Connection Poolers

`LISTEN` needs a session of its own, so it does not work through PgBouncer in transaction or
statement mode. If `DB_HOST` is such a pooler, set `REALTIME_LISTEN_DSN` to the **same database**
on the PostgreSQL server itself, or to a session-mode pool. Publishing works through any pooler.
If this is wrong, the API logs `realtime.listener_disconnected` with a message that names the
setting, and streams answer `503`.

The role in the DSN needs only `CONNECT`. In production the URL must state an `sslmode` that
requires TLS.

## Session Checks

A stream authenticates once, like any request. After that it re-checks the session every
`REALTIME_SESSION_CHECK_INTERVAL`, so a revoked or expired session or a disabled account loses its
stream within that time. The check does not count as activity: an open stream alone does not keep
an idle session alive. If the check itself fails, for example because the database is down, the
stream ends too.

## Reverse Proxies

Responses carry `X-Accel-Buffering: no`, which nginx obeys. Other proxies need configuration:

- **Do not buffer or compress `text/event-stream`.** A buffered stream delivers nothing until it ends.
- **Allow an idle response longer than 15 seconds**, the keep-alive interval, and a total response
  time of at least `MIDDLEWARE_STREAM_MAX_DURATION`.
- **Close the upstream request when the client disconnects**, which is the usual default. Otherwise
  abandoned streams use up the limits until they reach their maximum duration.
- **Use HTTP/2 or HTTP/3 towards browsers.** With HTTP/1.1 a browser opens at most six connections
  per origin, and every visible tab holds one of them.

```nginx
location = /api/notification-events {   # the browser route of apps/web
    proxy_pass http://web;
    proxy_http_version 1.1;
    proxy_set_header Connection "";
    proxy_buffering off;
    gzip off;
    proxy_read_timeout 60s;             # between two reads; keep-alives arrive every 15s
}
```

Apply the same to `/v1/notification-events` if a proxy sits between the Web server and the API.

## Sizing

| Resource | Cost |
|---|---|
| PostgreSQL connections | One per API process that serves streams, outside `DB_MAX_OPEN_CONNS`. With `REALTIME_LISTEN_DSN` it also bypasses the pooler. |
| Pool connections | None while a stream is idle; its session check and snapshot borrow one briefly |
| Session checks | Open streams / interval: 1000 streams at `30s` are about 33 short queries per second |
| Sockets and memory | One connection and two goroutines per stream on the API, plus a browser and an upstream connection on the Web server. Raise the file descriptor limit to match. |
| Limits | Per process: *N* replicas allow *N* times `REALTIME_MAX_STREAMS`, and up to *N* times the per-user limit |

Every process receives every message and drops those without a subscriber, so the cost of a message
grows with the number of replicas. PostgreSQL also takes one database-wide lock while a transaction
that called `NOTIFY` commits, which serializes those commits. That suits user-visible changes. It does
not suit thousands of publishing transactions per second: publish one message per batch, or
replace the broker behind the `realtime.Broker` interface.

A replica that shuts down ends its streams at once. Clients reconnect with jitter.

## Logs

| Event | Meaning |
|---|---|
| `realtime.listener_ready` | Connected, and delivery is proven |
| `realtime.listener_disconnected` | Connection lost or refused, with the reason and `retry_in` |
| `realtime.message_rejected` | Something else sent an invalid payload on the `fastbuild_realtime` channel |
| `notification.stream_session_ended` | A stream ended because its session did |

The LISTEN connection appears in `pg_stat_activity` with an `application_name` ending in ` realtime`.
