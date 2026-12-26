package email

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/internal/capabilities/mail"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
)

func keyedService(key string, transport mail.Transport) *Service {
	return newService(testConfig(func(cfg *config.Config) { cfg.Email.QueueEncryptionKey = key }), transport, nil)
}

func TestEnvelopeRoundTrip(t *testing.T) {
	message := testMessage()
	message.IdempotencyKey, message.ReplyTo, message.Text = "mail-1", "reply@acme.test", "text"
	for name, key := range map[string]string{"sealed": strings.Repeat("k", 32), "plain": ""} {
		t.Run(name, func(t *testing.T) {
			service := keyedService(key, nil)
			envelope, err := service.seal(message)
			require.NoError(t, err)
			assert.True(t, strings.HasPrefix(envelope, "v1."+name+"."), envelope)
			opened, err := service.open(envelope)
			require.NoError(t, err)
			assert.Equal(t, message, opened)
		})
	}
}

func TestOpenAcceptsPlainMailQueuedBeforeAKeyWasConfigured(t *testing.T) {
	envelope, err := keyedService("", nil).seal(testMessage())
	require.NoError(t, err)
	opened, err := keyedService(strings.Repeat("k", 32), nil).open(envelope)
	require.NoError(t, err)
	assert.Equal(t, testMessage(), opened)
}

func TestOpenRejectsAnUnreadableEnvelope(t *testing.T) {
	key := strings.Repeat("k", 32)
	sealed, err := keyedService(key, nil).seal(testMessage())
	require.NoError(t, err)
	tests := map[string]struct{ key, envelope string }{
		"no key":          {"", sealed},
		"another key":     {strings.Repeat("x", 32), sealed},
		"truncated":       {key, sealed[:len(sealed)-8]},
		"not base64":      {key, envelopeSealed + "%%%"},
		"too short":       {key, envelopeSealed + "AAAA"},
		"plain not JSON":  {key, envelopePlain + "AAAA"},
		"plain not coded": {key, envelopePlain + "%%%"},
		"unknown version": {key, "v2.sealed.AAAA"},
		"empty":           {key, ""},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			transport := &recordingTransport{}
			service := keyedService(tt.key, transport)
			_, err := service.open(tt.envelope)
			require.ErrorIs(t, err, ErrEnvelopeUnreadable)
			job := &MailDeliveryJob{Envelope: tt.envelope, service: service}
			require.ErrorIs(t, job.Handle(context.Background()), ErrEnvelopeUnreadable)
			assert.Empty(t, transport.messages())
		})
	}
}

func TestMailDeliveryJobReportsFailuresWithoutMessageContent(t *testing.T) {
	previous := slog.Default()
	t.Cleanup(func() { slog.SetDefault(previous) })
	var logs bytes.Buffer
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))

	outage := &ProviderError{StatusCode: 503, Temporary: true}
	transport := &recordingTransport{errs: []error{outage, nil}}
	service := keyedService(strings.Repeat("k", 32), transport)
	message := testMessage()
	message.IdempotencyKey = "mail-1"
	envelope, err := service.seal(message)
	require.NoError(t, err)
	job := &MailDeliveryJob{Envelope: envelope, service: service}

	require.ErrorIs(t, job.Handle(context.Background()), outage)
	require.NoError(t, job.Handle(context.Background()))
	sent := transport.messages()
	require.Len(t, sent, 2)
	assert.Equal(t, sent[0].IdempotencyKey, sent[1].IdempotencyKey, "every attempt carries one key")

	assert.Contains(t, logs.String(), `"status":503`)
	assert.Contains(t, logs.String(), `"mail.delivered"`)
	for _, private := range []string{"ada@example.test", "Hello", "one-time-token"} {
		assert.NotContains(t, logs.String(), private)
	}
}

func TestMailDeliveryJobRetryPolicyAndPayload(t *testing.T) {
	configured := &MailDeliveryJob{Envelope: "v1.plain.AAAA", service: keyedService("", nil)}
	for _, job := range []*MailDeliveryJob{{}, configured} {
		assert.Equal(t, 5, job.MaxRetries())
		assert.Equal(t, deliveryRetryDelay, job.RetryDelay())
		assert.ErrorIs(t, job.Handle(context.Background()), ErrNotConfigured)
	}
	encoded, err := json.Marshal(configured)
	require.NoError(t, err)
	assert.JSONEq(t, `{"envelope":"v1.plain.AAAA"}`, string(encoded))
}
