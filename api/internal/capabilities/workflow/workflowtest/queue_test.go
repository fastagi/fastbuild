package workflowtest_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/internal/capabilities/workflow"
	"github.com/fastagi/fastbuild/api/internal/capabilities/workflow/workflowtest"
	"github.com/fastagi/fastbuild/api/pkg/clocktest"
)

// sentMail collects what the handlers below did, so tests prove that the real handler ran.
type sentMail struct {
	mu sync.Mutex
	to []string
}

func (s *sentMail) add(to string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.to = append(s.to, to)
}

func (s *sentMail) all() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.to...)
}

type sendMail struct {
	To     string    `json:"to"`
	outbox *sentMail `json:"-"`
}

func (j *sendMail) Handle(context.Context) error {
	if j.To == "" {
		return errors.New("missing recipient")
	}
	j.outbox.add(j.To)
	return nil
}

type delayedReminder struct {
	UserID int `json:"user_id"`
}

func (*delayedReminder) Handle(context.Context) error { return nil }
func (*delayedReminder) Delay() time.Duration         { return 30 * time.Minute }
func (*delayedReminder) Queue() string                { return "reminders" }

type chargeOnce struct {
	Order  string `json:"order"`
	Amount int    `json:"amount"`
}

func (*chargeOnce) Handle(context.Context) error { return nil }
func (j *chargeOnce) IdempotencyKey() string     { return "charge:" + j.Order }

type reindex struct {
	Document string `json:"document"`
	Version  int    `json:"version"`
}

func (*reindex) Handle(context.Context) error   { return nil }
func (j *reindex) DebounceKey() string          { return "reindex:" + j.Document }
func (*reindex) DebounceFor() time.Duration     { return 10 * time.Second }
func (*reindex) DebounceMaxWait() time.Duration { return 25 * time.Second }

// fanOut dispatches follow-up work from inside its handler.
type fanOut struct {
	Recipients []string               `json:"recipients"`
	queue      *workflow.QueueManager `json:"-"`
	outbox     *sentMail              `json:"-"`
}

func (j *fanOut) Handle(ctx context.Context) error {
	for _, to := range j.Recipients {
		if err := j.queue.Dispatch(ctx, &sendMail{To: to, outbox: j.outbox}); err != nil {
			return err
		}
	}
	return nil
}

// recordingTB captures assertion failures so the assertions themselves can be tested.
type recordingTB struct {
	testing.TB
	failures []string
}

func (r *recordingTB) Helper() {}
func (r *recordingTB) Errorf(format string, args ...any) {
	r.failures = append(r.failures, fmt.Sprintf(format, args...))
}

func newMailQueue(t *testing.T) (*workflowtest.Queue, *sentMail) {
	t.Helper()
	outbox := &sentMail{}
	queue := workflowtest.New(t)
	queue.Manager().RegisterJobFactory(&sendMail{}, func() workflow.Job { return &sendMail{outbox: outbox} })
	return queue, outbox
}

func TestQueueRecordsDispatchesInsteadOfRunningThem(t *testing.T) {
	queue, outbox := newMailQueue(t)
	ctx := context.Background()

	require.NoError(t, queue.Manager().Dispatch(ctx, &sendMail{To: "ada@example.com"}))
	require.NoError(t, queue.Manager().DispatchTo(ctx, "mail", &sendMail{To: "lin@example.com"}))

	assert.Empty(t, outbox.all(), "the fake must not run a job when it is pushed")
	queue.AssertCount(2)
	workflowtest.AssertPushedTimes[*sendMail](queue, 2)
	matched := workflowtest.AssertPushed(queue, func(job *sendMail) bool { return job.To == "lin@example.com" })
	require.Len(t, matched, 1)
	assert.Equal(t, "mail", matched[0].Record.Queue)
	assert.Equal(t, workflowtest.StatusPending, matched[0].Record.Status)
	workflowtest.AssertNotPushed[*delayedReminder](queue)
	workflowtest.AssertNotPushed(queue, func(job *sendMail) bool { return job.To == "nobody@example.com" })

	size, err := queue.Manager().Size(ctx, "default")
	require.NoError(t, err)
	assert.EqualValues(t, 1, size)
	assert.Len(t, queue.JobsOn("mail"), 1)
}

func TestQueueRunsRecordedJobsThroughTheirRealHandlers(t *testing.T) {
	queue, outbox := newMailQueue(t)
	queue.Manager().RegisterJobFactory(&fanOut{}, func() workflow.Job {
		return &fanOut{queue: queue.Manager(), outbox: outbox}
	})
	ctx := context.Background()
	require.NoError(t, queue.Manager().Dispatch(ctx, &fanOut{Recipients: []string{"a@example.com", "b@example.com"}}))

	ran, err := queue.RunPending(ctx)

	require.NoError(t, err)
	assert.Equal(t, 3, ran, "the fan-out job and the two jobs it dispatched")
	assert.Equal(t, []string{"a@example.com", "b@example.com"}, outbox.all())
	assert.Empty(t, queue.Pending())
	for _, job := range queue.Jobs() {
		assert.Equal(t, workflowtest.StatusCompleted, job.Status)
	}

	ran, err = queue.RunPending(ctx)
	require.NoError(t, err)
	assert.Zero(t, ran, "a completed job never runs twice")
}

func TestQueueReportsHandlerAndDecodeFailuresWithoutRetrying(t *testing.T) {
	queue, outbox := newMailQueue(t)
	ctx := context.Background()
	require.NoError(t, queue.Manager().Dispatch(ctx, &sendMail{}))
	require.NoError(t, queue.Manager().Dispatch(ctx, &delayedReminder{UserID: 7})) // never registered
	require.NoError(t, queue.Manager().Dispatch(ctx, &sendMail{To: "ok@example.com"}))

	ran, err := queue.RunPending(ctx)

	assert.Equal(t, 3, ran)
	require.Error(t, err)
	assert.ErrorContains(t, err, "missing recipient")
	assert.ErrorContains(t, err, "unknown job type: delayedReminder")
	assert.Equal(t, []string{"ok@example.com"}, outbox.all())
	jobs := queue.Jobs()
	assert.Equal(t, workflowtest.StatusFailed, jobs[0].Status)
	assert.ErrorContains(t, jobs[0].Err, "missing recipient")
	assert.Equal(t, workflowtest.StatusFailed, jobs[1].Status)
	assert.Equal(t, workflowtest.StatusCompleted, jobs[2].Status)
}

func TestQueueRecordsDelayedJobsAndRunsThemWhenDue(t *testing.T) {
	clock := clocktest.New()
	queue := workflowtest.New(t, workflowtest.WithClock(clock)).Register(&delayedReminder{})
	ctx := context.Background()

	require.NoError(t, queue.Manager().Dispatch(ctx, &delayedReminder{UserID: 7}))
	require.NoError(t, queue.Manager().LaterTo(ctx, "reminders", time.Hour, &delayedReminder{UserID: 8}))

	jobs := workflowtest.AssertPushedTimes[*delayedReminder](queue, 2)
	assert.Equal(t, "reminders", jobs[0].Record.Queue, "a job's own queue wins")
	assert.Equal(t, 30*time.Minute, jobs[0].Record.Delay)
	assert.Equal(t, clocktest.Epoch.Add(30*time.Minute), jobs[0].Record.AvailableAt)
	assert.Equal(t, time.Hour, jobs[1].Record.Delay)

	ran, err := queue.RunDue(ctx)
	require.NoError(t, err)
	assert.Zero(t, ran, "nothing is due before the clock moves")
	_, err = queue.Pop(ctx, "reminders")
	assert.ErrorIs(t, err, workflow.ErrQueueEmpty)

	clock.Advance(30 * time.Minute)
	ran, err = queue.RunDue(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, ran)

	clock.Advance(30 * time.Minute)
	payload, err := queue.Pop(ctx, "reminders")
	require.NoError(t, err)
	job, envelope, err := queue.Manager().DecodeJob(payload)
	require.NoError(t, err)
	assert.Equal(t, 8, job.(*delayedReminder).UserID)
	assert.Equal(t, queue.Jobs()[1].ID, envelope.ID)
	assert.Equal(t, workflowtest.StatusPopped, queue.Jobs()[1].Status)
}

func TestQueueDeduplicatesIdempotentDispatches(t *testing.T) {
	queue := workflowtest.New(t)
	ctx := context.Background()

	first, err := queue.Manager().DispatchTask(ctx, &chargeOnce{Order: "o1", Amount: 500})
	require.NoError(t, err)
	second, err := queue.Manager().DispatchTask(ctx, &chargeOnce{Order: "o1", Amount: 500})
	require.NoError(t, err)
	_, err = queue.Manager().DispatchTask(ctx, &chargeOnce{Order: "o1", Amount: 900})

	assert.ErrorIs(t, err, workflow.ErrIdempotencyConflict)
	assert.Equal(t, first, second, "a repeated dispatch returns the existing task")
	jobs := workflowtest.AssertPushedTimes[*chargeOnce](queue, 1)
	assert.Equal(t, "charge:o1", jobs[0].Record.IdempotencyKey)
	assert.Equal(t, 2, jobs[0].Record.Dispatches)

	_, err = queue.Manager().DispatchTaskTo(ctx, "billing", &chargeOnce{Order: "o1", Amount: 900})
	assert.NoError(t, err, "an idempotency key is scoped to its queue")
}

func TestQueueCollapsesADebouncedBurst(t *testing.T) {
	queue := workflowtest.New(t).Register(&reindex{})
	ctx := context.Background()

	first, err := queue.Manager().DispatchTask(ctx, &reindex{Document: "d1", Version: 1})
	require.NoError(t, err)
	queue.Clock.Advance(8 * time.Second)
	second, err := queue.Manager().DispatchTask(ctx, &reindex{Document: "d1", Version: 2})
	require.NoError(t, err)
	require.NoError(t, queue.Manager().Dispatch(ctx, &reindex{Document: "d2", Version: 1}))

	assert.Equal(t, first, second, "a burst keeps one task ID")
	burst := workflowtest.AssertPushedTimes(queue, 1, func(job *reindex) bool { return job.Document == "d1" })
	assert.Equal(t, 2, burst[0].Job.Version, "the latest payload wins")
	assert.Equal(t, 2, burst[0].Record.Dispatches)
	assert.Equal(t, "reindex:d1", burst[0].Record.Debounce.Key)
	assert.Equal(t, clocktest.Epoch.Add(18*time.Second), burst[0].Record.AvailableAt)
	workflowtest.AssertPushedTimes[*reindex](queue, 2)

	// The max wait caps the postponement, measured from the first dispatch of the burst.
	queue.Clock.Advance(9 * time.Second)
	require.NoError(t, queue.Manager().Dispatch(ctx, &reindex{Document: "d1", Version: 3}))
	queue.Clock.Advance(7 * time.Second)
	require.NoError(t, queue.Manager().Dispatch(ctx, &reindex{Document: "d1", Version: 4}))
	burst = workflowtest.Pushed(queue, func(job *reindex) bool { return job.Document == "d1" })
	assert.Equal(t, clocktest.Epoch.Add(25*time.Second), burst[0].Record.AvailableAt)

	queue.Clock.Advance(time.Second)
	ran, err := queue.RunDue(ctx)
	require.NoError(t, err)
	assert.Equal(t, 2, ran)

	// A task that ran has left the burst: the next dispatch starts a new one.
	third, err := queue.Manager().DispatchTask(ctx, &reindex{Document: "d1", Version: 5})
	require.NoError(t, err)
	assert.NotEqual(t, first, third)
	workflowtest.AssertPushedTimes(queue, 2, func(job *reindex) bool { return job.Document == "d1" })
}

func TestQueueRejectsInvalidDebouncedPushes(t *testing.T) {
	queue := workflowtest.New(t)
	ctx := context.Background()
	payload := []byte(`{"id":"t1","type":"reindex","data":{},"idempotency_key":"k"}`)

	_, err := queue.PushTaskDebounced(ctx, "default", payload, workflow.DebounceOptions{Key: "k", For: time.Second})
	assert.ErrorIs(t, err, workflow.ErrInvalidDebounce)
	_, err = queue.PushTaskDebounced(ctx, "default", payload, workflow.DebounceOptions{For: time.Second})
	assert.ErrorIs(t, err, workflow.ErrInvalidDebounce)
	_, err = queue.PushTaskDebounced(ctx, "default", payload, workflow.DebounceOptions{Key: "k"})
	assert.ErrorIs(t, err, workflow.ErrInvalidDebounce)
	queue.AssertNothingPushed()
}

func TestQueueWaitsForTheCommitWhenTransactionAware(t *testing.T) {
	type txKey struct{}
	var deferred []func(context.Context)
	afterCommit := func(ctx context.Context, fn func(context.Context)) {
		if ctx.Value(txKey{}) == nil {
			fn(ctx)
			return
		}
		deferred = append(deferred, fn)
	}
	queue := workflowtest.New(t, workflowtest.WithAfterCommit(afterCommit))
	tx := context.WithValue(context.Background(), txKey{}, true)

	id, err := queue.Manager().DispatchTask(tx, &chargeOnce{Order: "o1"})
	require.NoError(t, err)
	assert.NotEmpty(t, id)
	queue.AssertNothingPushed()

	for _, commit := range deferred {
		commit(context.Background())
	}
	jobs := workflowtest.AssertPushedTimes[*chargeOnce](queue, 1)
	assert.Equal(t, id, jobs[0].Record.ID)

	require.NoError(t, queue.Manager().Dispatch(context.Background(), &chargeOnce{Order: "o2"}))
	queue.AssertCount(2)
}

func TestQueueFailsPushesOnDemandAndAfterClose(t *testing.T) {
	queue := workflowtest.New(t)
	ctx := context.Background()
	broken := errors.New("queue is down")

	queue.FailPushes(broken)
	assert.ErrorIs(t, queue.Manager().Dispatch(ctx, &chargeOnce{Order: "o1"}), broken)
	queue.FailPushes(nil)
	require.NoError(t, queue.Manager().Dispatch(ctx, &chargeOnce{Order: "o1"}))

	require.NoError(t, queue.Manager().Clear(ctx, "default"))
	assert.Equal(t, workflowtest.StatusCleared, queue.Jobs()[0].Status)
	assert.Empty(t, queue.Pending())

	require.NoError(t, queue.Close())
	assert.ErrorIs(t, queue.Manager().Dispatch(ctx, &chargeOnce{Order: "o2"}), workflow.ErrDriverClosed)
	queue.AssertCount(1)

	queue.Reset()
	queue.AssertNothingPushed()
}

func TestAttachReplacesAndRestoresTheDefaultDriver(t *testing.T) {
	manager := workflow.NewQueueManager()
	manager.RegisterDriver("memory", workflow.NewMemoryDriver(4))
	require.NoError(t, manager.SetDefaultDriver("memory"))

	t.Run("attached", func(t *testing.T) {
		queue := workflowtest.Attach(t, manager)
		require.NoError(t, manager.Dispatch(context.Background(), &chargeOnce{Order: "o1"}))
		workflowtest.AssertPushed[*chargeOnce](queue)
		assert.Equal(t, workflowtest.DriverName, manager.DefaultDriverName())
	})

	assert.Equal(t, "memory", manager.DefaultDriverName())
}

func TestQueueWorksBehindTheWorkflowManager(t *testing.T) {
	queue := workflowtest.New(t)
	manager := workflow.NewManagerWith(queue.Manager(), workflow.NewScheduler())

	require.NoError(t, manager.Dispatch(context.Background(), &chargeOnce{Order: "o1"}, workflow.WithQueue("billing")))
	require.NoError(t, manager.DispatchAfter(context.Background(), time.Minute, &chargeOnce{Order: "o2"}))

	jobs := workflowtest.AssertPushedTimes[*chargeOnce](queue, 2)
	assert.Equal(t, "billing", jobs[0].Record.Queue)
	assert.Equal(t, time.Minute, jobs[1].Record.Delay)
}

func TestAssertionsReportFailures(t *testing.T) {
	recorder := &recordingTB{TB: t}
	queue := workflowtest.New(recorder)
	require.NoError(t, queue.Manager().Dispatch(context.Background(), &chargeOnce{Order: "o1"}))

	workflowtest.AssertPushed[*delayedReminder](queue)
	workflowtest.AssertNotPushed[*chargeOnce](queue)
	workflowtest.AssertPushedTimes[*chargeOnce](queue, 2)
	workflowtest.AssertPushed(queue, func(job *chargeOnce) bool { return job.Order == "o9" })
	queue.AssertNothingPushed()
	queue.AssertCount(3)

	require.Len(t, recorder.failures, 6)
	assert.Contains(t, recorder.failures[0], "expected a pushed delayedReminder job")
	assert.Contains(t, recorder.failures[0], `"order":"o1"`, "a failure lists what was recorded")
	assert.Contains(t, recorder.failures[3], "matching the given conditions")
}

func TestQueueIsSafeForConcurrentUse(t *testing.T) {
	queue, outbox := newMailQueue(t)
	ctx := context.Background()
	var wg sync.WaitGroup
	for index := range 40 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			assert.NoError(t, queue.Manager().Dispatch(ctx, &sendMail{To: fmt.Sprintf("u%d@example.com", index)}))
			_ = queue.Jobs()
			_, _ = queue.RunPending(ctx)
		}()
	}
	wg.Wait()
	_, err := queue.RunPending(ctx)
	require.NoError(t, err)

	assert.Len(t, outbox.all(), 40, "every job ran exactly once")
	queue.AssertCount(40)
}
