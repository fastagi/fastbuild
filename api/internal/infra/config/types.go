package config

// Typed configuration sections. Load in config.go is the only code that fills them.

import (
	"fmt"
	"strings"
	"time"
)

type AppConfig struct {
	Name  string
	Env   string
	Debug bool
	URL   string
}

type ServerConfig struct {
	Host              string
	Port              int
	Mode              string
	ReadTimeout       int
	ReadHeaderTimeout int
	WriteTimeout      int
	IdleTimeout       int
	MaxHeaderBytes    int
	TrustedProxies    []string
	// DiagnosticsAddr serves Go runtime profiles (pprof) when set. It must be a loopback address;
	// reach it with `kubectl port-forward` or an SSH tunnel, never through the public listener.
	DiagnosticsAddr string
}

// AuditWriteMode values select when request audit records are written.
const (
	// AuditWriteModeAsync queues request audit records and writes them in batches off the response
	// path; a graceful shutdown drains the queue.
	AuditWriteModeAsync = "async"
	// AuditWriteModeSync writes each request audit record before the response completes.
	AuditWriteModeSync = "sync"
)

// AuditConfig holds audit starter runtime policy.
type AuditConfig struct {
	WriteMode string
}

// MiddlewareConfig holds middleware configuration
type MiddlewareConfig struct {
	RequestTimeout          int                           // Request timeout in seconds, default 180 (3 min)
	StreamMaxDuration       time.Duration                 // Longest life of a route declared streaming, default 10m
	BodyLimit               int64                         // Max body size in bytes, default 10MB
	RateLimit               RateLimitConfig               // Production default request rate guardrail
	AuthenticationRateLimit AuthenticationRateLimitConfig // Public authentication abuse guardrails
	RateLimitStore          RateLimitStoreConfig          // Backend shared by every rate-limit rule
}

// Rate-limit store backends and outage policies.
const (
	RateLimitStoreMemory   = "memory"
	RateLimitStorePostgres = "postgres"

	RateLimitStoreFailureLocal  = "local"
	RateLimitStoreFailureOpen   = "open"
	RateLimitStoreFailureClosed = "closed"

	DefaultRateLimitStoreTimeout = 50 * time.Millisecond
	MaxRateLimitStoreTimeout     = time.Second
)

// RateLimitStoreConfig selects where fixed-window counters live. The default memory store enforces
// each budget per replica; postgres shares one budget across replicas at the cost of one database
// round trip per decision. Failure decides what a decision does when that round trip fails or
// exceeds Timeout: local (enforce a process-local budget), open (allow), or closed (deny).
type RateLimitStoreConfig struct {
	Driver  string
	Timeout time.Duration
	Failure string
}

// DefaultRateLimitMaxBuckets bounds one process-local limiter store by default.
const DefaultRateLimitMaxBuckets = 10_000

// RateLimitConfig holds default HTTP rate limit configuration.
type RateLimitConfig struct {
	Enabled    bool
	Max        int
	Window     time.Duration
	MaxBuckets int
	SkipPaths  []string
}

// RateLimitRuleConfig defines one fixed-window quota.
type RateLimitRuleConfig struct {
	Max    int
	Window time.Duration
}

// AuthenticationEndpointRateLimitConfig applies independent quotas to the
// request source and the normalized, hashed subject targeted by the request.
type AuthenticationEndpointRateLimitConfig struct {
	PerIP      RateLimitRuleConfig
	PerSubject RateLimitRuleConfig
}

// AuthenticationRateLimitConfig controls public authentication endpoint
// guardrails. Per-subject rules may be left at zero when they do not add a
// meaningful boundary for an endpoint.
type AuthenticationRateLimitConfig struct {
	Enabled              bool
	MaxBucketsPerRule    int
	Login                AuthenticationEndpointRateLimitConfig
	Register             AuthenticationEndpointRateLimitConfig
	PasswordReset        AuthenticationEndpointRateLimitConfig
	PasswordResetConfirm AuthenticationEndpointRateLimitConfig
}

// Realtime event transports.
const (
	// RealtimeDriverPostgres delivers between replicas over LISTEN/NOTIFY.
	RealtimeDriverPostgres = "postgres"
	// RealtimeDriverMemory delivers inside one process only.
	RealtimeDriverMemory = "memory"
	// RealtimeDriverDisabled refuses event streams, so clients poll.
	RealtimeDriverDisabled = "disabled"
)

// RealtimeConfig controls server-to-client event streams. A zero limit or interval selects its
// default.
type RealtimeConfig struct {
	Driver string
	// ListenDSN overrides the connection string of the one LISTEN connection per process. It is
	// needed when DB_HOST is a transaction-mode pooler, through which LISTEN does not work.
	ListenDSN string
	// MaxStreams bounds open streams in one process.
	MaxStreams int
	// MaxStreamsPerUser bounds one user's open streams in one process.
	MaxStreamsPerUser int
	// SessionCheckInterval is how often an open stream confirms that its session is still valid, and
	// so the longest a stream outlives a revoked session.
	SessionCheckInterval time.Duration
}

// MetricsConfig controls HTTP request instrumentation and the Prometheus endpoint.
type MetricsConfig struct {
	Enabled bool
}

type DatabaseConfig struct {
	Enabled              bool
	Driver               string
	Host                 string
	Port                 int
	Name                 string
	Username             string
	Password             string
	SSLMode              string
	Timezone             string
	MaxIdleConns         int
	MaxOpenConns         int
	ConnMaxIdleTime      time.Duration
	ConnMaxLifetime      time.Duration
	ConnectTimeout       time.Duration
	LogLevel             string
	SlowThreshold        time.Duration
	IgnoreRecordNotFound bool
	// QueryExecMode is the pgx query execution mode; see docs/DATABASE.md for the tradeoff.
	QueryExecMode string
}

// UsesSimpleProtocol reports whether queries use the PostgreSQL simple protocol, the default when
// QueryExecMode is unset.
func (d DatabaseConfig) UsesSimpleProtocol() bool {
	return d.QueryExecMode == "" || d.QueryExecMode == DefaultDatabaseQueryExecMode
}

// DBName returns the database name (alias for Name)
func (d DatabaseConfig) DBName() string {
	return d.Name
}

// Validate rejects ambiguous drivers, unbounded pools, inert lifetime policy,
// and incomplete connection settings before any database resource is created.
func (d DatabaseConfig) Validate() error {
	if !d.Enabled {
		return nil
	}
	if d.Driver != "postgres" {
		return fmt.Errorf("DB_DRIVER must be postgres")
	}
	if d.MaxOpenConns <= 0 {
		return fmt.Errorf("DB_MAX_OPEN_CONNS must be greater than 0 to keep the pool bounded")
	}
	if d.MaxIdleConns < 0 || d.MaxIdleConns > d.MaxOpenConns {
		return fmt.Errorf("DB_MAX_IDLE_CONNS must be between 0 and DB_MAX_OPEN_CONNS")
	}
	if d.ConnMaxIdleTime <= 0 {
		return fmt.Errorf("DB_CONN_MAX_IDLE_TIME must be greater than 0")
	}
	if d.ConnMaxLifetime <= 0 {
		return fmt.Errorf("DB_CONN_MAX_LIFETIME must be greater than 0")
	}
	if d.ConnMaxIdleTime > d.ConnMaxLifetime {
		return fmt.Errorf("DB_CONN_MAX_IDLE_TIME must not exceed DB_CONN_MAX_LIFETIME")
	}
	if d.ConnectTimeout <= 0 {
		return fmt.Errorf("DB_CONNECT_TIMEOUT must be greater than 0")
	}
	if d.SlowThreshold <= 0 {
		return fmt.Errorf("DB_SLOW_THRESHOLD must be greater than 0")
	}
	switch d.QueryExecMode {
	case "", "simple_protocol", "cache_statement", "cache_describe", "describe_exec":
	default:
		return fmt.Errorf("DB_QUERY_EXEC_MODE must be simple_protocol, cache_statement, cache_describe, or describe_exec")
	}
	switch strings.ToLower(strings.TrimSpace(d.LogLevel)) {
	case "", "silent", "error", "warn", "warning", "info":
	default:
		return fmt.Errorf("DB_LOG_LEVEL must be one of silent, error, warn, or info")
	}

	if strings.TrimSpace(d.Host) == "" {
		return fmt.Errorf("DB_HOST is required for postgres")
	}
	if d.Port < 1 || d.Port > 65_535 {
		return fmt.Errorf("DB_PORT must be between 1 and 65535")
	}
	if strings.TrimSpace(d.Name) == "" {
		return fmt.Errorf("DB_NAME is required for postgres")
	}
	if strings.TrimSpace(d.Username) == "" {
		return fmt.Errorf("DB_USERNAME is required for postgres")
	}
	if d.Password == "" {
		return fmt.Errorf("DB_PASSWORD is required for postgres")
	}
	if strings.TrimSpace(d.Timezone) == "" {
		return fmt.Errorf("DB_TIMEZONE is required for postgres")
	}
	switch d.SSLMode {
	case "disable", "allow", "prefer", "require", "verify-ca", "verify-full":
	default:
		return fmt.Errorf("DB_SSLMODE must be a supported PostgreSQL SSL mode")
	}
	return nil
}

type QueueConfig struct {
	Driver            string
	DefaultQueue      string
	BufferSize        int
	WorkerConcurrency int
	WorkerSleep       time.Duration
	WorkerTimeout     time.Duration
	LeaseDuration     time.Duration
	HeartbeatInterval time.Duration
}

type SchedulerConfig struct {
	Enabled bool
}

// SSOOIDCProviderConfig defines one configured OpenID Connect enterprise SSO provider.
type SSOOIDCProviderConfig struct {
	Slug                  string   `json:"slug"`
	Name                  string   `json:"name"`
	Enabled               bool     `json:"enabled"`
	Issuer                string   `json:"issuer"`
	AuthorizationEndpoint string   `json:"authorization_endpoint"`
	TokenEndpoint         string   `json:"token_endpoint"`
	JWKSURI               string   `json:"jwks_uri"`
	ClientID              string   `json:"client_id"`
	ClientSecret          string   `json:"client_secret"`
	RedirectURI           string   `json:"redirect_uri"`
	AllowedRedirectURIs   []string `json:"allowed_redirect_uris"`
	Scopes                []string `json:"scopes"`
	// DisableEmailLinking stops this provider from linking to an existing account by email address.
	// Set it for a provider whose users or tenant administrators choose the address themselves.
	DisableEmailLinking bool `json:"disable_email_linking"`

	// Kind, Tenant, and APIEndpoint describe a built-in provider and cannot be set from JSON.
	Kind        SSOProviderKind `json:"-"`
	Tenant      string          `json:"-"`
	APIEndpoint string          `json:"-"`
}

// SSOProviderKind selects the protocol and the trust rules of a sign-in provider.
type SSOProviderKind string

// Provider kinds. The zero value is a generic OpenID Connect provider.
const (
	SSOProviderGeneric   SSOProviderKind = ""
	SSOProviderGoogle    SSOProviderKind = "google"
	SSOProviderGitHub    SSOProviderKind = "github"
	SSOProviderMicrosoft SSOProviderKind = "microsoft"
)

// SocialSignInConfig turns on built-in providers. A provider without a client ID is off.
type SocialSignInConfig struct {
	// RedirectURI is the browser address every built-in provider returns to.
	RedirectURI string
	Google      SocialProviderConfig
	GitHub      SocialProviderConfig
	Microsoft   SocialProviderConfig
	// MicrosoftTenant is common, organizations, consumers, or one tenant ID.
	MicrosoftTenant string
}

// SocialProviderConfig holds the credentials of one built-in provider.
type SocialProviderConfig struct {
	ClientID     string
	ClientSecret string
	// Authority and APIAuthority replace the vendor's addresses. They are not read from the
	// environment; tests point them at a local server.
	Authority    string
	APIAuthority string
}

// AuthenticationConfig owns the server-side user session, MFA, and SSO lifecycle.
type AuthenticationConfig struct {
	SessionTTL           time.Duration
	SessionIdleTimeout   time.Duration
	SessionTouchInterval time.Duration
	SessionRetention     time.Duration
	NativeAccessTTL      time.Duration
	MFAEncryptionKey     string
	// MFAPreviousEncryptionKeys are retired MFA keys that still decrypt stored secrets during a
	// key rotation. New secrets are always encrypted with MFAEncryptionKey.
	MFAPreviousEncryptionKeys []string
	MFAIssuer                 string
	MFAChallengeTTL           time.Duration
	SSOOIDCProviders          []SSOOIDCProviderConfig
	SSOOIDCProvidersRaw       string
	SSOOIDCStateTTL           time.Duration
	SSOOIDCTimeout            time.Duration
	Social                    SocialSignInConfig
	Passkey                   PasskeyConfig
}

// PasskeyConfig identifies this deployment to WebAuthn clients. An empty RPID turns passkeys off.
// Changing RPID later makes every registered passkey unusable.
type PasskeyConfig struct {
	RPID         string
	RPName       string
	Origins      []string
	ChallengeTTL time.Duration
	MaxPerUser   int
}

type LogConfig struct {
	Level       string
	File        string
	Stdout      bool
	FileEnabled bool
	JSON        bool
}

type SentryConfig struct {
	DSN string
}

type CORSConfig struct {
	AllowOrigins     []string
	AllowMethods     []string
	AllowHeaders     []string
	ExposeHeaders    []string
	AllowCredentials bool
}

// Mail drivers. An empty MAIL_DRIVER selects resend when RESEND_API_KEY is set and leaves mail
// disabled otherwise, so a deployment from before MAIL_DRIVER existed keeps working.
const (
	MailDriverResend = "resend"
	MailDriverSMTP   = "smtp"
	// MailDriverLog writes each message to the log instead of sending it. Development only.
	MailDriverLog = "log"

	SMTPEncryptionSTARTTLS = "starttls"
	SMTPEncryptionTLS      = "tls"
	SMTPEncryptionNone     = "none"
)

// EmailConfig holds the outbound mail transport and the brand every message shows.
type EmailConfig struct {
	Driver string
	// From is the sender mailbox, such as "Acme <noreply@example.com>".
	From string
	// ReplyTo is the default Reply-To address. Empty sends none.
	ReplyTo string
	// SupportAddress is the help contact shown in the message footer. Empty hides it.
	SupportAddress string
	// BaseURL is the product address messages link to. It defaults to APP_URL.
	BaseURL string
	// DefaultLocale is used when a reader's language is unknown.
	DefaultLocale  string
	ResendAPIKey   string
	RequestTimeout time.Duration
	// QueueEncryptionKey seals queued mail, which carries one-time tokens, at rest.
	QueueEncryptionKey string
	SMTP               SMTPConfig
}

// SMTPConfig holds the SMTP transport settings.
type SMTPConfig struct {
	Host       string
	Port       int
	Username   string
	Password   string
	Encryption string
}

// ResolvedDriver returns the mail driver in effect, or an empty string when mail is disabled.
func (c EmailConfig) ResolvedDriver() string {
	driver := strings.ToLower(strings.TrimSpace(c.Driver))
	if driver == "" && strings.TrimSpace(c.ResendAPIKey) != "" {
		return MailDriverResend
	}
	return driver
}

// Enabled reports whether a mail driver is selected.
func (c EmailConfig) Enabled() bool {
	return c.ResolvedDriver() != ""
}

// OrganizationConfig holds optional organization starter policy.
type OrganizationConfig struct {
	InvitationTTL time.Duration
}

type AIProviderConfig struct {
	APIKey  string
	BaseURL string
}

// AIFallback names a provider and model that answers when the default one is unavailable.
type AIFallback struct {
	Provider string
	Model    string
}

type AIConfig struct {
	Enabled         bool
	DefaultProvider string
	DefaultModel    string
	RequestTimeout  time.Duration
	// Fallbacks are tried in order. Empty turns failover off.
	Fallbacks []AIFallback
	// FailoverTimeout bounds a whole call with fallbacks; zero is twice RequestTimeout.
	FailoverTimeout     time.Duration
	MaxInputBytes       int
	MaxResponseBytes    int64
	MaxStreamEventBytes int
	OpenAI              AIProviderConfig
	Anthropic           AIProviderConfig
	// To add a new provider: add a field here, wire it in config.Load,
	// and register the provider in ai.NewManager.
}

type R2Config struct {
	AccessKeyID     string
	SecretAccessKey string
	Bucket          string
	Region          string
	Endpoint        string
}

// ObjectStorageConfig selects a provider-neutral object adapter.
type ObjectStorageConfig struct {
	Driver         string
	LocalRoot      string
	RequestTimeout time.Duration
}

// AssetConfig owns policy for the optional asset starter rather than provider details.
type AssetConfig struct {
	TransferSigningKey string
	MaxBytes           int64
	UploadGrantTTL     time.Duration
	DownloadGrantTTL   time.Duration
	PendingTTL         time.Duration
}

// WebhookConfig owns outbound delivery safety and retention policy.
type WebhookConfig struct {
	EncryptionKey string
	// PreviousEncryptionKeys are retired keys that still decrypt stored signing secrets during a
	// key rotation. New secrets are always encrypted with EncryptionKey.
	PreviousEncryptionKeys []string
	RequestTimeout         time.Duration
	MaxResponseBytes       int64
	SecretOverlap          time.Duration
	EventRetention         time.Duration
	AllowInsecureHTTP      bool
	AllowPrivateTargets    bool
}

// OperatorConfig configures the optional platform-operator starter and its Admin Console session.
type OperatorConfig struct {
	// AllowedOrigins are the exact browser origins allowed to send unsafe operator requests.
	AllowedOrigins []string
	// SessionCookieName overrides the operator session cookie name.
	SessionCookieName string
}

// TracingConfig holds OpenTelemetry tracing configuration
type TracingConfig struct {
	Enabled    bool
	Endpoint   string  // OTLP endpoint (e.g., "localhost:4317")
	Insecure   bool    // Use insecure connection
	SampleRate float64 // Sampling rate (0.0 to 1.0)
}
