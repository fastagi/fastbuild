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

// SSOOIDCStatePO stores one short-lived single-use OIDC PKCE state/nonce record.
type SSOOIDCStatePO struct {
	ID           string `gorm:"size:32;primaryKey"`
	ProviderSlug string
	StateHash    string
	Nonce        string
	CodeVerifier string
	RedirectURI  string
	ExpiresAt    time.Time
	UsedAt       *time.Time
	CreatedAt    time.Time
}

// TableName specifies the OIDC state table name.
func (SSOOIDCStatePO) TableName() string {
	return "sso_oidc_states"
}

// UserIdentityPO links an external OIDC provider subject to a local user account.
type UserIdentityPO struct {
	ID           uint `gorm:"primaryKey"`
	UserID       uint
	ProviderSlug string
	Subject      string
	Email        string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// TableName specifies the linked identity table name.
func (UserIdentityPO) TableName() string {
	return "user_identities"
}

type ssoRepository interface {
	CreateOIDCState(ctx context.Context, record *SSOOIDCStatePO) error
	ConsumeOIDCState(ctx context.Context, providerSlug, stateHash string, now time.Time) (*SSOOIDCStatePO, error)
	FindUserIdentity(ctx context.Context, providerSlug, subject string) (*UserIdentityPO, error)
	LinkNewUser(ctx context.Context, record *UserIdentityPO, emailVerified bool) error
	LinkExistingUser(
		ctx context.Context,
		record *UserIdentityPO,
		replacementPasswordHash string,
		now time.Time,
		revoke func(context.Context, uint, time.Time) error,
	) (bool, error)
}

type ssoRepo struct {
	db *gorm.DB
}

// NewSSORepository creates the GORM-backed SSO repository.
func NewSSORepository(db *gorm.DB) *ssoRepo {
	return &ssoRepo{db: db}
}

func (r *ssoRepo) requireDB() (*gorm.DB, error) {
	if r == nil || r.db == nil {
		return nil, domain.ErrServiceUnavailable
	}
	return r.db, nil
}

func (r *ssoRepo) CreateOIDCState(ctx context.Context, record *SSOOIDCStatePO) error {
	db, err := r.requireDB()
	if err != nil {
		return err
	}
	return db.WithContext(ctx).Create(record).Error
}

// ConsumeOIDCState atomically marks a matching unused, unexpired OIDC state as consumed and returns it.
func (r *ssoRepo) ConsumeOIDCState(ctx context.Context, providerSlug, stateHash string, now time.Time) (*SSOOIDCStatePO, error) {
	db, err := r.requireDB()
	if err != nil {
		return nil, err
	}
	var consumed SSOOIDCStatePO
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&SSOOIDCStatePO{}).
			Where("provider_slug = ? AND state_hash = ? AND used_at IS NULL AND expires_at > ?", providerSlug, stateHash, now).
			Update("used_at", now)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return domain.ErrSSOStateInvalid
		}
		return tx.Where("provider_slug = ? AND state_hash = ?", providerSlug, stateHash).First(&consumed).Error
	})
	if err != nil {
		return nil, err
	}
	return &consumed, nil
}

func (r *ssoRepo) FindUserIdentity(ctx context.Context, providerSlug, subject string) (*UserIdentityPO, error) {
	db, err := r.requireDB()
	if err != nil {
		return nil, err
	}
	var po UserIdentityPO
	err = db.WithContext(ctx).
		Where("provider_slug = ? AND subject = ?", providerSlug, subject).
		First(&po).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &po, nil
}

// LinkNewUser attaches an identity to the account just provisioned for it. The address counts as
// proven only when the provider vouches for it.
func (r *ssoRepo) LinkNewUser(ctx context.Context, record *UserIdentityPO, emailVerified bool) error {
	db, err := r.requireDB()
	if err != nil {
		return err
	}
	if record == nil || record.UserID == 0 {
		return domain.ErrInvalidInput
	}
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if emailVerified {
			if updateErr := tx.Model(&UserPO{}).Where("id = ?", record.UserID).
				Update("email_verified_at", record.CreatedAt).Error; updateErr != nil {
				return updateErr
			}
		}
		return tx.Create(record).Error
	})
}

// LinkExistingUser attaches a verified identity to an account that already exists with the same
// email address. An account whose address was never proven may have been registered by someone
// else to capture this sign-in, so every credential it held is discarded in the same transaction:
// the password is replaced, sessions are revoked, MFA enrollment, passkeys, and other linked
// identities are removed, and revoke discards credentials that other starters own. It reports whether
// credentials were discarded.
func (r *ssoRepo) LinkExistingUser(
	ctx context.Context,
	record *UserIdentityPO,
	replacementPasswordHash string,
	now time.Time,
	revoke func(context.Context, uint, time.Time) error,
) (bool, error) {
	db, err := r.requireDB()
	if err != nil {
		return false, err
	}
	if record == nil || record.UserID == 0 || replacementPasswordHash == "" || revoke == nil {
		return false, domain.ErrInvalidInput
	}
	discarded := false
	err = infradatabase.RunInTransaction(ctx, db, func(transactionContext context.Context) error {
		tx := infradatabase.ResolveContextDB(transactionContext, db)
		var account UserPO
		if findErr := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&account, record.UserID).Error; findErr != nil {
			if errors.Is(findErr, gorm.ErrRecordNotFound) {
				return domain.ErrUserNotFound
			}
			return findErr
		}
		if account.EmailVerifiedAt == nil {
			discarded = true
			if discardErr := discardUserCredentialsDB(tx, account.ID, replacementPasswordHash, now); discardErr != nil {
				return discardErr
			}
			if revokeErr := revoke(transactionContext, account.ID, now); revokeErr != nil {
				return revokeErr
			}
		}
		return tx.Create(record).Error
	})
	if err != nil {
		return false, err
	}
	return discarded, nil
}

// discardUserCredentialsDB removes every way into an account that this starter owns and marks the
// address as proven for its new holder.
func discardUserCredentialsDB(tx *gorm.DB, userID uint, replacementPasswordHash string, now time.Time) error {
	if err := tx.Model(&UserPO{}).Where("id = ?", userID).Updates(map[string]any{
		"password":          replacementPasswordHash,
		"email_verified_at": now,
		"updated_at":        now,
	}).Error; err != nil {
		return err
	}
	if err := revokeUserSessionsDB(tx, userID, now, sessionRevocationIdentityLinked); err != nil {
		return err
	}
	for _, credential := range []any{
		&UserIdentityPO{},
		&UserMFARecoveryCodePO{},
		&UserMFAMethodPO{},
		&MFAChallengePO{},
		&PasswordResetTokenPO{},
	} {
		if err := tx.Where("user_id = ?", userID).Delete(credential).Error; err != nil {
			return err
		}
	}
	return deleteUserPasskeyIdentityDB(tx, userID)
}
