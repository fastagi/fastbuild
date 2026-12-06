package durable_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/internal/capabilities/workflow/durable"
	"github.com/fastagi/fastbuild/api/internal/capabilities/workflow/durable/durabletest"
)

func TestMemoryRunsStepsSleepsAndWaitsWithoutPostgres(t *testing.T) {
	h := durabletest.New(t)
	ctx := context.Background()
	calls := map[string]int{}
	wf := durable.Register(h.Engine, "onboarding", func(run *durable.Run, user string) (string, error) {
		if _, err := durable.Do(run, "welcome", func(context.Context) (bool, error) {
			calls["welcome"]++
			return true, nil
		}); err != nil {
			return "", err
		}
		if err := durable.Sleep(run, "day-one", 24*time.Hour); err != nil {
			return "", err
		}
		token, err := durable.NewToken[string](run, "confirm-email", 48*time.Hour)
		if err != nil {
			return "", err
		}
		code, err := token.Wait(run)
		if errors.Is(err, durable.ErrWaitTimedOut) {
			return user + " never confirmed", nil
		}
		if err != nil {
			return "", err
		}
		return user + " confirmed with " + code, nil
	})

	confirmed, err := wf.Start(ctx, "ada")
	require.NoError(t, err)
	silent, err := wf.Start(ctx, "bob")
	require.NoError(t, err)
	require.Equal(t, 2, h.RunDue())
	require.Equal(t, durable.StatusSleeping, h.Status(confirmed))
	require.Zero(t, h.AdvanceTime(23*time.Hour))
	require.Equal(t, 2, h.AdvanceTime(time.Hour))
	require.Equal(t, durable.StatusWaiting, h.Status(confirmed))

	detail, err := h.Engine.Get(ctx, confirmed)
	require.NoError(t, err)
	var tokenID string
	for _, step := range detail.Steps {
		if step.Name == "confirm-email" {
			tokenID = step.TokenID
		}
	}
	result, err := durable.Resume(ctx, h.Engine, tokenID, "123456")
	require.NoError(t, err)
	require.Equal(t, durable.ResumeDelivered, result)
	require.Equal(t, 1, h.RunDue())

	out, status, err := wf.Result(ctx, confirmed)
	require.NoError(t, err)
	assert.Equal(t, durable.StatusCompleted, status)
	assert.Equal(t, "ada confirmed with 123456", out)

	h.AdvanceTime(48 * time.Hour)
	out, status, err = wf.Result(ctx, silent)
	require.NoError(t, err)
	assert.Equal(t, durable.StatusCompleted, status)
	assert.Equal(t, "bob never confirmed", out)
	assert.Equal(t, 2, calls["welcome"], "each run executed the step once across all its advances")
}

func TestMemoryAdvanceYieldsAfterItsBudget(t *testing.T) {
	h := durabletest.New(t)
	ctx := context.Background()
	slow := func(context.Context) (int, error) { //nolint:unparam // a step function returns an error
		h.Clock.Advance(20 * time.Second)
		return 1, nil
	}
	wf := durable.Register(h.Engine, "long", func(run *durable.Run, _ struct{}) (int, error) {
		total := 0
		for _, name := range []string{"a", "b", "c", "d"} {
			value, err := durable.Do(run, name, slow)
			if err != nil {
				return 0, err
			}
			total += value
		}
		return total, nil
	})
	runID, err := wf.Start(ctx, struct{}{})
	require.NoError(t, err)
	require.Equal(t, 2, h.RunDue(), "40s of steps exceed the 30s budget, so the run continues in a second job")

	out, status, err := wf.Result(ctx, runID)
	require.NoError(t, err)
	assert.Equal(t, durable.StatusCompleted, status)
	assert.Equal(t, 4, out)
	detail, err := h.Engine.Get(ctx, runID)
	require.NoError(t, err)
	assert.EqualValues(t, 2, detail.Advances)
}

func TestMemoryRetryCancelStartOnceRecoverAndPrune(t *testing.T) {
	h := durabletest.New(t)
	ctx := context.Background()
	fail := true
	wf := durable.Register(h.Engine, "job", func(run *durable.Run, _ struct{}) (string, error) {
		return durable.Do(run, "work", func(context.Context) (string, error) {
			if fail {
				return "", durable.Fatal(errors.New("boom"))
			}
			return "ok", nil
		})
	})

	first, created, err := wf.StartOnce(ctx, "key", struct{}{})
	require.NoError(t, err)
	require.True(t, created)
	again, created, err := wf.StartOnce(ctx, "key", struct{}{})
	require.NoError(t, err)
	require.False(t, created)
	require.Equal(t, first, again)

	h.RunDue()
	require.Equal(t, durable.StatusFailed, h.Status(first))
	fail = false
	require.NoError(t, h.Engine.Retry(ctx, first))
	h.RunDue()
	require.Equal(t, durable.StatusCompleted, h.Status(first))
	require.ErrorIs(t, h.Engine.Cancel(ctx, first), durable.ErrRunFinished)

	second, err := wf.Start(ctx, struct{}{})
	require.NoError(t, err)
	require.NoError(t, h.Engine.Cancel(ctx, second))
	require.Equal(t, durable.StatusCanceled, h.Status(second))
	require.Equal(t, 1, h.RunDue(), "the queued advance finds a canceled run and does nothing")

	recovered, err := h.Engine.Recover(ctx, 10)
	require.NoError(t, err)
	assert.Zero(t, recovered)

	h.Clock.Advance(31 * 24 * time.Hour)
	deleted, err := h.Engine.Prune(ctx, h.Clock.Now().Add(-30*24*time.Hour), 10)
	require.NoError(t, err)
	assert.EqualValues(t, 2, deleted)
	_, err = h.Engine.Get(ctx, first)
	require.ErrorIs(t, err, durable.ErrRunNotFound)
}

func TestMemoryRejectsInvalidUse(t *testing.T) {
	h := durabletest.New(t)
	ctx := context.Background()
	kinds := durable.Register(h.Engine, "kinds", func(run *durable.Run, _ bool) (string, error) {
		if _, err := durable.NewToken[string](run, "no-timeout", 0); err != nil {
			return "", err
		}
		return "unreachable", nil
	})
	runID, err := kinds.Start(ctx, false)
	require.NoError(t, err)
	h.RunDue()
	detail, err := h.Engine.Get(ctx, runID)
	require.NoError(t, err)
	assert.Equal(t, durable.StatusFailed, detail.Status)
	assert.Contains(t, detail.Error, "positive timeout")

	panicky := durable.Register(h.Engine, "panicky", func(run *durable.Run, _ struct{}) (string, error) {
		_, stepErr := durable.Do(run, "explode", func(context.Context) (string, error) { panic("kaboom") },
			durable.WithRetry(durable.RetryPolicy{MaxAttempts: 1}))
		return "", stepErr
	})
	runID, err = panicky.Start(ctx, struct{}{})
	require.NoError(t, err)
	h.RunDue()
	detail, err = h.Engine.Get(ctx, runID)
	require.NoError(t, err)
	assert.Equal(t, durable.StatusFailed, detail.Status)
	assert.Equal(t, "explode", detail.FailedStep)
	assert.Contains(t, detail.Error, "step panicked: kaboom")

	assert.Panics(t, func() {
		durable.Register(h.Engine, "kinds", func(*durable.Run, bool) (string, error) { return "", nil })
	}, "a workflow name is registered once")

	unregistered := durable.NewMemory(h.Clock.Now)
	_, _, err = durable.Register(unregistered.Engine, "elsewhere", func(*durable.Run, int) (int, error) { return 0, nil }).
		Result(ctx, runID)
	require.ErrorIs(t, err, durable.ErrRunNotFound)
}

func TestNilEngineReportsUnavailable(t *testing.T) {
	var engine *durable.Engine
	ctx := context.Background()
	wf := durable.Register(engine, "anything", func(*durable.Run, int) (int, error) { return 0, nil })

	_, err := wf.Start(ctx, 1)
	require.ErrorIs(t, err, durable.ErrUnavailable)
	_, _, err = wf.StartOnce(ctx, "k", 1)
	require.ErrorIs(t, err, durable.ErrUnavailable)
	_, _, err = wf.Result(ctx, "id")
	require.ErrorIs(t, err, durable.ErrUnavailable)
	_, err = durable.Resume(ctx, engine, "id", 1)
	require.ErrorIs(t, err, durable.ErrUnavailable)
	require.ErrorIs(t, engine.Cancel(ctx, "id"), durable.ErrUnavailable)
	require.ErrorIs(t, engine.Retry(ctx, "id"), durable.ErrUnavailable)
	require.ErrorIs(t, engine.Advance(ctx, "id"), durable.ErrUnavailable)
	_, err = engine.Recover(ctx, 1)
	require.ErrorIs(t, err, durable.ErrUnavailable)
	_, err = engine.Prune(ctx, time.Now(), 1)
	require.ErrorIs(t, err, durable.ErrUnavailable)
	_, err = engine.Get(ctx, "id")
	require.ErrorIs(t, err, durable.ErrUnavailable)
	_, err = engine.List(ctx, durable.ListFilter{})
	require.ErrorIs(t, err, durable.ErrUnavailable)
}

func TestRetryPolicyBackoffIsCapped(t *testing.T) {
	h := durabletest.New(t)
	ctx := context.Background()
	wf := durable.Register(h.Engine, "capped", func(run *durable.Run, _ struct{}) (string, error) {
		return durable.Do(run, "always-fails", func(context.Context) (string, error) {
			return "", errors.New("down")
		}, durable.WithRetry(durable.RetryPolicy{MaxAttempts: 4, InitialBackoff: time.Minute, MaxBackoff: 90 * time.Second, Multiplier: 10}))
	})
	runID, err := wf.Start(ctx, struct{}{})
	require.NoError(t, err)
	h.RunDue()
	require.Zero(t, h.AdvanceTime(59*time.Second))
	require.Equal(t, 1, h.AdvanceTime(time.Second))
	require.Zero(t, h.AdvanceTime(89*time.Second), "the second wait is capped at 90s, not 10 minutes")
	require.Equal(t, 1, h.AdvanceTime(time.Second))
	require.Equal(t, 1, h.AdvanceTime(90*time.Second))
	detail, err := h.Engine.Get(ctx, runID)
	require.NoError(t, err)
	assert.Equal(t, durable.StatusFailed, detail.Status)
	assert.Equal(t, "always-fails", detail.FailedStep)
	assert.Equal(t, 4, detail.Steps[0].Attempts)
}
