package durable_test

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/fastagi/fastbuild/api/internal/capabilities/workflow/durable"
	"github.com/fastagi/fastbuild/api/internal/capabilities/workflow/durable/durabletest"
)

// ReportRequest is the input of the research workflow in the example.
type ReportRequest struct {
	Topic string `json:"topic"`
}

// Review is what the human reviewer sends back.
type Review struct {
	Approved bool   `json:"approved"`
	Note     string `json:"note"`
}

// researchReport is a multi-step AI task: draft with a model, ask a human, publish, follow up.
// Each call that has an effect is a step, so a crash or a deploy never repeats a finished one.
func researchReport(publish func(key, text string)) func(run *durable.Run, in ReportRequest) (string, error) {
	return func(run *durable.Run, in ReportRequest) (string, error) {
		draft, err := durable.Do(run, "draft", func(ctx context.Context) (string, error) {
			// A model call. A failure is retried with backoff while the run sleeps.
			return "Draft about " + in.Topic, nil
		}, durable.WithRetry(durable.RetryPolicy{MaxAttempts: 5, InitialBackoff: 2 * time.Second}))
		if err != nil {
			return "", err
		}

		// Wait up to three days for a reviewer. Nothing runs and nothing is held in memory.
		review, err := durable.NewToken[Review](run, "review", 72*time.Hour)
		if err != nil {
			return "", err
		}
		if _, err = durable.Do(run, "ask-reviewer", func(ctx context.Context) (string, error) {
			// Send review.ID() to the reviewer; the approval endpoint passes it to durable.Resume.
			return review.ID(), nil
		}); err != nil {
			return "", err
		}
		decision, err := review.Wait(run)
		if errors.Is(err, durable.ErrWaitTimedOut) {
			return "expired without review", nil
		}
		if err != nil {
			return "", err
		}
		if !decision.Approved {
			return "rejected: " + decision.Note, nil
		}

		if _, err = durable.Do(run, "publish", func(ctx context.Context) (bool, error) {
			// The key is the same on every attempt, so the publisher can drop a repeat.
			step, _ := durable.CurrentStep(ctx)
			publish(step.IdempotencyKey, draft)
			return true, nil
		}); err != nil {
			return "", err
		}

		// Follow up a week later.
		if err = durable.Sleep(run, "week-later", 7*24*time.Hour); err != nil {
			return "", err
		}
		return durable.Do(run, "follow-up", func(ctx context.Context) (string, error) {
			return "published and followed up", nil
		})
	}
}

// A workflow is tested without PostgreSQL: the in-memory engine runs what is due, and the test
// moves the clock instead of sleeping. Production code builds the engine once, registers the
// workflow at start-up, and calls Start inside its own database transaction.
func Example() {
	ctx := context.Background()
	clock := durabletest.NewClock(time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC))
	memory := durable.NewMemory(clock.Now)

	published := map[string]string{}
	reports := durable.Register(memory.Engine, "research-report", researchReport(func(key, text string) {
		published[key] = text
	}))

	runID, _ := reports.Start(ctx, ReportRequest{Topic: "durable workflows"})
	_, _ = memory.RunDue(ctx)
	detail, _ := memory.Get(ctx, runID)
	fmt.Println("after the first job:", detail.Status)

	// The reviewer approves the next day. The approval handler only knows the token ID.
	clock.Advance(24 * time.Hour)
	var tokenID string
	for _, step := range detail.Steps {
		if step.Name == "review" {
			tokenID = step.TokenID
		}
	}
	delivered, _ := durable.Resume(ctx, memory.Engine, tokenID, Review{Approved: true})
	fmt.Println("resume:", delivered)
	_, _ = memory.RunDue(ctx)
	detail, _ = memory.Get(ctx, runID)
	fmt.Println("after approval:", detail.Status, "- published:", len(published))

	clock.Advance(7 * 24 * time.Hour)
	_, _ = memory.RunDue(ctx)
	out, status, _ := reports.Result(ctx, runID)
	fmt.Println("a week later:", status, "-", out)

	// Output:
	// after the first job: waiting
	// resume: delivered
	// after approval: sleeping - published: 1
	// a week later: completed - published and followed up
}
