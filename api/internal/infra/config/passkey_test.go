package config

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidatePasskeyConfig(t *testing.T) {
	valid := func(change func(*PasskeyConfig)) PasskeyConfig {
		cfg := PasskeyConfig{
			RPID: "example.com", RPName: "Example", Origins: []string{"https://example.com", "https://app.example.com:8443"},
			ChallengeTTL: 5 * time.Minute, MaxPerUser: 10,
		}
		if change != nil {
			change(&cfg)
		}
		return cfg
	}
	origins := func(values ...string) func(*PasskeyConfig) {
		return func(cfg *PasskeyConfig) { cfg.Origins = values }
	}
	rpID := func(value, origin string) func(*PasskeyConfig) {
		return func(cfg *PasskeyConfig) { cfg.RPID, cfg.Origins = value, []string{origin} }
	}
	cases := map[string]struct {
		cfg        PasskeyConfig
		production bool
		message    string
	}{
		"off":                       {cfg: PasskeyConfig{}, production: true},
		"production":                {cfg: valid(nil), production: true},
		"local":                     {cfg: valid(rpID("localhost", "http://localhost:3000"))},
		"origins without RP ID":     {cfg: valid(func(cfg *PasskeyConfig) { cfg.RPID = "" }), message: "requires AUTH_PASSKEY_RP_ID"},
		"no origins":                {cfg: valid(origins()), message: "AUTH_PASSKEY_ORIGINS must list"},
		"local values in prod":      {cfg: valid(rpID("localhost", "http://localhost:3000")), production: true, message: "https in production"},
		"http outside localhost":    {cfg: valid(origins("http://example.com")), message: "only for localhost"},
		"wildcard":                  {cfg: valid(origins("https://*.example.com")), message: "without wildcards"},
		"path":                      {cfg: valid(origins("https://example.com/")), message: "without wildcards or paths"},
		"credentials":               {cfg: valid(origins("https://user@example.com")), message: "exact"},
		"uppercase":                 {cfg: valid(origins("https://Example.com")), message: "lowercase"},
		"default port":              {cfg: valid(origins("https://example.com:443")), message: "default port"},
		"native origin":             {cfg: valid(origins("android:apk-key-hash:abc")), message: "exact"},
		"other domain":              {cfg: valid(origins("https://example.org")), message: "subdomains"},
		"suffix without a dot":      {cfg: valid(origins("https://evilexample.com")), message: "subdomains"},
		"parent of the RP ID":       {cfg: valid(rpID("app.example.com", "https://example.com")), message: "subdomains"},
		"RP ID with scheme":         {cfg: valid(rpID("https://example.com", "https://example.com")), message: "AUTH_PASSKEY_RP_ID"},
		"RP ID with port":           {cfg: valid(rpID("example.com:3000", "https://example.com:3000")), message: "AUTH_PASSKEY_RP_ID"},
		"RP ID is an address":       {cfg: valid(rpID("127.0.0.1", "https://127.0.0.1")), message: "AUTH_PASSKEY_RP_ID"},
		"RP ID is a public suffix":  {cfg: valid(rpID("co.uk", "https://example.co.uk")), message: "public suffix"},
		"RP ID is a hosting suffix": {cfg: valid(rpID("github.io", "https://example.github.io")), message: "public suffix"},
		"challenge too long":        {cfg: valid(func(cfg *PasskeyConfig) { cfg.ChallengeTTL = time.Hour }), message: "CHALLENGE_TTL"},
		"too many passkeys":         {cfg: valid(func(cfg *PasskeyConfig) { cfg.MaxPerUser = 51 }), message: "MAX_PER_USER"},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			err := validatePasskeyConfig(&test.cfg, test.production)
			if test.message == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), test.message)
		})
	}
}
