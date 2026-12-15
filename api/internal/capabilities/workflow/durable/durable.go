// Package durable runs multi-step workflows that survive restarts, deploys, long sleeps, and waits
// for outside events, on top of the workflow queue.
//
// A workflow is an ordinary function made of named steps. Every advance of a run is one queue
// job: the worker calls the function from the top, a step that already has a recorded result
// returns it without running, the first step without a result runs and is checkpointed, and the
// function continues. When the run must wait (Sleep, Token.Wait, a retry backoff) the job ends
// and a later job calls the function from the top again, so nothing stays in memory while a run
// waits. See docs/DURABLE_WORKFLOWS.md.
package durable

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Status is the lifecycle state of a run.
type Status string

// Run statuses. Completed, failed, and canceled are terminal.
const (
	StatusPending   Status = "pending"
	StatusRunning   Status = "running"
	StatusSleeping  Status = "sleeping"
	StatusWaiting   Status = "waiting"
	StatusCompleted Status = "completed"
	StatusFailed    Status = "failed"
	StatusCanceled  Status = "canceled"
)

// Terminal reports whether no further advance can change the run.
func (s Status) Terminal() bool {
	return s == StatusCompleted || s == StatusFailed || s == StatusCanceled
}

func validStatus(s Status) bool {
	switch s {
	case StatusPending, StatusRunning, StatusSleeping, StatusWaiting, StatusCompleted, StatusFailed, StatusCanceled:
		return true
	}
	return false
}

// Step kinds and statuses as stored.
const (
	kindStep  = "step"
	kindSleep = "sleep"
	kindWait  = "wait"

	stepPending   = "pending"
	stepCompleted = "completed"
	stepFailed    = "failed"
	stepTimedOut  = "timed_out"
)

const (
	maxNameLength    = 128
	maxErrorLength   = 2000
	maxListLimit     = 200
	maxPruneBatch    = 10000
	maxRecoverLimit  = 500
	defaultLease     = 2 * time.Minute
	defaultBudget    = 30 * time.Second
	defaultGrace     = 2 * time.Minute
	defaultQueueName = "default"
)

var (
	// ErrSuspended is returned by Do, Sleep, and Token.Wait when the current advance has to end:
	// the run was put to sleep, is waiting for a token, yielded, or lost its lease. The handler
	// must return it. The engine has already recorded what happens next, so the handler's own
	// return value is ignored after a suspension.
	ErrSuspended = errors.New("durable: run suspended")
	// ErrWaitTimedOut is returned by Token.Wait when no value arrived before the deadline.
	ErrWaitTimedOut = errors.New("durable: token wait timed out")
	// ErrDuplicateStep fails a run whose handler used one step name twice.
	ErrDuplicateStep = errors.New("durable: duplicate step name")
	// ErrInvalidStep fails a run whose handler used an empty or oversized step name or an invalid
	// argument.
	ErrInvalidStep = errors.New("durable: invalid step")
	// ErrStepKindChanged fails a run whose handler reuses a recorded name for another kind of step.
	ErrStepKindChanged = errors.New("durable: step was recorded with a different kind")
	// ErrResultDecode fails a run whose stored input, step result, or token value no longer decodes
	// into the type the current code expects.
	ErrResultDecode = errors.New("durable: stored value does not decode into the current type")
	// ErrWorkflowNotRegistered reports a workflow name this process does not know.
	ErrWorkflowNotRegistered = errors.New("durable: workflow is not registered")
	// ErrRunNotFound reports an unknown run ID.
	ErrRunNotFound = errors.New("durable: run not found")
	// ErrRunFinished reports an operation on a run that is already completed, failed, or canceled.
	ErrRunFinished = errors.New("durable: run already finished")
	// ErrRunNotRetryable reports a retry of a run that is not failed.
	ErrRunNotRetryable = errors.New("durable: run is not failed")
	// ErrLeaseLost reports that another worker took over the run. The stale advance writes nothing.
	ErrLeaseLost = errors.New("durable: run lease was lost")
	// ErrUnavailable reports an engine without a database.
	ErrUnavailable = errors.New("durable: workflow engine is unavailable")

	// errRunCanceled ends an advance whose run was canceled while it ran.
	errRunCanceled = errors.New("durable: run canceled")
)

// StepError is returned by Do when a step failed for good: it returned a Fatal error or used up
// its attempts. The handler may handle it (and run compensating steps) or return it, which fails
// the run. A later advance returns an equal StepError from the recorded failure; the original
// error value is only available in the advance that observed it.
type StepError struct {
	Step     string
	Attempts int
	Message  string
	cause    error
}

func (e *StepError) Error() string {
	return fmt.Sprintf("step %q failed after %d attempt(s): %s", e.Step, e.Attempts, e.Message)
}

// Unwrap returns the original error in the advance that observed it, and nil afterwards.
func (e *StepError) Unwrap() error { return e.cause }

type fatalError struct{ err error }

func (e *fatalError) Error() string { return e.err.Error() }
func (e *fatalError) Unwrap() error { return e.err }

// Fatal marks a step error as not worth retrying. Do records the step as failed at once.
func Fatal(err error) error {
	if err == nil {
		return nil
	}
	return &fatalError{err: err}
}

func isFatal(err error) bool {
	var fatal *fatalError
	return errors.As(err, &fatal)
}

// RetryPolicy bounds the attempts of one step. Attempts are counted when they start, so an
// attempt cut short by a crash counts too.
type RetryPolicy struct {
	// MaxAttempts is the total number of attempts. Values below 1 mean the default of 3.
	MaxAttempts int
	// InitialBackoff is the wait before the second attempt. Zero retries in the same advance.
	InitialBackoff time.Duration
	// MaxBackoff caps the wait. Zero means 5 minutes.
	MaxBackoff time.Duration
	// Multiplier grows the wait after each attempt. Values below 1 mean 2.
	Multiplier float64
}

// DefaultRetryPolicy is three attempts, waiting 1s and then 2s.
func DefaultRetryPolicy() RetryPolicy {
	return RetryPolicy{MaxAttempts: 3, InitialBackoff: time.Second, MaxBackoff: 5 * time.Minute, Multiplier: 2}
}

func (p RetryPolicy) normalize() RetryPolicy {
	if p.MaxAttempts < 1 {
		p.MaxAttempts = 3
	}
	if p.InitialBackoff < 0 {
		p.InitialBackoff = 0
	}
	if p.MaxBackoff <= 0 {
		p.MaxBackoff = 5 * time.Minute
	}
	if p.Multiplier < 1 {
		p.Multiplier = 2
	}
	return p
}

// backoff returns the wait after the given number of failed attempts.
func (p RetryPolicy) backoff(failedAttempts int) time.Duration {
	delay := float64(p.InitialBackoff)
	for i := 1; i < failedAttempts; i++ {
		delay *= p.Multiplier
		if delay >= float64(p.MaxBackoff) {
			return p.MaxBackoff
		}
	}
	if delay > float64(p.MaxBackoff) {
		return p.MaxBackoff
	}
	return time.Duration(delay)
}

// StepOption configures one Do call.
type StepOption func(*stepConfig)

type stepConfig struct {
	retry RetryPolicy
}

// WithRetry replaces the default retry policy of a step.
func WithRetry(policy RetryPolicy) StepOption {
	return func(cfg *stepConfig) { cfg.retry = policy }
}

// StepInfo describes the step attempt a step function is running in.
type StepInfo struct {
	RunID string
	Name  string
	// Attempt starts at 1.
	Attempt int
	// IdempotencyKey is the same for every attempt of this step in this run. Pass it to the
	// system the step calls, so a repeated attempt after a crash does not repeat the effect.
	IdempotencyKey string
}

type stepInfoKey struct{}

// CurrentStep returns the step attempt ctx belongs to. It reports false outside a step function.
func CurrentStep(ctx context.Context) (StepInfo, bool) {
	if ctx == nil {
		return StepInfo{}, false
	}
	info, ok := ctx.Value(stepInfoKey{}).(StepInfo)
	return info, ok
}

// ResumeResult reports what Resume did with a token.
type ResumeResult int

const (
	// ResumeNotFound means no token has this ID.
	ResumeNotFound ResumeResult = iota
	// ResumeDelivered means the value was stored and the run will continue with it.
	ResumeDelivered
	// ResumeClosed means the token exists but no longer accepts a value: it was already resumed,
	// it timed out, or its run finished. The first delivered value stays.
	ResumeClosed
)

func (r ResumeResult) String() string {
	switch r {
	case ResumeDelivered:
		return "delivered"
	case ResumeClosed:
		return "closed"
	default:
		return "not_found"
	}
}

// StartOption configures Start and StartOnce.
type StartOption func(*startConfig)

type startConfig struct {
	queue string
}

// OnQueue runs the workflow's jobs on a named queue instead of the engine's default queue.
func OnQueue(name string) StartOption {
	return func(cfg *startConfig) { cfg.queue = name }
}

// RunSummary is the operator view of a run. It never carries the input or the output.
type RunSummary struct {
	ID              string
	Workflow        string
	Queue           string
	Status          Status
	FailedStep      string
	Error           string
	Advances        int64
	WakeAt          *time.Time
	CancelRequested bool
	CreatedAt       time.Time
	UpdatedAt       time.Time
	FinishedAt      *time.Time
}

// StepSummary is the operator view of one step. It never carries the result.
type StepSummary struct {
	Name     string
	Kind     string
	Status   string
	Attempts int
	Error    string
	// WakeAt is the earliest next attempt of a step, the end of a sleep, or the deadline of a wait.
	WakeAt *time.Time
	// TokenID is set for wait steps.
	TokenID   string
	UpdatedAt time.Time
}

// RunDetail is a run with its steps in creation order.
type RunDetail struct {
	RunSummary
	Steps []StepSummary
}

// ListFilter narrows List. Empty fields match everything.
type ListFilter struct {
	Workflow string
	Status   Status
	// Limit is between 1 and 200; zero means 50.
	Limit int
}

func truncateError(message string) string {
	if len(message) <= maxErrorLength {
		return message
	}
	cut := maxErrorLength
	// Do not split a multi-byte character.
	for cut > 0 && message[cut]&0xC0 == 0x80 {
		cut--
	}
	return message[:cut]
}
