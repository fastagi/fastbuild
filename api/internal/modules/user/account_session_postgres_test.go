package user

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/fastagi/fastbuild/api/internal/capabilities/crypto"
	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
)

func accountSessionFixture(t *testing.T) (*SessionService, *gorm.DB, *domain.User, *domain.User) {
	t.Helper()
	db := openSSOLinkDatabase(t)
	accounts := make([]*domain.User, 0, 2)
	for _, name := range []string{"alice", "bob"} {
		account := &UserPO{Username: name, Email: name + "@example.com", Password: mustHashTestPassword(t), Status: 1}
		require.NoError(t, db.Create(account).Error)
		accounts = append(accounts, account.toDomain())
	}
	sessions := NewSessionService(NewRepository(db), &config.Config{Authentication: config.AuthenticationConfig{
		SessionTTL: 2 * time.Hour, SessionIdleTimeout: 30 * time.Minute, SessionTouchInterval: 5 * time.Minute,
		SessionRetention: 24 * time.Hour, NativeAccessTTL: 10 * time.Minute,
	}})
	return sessions, db, accounts[0], accounts[1]
}

func sessionIDOf(t *testing.T, sessions *SessionService, credential string) string {
	t.Helper()
	identity, err := sessions.Authenticate(context.Background(), credential)
	require.NoError(t, err)
	return identity.SessionID
}

func TestAccountSessionListShowsOnlyOwnActiveSessions(t *testing.T) {
	sessions, _, alice, bob := accountSessionFixture(t)
	ctx := context.Background()
	base := time.Now().UTC().Truncate(time.Second)
	now := base
	sessions.now = func() time.Time { return now }

	browser, err := sessions.Issue(
		ContextWithSessionDevice(ctx, "Mozilla/5.0 (X11; Linux x86_64) Firefox/145.0"), alice, domain.SessionAudienceUser)
	require.NoError(t, err)
	native, err := sessions.IssueNative(ContextWithSessionDevice(ctx, "okhttp/4.12.0"), alice)
	require.NoError(t, err)
	operator, err := sessions.Issue(ctx, alice, domain.SessionAudienceOperator)
	require.NoError(t, err)
	ended, err := sessions.Issue(ctx, alice, domain.SessionAudienceUser)
	require.NoError(t, err)
	require.NoError(t, sessions.RevokeSession(ctx, ended.AccessToken))
	_, err = sessions.Issue(ctx, bob, domain.SessionAudienceUser)
	require.NoError(t, err)

	current := sessionIDOf(t, sessions, browser.AccessToken)
	before, err := sessions.ListForAccount(ctx, alice.ID, current)
	require.NoError(t, err)
	require.Len(t, before, 3)
	assert.True(t, before[0].Current)
	assert.Equal(t, accountSessionKindBrowser, before[0].Kind)
	require.NotNil(t, before[0].Device)
	assert.Equal(t, "Firefox · Linux", *before[0].Device)
	byKind := func(list []AccountSessionResponse, kind string) AccountSessionResponse {
		for _, session := range list {
			if session.Kind == kind {
				return session
			}
		}
		t.Fatalf("no %s session in %+v", kind, list)
		return AccountSessionResponse{}
	}
	nativeBefore := byKind(before, accountSessionKindNative)
	assert.Nil(t, byKind(before, accountSessionKindOperator).Device)
	require.NoError(t, sessions.RevokeSession(ctx, operator.AccessToken))

	// A native session whose access token expired is still active while it can be refreshed, and a
	// refresh keeps its identity, start, and device.
	now = base.Add(11 * time.Minute)
	expired, err := sessions.ListForAccount(ctx, alice.ID, current)
	require.NoError(t, err)
	assert.Equal(t, nativeBefore.ID, byKind(expired, accountSessionKindNative).ID)
	_, _, err = sessions.RotateNative(ctx, native.RefreshToken)
	require.NoError(t, err)
	refreshed, err := sessions.ListForAccount(ctx, alice.ID, current)
	require.NoError(t, err)
	require.Len(t, refreshed, 2)
	nativeAfter := byKind(refreshed, accountSessionKindNative)
	assert.Equal(t, nativeBefore.ID, nativeAfter.ID)
	assert.True(t, nativeBefore.CreatedAt.Equal(nativeAfter.CreatedAt))
	assert.Equal(t, nativeBefore.Device, nativeAfter.Device)
	assert.True(t, nativeAfter.LastSeenAt.After(nativeBefore.LastSeenAt))

	// An idle browser session is no longer active.
	now = base.Add(31 * time.Minute)
	idle, err := sessions.ListForAccount(ctx, alice.ID, "")
	require.NoError(t, err)
	require.Len(t, idle, 1)
	assert.Equal(t, accountSessionKindNative, idle[0].Kind)
}

func TestRevokingAnOwnSessionEndsEveryCredentialOfIt(t *testing.T) {
	sessions, _, alice, bob := accountSessionFixture(t)
	ctx := context.Background()
	native, err := sessions.IssueNative(ctx, alice)
	require.NoError(t, err)
	kept, err := sessions.Issue(ctx, alice, domain.SessionAudienceUser)
	require.NoError(t, err)
	foreign, err := sessions.Issue(ctx, bob, domain.SessionAudienceUser)
	require.NoError(t, err)

	nativeRow := sessionIDOf(t, sessions, native.AccessToken)
	list, err := sessions.ListForAccount(ctx, alice.ID, nativeRow)
	require.NoError(t, err)
	require.True(t, list[0].Current)

	for name, id := range map[string]string{
		"unknown":     "AAAAAAAAAAAAAAAAAAAAAA",
		"foreign":     sessionIDOf(t, sessions, foreign.AccessToken),
		"internal id": nativeRow,
		"empty":       "",
		"hostile":     "' OR 1=1 --",
	} {
		assert.ErrorIs(t, sessions.RevokeForAccount(ctx, alice.ID, id), domain.ErrNotFound, name)
	}
	require.NoError(t, sessions.VerifySession(ctx, sessionIDOf(t, sessions, foreign.AccessToken)))

	require.NoError(t, sessions.RevokeForAccount(ctx, alice.ID, list[0].ID))
	_, err = sessions.Authenticate(ctx, native.AccessToken)
	require.ErrorIs(t, err, domain.ErrAuthenticationRequired)
	_, _, err = sessions.RotateNative(ctx, native.RefreshToken)
	require.ErrorIs(t, err, domain.ErrAuthenticationRequired)
	require.ErrorIs(t, sessions.VerifySession(ctx, nativeRow), domain.ErrAuthenticationRequired, "open streams re-check this")
	require.ErrorIs(t, sessions.RevokeForAccount(ctx, alice.ID, list[0].ID), domain.ErrNotFound, "already ended")
	sessionIDOf(t, sessions, kept.AccessToken)
}

func TestRevokingOtherSessionsKeepsTheCurrentOne(t *testing.T) {
	sessions, _, alice, bob := accountSessionFixture(t)
	ctx := context.Background()
	current, err := sessions.IssueNative(ctx, alice)
	require.NoError(t, err)
	current, _, err = sessions.RotateNative(ctx, current.RefreshToken)
	require.NoError(t, err)
	browser, err := sessions.Issue(ctx, alice, domain.SessionAudienceUser)
	require.NoError(t, err)
	operator, err := sessions.Issue(ctx, alice, domain.SessionAudienceOperator)
	require.NoError(t, err)
	native, err := sessions.IssueNative(ctx, alice)
	require.NoError(t, err)
	foreign, err := sessions.Issue(ctx, bob, domain.SessionAudienceUser)
	require.NoError(t, err)

	currentID := sessionIDOf(t, sessions, current.AccessToken)
	_, err = sessions.RevokeOthersForAccount(ctx, bob.ID, currentID)
	require.ErrorIs(t, err, domain.ErrAuthenticationRequired, "the current session must belong to the account")

	revoked, err := sessions.RevokeOthersForAccount(ctx, alice.ID, currentID)
	require.NoError(t, err)
	assert.Equal(t, int64(3), revoked)
	for _, credential := range []string{browser.AccessToken, operator.AccessToken, native.AccessToken} {
		_, err = sessions.Authenticate(ctx, credential)
		require.ErrorIs(t, err, domain.ErrAuthenticationRequired)
	}
	_, _, err = sessions.RotateNative(ctx, native.RefreshToken)
	require.ErrorIs(t, err, domain.ErrAuthenticationRequired)
	sessionIDOf(t, sessions, foreign.AccessToken)
	_, _, err = sessions.RotateNative(ctx, current.RefreshToken)
	require.NoError(t, err, "the current session can still be refreshed")
}

// TestConcurrentRevocationLeavesExactlyOneSession lets every session of an account end all others
// at once: one wins, and no caller is told it succeeded while its own session was ended.
func TestConcurrentRevocationLeavesExactlyOneSession(t *testing.T) {
	sessions, db, alice, _ := accountSessionFixture(t)
	ctx := context.Background()
	const count = 6
	ids := make([]string, count)
	for index := range ids {
		issued, err := sessions.Issue(ctx, alice, domain.SessionAudienceUser)
		require.NoError(t, err)
		ids[index] = sessionIDOf(t, sessions, issued.AccessToken)
	}
	slowSessionWrites(t, db, "UPDATE", 20*time.Millisecond)
	errs := make([]error, count)
	runTogether(count, func(index int) {
		_, errs[index] = sessions.RevokeOthersForAccount(ctx, alice.ID, ids[index])
	})
	survivors := 0
	for index, err := range errs {
		if err == nil {
			survivors++
			require.NoError(t, sessions.VerifySession(ctx, ids[index]))
			continue
		}
		require.ErrorIs(t, err, domain.ErrAuthenticationRequired)
		require.ErrorIs(t, sessions.VerifySession(ctx, ids[index]), domain.ErrAuthenticationRequired)
	}
	assert.Equal(t, 1, survivors)
}

// TestRevocationReachesASessionBeingRefreshed covers the refresh that inserts a successor row while
// the session is being ended: whichever runs first, nothing of the session stays usable.
func TestRevocationReachesASessionBeingRefreshed(t *testing.T) {
	sessions, db, alice, _ := accountSessionFixture(t)
	ctx := context.Background()
	slowSessionWrites(t, db, "INSERT", 400*time.Millisecond)
	revocations := map[string]func(publicID, refreshToken string) error{
		"own session": func(publicID, _ string) error { return sessions.RevokeForAccount(ctx, alice.ID, publicID) },
		"sign-out": func(_, refreshToken string) error {
			return sessions.RevokeNativeRefresh(ctx, refreshToken, sessionRevocationLogout)
		},
		"operator": func(string, string) error { return sessions.RevokeUser(ctx, alice.ID, sessionRevocationOperator) },
	}
	for name, revoke := range revocations {
		t.Run(name, func(t *testing.T) {
			native, err := sessions.IssueNative(ctx, alice)
			require.NoError(t, err)
			list, err := sessions.ListForAccount(ctx, alice.ID, "")
			require.NoError(t, err)
			require.Len(t, list, 1)

			var successor *IssuedNativeSession
			var refreshErr, revokeErr error
			runTogether(2, func(index int) {
				if index == 0 {
					successor, _, refreshErr = sessions.RotateNative(ctx, native.RefreshToken)
					return
				}
				// Arrive while the refresh is inserting the successor.
				time.Sleep(150 * time.Millisecond)
				revokeErr = revoke(list[0].ID, native.RefreshToken)
			})
			require.NoError(t, refreshErr)
			require.NoError(t, revokeErr)
			_, err = sessions.Authenticate(ctx, successor.AccessToken)
			require.ErrorIs(t, err, domain.ErrAuthenticationRequired)
			_, _, err = sessions.RotateNative(ctx, successor.RefreshToken)
			require.ErrorIs(t, err, domain.ErrAuthenticationRequired)
		})
	}
}

// slowSessionWrites widens the window in which concurrent transactions can interleave.
func slowSessionWrites(t *testing.T, db *gorm.DB, operation string, delay time.Duration) {
	t.Helper()
	require.NoError(t, db.Exec(fmt.Sprintf(
		`CREATE FUNCTION slow_session_write() RETURNS trigger LANGUAGE plpgsql AS
		 $$ BEGIN PERFORM pg_sleep(%f); RETURN NEW; END $$`, delay.Seconds())).Error)
	require.NoError(t, db.Exec(
		`CREATE TRIGGER slow_session_write BEFORE `+operation+` ON authentication_sessions
		 FOR EACH ROW EXECUTE FUNCTION slow_session_write()`).Error)
}

func runTogether(count int, run func(index int)) {
	start := make(chan struct{})
	var group sync.WaitGroup
	for index := range count {
		group.Go(func() {
			<-start
			run(index)
		})
	}
	close(start)
	group.Wait()
}

type reauthenticationFixture struct {
	service  *service
	sessions *SessionService
	mfa      *mfaService
	db       *gorm.DB
	user     *domain.User
	session  string
	other    string
}

func newReauthenticationFixture(t *testing.T) reauthenticationFixture {
	t.Helper()
	sessions, db, alice, _ := accountSessionFixture(t)
	repo := NewRepository(db)
	mfa := NewMFAService(NewMFARepository(db), repo, sessions, &config.Config{
		Authentication: config.AuthenticationConfig{MFAEncryptionKey: "reauthentication-test-key-0123456789"},
	})
	svc := newTestService(repo)
	svc.sessions = sessions
	svc.mfa = mfa
	fixture := reauthenticationFixture{service: svc, sessions: sessions, mfa: mfa, db: db, user: alice}
	for _, target := range []*string{&fixture.session, &fixture.other} {
		issued, err := sessions.Issue(context.Background(), alice, domain.SessionAudienceUser)
		require.NoError(t, err)
		*target = sessionIDOf(t, sessions, issued.AccessToken)
	}
	old := time.Now().UTC().Add(-time.Hour)
	require.NoError(t, db.Model(&AuthenticationSessionPO{}).Where("user_id = ?", alice.ID).
		Update("authenticated_at", old).Error)
	return fixture
}

func (f reauthenticationFixture) confirm(password, code string) error {
	_, err := f.service.Reauthenticate(context.Background(), f.user.ID, f.session,
		&ReauthenticationRequest{Password: password, Code: code})
	return err
}

func (f reauthenticationFixture) recent(t *testing.T, sessionID string) bool {
	t.Helper()
	var row AuthenticationSessionPO
	require.NoError(t, f.db.Where("id = ?", sessionID).Take(&row).Error)
	return row.AuthenticatedAt != nil && time.Since(*row.AuthenticatedAt) < time.Minute
}

func TestReauthenticateConfirmsOnlyThePresentedSession(t *testing.T) {
	fixture := newReauthenticationFixture(t)

	require.ErrorIs(t, fixture.confirm("wrong-password", ""), domain.ErrInvalidCredentials)
	assert.False(t, fixture.recent(t, fixture.session))
	require.NoError(t, fixture.confirm("password123", ""))
	assert.True(t, fixture.recent(t, fixture.session))
	assert.False(t, fixture.recent(t, fixture.other))

	require.NoError(t, fixture.sessions.RevokeByID(context.Background(), fixture.session, sessionRevocationLogout))
	require.ErrorIs(t, fixture.confirm("password123", ""), domain.ErrAuthenticationRequired, "an ended session is not revived")
}

func TestReauthenticateRequiresTheSecondFactorWhenEnabled(t *testing.T) {
	fixture := newReauthenticationFixture(t)
	ctx := context.Background()
	enrollment, err := fixture.mfa.EnrollTOTP(ctx, fixture.user.ID)
	require.NoError(t, err)
	now := time.Now()
	fixture.mfa.now = func() time.Time { return now }
	activated, err := fixture.mfa.VerifyTOTPEnrollment(ctx, fixture.user.ID, mustTOTPCode(t, enrollment.Secret, now))
	require.NoError(t, err)

	require.ErrorIs(t, fixture.confirm("password123", ""), domain.ErrMFARequired)
	require.ErrorIs(t, fixture.confirm("wrong-password", ""), domain.ErrMFARequired,
		"the answer must not depend on the password")
	require.ErrorIs(t, fixture.confirm("password123", "000000"), domain.ErrInvalidCredentials)
	recovery := activated.RecoveryCodes[0]
	require.ErrorIs(t, fixture.confirm("wrong-password", recovery), domain.ErrInvalidCredentials)
	assert.False(t, fixture.recent(t, fixture.session))

	require.NoError(t, fixture.confirm("password123", recovery), "a wrong password does not consume the code")
	assert.True(t, fixture.recent(t, fixture.session))
	require.ErrorIs(t, fixture.confirm("password123", recovery), domain.ErrInvalidCredentials, "a code works once")
	now = now.Add(time.Minute)
	require.NoError(t, fixture.confirm("password123", mustTOTPCode(t, enrollment.Secret, now)))
}

func TestReauthenticateSharesTheSignInFailureBudget(t *testing.T) {
	fixture := newReauthenticationFixture(t)
	fixture.service.signIns = newAuthAbuseGuard(config.AuthenticationRateLimitConfig{
		Enabled: true,
		Login: config.AuthenticationEndpointRateLimitConfig{
			PerSubject: config.RateLimitRuleConfig{Max: 3, Window: time.Minute},
		},
	}).loginThrottle()
	require.NotNil(t, fixture.service.signIns)
	ctx := context.Background()

	require.ErrorIs(t, fixture.confirm("wrong-password", ""), domain.ErrInvalidCredentials)
	require.ErrorIs(t, fixture.confirm("wrong-password", ""), domain.ErrInvalidCredentials)
	require.NoError(t, fixture.confirm("password123", ""), "a success clears earlier failures")

	require.ErrorIs(t, fixture.confirm("wrong-password", ""), domain.ErrInvalidCredentials)
	require.ErrorIs(t, login(fixture.service, "alice", "wrong-password"), domain.ErrInvalidCredentials)
	require.ErrorIs(t, fixture.service.ChangePassword(ctx, fixture.user.ID,
		&UserChangePasswordRequest{OldPassword: "wrong-password", NewPassword: "password456"}), domain.ErrInvalidCredentials)
	require.ErrorIs(t, fixture.confirm("password123", ""), domain.ErrSignInThrottled)
	require.ErrorIs(t, fixture.service.ChangePassword(ctx, fixture.user.ID,
		&UserChangePasswordRequest{OldPassword: "password123", NewPassword: "password456"}), domain.ErrSignInThrottled)
}

func TestReauthenticateRejectsAnAccountWithoutAUsablePassword(t *testing.T) {
	fixture := newReauthenticationFixture(t)
	unusable, err := (&ssoService{randomBytes: crypto.GenerateKey}).unusablePasswordHash()
	require.NoError(t, err)
	require.NoError(t, fixture.db.Model(&UserPO{}).Where("id = ?", fixture.user.ID).Update("password", unusable).Error)

	require.ErrorIs(t, fixture.confirm("password123", ""), domain.ErrInvalidCredentials)
	assert.False(t, fixture.recent(t, fixture.session))

	// Signing in again, as SSO does, is the way such an account becomes recent.
	issued, err := fixture.sessions.Issue(context.Background(), fixture.user, domain.SessionAudienceUser)
	require.NoError(t, err)
	assert.True(t, fixture.recent(t, sessionIDOf(t, fixture.sessions, issued.AccessToken)))
}

func mustTOTPCode(t *testing.T, secret string, at time.Time) string {
	t.Helper()
	code, err := totpCodeAt(secret, at)
	require.NoError(t, err)
	return code
}
