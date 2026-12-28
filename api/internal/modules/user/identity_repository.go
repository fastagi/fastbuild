package user

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/fastagi/fastbuild/api/internal/domain"
	infradatabase "github.com/fastagi/fastbuild/api/internal/infra/database"
)

func identityConflict(err error) error {
	var state interface{ SQLState() string }
	if errors.Is(err, gorm.ErrDuplicatedKey) || (errors.As(err, &state) && state.SQLState() == "23505") {
		return errIdentityConflict
	}
	return err
}

func identityPersistenceError(operation string, err error) error {
	return fmt.Errorf("%s identity: %w", operation, err)
}

// UseIdentity signs in with a linked identity. It holds the account row while fn issues the
// session, so disconnecting the identity, disabling or deleting the account, or a password reset
// either stops the sign-in or ends its session.
func (r *ssoRepo) UseIdentity(
	ctx context.Context,
	record *UserIdentityPO,
	now time.Time,
	fn func(context.Context, *domain.User) error,
) error {
	db, err := r.requireDB()
	if err != nil {
		return err
	}
	return infradatabase.RunInTransaction(ctx, db, func(ctx context.Context) error {
		tx := infradatabase.ResolveContextDB(ctx, db)
		var account UserPO
		findErr := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&account, record.UserID).Error
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			return domain.ErrSSOExchangeFailed
		}
		if findErr != nil {
			return identityPersistenceError("lock account of", findErr)
		}
		if account.Status != 1 {
			return domain.ErrAccountDisabled
		}
		result := tx.Model(&UserIdentityPO{}).
			Where("provider_slug = ? AND subject = ? AND user_id = ?", record.ProviderSlug, record.Subject, account.ID).
			Update("last_used_at", now)
		if result.Error != nil {
			return identityPersistenceError("record use of", result.Error)
		}
		if result.RowsAffected != 1 {
			return domain.ErrSSOExchangeFailed
		}
		return fn(ctx, account.toDomain())
	})
}

// ConnectIdentity attaches an identity to the account behind an active session. An identity never
// moves between accounts, and an account holds at most one connected identity per provider.
func (r *ssoRepo) ConnectIdentity(
	ctx context.Context,
	record *UserIdentityPO,
	sessionID string,
	now time.Time,
) (*UserIdentityPO, error) {
	db, err := r.requireDB()
	if err != nil {
		return nil, err
	}
	users := NewRepository(db)
	connected := record
	err = users.withLockedAccount(ctx, record.UserID, func(ctx context.Context) error {
		// Password reset, disabling, and deletion revoke sessions under the same lock, so a flow
		// that was in flight cannot add an identity after them.
		if activeErr := users.verifySession(ctx, sessionID, now); activeErr != nil {
			return activeErr
		}
		existing, findErr := r.FindUserIdentity(ctx, record.ProviderSlug, record.Subject)
		if findErr != nil {
			return findErr
		}
		if existing != nil {
			if existing.UserID != record.UserID {
				return domain.ErrIdentityAlreadyLinked
			}
			connected = existing
			return nil
		}
		tx := infradatabase.ResolveContextDB(ctx, db)
		var sameProvider int64
		countErr := tx.Model(&UserIdentityPO{}).
			Where("user_id = ? AND provider_slug = ?", record.UserID, record.ProviderSlug).Count(&sameProvider).Error
		if countErr != nil {
			return identityPersistenceError("count", countErr)
		}
		if sameProvider > 0 {
			return domain.ErrIdentityProviderConnected
		}
		record.LinkOrigin = identityOriginConnected
		// DO NOTHING: another account may store the same identity at this moment.
		result := tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "provider_slug"}, {Name: "subject"}}, DoNothing: true,
		}).Create(record)
		if result.Error != nil {
			return identityPersistenceError("connect", result.Error)
		}
		if result.RowsAffected != 1 {
			return domain.ErrIdentityAlreadyLinked
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return connected, nil
}

// ListIdentities returns the account's identities, newest first.
func (r *ssoRepo) ListIdentities(ctx context.Context, userID uint, limit int) ([]UserIdentityPO, error) {
	db, err := r.requireDB()
	if err != nil {
		return nil, err
	}
	var records []UserIdentityPO
	err = db.WithContext(ctx).Where("user_id = ?", userID).
		Order("created_at DESC, id DESC").Limit(limit).Find(&records).Error
	if err != nil {
		return nil, identityPersistenceError("list", err)
	}
	return records, nil
}

// DisconnectIdentity removes one of the account's identities unless requireWayIn, which runs after
// the removal in the same transaction, refuses the result. An unknown and a foreign ID are the same
// ErrNotFound.
func (r *ssoRepo) DisconnectIdentity(
	ctx context.Context,
	userID, id uint,
	requireWayIn func(context.Context, uint) error,
) (*UserIdentityPO, error) {
	db, err := r.requireDB()
	if err != nil {
		return nil, err
	}
	var removed UserIdentityPO
	err = NewRepository(db).withLockedAccount(ctx, userID, func(ctx context.Context) error {
		result := infradatabase.ResolveContextDB(ctx, db).
			Clauses(clause.Returning{}).
			Where("id = ? AND user_id = ?", id, userID).
			Delete(&removed)
		if result.Error != nil {
			return identityPersistenceError("disconnect", result.Error)
		}
		if result.RowsAffected != 1 {
			return domain.ErrNotFound
		}
		return requireWayIn(ctx, userID)
	})
	if err != nil {
		return nil, err
	}
	return &removed, nil
}

// deleteUserIdentitiesDB removes every identity of a deleted account and every flow it has open.
func deleteUserIdentitiesDB(tx *gorm.DB, userID uint) error {
	for _, record := range []any{&UserIdentityPO{}, &SSOOIDCStatePO{}} {
		if err := tx.Where("user_id = ?", userID).Delete(record).Error; err != nil {
			return identityPersistenceError("delete account", err)
		}
	}
	return nil
}

// deleteUnprovenIdentitiesDB removes the identities that say nothing about who holds the account's
// address, and every connect flow it has open. The caller's transaction must hold the user row.
func deleteUnprovenIdentitiesDB(tx *gorm.DB, userID uint) error {
	if err := tx.Where("user_id = ? AND link_origin <> ?", userID, identityOriginVerifiedEmail).
		Delete(&UserIdentityPO{}).Error; err != nil {
		return identityPersistenceError("delete unproven", err)
	}
	if err := tx.Where("user_id = ?", userID).Delete(&SSOOIDCStatePO{}).Error; err != nil {
		return identityPersistenceError("delete flows of", err)
	}
	return nil
}

// pruneSSOStates removes one batch of authorization flows that can no longer be completed.
func (r *repository) pruneSSOStates(ctx context.Context, now time.Time, batch int) error {
	db, err := r.withContext(ctx)
	if err != nil {
		return err
	}
	expired := db.Session(&gorm.Session{NewDB: true}).Model(&SSOOIDCStatePO{}).
		Select("id").Where("expires_at <= ?", now).Order("expires_at").Limit(batch)
	if err := db.Where("id IN (?)", expired).Delete(&SSOOIDCStatePO{}).Error; err != nil {
		return identityPersistenceError("prune flows of", err)
	}
	return nil
}
