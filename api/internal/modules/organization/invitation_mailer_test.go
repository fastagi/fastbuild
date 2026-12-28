package organization

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/internal/capabilities/mail"
	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/internal/infra/email"
	testplatform "github.com/fastagi/fastbuild/api/internal/infra/testing"
)

func TestInvitationMailerEscapesFeatureOwnedTemplate(t *testing.T) {
	expiresAt := time.Date(2026, time.July, 22, 20, 0, 0, 0, time.UTC)
	tests := []struct {
		locale  mail.Locale
		subject string
		phrase  string
	}{
		{mail.English, "Organization invitation", "This invitation expires at"},
		{mail.SimplifiedChinese, "组织邀请", "一次性令牌"},
	}
	for _, tt := range tests {
		t.Run(string(tt.locale), func(t *testing.T) {
			sender := testplatform.NewFakeMailer()
			disposition, err := newInvitationMailer(sender).SendInvitation(
				mail.ContextWithLocales(context.Background(), tt.locale),
				"member@example.com",
				"Acme <script>alert(1)</script>",
				domain.OrganizationRoleAdmin,
				"oinv_test.<unsafe>",
				expiresAt,
			)
			require.NoError(t, err)
			assert.Equal(t, email.DispositionSent, disposition)

			sent := sender.AssertSent(t, "member@example.com", mailInvitation)
			assert.Equal(t, []string{"member@example.com"}, sent.To)
			assert.Equal(t, tt.subject, sent.Subject)
			assert.Contains(t, sent.HTML, "Acme &lt;script&gt;alert(1)&lt;/script&gt;")
			assert.Contains(t, sent.HTML, "oinv_test.&lt;unsafe&gt;")
			assert.NotContains(t, sent.HTML, "<script>")
			assert.Contains(t, sent.Text, "oinv_test.<unsafe>", "the text part carries the token unescaped")
			for _, body := range []string{sent.HTML, sent.Text} {
				assert.Contains(t, body, tt.phrase)
				assert.Contains(t, body, "admin")
				assert.Contains(t, body, expiresAt.Format(time.RFC3339))
				assert.Contains(t, body, testplatform.FakeMailerBrand.Name)
			}
		})
	}
}

func TestInvitationMailerRejectsUnconfiguredDelivery(t *testing.T) {
	sender := &testplatform.FakeMailer{Unconfigured: true}
	disposition, err := newInvitationMailer(sender).SendInvitation(
		context.Background(),
		"member@example.com",
		"Acme",
		domain.OrganizationRoleMember,
		"oinv_test.secret",
		time.Now(),
	)
	require.ErrorIs(t, err, email.ErrNotConfigured)
	assert.Empty(t, disposition)
	sender.AssertNothingSent(t)
}

func TestInvitationMailHasEveryShippedLocale(t *testing.T) {
	assert.Equal(t, []string{mailInvitation}, mailTemplates.Names())
	assert.Equal(t, []mail.Locale{mail.English, mail.SimplifiedChinese}, mailTemplates.Locales(mailInvitation))
}

var _ invitationEmailSender = (*testplatform.FakeMailer)(nil)
