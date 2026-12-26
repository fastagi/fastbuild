package workflow

import (
	"context"
	"time"
)

// Dispatch dispatches a job using the global manager
func Dispatch(ctx context.Context, job Job) error {
	return GlobalQueue().Dispatch(ctx, job)
}

// DispatchTo dispatches a job to a specific queue
func DispatchTo(ctx context.Context, queue string, job Job) error {
	return GlobalQueue().DispatchTo(ctx, queue, job)
}

// DispatchTask dispatches a job and returns its stable task ID.
func DispatchTask(ctx context.Context, job Job) (string, error) {
	return GlobalQueue().DispatchTask(ctx, job)
}

// DispatchTaskTo dispatches a job to a queue and returns its stable task ID.
func DispatchTaskTo(ctx context.Context, queue string, job Job) (string, error) {
	return GlobalQueue().DispatchTaskTo(ctx, queue, job)
}

// Later dispatches a job with a delay
func Later(ctx context.Context, delay time.Duration, job Job) error {
	return GlobalQueue().Later(ctx, delay, job)
}

// LaterTo dispatches a job to a specific queue with a delay
func LaterTo(ctx context.Context, queue string, delay time.Duration, job Job) error {
	return GlobalQueue().LaterTo(ctx, queue, delay, job)
}

// RegisterJob registers a job type
func RegisterJob(job Job) {
	GlobalQueue().RegisterJob(job)
}

// Size returns the size of a queue
func Size(ctx context.Context, queue string) (int64, error) {
	return GlobalQueue().Size(ctx, queue)
}

// Clear clears a queue
func Clear(ctx context.Context, queue string) error {
	return GlobalQueue().Clear(ctx, queue)
}

// Cancel requests cancellation through the global durable driver.
func Cancel(ctx context.Context, taskID string) error {
	return GlobalQueue().Cancel(ctx, taskID)
}

// DispatchBatch dispatches jobs as one named batch using the global manager.
func DispatchBatch(ctx context.Context, options BatchOptions, jobs ...Job) (string, error) {
	return GlobalQueue().DispatchBatch(ctx, options, jobs...)
}

// AddToBatch dispatches more jobs into an unfinished batch using the global manager.
func AddToBatch(ctx context.Context, batchID string, jobs ...Job) error {
	return GlobalQueue().AddToBatch(ctx, batchID, jobs...)
}

// FindBatch returns a snapshot of a batch's progress using the global manager.
func FindBatch(ctx context.Context, batchID string) (Batch, error) {
	return GlobalQueue().FindBatch(ctx, batchID)
}

// CancelBatch stops a batch using the global manager.
func CancelBatch(ctx context.Context, batchID string) error {
	return GlobalQueue().CancelBatch(ctx, batchID)
}
