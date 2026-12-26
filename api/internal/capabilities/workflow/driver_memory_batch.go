package workflow

import (
	"context"
	"encoding/json"
	"sort"
	"time"
)

var (
	_ BatchDriver      = (*MemoryDriver)(nil)
	_ BatchTaskTracker = (*MemoryDriver)(nil)
	_ QueuePauser      = (*MemoryDriver)(nil)
)

// CreateBatch records a batch in this process and pushes its tasks, waiting for room like any other
// push. When a push fails the batch is canceled, its completion job is dropped, and the error is
// returned. With WithAfterCommit and a transaction in ctx all of it happens after the commit.
func (d *MemoryDriver) CreateBatch(ctx context.Context, spec BatchSpec) error {
	return d.deferral.run(ctx, "batch:"+spec.Name, func(pushCtx context.Context) error {
		if d.closed.Load() {
			return ErrDriverClosed
		}
		d.batched.Store(true)
		accepted, completion, err := d.batches.Create(spec)
		if err != nil {
			return err
		}
		d.deliverCompletion(completion)
		if _, err := d.pushBatchTasks(pushCtx, accepted); err != nil {
			d.batches.Abort(spec.ID)
			return err
		}
		return nil
	})
}

// AddToBatch pushes more tasks into a batch. When a push fails, the tasks that have not been
// pushed are counted as skipped and the error is returned.
func (d *MemoryDriver) AddToBatch(ctx context.Context, batchID string, tasks []BatchTask) error {
	return d.deferral.run(ctx, "batch:"+batchID, func(pushCtx context.Context) error {
		if d.closed.Load() {
			return ErrDriverClosed
		}
		accepted, err := d.batches.Add(batchID, tasks)
		if err != nil {
			return err
		}
		pushed, err := d.pushBatchTasks(pushCtx, accepted)
		if err != nil {
			for _, task := range accepted[pushed:] {
				d.deliverCompletion(d.batches.Skip(batchID, task.ID))
			}
		}
		return err
	})
}

func (d *MemoryDriver) pushBatchTasks(ctx context.Context, tasks []BatchTask) (int, error) {
	for index, task := range tasks {
		if err := d.pushBatchTask(ctx, task); err != nil {
			return index, err
		}
	}
	return len(tasks), nil
}

func (d *MemoryDriver) pushBatchTask(ctx context.Context, task BatchTask) error {
	if task.Delay > 0 {
		// The batch waits for this task, so its delivery outlives the dispatching request.
		return d.scheduleDelayed(ctx, context.WithoutCancel(ctx), task.Queue, task.Payload, task.Delay)
	}
	if err := d.beginOperation(ctx); err != nil {
		return err
	}
	defer d.operations.Done()
	return d.push(ctx, task.Queue, task.Payload)
}

// FindBatch returns the progress of a batch. The 1,000 most recently finished batches stay readable.
func (d *MemoryDriver) FindBatch(_ context.Context, batchID string) (Batch, error) {
	return d.batches.Find(batchID)
}

// CancelBatch skips the waiting tasks of a batch.
func (d *MemoryDriver) CancelBatch(_ context.Context, batchID string) error {
	completion, err := d.batches.Cancel(batchID)
	if err != nil {
		return err
	}
	d.deliverCompletion(completion)
	return nil
}

// RetryBatchTask schedules another attempt of a batch job, or skips it when the batch was canceled.
func (d *MemoryDriver) RetryBatchTask(ctx context.Context, queue string, job *JobPayload, payload []byte, delay time.Duration) error {
	retry, completion := d.batches.Retry(job.BatchID, job.ID)
	d.deliverCompletion(completion)
	if !retry {
		return nil
	}
	var err error
	if delay > 0 {
		err = d.scheduleDelayed(ctx, context.WithoutCancel(ctx), queue, payload, delay)
	} else {
		err = d.deliver(queue, payload)
	}
	if err != nil {
		d.deliverCompletion(d.batches.Finish(job.BatchID, job.ID, err))
	}
	return err
}

// FinishBatchTask records the end of a batch job and pushes the completion job when it was the last.
func (d *MemoryDriver) FinishBatchTask(_ context.Context, job *JobPayload, cause error) error {
	d.deliverCompletion(d.batches.Finish(job.BatchID, job.ID, cause))
	return nil
}

func (d *MemoryDriver) deliverCompletion(completion *BatchTask) {
	if completion != nil {
		_ = d.deliver(completion.Queue, completion.Payload) //nolint:errcheck // a closed driver drops queued work
	}
}

// deliver pushes from its own goroutine, so the worker that ends a batch never waits for room in a
// queue that only it consumes. Close waits for the goroutine.
func (d *MemoryDriver) deliver(queue string, payload []byte) error {
	if err := d.beginOperation(context.Background()); err != nil {
		return err
	}
	go func() {
		defer d.operations.Done()
		_ = d.push(context.Background(), queue, payload) //nolint:errcheck // only a closed driver fails here
	}()
	return nil
}

// batchTaskOf returns the batch and task a queued payload belongs to. Queues that never held a
// batch skip the decoding.
func (d *MemoryDriver) batchTaskOf(payload []byte) (batchID, taskID string, ok bool) {
	if !d.batched.Load() {
		return "", "", false
	}
	var job JobPayload
	if err := json.Unmarshal(payload, &job); err != nil || !job.batchMember() {
		return "", "", false
	}
	return job.BatchID, job.ID, true
}

// skipCleared counts the batch tasks among cleared payloads as skipped.
func (d *MemoryDriver) skipCleared(payloads [][]byte) {
	for _, payload := range payloads {
		if batchID, taskID, ok := d.batchTaskOf(payload); ok {
			d.deliverCompletion(d.batches.Skip(batchID, taskID))
		}
	}
}

// PauseQueue stops Pop from handing out jobs of a queue in this process.
func (d *MemoryDriver) PauseQueue(ctx context.Context, queueName string, until time.Time) error {
	name, err := pauseQueueName(queueName)
	if err != nil {
		return err
	}
	now := time.Now()
	end, err := pauseEnd(until, now)
	if err != nil {
		return err
	}
	if beginErr := d.beginOperation(ctx); beginErr != nil {
		return beginErr
	}
	defer d.operations.Done()
	queue, err := d.getQueue(name, true)
	if err != nil {
		return err
	}
	queue.mu.Lock()
	defer queue.mu.Unlock()
	pause := &QueuePause{Queue: name, PausedAt: now.UTC(), Until: end}
	if current := queue.activePause(now); current != nil {
		pause.PausedAt = current.PausedAt
	}
	queue.setPause(pause)
	return nil
}

// ResumeQueue lets Pop hand out jobs of a queue again.
func (d *MemoryDriver) ResumeQueue(ctx context.Context, queueName string) (bool, error) {
	name, err := pauseQueueName(queueName)
	if err != nil {
		return false, err
	}
	if beginErr := d.beginOperation(ctx); beginErr != nil {
		return false, beginErr
	}
	defer d.operations.Done()
	queue, err := d.getQueue(name, false)
	if err != nil || queue == nil {
		return false, err
	}
	queue.mu.Lock()
	defer queue.mu.Unlock()
	paused := queue.activePause(time.Now()) != nil
	queue.setPause(nil)
	return paused, nil
}

// PausedQueues lists the queues paused in this process.
func (d *MemoryDriver) PausedQueues(ctx context.Context) ([]QueuePause, error) {
	if err := d.beginOperation(ctx); err != nil {
		return nil, err
	}
	defer d.operations.Done()
	d.mu.Lock()
	queues := make([]*memoryQueue, 0, len(d.queues))
	for _, queue := range d.queues {
		queues = append(queues, queue)
	}
	d.mu.Unlock()

	now := time.Now()
	pauses := make([]QueuePause, 0)
	for _, queue := range queues {
		queue.mu.Lock()
		if pause := queue.activePause(now); pause != nil {
			pauses = append(pauses, *pause)
		}
		queue.mu.Unlock()
	}
	sort.Slice(pauses, func(i, j int) bool { return pauses[i].Queue < pauses[j].Queue })
	return pauses, nil
}
