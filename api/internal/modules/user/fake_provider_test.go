package user

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"maps"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/internal/infra/config"
)

const (
	fakeClientID     = "client-id"
	fakeClientSecret = "client-secret"
	fakeRedirectURI  = "https://app.example.test/auth/sso/callback"
	fakeAccessToken  = "provider-access-token"
	fakeTenantID     = "11111111-2222-3333-4444-555555555555"
	fakeObjectID     = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
)

// fakeProvider plays Google, Microsoft, and GitHub on one local server. It enforces what the real
// ones enforce on the token request: single-use codes, the client secret, the redirect address, and
// PKCE.
type fakeProvider struct {
	t      *testing.T
	server *httptest.Server
	key    *rsa.PrivateKey

	mu     sync.Mutex
	grants map[string]*fakeGrant
	// tokenRequests counts requests to the token endpoints.
	tokenRequests int
	// keyIssuer is the issuer the published key claims to sign for.
	keyIssuer string
	// override answers a path instead of the normal handler.
	override map[string]http.HandlerFunc
}

type fakeGrant struct {
	challenge, redirectURI string
	claims                 map[string]any
	github                 *fakeGitHubPerson
}

type fakeGitHubPerson struct {
	user   map[string]any
	emails any
}

func newFakeProvider(t *testing.T) *fakeProvider {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	p := &fakeProvider{t: t, key: key, grants: map[string]*fakeGrant{}, override: map[string]http.HandlerFunc{}}
	p.server = httptest.NewServer(http.HandlerFunc(p.serve))
	t.Cleanup(p.server.Close)
	p.keyIssuer = p.server.URL + "/{tenantid}/v2.0"
	return p
}

func (p *fakeProvider) serve(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	override := p.override[r.URL.Path]
	p.mu.Unlock()
	if override != nil {
		override(w, r)
		return
	}
	answer := func(status int, body any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body)
	}
	switch {
	case strings.HasSuffix(r.URL.Path, "/.well-known/openid-configuration"):
		answer(http.StatusOK, map[string]any{
			"authorization_endpoint": p.server.URL + "/authorize",
			"token_endpoint":         p.server.URL + "/token",
			"jwks_uri":               p.server.URL + "/keys",
		})
	case r.URL.Path == "/keys":
		p.mu.Lock()
		defer p.mu.Unlock()
		answer(http.StatusOK, map[string]any{"keys": []map[string]any{{
			"kty": "RSA", "kid": "key-1", "use": "sig", "issuer": p.keyIssuer,
			"n": base64.RawURLEncoding.EncodeToString(p.key.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(p.key.E)).Bytes()),
		}}})
	case r.URL.Path == "/token", r.URL.Path == "/login/oauth/access_token":
		grant := p.redeem(r)
		switch {
		case grant == nil:
			// GitHub answers 200 with an error document.
			answer(http.StatusOK, map[string]any{"error": "bad_verification_code"})
		case grant.github != nil:
			answer(http.StatusOK, map[string]any{"access_token": fakeAccessToken + ":" + r.PostFormValue("code"), "token_type": "bearer"})
		default:
			answer(http.StatusOK, map[string]any{"id_token": signTestRS256JWT(p.t, p.key, "key-1", grant.claims)})
		}
	case r.URL.Path == "/api/user", r.URL.Path == "/api/user/emails":
		p.mu.Lock()
		grant := p.grants[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "+fakeAccessToken+":")]
		p.mu.Unlock()
		switch {
		case grant == nil:
			answer(http.StatusUnauthorized, map[string]any{})
		case r.URL.Path == "/api/user":
			answer(http.StatusOK, grant.github.user)
		case grant.github.emails == nil:
			answer(http.StatusForbidden, map[string]any{})
		default:
			answer(http.StatusOK, grant.github.emails)
		}
	default:
		answer(http.StatusNotFound, map[string]any{})
	}
}

func (p *fakeProvider) redeem(r *http.Request) *fakeGrant {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.tokenRequests++
	grant := p.grants[r.PostFormValue("code")]
	digest := sha256.Sum256([]byte(r.PostFormValue("code_verifier")))
	if grant == nil || grant.challenge == "" ||
		grant.challenge != base64.RawURLEncoding.EncodeToString(digest[:]) ||
		grant.redirectURI != r.PostFormValue("redirect_uri") ||
		r.PostFormValue("client_id") != fakeClientID || r.PostFormValue("client_secret") != fakeClientSecret {
		return nil
	}
	redeemed := *grant
	grant.challenge = ""
	return &redeemed
}

func (p *fakeProvider) respond(path string, handler http.HandlerFunc) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.override[path] = handler
}

func (p *fakeProvider) tokenRequestCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.tokenRequests
}

// authorize acts as the person approving the request and returns the code.
func (p *fakeProvider) authorize(authorizeURL string, claims map[string]any, github *fakeGitHubPerson) string {
	p.t.Helper()
	parsed, err := url.Parse(authorizeURL)
	require.NoError(p.t, err)
	query := parsed.Query()
	require.Equal(p.t, "S256", query.Get("code_challenge_method"))
	require.Equal(p.t, fakeClientID, query.Get("client_id"))
	grant := &fakeGrant{challenge: query.Get("code_challenge"), redirectURI: query.Get("redirect_uri"), github: github}
	if github == nil {
		grant.claims = map[string]any{
			"aud": fakeClientID, "nonce": query.Get("nonce"), "exp": time.Now().Add(time.Hour).Unix(),
		}
		maps.Copy(grant.claims, claims)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	code := rand.Text()
	p.grants[code] = grant
	return code
}

func (p *fakeProvider) google(subject, email string) map[string]any {
	return map[string]any{"iss": p.server.URL, "sub": subject, "email": email, "email_verified": true, "name": "Person"}
}

func (p *fakeProvider) microsoft(tenantID, email string) map[string]any {
	return map[string]any{
		"iss": p.server.URL + "/" + tenantID + "/v2.0", "tid": tenantID, "oid": fakeObjectID, "sub": "pairwise",
		// A tenant administrator can add this claim, so it must not matter.
		"email": email, "email_verified": true, "name": "Person",
	}
}

func githubPerson(id int64, login string, emails ...map[string]any) *fakeGitHubPerson {
	person := &fakeGitHubPerson{user: map[string]any{"id": id, "login": login, "name": "Person"}}
	if emails != nil {
		person.emails = emails
	}
	return person
}

func githubAddress(address string, primary, verified bool) map[string]any {
	return map[string]any{"email": address, "primary": primary, "verified": verified}
}

func (p *fakeProvider) config() config.SocialSignInConfig {
	credentials := config.SocialProviderConfig{
		ClientID: fakeClientID, ClientSecret: fakeClientSecret,
		Authority: p.server.URL, APIAuthority: p.server.URL + "/api",
	}
	return config.SocialSignInConfig{
		RedirectURI: fakeRedirectURI, Google: credentials, GitHub: credentials, Microsoft: credentials,
	}
}
