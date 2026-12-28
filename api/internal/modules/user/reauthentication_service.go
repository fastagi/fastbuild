package user

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/fastagi/fastbuild/api/internal/domain"
	auditstarter "github.com/fastagi/fastbuild/api/internal/modules/audit"
)

// ReauthenticationRequest proves again who holds the session. Code is a TOTP or recovery code and
// is required while the account has MFA enabled.
type ReauthenticationRequest struct {
	Password string `json:"password" binding:"required,max=128"`
	Code     string `json:"code" binding:"omitempty,min=6,max=32"`
}

// ReauthenticationResponse tells how long the session may perform guarded actions.
type ReauthenticationResponse struct {
	AuthenticatedAt time.Time `json:"authenticated_at"`
	ValidUntil      time.Time `json:"valid_until"`
}

// ReauthenticationService confirms the identity behind an existing session.
type ReauthenticationService interface {
	Reauthenticate(
		ctx context.Context,
		userID uint,
		sessionID string,
		req *ReauthenticationRequest,
	) (*ReauthenticationResponse, error)
}

type sessionConfirmer interface {
	ConfirmSession(ctx context.Context, userID uint, sessionID string) (time.Time, error)
}

var _ ReauthenticationService = (*service)(nil)

// Reauthenticate checks the account's password, and its second factor when MFA is enabled, and
// marks only the given session as recently authenticated.
//
// A wrong password, a wrong code, and an account without a usable password (one created through
// SSO) all return ErrInvalidCredentials after the same password-hash work. ErrMFARequired is
// decided before the password is looked at, so it says nothing about the password. Attempts spend
// the account's sign-in failure budget, so a stolen session gives no extra guesses.
func (s *service) Reauthenticate(
	ctx context.Context,
	userID uint,
	sessionID string,
	req *ReauthenticationRequest,
) (*ReauthenticationResponse, error) {
	confirmedAt, err := s.confirmIdentity(ctx, userID, sessionID, req)
	result := domain.AuditResultSuccess
	if err != nil {
		result = domain.AuditResultFailure
	}
	auditstarter.RecordChange(ctx, auditstarter.Change{
		TargetType: "user",
		TargetID:   auditUserID(userID),
		Result:     result,
		Metadata:   map[string]any{"operation": "reauthenticate"},
	})
	if err != nil {
		return nil, err
	}
	return &ReauthenticationResponse{
		AuthenticatedAt: confirmedAt,
		ValidUntil:      confirmedAt.Add(recentAuthenticationWindow),
	}, nil
}

func (s *service) confirmIdentity(
	ctx context.Context,
	userID uint,
	sessionID string,
	req *ReauthenticationRequest,
) (time.Time, error) {
	confirmer, ok := s.sessions.(sessionConfirmer)
	if !ok {
		return time.Time{}, domain.ErrServiceUnavailable
	}
	user, err := s.repo.FindByID(ctx, userID)
	if err != nil {
		return time.Time{}, currentUserLookupError(err)
	}
	mfaEnabled := false
	if s.mfa != nil {
		if mfaEnabled, err = s.mfa.IsMFAEnabled(ctx, userID); err != nil {
			return time.Time{}, err
		}
	}
	code := strings.TrimSpace(req.Code)
	if mfaEnabled && code == "" {
		return time.Time{}, domain.ErrMFARequired
	}

	if err = s.verifyCurrentPassword(ctx, user, req.Password); err != nil {
		return time.Time{}, err
	}
	if mfaEnabled {
		err = s.mfa.VerifyCode(ctx, userID, code)
		if errors.Is(err, domain.ErrMFAInvalidCode) {
			return time.Time{}, domain.ErrInvalidCredentials
		}
		if err != nil {
			return time.Time{}, err
		}
	}
	confirmedAt, err := confirmer.ConfirmSession(ctx, userID, sessionID)
	if err != nil {
		return time.Time{}, err
	}
	s.clearPasswordFailures(ctx, user)
	return confirmedAt, nil
}

// verifyCurrentPassword checks the password of a signed-in user. Each call spends one attempt of
// the budget sign-in uses; the caller clears it once every check it needs has passed.
func (s *service) verifyCurrentPassword(ctx context.Context, user *domain.User, password string) error {
	if s.signIns != nil {
		if allowed, _, _ := s.signIns.Take(ctx, signInThrottleKey(user, "")); !allowed {
			return domain.ErrSignInThrottled
		}
	}
	if s.verifyPassword([]byte(user.Password), []byte(password)) != nil {
		return domain.ErrInvalidCredentials
	}
	return nil
}

func (s *service) clearPasswordFailures(ctx context.Context, user *domain.User) {
	if s.signIns != nil {
		s.signIns.Reset(ctx, signInThrottleKey(user, ""))
	}
}

func auditUserID(userID uint) string {
	return strconv.FormatUint(uint64(userID), 10)
}
