package config

import (
	"reflect"
	"strings"
	"testing"
)

func TestSplitKeyList(t *testing.T) {
	tests := map[string]struct {
		raw  string
		want []string
	}{
		"unset":          {raw: "", want: nil},
		"blank":          {raw: "   ", want: nil},
		"one key":        {raw: " first ", want: []string{"first"}},
		"two keys":       {raw: "first, second", want: []string{"first", "second"}},
		"trailing comma": {raw: "first,", want: []string{"first", ""}},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			if got := splitKeyList(test.raw); !reflect.DeepEqual(got, test.want) {
				t.Fatalf("splitKeyList(%q) = %#v, want %#v", test.raw, got, test.want)
			}
		})
	}
}

func TestValidatePreviousEncryptionKeys(t *testing.T) {
	current := strings.Repeat("c", 32)
	older := strings.Repeat("o", 32)
	oldest := strings.Repeat("p", 40)
	tooMany := make([]string, MaxPreviousEncryptionKeys+1)
	for index := range tooMany {
		tooMany[index] = strings.Repeat(string(rune('a'+index)), 33)
	}
	tests := []struct {
		name     string
		current  string
		previous []string
		wantErr  string
	}{
		{name: "no previous keys", current: current},
		{name: "no keys at all"},
		{name: "valid previous keys", current: current, previous: []string{older, oldest}},
		{name: "previous without current", previous: []string{older}, wantErr: "requires TEST_KEY to be set"},
		{name: "empty entry", current: current, previous: []string{older, ""}, wantErr: "entry 2 is empty"},
		{name: "short entry", current: current, previous: []string{"short-secret-value"}, wantErr: "entry 1 must be at least 32 characters"},
		{name: "repeats current", current: current, previous: []string{older, current}, wantErr: "entry 2 repeats TEST_KEY"},
		{name: "repeats previous", current: current, previous: []string{older, oldest, older}, wantErr: "entry 3 repeats entry 1"},
		{name: "too many", current: current, previous: tooMany, wantErr: "accepts at most 8 keys"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := validatePreviousEncryptionKeys("TEST_PREVIOUS_KEYS", "TEST_KEY", test.current, test.previous)
			if test.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("error = %v, want %q", err, test.wantErr)
			}
			if !strings.HasPrefix(err.Error(), "TEST_PREVIOUS_KEYS ") {
				t.Fatalf("error %q does not name the variable", err)
			}
			for _, key := range append([]string{test.current}, test.previous...) {
				if key != "" && strings.Contains(err.Error(), key) {
					t.Fatalf("error %q contains key material", err)
				}
			}
		})
	}
}

func TestValidate_PreviousEncryptionKeys(t *testing.T) {
	current := strings.Repeat("c", 32)
	older := strings.Repeat("o", 32)
	withWebhook := func(cfg *Config) {
		cfg.Starters.Optional = []string{"organization", "webhook"}
		cfg.Organization.InvitationTTL = DefaultOrganizationInvitationTTL
		cfg.Webhook = WebhookConfig{
			EncryptionKey:    current,
			RequestTimeout:   DefaultWebhookRequestTimeout,
			MaxResponseBytes: DefaultWebhookMaxResponseBytes,
			SecretOverlap:    DefaultWebhookSecretOverlap,
			EventRetention:   DefaultWebhookEventRetention,
		}
	}
	tests := []struct {
		name    string
		edit    func(*Config)
		wantErr string
	}{
		{name: "MFA rotation", edit: func(cfg *Config) {
			cfg.Authentication.MFAEncryptionKey = current
			cfg.Authentication.MFAPreviousEncryptionKeys = []string{older}
		}},
		{name: "MFA previous without current", edit: func(cfg *Config) {
			cfg.Authentication.MFAPreviousEncryptionKeys = []string{older}
		}, wantErr: "AUTH_MFA_PREVIOUS_ENCRYPTION_KEYS requires AUTH_MFA_ENCRYPTION_KEY"},
		{name: "MFA previous repeats current", edit: func(cfg *Config) {
			cfg.Authentication.MFAEncryptionKey = current
			cfg.Authentication.MFAPreviousEncryptionKeys = []string{current}
		}, wantErr: "AUTH_MFA_PREVIOUS_ENCRYPTION_KEYS entry 1 repeats AUTH_MFA_ENCRYPTION_KEY"},
		{name: "webhook rotation", edit: func(cfg *Config) {
			withWebhook(cfg)
			cfg.Webhook.PreviousEncryptionKeys = []string{older}
		}},
		{name: "webhook short previous key", edit: func(cfg *Config) {
			withWebhook(cfg)
			cfg.Webhook.PreviousEncryptionKeys = []string{"too-short"}
		}, wantErr: "WEBHOOK_PREVIOUS_ENCRYPTION_KEYS entry 1 must be at least 32 characters"},
		{name: "webhook duplicate previous key", edit: func(cfg *Config) {
			withWebhook(cfg)
			cfg.Webhook.PreviousEncryptionKeys = []string{older, older}
		}, wantErr: "WEBHOOK_PREVIOUS_ENCRYPTION_KEYS entry 2 repeats entry 1"},
		{name: "webhook previous without starter or current", edit: func(cfg *Config) {
			cfg.Webhook.PreviousEncryptionKeys = []string{older}
		}, wantErr: "WEBHOOK_PREVIOUS_ENCRYPTION_KEYS requires WEBHOOK_ENCRYPTION_KEY"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cfg := baseValidConfig("production")
			test.edit(cfg)
			err := validate(cfg)
			if test.wantErr == "" {
				if err != nil {
					t.Fatalf("validate() error = %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("validate() error = %v, want %q", err, test.wantErr)
			}
		})
	}
}

func TestLoadReadsPreviousEncryptionKeys(t *testing.T) {
	current := strings.Repeat("c", 32)
	older := strings.Repeat("o", 32)
	oldest := strings.Repeat("p", 32)
	t.Setenv("APP_ENV", "development")
	t.Setenv("FASTBUILD_ENV_FILE", "")
	t.Setenv("DB_ENABLED", "false")
	t.Setenv("AUTH_MFA_ENCRYPTION_KEY", current)
	t.Setenv("AUTH_MFA_PREVIOUS_ENCRYPTION_KEYS", older+" , "+oldest)
	t.Setenv("WEBHOOK_ENCRYPTION_KEY", current)
	t.Setenv("WEBHOOK_PREVIOUS_ENCRYPTION_KEYS", older)
	t.Cleanup(func() { LoadFresh() })

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := cfg.Authentication.MFAPreviousEncryptionKeys; !reflect.DeepEqual(got, []string{older, oldest}) {
		t.Fatalf("MFA previous keys were not loaded in order (%d entries)", len(got))
	}
	if got := cfg.Webhook.PreviousEncryptionKeys; !reflect.DeepEqual(got, []string{older}) {
		t.Fatalf("webhook previous keys were not loaded (%d entries)", len(got))
	}
}
