package workflowtest_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/internal/capabilities/workflow"
	"github.com/fastagi/fastbuild/api/internal/capabilities/workflow/workflowtest"
)

type importPage struct {
	Page  int  `json:"page"`
	Fail  bool `json:"fail"`
	Split bool `json:"split"`
}

func (j *importPage) Handle(ctx context.Context) error {
	if j.Split {
		batch, ok := workflow.CurrentBatch(ctx)
		if !ok {
			return errors.New("no batch")
		}
		return batch.Add(ctx, &importPage{Page: j.Page * 10}, &importPage{Page: j.Page*10 + 1})
	}
	if j.Fail {
		return errors.New("bad page")
	}
	return nil
}

func (j *importPage) MaxRetries() int           { return 2 }
func (j *importPage) RetryDelay() time.Duration { return 0 }

type importFinished struct {
	Import string `json:"import"`
}

func (*importFinished) Handle(context.Context) error { return nil }

func batchQueue(t *testing.T) *workflowtest.Queue {
	t.Helper()
	return workflowtest.New(t).Register(&importPage{}, &importFinished{})
}

func TestBatchIsRecordedAndRunsToItsCompletion(t *testing.T) {
	queue := batchQueue(t)
	ctx := context.Background()
	queue.AssertNothingBatched()
	id, err := queue.Manager().DispatchBatch(ctx, workflow.BatchOptions{Name: "import", Queue: "imports", Completion: &importFinished{Import: "a"}},
		&importPage{Page: 1, Split: true}, &importPage{Page: 2})
	require.NoError(t, err)

	batch := queue.AssertBatched(func(batch workflowtest.PushedBatch) bool { return batch.Name == "import" })[0]
	assert.Equal(t, id, batch.ID)
	assert.Equal(t, workflow.BatchOnSuccess, batch.CompletionOn)
	require.NotNil(t, batch.Completion)
	assert.Equal(t, workflowtest.StatusUndispatched, batch.Completion.Status)
	assert.Equal(t, "imports", batch.Completion.Queue)
	pages := workflowtest.BatchJobs[*importPage](queue, batch)
	require.Len(t, pages, 2)
	assert.Equal(t, 2, pages[1].Job.Page)
	workflowtest.AssertNotPushed[*importFinished](queue)

	ran, err := queue.RunPending(ctx)
	require.NoError(t, err)
	assert.Equal(t, 5, ran, "two pages, two added pages, and the completion job")
	batch = queue.Batches()[0]
	assert.True(t, batch.Progress.Successful())
	assert.Len(t, batch.Jobs, 4)
	assert.Equal(t, workflowtest.StatusCompleted, batch.Completion.Status)
	done := workflowtest.AssertPushedTimes[*importFinished](queue, 1)
	assert.True(t, done[0].Record.BatchCompletion)

	queue.Reset()
	queue.AssertNothingBatched()
}

func TestBatchFailureCancelsWaitingJobs(t *testing.T) {
	queue := batchQueue(t)
	ctx := context.Background()
	id, err := queue.Manager().DispatchBatch(ctx, workflow.BatchOptions{Name: "import", Completion: &importFinished{}},
		&importPage{Page: 1, Fail: true}, &importPage{Page: 2})
	require.NoError(t, err)
	ran, err := queue.RunPending(ctx)
	require.ErrorContains(t, err, "bad page")
	assert.Equal(t, 1, ran)
	batch, err := queue.Manager().FindBatch(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, [2]int{1, 1}, [2]int{batch.Failed, batch.Skipped})
	assert.Equal(t, workflowtest.StatusCanceled, queue.Jobs()[1].Status)
	workflowtest.AssertNotPushed[*importFinished](queue)
}

func TestBatchRunsUnderARealWorker(t *testing.T) {
	queue := batchQueue(t)
	ctx := context.Background()
	id, err := queue.Manager().DispatchBatch(ctx, workflow.BatchOptions{Name: "import", AllowFailures: true, CompletionOn: workflow.BatchAlways, Completion: &importFinished{}},
		&importPage{Page: 1, Fail: true}, &importPage{Page: 2})
	require.NoError(t, err)
	worker := queue.Manager().NewWorker(workflow.WorkerConfig{FailedJobHandler: func(context.Context, *workflow.JobPayload, error) {}, Queue: "default"})
	for range 4 { // two attempts of page 1, page 2, and the completion job
		require.NoError(t, worker.ProcessNext(ctx))
	}
	require.ErrorIs(t, worker.ProcessNext(ctx), workflow.ErrQueueEmpty)
	batch, err := queue.Manager().FindBatch(ctx, id)
	require.NoError(t, err)
	assert.True(t, batch.Finished())
	assert.Equal(t, [2]int{1, 1}, [2]int{batch.Succeeded, batch.Failed})
}

func TestBatchCancelClearAndKeys(t *testing.T) {
	queue := batchQueue(t).Register(&chargeOnce{})
	manager := queue.Manager()
	ctx := context.Background()
	canceled, err := manager.DispatchBatch(ctx, workflow.BatchOptions{Name: "canceled"}, &importPage{})
	require.NoError(t, err)
	require.NoError(t, manager.CancelBatch(ctx, canceled))
	assert.Empty(t, queue.Pending())

	cleared, err := manager.DispatchBatch(ctx, workflow.BatchOptions{Name: "cleared"}, &importPage{})
	require.NoError(t, err)
	require.NoError(t, manager.Clear(ctx, "default"))
	batch, err := manager.FindBatch(ctx, cleared)
	require.NoError(t, err)
	assert.Equal(t, 1, batch.Skipped)

	require.NoError(t, manager.Dispatch(ctx, &chargeOnce{Order: "7", Amount: 1}))
	_, err = manager.DispatchBatch(ctx, workflow.BatchOptions{Name: "conflict"}, &chargeOnce{Order: "7", Amount: 1})
	require.ErrorIs(t, err, workflow.ErrIdempotencyConflict)

	refused := errors.New("refused")
	queue.FailPushes(refused)
	_, err = manager.DispatchBatch(ctx, workflow.BatchOptions{Name: "refused"}, &importPage{})
	require.ErrorIs(t, err, refused)
	assert.Len(t, queue.Batches(), 2)
}

func TestPausedQueueKeepsItsJobsPending(t *testing.T) {
	queue := batchQueue(t)
	manager := queue.Manager()
	ctx := context.Background()
	require.NoError(t, manager.PauseQueue(ctx, "default", queue.Clock.Now().Add(time.Hour)))
	require.NoError(t, manager.Dispatch(ctx, &importPage{Page: 1}))
	ran, err := queue.RunPending(ctx)
	require.NoError(t, err)
	assert.Zero(t, ran)
	pauses, err := manager.PausedQueues(ctx)
	require.NoError(t, err)
	require.Len(t, pauses, 1)

	queue.Clock.Advance(time.Hour)
	ran, err = queue.RunPending(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, ran)
	resumed, err := manager.ResumeQueue(ctx, "default")
	require.NoError(t, err)
	assert.False(t, resumed)
	require.ErrorIs(t, manager.PauseQueue(ctx, "default", queue.Clock.Now()), workflow.ErrInvalidQueuePause)
}

func TestBatchAssertionsReportFailures(t *testing.T) {
	recorder := &recordingTB{TB: t}
	queue := workflowtest.New(recorder)
	queue.AssertBatched()
	_, err := queue.Manager().DispatchBatch(context.Background(), workflow.BatchOptions{Name: "import"}, &importPage{})
	require.NoError(t, err)
	queue.AssertNothingBatched()
	queue.AssertBatched(func(batch workflowtest.PushedBatch) bool { return batch.Name == "other" })
	require.Len(t, recorder.failures, 3)
	assert.Contains(t, recorder.failures[2], `"import" with 1 job(s)`)
}
