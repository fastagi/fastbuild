package user

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/internal/capabilities/mail"
	"github.com/fastagi/fastbuild/api/internal/infra/email"
	testplatform "github.com/fastagi/fastbuild/api/internal/infra/testing"
)

func TestUserMailerSendsThePasswordResetInTheReadersLanguage(t *testing.T) {
	tests := []struct {
		locale  mail.Locale
		subject string
		expiry  string
	}{
		{mail.English, "Password Reset Request", "expires in 30 minutes"},
		{mail.SimplifiedChinese, "重置密码请求", "30 分钟后失效"},
	}
	for _, tt := range tests {
		t.Run(string(tt.locale), func(t *testing.T) {
			sender := testplatform.NewFakeMailer()
			ctx := mail.ContextWithLocales(context.Background(), tt.locale)
			require.NoError(t, newUserMailer(sender).SendPasswordResetEmail(ctx, "ada@example.test", "zrp_abc.def"))

			sent := sender.AssertSent(t, "ada@example.test", mailPasswordReset)
			assert.Equal(t, tt.subject, sent.Subject)
			assert.True(t, sent.Queued)
			for _, body := range []string{sent.HTML, sent.Text} {
				assert.Contains(t, body, "zrp_abc.def")
				assert.Contains(t, body, tt.expiry)
				assert.Contains(t, body, testplatform.FakeMailerBrand.Name)
				assert.NotContains(t, body, "FastBuild")
			}
		})
	}
}

func TestUserMailerEscapesTheWelcomeUsername(t *testing.T) {
	tests := []struct {
		locale  mail.Locale
		subject string
	}{
		{mail.English, "Welcome to " + testplatform.FakeMailerBrand.Name},
		{mail.SimplifiedChinese, "欢迎加入 " + testplatform.FakeMailerBrand.Name},
	}
	for _, tt := range tests {
		t.Run(string(tt.locale), func(t *testing.T) {
			sender := testplatform.NewFakeMailer()
			ctx := mail.ContextWithLocales(context.Background(), tt.locale)
			require.NoError(t, newUserMailer(sender).SendWelcomeEmail(ctx, "ada@example.test", `<script>alert("x")</script>`))

			sent := sender.AssertSent(t, "ada@example.test", mailWelcome)
			assert.Equal(t, tt.subject, sent.Subject)
			assert.NotContains(t, sent.HTML, "<script>")
			assert.Contains(t, sent.HTML, "&lt;script&gt;")
		})
	}
}

func TestUserMailerReportsMissingConfiguration(t *testing.T) {
	sender := &testplatform.FakeMailer{Unconfigured: true}
	mailer := newUserMailer(sender)
	assert.False(t, mailer.IsConfigured())
	require.ErrorIs(t, mailer.SendWelcomeEmail(context.Background(), "ada@example.test", "ada"), email.ErrNotConfigured)

	var service *email.Service
	assert.False(t, NewUserMailer(service).IsConfigured())
}

func TestUserMailHasEveryShippedLocale(t *testing.T) {
	assert.Equal(t, []string{mailPasswordReset, mailWelcome}, mailTemplates.Names())
	for _, name := range mailTemplates.Names() {
		assert.Equal(t, []mail.Locale{mail.English, mail.SimplifiedChinese}, mailTemplates.Locales(name), name)
	}
}

func TestMailLocaleContextKeepsAcceptLanguageAfterTheRequest(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/register", http.NoBody)
	c.Request.Header.Set("Accept-Language", "zh-CN,en;q=0.5")

	detached := context.WithoutCancel(mailLocaleContext(c))
	assert.Equal(t, []mail.Locale{"zh-CN", mail.English}, mail.LocalesFromContext(detached))
}
