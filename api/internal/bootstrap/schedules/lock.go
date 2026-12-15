package schedules

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"time"
)

// advisoryUnlockTimeout bounds the release so a canceled run still frees its lock promptly.
const advisoryUnlockTimeout = 5 * time.Second

// Locker runs a scheduled task while holding a named single-runner lock.
type Locker interface {
	// TryRun runs fn while holding the lock for name. It reports false without running fn when
	// another holder owns the lock.
	TryRun(ctx context.Context, name string, fn func(context.Context) error) (bool, error)
}

// PostgresAdvisoryLocker takes a PostgreSQL session advisory lock on a dedicated connection, so
// only one replica runs a schedule at a time. Session locks need a direct connection or a
// session-mode pooler; a transaction-mode pooler does not preserve them.
type PostgresAdvisoryLocker struct {
	db *sql.DB
}

// NewPostgresAdvisoryLocker creates a locker over the application connection pool.
func NewPostgresAdvisoryLocker(db *sql.DB) *PostgresAdvisoryLocker {
	return &PostgresAdvisoryLocker{db: db}
}

// AdvisoryLockKey derives the stable 64-bit advisory lock key for a schedule name.
func AdvisoryLockKey(name string) int64 {
	hash := fnv.New64a()
	_, _ = hash.Write([]byte("fastbuild.schedule:" + name))
	return int64(hash.Sum64()) //nolint:gosec // The key only needs a stable bit pattern.
}

// TryRun implements Locker.
func (l *PostgresAdvisoryLocker) TryRun(
	ctx context.Context,
	name string,
	fn func(context.Context) error,
) (bool, error) {
	if l == nil || l.db == nil {
		return false, errors.New("schedule lock requires a database")
	}
	conn, err := l.db.Conn(ctx)
	if err != nil {
		return false, fmt.Errorf("open schedule lock connection: %w", err)
	}
	defer conn.Close() //nolint:errcheck // Returning the connection to the pool cannot be retried.

	key := AdvisoryLockKey(name)
	var acquired bool
	if scanErr := conn.QueryRowContext(ctx, "SELECT pg_try_advisory_lock($1)", key).Scan(&acquired); scanErr != nil {
		return false, fmt.Errorf("acquire schedule lock: %w", scanErr)
	}
	if !acquired {
		return false, nil
	}
	defer releaseAdvisoryLock(ctx, conn, name, key)

	return true, fn(ctx)
}

// releaseAdvisoryLock unlocks on the same session. When the unlock cannot be confirmed, the
// connection is discarded so PostgreSQL releases the lock by ending the session.
func releaseAdvisoryLock(ctx context.Context, conn *sql.Conn, name string, key int64) {
	unlockCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), advisoryUnlockTimeout)
	defer cancel()

	var released bool
	err := conn.QueryRowContext(unlockCtx, "SELECT pg_advisory_unlock($1)", key).Scan(&released)
	if err == nil && released {
		return
	}
	slog.WarnContext(ctx, "schedule.lock_release_failed", "schedule", name)
	_ = conn.Raw(func(any) error { return driver.ErrBadConn }) //nolint:errcheck // Forces the pool to drop the session.
}
