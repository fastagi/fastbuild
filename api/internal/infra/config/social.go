package config

import (
	"fmt"
	"net/url"
	"strings"
)

// Addresses published by each vendor. Google and Microsoft publish their endpoints through OpenID
// Connect discovery below the authority; GitHub documents fixed OAuth endpoints.
const (
	googleAuthority    = "https://accounts.google.com"
	microsoftAuthority = "https://login.microsoftonline.com"
	githubAuthority    = "https://github.com"
	githubAPIAuthority = "https://api.github.com"
)

const (
	// DefaultMicrosoftTenant accepts work, school, and personal Microsoft accounts.
	DefaultMicrosoftTenant = "common"
	// MicrosoftConsumerTenantID is the tenant of every personal Microsoft account.
	MicrosoftConsumerTenantID = "9188040d-6c67-4c5b-b112-36a304b66dad"
)

// SignInProviders returns the enabled built-in providers followed by the configured OpenID Connect
// providers, in the order a sign-in page shows them.
func (cfg AuthenticationConfig) SignInProviders() []SSOOIDCProviderConfig {
	providers := make([]SSOOIDCProviderConfig, 0, len(cfg.SSOOIDCProviders)+3)
	for _, kind := range []SSOProviderKind{SSOProviderGoogle, SSOProviderGitHub, SSOProviderMicrosoft} {
		if provider, ok := cfg.Social.provider(kind); ok {
			providers = append(providers, provider)
		}
	}
	for _, provider := range cfg.SSOOIDCProviders {
		if provider.Enabled {
			providers = append(providers, provider)
		}
	}
	return providers
}

func (cfg SocialSignInConfig) provider(kind SSOProviderKind) (SSOOIDCProviderConfig, bool) {
	provider := SSOOIDCProviderConfig{
		Slug: string(kind), Enabled: true, Kind: kind, RedirectURI: cfg.RedirectURI,
		Scopes: []string{"openid", "email", "profile"},
	}
	var credentials SocialProviderConfig
	switch kind {
	case SSOProviderGoogle:
		credentials = cfg.Google
		provider.Name = "Google"
		provider.Issuer = firstNonBlank(credentials.Authority, googleAuthority)
	case SSOProviderGitHub:
		credentials = cfg.GitHub
		provider.Name = "GitHub"
		provider.Issuer = firstNonBlank(credentials.Authority, githubAuthority)
		provider.AuthorizationEndpoint = provider.Issuer + "/login/oauth/authorize"
		provider.TokenEndpoint = provider.Issuer + "/login/oauth/access_token"
		provider.APIEndpoint = firstNonBlank(credentials.APIAuthority, githubAPIAuthority)
		provider.Scopes = []string{"user:email"}
	case SSOProviderMicrosoft:
		credentials = cfg.Microsoft
		provider.Name = "Microsoft"
		provider.Tenant = firstNonBlank(cfg.MicrosoftTenant, DefaultMicrosoftTenant)
		provider.Issuer = firstNonBlank(credentials.Authority, microsoftAuthority) + "/" + provider.Tenant + "/v2.0"
		// Tenant administrators and some users choose the address in the token.
		provider.DisableEmailLinking = true
	default:
		return SSOOIDCProviderConfig{}, false
	}
	provider.ClientID = credentials.ClientID
	provider.ClientSecret = credentials.ClientSecret
	return provider, credentials.ClientID != ""
}

func validateSocialSignInConfig(cfg *SocialSignInConfig, takenSlugs map[string]struct{}, production bool) error {
	enabled := false
	for _, provider := range []struct {
		kind        SSOProviderKind
		credentials SocialProviderConfig
	}{
		{SSOProviderGoogle, cfg.Google},
		{SSOProviderGitHub, cfg.GitHub},
		{SSOProviderMicrosoft, cfg.Microsoft},
	} {
		prefix := "AUTH_" + strings.ToUpper(string(provider.kind))
		if (provider.credentials.ClientID == "") != (provider.credentials.ClientSecret == "") {
			return fmt.Errorf("%s_CLIENT_ID and %s_CLIENT_SECRET must be set together", prefix, prefix)
		}
		if provider.credentials.ClientID == "" {
			continue
		}
		enabled = true
		if _, taken := takenSlugs[string(provider.kind)]; taken {
			return fmt.Errorf("AUTH_SSO_OIDC_PROVIDERS uses the slug %q, which belongs to %s_CLIENT_ID", provider.kind, prefix)
		}
	}
	if cfg.MicrosoftTenant != "" {
		if cfg.Microsoft.ClientID == "" {
			return fmt.Errorf("AUTH_MICROSOFT_TENANT requires AUTH_MICROSOFT_CLIENT_ID")
		}
		if !validMicrosoftTenant(cfg.MicrosoftTenant) {
			return fmt.Errorf("AUTH_MICROSOFT_TENANT must be common, organizations, consumers, or a tenant ID (a GUID, not a domain name)")
		}
	}
	if !enabled {
		return nil
	}
	if err := validateSSOURL("AUTH_SOCIAL_REDIRECT_URI", cfg.RedirectURI, production); err != nil {
		return err
	}
	parsed, err := url.Parse(cfg.RedirectURI)
	if err != nil || parsed.User != nil || parsed.RawQuery != "" || strings.Contains(cfg.RedirectURI, "#") {
		return fmt.Errorf("AUTH_SOCIAL_REDIRECT_URI must not contain credentials, a query, or a fragment")
	}
	return nil
}

func validMicrosoftTenant(value string) bool {
	switch value {
	case "common", "organizations", "consumers":
		return true
	default:
		return IsTenantGUID(value)
	}
}

// IsTenantGUID reports whether value is a GUID in the lowercase, hyphenated form Microsoft issues.
func IsTenantGUID(value string) bool {
	if len(value) != 36 {
		return false
	}
	for index, r := range value {
		if index == 8 || index == 13 || index == 18 || index == 23 {
			if r != '-' {
				return false
			}
			continue
		}
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}
