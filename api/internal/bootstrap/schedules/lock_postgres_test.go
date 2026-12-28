package schedules

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/database/migrations"
	infratesting "github.com/fastagi/fastbuild/api/internal/infra/testing"
)

// openLockTable opens an isolated schema holding the migrated locks table that replicas share.
func openLockTable(t *testing.T) *sql.DB {
	t.Helper()
	db := infratesting.OpenPostgres(t, nil)
	require.NoError(t, migrations.All()[migrations.LocksMigration].Up(db))
	sqlDB, err := db.DB()
	require.NoError(t, err)
	return sqlDB
}

// newReplicaLocker builds an independent locker over the shared table, standing in for one
// worker replica.
func newReplicaLocker(t *testing.T, db *sql.DB) *LeaseLocker {
	t.Helper()
	locker, err := NewPostgresLeaseLocker(db)
	require.NoError(t, err)
	return locker
}

func uniqueScheduleName(t *testing.T) string {
	t.Helper()
	return fmt.Sprintf("test:%s:%d", t.Name(), time.Now().UnixNano())
}

func TestLeaseLockerLetsExactlyOneConcurrentRunnerExecute(t *testing.T) {
	table := openLockTable(t)
	replicas := []*LeaseLocker{newReplicaLocker(t, table), newReplicaLocker(t, table)}
	name := uniqueScheduleName(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var executions atomic.Int32
	entered := make(chan struct{}, len(replicas))
	release := make(chan struct{})
	type outcome struct {
		ran bool
		err error
	}
	outcomes := make(chan outcome, len(replicas))
	start := make(chan struct{})
	var runners sync.WaitGroup
	for _, replica := range replicas {
		runners.Add(1)
		go func() {
			defer runners.Done()
			<-start
			ran, err := replica.TryRun(ctx, name, func(context.Context) error {
				executions.Add(1)
				entered <- struct{}{}
				<-release
				return nil
			})
			outcomes <- outcome{ran: ran, err: err}
		}()
	}
	close(start)

	// One runner enters the task; the other returns immediately without running it.
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("no runner acquired the schedule lock")
	}
	var skipped outcome
	select {
	case skipped = <-outcomes:
	case <-ctx.Done():
		t.Fatal("the second runner did not return while the lock was held")
	}
	require.NoError(t, skipped.err)
	assert.False(t, skipped.ran, "the second runner must skip while the lock is held")

	close(release)
	runners.Wait()
	winner := <-outcomes
	require.NoError(t, winner.err)
	assert.True(t, winner.ran)
	assert.Equal(t, int32(1), executions.Load())

	// The lock is released afterwards, so the next due run on any replica proceeds.
	for _, replica := range replicas {
		ran, err := replica.TryRun(ctx, name, func(context.Context) error { return nil })
		require.NoError(t, err)
		assert.True(t, ran)
	}
}

func TestLeaseLockerReleasesAfterFailureAndCancellation(t *testing.T) {
	table := openLockTable(t)
	locker := newReplicaLocker(t, table)
	other := newReplicaLocker(t, table)
	name := uniqueScheduleName(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	want := errors.New("prune failed")
	ran, err := locker.TryRun(ctx, name, func(context.Context) error { return want })
	assert.True(t, ran)
	require.ErrorIs(t, err, want)

	// A run whose context was canceled mid-task must still give the lock back.
	runCtx, cancelRun := context.WithCancel(ctx)
	ran, err = locker.TryRun(runCtx, name, func(taskCtx context.Context) error {
		cancelRun()
		return taskCtx.Err()
	})
	assert.True(t, ran)
	require.ErrorIs(t, err, context.Canceled)

	ran, err = other.TryRun(ctx, name, func(context.Context) error { return nil })
	require.NoError(t, err)
	assert.True(t, ran, "another replica must acquire the lock after failed and canceled runs")

	// Different schedules never block each other.
	ran, err = locker.TryRun(ctx, name, func(taskCtx context.Context) error {
		otherRan, otherErr := other.TryRun(taskCtx, name+":other", func(context.Context) error { return nil })
		assert.True(t, otherRan)
		return otherErr
	})
	require.NoError(t, err)
	assert.True(t, ran)
}

func TestRegisteredScheduleRunsOnOnlyOneReplicaAtATime(t *testing.T) {
	var executions atomic.Int32
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	definition := Definition{
		Name:    uniqueScheduleName(t),
		Cadence: HourlyAt(5),
		Enabled: true,
		Run: func(context.Context) error {
			executions.Add(1)
			entered <- struct{}{}
			<-release
			return nil
		},
	}
	due := time.Date(2026, 1, 2, 9, 5, 0, 0, time.UTC)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Each replica has its own scheduler and connection pool, like two `fastbuild work` pods.
	table := openLockTable(t)
	firstManager, secondManager := newScheduleTestManager(), newScheduleTestManager()
	first := Register(firstManager, []Definition{definition}, newReplicaLocker(t, table))
	second := Register(secondManager, []Definition{definition}, newReplicaLocker(t, table))

	require.NoError(t, firstManager.RunDue(ctx, due))
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("the first replica did not run the schedule")
	}
	require.NoError(t, secondManager.RunDue(ctx, due))
	require.NoError(t, second.Wait(), "the second replica skips without an error")

	close(release)
	require.NoError(t, first.Wait())
	assert.Equal(t, int32(1), executions.Load())
}

func TestLeaseLockerRequiresADatabase(t *testing.T) {
	_, err := NewPostgresLeaseLocker(nil)
	require.Error(t, err)

	ran, err := NewLeaseLocker(nil).TryRun(context.Background(), "any", func(context.Context) error { return nil })
	assert.False(t, ran)
	assert.Error(t, err)
}
