package email_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/fastagi/fastbuild/api/internal/capabilities/mail"
	"github.com/fastagi/fastbuild/api/internal/capabilities/workflow"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
	"github.com/fastagi/fastbuild/api/internal/infra/database"
	"github.com/fastagi/fastbuild/api/internal/infra/email"
	testplatform "github.com/fastagi/fastbuild/api/internal/infra/testing"
)

type flakyTransport struct {
	mu       sync.Mutex
	failures int
	keys     []string
}

func (t *flakyTransport) Name() string { return "flaky" }

func (t *flakyTransport) Send(_ context.Context, message mail.Message) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.keys = append(t.keys, message.IdempotencyKey)
	if len(t.keys) <= t.failures {
		return &email.ProviderError{StatusCode: 503, Temporary: true}
	}
	return nil
}

func newDurableMailer(t *testing.T, transport mail.Transport, key string) (*email.Service, *workflow.QueueManager, *gorm.DB) {
	t.Helper()
	db := testplatform.OpenPostgres(t, nil, &workflow.TaskPO{}, &workflow.BatchPO{}, &workflow.QueuePausePO{})
	driver, err := workflow.NewPostgresDriver(db, workflow.WithTransactionResolver(database.TransactionFromContext))
	require.NoError(t, err)
	queue := workflow.NewQueueManager()
	queue.RegisterDriver("postgres", driver)
	require.NoError(t, queue.SetDefaultDriver("postgres"))
	cfg := &config.Config{}
	cfg.Email.QueueEncryptionKey = key
	return email.NewServiceWith(cfg, transport, queue), queue, db
}

// runOneAttempt lets a worker process exactly one claim.
func runOneAttempt(t *testing.T, queue *workflow.QueueManager) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	config := workflow.DefaultWorkerConfig()
	config.Sleep, config.MaxJobs = 5*time.Millisecond, 1
	worker := queue.NewWorker(config)
	require.NoError(t, worker.Start(ctx))
	worker.Wait()
	require.NoError(t, ctx.Err())
}

func onlyTask(t *testing.T, db *gorm.DB) workflow.TaskPO {
	t.Helper()
	var tasks []workflow.TaskPO
	require.NoError(t, db.Find(&tasks).Error)
	require.Len(t, tasks, 1)
	return tasks[0]
}

var resetMail = mail.Message{To: []string{"ada@example.test"}, Subject: "Reset", Text: "zrp_secret-token"}

func TestQueuedMailIsSealedAndRetriedWithOneKey(t *testing.T) {
	transport := &flakyTransport{failures: 1}
	service, queue, db := newDurableMailer(t, transport, strings.Repeat("k", 32))

	disposition, err := service.Enqueue(context.Background(), resetMail)
	require.NoError(t, err)
	assert.Equal(t, email.DispositionQueued, disposition)
	assert.Empty(t, transport.keys, "the request does not wait for the provider")

	task := onlyTask(t, db)
	assert.Contains(t, string(task.Payload), "v1.sealed.")
	assert.Contains(t, string(task.Payload), "MailDeliveryJob")

	runOneAttempt(t, queue)
	task = onlyTask(t, db)
	require.Equal(t, "pending", task.Status, "a failed attempt is retried")
	assert.True(t, task.AvailableAt.After(time.Now().Add(30*time.Second)), "the retry waits")
	require.NoError(t, db.Model(&workflow.TaskPO{}).Where("id = ?", task.ID).
		Update("available_at", time.Now().Add(-time.Second)).Error)

	runOneAttempt(t, queue)
	assert.Equal(t, "completed", onlyTask(t, db).Status)
	require.Len(t, transport.keys, 2)
	assert.NotEmpty(t, transport.keys[0])
	assert.Equal(t, transport.keys[0], transport.keys[1])
}

func TestQueuedMailStopsAfterTheLastAttempt(t *testing.T) {
	transport := &flakyTransport{failures: 100}
	service, queue, db := newDurableMailer(t, transport, "")
	_, err := service.Enqueue(context.Background(), resetMail)
	require.NoError(t, err)
	assert.Contains(t, string(onlyTask(t, db).Payload), "v1.plain.")

	for range 5 {
		require.Equal(t, "pending", onlyTask(t, db).Status)
		require.NoError(t, db.Model(&workflow.TaskPO{}).Where("1 = 1").
			Update("available_at", time.Now().Add(-time.Second)).Error)
		runOneAttempt(t, queue)
	}
	assert.Equal(t, "failed", onlyTask(t, db).Status)
	assert.Len(t, transport.keys, 5)
}

func TestQueuedMailFollowsTheCallersTransaction(t *testing.T) {
	service, _, db := newDurableMailer(t, &flakyTransport{}, strings.Repeat("k", 32))
	rollback := errors.New("rollback")
	err := database.RunInTransaction(context.Background(), db, func(ctx context.Context) error {
		_, enqueueErr := service.Enqueue(ctx, resetMail)
		require.NoError(t, enqueueErr)
		return rollback
	})
	require.ErrorIs(t, err, rollback)
	var count int64
	require.NoError(t, db.Model(&workflow.TaskPO{}).Count(&count).Error)
	assert.Zero(t, count, "mail of a rolled-back transaction is never sent")

	require.NoError(t, database.RunInTransaction(context.Background(), db, func(ctx context.Context) error {
		_, enqueueErr := service.Enqueue(ctx, resetMail)
		return enqueueErr
	}))
	assert.Equal(t, "pending", onlyTask(t, db).Status)
}
