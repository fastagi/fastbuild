package commands

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/internal/bootstrap/schedules"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
	"github.com/fastagi/fastbuild/api/internal/infra/console"
)

func TestDefaultManifestsRegisterScheduleList(t *testing.T) {
	app := console.New("fastbuild", "test")
	RegisterManifests(app, DefaultManifests("test")...)

	assert.True(t, app.HasCommand("workflow:schedule:list"))
}

func TestScheduleListRowsShowCadenceOwnerAndEnablement(t *testing.T) {
	cfg := &config.Config{}
	cfg.Database.Enabled = true
	cfg.Queue.Driver = "postgres"
	cfg.Starters.Optional = []string{config.StarterWebhook}

	rows := scheduleListRows(schedules.Builtin(schedules.Dependencies{Config: cfg}))
	byName := map[string][]string{}
	for _, row := range rows {
		require.Len(t, row, 6)
		byName[row[0]] = row
	}

	assert.Equal(t,
		[]string{"webhook:prune", "daily at 03:37 UTC", "37 3 * * *", config.StarterWebhook, "yes", "OPTIONAL_STARTERS includes webhook"},
		byName["webhook:prune"],
	)
	assert.Equal(t, "yes", byName["workflow:prune"][4])
	assert.Equal(t,
		[]string{"workflow:runs:recover", "every minute", "* * * * *", "durable workflows", "yes", "DB_ENABLED=true"},
		byName["workflow:runs:recover"],
	)
	assert.Equal(t, "yes", byName["workflow:runs:prune"][4])
	assert.Equal(t, "yes", byName["auth-session:prune"][4])
	assert.Equal(t, "no", byName["asset:prune"][4])
	assert.Equal(t, "no", byName["usage:prune"][4])
	assert.Equal(t, "no", byName["ratelimit:prune"][4])
	assert.NotContains(t, byName, "audit:prune")
}

func TestScheduleListRejectsArguments(t *testing.T) {
	assert.Error(t, NewWorkflowScheduleListCommand().Run([]string{"--json"}))
}

func TestQueueWorkerConfigAppliesConfigurationThenFlags(t *testing.T) {
	cfg := &config.Config{}
	cfg.Queue.DefaultQueue = "default"
	cfg.Queue.WorkerConcurrency = 2
	cfg.Queue.WorkerTimeout = 45 * time.Second
	cfg.Queue.LeaseDuration = 90 * time.Second

	workerCfg, err := QueueWorkerConfig(cfg, nil)
	require.NoError(t, err)
	assert.Equal(t, "default", workerCfg.Queue)
	assert.Equal(t, 2, workerCfg.Concurrency)
	assert.Equal(t, 45*time.Second, workerCfg.Timeout)
	assert.Equal(t, 90*time.Second, workerCfg.LeaseDuration)
	assert.NotNil(t, workerCfg.ObserveQueue)

	workerCfg, err = QueueWorkerConfig(cfg, []string{"--queue=mail", "--concurrency=8"})
	require.NoError(t, err)
	assert.Equal(t, "mail", workerCfg.Queue)
	assert.Equal(t, 8, workerCfg.Concurrency)

	cfg.Queue.DefaultQueue = " "
	workerCfg, err = QueueWorkerConfig(cfg, nil)
	require.NoError(t, err)
	assert.Equal(t, "default", workerCfg.Queue)

	_, err = QueueWorkerConfig(cfg, []string{"--concurrency=many"})
	assert.Error(t, err)
}

func TestRunNotificationDeliveryLoopUsesWorkerDefaultsUntilCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	dispatcher := &cancelingNotificationDispatcher{cancel: cancel}

	processed, err := RunNotificationDeliveryLoop(ctx, dispatcher)
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, 3, processed)
	assert.Equal(t, []int{defaultNotificationWorkerBatch}, dispatcher.limits)

	_, err = RunNotificationDeliveryLoop(context.Background(), nil)
	assert.True(t, errors.Is(err, errNotificationDispatcherUnavailable))
}

type cancelingNotificationDispatcher struct {
	cancel context.CancelFunc
	limits []int
}

func (d *cancelingNotificationDispatcher) DispatchDue(_ context.Context, limit int) (int, error) {
	d.limits = append(d.limits, limit)
	d.cancel()
	return 3, nil
}
