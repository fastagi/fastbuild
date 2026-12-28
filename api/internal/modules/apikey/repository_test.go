package apikey

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/fastagi/fastbuild/api/internal/domain"
	infradatabase "github.com/fastagi/fastbuild/api/internal/infra/database"
	testplatform "github.com/fastagi/fastbuild/api/internal/infra/testing"
)

func newAPIKeyRepositoryTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	return testplatform.OpenPostgres(t, nil, &APIKeyPO{})
}

func TestRepositoryStaleUsageWriteCannotClearRevocation(t *testing.T) {
	db := newAPIKeyRepositoryTestDB(t)
	repo := NewRepository(db)
	key := &domain.APIKey{
		UserID:    7,
		Name:      "deploy",
		KeyPrefix: "fastbuild_test",
		KeyHash:   "hash",
		Scopes:    []string{"models:invoke"},
	}
	require.NoError(t, repo.Create(context.Background(), key))

	stale, err := repo.FindByHash(context.Background(), key.KeyHash)
	require.NoError(t, err)
	revokedAt := time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC)
	changed, err := repo.Revoke(context.Background(), key.UserID, key.ID, revokedAt)
	require.NoError(t, err)
	assert.True(t, changed)

	usedAt := revokedAt.Add(time.Second)
	require.NoError(t, repo.RecordUse(
		context.Background(),
		stale.ID,
		usedAt,
		usedAt.Add(-time.Minute),
	))

	stored, err := repo.FindByHash(context.Background(), key.KeyHash)
	require.NoError(t, err)
	require.NotNil(t, stored.RevokedAt)
	assert.True(t, revokedAt.Equal(*stored.RevokedAt))
	assert.Nil(t, stored.LastUsedAt)
}

func TestAPIKeyScopesUseStructuredStorage(t *testing.T) {
	po, err := newAPIKeyPO(&domain.APIKey{Scopes: []string{"models:invoke", "models:read"}})
	require.NoError(t, err)
	assert.Equal(t, `["models:invoke","models:read"]`, po.Scopes)
}

func TestAPIKeyScopesReadStructuredAndLegacyStorage(t *testing.T) {
	tests := []struct {
		name   string
		stored string
		want   []string
	}{
		{
			name:   "structured",
			stored: `["models:invoke","models:read"]`,
			want:   []string{"models:invoke", "models:read"},
		},
		{
			name:   "legacy comma separated",
			stored: "models:invoke, models:read",
			want:   []string{"models:invoke", "models:read"},
		},
		{
			name:   "empty",
			stored: "",
			want:   []string{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			key, err := (&APIKeyPO{Scopes: tt.stored}).toDomain()
			require.NoError(t, err)
			assert.Equal(t, tt.want, key.Scopes)
		})
	}
}

func TestAPIKeyScopesRejectMalformedStructuredStorage(t *testing.T) {
	_, err := (&APIKeyPO{Scopes: `["models:read"`}).toDomain()
	require.Error(t, err)
}

func TestRepositoryRecordUseIsThrottled(t *testing.T) {
	db := newAPIKeyRepositoryTestDB(t)
	repo := NewRepository(db)
	key := &domain.APIKey{
		UserID:    7,
		Name:      "deploy",
		KeyPrefix: "fastbuild_throttle",
		KeyHash:   "throttle-hash",
		Scopes:    []string{"models:invoke"},
	}
	require.NoError(t, repo.Create(context.Background(), key))

	firstUse := time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC)
	require.NoError(t, repo.RecordUse(context.Background(), key.ID, firstUse, firstUse.Add(-time.Minute)))
	secondUse := firstUse.Add(30 * time.Second)
	require.NoError(t, repo.RecordUse(context.Background(), key.ID, secondUse, secondUse.Add(-time.Minute)))

	stored, err := repo.FindByHash(context.Background(), key.KeyHash)
	require.NoError(t, err)
	require.NotNil(t, stored.LastUsedAt)
	assert.True(t, firstUse.Equal(*stored.LastUsedAt))
}

func TestRepositoryRevokeIsOwnedAndIdempotent(t *testing.T) {
	db := newAPIKeyRepositoryTestDB(t)
	repo := NewRepository(db)
	key := &domain.APIKey{
		UserID:    7,
		Name:      "deploy",
		KeyPrefix: "fastbuild_owned",
		KeyHash:   "owned-hash",
		Scopes:    []string{"models:invoke"},
	}
	require.NoError(t, repo.Create(context.Background(), key))

	_, err := repo.Revoke(context.Background(), 8, key.ID, time.Now())
	assert.ErrorIs(t, err, domain.ErrAPIKeyNotFound)

	revokedAt := time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC)
	changed, err := repo.Revoke(context.Background(), key.UserID, key.ID, revokedAt)
	require.NoError(t, err)
	assert.True(t, changed)

	changed, err = repo.Revoke(context.Background(), key.UserID, key.ID, revokedAt.Add(time.Hour))
	require.NoError(t, err)
	assert.False(t, changed)

	stored, err := repo.FindByHash(context.Background(), key.KeyHash)
	require.NoError(t, err)
	require.NotNil(t, stored.RevokedAt)
	assert.True(t, revokedAt.Equal(*stored.RevokedAt))
}

func TestRevokeUserCredentialsRevokesOnlyThatUsersKeysInTheCallersTransaction(t *testing.T) {
	db := newAPIKeyRepositoryTestDB(t)
	repo := NewRepository(db)
	ctx := context.Background()
	for _, key := range []*domain.APIKey{
		{UserID: 7, Name: "a", KeyPrefix: "p", KeyHash: "hash-a"},
		{UserID: 7, Name: "b", KeyPrefix: "p", KeyHash: "hash-b"},
		{UserID: 8, Name: "c", KeyPrefix: "p", KeyHash: "hash-c"},
	} {
		require.NoError(t, repo.Create(ctx, key))
	}
	active := func(userID uint) int64 {
		var count int64
		require.NoError(t, db.Model(&APIKeyPO{}).Where("user_id = ? AND revoked_at IS NULL", userID).Count(&count).Error)
		return count
	}
	rollback := errors.New("rollback")
	require.ErrorIs(t, infradatabase.RunInTransaction(ctx, db, func(tx context.Context) error {
		require.NoError(t, repo.RevokeUserCredentials(tx, 7, time.Now().UTC()))
		return rollback
	}), rollback)
	assert.EqualValues(t, 2, active(7), "a rolled-back link keeps the keys")

	require.NoError(t, repo.RevokeUserCredentials(ctx, 7, time.Now().UTC()))
	assert.Zero(t, active(7))
	assert.EqualValues(t, 1, active(8))
}
