package config

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testTenantID = "11111111-2222-3333-4444-555555555555"

func socialAuthentication(change func(*AuthenticationConfig)) AuthenticationConfig {
	credentials := SocialProviderConfig{ClientID: "id", ClientSecret: "secret"}
	cfg := AuthenticationConfig{
		SessionTTL: 24 * time.Hour, SessionIdleTimeout: time.Hour, SessionTouchInterval: time.Minute,
		Social: SocialSignInConfig{
			RedirectURI: "https://app.example.com/auth/sso/callback",
			Google:      credentials, GitHub: credentials, Microsoft: credentials,
		},
	}
	if change != nil {
		change(&cfg)
	}
	return cfg
}

func TestValidateSocialSignInConfig(t *testing.T) {
	social := func(change func(*SocialSignInConfig)) func(*AuthenticationConfig) {
		return func(cfg *AuthenticationConfig) { change(&cfg.Social) }
	}
	cases := map[string]struct {
		change     func(*AuthenticationConfig)
		production bool
		message    string
	}{
		"all on":                 {production: true},
		"off":                    {change: social(func(cfg *SocialSignInConfig) { *cfg = SocialSignInConfig{} }), production: true},
		"off with redirect only": {change: social(func(cfg *SocialSignInConfig) { *cfg = SocialSignInConfig{RedirectURI: "http://localhost:3000/x"} }), production: true},
		"ID without secret":      {change: social(func(cfg *SocialSignInConfig) { cfg.Google.ClientSecret = "" }), message: "AUTH_GOOGLE_CLIENT_ID and AUTH_GOOGLE_CLIENT_SECRET"},
		"secret without ID":      {change: social(func(cfg *SocialSignInConfig) { cfg.GitHub.ClientID = "" }), message: "AUTH_GITHUB_CLIENT_ID and AUTH_GITHUB_CLIENT_SECRET"},
		"no redirect":            {change: social(func(cfg *SocialSignInConfig) { cfg.RedirectURI = "" }), message: "AUTH_SOCIAL_REDIRECT_URI is required"},
		"http in production":     {change: social(func(cfg *SocialSignInConfig) { cfg.RedirectURI = "http://app.example.com/cb" }), production: true, message: "https in production"},
		"redirect with query":    {change: social(func(cfg *SocialSignInConfig) { cfg.RedirectURI += "?next=/" }), message: "must not contain"},
		"redirect with fragment": {change: social(func(cfg *SocialSignInConfig) { cfg.RedirectURI += "#" }), message: "must not contain"},
		"one tenant":             {change: social(func(cfg *SocialSignInConfig) { cfg.MicrosoftTenant = testTenantID })},
		"organizations":          {change: social(func(cfg *SocialSignInConfig) { cfg.MicrosoftTenant = "organizations" })},
		"tenant domain":          {change: social(func(cfg *SocialSignInConfig) { cfg.MicrosoftTenant = "contoso.onmicrosoft.com" }), message: "AUTH_MICROSOFT_TENANT must be"},
		"tenant path":            {change: social(func(cfg *SocialSignInConfig) { cfg.MicrosoftTenant = "common/../x" }), message: "AUTH_MICROSOFT_TENANT must be"},
		"tenant without client": {change: social(func(cfg *SocialSignInConfig) {
			cfg.Microsoft, cfg.MicrosoftTenant = SocialProviderConfig{}, "common"
		}), message: "requires AUTH_MICROSOFT_CLIENT_ID"},
		"slug collision": {change: func(cfg *AuthenticationConfig) {
			cfg.SSOOIDCProviders = []SSOOIDCProviderConfig{{Slug: "Google", Name: "Workspace"}}
		}, message: `uses the slug "google"`},
		"same slug while the built-in is off": {change: func(cfg *AuthenticationConfig) {
			cfg.Social.Google = SocialProviderConfig{}
			cfg.SSOOIDCProviders = []SSOOIDCProviderConfig{{Slug: "google", Name: "Workspace"}}
		}},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := socialAuthentication(test.change)
			err := validateAuthenticationConfig(&cfg, test.production)
			if test.message == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), test.message)
		})
	}
}

func TestSignInProvidersListsBuiltInsBeforeConfiguredProviders(t *testing.T) {
	cfg := socialAuthentication(func(cfg *AuthenticationConfig) {
		cfg.SSOOIDCProviders = []SSOOIDCProviderConfig{
			{Slug: "okta", Name: "Okta", Enabled: true},
			{Slug: "off", Name: "Off"},
		}
	})
	providers := cfg.SignInProviders()
	require.Len(t, providers, 4)
	assert.Equal(t, "https://accounts.google.com", providers[0].Issuer)
	assert.Equal(t, "https://github.com/login/oauth/authorize", providers[1].AuthorizationEndpoint)
	assert.Equal(t, "https://github.com/login/oauth/access_token", providers[1].TokenEndpoint)
	assert.Equal(t, "https://api.github.com", providers[1].APIEndpoint)
	assert.Equal(t, []string{"user:email"}, providers[1].Scopes)
	assert.Equal(t, "https://login.microsoftonline.com/common/v2.0", providers[2].Issuer)
	assert.True(t, providers[2].DisableEmailLinking)
	assert.Equal(t, "okta", providers[3].Slug)
	assert.Empty(t, AuthenticationConfig{}.SignInProviders())
}

func TestSocialSignInLoadsFromTheEnvironment(t *testing.T) {
	t.Setenv("AUTH_SOCIAL_REDIRECT_URI", "http://localhost:3000/auth/sso/callback")
	t.Setenv("AUTH_MICROSOFT_CLIENT_ID", " client ")
	t.Setenv("AUTH_MICROSOFT_CLIENT_SECRET", "secret")
	t.Setenv("AUTH_MICROSOFT_TENANT", "11111111-2222-3333-4444-555555555555")
	t.Setenv("APP_ENV", "development")
	t.Setenv("DB_ENABLED", "false")
	t.Setenv("CORS_ALLOW_ORIGINS", "https://app.example.com")
	cfg, err := LoadFresh()
	require.NoError(t, err)
	providers := cfg.Authentication.SignInProviders()
	require.Len(t, providers, 1)
	assert.Equal(t, "client", providers[0].ClientID)
	assert.Equal(t, "https://login.microsoftonline.com/"+testTenantID+"/v2.0", providers[0].Issuer)
}
