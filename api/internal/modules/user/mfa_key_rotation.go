package user

import (
	"context"
	"errors"
	"log/slog"

	"github.com/fastagi/fastbuild/api/internal/capabilities/crypto"
	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
)

const maxMFASecretReencryptionBatch = 1000

var errMFAKeyUnavailable = errors.New("MFA encryption key is not configured")

// mfaSecretRow is one stored MFA secret that is not yet on the current encryption key.
type mfaSecretRow struct {
	ID               uint
	SecretCiphertext string
}

// mfaSecretRotationStore is the persistence seam for moving MFA secrets to the current key.
type mfaSecretRotationStore interface {
	// ListMFASecretsNotOnKey returns up to limit rows after afterID, in ID order, whose ciphertext
	// does not start with currentPrefix.
	ListMFASecretsNotOnKey(ctx context.Context, afterID uint, currentPrefix string, limit int) ([]mfaSecretRow, error)
	// ReplaceMFASecretCiphertext swaps the ciphertext only if it still equals old.
	ReplaceMFASecretCiphertext(ctx context.Context, id uint, old, replacement string) (bool, error)
}

var _ domain.MFASecretReencrypter = (*mfaService)(nil)

// newMFAKeyRing builds the MFA key ring from validated configuration. It returns nil, which keeps
// MFA unavailable, when no key is configured or the keys are unusable.
func newMFAKeyRing(cfg config.AuthenticationConfig) *crypto.KeyRing {
	if cfg.MFAEncryptionKey == "" {
		return nil
	}
	keys, err := crypto.NewKeyRing(cfg.MFAEncryptionKey, cfg.MFAPreviousEncryptionKeys...)
	if err != nil {
		slog.Error("user.mfa_key_ring_invalid", "error", err.Error())
		return nil
	}
	return keys
}

// decryptSecret decrypts a stored MFA secret. A secret no configured key can read fails closed as
// service-unavailable; the log names the cause so an operator can restore the missing key.
func (s *mfaService) decryptSecret(ctx context.Context, method *UserMFAMethodPO) (string, error) {
	secret, err := decryptMFASecret(s.keys, method.SecretCiphertext)
	if err != nil {
		slog.ErrorContext(ctx, "user.mfa_secret_decrypt_failed",
			"user_id", method.UserID,
			"reason", mfaDecryptFailureReason(err),
		)
		return "", domain.ErrServiceUnavailable
	}
	return secret, nil
}

func mfaDecryptFailureReason(err error) string {
	switch {
	case errors.Is(err, crypto.ErrUnknownKey):
		return "unknown_key"
	case errors.Is(err, crypto.ErrInvalidCiphertext):
		return "invalid_ciphertext"
	case errors.Is(err, errMFAKeyUnavailable):
		return "key_not_configured"
	default:
		return "authentication_failed"
	}
}

// ReencryptMFASecrets moves one batch of stored MFA secrets to the current key. Rows already on
// the current key are never read, so repeating the call is a no-op. Each row is replaced with a
// compare-and-swap on its previous ciphertext, so a concurrent enrollment is never overwritten.
func (s *mfaService) ReencryptMFASecrets(
	ctx context.Context,
	request domain.SecretReencryptionRequest,
) (*domain.SecretReencryptionResult, error) {
	if s == nil || s.keys == nil || s.rotation == nil {
		return nil, domain.ErrServiceUnavailable
	}
	if request.Batch < 1 || request.Batch > maxMFASecretReencryptionBatch || request.AfterID > uint64(^uint(0)) {
		return nil, domain.ErrInvalidInput
	}
	rows, err := s.rotation.ListMFASecretsNotOnKey(ctx, uint(request.AfterID), s.keys.CurrentPrefix(), request.Batch)
	if err != nil {
		return nil, err
	}
	result := &domain.SecretReencryptionResult{
		Examined:    len(rows),
		NextAfterID: request.AfterID,
		Done:        len(rows) < request.Batch,
	}
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		replacement, changed, reencryptErr := s.keys.ReencryptString(row.SecretCiphertext)
		switch {
		case reencryptErr != nil:
			result.Failed++
			slog.WarnContext(ctx, "user.mfa_secret_reencrypt_failed",
				"mfa_method_id", row.ID,
				"reason", mfaDecryptFailureReason(reencryptErr),
			)
		case !changed:
			// The store filters these out; nothing to do if one slips through.
		case request.DryRun:
			result.Reencrypted++
		default:
			replaced, replaceErr := s.rotation.ReplaceMFASecretCiphertext(ctx, row.ID, row.SecretCiphertext, replacement)
			if replaceErr != nil {
				return result, replaceErr
			}
			if replaced {
				result.Reencrypted++
			} else {
				result.Conflicts++
			}
		}
		result.NextAfterID = uint64(row.ID)
	}
	return result, nil
}

func (r *mfaRepo) ListMFASecretsNotOnKey(
	ctx context.Context,
	afterID uint,
	currentPrefix string,
	limit int,
) ([]mfaSecretRow, error) {
	db, err := r.requireDB()
	if err != nil {
		return nil, err
	}
	if currentPrefix == "" || limit < 1 {
		return nil, domain.ErrInvalidInput
	}
	var rows []mfaSecretRow
	err = db.WithContext(ctx).
		Model(&UserMFAMethodPO{}).
		Select("id", "secret_ciphertext").
		Where("id > ? AND secret_ciphertext <> '' AND left(secret_ciphertext, ?) <> ?",
			afterID, len(currentPrefix), currentPrefix).
		Order("id ASC").
		Limit(limit).
		Scan(&rows).Error
	return rows, err
}

func (r *mfaRepo) ReplaceMFASecretCiphertext(ctx context.Context, id uint, old, replacement string) (bool, error) {
	db, err := r.requireDB()
	if err != nil {
		return false, err
	}
	if id == 0 || old == "" || replacement == "" {
		return false, domain.ErrInvalidInput
	}
	// UpdateColumn leaves updated_at alone: the factor itself did not change.
	result := db.WithContext(ctx).
		Model(&UserMFAMethodPO{}).
		Where("id = ? AND secret_ciphertext = ?", id, old).
		UpdateColumn("secret_ciphertext", replacement)
	return result.RowsAffected == 1, result.Error
}
