package config

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestValidateAIConfig(t *testing.T) {
	valid := func() AIConfig {
		return AIConfig{
			Enabled:             true,
			DefaultProvider:     "openai",
			DefaultModel:        "provider-model",
			RequestTimeout:      DefaultAIRequestTimeout,
			MaxInputBytes:       DefaultAIMaxInputBytes,
			MaxResponseBytes:    DefaultAIMaxResponseBytes,
			MaxStreamEventBytes: DefaultAIMaxStreamEventBytes,
			OpenAI: AIProviderConfig{
				APIKey:  "test-key",
				BaseURL: "https://provider.example/v1",
			},
		}
	}

	tests := []struct {
		name       string
		production bool
		mutate     func(*AIConfig)
		wantError  string
	}{
		{name: "valid production", production: true},
		{name: "valid development HTTP", mutate: func(cfg *AIConfig) { cfg.OpenAI.BaseURL = "http://127.0.0.1:8080/v1" }},
		{name: "timeout required", mutate: func(cfg *AIConfig) { cfg.RequestTimeout = 0 }, wantError: "AI_REQUEST_TIMEOUT"},
		{name: "timeout capped", mutate: func(cfg *AIConfig) { cfg.RequestTimeout = 15*time.Minute + time.Second }, wantError: "AI_REQUEST_TIMEOUT"},
		{name: "input minimum", mutate: func(cfg *AIConfig) { cfg.MaxInputBytes = 1023 }, wantError: "AI_MAX_INPUT_BYTES"},
		{name: "response maximum", mutate: func(cfg *AIConfig) { cfg.MaxResponseBytes = 32*1024*1024 + 1 }, wantError: "AI_MAX_RESPONSE_BYTES"},
		{name: "event no larger than response", mutate: func(cfg *AIConfig) { cfg.MaxResponseBytes = 64 * 1024 }, wantError: "must not exceed"},
		{name: "provider required", mutate: func(cfg *AIConfig) { cfg.DefaultProvider = "" }, wantError: "AI_DEFAULT_PROVIDER"},
		{name: "provider registered", mutate: func(cfg *AIConfig) { cfg.DefaultProvider = "downstream" }, wantError: "not registered"},
		{name: "model explicit", mutate: func(cfg *AIConfig) { cfg.DefaultModel = "" }, wantError: "AI_DEFAULT_MODEL"},
		{name: "key required", mutate: func(cfg *AIConfig) { cfg.OpenAI.APIKey = "" }, wantError: "OPENAI_API_KEY"},
		{name: "endpoint credentials rejected", mutate: func(cfg *AIConfig) { cfg.OpenAI.BaseURL = "https://user:pass@provider.example/v1" }, wantError: "without credentials"},
		{name: "endpoint query rejected", mutate: func(cfg *AIConfig) { cfg.OpenAI.BaseURL = "https://provider.example/v1?secret=value" }, wantError: "query"},
		{name: "production HTTPS", production: true, mutate: func(cfg *AIConfig) { cfg.OpenAI.BaseURL = "http://provider.example/v1" }, wantError: "https in production"},
		{name: "Anthropic default", production: true, mutate: useAnthropic("claude-key", "https://api.anthropic.com")},
		{name: "Anthropic key required", mutate: useAnthropic("", "https://api.anthropic.com"), wantError: "ANTHROPIC_API_KEY"},
		{name: "Anthropic endpoint credentials rejected", mutate: useAnthropic("claude-key", "https://user:pass@provider.example"), wantError: "ANTHROPIC_BASE_URL must be an absolute"},
		{name: "Anthropic version segment rejected", mutate: useAnthropic("claude-key", "https://provider.example/v1/"), wantError: "must not end in /v1"},
		{name: "Anthropic production HTTPS", production: true, mutate: useAnthropic("claude-key", "http://provider.example"), wantError: "ANTHROPIC_BASE_URL must use https in production"},
		{name: "second provider endpoint checked", production: true, mutate: func(cfg *AIConfig) {
			cfg.Anthropic = AIProviderConfig{APIKey: "claude-key", BaseURL: "http://provider.example"}
		}, wantError: "ANTHROPIC_BASE_URL"},
		{name: "fallbacks", production: true, mutate: withFallbacks(AIFallback{"anthropic", "claude"}, AIFallback{"openai", "other"})},
		{name: "fallback without a model", mutate: withFallbacks(AIFallback{"anthropic", ""}), wantError: "list of provider/model"},
		{name: "fallback not registered", mutate: withFallbacks(AIFallback{"zeta", "m"}), wantError: "AI_FALLBACKS \"zeta\""},
		{name: "fallback without a key", mutate: func(cfg *AIConfig) { cfg.Fallbacks = []AIFallback{{"anthropic", "claude"}} }, wantError: "ANTHROPIC_API_KEY is required when AI_ENABLED is true and AI_FALLBACKS"},
		{name: "fallback is the default", mutate: withFallbacks(AIFallback{"openai", "provider-model"}), wantError: "must not repeat"},
		{name: "fallback repeated", mutate: withFallbacks(AIFallback{"anthropic", "claude"}, AIFallback{"anthropic", "claude"}), wantError: "must not repeat"},
		{name: "too many fallbacks", mutate: withFallbacks(AIFallback{"openai", "1"}, AIFallback{"openai", "2"}, AIFallback{"openai", "3"}, AIFallback{"openai", "4"}), wantError: "at most 3"},
		{name: "failover timeout below one attempt", mutate: func(cfg *AIConfig) { cfg.FailoverTimeout = time.Second }, wantError: "AI_FAILOVER_TIMEOUT"},
		{name: "failover timeout capped", mutate: func(cfg *AIConfig) { cfg.FailoverTimeout = time.Hour }, wantError: "AI_FAILOVER_TIMEOUT"},
		{name: "failover timeout", mutate: func(cfg *AIConfig) { cfg.FailoverTimeout = 3 * time.Minute }},
		{name: "provider without a key is not checked", production: true, mutate: func(cfg *AIConfig) { cfg.Anthropic.BaseURL = "http://provider.example" }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := valid()
			if tt.mutate != nil {
				tt.mutate(&cfg)
			}
			err := validateAIConfig(cfg, tt.production)
			if tt.wantError == "" {
				if err != nil {
					t.Fatalf("validateAIConfig() error = %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantError) {
				t.Fatalf("validateAIConfig() error = %v, want %q", err, tt.wantError)
			}
			for _, private := range []string{"test-key", "claude-key", "user:pass"} {
				if strings.Contains(err.Error(), private) {
					t.Fatalf("validateAIConfig() error exposes a credential: %v", err)
				}
			}
		})
	}

	if err := validateAIConfig(AIConfig{}, true); err != nil {
		t.Fatalf("disabled zero-value AI config error = %v", err)
	}
}

func useAnthropic(apiKey, baseURL string) func(*AIConfig) {
	return func(cfg *AIConfig) {
		cfg.DefaultProvider = "anthropic"
		cfg.OpenAI = AIProviderConfig{BaseURL: "https://api.openai.com/v1"}
		cfg.Anthropic = AIProviderConfig{APIKey: apiKey, BaseURL: baseURL}
	}
}

func withFallbacks(fallbacks ...AIFallback) func(*AIConfig) {
	return func(cfg *AIConfig) {
		cfg.Anthropic = AIProviderConfig{APIKey: "claude-key", BaseURL: "https://api.anthropic.com"}
		cfg.Fallbacks = fallbacks
	}
}

func TestLoadAIConfigParsesFallbacks(t *testing.T) {
	t.Setenv("AI_FALLBACKS", " Anthropic/claude , openai/ft:org/model,broken")
	t.Setenv("AI_FAILOVER_TIMEOUT", "3m")
	cfg := loadAIConfig()
	want := []AIFallback{{"anthropic", "claude"}, {"openai", "ft:org/model"}, {"broken", ""}}
	if !slices.Equal(cfg.Fallbacks, want) || cfg.FailoverTimeout != 3*time.Minute {
		t.Fatalf("fallbacks = %v, timeout = %s", cfg.Fallbacks, cfg.FailoverTimeout)
	}
}
