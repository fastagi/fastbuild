package user

import (
	"context"
	"embed"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/fastagi/fastbuild/api/internal/capabilities/mail"
	"github.com/fastagi/fastbuild/api/internal/infra/email"
)

// passwordResetTokenTTL is how long an emailed reset token stays valid.
const passwordResetTokenTTL = 30 * time.Minute

// The user starter owns its mail copy: one HTML and one text template per message and locale,
// rendered inside the shared mail layout.
//
//go:embed mail_*.tmpl
var mailTemplateFiles embed.FS

var mailTemplates = mail.MustCatalog(mailTemplateFiles, "mail_")

const (
	mailPasswordReset = "password_reset"
	mailWelcome       = "welcome"
)

// templateMailSender is the part of the shared mailer the user starter depends on.
type templateMailSender interface {
	IsConfigured() bool
	SendTemplate(ctx context.Context, template email.TemplateMail) (email.Disposition, error)
}

type passwordResetMailData struct {
	Token            string
	ExpiresInMinutes int
}

type welcomeMailData struct {
	Username string
}

type userMailer struct {
	sender templateMailSender
}

func newUserMailer(sender templateMailSender) *userMailer {
	return &userMailer{sender: sender}
}

func (m *userMailer) IsConfigured() bool {
	return m != nil && m.sender != nil && m.sender.IsConfigured()
}

// SendPasswordResetEmail hands the reset token mail to the shared mailer, which delivers it
// through the workflow queue.
func (m *userMailer) SendPasswordResetEmail(ctx context.Context, to string, resetToken string) error {
	return m.send(ctx, mailPasswordReset, to, passwordResetMailData{
		Token:            resetToken,
		ExpiresInMinutes: int(passwordResetTokenTTL / time.Minute),
	})
}

// SendWelcomeEmail hands the welcome mail to the shared mailer.
func (m *userMailer) SendWelcomeEmail(ctx context.Context, to string, username string) error {
	return m.send(ctx, mailWelcome, to, welcomeMailData{Username: username})
}

func (m *userMailer) send(ctx context.Context, name, to string, data any) error {
	if !m.IsConfigured() {
		return email.ErrNotConfigured
	}
	_, err := m.sender.SendTemplate(ctx, email.TemplateMail{
		Catalog: mailTemplates,
		Name:    name,
		To:      []string{to},
		Data:    data,
	})
	return err
}

// mailLocaleContext records the caller's Accept-Language preferences for mail this request
// triggers, including mail sent after the response by a detached task or an event listener.
func mailLocaleContext(c *gin.Context) context.Context {
	return email.ContextWithAcceptLanguage(c.Request.Context(), c.GetHeader("Accept-Language"))
}
