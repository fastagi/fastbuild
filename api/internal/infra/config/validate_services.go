package config

// Startup validation for AI, object storage, assets, and webhooks.

import (
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// maxAIFallbacks matches ai.MaxFallbacks.
const maxAIFallbacks = 3

func validateAIConfig(aiConfig AIConfig, production bool) error {
	if !aiConfig.Enabled {
		return nil
	}
	if aiConfig.RequestTimeout <= 0 || aiConfig.RequestTimeout > 15*time.Minute {
		return fmt.Errorf("AI_REQUEST_TIMEOUT must be greater than 0 and no more than 15m")
	}
	if aiConfig.MaxInputBytes < 1024 || aiConfig.MaxInputBytes > 16*1024*1024 {
		return fmt.Errorf("AI_MAX_INPUT_BYTES must be between 1024 and 16777216")
	}
	if aiConfig.MaxResponseBytes < 1024 || aiConfig.MaxResponseBytes > 32*1024*1024 {
		return fmt.Errorf("AI_MAX_RESPONSE_BYTES must be between 1024 and 33554432")
	}
	if aiConfig.MaxStreamEventBytes < 1024 || aiConfig.MaxStreamEventBytes > 4*1024*1024 {
		return fmt.Errorf("AI_MAX_STREAM_EVENT_BYTES must be between 1024 and 4194304")
	}
	if int64(aiConfig.MaxStreamEventBytes) > aiConfig.MaxResponseBytes {
		return fmt.Errorf("AI_MAX_STREAM_EVENT_BYTES must not exceed AI_MAX_RESPONSE_BYTES")
	}
	provider := strings.ToLower(strings.TrimSpace(aiConfig.DefaultProvider))
	if !validAIIdentifier(provider, 64) {
		return fmt.Errorf("AI_DEFAULT_PROVIDER must be a valid provider identifier")
	}
	if !validAIIdentifier(strings.TrimSpace(aiConfig.DefaultModel), 256) {
		return fmt.Errorf("AI_DEFAULT_MODEL must be an explicit valid provider model identifier when AI is enabled")
	}
	if err := validateAIProviderKey("AI_DEFAULT_PROVIDER", provider, aiConfig); err != nil {
		return err
	}
	if err := validateAIFallbacks(aiConfig, provider); err != nil {
		return err
	}
	// A provider with a key is registered even when it is not the default, so its URL counts too.
	if strings.TrimSpace(aiConfig.OpenAI.APIKey) != "" {
		if _, err := validateAIBaseURL("OPENAI_BASE_URL", aiConfig.OpenAI.BaseURL, production); err != nil {
			return err
		}
	}
	if strings.TrimSpace(aiConfig.Anthropic.APIKey) != "" {
		endpoint, err := validateAIBaseURL("ANTHROPIC_BASE_URL", aiConfig.Anthropic.BaseURL, production)
		if err != nil {
			return err
		}
		if strings.HasSuffix(strings.TrimRight(endpoint.Path, "/"), "/v1") {
			return fmt.Errorf("ANTHROPIC_BASE_URL must not end in /v1, which the adapter adds")
		}
	}
	return nil
}

func validateAIProviderKey(source, provider string, aiConfig AIConfig) error {
	switch provider {
	case "openai":
		if strings.TrimSpace(aiConfig.OpenAI.APIKey) == "" {
			return fmt.Errorf("OPENAI_API_KEY is required when AI_ENABLED is true and %s is openai", source)
		}
	case "anthropic":
		if strings.TrimSpace(aiConfig.Anthropic.APIKey) == "" {
			return fmt.Errorf("ANTHROPIC_API_KEY is required when AI_ENABLED is true and %s is anthropic", source)
		}
	default:
		return fmt.Errorf("%s %q is not registered by this scaffold", source, provider)
	}
	return nil
}

func validateAIFallbacks(aiConfig AIConfig, defaultProvider string) error {
	// The provider timeout of one attempt must fit, or the first attempt could never time out in time.
	if aiConfig.FailoverTimeout != 0 && (aiConfig.FailoverTimeout < aiConfig.RequestTimeout || aiConfig.FailoverTimeout > 30*time.Minute) {
		return fmt.Errorf("AI_FAILOVER_TIMEOUT must be 0, or at least AI_REQUEST_TIMEOUT and no more than 30m")
	}
	if len(aiConfig.Fallbacks) > maxAIFallbacks {
		return fmt.Errorf("AI_FALLBACKS must name at most %d fallbacks", maxAIFallbacks)
	}
	seen := map[AIFallback]bool{{Provider: defaultProvider, Model: strings.TrimSpace(aiConfig.DefaultModel)}: true}
	for _, fallback := range aiConfig.Fallbacks {
		if !validAIIdentifier(fallback.Provider, 64) || !validAIIdentifier(fallback.Model, 256) {
			return fmt.Errorf("AI_FALLBACKS must be a comma-separated list of provider/model")
		}
		if err := validateAIProviderKey("AI_FALLBACKS", fallback.Provider, aiConfig); err != nil {
			return err
		}
		if seen[fallback] {
			return fmt.Errorf("AI_FALLBACKS must not repeat a provider and model, or name the default one")
		}
		seen[fallback] = true
	}
	return nil
}

// validateAIBaseURL returns errors that name the key and never the value, which could hold a
// credential.
func validateAIBaseURL(key, raw string, production bool) (*url.URL, error) {
	endpoint, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !endpoint.IsAbs() || endpoint.Host == "" || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" {
		return nil, fmt.Errorf("%s must be an absolute http or https URL without credentials, query, or fragment", key)
	}
	if endpoint.Scheme != "https" && endpoint.Scheme != "http" {
		return nil, fmt.Errorf("%s must use http or https", key)
	}
	if production && endpoint.Scheme != "https" {
		return nil, fmt.Errorf("%s must use https in production", key)
	}
	return endpoint, nil
}

func validAIIdentifier(value string, maxBytes int) bool {
	if value == "" || len(value) > maxBytes || !utf8.ValidString(value) {
		return false
	}
	for _, char := range value {
		if unicode.IsSpace(char) || unicode.IsControl(char) {
			return false
		}
	}
	return true
}

func validateObjectStorageConfig(cfg *Config, assetSelected bool) error {
	driver := strings.TrimSpace(cfg.ObjectStorage.Driver)
	if driver == "" {
		driver = "disabled"
	}
	if driver != "disabled" && driver != "local" && driver != "r2" {
		return fmt.Errorf("OBJECT_STORAGE_DRIVER must be one of disabled, local, or r2")
	}
	if cfg.ObjectStorage.RequestTimeout < 0 ||
		(driver != "disabled" && cfg.ObjectStorage.RequestTimeout == 0) {
		return fmt.Errorf("OBJECT_STORAGE_REQUEST_TIMEOUT must be greater than 0 when object storage is enabled")
	}
	if driver == "local" && strings.TrimSpace(cfg.ObjectStorage.LocalRoot) == "" {
		return fmt.Errorf("OBJECT_STORAGE_LOCAL_ROOT is required for the local object storage driver")
	}
	if assetSelected && driver == "disabled" {
		return fmt.Errorf("OBJECT_STORAGE_DRIVER must be enabled when the asset starter is selected")
	}
	if assetSelected && cfg.IsProduction() && driver != "r2" {
		return fmt.Errorf("OBJECT_STORAGE_DRIVER must be r2 for the asset starter in production")
	}

	r2Values := []string{
		strings.TrimSpace(cfg.R2.AccessKeyID),
		strings.TrimSpace(cfg.R2.SecretAccessKey),
		strings.TrimSpace(cfg.R2.Bucket),
		strings.TrimSpace(cfg.R2.Endpoint),
	}
	configured := 0
	for _, value := range r2Values {
		if value != "" {
			configured++
		}
	}
	if configured != 0 && configured != len(r2Values) {
		return fmt.Errorf("R2_ACCESS_KEY_ID, R2_SECRET_ACCESS_KEY, R2_BUCKET, and R2_ENDPOINT must be configured together")
	}
	if driver == "r2" && configured != len(r2Values) {
		return fmt.Errorf("R2_ACCESS_KEY_ID, R2_SECRET_ACCESS_KEY, R2_BUCKET, and R2_ENDPOINT are required for the r2 object storage driver")
	}
	if configured == len(r2Values) {
		endpoint, err := url.Parse(r2Values[3])
		if err != nil || endpoint.Host == "" || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" || (endpoint.Path != "" && endpoint.Path != "/") {
			return fmt.Errorf("R2_ENDPOINT must be an absolute http or https origin without credentials, path, query, or fragment")
		}
		if endpoint.Scheme != "https" && endpoint.Scheme != "http" {
			return fmt.Errorf("R2_ENDPOINT must use http or https")
		}
		if cfg.IsProduction() && endpoint.Scheme != "https" {
			return fmt.Errorf("R2_ENDPOINT must use https in production")
		}
		if strings.TrimSpace(cfg.R2.Region) == "" {
			return fmt.Errorf("R2_REGION is required when R2 is configured")
		}
	}
	return nil
}

func validateAssetConfig(asset AssetConfig, selected, localTransfers bool) error {
	if !selected && asset == (AssetConfig{}) {
		return nil
	}
	if localTransfers && len(strings.TrimSpace(asset.TransferSigningKey)) < 32 {
		return fmt.Errorf("ASSET_TRANSFER_SIGNING_KEY must be at least 32 characters for local asset transfers")
	}
	if asset.MaxBytes <= 0 || asset.MaxBytes > 100*1024*1024 {
		return fmt.Errorf("ASSET_MAX_BYTES must be between 1 and 104857600")
	}
	if asset.UploadGrantTTL <= 0 || asset.UploadGrantTTL > time.Hour {
		return fmt.Errorf("ASSET_UPLOAD_GRANT_TTL must be greater than 0 and no more than 1h")
	}
	if asset.DownloadGrantTTL <= 0 || asset.DownloadGrantTTL > 15*time.Minute {
		return fmt.Errorf("ASSET_DOWNLOAD_GRANT_TTL must be greater than 0 and no more than 15m")
	}
	if asset.PendingTTL < asset.UploadGrantTTL || asset.PendingTTL > 24*time.Hour {
		return fmt.Errorf("ASSET_PENDING_TTL must be at least ASSET_UPLOAD_GRANT_TTL and no more than 24h")
	}
	return nil
}

func validateWebhookConfig(cfg *Config, selected bool) error {
	webhook := cfg.Webhook
	if !selected && reflect.DeepEqual(webhook, WebhookConfig{}) {
		return nil
	}
	if selected && len(strings.TrimSpace(webhook.EncryptionKey)) < minEncryptionKeyLength {
		return fmt.Errorf("WEBHOOK_ENCRYPTION_KEY must be at least %d characters when the webhook starter is selected", minEncryptionKeyLength)
	}
	if err := validatePreviousEncryptionKeys(
		"WEBHOOK_PREVIOUS_ENCRYPTION_KEYS", "WEBHOOK_ENCRYPTION_KEY",
		webhook.EncryptionKey, webhook.PreviousEncryptionKeys,
	); err != nil {
		return err
	}
	if webhook.RequestTimeout <= 0 || webhook.RequestTimeout > 30*time.Second {
		return fmt.Errorf("WEBHOOK_REQUEST_TIMEOUT must be greater than 0 and no more than 30s")
	}
	if webhook.MaxResponseBytes < 1024 || webhook.MaxResponseBytes > 1024*1024 {
		return fmt.Errorf("WEBHOOK_MAX_RESPONSE_BYTES must be between 1024 and 1048576")
	}
	if webhook.SecretOverlap < time.Minute || webhook.SecretOverlap > 7*24*time.Hour {
		return fmt.Errorf("WEBHOOK_SECRET_OVERLAP must be between 1m and 168h")
	}
	if webhook.EventRetention < 24*time.Hour || webhook.EventRetention > 90*24*time.Hour {
		return fmt.Errorf("WEBHOOK_EVENT_RETENTION must be between 24h and 2160h")
	}
	if cfg.IsProduction() && webhook.AllowInsecureHTTP {
		return fmt.Errorf("WEBHOOK_ALLOW_INSECURE_HTTP cannot be enabled in production")
	}
	if cfg.IsProduction() && webhook.AllowPrivateTargets {
		return fmt.Errorf("WEBHOOK_ALLOW_PRIVATE_TARGETS cannot be enabled in production")
	}
	return nil
}
