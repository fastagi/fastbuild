package user

import (
	"context"
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/fastagi/fastbuild/api/internal/domain"
	infradatabase "github.com/fastagi/fastbuild/api/internal/infra/database"
)

type ssoPurpose string

const (
	ssoPurposeSignIn  ssoPurpose = "sign_in"
	ssoPurposeConnect ssoPurpose = "connect"
)

// How an identity came to belong to its account. Only a verified address survives a password reset:
// the other two may have been added by someone the reset is meant to lock out.
const (
	// identityOriginVerifiedEmail: the provider vouched for the account's own address.
	identityOriginVerifiedEmail = "verified_email"
	// identityOriginUnproven: the identity created the account, with an address nobody vouched for.
	identityOriginUnproven = "unproven"
	// identityOriginConnected: a signed-in person connected it.
	identityOriginConnected = "connected"
)

// errIdentityConflict reports that another request, or a deleted account, holds the address or the
// identity a sign-in was about to store.
var errIdentityConflict = errors.New("identity or address is already taken")

// SSOOIDCStatePO stores one short-lived single-use authorization flow. It is bound to the browser
// that started it and to its purpose; a connect flow also to the account and session.
type SSOOIDCStatePO struct {
	ID           string `gorm:"size:32;primaryKey"`
	ProviderSlug string
	StateHash    string

	BrowserTokenHash string
	Purpose          string
	UserID           *uint
	SessionID        *string

	Nonce        string
	CodeVerifier string
	RedirectURI  string
	ExpiresAt    time.Time
	UsedAt       *time.Time
	CreatedAt    time.Time
}

// ssoStateKey is everything a callback must match before its state is spent.
type ssoStateKey struct {
	ProviderSlug     string
	StateHash        string
	BrowserTokenHash string
	Purpose          ssoPurpose
	UserID           uint
	SessionID        string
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
	// Label is the provider's public user name, for providers that have one.
	Label      string
	LinkOrigin string
	LastUsedAt *time.Time
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// TableName specifies the linked identity table name.
func (UserIdentityPO) TableName() string {
	return "user_identities"
}

type ssoRepository interface {
	CreateOIDCState(ctx context.Context, record *SSOOIDCStatePO) error
	ConsumeOIDCState(ctx context.Context, key ssoStateKey, now time.Time) (*SSOOIDCStatePO, error)
	FindUserIdentity(ctx context.Context, providerSlug, subject string) (*UserIdentityPO, error)
	ProvisionUser(ctx context.Context, user *domain.User, record *UserIdentityPO, emailVerified bool) error
	LinkExistingUser(
		ctx context.Context,
		record *UserIdentityPO,
		replacementPasswordHash string,
		now time.Time,
		revoke func(context.Context, uint, time.Time) error,
	) (bool, error)
	UseIdentity(ctx context.Context, record *UserIdentityPO, now time.Time, fn func(context.Context, *domain.User) error) error
	ConnectIdentity(ctx context.Context, record *UserIdentityPO, sessionID string, now time.Time) (*UserIdentityPO, error)
	ListIdentities(ctx context.Context, userID uint, limit int) ([]UserIdentityPO, error)
	DisconnectIdentity(
		ctx context.Context,
		userID, id uint,
		requireWayIn func(context.Context, uint) error,
	) (*UserIdentityPO, error)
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

// ConsumeOIDCState spends the state that matches key and returns it. A state from another browser,
// purpose, account, or session is the same error as an unknown or used one, and stays unspent, so
// whoever holds only the state cannot end the flow of its owner.
func (r *ssoRepo) ConsumeOIDCState(ctx context.Context, key ssoStateKey, now time.Time) (*SSOOIDCStatePO, error) {
	db, err := r.requireDB()
	if err != nil {
		return nil, err
	}
	if key.BrowserTokenHash == "" {
		return nil, domain.ErrSSOStateInvalid
	}
	var consumed SSOOIDCStatePO
	query := db.WithContext(ctx).Model(&consumed).
		Clauses(clause.Returning{}).
		Where("provider_slug = ? AND state_hash = ? AND browser_token_hash = ? AND purpose = ?",
			key.ProviderSlug, key.StateHash, key.BrowserTokenHash, string(key.Purpose)).
		Where("used_at IS NULL AND expires_at > ?", now)
	if key.Purpose == ssoPurposeSignIn {
		query = query.Where("user_id IS NULL AND session_id IS NULL")
	} else {
		query = query.Where("user_id = ? AND session_id = ?", key.UserID, key.SessionID)
	}
	result := query.Update("used_at", now)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected != 1 {
		return nil, domain.ErrSSOStateInvalid
	}
	return &consumed, nil
}

func (r *ssoRepo) FindUserIdentity(ctx context.Context, providerSlug, subject string) (*UserIdentityPO, error) {
	db, err := r.requireDB()
	if err != nil {
		return nil, err
	}
	var po UserIdentityPO
	err = infradatabase.ResolveContextDB(ctx, db).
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

// ProvisionUser creates an account and its identity together, so a failure leaves neither.
func (r *ssoRepo) ProvisionUser(
	ctx context.Context,
	user *domain.User,
	record *UserIdentityPO,
	emailVerified bool,
) error {
	db, err := r.requireDB()
	if err != nil {
		return err
	}
	return identityConflict(infradatabase.RunInTransaction(ctx, db, func(ctx context.Context) error {
		po := newUserPO(user)
		po.PasswordUnusable = true
		if createErr := infradatabase.ResolveContextDB(ctx, db).Create(po).Error; createErr != nil {
			return createErr
		}
		user.ID, user.CreatedAt, user.UpdatedAt = po.ID, po.CreatedAt, po.UpdatedAt
		record.UserID = po.ID
		return r.LinkNewUser(ctx, record, emailVerified)
	}))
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
	return infradatabase.RunInTransaction(ctx, db, func(ctx context.Context) error {
		tx := infradatabase.ResolveContextDB(ctx, db)
		record.LinkOrigin = identityOriginUnproven
		if emailVerified {
			record.LinkOrigin = identityOriginVerifiedEmail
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
		if account.Status != 1 {
			return domain.ErrAccountDisabled
		}
		if !strings.EqualFold(account.Email, record.Email) {
			// The address moved to another account after it was looked up.
			return errIdentityConflict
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
		record.LinkOrigin = identityOriginVerifiedEmail
		return tx.Create(record).Error
	})
	if err != nil {
		return false, identityConflict(err)
	}
	return discarded, nil
}

// discardUserCredentialsDB removes every way into an account that this starter owns and marks the
// address as proven for its new holder.
func discardUserCredentialsDB(tx *gorm.DB, userID uint, replacementPasswordHash string, now time.Time) error {
	if err := tx.Model(&UserPO{}).Where("id = ?", userID).Updates(map[string]any{
		"password":          replacementPasswordHash,
		"password_unusable": true,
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
		&SSOOIDCStatePO{},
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
