package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

var (
	// ErrBatchUnsupported indicates that the queue driver cannot track job batches.
	ErrBatchUnsupported = errors.New("workflow queue driver does not support batches")
	// ErrInvalidBatch indicates a batch request or batch job that is not allowed.
	ErrInvalidBatch = errors.New("workflow batch is invalid")
	// ErrBatchNotFound indicates that a batch does not exist or was pruned.
	ErrBatchNotFound = errors.New("workflow batch not found")
	// ErrBatchFinished indicates that every job of the batch has already ended.
	ErrBatchFinished = errors.New("workflow batch is finished")
	// ErrBatchCanceled indicates that the batch was canceled and accepts no more jobs.
	ErrBatchCanceled = errors.New("workflow batch is canceled")
)

const maxBatchNameLength = 128

// BatchCompletion decides when a batch dispatches its completion job.
type BatchCompletion string

const (
	// BatchOnSuccess dispatches the completion job only when every job of the batch succeeded. A
	// failed, canceled, or skipped job means it never runs, also with AllowFailures.
	BatchOnSuccess BatchCompletion = "success"
	// BatchAlways dispatches the completion job once every job has ended, whatever the outcome.
	BatchAlways BatchCompletion = "always"
)

// BatchOptions describes one batch.
type BatchOptions struct {
	// Name labels the batch for people. It is required and does not have to be unique.
	Name string
	// Queue receives the jobs, and the completion job, that do not name their own queue. Empty
	// means the default queue.
	Queue string
	// AllowFailures keeps the batch going after a job fails for good. Without it the first
	// permanent failure cancels the batch.
	AllowFailures bool
	// Completion is dispatched exactly once when every job has ended, subject to CompletionOn. It
	// cannot declare a delay, a debounce key, or an idempotency key.
	Completion Job
	// CompletionOn defaults to BatchOnSuccess.
	CompletionOn BatchCompletion
}

// Batch is a snapshot of a batch's progress. Total = Pending + Succeeded + Failed + Skipped.
type Batch struct {
	ID   string
	Name string
	// Total counts every job added so far.
	Total int
	// Pending counts the jobs that have not ended: waiting, running, or between two attempts.
	Pending int
	// Succeeded counts the jobs whose handler returned nil.
	Succeeded int
	// Failed counts the jobs that failed for good.
	Failed int
	// Skipped counts the jobs that ended without a result because they or the batch were canceled.
	Skipped       int
	AllowFailures bool
	CreatedAt     time.Time
	// CanceledAt is set by a cancellation or by a permanent failure without AllowFailures. Jobs
	// that were already running still finish, so a canceled batch can have pending jobs.
	CanceledAt *time.Time
	// FinishedAt is set when the last job ended.
	FinishedAt *time.Time
}

// Finished reports whether every job has ended.
func (b Batch) Finished() bool { return b.FinishedAt != nil }

// Canceled reports whether the batch stopped starting jobs.
func (b Batch) Canceled() bool { return b.CanceledAt != nil }

// Successful reports whether every job has ended and succeeded.
func (b Batch) Successful() bool { return b.Finished() && b.Succeeded == b.Total }

// Progress returns the share of jobs that have ended, from 0 to 100, rounded down.
func (b Batch) Progress() int {
	if b.Total == 0 {
		if b.Finished() {
			return 100
		}
		return 0
	}
	return (b.Total - b.Pending) * 100 / b.Total
}

// BatchTask is one serialized job a driver receives as part of a batch.
type BatchTask struct {
	// ID is the task ID carried by Payload.
	ID string
	// Queue is the queue the job is pushed to.
	Queue string
	// Payload is the serialized JobPayload.
	Payload []byte
	// Delay postpones the first attempt.
	Delay time.Duration
	// IdempotencyKey is the producer-owned key, or empty. A key that already belongs to the same
	// batch with the same content adds nothing.
	IdempotencyKey string
}

// BatchSpec is the validated batch a driver receives.
type BatchSpec struct {
	ID            string
	Name          string
	AllowFailures bool
	// Completion is nil for a batch without a completion job.
	Completion   *BatchTask
	CompletionOn BatchCompletion
	Tasks        []BatchTask
}

// BatchDriver is implemented by queue drivers that track batches. A dispatch through a driver
// without it returns ErrBatchUnsupported.
type BatchDriver interface {
	// CreateBatch stores the batch and pushes its tasks. A batch without tasks finishes at once.
	CreateBatch(ctx context.Context, spec BatchSpec) error
	// AddToBatch pushes more tasks into an unfinished batch.
	AddToBatch(ctx context.Context, batchID string, tasks []BatchTask) error
	// FindBatch returns the current progress.
	FindBatch(ctx context.Context, batchID string) (Batch, error)
	// CancelBatch skips the waiting tasks. Canceling a canceled batch again succeeds.
	CancelBatch(ctx context.Context, batchID string) error
}

// BatchTaskTracker is the part of batch support a driver without leases needs: such a driver hands
// a job out with Pop and never hears of it again, so the worker reports what became of a batch job.
// A DurableDriver learns the same from Complete, Retry, and Fail.
type BatchTaskTracker interface {
	// RetryBatchTask schedules another attempt, or skips the job when its batch was canceled.
	RetryBatchTask(ctx context.Context, queue string, job *JobPayload, payload []byte, delay time.Duration) error
	// FinishBatchTask records the end of a job. A nil cause means it succeeded.
	FinishBatchTask(ctx context.Context, job *JobPayload, cause error) error
}

// batchMember reports whether the payload counts toward a batch. A completion job names the batch
// but is not part of it.
func (p *JobPayload) batchMember() bool {
	return p != nil && p.BatchID != "" && !p.BatchCompletion
}

func (m *QueueManager) batchDriver() (BatchDriver, error) {
	driver, ok := m.DefaultDriver().(BatchDriver)
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrBatchUnsupported, m.DefaultDriverName())
	}
	return driver, nil
}

// DispatchBatch dispatches jobs as one named batch and returns the batch ID. On the postgres
// driver the batch and its jobs join the transaction carried by ctx, like any other dispatch.
func (m *QueueManager) DispatchBatch(ctx context.Context, options BatchOptions, jobs ...Job) (string, error) {
	driver, err := m.batchDriver()
	if err != nil {
		return "", err
	}
	spec := BatchSpec{
		ID:            uuid.NewString(),
		Name:          strings.TrimSpace(options.Name),
		AllowFailures: options.AllowFailures,
		CompletionOn:  options.CompletionOn,
	}
	if spec.Name == "" || len(spec.Name) > maxBatchNameLength {
		return "", fmt.Errorf("%w: name must be between 1 and %d bytes", ErrInvalidBatch, maxBatchNameLength)
	}
	switch spec.CompletionOn {
	case "":
		spec.CompletionOn = BatchOnSuccess
	case BatchOnSuccess, BatchAlways:
	default:
		return "", fmt.Errorf("%w: unknown completion condition %q", ErrInvalidBatch, spec.CompletionOn)
	}
	if spec.Tasks, err = m.batchTasks(ctx, spec.ID, options.Queue, jobs); err != nil {
		return "", err
	}
	if options.Completion != nil {
		completion, completionErr := m.batchTask(ctx, spec.ID, options.Queue, options.Completion, true)
		if completionErr != nil {
			return "", completionErr
		}
		if completion.Delay > 0 || completion.IdempotencyKey != "" {
			return "", fmt.Errorf("%w: a completion job cannot declare a delay or an idempotency key", ErrInvalidBatch)
		}
		spec.Completion = &completion
	}
	if err := driver.CreateBatch(ctx, spec); err != nil {
		return "", err
	}
	return spec.ID, nil
}

// AddToBatch dispatches more jobs into an unfinished batch. Called from one of the batch's own
// jobs, usually through CurrentBatch, it cannot race the batch's completion: the calling job is
// itself still pending. From anywhere else the batch may finish first and the call then returns
// ErrBatchFinished. Jobs that do not name their own queue go to the default queue.
func (m *QueueManager) AddToBatch(ctx context.Context, batchID string, jobs ...Job) error {
	driver, err := m.batchDriver()
	if err != nil {
		return err
	}
	return m.addToBatch(ctx, driver, batchID, "", jobs)
}

func (m *QueueManager) addToBatch(ctx context.Context, driver BatchDriver, batchID, queue string, jobs []Job) error {
	batchID = strings.TrimSpace(batchID)
	tasks, err := m.batchTasks(ctx, batchID, queue, jobs)
	if err != nil || len(tasks) == 0 {
		return err
	}
	return driver.AddToBatch(ctx, batchID, tasks)
}

// FindBatch returns a snapshot of the batch's progress.
func (m *QueueManager) FindBatch(ctx context.Context, batchID string) (Batch, error) {
	driver, err := m.batchDriver()
	if err != nil {
		return Batch{}, err
	}
	return driver.FindBatch(ctx, strings.TrimSpace(batchID))
}

// CancelBatch stops a batch: its waiting jobs are skipped, its running jobs finish. It returns
// ErrBatchFinished when every job had already ended.
func (m *QueueManager) CancelBatch(ctx context.Context, batchID string) error {
	driver, err := m.batchDriver()
	if err != nil {
		return err
	}
	return driver.CancelBatch(ctx, strings.TrimSpace(batchID))
}

func (m *QueueManager) batchTasks(ctx context.Context, batchID, queue string, jobs []Job) ([]BatchTask, error) {
	tasks := make([]BatchTask, 0, len(jobs))
	for _, job := range jobs {
		task, err := m.batchTask(ctx, batchID, queue, job, false)
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, task)
	}
	return tasks, nil
}

func (m *QueueManager) batchTask(ctx context.Context, batchID, queue string, job Job, completion bool) (BatchTask, error) {
	if job == nil {
		return BatchTask{}, ErrNilJob
	}
	if declared, ok := job.(JobWithDebounce); ok && strings.TrimSpace(declared.DebounceKey()) != "" {
		// Merging two dispatches into one task would leave the batch waiting for a job that never runs.
		return BatchTask{}, fmt.Errorf("%w: a batch job cannot be debounced", ErrInvalidBatch)
	}
	if named, ok := job.(JobWithQueue); ok {
		queue = named.Queue()
	}
	if queue = strings.TrimSpace(queue); queue == "" {
		queue = m.DefaultQueue()
	}
	envelope, err := newJobPayload(ctx, job)
	if err != nil {
		return BatchTask{}, err
	}
	envelope.BatchID = batchID
	envelope.BatchCompletion = completion
	payload, err := json.Marshal(envelope)
	if err != nil {
		return BatchTask{}, err
	}
	task := BatchTask{ID: envelope.ID, Queue: queue, Payload: payload, IdempotencyKey: envelope.IdempotencyKey}
	if delayed, ok := job.(JobWithDelay); ok {
		task.Delay = max(delayed.Delay(), 0)
	}
	return task, nil
}

type batchContextKey struct{}

// BatchHandle is a job's own batch, seen from inside its handler.
type BatchHandle struct {
	id      string
	queue   string
	manager *QueueManager
	driver  BatchDriver
}

// CurrentBatch returns the batch of the job whose handler received ctx. The completion job gets the
// batch it completes, which accepts no more jobs.
func CurrentBatch(ctx context.Context) (*BatchHandle, bool) {
	handle, ok := ctx.Value(batchContextKey{}).(*BatchHandle)
	return handle, ok
}

// ContextWithBatch binds a batch to ctx the way a worker does before it calls a handler. Queue is
// the queue the job came from. It lets a driver outside this package run batch jobs itself.
func (m *QueueManager) ContextWithBatch(ctx context.Context, queue, batchID string) context.Context {
	return m.contextWithBatch(ctx, m.DefaultDriver(), queue, batchID)
}

func (m *QueueManager) contextWithBatch(ctx context.Context, driver Driver, queue, batchID string) context.Context {
	tracked, ok := driver.(BatchDriver)
	if !ok || batchID == "" {
		return ctx
	}
	return context.WithValue(ctx, batchContextKey{}, &BatchHandle{id: batchID, queue: queue, manager: m, driver: tracked})
}

// ID returns the batch ID.
func (b *BatchHandle) ID() string { return b.id }

// Add dispatches more jobs into the batch. Jobs that do not name their own queue go to the queue of
// the calling job. The jobs exist as soon as Add returns, so a handler that adds jobs and then
// fails adds them again on its next attempt unless they carry idempotency keys.
func (b *BatchHandle) Add(ctx context.Context, jobs ...Job) error {
	return b.manager.addToBatch(ctx, b.driver, b.id, b.queue, jobs)
}

// Find returns a snapshot of the batch's progress. The calling job still counts as pending.
func (b *BatchHandle) Find(ctx context.Context) (Batch, error) { return b.driver.FindBatch(ctx, b.id) }

// Cancel stops the batch: its waiting jobs are skipped.
func (b *BatchHandle) Cancel(ctx context.Context) error { return b.driver.CancelBatch(ctx, b.id) }
