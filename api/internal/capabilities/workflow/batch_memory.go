package workflow

import (
	"encoding/json"
	"sync"
	"time"
)

// maxFinishedMemoryBatches bounds how many finished batches stay readable in one process.
const maxFinishedMemoryBatches = 1000

// MemoryBatches is the process-local ledger behind batches on a driver without a database. The
// driver owns delivery: it pushes the tasks that Create and Add accept, asks Start before it hands a
// task out, and pushes the completion task a call returns when that call ended the batch. Each batch
// returns its completion task at most once. It is safe for concurrent use.
type MemoryBatches struct {
	clock func() time.Time

	mu       sync.Mutex
	batches  map[string]*memoryBatch
	finished []string
}

type memoryBatch struct {
	state        Batch
	completion   *BatchTask
	completionOn BatchCompletion
	// open holds the tasks that have not ended; the value is true while a task runs.
	open map[string]bool
	// keys maps queue and idempotency key to the content fingerprint of the accepted task.
	keys map[string][32]byte
}

// NewMemoryBatches returns an empty ledger. Clock supplies the timestamps.
func NewMemoryBatches(clock func() time.Time) *MemoryBatches {
	return &MemoryBatches{clock: clock, batches: make(map[string]*memoryBatch)}
}

// Create records a batch and returns the tasks to push. A batch without tasks ends at once.
func (l *MemoryBatches) Create(spec BatchSpec) (accepted []BatchTask, completion *BatchTask, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	batch := &memoryBatch{
		state:        Batch{ID: spec.ID, Name: spec.Name, AllowFailures: spec.AllowFailures, CreatedAt: l.clock().UTC()},
		completion:   spec.Completion,
		completionOn: spec.CompletionOn,
		open:         make(map[string]bool, len(spec.Tasks)),
		keys:         make(map[string][32]byte),
	}
	accepted, err = batch.accept(spec.Tasks)
	if err != nil {
		return nil, nil, err
	}
	l.batches[spec.ID] = batch
	return accepted, l.settle(batch), nil
}

// Add records more tasks in an unfinished batch and returns the tasks to push.
func (l *MemoryBatches) Add(batchID string, tasks []BatchTask) ([]BatchTask, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	batch, ok := l.batches[batchID]
	switch {
	case !ok:
		return nil, ErrBatchNotFound
	case batch.state.Finished():
		return nil, ErrBatchFinished
	case batch.state.Canceled():
		return nil, ErrBatchCanceled
	}
	return batch.accept(tasks)
}

// accept adds the tasks whose idempotency key is new to the batch, or none of them on an error.
func (b *memoryBatch) accept(tasks []BatchTask) ([]BatchTask, error) {
	accepted := make([]BatchTask, 0, len(tasks))
	added := make(map[string][32]byte)
	for _, task := range tasks {
		if task.IdempotencyKey != "" {
			var envelope JobPayload
			if err := json.Unmarshal(task.Payload, &envelope); err != nil {
				return nil, err
			}
			fingerprint, err := taskFingerprint(envelope)
			if err != nil {
				return nil, err
			}
			key := task.Queue + "\x00" + task.IdempotencyKey
			known, exists := b.keys[key]
			if !exists {
				known, exists = added[key]
			}
			if exists {
				if known != fingerprint {
					return nil, ErrIdempotencyConflict
				}
				continue
			}
			added[key] = fingerprint
		}
		accepted = append(accepted, task)
	}
	for key, fingerprint := range added {
		b.keys[key] = fingerprint
	}
	for _, task := range accepted {
		b.open[task.ID] = false
	}
	b.state.Total += len(accepted)
	b.state.Pending += len(accepted)
	return accepted, nil
}

// Find returns the progress of a batch.
func (l *MemoryBatches) Find(batchID string) (Batch, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	batch, ok := l.batches[batchID]
	if !ok {
		return Batch{}, ErrBatchNotFound
	}
	return batch.state, nil
}

// Start marks a task as running. It returns false for a task that was skipped or already ended,
// which the driver must drop.
func (l *MemoryBatches) Start(batchID, taskID string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	batch, ok := l.batches[batchID]
	if !ok {
		return false
	}
	if _, open := batch.open[taskID]; !open {
		return false
	}
	batch.open[taskID] = true
	return true
}

// Waiting reports whether a task still has to run.
func (l *MemoryBatches) Waiting(batchID, taskID string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	batch, ok := l.batches[batchID]
	if !ok {
		return false
	}
	running, open := batch.open[taskID]
	return open && !running
}

// Retry returns a running task to waiting. In a canceled batch the task is skipped instead and
// retry is false.
func (l *MemoryBatches) Retry(batchID, taskID string) (retry bool, completion *BatchTask) {
	l.mu.Lock()
	defer l.mu.Unlock()
	batch, ok := l.batches[batchID]
	if !ok {
		return false, nil
	}
	if _, open := batch.open[taskID]; !open {
		return false, nil
	}
	if batch.state.Canceled() {
		batch.skip(taskID)
		return false, l.settle(batch)
	}
	batch.open[taskID] = false
	return true, nil
}

// Finish records the end of a task. A repeated call for the same task changes nothing.
func (l *MemoryBatches) Finish(batchID, taskID string, cause error) *BatchTask {
	l.mu.Lock()
	defer l.mu.Unlock()
	batch, ok := l.batches[batchID]
	if !ok {
		return nil
	}
	if _, open := batch.open[taskID]; !open {
		return nil
	}
	delete(batch.open, taskID)
	batch.state.Pending--
	if cause == nil {
		batch.state.Succeeded++
		return l.settle(batch)
	}
	batch.state.Failed++
	if !batch.state.AllowFailures {
		l.cancel(batch)
	}
	return l.settle(batch)
}

// Skip ends waiting tasks that will never be delivered.
func (l *MemoryBatches) Skip(batchID string, taskIDs ...string) *BatchTask {
	l.mu.Lock()
	defer l.mu.Unlock()
	batch, ok := l.batches[batchID]
	if !ok {
		return nil
	}
	for _, taskID := range taskIDs {
		if running, open := batch.open[taskID]; open && !running {
			batch.skip(taskID)
		}
	}
	return l.settle(batch)
}

// Cancel skips the waiting tasks of a batch. Canceling a canceled batch again succeeds.
func (l *MemoryBatches) Cancel(batchID string) (*BatchTask, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	batch, ok := l.batches[batchID]
	switch {
	case !ok:
		return nil, ErrBatchNotFound
	case batch.state.Canceled():
		return nil, nil
	case batch.state.Finished():
		return nil, ErrBatchFinished
	}
	l.cancel(batch)
	return l.settle(batch), nil
}

// Abort cancels a batch whose dispatch failed halfway and drops its completion task.
func (l *MemoryBatches) Abort(batchID string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	batch, ok := l.batches[batchID]
	if !ok || batch.state.Finished() {
		return
	}
	batch.completion = nil
	l.cancel(batch)
	l.settle(batch)
}

func (l *MemoryBatches) cancel(batch *memoryBatch) {
	if batch.state.Canceled() {
		return
	}
	now := l.clock().UTC()
	batch.state.CanceledAt = &now
	for taskID, running := range batch.open {
		if !running {
			batch.skip(taskID)
		}
	}
}

func (b *memoryBatch) skip(taskID string) {
	delete(b.open, taskID)
	b.state.Pending--
	b.state.Skipped++
}

// settle finishes a batch without pending tasks and returns its completion task when it is due.
func (l *MemoryBatches) settle(batch *memoryBatch) *BatchTask {
	if batch.state.Finished() || batch.state.Pending > 0 {
		return nil
	}
	now := l.clock().UTC()
	batch.state.FinishedAt = &now
	batch.open, batch.keys = nil, nil
	completion := batch.completion
	batch.completion = nil
	l.finished = append(l.finished, batch.state.ID)
	if len(l.finished) > maxFinishedMemoryBatches {
		delete(l.batches, l.finished[0])
		l.finished = l.finished[1:]
	}
	if batch.completionOn != BatchAlways && !batch.state.Successful() {
		return nil
	}
	return completion
}
