package config

// Startup validation of the loaded configuration.

import (
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"
)

func validate(cfg *Config) error {
	if err := cfg.ValidateDatabase(); err != nil {
		return err
	}

	isProd := cfg.IsProduction()
	if err := validateAIConfig(cfg.AI, isProd); err != nil {
		return err
	}
	if err := validateAuthenticationConfig(&cfg.Authentication, cfg.IsProduction()); err != nil {
		return err
	}
	if err := validateQueueConfig(cfg.Queue, cfg.Database.Enabled); err != nil {
		return err
	}

	if err := validateEmailConfig(cfg.Email, isProd, cfg.Queue.Driver); err != nil {
		return err
	}
	if cfg.Organization.InvitationTTL < 0 ||
		(cfg.Starters.Selected(StarterOrganization) && cfg.Organization.InvitationTTL == 0) {
		return fmt.Errorf("ORGANIZATION_INVITATION_TTL must be greater than 0 when the organization starter is selected")
	}
	assetSelected := cfg.Starters.Selected(StarterAsset)
	if err := validateObjectStorageConfig(cfg, assetSelected); err != nil {
		return err
	}
	if err := validateAssetConfig(
		cfg.Asset,
		assetSelected,
		assetSelected && strings.TrimSpace(cfg.ObjectStorage.Driver) == "local",
	); err != nil {
		return err
	}
	webhookSelected := cfg.Starters.Selected(StarterWebhook)
	if err := validateWebhookConfig(cfg, webhookSelected); err != nil {
		return err
	}
	if err := validateOperatorConfig(cfg, cfg.Starters.Selected(StarterOperator)); err != nil {
		return err
	}

	// CORS: wildcard origin + credentials is rejected by browsers anyway.
	// Catch the misconfiguration early at startup.
	if cfg.CORS.AllowCredentials {
		for _, origin := range cfg.CORS.AllowOrigins {
			if strings.TrimSpace(origin) == "*" {
				return fmt.Errorf("CORS_ALLOW_ORIGINS cannot contain '*' when CORS_ALLOW_CREDENTIALS is true; list explicit origins instead")
			}
		}
	}

	// In production, refuse to start with localhost origins — almost
	// certainly a forgotten config.
	if isProd {
		for _, origin := range cfg.CORS.AllowOrigins {
			if strings.Contains(origin, "localhost") || strings.Contains(origin, "127.0.0.1") {
				return fmt.Errorf("CORS_ALLOW_ORIGINS contains a localhost origin in production: %q", origin)
			}
		}
	}

	if cfg.Middleware.RateLimit.Enabled {
		if cfg.Middleware.RateLimit.Max <= 0 {
			return fmt.Errorf("MIDDLEWARE_RATE_LIMIT_MAX must be greater than 0 when rate limit is enabled")
		}
		if cfg.Middleware.RateLimit.Window <= 0 {
			return fmt.Errorf("MIDDLEWARE_RATE_LIMIT_WINDOW must be greater than 0 when rate limit is enabled")
		}
		if cfg.Middleware.RateLimit.MaxBuckets <= 0 {
			return fmt.Errorf("MIDDLEWARE_RATE_LIMIT_MAX_BUCKETS must be greater than 0 when rate limit is enabled")
		}
	}

	if err := validateRateLimitStore(cfg.Middleware.RateLimitStore, cfg.Database.Enabled); err != nil {
		return err
	}

	if err := validateRealtimeConfig(cfg.Realtime, isProd); err != nil {
		return err
	}

	switch cfg.Audit.WriteMode {
	case "", AuditWriteModeAsync, AuditWriteModeSync:
	default:
		return fmt.Errorf("AUDIT_WRITE_MODE must be async or sync")
	}
	if err := validateServerTransport(cfg.Server, cfg.Middleware); err != nil {
		return err
	}

	if err := validateTrustedProxies(cfg.Server.TrustedProxies); err != nil {
		return err
	}

	if cfg.Middleware.AuthenticationRateLimit.Enabled {
		if cfg.Middleware.AuthenticationRateLimit.MaxBucketsPerRule <= 0 {
			return fmt.Errorf("AUTH_RATE_LIMIT_MAX_BUCKETS_PER_RULE must be greater than 0 when authentication rate limit is enabled")
		}
		endpoints := []struct {
			prefix string
			config AuthenticationEndpointRateLimitConfig
		}{
			{prefix: "AUTH_RATE_LIMIT_LOGIN", config: cfg.Middleware.AuthenticationRateLimit.Login},
			{prefix: "AUTH_RATE_LIMIT_REGISTER", config: cfg.Middleware.AuthenticationRateLimit.Register},
			{prefix: "AUTH_RATE_LIMIT_PASSWORD_RESET", config: cfg.Middleware.AuthenticationRateLimit.PasswordReset},
			{prefix: "AUTH_RATE_LIMIT_PASSWORD_RESET_CONFIRM", config: cfg.Middleware.AuthenticationRateLimit.PasswordResetConfirm},
		}
		for _, endpoint := range endpoints {
			if err := validateRateLimitRule(endpoint.prefix+"_IP", endpoint.config.PerIP, true); err != nil {
				return err
			}
			if err := validateRateLimitRule(endpoint.prefix+"_SUBJECT", endpoint.config.PerSubject, false); err != nil {
				return err
			}
		}
	}

	return nil
}

func validateRealtimeConfig(realtime RealtimeConfig, isProd bool) error {
	switch realtime.Driver {
	case "", RealtimeDriverPostgres, RealtimeDriverMemory, RealtimeDriverDisabled:
	default:
		return fmt.Errorf("REALTIME_DRIVER must be postgres, memory, or disabled")
	}
	if realtime.ListenDSN != "" {
		// The value holds a password, so no error quotes it.
		dsn, err := url.Parse(realtime.ListenDSN)
		if err != nil || (dsn.Scheme != "postgres" && dsn.Scheme != "postgresql") || dsn.Host == "" {
			return fmt.Errorf("REALTIME_LISTEN_DSN must be a postgres:// URL")
		}
		if isProd {
			switch dsn.Query().Get("sslmode") {
			case "require", "verify-ca", "verify-full":
			default:
				return fmt.Errorf("REALTIME_LISTEN_DSN must set sslmode to require, verify-ca, or verify-full in production")
			}
		}
	}
	if realtime.MaxStreams < 0 || realtime.MaxStreamsPerUser < 0 {
		return fmt.Errorf("REALTIME_MAX_STREAMS and REALTIME_MAX_STREAMS_PER_USER must not be negative")
	}
	if interval := realtime.SessionCheckInterval; interval != 0 &&
		(interval < MinRealtimeSessionCheckInterval || interval > MaxRealtimeSessionCheckInterval) {
		return fmt.Errorf("REALTIME_SESSION_CHECK_INTERVAL must be between %s and %s",
			MinRealtimeSessionCheckInterval, MaxRealtimeSessionCheckInterval)
	}
	return nil
}

func validateQueueConfig(queue QueueConfig, databaseEnabled bool) error {
	switch strings.ToLower(strings.TrimSpace(queue.Driver)) {
	case "sync", "memory":
	case "postgres":
		if !databaseEnabled {
			return fmt.Errorf("QUEUE_DRIVER=postgres requires DB_ENABLED=true")
		}
	default:
		return fmt.Errorf("QUEUE_DRIVER must be sync, memory, or postgres")
	}
	if strings.TrimSpace(queue.DefaultQueue) == "" || len(queue.DefaultQueue) > 128 {
		return fmt.Errorf("QUEUE_DEFAULT must contain 1 to 128 characters")
	}
	if queue.BufferSize < 1 || queue.WorkerConcurrency < 1 || queue.WorkerSleep <= 0 || queue.WorkerTimeout <= 0 {
		return fmt.Errorf("queue buffer, concurrency, sleep, and timeout values must be greater than 0")
	}
	if queue.LeaseDuration <= queue.WorkerTimeout {
		return fmt.Errorf("QUEUE_LEASE_DURATION must be greater than QUEUE_WORKER_TIMEOUT")
	}
	if queue.HeartbeatInterval <= 0 || queue.HeartbeatInterval >= queue.LeaseDuration {
		return fmt.Errorf("QUEUE_HEARTBEAT_INTERVAL must be greater than 0 and less than QUEUE_LEASE_DURATION")
	}
	return nil
}

func validateServerTransport(server ServerConfig, middleware MiddlewareConfig) error {
	if err := validateDiagnosticsAddr(server.DiagnosticsAddr); err != nil {
		return err
	}
	values := []struct {
		name  string
		value int
	}{
		{name: "SERVER_READ_TIMEOUT", value: server.ReadTimeout},
		{name: "SERVER_READ_HEADER_TIMEOUT", value: server.ReadHeaderTimeout},
		{name: "SERVER_WRITE_TIMEOUT", value: server.WriteTimeout},
		{name: "SERVER_IDLE_TIMEOUT", value: server.IdleTimeout},
		{name: "SERVER_MAX_HEADER_BYTES", value: server.MaxHeaderBytes},
		{name: "MIDDLEWARE_REQUEST_TIMEOUT", value: middleware.RequestTimeout},
	}
	for _, item := range values {
		if item.value < 0 {
			return fmt.Errorf("%s must not be negative", item.name)
		}
	}

	// Zero selects the default, so a streaming route always has a limit.
	if stream := middleware.StreamMaxDuration; stream != 0 && (stream < time.Second || stream > MaxStreamMaxDuration) {
		return fmt.Errorf("MIDDLEWARE_STREAM_MAX_DURATION must be between 1s and %s", MaxStreamMaxDuration)
	}

	if server.ReadTimeout > 0 && server.ReadHeaderTimeout > server.ReadTimeout {
		return fmt.Errorf("SERVER_READ_HEADER_TIMEOUT must not exceed SERVER_READ_TIMEOUT")
	}

	requestTimeout := middleware.RequestTimeout
	if requestTimeout == 0 {
		requestTimeout = DefaultMiddlewareRequestTimeoutSeconds
	}
	if server.WriteTimeout > 0 && server.WriteTimeout <= requestTimeout {
		return fmt.Errorf(
			"SERVER_WRITE_TIMEOUT must exceed MIDDLEWARE_REQUEST_TIMEOUT (%d <= %d); set SERVER_WRITE_TIMEOUT=0 only when intentionally disabling the transport write deadline",
			server.WriteTimeout,
			requestTimeout,
		)
	}

	return nil
}

func validateTrustedProxies(proxies []string) error {
	for _, value := range proxies {
		proxy := strings.TrimSpace(value)
		if proxy == "" {
			return fmt.Errorf("SERVER_TRUSTED_PROXIES contains an empty value")
		}

		if strings.Contains(proxy, "/") {
			_, network, err := net.ParseCIDR(proxy)
			if err != nil {
				return fmt.Errorf("SERVER_TRUSTED_PROXIES contains invalid CIDR %q", proxy)
			}
			ones, _ := network.Mask.Size()
			if ones == 0 {
				return fmt.Errorf("SERVER_TRUSTED_PROXIES must not trust every address: %q", proxy)
			}
			continue
		}

		if net.ParseIP(proxy) == nil {
			return fmt.Errorf("SERVER_TRUSTED_PROXIES contains invalid IP %q", proxy)
		}
	}
	return nil
}

func validateRateLimitStore(store RateLimitStoreConfig, databaseEnabled bool) error {
	switch store.Driver {
	case "", RateLimitStoreMemory:
		// The timeout and failure policy only govern the shared store.
		return nil
	case RateLimitStorePostgres:
		if !databaseEnabled {
			return fmt.Errorf("RATE_LIMIT_STORE=postgres requires DB_ENABLED=true")
		}
	default:
		return fmt.Errorf("RATE_LIMIT_STORE must be memory or postgres, got %q", store.Driver)
	}
	if store.Timeout <= 0 || store.Timeout > MaxRateLimitStoreTimeout {
		return fmt.Errorf("RATE_LIMIT_STORE_TIMEOUT must be greater than 0 and at most %s, got %s",
			MaxRateLimitStoreTimeout, store.Timeout)
	}
	switch store.Failure {
	case RateLimitStoreFailureLocal, RateLimitStoreFailureOpen, RateLimitStoreFailureClosed:
	default:
		return fmt.Errorf("RATE_LIMIT_STORE_FAILURE must be local, open, or closed, got %q", store.Failure)
	}
	return nil
}

func validateRateLimitRule(prefix string, rule RateLimitRuleConfig, required bool) error {
	if rule.Max <= 0 {
		if !required && rule.Max == 0 {
			return nil
		}
		return fmt.Errorf("%s_MAX must be greater than 0 when authentication rate limit is enabled", prefix)
	}
	if rule.Window <= 0 {
		return fmt.Errorf("%s_WINDOW must be greater than 0 when authentication rate limit is enabled", prefix)
	}
	return nil
}

// validateDiagnosticsAddr keeps runtime profiles off every non-loopback interface: they expose
// memory contents, goroutine stacks, and command-line arguments.
func validateDiagnosticsAddr(addr string) error {
	if addr == "" {
		return nil
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil || port == "" {
		return fmt.Errorf("SERVER_DIAGNOSTICS_ADDR must be host:port, for example 127.0.0.1:6060")
	}
	if host == "localhost" {
		return nil
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("SERVER_DIAGNOSTICS_ADDR must listen on a loopback address such as 127.0.0.1")
	}
	return nil
}
