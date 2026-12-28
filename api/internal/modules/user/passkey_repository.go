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

type passkeyPurpose string

const (
	passkeyPurposeRegister passkeyPurpose = "register"
	passkeyPurposeSignIn   passkeyPurpose = "sign_in"
	passkeyPurposeConfirm  passkeyPurpose = "confirm"
)

// PasskeyUserHandlePO is the random identifier authenticators store for an account.
type PasskeyUserHandlePO struct {
	UserID    uint `gorm:"primaryKey;autoIncrement:false"`
	Handle    []byte
	CreatedAt time.Time
}

// TableName specifies the user handle table name.
func (PasskeyUserHandlePO) TableName() string {
	return "passkey_user_handles"
}

// PasskeyCredentialPO is one registered WebAuthn credential. PublicKey is not a secret.
type PasskeyCredentialPO struct {
	ID             uint `gorm:"primaryKey"`
	UserID         uint
	CredentialID   []byte
	PublicKey      []byte
	SignCount      int64
	Transports     string
	AAGUID         string `gorm:"column:aaguid"`
	BackupEligible bool
	BackupState    bool
	Name           string
	LastUsedAt     *time.Time
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// TableName specifies the credential table name.
func (PasskeyCredentialPO) TableName() string {
	return "passkey_credentials"
}

// PasskeyChallengePO is one ceremony in progress. The caller holds a random token of which only the
// hash is stored.
type PasskeyChallengePO struct {
	ID          string `gorm:"primaryKey"`
	TokenHash   string
	Purpose     string
	UserID      *uint
	SessionID   *string
	SessionData string
	ExpiresAt   time.Time
	UsedAt      *time.Time
	CreatedAt   time.Time
}

// TableName specifies the challenge table name.
func (PasskeyChallengePO) TableName() string {
	return "passkey_challenges"
}

func passkeyPersistenceError(operation string, err error) error {
	return fmt.Errorf("%s passkey: %w", operation, err)
}

func (r *repository) createPasskeyChallenge(ctx context.Context, record *PasskeyChallengePO) error {
	db, err := r.withContext(ctx)
	if err != nil {
		return err
	}
	if err := db.Create(record).Error; err != nil {
		return passkeyPersistenceError("create challenge for", err)
	}
	return nil
}

// consumePasskeyChallenge spends a challenge before anything it authorizes is checked, so one
// challenge allows one attempt however many requests present it at once. Every mismatch, including
// another purpose, account, or session, is the same error and leaves the challenge untouched.
func (r *repository) consumePasskeyChallenge(
	ctx context.Context,
	tokenHash string,
	purpose passkeyPurpose,
	userID uint,
	sessionID string,
	now time.Time,
) (*PasskeyChallengePO, error) {
	db, err := r.withContext(ctx)
	if err != nil {
		return nil, err
	}
	var consumed PasskeyChallengePO
	query := db.Model(&consumed).
		Clauses(clause.Returning{}).
		Where("token_hash = ? AND purpose = ? AND used_at IS NULL AND expires_at > ?", tokenHash, string(purpose), now)
	if purpose == passkeyPurposeSignIn {
		query = query.Where("user_id IS NULL AND session_id IS NULL")
	} else {
		query = query.Where("user_id = ? AND session_id = ?", userID, sessionID)
	}
	result := query.Update("used_at", now)
	if result.Error != nil {
		return nil, passkeyPersistenceError("consume challenge for", result.Error)
	}
	if result.RowsAffected != 1 {
		return nil, domain.ErrPasskeyChallengeInvalid
	}
	return &consumed, nil
}

// ensurePasskeyUserHandle returns the account's handle, storing candidate when it has none yet.
func (r *repository) ensurePasskeyUserHandle(
	ctx context.Context,
	userID uint,
	candidate []byte,
	now time.Time,
) ([]byte, error) {
	db, err := r.withContext(ctx)
	if err != nil {
		return nil, err
	}
	err = db.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "user_id"}}, DoNothing: true}).
		Create(&PasskeyUserHandlePO{UserID: userID, Handle: candidate, CreatedAt: now}).Error
	if err != nil {
		return nil, passkeyPersistenceError("create user handle for", err)
	}
	return r.findPasskeyUserHandle(ctx, userID)
}

func (r *repository) findPasskeyUserHandle(ctx context.Context, userID uint) ([]byte, error) {
	db, err := r.withContext(ctx)
	if err != nil {
		return nil, err
	}
	var record PasskeyUserHandlePO
	err = db.Where("user_id = ?", userID).Take(&record).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, domain.ErrNotFound
	}
	if err != nil {
		return nil, passkeyPersistenceError("find user handle for", err)
	}
	return record.Handle, nil
}

// listPasskeys returns the account's passkeys, newest first. limit is at least the per-account
// maximum, so nothing is cut off.
func (r *repository) listPasskeys(ctx context.Context, userID uint, limit int) ([]PasskeyCredentialPO, error) {
	db, err := r.withContext(ctx)
	if err != nil {
		return nil, err
	}
	var records []PasskeyCredentialPO
	if err := db.Where("user_id = ?", userID).Order("created_at DESC, id DESC").Limit(limit).Find(&records).Error; err != nil {
		return nil, passkeyPersistenceError("list", err)
	}
	return records, nil
}

// findPasskeyOwner resolves which account a credential belongs to. It takes no lock: callers lock
// the account and read the credential again.
func (r *repository) findPasskeyOwner(ctx context.Context, credentialID []byte) (uint, error) {
	db, err := r.withContext(ctx)
	if err != nil {
		return 0, err
	}
	var record PasskeyCredentialPO
	err = db.Select("user_id").Where("credential_id = ?", credentialID).Take(&record).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, domain.ErrNotFound
	}
	if err != nil {
		return 0, passkeyPersistenceError("find owner of", err)
	}
	return record.UserID, nil
}

// withLockedAccount runs fn in a transaction holding the account row, so passkey changes, sign-in,
// password reset, and account administration on one account run one after another.
func (r *repository) withLockedAccount(ctx context.Context, userID uint, fn func(context.Context) error) error {
	if _, err := r.withContext(ctx); err != nil {
		return err
	}
	return infradatabase.RunInTransaction(ctx, r.db, func(ctx context.Context) error {
		if err := lockUserSessions(infradatabase.ResolveContextDB(ctx, r.db), userID); err != nil {
			return err
		}
		return fn(ctx)
	})
}

func (r *repository) createPasskey(ctx context.Context, record *PasskeyCredentialPO) error {
	db, err := r.withContext(ctx)
	if err != nil {
		return err
	}
	// DO NOTHING keeps the surrounding transaction usable when the credential already exists.
	result := db.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "credential_id"}}, DoNothing: true}).Create(record)
	if result.Error != nil {
		return passkeyPersistenceError("create", result.Error)
	}
	if result.RowsAffected != 1 {
		return domain.ErrPasskeyAlreadyRegistered
	}
	return nil
}

func (r *repository) recordPasskeyUse(
	ctx context.Context,
	id uint,
	signCount int64,
	backupState bool,
	now time.Time,
) error {
	db, err := r.withContext(ctx)
	if err != nil {
		return err
	}
	err = db.Model(&PasskeyCredentialPO{}).Where("id = ?", id).Updates(map[string]any{
		"sign_count":   signCount,
		"backup_state": backupState,
		"last_used_at": now,
		"updated_at":   now,
	}).Error
	if err != nil {
		return passkeyPersistenceError("record use of", err)
	}
	return nil
}

// renamePasskey changes one of the account's passkeys. An unknown and a foreign ID are the same
// ErrNotFound.
func (r *repository) renamePasskey(
	ctx context.Context,
	userID, id uint,
	name string,
	now time.Time,
) (*PasskeyCredentialPO, error) {
	db, err := r.withContext(ctx)
	if err != nil {
		return nil, err
	}
	var record PasskeyCredentialPO
	result := db.Model(&record).
		Clauses(clause.Returning{}).
		Where("id = ? AND user_id = ?", id, userID).
		Updates(map[string]any{"name": name, "updated_at": now})
	if result.Error != nil {
		return nil, passkeyPersistenceError("rename", result.Error)
	}
	if result.RowsAffected != 1 {
		return nil, domain.ErrNotFound
	}
	return &record, nil
}

// deletePasskey removes one of the account's passkeys unless requireWayIn, which runs after the
// removal in the same transaction, refuses the result.
func (r *repository) deletePasskey(
	ctx context.Context,
	userID, id uint,
	requireWayIn func(context.Context, uint) error,
) error {
	return r.withLockedAccount(ctx, userID, func(ctx context.Context) error {
		result := infradatabase.ResolveContextDB(ctx, r.db).
			Where("id = ? AND user_id = ?", id, userID).
			Delete(&PasskeyCredentialPO{})
		if result.Error != nil {
			return passkeyPersistenceError("delete", result.Error)
		}
		if result.RowsAffected != 1 {
			return domain.ErrNotFound
		}
		return requireWayIn(ctx, userID)
	})
}

// deleteUserPasskeysDB removes every passkey of the account and every ceremony it has open. The
// caller's transaction must already hold the user row, so no registration can finish in between.
func deleteUserPasskeysDB(tx *gorm.DB, userID uint) error {
	for _, record := range []any{&PasskeyCredentialPO{}, &PasskeyChallengePO{}} {
		if err := tx.Where("user_id = ?", userID).Delete(record).Error; err != nil {
			return passkeyPersistenceError("delete account", err)
		}
	}
	return nil
}

// deleteUserPasskeyIdentityDB is deleteUserPasskeysDB plus the user handle, for an account that is
// deleted or passes to another person.
func deleteUserPasskeyIdentityDB(tx *gorm.DB, userID uint) error {
	if err := deleteUserPasskeysDB(tx, userID); err != nil {
		return err
	}
	if err := tx.Where("user_id = ?", userID).Delete(&PasskeyUserHandlePO{}).Error; err != nil {
		return passkeyPersistenceError("delete user handle for", err)
	}
	return nil
}

// prunePasskeyChallenges removes one batch of ceremonies that can no longer be completed.
func (r *repository) prunePasskeyChallenges(ctx context.Context, now time.Time, batch int) (int64, error) {
	db, err := r.withContext(ctx)
	if err != nil {
		return 0, err
	}
	expired := db.Session(&gorm.Session{NewDB: true}).Model(&PasskeyChallengePO{}).
		Select("id").Where("expires_at <= ?", now).Order("expires_at").Limit(batch)
	result := db.Where("id IN (?)", expired).Delete(&PasskeyChallengePO{})
	if result.Error != nil {
		return 0, passkeyPersistenceError("prune challenges for", result.Error)
	}
	return result.RowsAffected, nil
}
