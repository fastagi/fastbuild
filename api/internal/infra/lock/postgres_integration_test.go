package lock

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/database/migrations"
	"github.com/fastagi/fastbuild/api/internal/capabilities/lock"
	testplatform "github.com/fastagi/fastbuild/api/internal/infra/testing"
)

// openLockTable opens an isolated PostgreSQL schema holding the real migrated locks table.
func openLockTable(tb testing.TB) *sql.DB {
	tb.Helper()
	db := testplatform.OpenPostgres(tb, nil)
	if err := migrations.All()[migrations.LocksMigration].Up(db); err != nil {
		tb.Fatalf("migrate locks: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		tb.Fatalf("sql.DB: %v", err)
	}
	sqlDB.SetMaxOpenConns(16)
	sqlDB.SetMaxIdleConns(16)
	return sqlDB
}

func newTestManager(tb testing.TB, db *sql.DB) *lock.Manager {
	tb.Helper()
	store, err := NewPostgresStore(db)
	require.NoError(tb, err)
	return lock.NewManager(store, lock.WithPollInterval(5*time.Millisecond))
}

func TestPostgresLockAdmitsOneHolderAcrossReplicas(t *testing.T) {
	db := openLockTable(t)
	// Two managers model two replicas sharing one database.
	replicas := []*lock.Manager{newTestManager(t, db), newTestManager(t, db)}
	ctx := context.Background()

	var holders, maxHolders, runs atomic.Int32
	var callers sync.WaitGroup
	for index := range 64 {
		callers.Go(func() {
			held, err := replicas[index%2].Acquire(ctx, "ledger", time.Minute, 30*time.Second)
			if !assert.NoError(t, err) {
				return
			}
			current := holders.Add(1)
			for {
				seen := maxHolders.Load()
				if current <= seen || maxHolders.CompareAndSwap(seen, current) {
					break
				}
			}
			time.Sleep(time.Millisecond)
			runs.Add(1)
			holders.Add(-1)
			assert.NoError(t, held.Release(ctx))
		})
	}
	callers.Wait()

	assert.Equal(t, int32(64), runs.Load(), "every caller eventually ran")
	assert.Equal(t, int32(1), maxHolders.Load(), "two callers held the lock at the same time")
}

func TestPostgresLockFencingTokensGrowAcrossHoldersAndReleases(t *testing.T) {
	db := openLockTable(t)
	manager := newTestManager(t, db)
	ctx := context.Background()

	var last int64
	for range 5 {
		held, ok, err := manager.TryAcquire(ctx, "ledger", time.Minute)
		require.NoError(t, err)
		require.True(t, ok)
		assert.Greater(t, held.Token(), last, "a later holder must get a higher token after a release")
		last = held.Token()
		require.NoError(t, held.Release(ctx))
	}
}

func TestPostgresLockExpiresOnTheDatabaseClock(t *testing.T) {
	db := openLockTable(t)
	manager := newTestManager(t, db)
	ctx := context.Background()

	stale, ok, err := manager.TryAcquire(ctx, "export", 200*time.Millisecond)
	require.NoError(t, err)
	require.True(t, ok)

	_, ok, err = manager.TryAcquire(ctx, "export", time.Minute)
	require.NoError(t, err)
	require.False(t, ok, "a live lease blocks the next holder")

	fresh, err := manager.Acquire(ctx, "export", time.Minute, 10*time.Second)
	require.NoError(t, err, "an expired lease is taken over without a release")
	assert.Greater(t, fresh.Token(), stale.Token())

	// The stale holder can neither extend nor free the lock it lost.
	require.ErrorIs(t, stale.Renew(ctx), lock.ErrLost)
	require.NoError(t, stale.Release(ctx))
	_, ok, err = manager.TryAcquire(ctx, "export", time.Minute)
	require.NoError(t, err)
	assert.False(t, ok, "a stale release must not free the new holder's lock")
}

func TestPostgresLockRenewDoesNotReviveAnExpiredLease(t *testing.T) {
	db := openLockTable(t)
	manager := newTestManager(t, db)
	ctx := context.Background()

	held, ok, err := manager.TryAcquire(ctx, "export", 150*time.Millisecond)
	require.NoError(t, err)
	require.True(t, ok)
	token := held.Token()

	require.NoError(t, held.Renew(ctx))
	assert.Equal(t, token, held.Token(), "a renewal keeps the fencing token")

	time.Sleep(300 * time.Millisecond)
	require.ErrorIs(t, held.Renew(ctx), lock.ErrLost)
}

func TestPostgresLockIsVisibleOutsideTheCallerTransaction(t *testing.T) {
	db := openLockTable(t)
	manager := newTestManager(t, db)
	ctx := context.Background()

	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	held, ok, err := manager.TryAcquire(ctx, "checkout", time.Minute)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, tx.Rollback())

	_, ok, err = manager.TryAcquire(ctx, "checkout", time.Minute)
	require.NoError(t, err)
	assert.False(t, ok, "rolling back the caller's transaction must not free the lock")
	require.NoError(t, held.Release(ctx))
}

func TestPostgresLockTryRunSurvivesWorkLongerThanTheLease(t *testing.T) {
	db := openLockTable(t)
	manager := newTestManager(t, db)
	rival := newTestManager(t, db)
	ttl := 300 * time.Millisecond

	ok, err := manager.TryRun(context.Background(), "rebuild", ttl, func(ctx context.Context, _ *lock.Held) error {
		deadline := time.After(4 * ttl)
		for {
			select {
			case <-deadline:
				return ctx.Err()
			case <-time.After(25 * time.Millisecond):
				_, taken, tryErr := rival.TryAcquire(context.Background(), "rebuild", ttl)
				if tryErr != nil || taken {
					return fmt.Errorf("a rival took a lock that was still being renewed: %v", tryErr)
				}
			}
		}
	})
	require.NoError(t, err)
	assert.True(t, ok)
}

func TestPostgresLockPruneRemovesOnlyExpiredLeases(t *testing.T) {
	db := openLockTable(t)
	store, err := NewPostgresStore(db)
	require.NoError(t, err)
	ctx := context.Background()

	for index := range 3 {
		_, ok, acquireErr := store.Acquire(ctx, fmt.Sprintf("gone:%d", index), "owner", 100*time.Millisecond)
		require.NoError(t, acquireErr)
		require.True(t, ok)
	}
	_, ok, err := store.Acquire(ctx, "live", "owner", time.Minute)
	require.NoError(t, err)
	require.True(t, ok)

	time.Sleep(250 * time.Millisecond)
	removed, err := store.PruneExpired(ctx, 100)
	require.NoError(t, err)
	assert.Equal(t, int64(3), removed)

	_, err = store.Renew(ctx, "live", "owner", time.Minute)
	require.NoError(t, err, "a live lease must survive pruning")
}

func TestPostgresLockAcquireSweepsAbandonedLeases(t *testing.T) {
	db := openLockTable(t)
	writer, err := NewPostgresStore(db)
	require.NoError(t, err)
	ctx := context.Background()

	// The first acquisition sweeps an empty table, then abandons its lease.
	_, ok, err := writer.Acquire(ctx, "abandoned", "owner", 100*time.Millisecond)
	require.NoError(t, err)
	require.True(t, ok)
	time.Sleep(250 * time.Millisecond)

	// A fresh process has not swept yet, so its first acquisition clears the abandoned lease.
	other, err := NewPostgresStore(db)
	require.NoError(t, err)
	_, ok, err = other.Acquire(ctx, "unrelated", "owner", time.Minute)
	require.NoError(t, err)
	require.True(t, ok)

	var remaining int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM locks`).Scan(&remaining))
	assert.Equal(t, 1, remaining, "only the live lease is left")
}

func TestNewPostgresStoreRequiresADatabase(t *testing.T) {
	_, err := NewPostgresStore(nil)
	require.Error(t, err)
}
