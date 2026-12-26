package database_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/fastagi/fastbuild/api/internal/capabilities/workflow"
	"github.com/fastagi/fastbuild/api/internal/infra/database"
	"github.com/fastagi/fastbuild/api/internal/infra/events"
	testplatform "github.com/fastagi/fastbuild/api/internal/infra/testing"
)

type transactionProbePO struct {
	ID   uint `gorm:"primaryKey"`
	Note string
}

func (transactionProbePO) TableName() string { return "transaction_probes" }

type transactionTestContextKey struct{}

var errTransactionTestRollback = errors.New("business failure")

// observer pins a second connection so visibility is judged from outside the transaction.
type observer struct {
	mu   sync.Mutex
	conn *sql.Conn
}

func openObserver(t *testing.T, db *gorm.DB) *observer {
	t.Helper()
	sqlDB, err := db.DB()
	require.NoError(t, err)
	conn, err := sqlDB.Conn(context.Background())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return &observer{conn: conn}
}

// countFrom is safe from handler goroutines: one connection runs one query at a time, and a
// failure is reported without stopping the calling goroutine.
func countFrom(t *testing.T, o *observer, table string) int {
	t.Helper()
	o.mu.Lock()
	defer o.mu.Unlock()
	count := -1
	assert.NoError(t, o.conn.QueryRowContext(context.Background(), "SELECT count(*) FROM "+table).Scan(&count))
	return count
}

func insertProbe(t *testing.T, ctx context.Context, db *gorm.DB, note string) {
	t.Helper()
	require.NoError(t, database.ResolveContextDB(ctx, db).Create(&transactionProbePO{Note: note}).Error)
}

func TestRunInTransactionRunsHooksOnceAfterTheCommitIsVisible(t *testing.T) {
	db := testplatform.OpenPostgres(t, nil, &transactionProbePO{})
	observer := openObserver(t, db)
	requestCtx, cancel := context.WithCancel(context.WithValue(context.Background(), transactionTestContextKey{}, "request-1"))
	defer cancel()

	var order []string
	err := database.RunInTransaction(requestCtx, db, func(ctx context.Context) error {
		insertProbe(t, ctx, db, "committed")
		for _, name := range []string{"first", "second"} {
			database.AfterCommit(ctx, func(hookCtx context.Context) {
				order = append(order, name)
				assert.Equal(t, 1, countFrom(t, observer, "transaction_probes"), "the row must be visible before a hook runs")
				_, bound := database.TransactionFromContext(hookCtx)
				assert.False(t, bound, "a hook must not see the finished transaction")
				assert.Nil(t, hookCtx.Done(), "a hook must not be canceled with the request")
				assert.Equal(t, "request-1", hookCtx.Value(transactionTestContextKey{}))
			})
		}
		assert.Empty(t, order, "hooks must wait for the commit")
		assert.Zero(t, countFrom(t, observer, "transaction_probes"), "uncommitted rows must stay invisible")
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"first", "second"}, order)
}

func TestRunInTransactionDiscardsHooksOnRollbackAndPanic(t *testing.T) {
	db := testplatform.OpenPostgres(t, nil, &transactionProbePO{})
	observer := openObserver(t, db)
	var ran atomic.Int32

	err := database.RunInTransaction(context.Background(), db, func(ctx context.Context) error {
		insertProbe(t, ctx, db, "rolled-back")
		database.AfterCommit(ctx, func(context.Context) { ran.Add(1) })
		return errTransactionTestRollback
	})
	require.ErrorIs(t, err, errTransactionTestRollback)

	assert.PanicsWithValue(t, "boom", func() {
		_ = database.RunInTransaction(context.Background(), db, func(ctx context.Context) error {
			insertProbe(t, ctx, db, "panicked")
			database.AfterCommit(ctx, func(context.Context) { ran.Add(1) })
			panic("boom")
		})
	})

	assert.Zero(t, ran.Load())
	assert.Zero(t, countFrom(t, observer, "transaction_probes"))
}

func TestNestedTransactionOwnersShareTheOutermostHooks(t *testing.T) {
	db := testplatform.OpenPostgres(t, nil, &transactionProbePO{})
	observer := openObserver(t, db)

	var order []string
	err := database.RunInTransaction(context.Background(), db, func(outer context.Context) error {
		outerTx, _ := database.TransactionFromContext(outer)
		database.AfterCommit(outer, func(context.Context) { order = append(order, "outer") })

		require.NoError(t, database.RunInTransaction(outer, db, func(inner context.Context) error {
			innerTx, _ := database.TransactionFromContext(inner)
			assert.Same(t, outerTx, innerTx, "a nested owner joins the active transaction")
			insertProbe(t, inner, db, "joined")
			database.AfterCommit(inner, func(context.Context) { order = append(order, "joined") })
			return nil
		}))

		require.NoError(t, database.RunInSavepoint(outer, db, func(inner context.Context) error {
			insertProbe(t, inner, db, "savepoint-kept")
			database.AfterCommit(inner, func(context.Context) { order = append(order, "savepoint-kept") })
			return nil
		}))

		savepointErr := database.RunInSavepoint(outer, db, func(inner context.Context) error {
			insertProbe(t, inner, db, "savepoint-discarded")
			database.AfterCommit(inner, func(context.Context) { order = append(order, "savepoint-discarded") })
			return errTransactionTestRollback
		})
		require.ErrorIs(t, savepointErr, errTransactionTestRollback)

		// The outer transaction survives the failed savepoint.
		insertProbe(t, outer, db, "after-savepoint")
		assert.Empty(t, order, "no nested owner may run hooks before the outermost commit")
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"outer", "joined", "savepoint-kept"}, order)

	var notes []string
	require.NoError(t, db.Model(&transactionProbePO{}).Order("id").Pluck("note", &notes).Error)
	assert.Equal(t, []string{"joined", "savepoint-kept", "after-savepoint"}, notes)
	assert.Equal(t, 3, countFrom(t, observer, "transaction_probes"))
}

func TestNestedHooksAreDiscardedWhenTheOutermostTransactionRollsBack(t *testing.T) {
	db := testplatform.OpenPostgres(t, nil, &transactionProbePO{})
	var ran atomic.Int32

	err := database.RunInTransaction(context.Background(), db, func(outer context.Context) error {
		require.NoError(t, database.RunInSavepoint(outer, db, func(inner context.Context) error {
			database.AfterCommit(inner, func(context.Context) { ran.Add(1) })
			return nil
		}))
		return errTransactionTestRollback
	})
	require.ErrorIs(t, err, errTransactionTestRollback)
	assert.Zero(t, ran.Load())
}

func TestAfterCommitHookPanicDoesNotStopLaterHooks(t *testing.T) {
	db := testplatform.OpenPostgres(t, nil, &transactionProbePO{})
	var order []string

	err := database.RunInTransaction(context.Background(), db, func(ctx context.Context) error {
		database.AfterCommit(ctx, func(context.Context) { order = append(order, "before") })
		database.AfterCommit(ctx, func(context.Context) { panic("hook failure") })
		database.AfterCommit(ctx, func(context.Context) { order = append(order, "after") })
		return nil
	})
	require.NoError(t, err, "a hook panic must not fail the committed transaction")
	assert.Equal(t, []string{"before", "after"}, order)
}

func TestAfterCommitRunsImmediatelyWithoutAnOwnedTransaction(t *testing.T) {
	db := testplatform.OpenPostgres(t, nil, &transactionProbePO{})

	plain := context.WithValue(context.Background(), transactionTestContextKey{}, "plain")
	ran := false
	database.AfterCommit(plain, func(ctx context.Context) {
		ran = true
		assert.Equal(t, plain, ctx, "outside a transaction the context is passed through unchanged")
	})
	assert.True(t, ran)

	// A transaction bound with the low-level helper has no owner: the hook is not dropped.
	legacyRan := false
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		ctx := database.ContextWithTransaction(context.Background(), tx)
		database.AfterCommit(ctx, func(context.Context) { legacyRan = true })
		assert.True(t, legacyRan, "a hook under an unowned transaction runs immediately")
		return database.RunInTransaction(ctx, db, func(joined context.Context) error {
			joinedRan := false
			database.AfterCommit(joined, func(context.Context) { joinedRan = true })
			assert.True(t, joinedRan)
			return nil
		})
	}))

	// A context that outlived its transaction must not swallow the hook either.
	var leaked context.Context
	require.NoError(t, database.RunInTransaction(context.Background(), db, func(ctx context.Context) error {
		leaked = ctx
		return nil
	}))
	leakedRan := false
	database.AfterCommit(leaked, func(context.Context) { leakedRan = true })
	assert.True(t, leakedRan)
}

func TestRunInTransactionRejectsMissingArguments(t *testing.T) {
	noop := func(context.Context) error { return nil }
	require.ErrorIs(t, database.RunInTransaction(context.Background(), nil, noop), database.ErrTransactionDatabaseRequired)
	require.ErrorIs(t, database.RunInSavepoint(context.Background(), nil, noop), database.ErrTransactionDatabaseRequired)
	db := testplatform.OpenPostgres(t, nil)
	require.ErrorIs(t, database.RunInTransaction(context.Background(), db, nil), database.ErrTransactionCallbackRequired)
	require.ErrorIs(t, database.RunInSavepoint(context.Background(), db, nil), database.ErrTransactionCallbackRequired)
}

type transactionTestEvent struct{ name string }

func (e transactionTestEvent) EventName() string     { return e.name }
func (e transactionTestEvent) OccurredAt() time.Time { return time.Unix(0, 0).UTC() }

func TestEventBusDefersAsyncHandlersUntilCommit(t *testing.T) {
	db := testplatform.OpenPostgres(t, nil, &transactionProbePO{})
	observer := openObserver(t, db)
	bus := events.NewEventBus(events.WithAfterCommit(database.AfterCommit))

	asyncSeen := make(chan int, 8)
	var syncBound []bool
	bus.Subscribe("probe.created", func(ctx context.Context, _ events.Event) error {
		_, bound := database.TransactionFromContext(ctx)
		syncBound = append(syncBound, bound)
		return nil
	})
	bus.Subscribe("probe.*", func(ctx context.Context, _ events.Event) error {
		_, bound := database.TransactionFromContext(ctx)
		assert.False(t, bound, "an async handler must not see the finished transaction")
		asyncSeen <- countFrom(t, observer, "transaction_probes")
		return nil
	}, events.WithAsync())

	publishBoth := func(ctx context.Context) {
		require.NoError(t, bus.Publish(ctx, transactionTestEvent{name: "probe.created"}))
		bus.PublishAsync(ctx, transactionTestEvent{name: "probe.queued"})
	}

	err := database.RunInTransaction(context.Background(), db, func(ctx context.Context) error {
		insertProbe(t, ctx, db, "rolled-back")
		publishBoth(ctx)
		return errTransactionTestRollback
	})
	require.ErrorIs(t, err, errTransactionTestRollback)
	assert.Equal(t, []bool{true}, syncBound, "a sync handler runs inline, inside the publisher's transaction")

	require.NoError(t, database.RunInTransaction(context.Background(), db, func(ctx context.Context) error {
		insertProbe(t, ctx, db, "committed")
		publishBoth(ctx)
		select {
		case <-asyncSeen:
			t.Error("an async handler ran before the commit")
		case <-time.After(100 * time.Millisecond):
		}
		return nil
	}))
	for range 2 {
		select {
		case visible := <-asyncSeen:
			assert.Equal(t, 1, visible, "async handlers must observe the committed row")
		case <-time.After(5 * time.Second):
			t.Fatal("an async delivery did not run after the commit")
		}
	}

	// Outside a transaction both paths deliver right away, as before.
	publishBoth(context.Background())
	for range 2 {
		select {
		case <-asyncSeen:
		case <-time.After(5 * time.Second):
			t.Fatal("an async delivery outside a transaction did not run")
		}
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, bus.Shutdown(shutdownCtx), "rolled-back deliveries must not keep Shutdown waiting")
	select {
	case <-asyncSeen:
		t.Fatal("a rolled-back transaction delivered an async event")
	default:
	}
	assert.Equal(t, []bool{true, true, false}, syncBound)
}

func openWorkflowTasks(t *testing.T) *gorm.DB {
	t.Helper()
	// The isolated schema comes from the shared helper. The pool is separate because the helper
	// forces the simple protocol, which cannot bind the driver's []byte payload to jsonb.
	isolated := testplatform.OpenPostgres(t, nil)
	var schema string
	require.NoError(t, isolated.Raw("SELECT current_schema()").Scan(&schema).Error)
	parsed, err := url.Parse(os.Getenv(testplatform.TestPostgresDSNEnv))
	require.NoError(t, err)
	parameters := parsed.Query()
	parameters.Set("search_path", schema)
	parsed.RawQuery = parameters.Encode()
	db, err := gorm.Open(postgres.Open(parsed.String()), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(2)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(&workflow.TaskPO{}, &workflow.BatchPO{}, &workflow.QueuePausePO{}, &transactionProbePO{}))
	require.NoError(t, db.Exec(`CREATE UNIQUE INDEX idx_workflow_tasks_queue_idempotency ON workflow_tasks (queue, idempotency_key) WHERE idempotency_key IS NOT NULL`).Error)
	return db
}

func workflowPayload(t *testing.T, key string) []byte {
	t.Helper()
	payload, err := json.Marshal(workflow.JobPayload{
		ID: uuid.NewString(), Type: "transactionTestJob", Data: json.RawMessage(`{"value":1}`),
		MaxRetries: 3, IdempotencyKey: key, CreatedAt: time.Now().UTC(),
	})
	require.NoError(t, err)
	return payload
}

func TestPostgresQueueEnqueueCommitsAndRollsBackWithTheBusinessWrite(t *testing.T) {
	db := openWorkflowTasks(t)
	observer := openObserver(t, db)
	driver, err := workflow.NewPostgresDriver(db, workflow.WithTransactionResolver(database.TransactionFromContext))
	require.NoError(t, err)

	err = database.RunInTransaction(context.Background(), db, func(ctx context.Context) error {
		insertProbe(t, ctx, db, "rolled-back")
		require.NoError(t, driver.Push(ctx, "billing", workflowPayload(t, "")))
		return errTransactionTestRollback
	})
	require.ErrorIs(t, err, errTransactionTestRollback)
	assert.Zero(t, countFrom(t, observer, "workflow_tasks"), "a rolled-back transaction must leave no queued task")

	var first string
	require.NoError(t, database.RunInTransaction(context.Background(), db, func(ctx context.Context) error {
		insertProbe(t, ctx, db, "committed")
		var pushErr error
		first, pushErr = driver.PushTask(ctx, "billing", workflowPayload(t, "invoice:7"))
		require.NoError(t, pushErr)
		assert.Zero(t, countFrom(t, observer, "workflow_tasks"), "the task must stay invisible until the commit")

		// A duplicate key must neither fail nor abort the caller's transaction.
		duplicate, pushErr := driver.PushTask(ctx, "billing", workflowPayload(t, "invoice:7"))
		require.NoError(t, pushErr)
		assert.Equal(t, first, duplicate)

		conflicting, marshalErr := json.Marshal(workflow.JobPayload{
			ID: uuid.NewString(), Type: "transactionTestJob", Data: json.RawMessage(`{"value":2}`),
			MaxRetries: 3, IdempotencyKey: "invoice:7", CreatedAt: time.Now().UTC(),
		})
		require.NoError(t, marshalErr)
		_, pushErr = driver.PushTask(ctx, "billing", conflicting)
		require.ErrorIs(t, pushErr, workflow.ErrIdempotencyConflict)

		insertProbe(t, ctx, db, "still-usable")
		return nil
	}))
	assert.Equal(t, 1, countFrom(t, observer, "workflow_tasks"))
	assert.Equal(t, 2, countFrom(t, observer, "transaction_probes"))

	// A key committed by an earlier transaction is found from inside a later one.
	require.NoError(t, database.RunInTransaction(context.Background(), db, func(ctx context.Context) error {
		again, pushErr := driver.PushTask(ctx, "billing", workflowPayload(t, "invoice:7"))
		require.NoError(t, pushErr)
		assert.Equal(t, first, again)
		insertProbe(t, ctx, db, "after-committed-duplicate")
		return nil
	}))
	assert.Equal(t, 1, countFrom(t, observer, "workflow_tasks"))
}

type transactionTestJob struct {
	Value int `json:"value"`
}

var transactionTestJobRuns atomic.Int32

func (transactionTestJob) Handle(context.Context) error {
	transactionTestJobRuns.Add(1)
	return nil
}

func TestInProcessQueueDriversPushAfterCommit(t *testing.T) {
	db := testplatform.OpenPostgres(t, nil, &transactionProbePO{})
	ctx := context.Background()

	memory := workflow.NewMemoryDriver(4, workflow.WithAfterCommit(database.AfterCommit))
	t.Cleanup(func() { _ = memory.Close() })
	size := func() int64 {
		value, err := memory.Size(ctx, "mail")
		require.NoError(t, err)
		return value
	}

	err := database.RunInTransaction(ctx, db, func(txCtx context.Context) error {
		require.NoError(t, memory.Push(txCtx, "mail", workflowPayload(t, "")))
		assert.Zero(t, size())
		return errTransactionTestRollback
	})
	require.ErrorIs(t, err, errTransactionTestRollback)
	assert.Zero(t, size(), "a rolled-back transaction must leave no queued job")

	require.NoError(t, database.RunInTransaction(ctx, db, func(txCtx context.Context) error {
		require.NoError(t, memory.Push(txCtx, "mail", workflowPayload(t, "")))
		assert.Zero(t, size(), "the job must wait for the commit")
		return nil
	}))
	assert.EqualValues(t, 1, size())

	require.NoError(t, memory.Push(ctx, "mail", workflowPayload(t, "")))
	assert.EqualValues(t, 2, size(), "outside a transaction the push is immediate")

	manager := workflow.NewQueueManager()
	manager.RegisterDriver("sync", workflow.NewSyncDriver(workflow.WithAfterCommit(database.AfterCommit)))
	manager.RegisterJob(transactionTestJob{})
	transactionTestJobRuns.Store(0)

	err = database.RunInTransaction(ctx, db, func(txCtx context.Context) error {
		require.NoError(t, manager.Dispatch(txCtx, transactionTestJob{Value: 1}))
		return errTransactionTestRollback
	})
	require.ErrorIs(t, err, errTransactionTestRollback)
	assert.Zero(t, transactionTestJobRuns.Load(), "a rolled-back transaction must not execute the job")

	require.NoError(t, database.RunInTransaction(ctx, db, func(txCtx context.Context) error {
		require.NoError(t, manager.Dispatch(txCtx, transactionTestJob{Value: 1}))
		assert.Zero(t, transactionTestJobRuns.Load(), "the job must wait for the commit")
		return nil
	}))
	assert.EqualValues(t, 1, transactionTestJobRuns.Load())

	require.NoError(t, manager.Dispatch(ctx, transactionTestJob{Value: 1}))
	assert.EqualValues(t, 2, transactionTestJobRuns.Load())
}
