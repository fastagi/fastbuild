package user

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/fastagi/fastbuild/api/database/migrations"
	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
)

type socialMailer struct{ configured bool }

func (m *socialMailer) IsConfigured() bool                                           { return m.configured }
func (m *socialMailer) SendPasswordResetEmail(context.Context, string, string) error { return nil }
func (m *socialMailer) SendWelcomeEmail(context.Context, string, string) error       { return nil }

type socialFixture struct {
	t          *testing.T
	db         *gorm.DB
	provider   *fakeProvider
	sessions   *SessionService
	sso        *ssoService
	mfa        *mfaService
	mailer     *socialMailer
	alice, bob *domain.User
}

func newSocialFixture(t *testing.T, change func(*config.Config)) *socialFixture {
	t.Helper()
	sessions, db, alice, bob := accountSessionFixture(t)
	f := &socialFixture{
		t: t, db: db, provider: newFakeProvider(t), sessions: sessions, mailer: &socialMailer{}, alice: alice, bob: bob,
	}
	cfg := &config.Config{Authentication: config.AuthenticationConfig{
		MFAEncryptionKey: "social-test-mfa-encryption-key-0123456789",
		Social:           f.provider.config(),
	}}
	if change != nil {
		change(cfg)
	}
	f.mfa = NewMFAService(NewMFARepository(db), sessions.repo, sessions, cfg)
	f.sso = NewSSOService(NewSSORepository(db), sessions.repo, sessions, f.mfa, NewOIDCClient(cfg),
		NewCredentialRevocationPolicy(), NewAccountAccess(sessions.repo, f.mailer, cfg), cfg)
	return f
}

func (f *socialFixture) start(provider string) *SSOOIDCStartResponse {
	f.t.Helper()
	started, err := f.sso.StartOIDC(context.Background(), &SSOOIDCStartRequest{Provider: provider})
	require.NoError(f.t, err)
	return started
}

func callbackFor(provider, code string, started *SSOOIDCStartResponse) *SSOOIDCCallbackRequest {
	return &SSOOIDCCallbackRequest{
		Provider: provider, Code: code, State: started.State, BrowserToken: started.BrowserToken,
	}
}

func (f *socialFixture) signIn(provider string, claims map[string]any) (*UserLoginResponse, error) {
	f.t.Helper()
	started := f.start(provider)
	code := f.provider.authorize(started.AuthorizeURL, claims, nil)
	return f.sso.CallbackOIDC(context.Background(), callbackFor(provider, code, started))
}

func (f *socialFixture) signInGitHub(person *fakeGitHubPerson) (*UserLoginResponse, error) {
	f.t.Helper()
	started := f.start("github")
	code := f.provider.authorize(started.AuthorizeURL, nil, person)
	return f.sso.CallbackOIDC(context.Background(), callbackFor("github", code, started))
}

func (f *socialFixture) session(user *domain.User) string {
	f.t.Helper()
	issued, err := f.sessions.Issue(context.Background(), user, domain.SessionAudienceUser)
	require.NoError(f.t, err)
	return sessionIDOf(f.t, f.sessions, issued.AccessToken)
}

func (f *socialFixture) startConnect(user *domain.User, sessionID, provider string) *SSOOIDCStartResponse {
	f.t.Helper()
	started, err := f.sso.StartConnect(context.Background(), user.ID, sessionID, &SSOOIDCStartRequest{Provider: provider})
	require.NoError(f.t, err)
	return started
}

func (f *socialFixture) connect(user *domain.User, provider string, claims map[string]any) (*IdentityResponse, error) {
	f.t.Helper()
	sessionID := f.session(user)
	started := f.startConnect(user, sessionID, provider)
	code := f.provider.authorize(started.AuthorizeURL, claims, nil)
	return f.sso.FinishConnect(context.Background(), user.ID, sessionID, callbackFor(provider, code, started))
}

func (f *socialFixture) account(id uint) UserPO {
	f.t.Helper()
	var account UserPO
	require.NoError(f.t, f.db.First(&account, id).Error)
	return account
}

func (f *socialFixture) update(id uint, column string, value any) {
	f.t.Helper()
	require.NoError(f.t, f.db.Model(&UserPO{}).Where("id = ?", id).Update(column, value).Error)
}

func TestSocialSignInCreatesAnAccountAndFindsItAgain(t *testing.T) {
	f := newSocialFixture(t, nil)
	long := strings.Repeat("名", 60)
	claims := f.provider.google("google-1", "New.Person@gmail.com")
	claims["name"] = long + "\u202e"

	first, err := f.signIn("google", claims)
	require.NoError(t, err)
	assert.NotEmpty(t, first.AccessToken)
	account := f.account(first.User.ID)
	assert.Equal(t, "new.person@gmail.com", account.Email)
	assert.Equal(t, strings.Repeat("名", 50), account.Nickname, "names are cut between characters")
	assert.True(t, account.PasswordUnusable)
	assert.NotNil(t, account.EmailVerifiedAt)

	// The address may change at the provider; the subject may not.
	again, err := f.signIn("google", f.provider.google("google-1", "renamed@gmail.com"))
	require.NoError(t, err)
	assert.Equal(t, first.User.ID, again.User.ID)
	assert.EqualValues(t, 1, countRows(t, f.db, &UserIdentityPO{}, "last_used_at IS NOT NULL AND link_origin = 'verified_email'"))
}

func TestSignInStateIsBoundToBrowserPurposeAndUse(t *testing.T) {
	f := newSocialFixture(t, nil)
	ctx := context.Background()
	claims := f.provider.google("google-1", "person@gmail.com")
	started := f.start("google")
	code := f.provider.authorize(started.AuthorizeURL, claims, nil)
	valid := callbackFor("google", code, started)
	sessionID := f.session(f.alice)
	connect := f.startConnect(f.alice, sessionID, "google")
	other := f.start("google")

	// Login CSRF: the attacker's own code and state arrive in a victim's browser.
	for name, change := range map[string]func(*SSOOIDCCallbackRequest){
		"wrong browser":  func(r *SSOOIDCCallbackRequest) { r.BrowserToken = other.BrowserToken },
		"no browser":     func(r *SSOOIDCCallbackRequest) { r.BrowserToken = "" },
		"forged state":   func(r *SSOOIDCCallbackRequest) { r.State = "forged" },
		"wrong provider": func(r *SSOOIDCCallbackRequest) { r.Provider = "microsoft" },
		"connect state": func(r *SSOOIDCCallbackRequest) {
			r.State, r.BrowserToken = connect.State, connect.BrowserToken
		},
	} {
		request := *valid
		change(&request)
		_, err := f.sso.CallbackOIDC(ctx, &request)
		require.ErrorIs(t, err, domain.ErrSSOStateInvalid, name)
	}
	assert.Zero(t, f.provider.tokenRequestCount(), "a refused state never spends the code")

	_, err := f.sso.FinishConnect(ctx, f.alice.ID, sessionID, valid)
	require.ErrorIs(t, err, domain.ErrSSOStateInvalid, "a sign-in state cannot connect")
	assert.Zero(t, countRows(t, f.db, &UserIdentityPO{}, "1 = 1"))

	_, err = f.sso.CallbackOIDC(ctx, valid)
	require.NoError(t, err, "refused attempts do not end the real flow")
	_, err = f.sso.CallbackOIDC(ctx, valid)
	require.ErrorIs(t, err, domain.ErrSSOStateInvalid, "replay")

	late := f.start("google")
	f.sso.now = func() time.Time { return time.Now().Add(time.Hour) }
	_, err = f.sso.CallbackOIDC(ctx, callbackFor("google", "code", late))
	require.ErrorIs(t, err, domain.ErrSSOStateInvalid, "expired")
}

func TestIDTokenRulesPerProvider(t *testing.T) {
	const otherTenant = "99999999-2222-3333-4444-555555555555"
	cases := map[string]struct {
		provider  string
		tenant    string
		keyIssuer func(base string) string
		claims    func(p *fakeProvider) map[string]any
		accepted  bool
	}{
		"google wrong issuer": {provider: "google", claims: func(p *fakeProvider) map[string]any {
			c := p.google("s", "a@gmail.com")
			c["iss"] = "https://evil.example.com"
			return c
		}},
		"google wrong audience": {provider: "google", claims: func(p *fakeProvider) map[string]any {
			c := p.google("s", "a@gmail.com")
			c["aud"] = "someone-else"
			return c
		}},
		"google wrong nonce": {provider: "google", claims: func(p *fakeProvider) map[string]any {
			c := p.google("s", "a@gmail.com")
			c["nonce"] = "replayed"
			return c
		}},
		"google expired": {provider: "google", claims: func(p *fakeProvider) map[string]any {
			c := p.google("s", "a@gmail.com")
			c["exp"] = time.Now().Add(-time.Hour).Unix()
			return c
		}},
		"microsoft any tenant": {provider: "microsoft", accepted: true, claims: func(p *fakeProvider) map[string]any {
			return p.microsoft(fakeTenantID, "a@corp.example")
		}},
		"microsoft issuer of another tenant": {provider: "microsoft", claims: func(p *fakeProvider) map[string]any {
			c := p.microsoft(fakeTenantID, "a@corp.example")
			c["iss"] = p.server.URL + "/" + otherTenant + "/v2.0"
			return c
		}},
		"microsoft literal template issuer": {provider: "microsoft", claims: func(p *fakeProvider) map[string]any {
			return p.microsoft("{tenantid}", "a@corp.example")
		}},
		"microsoft no tenant": {provider: "microsoft", claims: func(p *fakeProvider) map[string]any {
			c := p.microsoft(fakeTenantID, "a@corp.example")
			delete(c, "tid")
			return c
		}},
		"microsoft no object ID": {provider: "microsoft", claims: func(p *fakeProvider) map[string]any {
			c := p.microsoft(fakeTenantID, "a@corp.example")
			delete(c, "oid")
			return c
		}},
		"microsoft single tenant": {provider: "microsoft", tenant: fakeTenantID, accepted: true, claims: func(p *fakeProvider) map[string]any {
			return p.microsoft(fakeTenantID, "a@corp.example")
		}},
		"microsoft other tenant for a single-tenant app": {provider: "microsoft", tenant: fakeTenantID, claims: func(p *fakeProvider) map[string]any {
			return p.microsoft(otherTenant, "a@corp.example")
		}},
		"microsoft personal account for organizations": {provider: "microsoft", tenant: "organizations", claims: func(p *fakeProvider) map[string]any {
			return p.microsoft(config.MicrosoftConsumerTenantID, "a@outlook.example")
		}},
		"microsoft work account for consumers": {provider: "microsoft", tenant: "consumers", claims: func(p *fakeProvider) map[string]any {
			return p.microsoft(fakeTenantID, "a@corp.example")
		}},
		"microsoft key of another tenant": {
			provider:  "microsoft",
			keyIssuer: func(base string) string { return base + "/" + otherTenant + "/v2.0" },
			claims: func(p *fakeProvider) map[string]any {
				return p.microsoft(fakeTenantID, "a@corp.example")
			},
		},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			p := newFakeProvider(t)
			if test.keyIssuer != nil {
				p.keyIssuer = test.keyIssuer(p.server.URL)
			}
			social := p.config()
			social.MicrosoftTenant = test.tenant
			cfg := &config.Config{Authentication: config.AuthenticationConfig{Social: social}}
			sso := NewSSOService(newMemorySSORepo(newMockUserRepo()), newMockUserRepo(), &stubMFASessionAuthority{},
				nil, NewOIDCClient(cfg), nil, nil, cfg)
			started, err := sso.StartOIDC(context.Background(), &SSOOIDCStartRequest{Provider: test.provider})
			require.NoError(t, err)
			code := p.authorize(started.AuthorizeURL, test.claims(p), nil)
			_, identity, err := sso.finish(context.Background(), callbackFor(test.provider, code, started),
				ssoPurposeSignIn, 0, "", time.Now())
			if !test.accepted {
				require.ErrorIs(t, err, domain.ErrSSOExchangeFailed)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, fakeTenantID+":"+fakeObjectID, identity.Subject)
			assert.False(t, identity.EmailVerified)
		})
	}
}

// The "nOAuth" takeover: an administrator of any tenant writes a victim's address into a token.
func TestMicrosoftNeverReachesAnExistingAccountByEmail(t *testing.T) {
	for name, proven := range map[string]bool{"proven address": true, "unproven address": false} {
		t.Run(name, func(t *testing.T) {
			f := newSocialFixture(t, nil)
			if proven {
				f.update(f.alice.ID, "email_verified_at", time.Now())
			}
			before := f.account(f.alice.ID)
			sessionID := f.session(f.alice)
			claims := f.provider.microsoft(fakeTenantID, strings.ToUpper(f.alice.Email))

			_, err := f.signIn("microsoft", claims)
			require.ErrorIs(t, err, domain.ErrSSOLinkRequired)
			assert.NotContains(t, err.Error(), f.alice.Email)
			after := f.account(f.alice.ID)
			assert.Equal(t, before.Password, after.Password)
			assert.Equal(t, before.EmailVerifiedAt == nil, after.EmailVerifiedAt == nil)
			assert.Zero(t, countRows(t, f.db, &UserIdentityPO{}, "1 = 1"))
			assert.EqualValues(t, 1, countRows(t, f.db, &AuthenticationSessionPO{}, "id = ? AND revoked_at IS NULL", sessionID))

			// The owner signs in the usual way and connects the same identity.
			_, err = f.connect(f.alice, "microsoft", claims)
			require.NoError(t, err)
			response, err := f.signIn("microsoft", claims)
			require.NoError(t, err)
			assert.Equal(t, f.alice.ID, response.User.ID)
		})
	}
}

func TestMicrosoftAccountNeverCountsItsAddressAsProven(t *testing.T) {
	f := newSocialFixture(t, nil)
	created, err := f.signIn("microsoft", f.provider.microsoft(fakeTenantID, "victim@gmail.com"))
	require.NoError(t, err)
	assert.Nil(t, f.account(created.User.ID).EmailVerifiedAt)

	// The holder of the address arrives later with a provider that vouches for it.
	owner, err := f.signIn("google", f.provider.google("owner", "victim@gmail.com"))
	require.NoError(t, err)
	assert.Equal(t, created.User.ID, owner.User.ID)
	assert.Zero(t, countRows(t, f.db, &UserIdentityPO{}, "provider_slug = 'microsoft'"), "the squatter is locked out")
	_, err = f.sessions.Authenticate(context.Background(), created.AccessToken)
	require.Error(t, err)
}

func TestGenericProviderCanBeDeniedEmailLinking(t *testing.T) {
	f := newSocialFixture(t, func(cfg *config.Config) {
		cfg.Authentication.SSOOIDCProviders = []config.SSOOIDCProviderConfig{{
			Slug: "corp", Name: "Corp", Enabled: true, Issuer: cfg.Authentication.Social.Google.Authority,
			ClientID: fakeClientID, ClientSecret: fakeClientSecret, RedirectURI: fakeRedirectURI, DisableEmailLinking: true,
		}}
	})
	_, err := f.signIn("corp", f.provider.google("corp-1", f.alice.Email))
	require.ErrorIs(t, err, domain.ErrSSOLinkRequired)
}

func TestGoogleLinksOnlyAddressesItIsAuthoritativeFor(t *testing.T) {
	f := newSocialFixture(t, nil)
	f.update(f.alice.ID, "email_verified_at", time.Now())
	claims := f.provider.google("google-1", f.alice.Email)
	_, err := f.signIn("google", claims)
	require.ErrorIs(t, err, domain.ErrSSOLinkRequired, "a third-party address may have changed hands")

	claims["hd"] = "example.com"
	response, err := f.signIn("google", claims)
	require.NoError(t, err)
	assert.Equal(t, f.alice.ID, response.User.ID)
	assert.False(t, f.account(f.alice.ID).PasswordUnusable, "a proven account keeps its password")
}

func TestGitHubUsesOnlyThePrimaryVerifiedAddress(t *testing.T) {
	f := newSocialFixture(t, nil)
	f.update(f.alice.ID, "email_verified_at", time.Now())
	for name, test := range map[string]struct {
		emails []map[string]any
		err    error
	}{
		"unverified primary":  {[]map[string]any{githubAddress(f.alice.Email, true, false)}, domain.ErrSSOEmailRequired},
		"verified but second": {[]map[string]any{githubAddress(f.alice.Email, false, true)}, domain.ErrSSOEmailRequired},
		"withheld":            {nil, domain.ErrSSOEmailRequired},
		"empty":               {[]map[string]any{}, domain.ErrSSOEmailRequired},
	} {
		_, err := f.signInGitHub(githubPerson(7, "octo", test.emails...))
		require.ErrorIs(t, err, test.err, name)
	}
	assert.Zero(t, countRows(t, f.db, &UserIdentityPO{}, "1 = 1"))

	response, err := f.signInGitHub(githubPerson(7, "octo",
		githubAddress("other@example.com", false, true), githubAddress(strings.ToUpper(f.alice.Email), true, true)))
	require.NoError(t, err)
	assert.Equal(t, f.alice.ID, response.User.ID)

	// The numeric ID is the subject: a renamed login still signs in, and without any address.
	renamed, err := f.signInGitHub(githubPerson(7, "renamed"))
	require.NoError(t, err)
	assert.Equal(t, f.alice.ID, renamed.User.ID)
	// Whoever takes over the old login is someone else.
	_, err = f.signInGitHub(githubPerson(8, "octo"))
	require.ErrorIs(t, err, domain.ErrSSOEmailRequired)

	list, err := f.sso.ListIdentities(context.Background(), f.alice.ID)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, "octo", list[0].Label)
	assert.Equal(t, "GitHub", list[0].ProviderName)
	assert.True(t, list[0].Available)
	assert.NotNil(t, list[0].LastUsedAt)
}

func TestSocialSignInDiscardsCredentialsOfAPreRegisteredAccount(t *testing.T) {
	f := newSocialFixture(t, nil)
	squatted := &domain.User{Username: "squatter", Email: "victim@gmail.com", Password: "attacker-hash", Status: 1}
	require.NoError(t, f.sessions.repo.Create(context.Background(), squatted))
	sessionID := f.session(squatted)
	inFlight := f.startConnect(squatted, sessionID, "github")

	response, err := f.signIn("google", f.provider.google("victim", "victim@gmail.com"))
	require.NoError(t, err)
	assert.Equal(t, squatted.ID, response.User.ID)
	account := f.account(squatted.ID)
	assert.NotEqual(t, "attacker-hash", account.Password)
	assert.True(t, account.PasswordUnusable)
	assert.EqualValues(t, 1, countRows(t, f.db, &AuthenticationSessionPO{}, "id = ? AND revoked_at IS NOT NULL", sessionID))

	// The squatter's open connect flow must not add an identity afterwards.
	code := f.provider.authorize(inFlight.AuthorizeURL, nil, githubPerson(66, "squatter"))
	_, err = f.sso.FinishConnect(context.Background(), squatted.ID, sessionID, callbackFor("github", code, inFlight))
	require.ErrorIs(t, err, domain.ErrSSOStateInvalid)
	assert.EqualValues(t, 1, countRows(t, f.db, &UserIdentityPO{}, "user_id = ?", squatted.ID))
}

func TestDisabledAccountCannotUseOrGainAnIdentity(t *testing.T) {
	f := newSocialFixture(t, nil)
	claims := f.provider.google("google-1", "person@gmail.com")
	created, err := f.signIn("google", claims)
	require.NoError(t, err)
	f.update(created.User.ID, "status", 0)
	_, err = f.signIn("google", claims)
	require.ErrorIs(t, err, domain.ErrAccountDisabled)

	_, err = f.signIn("google", f.provider.google("google-2", "person@gmail.com"))
	require.ErrorIs(t, err, domain.ErrAccountDisabled)
	assert.EqualValues(t, 1, countRows(t, f.db, &UserIdentityPO{}, "1 = 1"))
}

func TestSocialSignInStillAsksForTOTP(t *testing.T) {
	f := newSocialFixture(t, nil)
	claims := f.provider.google("google-1", "person@gmail.com")
	created, err := f.signIn("google", claims)
	require.NoError(t, err)
	enrolled := time.Now()
	require.NoError(t, f.db.Create(&UserMFAMethodPO{
		UserID: created.User.ID, Method: "totp", SecretCiphertext: "ciphertext", Enabled: true, EnrolledAt: &enrolled,
	}).Error)
	sessions := countRows(t, f.db, &AuthenticationSessionPO{}, "1 = 1")
	response, err := f.signIn("google", claims)
	require.NoError(t, err)
	assert.True(t, response.MFARequired)
	assert.Empty(t, response.AccessToken)
	assert.NotEmpty(t, response.ChallengeToken)
	assert.Equal(t, sessions, countRows(t, f.db, &AuthenticationSessionPO{}, "1 = 1"))
}

func TestConcurrentFirstSignInsCreateOneAccount(t *testing.T) {
	f := newSocialFixture(t, nil)
	const flows = 6
	requests := make([]*SSOOIDCCallbackRequest, flows)
	for index := range requests {
		started := f.start("google")
		code := f.provider.authorize(started.AuthorizeURL, f.provider.google("google-1", "person@gmail.com"), nil)
		requests[index] = callbackFor("google", code, started)
	}
	errs := make([]error, flows)
	var wait sync.WaitGroup
	for index, request := range requests {
		wait.Go(func() { _, errs[index] = f.sso.CallbackOIDC(context.Background(), request) })
	}
	wait.Wait()
	for _, err := range errs {
		require.NoError(t, err)
	}
	assert.EqualValues(t, 1, countRows(t, f.db, &UserIdentityPO{}, "1 = 1"))
	assert.EqualValues(t, 1, countRows(t, f.db, &UserPO{}, "email = ?", "person@gmail.com"))

	// One state, many callbacks: exactly one wins.
	started := f.start("google")
	code := f.provider.authorize(started.AuthorizeURL, f.provider.google("google-1", "person@gmail.com"), nil)
	for index := range errs {
		wait.Go(func() {
			_, errs[index] = f.sso.CallbackOIDC(context.Background(), callbackFor("google", code, started))
		})
	}
	wait.Wait()
	succeeded := 0
	for _, err := range errs {
		if err == nil {
			succeeded++
		} else {
			require.ErrorIs(t, err, domain.ErrSSOStateInvalid)
		}
	}
	assert.Equal(t, 1, succeeded)
}

func TestConnectIsBoundToAccountSessionAndBrowser(t *testing.T) {
	f := newSocialFixture(t, nil)
	ctx := context.Background()
	aliceSession, bobSession := f.session(f.alice), f.session(f.bob)
	started := f.startConnect(f.alice, aliceSession, "google")
	assert.Contains(t, started.AuthorizeURL, "prompt=select_account")
	code := f.provider.authorize(started.AuthorizeURL, f.provider.google("google-1", "elsewhere@gmail.com"), nil)
	valid := callbackFor("google", code, started)
	wrongBrowser := *valid
	wrongBrowser.BrowserToken = f.start("google").BrowserToken

	for name, attempt := range map[string]struct {
		userID    uint
		sessionID string
		request   *SSOOIDCCallbackRequest
	}{
		"other account":              {f.bob.ID, bobSession, valid},
		"other session":              {f.alice.ID, f.session(f.alice), valid},
		"other browser":              {f.alice.ID, aliceSession, &wrongBrowser},
		"other account, own session": {f.bob.ID, aliceSession, valid},
	} {
		_, err := f.sso.FinishConnect(ctx, attempt.userID, attempt.sessionID, attempt.request)
		require.ErrorIs(t, err, domain.ErrSSOStateInvalid, name)
	}
	_, err := f.sso.CallbackOIDC(ctx, valid)
	require.ErrorIs(t, err, domain.ErrSSOStateInvalid, "a connect state cannot sign in")

	connected, err := f.sso.FinishConnect(ctx, f.alice.ID, aliceSession, valid)
	require.NoError(t, err)
	assert.Equal(t, "e***@gmail.com", connected.Label)
	assert.Equal(t, f.alice.Email, f.account(f.alice.ID).Email, "connecting does not change the account's address")
	assert.Nil(t, f.account(f.alice.ID).EmailVerifiedAt)
	assert.EqualValues(t, 1, countRows(t, f.db, &UserIdentityPO{}, "user_id = ? AND link_origin = 'connected'", f.alice.ID))
}

func TestConnectNeedsAnActiveSessionAtCompletion(t *testing.T) {
	f := newSocialFixture(t, nil)
	sessionID := f.session(f.alice)
	started := f.startConnect(f.alice, sessionID, "google")
	code := f.provider.authorize(started.AuthorizeURL, f.provider.google("google-1", "x@gmail.com"), nil)
	require.NoError(t, f.db.Model(&AuthenticationSessionPO{}).Where("id = ?", sessionID).Update("revoked_at", time.Now()).Error)
	_, err := f.sso.FinishConnect(context.Background(), f.alice.ID, sessionID, callbackFor("google", code, started))
	require.Error(t, err)
	assert.Zero(t, countRows(t, f.db, &UserIdentityPO{}, "1 = 1"))
}

func TestConnectRefusesIdentitiesOfOthersAndASecondOfTheSameProvider(t *testing.T) {
	f := newSocialFixture(t, nil)
	mine := f.provider.google("google-1", "a@gmail.com")
	first, err := f.connect(f.alice, "google", mine)
	require.NoError(t, err)

	again, err := f.connect(f.alice, "google", mine)
	require.NoError(t, err, "connecting twice changes nothing")
	assert.Equal(t, first.ID, again.ID)

	_, err = f.connect(f.bob, "google", mine)
	require.ErrorIs(t, err, domain.ErrIdentityAlreadyLinked)
	_, err = f.connect(f.alice, "google", f.provider.google("google-2", "b@gmail.com"))
	require.ErrorIs(t, err, domain.ErrIdentityProviderConnected)
	assert.EqualValues(t, 1, countRows(t, f.db, &UserIdentityPO{}, "1 = 1"))

	// Two accounts racing for one identity.
	errs := make([]error, 2)
	var wait sync.WaitGroup
	for index, account := range []*domain.User{f.alice, f.bob} {
		sessionID := f.session(account)
		started := f.startConnect(account, sessionID, "microsoft")
		code := f.provider.authorize(started.AuthorizeURL, f.provider.microsoft(fakeTenantID, "c@corp.example"), nil)
		wait.Go(func() {
			_, errs[index] = f.sso.FinishConnect(context.Background(), account.ID, sessionID, callbackFor("microsoft", code, started))
		})
	}
	wait.Wait()
	assert.True(t, (errs[0] == nil) != (errs[1] == nil), "%v", errs)
	require.ErrorIs(t, errors.Join(errs...), domain.ErrIdentityAlreadyLinked)
}

func TestDisconnectKeepsAWayIn(t *testing.T) {
	cases := map[string]struct {
		config  func(*config.Config)
		prepare func(*testing.T, *socialFixture, *domain.User)
		allowed bool
	}{
		"nothing else":        {},
		"password":            {allowed: true, prepare: func(_ *testing.T, f *socialFixture, user *domain.User) { f.update(user.ID, "password_unusable", false) }},
		"mail, proven":        {allowed: true, prepare: func(_ *testing.T, f *socialFixture, _ *domain.User) { f.mailer.configured = true }},
		"proven without mail": {},
		"mail, unproven": {prepare: func(_ *testing.T, f *socialFixture, user *domain.User) {
			f.mailer.configured = true
			f.update(user.ID, "email_verified_at", nil)
		}},
		"another identity": {allowed: true, prepare: func(t *testing.T, f *socialFixture, user *domain.User) {
			_, err := f.connect(user, "microsoft", f.provider.microsoft(fakeTenantID, "x@corp.example"))
			require.NoError(t, err)
		}},
		"identity of a provider that is off": {prepare: func(t *testing.T, f *socialFixture, user *domain.User) {
			require.NoError(t, f.db.Create(&UserIdentityPO{
				UserID: user.ID, ProviderSlug: "gone", Subject: "s", LinkOrigin: identityOriginConnected,
			}).Error)
		}},
		"passkey": {
			allowed: true,
			config:  func(cfg *config.Config) { cfg.Authentication.Passkey.RPID = "example.test" },
			prepare: addTestPasskey,
		},
		"passkey while passkeys are off": {prepare: addTestPasskey},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			f := newSocialFixture(t, test.config)
			created, err := f.signIn("google", f.provider.google("google-1", "person@gmail.com"))
			require.NoError(t, err)
			list, err := f.sso.ListIdentities(context.Background(), created.User.ID)
			require.NoError(t, err)
			require.Len(t, list, 1)
			if test.prepare != nil {
				test.prepare(t, f, created.User)
			}
			err = f.sso.Disconnect(context.Background(), created.User.ID, list[0].ID)
			left := countRows(t, f.db, &UserIdentityPO{}, "id = ?", list[0].ID)
			if test.allowed {
				require.NoError(t, err)
				assert.Zero(t, left)
				return
			}
			require.ErrorIs(t, err, domain.ErrLastSignInMethod)
			assert.EqualValues(t, 1, left)
		})
	}
}

func addTestPasskey(t *testing.T, f *socialFixture, user *domain.User) {
	t.Helper()
	require.NoError(t, f.db.Create(&PasskeyCredentialPO{
		UserID: user.ID, CredentialID: []byte("credential"), PublicKey: []byte("key"), Name: "Key",
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}).Error)
}

func TestTwoDisconnectsAtOnceLeaveOneIdentity(t *testing.T) {
	f := newSocialFixture(t, nil)
	created, err := f.signIn("google", f.provider.google("google-1", "person@gmail.com"))
	require.NoError(t, err)
	_, err = f.connect(created.User, "microsoft", f.provider.microsoft(fakeTenantID, "x@corp.example"))
	require.NoError(t, err)
	list, err := f.sso.ListIdentities(context.Background(), created.User.ID)
	require.NoError(t, err)
	require.Len(t, list, 2)

	errs := make([]error, 2)
	var wait sync.WaitGroup
	for index := range list {
		wait.Go(func() { errs[index] = f.sso.Disconnect(context.Background(), created.User.ID, list[index].ID) })
	}
	wait.Wait()
	assert.True(t, (errs[0] == nil) != (errs[1] == nil), "%v", errs)
	require.ErrorIs(t, errors.Join(errs...), domain.ErrLastSignInMethod)
	assert.EqualValues(t, 1, countRows(t, f.db, &UserIdentityPO{}, "1 = 1"))
}

func TestDisconnectHidesForeignIdentities(t *testing.T) {
	f := newSocialFixture(t, nil)
	connected, err := f.connect(f.alice, "google", f.provider.google("google-1", "a@gmail.com"))
	require.NoError(t, err)
	require.ErrorIs(t, f.sso.Disconnect(context.Background(), f.bob.ID, connected.ID), domain.ErrNotFound)
	require.ErrorIs(t, f.sso.Disconnect(context.Background(), f.bob.ID, 999), domain.ErrNotFound)
	list, err := f.sso.ListIdentities(context.Background(), f.bob.ID)
	require.NoError(t, err)
	assert.Empty(t, list)
}

func TestLastPasskeyFollowsTheSameRule(t *testing.T) {
	f := newPasskeyFixture(t)
	passkey, _ := f.register(f.alice)
	require.NoError(t, f.db.Model(&UserPO{}).Where("id = ?", f.alice.ID).Update("password_unusable", true).Error)
	require.ErrorIs(t, f.passkeys.Delete(context.Background(), f.alice.ID, passkey.ID), domain.ErrLastSignInMethod)
	assert.EqualValues(t, 1, f.count(&PasskeyCredentialPO{}, "user_id = ?", f.alice.ID))
	require.NoError(t, f.repo.UpdatePasswordAndRevokeSessions(context.Background(), f.alice.ID, "hash", f.now))
	require.NoError(t, f.passkeys.Delete(context.Background(), f.alice.ID, passkey.ID))
}

func TestPasswordResetRemovesIdentitiesTheAddressDoesNotProve(t *testing.T) {
	f := newSocialFixture(t, nil)
	created, err := f.signIn("google", f.provider.google("google-1", "person@gmail.com"))
	require.NoError(t, err)
	_, err = f.connect(created.User, "microsoft", f.provider.microsoft(fakeTenantID, "x@corp.example"))
	require.NoError(t, err)
	now := time.Now()
	require.NoError(t, f.db.Create(&PasswordResetTokenPO{
		UserID: created.User.ID, TokenHash: "reset", ExpiresAt: now.Add(time.Hour),
	}).Error)
	require.NoError(t, f.sessions.repo.ResetPasswordWithToken(context.Background(), "reset", "new-hash", now))
	assert.EqualValues(t, 1, countRows(t, f.db, &UserIdentityPO{}, "provider_slug = 'google'"))
	assert.Zero(t, countRows(t, f.db, &UserIdentityPO{}, "provider_slug = 'microsoft'"))
	assert.False(t, f.account(created.User.ID).PasswordUnusable)
}

func TestDeletingAnAccountFreesItsIdentities(t *testing.T) {
	f := newSocialFixture(t, nil)
	claims := f.provider.google("google-1", "a@gmail.com")
	_, err := f.connect(f.alice, "google", claims)
	require.NoError(t, err)
	f.startConnect(f.alice, f.session(f.alice), "github")
	require.NoError(t, f.sessions.repo.DeleteAccount(context.Background(), f.alice.ID,
		func(context.Context) error { return nil }))
	assert.Zero(t, countRows(t, f.db, &UserIdentityPO{}, "1 = 1"))
	assert.Zero(t, countRows(t, f.db, &SSOOIDCStatePO{}, "user_id = ?", f.alice.ID))
	_, err = f.connect(f.bob, "google", claims)
	require.NoError(t, err)
}

func TestExpiredFlowsArePrunedInBatches(t *testing.T) {
	f := newSocialFixture(t, nil)
	for range 3 {
		f.start("google")
	}
	f.sessions.now = func() time.Time { return time.Now().Add(time.Hour) }
	_, err := f.sessions.PruneAuthenticationSessions(context.Background(), 2)
	require.NoError(t, err)
	assert.EqualValues(t, 1, countRows(t, f.db, &SSOOIDCStatePO{}, "1 = 1"))
}

func TestProviderFailuresAreRefusedWithoutLeaking(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	leaked := false
	status := func(code int, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(code)
			_, _ = w.Write([]byte(body))
		}
	}
	redirect := func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
	}
	cases := map[string]struct {
		provider, path string
		handler        http.HandlerFunc
	}{
		"token error":              {"google", "/token", status(http.StatusBadGateway, "secret-detail")},
		"token not JSON":           {"google", "/token", status(http.StatusOK, "secret-detail")},
		"token without ID token":   {"google", "/token", status(http.StatusOK, `{"access_token":"secret-detail"}`)},
		"token redirect":           {"google", "/token", redirect},
		"keys unavailable":         {"microsoft", "/keys", status(http.StatusServiceUnavailable, "")},
		"keys too large":           {"google", "/keys", status(http.StatusOK, `{"keys":"`+strings.Repeat("a", oidcMaxResponseBytes)+`"}`)},
		"github token redirect":    {"github", "/login/oauth/access_token", redirect},
		"github error with 200":    {"github", "/login/oauth/access_token", status(http.StatusOK, `{"error":"incorrect_client_credentials","error_description":"secret-detail"}`)},
		"github user redirect":     {"github", "/api/user", redirect},
		"github user without ID":   {"github", "/api/user", status(http.StatusOK, `{"login":"octo"}`)},
		"github emails down":       {"github", "/api/user/emails", status(http.StatusInternalServerError, "secret-detail")},
		"github emails not a list": {"github", "/api/user/emails", status(http.StatusOK, `{"email":"secret-detail"}`)},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			p := newFakeProvider(t)
			p.respond(test.path, test.handler)
			p.respond("/elsewhere", func(http.ResponseWriter, *http.Request) { leaked = true })
			cfg := &config.Config{Authentication: config.AuthenticationConfig{Social: p.config()}}
			repo := newMemorySSORepo(newMockUserRepo())
			sso := NewSSOService(repo, repo.users, &stubMFASessionAuthority{}, nil, NewOIDCClient(cfg), nil, nil, cfg)
			started, err := sso.StartOIDC(context.Background(), &SSOOIDCStartRequest{Provider: test.provider})
			require.NoError(t, err)
			claims, person := p.google("s", "a@gmail.com"), (*fakeGitHubPerson)(nil)
			switch test.provider {
			case "github":
				person = githubPerson(7, "octo", githubAddress("a@example.com", true, true))
			case "microsoft":
				claims = p.microsoft(fakeTenantID, "a@corp.example")
			}
			code := p.authorize(started.AuthorizeURL, claims, person)
			_, err = sso.CallbackOIDC(context.Background(), callbackFor(test.provider, code, started))
			require.ErrorIs(t, err, domain.ErrSSOExchangeFailed)
			assert.Empty(t, repo.identities)
			for _, secret := range []string{code, started.State, started.BrowserToken} {
				assert.NotContains(t, logs.String(), secret)
			}
		})
	}
	assert.False(t, leaked, "a redirect must not carry the secret, code, or token elsewhere")
	for _, secret := range []string{"secret-detail", fakeClientSecret, fakeAccessToken, "a@example.com"} {
		assert.NotContains(t, logs.String(), secret)
	}
}

func TestSocialMigrationReadsExistingAccountsSafely(t *testing.T) {
	db := openSSOLinkDatabase(t)
	migration := migrations.All()["2026_12_28_010000_add_social_identity_columns"]
	proven := time.Now()
	linked := seedAccountWithCredentials(t, db, "linked", &proven)
	unproven := seedAccountWithCredentials(t, db, "unproven", nil)
	reset := seedAccountWithCredentials(t, db, "reset", &proven)
	plain := seedAccountWithCredentials(t, db, "plain", nil)
	require.NoError(t, migration.Down(db))
	for _, account := range []UserPO{linked, unproven, reset} {
		require.NoError(t, db.Exec(`INSERT INTO user_identities (user_id, provider_slug, subject, email, created_at, updated_at)
			VALUES (?, 'corp', ?, ?, now(), now())`, account.ID, account.Username, account.Email).Error)
	}
	require.NoError(t, db.Exec("UPDATE password_reset_tokens SET used_at = now() WHERE user_id = ?", reset.ID).Error)
	require.NoError(t, migration.Up(db))

	for id, unusable := range map[uint]bool{linked.ID: true, unproven.ID: true, reset.ID: false, plain.ID: false} {
		var account UserPO
		require.NoError(t, db.First(&account, id).Error)
		assert.Equal(t, unusable, account.PasswordUnusable, account.Username)
	}
	assert.EqualValues(t, 2, countRows(t, db, &UserIdentityPO{}, "link_origin = 'verified_email'"))
	assert.EqualValues(t, 1, countRows(t, db, &UserIdentityPO{}, "link_origin = 'unproven' AND user_id = ?", unproven.ID))
}
