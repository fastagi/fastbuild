package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestPostgresDriverUsesFencedMultiReplicaClaims(t *testing.T) {
	db := openWorkflowPostgres(t)
	driverA, err := NewPostgresDriver(db)
	require.NoError(t, err)
	driverB, err := NewPostgresDriver(db)
	require.NoError(t, err)

	payload := workflowTestPayload(t, uuid.NewString(), "")
	require.NoError(t, driverA.Push(context.Background(), "default", payload))

	claims := make(chan *DurableClaim, 2)
	errs := make(chan error, 2)
	var wait sync.WaitGroup
	for _, driver := range []*PostgresDriver{driverA, driverB} {
		wait.Add(1)
		go func(candidate *PostgresDriver) {
			defer wait.Done()
			claim, claimErr := candidate.Claim(context.Background(), "default", time.Minute)
			claims <- claim
			errs <- claimErr
		}(driver)
	}
	wait.Wait()
	close(claims)
	close(errs)

	claimed := make([]*DurableClaim, 0, 1)
	for claim := range claims {
		if claim != nil {
			claimed = append(claimed, claim)
		}
	}
	require.Len(t, claimed, 1)
	var emptyCount int
	for claimErr := range errs {
		if errors.Is(claimErr, ErrQueueEmpty) {
			emptyCount++
		} else {
			require.NoError(t, claimErr)
		}
	}
	assert.Equal(t, 1, emptyCount)
	require.NoError(t, driverA.Complete(context.Background(), claimed[0]))
}

func TestPostgresDriverRejectsStaleFencingToken(t *testing.T) {
	db := openWorkflowPostgres(t)
	driver, err := NewPostgresDriver(db)
	require.NoError(t, err)
	require.NoError(t, driver.Push(context.Background(), "default", workflowTestPayload(t, uuid.NewString(), "")))

	first, err := driver.Claim(context.Background(), "default", time.Minute)
	require.NoError(t, err)
	require.NoError(t, db.Model(&TaskPO{}).Where("id = ?", first.ID).Update("lease_expires_at", time.Now().Add(-time.Second)).Error)
	second, err := driver.Claim(context.Background(), "default", time.Minute)
	require.NoError(t, err)
	assert.Greater(t, second.FencingToken, first.FencingToken)
	assert.ErrorIs(t, driver.Complete(context.Background(), first), ErrLeaseLost)
	require.NoError(t, driver.Complete(context.Background(), second))
}

func TestPostgresDriverIdempotencyAndCancellation(t *testing.T) {
	db := openWorkflowPostgres(t)
	driver, err := NewPostgresDriver(db)
	require.NoError(t, err)
	taskID := uuid.NewString()
	payload := workflowTestPayload(t, taskID, "invoice:42")
	createdID, err := driver.PushTask(context.Background(), "billing", payload)
	require.NoError(t, err)
	duplicateID, err := driver.PushTask(context.Background(), "billing", workflowTestPayload(t, uuid.NewString(), "invoice:42"))
	require.NoError(t, err)
	assert.Equal(t, createdID, duplicateID)

	conflict := workflowTestPayload(t, uuid.NewString(), "invoice:42")
	var envelope JobPayload
	require.NoError(t, json.Unmarshal(conflict, &envelope))
	envelope.Type = "differentJob"
	conflict, err = json.Marshal(envelope)
	require.NoError(t, err)
	assert.ErrorIs(t, driver.Push(context.Background(), "billing", conflict), ErrIdempotencyConflict)

	require.NoError(t, driver.Cancel(context.Background(), taskID))
	_, err = driver.Claim(context.Background(), "billing", time.Minute)
	assert.ErrorIs(t, err, ErrQueueEmpty)
}

func TestPostgresDriverDeadLettersAnExpiredFinalAttempt(t *testing.T) {
	db := openWorkflowPostgres(t)
	driver, err := NewPostgresDriver(db)
	require.NoError(t, err)
	payload := workflowTestPayload(t, uuid.NewString(), "")
	var envelope JobPayload
	require.NoError(t, json.Unmarshal(payload, &envelope))
	envelope.MaxRetries = 1
	payload, err = json.Marshal(envelope)
	require.NoError(t, err)
	require.NoError(t, driver.Push(context.Background(), "exports", payload))

	claim, err := driver.Claim(context.Background(), "exports", time.Minute)
	require.NoError(t, err)
	require.NoError(t, db.Model(&TaskPO{}).Where("id = ?", claim.ID).Update("lease_expires_at", time.Now().Add(-time.Second)).Error)
	_, err = driver.Claim(context.Background(), "exports", time.Minute)
	assert.ErrorIs(t, err, ErrQueueEmpty)

	var task TaskPO
	require.NoError(t, db.First(&task, "id = ?", claim.ID).Error)
	assert.Equal(t, taskStatusFailed, task.Status)
	assert.Equal(t, "lease_expired", task.LastFailureCode)
}

type workflowTestTransactionKey struct{}

func workflowTestTransaction(ctx context.Context) (*gorm.DB, bool) {
	tx, ok := ctx.Value(workflowTestTransactionKey{}).(*gorm.DB)
	return tx, ok
}

func TestPostgresDriverEnqueuesInsideTheCallersTransaction(t *testing.T) {
	db := openWorkflowPostgres(t)
	driver, err := NewPostgresDriver(db, WithTransactionResolver(workflowTestTransaction))
	require.NoError(t, err)
	countTasks := func() int64 {
		var count int64
		require.NoError(t, db.Model(&TaskPO{}).Count(&count).Error)
		return count
	}

	rollback := errors.New("business failure")
	err = db.Transaction(func(tx *gorm.DB) error {
		ctx := context.WithValue(context.Background(), workflowTestTransactionKey{}, tx)
		require.NoError(t, driver.Push(ctx, "billing", workflowTestPayload(t, uuid.NewString(), "")))
		return rollback
	})
	require.ErrorIs(t, err, rollback)
	assert.Zero(t, countTasks(), "a task pushed in a rolled-back transaction must not exist")

	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		ctx := context.WithValue(context.Background(), workflowTestTransactionKey{}, tx)
		first, err := driver.PushTask(ctx, "billing", workflowTestPayload(t, uuid.NewString(), "invoice:7"))
		require.NoError(t, err)
		// The collision must not abort the caller's transaction.
		duplicate, err := driver.PushTask(ctx, "billing", workflowTestPayload(t, uuid.NewString(), "invoice:7"))
		require.NoError(t, err)
		assert.Equal(t, first, duplicate)
		return tx.Exec("SELECT 1").Error
	}))
	assert.EqualValues(t, 1, countTasks())

	// Without a bound transaction the driver uses its own connection, as before.
	require.NoError(t, driver.Push(context.Background(), "billing", workflowTestPayload(t, uuid.NewString(), "")))
	assert.EqualValues(t, 2, countTasks())
}

func TestPostgresDriverRoundTripsPayloadUnderSimpleProtocol(t *testing.T) {
	// simple_protocol is the runtime default (DB_QUERY_EXEC_MODE); bytea-encoded payloads fail there.
	db := openWorkflowPostgresWith(t, true)
	driver, err := NewPostgresDriver(db)
	require.NoError(t, err)
	ctx := context.Background()
	payload := workflowTestPayload(t, uuid.NewString(), "")

	id, err := driver.PushTask(ctx, "default", payload)
	require.NoError(t, err)
	claim, err := driver.Claim(ctx, "default", time.Minute)
	require.NoError(t, err)
	require.NotNil(t, claim)
	assert.Equal(t, id, claim.ID)
	assert.JSONEq(t, string(payload), string(claim.Payload))

	require.NoError(t, driver.Retry(ctx, claim, payload, time.Now().UTC(), errors.New("retry")))
	retried, err := driver.Claim(ctx, "default", time.Minute)
	require.NoError(t, err)
	require.NotNil(t, retried)
	assert.JSONEq(t, string(payload), string(retried.Payload))
}

func openWorkflowPostgres(t *testing.T) *gorm.DB {
	t.Helper()
	return openWorkflowPostgresWith(t, false)
}

func openWorkflowPostgresWith(t *testing.T, simpleProtocol bool) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("FASTBUILD_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("FASTBUILD_TEST_POSTGRES_DSN is required for PostgreSQL workflow evidence")
	}
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	schema := fmt.Sprintf("workflow_%d", time.Now().UnixNano())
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
	db, err := gorm.Open(postgres.New(postgres.Config{DSN: schemaDSN, PreferSimpleProtocol: simpleProtocol}), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(20)
	t.Cleanup(func() { _ = pool.Close() })
	require.NoError(t, db.AutoMigrate(&TaskPO{}, &BatchPO{}, &QueuePausePO{}))
	require.NoError(t, db.Exec(`CREATE UNIQUE INDEX idx_workflow_tasks_queue_idempotency ON workflow_tasks (queue, idempotency_key) WHERE idempotency_key IS NOT NULL`).Error)
	require.NoError(t, db.Exec(`CREATE UNIQUE INDEX idx_workflow_tasks_queue_debounce ON workflow_tasks (queue, debounce_key) WHERE (debounce_key IS NOT NULL AND status = 'pending')`).Error)
	require.NoError(t, db.Exec(`CREATE INDEX idx_workflow_tasks_batch_open ON workflow_tasks (status, batch_id) WHERE (batch_id IS NOT NULL AND batch_settled_at IS NULL)`).Error)
	return db
}

func workflowTestPayload(t *testing.T, id, key string) []byte {
	t.Helper()
	payload, err := json.Marshal(JobPayload{ID: id, Type: "testJob", Data: json.RawMessage(`{"value":1}`), MaxRetries: 3, IdempotencyKey: key, CreatedAt: time.Now().UTC()})
	require.NoError(t, err)
	return payload
}

func TestPostgresDriverClockControlsDelayedAvailability(t *testing.T) {
	db := openWorkflowPostgres(t)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	driver, err := NewPostgresDriver(db, WithClock(func() time.Time { return now }))
	require.NoError(t, err)
	ctx := context.Background()

	require.NoError(t, driver.PushDelayed(ctx, "default", workflowTestPayload(t, uuid.NewString(), ""), time.Hour))
	_, err = driver.Claim(ctx, "default", time.Minute)
	require.ErrorIs(t, err, ErrQueueEmpty, "a delayed task is not claimable before its time")

	now = now.Add(time.Hour)
	claim, err := driver.Claim(ctx, "default", time.Minute)
	require.NoError(t, err)
	require.NoError(t, driver.Complete(ctx, claim))
}
