package email

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/fastagi/fastbuild/api/internal/capabilities/mail"
)

const (
	envelopeSealed = "v1.sealed."
	envelopePlain  = "v1.plain."
)

// ErrEnvelopeUnreadable means a queued message cannot be opened with the configured key.
var ErrEnvelopeUnreadable = errors.New("queued mail cannot be opened with the configured MAIL_QUEUE_ENCRYPTION_KEY")

// MailDeliveryJob is the workflow job that delivers one queued message. Its payload is the message
// envelope only; the mailer is injected by the job factory when a worker builds the job. The type
// name is the job's identity in the queue, so renaming it strands tasks that are already queued.
type MailDeliveryJob struct {
	// Envelope is the message, sealed with the queue key when one is configured.
	Envelope string `json:"envelope"`

	service *Service
}

// Handle delivers the message. Any error is returned so the queue retries and, after the last
// attempt, keeps the task as failed for inspection. Logs carry the message key and the error
// class only, never an address, subject, or body.
func (j *MailDeliveryJob) Handle(ctx context.Context) error {
	if j.service == nil || !j.service.IsConfigured() {
		slog.ErrorContext(ctx, "mail.delivery_failed", "reason", "not_configured")
		return ErrNotConfigured
	}
	message, err := j.service.open(j.Envelope)
	if err != nil {
		slog.ErrorContext(ctx, "mail.delivery_failed", "reason", "envelope_unreadable")
		return err
	}
	if err := j.service.transport.Send(ctx, message); err != nil {
		attributes := []any{
			"message_key", message.IdempotencyKey,
			"transport", j.service.transport.Name(),
			"temporary", mail.IsTemporary(err),
			"error_type", fmt.Sprintf("%T", err),
		}
		var providerError *ProviderError
		if errors.As(err, &providerError) {
			attributes = append(attributes, "status", providerError.StatusCode)
		}
		slog.WarnContext(ctx, "mail.delivery_failed", attributes...)
		return err
	}
	slog.InfoContext(ctx, "mail.delivered", "message_key", message.IdempotencyKey, "transport", j.service.transport.Name())
	return nil
}

// MaxRetries is the total number of delivery attempts.
func (j *MailDeliveryJob) MaxRetries() int {
	if j.service == nil {
		return deliveryAttempts
	}
	return j.service.maxAttempts
}

// RetryDelay is the wait between two attempts.
func (j *MailDeliveryJob) RetryDelay() time.Duration {
	if j.service == nil {
		return deliveryRetryDelay
	}
	return j.service.retryDelay
}

// seal encodes a message for the queue, encrypting it when a queue key is configured.
func (s *Service) seal(message mail.Message) (string, error) {
	encoded, err := json.Marshal(message)
	if err != nil {
		return "", fmt.Errorf("encode queued mail: %w", err)
	}
	if s.sealer == nil {
		return envelopePlain + base64.RawStdEncoding.EncodeToString(encoded), nil
	}
	sealed, err := s.sealer.Encrypt(encoded)
	if err != nil {
		return "", fmt.Errorf("seal queued mail: %w", err)
	}
	return envelopeSealed + base64.RawStdEncoding.EncodeToString(sealed), nil
}

// open decodes a queued envelope. A readable envelope is still accepted after a key is
// configured, so mail queued before the key was set is delivered.
func (s *Service) open(envelope string) (mail.Message, error) {
	var encoded []byte
	switch {
	case strings.HasPrefix(envelope, envelopeSealed):
		if s.sealer == nil {
			return mail.Message{}, ErrEnvelopeUnreadable
		}
		sealed, err := base64.RawStdEncoding.DecodeString(strings.TrimPrefix(envelope, envelopeSealed))
		if err != nil {
			return mail.Message{}, ErrEnvelopeUnreadable
		}
		if encoded, err = s.sealer.Decrypt(sealed); err != nil {
			return mail.Message{}, ErrEnvelopeUnreadable
		}
	case strings.HasPrefix(envelope, envelopePlain):
		var err error
		if encoded, err = base64.RawStdEncoding.DecodeString(strings.TrimPrefix(envelope, envelopePlain)); err != nil {
			return mail.Message{}, ErrEnvelopeUnreadable
		}
	default:
		return mail.Message{}, ErrEnvelopeUnreadable
	}
	var message mail.Message
	if err := json.Unmarshal(encoded, &message); err != nil {
		return mail.Message{}, ErrEnvelopeUnreadable
	}
	return message, nil
}
