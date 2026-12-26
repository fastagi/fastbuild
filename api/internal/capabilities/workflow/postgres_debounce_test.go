package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// debounceTestClock is a driver clock a test moves forward.
type debounceTestClock struct{ nanos atomic.Int64 }

func newDebounceTestClock() *debounceTestClock {
	clock := &debounceTestClock{}
	clock.nanos.Store(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).UnixNano())
	return clock
}

func (c *debounceTestClock) Now() time.Time          { return time.Unix(0, c.nanos.Load()).UTC() }
func (c *debounceTestClock) Advance(d time.Duration) { c.nanos.Add(int64(d)) }

func debounceTestPayload(t *testing.T, value int) []byte {
	t.Helper()
	data, err := json.Marshal(map[string]int{"value": value})
	require.NoError(t, err)
	payload, err := json.Marshal(JobPayload{ID: uuid.NewString(), Type: "debounceTestJob", Data: data, MaxRetries: 3, CreatedAt: time.Now().UTC()})
	require.NoError(t, err)
	return payload
}

func debounceTestRows(t *testing.T, db *gorm.DB, conditions string, args ...any) []TaskPO {
	t.Helper()
	var rows []TaskPO
	require.NoError(t, db.Where(conditions, args...).Order("created_at ASC, id ASC").Find(&rows).Error)
	return rows
}

func TestPostgresDebounceConcurrentDispatchesRunOnceWithLatestPayload(t *testing.T) {
	db := openWorkflowPostgres(t)
	clock := newDebounceTestClock()
	driver, err := NewPostgresDriver(db, WithClock(clock.Now))
	require.NoError(t, err)
	recorder := &debounceRecorder{}
	manager := debounceTestManager(driver, recorder, 0)
	ctx := context.Background()

	const dispatches = 100
	ids := make([]string, dispatches)
	var wait sync.WaitGroup
	for worker := range 10 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			for index := worker; index < dispatches; index += 10 {
				id, dispatchErr := manager.DispatchTask(ctx, &debounceTestJob{Value: index + 1, Key: "report:1", Wait: time.Minute})
				assert.NoError(t, dispatchErr)
				ids[index] = id
			}
		}()
	}
	wait.Wait()

	rows := debounceTestRows(t, db, "queue = ?", "default")
	require.Len(t, rows, 1, "100 concurrent dispatches of one key keep one row")
	assert.Equal(t, taskStatusPending, rows[0].Status)
	for _, id := range ids {
		assert.Equal(t, rows[0].ID, id, "every dispatch returns the ID of the one pending task")
	}
	stored := debounceValue(t, rows[0].Payload)
	assert.True(t, stored >= 1 && stored <= dispatches, "the row holds one of the dispatched payloads")
	var envelope JobPayload
	require.NoError(t, json.Unmarshal(rows[0].Payload, &envelope))
	assert.Equal(t, rows[0].ID, envelope.ID, "the stored payload keeps the ID of its row")

	// One more dispatch, after all the others, is unambiguously the latest.
	lastID, err := manager.DispatchTask(ctx, &debounceTestJob{Value: 4242, Key: "report:1", Wait: time.Minute})
	require.NoError(t, err)
	assert.Equal(t, rows[0].ID, lastID)

	workerCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	worker := manager.NewWorker(WorkerConfig{Queue: "default", Concurrency: 4, Sleep: 5 * time.Millisecond, Timeout: 10 * time.Second})
	require.NoError(t, worker.Start(workerCtx))
	defer worker.Stop()

	time.Sleep(100 * time.Millisecond)
	assert.Empty(t, recorder.handled(), "the task does not run inside the debounce window")

	clock.Advance(time.Minute)
	require.Eventually(t, func() bool {
		return len(debounceTestRows(t, db, "status = ?", taskStatusCompleted)) == 1
	}, 10*time.Second, 10*time.Millisecond)
	time.Sleep(100 * time.Millisecond)
	assert.Equal(t, []int{4242}, recorder.handled(), "the burst runs once, with the latest payload")
	assert.Len(t, debounceTestRows(t, db, "queue = ?", "default"), 1)
}

func TestPostgresDebounceKeysAndQueuesAreIndependent(t *testing.T) {
	db := openWorkflowPostgres(t)
	driver, err := NewPostgresDriver(db)
	require.NoError(t, err)
	ctx := context.Background()
	options := func(key string) DebounceOptions { return DebounceOptions{Key: key, For: time.Minute} }

	first, err := driver.PushTaskDebounced(ctx, "default", debounceTestPayload(t, 1), options("a"))
	require.NoError(t, err)
	second, err := driver.PushTaskDebounced(ctx, "default", debounceTestPayload(t, 2), options("b"))
	require.NoError(t, err)
	otherQueue, err := driver.PushTaskDebounced(ctx, "reports", debounceTestPayload(t, 3), options("a"))
	require.NoError(t, err)
	merged, err := driver.PushTaskDebounced(ctx, "default", debounceTestPayload(t, 4), options("a"))
	require.NoError(t, err)
	// An ordinary task and an idempotent task never join a burst.
	require.NoError(t, driver.Push(ctx, "default", workflowTestPayload(t, uuid.NewString(), "")))
	require.NoError(t, driver.Push(ctx, "default", workflowTestPayload(t, uuid.NewString(), "a")))

	assert.Equal(t, first, merged)
	assert.NotEqual(t, first, second)
	assert.NotEqual(t, first, otherQueue)
	assert.Len(t, debounceTestRows(t, db, "1 = 1"), 5)
	rows := debounceTestRows(t, db, "id = ?", first)
	require.Len(t, rows, 1)
	assert.Equal(t, 4, debounceValue(t, rows[0].Payload))
	rows = debounceTestRows(t, db, "id = ?", second)
	require.Len(t, rows, 1)
	assert.Equal(t, 2, debounceValue(t, rows[0].Payload))
}

func TestPostgresDebounceMaxWaitCapsPostponement(t *testing.T) {
	db := openWorkflowPostgres(t)
	clock := newDebounceTestClock()
	started := clock.Now()
	driver, err := NewPostgresDriver(db, WithClock(clock.Now))
	require.NoError(t, err)
	ctx := context.Background()
	availableAt := func(id string) time.Time {
		rows := debounceTestRows(t, db, "id = ?", id)
		require.Len(t, rows, 1)
		return rows[0].AvailableAt.UTC()
	}

	capped := DebounceOptions{Key: "capped", For: time.Minute, MaxWait: 150 * time.Second}
	id, err := driver.PushTaskDebounced(ctx, "default", debounceTestPayload(t, 1), capped)
	require.NoError(t, err)
	assert.Equal(t, started.Add(time.Minute), availableAt(id))

	uncapped := DebounceOptions{Key: "uncapped", For: time.Minute}
	uncappedID, err := driver.PushTaskDebounced(ctx, "default", debounceTestPayload(t, 1), uncapped)
	require.NoError(t, err)

	clock.Advance(50 * time.Second)
	_, err = driver.PushTaskDebounced(ctx, "default", debounceTestPayload(t, 2), capped)
	require.NoError(t, err)
	assert.Equal(t, started.Add(110*time.Second), availableAt(id), "below the cap every dispatch postpones by the full window")

	clock.Advance(50 * time.Second)
	_, err = driver.PushTaskDebounced(ctx, "default", debounceTestPayload(t, 3), capped)
	require.NoError(t, err)
	assert.Equal(t, started.Add(150*time.Second), availableAt(id), "the cap is measured from the first dispatch")
	_, err = driver.PushTaskDebounced(ctx, "default", debounceTestPayload(t, 3), uncapped)
	require.NoError(t, err)
	assert.Equal(t, started.Add(160*time.Second), availableAt(uncappedID), "without a cap the task keeps moving")

	clock.Advance(49 * time.Second)
	_, err = driver.PushTaskDebounced(ctx, "default", debounceTestPayload(t, 4), capped)
	require.NoError(t, err)
	assert.Equal(t, started.Add(150*time.Second), availableAt(id))
	_, err = driver.Claim(ctx, "default", time.Minute)
	require.ErrorIs(t, err, ErrQueueEmpty, "one second before the cap nothing is due")

	clock.Advance(time.Second)
	claim, err := driver.Claim(ctx, "default", time.Minute)
	require.NoError(t, err)
	assert.Equal(t, id, claim.ID)
	assert.Equal(t, 4, debounceValue(t, claim.Payload))

	// A window longer than the cap is cut to the cap from the first dispatch on.
	shortID, err := driver.PushTaskDebounced(ctx, "default", debounceTestPayload(t, 1), DebounceOptions{Key: "short", For: time.Hour, MaxWait: time.Minute})
	require.NoError(t, err)
	assert.Equal(t, clock.Now().Add(time.Minute), availableAt(shortID))
}

func TestPostgresDebounceDispatchAfterClaimCreatesNewTask(t *testing.T) {
	db := openWorkflowPostgres(t)
	clock := newDebounceTestClock()
	driver, err := NewPostgresDriver(db, WithClock(clock.Now))
	require.NoError(t, err)
	ctx := context.Background()
	options := DebounceOptions{Key: "report:1", For: time.Minute}

	firstID, err := driver.PushTaskDebounced(ctx, "default", debounceTestPayload(t, 1), options)
	require.NoError(t, err)
	clock.Advance(time.Minute)
	claim, err := driver.Claim(ctx, "default", time.Minute)
	require.NoError(t, err)
	require.Equal(t, firstID, claim.ID)

	secondID, err := driver.PushTaskDebounced(ctx, "default", debounceTestPayload(t, 2), options)
	require.NoError(t, err)
	assert.NotEqual(t, firstID, secondID, "a claimed task has left the burst")
	mergedID, err := driver.PushTaskDebounced(ctx, "default", debounceTestPayload(t, 3), options)
	require.NoError(t, err)
	assert.Equal(t, secondID, mergedID)

	running := debounceTestRows(t, db, "id = ?", firstID)
	require.Len(t, running, 1)
	assert.Equal(t, taskStatusProcessing, running[0].Status)
	assert.Equal(t, 1, debounceValue(t, running[0].Payload), "the running task keeps its payload")
	assert.Nil(t, running[0].DebounceKey, "a claim releases the debounce key")
	assert.NotNil(t, running[0].DebounceStartedAt)
	require.NoError(t, driver.Complete(ctx, claim))

	pending := debounceTestRows(t, db, "id = ?", secondID)
	require.Len(t, pending, 1)
	assert.Equal(t, taskStatusPending, pending[0].Status)
	assert.Equal(t, 3, debounceValue(t, pending[0].Payload))
	assert.Len(t, debounceTestRows(t, db, "1 = 1"), 2)
}

func TestPostgresDebounceNeverMergesIntoARetriedTask(t *testing.T) {
	db := openWorkflowPostgres(t)
	clock := newDebounceTestClock()
	driver, err := NewPostgresDriver(db, WithClock(clock.Now))
	require.NoError(t, err)
	ctx := context.Background()
	options := DebounceOptions{Key: "report:1", For: time.Minute}

	retriedID, err := driver.PushTaskDebounced(ctx, "default", debounceTestPayload(t, 1), options)
	require.NoError(t, err)
	clock.Advance(time.Minute)
	claim, err := driver.Claim(ctx, "default", time.Minute)
	require.NoError(t, err)
	// The worker returns the failed attempt to pending; it waits for its retry time.
	require.NoError(t, driver.Retry(ctx, claim, claim.Payload, clock.Now().Add(time.Hour), errors.New("boom")))

	newID, err := driver.PushTaskDebounced(ctx, "default", debounceTestPayload(t, 2), options)
	require.NoError(t, err)
	assert.NotEqual(t, retriedID, newID, "a dispatch never merges into a task waiting for a retry")

	retried := debounceTestRows(t, db, "id = ?", retriedID)
	require.Len(t, retried, 1)
	assert.Equal(t, taskStatusPending, retried[0].Status)
	assert.Equal(t, 1, retried[0].Attempts, "the retried task keeps its attempt count")
	assert.Equal(t, 1, debounceValue(t, retried[0].Payload), "the retried task keeps its payload")
	assert.Equal(t, clock.Now().Add(time.Hour), retried[0].AvailableAt.UTC(), "the retried task keeps its retry time")

	fresh := debounceTestRows(t, db, "id = ?", newID)
	require.Len(t, fresh, 1)
	assert.Zero(t, fresh[0].Attempts)
	assert.Equal(t, 2, debounceValue(t, fresh[0].Payload))

	// A dead-lettered task that an operator retries also stays outside the burst.
	require.NoError(t, db.Model(&TaskPO{}).Where("id = ?", retriedID).Update("status", taskStatusFailed).Error)
	require.NoError(t, driver.RetryFailed(ctx, retriedID))
	mergedID, err := driver.PushTaskDebounced(ctx, "default", debounceTestPayload(t, 3), options)
	require.NoError(t, err)
	assert.Equal(t, newID, mergedID)
	assert.Len(t, debounceTestRows(t, db, "status = ?", taskStatusPending), 2)
}

func TestPostgresDebounceWorkerRetriesAFailedAttemptWithItsOwnPayload(t *testing.T) {
	db := openWorkflowPostgres(t)
	// The worker schedules retries on the wall clock, so this test uses it too.
	driver, err := NewPostgresDriver(db)
	require.NoError(t, err)
	recorder := &debounceRecorder{}
	// The first execution fails, so the worker retries the task through the driver.
	manager := debounceTestManager(driver, recorder, 1)
	ctx := context.Background()

	firstID, err := manager.DispatchTask(ctx, &debounceTestJob{Value: 1, Key: "report:1", Wait: 20 * time.Millisecond})
	require.NoError(t, err)

	workerCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	worker := manager.NewWorker(WorkerConfig{Queue: "default", Concurrency: 1, Sleep: 5 * time.Millisecond, Timeout: 10 * time.Second})
	require.NoError(t, worker.Start(workerCtx))
	defer worker.Stop()

	// The first attempt has run; its retry waits about a second.
	require.Eventually(t, func() bool { return len(recorder.handled()) == 1 }, 10*time.Second, 5*time.Millisecond)
	secondID, err := manager.DispatchTask(ctx, &debounceTestJob{Value: 2, Key: "report:1", Wait: time.Hour})
	require.NoError(t, err)
	assert.NotEqual(t, firstID, secondID)

	require.Eventually(t, func() bool {
		return len(debounceTestRows(t, db, "id = ? AND status = ? AND attempts = 2", firstID, taskStatusCompleted)) == 1
	}, 10*time.Second, 10*time.Millisecond)
	assert.Equal(t, []int{1, 1}, recorder.handled(), "the failed attempt is retried with its own payload")
	waiting := debounceTestRows(t, db, "id = ?", secondID)
	require.Len(t, waiting, 1)
	assert.Equal(t, taskStatusPending, waiting[0].Status)
	assert.Zero(t, waiting[0].Attempts)
}

func TestPostgresDebounceCanceledTaskDoesNotBlockTheKey(t *testing.T) {
	db := openWorkflowPostgres(t)
	driver, err := NewPostgresDriver(db)
	require.NoError(t, err)
	ctx := context.Background()
	options := DebounceOptions{Key: "report:1", For: time.Minute}

	canceledID, err := driver.PushTaskDebounced(ctx, "default", debounceTestPayload(t, 1), options)
	require.NoError(t, err)
	require.NoError(t, driver.Cancel(ctx, canceledID))
	nextID, err := driver.PushTaskDebounced(ctx, "default", debounceTestPayload(t, 2), options)
	require.NoError(t, err)
	assert.NotEqual(t, canceledID, nextID)
}

func TestPostgresDebounceRejectsIdempotencyKeyAndInvalidOptions(t *testing.T) {
	db := openWorkflowPostgres(t)
	driver, err := NewPostgresDriver(db)
	require.NoError(t, err)
	manager := debounceTestManager(driver, nil, 0)
	ctx := context.Background()

	_, err = manager.DispatchTask(ctx, &debounceTestJob{Value: 1, Key: "report:1", Wait: time.Minute, Idempotency: "invoice:1"})
	require.ErrorIs(t, err, ErrInvalidDebounce)
	_, err = driver.PushTaskDebounced(ctx, "default", workflowTestPayload(t, uuid.NewString(), "invoice:1"), DebounceOptions{Key: "report:1", For: time.Minute})
	require.ErrorIs(t, err, ErrInvalidDebounce, "the driver rejects a payload that carries an idempotency key")
	_, err = driver.PushTaskDebounced(ctx, "default", debounceTestPayload(t, 1), DebounceOptions{Key: "report:1"})
	require.ErrorIs(t, err, ErrInvalidDebounce)
	_, err = driver.PushTaskDebounced(ctx, "default", debounceTestPayload(t, 1), DebounceOptions{Key: " ", For: time.Minute})
	require.ErrorIs(t, err, ErrInvalidDebounce)

	assert.Empty(t, debounceTestRows(t, db, "1 = 1"))
}

func TestPostgresDebounceJoinsTheCallersTransaction(t *testing.T) {
	db := openWorkflowPostgres(t)
	driver, err := NewPostgresDriver(db, WithTransactionResolver(workflowTestTransaction))
	require.NoError(t, err)
	ctx := context.Background()
	options := DebounceOptions{Key: "report:1", For: time.Minute}

	rollback := errors.New("business failure")
	err = db.Transaction(func(tx *gorm.DB) error {
		txCtx := context.WithValue(ctx, workflowTestTransactionKey{}, tx)
		_, pushErr := driver.PushTaskDebounced(txCtx, "default", debounceTestPayload(t, 1), options)
		require.NoError(t, pushErr)
		return rollback
	})
	require.ErrorIs(t, err, rollback)
	assert.Empty(t, debounceTestRows(t, db, "1 = 1"), "a dispatch in a rolled-back transaction leaves nothing")

	committedID, err := driver.PushTaskDebounced(ctx, "default", debounceTestPayload(t, 2), options)
	require.NoError(t, err)

	// A rolled-back merge leaves the waiting task as it was.
	err = db.Transaction(func(tx *gorm.DB) error {
		txCtx := context.WithValue(ctx, workflowTestTransactionKey{}, tx)
		mergedID, pushErr := driver.PushTaskDebounced(txCtx, "default", debounceTestPayload(t, 3), options)
		require.NoError(t, pushErr)
		assert.Equal(t, committedID, mergedID)
		return rollback
	})
	require.ErrorIs(t, err, rollback)
	rows := debounceTestRows(t, db, "1 = 1")
	require.Len(t, rows, 1)
	assert.Equal(t, 2, debounceValue(t, rows[0].Payload))

	// A committed merge is visible, and the transaction stays usable after it.
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		txCtx := context.WithValue(ctx, workflowTestTransactionKey{}, tx)
		_, pushErr := driver.PushTaskDebounced(txCtx, "default", debounceTestPayload(t, 4), options)
		require.NoError(t, pushErr)
		return tx.Exec("SELECT 1").Error
	}))
	rows = debounceTestRows(t, db, "1 = 1")
	require.Len(t, rows, 1)
	assert.Equal(t, 4, debounceValue(t, rows[0].Payload))
}

func TestPostgresDebounceUnderSimpleProtocol(t *testing.T) {
	db := openWorkflowPostgresWith(t, true)
	driver, err := NewPostgresDriver(db)
	require.NoError(t, err)
	ctx := context.Background()
	options := DebounceOptions{Key: "it's \"quoted\"", For: 1500 * time.Millisecond, MaxWait: time.Minute}

	first, err := driver.PushTaskDebounced(ctx, "default", debounceTestPayload(t, 1), options)
	require.NoError(t, err)
	second, err := driver.PushTaskDebounced(ctx, "default", debounceTestPayload(t, 2), options)
	require.NoError(t, err)
	assert.Equal(t, first, second)
	rows := debounceTestRows(t, db, "1 = 1")
	require.Len(t, rows, 1)
	assert.Equal(t, 2, debounceValue(t, rows[0].Payload))
}
