package durable

import (
	"context"
	"time"

	"github.com/fastagi/fastbuild/api/internal/capabilities/workflow"
)

// DurableRunAdvance is the queue job that advances one run. The engine enqueues it; nothing else
// should. Any number of these jobs may exist for one run: an advance that cannot take the run's
// lease does nothing.
type DurableRunAdvance struct {
	RunID string `json:"run_id"`

	engine *Engine
	delay  time.Duration
}

// Handle advances the run once.
func (j *DurableRunAdvance) Handle(ctx context.Context) error {
	return j.engine.Advance(ctx, j.RunID)
}

// Delay postpones the job for sleeps, retries, and wait deadlines.
func (j *DurableRunAdvance) Delay() time.Duration { return j.delay }

// MaxRetries bounds how often the queue retries a job whose advance returned an error. Recovery
// re-enqueues the run if all of them fail.
func (j *DurableRunAdvance) MaxRetries() int { return 5 }

// RetryDelay is the wait before the queue retries the job.
func (j *DurableRunAdvance) RetryDelay() time.Duration { return 5 * time.Second }

func registerAdvanceJob(manager *workflow.QueueManager, engine *Engine) {
	manager.RegisterJobFactory(&DurableRunAdvance{}, func() workflow.Job {
		return &DurableRunAdvance{engine: engine}
	})
}

// queueWaker schedules advances as jobs on the workflow queue.
type queueWaker struct {
	manager *workflow.QueueManager
}

func (w queueWaker) wake(ctx context.Context, queue, runID string, delay time.Duration) error {
	if delay > 0 && w.manager.DefaultDriverName() == "sync" {
		// The sync driver would block its caller for the whole delay. The run's wake_at is
		// stored, so recovery starts it when it is due.
		return nil
	}
	if delay < 0 {
		delay = 0
	}
	_, err := w.manager.DispatchTaskTo(ctx, queue, &DurableRunAdvance{RunID: runID, delay: delay})
	return err
}
