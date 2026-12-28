package commands

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/internal/capabilities/mail"
	"github.com/fastagi/fastbuild/api/internal/capabilities/workflow"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
	"github.com/fastagi/fastbuild/api/internal/infra/email"
)

// A stand-alone queue worker is a separate process from the API that queued the mail, so it has to
// register the mail job itself.
func TestQueueWorkerRuntimeDeliversQueuedMail(t *testing.T) {
	previousDriver := workflow.GlobalQueue().DefaultDriverName()
	t.Cleanup(func() { require.NoError(t, workflow.GlobalQueue().SetDefaultDriver(previousDriver)) })
	previousLogger := slog.Default()
	t.Cleanup(func() { slog.SetDefault(previousLogger) })
	var logs bytes.Buffer
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))

	cfg := &config.Config{}
	cfg.App.Name = "Acme"
	cfg.Queue.Driver = "memory"
	cfg.Email.Driver = config.MailDriverLog
	cfg.Email.RequestTimeout = time.Second
	manager, db, err := bootstrapQueueWorkerRuntime(cfg)
	require.NoError(t, err)
	require.Nil(t, db)

	encoded, err := json.Marshal(mail.Message{To: []string{"ada@example.test"}, Subject: "Hello", Text: "Hi"})
	require.NoError(t, err)
	const queue = "worker-runtime-test"
	require.NoError(t, workflow.GlobalQueue().DispatchTo(context.Background(), queue,
		&email.MailDeliveryJob{Envelope: "v1.plain." + base64.RawStdEncoding.EncodeToString(encoded)}))

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	require.NoError(t, RunQueueWorker(ctx, manager, workflow.WorkerConfig{
		Queue: queue, Concurrency: 1, Sleep: time.Millisecond, Timeout: time.Second, MaxJobs: 1,
	}))
	require.NoError(t, ctx.Err(), "the worker must stop after one job")
	assert.Contains(t, logs.String(), "mail.logged")
	assert.Contains(t, logs.String(), "mail.delivered")
}
