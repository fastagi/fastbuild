package ai

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

const (
	// MaxFallbacks bounds how many fallbacks one request may have.
	MaxFallbacks = 3

	// maxRetryAfterWait is the longest Retry-After a call waits for itself.
	maxRetryAfterWait  = 10 * time.Second
	maxFailoverTimeout = 2 * maxRequestTimeout
)

var (
	// ErrInvalidFallback reports a fallback that could never answer: an invalid or unregistered
	// provider or model, a repeated target, or more than MaxFallbacks. Nothing was sent.
	ErrInvalidFallback = errors.New("ai: fallback is invalid")
	// ErrProviderUnreachable reports a connection that could not be made or that broke before the
	// answer arrived. An adapter outside this package wraps it so that such a failure can fail over.
	ErrProviderUnreachable = errors.New("ai: provider could not be reached")
)

// Target is a provider and one of its models.
type Target struct {
	Provider string
	Model    string
}

// AttemptOutcome says how one attempt ended. The set is closed, so it is safe as a metric label.
type AttemptOutcome string

const (
	AttemptAnswered    AttemptOutcome = "answered"
	AttemptUnreachable AttemptOutcome = "unreachable"
	AttemptTimeout     AttemptOutcome = "timeout"
	AttemptRateLimited AttemptOutcome = "rate_limited"
	AttemptUnavailable AttemptOutcome = "unavailable"
	// AttemptSkipped means the provider was not called, because its circuit was open.
	AttemptSkipped AttemptOutcome = "circuit_open"
	// AttemptFailed is a failure another provider is not asked to repair, such as an invalid request.
	AttemptFailed AttemptOutcome = "failed"
	// AttemptEnded means the caller canceled or its deadline passed.
	AttemptEnded AttemptOutcome = "caller_ended"
)

// Attempt describes one target a call with fallbacks tried or skipped.
type Attempt struct {
	Provider string
	Model    string // as requested; the response's Model is the provider's own name for it
	Outcome  AttemptOutcome
	// StatusCode is the HTTP status of a rejected request, or zero.
	StatusCode int
	// Duration is the time until the answer or failure; for a stream, until its first output.
	Duration time.Duration
}

// FailoverError reports a call that failed after it tried or skipped more than one target. It
// unwraps to the last failure, so errors.Is and errors.As work as without fallbacks.
type FailoverError struct {
	Attempts []Attempt
	Err      error
}

func (e *FailoverError) Error() string {
	return fmt.Sprintf("%v (after %d attempts)", e.Err, len(e.Attempts))
}

func (e *FailoverError) Unwrap() error { return e.Err }

// SetClock replaces the clock of the circuit breaker, for tests. Call it before the manager serves
// requests.
func (m *Manager) SetClock(now func() time.Time) { m.circuits.now = now }

// failover runs one call over its targets. It is used only when a request has fallbacks.
type failover struct {
	manager   *Manager
	caller    context.Context // the caller's own context
	ctx       context.Context // caller plus the limit on the whole call
	operation string
	targets   []Target // the requested target first
	next      int
	attempts  []Attempt
	err       error // of the last attempt that was made

	retry   Target // the target whose Retry-After ends first
	retryAt time.Time
	retried bool
}

// newFailover returns nil when the request has no fallbacks. usable checks that a provider can
// serve the operation, so a fallback that never could is reported now and not during an outage.
func (m *Manager) newFailover(ctx context.Context, operation string, primary Target, requested []Target, usable func(Provider) error) (*failover, context.CancelFunc, error) {
	if requested == nil && primary == (Target{Provider: m.defaultProvider, Model: m.defaultModel}) {
		requested = m.fallbacks
	}
	if len(requested) == 0 {
		return nil, nil, nil
	}
	if len(requested) > MaxFallbacks {
		return nil, nil, fmt.Errorf("%w: more than %d", ErrInvalidFallback, MaxFallbacks)
	}
	targets := []Target{primary}
	for _, fallback := range requested {
		target := Target{Provider: normalizeProvider(fallback.Provider), Model: strings.TrimSpace(fallback.Model)}
		if !validOpaqueName(target.Provider, maxProviderNameBytes) || !validOpaqueName(target.Model, maxModelNameBytes) {
			return nil, nil, fmt.Errorf("%w: a provider and a model are required", ErrInvalidFallback)
		}
		if slices.Contains(targets, target) {
			return nil, nil, fmt.Errorf("%w: %s is listed twice for one model", ErrInvalidFallback, target.Provider)
		}
		provider, ok := m.providers[target.Provider]
		if !ok {
			return nil, nil, fmt.Errorf("%w: %w: %s", ErrInvalidFallback, ErrProviderNotConfigured, target.Provider)
		}
		if err := usable(provider); err != nil {
			return nil, nil, fmt.Errorf("%w: %w", ErrInvalidFallback, err)
		}
		targets = append(targets, target)
	}
	limited, cancel := context.WithTimeout(ctx, m.failoverTimeout)
	return &failover{manager: m, caller: ctx, ctx: limited, operation: operation, targets: targets}, cancel, nil
}

// runFailover calls targets until one answers or no other may be tried.
func runFailover[T any](f *failover, call func(ctx context.Context, target Target) (T, error)) (T, error) {
	var zero T
	for {
		target, ok := f.advance()
		if !ok {
			return zero, f.failure()
		}
		started := time.Now()
		out, err := call(f.ctx, target)
		if err == nil {
			f.settle(target, started, nil)
			return out, nil
		}
		if !f.settle(target, started, err) {
			return zero, f.failure()
		}
	}
}

// advance picks the next target. A target whose circuit is open is skipped while another remains.
// Once every target has failed, one is tried again if its Retry-After ends within the caller's
// deadline. That happens once per call, and never for a caller without a deadline.
func (f *failover) advance() (Target, bool) {
	if f.ctx.Err() != nil {
		return Target{}, false
	}
	for f.next < len(f.targets) {
		target := f.targets[f.next]
		f.next++
		if f.manager.circuits.allow(target.Provider) {
			f.announce(target)
			return target, true
		}
		f.attempts = append(f.attempts, Attempt{Provider: target.Provider, Model: target.Model, Outcome: AttemptSkipped})
	}
	if f.err == nil {
		// Every circuit is open. One attempt at the provider due first is better than none.
		target := f.manager.circuits.soonest(f.targets)
		f.announce(target)
		return target, true
	}
	if !f.waitForRetry() {
		return Target{}, false
	}
	f.announce(f.retry)
	return f.retry, true
}

func (f *failover) waitForRetry() bool {
	if f.retried || f.retryAt.IsZero() {
		return false
	}
	if _, bounded := f.caller.Deadline(); !bounded {
		return false
	}
	if deadline, ok := f.ctx.Deadline(); ok && !f.retryAt.Before(deadline) {
		return false
	}
	f.retried = true
	timer := time.NewTimer(time.Until(f.retryAt))
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-f.ctx.Done():
		return false
	}
}

// settle records how an attempt ended and reports whether another target may be tried.
func (f *failover) settle(target Target, started time.Time, err error) bool {
	attempt := Attempt{Provider: target.Provider, Model: target.Model, Outcome: AttemptAnswered, Duration: time.Since(started)}
	if err == nil {
		f.attempts = append(f.attempts, attempt)
		f.manager.circuits.succeeded(target.Provider)
		return false
	}
	f.err = err
	attempt.Outcome = classifyFailure(f.caller, err)
	var providerErr *ProviderError
	if errors.As(err, &providerErr) {
		attempt.StatusCode = providerErr.StatusCode
		if at := time.Now().Add(providerErr.RetryAfter); providerErr.RetryAfter > 0 && providerErr.RetryAfter <= maxRetryAfterWait &&
			(f.retryAt.IsZero() || at.Before(f.retryAt)) {
			f.retry, f.retryAt = target, at
		}
	}
	f.attempts = append(f.attempts, attempt)

	switch attempt.Outcome {
	case AttemptUnreachable, AttemptTimeout, AttemptUnavailable:
		f.manager.circuits.failed(target.Provider)
		return true
	case AttemptRateLimited:
		// The provider is up, and its limits are per model, so this says nothing about its circuit.
		return true
	case AttemptAnswered, AttemptSkipped, AttemptFailed, AttemptEnded:
	}
	return false
}

// classifyFailure decides from the error alone whether it is temporary. A failure that arrives once
// the caller's context has ended is the caller's, whatever the error says.
func classifyFailure(caller context.Context, err error) AttemptOutcome {
	if deadline, ok := caller.Deadline(); caller.Err() != nil || errors.Is(err, context.Canceled) || ok && !time.Now().Before(deadline) {
		return AttemptEnded
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return AttemptTimeout
	}
	var providerErr *ProviderError
	if errors.As(err, &providerErr) {
		switch status := providerErr.StatusCode; {
		case status == http.StatusRequestTimeout:
			return AttemptTimeout
		case status == http.StatusTooManyRequests:
			return AttemptRateLimited
		case status >= http.StatusInternalServerError, status == 0 && providerErr.Retryable:
			return AttemptUnavailable
		}
		return AttemptFailed
	}
	if errors.Is(err, ErrProviderUnreachable) {
		return AttemptUnreachable
	}
	return AttemptFailed
}

// failure is what the caller receives when no target answered.
func (f *failover) failure() error {
	err := f.err
	if ended := f.ctx.Err(); ended != nil && (err == nil || f.caller.Err() != nil && !errors.Is(err, ended)) {
		err = providerRequestError(ended)
	}
	if len(f.attempts) < 2 {
		return err
	}
	return &FailoverError{Attempts: slices.Clone(f.attempts), Err: err}
}

// announce logs and traces the move to another target. It carries no request or response content.
// The span event has only bounded values; the model names are in the log alone.
func (f *failover) announce(to Target) {
	if len(f.attempts) == 0 {
		return
	}
	from := f.attempts[len(f.attempts)-1]
	slog.WarnContext(f.ctx, "ai.failover",
		"operation", f.operation, "attempt", len(f.attempts)+1, "reason", string(from.Outcome), "status_code", from.StatusCode,
		"from_provider", from.Provider, "from_model", from.Model, "to_provider", to.Provider, "to_model", to.Model)
	trace.SpanFromContext(f.ctx).AddEvent("ai.failover", trace.WithAttributes(
		attribute.String("ai.operation", f.operation),
		attribute.String("ai.failover.reason", string(from.Outcome)),
		attribute.String("ai.failover.from_provider", from.Provider),
		attribute.String("ai.failover.to_provider", to.Provider),
	))
}

// connectionError wraps a failed exchange. A blocked redirect and an untrusted certificate are
// configuration or security problems, not an outage, so they do not count as unreachable.
func connectionError(cause error) error {
	var untrusted *tls.CertificateVerificationError
	if errors.Is(cause, ErrProviderRequestFailed) || errors.As(cause, &untrusted) {
		return providerRequestError(cause)
	}
	if isTimeout(cause) {
		return providerRequestError(fmt.Errorf("%w: %w", context.DeadlineExceeded, cause))
	}
	return providerRequestError(fmt.Errorf("%w: %w", ErrProviderUnreachable, cause))
}

func isTimeout(err error) bool {
	var timeout interface{ Timeout() bool }
	return errors.As(err, &timeout) && timeout.Timeout()
}
