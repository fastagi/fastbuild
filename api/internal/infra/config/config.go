package config

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fastagi/fastbuild/api/pkg/env"
)

// GlobalConfig stores the global configuration
var GlobalConfig *Config

// Config holds all application configuration
type Config struct {
	App            AppConfig
	Starters       StarterConfig
	Server         ServerConfig
	Database       DatabaseConfig
	Queue          QueueConfig
	Scheduler      SchedulerConfig
	Authentication AuthenticationConfig
	Log            LogConfig
	Sentry         SentryConfig
	CORS           CORSConfig
	Email          EmailConfig
	Organization   OrganizationConfig
	AI             AIConfig
	ObjectStorage  ObjectStorageConfig
	Asset          AssetConfig
	Webhook        WebhookConfig
	Audit          AuditConfig
	Operator       OperatorConfig
	R2             R2Config
	Middleware     MiddlewareConfig
	Realtime       RealtimeConfig
	Metrics        MetricsConfig
	Tracing        TracingConfig
}

// StarterConfig controls additive activation of starters that are not part of the defaults.
type StarterConfig struct {
	Optional []string
}

// IsProduction reports whether this snapshot uses a production environment
// alias. Keep production-sensitive defaults and validation on this method.
func (c *Config) IsProduction() bool {
	return c != nil && isProductionEnvironment(c.App.Env)
}

// ValidateDatabase applies the database policy shared by configuration loading
// and alternate bootstraps that construct the database directly.
func (c *Config) ValidateDatabase() error {
	if c == nil {
		return fmt.Errorf("database configuration is required")
	}
	if err := c.Database.Validate(); err != nil {
		return err
	}
	if c.IsProduction() && c.Database.Enabled && c.Database.Driver == "postgres" {
		switch c.Database.SSLMode {
		case "require", "verify-ca", "verify-full":
		default:
			return fmt.Errorf("DB_SSLMODE must require TLS in production; use require, verify-ca, or verify-full")
		}
	}
	return nil
}

// Load loads configuration from environment variables
func Load() (*Config, error) {
	if err := env.Load(); err != nil {
		return nil, fmt.Errorf("load environment: %w", err)
	}

	appEnv := env.AppEnv()
	isProd := isProductionEnvironment(appEnv)
	appDebug := env.GetBool("APP_DEBUG", !isProd)
	if legacy := configuredLegacyJWTKey(); legacy != "" {
		return nil, fmt.Errorf("%s is no longer supported; FastBuild user authentication now uses opaque server-side sessions", legacy)
	}
	databaseConfig, err := loadDatabaseConfig()
	if err != nil {
		return nil, err
	}

	cfg := &Config{
		App: AppConfig{
			Name:  env.Get("APP_NAME", "FastBuild"),
			Env:   appEnv,
			Debug: appDebug,
			URL:   env.Get("APP_URL", "http://localhost:8025"),
		},
		Starters: StarterConfig{
			Optional: env.GetSlice("OPTIONAL_STARTERS", []string{}),
		},
		Server: ServerConfig{
			Host:              env.Get("SERVER_HOST", DefaultServerHost),
			Port:              env.GetInt("SERVER_PORT", DefaultServerPort),
			Mode:              env.Get("SERVER_MODE", env.Get("GIN_MODE", defaultServerMode(isProd))),
			ReadTimeout:       env.GetInt("SERVER_READ_TIMEOUT", defaultServerReadTimeoutSeconds),
			ReadHeaderTimeout: env.GetInt("SERVER_READ_HEADER_TIMEOUT", defaultServerReadHeaderTimeoutSeconds),
			WriteTimeout:      env.GetInt("SERVER_WRITE_TIMEOUT", defaultServerWriteTimeoutSeconds),
			IdleTimeout:       env.GetInt("SERVER_IDLE_TIMEOUT", defaultServerIdleTimeoutSeconds),
			MaxHeaderBytes:    env.GetInt("SERVER_MAX_HEADER_BYTES", defaultServerMaxHeaderBytes),
			TrustedProxies:    env.GetSlice("SERVER_TRUSTED_PROXIES", []string{}),
			DiagnosticsAddr:   strings.TrimSpace(env.Get("SERVER_DIAGNOSTICS_ADDR", "")),
		},
		Database: databaseConfig,
		Queue: QueueConfig{
			Driver:            env.Get("QUEUE_DRIVER", "sync"),
			DefaultQueue:      env.Get("QUEUE_DEFAULT", "default"),
			BufferSize:        env.GetInt("QUEUE_BUFFER_SIZE", 256),
			WorkerConcurrency: env.GetInt("QUEUE_WORKER_CONCURRENCY", 1),
			WorkerSleep:       env.GetDuration("QUEUE_WORKER_SLEEP", time.Second),
			WorkerTimeout:     env.GetDuration("QUEUE_WORKER_TIMEOUT", 60*time.Second),
			LeaseDuration:     env.GetDuration("QUEUE_LEASE_DURATION", 90*time.Second),
			HeartbeatInterval: env.GetDuration("QUEUE_HEARTBEAT_INTERVAL", 20*time.Second),
		},
		Scheduler: SchedulerConfig{
			Enabled: env.GetBool("SCHEDULER_ENABLED", false),
		},
		Authentication: AuthenticationConfig{
			SessionTTL:                env.GetDuration("AUTH_SESSION_TTL", DefaultAuthenticationSessionTTL),
			SessionIdleTimeout:        env.GetDuration("AUTH_SESSION_IDLE_TIMEOUT", DefaultAuthenticationSessionIdleTimeout),
			SessionTouchInterval:      env.GetDuration("AUTH_SESSION_TOUCH_INTERVAL", DefaultAuthenticationSessionTouchInterval),
			SessionRetention:          env.GetDuration("AUTH_SESSION_RETENTION", DefaultAuthenticationSessionRetention),
			NativeAccessTTL:           env.GetDuration("AUTH_NATIVE_ACCESS_TTL", DefaultAuthenticationNativeAccessTTL),
			MFAEncryptionKey:          strings.TrimSpace(env.Get("AUTH_MFA_ENCRYPTION_KEY", "")),
			MFAPreviousEncryptionKeys: splitKeyList(env.Get("AUTH_MFA_PREVIOUS_ENCRYPTION_KEYS", "")),
			MFAIssuer:                 strings.TrimSpace(env.Get("AUTH_MFA_ISSUER", env.Get("APP_NAME", "FastBuild"))),
			MFAChallengeTTL:           env.GetDuration("AUTH_MFA_CHALLENGE_TTL", DefaultAuthenticationMFAChallengeTTL),
			SSOOIDCProvidersRaw:       strings.TrimSpace(env.Get("AUTH_SSO_OIDC_PROVIDERS", "")),
			SSOOIDCStateTTL:           env.GetDuration("AUTH_SSO_OIDC_STATE_TTL", DefaultAuthenticationSSOOIDCStateTTL),
			SSOOIDCTimeout:            env.GetDuration("AUTH_SSO_OIDC_TIMEOUT", DefaultAuthenticationSSOOIDCTimeout),
			Social: SocialSignInConfig{
				RedirectURI: strings.TrimSpace(env.Get("AUTH_SOCIAL_REDIRECT_URI", "")),
				Google: SocialProviderConfig{
					ClientID:     strings.TrimSpace(env.Get("AUTH_GOOGLE_CLIENT_ID", "")),
					ClientSecret: strings.TrimSpace(env.Get("AUTH_GOOGLE_CLIENT_SECRET", "")),
				},
				GitHub: SocialProviderConfig{
					ClientID:     strings.TrimSpace(env.Get("AUTH_GITHUB_CLIENT_ID", "")),
					ClientSecret: strings.TrimSpace(env.Get("AUTH_GITHUB_CLIENT_SECRET", "")),
				},
				Microsoft: SocialProviderConfig{
					ClientID:     strings.TrimSpace(env.Get("AUTH_MICROSOFT_CLIENT_ID", "")),
					ClientSecret: strings.TrimSpace(env.Get("AUTH_MICROSOFT_CLIENT_SECRET", "")),
				},
				MicrosoftTenant: strings.ToLower(strings.TrimSpace(env.Get("AUTH_MICROSOFT_TENANT", ""))),
			},
			Passkey: PasskeyConfig{
				RPID:         strings.TrimSpace(env.Get("AUTH_PASSKEY_RP_ID", "")),
				RPName:       firstNonBlank(env.Get("AUTH_PASSKEY_RP_NAME", ""), env.Get("APP_NAME", ""), "FastBuild"),
				Origins:      splitKeyList(env.Get("AUTH_PASSKEY_ORIGINS", "")),
				ChallengeTTL: env.GetDuration("AUTH_PASSKEY_CHALLENGE_TTL", DefaultAuthenticationPasskeyChallengeTTL),
				MaxPerUser:   env.GetInt("AUTH_PASSKEY_MAX_PER_USER", DefaultAuthenticationPasskeysPerUser),
			},
		},
		Log: LogConfig{
			Level:       env.Get("LOG_LEVEL", defaultLogLevel(isProd)),
			File:        env.Get("LOG_FILE", env.Get("LOG_FILENAME", "storage/logs/app.log")),
			Stdout:      env.GetBool("LOG_STDOUT", true),
			FileEnabled: env.GetBool("LOG_FILE_ENABLED", !isProd),
			JSON:        env.GetBool("LOG_JSON", isProd),
		},
		Sentry: SentryConfig{
			DSN: env.Get("SENTRY_DSN", ""),
		},
		CORS: CORSConfig{
			// Default to localhost-only. Production should set CORS_ALLOW_ORIGINS
			// explicitly to a comma-separated list. "*" is rejected by validate()
			// whenever AllowCredentials is true (browsers reject the combo anyway).
			AllowOrigins:     env.GetSlice("CORS_ALLOW_ORIGINS", []string{"http://localhost:3000"}),
			AllowMethods:     env.GetSlice("CORS_ALLOW_METHODS", []string{"GET", "POST", "PUT", "DELETE", "OPTIONS"}),
			AllowHeaders:     env.GetSlice("CORS_ALLOW_HEADERS", []string{"Origin", "Content-Type", "Accept", "Authorization", "Organization-Id", "Idempotency-Key", "If-Match", "X-Request-ID"}),
			ExposeHeaders:    env.GetSlice("CORS_EXPOSE_HEADERS", []string{"Content-Length", "ETag", "X-Request-ID"}),
			AllowCredentials: env.GetBool("CORS_ALLOW_CREDENTIALS", true),
		},
		Email: EmailConfig{
			Driver:             strings.ToLower(strings.TrimSpace(env.Get("MAIL_DRIVER", ""))),
			From:               env.Get("MAIL_FROM", ""),
			ReplyTo:            strings.TrimSpace(env.Get("MAIL_REPLY_TO", "")),
			SupportAddress:     strings.TrimSpace(env.Get("MAIL_SUPPORT_ADDRESS", "")),
			BaseURL:            firstNonBlank(env.Get("MAIL_BASE_URL", ""), env.Get("APP_URL", "http://localhost:8025")),
			DefaultLocale:      firstNonBlank(env.Get("MAIL_DEFAULT_LOCALE", ""), DefaultMailLocale),
			ResendAPIKey:       env.Get("RESEND_API_KEY", ""),
			RequestTimeout:     env.GetDuration("MAIL_REQUEST_TIMEOUT", DefaultEmailRequestTimeout),
			QueueEncryptionKey: strings.TrimSpace(env.Get("MAIL_QUEUE_ENCRYPTION_KEY", "")),
			SMTP: SMTPConfig{
				Host:       strings.TrimSpace(env.Get("SMTP_HOST", "")),
				Port:       env.GetInt("SMTP_PORT", DefaultSMTPPort),
				Username:   strings.TrimSpace(env.Get("SMTP_USERNAME", "")),
				Password:   env.Get("SMTP_PASSWORD", ""),
				Encryption: strings.ToLower(strings.TrimSpace(env.Get("SMTP_ENCRYPTION", SMTPEncryptionSTARTTLS))),
			},
		},
		Organization: OrganizationConfig{
			InvitationTTL: env.GetDuration("ORGANIZATION_INVITATION_TTL", DefaultOrganizationInvitationTTL),
		},
		AI: loadAIConfig(),
		ObjectStorage: ObjectStorageConfig{
			Driver:         env.Get("OBJECT_STORAGE_DRIVER", defaultObjectStorageDriver(env.GetSlice("OPTIONAL_STARTERS", []string{}), isProd)),
			LocalRoot:      env.Get("OBJECT_STORAGE_LOCAL_ROOT", "storage/objects"),
			RequestTimeout: env.GetDuration("OBJECT_STORAGE_REQUEST_TIMEOUT", DefaultObjectStorageRequestTimeout),
		},
		Asset: AssetConfig{
			TransferSigningKey: env.Get("ASSET_TRANSFER_SIGNING_KEY", ""),
			MaxBytes:           int64(env.GetInt("ASSET_MAX_BYTES", int(DefaultAssetMaxBytes))),
			UploadGrantTTL:     env.GetDuration("ASSET_UPLOAD_GRANT_TTL", DefaultAssetUploadGrantTTL),
			DownloadGrantTTL:   env.GetDuration("ASSET_DOWNLOAD_GRANT_TTL", DefaultAssetDownloadGrantTTL),
			PendingTTL:         env.GetDuration("ASSET_PENDING_TTL", DefaultAssetPendingTTL),
		},
		Webhook: WebhookConfig{
			EncryptionKey:          env.Get("WEBHOOK_ENCRYPTION_KEY", ""),
			PreviousEncryptionKeys: splitKeyList(env.Get("WEBHOOK_PREVIOUS_ENCRYPTION_KEYS", "")),
			RequestTimeout:         env.GetDuration("WEBHOOK_REQUEST_TIMEOUT", DefaultWebhookRequestTimeout),
			MaxResponseBytes:       int64(env.GetInt("WEBHOOK_MAX_RESPONSE_BYTES", int(DefaultWebhookMaxResponseBytes))),
			SecretOverlap:          env.GetDuration("WEBHOOK_SECRET_OVERLAP", DefaultWebhookSecretOverlap),
			EventRetention:         env.GetDuration("WEBHOOK_EVENT_RETENTION", DefaultWebhookEventRetention),
			AllowInsecureHTTP:      env.GetBool("WEBHOOK_ALLOW_INSECURE_HTTP", false),
			AllowPrivateTargets:    env.GetBool("WEBHOOK_ALLOW_PRIVATE_TARGETS", false),
		},
		Audit: AuditConfig{
			WriteMode: strings.TrimSpace(env.Get("AUDIT_WRITE_MODE", AuditWriteModeAsync)),
		},
		Operator: OperatorConfig{
			AllowedOrigins:    env.GetSlice("OPERATOR_ALLOWED_ORIGINS", []string{}),
			SessionCookieName: env.Get("OPERATOR_SESSION_COOKIE_NAME", ""),
		},
		R2: R2Config{
			AccessKeyID:     env.Get("R2_ACCESS_KEY_ID", ""),
			SecretAccessKey: env.Get("R2_SECRET_ACCESS_KEY", ""),
			Bucket:          env.Get("R2_BUCKET", ""),
			Region:          env.Get("R2_REGION", "auto"),
			Endpoint:        env.Get("R2_ENDPOINT", ""),
		},
		Middleware: MiddlewareConfig{
			RequestTimeout:    env.GetInt("MIDDLEWARE_REQUEST_TIMEOUT", DefaultMiddlewareRequestTimeoutSeconds),
			StreamMaxDuration: env.GetDuration("MIDDLEWARE_STREAM_MAX_DURATION", DefaultStreamMaxDuration),
			BodyLimit:         int64(env.GetInt("MIDDLEWARE_BODY_LIMIT_MB", 10)) * 1024 * 1024,
			RateLimit: RateLimitConfig{
				Enabled:    env.GetBool("MIDDLEWARE_RATE_LIMIT_ENABLED", isProd),
				Max:        env.GetInt("MIDDLEWARE_RATE_LIMIT_MAX", 600),
				Window:     env.GetDuration("MIDDLEWARE_RATE_LIMIT_WINDOW", time.Minute),
				MaxBuckets: env.GetInt("MIDDLEWARE_RATE_LIMIT_MAX_BUCKETS", DefaultRateLimitMaxBuckets),
				SkipPaths: env.GetSlice("MIDDLEWARE_RATE_LIMIT_SKIP_PATHS", []string{
					"/health",
					"/health/live",
					"/health/ready",
					"/metrics",
					"/v1/health",
				}),
			},
			RateLimitStore: RateLimitStoreConfig{
				Driver:  strings.ToLower(strings.TrimSpace(env.Get("RATE_LIMIT_STORE", RateLimitStoreMemory))),
				Timeout: env.GetDuration("RATE_LIMIT_STORE_TIMEOUT", DefaultRateLimitStoreTimeout),
				Failure: strings.ToLower(strings.TrimSpace(env.Get("RATE_LIMIT_STORE_FAILURE", RateLimitStoreFailureLocal))),
			},
			AuthenticationRateLimit: AuthenticationRateLimitConfig{
				Enabled:           env.GetBool("AUTH_RATE_LIMIT_ENABLED", isProd),
				MaxBucketsPerRule: env.GetInt("AUTH_RATE_LIMIT_MAX_BUCKETS_PER_RULE", DefaultRateLimitMaxBuckets),
				Login: AuthenticationEndpointRateLimitConfig{
					PerIP: RateLimitRuleConfig{
						Max:    env.GetInt("AUTH_RATE_LIMIT_LOGIN_IP_MAX", 60),
						Window: env.GetDuration("AUTH_RATE_LIMIT_LOGIN_IP_WINDOW", 5*time.Minute),
					},
					PerSubject: RateLimitRuleConfig{
						Max:    env.GetInt("AUTH_RATE_LIMIT_LOGIN_SUBJECT_MAX", 10),
						Window: env.GetDuration("AUTH_RATE_LIMIT_LOGIN_SUBJECT_WINDOW", 15*time.Minute),
					},
				},
				Register: AuthenticationEndpointRateLimitConfig{
					PerIP: RateLimitRuleConfig{
						Max:    env.GetInt("AUTH_RATE_LIMIT_REGISTER_IP_MAX", 10),
						Window: env.GetDuration("AUTH_RATE_LIMIT_REGISTER_IP_WINDOW", time.Hour),
					},
					PerSubject: RateLimitRuleConfig{
						Max:    env.GetInt("AUTH_RATE_LIMIT_REGISTER_SUBJECT_MAX", 0),
						Window: env.GetDuration("AUTH_RATE_LIMIT_REGISTER_SUBJECT_WINDOW", 0),
					},
				},
				PasswordReset: AuthenticationEndpointRateLimitConfig{
					PerIP: RateLimitRuleConfig{
						Max:    env.GetInt("AUTH_RATE_LIMIT_PASSWORD_RESET_IP_MAX", 10),
						Window: env.GetDuration("AUTH_RATE_LIMIT_PASSWORD_RESET_IP_WINDOW", time.Hour),
					},
					PerSubject: RateLimitRuleConfig{
						Max:    env.GetInt("AUTH_RATE_LIMIT_PASSWORD_RESET_SUBJECT_MAX", 3),
						Window: env.GetDuration("AUTH_RATE_LIMIT_PASSWORD_RESET_SUBJECT_WINDOW", time.Hour),
					},
				},
				PasswordResetConfirm: AuthenticationEndpointRateLimitConfig{
					PerIP: RateLimitRuleConfig{
						Max:    env.GetInt("AUTH_RATE_LIMIT_PASSWORD_RESET_CONFIRM_IP_MAX", 10),
						Window: env.GetDuration("AUTH_RATE_LIMIT_PASSWORD_RESET_CONFIRM_IP_WINDOW", 15*time.Minute),
					},
					PerSubject: RateLimitRuleConfig{
						Max:    env.GetInt("AUTH_RATE_LIMIT_PASSWORD_RESET_CONFIRM_SUBJECT_MAX", 5),
						Window: env.GetDuration("AUTH_RATE_LIMIT_PASSWORD_RESET_CONFIRM_SUBJECT_WINDOW", 15*time.Minute),
					},
				},
			},
		},
		Realtime: RealtimeConfig{
			Driver:               strings.ToLower(strings.TrimSpace(env.Get("REALTIME_DRIVER", RealtimeDriverPostgres))),
			ListenDSN:            strings.TrimSpace(env.Get("REALTIME_LISTEN_DSN", "")),
			MaxStreams:           env.GetInt("REALTIME_MAX_STREAMS", DefaultRealtimeMaxStreams),
			MaxStreamsPerUser:    env.GetInt("REALTIME_MAX_STREAMS_PER_USER", DefaultRealtimeMaxStreamsPerUser),
			SessionCheckInterval: env.GetDuration("REALTIME_SESSION_CHECK_INTERVAL", DefaultRealtimeSessionCheckInterval),
		},
		Metrics: MetricsConfig{
			Enabled: env.GetBool("METRICS_ENABLED", !isProd),
		},
		Tracing: TracingConfig{
			Enabled:    env.GetBool("TRACING_ENABLED", false),
			Endpoint:   env.Get("TRACING_ENDPOINT", "localhost:4317"),
			Insecure:   env.GetBool("TRACING_INSECURE", true),
			SampleRate: env.GetFloat("TRACING_SAMPLE_RATE", 1.0),
		},
	}

	// Validate required fields
	if err := validate(cfg); err != nil {
		return nil, err
	}

	GlobalConfig = cfg
	return cfg, nil
}

func loadDatabaseConfig() (DatabaseConfig, error) {
	enabled, err := strictDatabaseBool("DB_ENABLED", true)
	if err != nil {
		return DatabaseConfig{}, err
	}
	port, err := strictDatabaseInt("DB_PORT", 5432)
	if err != nil {
		return DatabaseConfig{}, err
	}
	maxOpen, err := strictDatabaseInt("DB_MAX_OPEN_CONNS", DefaultDatabaseMaxOpenConns)
	if err != nil {
		return DatabaseConfig{}, err
	}
	// Idle connections default to the open limit: a smaller idle pool closes connections whenever
	// concurrency dips and pays TCP, TLS, and SCRAM setup again on the next burst, which measured
	// as a 7x worse p99. DB_CONN_MAX_IDLE_TIME still retires connections that stay unused.
	maxIdle, err := strictDatabaseInt("DB_MAX_IDLE_CONNS", maxOpen)
	if err != nil {
		return DatabaseConfig{}, err
	}
	maxIdleTime, err := strictDatabaseDuration(
		"DB_CONN_MAX_IDLE_TIME",
		DefaultDatabaseConnMaxIdleTime,
	)
	if err != nil {
		return DatabaseConfig{}, err
	}
	maxLifetime, err := strictDatabaseDuration(
		"DB_CONN_MAX_LIFETIME",
		DefaultDatabaseConnMaxLifetime,
	)
	if err != nil {
		return DatabaseConfig{}, err
	}
	connectTimeout, err := strictDatabaseDuration(
		"DB_CONNECT_TIMEOUT",
		DefaultDatabaseConnectTimeout,
	)
	if err != nil {
		return DatabaseConfig{}, err
	}
	slowThreshold, err := strictDatabaseDuration("DB_SLOW_THRESHOLD", time.Second)
	if err != nil {
		return DatabaseConfig{}, err
	}
	ignoreNotFound, err := strictDatabaseBool("DB_LOG_IGNORE_NOT_FOUND", true)
	if err != nil {
		return DatabaseConfig{}, err
	}

	return DatabaseConfig{
		Enabled:              enabled,
		Driver:               strings.TrimSpace(env.Get("DB_DRIVER", "postgres")),
		Host:                 strings.TrimSpace(env.Get("DB_HOST", "localhost")),
		Port:                 port,
		Name:                 strings.TrimSpace(env.Get("DB_NAME", "")),
		Username:             strings.TrimSpace(env.Get("DB_USERNAME", "")),
		Password:             env.Get("DB_PASSWORD", ""),
		SSLMode:              strings.TrimSpace(env.Get("DB_SSLMODE", "disable")),
		Timezone:             strings.TrimSpace(env.Get("DB_TIMEZONE", "UTC")),
		MaxIdleConns:         maxIdle,
		MaxOpenConns:         maxOpen,
		ConnMaxIdleTime:      maxIdleTime,
		ConnMaxLifetime:      maxLifetime,
		ConnectTimeout:       connectTimeout,
		LogLevel:             strings.TrimSpace(env.Get("DB_LOG_LEVEL", "")),
		SlowThreshold:        slowThreshold,
		IgnoreRecordNotFound: ignoreNotFound,
		QueryExecMode:        strings.TrimSpace(env.Get("DB_QUERY_EXEC_MODE", DefaultDatabaseQueryExecMode)),
	}, nil
}

func strictDatabaseInt(key string, defaultValue int) (int, error) {
	raw := strings.TrimSpace(env.Get(key, strconv.Itoa(defaultValue)))
	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer: %w", key, err)
	}
	return value, nil
}

func strictDatabaseBool(key string, defaultValue bool) (bool, error) {
	raw := strings.ToLower(strings.TrimSpace(env.Get(key, strconv.FormatBool(defaultValue))))
	switch raw {
	case "true", "1", "yes", "on":
		return true, nil
	case "false", "0", "no", "off":
		return false, nil
	default:
		return false, fmt.Errorf("%s must be a boolean", key)
	}
}

func strictDatabaseDuration(key string, defaultValue time.Duration) (time.Duration, error) {
	raw := strings.TrimSpace(env.Get(key, defaultValue.String()))
	if value, err := time.ParseDuration(raw); err == nil {
		return value, nil
	}
	seconds, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s must be a duration such as 15m or legacy integer seconds", key)
	}
	const (
		maxDurationSeconds = int64(1<<63-1) / int64(time.Second)
		minDurationSeconds = int64(-1<<63) / int64(time.Second)
	)
	if seconds > maxDurationSeconds || seconds < minDurationSeconds {
		return 0, fmt.Errorf("%s duration is out of range", key)
	}
	return time.Duration(seconds) * time.Second, nil
}

// LoadAIConfig loads only the typed AI capability settings. It is used by
// provider utilities that do not assemble the HTTP/database runtime.
func LoadAIConfig() (AIConfig, error) {
	if err := env.Load(); err != nil {
		return AIConfig{}, fmt.Errorf("load environment: %w", err)
	}
	cfg := loadAIConfig()
	if err := validateAIConfig(cfg, isProductionEnvironment(env.AppEnv())); err != nil {
		return AIConfig{}, err
	}
	return cfg, nil
}

func loadAIConfig() AIConfig {
	var fallbacks []AIFallback
	for _, entry := range env.GetSlice("AI_FALLBACKS") {
		// Model names may contain a slash, provider names do not. Validation rejects a missing part.
		provider, model, _ := strings.Cut(entry, "/")
		fallbacks = append(fallbacks, AIFallback{Provider: strings.ToLower(strings.TrimSpace(provider)), Model: strings.TrimSpace(model)})
	}
	return AIConfig{
		Enabled:             env.GetBool("AI_ENABLED", false),
		DefaultProvider:     env.Get("AI_DEFAULT_PROVIDER", "openai"),
		DefaultModel:        env.Get("AI_DEFAULT_MODEL", ""),
		RequestTimeout:      env.GetDuration("AI_REQUEST_TIMEOUT", DefaultAIRequestTimeout),
		Fallbacks:           fallbacks,
		FailoverTimeout:     env.GetDuration("AI_FAILOVER_TIMEOUT", 0),
		MaxInputBytes:       env.GetInt("AI_MAX_INPUT_BYTES", DefaultAIMaxInputBytes),
		MaxResponseBytes:    int64(env.GetInt("AI_MAX_RESPONSE_BYTES", int(DefaultAIMaxResponseBytes))),
		MaxStreamEventBytes: env.GetInt("AI_MAX_STREAM_EVENT_BYTES", DefaultAIMaxStreamEventBytes),
		OpenAI: AIProviderConfig{
			APIKey:  env.Get("OPENAI_API_KEY", ""),
			BaseURL: env.Get("OPENAI_BASE_URL", "https://api.openai.com/v1"),
		},
		Anthropic: AIProviderConfig{
			APIKey:  env.Get("ANTHROPIC_API_KEY", ""),
			BaseURL: env.Get("ANTHROPIC_BASE_URL", "https://api.anthropic.com"),
		},
	}
}

func defaultLogLevel(production bool) string {
	if production {
		return "info"
	}
	return "debug"
}

func defaultServerMode(production bool) string {
	if production {
		return "release"
	}
	return "debug"
}

func configuredLegacyJWTKey() string {
	for _, key := range []string{"JWT_SECRET", "JWT_EXPIRE_DAYS"} {
		if strings.TrimSpace(env.Get(key, "")) != "" {
			return key
		}
	}
	return ""
}

// MustLoad loads configuration or panics
func MustLoad() *Config {
	cfg, err := Load()
	if err != nil {
		panic(fmt.Sprintf("failed to load config: %v", err))
	}
	return cfg
}

func defaultObjectStorageDriver(optionalStarters []string, production bool) string {
	if slices.Contains(optionalStarters, StarterAsset) && !production {
		return "local"
	}
	return "disabled"
}

// IsProduction returns true if running in production
func IsProduction() bool {
	return GlobalConfig != nil && GlobalConfig.IsProduction()
}

// IsDevelopment returns true if running in development
func IsDevelopment() bool {
	return GlobalConfig == nil || GlobalConfig.App.Env == "development"
}

func isProductionEnvironment(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "production", "prod", "release":
		return true
	default:
		return false
	}
}

// LoadFresh forces reload of configuration
func LoadFresh() (*Config, error) {
	if err := env.LoadFresh(); err != nil {
		return nil, fmt.Errorf("load environment: %w", err)
	}
	return Load()
}

// Use registers an already-constructed config as the process-global config.
// This is primarily used by tests and alternate bootstraps that still want to
// reuse the standard DI graph and runtime assembly.
func Use(cfg *Config) (*Config, error) {
	if cfg == nil {
		return nil, fmt.Errorf("config is required")
	}
	if err := validate(cfg); err != nil {
		return nil, err
	}
	GlobalConfig = cfg
	return cfg, nil
}

// firstNonBlank returns the first value that is not blank, trimmed. A key that is set but empty,
// as in a copied .env.example, falls through to the next value.
func firstNonBlank(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
