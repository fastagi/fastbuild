package config

// Default values that environment variables may override.

import (
	"time"
)

const (
	// DefaultServerHost keeps local runs off external interfaces unless explicitly configured.
	DefaultServerHost = "127.0.0.1"
	// DefaultServerPort is shared by the HTTP server and local health probe.
	DefaultServerPort = 8025

	defaultServerReadTimeoutSeconds       = 60
	defaultServerReadHeaderTimeoutSeconds = 10
	defaultServerWriteTimeoutSeconds      = 190
	defaultServerIdleTimeoutSeconds       = 120
	defaultServerMaxHeaderBytes           = 64 * 1024

	// DefaultMiddlewareRequestTimeoutSeconds is shared by config loading and timeout middleware.
	DefaultMiddlewareRequestTimeoutSeconds = 180
	// DefaultStreamMaxDuration bounds a route declared streaming, in place of the request timeout.
	DefaultStreamMaxDuration = 10 * time.Minute
	// MaxStreamMaxDuration is the longest stream limit configuration accepts.
	MaxStreamMaxDuration = time.Hour
	// DefaultRealtimeMaxStreams bounds open event streams per process.
	DefaultRealtimeMaxStreams = 1000
	// DefaultRealtimeMaxStreamsPerUser bounds one user's open event streams per process.
	DefaultRealtimeMaxStreamsPerUser = 10
	// DefaultRealtimeSessionCheckInterval bounds how long a stream outlives a revoked session.
	DefaultRealtimeSessionCheckInterval = 30 * time.Second
	// MinRealtimeSessionCheckInterval keeps session checks from loading the database.
	MinRealtimeSessionCheckInterval = time.Second
	// MaxRealtimeSessionCheckInterval keeps revocation prompt.
	MaxRealtimeSessionCheckInterval = 5 * time.Minute
	// DefaultEmailRequestTimeout caps one outbound provider call.
	DefaultEmailRequestTimeout = 10 * time.Second
	// DefaultSMTPPort is the mail submission port, which expects STARTTLS.
	DefaultSMTPPort = 587
	// DefaultMailLocale is the language of mail whose reader's language is unknown.
	DefaultMailLocale = "en"
	// DefaultDatabaseMaxOpenConns bounds total PostgreSQL connections per process.
	DefaultDatabaseMaxOpenConns = 100
	// DefaultDatabaseConnMaxIdleTime retires unused connections before infrastructure changes make them stale.
	DefaultDatabaseConnMaxIdleTime = 15 * time.Minute
	// DefaultDatabaseConnMaxLifetime rotates every connection even when continuously reused.
	DefaultDatabaseConnMaxLifetime = time.Hour
	// DefaultDatabaseConnectTimeout bounds startup connection establishment and ping.
	DefaultDatabaseConnectTimeout = 5 * time.Second
	// DefaultDatabaseQueryExecMode keeps the PostgreSQL simple protocol: it works behind every pooler
	// mode and never caches a statement that a schema migration could invalidate.
	DefaultDatabaseQueryExecMode = "simple_protocol"
	// DefaultAIRequestTimeout caps one complete provider call or streaming session.
	DefaultAIRequestTimeout = 120 * time.Second
	// DefaultAIMaxInputBytes bounds input plus instructions before provider serialization.
	DefaultAIMaxInputBytes = 1024 * 1024
	// DefaultAIMaxResponseBytes bounds a decompressed one-shot provider response.
	DefaultAIMaxResponseBytes int64 = 4 * 1024 * 1024
	// DefaultAIMaxStreamEventBytes bounds one provider SSE event line.
	DefaultAIMaxStreamEventBytes = 1024 * 1024
	// DefaultOrganizationInvitationTTL bounds one organization invitation token.
	DefaultOrganizationInvitationTTL = 7 * 24 * time.Hour
	// DefaultAuthenticationSessionTTL is the absolute lifetime of one user session.
	DefaultAuthenticationSessionTTL = 30 * 24 * time.Hour
	// DefaultAuthenticationSessionIdleTimeout expires an inactive user session.
	DefaultAuthenticationSessionIdleTimeout = 7 * 24 * time.Hour
	// DefaultAuthenticationSessionTouchInterval bounds persistence writes for active sessions.
	DefaultAuthenticationSessionTouchInterval = 5 * time.Minute
	// DefaultAuthenticationSessionRetention keeps terminal rows briefly for operations and audit correlation.
	DefaultAuthenticationSessionRetention = 30 * 24 * time.Hour
	// DefaultAuthenticationNativeAccessTTL is the short lifetime of a native-client access token.
	DefaultAuthenticationNativeAccessTTL = 15 * time.Minute
	// DefaultAuthenticationMFAChallengeTTL bounds one pending MFA login challenge.
	DefaultAuthenticationMFAChallengeTTL = 5 * time.Minute
	// DefaultAuthenticationSSOOIDCStateTTL bounds one pending OIDC PKCE state/nonce record.
	DefaultAuthenticationSSOOIDCStateTTL = 10 * time.Minute
	// DefaultAuthenticationSSOOIDCTimeout bounds outbound OIDC discovery, token exchange, and JWKS fetches.
	DefaultAuthenticationSSOOIDCTimeout = 10 * time.Second
	// DefaultAuthenticationPasskeyChallengeTTL bounds one passkey ceremony.
	DefaultAuthenticationPasskeyChallengeTTL = 5 * time.Minute
	// DefaultAuthenticationPasskeysPerUser caps the passkeys of one account.
	DefaultAuthenticationPasskeysPerUser = 10
	// MaxAuthenticationPasskeysPerUser is the highest cap a deployment can configure.
	MaxAuthenticationPasskeysPerUser = 50
	// DefaultObjectStorageRequestTimeout bounds one provider metadata or object operation.
	DefaultObjectStorageRequestTimeout = 30 * time.Second
	// DefaultAssetMaxBytes bounds the first single-object asset workflow.
	DefaultAssetMaxBytes int64 = 10 * 1024 * 1024
	// DefaultAssetUploadGrantTTL keeps upload bearer credentials short-lived.
	DefaultAssetUploadGrantTTL = 10 * time.Minute
	// DefaultAssetDownloadGrantTTL keeps download bearer credentials short-lived.
	DefaultAssetDownloadGrantTTL = 5 * time.Minute
	// DefaultAssetPendingTTL bounds incomplete staging-object lifetime.
	DefaultAssetPendingTTL = time.Hour
	// DefaultWebhookRequestTimeout bounds one outbound receiver call.
	DefaultWebhookRequestTimeout = 15 * time.Second
	// DefaultWebhookMaxResponseBytes bounds receiver response draining.
	DefaultWebhookMaxResponseBytes int64 = 64 * 1024
	// DefaultWebhookSecretOverlap permits zero-downtime consumer key rotation.
	DefaultWebhookSecretOverlap = 24 * time.Hour
	// DefaultWebhookEventRetention bounds the built-in replay horizon.
	DefaultWebhookEventRetention = 30 * 24 * time.Hour
)
