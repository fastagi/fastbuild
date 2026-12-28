package user

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/fastagi/fastbuild/api/database/migrations"
	testplatform "github.com/fastagi/fastbuild/api/internal/infra/testing"
)

func openSSOLinkDatabase(t *testing.T) *gorm.DB {
	t.Helper()
	db := testplatform.OpenPostgres(t, nil)
	for _, name := range []string{
		"2025_06_18_000000_create_users_table",
		"2026_04_27_000000_create_password_reset_tokens_table",
		"2026_04_27_000001_add_unique_index_to_users_username",
		"2026_04_27_000003_create_authentication_sessions_table",
		"2026_10_04_000000_add_audience_to_authentication_sessions",
		"2026_11_24_000000_add_native_refresh_to_authentication_sessions",
		"2026_11_24_010000_add_mfa_and_sso_tables",
		"2026_12_27_000000_add_user_email_verified_at",
		"2026_12_27_000100_add_authenticated_at_to_authentication_sessions",
		"2026_12_27_050000_add_device_to_authentication_sessions",
		"2026_12_28_000000_create_passkey_tables",
		"2026_12_28_010000_add_social_identity_columns",
	} {
		require.NoError(t, migrations.All()[name].Up(db), name)
	}
	return db
}

func seedAccountWithCredentials(t *testing.T, db *gorm.DB, username string, verifiedAt *time.Time) UserPO {
	t.Helper()
	now := time.Now().UTC()
	account := UserPO{
		Username:        username,
		Email:           username + "@example.com",
		Password:        "hash-chosen-at-registration",
		Status:          1,
		EmailVerifiedAt: verifiedAt,
	}
	require.NoError(t, db.Create(&account).Error)
	require.NoError(t, db.Create(&AuthenticationSessionPO{
		ID: username + "-session", UserID: account.ID, TokenHash: username + "-token",
		ExpiresAt: now.Add(time.Hour), IdleExpiresAt: now.Add(time.Hour), LastSeenAt: now,
	}).Error)
	enrolled := now
	require.NoError(t, db.Create(&UserMFAMethodPO{
		UserID: account.ID, Method: "totp", SecretCiphertext: "ciphertext", Enabled: true, EnrolledAt: &enrolled,
	}).Error)
	require.NoError(t, db.Create(&UserMFARecoveryCodePO{UserID: account.ID, CodeHash: username + "-code"}).Error)
	require.NoError(t, db.Create(&PasswordResetTokenPO{
		UserID: account.ID, TokenHash: username + "-reset", ExpiresAt: now.Add(time.Hour),
	}).Error)
	return account
}

func noRevocation(context.Context, uint, time.Time) error { return nil }

func countRows(t *testing.T, db *gorm.DB, model any, query string, args ...any) int64 {
	t.Helper()
	var count int64
	require.NoError(t, db.Model(model).Where(query, args...).Count(&count).Error)
	return count
}

// An account registered with someone else's address must not survive that person's first single
// sign-on with any credential its creator set up.
func TestLinkingAnUnverifiedAccountDiscardsEveryEarlierCredential(t *testing.T) {
	db := openSSOLinkDatabase(t)
	repo := NewSSORepository(db)
	account := seedAccountWithCredentials(t, db, "squatted", nil)
	now := time.Now().UTC()
	require.NoError(t, repo.LinkNewUser(context.Background(), &UserIdentityPO{
		UserID: account.ID, ProviderSlug: "other", Subject: "squatter", Email: account.Email,
		CreatedAt: now, UpdatedAt: now,
	}, false))

	discarded, err := repo.LinkExistingUser(context.Background(), &UserIdentityPO{
		UserID: account.ID, ProviderSlug: "corp", Subject: "subject-1", Email: account.Email,
		CreatedAt: now, UpdatedAt: now,
	}, "unusable-hash", now, noRevocation)
	require.NoError(t, err)
	assert.True(t, discarded)

	var stored UserPO
	require.NoError(t, db.First(&stored, account.ID).Error)
	assert.Equal(t, "unusable-hash", stored.Password)
	require.NotNil(t, stored.EmailVerifiedAt)

	assert.Zero(t, countRows(t, db, &AuthenticationSessionPO{}, "user_id = ? AND revoked_at IS NULL", account.ID))
	assert.EqualValues(t, 1, countRows(t, db, &AuthenticationSessionPO{},
		"user_id = ? AND revocation_reason = ?", account.ID, sessionRevocationIdentityLinked))
	assert.Zero(t, countRows(t, db, &UserMFAMethodPO{}, "user_id = ?", account.ID))
	assert.Zero(t, countRows(t, db, &UserMFARecoveryCodePO{}, "user_id = ?", account.ID))
	assert.Zero(t, countRows(t, db, &PasswordResetTokenPO{}, "user_id = ?", account.ID))
	assert.EqualValues(t, 1, countRows(t, db, &UserIdentityPO{}, "user_id = ?", account.ID))
	assert.EqualValues(t, 1, countRows(t, db, &UserIdentityPO{}, "user_id = ? AND subject = ?", account.ID, "subject-1"),
		"an identity linked before the address was proven is removed")
}

// A starter that fails to revoke its credentials must leave the account unlinked and unchanged.
func TestLinkingRollsBackWhenAStarterCannotRevokeItsCredentials(t *testing.T) {
	db := openSSOLinkDatabase(t)
	account := seedAccountWithCredentials(t, db, "rollback", nil)
	now := time.Now().UTC()
	failure := errors.New("revocation failed")

	_, err := NewSSORepository(db).LinkExistingUser(context.Background(), &UserIdentityPO{
		UserID: account.ID, ProviderSlug: "corp", Subject: "subject", Email: account.Email,
		CreatedAt: now, UpdatedAt: now,
	}, "unusable-hash", now, func(context.Context, uint, time.Time) error { return failure })
	require.ErrorIs(t, err, failure)

	var stored UserPO
	require.NoError(t, db.First(&stored, account.ID).Error)
	assert.Equal(t, "hash-chosen-at-registration", stored.Password)
	assert.Nil(t, stored.EmailVerifiedAt)
	assert.Zero(t, countRows(t, db, &UserIdentityPO{}, "user_id = ?", account.ID))
}

// A provisioned account is marked only when the provider vouches for the address.
func TestLinkingANewAccountRecordsWhetherTheAddressWasProven(t *testing.T) {
	db := openSSOLinkDatabase(t)
	repo := NewSSORepository(db)
	now := time.Now().UTC()
	for name, verified := range map[string]bool{"vouched": true, "unvouched": false} {
		account := seedAccountWithCredentials(t, db, name, nil)
		require.NoError(t, repo.LinkNewUser(context.Background(), &UserIdentityPO{
			UserID: account.ID, ProviderSlug: "corp", Subject: name, Email: account.Email,
			CreatedAt: now, UpdatedAt: now,
		}, verified))
		assert.Equal(t, verified, countRows(t, db, &UserPO{}, "id = ? AND email_verified_at IS NOT NULL", account.ID) == 1, name)
	}
}

// A holder who already proved the address keeps the password, sessions and MFA they set up.
func TestLinkingAVerifiedAccountKeepsItsCredentials(t *testing.T) {
	db := openSSOLinkDatabase(t)
	repo := NewSSORepository(db)
	verifiedAt := time.Now().UTC().Add(-time.Hour)
	account := seedAccountWithCredentials(t, db, "owner", &verifiedAt)
	now := time.Now().UTC()

	discarded, err := repo.LinkExistingUser(context.Background(), &UserIdentityPO{
		UserID: account.ID, ProviderSlug: "corp", Subject: "subject-2", Email: account.Email,
		CreatedAt: now, UpdatedAt: now,
	}, "unusable-hash", now, noRevocation)
	require.NoError(t, err)
	assert.False(t, discarded)

	var stored UserPO
	require.NoError(t, db.First(&stored, account.ID).Error)
	assert.Equal(t, "hash-chosen-at-registration", stored.Password)
	assert.EqualValues(t, 1, countRows(t, db, &AuthenticationSessionPO{}, "user_id = ? AND revoked_at IS NULL", account.ID))
	assert.EqualValues(t, 1, countRows(t, db, &UserMFAMethodPO{}, "user_id = ?", account.ID))
}

// Finishing a password reset proves the mailbox, so a later single sign-on keeps that password.
func TestCompletingAPasswordResetMarksTheAddressVerified(t *testing.T) {
	db := openSSOLinkDatabase(t)
	account := seedAccountWithCredentials(t, db, "resetter", nil)
	users := NewRepository(db)
	now := time.Now().UTC()

	require.NoError(t, users.ResetPasswordWithToken(context.Background(), "resetter-reset", "hash-after-reset", now))

	var stored UserPO
	require.NoError(t, db.First(&stored, account.ID).Error)
	assert.Equal(t, "hash-after-reset", stored.Password)
	require.NotNil(t, stored.EmailVerifiedAt)
}

// Accounts that proved their address before the column existed are marked by the migration.
func TestEmailVerifiedMigrationMarksAccountsThatAlreadyProvedTheAddress(t *testing.T) {
	db := openSSOLinkDatabase(t)
	migration := migrations.All()["2026_12_27_000000_add_user_email_verified_at"]
	linked := seedAccountWithCredentials(t, db, "linked", nil)
	reset := seedAccountWithCredentials(t, db, "reset", nil)
	plain := seedAccountWithCredentials(t, db, "plain", nil)
	now := time.Now().UTC()
	require.NoError(t, db.Create(&UserIdentityPO{
		UserID: linked.ID, ProviderSlug: "corp", Subject: "s", Email: linked.Email,
		LinkOrigin: identityOriginUnproven, CreatedAt: now, UpdatedAt: now,
	}).Error)
	require.NoError(t, db.Model(&PasswordResetTokenPO{}).Where("user_id = ?", reset.ID).Update("used_at", now).Error)

	require.NoError(t, migration.Down(db))
	require.NoError(t, migration.Up(db))

	verified := func(id uint) bool {
		return countRows(t, db, &UserPO{}, "id = ? AND email_verified_at IS NOT NULL", id) == 1
	}
	assert.False(t, verified(linked.ID), "a stored identity does not say the address was verified")
	assert.True(t, verified(reset.ID))
	assert.False(t, verified(plain.ID))
}
