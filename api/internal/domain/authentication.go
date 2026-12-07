package domain

import (
	"context"
	"time"
)

// AuthenticationIdentity is the current server-resolved user session identity.
// Authorization remains owned by the relevant starter or product policy.
type AuthenticationIdentity struct {
	UserID    uint
	Username  string
	SessionID string
	Audience  SessionAudience
}

// SessionAudience records which sign-in surface issued a session. A surface accepts only sessions
// issued for it, so a public-login credential can never act as an operator console session.
type SessionAudience string

const (
	SessionAudienceUser     SessionAudience = "user"
	SessionAudienceOperator SessionAudience = "operator"
)

// SessionAuthenticator resolves one opaque bearer credential against current persistence.
type SessionAuthenticator interface {
	Authenticate(ctx context.Context, credential string) (*AuthenticationIdentity, error)
}

// AuthenticationSessionMaintainer owns bounded retention cleanup for terminal sessions.
type AuthenticationSessionMaintainer interface {
	PruneAuthenticationSessions(ctx context.Context, batch int) (int64, error)
}

// IssuedSession is a newly created authentication session. Credential is plaintext and returned
// exactly once; callers must place it only in server-controlled custody such as an HttpOnly cookie.
type IssuedSession struct {
	Credential string
	ExpiresAt  time.Time
	User       *User
}

// SignInChallenge is the pending second-factor step of a sign-in. Token is its only handle.
type SignInChallenge struct {
	Token     string
	ExpiresIn int64
	Method    string
}

// SignInResult holds exactly one of Session or Challenge. A Challenge means the credentials were
// right, the account has a second factor, and no session exists yet.
type SignInResult struct {
	Session   *IssuedSession
	Challenge *SignInChallenge
}

// CredentialSignIn verifies account credentials and issues a session. The authorize callback runs
// after verification and before issuance, so a caller that is rejected never receives a session.
// Unknown, wrong, and disabled accounts all return ErrInvalidCredentials.
//
// An account with an enabled second factor receives a challenge bound to the audience instead of a
// session; CompleteSignIn exchanges that challenge and a valid code for the session. authorize runs
// again there, before the code is checked.
type CredentialSignIn interface {
	SignIn(
		ctx context.Context,
		identifier string,
		password string,
		audience SessionAudience,
		authorize func(context.Context, *User) error,
	) (*SignInResult, error)
	CompleteSignIn(
		ctx context.Context,
		challengeToken string,
		code string,
		audience SessionAudience,
		authorize func(context.Context, *User) error,
	) (*IssuedSession, error)
}

// SessionRevoker ends one session by its credential without revealing whether it existed.
type SessionRevoker interface {
	RevokeSession(ctx context.Context, credential string) error
}
