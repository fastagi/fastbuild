package workflow

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	// ErrQueuePauseUnsupported indicates that the queue driver cannot pause a queue.
	ErrQueuePauseUnsupported = errors.New("workflow queue driver does not support pausing")
	// ErrInvalidQueuePause indicates a pause request with a bad queue name or a time in the past.
	ErrInvalidQueuePause = errors.New("workflow queue pause is invalid")
)

const maxQueueNameLength = 128

// QueuePause describes one paused queue.
type QueuePause struct {
	Queue string
	// PausedAt is when the queue was paused. Pausing it again keeps the time.
	PausedAt time.Time
	// Until is when workers resume by themselves, or nil for a pause that needs ResumeQueue.
	Until *time.Time
}

func (p QueuePause) activeAt(now time.Time) bool { return p.Until == nil || p.Until.After(now) }

// QueuePauser is implemented by drivers that can pause a queue. While a queue is paused no worker
// takes a job from it; running jobs finish and pushes are accepted. Once PauseQueue has returned, no
// job of the queue starts.
type QueuePauser interface {
	// PauseQueue pauses a queue, or changes when an existing pause ends. A zero until means no end.
	PauseQueue(ctx context.Context, queue string, until time.Time) error
	// ResumeQueue ends a pause and reports whether the queue was paused.
	ResumeQueue(ctx context.Context, queue string) (bool, error)
	// PausedQueues lists the queues that are paused now, by name.
	PausedQueues(ctx context.Context) ([]QueuePause, error)
}

func (m *QueueManager) queuePauser() (QueuePauser, error) {
	driver, ok := m.DefaultDriver().(QueuePauser)
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrQueuePauseUnsupported, m.DefaultDriverName())
	}
	return driver, nil
}

// PauseQueue stops workers from taking jobs of a queue until ResumeQueue, or until the given time
// when it is not zero. Pausing a paused queue succeeds and replaces the end time.
func (m *QueueManager) PauseQueue(ctx context.Context, queue string, until time.Time) error {
	driver, err := m.queuePauser()
	if err != nil {
		return err
	}
	return driver.PauseQueue(ctx, queue, until)
}

// ResumeQueue lets workers take jobs again and reports whether the queue was paused.
func (m *QueueManager) ResumeQueue(ctx context.Context, queue string) (bool, error) {
	driver, err := m.queuePauser()
	if err != nil {
		return false, err
	}
	return driver.ResumeQueue(ctx, queue)
}

// PausedQueues lists the queues that are paused now, by name.
func (m *QueueManager) PausedQueues(ctx context.Context) ([]QueuePause, error) {
	driver, err := m.queuePauser()
	if err != nil {
		return nil, err
	}
	return driver.PausedQueues(ctx)
}

// pauseQueueName normalizes a queue name for a pause or resume.
func pauseQueueName(queue string) (string, error) {
	queue = strings.TrimSpace(queue)
	if queue == "" || len(queue) > maxQueueNameLength {
		return "", fmt.Errorf("%w: queue name must be between 1 and %d bytes", ErrInvalidQueuePause, maxQueueNameLength)
	}
	return queue, nil
}

// pauseEnd validates the end of a pause. It returns nil for a pause without an end.
func pauseEnd(until, now time.Time) (*time.Time, error) {
	if until.IsZero() {
		return nil, nil
	}
	if !until.After(now) {
		return nil, fmt.Errorf("%w: end time %s is not in the future", ErrInvalidQueuePause, until.UTC().Format(time.RFC3339))
	}
	until = until.UTC()
	return &until, nil
}
