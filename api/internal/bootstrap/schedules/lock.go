package schedules

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/fastagi/fastbuild/api/internal/capabilities/lock"
	infralock "github.com/fastagi/fastbuild/api/internal/infra/lock"
)

const (
	// scheduleLockPrefix namespaces schedule locks inside the shared locks table.
	scheduleLockPrefix = "schedule:"
	// scheduleLockTTL is the lease a run holds and renews. A replica that dies mid-run blocks the
	// same schedule on other replicas for at most this long.
	scheduleLockTTL = time.Minute
)

// Locker runs a scheduled task while holding a named single-runner lock.
type Locker interface {
	// TryRun runs fn while holding the lock for name. It reports false without running fn when
	// another holder owns the lock.
	TryRun(ctx context.Context, name string, fn func(context.Context) error) (bool, error)
}

// LeaseLocker holds a renewed lease from the lock capability for the length of a run, so only
// one replica runs a schedule at a time. It takes no dedicated connection and works through a
// transaction-mode pooler.
type LeaseLocker struct {
	manager *lock.Manager
}

// NewLeaseLocker creates a locker over a lock manager.
func NewLeaseLocker(manager *lock.Manager) *LeaseLocker {
	return &LeaseLocker{manager: manager}
}

// NewPostgresLeaseLocker creates a locker over the application connection pool.
func NewPostgresLeaseLocker(db *sql.DB) (*LeaseLocker, error) {
	store, err := infralock.NewPostgresStore(db)
	if err != nil {
		return nil, fmt.Errorf("schedule lock: %w", err)
	}
	return NewLeaseLocker(lock.NewManager(store)), nil
}

// TryRun implements Locker. The task's context is canceled when the lease is lost.
func (l *LeaseLocker) TryRun(
	ctx context.Context,
	name string,
	fn func(context.Context) error,
) (bool, error) {
	if l == nil || l.manager == nil {
		return false, errors.New("schedule lock requires a lock manager")
	}
	return l.manager.TryRun(ctx, scheduleLockPrefix+name, scheduleLockTTL,
		func(runCtx context.Context, _ *lock.Held) error { return fn(runCtx) })
}
