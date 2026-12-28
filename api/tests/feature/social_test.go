package feature

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/internal/infra/config"
	testplatform "github.com/fastagi/fastbuild/api/internal/infra/testing"
)

// newFakeGitHub accepts any code of the form "<user id>:<address>" and answers as that person.
func newFakeGitHub(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, address, _ := strings.Cut(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), ":")
		var body any
		switch r.URL.Path {
		case "/login/oauth/access_token":
			body = map[string]any{"access_token": r.PostFormValue("code"), "token_type": "bearer"}
		case "/user":
			body = map[string]any{"id": json.Number(id), "login": "person-" + id}
		case "/user/emails":
			body = []map[string]any{{"email": address, "primary": true, "verified": true}}
		default:
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(server.Close)
	return server
}

// TestSocialAccountsEndToEnd runs the production assembly on PostgreSQL: sign in with a provider,
// connect and disconnect accounts, and the rules that surround them.
func TestSocialAccountsEndToEnd(t *testing.T) {
	github := newFakeGitHub(t)
	engine, db := setupAppWithDB(t, func(cfg *config.Config) {
		cfg.Authentication.Social = config.SocialSignInConfig{
			RedirectURI: "http://localhost:3000/auth/sso/callback",
			GitHub: config.SocialProviderConfig{
				ClientID: "client", ClientSecret: "feature-client-secret", Authority: github.URL, APIAuthority: github.URL,
			},
		}
	})
	tc := func() *testplatform.TestCase { return testplatform.NewTestCase(t, engine) }
	data := func(response *testplatform.TestResponse) map[string]any {
		return response.JSON()["data"].(map[string]any)
	}
	answer := func(started map[string]any, id int, address string) map[string]any {
		return map[string]any{
			"provider": "github", "code": fmt.Sprintf("%d:%s", id, address),
			"state": started["state"], "browser_token": started["browser_token"],
		}
	}
	provider := map[string]any{"provider": "github"}
	start := func() map[string]any {
		return data(tc().Post("/v1/auth/sso/oidc/start").WithJSON(provider).Call().AssertOk())
	}

	providers := tc().Get("/v1/auth/sso/providers").Call().AssertOk().JSON()["data"]
	assert.Equal(t, []any{map[string]any{"slug": "github", "name": "GitHub", "kind": "github"}}, providers)
	started := start()
	authorize, err := url.Parse(started["authorize_url"].(string))
	require.NoError(t, err)
	assert.Equal(t, "user:email", authorize.Query().Get("scope"))
	assert.NotContains(t, started["authorize_url"], started["browser_token"])

	// A callback without the browser token is malformed; with a foreign one it is refused.
	request := answer(started, 1, "alice@example.com")
	delete(request, "browser_token")
	tc().Post("/v1/auth/sso/oidc/callback").WithJSON(request).Call().AssertStatus(422)
	request["browser_token"] = start()["browser_token"]
	tc().Post("/v1/auth/sso/oidc/callback").WithJSON(request).Call().
		AssertUnauthorized().AssertJSONPath("error_code", "AUTH.SSO_STATE_INVALID")
	alice := data(tc().Post("/v1/auth/sso/oidc/callback").
		WithJSON(answer(started, 1, "alice@example.com")).Call().AssertOk())["access_token"].(string)

	list := tc().Get("/v1/auth/identities").WithToken(alice).Call().AssertOk()
	identity := list.JSON()["data"].([]any)[0].(map[string]any)
	assert.Equal(t, "person-1", identity["label"])
	assert.ElementsMatch(t, []string{
		"id", "provider", "provider_name", "provider_kind", "available", "label", "created_at", "last_used_at",
	}, keysOf(identity))
	path := "/v1/auth/identities/" + jsonNumber(identity["id"])
	tc().Delete(path).WithToken(alice).Call().
		AssertStatus(409).AssertJSONPath("error_code", "AUTH.LAST_SIGN_IN_METHOD")

	// A second user connects while signed in with a password.
	tc().Post("/v1/register").WithJSON(map[string]any{
		"username": "socialbob", "email": "bob@example.com", "password": "password123",
	}).Call().AssertCreated()
	bob := data(tc().Post("/v1/login").
		WithJSON(map[string]any{"username": "socialbob", "password": "password123"}).Call().AssertOk())["access_token"].(string)
	connect := func(id int) *testplatform.TestResponse {
		flow := data(tc().Post("/v1/auth/identities/authorizations").WithToken(bob).WithJSON(provider).Call().AssertOk())
		tc().Post("/v1/auth/identities").WithToken(alice).WithJSON(answer(flow, id, "")).Call().
			AssertStatus(400).AssertJSONPath("error_code", "AUTH.SSO_STATE_INVALID")
		return tc().Post("/v1/auth/identities").WithToken(bob).WithJSON(answer(flow, id, "")).Call()
	}
	connect(1).AssertStatus(409).AssertJSONPath("error_code", "AUTH.IDENTITY_ALREADY_LINKED")
	connected := data(connect(2).AssertCreated())
	connect(3).AssertStatus(409).AssertJSONPath("error_code", "AUTH.IDENTITY_PROVIDER_CONNECTED")

	// Starting and disconnecting need a recent sign-in; foreign identities do not exist.
	bobPath := "/v1/auth/identities/" + jsonNumber(connected["id"])
	tc().Delete(path).WithToken(bob).Call().AssertNotFound()
	require.NoError(t, db.Exec("UPDATE authentication_sessions SET authenticated_at = now() - interval '1 hour'").Error)
	for _, response := range []*testplatform.TestResponse{
		tc().Post("/v1/auth/identities/authorizations").WithToken(bob).WithJSON(provider).Call(),
		tc().Delete(bobPath).WithToken(bob).Call(),
	} {
		response.AssertForbidden().AssertJSONPath("error_code", "AUTH.REAUTHENTICATION_REQUIRED")
	}
	tc().Post("/v1/auth/reauthentication").WithToken(bob).WithJSON(map[string]any{"password": "password123"}).Call().AssertOk()
	tc().Delete(bobPath).WithToken(bob).Call().AssertNoContent()

	// Both are audited, without the subject, the address, or a secret.
	var rows []struct{ Operation, Result, Metadata string }
	require.NoError(t, db.Raw(`SELECT metadata::jsonb->>'operation' AS operation, result, metadata::text AS metadata
		FROM audit_logs WHERE target_type = 'identity'`).Scan(&rows).Error)
	seen := map[string]bool{}
	for _, row := range rows {
		seen[row.Operation+":"+row.Result] = true
		assert.NotContains(t, row.Metadata, "@")
		assert.NotContains(t, row.Metadata, "secret")
	}
	for _, want := range []string{
		"identity_connect:success", "identity_connect:failure", "identity_disconnect:success", "identity_disconnect:failure",
	} {
		assert.True(t, seen[want], "%s in %v", want, seen)
	}
}

func TestSocialSignInIsOffByDefault(t *testing.T) {
	engine, _ := setupAppWithDB(t, nil)
	response := testplatform.NewTestCase(t, engine).Get("/v1/auth/sso/providers").Call().AssertOk()
	assert.Empty(t, response.JSON()["data"])
	testplatform.NewTestCase(t, engine).Post("/v1/auth/sso/oidc/start").
		WithJSON(map[string]any{"provider": "google"}).Call().
		AssertNotFound().AssertJSONPath("error_code", "AUTH.SSO_PROVIDER_NOT_FOUND")
}
