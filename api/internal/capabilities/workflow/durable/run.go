package durable

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

type outcome int

const (
	// outcomeNone means the handler ran to its end and its return value decides the run.
	outcomeNone outcome = iota
	// outcomeSuspended means the run was released and a later job continues it.
	outcomeSuspended
	// outcomeLeaseLost means another worker owns the run now.
	outcomeLeaseLost
	// outcomeCanceled means the run became canceled during this advance.
	outcomeCanceled
	// outcomeAborted means the advance could not continue (shutdown or a store failure) and the
	// queue should retry the job.
	outcomeAborted
	// outcomeFatal means the handler broke a rule that fails the run whatever it returns.
	outcomeFatal
)

// Run is the handle a workflow handler uses to run steps. It is valid only during the handler
// call it was passed to and must be used from the handler's goroutine: steps of one run execute
// one after another.
type Run struct {
	engine  *Engine
	ctx     context.Context
	record  *runPO
	lease   lease
	steps   map[string]*stepPO
	seen    map[string]struct{}
	started time.Time
	// executed counts the step functions this advance has run.
	executed int
	outcome  outcome
	// halt is returned by every further operation once the advance has to end.
	halt error
}

// ID returns the run ID.
func (r *Run) ID() string { return r.record.ID }

// Context is canceled when the worker shuts down, the run is canceled, or its lease is lost.
// Step functions receive a context derived from it.
func (r *Run) Context() context.Context { return r.ctx }

func (r *Run) stop(result outcome, err error) error {
	r.outcome, r.halt = result, err
	return err
}

func (r *Run) fail(err error) error { return r.stop(outcomeFatal, err) }

// storeFailed maps a store error onto the way the advance ends.
func (r *Run) storeFailed(err error) error {
	switch {
	case errors.Is(err, ErrLeaseLost):
		return r.stop(outcomeLeaseLost, fmt.Errorf("%w: %w", ErrSuspended, ErrLeaseLost))
	case errors.Is(err, errRunCanceled):
		return r.stop(outcomeCanceled, fmt.Errorf("%w: run canceled", ErrSuspended))
	default:
		return r.stop(outcomeAborted, err)
	}
}

// enter starts the operation named name and returns its record from an earlier advance, if any.
func (r *Run) enter(name, kind string) (*stepPO, error) {
	if r.halt != nil {
		return nil, r.halt
	}
	if name == "" || len(name) > maxNameLength {
		return nil, r.fail(fmt.Errorf("%w: step name must be 1 to %d characters", ErrInvalidStep, maxNameLength))
	}
	if _, used := r.seen[name]; used {
		return nil, r.fail(fmt.Errorf("%w: %q", ErrDuplicateStep, name))
	}
	r.seen[name] = struct{}{}
	recorded := r.steps[name]
	if recorded != nil && recorded.Kind != kind {
		return nil, r.fail(fmt.Errorf("%w: %q is recorded as %s, used as %s", ErrStepKindChanged, name, recorded.Kind, kind))
	}
	if err := r.ctx.Err(); err != nil {
		return nil, r.stop(outcomeAborted, err)
	}
	return recorded, nil
}

// suspend releases the run until wakeAt and schedules the job that continues it.
//
//nolint:unparam // Token.Wait passes a token ID; unparam does not see calls from generic code.
func (r *Run) suspend(status Status, wakeAt time.Time, step *stepPO, pendingTokenID string) (bool, *stepPO, error) {
	now := r.engine.now()
	if wakeAt.Before(now) {
		wakeAt = now
	}
	suspended, token, err := r.engine.store.suspend(r.ctx, r.lease, suspension{
		status: status, wakeAt: wakeAt, now: now, step: step, pendingTokenID: pendingTokenID,
		enqueue: true, queue: r.record.Queue,
	})
	if err != nil {
		return false, nil, r.storeFailed(err)
	}
	if !suspended {
		return false, token, nil
	}
	if step != nil {
		r.steps[step.Name] = step
	}
	return true, nil, r.stop(outcomeSuspended, ErrSuspended)
}

func (r *Run) save(step *stepPO) error {
	now := r.engine.now()
	step.UpdatedAt = now
	if err := r.engine.store.saveStep(r.ctx, r.lease, step, now, now.Add(r.engine.lease)); err != nil {
		return r.storeFailed(err)
	}
	r.steps[step.Name] = step
	return nil
}

func (r *Run) newStep(name, kind string) *stepPO {
	now := r.engine.now()
	return &stepPO{
		ID: uuid.NewString(), RunID: r.record.ID, Name: name, Kind: kind, Status: stepPending,
		CreatedAt: now, UpdatedAt: now,
	}
}

func (r *Run) decode(name string, stored []byte, target any) error {
	if err := json.Unmarshal(stored, target); err != nil {
		return r.fail(fmt.Errorf("%w: step %q: %s", ErrResultDecode, name, err.Error()))
	}
	return nil
}

// Do runs one named step of a run and returns its result.
//
// The first time the run reaches the step, fn runs and its result is stored as JSON. Every later
// advance returns the stored result without calling fn, so T must survive a JSON round trip, and
// a later version of the code must still be able to decode what an earlier version stored.
//
// A step runs at least once: if the worker dies after fn's side effect and before the result is
// stored, fn runs again. CurrentStep(ctx).IdempotencyKey is the same on every attempt; pass it to
// the system fn calls.
//
// When fn returns an error the step is retried under its retry policy (see WithRetry); between
// attempts the run is suspended and Do returns ErrSuspended. A Fatal error, or the last allowed
// attempt, records the step as failed and Do returns a *StepError.
//
// The name must be unique within the run. Any error from Do should be returned by the handler,
// except a *StepError the handler chooses to handle.
func Do[T any](run *Run, name string, fn func(ctx context.Context) (T, error), opts ...StepOption) (T, error) {
	var zero T
	recorded, err := run.enter(name, kindStep)
	if err != nil {
		return zero, err
	}
	if fn == nil {
		return zero, run.fail(fmt.Errorf("%w: step %q has no function", ErrInvalidStep, name))
	}
	if recorded != nil {
		switch recorded.Status {
		case stepCompleted:
			var value T
			if decodeErr := run.decode(name, recorded.Result, &value); decodeErr != nil {
				return zero, decodeErr
			}
			return value, nil
		case stepFailed:
			return zero, &StepError{Step: name, Attempts: recorded.Attempts, Message: recorded.ErrorMessage}
		}
	}

	cfg := stepConfig{retry: DefaultRetryPolicy()}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	policy := cfg.retry.normalize()
	engine := run.engine

	// One advance must not outlive the queue job that carries it: after the budget, continue in a
	// fresh job before starting another step.
	if run.executed > 0 && engine.now().Sub(run.started) >= engine.budget {
		_, _, yieldErr := run.suspend(StatusPending, engine.now(), nil, "")
		return zero, yieldErr
	}

	step := recorded
	if step == nil {
		step = run.newStep(name, kindStep)
	} else {
		copied := *step
		step = &copied
	}
	for {
		now := engine.now()
		if step.WakeAt != nil && step.WakeAt.After(now) {
			// Woken before the backoff ended; wait for the rest of it.
			_, _, suspendErr := run.suspend(StatusSleeping, *step.WakeAt, nil, "")
			return zero, suspendErr
		}
		if step.Attempts >= policy.MaxAttempts {
			// Every allowed attempt started and none recorded an outcome: the last one died.
			message := "the last attempt did not finish"
			if step.ErrorMessage != "" {
				message += "; previous error: " + step.ErrorMessage
			}
			return zero, run.failStep(step, truncateError(message), nil)
		}

		// Count the attempt before running it, so a step that kills its worker cannot loop forever.
		step.Attempts++
		step.WakeAt = nil
		if saveErr := run.save(step); saveErr != nil {
			return zero, saveErr
		}
		run.executed++
		info := StepInfo{RunID: run.record.ID, Name: name, Attempt: step.Attempts, IdempotencyKey: run.record.ID + ":" + name}
		value, stepErr := callStep(context.WithValue(run.ctx, stepInfoKey{}, info), fn)

		if stepErr == nil {
			encoded, encodeErr := json.Marshal(value)
			if encodeErr != nil {
				return zero, run.failStep(step, truncateError("encode step result: "+encodeErr.Error()), encodeErr)
			}
			step.Status, step.Result, step.ErrorMessage = stepCompleted, encoded, ""
			if saveErr := run.save(step); saveErr != nil {
				return zero, saveErr
			}
			// Return what a later advance will read, not the in-memory value.
			var stored T
			if decodeErr := run.decode(name, encoded, &stored); decodeErr != nil {
				return zero, decodeErr
			}
			return stored, nil
		}

		if run.ctx.Err() != nil && errors.Is(stepErr, context.Canceled) {
			// Shutdown, cancellation, or a lost lease interrupted the attempt. It is not the
			// step's failure: give the attempt back and let the next advance run it again.
			run.refund(step)
			return zero, run.stop(outcomeAborted, run.ctx.Err())
		}

		message := truncateError(stepErr.Error())
		if isFatal(stepErr) || step.Attempts >= policy.MaxAttempts {
			return zero, run.failStep(step, message, stepErr)
		}
		delay := policy.backoff(step.Attempts)
		step.ErrorMessage = message
		engine.logger.WarnContext(run.ctx, "workflow.step_retry_scheduled",
			"workflow", run.record.Workflow, "run_id", run.record.ID, "step", name,
			"attempt", step.Attempts, "delay_ms", delay.Milliseconds())
		if delay <= 0 {
			continue
		}
		retryAt := engine.now().Add(delay)
		step.WakeAt = &retryAt
		step.UpdatedAt = engine.now()
		_, _, suspendErr := run.suspend(StatusSleeping, retryAt, step, "")
		return zero, suspendErr
	}
}

func callStep[T any](ctx context.Context, fn func(ctx context.Context) (T, error)) (value T, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("step panicked: %v", recovered)
		}
	}()
	return fn(ctx)
}

// failStep records the step as failed for good and returns the StepError for the handler.
func (r *Run) failStep(step *stepPO, message string, cause error) error {
	step.Status, step.ErrorMessage, step.WakeAt = stepFailed, message, nil
	if err := r.save(step); err != nil {
		return err
	}
	return &StepError{Step: step.Name, Attempts: step.Attempts, Message: message, cause: cause}
}

// refund gives back an attempt that was interrupted rather than failed. Best effort: if it cannot
// be written the attempt stays counted.
func (r *Run) refund(step *stepPO) {
	step.Attempts--
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.ctx), 5*time.Second)
	defer cancel()
	now := r.engine.now()
	step.UpdatedAt = now
	_ = r.engine.store.saveStep(ctx, r.lease, step, now, now.Add(r.engine.lease)) //nolint:errcheck // best effort
}

// Sleep pauses the run for d without holding a worker: the advance ends with ErrSuspended, which
// the handler returns, and a delayed queue job continues the run after d. The wake-up time is
// recorded the first time the run reaches the sleep, so a restart or a deploy does not extend it.
func Sleep(run *Run, name string, d time.Duration) error {
	recorded, err := run.enter(name, kindSleep)
	if err != nil {
		return err
	}
	now := run.engine.now()
	if recorded == nil {
		step := run.newStep(name, kindSleep)
		wakeAt := now.Add(max(d, 0))
		step.WakeAt = &wakeAt
		if d <= 0 {
			step.Status = stepCompleted
			return run.save(step)
		}
		_, _, suspendErr := run.suspend(StatusSleeping, wakeAt, step, "")
		return suspendErr
	}
	if recorded.Status == stepCompleted {
		return nil
	}
	if recorded.WakeAt != nil && recorded.WakeAt.After(now) {
		_, _, suspendErr := run.suspend(StatusSleeping, *recorded.WakeAt, nil, "")
		return suspendErr
	}
	done := *recorded
	done.Status = stepCompleted
	return run.save(&done)
}

// Token is a single-value slot a run waits on until something outside the run fills it: an
// approval, a webhook callback, a payment confirmation.
type Token[T any] struct {
	id   string
	name string
}

// ID identifies the token to the outside party. It is a random UUID; hand it out in a callback
// URL or store it next to the pending approval, then pass it to Resume.
func (t Token[T]) ID() string { return t.id }

// NewToken creates a token the first time the run reaches it and returns the same token on every
// later advance. The deadline is fixed at creation: now plus timeout, which must be positive.
// Create the token, give its ID to the outside party in a later step, then call Wait.
func NewToken[T any](run *Run, name string, timeout time.Duration) (Token[T], error) {
	recorded, err := run.enter(name, kindWait)
	if err != nil {
		return Token[T]{}, err
	}
	if recorded != nil {
		return Token[T]{id: recorded.ID, name: name}, nil
	}
	if timeout <= 0 {
		return Token[T]{}, run.fail(fmt.Errorf("%w: token %q needs a positive timeout", ErrInvalidStep, name))
	}
	step := run.newStep(name, kindWait)
	deadline := run.engine.now().Add(timeout)
	step.WakeAt = &deadline
	if saveErr := run.save(step); saveErr != nil {
		return Token[T]{}, saveErr
	}
	return Token[T]{id: step.ID, name: name}, nil
}

// Wait returns the value passed to Resume. If it has not arrived, the advance ends with
// ErrSuspended, which the handler returns, and the run continues when Resume delivers the value
// or the deadline passes. After the deadline Wait returns ErrWaitTimedOut, which the handler may
// handle. A value delivered before the run reached Wait is returned at once.
func (t Token[T]) Wait(run *Run) (T, error) {
	var zero T
	if run.halt != nil {
		return zero, run.halt
	}
	step := run.steps[t.name]
	if step == nil || step.ID != t.id {
		return zero, run.fail(fmt.Errorf("%w: token %q does not belong to this run", ErrInvalidStep, t.name))
	}
	if err := run.ctx.Err(); err != nil {
		return zero, run.stop(outcomeAborted, err)
	}
	engine := run.engine
	if step.Status == stepPending {
		now := engine.now()
		if step.WakeAt != nil && !step.WakeAt.After(now) {
			current, err := engine.store.timeOutWait(run.ctx, run.lease, step.ID, now, now.Add(engine.lease))
			if err != nil {
				return zero, run.storeFailed(err)
			}
			step = current
		} else {
			wakeAt := now
			if step.WakeAt != nil {
				wakeAt = *step.WakeAt
			}
			// The record read at the start of the advance may be stale; the store checks the
			// token again under the run's row lock and hands it back if a value arrived.
			suspended, current, err := run.suspend(StatusWaiting, wakeAt, nil, step.ID)
			if suspended || err != nil {
				return zero, err
			}
			step = current
		}
		run.steps[t.name] = step
	}
	switch step.Status {
	case stepCompleted:
		var value T
		if err := run.decode(t.name, step.Result, &value); err != nil {
			return zero, err
		}
		return value, nil
	case stepTimedOut:
		return zero, fmt.Errorf("%w: %q", ErrWaitTimedOut, t.name)
	default:
		return zero, run.fail(fmt.Errorf("%w: token %q is in state %s", ErrInvalidStep, t.name, step.Status))
	}
}

// Resume delivers the value a token waits for. Inside database.RunInTransaction it follows that
// transaction: the value, and the job that wakes the run, exist only if it commits.
//
// It reports ResumeDelivered when the value was stored, ResumeNotFound when no token has this ID,
// and ResumeClosed when the token no longer accepts a value (already resumed, timed out, or its
// run finished). A webhook receiver can treat both delivered and closed as handled.
//
// T must be the type the workflow passed to NewToken; the value travels as JSON.
func Resume[T any](ctx context.Context, e *Engine, tokenID string, value T) (ResumeResult, error) {
	if e == nil {
		return ResumeNotFound, ErrUnavailable
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return ResumeNotFound, fmt.Errorf("encode token value: %w", err)
	}
	return e.store.resume(ctx, tokenID, encoded, e.now())
}
