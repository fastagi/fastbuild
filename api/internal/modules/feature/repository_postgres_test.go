package feature

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/database/migrations"
	"github.com/fastagi/fastbuild/api/internal/domain"
)

// These tests run when FASTBUILD_TEST_POSTGRES_DSN points at a disposable database. They prove
// the compare-and-swap and the isolation in SQL, not in a test double.

func TestRepositoryCompareAndSwapPostgres(t *testing.T) {
	fixture := newPostgresFixture(t)
	ctx := context.Background()
	target := organizationTarget(fixture.orgs[0].ID)
	actor := fixture.users[0].ID

	created, err := fixture.repository.Set(ctx, target, flagCheckout, true, 0, actor)
	require.NoError(t, err)
	assert.Equal(t, uint64(1), created.Version)
	assert.True(t, created.Enabled)
	require.NotNil(t, created.UpdatedBy)
	assert.Equal(t, actor, *created.UpdatedBy)

	_, err = fixture.repository.Set(ctx, target, flagCheckout, false, 0, actor)
	assert.ErrorIs(t, err, domain.ErrFeatureOverrideVersionConflict)
	_, err = fixture.repository.Set(ctx, target, flagCheckout, false, 7, actor)
	assert.ErrorIs(t, err, domain.ErrFeatureOverrideVersionConflict)
	_, err = fixture.repository.Set(ctx, target, flagSearch, false, 1, actor)
	assert.ErrorIs(t, err, domain.ErrFeatureOverrideVersionConflict, "replacing an absent override")

	updated, err := fixture.repository.Set(ctx, target, flagCheckout, false, 1, 0)
	require.NoError(t, err)
	assert.Equal(t, uint64(2), updated.Version)
	assert.False(t, updated.Enabled)
	assert.Nil(t, updated.UpdatedBy, "an unknown actor is stored as NULL")
	assert.Equal(t, flagCheckout, updated.Flag)
	assert.Equal(t, domain.FeatureScopeOrganization, updated.Scope)

	assert.ErrorIs(t, fixture.repository.Delete(ctx, target, flagCheckout, 1), domain.ErrFeatureOverrideVersionConflict)
	require.NoError(t, fixture.repository.Delete(ctx, target, flagCheckout, 2))
	assert.ErrorIs(t, fixture.repository.Delete(ctx, target, flagCheckout, 2), domain.ErrFeatureOverrideNotFound)

	recreated, err := fixture.repository.Set(ctx, target, flagCheckout, true, 0, actor)
	require.NoError(t, err)
	assert.Equal(t, uint64(1), recreated.Version)
}

func TestRepositoryIsolatesOrganizationsAndUsersPostgres(t *testing.T) {
	fixture := newPostgresFixture(t)
	ctx := context.Background()
	organizationA, organizationB := fixture.orgs[0].ID, fixture.orgs[1].ID
	userA, userB := fixture.users[0].ID, fixture.users[1].ID

	_, err := fixture.repository.Set(ctx, organizationTarget(organizationA), flagCheckout, true, 0, userA)
	require.NoError(t, err)
	_, err = fixture.repository.Set(ctx, userTarget(userA), flagSearch, true, 0, userA)
	require.NoError(t, err)
	_, err = fixture.repository.Set(ctx, appTarget, flagLegacy, false, 0, userA)
	require.NoError(t, err)

	seenByB, err := fixture.repository.ListForSubject(ctx, domain.FeatureSubject{UserID: userB, OrganizationID: organizationB})
	require.NoError(t, err)
	require.Len(t, seenByB, 1, "organization B and user B see only the app override")
	assert.Equal(t, domain.FeatureScopeApp, seenByB[0].Scope)

	seenByA, err := fixture.repository.ListForSubject(ctx, domain.FeatureSubject{UserID: userA, OrganizationID: organizationA})
	require.NoError(t, err)
	assert.Len(t, seenByA, 3)

	anonymous, err := fixture.repository.ListForSubject(ctx, domain.FeatureSubject{})
	require.NoError(t, err)
	assert.Len(t, anonymous, 1)

	// Organization B cannot replace or delete organization A's override, at any version.
	_, err = fixture.repository.Set(ctx, organizationTarget(organizationB), flagCheckout, false, 1, userB)
	assert.ErrorIs(t, err, domain.ErrFeatureOverrideVersionConflict)
	assert.ErrorIs(t, fixture.repository.Delete(ctx, organizationTarget(organizationB), flagCheckout, 1),
		domain.ErrFeatureOverrideNotFound)

	// The same flag can carry an independent override in organization B.
	_, err = fixture.repository.Set(ctx, organizationTarget(organizationB), flagCheckout, false, 0, userB)
	require.NoError(t, err)

	enabledForA, err := fixture.service.Evaluate(
		domain.WithFeatureSubject(ctx, domain.FeatureSubject{UserID: userB, OrganizationID: organizationA}), flagCheckout)
	require.NoError(t, err)
	assert.True(t, enabledForA)
	enabledForB, err := fixture.service.Evaluate(
		domain.WithFeatureSubject(ctx, domain.FeatureSubject{UserID: userB, OrganizationID: organizationB}), flagCheckout)
	require.NoError(t, err)
	assert.False(t, enabledForB)
}

func TestRepositoryOwnershipConstraintsPostgres(t *testing.T) {
	fixture := newPostgresFixture(t)
	ctx := context.Background()
	organizationA, userA := fixture.orgs[0].ID, fixture.users[0].ID

	_, err := fixture.repository.Set(ctx, organizationTarget(999999), flagCheckout, true, 0, userA)
	assert.ErrorIs(t, err, domain.ErrOrganizationNotFound)
	_, err = fixture.repository.Set(ctx, userTarget(999999), flagCheckout, true, 0, userA)
	assert.ErrorIs(t, err, domain.ErrUserNotFound)
	_, err = fixture.repository.Set(ctx, domain.FeatureTarget{Scope: domain.FeatureScopeApp, ScopeID: 3}, flagCheckout, true, 0, userA)
	assert.ErrorIs(t, err, domain.ErrInvalidInput)

	// The table itself refuses a row whose owner columns disagree with its scope.
	other := fixture.orgs[1].ID
	assert.Error(t, fixture.db.Create(&OverridePO{
		Flag: flagCheckout, ScopeType: "organization", ScopeID: organizationA, OrganizationID: &other,
		Enabled: true, Version: 1,
	}).Error)
	assert.Error(t, fixture.db.Create(&OverridePO{
		Flag: flagCheckout, ScopeType: "user", ScopeID: userA, UserID: &userA, OrganizationID: &organizationA,
		Enabled: true, Version: 1,
	}).Error)
	assert.Error(t, fixture.db.Create(&OverridePO{
		Flag: flagCheckout, ScopeType: "app", ScopeID: 0, Enabled: true, Version: 0,
	}).Error)

	_, err = fixture.repository.Set(ctx, organizationTarget(organizationA), flagCheckout, true, 0, userA)
	require.NoError(t, err)
	_, err = fixture.repository.Set(ctx, userTarget(userA), flagCheckout, true, 0, userA)
	require.NoError(t, err)
	_, err = fixture.repository.Set(ctx, userTarget(fixture.users[1].ID), flagCheckout, true, 0, userA)
	require.NoError(t, err)

	// Deleting an organization removes its overrides; account deletion removes the user's.
	require.NoError(t, fixture.db.Exec("DELETE FROM organizations WHERE id = ?", organizationA).Error)
	require.NoError(t, fixture.service.CleanAccountDeletion(ctx, userA))
	var remaining []OverridePO
	require.NoError(t, fixture.db.Order("id").Find(&remaining).Error)
	require.Len(t, remaining, 1)
	assert.Equal(t, fixture.users[1].ID, remaining[0].ScopeID)
}

func TestMigrationDownRemovesTheTablePostgres(t *testing.T) {
	fixture := newPostgresFixture(t)
	migration := migrations.All()["2026_12_26_020000_create_feature_overrides_table"]
	require.NoError(t, migration.Down(fixture.db))
	assert.False(t, fixture.db.Migrator().HasTable("feature_overrides"))
	require.NoError(t, migration.Up(fixture.db))
	assert.True(t, fixture.db.Migrator().HasTable("feature_overrides"))
}
