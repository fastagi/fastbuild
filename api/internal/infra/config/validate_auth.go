package config

// Startup validation for authentication, single sign-on, and operator sign-in.

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"
)

func validateAuthenticationConfig(cfg *AuthenticationConfig, production bool) error {
	const (
		minSessionTTL       = 15 * time.Minute
		maxSessionTTL       = 180 * 24 * time.Hour
		minIdleTimeout      = 5 * time.Minute
		maxTouch            = time.Hour
		maxRetention        = 365 * 24 * time.Hour
		minNativeAccessTTL  = time.Minute
		maxNativeAccessTTL  = 24 * time.Hour
		minMFAChallengeTTL  = time.Minute
		maxMFAChallengeTTL  = 15 * time.Minute
		minSSOOIDCStateTTL  = time.Minute
		maxSSOOIDCStateTTL  = 30 * time.Minute
		minSSOOIDCTimeout   = time.Second
		maxSSOOIDCTimeout   = 30 * time.Second
		minMFAKeyLength     = minEncryptionKeyLength
		maxSSOProviderCount = 64
	)

	if cfg.SessionTTL < minSessionTTL || cfg.SessionTTL > maxSessionTTL {
		return fmt.Errorf("AUTH_SESSION_TTL must be between %s and %s", minSessionTTL, maxSessionTTL)
	}
	if cfg.SessionIdleTimeout < minIdleTimeout || cfg.SessionIdleTimeout > cfg.SessionTTL {
		return fmt.Errorf("AUTH_SESSION_IDLE_TIMEOUT must be between %s and AUTH_SESSION_TTL", minIdleTimeout)
	}
	if cfg.SessionTouchInterval <= 0 || cfg.SessionTouchInterval > maxTouch || cfg.SessionTouchInterval > cfg.SessionIdleTimeout {
		return fmt.Errorf("AUTH_SESSION_TOUCH_INTERVAL must be greater than 0, no more than %s, and no longer than AUTH_SESSION_IDLE_TIMEOUT", maxTouch)
	}
	if cfg.SessionRetention < 0 || cfg.SessionRetention > maxRetention {
		return fmt.Errorf("AUTH_SESSION_RETENTION must be between 0 and %s", maxRetention)
	}
	if cfg.NativeAccessTTL != 0 && (cfg.NativeAccessTTL < minNativeAccessTTL || cfg.NativeAccessTTL > maxNativeAccessTTL || cfg.NativeAccessTTL > cfg.SessionTTL) {
		return fmt.Errorf("AUTH_NATIVE_ACCESS_TTL must be between %s and min(%s, AUTH_SESSION_TTL)", minNativeAccessTTL, maxNativeAccessTTL)
	}
	if cfg.MFAEncryptionKey != "" && len(cfg.MFAEncryptionKey) < minMFAKeyLength {
		return fmt.Errorf("AUTH_MFA_ENCRYPTION_KEY must be at least %d characters when set", minMFAKeyLength)
	}
	if err := validatePreviousEncryptionKeys(
		"AUTH_MFA_PREVIOUS_ENCRYPTION_KEYS", "AUTH_MFA_ENCRYPTION_KEY",
		cfg.MFAEncryptionKey, cfg.MFAPreviousEncryptionKeys,
	); err != nil {
		return err
	}
	if cfg.MFAChallengeTTL != 0 && (cfg.MFAChallengeTTL < minMFAChallengeTTL || cfg.MFAChallengeTTL > maxMFAChallengeTTL) {
		return fmt.Errorf("AUTH_MFA_CHALLENGE_TTL must be between %s and %s", minMFAChallengeTTL, maxMFAChallengeTTL)
	}
	if cfg.SSOOIDCStateTTL != 0 && (cfg.SSOOIDCStateTTL < minSSOOIDCStateTTL || cfg.SSOOIDCStateTTL > maxSSOOIDCStateTTL) {
		return fmt.Errorf("AUTH_SSO_OIDC_STATE_TTL must be between %s and %s", minSSOOIDCStateTTL, maxSSOOIDCStateTTL)
	}
	if cfg.SSOOIDCTimeout != 0 && (cfg.SSOOIDCTimeout < minSSOOIDCTimeout || cfg.SSOOIDCTimeout > maxSSOOIDCTimeout) {
		return fmt.Errorf("AUTH_SSO_OIDC_TIMEOUT must be between %s and %s", minSSOOIDCTimeout, maxSSOOIDCTimeout)
	}
	if cfg.SSOOIDCProvidersRaw != "" && len(cfg.SSOOIDCProviders) == 0 {
		var providers []SSOOIDCProviderConfig
		if err := json.Unmarshal([]byte(cfg.SSOOIDCProvidersRaw), &providers); err != nil {
			return fmt.Errorf("AUTH_SSO_OIDC_PROVIDERS must be a valid JSON array")
		}
		cfg.SSOOIDCProviders = providers
	}
	if len(cfg.SSOOIDCProviders) > maxSSOProviderCount {
		return fmt.Errorf("AUTH_SSO_OIDC_PROVIDERS must contain at most %d providers", maxSSOProviderCount)
	}
	seenSlugs := make(map[string]struct{}, len(cfg.SSOOIDCProviders))
	for i := range cfg.SSOOIDCProviders {
		p := &cfg.SSOOIDCProviders[i]
		p.Slug = strings.TrimSpace(strings.ToLower(p.Slug))
		p.Name = strings.TrimSpace(p.Name)
		p.Issuer = strings.TrimRight(strings.TrimSpace(p.Issuer), "/")
		p.AuthorizationEndpoint = strings.TrimSpace(p.AuthorizationEndpoint)
		p.TokenEndpoint = strings.TrimSpace(p.TokenEndpoint)
		p.JWKSURI = strings.TrimSpace(p.JWKSURI)
		p.ClientID = strings.TrimSpace(p.ClientID)
		p.ClientSecret = strings.TrimSpace(p.ClientSecret)
		p.RedirectURI = strings.TrimSpace(p.RedirectURI)

		if p.Slug == "" || len(p.Slug) > 64 {
			return fmt.Errorf("AUTH_SSO_OIDC_PROVIDERS[%d].slug must be 1-64 characters", i)
		}
		for _, r := range p.Slug {
			if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' && r != '_' {
				return fmt.Errorf("AUTH_SSO_OIDC_PROVIDERS[%d].slug contains invalid characters", i)
			}
		}
		if _, dup := seenSlugs[p.Slug]; dup {
			return fmt.Errorf("AUTH_SSO_OIDC_PROVIDERS contains duplicate slug %q", p.Slug)
		}
		seenSlugs[p.Slug] = struct{}{}
		if p.Name == "" || len(p.Name) > 100 {
			return fmt.Errorf("AUTH_SSO_OIDC_PROVIDERS[%d].name must be 1-100 characters", i)
		}
		if !p.Enabled {
			continue
		}
		if err := validateSSOURL("issuer", p.Issuer, production); err != nil {
			return fmt.Errorf("AUTH_SSO_OIDC_PROVIDERS[%d]: %w", i, err)
		}
		if p.ClientID == "" {
			return fmt.Errorf("AUTH_SSO_OIDC_PROVIDERS[%d].client_id is required when enabled", i)
		}
		if err := validateSSOURL("redirect_uri", p.RedirectURI, production); err != nil {
			return fmt.Errorf("AUTH_SSO_OIDC_PROVIDERS[%d]: %w", i, err)
		}
		for _, allowed := range p.AllowedRedirectURIs {
			if err := validateSSOURL("allowed_redirect_uris", strings.TrimSpace(allowed), production); err != nil {
				return fmt.Errorf("AUTH_SSO_OIDC_PROVIDERS[%d]: %w", i, err)
			}
		}
	}
	return nil
}

func validateSSOURL(field, raw string, production bool) error {
	if raw == "" {
		return fmt.Errorf("%s is required when enabled", field)
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return fmt.Errorf("%s must be a valid URL", field)
	}
	if production && parsed.Scheme != "https" {
		return fmt.Errorf("%s must use https in production", field)
	}
	if parsed.Scheme != "https" && parsed.Scheme != "http" {
		return fmt.Errorf("%s must use http or https", field)
	}
	return nil
}

func validateOperatorConfig(cfg *Config, selected bool) error {
	operator := cfg.Operator
	if !selected {
		return nil
	}
	if len(operator.AllowedOrigins) == 0 {
		return fmt.Errorf("OPERATOR_ALLOWED_ORIGINS is required when the operator starter is selected")
	}
	for _, raw := range operator.AllowedOrigins {
		origin := strings.TrimSpace(raw)
		parsed, err := url.Parse(origin)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") ||
			parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.User != nil ||
			strings.Contains(origin, "*") || origin != parsed.Scheme+"://"+parsed.Host {
			return fmt.Errorf("OPERATOR_ALLOWED_ORIGINS must list exact scheme://host[:port] origins without wildcards or paths")
		}
		if cfg.IsProduction() && parsed.Scheme != "https" {
			return fmt.Errorf("OPERATOR_ALLOWED_ORIGINS must use https in production")
		}
	}
	name := strings.TrimSpace(operator.SessionCookieName)
	if name != "" && !validCookieName(name) {
		return fmt.Errorf("OPERATOR_SESSION_COOKIE_NAME must be a valid cookie token")
	}
	if strings.HasPrefix(name, "__Host-") && !cfg.IsProduction() {
		return fmt.Errorf("OPERATOR_SESSION_COOKIE_NAME may use the __Host- prefix only in production, where cookies are Secure")
	}
	if name != "" && cfg.IsProduction() && !strings.HasPrefix(name, "__Host-") {
		return fmt.Errorf("OPERATOR_SESSION_COOKIE_NAME must keep the __Host- prefix in production, " +
			"which binds the cookie to the API host over HTTPS")
	}
	return nil
}

func validCookieName(name string) bool {
	if name == "" || len(name) > 64 {
		return false
	}
	for _, r := range name {
		if r <= 0x20 || r >= 0x7f || strings.ContainsRune("()<>@,;:\\\"/[]?={}", r) {
			return false
		}
	}
	return true
}
