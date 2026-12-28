package config

import (
	"strings"
	"testing"
	"time"
)

// baseValidConfig returns a config that passes validate() — tests then
// mutate the field under test.
func baseValidConfig(env string) *Config {
	return &Config{
		App: AppConfig{Env: env},
		Database: DatabaseConfig{
			Enabled:  false,
			Driver:   "postgres",
			Password: "",
		},
		Authentication: AuthenticationConfig{
			SessionTTL:           DefaultAuthenticationSessionTTL,
			SessionIdleTimeout:   DefaultAuthenticationSessionIdleTimeout,
			SessionTouchInterval: DefaultAuthenticationSessionTouchInterval,
			SessionRetention:     DefaultAuthenticationSessionRetention,
		},
		Queue: QueueConfig{
			Driver: "sync", DefaultQueue: "default", BufferSize: 256,
			WorkerConcurrency: 1, WorkerSleep: time.Second, WorkerTimeout: time.Minute,
			LeaseDuration: 90 * time.Second, HeartbeatInterval: 20 * time.Second,
		},
		CORS: CORSConfig{
			AllowOrigins:     []string{"https://app.example.com"},
			AllowCredentials: true,
		},
	}
}

func TestValidate_QueuePolicy(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*Config)
		want   string
	}{
		{name: "unknown driver", mutate: func(cfg *Config) { cfg.Queue.Driver = "redis" }, want: "QUEUE_DRIVER"},
		{name: "postgres requires database", mutate: func(cfg *Config) { cfg.Queue.Driver = "postgres" }, want: "DB_ENABLED"},
		{name: "lease exceeds timeout", mutate: func(cfg *Config) { cfg.Queue.LeaseDuration = cfg.Queue.WorkerTimeout }, want: "QUEUE_LEASE_DURATION"},
		{name: "heartbeat below lease", mutate: func(cfg *Config) { cfg.Queue.HeartbeatInterval = cfg.Queue.LeaseDuration }, want: "QUEUE_HEARTBEAT_INTERVAL"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cfg := baseValidConfig("development")
			test.mutate(cfg)
			err := validate(cfg)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("validate() error = %v, want %s rejection", err, test.want)
			}
		})
	}
}

func TestValidate_AcceptsValidConfig(t *testing.T) {
	if err := validate(baseValidConfig("production")); err != nil {
		t.Fatalf("validate() error = %v, want nil", err)
	}
	if err := validate(baseValidConfig("development")); err != nil {
		t.Fatalf("validate() error = %v, want nil", err)
	}
}

func TestValidate_RejectsInvalidDatabaseRuntimePolicy(t *testing.T) {
	valid := DatabaseConfig{
		Enabled:              true,
		Driver:               "postgres",
		Host:                 "db.internal",
		Port:                 5432,
		Name:                 "fastbuild",
		Username:             "fastbuild",
		Password:             "secret",
		SSLMode:              "require",
		Timezone:             "UTC",
		MaxIdleConns:         10,
		MaxOpenConns:         20,
		ConnMaxIdleTime:      15 * time.Minute,
		ConnMaxLifetime:      time.Hour,
		ConnectTimeout:       5 * time.Second,
		SlowThreshold:        time.Second,
		IgnoreRecordNotFound: true,
	}
	tests := []struct {
		name   string
		mutate func(*DatabaseConfig)
		want   string
	}{
		{name: "unknown driver", mutate: func(cfg *DatabaseConfig) { cfg.Driver = "mysql" }, want: "DB_DRIVER"},
		{name: "missing host", mutate: func(cfg *DatabaseConfig) { cfg.Host = "" }, want: "DB_HOST"},
		{name: "invalid port", mutate: func(cfg *DatabaseConfig) { cfg.Port = 70_000 }, want: "DB_PORT"},
		{name: "invalid SSL mode", mutate: func(cfg *DatabaseConfig) { cfg.SSLMode = "sometimes" }, want: "DB_SSLMODE"},
		{name: "unbounded open pool", mutate: func(cfg *DatabaseConfig) { cfg.MaxOpenConns = 0 }, want: "DB_MAX_OPEN_CONNS"},
		{name: "negative idle pool", mutate: func(cfg *DatabaseConfig) { cfg.MaxIdleConns = -1 }, want: "DB_MAX_IDLE_CONNS"},
		{name: "idle exceeds open", mutate: func(cfg *DatabaseConfig) { cfg.MaxIdleConns = 21 }, want: "DB_MAX_IDLE_CONNS"},
		{name: "idle time disabled", mutate: func(cfg *DatabaseConfig) { cfg.ConnMaxIdleTime = 0 }, want: "DB_CONN_MAX_IDLE_TIME"},
		{name: "lifetime disabled", mutate: func(cfg *DatabaseConfig) { cfg.ConnMaxLifetime = 0 }, want: "DB_CONN_MAX_LIFETIME"},
		{name: "idle time exceeds lifetime", mutate: func(cfg *DatabaseConfig) { cfg.ConnMaxIdleTime = 2 * time.Hour }, want: "DB_CONN_MAX_IDLE_TIME"},
		{name: "connect timeout disabled", mutate: func(cfg *DatabaseConfig) { cfg.ConnectTimeout = 0 }, want: "DB_CONNECT_TIMEOUT"},
		{name: "slow threshold disabled", mutate: func(cfg *DatabaseConfig) { cfg.SlowThreshold = 0 }, want: "DB_SLOW_THRESHOLD"},
		{name: "unknown log level", mutate: func(cfg *DatabaseConfig) { cfg.LogLevel = "verbose" }, want: "DB_LOG_LEVEL"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cfg := baseValidConfig("production")
			cfg.Database = valid
			test.mutate(&cfg.Database)
			err := validate(cfg)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("validate() error = %v, want %s rejection", err, test.want)
			}
		})
	}
}

func TestValidate_AcceptsBoundedDatabaseRuntimePolicy(t *testing.T) {
	cfg := baseValidConfig("production")
	cfg.Database = DatabaseConfig{
		Enabled:              true,
		Driver:               "postgres",
		Host:                 "db.internal",
		Port:                 5432,
		Name:                 "fastbuild",
		Username:             "fastbuild",
		Password:             "secret",
		SSLMode:              "verify-full",
		Timezone:             "UTC",
		MaxIdleConns:         10,
		MaxOpenConns:         20,
		ConnMaxIdleTime:      15 * time.Minute,
		ConnMaxLifetime:      time.Hour,
		ConnectTimeout:       5 * time.Second,
		LogLevel:             "warn",
		SlowThreshold:        time.Second,
		IgnoreRecordNotFound: true,
	}
	if err := validate(cfg); err != nil {
		t.Fatalf("validate() error = %v, want nil", err)
	}
}

func TestValidate_RejectsUnsafeAuthenticationSessionPolicy(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*AuthenticationConfig)
	}{
		{name: "zero absolute lifetime", mutate: func(cfg *AuthenticationConfig) { cfg.SessionTTL = 0 }},
		{name: "idle exceeds absolute", mutate: func(cfg *AuthenticationConfig) { cfg.SessionIdleTimeout = cfg.SessionTTL + time.Second }},
		{name: "touch exceeds idle", mutate: func(cfg *AuthenticationConfig) { cfg.SessionTouchInterval = cfg.SessionIdleTimeout + time.Second }},
		{name: "negative retention", mutate: func(cfg *AuthenticationConfig) { cfg.SessionRetention = -time.Second }},
		{name: "native access too short", mutate: func(cfg *AuthenticationConfig) { cfg.NativeAccessTTL = 30 * time.Second }},
		{name: "native access exceeds session", mutate: func(cfg *AuthenticationConfig) { cfg.NativeAccessTTL = 25 * time.Hour }},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cfg := baseValidConfig("production")
			test.mutate(&cfg.Authentication)
			if err := validate(cfg); err == nil {
				t.Fatal("validate() error = nil, want unsafe session policy rejection")
			}
		})
	}
}

func TestValidate_RejectsWildcardWithCredentials(t *testing.T) {
	cfg := baseValidConfig("development")
	cfg.CORS.AllowOrigins = []string{"*"}
	cfg.CORS.AllowCredentials = true
	err := validate(cfg)
	if err == nil || !strings.Contains(err.Error(), "'*'") {
		t.Fatalf("expected wildcard+credentials error, got %v", err)
	}
}

func TestValidate_AllowsWildcardWithoutCredentials(t *testing.T) {
	cfg := baseValidConfig("development")
	cfg.CORS.AllowOrigins = []string{"*"}
	cfg.CORS.AllowCredentials = false
	if err := validate(cfg); err != nil {
		t.Fatalf("wildcard with credentials=false should be OK, got %v", err)
	}
}

func TestValidate_RejectsLocalhostOriginInProduction(t *testing.T) {
	cfg := baseValidConfig("production")
	cfg.CORS.AllowOrigins = []string{"http://localhost:3000"}
	err := validate(cfg)
	if err == nil || !strings.Contains(err.Error(), "localhost") {
		t.Fatalf("expected localhost error, got %v", err)
	}
}

func TestValidate_RejectsInvalidRateLimitWhenEnabled(t *testing.T) {
	tests := []struct {
		name string
		cfg  RateLimitConfig
		want string
	}{
		{
			name: "zero max",
			cfg: RateLimitConfig{
				Enabled:    true,
				Max:        0,
				Window:     time.Minute,
				MaxBuckets: DefaultRateLimitMaxBuckets,
			},
			want: "MIDDLEWARE_RATE_LIMIT_MAX",
		},
		{
			name: "zero window",
			cfg: RateLimitConfig{
				Enabled:    true,
				Max:        100,
				Window:     0,
				MaxBuckets: DefaultRateLimitMaxBuckets,
			},
			want: "MIDDLEWARE_RATE_LIMIT_WINDOW",
		},
		{
			name: "zero max buckets",
			cfg: RateLimitConfig{
				Enabled: true,
				Max:     100,
				Window:  time.Minute,
			},
			want: "MIDDLEWARE_RATE_LIMIT_MAX_BUCKETS",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := baseValidConfig("production")
			cfg.Middleware.RateLimit = tt.cfg
			err := validate(cfg)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("expected %s error, got %v", tt.want, err)
			}
		})
	}
}

func TestValidate_AllowsDisabledRateLimitWithoutValues(t *testing.T) {
	cfg := baseValidConfig("production")
	cfg.Middleware.RateLimit = RateLimitConfig{Enabled: false}
	if err := validate(cfg); err != nil {
		t.Fatalf("disabled rate limit should not require max/window, got %v", err)
	}
}

func TestValidate_RateLimitStorePolicy(t *testing.T) {
	sharedStore := RateLimitStoreConfig{
		Driver:  RateLimitStorePostgres,
		Timeout: DefaultRateLimitStoreTimeout,
		Failure: RateLimitStoreFailureLocal,
	}
	tests := []struct {
		name     string
		store    RateLimitStoreConfig
		database bool
		want     string
	}{
		{name: "zero value is the memory store"},
		{name: "memory ignores shared-store policy", store: RateLimitStoreConfig{Driver: RateLimitStoreMemory, Failure: "bogus"}},
		{name: "valid postgres", store: sharedStore, database: true},
		{name: "unknown driver", store: RateLimitStoreConfig{Driver: "redis"}, want: "RATE_LIMIT_STORE must be memory or postgres"},
		{name: "postgres without database", store: sharedStore, want: "RATE_LIMIT_STORE=postgres requires DB_ENABLED=true"},
		{
			name:     "zero timeout",
			store:    RateLimitStoreConfig{Driver: RateLimitStorePostgres, Failure: RateLimitStoreFailureOpen},
			database: true,
			want:     "RATE_LIMIT_STORE_TIMEOUT",
		},
		{
			name:     "unbounded timeout",
			store:    RateLimitStoreConfig{Driver: RateLimitStorePostgres, Timeout: 2 * time.Second, Failure: RateLimitStoreFailureOpen},
			database: true,
			want:     "RATE_LIMIT_STORE_TIMEOUT",
		},
		{
			name:     "unknown failure policy",
			store:    RateLimitStoreConfig{Driver: RateLimitStorePostgres, Timeout: time.Millisecond, Failure: "retry"},
			database: true,
			want:     "RATE_LIMIT_STORE_FAILURE must be local, open, or closed",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateRateLimitStore(tt.store, tt.database)
			if tt.want == "" {
				if err != nil {
					t.Fatalf("expected valid store policy, got %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("expected %q error, got %v", tt.want, err)
			}
		})
	}
}

func TestValidate_RejectsUnsafeOrInvalidTrustedProxies(t *testing.T) {
	tests := []struct {
		name  string
		value string
	}{
		{name: "invalid", value: "not-an-ip"},
		{name: "all IPv4", value: "0.0.0.0/0"},
		{name: "all IPv6", value: "::/0"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := baseValidConfig("production")
			cfg.Server.TrustedProxies = []string{tt.value}
			err := validate(cfg)
			if err == nil || !strings.Contains(err.Error(), "SERVER_TRUSTED_PROXIES") {
				t.Fatalf("expected trusted proxy validation error for %q, got %v", tt.value, err)
			}
		})
	}
}

func TestValidate_AcceptsSpecificTrustedProxyRanges(t *testing.T) {
	cfg := baseValidConfig("production")
	cfg.Server.TrustedProxies = []string{"10.0.0.0/8", "192.0.2.10", "2001:db8::/32"}
	if err := validate(cfg); err != nil {
		t.Fatalf("specific trusted proxy ranges should be valid, got %v", err)
	}
}

func TestValidate_RejectsInvalidAuthenticationRateLimitWhenEnabled(t *testing.T) {
	validRule := RateLimitRuleConfig{Max: 10, Window: time.Minute}
	tests := []struct {
		name string
		edit func(*AuthenticationRateLimitConfig)
		want string
	}{
		{
			name: "zero max buckets per rule",
			edit: func(cfg *AuthenticationRateLimitConfig) {
				cfg.MaxBucketsPerRule = 0
			},
			want: "AUTH_RATE_LIMIT_MAX_BUCKETS_PER_RULE",
		},
		{
			name: "zero login IP max",
			edit: func(cfg *AuthenticationRateLimitConfig) {
				cfg.Login.PerIP.Max = 0
			},
			want: "AUTH_RATE_LIMIT_LOGIN_IP_MAX",
		},
		{
			name: "zero login IP window",
			edit: func(cfg *AuthenticationRateLimitConfig) {
				cfg.Login.PerIP.Window = 0
			},
			want: "AUTH_RATE_LIMIT_LOGIN_IP_WINDOW",
		},
		{
			name: "subject max without window",
			edit: func(cfg *AuthenticationRateLimitConfig) {
				cfg.PasswordReset.PerSubject = RateLimitRuleConfig{Max: 3}
			},
			want: "AUTH_RATE_LIMIT_PASSWORD_RESET_SUBJECT_WINDOW",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			auth := AuthenticationRateLimitConfig{
				Enabled:           true,
				MaxBucketsPerRule: DefaultRateLimitMaxBuckets,
				Login: AuthenticationEndpointRateLimitConfig{
					PerIP:      validRule,
					PerSubject: validRule,
				},
				Register: AuthenticationEndpointRateLimitConfig{PerIP: validRule},
				PasswordReset: AuthenticationEndpointRateLimitConfig{
					PerIP:      validRule,
					PerSubject: validRule,
				},
				PasswordResetConfirm: AuthenticationEndpointRateLimitConfig{
					PerIP:      validRule,
					PerSubject: validRule,
				},
			}
			tt.edit(&auth)

			cfg := baseValidConfig("production")
			cfg.Middleware.AuthenticationRateLimit = auth
			err := validate(cfg)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("expected %s error, got %v", tt.want, err)
			}
		})
	}
}

func TestValidate_AllowsDisabledAuthenticationRateLimitWithoutRules(t *testing.T) {
	cfg := baseValidConfig("production")
	cfg.Middleware.AuthenticationRateLimit = AuthenticationRateLimitConfig{Enabled: false}
	if err := validate(cfg); err != nil {
		t.Fatalf("disabled authentication rate limit should not require rules, got %v", err)
	}
}

func TestValidate_EmailConfigurationIsCompleteAndBounded(t *testing.T) {
	tests := []struct {
		name    string
		config  EmailConfig
		wantErr string
	}{
		{name: "disabled"},
		{
			name: "configured",
			config: EmailConfig{
				From:           "FastBuild <noreply@example.com>",
				ResendAPIKey:   "resend-key",
				RequestTimeout: 10 * time.Second,
			},
		},
		{
			name:    "missing sender",
			config:  EmailConfig{ResendAPIKey: "resend-key", RequestTimeout: 10 * time.Second},
			wantErr: "MAIL_FROM and RESEND_API_KEY",
		},
		{
			name:    "missing API key",
			config:  EmailConfig{From: "noreply@example.com", RequestTimeout: 10 * time.Second},
			wantErr: "MAIL_FROM and RESEND_API_KEY",
		},
		{
			name: "invalid sender",
			config: EmailConfig{
				From:           "not-an-email",
				ResendAPIKey:   "resend-key",
				RequestTimeout: 10 * time.Second,
			},
			wantErr: "MAIL_FROM",
		},
		{
			name: "zero timeout",
			config: EmailConfig{
				From:         "noreply@example.com",
				ResendAPIKey: "resend-key",
			},
			wantErr: "MAIL_REQUEST_TIMEOUT",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := baseValidConfig("production")
			cfg.Email = tt.config
			err := validate(cfg)
			if tt.wantErr == "" && err != nil {
				t.Fatalf("validate() error = %v", err)
			}
			if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("validate() error = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

func TestValidate_MailDriverSelectionAndTransportSettings(t *testing.T) {
	smtp := func(edit func(*EmailConfig)) EmailConfig {
		cfg := EmailConfig{
			Driver:         MailDriverSMTP,
			From:           "Acme <noreply@example.com>",
			RequestTimeout: 10 * time.Second,
			SMTP:           SMTPConfig{Host: "smtp.example.com", Port: 587, Username: "mailer", Password: "secret", Encryption: SMTPEncryptionSTARTTLS},
		}
		if edit != nil {
			edit(&cfg)
		}
		return cfg
	}
	tests := []struct {
		name    string
		env     string
		config  EmailConfig
		wantErr string
	}{
		{name: "smtp", env: "production", config: smtp(nil)},
		{name: "smtp implicit tls without auth", env: "production", config: smtp(func(c *EmailConfig) {
			c.SMTP = SMTPConfig{Host: "10.0.0.5", Port: 465, Encryption: SMTPEncryptionTLS}
		})},
		{name: "smtp brand settings", env: "production", config: smtp(func(c *EmailConfig) {
			c.ReplyTo, c.SupportAddress, c.BaseURL, c.DefaultLocale = "help@example.com", "Help <help@example.com>", "https://app.example.com", "zh-Hans"
		})},
		{name: "explicit resend", env: "production", config: EmailConfig{
			Driver: MailDriverResend, From: "noreply@example.com", ResendAPIKey: "resend-key", RequestTimeout: time.Second,
		}},
		{name: "log in development", env: "development", config: EmailConfig{Driver: MailDriverLog, RequestTimeout: time.Second}},
		{name: "local catcher in development", env: "development", config: smtp(func(c *EmailConfig) {
			c.SMTP = SMTPConfig{Host: "localhost", Port: 1025, Username: "u", Password: "p", Encryption: SMTPEncryptionNone}
		})},
		{name: "unknown driver", env: "production", config: EmailConfig{Driver: "sendmail"}, wantErr: "MAIL_DRIVER"},
		{name: "explicit resend without key", env: "production", config: EmailConfig{
			Driver: MailDriverResend, RequestTimeout: time.Second,
		}, wantErr: "RESEND_API_KEY"},
		{name: "log in production", env: "production", config: EmailConfig{Driver: MailDriverLog, RequestTimeout: time.Second}, wantErr: "MAIL_DRIVER=log"},
		{name: "smtp without sender", env: "production", config: smtp(func(c *EmailConfig) { c.From = "" }), wantErr: "MAIL_FROM"},
		{name: "smtp invalid sender", env: "production", config: smtp(func(c *EmailConfig) { c.From = "nope" }), wantErr: "MAIL_FROM"},
		{name: "smtp without host", env: "production", config: smtp(func(c *EmailConfig) { c.SMTP.Host = "" }), wantErr: "SMTP_HOST"},
		{name: "smtp host with a port", env: "production", config: smtp(func(c *EmailConfig) { c.SMTP.Host = "smtp.example.com:587" }), wantErr: "SMTP_HOST"},
		{name: "smtp bad port", env: "production", config: smtp(func(c *EmailConfig) { c.SMTP.Port = 70000 }), wantErr: "SMTP_PORT"},
		{name: "smtp bad encryption", env: "production", config: smtp(func(c *EmailConfig) { c.SMTP.Encryption = "ssl" }), wantErr: "SMTP_ENCRYPTION"},
		{name: "smtp plain in production", env: "production", config: smtp(func(c *EmailConfig) {
			c.SMTP = SMTPConfig{Host: "smtp.example.com", Port: 25, Encryption: SMTPEncryptionNone}
		}), wantErr: "SMTP_ENCRYPTION=none"},
		{name: "smtp credentials without encryption", env: "development", config: smtp(func(c *EmailConfig) {
			c.SMTP.Encryption = SMTPEncryptionNone
		}), wantErr: "SMTP_USERNAME and SMTP_PASSWORD need"},
		{name: "smtp username without password", env: "production", config: smtp(func(c *EmailConfig) { c.SMTP.Password = "" }), wantErr: "SMTP_USERNAME and SMTP_PASSWORD"},
		{name: "smtp zero timeout", env: "production", config: smtp(func(c *EmailConfig) { c.RequestTimeout = 0 }), wantErr: "MAIL_REQUEST_TIMEOUT"},
		{name: "invalid reply-to", env: "production", config: smtp(func(c *EmailConfig) { c.ReplyTo = "nope" }), wantErr: "MAIL_REPLY_TO"},
		{name: "invalid support address", env: "production", config: smtp(func(c *EmailConfig) { c.SupportAddress = "nope" }), wantErr: "MAIL_SUPPORT_ADDRESS"},
		{name: "relative base URL", env: "production", config: smtp(func(c *EmailConfig) { c.BaseURL = "/app" }), wantErr: "MAIL_BASE_URL"},
		{name: "invalid locale", env: "production", config: smtp(func(c *EmailConfig) { c.DefaultLocale = "english!" }), wantErr: "MAIL_DEFAULT_LOCALE"},
		{name: "short queue key", env: "production", config: smtp(func(c *EmailConfig) { c.QueueEncryptionKey = "short" }), wantErr: "MAIL_QUEUE_ENCRYPTION_KEY"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := baseValidConfig(tt.env)
			cfg.Email = tt.config
			err := validate(cfg)
			if tt.wantErr == "" && err != nil {
				t.Fatalf("validate() error = %v", err)
			}
			if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("validate() error = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

func TestValidate_DurableMailQueueNeedsAnEncryptionKeyInProduction(t *testing.T) {
	configured := EmailConfig{From: "noreply@example.com", ResendAPIKey: "resend-key", RequestTimeout: time.Second}
	tests := []struct {
		name    string
		env     string
		queue   string
		edit    func(*EmailConfig)
		wantErr bool
	}{
		{name: "production postgres queue without key", env: "production", queue: "postgres", wantErr: true},
		{name: "production postgres queue with key", env: "production", queue: "postgres", edit: func(c *EmailConfig) {
			c.QueueEncryptionKey = strings.Repeat("k", 32)
		}},
		{name: "production sync queue", env: "production", queue: "sync"},
		{name: "development postgres queue", env: "development", queue: "postgres"},
		{name: "production postgres queue without mail", env: "production", queue: "postgres", edit: func(c *EmailConfig) {
			*c = EmailConfig{}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			emailConfig := configured
			if tt.edit != nil {
				tt.edit(&emailConfig)
			}
			err := validateEmailConfig(emailConfig, tt.env == "production", tt.queue)
			if tt.wantErr && (err == nil || !strings.Contains(err.Error(), "MAIL_QUEUE_ENCRYPTION_KEY")) {
				t.Fatalf("validate() error = %v, want MAIL_QUEUE_ENCRYPTION_KEY", err)
			}
			if !tt.wantErr && err != nil {
				t.Fatalf("validate() error = %v", err)
			}
		})
	}
}

func TestEmailConfigResolvedDriver(t *testing.T) {
	tests := []struct {
		config EmailConfig
		want   string
	}{
		{EmailConfig{}, ""},
		{EmailConfig{From: "noreply@example.com", ResendAPIKey: "key"}, MailDriverResend},
		{EmailConfig{Driver: " SMTP ", ResendAPIKey: "key"}, MailDriverSMTP},
		{EmailConfig{Driver: MailDriverLog}, MailDriverLog},
	}
	for _, tt := range tests {
		if got := tt.config.ResolvedDriver(); got != tt.want || tt.config.Enabled() != (tt.want != "") {
			t.Errorf("ResolvedDriver(%+v) = %q, want %q", tt.config, got, tt.want)
		}
	}
}

func TestValidate_OrganizationInvitationTTLWhenStarterIsSelected(t *testing.T) {
	tests := []struct {
		name    string
		ttl     time.Duration
		wantErr bool
	}{
		{name: "positive", ttl: 7 * 24 * time.Hour},
		{name: "zero", wantErr: true},
		{name: "negative", ttl: -time.Hour, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := baseValidConfig("production")
			cfg.Starters.Optional = []string{"organization"}
			cfg.Organization.InvitationTTL = tt.ttl
			err := validate(cfg)
			if tt.wantErr && (err == nil || !strings.Contains(err.Error(), "ORGANIZATION_INVITATION_TTL")) {
				t.Fatalf("validate() error = %v, want invitation TTL error", err)
			}
			if !tt.wantErr && err != nil {
				t.Fatalf("validate() error = %v", err)
			}
		})
	}
}

func TestValidate_AssetStoragePolicy(t *testing.T) {
	validAsset := func(environment, driver string) *Config {
		cfg := baseValidConfig(environment)
		cfg.Starters.Optional = []string{"asset"}
		cfg.App.URL = "https://api.example.com"
		cfg.ObjectStorage = ObjectStorageConfig{
			Driver:         driver,
			LocalRoot:      "storage/objects",
			RequestTimeout: 30 * time.Second,
		}
		cfg.Asset = AssetConfig{
			TransferSigningKey: "asset-test-transfer-signing-key-0001",
			MaxBytes:           DefaultAssetMaxBytes,
			UploadGrantTTL:     DefaultAssetUploadGrantTTL,
			DownloadGrantTTL:   DefaultAssetDownloadGrantTTL,
			PendingTTL:         DefaultAssetPendingTTL,
		}
		if driver == "r2" {
			cfg.R2 = R2Config{
				AccessKeyID:     "access-key",
				SecretAccessKey: "secret-key",
				Bucket:          "private-bucket",
				Region:          "auto",
				Endpoint:        "https://account.r2.cloudflarestorage.com",
			}
		}
		return cfg
	}

	tests := []struct {
		name    string
		config  *Config
		wantErr string
	}{
		{name: "development local", config: validAsset("development", "local")},
		{name: "production r2", config: validAsset("production", "r2")},
		{name: "production r2 needs no local transfer key", config: func() *Config {
			cfg := validAsset("production", "r2")
			cfg.Asset.TransferSigningKey = ""
			return cfg
		}()},
		{name: "disabled selected", config: validAsset("development", "disabled"), wantErr: "must be enabled"},
		{name: "production local", config: validAsset("production", "local"), wantErr: "must be r2"},
		{name: "unknown driver", config: validAsset("development", "s3"), wantErr: "OBJECT_STORAGE_DRIVER"},
		{name: "missing transfer signing key", config: func() *Config {
			cfg := validAsset("development", "local")
			cfg.Asset.TransferSigningKey = ""
			return cfg
		}(), wantErr: "ASSET_TRANSFER_SIGNING_KEY"},
		{name: "oversized policy", config: func() *Config {
			cfg := validAsset("development", "local")
			cfg.Asset.MaxBytes = 100*1024*1024 + 1
			return cfg
		}(), wantErr: "ASSET_MAX_BYTES"},
		{name: "pending shorter than grant", config: func() *Config {
			cfg := validAsset("development", "local")
			cfg.Asset.PendingTTL = time.Minute
			return cfg
		}(), wantErr: "ASSET_PENDING_TTL"},
		{name: "partial r2", config: func() *Config {
			cfg := validAsset("development", "local")
			cfg.R2.AccessKeyID = "accidental-key"
			return cfg
		}(), wantErr: "must be configured together"},
		{name: "insecure production endpoint", config: func() *Config {
			cfg := validAsset("production", "r2")
			cfg.R2.Endpoint = "http://r2.internal"
			return cfg
		}(), wantErr: "https in production"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := validate(test.config)
			if test.wantErr == "" && err != nil {
				t.Fatalf("validate() error = %v", err)
			}
			if test.wantErr != "" && (err == nil || !strings.Contains(err.Error(), test.wantErr)) {
				t.Fatalf("validate() error = %v, want %q", err, test.wantErr)
			}
		})
	}
}

func TestValidate_WebhookPolicy(t *testing.T) {
	validWebhook := func(environment string) *Config {
		cfg := baseValidConfig(environment)
		cfg.Starters.Optional = []string{"organization", "webhook"}
		cfg.Organization.InvitationTTL = DefaultOrganizationInvitationTTL
		cfg.Webhook = WebhookConfig{
			EncryptionKey:    strings.Repeat("w", 32),
			RequestTimeout:   DefaultWebhookRequestTimeout,
			MaxResponseBytes: DefaultWebhookMaxResponseBytes,
			SecretOverlap:    DefaultWebhookSecretOverlap,
			EventRetention:   DefaultWebhookEventRetention,
		}
		return cfg
	}
	tests := []struct {
		name    string
		edit    func(*Config)
		wantErr string
	}{
		{name: "valid production"},
		{name: "missing encryption key", edit: func(cfg *Config) { cfg.Webhook.EncryptionKey = "" }, wantErr: "WEBHOOK_ENCRYPTION_KEY"},
		{name: "request timeout too high", edit: func(cfg *Config) { cfg.Webhook.RequestTimeout = 31 * time.Second }, wantErr: "WEBHOOK_REQUEST_TIMEOUT"},
		{name: "response limit too high", edit: func(cfg *Config) { cfg.Webhook.MaxResponseBytes = 1024*1024 + 1 }, wantErr: "WEBHOOK_MAX_RESPONSE_BYTES"},
		{name: "overlap too long", edit: func(cfg *Config) { cfg.Webhook.SecretOverlap = 8 * 24 * time.Hour }, wantErr: "WEBHOOK_SECRET_OVERLAP"},
		{name: "retention too short", edit: func(cfg *Config) { cfg.Webhook.EventRetention = time.Hour }, wantErr: "WEBHOOK_EVENT_RETENTION"},
		{name: "production insecure HTTP", edit: func(cfg *Config) { cfg.Webhook.AllowInsecureHTTP = true }, wantErr: "WEBHOOK_ALLOW_INSECURE_HTTP"},
		{name: "production private target", edit: func(cfg *Config) { cfg.Webhook.AllowPrivateTargets = true }, wantErr: "WEBHOOK_ALLOW_PRIVATE_TARGETS"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cfg := validWebhook("production")
			if test.edit != nil {
				test.edit(cfg)
			}
			err := validate(cfg)
			if test.wantErr == "" && err != nil {
				t.Fatalf("validate() error = %v", err)
			}
			if test.wantErr != "" && (err == nil || !strings.Contains(err.Error(), test.wantErr)) {
				t.Fatalf("validate() error = %v, want %q", err, test.wantErr)
			}
		})
	}

	development := validWebhook("development")
	development.Webhook.AllowInsecureHTTP = true
	development.Webhook.AllowPrivateTargets = true
	if err := validate(development); err != nil {
		t.Fatalf("development overrides should be explicit but valid: %v", err)
	}
}

func TestValidate_RejectsInvalidServerTransportBudgets(t *testing.T) {
	tests := []struct {
		name string
		edit func(*Config)
		want string
	}{
		{
			name: "negative read timeout",
			edit: func(cfg *Config) { cfg.Server.ReadTimeout = -1 },
			want: "SERVER_READ_TIMEOUT",
		},
		{
			name: "negative read header timeout",
			edit: func(cfg *Config) { cfg.Server.ReadHeaderTimeout = -1 },
			want: "SERVER_READ_HEADER_TIMEOUT",
		},
		{
			name: "negative write timeout",
			edit: func(cfg *Config) { cfg.Server.WriteTimeout = -1 },
			want: "SERVER_WRITE_TIMEOUT",
		},
		{
			name: "negative idle timeout",
			edit: func(cfg *Config) { cfg.Server.IdleTimeout = -1 },
			want: "SERVER_IDLE_TIMEOUT",
		},
		{
			name: "negative max header bytes",
			edit: func(cfg *Config) { cfg.Server.MaxHeaderBytes = -1 },
			want: "SERVER_MAX_HEADER_BYTES",
		},
		{
			name: "read header exceeds read timeout",
			edit: func(cfg *Config) {
				cfg.Server.ReadTimeout = 5
				cfg.Server.ReadHeaderTimeout = 6
			},
			want: "SERVER_READ_HEADER_TIMEOUT",
		},
		{
			name: "write does not outlive request",
			edit: func(cfg *Config) {
				cfg.Server.WriteTimeout = 180
				cfg.Middleware.RequestTimeout = 180
			},
			want: "SERVER_WRITE_TIMEOUT",
		},
		{
			name: "negative stream limit",
			edit: func(cfg *Config) { cfg.Middleware.StreamMaxDuration = -time.Minute },
			want: "MIDDLEWARE_STREAM_MAX_DURATION",
		},
		{
			name: "stream limit below one second",
			edit: func(cfg *Config) { cfg.Middleware.StreamMaxDuration = 500 * time.Millisecond },
			want: "MIDDLEWARE_STREAM_MAX_DURATION",
		},
		{
			name: "stream limit above the hard maximum",
			edit: func(cfg *Config) { cfg.Middleware.StreamMaxDuration = MaxStreamMaxDuration + time.Second },
			want: "MIDDLEWARE_STREAM_MAX_DURATION",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := baseValidConfig("production")
			tt.edit(cfg)

			err := validate(cfg)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("expected %s error, got %v", tt.want, err)
			}
		})
	}
}

func TestValidate_RealtimeConfig(t *testing.T) {
	const listenDSN = "postgres://app:hunter2@db.internal:5432/app"
	tests := []struct {
		name     string
		realtime RealtimeConfig
		want     string
	}{
		{name: "defaults"},
		{name: "every value", realtime: RealtimeConfig{
			Driver: RealtimeDriverPostgres, ListenDSN: listenDSN + "?sslmode=verify-full",
			MaxStreams: 1, MaxStreamsPerUser: 1, SessionCheckInterval: time.Second,
		}},
		{name: "memory", realtime: RealtimeConfig{Driver: RealtimeDriverMemory}},
		{name: "disabled", realtime: RealtimeConfig{Driver: RealtimeDriverDisabled}},
		{name: "unknown driver", realtime: RealtimeConfig{Driver: "redis"}, want: "REALTIME_DRIVER"},
		{name: "keyword DSN", realtime: RealtimeConfig{ListenDSN: "host=db password=hunter2"}, want: "REALTIME_LISTEN_DSN"},
		{name: "malformed DSN", realtime: RealtimeConfig{ListenDSN: "postgres://app:hunter2@db:bad/app"}, want: "REALTIME_LISTEN_DSN"},
		{name: "production without TLS", realtime: RealtimeConfig{ListenDSN: listenDSN}, want: "sslmode"},
		{name: "negative streams", realtime: RealtimeConfig{MaxStreams: -1}, want: "REALTIME_MAX_STREAMS"},
		{name: "negative streams per user", realtime: RealtimeConfig{MaxStreamsPerUser: -1}, want: "REALTIME_MAX_STREAMS_PER_USER"},
		{name: "busy session check", realtime: RealtimeConfig{SessionCheckInterval: time.Millisecond}, want: "REALTIME_SESSION_CHECK_INTERVAL"},
		{name: "late session check", realtime: RealtimeConfig{SessionCheckInterval: time.Hour}, want: "REALTIME_SESSION_CHECK_INTERVAL"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := baseValidConfig("production")
			cfg.Realtime = tt.realtime
			err := validate(cfg)
			if tt.want == "" {
				if err != nil {
					t.Fatalf("validate() error = %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) || strings.Contains(err.Error(), "hunter2") {
				t.Fatalf("validate() error = %v, want %s without the password", err, tt.want)
			}
		})
	}
}

func TestValidate_AcceptsBoundedStreamMaxDuration(t *testing.T) {
	for _, limit := range []time.Duration{0, time.Second, DefaultStreamMaxDuration, MaxStreamMaxDuration} {
		cfg := baseValidConfig("production")
		cfg.Middleware.StreamMaxDuration = limit
		if err := validate(cfg); err != nil {
			t.Fatalf("stream max duration %s should be valid, got %v", limit, err)
		}
	}
}

func TestValidate_AllowsDisabledServerWriteTimeout(t *testing.T) {
	cfg := baseValidConfig("production")
	cfg.Server.WriteTimeout = 0
	cfg.Middleware.RequestTimeout = 180

	if err := validate(cfg); err != nil {
		t.Fatalf("disabled server write timeout should be explicit and valid, got %v", err)
	}
}

func TestValidate_OperatorPolicy(t *testing.T) {
	validOperator := func(environment string) *Config {
		cfg := baseValidConfig(environment)
		cfg.Starters.Optional = []string{StarterOperator}
		cfg.Operator = OperatorConfig{AllowedOrigins: []string{"https://admin.example.com"}}
		return cfg
	}
	tests := []struct {
		name        string
		environment string
		edit        func(*Config)
		wantErr     string
	}{
		{name: "valid production", environment: "production"},
		{name: "valid development http origin", environment: "development",
			edit: func(cfg *Config) { cfg.Operator.AllowedOrigins = []string{"http://127.0.0.1:4173"} }},
		{name: "not selected needs nothing", environment: "production",
			edit: func(cfg *Config) { cfg.Starters.Optional = nil; cfg.Operator = OperatorConfig{} }},
		{name: "missing origins", environment: "production",
			edit: func(cfg *Config) { cfg.Operator.AllowedOrigins = nil }, wantErr: "OPERATOR_ALLOWED_ORIGINS is required"},
		{name: "wildcard origin", environment: "production",
			edit: func(cfg *Config) { cfg.Operator.AllowedOrigins = []string{"https://*.example.com"} }, wantErr: "exact"},
		{name: "origin with path", environment: "production",
			edit: func(cfg *Config) { cfg.Operator.AllowedOrigins = []string{"https://admin.example.com/app"} }, wantErr: "exact"},
		{name: "production http origin", environment: "production",
			edit: func(cfg *Config) { cfg.Operator.AllowedOrigins = []string{"http://admin.example.com"} }, wantErr: "https"},
		{name: "invalid cookie name", environment: "production",
			edit: func(cfg *Config) { cfg.Operator.SessionCookieName = "bad name" }, wantErr: "OPERATOR_SESSION_COOKIE_NAME"},
		{name: "host prefix outside production", environment: "development",
			edit: func(cfg *Config) {
				cfg.Operator.AllowedOrigins = []string{"http://127.0.0.1:4173"}
				cfg.Operator.SessionCookieName = "__Host-admin"
			}, wantErr: "__Host-"},
		{name: "custom production name keeps the host prefix", environment: "production",
			edit: func(cfg *Config) { cfg.Operator.SessionCookieName = "__Host-admin" }},
		{name: "production name without the host prefix", environment: "production",
			edit: func(cfg *Config) { cfg.Operator.SessionCookieName = "admin_sid" }, wantErr: "must keep the __Host- prefix"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cfg := validOperator(test.environment)
			if test.edit != nil {
				test.edit(cfg)
			}
			err := validateOperatorConfig(cfg, cfg.Starters.Selected(StarterOperator))
			if test.wantErr == "" && err != nil {
				t.Fatalf("validateOperatorConfig() error = %v", err)
			}
			if test.wantErr != "" && (err == nil || !strings.Contains(err.Error(), test.wantErr)) {
				t.Fatalf("validateOperatorConfig() error = %v, want %q", err, test.wantErr)
			}
		})
	}
}

func TestValidateDiagnosticsAddrRequiresLoopback(t *testing.T) {
	for addr, ok := range map[string]bool{
		"":               true,
		"127.0.0.1:6060": true,
		"[::1]:6060":     true,
		"localhost:6060": true,
		"0.0.0.0:6060":   false,
		":6060":          false,
		"10.0.0.5:6060":  false,
		"127.0.0.1":      false,
	} {
		err := validateDiagnosticsAddr(addr)
		if ok && err != nil {
			t.Errorf("validateDiagnosticsAddr(%q) = %v, want nil", addr, err)
		}
		if !ok && err == nil {
			t.Errorf("validateDiagnosticsAddr(%q) = nil, want a rejection", addr)
		}
	}
}
