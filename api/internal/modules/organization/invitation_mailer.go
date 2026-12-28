package organization

import (
	"context"
	"embed"
	"time"

	"github.com/fastagi/fastbuild/api/internal/capabilities/mail"
	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/internal/infra/email"
)

// The organization starter owns its invitation copy: one HTML and one text template per locale,
// rendered inside the shared mail layout.
//
//go:embed mail_*.tmpl
var mailTemplateFiles embed.FS

var mailTemplates = mail.MustCatalog(mailTemplateFiles, "mail_")

const mailInvitation = "invitation"

// InvitationMailer is the organization-owned seam for invitation delivery. The disposition says
// whether the provider accepted the message during the call or the message was queued.
type InvitationMailer interface {
	IsConfigured() bool
	SendInvitation(ctx context.Context, to, organizationName string, role domain.OrganizationRole, token string, expiresAt time.Time) (email.Disposition, error)
}

type invitationEmailSender interface {
	IsConfigured() bool
	SendTemplate(ctx context.Context, template email.TemplateMail) (email.Disposition, error)
}

type invitationMailData struct {
	OrganizationName string
	Role             string
	Token            string
	ExpiresAt        string
}

type invitationMailer struct {
	sender invitationEmailSender
}

// NewInvitationMailer adapts the shared mailer to organization-owned copy.
func NewInvitationMailer(service *email.Service) InvitationMailer {
	return newInvitationMailer(service)
}

func newInvitationMailer(sender invitationEmailSender) *invitationMailer {
	return &invitationMailer{sender: sender}
}

func (m *invitationMailer) IsConfigured() bool {
	return m != nil && m.sender != nil && m.sender.IsConfigured()
}

func (m *invitationMailer) SendInvitation(
	ctx context.Context,
	to string,
	organizationName string,
	role domain.OrganizationRole,
	token string,
	expiresAt time.Time,
) (email.Disposition, error) {
	if !m.IsConfigured() {
		return "", email.ErrNotConfigured
	}
	return m.sender.SendTemplate(ctx, email.TemplateMail{
		Catalog: mailTemplates,
		Name:    mailInvitation,
		To:      []string{to},
		Data: invitationMailData{
			OrganizationName: organizationName,
			Role:             string(role),
			Token:            token,
			ExpiresAt:        expiresAt.UTC().Format(time.RFC3339),
		},
	})
}
