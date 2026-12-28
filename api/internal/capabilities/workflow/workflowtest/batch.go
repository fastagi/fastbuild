package workflowtest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fastagi/fastbuild/api/internal/capabilities/workflow"
)

var (
	_ workflow.BatchDriver      = (*Queue)(nil)
	_ workflow.BatchTaskTracker = (*Queue)(nil)
	_ workflow.QueuePauser      = (*Queue)(nil)
)

// PushedBatch is one batch the fake recorded.
type PushedBatch struct {
	// ID is the batch ID returned to the dispatcher.
	ID string
	// Name is the name the dispatcher gave the batch.
	Name string
	// AllowFailures is the declared option.
	AllowFailures bool
	// CompletionOn says when the completion job is dispatched.
	CompletionOn workflow.BatchCompletion
	// Completion is the declared completion job, or nil. Until it is dispatched its status is
	// StatusUndispatched; then it is also in Queue.Jobs.
	Completion *PushedJob
	// Jobs are the jobs of the batch in push order, including jobs added later.
	Jobs []PushedJob
	// Progress is the batch as the code under test sees it.
	Progress workflow.Batch
}

type recordedBatch struct {
	spec       workflow.BatchSpec
	completion *PushedJob
}

func (j *PushedJob) batchMember() bool { return j.BatchID != "" && !j.BatchCompletion }

// CreateBatch records a batch and its jobs.
func (q *Queue) CreateBatch(ctx context.Context, spec workflow.BatchSpec) error {
	return q.whenCommitted(ctx, func() error {
		record := &recordedBatch{spec: spec}
		if spec.Completion != nil {
			completion, err := newBatchJob(spec.ID, *spec.Completion, q.Clock.Now())
			if err != nil {
				return err
			}
			completion.BatchCompletion = true
			completion.Status = StatusUndispatched
			record.completion = completion
		}
		if err := q.checkBatchKeysLocked(spec.ID, spec.Tasks); err != nil {
			return err
		}
		accepted, completion, err := q.ledger.Create(spec)
		if err != nil {
			return err
		}
		q.batches = append(q.batches, record)
		if err := q.recordBatchTasksLocked(spec.ID, spec.Tasks, accepted); err != nil {
			return err
		}
		q.recordCompletionLocked(completion)
		return nil
	})
}

// AddToBatch records more jobs in an unfinished batch.
func (q *Queue) AddToBatch(ctx context.Context, batchID string, tasks []workflow.BatchTask) error {
	return q.whenCommitted(ctx, func() error {
		if err := q.checkBatchKeysLocked(batchID, tasks); err != nil {
			return err
		}
		accepted, err := q.ledger.Add(batchID, tasks)
		if err != nil {
			return err
		}
		return q.recordBatchTasksLocked(batchID, tasks, accepted)
	})
}

// FindBatch returns the progress of a recorded batch.
func (q *Queue) FindBatch(_ context.Context, batchID string) (workflow.Batch, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.ledger.Find(batchID)
}

// CancelBatch cancels a batch. Its pending jobs stay in Jobs with StatusCanceled.
func (q *Queue) CancelBatch(_ context.Context, batchID string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	completion, err := q.ledger.Cancel(batchID)
	if err != nil {
		return err
	}
	q.recordCompletionLocked(completion)
	q.markSkippedLocked()
	return nil
}

// RetryBatchTask returns a popped batch job to pending, for a real worker pointed at the fake.
func (q *Queue) RetryBatchTask(_ context.Context, _ string, job *workflow.JobPayload, payload []byte, delay time.Duration) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	record := q.findLocked(job.ID)
	if record == nil {
		return workflow.ErrTaskNotFound
	}
	retry, completion := q.ledger.Retry(job.BatchID, job.ID)
	q.recordCompletionLocked(completion)
	if !retry {
		record.Status = StatusCanceled
		return nil
	}
	record.Status = StatusPending
	record.payload = bytes.Clone(payload)
	record.AvailableAt = q.Clock.Now().Add(max(delay, 0))
	return nil
}

// FinishBatchTask records the end of a popped batch job, for a real worker pointed at the fake.
func (q *Queue) FinishBatchTask(_ context.Context, job *workflow.JobPayload, cause error) error {
	q.mu.Lock()
	record := q.findLocked(job.ID)
	q.mu.Unlock()
	if record == nil {
		return workflow.ErrTaskNotFound
	}
	status := StatusCompleted
	if cause != nil {
		status = StatusFailed
	}
	q.finish(record, status, cause)
	return nil
}

// PauseQueue holds the jobs of a queue: RunPending, RunDue, and Pop leave them pending.
func (q *Queue) PauseQueue(_ context.Context, queue string, until time.Time) error {
	queue = strings.TrimSpace(queue)
	if queue == "" {
		return fmt.Errorf("%w: queue name is empty", workflow.ErrInvalidQueuePause)
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	now := q.Clock.Now()
	pause := workflow.QueuePause{Queue: queue, PausedAt: now}
	if !until.IsZero() {
		if !until.After(now) {
			return fmt.Errorf("%w: end time is not in the future", workflow.ErrInvalidQueuePause)
		}
		pause.Until = &until
	}
	if q.pausedLocked(queue) {
		pause.PausedAt = q.pauses[queue].PausedAt
	}
	if q.pauses == nil {
		q.pauses = make(map[string]workflow.QueuePause)
	}
	q.pauses[queue] = pause
	return nil
}

// ResumeQueue ends a pause and reports whether the queue was paused.
func (q *Queue) ResumeQueue(_ context.Context, queue string) (bool, error) {
	queue = strings.TrimSpace(queue)
	q.mu.Lock()
	defer q.mu.Unlock()
	paused := q.pausedLocked(queue)
	delete(q.pauses, queue)
	return paused, nil
}

// PausedQueues lists the queues that are paused on the fake's clock, by name.
func (q *Queue) PausedQueues(context.Context) ([]workflow.QueuePause, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	pauses := make([]workflow.QueuePause, 0, len(q.pauses))
	for queue, pause := range q.pauses {
		if q.pausedLocked(queue) {
			pauses = append(pauses, pause)
		}
	}
	sort.Slice(pauses, func(i, j int) bool { return pauses[i].Queue < pauses[j].Queue })
	return pauses, nil
}

func (q *Queue) pausedLocked(queue string) bool {
	pause, ok := q.pauses[queue]
	return ok && (pause.Until == nil || pause.Until.After(q.Clock.Now()))
}

// whenCommitted runs record under the queue's lock, now or when the transaction carried by ctx
// commits. The error of a deferred record cannot reach the caller, as with the memory driver.
func (q *Queue) whenCommitted(ctx context.Context, record func() error) error {
	var (
		mu       sync.Mutex
		returned bool
		result   error
	)
	run := func(context.Context) {
		err := func() error {
			q.mu.Lock()
			defer q.mu.Unlock()
			if q.closed {
				return workflow.ErrDriverClosed
			}
			if q.pushErr != nil {
				return q.pushErr
			}
			return record()
		}()
		mu.Lock()
		defer mu.Unlock()
		if !returned {
			result = err
		}
	}
	if q.afterCommit == nil {
		run(ctx)
	} else {
		q.afterCommit(ctx, run)
	}
	mu.Lock()
	defer mu.Unlock()
	returned = true
	return result
}

// checkBatchKeysLocked rejects an idempotency key that a job outside the batch already holds.
func (q *Queue) checkBatchKeysLocked(batchID string, tasks []workflow.BatchTask) error {
	for _, task := range tasks {
		if task.IdempotencyKey == "" {
			continue
		}
		if job := q.findKeyLocked(task.Queue, task.IdempotencyKey); job != nil && job.BatchID != batchID {
			return workflow.ErrIdempotencyConflict
		}
	}
	return nil
}

func (q *Queue) recordBatchTasksLocked(batchID string, tasks, accepted []workflow.BatchTask) error {
	now := q.Clock.Now()
	for _, task := range tasks {
		if !slices.ContainsFunc(accepted, func(kept workflow.BatchTask) bool { return kept.ID == task.ID }) {
			if job := q.findKeyLocked(task.Queue, task.IdempotencyKey); job != nil {
				job.Dispatches++
			}
			continue
		}
		job, err := newBatchJob(batchID, task, now)
		if err != nil {
			return err
		}
		q.jobs = append(q.jobs, job)
	}
	return nil
}

func newBatchJob(batchID string, task workflow.BatchTask, now time.Time) (*PushedJob, error) {
	var envelope workflow.JobPayload
	if err := json.Unmarshal(task.Payload, &envelope); err != nil {
		return nil, fmt.Errorf("workflowtest: decode batch payload: %w", err)
	}
	return &PushedJob{
		ID: task.ID, Queue: task.Queue, Type: envelope.Type, Data: envelope.Data,
		MaxRetries: envelope.MaxRetries, IdempotencyKey: task.IdempotencyKey, Delay: task.Delay,
		Dispatches: 1, PushedAt: now, AvailableAt: now.Add(task.Delay), Status: StatusPending,
		BatchID: batchID, payload: bytes.Clone(task.Payload),
	}, nil
}

// recordCompletionLocked pushes the completion job of a batch that just ended.
func (q *Queue) recordCompletionLocked(completion *workflow.BatchTask) {
	if completion == nil {
		return
	}
	for _, batch := range q.batches {
		if batch.completion == nil || batch.completion.ID != completion.ID {
			continue
		}
		now := q.Clock.Now()
		batch.completion.PushedAt, batch.completion.AvailableAt = now, now
		batch.completion.Status = StatusPending
		q.jobs = append(q.jobs, batch.completion)
		return
	}
}

// markSkippedLocked marks the pending jobs that a cancellation skipped.
func (q *Queue) markSkippedLocked() {
	for _, job := range q.jobs {
		if job.Status == StatusPending && job.batchMember() && !q.ledger.Waiting(job.BatchID, job.ID) {
			job.Status = StatusCanceled
		}
	}
}

// startLocked reports whether a job can run now and tells its batch that it does.
func (q *Queue) startLocked(job *PushedJob) bool {
	if job.Status != StatusPending || q.pausedLocked(job.Queue) {
		return false
	}
	return !job.batchMember() || q.ledger.Start(job.BatchID, job.ID)
}

func (q *Queue) findLocked(taskID string) *PushedJob {
	for _, job := range q.jobs {
		if job.ID == taskID {
			return job
		}
	}
	return nil
}

func (q *Queue) findKeyLocked(queue, key string) *PushedJob {
	for _, job := range q.jobs {
		if key != "" && job.Queue == queue && job.IdempotencyKey == key {
			return job
		}
	}
	return nil
}

// Batches returns every recorded batch in dispatch order.
func (q *Queue) Batches() []PushedBatch {
	q.mu.Lock()
	defer q.mu.Unlock()
	batches := make([]PushedBatch, 0, len(q.batches))
	for _, record := range q.batches {
		batch := PushedBatch{
			ID: record.spec.ID, Name: record.spec.Name,
			AllowFailures: record.spec.AllowFailures, CompletionOn: record.spec.CompletionOn,
		}
		batch.Progress, _ = q.ledger.Find(record.spec.ID) //nolint:errcheck // evicted only after 1,000 batches
		if record.completion != nil {
			completion := record.completion.snapshot()
			batch.Completion = &completion
		}
		for _, job := range q.jobs {
			if job.BatchID == batch.ID && job.batchMember() {
				batch.Jobs = append(batch.Jobs, job.snapshot())
			}
		}
		batches = append(batches, batch)
	}
	return batches
}

// AssertBatched fails the test unless at least one batch accepted by every match function was
// dispatched. It returns the matching batches.
func (q *Queue) AssertBatched(match ...func(PushedBatch) bool) []PushedBatch {
	q.tb.Helper()
	all := q.Batches()
	matching := make([]PushedBatch, 0, len(all))
	names := make([]string, 0, len(all))
	for _, batch := range all {
		names = append(names, fmt.Sprintf("%q with %d job(s)", batch.Name, len(batch.Jobs)))
		if accepts(batch, match) {
			matching = append(matching, batch)
		}
	}
	if len(matching) == 0 {
		q.tb.Errorf("workflowtest: expected a dispatched batch%s; recorded: [%s]", matchSuffix(len(match)), strings.Join(names, ", "))
	}
	return matching
}

// AssertNothingBatched fails the test if any batch was dispatched.
func (q *Queue) AssertNothingBatched() {
	q.tb.Helper()
	if batches := q.Batches(); len(batches) > 0 {
		q.tb.Errorf("workflowtest: expected no dispatched batch, found %d; the first is %q", len(batches), batches[0].Name)
	}
}

// BatchJobs returns the jobs of type J in a recorded batch, in push order.
func BatchJobs[J workflow.Job](q *Queue, batch PushedBatch) []Dispatch[J] {
	q.tb.Helper()
	name := jobTypeName[J]()
	var dispatches []Dispatch[J]
	for _, record := range batch.Jobs {
		if record.Type != name {
			continue
		}
		job, err := decodeJob[J](record.Data)
		if err != nil {
			q.tb.Errorf("workflowtest: decode recorded %s job %s: %v", name, record.ID, err)
			continue
		}
		dispatches = append(dispatches, Dispatch[J]{Job: job, Record: record})
	}
	return dispatches
}
