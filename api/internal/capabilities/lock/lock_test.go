package lock

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func newClockedManager() (*Manager, *fakeClock) {
	clock := &fakeClock{now: time.Unix(1_800_000_000, 0)}
	store := NewMemoryStore()
	store.SetClock(clock.Now)
	return NewManager(store, WithPollInterval(time.Millisecond)), clock
}

func TestTryAcquireGivesTheLockToOneHolder(t *testing.T) {
	manager, _ := newClockedManager()
	ctx := context.Background()

	first, ok, err := manager.TryAcquire(ctx, "invoice:42", time.Minute)
	require.NoError(t, err)
	require.True(t, ok)

	_, ok, err = manager.TryAcquire(ctx, "invoice:42", time.Minute)
	require.NoError(t, err)
	assert.False(t, ok, "a second holder must not get a held lock")

	_, ok, err = manager.TryAcquire(ctx, "invoice:43", time.Minute)
	require.NoError(t, err)
	assert.True(t, ok, "another name is an independent lock")

	require.NoError(t, first.Release(ctx))
	_, ok, err = manager.TryAcquire(ctx, "invoice:42", time.Minute)
	require.NoError(t, err)
	assert.True(t, ok, "a released lock is free again")
}

func TestExpiredLeaseIsTakenOverWithAHigherFencingToken(t *testing.T) {
	manager, clock := newClockedManager()
	ctx := context.Background()

	stale, ok, err := manager.TryAcquire(ctx, "report", time.Minute)
	require.NoError(t, err)
	require.True(t, ok)

	clock.Advance(time.Minute)
	fresh, ok, err := manager.TryAcquire(ctx, "report", time.Minute)
	require.NoError(t, err)
	require.True(t, ok, "an expired lease must not block the next holder")
	assert.Greater(t, fresh.Token(), stale.Token())

	// The stale holder can neither extend nor free the lock it no longer owns.
	require.ErrorIs(t, stale.Renew(ctx), ErrLost)
	require.NoError(t, stale.Release(ctx))
	_, ok, err = manager.TryAcquire(ctx, "report", time.Minute)
	require.NoError(t, err)
	assert.False(t, ok, "a stale release must not free the new holder's lock")
}

func TestRenewKeepsTheLeaseAndItsToken(t *testing.T) {
	manager, clock := newClockedManager()
	ctx := context.Background()

	held, ok, err := manager.TryAcquire(ctx, "sync", time.Minute)
	require.NoError(t, err)
	require.True(t, ok)
	token := held.Token()

	clock.Advance(50 * time.Second)
	require.NoError(t, held.Renew(ctx))
	clock.Advance(50 * time.Second)

	_, ok, err = manager.TryAcquire(ctx, "sync", time.Minute)
	require.NoError(t, err)
	assert.False(t, ok, "a renewed lease outlives its first expiry")
	assert.Equal(t, token, held.Token())
}

func TestRenewDoesNotReviveAnExpiredLease(t *testing.T) {
	manager, clock := newClockedManager()
	ctx := context.Background()

	held, ok, err := manager.TryAcquire(ctx, "sync", time.Minute)
	require.NoError(t, err)
	require.True(t, ok)

	clock.Advance(2 * time.Minute)
	require.ErrorIs(t, held.Renew(ctx), ErrLost, "an expired lease is lost even when nobody took it")
}

func TestAcquireWaitsForTheHolderThenGivesUp(t *testing.T) {
	manager := NewManager(NewMemoryStore(), WithPollInterval(time.Millisecond))
	ctx := context.Background()

	held, ok, err := manager.TryAcquire(ctx, "import", time.Minute)
	require.NoError(t, err)
	require.True(t, ok)

	_, err = manager.Acquire(ctx, "import", time.Minute, 20*time.Millisecond)
	require.ErrorIs(t, err, ErrNotAcquired)

	go func() {
		time.Sleep(10 * time.Millisecond)
		_ = held.Release(ctx)
	}()
	next, err := manager.Acquire(ctx, "import", time.Minute, 5*time.Second)
	require.NoError(t, err)
	assert.Greater(t, next.Token(), held.Token())
}

func TestAcquireStopsWhenTheContextEnds(t *testing.T) {
	manager := NewManager(NewMemoryStore(), WithPollInterval(time.Millisecond))
	_, ok, err := manager.TryAcquire(context.Background(), "import", time.Minute)
	require.NoError(t, err)
	require.True(t, ok)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	_, err = manager.Acquire(ctx, "import", time.Minute, time.Minute)
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestTryRunLetsExactlyOneOfManyCallersRun(t *testing.T) {
	manager := NewManager(NewMemoryStore())
	var ran, skipped atomic.Int32
	release := make(chan struct{})
	entered := make(chan struct{}, 1)

	var callers sync.WaitGroup
	for range 20 {
		callers.Go(func() {
			ok, err := manager.TryRun(context.Background(), "nightly", time.Minute,
				func(context.Context, *Held) error {
					entered <- struct{}{}
					<-release
					return nil
				})
			assert.NoError(t, err)
			if ok {
				ran.Add(1)
			} else {
				skipped.Add(1)
			}
		})
	}
	<-entered
	// Every other caller returns while the first still holds the lock.
	require.Eventually(t, func() bool { return skipped.Load() == 19 }, 5*time.Second, time.Millisecond)
	close(release)
	callers.Wait()
	assert.Equal(t, int32(1), ran.Load())

	ok, err := manager.TryRun(context.Background(), "nightly", time.Minute,
		func(context.Context, *Held) error { return nil })
	require.NoError(t, err)
	assert.True(t, ok, "TryRun releases the lock when fn returns")
}

func TestTryRunRenewsALeaseShorterThanTheWork(t *testing.T) {
	manager := NewManager(NewMemoryStore())
	ttl := 150 * time.Millisecond

	ok, err := manager.TryRun(context.Background(), "slow", ttl, func(ctx context.Context, _ *Held) error {
		// The work takes four leases; a second caller must stay locked out the whole time.
		deadline := time.After(4 * ttl)
		for {
			select {
			case <-deadline:
				return ctx.Err()
			case <-time.After(20 * time.Millisecond):
				_, taken, tryErr := manager.TryAcquire(context.Background(), "slow", ttl)
				if tryErr != nil || taken {
					return errors.New("another caller took a lock that was still being renewed")
				}
			}
		}
	})
	require.NoError(t, err)
	assert.True(t, ok)
}

// stealingStore reports every renewal as lost, as when another holder took an expired lease.
type stealingStore struct{ *MemoryStore }

func (stealingStore) Renew(context.Context, string, string, time.Duration) (Lease, error) {
	return Lease{}, ErrLost
}

func TestTryRunCancelsTheWorkWhenTheLeaseIsLost(t *testing.T) {
	manager := NewManager(stealingStore{NewMemoryStore()})

	ok, err := manager.TryRun(context.Background(), "export", 150*time.Millisecond,
		func(ctx context.Context, _ *Held) error {
			select {
			case <-ctx.Done():
				assert.ErrorIs(t, context.Cause(ctx), ErrLost)
				return nil
			case <-time.After(10 * time.Second):
				return errors.New("the work was not canceled after the lease was lost")
			}
		})
	assert.True(t, ok)
	require.ErrorIs(t, err, ErrLost, "a caller must learn that its work ran past the lease")
}

// failingStore accepts acquisitions and then fails every renewal with a transient error, as when
// the database becomes unreachable from one replica only.
type failingStore struct{ *MemoryStore }

func (failingStore) Renew(ctx context.Context, _, _ string, _ time.Duration) (Lease, error) {
	<-ctx.Done() // A hung statement returns only when its deadline passes.
	return Lease{}, errors.New("database unreachable")
}

func TestTryRunCancelsTheWorkByTheTimeTheLeaseCanExpire(t *testing.T) {
	manager := NewManager(failingStore{NewMemoryStore()})
	ttl := 300 * time.Millisecond
	started := time.Now()

	var canceledAfter time.Duration
	ok, err := manager.TryRun(context.Background(), "export", ttl,
		func(ctx context.Context, _ *Held) error {
			select {
			case <-ctx.Done():
				canceledAfter = time.Since(started)
				return nil
			case <-time.After(10 * time.Second):
				return errors.New("the work kept running after its lease could have expired")
			}
		})
	assert.True(t, ok)
	require.ErrorIs(t, err, ErrLost)
	// Another holder may take the lock once the TTL has passed, so the work must not run on.
	assert.LessOrEqual(t, canceledAfter, ttl+100*time.Millisecond)
}

func TestTryRunReturnsTheWorkErrorAndStillReleases(t *testing.T) {
	manager := NewManager(NewMemoryStore())
	boom := errors.New("boom")

	ok, err := manager.TryRun(context.Background(), "export", time.Minute,
		func(context.Context, *Held) error { return boom })
	assert.True(t, ok)
	require.ErrorIs(t, err, boom)

	_, free, err := manager.TryAcquire(context.Background(), "export", time.Minute)
	require.NoError(t, err)
	assert.True(t, free)
}

func TestReleaseRunsAfterTheCallerContextIsCanceled(t *testing.T) {
	manager := NewManager(NewMemoryStore())
	ctx, cancel := context.WithCancel(context.Background())
	held, ok, err := manager.TryAcquire(ctx, "export", time.Minute)
	require.NoError(t, err)
	require.True(t, ok)

	cancel()
	require.NoError(t, held.Release(ctx))
	_, free, err := manager.TryAcquire(context.Background(), "export", time.Minute)
	require.NoError(t, err)
	assert.True(t, free, "a canceled caller must still free its lock")
}

func TestInvalidRequestsAreRejected(t *testing.T) {
	manager := NewManager(NewMemoryStore())
	ctx := context.Background()

	for _, name := range []string{"", strings.Repeat("x", MaxNameLength+1)} {
		_, _, err := manager.TryAcquire(ctx, name, time.Minute)
		require.ErrorIs(t, err, ErrInvalidName)
	}
	for _, ttl := range []time.Duration{0, -time.Second, MinTTL - 1, MaxTTL + 1} {
		_, _, err := manager.TryAcquire(ctx, "ok", ttl)
		require.ErrorIs(t, err, ErrInvalidTTL)
	}
	_, _, err := NewManager(nil).TryAcquire(ctx, "ok", time.Minute)
	require.Error(t, err)
}
