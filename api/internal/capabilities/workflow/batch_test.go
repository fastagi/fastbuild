package workflow

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// batchJob is one member of a test batch. Its behavior comes from the probe its factory injects.
type batchJob struct {
	Name     string        `json:"name"`
	Fail     bool          `json:"fail"`
	Key      string        `json:"key"`
	Wait     time.Duration `json:"wait"`
	Attempts int           `json:"attempts"`

	probe *batchProbe
}

func (j *batchJob) Handle(ctx context.Context) error {
	j.probe.record(j.Name)
	if j.probe.onJob != nil {
		if err := j.probe.onJob(ctx, j); err != nil {
			return err
		}
	}
	if j.Fail {
		return errors.New("job failed")
	}
	return nil
}

func (j *batchJob) IdempotencyKey() string    { return j.Key }
func (j *batchJob) Delay() time.Duration      { return j.Wait }
func (j *batchJob) MaxRetries() int           { return max(j.Attempts, 1) }
func (j *batchJob) RetryDelay() time.Duration { return 0 }

type batchDone struct {
	probe *batchProbe
}

func (j *batchDone) Handle(ctx context.Context) error {
	j.probe.completions.Add(1)
	if handle, ok := CurrentBatch(ctx); ok {
		batch, err := handle.Find(ctx)
		if err != nil {
			return err
		}
		j.probe.mu.Lock()
		j.probe.final = &batch
		j.probe.mu.Unlock()
	}
	return nil
}

type batchProbe struct {
	mu          sync.Mutex
	ran         []string
	final       *Batch
	completions atomic.Int32
	onJob       func(ctx context.Context, job *batchJob) error
}

func (p *batchProbe) record(name string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ran = append(p.ran, name)
}

func (p *batchProbe) names() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.ran...)
}

func (p *batchProbe) finalBatch() *Batch {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.final
}

func batchTestManager(t *testing.T, driver Driver, probe *batchProbe) *QueueManager {
	t.Helper()
	manager := NewQueueManager()
	manager.RegisterDriver("test", driver)
	require.NoError(t, manager.SetDefaultDriver("test"))
	manager.RegisterJobFactory(&batchJob{}, func() Job { return &batchJob{probe: probe} })
	manager.RegisterJobFactory(&batchDone{}, func() Job { return &batchDone{probe: probe} })
	return manager
}

func startBatchWorker(t *testing.T, manager *QueueManager, queue string, concurrency int) {
	t.Helper()
	worker := manager.NewWorker(WorkerConfig{
		Queue: queue, Concurrency: concurrency, Sleep: 5 * time.Millisecond, Timeout: 10 * time.Second,
		FailedJobHandler: func(context.Context, *JobPayload, error) {},
	})
	require.NoError(t, worker.Start(context.Background()))
	t.Cleanup(worker.Stop)
}

func awaitBatch(t *testing.T, manager *QueueManager, id string) Batch {
	t.Helper()
	var batch Batch
	require.Eventually(t, func() bool {
		found, err := manager.FindBatch(context.Background(), id)
		batch = found
		return err == nil && found.Finished()
	}, 20*time.Second, 5*time.Millisecond, "batch did not finish")
	return batch
}

// batchDriverCases runs a test against every driver that supports batches.
func batchDriverCases(t *testing.T, run func(t *testing.T, driver Driver)) {
	t.Helper()
	t.Run("memory", func(t *testing.T) {
		driver := NewMemoryDriver(256)
		t.Cleanup(func() { _ = driver.Close() })
		run(t, driver)
	})
	for name, simple := range map[string]bool{"postgres": false, "postgres simple protocol": true} {
		t.Run(name, func(t *testing.T) {
			driver, err := NewPostgresDriver(openWorkflowPostgresWith(t, simple))
			require.NoError(t, err)
			run(t, driver)
		})
	}
}

func TestBatchOutcomesDecideTheCompletionJob(t *testing.T) {
	good := func(name string) *batchJob { return &batchJob{Name: name} }
	bad := func(name string) *batchJob { return &batchJob{Name: name, Fail: true, Attempts: 2} }
	cases := map[string]struct {
		options       BatchOptions
		jobs          []Job
		completions   int32
		succeeded     int
		failed        int
		skipped       int
		canceled      bool
		progressTotal int
	}{
		"success only, all succeed":              {BatchOptions{}, []Job{good("a"), good("b")}, 1, 2, 0, 0, false, 2},
		"success only, a failure":                {BatchOptions{AllowFailures: true}, []Job{bad("a"), good("b")}, 0, 1, 1, 0, false, 2},
		"always, failures allowed":               {BatchOptions{AllowFailures: true, CompletionOn: BatchAlways}, []Job{bad("a"), good("b")}, 1, 1, 1, 0, false, 2},
		"always, a failure cancels the rest":     {BatchOptions{CompletionOn: BatchAlways}, []Job{&batchJob{Name: "a", Fail: true}, good("b"), good("c")}, 1, 0, 1, 2, true, 3},
		"success only, no jobs finishes at once": {BatchOptions{}, nil, 1, 0, 0, 0, false, 0},
	}
	batchDriverCases(t, func(t *testing.T, driver Driver) {
		for name, test := range cases {
			t.Run(name, func(t *testing.T) {
				probe := &batchProbe{}
				manager := batchTestManager(t, driver, probe)
				options := test.options
				options.Name, options.Queue, options.Completion = name, "q-"+name, &batchDone{}
				id, err := manager.DispatchBatch(context.Background(), options, test.jobs...)
				require.NoError(t, err)
				startBatchWorker(t, manager, "q-"+name, 1)

				batch := awaitBatch(t, manager, id)
				assert.Equal(t, name, batch.Name)
				assert.Equal(t, test.progressTotal, batch.Total)
				assert.Equal(t, [4]int{0, test.succeeded, test.failed, test.skipped}, [4]int{batch.Pending, batch.Succeeded, batch.Failed, batch.Skipped})
				assert.Equal(t, test.canceled, batch.Canceled())
				assert.Equal(t, test.failed+test.skipped == 0, batch.Successful())
				assert.Equal(t, 100, batch.Progress())
				if test.completions > 0 {
					require.Eventually(t, func() bool { return probe.finalBatch() != nil }, 10*time.Second, 5*time.Millisecond)
					assert.True(t, probe.finalBatch().Finished(), "the completion job reads the finished batch")
				}
				time.Sleep(30 * time.Millisecond) // give a wrong second completion time to show itself
				assert.Equal(t, test.completions, probe.completions.Load())
				if test.canceled {
					assert.Equal(t, []string{"a"}, probe.names(), "waiting jobs of a canceled batch are skipped")
				}
			})
		}
	})
}

func TestBatchRetriesCountOnce(t *testing.T) {
	batchDriverCases(t, func(t *testing.T, driver Driver) {
		probe := &batchProbe{}
		var attempts atomic.Int32
		probe.onJob = func(context.Context, *batchJob) error {
			if attempts.Add(1) < 3 {
				return errors.New("not yet")
			}
			return nil
		}
		manager := batchTestManager(t, driver, probe)
		id, err := manager.DispatchBatch(context.Background(), BatchOptions{Name: "retry", Completion: &batchDone{}}, &batchJob{Name: "a", Attempts: 5})
		require.NoError(t, err)
		startBatchWorker(t, manager, "default", 1)

		batch := awaitBatch(t, manager, id)
		assert.Equal(t, [3]int{1, 1, 0}, [3]int{batch.Total, batch.Succeeded, batch.Failed})
		require.Eventually(t, func() bool { return probe.completions.Load() == 1 }, 10*time.Second, 5*time.Millisecond)
		assert.EqualValues(t, 3, attempts.Load())
	})
}

func TestBatchJobAddsJobsWithoutFinishingEarly(t *testing.T) {
	batchDriverCases(t, func(t *testing.T, driver Driver) {
		probe := &batchProbe{}
		probe.onJob = func(ctx context.Context, job *batchJob) error {
			if job.Name != "loader" {
				return nil
			}
			batch, ok := CurrentBatch(ctx)
			if !ok {
				return errors.New("no batch in context")
			}
			// The key makes the repeated Add harmless, as after a retry of the loader.
			for range 2 {
				if err := batch.Add(ctx, &batchJob{Name: "page-1", Key: "page-1"}, &batchJob{Name: "page-2", Key: "page-2"}); err != nil {
					return err
				}
			}
			// Other workers finish both pages while the loader is still running.
			for {
				found, err := batch.Find(ctx)
				if err != nil {
					return err
				}
				if found.Pending == 1 {
					if found.Finished() || probe.completions.Load() != 0 {
						return errors.New("batch completed while its loader was running")
					}
					return nil
				}
				time.Sleep(2 * time.Millisecond)
			}
		}
		manager := batchTestManager(t, driver, probe)
		ctx := context.Background()
		id, err := manager.DispatchBatch(ctx, BatchOptions{Name: "import", Queue: "imports", Completion: &batchDone{}}, &batchJob{Name: "loader"})
		require.NoError(t, err)
		startBatchWorker(t, manager, "imports", 3)

		batch := awaitBatch(t, manager, id)
		assert.Equal(t, 3, batch.Total)
		assert.True(t, batch.Successful())
		require.Eventually(t, func() bool { return probe.completions.Load() == 1 }, 10*time.Second, 5*time.Millisecond)
		assert.ElementsMatch(t, []string{"loader", "page-1", "page-2"}, probe.names())
		require.ErrorIs(t, manager.AddToBatch(ctx, id, &batchJob{Name: "late"}), ErrBatchFinished)
	})
}

func TestCancelBatchSkipsWaitingJobsAndLetsRunningJobsFinish(t *testing.T) {
	batchDriverCases(t, func(t *testing.T, driver Driver) {
		probe := &batchProbe{}
		started, release := make(chan struct{}), make(chan struct{})
		probe.onJob = func(context.Context, *batchJob) error {
			close(started)
			<-release
			return nil
		}
		manager := batchTestManager(t, driver, probe)
		ctx := context.Background()
		id, err := manager.DispatchBatch(ctx, BatchOptions{Name: "cancel", Completion: &batchDone{}, CompletionOn: BatchAlways},
			&batchJob{Name: "running"}, &batchJob{Name: "waiting"}, &batchJob{Name: "delayed", Wait: time.Hour})
		require.NoError(t, err)
		startBatchWorker(t, manager, "default", 1)
		<-started

		require.NoError(t, manager.CancelBatch(ctx, id))
		require.NoError(t, manager.CancelBatch(ctx, id), "canceling again succeeds")
		batch, err := manager.FindBatch(ctx, id)
		require.NoError(t, err)
		assert.True(t, batch.Canceled())
		assert.False(t, batch.Finished())
		assert.Equal(t, [2]int{1, 2}, [2]int{batch.Pending, batch.Skipped})
		assert.Equal(t, 66, batch.Progress())
		require.ErrorIs(t, manager.AddToBatch(ctx, id, &batchJob{Name: "late"}), ErrBatchCanceled)

		close(release)
		batch = awaitBatch(t, manager, id)
		assert.Equal(t, [2]int{1, 2}, [2]int{batch.Succeeded, batch.Skipped})
		require.Eventually(t, func() bool { return probe.completions.Load() == 1 }, 10*time.Second, 5*time.Millisecond)
		assert.Equal(t, []string{"running"}, probe.names())
	})
}

func TestClearCountsBatchJobsAsSkipped(t *testing.T) {
	batchDriverCases(t, func(t *testing.T, driver Driver) {
		probe := &batchProbe{}
		manager := batchTestManager(t, driver, probe)
		ctx := context.Background()
		id, err := manager.DispatchBatch(ctx, BatchOptions{Name: "cleared", Completion: &batchDone{}}, &batchJob{Name: "a"}, &batchJob{Name: "b"})
		require.NoError(t, err)
		require.NoError(t, manager.Clear(ctx, "default"))
		batch, err := manager.FindBatch(ctx, id)
		require.NoError(t, err)
		assert.True(t, batch.Finished())
		assert.False(t, batch.Successful())
		assert.Equal(t, 2, batch.Skipped)
	})
}

type debouncedBatchJob struct{ batchJob }

func (debouncedBatchJob) DebounceKey() string            { return "key" }
func (debouncedBatchJob) DebounceFor() time.Duration     { return time.Second }
func (debouncedBatchJob) DebounceMaxWait() time.Duration { return 0 }

func TestDispatchBatchRejectsInvalidRequests(t *testing.T) {
	batchDriverCases(t, func(t *testing.T, driver Driver) {
		manager := batchTestManager(t, driver, &batchProbe{})
		ctx := context.Background()
		for name, options := range map[string]BatchOptions{
			"no name":           {Name: " "},
			"condition":         {Name: "x", CompletionOn: "sometimes"},
			"delayed completer": {Name: "x", Completion: &batchJob{Wait: time.Minute}},
			"keyed completer":   {Name: "x", Completion: &batchJob{Key: "k"}},
		} {
			_, err := manager.DispatchBatch(ctx, options, &batchJob{})
			require.ErrorIs(t, err, ErrInvalidBatch, name)
		}
		_, err := manager.DispatchBatch(ctx, BatchOptions{Name: "x"}, &debouncedBatchJob{})
		require.ErrorIs(t, err, ErrInvalidBatch)
		_, err = manager.DispatchBatch(ctx, BatchOptions{Name: "x"}, nil)
		require.ErrorIs(t, err, ErrNilJob)
		_, err = manager.DispatchBatch(ctx, BatchOptions{Name: "x"}, &batchJob{Name: "a", Key: "same"}, &batchJob{Name: "b", Key: "same"})
		require.ErrorIs(t, err, ErrIdempotencyConflict)
		size, err := manager.Size(ctx, "default")
		require.NoError(t, err)
		assert.Zero(t, size, "a rejected batch leaves no job behind")
		_, err = manager.FindBatch(ctx, "missing")
		require.ErrorIs(t, err, ErrBatchNotFound)
		require.ErrorIs(t, manager.CancelBatch(ctx, "missing"), ErrBatchNotFound)
		require.ErrorIs(t, manager.AddToBatch(ctx, "missing", &batchJob{}), ErrBatchNotFound)
	})
}

func TestSyncDriverRejectsBatchesAndPauses(t *testing.T) {
	manager := NewQueueManager()
	ctx := context.Background()
	_, err := manager.DispatchBatch(ctx, BatchOptions{Name: "x"}, &batchJob{})
	require.ErrorIs(t, err, ErrBatchUnsupported)
	require.ErrorContains(t, err, `"sync"`)
	_, err = manager.FindBatch(ctx, "x")
	require.ErrorIs(t, err, ErrBatchUnsupported)
	require.ErrorIs(t, manager.CancelBatch(ctx, "x"), ErrBatchUnsupported)
	require.ErrorIs(t, manager.AddToBatch(ctx, "x", &batchJob{}), ErrBatchUnsupported)
	require.ErrorIs(t, manager.PauseQueue(ctx, "default", time.Time{}), ErrQueuePauseUnsupported)
	_, err = manager.ResumeQueue(ctx, "default")
	require.ErrorIs(t, err, ErrQueuePauseUnsupported)
	_, err = manager.PausedQueues(ctx)
	require.ErrorIs(t, err, ErrQueuePauseUnsupported)
}

func TestQueuePauseHoldsJobsUntilResumeOrEnd(t *testing.T) {
	batchDriverCases(t, func(t *testing.T, driver Driver) {
		probe := &batchProbe{}
		started, release := make(chan struct{}, 10), make(chan struct{})
		probe.onJob = func(_ context.Context, job *batchJob) error {
			started <- struct{}{}
			if job.Name == "running" {
				<-release
			}
			return nil
		}
		manager := batchTestManager(t, driver, probe)
		ctx := context.Background()
		startBatchWorker(t, manager, "default", 2)
		require.NoError(t, manager.Dispatch(ctx, &batchJob{Name: "running"}))
		<-started

		require.NoError(t, manager.PauseQueue(ctx, " default ", time.Time{}))
		require.NoError(t, manager.PauseQueue(ctx, "default", time.Time{}), "pausing again succeeds")
		pauses, err := manager.PausedQueues(ctx)
		require.NoError(t, err)
		require.Len(t, pauses, 1)
		assert.Equal(t, "default", pauses[0].Queue)
		assert.Nil(t, pauses[0].Until)

		require.NoError(t, manager.Dispatch(ctx, &batchJob{Name: "held"}), "a paused queue accepts jobs")
		close(release)
		time.Sleep(60 * time.Millisecond)
		assert.Equal(t, []string{"running"}, probe.names())

		resumed, err := manager.ResumeQueue(ctx, "default")
		require.NoError(t, err)
		assert.True(t, resumed)
		<-started
		assert.Equal(t, []string{"running", "held"}, probe.names())
		resumed, err = manager.ResumeQueue(ctx, "default")
		require.NoError(t, err)
		assert.False(t, resumed, "resuming a running queue changes nothing")

		// A pause with an end resumes by itself.
		end := time.Now().Add(300 * time.Millisecond)
		require.NoError(t, manager.PauseQueue(ctx, "default", end))
		require.NoError(t, manager.Dispatch(ctx, &batchJob{Name: "timed"}))
		<-started
		assert.False(t, time.Now().Before(end), "the job started before the pause ended")
		pauses, err = manager.PausedQueues(ctx)
		require.NoError(t, err)
		assert.Empty(t, pauses)

		require.ErrorIs(t, manager.PauseQueue(ctx, "default", time.Now().Add(-time.Second)), ErrInvalidQueuePause)
		require.ErrorIs(t, manager.PauseQueue(ctx, "  ", time.Time{}), ErrInvalidQueuePause)
	})
}

func TestMemoryBatchFollowsTheCallersTransaction(t *testing.T) {
	var held []func(context.Context)
	driver := NewMemoryDriver(8, WithAfterCommit(func(_ context.Context, fn func(context.Context)) { held = append(held, fn) }))
	t.Cleanup(func() { _ = driver.Close() })
	manager := batchTestManager(t, driver, &batchProbe{})
	ctx := context.Background()
	id, err := manager.DispatchBatch(ctx, BatchOptions{Name: "tx"}, &batchJob{Name: "a"})
	require.NoError(t, err)
	_, err = manager.FindBatch(ctx, id)
	require.ErrorIs(t, err, ErrBatchNotFound, "nothing exists before the commit")
	require.Len(t, held, 1)
	held[0](ctx)
	batch, err := manager.FindBatch(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, 1, batch.Pending)
}

func TestMemoryBatchCompletionDoesNotBlockTheOnlyWorker(t *testing.T) {
	driver := NewMemoryDriver(1)
	t.Cleanup(func() { _ = driver.Close() })
	probe := &batchProbe{}
	manager := batchTestManager(t, driver, probe)
	ctx := context.Background()
	probe.onJob = func(ctx context.Context, job *batchJob) error {
		if job.Name == "member" {
			return manager.Dispatch(ctx, &batchJob{Name: "filler"}) // leaves the queue full
		}
		return nil
	}
	_, err := manager.DispatchBatch(ctx, BatchOptions{Name: "full", Completion: &batchDone{}}, &batchJob{Name: "member"})
	require.NoError(t, err)
	startBatchWorker(t, manager, "default", 1)
	require.Eventually(t, func() bool { return probe.completions.Load() == 1 }, 5*time.Second, 5*time.Millisecond)
}

func TestMemoryBatchAbortedByAFailedPushDropsItsJobs(t *testing.T) {
	driver := NewMemoryDriver(1)
	t.Cleanup(func() { _ = driver.Close() })
	probe := &batchProbe{}
	manager := batchTestManager(t, driver, probe)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_, err := manager.DispatchBatch(ctx, BatchOptions{Name: "too big", Completion: &batchDone{}, CompletionOn: BatchAlways}, &batchJob{Name: "a"}, &batchJob{Name: "b"})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	startBatchWorker(t, manager, "default", 1)
	time.Sleep(50 * time.Millisecond)
	assert.Empty(t, probe.names())
	assert.Zero(t, probe.completions.Load())
}

func TestMemoryBatchesKeepABoundedHistory(t *testing.T) {
	ledger := NewMemoryBatches(time.Now)
	first := ""
	for index := range maxFinishedMemoryBatches + 1 {
		id := string(rune('a'+index%26)) + time.Duration(index).String()
		if index == 0 {
			first = id
		}
		_, _, err := ledger.Create(BatchSpec{ID: id})
		require.NoError(t, err)
	}
	_, err := ledger.Find(first)
	require.ErrorIs(t, err, ErrBatchNotFound)
	assert.Len(t, ledger.batches, maxFinishedMemoryBatches)
}
