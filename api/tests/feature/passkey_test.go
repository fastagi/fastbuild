package feature

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/internal/infra/config"
	testplatform "github.com/fastagi/fastbuild/api/internal/infra/testing"
)

const passkeyFeatureOrigin = "http://localhost:3000"

func enablePasskeys(cfg *config.Config) {
	cfg.Authentication.Passkey = config.PasskeyConfig{
		RPID: "localhost", RPName: "FastBuild", Origins: []string{passkeyFeatureOrigin},
	}
}

// TestPasskeysEndToEnd runs the production assembly on PostgreSQL with a software authenticator:
// register, sign in without an identifier, confirm identity, and manage passkeys.
func TestPasskeysEndToEnd(t *testing.T) {
	engine, db := setupAppWithDB(t, func(cfg *config.Config) {
		enablePasskeys(cfg)
		cfg.Authentication.MFAEncryptionKey = "feature-test-mfa-encryption-key-0123456789"
	})
	tc := func() *testplatform.TestCase { return testplatform.NewTestCase(t, engine) }
	data := func(response *testplatform.TestResponse) map[string]any {
		return response.JSON()["data"].(map[string]any)
	}
	const password = "password123"
	const userAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Chrome/142.0.0.0 Safari/537.36"
	signIn := func(name string) string {
		return data(tc().Post("/v1/login").
			WithJSON(map[string]any{"username": name, "password": password}).Call().AssertOk())["access_token"].(string)
	}
	for _, name := range []string{"passalice", "passbob"} {
		tc().Post("/v1/register").
			WithJSON(map[string]any{"username": name, "email": name + "@example.com", "password": password}).
			Call().AssertCreated()
	}
	alice, bob := signIn("passalice"), signIn("passbob")
	device := testplatform.NewVirtualAuthenticator(passkeyFeatureOrigin)
	publicKey := func(options map[string]any) json.RawMessage {
		encoded, err := json.Marshal(options["public_key"])
		require.NoError(t, err)
		return encoded
	}

	tc().Get("/v1/auth/passkeys/status").Call().AssertOk().AssertJSONPath("data.enabled", true)

	register := func(token string) map[string]any {
		options := data(tc().Post("/v1/auth/passkeys/registration/options").WithToken(token).Call().AssertOk())
		return data(tc().Post("/v1/auth/passkeys").WithToken(token).WithHeader("User-Agent", userAgent).
			WithJSON(map[string]any{
				"challenge_token": options["challenge_token"],
				"credential":      device.Register(t, publicKey(options)),
			}).Call().AssertCreated())
	}
	passkey := register(alice)
	credential := device.Credentials[0]
	assert.Equal(t, "Chrome · macOS", passkey["name"])
	assert.ElementsMatch(t, []string{"id", "name", "synced", "created_at", "last_used_at"}, keysOf(passkey))

	// Registering and deleting need a recent sign-in; listing and renaming do not.
	age := func() {
		require.NoError(t, db.Exec("UPDATE authentication_sessions SET authenticated_at = now() - interval '1 hour'").Error)
	}
	age()
	path := "/v1/auth/passkeys/" + jsonNumber(passkey["id"])
	for _, response := range []*testplatform.TestResponse{
		tc().Post("/v1/auth/passkeys/registration/options").WithToken(alice).Call(),
		tc().Delete(path).WithToken(alice).Call(),
	} {
		response.AssertForbidden().AssertJSONPath("error_code", "AUTH.REAUTHENTICATION_REQUIRED")
	}
	tc().Patch(path).WithToken(alice).WithJSON(map[string]any{"name": "Laptop"}).Call().
		AssertOk().AssertJSONPath("data.name", "Laptop")

	// The passkey stands in for password plus code.
	answer := func(options map[string]any) map[string]any {
		return map[string]any{
			"challenge_token": options["challenge_token"],
			"credential":      device.Assert(t, publicKey(options), credential),
		}
	}
	confirmOptions := data(tc().Post("/v1/auth/reauthentication/passkey/options").WithToken(alice).Call().AssertOk())
	confirmation := answer(confirmOptions)
	tc().Post("/v1/auth/reauthentication/passkey").WithToken(bob).WithJSON(confirmation).Call().
		AssertStatus(400).AssertJSONPath("error_code", "AUTH.PASSKEY_CHALLENGE_INVALID")
	data(tc().Post("/v1/auth/reauthentication/passkey").WithToken(alice).WithJSON(confirmation).Call().AssertOk())
	register(alice)
	tc().Post("/v1/auth/reauthentication/passkey/options").WithToken(bob).Call().AssertNotFound()

	// Sign-in options name nobody, and neither does a failure.
	first := data(tc().Post("/v1/auth/passkeys/login/options").Call().AssertOk())
	assert.NotContains(t, first["public_key"], "allowCredentials")
	assert.Equal(t, "required", first["public_key"].(map[string]any)["userVerification"])
	signedIn := data(tc().Post("/v1/auth/passkeys/login").WithJSON(answer(first)).Call().AssertOk())
	token := signedIn["access_token"].(string)
	tc().Get("/v1/users/profile").WithToken(token).Call().AssertOk().AssertJSONPath("data.username", "passalice")
	register(token)

	options := data(tc().Post("/v1/auth/passkeys/login/options").Call().AssertOk())
	native := data(tc().Post("/v1/auth/native/passkeys/login").WithJSON(answer(options)).Call().AssertOk())
	tc().Post("/v1/auth/native/refresh").
		WithJSON(map[string]any{"refresh_token": native["refresh_token"]}).Call().AssertOk()

	// A disabled account, a deleted passkey, and a wrong password look the same.
	failure := func(response *testplatform.TestResponse) string {
		body := response.AssertUnauthorized().JSON()
		delete(body, "request_id")
		encoded, err := json.Marshal(body)
		require.NoError(t, err)
		return string(encoded)
	}
	wrongPassword := failure(tc().Post("/v1/login").
		WithJSON(map[string]any{"username": "passalice", "password": "wrong-password"}).Call())
	passkeyFailure := func() string {
		options := data(tc().Post("/v1/auth/passkeys/login/options").Call().AssertOk())
		return failure(tc().Post("/v1/auth/passkeys/login").WithJSON(answer(options)).Call())
	}
	require.NoError(t, db.Exec("UPDATE users SET status = 0 WHERE username = 'passalice'").Error)
	assert.Equal(t, wrongPassword, passkeyFailure())
	require.NoError(t, db.Exec("UPDATE users SET status = 1 WHERE username = 'passalice'").Error)

	// Foreign and unknown passkeys are the same 404.
	bob = signIn("passbob")
	notFound := func(path string) string {
		body := tc().Delete(path).WithToken(bob).Call().AssertNotFound().JSON()
		delete(body, "request_id")
		encoded, err := json.Marshal(body)
		require.NoError(t, err)
		return string(encoded)
	}
	assert.Equal(t, notFound("/v1/auth/passkeys/999999"), notFound(path))
	alice = signIn("passalice")
	tc().Delete(path).WithToken(alice).Call().AssertNoContent()
	assert.Equal(t, wrongPassword, passkeyFailure())

	// Every change is audited without key material.
	var rows []struct{ Operation, Result string }
	require.NoError(t, db.Raw(`SELECT DISTINCT metadata::jsonb->>'operation' AS operation, result
		FROM audit_logs WHERE target_type = 'passkey'`).Scan(&rows).Error)
	seen := map[string]bool{}
	for _, row := range rows {
		seen[row.Operation+":"+row.Result] = true
	}
	for _, want := range []string{
		"passkey_register:success", "passkey_rename:success", "passkey_delete:success", "passkey_delete:failure",
		"passkey_sign_in:success", "passkey_sign_in:failure", "passkey_confirm:success", "passkey_confirm:failure",
	} {
		assert.True(t, seen[want], "%s in %v", want, seen)
	}
}

func TestPasskeySignInSkipsTOTP(t *testing.T) {
	engine, db := setupAppWithDB(t, enablePasskeys)
	tc := func() *testplatform.TestCase { return testplatform.NewTestCase(t, engine) }
	body := map[string]any{"username": "passmfa", "email": "passmfa@example.com", "password": "password123"}
	tc().Post("/v1/register").WithJSON(body).Call().AssertCreated()
	login := func() map[string]any {
		return tc().Post("/v1/login").WithJSON(map[string]any{"username": "passmfa", "password": "password123"}).
			Call().AssertOk().JSON()["data"].(map[string]any)
	}
	token := login()["access_token"].(string)
	device := testplatform.NewVirtualAuthenticator(passkeyFeatureOrigin)
	ceremony := func(path, token string) (any, json.RawMessage) {
		request := tc().Post(path)
		if token != "" {
			request = request.WithToken(token)
		}
		options := request.Call().AssertOk().JSON()["data"].(map[string]any)
		encoded, err := json.Marshal(options["public_key"])
		require.NoError(t, err)
		return options["challenge_token"], encoded
	}
	challenge, options := ceremony("/v1/auth/passkeys/registration/options", token)
	tc().Post("/v1/auth/passkeys").WithToken(token).WithJSON(map[string]any{
		"challenge_token": challenge, "credential": device.Register(t, options),
	}).Call().AssertCreated()
	require.NoError(t, db.Exec(`INSERT INTO user_mfa_methods (user_id, method, secret_ciphertext, enabled)
		SELECT id, 'totp', 'unused', true FROM users WHERE username = 'passmfa'`).Error)
	require.Equal(t, true, login()["mfa_required"], "the password still asks for a code")

	challenge, options = ceremony("/v1/auth/passkeys/login/options", "")
	signedIn := tc().Post("/v1/auth/passkeys/login").WithJSON(map[string]any{
		"challenge_token": challenge, "credential": device.Assert(t, options, device.Credentials[0]),
	}).Call().AssertOk().JSON()["data"].(map[string]any)
	assert.NotEmpty(t, signedIn["access_token"])
}

func TestPasskeysDisabledByDefault(t *testing.T) {
	engine, _ := setupAppWithDB(t, func(cfg *config.Config) {
		cfg.Authentication.Passkey = config.PasskeyConfig{}
	})
	tc := testplatform.NewTestCase(t, engine)
	tc.Get("/v1/auth/passkeys/status").Call().AssertOk().AssertJSONPath("data.enabled", false)
	testplatform.NewTestCase(t, engine).Post("/v1/auth/passkeys/login/options").Call().
		AssertNotFound().AssertJSONPath("error_code", "AUTH.PASSKEYS_DISABLED")
}

func keysOf(value map[string]any) []string {
	keys := make([]string, 0, len(value))
	for key := range value {
		keys = append(keys, key)
	}
	return keys
}

func jsonNumber(value any) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}
