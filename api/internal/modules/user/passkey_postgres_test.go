package user

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/fastagi/fastbuild/api/internal/capabilities/crypto"
	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
	testplatform "github.com/fastagi/fastbuild/api/internal/infra/testing"
)

const passkeyTestOrigin = "https://app.example.test"

type passkeyFixture struct {
	t        *testing.T
	db       *gorm.DB
	repo     *repository
	sessions *SessionService
	passkeys *PasskeyService
	device   *testplatform.VirtualAuthenticator
	alice    *domain.User
	bob      *domain.User
	now      time.Time
}

func newPasskeyFixture(t *testing.T) *passkeyFixture {
	t.Helper()
	sessions, db, alice, bob := accountSessionFixture(t)
	fixture := &passkeyFixture{
		t: t, db: db, repo: sessions.repo, sessions: sessions, alice: alice, bob: bob,
		device: testplatform.NewVirtualAuthenticator(passkeyTestOrigin),
		now:    time.Now().UTC().Truncate(time.Second),
	}
	sessions.now = func() time.Time { return fixture.now }
	cfg := &config.Config{
		Authentication: config.AuthenticationConfig{Passkey: config.PasskeyConfig{
			RPID: "example.test", RPName: "Example", Origins: []string{passkeyTestOrigin},
			ChallengeTTL: 5 * time.Minute, MaxPerUser: 3,
		}},
	}
	passkeys, err := NewPasskeyService(sessions.repo, sessions, NewAccountAccess(sessions.repo, nil, cfg), cfg)
	require.NoError(t, err)
	fixture.passkeys = passkeys
	return fixture
}

func (f *passkeyFixture) session(user *domain.User) string {
	f.t.Helper()
	issued, err := f.sessions.Issue(context.Background(), user, domain.SessionAudienceUser)
	require.NoError(f.t, err)
	return sessionIDOf(f.t, f.sessions, issued.AccessToken)
}

func (f *passkeyFixture) registrationRequest(user *domain.User, sessionID string) *PasskeyRegistrationRequest {
	f.t.Helper()
	options, err := f.passkeys.BeginRegistration(context.Background(), user.ID, sessionID)
	require.NoError(f.t, err)
	return &PasskeyRegistrationRequest{
		ChallengeToken: options.ChallengeToken,
		Credential:     f.device.Register(f.t, encodeJSON(f.t, options.PublicKey)),
	}
}

func (f *passkeyFixture) register(user *domain.User) (*PasskeyResponse, *testplatform.VirtualCredential) {
	f.t.Helper()
	sessionID := f.session(user)
	passkey, err := f.passkeys.FinishRegistration(
		context.Background(), user.ID, sessionID, f.registrationRequest(user, sessionID))
	require.NoError(f.t, err)
	return passkey, f.device.Credentials[len(f.device.Credentials)-1]
}

func (f *passkeyFixture) signInRequest(credential *testplatform.VirtualCredential) *PasskeyAssertionRequest {
	f.t.Helper()
	options, err := f.passkeys.BeginSignIn(context.Background())
	require.NoError(f.t, err)
	return &PasskeyAssertionRequest{
		ChallengeToken: options.ChallengeToken,
		Credential:     f.device.Assert(f.t, encodeJSON(f.t, options.PublicKey), credential),
	}
}

func (f *passkeyFixture) signIn(credential *testplatform.VirtualCredential) (*UserLoginResponse, error) {
	f.t.Helper()
	return f.passkeys.SignIn(context.Background(), f.signInRequest(credential))
}

func (f *passkeyFixture) confirmRequest(
	user *domain.User,
	sessionID string,
	credential *testplatform.VirtualCredential,
) *PasskeyAssertionRequest {
	f.t.Helper()
	options, err := f.passkeys.BeginConfirmation(context.Background(), user.ID, sessionID)
	require.NoError(f.t, err)
	return &PasskeyAssertionRequest{
		ChallengeToken: options.ChallengeToken,
		Credential:     f.device.Assert(f.t, encodeJSON(f.t, options.PublicKey), credential),
	}
}

func (f *passkeyFixture) count(model any, query string, args ...any) int64 {
	f.t.Helper()
	return countRows(f.t, f.db, model, query, args...)
}

func encodeJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()
	encoded, err := json.Marshal(value)
	require.NoError(t, err)
	return encoded
}

func TestPasskeyRegistrationOptionsFollowPolicy(t *testing.T) {
	f := newPasskeyFixture(t)
	_, credential := f.register(f.alice)
	sessionID := f.session(f.alice)
	options, err := f.passkeys.BeginRegistration(context.Background(), f.alice.ID, sessionID)
	require.NoError(t, err)

	publicKey := options.PublicKey
	assert.Equal(t, protocol.ResidentKeyRequirementRequired, publicKey.AuthenticatorSelection.ResidentKey)
	assert.Equal(t, protocol.VerificationRequired, publicKey.AuthenticatorSelection.UserVerification)
	assert.Equal(t, "example.test", publicKey.RelyingParty.ID)
	require.Len(t, publicKey.CredentialExcludeList, 1)
	assert.Equal(t, credential.ID, []byte(publicKey.CredentialExcludeList[0].CredentialID))

	// The handle is stable, random, and says nothing about the account.
	assert.Len(t, credential.UserHandle, passkeyUserHandleBytes)
	assert.NotContains(t, string(credential.UserHandle), f.alice.Email)
	stored, err := f.repo.findPasskeyUserHandle(context.Background(), f.alice.ID)
	require.NoError(t, err)
	assert.Equal(t, credential.UserHandle, stored)
	_, other := f.register(f.bob)
	assert.NotEqual(t, credential.UserHandle, other.UserHandle)

	// Only the hash of the challenge token is stored.
	assert.Zero(t, f.count(&PasskeyChallengePO{}, "token_hash = ? OR id = ?", options.ChallengeToken, options.ChallengeToken))
	assert.EqualValues(t, 1, f.count(&PasskeyChallengePO{}, "token_hash = ?", crypto.SHA256Hex(options.ChallengeToken)))
}

func TestPasskeySignInIssuesBothSessionKinds(t *testing.T) {
	f := newPasskeyFixture(t)
	passkey, credential := f.register(f.alice)
	assert.Equal(t, defaultPasskeyName, passkey.Name)
	assert.Nil(t, passkey.LastUsedAt)

	browser, err := f.signIn(credential)
	require.NoError(t, err)
	assert.Equal(t, f.alice.ID, browser.User.ID)
	identity, err := f.sessions.Authenticate(context.Background(), browser.AccessToken)
	require.NoError(t, err)
	assert.Equal(t, f.alice.ID, identity.UserID)

	native, err := f.passkeys.NativeSignIn(context.Background(), f.signInRequest(credential))
	require.NoError(t, err)
	_, _, err = f.sessions.RotateNative(context.Background(), native.RefreshToken)
	require.NoError(t, err)

	list, err := f.passkeys.List(context.Background(), f.alice.ID)
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.NotNil(t, list[0].LastUsedAt)
	assert.EqualValues(t, 1, f.count(&PasskeyCredentialPO{}, "sign_count = 2"))
}

func TestPasskeyRegistrationRejectsBadProofs(t *testing.T) {
	cases := map[string]func(*testplatform.VirtualAuthenticator){
		"wrong origin":              func(a *testplatform.VirtualAuthenticator) { a.Origin = "https://evil.test" },
		"sibling subdomain":         func(a *testplatform.VirtualAuthenticator) { a.Origin = "https://other.example.test" },
		"plain http":                func(a *testplatform.VirtualAuthenticator) { a.Origin = "http://app.example.test" },
		"wrong RP ID":               func(a *testplatform.VirtualAuthenticator) { a.RPID = "evil.test" },
		"missing user verification": func(a *testplatform.VirtualAuthenticator) { a.SkipUserVerification = true },
	}
	f := newPasskeyFixture(t)
	sessionID := f.session(f.alice)
	for name, tamper := range cases {
		t.Run(name, func(t *testing.T) {
			original := *f.device
			tamper(f.device)
			_, err := f.passkeys.FinishRegistration(
				context.Background(), f.alice.ID, sessionID, f.registrationRequest(f.alice, sessionID))
			*f.device = original
			require.ErrorIs(t, err, domain.ErrPasskeyVerificationFailed)
		})
	}
	assert.Zero(t, f.count(&PasskeyCredentialPO{}, "1 = 1"))
}

func TestPasskeySignInRejectsBadProofs(t *testing.T) {
	f := newPasskeyFixture(t)
	_, alice := f.register(f.alice)
	_, bob := f.register(f.bob)
	stranger := testplatform.NewVirtualAuthenticator(passkeyTestOrigin)
	strangerOptions := encodeJSON(t, map[string]any{
		"challenge": "AAAA", "rp": map[string]any{"id": "example.test"}, "user": map[string]any{"id": "AAAA"},
	})
	stranger.Register(t, strangerOptions)
	sessionsBefore := f.count(&AuthenticationSessionPO{}, "1 = 1")

	impostor := *alice
	impostor.ID = bob.ID // Alice's key presented as Bob's credential.
	impostor.UserHandle = bob.UserHandle
	swappedHandle := *alice
	swappedHandle.UserHandle = bob.UserHandle
	noHandle := *alice
	noHandle.UserHandle = nil

	cases := map[string]struct {
		tamper     func(*testplatform.VirtualAuthenticator)
		credential *testplatform.VirtualCredential
	}{
		"wrong origin": {func(a *testplatform.VirtualAuthenticator) { a.Origin = "https://evil.test" }, alice},
		"wrong RP ID":  {func(a *testplatform.VirtualAuthenticator) { a.RPID = "evil.test" }, alice},
		"missing user verification": {
			func(a *testplatform.VirtualAuthenticator) { a.SkipUserVerification = true }, alice,
		},
		"unknown credential":      {nil, stranger.Credentials[0]},
		"another user's key":      {nil, &impostor},
		"another user's handle":   {nil, &swappedHandle},
		"missing the user handle": {nil, &noHandle},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			original := *f.device
			if test.tamper != nil {
				test.tamper(f.device)
			}
			_, err := f.signIn(test.credential)
			*f.device = original
			// One error for every cause, the same as a wrong password.
			require.Equal(t, domain.ErrInvalidCredentials, err)
		})
	}
	assert.Equal(t, sessionsBefore, f.count(&AuthenticationSessionPO{}, "1 = 1"))

	malformed := f.signInRequest(alice)
	malformed.Credential = json.RawMessage(`{"id":"x"}`)
	_, err := f.passkeys.SignIn(context.Background(), malformed)
	require.Equal(t, domain.ErrInvalidCredentials, err)
}

func TestPasskeyChallengeIsSingleUseAndExpires(t *testing.T) {
	f := newPasskeyFixture(t)
	_, credential := f.register(f.alice)

	replayed := f.signInRequest(credential)
	_, err := f.passkeys.SignIn(context.Background(), replayed)
	require.NoError(t, err)
	_, err = f.passkeys.SignIn(context.Background(), replayed)
	require.ErrorIs(t, err, domain.ErrPasskeyChallengeInvalid)

	// A failed attempt spends the challenge too.
	failed := f.signInRequest(credential)
	good := failed.Credential
	failed.Credential = json.RawMessage(`{}`)
	_, err = f.passkeys.SignIn(context.Background(), failed)
	require.ErrorIs(t, err, domain.ErrInvalidCredentials)
	failed.Credential = good
	_, err = f.passkeys.SignIn(context.Background(), failed)
	require.ErrorIs(t, err, domain.ErrPasskeyChallengeInvalid)

	// An answer to one challenge does not fit another, even one that is still open.
	first, second := f.signInRequest(credential), f.signInRequest(credential)
	_, err = f.passkeys.SignIn(context.Background(), &PasskeyAssertionRequest{
		ChallengeToken: first.ChallengeToken, Credential: second.Credential,
	})
	require.ErrorIs(t, err, domain.ErrInvalidCredentials)

	expired := f.signInRequest(credential)
	f.now = f.now.Add(5 * time.Minute)
	_, err = f.passkeys.SignIn(context.Background(), expired)
	require.ErrorIs(t, err, domain.ErrPasskeyChallengeInvalid)

	_, err = f.passkeys.SignIn(context.Background(), &PasskeyAssertionRequest{ChallengeToken: "nope", Credential: good})
	require.ErrorIs(t, err, domain.ErrPasskeyChallengeInvalid)
}

func TestPasskeyChallengeIsBoundToPurposeUserAndSession(t *testing.T) {
	f := newPasskeyFixture(t)
	ctx := context.Background()
	_, alice := f.register(f.alice)
	f.register(f.bob)
	session, otherSession, bobSession := f.session(f.alice), f.session(f.alice), f.session(f.bob)

	confirm := f.confirmRequest(f.alice, session, alice)
	_, err := f.passkeys.SignIn(ctx, confirm)
	require.ErrorIs(t, err, domain.ErrPasskeyChallengeInvalid, "confirm used to sign in")
	_, err = f.passkeys.Confirm(ctx, f.alice.ID, otherSession, confirm)
	require.ErrorIs(t, err, domain.ErrPasskeyChallengeInvalid, "another session of the same user")
	_, err = f.passkeys.Confirm(ctx, f.bob.ID, bobSession, confirm)
	require.ErrorIs(t, err, domain.ErrPasskeyChallengeInvalid, "another user")
	_, err = f.passkeys.Confirm(ctx, f.alice.ID, session, confirm)
	require.NoError(t, err, "a mismatch does not spend the owner's challenge")

	signIn := f.signInRequest(alice)
	_, err = f.passkeys.Confirm(ctx, f.alice.ID, session, signIn)
	require.ErrorIs(t, err, domain.ErrPasskeyChallengeInvalid, "sign-in used to confirm")

	register := f.registrationRequest(f.alice, session)
	_, err = f.passkeys.FinishRegistration(ctx, f.alice.ID, otherSession, register)
	require.ErrorIs(t, err, domain.ErrPasskeyChallengeInvalid)
	_, err = f.passkeys.FinishRegistration(ctx, f.bob.ID, bobSession, register)
	require.ErrorIs(t, err, domain.ErrPasskeyChallengeInvalid)
	_, err = f.passkeys.Confirm(ctx, f.alice.ID, session, &PasskeyAssertionRequest{
		ChallengeToken: register.ChallengeToken, Credential: register.Credential,
	})
	require.ErrorIs(t, err, domain.ErrPasskeyChallengeInvalid)
}

func TestPasskeyConfirmationRefreshesOnlyItsSession(t *testing.T) {
	f := newPasskeyFixture(t)
	ctx := context.Background()
	session := f.session(f.alice)
	_, err := f.passkeys.BeginConfirmation(ctx, f.alice.ID, session)
	require.ErrorIs(t, err, domain.ErrNotFound, "no passkey to confirm with")

	_, alice := f.register(f.alice)
	_, bob := f.register(f.bob)
	other := f.session(f.alice)
	started := f.now
	f.now = f.now.Add(20 * time.Minute)

	_, err = f.passkeys.Confirm(ctx, f.alice.ID, session, f.confirmRequest(f.alice, session, bob))
	require.ErrorIs(t, err, domain.ErrInvalidCredentials, "credential of another user")
	f.device.SkipUserVerification = true
	_, err = f.passkeys.Confirm(ctx, f.alice.ID, session, f.confirmRequest(f.alice, session, alice))
	require.ErrorIs(t, err, domain.ErrInvalidCredentials)
	f.device.SkipUserVerification = false

	response, err := f.passkeys.Confirm(ctx, f.alice.ID, session, f.confirmRequest(f.alice, session, alice))
	require.NoError(t, err)
	assert.Equal(t, f.now, response.AuthenticatedAt)
	assert.EqualValues(t, 1, f.count(&AuthenticationSessionPO{}, "id = ? AND authenticated_at = ?", session, f.now))
	assert.EqualValues(t, 1, f.count(&AuthenticationSessionPO{}, "id = ? AND authenticated_at = ?", other, started))

	// A session that ended while the ceremony was open is not revived.
	pending := f.confirmRequest(f.alice, session, alice)
	require.NoError(t, f.sessions.RevokeByID(ctx, session, sessionRevocationLogout))
	_, err = f.passkeys.Confirm(ctx, f.alice.ID, session, pending)
	require.ErrorIs(t, err, domain.ErrAuthenticationRequired)
}

func TestPasskeyCloneDetectionSparesSyncedPasskeys(t *testing.T) {
	f := newPasskeyFixture(t)
	passkey, credential := f.register(f.alice)
	clone := *credential
	for range 2 {
		_, err := f.signIn(credential)
		require.NoError(t, err)
	}
	_, err := f.signIn(&clone)
	require.Equal(t, domain.ErrInvalidCredentials, err)
	assert.EqualValues(t, 1, f.count(&PasskeyCredentialPO{}, "id = ? AND sign_count = 2", passkey.ID),
		"a rejected use leaves the stored counter alone")

	session := f.session(f.alice)
	clone.SignCount = 1
	_, err = f.passkeys.Confirm(context.Background(), f.alice.ID, session, f.confirmRequest(f.alice, session, &clone))
	require.ErrorIs(t, err, domain.ErrInvalidCredentials)
	_, err = f.signIn(credential)
	require.NoError(t, err, "the authenticator that is ahead keeps working")

	f.device.Synced = true
	synced, syncedCredential := f.register(f.alice)
	assert.True(t, synced.Synced)
	for range 3 {
		_, err = f.signIn(syncedCredential)
		require.NoError(t, err)
	}
	assert.EqualValues(t, 1, f.count(&PasskeyCredentialPO{}, "id = ? AND sign_count = 0", synced.ID))
}

func TestPasskeyRegistrationLimitAndDuplicates(t *testing.T) {
	f := newPasskeyFixture(t)
	ctx := context.Background()
	_, credential := f.register(f.alice)

	// The same credential cannot be registered twice, for this account or another one.
	for _, user := range []*domain.User{f.alice, f.bob} {
		session := f.session(user)
		options, err := f.passkeys.BeginRegistration(ctx, user.ID, session)
		require.NoError(t, err)
		_, err = f.passkeys.FinishRegistration(ctx, user.ID, session, &PasskeyRegistrationRequest{
			ChallengeToken: options.ChallengeToken,
			Credential:     f.device.ReRegister(t, encodeJSON(t, options.PublicKey), credential),
		})
		require.ErrorIs(t, err, domain.ErrPasskeyAlreadyRegistered)
	}

	// Registrations racing for the last places cannot exceed the limit of three.
	session := f.session(f.alice)
	requests := make([]*PasskeyRegistrationRequest, 5)
	for index := range requests {
		requests[index] = f.registrationRequest(f.alice, session)
	}
	var created, refused atomic.Int32
	var group sync.WaitGroup
	for _, request := range requests {
		group.Go(func() {
			_, err := f.passkeys.FinishRegistration(ctx, f.alice.ID, session, request)
			switch {
			case err == nil:
				created.Add(1)
			case assert.ErrorIs(t, err, domain.ErrPasskeyLimitReached):
				refused.Add(1)
			}
		})
	}
	group.Wait()
	assert.EqualValues(t, 2, created.Load())
	assert.EqualValues(t, 3, refused.Load())
	_, err := f.passkeys.BeginRegistration(ctx, f.alice.ID, session)
	require.ErrorIs(t, err, domain.ErrPasskeyLimitReached)
}

func TestPasskeyChallengeAllowsOneConcurrentUse(t *testing.T) {
	f := newPasskeyFixture(t)
	f.device.Synced = true // the counter must not be what stops the second use
	_, credential := f.register(f.alice)
	request := f.signInRequest(credential)
	var succeeded atomic.Int32
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() {
			_, err := f.passkeys.SignIn(context.Background(), request)
			if err == nil {
				succeeded.Add(1)
				return
			}
			assert.ErrorIs(t, err, domain.ErrPasskeyChallengeInvalid)
		})
	}
	group.Wait()
	assert.EqualValues(t, 1, succeeded.Load())
}

func TestPasskeyManagementHidesForeignPasskeys(t *testing.T) {
	f := newPasskeyFixture(t)
	ctx := context.Background()
	passkey, credential := f.register(f.alice)

	for _, id := range []uint{passkey.ID, passkey.ID + 1000} {
		_, err := f.passkeys.Rename(ctx, f.bob.ID, id, "Mine")
		require.Equal(t, domain.ErrNotFound, err)
		require.Equal(t, domain.ErrNotFound, f.passkeys.Delete(ctx, f.bob.ID, id))
	}
	renamed, err := f.passkeys.Rename(ctx, f.alice.ID, passkey.ID, "  Work\u202e laptop\n ")
	require.NoError(t, err)
	assert.Equal(t, "Work laptop", renamed.Name)
	_, err = f.passkeys.Rename(ctx, f.alice.ID, passkey.ID, " \t ")
	require.ErrorIs(t, err, domain.ErrInvalidInput)

	require.NoError(t, f.passkeys.Delete(ctx, f.alice.ID, passkey.ID))
	_, err = f.signIn(credential)
	require.Equal(t, domain.ErrInvalidCredentials, err)
	list, err := f.passkeys.List(ctx, f.alice.ID)
	require.NoError(t, err)
	assert.Empty(t, list)
}

func TestPasskeysFollowAccountSecurityEvents(t *testing.T) {
	ctx := context.Background()

	t.Run("disabling blocks sign-in and keeps the passkey", func(t *testing.T) {
		f := newPasskeyFixture(t)
		_, credential := f.register(f.alice)
		require.NoError(t, f.db.Model(&UserPO{}).Where("id = ?", f.alice.ID).Update("status", 0).Error)
		_, err := f.signIn(credential)
		require.Equal(t, domain.ErrInvalidCredentials, err)
		require.NoError(t, f.db.Model(&UserPO{}).Where("id = ?", f.alice.ID).Update("status", 1).Error)
		_, err = f.signIn(credential)
		require.NoError(t, err)
	})

	t.Run("password change keeps passkeys", func(t *testing.T) {
		f := newPasskeyFixture(t)
		_, credential := f.register(f.alice)
		require.NoError(t, f.repo.UpdatePasswordAndRevokeSessions(ctx, f.alice.ID, "new-hash", f.now))
		_, err := f.signIn(credential)
		require.NoError(t, err)
	})

	t.Run("password reset removes passkeys and stops a registration in flight", func(t *testing.T) {
		f := newPasskeyFixture(t)
		_, credential := f.register(f.alice)
		session := f.session(f.alice)
		pending := f.registrationRequest(f.alice, session)
		require.NoError(t, f.repo.StorePasswordResetToken(ctx, f.alice.ID, "reset-hash", f.now.Add(time.Hour)))
		require.NoError(t, f.repo.ResetPasswordWithToken(ctx, "reset-hash", "new-hash", f.now))
		assert.Zero(t, f.count(&PasskeyCredentialPO{}, "user_id = ?", f.alice.ID))
		_, err := f.signIn(credential)
		require.Equal(t, domain.ErrInvalidCredentials, err)
		_, err = f.passkeys.FinishRegistration(ctx, f.alice.ID, session, pending)
		require.ErrorIs(t, err, domain.ErrPasskeyChallengeInvalid)
	})

	t.Run("account deletion removes everything", func(t *testing.T) {
		f := newPasskeyFixture(t)
		_, credential := f.register(f.alice)
		_, bob := f.register(f.bob)
		require.NoError(t, f.repo.DeleteAccount(ctx, f.alice.ID, nil))
		for _, model := range []any{&PasskeyCredentialPO{}, &PasskeyChallengePO{}, &PasskeyUserHandlePO{}} {
			assert.Zero(t, f.count(model, "user_id = ?", f.alice.ID))
		}
		_, err := f.signIn(credential)
		require.Equal(t, domain.ErrInvalidCredentials, err)
		_, err = f.signIn(bob)
		require.NoError(t, err)
	})

	t.Run("first SSO link evicts whoever pre-registered the address", func(t *testing.T) {
		f := newPasskeyFixture(t)
		_, squatter := f.register(f.alice)
		oldHandle := squatter.UserHandle
		session := f.session(f.alice)
		pending := f.registrationRequest(f.alice, session)
		discarded, err := NewSSORepository(f.db).LinkExistingUser(ctx, &UserIdentityPO{
			UserID: f.alice.ID, ProviderSlug: "corp", Subject: "alice", Email: f.alice.Email,
			CreatedAt: f.now, UpdatedAt: f.now,
		}, "unusable-hash", f.now, noRevocation)
		require.NoError(t, err)
		require.True(t, discarded)
		_, err = f.signIn(squatter)
		require.Equal(t, domain.ErrInvalidCredentials, err)
		_, err = f.passkeys.FinishRegistration(ctx, f.alice.ID, session, pending)
		require.ErrorIs(t, err, domain.ErrPasskeyChallengeInvalid)

		// The rightful owner starts over under a new handle and can confirm without a password.
		_, owner := f.register(f.alice)
		assert.NotEqual(t, oldHandle, owner.UserHandle)
		ownerSession := f.session(f.alice)
		_, err = f.passkeys.Confirm(ctx, f.alice.ID, ownerSession, f.confirmRequest(f.alice, ownerSession, owner))
		require.NoError(t, err)
	})
}

// Whichever of a sign-in and a password reset commits first, no session from the old passkey is
// left active afterwards.
func TestPasskeySignInRacingPasswordResetLeavesNoSession(t *testing.T) {
	f := newPasskeyFixture(t)
	ctx := context.Background()
	for round := range 6 {
		_, credential := f.register(f.alice)
		token := "reset-" + string(rune('a'+round))
		require.NoError(t, f.repo.StorePasswordResetToken(ctx, f.alice.ID, token, f.now.Add(time.Hour)))
		request := f.signInRequest(credential)
		var group sync.WaitGroup
		group.Go(func() {
			if _, err := f.passkeys.SignIn(ctx, request); err != nil {
				assert.ErrorIs(t, err, domain.ErrInvalidCredentials)
			}
		})
		group.Go(func() { assert.NoError(t, f.repo.ResetPasswordWithToken(ctx, token, "new-hash", f.now)) })
		group.Wait()
		assert.Zero(t, f.count(&AuthenticationSessionPO{}, "user_id = ? AND revoked_at IS NULL", f.alice.ID))
	}
}

func TestExpiredPasskeyChallengesArePruned(t *testing.T) {
	f := newPasskeyFixture(t)
	ctx := context.Background()
	for range 3 {
		_, err := f.passkeys.BeginSignIn(ctx)
		require.NoError(t, err)
	}
	f.now = f.now.Add(5 * time.Minute)
	_, err := f.passkeys.BeginSignIn(ctx)
	require.NoError(t, err)
	_, err = f.sessions.PruneAuthenticationSessions(ctx, 2)
	require.NoError(t, err)
	assert.EqualValues(t, 2, f.count(&PasskeyChallengePO{}, "1 = 1"), "one batch")
	_, err = f.sessions.PruneAuthenticationSessions(ctx, 2)
	require.NoError(t, err)
	assert.EqualValues(t, 1, f.count(&PasskeyChallengePO{}, "1 = 1"), "open ceremonies stay")
}

func TestPasskeysAreOffWithoutARelyingParty(t *testing.T) {
	service, err := NewPasskeyService(nil, nil, nil, &config.Config{})
	require.NoError(t, err)
	assert.False(t, service.Enabled())
	_, err = service.BeginSignIn(context.Background())
	require.ErrorIs(t, err, domain.ErrPasskeysDisabled)
	_, err = service.SignIn(context.Background(), &PasskeyAssertionRequest{})
	require.ErrorIs(t, err, domain.ErrPasskeysDisabled)
	_, err = service.List(context.Background(), 1)
	require.ErrorIs(t, err, domain.ErrPasskeysDisabled)
}
