// Package workflowtest provides a recording queue driver for tests. Code under test dispatches
// jobs through a real workflow.QueueManager; the fake keeps every push so a test can assert on
// what was queued, and can run the recorded jobs synchronously through their real handlers.
//
// This package is test support: production code must not import it.
package workflowtest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fastagi/fastbuild/api/internal/capabilities/workflow"
	"github.com/fastagi/fastbuild/api/pkg/clocktest"
)

// DriverName is the name the fake is registered under in its queue manager.
const DriverName = "fake"

// maxRunSteps bounds one Run call so a job that always dispatches another cannot hang a test.
const maxRunSteps = 10_000

// Status is where a recorded job is in its life.
type Status string

const (
	// StatusPending is a job that was pushed and has not run.
	StatusPending Status = "pending"
	// StatusRunning is a job whose handler is executing inside RunPending or RunDue.
	StatusRunning Status = "running"
	// StatusCompleted is a job whose handler returned nil.
	StatusCompleted Status = "completed"
	// StatusFailed is a job that could not be decoded or whose handler returned an error.
	StatusFailed Status = "failed"
	// StatusPopped is a job handed to a caller of Pop, such as a real worker.
	StatusPopped Status = "popped"
	// StatusCleared is a pending job removed by Clear.
	StatusCleared Status = "cleared"
	// StatusCanceled is a batch job that was skipped because its batch was canceled.
	StatusCanceled Status = "canceled"
	// StatusUndispatched is a batch's completion job that was declared and not dispatched. It
	// appears only in PushedBatch.Completion.
	StatusUndispatched Status = "undispatched"
)

// PushedJob is one task the fake recorded. A debounced burst and a repeated idempotent dispatch
// each stay one PushedJob whose Dispatches counts the pushes that reached it.
type PushedJob struct {
	// ID is the task ID returned to the dispatcher.
	ID string
	// Queue is the queue the job was pushed to.
	Queue string
	// Type is the registered job type name, the Go type name without its package.
	Type string
	// Data is the job encoded as JSON. For a debounced burst it is the latest dispatch.
	Data json.RawMessage
	// MaxRetries is the retry budget the job declared.
	MaxRetries int
	// IdempotencyKey is the producer-owned key, or empty.
	IdempotencyKey string
	// Delay is the delay requested by a delayed push, or zero.
	Delay time.Duration
	// Debounce is the debounce request, or nil for a job that is not debounced.
	Debounce *workflow.DebounceOptions
	// Dispatches is how many pushes this task absorbed: 1, plus merged or deduplicated pushes.
	Dispatches int
	// PushedAt is the clock time of the first push.
	PushedAt time.Time
	// AvailableAt is the clock time from which RunDue and Pop consider the job.
	AvailableAt time.Time
	// Status is where the job is in its life.
	Status Status
	// Err is why a failed job failed.
	Err error
	// BatchID is the batch the job belongs to, or empty.
	BatchID string
	// BatchCompletion is true for the completion job of BatchID, which is not one of its jobs.
	BatchCompletion bool

	payload []byte
}

// Decode decodes the job data into target, which is usually a pointer to the job type.
func (j PushedJob) Decode(target any) error {
	return json.Unmarshal(j.Data, target)
}

// Queue is a recording workflow.Driver. It is safe for concurrent use.
type Queue struct {
	// Clock supplies push times and decides what RunDue considers due. It never moves by itself.
	Clock *clocktest.Clock

	tb          testing.TB
	manager     *workflow.QueueManager
	afterCommit workflow.AfterCommitFunc

	mu      sync.Mutex
	jobs    []*PushedJob
	ledger  *workflow.MemoryBatches
	batches []*recordedBatch
	pauses  map[string]workflow.QueuePause
	pushErr error
	closed  bool
}

// The queue manager discovers task and debounce support through unexported interfaces with these
// method sets; the assertions keep the fake on the richest dispatch path.
var (
	_ workflow.Driver = (*Queue)(nil)
	_ interface {
		PushTask(ctx context.Context, queue string, payload []byte) (string, error)
		PushTaskDelayed(ctx context.Context, queue string, payload []byte, delay time.Duration) (string, error)
	} = (*Queue)(nil)
	_ interface {
		PushTaskDebounced(ctx context.Context, queue string, payload []byte, debounce workflow.DebounceOptions) (string, error)
	} = (*Queue)(nil)
)

// Option configures a Queue.
type Option func(*Queue)

// WithClock makes the queue share a clock with other fakes in the test.
func WithClock(clock *clocktest.Clock) Option {
	return func(q *Queue) {
		if clock != nil {
			q.Clock = clock
		}
	}
}

// WithAfterCommit makes the fake transaction-aware in the way the process-local drivers are with
// workflow.WithAfterCommit: a push made with a transaction context is recorded only after that
// transaction commits and is dropped on rollback. Pass database.AfterCommit.
func WithAfterCommit(afterCommit workflow.AfterCommitFunc) Option {
	return func(q *Queue) { q.afterCommit = afterCommit }
}

// New returns a fake queue behind its own queue manager. Hand Manager to the code under test.
func New(tb testing.TB, opts ...Option) *Queue {
	tb.Helper()
	return install(tb, workflow.NewQueueManager(), opts)
}

// Attach makes the fake the default driver of an existing queue manager, such as
// workflow.GlobalQueue, and restores the previous default driver when the test ends.
func Attach(tb testing.TB, manager *workflow.QueueManager, opts ...Option) *Queue {
	tb.Helper()
	if manager == nil {
		tb.Fatalf("workflowtest: Attach needs a queue manager")
	}
	previous := manager.DefaultDriverName()
	queue := install(tb, manager, opts)
	tb.Cleanup(func() {
		_ = manager.SetDefaultDriver(previous) //nolint:errcheck // the previous driver was registered
	})
	return queue
}

func install(tb testing.TB, manager *workflow.QueueManager, opts []Option) *Queue {
	tb.Helper()
	queue := &Queue{Clock: clocktest.New(), tb: tb, manager: manager}
	for _, opt := range opts {
		if opt != nil {
			opt(queue)
		}
	}
	queue.ledger = workflow.NewMemoryBatches(queue.Clock.Now)
	manager.RegisterDriver(DriverName, queue)
	if err := manager.SetDefaultDriver(DriverName); err != nil {
		tb.Fatalf("workflowtest: install fake driver: %v", err)
	}
	return queue
}

// Manager returns the queue manager whose default driver is this fake.
func (q *Queue) Manager() *workflow.QueueManager { return q.manager }

// Register makes job types decodable so RunPending and RunDue can run them. A job that needs
// collaborators is registered with Manager().RegisterJobFactory instead.
func (q *Queue) Register(jobs ...workflow.Job) *Queue {
	for _, job := range jobs {
		if job != nil {
			q.manager.RegisterJob(job)
		}
	}
	return q
}

// FailPushes makes every later push fail with err, so a test can cover a dispatch failure.
// Passing nil makes pushes succeed again.
func (q *Queue) FailPushes(err error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.pushErr = err
}

// Push records an immediate job.
func (q *Queue) Push(ctx context.Context, queue string, payload []byte) error {
	_, err := q.PushTask(ctx, queue, payload)
	return err
}

// PushDelayed records a job that becomes due after delay on the fake's clock.
func (q *Queue) PushDelayed(ctx context.Context, queue string, payload []byte, delay time.Duration) error {
	_, err := q.PushTaskDelayed(ctx, queue, payload, delay)
	return err
}

// PushTask records an immediate job and returns its task ID.
func (q *Queue) PushTask(ctx context.Context, queue string, payload []byte) (string, error) {
	return q.push(ctx, queue, payload, 0, nil)
}

// PushTaskDelayed records a delayed job and returns its task ID.
func (q *Queue) PushTaskDelayed(ctx context.Context, queue string, payload []byte, delay time.Duration) (string, error) {
	return q.push(ctx, queue, payload, max(delay, 0), nil)
}

// PushTaskDebounced merges the dispatch into the pending task of its queue and debounce key, or
// starts one. Like the PostgreSQL driver it keeps one task ID for the whole burst, and a task
// that already ran has left the burst.
func (q *Queue) PushTaskDebounced(ctx context.Context, queue string, payload []byte, debounce workflow.DebounceOptions) (string, error) {
	switch {
	case debounce.Key == "":
		return "", fmt.Errorf("%w: debounce key is empty", workflow.ErrInvalidDebounce)
	case debounce.For <= 0:
		return "", fmt.Errorf("%w: debounce duration must be positive", workflow.ErrInvalidDebounce)
	case debounce.MaxWait < 0:
		return "", fmt.Errorf("%w: debounce max wait cannot be negative", workflow.ErrInvalidDebounce)
	}
	return q.push(ctx, queue, payload, 0, &debounce)
}

func (q *Queue) push(ctx context.Context, queue string, payload []byte, delay time.Duration, debounce *workflow.DebounceOptions) (string, error) {
	var envelope workflow.JobPayload
	if err := json.Unmarshal(payload, &envelope); err != nil {
		return "", fmt.Errorf("workflowtest: decode pushed payload: %w", err)
	}
	if debounce != nil && strings.TrimSpace(envelope.IdempotencyKey) != "" {
		return "", fmt.Errorf("%w: a task cannot carry both a debounce key and an idempotency key", workflow.ErrInvalidDebounce)
	}
	stored := bytes.Clone(payload)

	// With a transaction in ctx the record happens at commit, after this call returned; the
	// caller then keeps the ID carried by the payload, as with the process-local drivers.
	var (
		mu       sync.Mutex
		returned bool
		id       = envelope.ID
		pushErr  error
	)
	record := func(context.Context) {
		recordedID, err := q.record(queue, stored, envelope, delay, debounce)
		mu.Lock()
		defer mu.Unlock()
		if returned {
			return
		}
		pushErr = err
		if err == nil {
			id = recordedID
		}
	}
	if q.afterCommit == nil {
		record(ctx)
	} else {
		q.afterCommit(ctx, record)
	}
	mu.Lock()
	defer mu.Unlock()
	returned = true
	if pushErr != nil {
		return "", pushErr
	}
	return id, nil
}

func (q *Queue) record(queue string, payload []byte, envelope workflow.JobPayload, delay time.Duration, debounce *workflow.DebounceOptions) (string, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return "", workflow.ErrDriverClosed
	}
	if q.pushErr != nil {
		return "", q.pushErr
	}
	now := q.Clock.Now()

	if debounce != nil {
		for _, job := range q.jobs {
			if job.Status != StatusPending || job.Queue != queue || job.Debounce == nil || job.Debounce.Key != debounce.Key {
				continue
			}
			job.Data = envelope.Data
			job.MaxRetries = envelope.MaxRetries
			job.payload = withTaskID(payload, envelope, job.ID)
			options := *debounce
			job.Debounce = &options
			job.AvailableAt = debounceAvailableAt(options, now, job.PushedAt)
			job.Dispatches++
			return job.ID, nil
		}
	}

	key := strings.TrimSpace(envelope.IdempotencyKey)
	if key != "" {
		for _, job := range q.jobs {
			if job.Queue != queue || job.IdempotencyKey != key {
				continue
			}
			if job.Type != envelope.Type || !bytes.Equal(job.Data, envelope.Data) {
				return "", workflow.ErrIdempotencyConflict
			}
			job.Dispatches++
			return job.ID, nil
		}
	}

	job := &PushedJob{
		ID:             envelope.ID,
		Queue:          queue,
		Type:           envelope.Type,
		Data:           envelope.Data,
		MaxRetries:     envelope.MaxRetries,
		IdempotencyKey: key,
		Delay:          delay,
		Dispatches:     1,
		PushedAt:       now,
		AvailableAt:    now.Add(delay),
		Status:         StatusPending,
		payload:        payload,
	}
	if debounce != nil {
		options := *debounce
		job.Debounce = &options
		job.AvailableAt = debounceAvailableAt(options, now, now)
	}
	q.jobs = append(q.jobs, job)
	return job.ID, nil
}

// withTaskID rewrites the envelope ID so a merged burst keeps the ID of its first dispatch.
func withTaskID(payload []byte, envelope workflow.JobPayload, id string) []byte {
	if envelope.ID == id {
		return payload
	}
	envelope.ID = id
	rewritten, err := json.Marshal(envelope)
	if err != nil {
		return payload
	}
	return rewritten
}

func debounceAvailableAt(debounce workflow.DebounceOptions, now, startedAt time.Time) time.Time {
	availableAt := now.Add(debounce.For)
	if debounce.MaxWait > 0 {
		if limit := startedAt.Add(debounce.MaxWait); limit.Before(availableAt) {
			return limit
		}
	}
	return availableAt
}

// Pop hands out the oldest due pending job of a queue without blocking, so a real worker can be
// pointed at the fake. It returns workflow.ErrQueueEmpty when nothing is due.
func (q *Queue) Pop(ctx context.Context, queue string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return nil, workflow.ErrDriverClosed
	}
	now := q.Clock.Now()
	for _, job := range q.jobs {
		if job.Queue == queue && !job.AvailableAt.After(now) && q.startLocked(job) {
			job.Status = StatusPopped
			return bytes.Clone(job.payload), nil
		}
	}
	return nil, workflow.ErrQueueEmpty
}

// Size returns how many jobs of a queue are pending, due or not.
func (q *Queue) Size(_ context.Context, queue string) (int64, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return 0, workflow.ErrDriverClosed
	}
	var size int64
	for _, job := range q.jobs {
		if job.Status == StatusPending && job.Queue == queue {
			size++
		}
	}
	return size, nil
}

// Clear drops the pending jobs of a queue. They stay in Jobs with StatusCleared, and their batches
// count them as skipped.
func (q *Queue) Clear(_ context.Context, queue string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return workflow.ErrDriverClosed
	}
	for _, job := range slices.Clone(q.jobs) {
		if job.Status != StatusPending || job.Queue != queue {
			continue
		}
		job.Status = StatusCleared
		if job.batchMember() {
			q.recordCompletionLocked(q.ledger.Skip(job.BatchID, job.ID))
		}
	}
	return nil
}

// Close makes later pushes fail with workflow.ErrDriverClosed. Recorded jobs stay readable.
func (q *Queue) Close() error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.closed = true
	return nil
}

// Reset forgets every recorded job, batch, and pause, and clears FailPushes.
func (q *Queue) Reset() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.jobs = nil
	q.ledger = workflow.NewMemoryBatches(q.Clock.Now)
	q.batches = nil
	q.pauses = nil
	q.pushErr = nil
}

// Jobs returns every recorded job in push order, whatever its status.
func (q *Queue) Jobs() []PushedJob {
	return q.snapshot(func(*PushedJob) bool { return true })
}

// Pending returns the jobs that have not run, in push order.
func (q *Queue) Pending() []PushedJob {
	return q.snapshot(func(job *PushedJob) bool { return job.Status == StatusPending })
}

// JobsOn returns every job recorded for one queue, in push order.
func (q *Queue) JobsOn(queue string) []PushedJob {
	return q.snapshot(func(job *PushedJob) bool { return job.Queue == queue })
}

func (q *Queue) snapshot(keep func(*PushedJob) bool) []PushedJob {
	q.mu.Lock()
	defer q.mu.Unlock()
	jobs := make([]PushedJob, 0, len(q.jobs))
	for _, job := range q.jobs {
		if keep(job) {
			jobs = append(jobs, job.snapshot())
		}
	}
	return jobs
}

func (j *PushedJob) snapshot() PushedJob {
	copied := *j
	copied.Data = bytes.Clone(j.Data)
	copied.payload = nil
	if j.Debounce != nil {
		options := *j.Debounce
		copied.Debounce = &options
	}
	return copied
}

// RunPending runs every pending job through its real handler, in push order and without waiting
// for delays or debounce windows, including jobs that the handlers dispatch while it runs. It
// returns how many jobs ran and the joined errors of those that failed. A failed job is not
// retried: it stays in Jobs with StatusFailed and its error.
//
// Batches progress as they do on a real driver: a failed job cancels its batch unless failures are
// allowed, jobs of a canceled batch are skipped, and the completion job is pushed, and run, when the
// last job ended. Jobs of a paused queue stay pending.
func (q *Queue) RunPending(ctx context.Context) (int, error) {
	return q.run(ctx, false)
}

// RunDue is RunPending restricted to jobs whose delay or debounce window has passed on the
// fake's clock. Advance Clock to make more jobs due.
func (q *Queue) RunDue(ctx context.Context) (int, error) {
	return q.run(ctx, true)
}

func (q *Queue) run(ctx context.Context, dueOnly bool) (int, error) {
	var (
		ran      int
		failures []error
	)
	for {
		if err := ctx.Err(); err != nil {
			return ran, errors.Join(append(failures, err)...)
		}
		job := q.claim(dueOnly)
		if job == nil {
			return ran, errors.Join(failures...)
		}
		if ran == maxRunSteps {
			q.finish(job, StatusPending, nil)
			return ran, errors.Join(append(failures, fmt.Errorf("workflowtest: stopped after %d jobs; a job keeps dispatching more work", maxRunSteps))...)
		}
		ran++
		err := q.execute(ctx, job)
		if err != nil {
			err = fmt.Errorf("workflowtest: job %s (%s): %w", job.Type, job.ID, err)
			failures = append(failures, err)
			q.finish(job, StatusFailed, err)
			continue
		}
		q.finish(job, StatusCompleted, nil)
	}
}

func (q *Queue) claim(dueOnly bool) *PushedJob {
	q.mu.Lock()
	defer q.mu.Unlock()
	now := q.Clock.Now()
	for _, job := range q.jobs {
		if (dueOnly && job.AvailableAt.After(now)) || !q.startLocked(job) {
			continue
		}
		job.Status = StatusRunning
		return job
	}
	return nil
}

func (q *Queue) finish(job *PushedJob, status Status, err error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	job.Status = status
	job.Err = err
	if !job.batchMember() {
		return
	}
	if status == StatusPending {
		q.ledger.Retry(job.BatchID, job.ID)
		return
	}
	q.recordCompletionLocked(q.ledger.Finish(job.BatchID, job.ID, err))
	q.markSkippedLocked()
}

func (q *Queue) execute(ctx context.Context, job *PushedJob) error {
	q.mu.Lock()
	payload := job.payload
	q.mu.Unlock()
	decoded, _, err := q.manager.DecodeJob(payload)
	if err != nil {
		return fmt.Errorf("decode: %w (register the job type with Queue.Register)", err)
	}
	return decoded.Handle(q.manager.ContextWithBatch(ctx, job.Queue, job.BatchID))
}
