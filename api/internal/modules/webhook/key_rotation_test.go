package webhook

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/internal/capabilities/crypto"
	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
)

const (
	webhookOldKey  = "webhook-rotation-old-key-0123456789abcdef"
	webhookNewKey  = "webhook-rotation-new-key-0123456789abcdef"
	webhookLostKey = "webhook-rotation-foreign-key-0123456789abc"
)

func webhookRotationConfig(current string, previous ...string) *config.Config {
	return &config.Config{
		Starters: config.StarterConfig{Optional: []string{config.StarterOrganization, config.StarterWebhook}},
		Webhook: config.WebhookConfig{
			EncryptionKey:          current,
			PreviousEncryptionKeys: previous,
			RequestTimeout:         time.Second,
			MaxResponseBytes:       1024,
			SecretOverlap:          24 * time.Hour,
			EventRetention:         30 * 24 * time.Hour,
			AllowInsecureHTTP:      true,
			AllowPrivateTargets:    true,
		},
	}
}

func webhookRotationProtector(t *testing.T, current string, previous ...string) *secretProtector {
	t.Helper()
	protector, err := NewSecretProtector(webhookRotationConfig(current, previous...))
	require.NoError(t, err)
	return protector
}

func webhookRotationService(t *testing.T, store webhookStore, current string, previous ...string) *service {
	t.Helper()
	cfg := webhookRotationConfig(current, previous...)
	catalog, err := NewDefaultCatalog()
	require.NoError(t, err)
	targets := NewTargetPolicy(cfg)
	value := NewService(catalog, store, webhookRotationProtector(t, current, previous...), targets, NewSender(cfg, targets), cfg)
	now := time.Date(2026, time.December, 26, 12, 0, 0, 0, time.UTC)
	value.now = func() time.Time { return now }
	return value
}

func signingKeyBytes(t *testing.T, signingSecret string) []byte {
	t.Helper()
	key, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(signingSecret, webhookSecretPrefix))
	require.NoError(t, err)
	return key
}

func TestSecretProtectorWritesVersionedCiphertextAndReadsLegacyCiphertext(t *testing.T) {
	protector := webhookRotationProtector(t, webhookOldKey)
	material, err := protector.Generate()
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(material.Ciphertext, protector.CurrentPrefix()))
	assert.True(t, strings.HasPrefix(material.Ciphertext, "fbk1."))
	key, err := protector.Decrypt(material.Ciphertext)
	require.NoError(t, err)
	assert.Equal(t, signingKeyBytes(t, material.Plaintext), key)

	// A ciphertext exactly as the pre-key-ring release stored it.
	legacy, err := crypto.NewAESEncryptorFromString(webhookOldKey).EncryptString(material.Plaintext)
	require.NoError(t, err)
	for name, reader := range map[string]*secretProtector{
		"same key":        protector,
		"key is previous": webhookRotationProtector(t, webhookNewKey, webhookOldKey),
	} {
		t.Run(name, func(t *testing.T) {
			key, err := reader.Decrypt(legacy)
			require.NoError(t, err)
			assert.Equal(t, signingKeyBytes(t, material.Plaintext), key)
		})
	}
}

func TestSecretProtectorFailsClosedOnUnknownKeyAndTampering(t *testing.T) {
	writer := webhookRotationProtector(t, webhookOldKey)
	material, err := writer.Generate()
	require.NoError(t, err)
	legacy, err := crypto.NewAESEncryptorFromString(webhookOldKey).EncryptString(material.Plaintext)
	require.NoError(t, err)

	withoutOldKey := webhookRotationProtector(t, webhookNewKey)
	for name, ciphertext := range map[string]string{"versioned": material.Ciphertext, "legacy": legacy} {
		t.Run("unknown key "+name, func(t *testing.T) {
			key, readErr := withoutOldKey.Decrypt(ciphertext)
			assert.ErrorIs(t, readErr, domain.ErrServiceUnavailable)
			assert.Nil(t, key)
			assert.Equal(t, map[string]string{
				"versioned": "unknown_key", "legacy": "authentication_failed",
			}[name], secretDecryptFailureReason(readErr))
			_, _, readErr = withoutOldKey.Reencrypt(ciphertext)
			assert.Error(t, readErr)
		})
	}

	tampered := []byte(material.Ciphertext)
	last := len(tampered) - 3
	if tampered[last] == 'A' {
		tampered[last] = 'B'
	} else {
		tampered[last] = 'A'
	}
	key, err := writer.Decrypt(string(tampered))
	assert.ErrorIs(t, err, domain.ErrServiceUnavailable)
	assert.ErrorIs(t, err, crypto.ErrDecryptionFailed)
	assert.Nil(t, key)
}

func TestNewSecretProtectorRejectsRepeatedKeysWithoutLeakingThem(t *testing.T) {
	_, err := NewSecretProtector(webhookRotationConfig(webhookNewKey, webhookOldKey, webhookOldKey))
	require.ErrorIs(t, err, crypto.ErrKeyRingKey)
	assert.NotContains(t, err.Error(), webhookOldKey)
	assert.NotContains(t, err.Error(), webhookNewKey)
}

func TestReencryptWebhookSecretsMovesEveryStoredSecretToTheCurrentKey(t *testing.T) {
	ctx := context.Background()
	repository, db, organizationID, actorID := newWebhookRepositoryTest(t)
	before := webhookRotationService(t, repository, webhookOldKey)

	create := func(name string) *domain.WebhookEndpointSecret {
		created, err := before.CreateEndpoint(ctx, organizationID, actorID, endpointInput{
			Name: name, URL: "http://127.0.0.1:9/" + name, EventTypes: []string{"webhook.test"},
		})
		require.NoError(t, err)
		return created
	}
	// rotated: current and previous signing secrets, both encrypted with the old key.
	rotatedFirst := create("rotated")
	rotatedSecond, err := before.RotateEndpointSecret(
		ctx, organizationID, rotatedFirst.Endpoint.ID, actorID, rotatedFirst.Endpoint.Version,
	)
	require.NoError(t, err)
	// legacy: a ciphertext exactly as the pre-key-ring release stored it.
	legacy := create("legacy")
	legacyCiphertext, err := crypto.NewAESEncryptorFromString(webhookOldKey).EncryptString(legacy.SigningSecret)
	require.NoError(t, err)
	require.NoError(t, db.Model(&EndpointPO{}).Where("id = ?", legacy.Endpoint.ID).
		UpdateColumn("secret_ciphertext", legacyCiphertext).Error)
	// foreign: encrypted with a key this deployment no longer has.
	foreign := create("foreign")
	foreignCiphertext, err := webhookRotationProtector(t, webhookLostKey).keys.EncryptString(foreign.SigningSecret)
	require.NoError(t, err)
	require.NoError(t, db.Model(&EndpointPO{}).Where("id = ?", foreign.Endpoint.ID).
		UpdateColumn("secret_ciphertext", foreignCiphertext).Error)

	load := func() map[uint]EndpointPO {
		var rows []EndpointPO
		require.NoError(t, db.Order("id ASC").Find(&rows).Error)
		byID := make(map[uint]EndpointPO, len(rows))
		for _, row := range rows {
			byID[row.ID] = row
		}
		return byID
	}
	original := load()

	// Step 1 of a rotation: the new key is current, the old key is previous.
	during := webhookRotationService(t, repository, webhookNewKey, webhookOldKey)
	// A secret written now is already on the current key and must never be touched.
	fresh, err := during.CreateEndpoint(ctx, organizationID, actorID, endpointInput{
		Name: "fresh", URL: "http://127.0.0.1:9/fresh", EventTypes: []string{"webhook.test"},
	})
	require.NoError(t, err)
	original[fresh.Endpoint.ID] = load()[fresh.Endpoint.ID]

	drain := func(dryRun bool) domain.SecretReencryptionResult {
		var total domain.SecretReencryptionResult
		var afterID uint64
		for {
			result, batchErr := during.ReencryptWebhookSecrets(ctx, domain.SecretReencryptionRequest{
				AfterID: afterID, Batch: 1, DryRun: dryRun,
			})
			require.NoError(t, batchErr)
			total.Examined += result.Examined
			total.Reencrypted += result.Reencrypted
			total.Failed += result.Failed
			total.Conflicts += result.Conflicts
			if result.Done {
				return total
			}
			require.Greater(t, result.NextAfterID, afterID)
			afterID = result.NextAfterID
		}
	}

	dryRun := drain(true)
	assert.Equal(t, domain.SecretReencryptionResult{Examined: 4, Reencrypted: 3, Failed: 1}, dryRun)
	assert.Equal(t, original, load(), "a dry run writes nothing")

	first := drain(false)
	assert.Equal(t, domain.SecretReencryptionResult{Examined: 4, Reencrypted: 3, Failed: 1}, first)

	moved := load()
	prefix := during.secrets.CurrentPrefix()
	for _, id := range []uint{rotatedFirst.Endpoint.ID, legacy.Endpoint.ID} {
		assert.True(t, strings.HasPrefix(moved[id].SecretCiphertext, prefix))
		assert.NotEqual(t, original[id].SecretCiphertext, moved[id].SecretCiphertext)
	}
	assert.True(t, strings.HasPrefix(moved[rotatedFirst.Endpoint.ID].PreviousSecretCiphertext, prefix))
	assert.Equal(t, foreignCiphertext, moved[foreign.Endpoint.ID].SecretCiphertext, "an undecryptable secret is left untouched")
	assert.Equal(t, original[fresh.Endpoint.ID], moved[fresh.Endpoint.ID])
	for id, row := range moved {
		assert.Equal(t, original[id].Version, row.Version, "re-encryption is not an endpoint change")
		assert.Equal(t, original[id].SecretVersion, row.SecretVersion)
		assert.Equal(t, original[id].SecretHint, row.SecretHint)
		assert.True(t, original[id].UpdatedAt.Equal(row.UpdatedAt))
	}

	// Idempotent: a second run finds only the undecryptable secret and changes nothing.
	second := drain(false)
	assert.Equal(t, domain.SecretReencryptionResult{Examined: 1, Failed: 1}, second)
	assert.Equal(t, moved, load())

	// Last step of a rotation: the old key is removed. Every re-encrypted signing secret is intact.
	after := webhookRotationProtector(t, webhookNewKey)
	key, err := after.Decrypt(moved[rotatedFirst.Endpoint.ID].SecretCiphertext)
	require.NoError(t, err)
	assert.Equal(t, signingKeyBytes(t, rotatedSecond.SigningSecret), key)
	key, err = after.Decrypt(moved[rotatedFirst.Endpoint.ID].PreviousSecretCiphertext)
	require.NoError(t, err)
	assert.Equal(t, signingKeyBytes(t, rotatedFirst.SigningSecret), key)
	key, err = after.Decrypt(moved[legacy.Endpoint.ID].SecretCiphertext)
	require.NoError(t, err)
	assert.Equal(t, signingKeyBytes(t, legacy.SigningSecret), key)
	_, err = after.Decrypt(original[legacy.Endpoint.ID].SecretCiphertext)
	assert.ErrorIs(t, err, domain.ErrServiceUnavailable, "data left on the old key fails closed once the key is gone")
}

func TestReplaceEndpointSecretCiphertextIsACompareAndSwap(t *testing.T) {
	ctx := context.Background()
	repository, db, organizationID, actorID := newWebhookRepositoryTest(t)
	endpoint := createWebhookRepositoryEndpoint(t, repository, organizationID, actorID, time.Now().UTC())

	// A concurrent writer replaced the secret after the re-encryption batch read it.
	replaced, err := repository.ReplaceEndpointSecretCiphertext(ctx, endpoint.ID, endpointSecretColumn, "stale-read", "re-encrypted")
	require.NoError(t, err)
	assert.False(t, replaced)
	var stored EndpointPO
	require.NoError(t, db.First(&stored, endpoint.ID).Error)
	assert.Equal(t, "encrypted-secret", stored.SecretCiphertext)

	replaced, err = repository.ReplaceEndpointSecretCiphertext(ctx, endpoint.ID, endpointSecretColumn, "encrypted-secret", "re-encrypted")
	require.NoError(t, err)
	assert.True(t, replaced)

	_, err = repository.ReplaceEndpointSecretCiphertext(ctx, endpoint.ID, "url", "a", "b")
	assert.ErrorIs(t, err, domain.ErrInvalidInput)
	_, err = repository.ListEndpointSecretsNotOnKey(ctx, 0, "", 10)
	assert.ErrorIs(t, err, domain.ErrInvalidInput)
}

func TestReencryptWebhookSecretsFailsClosedWhenUnavailable(t *testing.T) {
	ctx := context.Background()
	request := domain.SecretReencryptionRequest{Batch: 10}

	disabled := NewService(nil, nil, nil, nil, nil, &config.Config{})
	_, err := disabled.ReencryptWebhookSecrets(ctx, request)
	assert.ErrorIs(t, err, domain.ErrServiceUnavailable)

	repository, _, _, _ := newWebhookRepositoryTest(t)
	enabled := webhookRotationService(t, repository, webhookNewKey)
	for _, batch := range []int{0, -1, maxSecretReencryptionBatch + 1} {
		_, err = enabled.ReencryptWebhookSecrets(ctx, domain.SecretReencryptionRequest{Batch: batch})
		assert.ErrorIs(t, err, domain.ErrInvalidInput)
	}
}

// interleavingSecretStore runs a concurrent write after a batch is read, before it is replaced.
type interleavingSecretStore struct {
	*repository
	beforeReplace func()
}

func (s *interleavingSecretStore) ReplaceEndpointSecretCiphertext(
	ctx context.Context, id uint, column, old, replacement string,
) (bool, error) {
	if s.beforeReplace != nil {
		s.beforeReplace()
		s.beforeReplace = nil
	}
	return s.repository.ReplaceEndpointSecretCiphertext(ctx, id, column, old, replacement)
}

func TestReencryptWebhookSecretsKeepsAConcurrentSecretRotation(t *testing.T) {
	ctx := context.Background()
	repository, db, organizationID, actorID := newWebhookRepositoryTest(t)
	store := &interleavingSecretStore{repository: repository}
	created, err := webhookRotationService(t, store, webhookOldKey).CreateEndpoint(ctx, organizationID, actorID, endpointInput{
		Name: "raced", URL: "http://127.0.0.1:9/raced", EventTypes: []string{"webhook.test"},
	})
	require.NoError(t, err)

	during := webhookRotationService(t, store, webhookNewKey, webhookOldKey)
	var rotated *domain.WebhookEndpointSecret
	store.beforeReplace = func() {
		var rotateErr error
		rotated, rotateErr = during.RotateEndpointSecret(
			ctx, organizationID, created.Endpoint.ID, actorID, created.Endpoint.Version,
		)
		require.NoError(t, rotateErr)
	}
	result, err := during.ReencryptWebhookSecrets(ctx, domain.SecretReencryptionRequest{Batch: 10})
	require.NoError(t, err)
	assert.Equal(t, 1, result.Conflicts)
	assert.Zero(t, result.Reencrypted)

	requireSecrets := func(protector *secretProtector) {
		var row EndpointPO
		require.NoError(t, db.First(&row, created.Endpoint.ID).Error)
		key, readErr := protector.Decrypt(row.SecretCiphertext)
		require.NoError(t, readErr)
		assert.Equal(t, signingKeyBytes(t, rotated.SigningSecret), key, "the rotated secret wins")
		key, readErr = protector.Decrypt(row.PreviousSecretCiphertext)
		require.NoError(t, readErr)
		assert.Equal(t, signingKeyBytes(t, created.SigningSecret), key)
	}
	requireSecrets(during.secrets)

	// The rotation moved the old-key ciphertext to the previous column; the next run converts it.
	result, err = during.ReencryptWebhookSecrets(ctx, domain.SecretReencryptionRequest{Batch: 10})
	require.NoError(t, err)
	assert.Equal(t, 1, result.Reencrypted)
	requireSecrets(webhookRotationProtector(t, webhookNewKey))
}
