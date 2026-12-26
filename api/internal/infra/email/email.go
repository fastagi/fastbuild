// Package email assembles the outbound mail capability for this application: it selects the
// transport from the typed configuration, supplies the configured brand to every template, and
// makes delivery durable by handing messages to the workflow queue.
package email

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/fastagi/fastbuild/api/internal/capabilities/crypto"
	"github.com/fastagi/fastbuild/api/internal/capabilities/mail"
	"github.com/fastagi/fastbuild/api/internal/capabilities/workflow"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
)

// Errors of the mail capability, re-exported so starters classify delivery failures without
// importing the capability.
var (
	ErrNotConfigured            = mail.ErrNotConfigured
	ErrInvalidMessage           = mail.ErrInvalidMessage
	ErrProviderResponseTooLarge = mail.ErrProviderResponseTooLarge
	ErrInvalidProviderResponse  = mail.ErrInvalidProviderResponse
)

// ProviderError reports a provider's rejection by status only.
type ProviderError = mail.ProviderError

// Disposition says what happened to a message handed to Enqueue.
type Disposition string

const (
	// DispositionSent means the transport accepted the message during the call.
	DispositionSent Disposition = "sent"
	// DispositionQueued means the message is on the durable queue and a worker delivers it.
	DispositionQueued Disposition = "queued"
)

// TemplateMail is one message to render from a starter-owned catalog.
type TemplateMail struct {
	Catalog *mail.Catalog
	// Name is the message name within the catalog.
	Name string
	To   []string
	// ReplyTo overrides the configured default Reply-To address.
	ReplyTo string
	// Locales overrides the reader's language preferences. Empty uses the preferences recorded in
	// the context, then the configured default locale.
	Locales []mail.Locale
	// Data is the value the template reads as .Data.
	Data any
}

// Service is the application's mailer. A nil or unconfigured Service reports ErrNotConfigured.
type Service struct {
	transport     mail.Transport
	brand         mail.Brand
	replyTo       string
	defaultLocale mail.Locale
	queue         *workflow.QueueManager
	sealer        *crypto.AESEncryptor
	maxAttempts   int
	retryDelay    time.Duration
	warnUnsealed  sync.Once
}

const (
	// deliveryAttempts and deliveryRetryDelay bound a queued message: five attempts one minute
	// apart, which stays inside the 30-minute life of a password-reset token.
	deliveryAttempts   = 5
	deliveryRetryDelay = time.Minute

	// queueKeyDomain separates the mail queue key from other uses of the same secret.
	queueKeyDomain = "fastbuild.mail.queue.v1\x00"
	// logDriverSender is the sender of the development log driver when MAIL_FROM is unset.
	logDriverSender = "noreply@localhost"
)

// NewService constructs the process-wide mailer from the typed configuration and registers its
// delivery job on the process workflow queue, so both the server and every worker can run it.
func NewService(cfg *config.Config) *Service {
	if cfg == nil {
		return &Service{}
	}
	return newService(cfg, transportFromConfig(cfg.Email), workflow.GlobalQueue())
}

// newService builds a mailer around an explicit transport and queue; tests pass doubles.
func newService(cfg *config.Config, transport mail.Transport, queue *workflow.QueueManager) *Service {
	locale, ok := mail.ParseLocale(cfg.Email.DefaultLocale)
	if !ok {
		locale = mail.English
	}
	service := &Service{
		transport: transport,
		brand: mail.Brand{
			Name:           strings.TrimSpace(cfg.App.Name),
			SupportAddress: strings.TrimSpace(cfg.Email.SupportAddress),
			BaseURL:        strings.TrimSpace(cfg.Email.BaseURL),
		},
		replyTo:       strings.TrimSpace(cfg.Email.ReplyTo),
		defaultLocale: locale,
		queue:         queue,
		maxAttempts:   deliveryAttempts,
		retryDelay:    deliveryRetryDelay,
	}
	if key := strings.TrimSpace(cfg.Email.QueueEncryptionKey); key != "" {
		service.sealer = crypto.NewAESEncryptorFromString(queueKeyDomain + key)
	}
	if queue != nil {
		queue.RegisterJobFactory(&MailDeliveryJob{}, func() workflow.Job { return &MailDeliveryJob{service: service} })
	}
	return service
}

// transportFromConfig maps the validated mail configuration to a transport, or nil when mail is
// disabled.
func transportFromConfig(cfg config.EmailConfig) mail.Transport {
	from := strings.TrimSpace(cfg.From)
	switch cfg.ResolvedDriver() {
	case config.MailDriverResend:
		if from == "" || strings.TrimSpace(cfg.ResendAPIKey) == "" {
			return nil
		}
		return mail.NewResendTransport(mail.ResendConfig{From: from, APIKey: cfg.ResendAPIKey, Timeout: cfg.RequestTimeout})
	case config.MailDriverSMTP:
		if from == "" || strings.TrimSpace(cfg.SMTP.Host) == "" {
			return nil
		}
		return mail.NewSMTPTransport(mail.SMTPConfig{
			From:       from,
			Host:       cfg.SMTP.Host,
			Port:       cfg.SMTP.Port,
			Username:   cfg.SMTP.Username,
			Password:   cfg.SMTP.Password,
			Encryption: mail.SMTPEncryption(cfg.SMTP.Encryption),
			Timeout:    cfg.RequestTimeout,
		})
	case config.MailDriverLog:
		if from == "" {
			from = logDriverSender
		}
		return mail.NewLogTransport(from, nil)
	}
	return nil
}

// IsConfigured reports whether a transport is selected, so a send can be attempted.
func (s *Service) IsConfigured() bool {
	return s != nil && s.transport != nil
}

// Driver names the selected transport, or is empty when mail is disabled.
func (s *Service) Driver() string {
	if !s.IsConfigured() {
		return ""
	}
	return s.transport.Name()
}

// Brand returns the product identity templates are rendered with.
func (s *Service) Brand() mail.Brand {
	if s == nil {
		return mail.Brand{}
	}
	return s.brand
}

// Render executes a catalog template with the configured brand in the reader's language and
// addresses the result. It needs no transport, so a preview works without mail configured.
func (s *Service) Render(ctx context.Context, template TemplateMail) (mail.Message, error) {
	if s == nil {
		return mail.Message{}, ErrNotConfigured
	}
	locales := template.Locales
	if len(locales) == 0 {
		locales = mail.LocalesFromContext(ctx)
	}
	locales = append(append([]mail.Locale(nil), locales...), s.defaultLocale)
	content, err := template.Catalog.Render(template.Name, s.brand, template.Data, locales...)
	if err != nil {
		return mail.Message{}, err
	}
	return mail.Message{
		To:      template.To,
		ReplyTo: template.ReplyTo,
		Subject: content.Subject,
		HTML:    content.HTML,
		Text:    content.Text,
	}, nil
}

// Deliver sends one message through the transport before returning. Use it from a caller that
// owns its own durable ledger and retries; everything else should use Enqueue.
func (s *Service) Deliver(ctx context.Context, message mail.Message) error {
	if !s.IsConfigured() {
		return ErrNotConfigured
	}
	if ctx == nil {
		return fmt.Errorf("%w: context is required", ErrInvalidMessage)
	}
	message, err := s.prepare(message)
	if err != nil {
		return err
	}
	return s.transport.Send(ctx, message)
}

// Enqueue makes delivery of one message durable. On the PostgreSQL queue the message is stored,
// sealed when MAIL_QUEUE_ENCRYPTION_KEY is set, and a worker delivers it with retries; a dispatch
// made inside database.RunInTransaction commits or rolls back with it. On the process-local sync
// and memory queues there is nothing durable to hand the message to, so it is sent before
// returning, and the caller gets the transport's error.
func (s *Service) Enqueue(ctx context.Context, message mail.Message) (Disposition, error) {
	if !s.IsConfigured() {
		return "", ErrNotConfigured
	}
	if ctx == nil {
		return "", fmt.Errorf("%w: context is required", ErrInvalidMessage)
	}
	message, err := s.prepare(message)
	if err != nil {
		return "", err
	}
	if message.IdempotencyKey == "" {
		// One key for every attempt lets a provider drop the repeat of a delivery whose
		// acknowledgment was lost.
		message.IdempotencyKey = "mail-" + uuid.NewString()
	}
	if !s.durableQueue() {
		if err = s.transport.Send(ctx, message); err != nil {
			return "", err
		}
		return DispositionSent, nil
	}
	if s.sealer == nil {
		s.warnUnsealed.Do(func() {
			slog.WarnContext(ctx, "mail.queue_unsealed",
				"reason", "MAIL_QUEUE_ENCRYPTION_KEY is not set; queued mail, including one-time tokens, is stored readable")
		})
	}
	envelope, err := s.seal(message)
	if err != nil {
		return "", err
	}
	if err := s.queue.Dispatch(ctx, &MailDeliveryJob{Envelope: envelope, service: s}); err != nil {
		return "", fmt.Errorf("enqueue mail: %w", err)
	}
	return DispositionQueued, nil
}

// SendTemplate renders a template and enqueues the result.
func (s *Service) SendTemplate(ctx context.Context, template TemplateMail) (Disposition, error) {
	if !s.IsConfigured() {
		return "", ErrNotConfigured
	}
	message, err := s.Render(ctx, template)
	if err != nil {
		return "", err
	}
	return s.Enqueue(ctx, message)
}

// DeliverTemplate renders a template and sends it before returning, with the caller's idempotency
// key. It is for callers with their own delivery ledger.
func (s *Service) DeliverTemplate(ctx context.Context, template TemplateMail, idempotencyKey string) error {
	if !s.IsConfigured() {
		return ErrNotConfigured
	}
	message, err := s.Render(ctx, template)
	if err != nil {
		return err
	}
	message.IdempotencyKey = idempotencyKey
	return s.Deliver(ctx, message)
}

// prepare applies the configured defaults and validates the message before any I/O.
func (s *Service) prepare(message mail.Message) (mail.Message, error) {
	if message.ReplyTo == "" {
		message.ReplyTo = s.replyTo
	}
	if strings.TrimSpace(message.Text) == "" && strings.TrimSpace(message.HTML) != "" {
		message.Text = mail.HTMLToText(message.HTML)
	}
	if err := message.Validate(); err != nil {
		return mail.Message{}, err
	}
	return message, nil
}

// durableQueue reports whether the process queue stores tasks. It is read per call because the
// queue driver is selected after the application is wired.
func (s *Service) durableQueue() bool {
	if s.queue == nil {
		return false
	}
	_, durable := s.queue.DefaultDriver().(workflow.DurableDriver)
	return durable
}

// ContextWithAcceptLanguage records the language preferences of a request's Accept-Language
// header for mail rendered later with the returned context, including mail a detached task or an
// event listener sends after the response.
func ContextWithAcceptLanguage(ctx context.Context, header string) context.Context {
	return mail.ContextWithLocales(ctx, mail.ParseAcceptLanguage(header)...)
}
