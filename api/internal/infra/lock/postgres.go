// Package lock holds the PostgreSQL store behind the lock capability.
package lock

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/fastagi/fastbuild/api/internal/capabilities/lock"
)

const (
	// maxPruneBatch bounds one cleanup statement.
	maxPruneBatch = 10_000
	// sweepEvery is how often one process clears leases whose holders never released them.
	sweepEvery = time.Minute
	sweepBatch = 500
	// sweepTimeout keeps the cleanup from delaying the acquisition that triggered it for long.
	sweepTimeout = 2 * time.Second
)

// acquireSQL takes a free or expired lock in one statement evaluated on the database clock, so
// replicas with skewed clocks agree on expiry. A row whose lease is still live does not match the
// conflict update, and the statement then returns no row.
const acquireSQL = `
INSERT INTO locks AS held (name, owner, token, expires_at)
VALUES ($1, $2, nextval('lock_fencing_tokens'), statement_timestamp() + $3::bigint * interval '1 microsecond')
ON CONFLICT (name) DO UPDATE SET
    owner = EXCLUDED.owner,
    token = EXCLUDED.token,
    expires_at = EXCLUDED.expires_at
WHERE held.expires_at <= statement_timestamp()
RETURNING token, expires_at`

// renewSQL extends a lease only while its owner still holds it. An expired lease is never
// revived, even when nobody else took it.
const renewSQL = `
UPDATE locks
SET expires_at = statement_timestamp() + $3::bigint * interval '1 microsecond'
WHERE name = $1 AND owner = $2 AND expires_at > statement_timestamp()
RETURNING token, expires_at`

const releaseSQL = `DELETE FROM locks WHERE name = $1 AND owner = $2`

// pruneSQL deletes one bounded batch of expired leases whose holders never released them.
const pruneSQL = `
DELETE FROM locks
WHERE name IN (
    SELECT name FROM locks
    WHERE expires_at <= statement_timestamp()
    ORDER BY expires_at
    LIMIT $1
    FOR UPDATE SKIP LOCKED
)`

// PostgresStore keeps leases in the locks table. Every decision runs on the pool, outside any
// caller transaction, so other replicas see a lock at once and a rollback does not free it.
type PostgresStore struct {
	db        *sql.DB
	lastSweep atomic.Int64
}

// NewPostgresStore creates a store over the application connection pool.
func NewPostgresStore(db *sql.DB) (*PostgresStore, error) {
	if db == nil {
		return nil, errors.New("lock store requires a database")
	}
	return &PostgresStore{db: db}, nil
}

// Acquire implements lock.Store.
func (s *PostgresStore) Acquire(ctx context.Context, name, owner string, ttl time.Duration) (lock.Lease, bool, error) {
	var lease lock.Lease
	err := s.db.QueryRowContext(ctx, acquireSQL, name, owner, ttl.Microseconds()).Scan(&lease.Token, &lease.ExpiresAt)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return lock.Lease{}, false, nil
	case err != nil:
		return lock.Lease{}, false, fmt.Errorf("acquire lock: %w", err)
	}
	s.sweep(ctx)
	return lease, true, nil
}

// sweep removes a bounded batch of expired leases at most once per sweepEvery in this process.
// Expired rows never block anyone, so a failed sweep is ignored and retried later.
func (s *PostgresStore) sweep(ctx context.Context) {
	now := time.Now().UnixNano()
	last := s.lastSweep.Load()
	if now-last < int64(sweepEvery) || !s.lastSweep.CompareAndSwap(last, now) {
		return
	}
	sweepCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sweepTimeout)
	defer cancel()
	_, _ = s.PruneExpired(sweepCtx, sweepBatch) //nolint:errcheck // Best-effort cleanup; see above.
}

// Renew implements lock.Store.
func (s *PostgresStore) Renew(ctx context.Context, name, owner string, ttl time.Duration) (lock.Lease, error) {
	var lease lock.Lease
	err := s.db.QueryRowContext(ctx, renewSQL, name, owner, ttl.Microseconds()).Scan(&lease.Token, &lease.ExpiresAt)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return lock.Lease{}, lock.ErrLost
	case err != nil:
		return lock.Lease{}, fmt.Errorf("renew lock: %w", err)
	}
	return lease, nil
}

// Release implements lock.Store.
func (s *PostgresStore) Release(ctx context.Context, name, owner string) (bool, error) {
	result, err := s.db.ExecContext(ctx, releaseSQL, name, owner)
	if err != nil {
		return false, fmt.Errorf("release lock: %w", err)
	}
	released, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("release lock: %w", err)
	}
	return released > 0, nil
}

// PruneExpired deletes up to batch expired leases and reports how many it removed.
func (s *PostgresStore) PruneExpired(ctx context.Context, batch int) (int64, error) {
	if batch <= 0 || batch > maxPruneBatch {
		batch = maxPruneBatch
	}
	result, err := s.db.ExecContext(ctx, pruneSQL, batch)
	if err != nil {
		return 0, fmt.Errorf("prune locks: %w", err)
	}
	return result.RowsAffected()
}
