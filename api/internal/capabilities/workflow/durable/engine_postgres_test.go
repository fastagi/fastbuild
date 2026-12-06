package durable_test

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/fastagi/fastbuild/api/internal/capabilities/workflow"
	"github.com/fastagi/fastbuild/api/internal/capabilities/workflow/durable"
)

type attemptLog struct {
	mu      sync.Mutex
	entries []durable.StepInfo
}

func (l *attemptLog) record(ctx context.Context) durable.StepInfo {
	info, _ := durable.CurrentStep(ctx)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entries = append(l.entries, info)
	return info
}

func (l *attemptLog) all() []durable.StepInfo {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]durable.StepInfo(nil), l.entries...)
}

func TestPostgresCompletedStepsAreNotRerunAfterCrash(t *testing.T) {
	h := newPostgresHarness(t)
	var first, second atomic.Int32
	var crashAfterFirst atomic.Bool
	crashAfterFirst.Store(true)
	define := func(e *durable.Engine) *durable.Workflow[string, string] {
		return durable.Register(e, "two-steps", func(run *durable.Run, in string) (string, error) {
			a, err := durable.Do(run, "first", func(context.Context) (string, error) {
				first.Add(1)
				return in + "-a", nil
			})
			if err != nil {
				return "", err
			}
			if crashAfterFirst.Load() {
				runtime.Goexit() // the worker dies after the checkpoint of "first"
			}
			return durable.Do(run, "second", func(context.Context) (string, error) {
				second.Add(1)
				return a + "-b", nil
			})
		})
	}
	wf := define(h.engine)
	runID, err := wf.Start(context.Background(), "in")
	require.NoError(t, err)

	_, claimedRun, ok := h.claimAdvance()
	require.True(t, ok)
	require.Equal(t, runID, claimedRun)
	crash(t, func() { _ = h.engine.Advance(context.Background(), runID) })

	require.Equal(t, durable.StatusRunning, h.detail(runID).Status, "the dead worker still holds the lease")
	require.Equal(t, "completed", h.step(runID, "first").Status)

	// A new process starts. The dead worker's lease has to expire before anyone may take over.
	crashAfterFirst.Store(false)
	next := h.restart()
	wf = define(next.engine)
	require.NoError(t, next.engine.Advance(context.Background(), runID))
	require.Equal(t, durable.StatusRunning, next.detail(runID).Status, "a live lease is never taken over")

	h.clock.Advance(testLease + testGrace + time.Second)
	recovered, err := next.engine.Recover(context.Background(), 100)
	require.NoError(t, err)
	require.Equal(t, 1, recovered)
	require.Positive(t, next.drain())

	out, status, err := wf.Result(context.Background(), runID)
	require.NoError(t, err)
	assert.Equal(t, durable.StatusCompleted, status)
	assert.Equal(t, "in-a-b", out)
	assert.EqualValues(t, 1, first.Load(), "a checkpointed step must not run again")
	assert.EqualValues(t, 1, second.Load())
	assert.Equal(t, 1, next.step(runID, "first").Attempts)
}

func TestPostgresCrashBeforeCheckpointRerunsWithSameIdempotencyKey(t *testing.T) {
	h := newPostgresHarness(t)
	attempts := &attemptLog{}
	var crashInStep atomic.Bool
	crashInStep.Store(true)
	define := func(e *durable.Engine) *durable.Workflow[struct{}, string] {
		return durable.Register(e, "charge", func(run *durable.Run, _ struct{}) (string, error) {
			return durable.Do(run, "charge-card", func(ctx context.Context) (string, error) {
				info := attempts.record(ctx) // the side effect happened
				if crashInStep.Load() {
					runtime.Goexit() // ...and the worker died before the checkpoint
				}
				return info.IdempotencyKey, nil
			})
		})
	}
	wf := define(h.engine)
	runID, err := wf.Start(context.Background(), struct{}{})
	require.NoError(t, err)
	crash(t, func() { _ = h.engine.Advance(context.Background(), runID) })

	step := h.step(runID, "charge-card")
	require.Equal(t, "pending", step.Status, "no result was stored")
	require.Equal(t, 1, step.Attempts, "the started attempt is counted")

	crashInStep.Store(false)
	next := h.restart()
	wf = define(next.engine)
	h.clock.Advance(testLease + testGrace + time.Second)
	recovered, err := next.engine.Recover(context.Background(), 100)
	require.NoError(t, err)
	require.Equal(t, 1, recovered)
	next.drain()

	out, status, err := wf.Result(context.Background(), runID)
	require.NoError(t, err)
	require.Equal(t, durable.StatusCompleted, status)
	seen := attempts.all()
	require.Len(t, seen, 2, "the step runs again because its result was never stored")
	assert.Equal(t, seen[0].IdempotencyKey, seen[1].IdempotencyKey)
	assert.Equal(t, runID+":charge-card", seen[0].IdempotencyKey)
	assert.Equal(t, []int{1, 2}, []int{seen[0].Attempt, seen[1].Attempt})
	assert.Equal(t, seen[0].IdempotencyKey, out)
}

func TestPostgresStepThatKillsItsWorkerEveryTimeFailsAfterItsAttempts(t *testing.T) {
	h := newPostgresHarness(t)
	var calls atomic.Int32
	var poison atomic.Bool
	poison.Store(true)
	wf := durable.Register(h.engine, "poison", func(run *durable.Run, _ struct{}) (string, error) {
		return durable.Do(run, "poison", func(context.Context) (string, error) {
			calls.Add(1)
			if poison.Load() {
				runtime.Goexit()
			}
			return "unreachable", nil
		}, durable.WithRetry(durable.RetryPolicy{MaxAttempts: 2}))
	})
	runID, err := wf.Start(context.Background(), struct{}{})
	require.NoError(t, err)
	for range 2 {
		crash(t, func() { _ = h.engine.Advance(context.Background(), runID) })
		h.clock.Advance(testLease + testGrace + time.Second)
		_, err = h.engine.Recover(context.Background(), 100)
		require.NoError(t, err)
	}
	h.drain()

	detail := h.detail(runID)
	assert.Equal(t, durable.StatusFailed, detail.Status)
	assert.Equal(t, "poison", detail.FailedStep)
	assert.Contains(t, detail.Error, "did not finish")
	assert.EqualValues(t, 2, calls.Load(), "the attempt budget bounds a step that crashes its worker")
}

func TestPostgresSleepSurvivesWorkerRestart(t *testing.T) {
	h := newPostgresHarness(t)
	var before, after atomic.Int32
	define := func(e *durable.Engine) *durable.Workflow[struct{}, string] {
		return durable.Register(e, "follow-up", func(run *durable.Run, _ struct{}) (string, error) {
			if _, err := durable.Do(run, "welcome", func(context.Context) (bool, error) {
				before.Add(1)
				return true, nil
			}); err != nil {
				return "", err
			}
			if err := durable.Sleep(run, "wait-a-day", 24*time.Hour); err != nil {
				return "", err
			}
			return durable.Do(run, "follow-up", func(context.Context) (string, error) {
				after.Add(1)
				return "sent", nil
			})
		})
	}
	wf := define(h.engine)
	start := h.clock.Now()
	runID, err := wf.Start(context.Background(), struct{}{})
	require.NoError(t, err)
	require.Equal(t, 1, h.drain())

	detail := h.detail(runID)
	require.Equal(t, durable.StatusSleeping, detail.Status)
	require.NotNil(t, detail.WakeAt)
	assert.True(t, detail.WakeAt.Equal(start.Add(24*time.Hour)))
	assert.EqualValues(t, 1, h.count("workflow_tasks", "status = 'pending'"), "one delayed job carries the wake-up")

	// The worker process is replaced while the run sleeps. Only the database knows about it.
	next := h.restart()
	wf = define(next.engine)
	h.clock.Advance(23 * time.Hour)
	require.Zero(t, next.drain(), "nothing is due before the sleep ends")
	require.Equal(t, durable.StatusSleeping, next.detail(runID).Status)

	h.clock.Advance(time.Hour)
	require.Equal(t, 1, next.drain())
	out, status, err := wf.Result(context.Background(), runID)
	require.NoError(t, err)
	assert.Equal(t, durable.StatusCompleted, status)
	assert.Equal(t, "sent", out)
	assert.EqualValues(t, 1, before.Load())
	assert.EqualValues(t, 1, after.Load())
	assert.Equal(t, "completed", next.step(runID, "wait-a-day").Status)
}

type approval struct {
	Approved bool   `json:"approved"`
	By       string `json:"by"`
}

// approvalWorkflow creates a token, optionally sleeps before waiting on it, and reports how the
// wait ended.
func approvalWorkflow(e *durable.Engine, sleepBeforeWait time.Duration) *durable.Workflow[struct{}, string] {
	return durable.Register(e, "approval", func(run *durable.Run, _ struct{}) (string, error) {
		token, err := durable.NewToken[approval](run, "manager-approval", 72*time.Hour)
		if err != nil {
			return "", err
		}
		if sleepBeforeWait > 0 {
			if sleepErr := durable.Sleep(run, "settle", sleepBeforeWait); sleepErr != nil {
				return "", sleepErr
			}
		}
		decision, err := token.Wait(run)
		if errors.Is(err, durable.ErrWaitTimedOut) {
			return "timed-out", nil
		}
		if err != nil {
			return "", err
		}
		if !decision.Approved {
			return "rejected by " + decision.By, nil
		}
		return "approved by " + decision.By, nil
	})
}

func (h *postgresHarness) tokenID(runID, name string) string {
	h.t.Helper()
	id := h.step(runID, name).TokenID
	require.NotEmpty(h.t, id)
	return id
}

func TestPostgresWaitResumeDeliversValue(t *testing.T) {
	h := newPostgresHarness(t)
	wf := approvalWorkflow(h.engine, 0)
	ctx := context.Background()
	runID, err := wf.Start(ctx, struct{}{})
	require.NoError(t, err)
	h.drain()
	require.Equal(t, durable.StatusWaiting, h.detail(runID).Status)
	tokenID := h.tokenID(runID, "manager-approval")

	result, err := durable.Resume(ctx, h.engine, "5b6f0a0e-0000-4000-8000-000000000000", approval{})
	require.NoError(t, err)
	assert.Equal(t, durable.ResumeNotFound, result)
	result, err = durable.Resume(ctx, h.engine, "not-a-token", approval{})
	require.NoError(t, err)
	assert.Equal(t, durable.ResumeNotFound, result)

	result, err = durable.Resume(ctx, h.engine, tokenID, approval{Approved: true, By: "dana"})
	require.NoError(t, err)
	require.Equal(t, durable.ResumeDelivered, result)
	result, err = durable.Resume(ctx, h.engine, tokenID, approval{Approved: false, By: "late"})
	require.NoError(t, err)
	assert.Equal(t, durable.ResumeClosed, result, "the first value wins")

	require.Positive(t, h.drain())
	out, status, err := wf.Result(ctx, runID)
	require.NoError(t, err)
	assert.Equal(t, durable.StatusCompleted, status)
	assert.Equal(t, "approved by dana", out)

	result, err = durable.Resume(ctx, h.engine, tokenID, approval{})
	require.NoError(t, err)
	assert.Equal(t, durable.ResumeClosed, result, "a finished run accepts nothing")
}

func TestPostgresWaitResumeBeforeWaitIsKept(t *testing.T) {
	h := newPostgresHarness(t)
	wf := approvalWorkflow(h.engine, time.Hour)
	ctx := context.Background()
	runID, err := wf.Start(ctx, struct{}{})
	require.NoError(t, err)
	h.drain()
	require.Equal(t, durable.StatusSleeping, h.detail(runID).Status, "the run has not reached the wait")

	tasksBefore := h.count("workflow_tasks", "TRUE")
	result, err := durable.Resume(ctx, h.engine, h.tokenID(runID, "manager-approval"), approval{Approved: true, By: "early"})
	require.NoError(t, err)
	require.Equal(t, durable.ResumeDelivered, result)
	assert.Equal(t, tasksBefore, h.count("workflow_tasks", "TRUE"), "a run that is not waiting needs no extra job")
	require.Zero(t, h.drain())

	h.clock.Advance(time.Hour)
	require.Equal(t, 1, h.drain(), "the wait returns the stored value without another suspension")
	out, status, err := wf.Result(ctx, runID)
	require.NoError(t, err)
	assert.Equal(t, durable.StatusCompleted, status)
	assert.Equal(t, "approved by early", out)
}

func TestPostgresWaitResumeTimesOut(t *testing.T) {
	h := newPostgresHarness(t)
	wf := approvalWorkflow(h.engine, 0)
	ctx := context.Background()
	runID, err := wf.Start(ctx, struct{}{})
	require.NoError(t, err)
	h.drain()
	detail := h.detail(runID)
	require.Equal(t, durable.StatusWaiting, detail.Status)
	require.NotNil(t, detail.WakeAt)
	tokenID := h.tokenID(runID, "manager-approval")

	h.clock.Advance(72*time.Hour - time.Second)
	require.Zero(t, h.drain())
	h.clock.Advance(time.Second)
	require.Equal(t, 1, h.drain())

	out, status, err := wf.Result(ctx, runID)
	require.NoError(t, err)
	assert.Equal(t, durable.StatusCompleted, status)
	assert.Equal(t, "timed-out", out)
	assert.Equal(t, "timed_out", h.step(runID, "manager-approval").Status)

	result, err := durable.Resume(ctx, h.engine, tokenID, approval{Approved: true})
	require.NoError(t, err)
	assert.Equal(t, durable.ResumeClosed, result)
}

func TestPostgresWaitResumeArrivingDuringAdvanceIsSeenAtSuspension(t *testing.T) {
	h := newPostgresHarness(t)
	ctx := context.Background()
	var resumed atomic.Bool
	wf := durable.Register(h.engine, "late-read", func(run *durable.Run, _ struct{}) (string, error) {
		token, err := durable.NewToken[approval](run, "approval", time.Hour)
		if err != nil {
			return "", err
		}
		// The value arrives after this advance read the token and before it suspends, which is
		// the window in which a wake-up could be lost: the run is not waiting yet, so the resume
		// enqueues no job.
		if resumed.CompareAndSwap(false, true) {
			result, resumeErr := durable.Resume(ctx, h.engine, token.ID(), approval{Approved: true, By: "window"})
			require.NoError(t, resumeErr)
			require.Equal(t, durable.ResumeDelivered, result)
		}
		decision, err := token.Wait(run)
		if err != nil {
			return "", err
		}
		return "approved by " + decision.By, nil
	})
	runID, err := wf.Start(ctx, struct{}{})
	require.NoError(t, err)
	require.Equal(t, 1, h.drain())

	out, status, err := wf.Result(ctx, runID)
	require.NoError(t, err)
	require.Equal(t, durable.StatusCompleted, status, "the suspension re-checks the token under the run's lock")
	assert.Equal(t, "approved by window", out)
	assert.EqualValues(t, 1, h.detail(runID).Advances)
}

func TestPostgresWaitResumeRacingSuspensionIsNeverLost(t *testing.T) {
	h := newPostgresHarness(t)
	wf := approvalWorkflow(h.engine, 0)
	ctx := context.Background()
	for range 15 {
		// Create the token, then let the suspension and the resume run at the same moment.
		runID, err := wf.Start(ctx, struct{}{})
		require.NoError(t, err)
		var tokenID string
		require.NoError(t, h.db.Raw(`SELECT id FROM workflow_run_steps WHERE run_id = ?`, runID).Scan(&tokenID).Error)
		require.Empty(t, tokenID)

		var wait sync.WaitGroup
		wait.Add(2)
		go func() {
			defer wait.Done()
			assert.NoError(t, h.engine.Advance(ctx, runID))
		}()
		go func() {
			defer wait.Done()
			for {
				var id string
				if scanErr := h.db.Raw(`SELECT id FROM workflow_run_steps WHERE run_id = ?`, runID).Scan(&id).Error; scanErr != nil || id == "" {
					runtime.Gosched()
					continue
				}
				result, resumeErr := durable.Resume(ctx, h.engine, id, approval{Approved: true, By: "race"})
				assert.NoError(t, resumeErr)
				assert.Equal(t, durable.ResumeDelivered, result)
				return
			}
		}()
		wait.Wait()
		h.drain()
		out, status, err := wf.Result(ctx, runID)
		require.NoError(t, err)
		require.Equal(t, durable.StatusCompleted, status, "the resume must not be lost, whichever side won")
		require.Equal(t, "approved by race", out)
	}
}

func TestPostgresResumeRollsBackWithTransaction(t *testing.T) {
	h := newPostgresHarness(t)
	wf := approvalWorkflow(h.engine, 0)
	ctx := context.Background()
	runID, err := wf.Start(ctx, struct{}{})
	require.NoError(t, err)
	h.drain()
	tokenID := h.tokenID(runID, "manager-approval")
	tasksBefore := h.count("workflow_tasks", "TRUE")

	rollback := errors.New("business write failed")
	err = inTransaction(h.db)(ctx, func(txCtx context.Context) error {
		result, resumeErr := durable.Resume(txCtx, h.engine, tokenID, approval{Approved: true, By: "ghost"})
		require.NoError(t, resumeErr)
		require.Equal(t, durable.ResumeDelivered, result)
		return rollback
	})
	require.ErrorIs(t, err, rollback)

	assert.Equal(t, "pending", h.step(runID, "manager-approval").Status, "the value rolled back")
	assert.Equal(t, tasksBefore, h.count("workflow_tasks", "TRUE"), "the wake-up job rolled back")
	require.Zero(t, h.drain())
	require.Equal(t, durable.StatusWaiting, h.detail(runID).Status)

	// The same resume inside a transaction that commits takes effect, and only at the commit.
	err = inTransaction(h.db)(ctx, func(txCtx context.Context) error {
		result, resumeErr := durable.Resume(txCtx, h.engine, tokenID, approval{Approved: true, By: "dana"})
		require.NoError(t, resumeErr)
		require.Equal(t, durable.ResumeDelivered, result)
		require.Zero(t, h.drain(), "workers cannot see the wake-up before the commit")
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, 1, h.drain())
	out, _, err := wf.Result(ctx, runID)
	require.NoError(t, err)
	assert.Equal(t, "approved by dana", out)
}

func echoWorkflow(e *durable.Engine, calls *atomic.Int32) *durable.Workflow[string, string] {
	return durable.Register(e, "echo", func(run *durable.Run, in string) (string, error) {
		return durable.Do(run, "echo", func(context.Context) (string, error) {
			if calls != nil {
				calls.Add(1)
			}
			return "echo:" + in, nil
		})
	})
}

func TestPostgresStartOnce(t *testing.T) {
	h := newPostgresHarness(t)
	var calls atomic.Int32
	wf := echoWorkflow(h.engine, &calls)
	ctx := context.Background()

	first, created, err := wf.StartOnce(ctx, "order-42", "one")
	require.NoError(t, err)
	require.True(t, created)
	second, created, err := wf.StartOnce(ctx, "order-42", "two")
	require.NoError(t, err)
	assert.False(t, created)
	assert.Equal(t, first, second)
	assert.EqualValues(t, 1, h.count("workflow_runs", "TRUE"))
	assert.EqualValues(t, 1, h.count("workflow_tasks", "TRUE"), "a duplicate start enqueues nothing")

	// Concurrent callers agree on one run.
	ids := make(chan string, 8)
	var wait sync.WaitGroup
	for range 8 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			id, _, startErr := wf.StartOnce(ctx, "order-43", "racing")
			assert.NoError(t, startErr)
			ids <- id
		}()
	}
	wait.Wait()
	close(ids)
	unique := map[string]struct{}{}
	for id := range ids {
		unique[id] = struct{}{}
	}
	assert.Len(t, unique, 1)
	assert.EqualValues(t, 2, h.count("workflow_runs", "TRUE"))

	h.drain()
	out, status, err := wf.Result(ctx, first)
	require.NoError(t, err)
	assert.Equal(t, durable.StatusCompleted, status)
	assert.Equal(t, "echo:one", out, "the first input is the run's input")
	assert.EqualValues(t, 2, calls.Load())

	// A different workflow may use the same key.
	other := durable.Register(h.engine, "other", func(*durable.Run, string) (string, error) { return "", nil })
	_, created, err = other.StartOnce(ctx, "order-42", "x")
	require.NoError(t, err)
	assert.True(t, created)

	_, _, err = wf.StartOnce(ctx, " ", "x")
	require.Error(t, err)
}

func TestPostgresStartFollowsTransaction(t *testing.T) {
	h := newPostgresHarness(t)
	wf := echoWorkflow(h.engine, nil)
	ctx := context.Background()

	rollback := errors.New("order insert failed")
	var rolledBack string
	err := inTransaction(h.db)(ctx, func(txCtx context.Context) error {
		id, startErr := wf.Start(txCtx, "never")
		require.NoError(t, startErr)
		rolledBack = id
		return rollback
	})
	require.ErrorIs(t, err, rollback)
	_, err = h.engine.Get(ctx, rolledBack)
	require.ErrorIs(t, err, durable.ErrRunNotFound)
	assert.Zero(t, h.count("workflow_tasks", "TRUE"))

	var committed string
	err = inTransaction(h.db)(ctx, func(txCtx context.Context) error {
		id, _, startErr := wf.StartOnce(txCtx, "once", "kept")
		require.NoError(t, startErr)
		committed = id
		// A second StartOnce in the same transaction sees the first and leaves it usable.
		again, created, startErr := wf.StartOnce(txCtx, "once", "kept")
		require.NoError(t, startErr)
		require.False(t, created)
		require.Equal(t, id, again)
		require.Zero(t, h.drain(), "the job is invisible until the commit")
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, 1, h.drain())
	out, status, err := wf.Result(ctx, committed)
	require.NoError(t, err)
	assert.Equal(t, durable.StatusCompleted, status)
	assert.Equal(t, "echo:kept", out)
}

func TestPostgresCancelIdleRun(t *testing.T) {
	h := newPostgresHarness(t)
	var after atomic.Int32
	wf := durable.Register(h.engine, "sleeper", func(run *durable.Run, _ struct{}) (string, error) {
		if err := durable.Sleep(run, "nap", time.Hour); err != nil {
			return "", err
		}
		after.Add(1)
		return "woke", nil
	})
	ctx := context.Background()
	runID, err := wf.Start(ctx, struct{}{})
	require.NoError(t, err)
	h.drain()
	require.Equal(t, durable.StatusSleeping, h.detail(runID).Status)

	require.NoError(t, h.engine.Cancel(ctx, runID))
	detail := h.detail(runID)
	assert.Equal(t, durable.StatusCanceled, detail.Status)
	assert.NotNil(t, detail.FinishedAt)
	require.ErrorIs(t, h.engine.Cancel(ctx, runID), durable.ErrRunFinished)
	require.ErrorIs(t, h.engine.Cancel(ctx, "7b6f0a0e-0000-4000-8000-000000000000"), durable.ErrRunNotFound)
	require.ErrorIs(t, h.engine.Cancel(ctx, "nonsense"), durable.ErrRunNotFound)

	h.clock.Advance(2 * time.Hour)
	require.Equal(t, 1, h.drain(), "the wake-up job still fires and finds nothing to do")
	assert.Equal(t, durable.StatusCanceled, h.detail(runID).Status)
	assert.Zero(t, after.Load())
}

func TestPostgresCancelRunningRunStopsAtNextCheckpoint(t *testing.T) {
	h := newPostgresHarness(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	var second atomic.Int32
	wf := durable.Register(h.engine, "long", func(run *durable.Run, _ struct{}) (string, error) {
		if _, err := durable.Do(run, "slow", func(context.Context) (string, error) {
			close(entered)
			<-release
			return "done", nil
		}); err != nil {
			return "", err
		}
		return durable.Do(run, "next", func(context.Context) (string, error) {
			second.Add(1)
			return "never", nil
		})
	})
	ctx := context.Background()
	runID, err := wf.Start(ctx, struct{}{})
	require.NoError(t, err)

	advanced := make(chan error, 1)
	go func() { advanced <- h.engine.Advance(ctx, runID) }()
	<-entered
	require.NoError(t, h.engine.Cancel(ctx, runID))
	detail := h.detail(runID)
	require.Equal(t, durable.StatusRunning, detail.Status, "a run being advanced is asked to stop")
	require.True(t, detail.CancelRequested)

	close(release)
	require.NoError(t, <-advanced)
	detail = h.detail(runID)
	assert.Equal(t, durable.StatusCanceled, detail.Status)
	assert.Equal(t, "pending", h.step(runID, "slow").Status, "a canceled run accepts no checkpoint")
	assert.Zero(t, second.Load())
	h.drain()
	assert.Equal(t, durable.StatusCanceled, h.detail(runID).Status)
}

func TestPostgresConcurrentAdvanceRunsStepOnce(t *testing.T) {
	h := newPostgresHarness(t)
	other := h.restart()
	var calls atomic.Int32
	echoWorkflow(other.engine, &calls)
	wf := echoWorkflow(h.engine, &calls)
	ctx := context.Background()
	runID, err := wf.Start(ctx, "raced")
	require.NoError(t, err)

	// Two worker processes, several duplicate jobs each, all at once.
	var wait sync.WaitGroup
	for index := range 12 {
		engine := h.engine
		if index%2 == 1 {
			engine = other.engine
		}
		wait.Add(1)
		go func() {
			defer wait.Done()
			assert.NoError(t, engine.Advance(ctx, runID))
		}()
	}
	wait.Wait()

	out, status, err := wf.Result(ctx, runID)
	require.NoError(t, err)
	assert.Equal(t, durable.StatusCompleted, status)
	assert.Equal(t, "echo:raced", out)
	assert.EqualValues(t, 1, calls.Load(), "exactly one advance owned the run")
	assert.EqualValues(t, 1, h.detail(runID).Advances)
}

func TestPostgresStaleLeaseCannotCheckpoint(t *testing.T) {
	h := newPostgresHarness(t)
	other := h.restart()
	entered := make(chan struct{})
	release := make(chan struct{})
	var stalled atomic.Bool
	stalled.Store(true)
	define := func(e *durable.Engine, name string) *durable.Workflow[struct{}, string] {
		return durable.Register(e, "stall", func(run *durable.Run, _ struct{}) (string, error) {
			return durable.Do(run, "work", func(context.Context) (string, error) {
				if stalled.CompareAndSwap(true, false) {
					close(entered)
					<-release // this worker stalls past its lease
				}
				return name, nil
			})
		})
	}
	wf := define(h.engine, "stalled-worker")
	define(other.engine, "takeover-worker")
	ctx := context.Background()
	runID, err := wf.Start(ctx, struct{}{})
	require.NoError(t, err)

	advanced := make(chan error, 1)
	go func() { advanced <- h.engine.Advance(ctx, runID) }()
	<-entered

	require.NoError(t, other.engine.Advance(ctx, runID))
	require.Equal(t, durable.StatusRunning, h.detail(runID).Status, "the lease has not expired yet")

	h.clock.Advance(testLease + time.Second)
	require.NoError(t, other.engine.Advance(ctx, runID))
	out, status, err := wf.Result(ctx, runID)
	require.NoError(t, err)
	require.Equal(t, durable.StatusCompleted, status)
	require.Equal(t, "takeover-worker", out)

	// The stalled worker wakes up. Its fencing token is old, so nothing it writes is accepted.
	close(release)
	require.NoError(t, <-advanced)
	out, status, err = wf.Result(ctx, runID)
	require.NoError(t, err)
	assert.Equal(t, durable.StatusCompleted, status)
	assert.Equal(t, "takeover-worker", out)
	step := h.step(runID, "work")
	assert.Equal(t, "completed", step.Status)
	assert.Equal(t, 2, step.Attempts)
	assert.EqualValues(t, 2, h.detail(runID).Advances)
}

func TestPostgresRecoverReenqueuesLostWakeUp(t *testing.T) {
	h := newPostgresHarness(t)
	wf := echoWorkflow(h.engine, nil)
	ctx := context.Background()
	runID, err := wf.Start(ctx, "lost")
	require.NoError(t, err)

	// The wake-up job is gone: pruned, cleared, or lost by a non-durable queue driver.
	require.NoError(t, h.db.Exec(`DELETE FROM workflow_tasks`).Error)
	require.Zero(t, h.drain())

	recovered, err := h.engine.Recover(ctx, 100)
	require.NoError(t, err)
	require.Zero(t, recovered, "a run that only just became due is left to its job")

	h.clock.Advance(testGrace + time.Second)
	recovered, err = h.engine.Recover(ctx, 100)
	require.NoError(t, err)
	require.Equal(t, 1, recovered)
	recovered, err = h.engine.Recover(ctx, 100)
	require.NoError(t, err)
	require.Zero(t, recovered, "a recovered run is not enqueued again until the grace passes")

	require.Equal(t, 1, h.drain())
	out, status, err := wf.Result(ctx, runID)
	require.NoError(t, err)
	assert.Equal(t, durable.StatusCompleted, status)
	assert.Equal(t, "echo:lost", out)

	h.clock.Advance(24 * time.Hour)
	recovered, err = h.engine.Recover(ctx, 100)
	require.NoError(t, err)
	assert.Zero(t, recovered, "finished runs are never recovered")
	_, err = h.engine.Recover(ctx, 0)
	require.Error(t, err)
}

func TestPostgresRecoverWakesSleepingRunWhoseDelayedJobWasLost(t *testing.T) {
	h := newPostgresHarness(t)
	wf := durable.Register(h.engine, "nap", func(run *durable.Run, _ struct{}) (string, error) {
		if err := durable.Sleep(run, "nap", time.Hour); err != nil {
			return "", err
		}
		return "awake", nil
	})
	ctx := context.Background()
	runID, err := wf.Start(ctx, struct{}{})
	require.NoError(t, err)
	h.drain()
	require.NoError(t, h.db.Exec(`DELETE FROM workflow_tasks`).Error)

	h.clock.Advance(30 * time.Minute)
	recovered, err := h.engine.Recover(ctx, 100)
	require.NoError(t, err)
	require.Zero(t, recovered, "a sleeping run is not due yet")

	h.clock.Advance(30*time.Minute + testGrace + time.Second)
	recovered, err = h.engine.Recover(ctx, 100)
	require.NoError(t, err)
	require.Equal(t, 1, recovered)
	h.drain()
	out, _, err := wf.Result(ctx, runID)
	require.NoError(t, err)
	assert.Equal(t, "awake", out)
}

func TestPostgresRetryResumesFromFailedStep(t *testing.T) {
	h := newPostgresHarness(t)
	var first, second, third atomic.Int32
	var broken atomic.Bool
	broken.Store(true)
	wf := durable.Register(h.engine, "pipeline", func(run *durable.Run, _ struct{}) (string, error) {
		if _, err := durable.Do(run, "extract", func(context.Context) (int, error) {
			first.Add(1)
			return 1, nil
		}); err != nil {
			return "", err
		}
		if _, err := durable.Do(run, "transform", func(context.Context) (int, error) {
			second.Add(1)
			if broken.Load() {
				return 0, durable.Fatal(errors.New("schema mismatch"))
			}
			return 2, nil
		}); err != nil {
			return "", err
		}
		return durable.Do(run, "load", func(context.Context) (string, error) {
			third.Add(1)
			return "loaded", nil
		})
	})
	ctx := context.Background()
	runID, err := wf.Start(ctx, struct{}{})
	require.NoError(t, err)
	require.ErrorIs(t, h.engine.Retry(ctx, runID), durable.ErrRunNotRetryable)
	h.drain()

	detail := h.detail(runID)
	require.Equal(t, durable.StatusFailed, detail.Status)
	assert.Equal(t, "transform", detail.FailedStep)
	assert.Contains(t, detail.Error, "schema mismatch")
	assert.NotNil(t, detail.FinishedAt)
	assert.Equal(t, "failed", h.step(runID, "transform").Status)
	assert.Equal(t, 1, h.step(runID, "transform").Attempts, "a fatal error is not retried")
	_, status, err := wf.Result(ctx, runID)
	require.NoError(t, err)
	assert.Equal(t, durable.StatusFailed, status)

	// Without a fix the failure is replayed from the record, not by running the step again.
	h.clock.Advance(time.Hour)
	recovered, err := h.engine.Recover(ctx, 100)
	require.NoError(t, err)
	require.Zero(t, recovered)

	broken.Store(false)
	require.NoError(t, h.engine.Retry(ctx, runID))
	require.Equal(t, durable.StatusPending, h.detail(runID).Status)
	require.Equal(t, 1, h.drain())

	out, status, err := wf.Result(ctx, runID)
	require.NoError(t, err)
	assert.Equal(t, durable.StatusCompleted, status)
	assert.Equal(t, "loaded", out)
	assert.EqualValues(t, 1, first.Load(), "steps before the failure keep their results")
	assert.EqualValues(t, 2, second.Load(), "the failed step runs again")
	assert.EqualValues(t, 1, third.Load())
	detail = h.detail(runID)
	assert.Empty(t, detail.FailedStep)
	assert.Empty(t, detail.Error)
	require.ErrorIs(t, h.engine.Retry(ctx, "8b6f0a0e-0000-4000-8000-000000000000"), durable.ErrRunNotFound)
}

func TestPostgresStepRetriesWithBackoffAndStableKey(t *testing.T) {
	h := newPostgresHarness(t)
	attempts := &attemptLog{}
	wf := durable.Register(h.engine, "flaky", func(run *durable.Run, _ struct{}) (string, error) {
		return durable.Do(run, "call-model", func(ctx context.Context) (string, error) {
			info := attempts.record(ctx)
			if info.Attempt < 3 {
				return "", errors.New("rate limited")
			}
			return "answer", nil
		}, durable.WithRetry(durable.RetryPolicy{MaxAttempts: 4, InitialBackoff: 10 * time.Second, Multiplier: 3}))
	})
	ctx := context.Background()
	start := h.clock.Now()
	runID, err := wf.Start(ctx, struct{}{})
	require.NoError(t, err)
	require.Equal(t, 1, h.drain())

	detail := h.detail(runID)
	require.Equal(t, durable.StatusSleeping, detail.Status, "nothing waits in memory between attempts")
	require.True(t, detail.WakeAt.Equal(start.Add(10*time.Second)))
	step := h.step(runID, "call-model")
	assert.Equal(t, "pending", step.Status)
	assert.Equal(t, 1, step.Attempts)
	assert.Equal(t, "rate limited", step.Error)

	h.clock.Advance(9 * time.Second)
	require.Zero(t, h.drain())
	h.clock.Advance(time.Second)
	require.Equal(t, 1, h.drain())
	require.True(t, h.detail(runID).WakeAt.Equal(start.Add(40*time.Second)), "the second wait is three times the first")

	h.clock.Advance(30 * time.Second)
	require.Equal(t, 1, h.drain())
	out, status, err := wf.Result(ctx, runID)
	require.NoError(t, err)
	assert.Equal(t, durable.StatusCompleted, status)
	assert.Equal(t, "answer", out)
	seen := attempts.all()
	require.Len(t, seen, 3)
	assert.Equal(t, seen[0].IdempotencyKey, seen[2].IdempotencyKey)
}

func TestPostgresExhaustedStepCanBeHandledByTheWorkflow(t *testing.T) {
	h := newPostgresHarness(t)
	var calls, compensations atomic.Int32
	wf := durable.Register(h.engine, "compensate", func(run *durable.Run, _ struct{}) (string, error) {
		_, err := durable.Do(run, "reserve", func(context.Context) (string, error) {
			calls.Add(1)
			return "", errors.New("out of stock")
		}, durable.WithRetry(durable.RetryPolicy{MaxAttempts: 2}))
		var stepErr *durable.StepError
		if !errors.As(err, &stepErr) {
			return "", err
		}
		return durable.Do(run, "refund", func(context.Context) (string, error) {
			compensations.Add(1)
			return "refunded after " + stepErr.Message, nil
		})
	})
	ctx := context.Background()
	runID, err := wf.Start(ctx, struct{}{})
	require.NoError(t, err)
	h.drain()
	out, status, err := wf.Result(ctx, runID)
	require.NoError(t, err)
	assert.Equal(t, durable.StatusCompleted, status)
	assert.Equal(t, "refunded after out of stock", out)
	assert.EqualValues(t, 2, calls.Load(), "a zero backoff retries in the same advance")
	assert.EqualValues(t, 1, compensations.Load())
	assert.Equal(t, "failed", h.step(runID, "reserve").Status)
}

func TestPostgresDuplicateStepNameFailsRun(t *testing.T) {
	h := newPostgresHarness(t)
	var second atomic.Int32
	wf := durable.Register(h.engine, "duplicate", func(run *durable.Run, _ struct{}) (string, error) {
		if _, err := durable.Do(run, "send", func(context.Context) (int, error) { return 1, nil }); err != nil {
			return "", err
		}
		// The error is ignored on purpose: the run must fail anyway.
		_, _ = durable.Do(run, "send", func(context.Context) (int, error) {
			second.Add(1)
			return 2, nil
		})
		return "ignored", nil
	})
	ctx := context.Background()
	runID, err := wf.Start(ctx, struct{}{})
	require.NoError(t, err)
	h.drain()
	detail := h.detail(runID)
	assert.Equal(t, durable.StatusFailed, detail.Status)
	assert.Contains(t, detail.Error, `duplicate step name: "send"`)
	assert.Zero(t, second.Load())
}

func TestPostgresChangedResultTypeFailsRunUntilItDecodes(t *testing.T) {
	h := newPostgresHarness(t)
	v1 := durable.Register(h.engine, "versioned", func(run *durable.Run, _ struct{}) (string, error) {
		if _, err := durable.Do(run, "score", func(context.Context) (string, error) { return "high", nil }); err != nil {
			return "", err
		}
		return "", durable.Sleep(run, "pause", time.Hour)
	})
	ctx := context.Background()
	runID, err := v1.Start(ctx, struct{}{})
	require.NoError(t, err)
	h.drain()

	// A deploy changes the step's result type to one the stored JSON cannot decode into.
	next := h.restart()
	var reran atomic.Int32
	durable.Register(next.engine, "versioned", func(run *durable.Run, _ struct{}) (int, error) {
		return durable.Do(run, "score", func(context.Context) (int, error) {
			reran.Add(1)
			return 3, nil
		})
	})
	h.clock.Advance(time.Hour)
	next.drain()
	detail := next.detail(runID)
	assert.Equal(t, durable.StatusFailed, detail.Status)
	assert.Contains(t, detail.Error, "does not decode")
	assert.Zero(t, reran.Load(), "a recorded step is never silently run again")
}

func TestPostgresUnknownWorkflowIsLeftForAnotherWorker(t *testing.T) {
	h := newPostgresHarness(t)
	wf := echoWorkflow(h.engine, nil)
	ctx := context.Background()
	runID, err := wf.Start(ctx, "new-code")
	require.NoError(t, err)

	old := h.restart() // a worker still running code without this workflow
	require.ErrorIs(t, old.engine.Advance(ctx, runID), durable.ErrWorkflowNotRegistered)
	require.Equal(t, durable.StatusPending, h.detail(runID).Status, "the run is not failed")

	h.drain()
	out, status, err := wf.Result(ctx, runID)
	require.NoError(t, err)
	assert.Equal(t, durable.StatusCompleted, status)
	assert.Equal(t, "echo:new-code", out)
}

func TestPostgresPruneDeletesOnlyOldFinishedRuns(t *testing.T) {
	h := newPostgresHarness(t)
	wf := echoWorkflow(h.engine, nil)
	sleeper := durable.Register(h.engine, "sleeper", func(run *durable.Run, _ struct{}) (string, error) {
		return "", durable.Sleep(run, "long", 90*24*time.Hour)
	})
	ctx := context.Background()
	oldRun, err := wf.Start(ctx, "old")
	require.NoError(t, err)
	unfinished, err := sleeper.Start(ctx, struct{}{})
	require.NoError(t, err)
	h.drain()

	h.clock.Advance(40 * 24 * time.Hour)
	recent, err := wf.Start(ctx, "recent")
	require.NoError(t, err)
	h.drain()

	deleted, err := h.engine.Prune(ctx, h.clock.Now().Add(-30*24*time.Hour), 1000)
	require.NoError(t, err)
	assert.EqualValues(t, 1, deleted)
	_, err = h.engine.Get(ctx, oldRun)
	require.ErrorIs(t, err, durable.ErrRunNotFound)
	assert.Zero(t, h.count("workflow_run_steps", "run_id = ?", oldRun), "steps go with their run")
	assert.Equal(t, durable.StatusCompleted, h.detail(recent).Status)
	assert.Equal(t, durable.StatusSleeping, h.detail(unfinished).Status, "an unfinished run is never pruned")
	_, err = h.engine.Prune(ctx, h.clock.Now(), 0)
	require.Error(t, err)

	runs, err := h.engine.List(ctx, durable.ListFilter{Workflow: "sleeper", Status: durable.StatusSleeping})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, unfinished, runs[0].ID)
	all, err := h.engine.List(ctx, durable.ListFilter{})
	require.NoError(t, err)
	assert.Len(t, all, 2)
	_, err = h.engine.List(ctx, durable.ListFilter{Status: "bogus"})
	require.Error(t, err)
}

func TestPostgresQueueWorkerAdvancesRunsThroughRegisteredJob(t *testing.T) {
	db := openDurablePostgres(t)
	driver, err := workflow.NewPostgresDriver(db, workflow.WithTransactionResolver(testTransaction))
	require.NoError(t, err)
	queue := workflow.NewQueueManager()
	queue.RegisterDriver("postgres", driver)
	require.NoError(t, queue.SetDefaultDriver("postgres"))
	engine, err := durable.New(durable.Options{
		Database: db, Queue: queue, Transaction: testTransaction, RunInTransaction: inTransaction(db),
	})
	require.NoError(t, err)
	wf := durable.Register(engine, "worker-run", func(run *durable.Run, in int) (int, error) {
		doubled, stepErr := durable.Do(run, "double", func(context.Context) (int, error) { return in * 2, nil })
		if stepErr != nil {
			return 0, stepErr
		}
		// A short real sleep: the delayed job must come back through the worker.
		if sleepErr := durable.Sleep(run, "blink", 50*time.Millisecond); sleepErr != nil {
			return 0, sleepErr
		}
		return durable.Do(run, "add", func(context.Context) (int, error) { return doubled + 1, nil })
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	worker := queue.NewWorker(workflow.WorkerConfig{Queue: "default", Concurrency: 2, Sleep: 10 * time.Millisecond, Timeout: 10 * time.Second})
	require.NoError(t, worker.Start(ctx))
	defer worker.Stop()

	runID, err := wf.Start(ctx, 20)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		_, status, resultErr := wf.Result(ctx, runID)
		return resultErr == nil && status == durable.StatusCompleted
	}, 10*time.Second, 20*time.Millisecond)
	out, _, err := wf.Result(ctx, runID)
	require.NoError(t, err)
	assert.Equal(t, 41, out)
}

var _ = gorm.ErrRecordNotFound
