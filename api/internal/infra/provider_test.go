package infra_test

import (
	"context"
	"errors"
	"testing"

	"github.com/fastagi/fastbuild/api/internal/capabilities/ai"
	"github.com/fastagi/fastbuild/api/internal/infra"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
)

func TestNewAIManagerFollowsTheTypedConfig(t *testing.T) {
	disabled := infra.NewAIManager(&config.Config{})
	if _, err := disabled.GenerateTextStream(context.Background(), &ai.TextRequest{Input: "ping"}); !errors.Is(err, ai.ErrDisabled) {
		t.Fatalf("disabled manager error = %v, want ai.ErrDisabled", err)
	}

	enabled := infra.NewAIManager(&config.Config{AI: config.AIConfig{
		Enabled:         true,
		DefaultProvider: ai.ProviderOpenAI,
		DefaultModel:    "configured-model",
		OpenAI:          config.AIProviderConfig{APIKey: "test-key", BaseURL: "http://127.0.0.1:1"},
	}})
	if names := enabled.ProviderNames(); len(names) != 1 || names[0] != ai.ProviderOpenAI {
		t.Fatalf("providers = %v, want the configured OpenAI provider", names)
	}
	// The configured default model is applied: validation reaches the input check, not the model check.
	if _, err := enabled.GenerateText(context.Background(), &ai.TextRequest{}); !errors.Is(err, ai.ErrInputRequired) {
		t.Fatalf("enabled manager error = %v, want ai.ErrInputRequired", err)
	}

	both := infra.NewAIManager(&config.Config{AI: config.AIConfig{
		Enabled:   true,
		OpenAI:    config.AIProviderConfig{APIKey: "test-key"},
		Anthropic: config.AIProviderConfig{APIKey: "test-key"},
	}})
	if names := both.ProviderNames(); len(names) != 2 || names[0] != ai.ProviderAnthropic || names[1] != ai.ProviderOpenAI {
		t.Fatalf("providers = %v, want both configured providers", names)
	}
}
