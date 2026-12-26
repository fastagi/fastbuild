package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/fastagi/fastbuild/api/pkg/clocktest"
)

func batchJobs(count int) []Job {
	jobs := make([]Job, count)
	for index := range jobs {
		jobs[index] = &batchJob{Name: fmt.Sprintf("job-%d", index)}
	}
	return jobs
}

func countCompletionTasks(t *testing.T, db *gorm.DB) int64 {
	t.Helper()
	var count int64
	require.NoError(t, db.Model(&TaskPO{}).Where("payload->>'type' = 'batchDone'").Count(&count).Error)
	return count
}

func TestPostgresBatchLastJobsFinishingTogetherDispatchOneCompletion(t *testing.T) {
	db := openWorkflowPostgres(t)
	driver, err := NewPostgresDriver(db)
	require.NoError(t, err)
	manager := batchTestManager(t, driver, &batchProbe{})
	ctx := context.Background()

	const jobs = 20
	for round := range 5 {
		queue := fmt.Sprintf("members-%d", round)
		id, err := manager.DispatchBatch(ctx, BatchOptions{Name: "race", Queue: queue, Completion: &batchDone{}}, batchJobs(jobs)...)
		require.NoError(t, err)
		claims := make([]*DurableClaim, jobs)
		for index := range claims {
			claims[index], err = driver.Claim(ctx, queue, time.Minute)
			require.NoError(t, err)
		}
		// Every job ends at the same moment, and every completion is sent twice.
		var (
			wait  sync.WaitGroup
			gate  = make(chan struct{})
			ended atomic.Int32
		)
		for _, claim := range claims {
			for range 2 {
				wait.Go(func() {
					<-gate
					if completeErr := driver.Complete(ctx, claim); completeErr != nil {
						assert.ErrorIs(t, completeErr, ErrLeaseLost)
						return
					}
					ended.Add(1)
				})
			}
		}
		close(gate)
		wait.Wait()
		assert.EqualValues(t, jobs, ended.Load())
		batch, err := manager.FindBatch(ctx, id)
		require.NoError(t, err)
		assert.True(t, batch.Successful(), "%+v", batch)
		assert.Equal(t, jobs, batch.Succeeded)
		assert.EqualValues(t, round+1, countCompletionTasks(t, db))
	}
}

func TestPostgresBatchSurvivesACrashBetweenHandlerAndCompletion(t *testing.T) {
	db := openWorkflowPostgres(t)
	clock := clocktest.New()
	driver, err := NewPostgresDriver(db, WithClock(clock.Now))
	require.NoError(t, err)
	manager := batchTestManager(t, driver, &batchProbe{})
	ctx := context.Background()
	id, err := manager.DispatchBatch(ctx, BatchOptions{Name: "crash", Completion: &batchDone{}}, &batchJob{Name: "a", Attempts: 2}, &batchJob{Name: "b", Attempts: 2})
	require.NoError(t, err)

	// The first worker runs the handler and dies before Complete.
	crashed, err := driver.Claim(ctx, "default", time.Minute)
	require.NoError(t, err)
	other, err := driver.Claim(ctx, "default", time.Hour)
	require.NoError(t, err)
	require.NoError(t, driver.Complete(ctx, other))
	batch, err := manager.FindBatch(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, 1, batch.Pending)
	assert.Zero(t, countCompletionTasks(t, db))

	clock.Advance(2 * time.Minute)
	redelivered, err := driver.Claim(ctx, "default", time.Minute)
	require.NoError(t, err)
	assert.Equal(t, crashed.ID, redelivered.ID)
	assert.Equal(t, id, redelivered.BatchID)
	require.NoError(t, driver.Complete(ctx, redelivered))
	require.ErrorIs(t, driver.Complete(ctx, crashed), ErrLeaseLost, "the first worker comes back too late")

	batch, err = manager.FindBatch(ctx, id)
	require.NoError(t, err)
	assert.True(t, batch.Successful())
	assert.Equal(t, 2, batch.Succeeded)
	assert.EqualValues(t, 1, countCompletionTasks(t, db))
}

func TestPostgresBatchProgressAndTaskCommitTogether(t *testing.T) {
	db := openWorkflowPostgres(t)
	driver, err := NewPostgresDriver(db)
	require.NoError(t, err)
	manager := batchTestManager(t, driver, &batchProbe{})
	ctx := context.Background()
	id, err := manager.DispatchBatch(ctx, BatchOptions{Name: "atomic", Completion: &batchDone{}}, &batchJob{Name: "a"})
	require.NoError(t, err)
	claim, err := driver.Claim(ctx, "default", time.Minute)
	require.NoError(t, err)

	// The completion job cannot be inserted, so neither the task nor the batch may end.
	require.NoError(t, db.Exec(`ALTER TABLE workflow_tasks ADD CONSTRAINT no_completion CHECK (payload->>'type' <> 'batchDone')`).Error)
	require.Error(t, driver.Complete(ctx, claim))
	batch, err := manager.FindBatch(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, 1, batch.Pending)
	var task TaskPO
	require.NoError(t, db.First(&task, "id = ?", claim.ID).Error)
	assert.Equal(t, taskStatusProcessing, task.Status)

	require.NoError(t, db.Exec(`ALTER TABLE workflow_tasks DROP CONSTRAINT no_completion`).Error)
	require.NoError(t, driver.Complete(ctx, claim))
	assert.EqualValues(t, 1, countCompletionTasks(t, db))
}

func TestPostgresBatchDeadLetteredByLeaseExpiryCancelsTheRest(t *testing.T) {
	db := openWorkflowPostgres(t)
	clock := clocktest.New()
	driver, err := NewPostgresDriver(db, WithClock(clock.Now))
	require.NoError(t, err)
	manager := batchTestManager(t, driver, &batchProbe{})
	ctx := context.Background()
	id, err := manager.DispatchBatch(ctx, BatchOptions{Name: "expired", Queue: "members", Completion: &batchDone{}, CompletionOn: BatchAlways}, batchJobs(3)...)
	require.NoError(t, err)
	_, err = driver.Claim(ctx, "members", time.Minute)
	require.NoError(t, err)

	clock.Advance(2 * time.Minute)
	claim, err := driver.Claim(ctx, "members", time.Minute)
	require.NoError(t, err)
	assert.Empty(t, claim.BatchID, "the claim that dead-letters a job goes straight to the completion job")
	assert.Contains(t, string(claim.Payload), "batchDone")
	batch, err := manager.FindBatch(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, [3]int{0, 1, 2}, [3]int{batch.Pending, batch.Failed, batch.Skipped})
	assert.True(t, batch.Canceled() && batch.Finished())
}

func TestPostgresBatchCountsTasksEndedByAnOlderWorker(t *testing.T) {
	db := openWorkflowPostgres(t)
	clock := clocktest.New()
	driver, err := NewPostgresDriver(db, WithClock(clock.Now))
	require.NoError(t, err)
	manager := batchTestManager(t, driver, &batchProbe{})
	ctx := context.Background()
	id, err := manager.DispatchBatch(ctx, BatchOptions{Name: "rolling deploy", Queue: "members", Completion: &batchDone{}}, batchJobs(2)...)
	require.NoError(t, err)
	_, err = driver.Claim(ctx, "idle", time.Minute) // uses up the first sweep
	require.ErrorIs(t, err, ErrQueueEmpty)

	// What a worker of an older release writes: the task ends and the batch is not touched.
	require.NoError(t, db.Exec(`UPDATE workflow_tasks SET status = 'completed', completed_at = now(), updated_at = now() - interval '90 days' WHERE queue = 'members'`).Error)
	deleted, err := driver.PruneFinished(ctx, time.Now().Add(-time.Hour), 100)
	require.NoError(t, err)
	assert.Zero(t, deleted, "an uncounted task is not pruned")

	clock.Advance(batchSweepInterval)
	_, err = driver.Claim(ctx, "idle", time.Minute)
	require.ErrorIs(t, err, ErrQueueEmpty)
	batch, err := manager.FindBatch(ctx, id)
	require.NoError(t, err)
	assert.True(t, batch.Successful(), "%+v", batch)
	assert.EqualValues(t, 1, countCompletionTasks(t, db))
}

func TestPostgresBatchCancelRacingClaimsNeverStartsAJobAfterwards(t *testing.T) {
	db := openWorkflowPostgres(t)
	driver, err := NewPostgresDriver(db)
	require.NoError(t, err)
	manager := batchTestManager(t, driver, &batchProbe{})
	ctx := context.Background()
	for round := range 10 {
		queue := fmt.Sprintf("members-%d", round)
		id, err := manager.DispatchBatch(ctx, BatchOptions{Name: "cancel race", Queue: queue, Completion: &batchDone{}, CompletionOn: BatchAlways}, batchJobs(40)...)
		require.NoError(t, err)

		var (
			wait     sync.WaitGroup
			canceled atomic.Bool
			late     atomic.Int32
			started  atomic.Int32
		)
		for range 6 {
			wait.Go(func() {
				for {
					before := canceled.Load()
					claim, claimErr := driver.Claim(ctx, queue, time.Minute)
					if errors.Is(claimErr, ErrQueueEmpty) {
						return
					}
					if !assert.NoError(t, claimErr) {
						return
					}
					if claim.BatchID == "" { // the completion job runs on the same queue
						assert.NoError(t, driver.Complete(ctx, claim))
						continue
					}
					if before {
						late.Add(1)
					}
					started.Add(1)
					assert.NoError(t, driver.Complete(ctx, claim))
				}
			})
		}
		wait.Go(func() {
			time.Sleep(time.Duration(round) * 2 * time.Millisecond)
			if cancelErr := manager.CancelBatch(ctx, id); !errors.Is(cancelErr, ErrBatchFinished) {
				assert.NoError(t, cancelErr)
			}
			canceled.Store(true)
		})
		wait.Wait()
		assert.Zero(t, late.Load(), "a claim that began after the cancellation returned a job")
		batch, err := manager.FindBatch(ctx, id)
		require.NoError(t, err)
		assert.True(t, batch.Finished(), "%+v", batch)
		assert.EqualValues(t, started.Load(), batch.Succeeded)
		assert.Equal(t, 40, batch.Succeeded+batch.Skipped)
		assert.EqualValues(t, round+1, countCompletionTasks(t, db))
	}
}

func TestPostgresBatchMixedConcurrentOperationsStayConsistent(t *testing.T) {
	db := openWorkflowPostgres(t)
	driver, err := NewPostgresDriver(db)
	require.NoError(t, err)
	probe := &batchProbe{}
	var executions atomic.Int32
	probe.onJob = func(ctx context.Context, job *batchJob) error {
		count := executions.Add(1)
		if strings.HasPrefix(job.Name, "job-") && count%5 == 0 {
			batch, _ := CurrentBatch(ctx)
			if addErr := batch.Add(ctx, &batchJob{Name: "child of " + job.Name, Key: job.Name}); addErr != nil {
				return addErr
			}
		}
		if count%7 == 0 {
			return errors.New("transient")
		}
		return nil
	}
	manager := batchTestManager(t, driver, probe)
	ctx := context.Background()
	jobs := make([]Job, 60)
	for index := range jobs {
		jobs[index] = &batchJob{Name: fmt.Sprintf("job-%d", index), Attempts: 3}
	}
	id, err := manager.DispatchBatch(ctx, BatchOptions{Name: "mixed", AllowFailures: true, Completion: &batchDone{}, CompletionOn: BatchAlways}, jobs...)
	require.NoError(t, err)
	startBatchWorker(t, manager, "default", 8)
	// Operators cancel single tasks meanwhile.
	var waiting []string
	require.NoError(t, db.Model(&TaskPO{}).Where("status = 'pending'").Limit(5).Pluck("id", &waiting).Error)
	for _, taskID := range waiting {
		if cancelErr := driver.Cancel(ctx, taskID); !errors.Is(cancelErr, ErrTaskNotFound) {
			require.NoError(t, cancelErr)
		}
	}
	batch := awaitBatch(t, manager, id)
	require.Eventually(t, func() bool { return probe.completions.Load() == 1 }, 10*time.Second, 5*time.Millisecond)
	assert.Zero(t, batch.Pending)
	assert.Equal(t, batch.Total, batch.Succeeded+batch.Failed+batch.Skipped)

	var stored struct{ Total, Succeeded, Failed, Skipped, Unsettled int }
	require.NoError(t, db.Raw(`SELECT count(*) AS total,
		count(*) FILTER (WHERE status = 'completed') AS succeeded, count(*) FILTER (WHERE status = 'failed') AS failed,
		count(*) FILTER (WHERE status = 'canceled') AS skipped, count(*) FILTER (WHERE batch_settled_at IS NULL) AS unsettled
		FROM workflow_tasks WHERE batch_id = ?`, id).Scan(&stored).Error)
	assert.Equal(t, [5]int{batch.Total, batch.Succeeded, batch.Failed, batch.Skipped, 0},
		[5]int{stored.Total, stored.Succeeded, stored.Failed, stored.Skipped, stored.Unsettled}, "the counters match the task ledger")
	assert.EqualValues(t, 1, countCompletionTasks(t, db))
}

func TestPostgresBatchJoinsTheCallersTransaction(t *testing.T) {
	db := openWorkflowPostgres(t)
	driver, err := NewPostgresDriver(db, WithTransactionResolver(workflowTestTransaction))
	require.NoError(t, err)
	manager := batchTestManager(t, driver, &batchProbe{})
	background := context.Background()
	rollback := errors.New("business failure")
	var id string
	err = db.Transaction(func(tx *gorm.DB) error {
		ctx := context.WithValue(background, workflowTestTransactionKey{}, tx)
		var dispatchErr error
		id, dispatchErr = manager.DispatchBatch(ctx, BatchOptions{Name: "tx"}, batchJobs(2)...)
		require.NoError(t, dispatchErr)
		batch, findErr := manager.FindBatch(ctx, id)
		require.NoError(t, findErr, "the transaction sees its own batch")
		assert.Equal(t, 2, batch.Pending)
		return rollback
	})
	require.ErrorIs(t, err, rollback)
	_, err = manager.FindBatch(background, id)
	require.ErrorIs(t, err, ErrBatchNotFound)

	require.NoError(t, manager.Dispatch(background, &batchJob{Name: "taken", Key: "k"}))
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		ctx := context.WithValue(background, workflowTestTransactionKey{}, tx)
		// The key belongs to a task outside the batch. The rejection leaves the transaction usable.
		_, conflict := manager.DispatchBatch(ctx, BatchOptions{Name: "conflict"}, &batchJob{Name: "taken", Key: "k"})
		require.ErrorIs(t, conflict, ErrIdempotencyConflict)
		var dispatchErr error
		id, dispatchErr = manager.DispatchBatch(ctx, BatchOptions{Name: "tx"}, batchJobs(2)...)
		return dispatchErr
	}))
	batch, err := manager.FindBatch(background, id)
	require.NoError(t, err)
	assert.Equal(t, 2, batch.Total)
	var batches int64
	require.NoError(t, db.Model(&BatchPO{}).Count(&batches).Error)
	assert.EqualValues(t, 1, batches)
}

func TestPostgresRetryFailedBatchTask(t *testing.T) {
	db := openWorkflowPostgres(t)
	driver, err := NewPostgresDriver(db)
	require.NoError(t, err)
	manager := batchTestManager(t, driver, &batchProbe{})
	ctx := context.Background()
	id, err := manager.DispatchBatch(ctx, BatchOptions{Name: "retry", AllowFailures: true, Queue: "members", Completion: &batchDone{}, CompletionOn: BatchAlways}, batchJobs(2)...)
	require.NoError(t, err)
	first, err := driver.Claim(ctx, "members", time.Minute)
	require.NoError(t, err)
	require.NoError(t, driver.Fail(ctx, first, errors.New("boom")))

	require.NoError(t, driver.RetryFailed(ctx, first.ID))
	batch, err := manager.FindBatch(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, [2]int{2, 0}, [2]int{batch.Pending, batch.Failed}, "the retried task is pending in its batch again")
	for range 2 {
		claim, claimErr := driver.Claim(ctx, "members", time.Minute)
		require.NoError(t, claimErr)
		require.NoError(t, driver.Fail(ctx, claim, errors.New("boom")))
	}
	batch, err = manager.FindBatch(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, [2]int{0, 2}, [2]int{batch.Pending, batch.Failed})
	assert.True(t, batch.Finished())

	// The batch has reported its result, so a later retry runs on its own.
	require.NoError(t, driver.RetryFailed(ctx, first.ID))
	claim, err := driver.Claim(ctx, "members", time.Minute)
	require.NoError(t, err)
	assert.Empty(t, claim.BatchID)
	require.NoError(t, driver.Complete(ctx, claim))
	after, err := manager.FindBatch(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, batch, after)
	assert.EqualValues(t, 1, countCompletionTasks(t, db))
}

func TestPostgresPruneBatchesKeepsRunningBatches(t *testing.T) {
	db := openWorkflowPostgres(t)
	clock := clocktest.New()
	driver, err := NewPostgresDriver(db, WithClock(clock.Now))
	require.NoError(t, err)
	manager := batchTestManager(t, driver, &batchProbe{})
	ctx := context.Background()
	finished, err := manager.DispatchBatch(ctx, BatchOptions{Name: "finished"})
	require.NoError(t, err)
	running, err := manager.DispatchBatch(ctx, BatchOptions{Name: "running"}, batchJobs(1)...)
	require.NoError(t, err)

	deleted, err := driver.PruneBatches(ctx, clock.Now(), 10)
	require.NoError(t, err)
	assert.Zero(t, deleted)
	deleted, err = driver.PruneBatches(ctx, clock.Now().Add(time.Hour), 10)
	require.NoError(t, err)
	assert.EqualValues(t, 1, deleted)
	_, err = manager.FindBatch(ctx, finished)
	require.ErrorIs(t, err, ErrBatchNotFound)
	_, err = manager.FindBatch(ctx, running)
	require.NoError(t, err)
	_, err = driver.PruneBatches(ctx, clock.Now(), 0)
	require.Error(t, err)
}

func TestPostgresPauseRacingClaims(t *testing.T) {
	db := openWorkflowPostgres(t)
	driver, err := NewPostgresDriver(db)
	require.NoError(t, err)
	replica, err := NewPostgresDriver(db)
	require.NoError(t, err)
	ctx := context.Background()
	for range 400 {
		require.NoError(t, driver.Push(ctx, "default", workflowTestPayload(t, uuid.NewString(), "")))
	}

	var (
		wait    sync.WaitGroup
		stop    atomic.Bool
		paused  atomic.Bool
		late    atomic.Int32
		claimed atomic.Int32
	)
	for range 8 {
		wait.Go(func() {
			for !stop.Load() {
				before := paused.Load()
				claim, claimErr := replica.Claim(ctx, "default", time.Minute)
				if errors.Is(claimErr, ErrQueueEmpty) {
					continue
				}
				if !assert.NoError(t, claimErr) {
					return
				}
				if before && paused.Load() {
					late.Add(1)
				}
				claimed.Add(1)
				assert.NoError(t, replica.Complete(ctx, claim))
			}
		})
	}
	processing := func() int64 {
		var count int64
		require.NoError(t, db.Model(&TaskPO{}).Where("status <> 'pending'").Count(&count).Error)
		return count
	}
	for range 8 {
		require.NoError(t, driver.PauseQueue(ctx, "default", time.Time{}))
		paused.Store(true)
		taken := processing()
		time.Sleep(15 * time.Millisecond)
		assert.Equal(t, taken, processing(), "no task leaves pending once PauseQueue returned")
		paused.Store(false)
		_, err := driver.ResumeQueue(ctx, "default")
		require.NoError(t, err)
		time.Sleep(10 * time.Millisecond)
	}
	stop.Store(true)
	wait.Wait()
	assert.Zero(t, late.Load())
	assert.Positive(t, claimed.Load())
}

func TestPostgresPauseUsesTheDriverClockAndOneQueue(t *testing.T) {
	db := openWorkflowPostgres(t)
	clock := clocktest.New()
	driver, err := NewPostgresDriver(db, WithClock(clock.Now))
	require.NoError(t, err)
	ctx := context.Background()
	for _, queue := range []string{"mail", "reports"} {
		require.NoError(t, driver.Push(ctx, queue, workflowTestPayload(t, uuid.NewString(), "")))
	}
	start := clock.Now()
	require.NoError(t, driver.PauseQueue(ctx, "mail", start.Add(time.Hour)))
	clock.Advance(time.Minute)
	require.NoError(t, driver.PauseQueue(ctx, "mail", start.Add(2*time.Hour)))
	pauses, err := driver.PausedQueues(ctx)
	require.NoError(t, err)
	require.Len(t, pauses, 1)
	assert.True(t, pauses[0].PausedAt.Equal(start), "extending a pause keeps its start")
	assert.True(t, pauses[0].Until.Equal(start.Add(2*time.Hour)))

	_, err = driver.Claim(ctx, "mail", time.Minute)
	require.ErrorIs(t, err, ErrQueueEmpty)
	_, err = driver.Claim(ctx, "reports", time.Minute)
	require.NoError(t, err, "other queues keep running")

	clock.Set(start.Add(2 * time.Hour))
	pauses, err = driver.PausedQueues(ctx)
	require.NoError(t, err)
	assert.Empty(t, pauses)
	_, err = driver.Claim(ctx, "mail", time.Minute)
	require.NoError(t, err)
	resumed, err := driver.ResumeQueue(ctx, "mail")
	require.NoError(t, err)
	assert.False(t, resumed, "the pause had already ended")
}

func TestPostgresClaimQueryKeepsItsIndexes(t *testing.T) {
	db := openWorkflowPostgres(t)
	require.NoError(t, db.Exec(`
		INSERT INTO workflow_tasks (id, queue, payload, payload_hash, status, attempts, max_attempts, available_at, lease_token, fencing_token, last_failure_code, created_at, updated_at)
		SELECT gen_random_uuid(), 'queue-' || (n % 20), '{}', '', CASE WHEN n % 10 = 0 THEN 'pending' ELSE 'completed' END, 0, 3, now(), '', 0, '', now(), now()
		FROM generate_series(1, 40000) AS n`).Error)
	require.NoError(t, db.Exec("ANALYZE workflow_tasks").Error)
	explain := func(query string) string {
		var lines []string
		require.NoError(t, db.Raw("EXPLAIN "+query).Scan(&lines).Error)
		return strings.Join(lines, "\n")
	}

	claim := explain(db.ToSQL(func(tx *gorm.DB) *gorm.DB {
		return claimableTasks(tx, "queue-0", time.Now().UTC()).Take(&TaskPO{})
	}))
	t.Log(claim)
	assert.Contains(t, claim, "idx_workflow_tasks_claim")
	assert.Contains(t, claim, "One-Time Filter", "the pause is checked once, not per task")
	assert.NotContains(t, claim, "Seq Scan on workflow_tasks")

	sweep := explain(`SELECT DISTINCT batch_id FROM workflow_tasks WHERE batch_id IS NOT NULL AND batch_settled_at IS NULL AND status IN ('completed', 'failed', 'canceled') LIMIT 100`)
	t.Log(sweep)
	assert.Contains(t, sweep, "idx_workflow_tasks_batch_open")
}

func TestPostgresBatchTaskKeepsItsBatchWhenThePayloadLostIt(t *testing.T) {
	db := openWorkflowPostgres(t)
	driver, err := NewPostgresDriver(db)
	require.NoError(t, err)
	probe := &batchProbe{}
	var seen atomic.Value
	probe.onJob = func(ctx context.Context, _ *batchJob) error {
		if handle, ok := CurrentBatch(ctx); ok {
			seen.Store(handle.ID())
		}
		return nil
	}
	manager := batchTestManager(t, driver, probe)
	id, err := manager.DispatchBatch(context.Background(), BatchOptions{Name: "rewritten"}, batchJobs(1)...)
	require.NoError(t, err)
	// A retry by an older worker rewrites the payload without the fields it does not know.
	var row TaskPO
	require.NoError(t, db.First(&row).Error)
	var envelope JobPayload
	require.NoError(t, json.Unmarshal(row.Payload, &envelope))
	envelope.BatchID = ""
	payload, err := json.Marshal(envelope)
	require.NoError(t, err)
	require.NoError(t, db.Model(&TaskPO{}).Where("id = ?", row.ID).Update("payload", taskPayload(payload)).Error)

	startBatchWorker(t, manager, "default", 1)
	awaitBatch(t, manager, id)
	assert.Equal(t, id, seen.Load())
}

func TestPostgresCancelAndPauseWaitForAClaimInFlight(t *testing.T) {
	operations := map[string]func(ctx context.Context, driver *PostgresDriver, batchID string) error{
		"cancel": func(ctx context.Context, driver *PostgresDriver, batchID string) error {
			return driver.CancelBatch(ctx, batchID)
		},
		"pause": func(ctx context.Context, driver *PostgresDriver, _ string) error {
			return driver.PauseQueue(ctx, "members", time.Time{})
		},
	}
	for name, operation := range operations {
		t.Run(name, func(t *testing.T) {
			db := openWorkflowPostgres(t)
			driver, err := NewPostgresDriver(db)
			require.NoError(t, err)
			manager := batchTestManager(t, driver, &batchProbe{})
			ctx := context.Background()
			id, err := manager.DispatchBatch(ctx, BatchOptions{Name: "in flight", Queue: "members"}, batchJobs(2)...)
			require.NoError(t, err)
			// The claim stays open for a while after it chose its task and checked batch and pause.
			require.NoError(t, db.Exec(`CREATE FUNCTION slow_claim() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN PERFORM pg_sleep(0.5); RETURN NEW; END $$`).Error)
			require.NoError(t, db.Exec(`CREATE TRIGGER slow_claim BEFORE UPDATE ON workflow_tasks FOR EACH ROW WHEN (NEW.status = 'processing') EXECUTE FUNCTION slow_claim()`).Error)
			claimed := make(chan error, 1)
			go func() {
				_, claimErr := driver.Claim(ctx, "members", time.Minute)
				claimed <- claimErr
			}()
			require.Eventually(t, func() bool {
				var sleeping int64
				require.NoError(t, db.Raw(`SELECT count(*) FROM pg_stat_activity WHERE wait_event = 'PgSleep' AND query LIKE '%workflow_tasks%' AND pid <> pg_backend_pid()`).Scan(&sleeping).Error)
				return sleeping > 0
			}, 5*time.Second, 5*time.Millisecond)

			require.NoError(t, operation(ctx, driver, id))
			var processing int64
			require.NoError(t, db.Model(&TaskPO{}).Where("status = 'processing'").Count(&processing).Error)
			assert.EqualValues(t, 1, processing, "the operation returned while a claim could still start a job")
			require.NoError(t, <-claimed)
			_, err = driver.Claim(ctx, "members", time.Minute)
			require.ErrorIs(t, err, ErrQueueEmpty)
		})
	}
}
