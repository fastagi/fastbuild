package workflow

import (
	"context"
	"encoding/json"
	"sync"
	"time"
)

// SyncDriver executes jobs synchronously (for development/testing)
type SyncDriver struct {
	mu       sync.Mutex
	queues   map[string][][]byte
	manager  *QueueManager
	deferral commitDeferral
}

// NewSyncDriver creates a new sync driver
func NewSyncDriver(opts ...InProcessDriverOption) *SyncDriver {
	return &SyncDriver{
		queues:   make(map[string][][]byte),
		deferral: newCommitDeferral(opts),
	}
}

// Push adds a job and executes it immediately. With WithAfterCommit and a transaction in ctx the
// job executes after the commit instead.
func (d *SyncDriver) Push(ctx context.Context, queue string, payload []byte) error {
	return d.deferral.run(ctx, queue, func(pushCtx context.Context) error {
		return d.execute(pushCtx, queue, payload)
	})
}

func (d *SyncDriver) execute(ctx context.Context, queue string, payload []byte) error {
	// For sync driver, we execute immediately
	manager := d.manager
	if manager == nil {
		manager = GlobalQueue()
	}
	job, jobPayload, err := manager.deserializeJob(payload)
	if err != nil {
		// Graceful fallback: a payload we can't deserialize is queued raw
		// for later inspection. The caller intentionally sees success here
		// because the work is durable in d.queues.
		d.mu.Lock()
		d.queues[queue] = append(d.queues[queue], payload)
		d.mu.Unlock()
		return nil //nolint:nilerr // intentional graceful fallback (see above)
	}

	// Execute the job
	if err := job.Handle(ctx); err != nil {
		// Check retry. JSON marshal of a struct with primitive fields cannot
		// fail in practice, so a marshal error here would indicate corruption
		// — fall through to returning the handler error.
		if jobPayload.Attempts < jobPayload.MaxRetries {
			jobPayload.Attempts++
			if newPayload, marshalErr := json.Marshal(jobPayload); marshalErr == nil {
				d.mu.Lock()
				d.queues[queue] = append(d.queues[queue], newPayload)
				d.mu.Unlock()
			}
		}
		return err
	}

	return nil
}

// PushDelayed waits for the delay and then executes the job synchronously.
func (d *SyncDriver) PushDelayed(ctx context.Context, queue string, payload []byte, delay time.Duration) error {
	if delay <= 0 {
		return d.Push(ctx, queue, payload)
	}

	// The delay starts after the commit, so the wait never holds a transaction open.
	return d.deferral.run(ctx, queue, func(pushCtx context.Context) error {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-timer.C:
			return d.execute(pushCtx, queue, payload)
		case <-pushCtx.Done():
			return pushCtx.Err()
		}
	})
}

// Pop retrieves the next job
func (d *SyncDriver) Pop(ctx context.Context, queue string) ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	jobs := d.queues[queue]
	if len(jobs) == 0 {
		return nil, ErrQueueEmpty
	}

	payload := jobs[0]
	d.queues[queue] = jobs[1:]
	return payload, nil
}

// Size returns queue size
func (d *SyncDriver) Size(ctx context.Context, queue string) (int64, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return int64(len(d.queues[queue])), nil
}

// Clear clears the queue
func (d *SyncDriver) Clear(ctx context.Context, queue string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.queues[queue] = nil
	return nil
}

// Close closes the driver
func (d *SyncDriver) Close() error {
	return nil
}
