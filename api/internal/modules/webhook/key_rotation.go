package webhook

import (
	"context"
	"errors"
	"log/slog"

	"github.com/fastagi/fastbuild/api/internal/capabilities/crypto"
	"github.com/fastagi/fastbuild/api/internal/domain"
)

const (
	maxSecretReencryptionBatch = 1000

	endpointSecretColumn         = "secret_ciphertext"
	endpointPreviousSecretColumn = "previous_secret_ciphertext"
)

// endpointSecretRow carries the encrypted signing secrets of one endpoint that has at least one
// secret not yet on the current encryption key.
type endpointSecretRow struct {
	ID                       uint
	SecretCiphertext         string
	PreviousSecretCiphertext string
}

// secretRotationStore is the persistence seam for moving signing secrets to the current key.
type secretRotationStore interface {
	// ListEndpointSecretsNotOnKey returns up to limit endpoints after afterID, in ID order, with a
	// stored secret that does not start with currentPrefix.
	ListEndpointSecretsNotOnKey(ctx context.Context, afterID uint, currentPrefix string, limit int) ([]endpointSecretRow, error)
	// ReplaceEndpointSecretCiphertext swaps one secret column only if it still equals old.
	ReplaceEndpointSecretCiphertext(ctx context.Context, id uint, column, old, replacement string) (bool, error)
}

var (
	_ domain.WebhookSecretReencrypter = (*service)(nil)
	_ secretRotationStore             = (*repository)(nil)
)

// ReencryptWebhookSecrets moves one batch of stored signing secrets to the current encryption
// key. The signing secrets themselves do not change, so receivers are unaffected. Secrets already
// on the current key are never read, so repeating the call is a no-op. Each secret is replaced
// with a compare-and-swap on its previous ciphertext, so a concurrent secret rotation, delete, or
// prune is never overwritten. Counts are in secrets; an endpoint can hold two.
func (s *service) ReencryptWebhookSecrets(
	ctx context.Context,
	request domain.SecretReencryptionRequest,
) (*domain.SecretReencryptionResult, error) {
	if s == nil || !s.enabled || s.secrets == nil || s.secrets.CurrentPrefix() == "" {
		return nil, domain.ErrServiceUnavailable
	}
	rotation, ok := s.store.(secretRotationStore)
	if !ok {
		return nil, domain.ErrServiceUnavailable
	}
	if request.Batch < 1 || request.Batch > maxSecretReencryptionBatch || request.AfterID > uint64(^uint(0)) {
		return nil, domain.ErrInvalidInput
	}
	rows, err := rotation.ListEndpointSecretsNotOnKey(ctx, uint(request.AfterID), s.secrets.CurrentPrefix(), request.Batch)
	if err != nil {
		return nil, err
	}
	result := &domain.SecretReencryptionResult{
		NextAfterID: request.AfterID,
		Done:        len(rows) < request.Batch,
	}
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		for _, secret := range []struct{ column, ciphertext string }{
			{endpointSecretColumn, row.SecretCiphertext},
			{endpointPreviousSecretColumn, row.PreviousSecretCiphertext},
		} {
			if secret.ciphertext == "" {
				continue
			}
			replacement, changed, reencryptErr := s.secrets.Reencrypt(secret.ciphertext)
			if reencryptErr == nil && !changed {
				continue
			}
			result.Examined++
			switch {
			case reencryptErr != nil:
				result.Failed++
				slog.WarnContext(ctx, "webhook.secret_reencrypt_failed",
					"endpoint_id", row.ID,
					"column", secret.column,
					"reason", secretDecryptFailureReason(reencryptErr),
				)
			case request.DryRun:
				result.Reencrypted++
			default:
				replaced, replaceErr := rotation.ReplaceEndpointSecretCiphertext(
					ctx, row.ID, secret.column, secret.ciphertext, replacement,
				)
				if replaceErr != nil {
					return result, replaceErr
				}
				if replaced {
					result.Reencrypted++
				} else {
					result.Conflicts++
				}
			}
		}
		result.NextAfterID = uint64(row.ID)
	}
	return result, nil
}

// decryptSigningSecret decrypts a stored signing secret for delivery. A secret no configured key can
// read fails closed; the log names the cause so an operator can restore the missing key.
func (s *service) decryptSigningSecret(ctx context.Context, endpointID uint, column, ciphertext string) ([]byte, error) {
	key, err := s.secrets.Decrypt(ciphertext)
	if err != nil {
		slog.ErrorContext(ctx, "webhook.secret_decrypt_failed",
			"endpoint_id", endpointID,
			"column", column,
			"reason", secretDecryptFailureReason(err),
		)
		return nil, err
	}
	return key, nil
}

func secretDecryptFailureReason(err error) string {
	switch {
	case errors.Is(err, crypto.ErrUnknownKey):
		return "unknown_key"
	case errors.Is(err, crypto.ErrInvalidCiphertext):
		return "invalid_ciphertext"
	default:
		return "authentication_failed"
	}
}

// ListEndpointSecretsNotOnKey scans every organization: an encryption key belongs to the
// deployment, not to one organization. Deleted endpoints are included so that no stored
// ciphertext is left on a retired key.
//
//archlint:cross-organization deployment-wide encryption key rotation
func (r *repository) ListEndpointSecretsNotOnKey(
	ctx context.Context,
	afterID uint,
	currentPrefix string,
	limit int,
) ([]endpointSecretRow, error) {
	db, err := r.withContext(ctx)
	if err != nil {
		return nil, err
	}
	if currentPrefix == "" || limit < 1 {
		return nil, domain.ErrInvalidInput
	}
	var rows []endpointSecretRow
	err = db.Unscoped().
		Model(&EndpointPO{}).
		Select("id", endpointSecretColumn, endpointPreviousSecretColumn).
		Where("id > ?", afterID).
		Where(`(secret_ciphertext <> '' AND left(secret_ciphertext, ?) <> ?)
			OR (previous_secret_ciphertext <> '' AND left(previous_secret_ciphertext, ?) <> ?)`,
			len(currentPrefix), currentPrefix, len(currentPrefix), currentPrefix).
		Order("id ASC").
		Limit(limit).
		Scan(&rows).Error
	return rows, err
}

// ReplaceEndpointSecretCiphertext rewrites one ciphertext column in place. It deliberately leaves
// version, secret_version, and updated_at alone: the endpoint and its signing secret are unchanged,
// so API clients holding the current version must not see a conflict.
//
//archlint:cross-organization deployment-wide encryption key rotation
func (r *repository) ReplaceEndpointSecretCiphertext(
	ctx context.Context,
	id uint,
	column string,
	old string,
	replacement string,
) (bool, error) {
	db, err := r.withContext(ctx)
	if err != nil {
		return false, err
	}
	if id == 0 || old == "" || replacement == "" ||
		(column != endpointSecretColumn && column != endpointPreviousSecretColumn) {
		return false, domain.ErrInvalidInput
	}
	result := db.Unscoped().
		Model(&EndpointPO{}).
		Where("id = ?", id).
		Where(column+" = ?", old).
		UpdateColumn(column, replacement)
	return result.RowsAffected == 1, result.Error
}
