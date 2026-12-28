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
	// AuthenticatedAt is when the holder last proved who they are by signing in. Refreshing a
	// session does not move it. It is nil for sessions issued before the value was recorded.
	AuthenticatedAt *time.Time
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

// SessionVerifier tells a long-lived response whether the session that opened it is still valid.
type SessionVerifier interface {
	// VerifySession returns nil while the session is active, ErrAuthenticationRequired once it is
	// revoked or expired, and ErrAccountDisabled when its user is disabled. It is read-only: unlike
	// Authenticate it does not count as activity, so an open stream cannot keep an idle session alive.
	VerifySession(ctx context.Context, sessionID string) error
}

// AuthenticationSessionMaintainer owns bounded retention cleanup for terminal sessions and for
// expired sign-in state: MFA login challenges and OIDC state records.
type AuthenticationSessionMaintainer interface {
	PruneAuthenticationSessions(ctx context.Context, batch int) (int64, error)
	PruneExpiredSignInState(ctx context.Context, batch int) (int64, error)
}

// IssuedSession is a newly created authentication session. Credential is plaintext and returned
// exactly once; callers must place it only in server-controlled custody such as an HttpOnly cookie.
type IssuedSession struct {
	Credential string
	ExpiresAt  time.Time
	User       *User
}

// CredentialSignIn verifies account credentials and issues a session. The authorize callback runs
// after verification and before issuance, so a caller that is rejected never receives a session.
// Unknown, wrong, and disabled accounts all return ErrInvalidCredentials.
//
// secondFactor is the caller's TOTP or recovery code, or empty. For an authorized account with a
// second factor enabled, an empty code returns ErrMFARequired and a wrong one ErrMFAInvalidCode;
// neither issues a session. The code is ignored for an account without a second factor.
type CredentialSignIn interface {
	SignIn(
		ctx context.Context,
		identifier string,
		password string,
		secondFactor string,
		audience SessionAudience,
		authorize func(context.Context, *User) error,
	) (*IssuedSession, error)
}

// SessionRevoker ends one session by its credential without revealing whether it existed.
type SessionRevoker interface {
	RevokeSession(ctx context.Context, credential string) error
}
