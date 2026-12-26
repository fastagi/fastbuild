package infra_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/fastagi/fastbuild/api/database/migrations"
	"github.com/fastagi/fastbuild/api/internal/bootstrap/schedules"
	"github.com/fastagi/fastbuild/api/internal/capabilities/workflow"
	"github.com/fastagi/fastbuild/api/internal/capabilities/workflow/durable"
	"github.com/fastagi/fastbuild/api/internal/infra"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
	"github.com/fastagi/fastbuild/api/internal/infra/database"
	testplatform "github.com/fastagi/fastbuild/api/internal/infra/testing"
)

// openDurableWorkflowSchema creates the queue and run tables with the frozen production
// migrations, so the engine's SQL is proven against the schema deployments really get.
func openDurableWorkflowSchema(t *testing.T) *gorm.DB {
	t.Helper()
	db := testplatform.OpenPostgres(t, nil)
	for _, name := range []string{
		"2026_07_31_000000_create_workflow_tasks_table",
		"2026_12_06_000000_create_workflow_runs_tables",
		"2026_12_26_010000_add_workflow_task_debounce",
		"2026_12_27_030000_create_workflow_batches_table",
		"2026_12_27_040000_create_workflow_queue_pauses_table",
	} {
		migration, ok := migrations.All()[name]
		require.True(t, ok, name)
		require.NoError(t, migration.Up(db), name)
	}
	return db
}

func durableWorkflowConfig() *config.Config {
	cfg := &config.Config{}
	cfg.Queue.Driver = "postgres"
	cfg.Queue.DefaultQueue = "default"
	cfg.Queue.LeaseDuration = 90 * time.Second
	cfg.Queue.WorkerTimeout = 60 * time.Second
	return cfg
}

type signup struct {
	Email string `json:"email"`
}

func TestPostgresDurableWorkflowsRunOnTheMigratedSchemaAndFollowTransactions(t *testing.T) {
	db := openDurableWorkflowSchema(t)
	cfg := durableWorkflowConfig()

	// The same composition the server and the workers use: the provider builds the engine on the
	// process queue, and the queue driver joins database.RunInTransaction.
	engine, err := infra.NewDurableWorkflows(cfg, db)
	require.NoError(t, err)
	require.NotNil(t, engine)
	manager, err := workflow.Bootstrap(workflow.QueueRuntimeConfig{
		Driver: cfg.Queue.Driver, DefaultQueue: cfg.Queue.DefaultQueue, Database: db,
		TransactionResolver: database.TransactionFromContext, AfterCommit: database.AfterCommit,
	})
	require.NoError(t, err)

	onboarding := durable.Register(engine, "onboarding", func(run *durable.Run, in signup) (string, error) {
		if _, stepErr := durable.Do(run, "welcome", func(context.Context) (string, error) {
			return "welcome " + in.Email, nil
		}); stepErr != nil {
			return "", stepErr
		}
		if sleepErr := durable.Sleep(run, "settle", 30*time.Millisecond); sleepErr != nil {
			return "", sleepErr
		}
		confirm, tokenErr := durable.NewToken[string](run, "confirm-email", time.Hour)
		if tokenErr != nil {
			return "", tokenErr
		}
		code, waitErr := confirm.Wait(run)
		if waitErr != nil {
			return "", waitErr
		}
		return in.Email + " confirmed with " + code, nil
	})
	outcomes := durable.Register(engine, "outcomes", func(run *durable.Run, fail bool) (string, error) {
		if fail {
			_, stepErr := durable.Do(run, "explode", func(context.Context) (string, error) {
				return "", durable.Fatal(errors.New("no retry"))
			})
			return "", stepErr
		}
		quick, tokenErr := durable.NewToken[string](run, "quick", 40*time.Millisecond)
		if tokenErr != nil {
			return "", tokenErr
		}
		if _, waitErr := quick.Wait(run); !errors.Is(waitErr, durable.ErrWaitTimedOut) {
			return "", waitErr
		}
		return "timed out as expected", nil
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	worker := manager.NewWorker(workflow.WorkerConfig{Queue: "default", Concurrency: 2, Sleep: 10 * time.Millisecond, Timeout: 10 * time.Second})
	require.NoError(t, worker.Start(ctx))
	defer worker.Stop()

	statusOf := func(runID string) durable.Status {
		detail, getErr := engine.Get(ctx, runID)
		if getErr != nil {
			return ""
		}
		return detail.Status
	}
	eventually := func(runID string, want durable.Status) {
		t.Helper()
		require.Eventually(t, func() bool { return statusOf(runID) == want }, 10*time.Second, 10*time.Millisecond,
			"run %s did not reach %s", runID, want)
	}
	count := func(table string) int64 {
		var rows int64
		require.NoError(t, db.Raw("SELECT count(*) FROM "+table).Scan(&rows).Error)
		return rows
	}

	// A run started inside a transaction that rolls back never exists, and neither does its job.
	rollback := errors.New("user insert failed")
	var ghost string
	err = database.RunInTransaction(ctx, db, func(txCtx context.Context) error {
		id, startErr := onboarding.Start(txCtx, signup{Email: "ghost@example.test"})
		require.NoError(t, startErr)
		ghost = id
		return rollback
	})
	require.ErrorIs(t, err, rollback)
	_, err = engine.Get(ctx, ghost)
	require.ErrorIs(t, err, durable.ErrRunNotFound)
	require.Zero(t, count("workflow_runs"))
	require.Zero(t, count("workflow_tasks"))

	// A run started inside a transaction that commits is picked up by the worker.
	var runID string
	err = database.RunInTransaction(ctx, db, func(txCtx context.Context) error {
		id, created, startErr := onboarding.StartOnce(txCtx, "signup:ada", signup{Email: "ada@example.test"})
		require.NoError(t, startErr)
		require.True(t, created)
		runID = id
		return nil
	})
	require.NoError(t, err)
	eventually(runID, durable.StatusWaiting)

	detail, err := engine.Get(ctx, runID)
	require.NoError(t, err)
	var tokenID string
	for _, step := range detail.Steps {
		if step.Name == "confirm-email" {
			tokenID = step.TokenID
		}
	}
	require.NotEmpty(t, tokenID)

	// A resume inside a transaction that rolls back delivers nothing.
	err = database.RunInTransaction(ctx, db, func(txCtx context.Context) error {
		result, resumeErr := durable.Resume(txCtx, engine, tokenID, "000000")
		require.NoError(t, resumeErr)
		require.Equal(t, durable.ResumeDelivered, result)
		return rollback
	})
	require.ErrorIs(t, err, rollback)
	time.Sleep(100 * time.Millisecond) // give a wrongly enqueued job time to show itself
	require.Equal(t, durable.StatusWaiting, statusOf(runID))

	// The same resume inside a transaction that commits wakes the run.
	err = database.RunInTransaction(ctx, db, func(txCtx context.Context) error {
		result, resumeErr := durable.Resume(txCtx, engine, tokenID, "424242")
		require.NoError(t, resumeErr)
		require.Equal(t, durable.ResumeDelivered, result)
		return nil
	})
	require.NoError(t, err)
	eventually(runID, durable.StatusCompleted)
	out, _, err := onboarding.Result(ctx, runID)
	require.NoError(t, err)
	assert.Equal(t, "ada@example.test confirmed with 424242", out)

	// The remaining statuses pass the schema's check constraints too.
	failed, err := outcomes.Start(ctx, true)
	require.NoError(t, err)
	timedOut, err := outcomes.Start(ctx, false)
	require.NoError(t, err)
	canceled, err := onboarding.Start(ctx, signup{Email: "bob@example.test"})
	require.NoError(t, err)
	eventually(failed, durable.StatusFailed)
	eventually(timedOut, durable.StatusCompleted)
	eventually(canceled, durable.StatusWaiting)
	require.NoError(t, engine.Cancel(ctx, canceled))
	require.Equal(t, durable.StatusCanceled, statusOf(canceled))

	require.NoError(t, engine.Retry(ctx, failed))
	eventually(failed, durable.StatusFailed)
	deleted, err := engine.Prune(ctx, time.Now().Add(time.Hour), 100)
	require.NoError(t, err)
	assert.EqualValues(t, 4, deleted)
	assert.Zero(t, count("workflow_run_steps"), "steps are deleted with their runs")
}

type countedJob struct {
	Fail bool `json:"fail"`
}

func (j *countedJob) Handle(context.Context) error {
	if j.Fail {
		return errors.New("job failed")
	}
	return nil
}
func (*countedJob) MaxRetries() int { return 1 }

type batchReport struct{}

func (batchReport) Handle(context.Context) error { return nil }

func TestPostgresBatchesAndPausesRunOnTheMigratedSchema(t *testing.T) {
	db := openDurableWorkflowSchema(t)
	manager := workflow.NewQueueManager()
	driver, err := workflow.NewPostgresDriver(db, workflow.WithTransactionResolver(database.TransactionFromContext))
	require.NoError(t, err)
	manager.RegisterDriver("postgres", driver)
	require.NoError(t, manager.SetDefaultDriver("postgres"))
	manager.RegisterJob(&countedJob{})
	manager.RegisterJob(&batchReport{})
	ctx := context.Background()

	options := workflow.BatchOptions{Name: "report", AllowFailures: true, Completion: &batchReport{}, CompletionOn: workflow.BatchAlways}
	rollback := errors.New("business failure")
	var id string
	err = database.RunInTransaction(ctx, db, func(txCtx context.Context) error {
		id, err = manager.DispatchBatch(txCtx, options, &countedJob{})
		require.NoError(t, err)
		return rollback
	})
	require.ErrorIs(t, err, rollback)
	_, err = manager.FindBatch(ctx, id)
	require.ErrorIs(t, err, workflow.ErrBatchNotFound)
	require.NoError(t, database.RunInTransaction(ctx, db, func(txCtx context.Context) error {
		var dispatchErr error
		id, dispatchErr = manager.DispatchBatch(txCtx, options, &countedJob{}, &countedJob{Fail: true})
		return dispatchErr
	}))

	require.NoError(t, manager.PauseQueue(ctx, "default", time.Time{}))
	worker := manager.NewWorker(workflow.WorkerConfig{
		Queue: "default", Concurrency: 2, Sleep: 10 * time.Millisecond, Timeout: 10 * time.Second,
		FailedJobHandler: func(context.Context, *workflow.JobPayload, error) {},
	})
	require.NoError(t, worker.Start(ctx))
	defer worker.Stop()
	time.Sleep(60 * time.Millisecond)
	batch, err := manager.FindBatch(ctx, id)
	require.NoError(t, err)
	require.Equal(t, 2, batch.Pending, "a paused queue starts nothing")
	resumed, err := manager.ResumeQueue(ctx, "default")
	require.NoError(t, err)
	require.True(t, resumed)

	require.Eventually(t, func() bool {
		var completed int64
		require.NoError(t, db.Raw("SELECT count(*) FROM workflow_tasks WHERE status = 'completed' AND payload->>'type' = 'batchReport'").Scan(&completed).Error)
		return completed == 1
	}, 10*time.Second, 10*time.Millisecond)
	batch, err = manager.FindBatch(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, [3]int{2, 1, 1}, [3]int{batch.Total, batch.Succeeded, batch.Failed})

	deleted, err := schedules.PruneWorkflowTasks(ctx, driver, -time.Hour, 100)
	require.NoError(t, err)
	assert.EqualValues(t, 3, deleted)
	_, err = manager.FindBatch(ctx, id)
	require.ErrorIs(t, err, workflow.ErrBatchNotFound)
}

func TestDurableWorkflowsAreUnavailableWithoutADatabase(t *testing.T) {
	engine, err := infra.NewDurableWorkflows(durableWorkflowConfig(), nil)
	require.NoError(t, err)
	require.Nil(t, engine)
	_, err = engine.Recover(context.Background(), 1)
	require.ErrorIs(t, err, durable.ErrUnavailable)
}
