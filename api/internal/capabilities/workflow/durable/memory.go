package durable

import (
	"context"
	"sort"
	"sync"
	"time"
)

// Memory is an engine that keeps everything in process memory, for unit tests of code that
// starts workflows. It has the engine's full behavior except durability and database
// transactions: a Start or Resume applies at once, also inside a transaction.
//
// Nothing runs in the background. RunDue advances the runs that are due on the engine's clock,
// so a test moves a controllable clock and calls RunDue instead of sleeping. The durabletest
// package wraps this with such a clock.
type Memory struct {
	*Engine
	wakes *memoryWaker
}

// NewMemory builds an in-memory engine. A nil clock means the system clock.
func NewMemory(clock func() time.Time) *Memory {
	engine := newEngine(clock, nil)
	wakes := &memoryWaker{clock: engine.now}
	engine.store = newMemoryStore(wakes)
	return &Memory{Engine: engine, wakes: wakes}
}

// RunDue advances every run that is due, repeating until none is, and returns how many advances
// it made. It returns the first error an advance reports.
func (m *Memory) RunDue(ctx context.Context) (int, error) {
	advanced := 0
	for {
		due := m.wakes.takeDue()
		if len(due) == 0 {
			return advanced, nil
		}
		for _, runID := range due {
			advanced++
			if err := m.Advance(ctx, runID); err != nil {
				return advanced, err
			}
		}
	}
}

// Pending returns how many wake-ups are scheduled, due or not.
func (m *Memory) Pending() int {
	m.wakes.mu.Lock()
	defer m.wakes.mu.Unlock()
	return len(m.wakes.pending)
}

type memoryWake struct {
	runID string
	at    time.Time
	order int
}

type memoryWaker struct {
	mu      sync.Mutex
	clock   func() time.Time
	pending []memoryWake
	order   int
}

func (w *memoryWaker) wake(_ context.Context, _, runID string, delay time.Duration) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.order++
	w.pending = append(w.pending, memoryWake{runID: runID, at: w.clock().Add(max(delay, 0)), order: w.order})
	return nil
}

func (w *memoryWaker) takeDue() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	now := w.clock()
	var due []memoryWake
	kept := w.pending[:0]
	for _, wake := range w.pending {
		if wake.at.After(now) {
			kept = append(kept, wake)
		} else {
			due = append(due, wake)
		}
	}
	w.pending = kept
	sort.Slice(due, func(i, j int) bool {
		if !due[i].at.Equal(due[j].at) {
			return due[i].at.Before(due[j].at)
		}
		return due[i].order < due[j].order
	})
	ids := make([]string, len(due))
	for index, wake := range due {
		ids[index] = wake.runID
	}
	return ids
}
