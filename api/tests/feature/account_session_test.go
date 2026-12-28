package feature

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/internal/infra/config"
	testplatform "github.com/fastagi/fastbuild/api/internal/infra/testing"
)

// TestAccountSessionsAndReauthentication runs the production assembly on PostgreSQL: a user sees
// and ends their own sessions, and proves who they are again before a sensitive action.
func TestAccountSessionsAndReauthentication(t *testing.T) {
	engine, db := setupAppWithDB(t, func(cfg *config.Config) {
		cfg.Realtime.SessionCheckInterval = time.Second
		cfg.Authentication.MFAEncryptionKey = "feature-test-mfa-encryption-key-0123456789"
	}, "notification")
	server := httptest.NewServer(engine)
	t.Cleanup(server.Close)
	tc := func() *testplatform.TestCase { return testplatform.NewTestCase(t, engine) }
	const password = "password123"
	const userAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Chrome/142.0.0.0 Safari/537.36"

	data := func(response *testplatform.TestResponse) map[string]any {
		return response.JSON()["data"].(map[string]any)
	}
	signIn := func(path, name string) map[string]any {
		return data(tc().Post(path).WithHeader("User-Agent", userAgent).
			WithJSON(map[string]any{"username": name, "password": password}).Call().AssertOk())
	}
	list := func(token string) []map[string]any {
		response := tc().Get("/v1/auth/sessions").WithToken(token).Call().AssertOk()
		body, err := json.Marshal(response.JSON()["data"])
		require.NoError(t, err)
		for _, secret := range []string{"hash", "token", "family", "user_id", "10_15_7"} {
			assert.NotContains(t, string(body), secret)
		}
		var sessions []map[string]any
		require.NoError(t, json.Unmarshal(body, &sessions))
		return sessions
	}
	for _, name := range []string{"sessionalice", "sessionbob"} {
		tc().Post("/v1/register").
			WithJSON(map[string]any{"username": name, "email": name + "@example.com", "password": password}).
			Call().AssertCreated()
	}
	current := signIn("/v1/login", "sessionalice")["access_token"].(string)
	native := signIn("/v1/auth/native/login", "sessionalice")
	nativeToken := native["access_token"].(string)
	bob := signIn("/v1/login", "sessionbob")["access_token"].(string)

	sessions := list(current)
	require.Len(t, sessions, 2)
	assert.Equal(t, true, sessions[0]["current"])
	assert.Equal(t, "browser", sessions[0]["kind"])
	assert.Equal(t, "Chrome · macOS", sessions[0]["device"])
	assert.Equal(t, "native", sessions[1]["kind"])
	assert.Equal(t, false, sessions[1]["current"])

	// Unknown and foreign IDs are indistinguishable.
	foreignID := list(bob)[0]["id"].(string)
	notFound := func(id string) string {
		response := tc().Delete("/v1/auth/sessions/"+id).WithToken(current).Call().
			AssertNotFound().AssertJSONPath("error_code", "COMMON.NOT_FOUND")
		body := response.JSON()
		delete(body, "request_id")
		encoded, err := json.Marshal(body)
		require.NoError(t, err)
		return string(encoded)
	}
	assert.Equal(t, notFound("AAAAAAAAAAAAAAAAAAAAAA"), notFound(foreignID))
	require.Len(t, list(bob), 1)

	// Ending the native session ends its stream, access token, and refresh token.
	streamContext, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	request, err := http.NewRequestWithContext(streamContext, http.MethodGet, server.URL+"/v1/notification-events", http.NoBody)
	require.NoError(t, err)
	request.Header.Set("Authorization", "Bearer "+nativeToken)
	stream, err := server.Client().Do(request)
	require.NoError(t, err)
	t.Cleanup(func() { _ = stream.Body.Close() })
	require.Equal(t, http.StatusOK, stream.StatusCode)
	reader := bufio.NewReader(stream.Body)
	first, err := reader.ReadString('\n')
	require.NoError(t, err)
	require.Contains(t, first, "snapshot")

	nativeID := sessions[1]["id"].(string)
	tc().Delete("/v1/auth/sessions/" + nativeID).WithToken(current).Call().AssertNoContent()
	tc().Get("/v1/users/profile").WithToken(nativeToken).Call().AssertUnauthorized()
	tc().Post("/v1/auth/native/refresh").
		WithJSON(map[string]any{"refresh_token": native["refresh_token"]}).Call().AssertUnauthorized()
	var rest strings.Builder
	for {
		line, readErr := reader.ReadString('\n')
		rest.WriteString(line)
		if readErr != nil {
			break
		}
	}
	assert.Contains(t, rest.String(), `"error_code":"AUTH.UNAUTHORIZED"`)

	// An old session is turned away from the guarded actions until it confirms its identity.
	age := func() {
		require.NoError(t, db.Exec("UPDATE authentication_sessions SET authenticated_at = now() - interval '1 hour'").Error)
	}
	signIn("/v1/login", "sessionalice")
	age()
	guarded := map[string]func(token string) *testplatform.TestResponse{
		"create API key": func(token string) *testplatform.TestResponse {
			return tc().Post("/v1/api-keys").WithToken(token).WithJSON(map[string]any{"name": "ci", "scopes": []string{}}).Call()
		},
		"disable MFA": func(token string) *testplatform.TestResponse {
			return tc().Post("/v1/auth/mfa/totp/disable").WithToken(token).WithJSON(map[string]any{"code": "000000"}).Call()
		},
		"end other sessions": func(token string) *testplatform.TestResponse {
			return tc().Delete("/v1/auth/sessions/others").WithToken(token).Call()
		},
		"delete account": func(token string) *testplatform.TestResponse {
			return tc().Delete("/v1/users/account").WithToken(token).Call()
		},
	}
	for name, call := range guarded {
		t.Log(name)
		call(current).AssertForbidden().AssertJSONPath("error_code", "AUTH.REAUTHENTICATION_REQUIRED")
	}
	require.Len(t, list(current), 2, "a rejected action changes nothing")

	confirm := func(token string, body map[string]any) *testplatform.TestResponse {
		return tc().Post("/v1/auth/reauthentication").WithToken(token).WithJSON(body).Call()
	}
	// 401 would tell clients that the session ended.
	confirm(current, map[string]any{"password": "wrong-password"}).AssertForbidden().
		AssertJSONPath("error_code", "AUTH.INVALID_CREDENTIALS")
	confirm(current, map[string]any{"password": password}).AssertOk()
	created := guarded["create API key"](current).AssertCreated()
	apiKey := data(created)["plaintext_key"].(string)
	assert.InDelta(t, 1, data(guarded["end other sessions"](current).AssertOk())["revoked_count"], 0)
	require.Len(t, list(current), 1)
	require.Len(t, list(bob), 1)

	// An API key is not a session: it can neither confirm an identity nor manage sessions.
	for _, call := range []*testplatform.TestCase{
		tc().Post("/v1/auth/reauthentication").WithJSON(map[string]any{"password": password}),
		tc().Post("/v1/api-keys").WithJSON(map[string]any{"name": "ci"}),
		tc().Get("/v1/auth/sessions"),
		tc().Delete("/v1/auth/sessions/others"),
	} {
		call.WithHeader("X-API-Key", apiKey).Call().AssertUnauthorized()
	}
	confirm(apiKey, map[string]any{"password": password}).AssertUnauthorized()

	// Every outcome is in the user's audit history, without the password.
	history, err := json.Marshal(tc().Get("/v1/audit-logs?per_page=50").WithToken(current).Call().AssertOk().JSON())
	require.NoError(t, err)
	for _, want := range []string{"revoke_session", "revoke_other_sessions", "reauthenticate", nativeID} {
		assert.Contains(t, string(history), want)
	}
	assert.NotContains(t, string(history), "wrong-password")
	assert.NotContains(t, string(history), password)

	// Changing the password ends every session, including the one that did it.
	tc().Put("/v1/users/password").WithToken(current).
		WithJSON(map[string]any{"old_password": password, "new_password": "password456"}).Call().AssertOk()
	tc().Get("/v1/auth/sessions").WithToken(current).Call().AssertUnauthorized()
}

func TestReauthenticationIsLimitedByAddress(t *testing.T) {
	engine := setupApp(t, func(cfg *config.Config) {
		rule := config.RateLimitRuleConfig{Max: 100, Window: time.Hour}
		wide := config.AuthenticationEndpointRateLimitConfig{PerIP: rule, PerSubject: rule}
		cfg.Middleware.AuthenticationRateLimit = config.AuthenticationRateLimitConfig{
			Enabled: true, MaxBucketsPerRule: 100,
			Login: config.AuthenticationEndpointRateLimitConfig{
				PerIP: config.RateLimitRuleConfig{Max: 3, Window: time.Hour}, PerSubject: rule,
			},
			Register: wide, PasswordReset: wide, PasswordResetConfirm: wide,
		}
	})
	tc := func() *testplatform.TestCase { return testplatform.NewTestCase(t, engine) }
	tc().Post("/v1/register").
		WithJSON(map[string]any{"username": "limited", "email": "limited@example.com", "password": "password123"}).
		Call().AssertCreated()
	login := tc().Post("/v1/login").
		WithJSON(map[string]any{"username": "limited", "password": "password123"}).Call().AssertOk().JSON()
	token := login["data"].(map[string]any)["access_token"].(string)
	confirm := func() *testplatform.TestResponse {
		return tc().Post("/v1/auth/reauthentication").WithToken(token).
			WithJSON(map[string]any{"password": "password123"}).Call()
	}
	confirm().AssertOk()
	confirm().AssertOk()
	confirm().AssertStatus(http.StatusTooManyRequests).AssertJSONPath("error_code", "COMMON.RATE_LIMITED")
}
