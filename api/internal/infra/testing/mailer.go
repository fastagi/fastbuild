package testing

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/fastagi/fastbuild/api/internal/capabilities/mail"
	"github.com/fastagi/fastbuild/api/internal/infra/email"
)

// FakeMailerBrand is the brand FakeMailer renders templates with.
var FakeMailerBrand = mail.Brand{Name: "Test App", SupportAddress: "support@test-app.test", BaseURL: "https://test-app.test"}

// SentMail is one message captured by FakeMailer.
type SentMail struct {
	To             []string
	ReplyTo        string
	Subject        string
	HTML           string
	Text           string
	IdempotencyKey string
	// Kind is the template name, or "generic" for a message sent without a template.
	Kind string
	// Data is the value the template was rendered with.
	Data any
	// Queued reports whether the message went through Enqueue or SendTemplate instead of an
	// immediate Deliver.
	Queued bool
}

// FakeMailer records outgoing email instead of sending it. It implements every method of the email
// service that starter mail seams depend on, so one value can stand in for user, invitation, and
// notification mailers. Templates are rendered for real, so a test can assert on the copy. The
// zero value is configured and succeeds.
type FakeMailer struct {
	// Unconfigured makes IsConfigured report false, as a deployment without email would.
	Unconfigured bool
	// Err, when set, is returned by every send and nothing is recorded.
	Err error
	// Disposition is what Enqueue and SendTemplate report. Empty means email.DispositionSent,
	// which is what the process-local queue drivers do.
	Disposition email.Disposition

	mu   sync.Mutex
	sent []SentMail
}

// NewFakeMailer returns a configured mailer that records every message.
func NewFakeMailer() *FakeMailer {
	return &FakeMailer{}
}

// IsConfigured reports whether the fake behaves like a configured email service.
func (m *FakeMailer) IsConfigured() bool {
	return !m.Unconfigured
}

// Deliver records a message sent immediately.
func (m *FakeMailer) Deliver(_ context.Context, message mail.Message) error {
	return m.record(message, "generic", nil, false)
}

// Enqueue records a message handed to the queue.
func (m *FakeMailer) Enqueue(_ context.Context, message mail.Message) (email.Disposition, error) {
	return m.enqueued(m.record(message, "generic", nil, true))
}

// SendTemplate renders a template and records the result as handed to the queue.
func (m *FakeMailer) SendTemplate(ctx context.Context, template email.TemplateMail) (email.Disposition, error) {
	message, err := m.render(ctx, template)
	if err != nil {
		return "", err
	}
	return m.enqueued(m.record(message, template.Name, template.Data, true))
}

// DeliverTemplate renders a template and records the result as sent immediately.
func (m *FakeMailer) DeliverTemplate(ctx context.Context, template email.TemplateMail, idempotencyKey string) error {
	message, err := m.render(ctx, template)
	if err != nil {
		return err
	}
	message.IdempotencyKey = idempotencyKey
	return m.record(message, template.Name, template.Data, false)
}

func (m *FakeMailer) render(ctx context.Context, template email.TemplateMail) (mail.Message, error) {
	locales := template.Locales
	if len(locales) == 0 {
		locales = mail.LocalesFromContext(ctx)
	}
	content, err := template.Catalog.Render(template.Name, FakeMailerBrand, template.Data, locales...)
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

func (m *FakeMailer) enqueued(err error) (email.Disposition, error) {
	if err != nil {
		return "", err
	}
	if m.Disposition == "" {
		return email.DispositionSent, nil
	}
	return m.Disposition, nil
}

func (m *FakeMailer) record(message mail.Message, kind string, data any, queued bool) error {
	if m.Unconfigured {
		return email.ErrNotConfigured
	}
	if m.Err != nil {
		return m.Err
	}
	if err := message.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent = append(m.sent, SentMail{
		To:             slices.Clone(message.To),
		ReplyTo:        message.ReplyTo,
		Subject:        message.Subject,
		HTML:           message.HTML,
		Text:           message.Text,
		IdempotencyKey: message.IdempotencyKey,
		Kind:           kind,
		Data:           data,
		Queued:         queued,
	})
	return nil
}

// Sent returns a copy of every recorded message in send order.
func (m *FakeMailer) Sent() []SentMail {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.sent)
}

// SentTo returns the recorded messages addressed to one recipient.
func (m *FakeMailer) SentTo(recipient string) []SentMail {
	var matches []SentMail
	for _, sent := range m.Sent() {
		if slices.ContainsFunc(sent.To, func(to string) bool { return strings.EqualFold(to, recipient) }) {
			matches = append(matches, sent)
		}
	}
	return matches
}

// AssertSent fails the test unless a message of the given kind reached the recipient.
func (m *FakeMailer) AssertSent(t testing.TB, recipient, kind string) SentMail {
	t.Helper()
	for _, sent := range m.SentTo(recipient) {
		if sent.Kind == kind {
			return sent
		}
	}
	t.Fatalf("no %q email sent to %s; sent %d message(s)", kind, recipient, len(m.Sent()))
	return SentMail{}
}

// AssertNothingSent fails the test if any message was recorded.
func (m *FakeMailer) AssertNothingSent(t testing.TB) {
	t.Helper()
	if sent := m.Sent(); len(sent) > 0 {
		t.Fatalf("expected no email, got %d", len(sent))
	}
}
