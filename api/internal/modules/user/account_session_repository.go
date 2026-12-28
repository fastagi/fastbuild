package user

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/fastagi/fastbuild/api/internal/domain"
	infradatabase "github.com/fastagi/fastbuild/api/internal/infra/database"
)

const (
	// sessionPublicID identifies a session to its owner. A native session gets a new row on every
	// refresh, so its family names it; other sessions have no family.
	sessionPublicID = "COALESCE(NULLIF(family_id, ''), id)"
	// A native session outlives its short access token for as long as it can still be refreshed.
	activeSessionCondition = "revoked_at IS NULL AND ((expires_at > ? AND idle_expires_at > ?) OR refresh_expires_at > ?)"
)

type accountSessionRow struct {
	ID         string
	PublicID   string
	FamilyID   string
	Audience   string
	Device     *string
	CreatedAt  time.Time
	LastSeenAt time.Time
}

// lockUserSessions makes changes to one account's sessions run one after another until the
// transaction ends. Without it, revoking a native session while it is being refreshed would miss
// the row the refresh is about to insert. Take it before touching any session row.
func lockUserSessions(tx *gorm.DB, userID uint) error {
	var ids []uint
	err := tx.Model(&UserPO{}).Unscoped().
		Clauses(clause.Locking{Strength: "NO KEY UPDATE"}).
		Where("id = ?", userID).
		Pluck("id", &ids).Error
	if err != nil {
		return authenticationPersistenceError("lock account", err)
	}
	return nil
}

// listActiveSessions returns the account's active sessions, the current one first and then the
// most recently used.
func (r *repository) listActiveSessions(
	ctx context.Context,
	userID uint,
	currentSessionID string,
	now time.Time,
	limit int,
) ([]accountSessionRow, error) {
	db, err := r.withContext(ctx)
	if err != nil {
		return nil, err
	}
	var rows []accountSessionRow
	err = db.Model(&AuthenticationSessionPO{}).
		Select("id, "+sessionPublicID+" AS public_id, family_id, audience, device, created_at, last_seen_at").
		Where("user_id = ?", userID).
		Where(activeSessionCondition, now, now, now).
		Order(clause.OrderBy{Expression: clause.Expr{
			SQL: "id = ? DESC, last_seen_at DESC, id", Vars: []any{currentSessionID},
		}}).
		Limit(limit).
		Scan(&rows).Error
	if err != nil {
		return nil, authenticationPersistenceError("list", err)
	}
	return rows, nil
}

// revokeOwnSession ends one active session of the account. An unknown, already ended, or foreign
// ID is ErrNotFound in every case.
func (r *repository) revokeOwnSession(ctx context.Context, userID uint, publicID string, now time.Time) error {
	if _, err := r.withContext(ctx); err != nil {
		return err
	}
	return infradatabase.RunInTransaction(ctx, r.db, func(ctx context.Context) error {
		tx := infradatabase.ResolveContextDB(ctx, r.db)
		if err := lockUserSessions(tx, userID); err != nil {
			return err
		}
		result := tx.Model(&AuthenticationSessionPO{}).
			Where("user_id = ? AND "+sessionPublicID+" = ?", userID, publicID).
			Where(activeSessionCondition, now, now, now).
			Updates(sessionRevocationUpdates(now, sessionRevocationUser))
		if result.Error != nil {
			return authenticationPersistenceError("revoke own", result.Error)
		}
		if result.RowsAffected == 0 {
			return domain.ErrNotFound
		}
		return nil
	})
}

// revokeOtherSessions ends every session of the account except the current one and returns how
// many of them were still active. The current session must itself still be active once the account
// is locked, so of two sessions ending each other exactly one survives.
func (r *repository) revokeOtherSessions(
	ctx context.Context,
	userID uint,
	currentSessionID string,
	now time.Time,
) (int64, error) {
	if _, err := r.withContext(ctx); err != nil {
		return 0, err
	}
	var active int64
	err := infradatabase.RunInTransaction(ctx, r.db, func(ctx context.Context) error {
		tx := infradatabase.ResolveContextDB(ctx, r.db)
		if err := lockUserSessions(tx, userID); err != nil {
			return err
		}
		var current AuthenticationSessionPO
		err := tx.Select("id").
			Where("id = ? AND user_id = ? AND revoked_at IS NULL", currentSessionID, userID).
			Take(&current).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return domain.ErrAuthenticationRequired
		}
		if err != nil {
			return authenticationPersistenceError("resolve current", err)
		}

		// A session family has one row that is not revoked, so excluding the current row keeps the
		// whole current session.
		others := func() *gorm.DB {
			return tx.Model(&AuthenticationSessionPO{}).
				Where("user_id = ? AND id <> ? AND revoked_at IS NULL", userID, currentSessionID)
		}
		if err := others().Where(activeSessionCondition, now, now, now).Count(&active).Error; err != nil {
			return authenticationPersistenceError("count others", err)
		}
		if err := others().Updates(sessionRevocationUpdates(now, sessionRevocationUser)).Error; err != nil {
			return authenticationPersistenceError("revoke others", err)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return active, nil
}

// confirmSession records that the holder of one session proved who they are at now. It changes no
// other session, and a session that ended in the meantime is not revived.
func (r *repository) confirmSession(ctx context.Context, userID uint, sessionID string, now time.Time) error {
	db, err := r.withContext(ctx)
	if err != nil {
		return err
	}
	result := db.Model(&AuthenticationSessionPO{}).
		Where("id = ? AND user_id = ? AND revoked_at IS NULL", sessionID, userID).
		Updates(map[string]any{"authenticated_at": now, "updated_at": now})
	if result.Error != nil {
		return authenticationPersistenceError("confirm", result.Error)
	}
	if result.RowsAffected != 1 {
		return domain.ErrAuthenticationRequired
	}
	return nil
}
