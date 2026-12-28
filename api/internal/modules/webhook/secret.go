package webhook

import (
	"encoding/base64"
	"fmt"
	"strings"

	"github.com/fastagi/fastbuild/api/internal/capabilities/crypto"
	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
)

const webhookSecretPrefix = "whsec_"

type secretMaterial struct {
	Plaintext  string
	Ciphertext string
	Hint       string
}

type secretProtector struct {
	keys *crypto.KeyRing
}

// NewSecretProtector creates the endpoint signing-key custody adapter.
func NewSecretProtector(cfg *config.Config) (*secretProtector, error) {
	if cfg == nil {
		return &secretProtector{}, nil
	}
	selected := cfg.Starters.Selected(config.StarterWebhook)
	if !selected && strings.TrimSpace(cfg.Webhook.EncryptionKey) == "" {
		return &secretProtector{}, nil
	}
	if len(strings.TrimSpace(cfg.Webhook.EncryptionKey)) < 32 {
		return nil, fmt.Errorf("webhook encryption key is unavailable: %w", domain.ErrServiceUnavailable)
	}
	// Error text never contains key material; see crypto.NewKeyRing.
	keys, err := crypto.NewKeyRing(cfg.Webhook.EncryptionKey, cfg.Webhook.PreviousEncryptionKeys...)
	if err != nil {
		return nil, fmt.Errorf("webhook encryption keys are invalid: %w", err)
	}
	return &secretProtector{keys: keys}, nil
}

func (p *secretProtector) Generate() (*secretMaterial, error) {
	if p == nil || p.keys == nil {
		return nil, domain.ErrServiceUnavailable
	}
	key, err := crypto.GenerateKey(32)
	if err != nil {
		return nil, fmt.Errorf("generate webhook secret: %w", err)
	}
	defer clear(key)
	plaintext := webhookSecretPrefix + base64.StdEncoding.EncodeToString(key)
	ciphertext, err := p.keys.EncryptString(plaintext)
	if err != nil {
		return nil, fmt.Errorf("encrypt webhook secret: %w", err)
	}
	return &secretMaterial{
		Plaintext:  plaintext,
		Ciphertext: ciphertext,
		Hint:       plaintext[len(plaintext)-8:],
	}, nil
}

func (p *secretProtector) Decrypt(ciphertext string) ([]byte, error) {
	if p == nil || p.keys == nil || ciphertext == "" {
		return nil, domain.ErrServiceUnavailable
	}
	plaintext, err := p.keys.DecryptString(ciphertext)
	if err != nil {
		// Both errors are wrapped: callers map the first, logs name the cause. Neither holds a secret.
		return nil, fmt.Errorf("decrypt webhook secret: %w: %w", domain.ErrServiceUnavailable, err)
	}
	if !strings.HasPrefix(plaintext, webhookSecretPrefix) {
		return nil, fmt.Errorf("decrypt webhook secret: %w", domain.ErrServiceUnavailable)
	}
	key, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(plaintext, webhookSecretPrefix))
	if err != nil || len(key) != 32 {
		return nil, fmt.Errorf("decode webhook secret: %w", domain.ErrServiceUnavailable)
	}
	return key, nil
}

// Reencrypt returns ciphertext moved to the current encryption key. changed is false when it is
// already there. The stored signing secret itself does not change.
func (p *secretProtector) Reencrypt(ciphertext string) (reencrypted string, changed bool, err error) {
	if p == nil || p.keys == nil || ciphertext == "" {
		return "", false, domain.ErrServiceUnavailable
	}
	return p.keys.ReencryptString(ciphertext)
}

// CurrentPrefix returns the prefix of every ciphertext on the current encryption key.
func (p *secretProtector) CurrentPrefix() string {
	if p == nil || p.keys == nil {
		return ""
	}
	return p.keys.CurrentPrefix()
}
