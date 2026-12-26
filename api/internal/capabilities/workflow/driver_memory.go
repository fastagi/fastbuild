package workflow

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

// MemoryDriver stores jobs in bounded, process-local memory for async
// processing. Close cancels pending delayed jobs and waits for in-flight
// operations to observe shutdown before returning.
type MemoryDriver struct {
	mu           sync.Mutex
	queues       map[string]*memoryQueue
	bufSize      int
	closed       atomic.Bool
	done         chan struct{}
	delayedSlots chan struct{}
	operations   sync.WaitGroup
	closeOnce    sync.Once
	deferral     commitDeferral
	debounceMu   sync.Mutex
	debounced    map[string]*memoryDebounce
	batches      *MemoryBatches
	// batched is set by the first batch, so other queues never decode a payload in Pop.
	batched atomic.Bool
}

// memoryDebounce is one burst waiting for its deadline. Fields are guarded by debounceMu.
type memoryDebounce struct {
	payload   []byte
	startedAt time.Time
	deadline  time.Time
}

// NewMemoryDriver creates a new memory driver
func NewMemoryDriver(bufferSize int, opts ...InProcessDriverOption) *MemoryDriver {
	if bufferSize < 1 {
		bufferSize = 1
	}
	return &MemoryDriver{
		queues:       make(map[string]*memoryQueue),
		bufSize:      bufferSize,
		done:         make(chan struct{}),
		delayedSlots: make(chan struct{}, bufferSize),
		deferral:     newCommitDeferral(opts),
		debounced:    make(map[string]*memoryDebounce),
		batches:      NewMemoryBatches(time.Now),
	}
}

func (d *MemoryDriver) beginOperation(ctx context.Context) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed.Load() {
		return ErrDriverClosed
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	d.operations.Add(1)
	return nil
}

func (d *MemoryDriver) getQueue(name string, create bool) (*memoryQueue, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed.Load() {
		return nil, ErrDriverClosed
	}

	queue, ok := d.queues[name]
	if ok || !create {
		return queue, nil
	}

	queue = newMemoryQueue(d.bufSize)
	d.queues[name] = queue
	return queue, nil
}

// Push adds a job to the queue. With WithAfterCommit and a transaction in ctx the job becomes
// visible to workers after the commit instead.
func (d *MemoryDriver) Push(ctx context.Context, queue string, payload []byte) error {
	return d.deferral.run(ctx, queue, func(pushCtx context.Context) error {
		if err := d.beginOperation(pushCtx); err != nil {
			return err
		}
		defer d.operations.Done()
		return d.push(pushCtx, queue, payload)
	})
}

func (d *MemoryDriver) push(ctx context.Context, queueName string, payload []byte) error {
	queue, err := d.getQueue(queueName, true)
	if err != nil {
		return err
	}

	for {
		queue.mu.Lock()
		if d.closed.Load() {
			queue.mu.Unlock()
			return ErrDriverClosed
		}
		if err := ctx.Err(); err != nil {
			queue.mu.Unlock()
			return err
		}
		if queue.size < len(queue.items) {
			queue.enqueue(payload)
			queue.mu.Unlock()
			return nil
		}
		queue.mu.Unlock()

		select {
		case <-queue.notFull:
		case <-ctx.Done():
			return ctx.Err()
		case <-d.done:
			return ErrDriverClosed
		}
	}
}

// PushDelayed schedules a job for in-process delivery. The pending delivery is
// canceled when its context is canceled or the driver is closed. With WithAfterCommit and a
// transaction in ctx the delay starts after the commit.
func (d *MemoryDriver) PushDelayed(ctx context.Context, queue string, payload []byte, delay time.Duration) error {
	if delay <= 0 {
		return d.Push(ctx, queue, payload)
	}
	return d.deferral.run(ctx, queue, func(pushCtx context.Context) error {
		return d.scheduleDelayed(pushCtx, pushCtx, queue, payload, delay)
	})
}

// scheduleDelayed waits for a delayed-delivery slot under ctx and then delivers after delay unless
// lifetime ends first.
func (d *MemoryDriver) scheduleDelayed(ctx, lifetime context.Context, queue string, payload []byte, delay time.Duration) error {
	if err := d.beginOperation(ctx); err != nil {
		return err
	}
	select {
	case d.delayedSlots <- struct{}{}:
	case <-ctx.Done():
		d.operations.Done()
		return ctx.Err()
	case <-d.done:
		d.operations.Done()
		return ErrDriverClosed
	}
	if d.closed.Load() {
		<-d.delayedSlots
		d.operations.Done()
		return ErrDriverClosed
	}
	if err := ctx.Err(); err != nil {
		<-d.delayedSlots
		d.operations.Done()
		return err
	}

	timer := time.NewTimer(delay)
	go func() {
		defer func() {
			<-d.delayedSlots
			d.operations.Done()
		}()
		defer timer.Stop()

		select {
		case <-timer.C:
			_ = d.push(lifetime, queue, payload) //nolint:errcheck // scheduling succeeded; later cancellation is expected
		case <-lifetime.Done():
		case <-d.done:
		}
	}()
	return nil
}

// PushTaskDebounced keeps one waiting delivery per queue and debounce key. A dispatch that finds one
// replaces its payload and postpones it; otherwise it starts one, which takes a slot of the delayed
// delivery budget until it is delivered. The waiting delivery outlives the dispatching context and
// is dropped only when the driver closes. With WithAfterCommit and a transaction in ctx the
// dispatch joins the burst after the commit. It returns the ID carried by payload, which is the
// ID of the task that runs only if no later dispatch replaces it; the PostgreSQL driver instead
// keeps one stable task ID for the whole burst.
func (d *MemoryDriver) PushTaskDebounced(ctx context.Context, queue string, payload []byte, debounce DebounceOptions) (string, error) {
	if err := debounce.validate(); err != nil {
		return "", err
	}
	id, err := serializedTaskID(payload)
	if err != nil {
		return "", err
	}
	return id, d.deferral.run(ctx, queue, func(pushCtx context.Context) error {
		return d.scheduleDebounced(pushCtx, queue, payload, debounce)
	})
}

func (d *MemoryDriver) scheduleDebounced(ctx context.Context, queue string, payload []byte, debounce DebounceOptions) error {
	if err := d.beginOperation(ctx); err != nil {
		return err
	}
	key := queue + "\x00" + debounce.Key
	if d.mergeDebounced(key, payload, debounce) {
		d.operations.Done()
		return nil
	}
	select {
	case d.delayedSlots <- struct{}{}:
	case <-ctx.Done():
		d.operations.Done()
		return ctx.Err()
	case <-d.done:
		d.operations.Done()
		return ErrDriverClosed
	}

	d.debounceMu.Lock()
	if d.closed.Load() {
		d.debounceMu.Unlock()
		<-d.delayedSlots
		d.operations.Done()
		return ErrDriverClosed
	}
	if d.mergeDebouncedLocked(key, payload, debounce) {
		// Another dispatch started the burst while this one waited for a slot.
		d.debounceMu.Unlock()
		<-d.delayedSlots
		d.operations.Done()
		return nil
	}
	now := time.Now()
	entry := &memoryDebounce{payload: payload, startedAt: now, deadline: debounce.availableAt(now, now)}
	d.debounced[key] = entry
	d.debounceMu.Unlock()

	// The goroutine owns the slot and the operation until the burst is delivered or dropped.
	go d.deliverDebounced(context.WithoutCancel(ctx), queue, key, entry)
	return nil
}

func (d *MemoryDriver) mergeDebounced(key string, payload []byte, debounce DebounceOptions) bool {
	d.debounceMu.Lock()
	defer d.debounceMu.Unlock()
	return d.mergeDebouncedLocked(key, payload, debounce)
}

func (d *MemoryDriver) mergeDebouncedLocked(key string, payload []byte, debounce DebounceOptions) bool {
	entry, ok := d.debounced[key]
	if !ok {
		return false
	}
	entry.payload = payload
	entry.deadline = debounce.availableAt(time.Now(), entry.startedAt)
	return true
}

// deliverDebounced waits until the burst's deadline stops moving and pushes its latest payload.
// The entry leaves the map before the push, so a later dispatch starts a new burst.
func (d *MemoryDriver) deliverDebounced(ctx context.Context, queue, key string, entry *memoryDebounce) {
	defer func() {
		<-d.delayedSlots
		d.operations.Done()
	}()
	for {
		d.debounceMu.Lock()
		wait := time.Until(entry.deadline)
		if wait <= 0 {
			delete(d.debounced, key)
			payload := entry.payload
			d.debounceMu.Unlock()
			_ = d.push(ctx, queue, payload) //nolint:errcheck // scheduling succeeded; a closed driver drops the burst
			return
		}
		d.debounceMu.Unlock()

		timer := time.NewTimer(wait)
		select {
		case <-timer.C:
		case <-d.done:
			timer.Stop()
			d.debounceMu.Lock()
			delete(d.debounced, key)
			d.debounceMu.Unlock()
			return
		}
	}
}

// Pop retrieves the next job
func (d *MemoryDriver) Pop(ctx context.Context, queue string) ([]byte, error) {
	if err := d.beginOperation(ctx); err != nil {
		return nil, err
	}
	defer d.operations.Done()

	memoryQueue, err := d.getQueue(queue, true)
	if err != nil {
		return nil, err
	}

	for {
		memoryQueue.mu.Lock()
		if d.closed.Load() {
			memoryQueue.mu.Unlock()
			return nil, ErrDriverClosed
		}
		if err := ctx.Err(); err != nil {
			memoryQueue.mu.Unlock()
			return nil, err
		}
		if pause := memoryQueue.activePause(time.Now()); pause != nil {
			// Waking this caller consumed the signal; the next one must see the pause as well.
			memoryQueue.syncSignals()
			changed := memoryQueue.pauseChanged
			memoryQueue.mu.Unlock()
			if err := d.waitPaused(ctx, changed, pause.Until); err != nil {
				return nil, err
			}
			continue
		}
		if memoryQueue.size > 0 {
			payload := memoryQueue.dequeue()
			memoryQueue.mu.Unlock()
			if batchID, taskID, ok := d.batchTaskOf(payload); ok && !d.batches.Start(batchID, taskID) {
				continue // skipped: its batch was canceled while it waited
			}
			return payload, nil
		}
		memoryQueue.mu.Unlock()

		select {
		case <-memoryQueue.notEmpty:
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-d.done:
			return nil, ErrDriverClosed
		}
	}
}

// waitPaused blocks until the pause changes, ends, or the caller gives up.
func (d *MemoryDriver) waitPaused(ctx context.Context, changed <-chan struct{}, until *time.Time) error {
	var expired <-chan time.Time
	if until != nil {
		timer := time.NewTimer(time.Until(*until))
		defer timer.Stop()
		expired = timer.C
	}
	select {
	case <-changed:
	case <-expired:
	case <-ctx.Done():
		return ctx.Err()
	case <-d.done:
		return ErrDriverClosed
	}
	return nil
}

// Size returns the current queue size.
func (d *MemoryDriver) Size(ctx context.Context, queue string) (int64, error) {
	if err := d.beginOperation(ctx); err != nil {
		return 0, err
	}
	defer d.operations.Done()

	memoryQueue, err := d.getQueue(queue, false)
	if err != nil {
		return 0, err
	}
	if memoryQueue == nil {
		return 0, nil
	}

	memoryQueue.mu.Lock()
	defer memoryQueue.mu.Unlock()
	if d.closed.Load() {
		return 0, ErrDriverClosed
	}
	return int64(memoryQueue.size), nil
}

// Clear removes the queued jobs. Batch jobs among them count as skipped.
func (d *MemoryDriver) Clear(ctx context.Context, queue string) error {
	if err := d.beginOperation(ctx); err != nil {
		return err
	}
	defer d.operations.Done()

	memoryQueue, err := d.getQueue(queue, false)
	if err != nil {
		return err
	}
	if memoryQueue == nil {
		return nil
	}

	memoryQueue.mu.Lock()
	if d.closed.Load() {
		memoryQueue.mu.Unlock()
		return ErrDriverClosed
	}
	cleared := memoryQueue.clear()
	memoryQueue.mu.Unlock()
	d.skipCleared(cleared)
	return nil
}

// Close cancels delayed jobs, unblocks waiting operations, and releases queued
// payloads. It is safe to call concurrently or more than once.
func (d *MemoryDriver) Close() error {
	d.closeOnce.Do(func() {
		d.mu.Lock()
		d.closed.Store(true)
		close(d.done)
		d.mu.Unlock()

		d.operations.Wait()

		d.mu.Lock()
		d.queues = nil
		d.mu.Unlock()
	})
	return nil
}
