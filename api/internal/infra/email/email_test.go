package email

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/internal/capabilities/mail"
	"github.com/fastagi/fastbuild/api/internal/capabilities/workflow"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
)

type recordingTransport struct {
	mu   sync.Mutex
	sent []mail.Message
	errs []error
}

func (t *recordingTransport) Name() string { return "recording" }

func (t *recordingTransport) Send(_ context.Context, message mail.Message) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.sent = append(t.sent, message)
	if len(t.errs) == 0 {
		return nil
	}
	err := t.errs[0]
	t.errs = t.errs[1:]
	return err
}

func (t *recordingTransport) messages() []mail.Message {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]mail.Message(nil), t.sent...)
}

var testCatalog = mail.MustCatalog(fstest.MapFS{
	"notice.en.html.tmpl":      {Data: []byte(`{{define "subject"}}Notice from {{.Brand.Name}}{{end}}{{define "content"}}<p>Dear {{.Data}}</p>{{end}}`)},
	"notice.zh-Hans.html.tmpl": {Data: []byte(`{{define "subject"}}来自 {{.Brand.Name}} 的通知{{end}}{{define "content"}}<p>{{.Data}}，您好</p>{{end}}`)},
}, "")

func testConfig(edit func(*config.Config)) *config.Config {
	cfg := &config.Config{}
	cfg.App.Name = "Acme"
	cfg.Email.DefaultLocale = "en"
	cfg.Email.BaseURL = "https://app.acme.test"
	cfg.Email.SupportAddress = "help@acme.test"
	if edit != nil {
		edit(cfg)
	}
	return cfg
}

func testMessage() mail.Message {
	return mail.Message{To: []string{"ada@example.test"}, Subject: "Hello", HTML: "<p>one-time-token</p>"}
}

func TestNewServiceSelectsTheConfiguredTransport(t *testing.T) {
	smtp := config.SMTPConfig{Host: "smtp.example.test", Port: 587, Encryption: config.SMTPEncryptionSTARTTLS}
	tests := []struct {
		name   string
		config config.EmailConfig
		driver string
	}{
		{"disabled", config.EmailConfig{}, ""},
		{"resend by key", config.EmailConfig{From: "a@example.test", ResendAPIKey: "key"}, "resend"},
		{"resend without sender", config.EmailConfig{ResendAPIKey: "key"}, ""},
		{"smtp", config.EmailConfig{Driver: config.MailDriverSMTP, From: "a@example.test", SMTP: smtp}, "smtp"},
		{"smtp without host", config.EmailConfig{Driver: config.MailDriverSMTP, From: "a@example.test"}, ""},
		{"log without sender", config.EmailConfig{Driver: config.MailDriverLog}, "log"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service := newService(&config.Config{Email: tt.config}, transportFromConfig(tt.config), nil)
			assert.Equal(t, tt.driver, service.Driver())
			assert.Equal(t, tt.driver != "", service.IsConfigured())
		})
	}
}

func TestUnconfiguredServiceRefusesEverySend(t *testing.T) {
	var missing *Service
	for name, service := range map[string]*Service{
		"nil service":  missing,
		"nil config":   NewService(nil),
		"no transport": newService(testConfig(nil), nil, workflow.NewQueueManager()),
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			assert.False(t, service.IsConfigured())
			require.ErrorIs(t, service.Deliver(ctx, testMessage()), ErrNotConfigured)
			disposition, err := service.Enqueue(ctx, testMessage())
			require.ErrorIs(t, err, ErrNotConfigured)
			assert.Empty(t, disposition)
			template := TemplateMail{Catalog: testCatalog, Name: "notice", To: []string{"ada@example.test"}}
			_, err = service.SendTemplate(ctx, template)
			require.ErrorIs(t, err, ErrNotConfigured)
			require.ErrorIs(t, service.DeliverTemplate(ctx, template, "key"), ErrNotConfigured)
		})
	}
}

func TestSendsRejectAnInvalidMessageBeforeTheTransport(t *testing.T) {
	transport := &recordingTransport{}
	service := newService(testConfig(nil), transport, workflow.NewQueueManager())
	tests := map[string]func(*mail.Message){
		"no recipients":       func(m *mail.Message) { m.To = nil },
		"too many recipients": func(m *mail.Message) { m.To = make([]string, mail.MaxRecipients+1) },
		"invalid recipient":   func(m *mail.Message) { m.To = []string{"not-an-email"} },
		"empty subject":       func(m *mail.Message) { m.Subject = "" },
		"header injection":    func(m *mail.Message) { m.Subject = "Hi\r\nBcc: eve@example.test" },
		"empty body":          func(m *mail.Message) { m.HTML = "" },
		"unsafe key":          func(m *mail.Message) { m.IdempotencyKey = "bad\nkey" },
	}
	for name, edit := range tests {
		t.Run(name, func(t *testing.T) {
			message := testMessage()
			edit(&message)
			require.ErrorIs(t, service.Deliver(context.Background(), message), ErrInvalidMessage)
			_, err := service.Enqueue(context.Background(), message)
			require.ErrorIs(t, err, ErrInvalidMessage)
		})
	}
	assert.Empty(t, transport.messages())
}

func TestDeliverAppliesDefaultsAndKeepsTheCallersKey(t *testing.T) {
	transport := &recordingTransport{}
	service := newService(testConfig(func(cfg *config.Config) { cfg.Email.ReplyTo = "reply@acme.test" }), transport, nil)

	message := testMessage()
	message.IdempotencyKey = "notification-email-42"
	require.NoError(t, service.Deliver(context.Background(), message))
	message.ReplyTo = "owner@example.test"
	require.NoError(t, service.Deliver(context.Background(), message))

	sent := transport.messages()
	require.Len(t, sent, 2)
	assert.Equal(t, "notification-email-42", sent[0].IdempotencyKey)
	assert.Equal(t, "reply@acme.test", sent[0].ReplyTo)
	assert.Equal(t, "one-time-token", strings.TrimSpace(sent[0].Text), "a text part is derived from the HTML")
	assert.Equal(t, "owner@example.test", sent[1].ReplyTo)
}

func TestEnqueueSendsImmediatelyOnAProcessLocalQueue(t *testing.T) {
	outage := errors.New("provider down")
	transport := &recordingTransport{errs: []error{nil, outage}}
	service := newService(testConfig(nil), transport, workflow.NewQueueManager())

	disposition, err := service.Enqueue(context.Background(), testMessage())
	require.NoError(t, err)
	assert.Equal(t, DispositionSent, disposition)

	disposition, err = service.Enqueue(context.Background(), testMessage())
	require.ErrorIs(t, err, outage, "the caller sees the failure because nothing retries it")
	assert.Empty(t, disposition)

	sent := transport.messages()
	require.Len(t, sent, 2)
	assert.NotEmpty(t, sent[0].IdempotencyKey)
	assert.NotEqual(t, sent[0].IdempotencyKey, sent[1].IdempotencyKey)
}

func TestSendTemplateUsesTheBrandAndTheReadersLanguage(t *testing.T) {
	reader := ContextWithAcceptLanguage(context.Background(), "zh-CN,en;q=0.5")
	tests := []struct {
		name          string
		ctx           context.Context
		defaultLocale string
		locales       []mail.Locale
		subject       string
	}{
		{"request language", reader, "en", nil, "来自 Acme 的通知"},
		{"explicit locale wins", reader, "en", []mail.Locale{mail.English}, "Notice from Acme"},
		{"configured default", context.Background(), "zh-Hans", nil, "来自 Acme 的通知"},
		{"unsupported language uses the default", ContextWithAcceptLanguage(context.Background(), "fr"), "zh-Hans", nil, "来自 Acme 的通知"},
		{"invalid default", context.Background(), "!", nil, "Notice from Acme"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			transport := &recordingTransport{}
			service := newService(testConfig(func(cfg *config.Config) { cfg.Email.DefaultLocale = tt.defaultLocale }), transport, nil)
			_, err := service.SendTemplate(tt.ctx, TemplateMail{
				Catalog: testCatalog, Name: "notice", To: []string{"ada@example.test"}, Locales: tt.locales, Data: "<Ada>",
			})
			require.NoError(t, err)
			sent := transport.messages()
			require.Len(t, sent, 1)
			assert.Equal(t, tt.subject, sent[0].Subject)
			assert.Contains(t, sent[0].HTML, "&lt;Ada&gt;")
			assert.Contains(t, sent[0].Text, "<Ada>")
			assert.Contains(t, sent[0].Text, "help@acme.test")
			assert.Contains(t, sent[0].Text, "https://app.acme.test")
		})
	}
}

func TestDeliverTemplateForwardsTheIdempotencyKey(t *testing.T) {
	transport := &recordingTransport{}
	service := newService(testConfig(nil), transport, nil)
	template := TemplateMail{Catalog: testCatalog, Name: "notice", To: []string{"ada@example.test"}, Data: "Ada"}
	require.NoError(t, service.DeliverTemplate(context.Background(), template, "ledger-7"))
	require.Len(t, transport.messages(), 1)
	assert.Equal(t, "ledger-7", transport.messages()[0].IdempotencyKey)

	template.Name = "missing"
	require.Error(t, service.DeliverTemplate(context.Background(), template, "ledger-8"))
	assert.Len(t, transport.messages(), 1)
}

func TestDeliverHonorsCallerCancellation(t *testing.T) {
	// A canceled caller never reaches the provider, whichever transport is selected.
	cfg := testConfig(func(cfg *config.Config) {
		cfg.Email.From = "noreply@example.test"
		cfg.Email.ResendAPIKey = "key"
		cfg.Email.RequestTimeout = time.Second
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	service := newService(cfg, transportFromConfig(cfg.Email), nil)
	require.ErrorIs(t, service.Deliver(ctx, testMessage()), context.Canceled)
}
