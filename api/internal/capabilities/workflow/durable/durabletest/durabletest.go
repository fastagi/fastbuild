// Package durabletest gives unit tests an in-memory workflow engine with a clock they control,
// so code that starts durable workflows can be tested without PostgreSQL and without sleeping.
package durabletest

import (
	"context"
	"testing"
	"time"

	"github.com/fastagi/fastbuild/api/internal/capabilities/workflow/durable"
	"github.com/fastagi/fastbuild/api/pkg/clocktest"
)

// Clock is the shared manually advanced test clock.
type Clock = clocktest.Clock

// NewClock starts a clock at the given time.
func NewClock(start time.Time) *Clock { return clocktest.NewAt(start) }

// Harness is an in-memory engine and its clock. Pass Engine to the code under test.
type Harness struct {
	tb     testing.TB
	Engine *durable.Engine
	Clock  *Clock
	memory *durable.Memory
}

// New builds a harness whose clock starts at a fixed instant.
func New(tb testing.TB) *Harness {
	tb.Helper()
	clock := clocktest.New()
	memory := durable.NewMemory(clock.Now)
	return &Harness{tb: tb, Engine: memory.Engine, Clock: clock, memory: memory}
}

// RunDue advances every run that is due now and fails the test if an advance reports an error.
// It returns how many advances ran.
func (h *Harness) RunDue() int {
	h.tb.Helper()
	advanced, err := h.memory.RunDue(context.Background())
	if err != nil {
		h.tb.Fatalf("advance workflow runs: %v", err)
	}
	return advanced
}

// AdvanceTime moves the clock forward and then runs everything that became due.
func (h *Harness) AdvanceTime(d time.Duration) int {
	h.tb.Helper()
	h.Clock.Advance(d)
	return h.RunDue()
}

// Status returns the status of a run and fails the test if the run does not exist.
func (h *Harness) Status(runID string) durable.Status {
	h.tb.Helper()
	detail, err := h.Engine.Get(context.Background(), runID)
	if err != nil {
		h.tb.Fatalf("get workflow run %s: %v", runID, err)
	}
	return detail.Status
}
