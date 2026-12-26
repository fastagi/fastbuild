// Package lock provides named, leased, single-holder locks that work across processes.
//
// A lock is a lease: it has an owner, an expiry, and a fencing token. The holder must finish, or
// renew, before the lease expires; after that another holder may take the lock. Protected writes
// that must never be applied by a stale holder should carry the fencing token and reject a token
// lower than the last one they saw.
package lock

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"time"
)

const (
	// MaxNameLength bounds a lock name.
	MaxNameLength = 200
	// MinTTL is the shortest lease a caller may request.
	MinTTL = 100 * time.Millisecond
	// MaxTTL is the longest lease a caller may request. A longer critical section renews instead.
	MaxTTL = 24 * time.Hour

	defaultPollInterval = 100 * time.Millisecond
	releaseTimeout      = 5 * time.Second
	renewalsPerTTL      = 3
)

var (
	// ErrInvalidName reports an empty or oversized lock name.
	ErrInvalidName = errors.New("lock: name must be 1 to 200 bytes")
	// ErrInvalidTTL reports a lease outside MinTTL..MaxTTL.
	ErrInvalidTTL = errors.New("lock: ttl is out of range")
	// ErrNotAcquired reports that Acquire gave up waiting for another holder.
	ErrNotAcquired = errors.New("lock: not acquired before the wait ended")
	// ErrLost reports that the lease expired or was taken by another holder.
	ErrLost = errors.New("lock: lease lost")
)

// Lease is the state a store returns for a held lock.
type Lease struct {
	// Token is the fencing token. It grows every time the lock changes holder.
	Token int64
	// ExpiresAt is when the lease ends on the store's clock.
	ExpiresAt time.Time
}

// Store is the persistence seam behind Manager. Every method is one atomic decision.
type Store interface {
	// Acquire takes the lock for owner when it is free or its lease has expired.
	Acquire(ctx context.Context, name, owner string, ttl time.Duration) (Lease, bool, error)
	// Renew extends a lease the owner still holds. It returns ErrLost otherwise.
	Renew(ctx context.Context, name, owner string, ttl time.Duration) (Lease, error)
	// Release frees the lock when owner still holds it and reports whether it did.
	Release(ctx context.Context, name, owner string) (bool, error)
}

// Manager acquires locks from one store.
type Manager struct {
	store Store
	poll  time.Duration
}

// Option configures a Manager.
type Option func(*Manager)

// WithPollInterval sets how often Acquire retries while another holder owns the lock.
func WithPollInterval(interval time.Duration) Option {
	return func(m *Manager) {
		if interval > 0 {
			m.poll = interval
		}
	}
}

// NewManager creates a Manager over store.
func NewManager(store Store, options ...Option) *Manager {
	manager := &Manager{store: store, poll: defaultPollInterval}
	for _, option := range options {
		option(manager)
	}
	return manager
}

// Held is one acquired lease. It is safe for concurrent use.
type Held struct {
	manager *Manager
	name    string
	owner   string
	ttl     time.Duration

	mu    sync.Mutex
	lease Lease
	// heldUntil is a local-clock bound on the lease: the time the last successful acquire or
	// renew was sent, plus the TTL. The store's expiry is never earlier than this.
	heldUntil time.Time
}

// Name returns the lock name.
func (h *Held) Name() string { return h.name }

// Token returns the fencing token of this lease.
func (h *Held) Token() int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.lease.Token
}

// ExpiresAt returns when the lease ends on the store's clock.
func (h *Held) ExpiresAt() time.Time {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.lease.ExpiresAt
}

// Renew extends the lease by its original TTL. It returns ErrLost when the lease already expired
// or another holder took the lock; the caller must then stop the protected work.
func (h *Held) Renew(ctx context.Context) error {
	sent := time.Now()
	lease, err := h.manager.store.Renew(ctx, h.name, h.owner, h.ttl)
	if err != nil {
		return err
	}
	h.mu.Lock()
	h.lease = lease
	h.heldUntil = sent.Add(h.ttl)
	h.mu.Unlock()
	return nil
}

func (h *Held) localDeadline() time.Time {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.heldUntil
}

// Release frees the lock. It still runs when ctx is already canceled, so a stopped caller does
// not leave the lock held until its lease expires. Releasing a lost lease is not an error.
func (h *Held) Release(ctx context.Context) error {
	releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), releaseTimeout)
	defer cancel()
	_, err := h.manager.store.Release(releaseCtx, h.name, h.owner)
	return err
}

// TryAcquire takes the lock when it is free and reports whether it did.
func (m *Manager) TryAcquire(ctx context.Context, name string, ttl time.Duration) (*Held, bool, error) {
	if err := m.validate(name, ttl); err != nil {
		return nil, false, err
	}
	owner, err := newOwner()
	if err != nil {
		return nil, false, err
	}
	return m.tryAcquire(ctx, name, owner, ttl)
}

// Acquire waits up to wait for the lock. It returns ErrNotAcquired when the wait ends first.
func (m *Manager) Acquire(ctx context.Context, name string, ttl, wait time.Duration) (*Held, error) {
	if err := m.validate(name, ttl); err != nil {
		return nil, err
	}
	owner, err := newOwner()
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(wait)
	timer := time.NewTimer(m.poll)
	defer timer.Stop()
	for {
		held, ok, err := m.tryAcquire(ctx, name, owner, ttl)
		if err != nil {
			return nil, err
		}
		if ok {
			return held, nil
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil, ErrNotAcquired
		}
		timer.Reset(min(m.poll, remaining))
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

// TryRun runs fn while holding the lock and reports false without running fn when another holder
// owns it. The lease is renewed in the background until fn returns. When the lease is lost, the
// context passed to fn is canceled with ErrLost as its cause and TryRun returns ErrLost unless fn
// reported its own error.
func (m *Manager) TryRun(
	ctx context.Context,
	name string,
	ttl time.Duration,
	fn func(ctx context.Context, held *Held) error,
) (bool, error) {
	held, ok, err := m.TryAcquire(ctx, name, ttl)
	if err != nil || !ok {
		return false, err
	}
	return true, m.runHeld(ctx, held, fn)
}

func (m *Manager) runHeld(ctx context.Context, held *Held, fn func(context.Context, *Held) error) (err error) {
	runCtx, cancel := context.WithCancelCause(ctx)
	renewerDone := make(chan struct{})
	// The renewer stops when runHeld cancels runCtx, which the deferred function always does.
	go func() {
		defer close(renewerDone)
		held.keepAlive(runCtx, cancel)
	}()
	defer func() {
		cancel(nil)
		<-renewerDone
		releaseErr := held.Release(ctx)
		if err == nil && errors.Is(context.Cause(runCtx), ErrLost) {
			err = ErrLost
		}
		if err == nil && releaseErr != nil {
			err = fmt.Errorf("release lock %q: %w", held.name, releaseErr)
		}
	}()
	return fn(runCtx, held)
}

// keepAlive renews the lease until ctx ends. It cancels with ErrLost when the store reports the
// lease gone, and no later than the moment the lease can have expired: a renewal that is still
// failing or hanging when the local deadline passes does not keep the work running.
func (h *Held) keepAlive(ctx context.Context, cancel context.CancelCauseFunc) {
	interval := h.ttl / renewalsPerTTL
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		expiry := time.NewTimer(time.Until(h.localDeadline()))
		select {
		case <-ctx.Done():
			expiry.Stop()
			return
		case <-expiry.C:
			cancel(ErrLost)
			return
		case <-ticker.C:
			expiry.Stop()
		}
		renewCtx, stop := context.WithDeadline(ctx, h.localDeadline())
		err := h.Renew(renewCtx)
		stop()
		if errors.Is(err, ErrLost) || (err != nil && !time.Now().Before(h.localDeadline())) {
			cancel(ErrLost)
			return
		}
	}
}

func (m *Manager) tryAcquire(ctx context.Context, name, owner string, ttl time.Duration) (*Held, bool, error) {
	sent := time.Now()
	lease, ok, err := m.store.Acquire(ctx, name, owner, ttl)
	if err != nil || !ok {
		return nil, false, err
	}
	return &Held{manager: m, name: name, owner: owner, ttl: ttl, lease: lease, heldUntil: sent.Add(ttl)}, true, nil
}

func (m *Manager) validate(name string, ttl time.Duration) error {
	if m == nil || m.store == nil {
		return errors.New("lock: manager has no store")
	}
	if name == "" || len(name) > MaxNameLength {
		return ErrInvalidName
	}
	if ttl < MinTTL || ttl > MaxTTL {
		return ErrInvalidTTL
	}
	return nil
}

func newOwner() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("lock: generate owner: %w", err)
	}
	return hex.EncodeToString(raw[:]), nil
}
