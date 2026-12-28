package user

import (
	"context"
	"time"

	"github.com/fastagi/fastbuild/api/internal/domain"
	auditstarter "github.com/fastagi/fastbuild/api/internal/modules/audit"
)

// maxListedAccountSessions bounds the session list. Revoking all other sessions also ends the ones
// beyond it.
const maxListedAccountSessions = 100

// The kinds of session an account can hold.
const (
	accountSessionKindBrowser  = "browser"
	accountSessionKindNative   = "native"
	accountSessionKindOperator = "operator"
)

// AccountSessionResponse describes one active session to the account that owns it. ID names the
// session for revocation and is not a credential.
type AccountSessionResponse struct {
	ID         string    `json:"id"`
	Kind       string    `json:"kind"`
	Current    bool      `json:"current"`
	Device     *string   `json:"device"`
	CreatedAt  time.Time `json:"created_at"`
	LastSeenAt time.Time `json:"last_seen_at"`
}

// RevokeOtherSessionsResponse reports how many active sessions were ended.
type RevokeOtherSessionsResponse struct {
	RevokedCount int64 `json:"revoked_count"`
}

// ListForAccount returns the account's active sessions, the presented one first.
func (s *SessionService) ListForAccount(
	ctx context.Context,
	userID uint,
	currentSessionID string,
) ([]AccountSessionResponse, error) {
	if s == nil || s.repo == nil {
		return nil, domain.ErrServiceUnavailable
	}
	rows, err := s.repo.listActiveSessions(ctx, userID, currentSessionID, s.currentTime(), maxListedAccountSessions)
	if err != nil {
		return nil, err
	}
	sessions := make([]AccountSessionResponse, len(rows))
	for index, row := range rows {
		sessions[index] = AccountSessionResponse{
			ID:         row.PublicID,
			Kind:       accountSessionKind(row),
			Current:    row.ID == currentSessionID,
			Device:     row.Device,
			CreatedAt:  row.CreatedAt,
			LastSeenAt: row.LastSeenAt,
		}
	}
	return sessions, nil
}

func accountSessionKind(row accountSessionRow) string {
	switch {
	case row.Audience == string(domain.SessionAudienceOperator):
		return accountSessionKindOperator
	case row.FamilyID != "":
		return accountSessionKindNative
	default:
		return accountSessionKindBrowser
	}
}

// RevokeForAccount ends one of the account's own sessions, or returns ErrNotFound.
func (s *SessionService) RevokeForAccount(ctx context.Context, userID uint, publicID string) error {
	if s == nil || s.repo == nil {
		return domain.ErrServiceUnavailable
	}
	if err := s.repo.revokeOwnSession(ctx, userID, publicID, s.currentTime()); err != nil {
		return err
	}
	auditstarter.RecordChange(ctx, auditstarter.Change{
		TargetType: "authentication_session",
		TargetID:   publicID,
		Result:     domain.AuditResultSuccess,
		Metadata:   map[string]any{"operation": "revoke_session"},
	})
	return nil
}

// RevokeOthersForAccount ends every session of the account except the presented one.
func (s *SessionService) RevokeOthersForAccount(
	ctx context.Context,
	userID uint,
	currentSessionID string,
) (int64, error) {
	if s == nil || s.repo == nil {
		return 0, domain.ErrServiceUnavailable
	}
	revoked, err := s.repo.revokeOtherSessions(ctx, userID, currentSessionID, s.currentTime())
	if err != nil {
		return 0, err
	}
	auditstarter.RecordChange(ctx, auditstarter.Change{
		TargetType: "user",
		TargetID:   auditUserID(userID),
		Result:     domain.AuditResultSuccess,
		Metadata: map[string]any{
			"operation":     "revoke_other_sessions",
			"revoked_count": revoked,
		},
	})
	return revoked, nil
}

// ConfirmSession records a fresh proof of identity on one session and returns its time.
func (s *SessionService) ConfirmSession(ctx context.Context, userID uint, sessionID string) (time.Time, error) {
	if s == nil || s.repo == nil {
		return time.Time{}, domain.ErrServiceUnavailable
	}
	now := s.currentTime()
	if err := s.repo.confirmSession(ctx, userID, sessionID, now); err != nil {
		return time.Time{}, err
	}
	return now, nil
}
