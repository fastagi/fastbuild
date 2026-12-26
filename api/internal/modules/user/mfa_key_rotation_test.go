package user

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/internal/capabilities/crypto"
	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
	testplatform "github.com/fastagi/fastbuild/api/internal/infra/testing"
)

const (
	mfaOldKey  = "mfa-rotation-old-key-0123456789abcdefgh"
	mfaNewKey  = "mfa-rotation-new-key-0123456789abcdefgh"
	mfaLostKey = "mfa-rotation-lost-key-0123456789abcdefg"
)

var mfaRotationNow = time.Date(2026, time.December, 26, 12, 0, 0, 0, time.UTC)

func mfaRotationService(repo mfaRepository, current string, previous ...string) *mfaService {
	service := NewMFAService(repo, newMockUserRepo(), &stubMFASessionAuthority{}, &config.Config{
		Authentication: config.AuthenticationConfig{
			MFAEncryptionKey:          current,
			MFAPreviousEncryptionKeys: previous,
		},
	})
	service.now = func() time.Time { return mfaRotationNow }
	return service
}

// storeEnabledTOTP stores an enabled factor with the given ciphertext and returns a valid code.
func storeEnabledTOTP(t *testing.T, repo *memoryMFARepo, userID uint, secret, ciphertext string) string {
	t.Helper()
	enrolledAt := mfaRotationNow.Add(-time.Hour)
	repo.methods[userID] = &UserMFAMethodPO{
		ID: userID, UserID: userID, Method: mfaMethodTOTP, SecretCiphertext: ciphertext,
		Enabled: true, EnrolledAt: &enrolledAt,
	}
	code, err := totpCodeAt(secret, mfaRotationNow)
	require.NoError(t, err)
	return code
}

func TestMFAEnrollmentWritesVersionedCiphertextWithTheCurrentKey(t *testing.T) {
	repo := newMemoryMFARepo()
	users := newMockUserRepo()
	users.users[7] = &domain.User{ID: 7, Username: "alice", Email: "alice@example.com", Status: 1}
	service := mfaRotationService(repo, mfaNewKey, mfaOldKey)
	service.users = users

	enrolled, err := service.EnrollTOTP(context.Background(), 7)
	require.NoError(t, err)
	stored := repo.methods[7].SecretCiphertext
	assert.True(t, strings.HasPrefix(stored, "fbk1."+service.keys.CurrentKeyID()+"."))
	assert.NotContains(t, stored, enrolled.Secret)

	// The old key alone cannot read what the current key wrote.
	_, err = decryptMFASecret(mfaRotationService(repo, mfaOldKey).keys, stored)
	assert.ErrorIs(t, err, crypto.ErrUnknownKey)
}

func TestMFAVerifiesSecretsStoredBeforeKeyRings(t *testing.T) {
	secret, err := generateTOTPSecret()
	require.NoError(t, err)
	// Exactly what the pre-key-ring release stored.
	legacy, err := crypto.NewAESEncryptorFromString(mfaOldKey).EncryptString(secret)
	require.NoError(t, err)

	for name, keys := range map[string][]string{
		"unchanged key":            {mfaOldKey},
		"old key kept as previous": {mfaNewKey, mfaOldKey},
	} {
		t.Run(name, func(t *testing.T) {
			repo := newMemoryMFARepo()
			code := storeEnabledTOTP(t, repo, 7, secret, legacy)
			service := mfaRotationService(repo, keys[0], keys[1:]...)
			require.NoError(t, service.VerifyCode(context.Background(), 7, code))
			assert.Equal(t, legacy, repo.methods[7].SecretCiphertext, "verification does not rewrite the stored secret")
		})
	}
}

func TestMFAFailsClosedOnUnknownKeyAndTamperedCiphertext(t *testing.T) {
	secret, err := generateTOTPSecret()
	require.NoError(t, err)
	oldRing, err := crypto.NewKeyRing(mfaOldKey)
	require.NoError(t, err)
	versioned, err := oldRing.EncryptString(secret)
	require.NoError(t, err)
	legacy, err := crypto.NewAESEncryptorFromString(mfaOldKey).EncryptString(secret)
	require.NoError(t, err)
	tampered := versioned[:len(versioned)-4] + "AAAA"
	if tampered == versioned {
		tampered = versioned[:len(versioned)-4] + "BBBB"
	}

	tests := map[string]struct {
		keys       []string
		ciphertext string
		reason     string
	}{
		"old key removed too early, versioned": {keys: []string{mfaNewKey}, ciphertext: versioned, reason: "unknown_key"},
		"old key removed too early, legacy":    {keys: []string{mfaNewKey}, ciphertext: legacy, reason: "authentication_failed"},
		"tampered ciphertext":                  {keys: []string{mfaNewKey, mfaOldKey}, ciphertext: tampered, reason: "authentication_failed"},
		"malformed ciphertext":                 {keys: []string{mfaOldKey}, ciphertext: "not a ciphertext", reason: "invalid_ciphertext"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			repo := newMemoryMFARepo()
			code := storeEnabledTOTP(t, repo, 7, secret, test.ciphertext)
			service := mfaRotationService(repo, test.keys[0], test.keys[1:]...)

			err := service.VerifyCode(context.Background(), 7, code)
			assert.ErrorIs(t, err, domain.ErrServiceUnavailable, "a correct code must not pass without the secret")

			_, decryptErr := decryptMFASecret(service.keys, test.ciphertext)
			require.Error(t, decryptErr)
			assert.Equal(t, test.reason, mfaDecryptFailureReason(decryptErr))
		})
	}
}

func TestNewMFAServiceStaysUnavailableWithUnusableKeys(t *testing.T) {
	unconfigured := mfaRotationService(newMemoryMFARepo(), "")
	assert.Nil(t, unconfigured.keys)
	// Startup validation rejects this; the service still refuses to run on it.
	repeated := mfaRotationService(newMemoryMFARepo(), mfaNewKey, mfaNewKey)
	assert.Nil(t, repeated.keys)
	_, err := repeated.EnrollTOTP(context.Background(), 7)
	assert.ErrorIs(t, err, domain.ErrServiceUnavailable)
	_, err = repeated.ReencryptMFASecrets(context.Background(), domain.SecretReencryptionRequest{Batch: 10})
	assert.ErrorIs(t, err, domain.ErrServiceUnavailable)
}

func TestReencryptMFASecretsMovesEveryStoredSecretToTheCurrentKey(t *testing.T) {
	ctx := context.Background()
	db := testplatform.OpenPostgres(t, nil, &UserMFAMethodPO{})
	repo := NewMFARepository(db)

	oldRing, err := crypto.NewKeyRing(mfaOldKey)
	require.NoError(t, err)
	newRing, err := crypto.NewKeyRing(mfaNewKey)
	require.NoError(t, err)
	lostRing, err := crypto.NewKeyRing(mfaLostKey)
	require.NoError(t, err)

	storedAt := mfaRotationNow.Add(-24 * time.Hour)
	secrets := map[uint]string{}
	store := func(userID uint, encrypt func(string) (string, error)) {
		secret, storeErr := generateTOTPSecret()
		require.NoError(t, storeErr)
		ciphertext, storeErr := encrypt(secret)
		require.NoError(t, storeErr)
		secrets[userID] = secret
		require.NoError(t, db.Create(&UserMFAMethodPO{
			UserID: userID, Method: mfaMethodTOTP, SecretCiphertext: ciphertext, Enabled: true,
			EnrolledAt: &storedAt, LastUsedStep: 42, CreatedAt: storedAt, UpdatedAt: storedAt,
		}).Error)
	}
	legacyEncrypt := crypto.NewAESEncryptorFromString(mfaOldKey).EncryptString
	store(1, legacyEncrypt)          // written before key rings existed
	store(2, oldRing.EncryptString)  // key ring format, old key
	store(3, newRing.EncryptString)  // already on the current key
	store(4, lostRing.EncryptString) // no configured key can read it
	store(5, legacyEncrypt)
	store(6, oldRing.EncryptString)

	load := func() map[uint]UserMFAMethodPO {
		var rows []UserMFAMethodPO
		require.NoError(t, db.Order("id ASC").Find(&rows).Error)
		byUser := make(map[uint]UserMFAMethodPO, len(rows))
		for _, row := range rows {
			byUser[row.UserID] = row
		}
		return byUser
	}
	original := load()

	// Step 1 of a rotation: the new key is current, the old key is previous.
	service := mfaRotationService(repo, mfaNewKey, mfaOldKey)
	drain := func(dryRun bool) (domain.SecretReencryptionResult, int) {
		var total domain.SecretReencryptionResult
		var afterID uint64
		batches := 0
		for {
			result, batchErr := service.ReencryptMFASecrets(ctx, domain.SecretReencryptionRequest{
				AfterID: afterID, Batch: 2, DryRun: dryRun,
			})
			require.NoError(t, batchErr)
			batches++
			total.Examined += result.Examined
			total.Reencrypted += result.Reencrypted
			total.Failed += result.Failed
			total.Conflicts += result.Conflicts
			if result.Done {
				return total, batches
			}
			require.Greater(t, result.NextAfterID, afterID)
			afterID = result.NextAfterID
		}
	}

	dryRun, _ := drain(true)
	assert.Equal(t, domain.SecretReencryptionResult{Examined: 5, Reencrypted: 4, Failed: 1}, dryRun)
	assert.Equal(t, original, load(), "a dry run writes nothing")

	first, batches := drain(false)
	assert.Equal(t, domain.SecretReencryptionResult{Examined: 5, Reencrypted: 4, Failed: 1}, first)
	assert.Equal(t, 3, batches, "five stale rows in batches of two")

	moved := load()
	for _, userID := range []uint{1, 2, 5, 6} {
		assert.True(t, service.keys.IsCurrent(moved[userID].SecretCiphertext))
		assert.NotEqual(t, original[userID].SecretCiphertext, moved[userID].SecretCiphertext)
	}
	assert.Equal(t, original[3], moved[3], "a secret already on the current key is not rewritten")
	assert.Equal(t, original[4], moved[4], "an undecryptable secret is left untouched")
	for userID, row := range moved {
		assert.True(t, row.UpdatedAt.Equal(original[userID].UpdatedAt), "re-encryption is not a factor change")
		assert.Equal(t, original[userID].LastUsedStep, row.LastUsedStep)
		assert.True(t, row.Enabled)
	}

	// Idempotent: a second run finds only the undecryptable secret and changes nothing.
	second, _ := drain(false)
	assert.Equal(t, domain.SecretReencryptionResult{Examined: 1, Failed: 1}, second)
	assert.Equal(t, moved, load())

	// Last step of a rotation: the old key is removed and every re-encrypted factor still verifies.
	after := mfaRotationService(repo, mfaNewKey)
	for _, userID := range []uint{1, 2, 3, 5, 6} {
		require.NoError(t, db.Model(&UserMFAMethodPO{}).Where("user_id = ?", userID).
			UpdateColumn("last_used_step", 0).Error)
		code, codeErr := totpCodeAt(secrets[userID], mfaRotationNow)
		require.NoError(t, codeErr)
		assert.NoError(t, after.VerifyCode(ctx, userID, code), "user %d", userID)
	}
	code, err := totpCodeAt(secrets[4], mfaRotationNow)
	require.NoError(t, err)
	assert.ErrorIs(t, after.VerifyCode(ctx, 4, code), domain.ErrServiceUnavailable)
}

func TestReplaceMFASecretCiphertextIsACompareAndSwap(t *testing.T) {
	ctx := context.Background()
	db := testplatform.OpenPostgres(t, nil, &UserMFAMethodPO{})
	repo := NewMFARepository(db)
	row := UserMFAMethodPO{UserID: 9, Method: mfaMethodTOTP, SecretCiphertext: "enrolled-again"}
	require.NoError(t, db.Create(&row).Error)

	// The user re-enrolled after the re-encryption batch read the row.
	replaced, err := repo.ReplaceMFASecretCiphertext(ctx, row.ID, "stale-read", "re-encrypted")
	require.NoError(t, err)
	assert.False(t, replaced)
	stored, err := repo.GetMFAMethod(ctx, 9, mfaMethodTOTP)
	require.NoError(t, err)
	assert.Equal(t, "enrolled-again", stored.SecretCiphertext)

	replaced, err = repo.ReplaceMFASecretCiphertext(ctx, row.ID, "enrolled-again", "re-encrypted")
	require.NoError(t, err)
	assert.True(t, replaced)

	_, err = repo.ReplaceMFASecretCiphertext(ctx, row.ID, "", "re-encrypted")
	assert.ErrorIs(t, err, domain.ErrInvalidInput)
	_, err = repo.ListMFASecretsNotOnKey(ctx, 0, "", 10)
	assert.ErrorIs(t, err, domain.ErrInvalidInput)
}

// conflictingMFARotationStore reports every row as changed by a concurrent writer.
type conflictingMFARotationStore struct {
	*memoryMFARepo
	rows []mfaSecretRow
}

func (s *conflictingMFARotationStore) ListMFASecretsNotOnKey(context.Context, uint, string, int) ([]mfaSecretRow, error) {
	return s.rows, nil
}

func (s *conflictingMFARotationStore) ReplaceMFASecretCiphertext(context.Context, uint, string, string) (bool, error) {
	return false, nil
}

func TestReencryptMFASecretsCountsConcurrentChangesAndValidatesBatch(t *testing.T) {
	oldRing, err := crypto.NewKeyRing(mfaOldKey)
	require.NoError(t, err)
	ciphertext, err := oldRing.EncryptString("JBSWY3DPEHPK3PXP")
	require.NoError(t, err)
	store := &conflictingMFARotationStore{
		memoryMFARepo: newMemoryMFARepo(),
		rows:          []mfaSecretRow{{ID: 3, SecretCiphertext: ciphertext}},
	}
	service := mfaRotationService(store, mfaNewKey, mfaOldKey)

	result, err := service.ReencryptMFASecrets(context.Background(), domain.SecretReencryptionRequest{Batch: 10})
	require.NoError(t, err)
	assert.Equal(t, &domain.SecretReencryptionResult{Examined: 1, Conflicts: 1, NextAfterID: 3, Done: true}, result)

	for _, batch := range []int{0, -1, maxMFASecretReencryptionBatch + 1} {
		_, err = service.ReencryptMFASecrets(context.Background(), domain.SecretReencryptionRequest{Batch: batch})
		assert.ErrorIs(t, err, domain.ErrInvalidInput)
	}

	// The in-memory repository has no rotation seam: fail closed rather than pretend success.
	_, err = mfaRotationService(newMemoryMFARepo(), mfaNewKey).
		ReencryptMFASecrets(context.Background(), domain.SecretReencryptionRequest{Batch: 10})
	assert.ErrorIs(t, err, domain.ErrServiceUnavailable)
}

// interleavingMFARotationStore runs a concurrent write after a batch is read, before it is replaced.
type interleavingMFARotationStore struct {
	*mfaRepo
	beforeReplace func()
}

func (s *interleavingMFARotationStore) ReplaceMFASecretCiphertext(ctx context.Context, id uint, old, replacement string) (bool, error) {
	if s.beforeReplace != nil {
		s.beforeReplace()
		s.beforeReplace = nil
	}
	return s.mfaRepo.ReplaceMFASecretCiphertext(ctx, id, old, replacement)
}

func TestReencryptMFASecretsKeepsAConcurrentReenrollment(t *testing.T) {
	ctx := context.Background()
	db := testplatform.OpenPostgres(t, nil, &UserMFAMethodPO{})
	// The migrated table has this constraint; enrollment upserts on it.
	require.NoError(t, db.Exec("CREATE UNIQUE INDEX ON user_mfa_methods (user_id, method)").Error)
	store := &interleavingMFARotationStore{mfaRepo: NewMFARepository(db)}
	users := newMockUserRepo()
	users.users[7] = &domain.User{ID: 7, Username: "alice", Email: "alice@example.com", Status: 1}

	before := mfaRotationService(store, mfaOldKey)
	before.users = users
	first, err := before.EnrollTOTP(ctx, 7)
	require.NoError(t, err)

	during := mfaRotationService(store, mfaNewKey, mfaOldKey)
	during.users = users
	// A process still writing with the old key re-enrolls the user mid-batch.
	var second *MFATOTPEnrollResponse
	store.beforeReplace = func() {
		var enrollErr error
		second, enrollErr = before.EnrollTOTP(ctx, 7)
		require.NoError(t, enrollErr)
	}
	result, err := during.ReencryptMFASecrets(ctx, domain.SecretReencryptionRequest{Batch: 10})
	require.NoError(t, err)
	assert.Equal(t, 1, result.Conflicts)
	assert.Zero(t, result.Reencrypted)
	require.NotEqual(t, first.Secret, second.Secret)

	storedSecret := func(service *mfaService) string {
		row, readErr := store.GetMFAMethod(ctx, 7, mfaMethodTOTP)
		require.NoError(t, readErr)
		secret, readErr := decryptMFASecret(service.keys, row.SecretCiphertext)
		require.NoError(t, readErr)
		return secret
	}
	assert.Equal(t, second.Secret, storedSecret(during), "the re-enrollment wins")

	// The next run converts the new enrollment, after which the old key can go.
	result, err = during.ReencryptMFASecrets(ctx, domain.SecretReencryptionRequest{Batch: 10})
	require.NoError(t, err)
	assert.Equal(t, 1, result.Reencrypted)
	assert.Equal(t, second.Secret, storedSecret(mfaRotationService(store, mfaNewKey)))
}
