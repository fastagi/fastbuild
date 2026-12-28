package workflow

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"
)

// Driver defines the queue driver interface
type Driver interface {
	// Push adds a job to the queue
	Push(ctx context.Context, queue string, payload []byte) error

	// PushDelayed adds a job to the queue with a delay
	PushDelayed(ctx context.Context, queue string, payload []byte, delay time.Duration) error

	// Pop retrieves the next job from the queue
	Pop(ctx context.Context, queue string) ([]byte, error)

	// Size returns the number of jobs in the queue
	Size(ctx context.Context, queue string) (int64, error)

	// Clear removes all jobs from the queue
	Clear(ctx context.Context, queue string) error

	// Close closes the driver connection
	Close() error
}

type taskDispatchDriver interface {
	PushTask(ctx context.Context, queue string, payload []byte) (string, error)
	PushTaskDelayed(ctx context.Context, queue string, payload []byte, delay time.Duration) (string, error)
}

// debounceDispatchDriver is implemented by drivers that can merge a burst into one pending task.
// It returns the ID of the pending task, which is the existing one when the dispatch was merged.
type debounceDispatchDriver interface {
	PushTaskDebounced(ctx context.Context, queue string, payload []byte, debounce DebounceOptions) (string, error)
}

var (
	// ErrInvalidDebounce indicates a debounced job whose key, durations, or combination with an
	// idempotency key or delay is not allowed.
	ErrInvalidDebounce = errors.New("workflow debounce is invalid")
	// ErrQueueEmpty indicates that a non-blocking queue has no jobs available.
	ErrQueueEmpty = errors.New("queue is empty")
	// ErrDriverClosed indicates that the queue driver no longer accepts work.
	ErrDriverClosed = errors.New("queue driver is closed")
	// ErrIdempotencyConflict indicates reuse of a key with different task content.
	ErrIdempotencyConflict = errors.New("workflow idempotency key conflicts with existing task")
	// ErrLeaseLost indicates that a stale worker no longer owns a durable task.
	ErrLeaseLost = errors.New("workflow task lease was lost")
	// ErrTaskNotFound indicates that a durable task does not exist.
	ErrTaskNotFound = errors.New("workflow task not found")
)

// AfterCommitFunc runs fn once the transaction carried by ctx has committed and drops it when that
// transaction rolls back. Without a transaction in ctx it must call fn(ctx) before returning.
// The capability cannot import the database package, so the composition root injects it.
type AfterCommitFunc func(ctx context.Context, fn func(ctx context.Context))

// InProcessDriverOption configures the process-local sync and memory drivers.
type InProcessDriverOption func(*commitDeferral)

// WithAfterCommit makes a process-local driver transaction-aware: a job pushed with a transaction
// context is handed to the driver only after that transaction commits and is dropped on rollback.
// Such a push returns nil immediately; a failure of the deferred push, including a sync job's
// handler error, can no longer reach the caller and is logged instead. Outside a transaction the
// push runs inline and returns its error, as without this option.
func WithAfterCommit(afterCommit AfterCommitFunc) InProcessDriverOption {
	return func(d *commitDeferral) { d.afterCommit = afterCommit }
}

type commitDeferral struct {
	afterCommit AfterCommitFunc
}

func newCommitDeferral(opts []InProcessDriverOption) commitDeferral {
	var deferral commitDeferral
	for _, opt := range opts {
		if opt != nil {
			opt(&deferral)
		}
	}
	return deferral
}

// run executes push now, or after the commit of the transaction carried by ctx.
func (d commitDeferral) run(ctx context.Context, queue string, push func(context.Context) error) error {
	if d.afterCommit == nil {
		return push(ctx)
	}
	var (
		mu        sync.Mutex
		returned  bool
		inlineErr error
	)
	d.afterCommit(ctx, func(pushCtx context.Context) {
		err := push(pushCtx)
		mu.Lock()
		defer mu.Unlock()
		if !returned {
			inlineErr = err
			return
		}
		if err != nil {
			slog.ErrorContext(pushCtx, "workflow.deferred_enqueue_failed", "queue", queue, "error", err)
		}
	})
	mu.Lock()
	defer mu.Unlock()
	returned = true
	return inlineErr
}
