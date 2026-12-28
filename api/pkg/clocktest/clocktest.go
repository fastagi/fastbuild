// Package clocktest provides a clock that a test moves by hand. Every time seam in the API takes
// a func() time.Time, so a test passes clock.Now and advances the clock instead of sleeping.
//
// This package is test support: production code must not import it.
package clocktest

import (
	"sync"
	"time"
)

// Epoch is where a clock made with New starts.
var Epoch = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// Clock is a manually advanced clock. It is safe for concurrent use.
type Clock struct {
	mu  sync.Mutex
	now time.Time
}

// New returns a clock that starts at Epoch.
func New() *Clock { return NewAt(Epoch) }

// NewAt returns a clock that starts at the given time.
func NewAt(start time.Time) *Clock { return &Clock{now: start} }

// Now returns the current time of the clock. Pass the method value to a time seam:
//
//	store.SetClock(clock.Now)
func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Advance moves the clock by d and returns the new time. A negative d moves it backward.
func (c *Clock) Advance(d time.Duration) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	return c.now
}

// Set moves the clock to an absolute time.
func (c *Clock) Set(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = now
}
