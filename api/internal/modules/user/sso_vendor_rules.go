package user

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/fastagi/fastbuild/api/internal/infra/config"
)

// microsoftTenantPlaceholder is what Microsoft's shared key document writes in place of a tenant ID.
var microsoftTenantPlaceholder = regexp.MustCompile(`(?i)\{tenantid\}`)

// verifyTokenIssuer checks iss. Generic providers must match the configured issuer. Google documents
// two spellings of its own. Microsoft's depends on the tenant that signed the person in.
func verifyTokenIssuer(provider config.SSOOIDCProviderConfig, claims *oidcIDTokenClaims) error {
	var valid bool
	switch provider.Kind {
	case config.SSOProviderGoogle:
		valid = claims.Issuer == provider.Issuer || claims.Issuer == strings.TrimPrefix(provider.Issuer, "https://")
	case config.SSOProviderMicrosoft:
		valid = microsoftTenantAllowed(provider.Tenant, claims.TenantID) &&
			claims.Issuer == strings.TrimSuffix(provider.Issuer, "/"+provider.Tenant+"/v2.0")+"/"+claims.TenantID+"/v2.0"
	default:
		valid = strings.TrimRight(claims.Issuer, "/") == strings.TrimRight(provider.Issuer, "/")
	}
	if !valid {
		return fmt.Errorf("ID token issuer mismatch")
	}
	return nil
}

// microsoftTenantAllowed applies the configured audience to the token's own tenant. The sign-in page
// already restricts it, but the token is what is trusted.
func microsoftTenantAllowed(configured, tenantID string) bool {
	if !config.IsTenantGUID(tenantID) {
		return false
	}
	switch configured {
	case "common":
		return true
	case "organizations":
		return tenantID != config.MicrosoftConsumerTenantID
	case "consumers":
		return tenantID == config.MicrosoftConsumerTenantID
	default:
		return tenantID == configured
	}
}

// microsoftKeysFor keeps the keys that may sign for the token's issuer. The shared document also
// lists keys that belong to one tenant only, and Microsoft requires this check.
func microsoftKeysFor(jwks *oidcJWKS, claims *oidcIDTokenClaims) *oidcJWKS {
	allowed := &oidcJWKS{}
	for _, key := range jwks.Keys {
		if microsoftTenantPlaceholder.ReplaceAllLiteralString(key.Issuer, claims.TenantID) == claims.Issuer {
			allowed.Keys = append(allowed.Keys, key)
		}
	}
	return allowed
}

// microsoftIdentity identifies the person by tenant and object ID, the pair Microsoft documents as
// immutable and never reused. The address is a suggestion that a tenant administrator can set to
// anything, so it is never treated as verified, whatever the token claims.
func microsoftIdentity(identity *OIDCVerifiedIdentity, claims *oidcIDTokenClaims) (*OIDCVerifiedIdentity, error) {
	if !config.IsTenantGUID(claims.ObjectID) {
		return nil, fmt.Errorf("ID token missing object ID")
	}
	identity.Subject = claims.TenantID + ":" + claims.ObjectID
	identity.EmailVerified = false
	if identity.Email == "" {
		identity.Label = maskEmail(strings.TrimSpace(claims.PreferredUsername))
	}
	return identity, nil
}

// googleVouchesForEmail follows Google's own rule. It is authoritative for Gmail and for Workspace
// addresses; for any other address email_verified only says that the person once held it.
func googleVouchesForEmail(claims *oidcIDTokenClaims) bool {
	return claims.EmailVerified &&
		(claims.HostedDomain != "" || strings.HasSuffix(strings.ToLower(strings.TrimSpace(claims.Email)), "@gmail.com"))
}
