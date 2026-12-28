package durable_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/fastagi/fastbuild/api/internal/capabilities/workflow"
	"github.com/fastagi/fastbuild/api/internal/capabilities/workflow/durable"
	"github.com/fastagi/fastbuild/api/internal/capabilities/workflow/durable/durabletest"
)

const (
	testLease = time.Minute
	testGrace = time.Minute
)

var schemaSequence atomic.Int64

type testTransactionKey struct{}

// testTransaction stands in for database.TransactionFromContext, which a capability test cannot
// import. internal/infra proves the same behavior with the real helpers.
func testTransaction(ctx context.Context) (*gorm.DB, bool) {
	tx, ok := ctx.Value(testTransactionKey{}).(*gorm.DB)
	return tx, ok && tx != nil
}

// inTransaction runs fn in a transaction bound to its context, or in a savepoint of the one
// already bound, like database.RunInSavepoint.
func inTransaction(db *gorm.DB) func(context.Context, func(context.Context) error) error {
	return func(ctx context.Context, fn func(context.Context) error) error {
		handle := db
		if tx, ok := testTransaction(ctx); ok {
			handle = tx
		}
		return handle.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			return fn(context.WithValue(ctx, testTransactionKey{}, tx))
		})
	}
}

// postgresHarness is one "process": a queue driver and an engine on a shared database and clock.
type postgresHarness struct {
	t      *testing.T
	db     *gorm.DB
	clock  *durabletest.Clock
	driver *workflow.PostgresDriver
	queue  *workflow.QueueManager
	engine *durable.Engine
}

func openDurablePostgres(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("FASTBUILD_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("FASTBUILD_TEST_POSTGRES_DSN is required for PostgreSQL durable workflow evidence")
	}
	quiet := &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)}
	admin, err := gorm.Open(postgres.Open(dsn), quiet)
	require.NoError(t, err)
	schema := fmt.Sprintf("durable_%d_%d_%d", os.Getpid(), time.Now().UnixNano(), schemaSequence.Add(1))
	require.NoError(t, admin.Exec("CREATE SCHEMA "+schema).Error)
	t.Cleanup(func() {
		admin.Exec("DROP SCHEMA IF EXISTS " + schema + " CASCADE")
		if pool, poolErr := admin.DB(); poolErr == nil {
			_ = pool.Close()
		}
	})

	schemaDSN := dsn + "&search_path=" + schema
	if !strings.Contains(dsn, "?") {
		schemaDSN = dsn + "?search_path=" + schema
	}
	// The simple protocol is the runtime default; jsonb binding must work under it.
	db, err := gorm.Open(postgres.New(postgres.Config{DSN: schemaDSN, PreferSimpleProtocol: true}), quiet)
	require.NoError(t, err)
	t.Cleanup(func() {
		if pool, poolErr := db.DB(); poolErr == nil {
			_ = pool.Close()
		}
	})
	require.NoError(t, db.AutoMigrate(&workflow.TaskPO{}, &workflow.BatchPO{}, &workflow.QueuePausePO{}))
	require.NoError(t, db.Exec(`CREATE UNIQUE INDEX idx_workflow_tasks_queue_idempotency ON workflow_tasks (queue, idempotency_key) WHERE idempotency_key IS NOT NULL`).Error)
	require.NoError(t, durable.MigrateForTest(db))
	return db
}

func newPostgresHarness(t *testing.T) *postgresHarness {
	t.Helper()
	db := openDurablePostgres(t)
	clock := durabletest.NewClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	return newProcess(t, db, clock)
}

func newProcess(t *testing.T, db *gorm.DB, clock *durabletest.Clock) *postgresHarness {
	t.Helper()
	driver, err := workflow.NewPostgresDriver(db,
		workflow.WithTransactionResolver(testTransaction), workflow.WithClock(clock.Now))
	require.NoError(t, err)
	queue := workflow.NewQueueManager()
	queue.RegisterDriver("postgres", driver)
	require.NoError(t, queue.SetDefaultDriver("postgres"))
	engine, err := durable.New(durable.Options{
		Database: db, Queue: queue, Clock: clock.Now,
		Transaction: testTransaction, RunInTransaction: inTransaction(db),
		LeaseDuration: testLease, RecoveryGrace: testGrace,
	})
	require.NoError(t, err)
	return &postgresHarness{t: t, db: db, clock: clock, driver: driver, queue: queue, engine: engine}
}

// restart returns a new process on the same database and clock. Nothing is carried over in
// memory; the caller registers its workflows again.
func (h *postgresHarness) restart() *postgresHarness {
	return newProcess(h.t, h.db, h.clock)
}

// claimAdvance claims the next due queue job and returns the run it advances.
func (h *postgresHarness) claimAdvance() (*workflow.DurableClaim, string, bool) {
	h.t.Helper()
	claim, err := h.driver.Claim(context.Background(), "default", testLease)
	if errors.Is(err, workflow.ErrQueueEmpty) {
		return nil, "", false
	}
	require.NoError(h.t, err)
	var envelope workflow.JobPayload
	require.NoError(h.t, json.Unmarshal(claim.Payload, &envelope))
	require.Equal(h.t, "DurableRunAdvance", envelope.Type)
	var job struct {
		RunID string `json:"run_id"`
	}
	require.NoError(h.t, json.Unmarshal(envelope.Data, &job))
	return claim, job.RunID, true
}

// drain works like a queue worker without the polling: it runs every due job to its end and
// returns how many it ran.
func (h *postgresHarness) drain() int {
	h.t.Helper()
	ctx := context.Background()
	jobs := 0
	for {
		claim, runID, ok := h.claimAdvance()
		if !ok {
			return jobs
		}
		jobs++
		require.Less(h.t, jobs, 200, "queue does not drain")
		if err := h.engine.Advance(ctx, runID); err != nil {
			require.NoError(h.t, h.driver.Retry(ctx, claim, claim.Payload, h.clock.Now().Add(5*time.Second), err))
			continue
		}
		require.NoError(h.t, h.driver.Complete(ctx, claim))
	}
}

// crash runs fn on a goroutine that is expected to die inside it (runtime.Goexit), the way a
// killed worker stops: no deferred bookkeeping of the engine reaches the database.
func crash(t *testing.T, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("simulated crash did not finish")
	}
}

func (h *postgresHarness) detail(runID string) durable.RunDetail {
	h.t.Helper()
	detail, err := h.engine.Get(context.Background(), runID)
	require.NoError(h.t, err)
	return detail
}

func (h *postgresHarness) step(runID, name string) durable.StepSummary {
	h.t.Helper()
	for _, step := range h.detail(runID).Steps {
		if step.Name == name {
			return step
		}
	}
	h.t.Fatalf("run %s has no step %q", runID, name)
	return durable.StepSummary{}
}

func (h *postgresHarness) count(table, where string, args ...any) int64 {
	h.t.Helper()
	var count int64
	require.NoError(h.t, h.db.Raw("SELECT count(*) FROM "+table+" WHERE "+where, args...).Scan(&count).Error)
	return count
}
