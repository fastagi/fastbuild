package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// Job represents a queueable job
type Job interface {
	Handle(ctx context.Context) error
}

// JobWithQueue allows a job to specify its queue
type JobWithQueue interface {
	Job
	Queue() string
}

// JobWithDelay allows a job to specify a delay
type JobWithDelay interface {
	Job
	Delay() time.Duration
}

// JobWithRetry allows a job to specify retry behavior
type JobWithRetry interface {
	Job
	MaxRetries() int
	RetryDelay() time.Duration
}

// JobWithIdempotencyKey gives durable drivers a stable producer-owned identity.
type JobWithIdempotencyKey interface {
	Job
	IdempotencyKey() string
}

// JobWithDebounce collapses a burst of dispatches into one run. Dispatches that share a queue and
// a debounce key while the task is still waiting keep a single pending task: each one replaces the
// payload and postpones the run to DebounceFor after that dispatch. DebounceMaxWait caps the
// postponement, measured from the first dispatch of the burst; zero means no cap. An empty
// DebounceKey dispatches the job normally.
//
// A task that a worker has claimed has left the burst: the next dispatch starts a new pending task,
// and neither the running task nor its retries are touched. A debounced job cannot also declare an
// idempotency key or a positive Delay. The sync driver, and any driver without debounce support,
// runs every dispatch.
type JobWithDebounce interface {
	Job
	DebounceKey() string
	DebounceFor() time.Duration
	DebounceMaxWait() time.Duration
}

// DebounceOptions is the validated debounce request a driver receives.
type DebounceOptions struct {
	// Key identifies the burst within a queue.
	Key string
	// For is how long the task waits after the latest dispatch.
	For time.Duration
	// MaxWait caps the wait, measured from the first dispatch of the burst. Zero means no cap.
	MaxWait time.Duration
}

const maxDebounceKeyLength = 128

func (o DebounceOptions) validate() error {
	switch {
	case o.Key == "":
		return fmt.Errorf("%w: debounce key is empty", ErrInvalidDebounce)
	case len(o.Key) > maxDebounceKeyLength:
		return fmt.Errorf("%w: debounce key is longer than %d bytes", ErrInvalidDebounce, maxDebounceKeyLength)
	case o.For <= 0:
		return fmt.Errorf("%w: debounce duration must be positive", ErrInvalidDebounce)
	case o.MaxWait < 0:
		return fmt.Errorf("%w: debounce max wait cannot be negative", ErrInvalidDebounce)
	}
	return nil
}

// availableAt returns when a task dispatched at now runs, for a burst that started at startedAt.
func (o DebounceOptions) availableAt(now, startedAt time.Time) time.Time {
	availableAt := now.Add(o.For)
	if o.MaxWait > 0 {
		if limit := startedAt.Add(o.MaxWait); limit.Before(availableAt) {
			return limit
		}
	}
	return availableAt
}

// JobPayload represents the serialized job data
type JobPayload struct {
	ID             string          `json:"id"`
	Type           string          `json:"type"`
	Data           json.RawMessage `json:"data"`
	Attempts       int             `json:"attempts"`
	MaxRetries     int             `json:"max_retries"`
	IdempotencyKey string          `json:"idempotency_key,omitempty"`
	TraceParent    string          `json:"traceparent,omitempty"`
	TraceState     string          `json:"tracestate,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
	// BatchID names the batch the job belongs to or, with BatchCompletion, the batch it completes.
	BatchID         string `json:"batch_id,omitempty"`
	BatchCompletion bool   `json:"batch_completion,omitempty"`
}
