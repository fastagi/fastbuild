package operatorcommands

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/internal/infra/config"
	"github.com/fastagi/fastbuild/api/internal/infra/console"
	infracommands "github.com/fastagi/fastbuild/api/internal/infra/console/commands"
)

func TestManifestRegistersUnifiedWorker(t *testing.T) {
	application := console.New("fastbuild", "test")
	infracommands.RegisterManifest(application, Manifest())

	assert.True(t, application.HasCommand("work"))
	assert.True(t, application.HasCommand("webhook:work"), "the per-loop worker stays available")
}

func TestParseWorkArgs(t *testing.T) {
	options, err := parseWorkArgs(nil)
	require.NoError(t, err)
	assert.Nil(t, options.only)
	assert.Empty(t, options.queueArgs)

	options, err = parseWorkArgs([]string{"--only=notification, queue,queue", "--queue", "mail", "--concurrency=4"})
	require.NoError(t, err)
	assert.Equal(t, []string{workLoopQueue, workLoopNotification}, options.only, "loops keep the stable start order")
	assert.Equal(t, []string{"--queue=mail", "--concurrency=4"}, options.queueArgs)

	options, err = parseWorkArgs([]string{"--only", "schedule"})
	require.NoError(t, err)
	assert.Equal(t, []string{workLoopSchedule}, options.only)
}

func TestParseWorkArgsRejectsInvalidInput(t *testing.T) {
	tests := map[string][]string{
		"unknown loop":         {"--only=queue,emails"},
		"empty list":           {"--only="},
		"empty item":           {"--only=queue,,webhook"},
		"missing value":        {"--only"},
		"repeated only":        {"--only=queue", "--only=webhook"},
		"unknown flag":         {"--max-jobs=5"},
		"positional argument":  {"queue"},
		"invalid concurrency":  {"--concurrency=many"},
		"negative concurrency": {"--concurrency=0"},
		"empty queue":          {"--queue="},
	}
	for name, args := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := parseWorkArgs(args)
			assert.Error(t, err)
		})
	}

	_, err := parseWorkArgs([]string{"--only=queue,emails"})
	assert.ErrorContains(t, err, `unknown worker loop "emails"`)
	assert.ErrorContains(t, err, "queue, schedule, webhook, notification")
}

func workTestConfig(queueDriver string, scheduler bool, optional ...string) *config.Config {
	cfg := &config.Config{}
	cfg.Queue.Driver = queueDriver
	cfg.Scheduler.Enabled = scheduler
	cfg.Starters.Optional = optional
	return cfg
}

func TestPlanWorkLoopsSkipsLoopsTheConfigurationCannotRun(t *testing.T) {
	selected, skipped, err := planWorkLoops(workTestConfig("postgres", false, config.StarterWebhook), nil)
	require.NoError(t, err)
	assert.Equal(t, []string{workLoopQueue, workLoopWebhook}, selected)
	require.Len(t, skipped, 2)
	assert.Equal(t, workLoopSchedule, skipped[0].name)
	assert.Equal(t, "SCHEDULER_ENABLED=false", skipped[0].reason)
	assert.Equal(t, workLoopNotification, skipped[1].name)
	assert.Contains(t, skipped[1].reason, "notification starter is not selected")

	selected, skipped, err = planWorkLoops(
		workTestConfig("postgres", true, config.StarterWebhook, config.StarterNotification), nil)
	require.NoError(t, err)
	assert.Equal(t, workLoopNames, selected)
	assert.Empty(t, skipped)

	selected, skipped, err = planWorkLoops(workTestConfig("sync", true), nil)
	require.NoError(t, err)
	assert.Equal(t, []string{workLoopSchedule}, selected, "the schedule loop follows SCHEDULER_ENABLED")
	assert.Len(t, skipped, 3)
}

func TestPlanWorkLoopsRejectsOnlyNamesTheConfigurationCannotRun(t *testing.T) {
	cfg := workTestConfig("postgres", false, config.StarterNotification)

	selected, skipped, err := planWorkLoops(cfg, []string{workLoopQueue, workLoopNotification})
	require.NoError(t, err)
	assert.Equal(t, []string{workLoopQueue, workLoopNotification}, selected)
	assert.Empty(t, skipped)

	_, _, err = planWorkLoops(cfg, []string{workLoopQueue, workLoopWebhook})
	assert.ErrorContains(t, err, "--only names the webhook loop, but webhook starter is not selected in OPTIONAL_STARTERS")

	_, _, err = planWorkLoops(cfg, []string{workLoopSchedule})
	assert.ErrorContains(t, err, "SCHEDULER_ENABLED=false")

	_, _, err = planWorkLoops(workTestConfig("sync", true), []string{workLoopQueue})
	assert.ErrorContains(t, err, "QUEUE_DRIVER=sync")
}

func TestPlanWorkLoopsFailsWhenNothingCanRun(t *testing.T) {
	_, _, err := planWorkLoops(workTestConfig("sync", false), nil)
	require.Error(t, err)
	assert.ErrorContains(t, err, "work has no loop to run")
	assert.ErrorContains(t, err, "schedule: SCHEDULER_ENABLED=false")

	_, _, err = planWorkLoops(nil, nil)
	assert.Error(t, err)
}

// blockingLoop runs until its context is canceled, like a healthy delivery loop.
func blockingLoop(name string, started, stopped *atomic.Int32) workLoop {
	return workLoop{name: name, run: func(ctx context.Context) error {
		started.Add(1)
		<-ctx.Done()
		stopped.Add(1)
		return ctx.Err()
	}}
}

func TestSuperviseWorkLoopsReturnsNilOnCleanShutdown(t *testing.T) {
	var started, stopped atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- superviseWorkLoops(ctx, []workLoop{
			blockingLoop("queue", &started, &stopped),
			blockingLoop("webhook", &started, &stopped),
			// The queue worker returns nil after its goroutines drain.
			{name: "nil-on-stop", run: func(loopCtx context.Context) error { <-loopCtx.Done(); return nil }},
		}, time.Minute)
	}()

	require.Eventually(t, func() bool { return started.Load() == 2 }, 5*time.Second, time.Millisecond)
	cancel()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("supervisor did not stop after cancellation")
	}
	assert.Equal(t, int32(2), stopped.Load())
}

func TestSuperviseWorkLoopsCancelsTheRestWhenOneLoopFails(t *testing.T) {
	var started, stopped atomic.Int32
	want := errors.New("delivery store unreachable")
	fail := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- superviseWorkLoops(context.Background(), []workLoop{
			blockingLoop("queue", &started, &stopped),
			blockingLoop("notification", &started, &stopped),
			{name: "webhook", run: func(context.Context) error { <-fail; return want }},
		}, time.Minute)
	}()

	require.Eventually(t, func() bool { return started.Load() == 2 }, 5*time.Second, time.Millisecond)
	close(fail)
	select {
	case err := <-done:
		require.ErrorIs(t, err, want)
		assert.ErrorContains(t, err, `worker loop "webhook" failed`)
	case <-time.After(5 * time.Second):
		t.Fatal("supervisor did not stop after a loop failed")
	}
	assert.Equal(t, int32(2), stopped.Load(), "the surviving loops were canceled and awaited")
}

func TestSuperviseWorkLoopsTreatsAnEarlyExitAsFailure(t *testing.T) {
	var started, stopped atomic.Int32
	err := superviseWorkLoops(context.Background(), []workLoop{
		blockingLoop("queue", &started, &stopped),
		{name: "schedule", run: func(context.Context) error { return nil }},
	}, time.Minute)
	assert.ErrorContains(t, err, `worker loop "schedule" stopped unexpectedly`)

	// A loop that reports cancellation before shutdown was requested also failed.
	err = superviseWorkLoops(context.Background(), []workLoop{
		{name: "webhook", run: func(context.Context) error { return context.Canceled }},
	}, time.Minute)
	assert.ErrorContains(t, err, `worker loop "webhook" failed`)
}

func TestSuperviseWorkLoopsContainsAPanic(t *testing.T) {
	var started, stopped atomic.Int32
	err := superviseWorkLoops(context.Background(), []workLoop{
		blockingLoop("queue", &started, &stopped),
		{name: "notification", run: func(context.Context) error { panic("nil dispatcher") }},
	}, time.Minute)
	require.Error(t, err)
	assert.ErrorContains(t, err, `worker loop "notification" failed: panic: nil dispatcher`)
	assert.Equal(t, started.Load(), stopped.Load(), "the surviving loop was canceled and awaited")
}

func TestSuperviseWorkLoopsStopsWaitingAfterTheGracePeriod(t *testing.T) {
	stuck := make(chan struct{})
	t.Cleanup(func() { close(stuck) })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := superviseWorkLoops(ctx, []workLoop{
		{name: "queue", run: func(context.Context) error { <-stuck; return nil }},
	}, 20*time.Millisecond)
	assert.ErrorContains(t, err, "1 worker loop(s) did not stop within 20ms")

	assert.Error(t, superviseWorkLoops(context.Background(), nil, time.Second))
}

func TestStartWebhookWorkerStopsCleanlyOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var batches atomic.Int32
	worker := webhookWorkerFunc(func(context.Context, int) (int, error) {
		batches.Add(1)
		cancel()
		return 0, nil
	})
	_, err := startWebhookWorker(ctx, worker, webhookWorkerConfig{Batch: defaultWebhookWorkerBatch, Poll: defaultWebhookWorkerPoll})
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, int32(1), batches.Load())

	_, err = startWebhookWorker(context.Background(), nil, webhookWorkerConfig{})
	assert.ErrorIs(t, err, errWebhookRuntimeUnavailable)
}

func TestWorkShutdownGraceCoversTheQueueWorkerTimeout(t *testing.T) {
	cfg := &config.Config{}
	cfg.Queue.WorkerTimeout = 90 * time.Second
	assert.Equal(t, 90*time.Second+workShutdownMargin, workShutdownGrace(cfg))
	cfg.Queue.WorkerTimeout = 0
	assert.Equal(t, 60*time.Second+workShutdownMargin, workShutdownGrace(cfg))
}
