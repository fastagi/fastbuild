package feature

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
)

func newMemoryService(t *testing.T) (*service, *memoryStore) {
	t.Helper()
	store := newMemoryStore()
	return NewService(testCatalog(t), store, selectedConfig()), store
}

func subjectContext(userID, organizationID uint) context.Context {
	return domain.WithFeatureSubject(context.Background(), domain.FeatureSubject{
		UserID: userID, OrganizationID: organizationID,
	})
}

func TestResolutionOrderIsUserThenOrganizationThenAppThenDefault(t *testing.T) {
	svc, _ := newMemoryService(t)
	ctx := subjectContext(11, 21)
	mustSet := func(target domain.FeatureTarget, enabled bool) {
		t.Helper()
		_, err := svc.SetFeatureOverride(ctx, target, flagCheckout, enabled, 0, 1)
		require.NoError(t, err)
	}
	check := func(want bool, step string) {
		t.Helper()
		got, err := svc.Evaluate(ctx, flagCheckout)
		require.NoError(t, err)
		assert.Equal(t, want, got, step)
	}

	check(false, "code default is off")
	mustSet(appTarget, true)
	check(true, "app override replaces the default")
	mustSet(organizationTarget(21), false)
	check(false, "organization override replaces the app override")
	mustSet(userTarget(11), true)
	check(true, "user override replaces the organization override")

	other, err := svc.Evaluate(subjectContext(12, 21), flagCheckout)
	require.NoError(t, err)
	assert.False(t, other, "another user of the same organization gets the organization override")
	elsewhere, err := svc.Evaluate(subjectContext(12, 22), flagCheckout)
	require.NoError(t, err)
	assert.True(t, elsewhere, "another organization falls through to the app override")

	require.NoError(t, svc.DeleteFeatureOverride(ctx, userTarget(11), flagCheckout, 1))
	check(false, "deleting the user override exposes the organization override again")
}

func TestOverrideBeatsPercentageAndPercentageUsesTheSubject(t *testing.T) {
	svc, _ := newMemoryService(t)
	// Bucket 10 for user 7 and 52 for user 4 at 50 percent.
	in, err := svc.Evaluate(subjectContext(7, 0), flagSearch)
	require.NoError(t, err)
	assert.True(t, in)
	out, err := svc.Evaluate(subjectContext(4, 0), flagSearch)
	require.NoError(t, err)
	assert.False(t, out)

	_, err = svc.SetFeatureOverride(context.Background(), userTarget(4), flagSearch, true, 0, 1)
	require.NoError(t, err)
	forced, err := svc.Evaluate(subjectContext(4, 0), flagSearch)
	require.NoError(t, err)
	assert.True(t, forced)
}

func TestSubjectComesFromTheOrganizationContext(t *testing.T) {
	svc, _ := newMemoryService(t)
	_, err := svc.SetFeatureOverride(context.Background(), organizationTarget(21), flagCheckout, true, 0, 1)
	require.NoError(t, err)

	ctx := domain.WithOrganizationContext(context.Background(), domain.OrganizationContext{
		OrganizationID: 21, OrganizationName: "Acme", OrganizationSlug: "acme",
		MembershipID: 5, UserID: 11, Role: domain.OrganizationRoleMember,
	})
	assert.True(t, svc.Enabled(ctx, flagCheckout))
	assert.False(t, svc.Enabled(context.Background(), flagCheckout), "no subject: the default applies")
}

func TestUnknownFlagIsAnErrorForEvaluateAndOffForEnabled(t *testing.T) {
	svc, store := newMemoryService(t)
	enabled, err := svc.Evaluate(context.Background(), "missing.flag")
	assert.False(t, enabled)
	assert.ErrorIs(t, err, domain.ErrFeatureFlagNotFound)
	assert.False(t, svc.Enabled(context.Background(), "missing.flag"))
	assert.Zero(t, store.loadCount(), "an unknown flag never reaches the store")

	_, err = svc.SetFeatureOverride(context.Background(), appTarget, "missing.flag", true, 0, 1)
	assert.ErrorIs(t, err, domain.ErrFeatureFlagNotFound)
	assert.ErrorIs(t, svc.DeleteFeatureOverride(context.Background(), appTarget, "missing.flag", 1),
		domain.ErrFeatureFlagNotFound)
}

func TestStoreFailureIsAnErrorForEvaluateAndOffForEnabled(t *testing.T) {
	svc, store := newMemoryService(t)
	store.err = errors.New("connection refused")
	ctx := WithEvaluationScope(context.Background())

	enabled, err := svc.Evaluate(ctx, flagLegacy)
	assert.False(t, enabled, "a default-on flag still reads false when overrides cannot be read")
	assert.Error(t, err)
	assert.False(t, svc.Enabled(ctx, flagLegacy))

	store.err = nil
	recovered, err := svc.Evaluate(ctx, flagLegacy)
	require.NoError(t, err)
	assert.True(t, recovered, "a failed load is not memoized")
}

func TestVersionPreconditionRejectsStaleWriters(t *testing.T) {
	svc, _ := newMemoryService(t)
	ctx := context.Background()

	created, err := svc.SetFeatureOverride(ctx, organizationTarget(21), flagCheckout, true, 0, 1)
	require.NoError(t, err)
	assert.Equal(t, uint64(1), created.Version)

	_, err = svc.SetFeatureOverride(ctx, organizationTarget(21), flagCheckout, false, 0, 1)
	assert.ErrorIs(t, err, domain.ErrFeatureOverrideVersionConflict, "a second create loses")

	updated, err := svc.SetFeatureOverride(ctx, organizationTarget(21), flagCheckout, false, 1, 1)
	require.NoError(t, err)
	assert.Equal(t, uint64(2), updated.Version)

	_, err = svc.SetFeatureOverride(ctx, organizationTarget(21), flagCheckout, true, 1, 1)
	assert.ErrorIs(t, err, domain.ErrFeatureOverrideVersionConflict, "a stale replace loses")
	assert.ErrorIs(t, svc.DeleteFeatureOverride(ctx, organizationTarget(21), flagCheckout, 1),
		domain.ErrFeatureOverrideVersionConflict, "a stale delete loses")
	require.NoError(t, svc.DeleteFeatureOverride(ctx, organizationTarget(21), flagCheckout, 2))
	assert.ErrorIs(t, svc.DeleteFeatureOverride(ctx, organizationTarget(21), flagCheckout, 2),
		domain.ErrFeatureOverrideNotFound)

	_, err = svc.SetFeatureOverride(ctx, domain.FeatureTarget{Scope: domain.FeatureScopeApp, ScopeID: 9}, flagCheckout, true, 0, 1)
	assert.ErrorIs(t, err, domain.ErrInvalidInput)
}

func TestOneRequestLoadsOverridesOnce(t *testing.T) {
	svc, store := newMemoryService(t)
	request := WithEvaluationScope(subjectContext(11, 21))

	var wait sync.WaitGroup
	for range 8 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			for _, flag := range []string{flagCheckout, flagSearch, flagLegacy} {
				svc.Enabled(request, flag)
			}
		}()
	}
	wait.Wait()
	_, err := svc.ListFlags(request, domain.FeatureSubject{UserID: 11, OrganizationID: 21})
	require.NoError(t, err)
	assert.Equal(t, 1, store.loadCount(), "every check in one request shares one query")

	// A write in the same request is visible to the next check.
	_, err = svc.SetFeatureOverride(request, userTarget(11), flagCheckout, true, 0, 11)
	require.NoError(t, err)
	assert.True(t, svc.Enabled(request, flagCheckout))
	assert.Equal(t, 2, store.loadCount())

	// Nothing is shared between requests, and without a scope each check queries.
	next := WithEvaluationScope(subjectContext(11, 21))
	svc.Enabled(next, flagCheckout)
	assert.Equal(t, 3, store.loadCount())
	svc.Enabled(subjectContext(11, 21), flagCheckout)
	svc.Enabled(subjectContext(11, 21), flagCheckout)
	assert.Equal(t, 5, store.loadCount())
}

func TestUnselectedStarterResolvesFromCodeRulesWithoutQueries(t *testing.T) {
	store := newMemoryStore()
	svc := NewService(testCatalog(t), store, &config.Config{})
	ctx := subjectContext(7, 0)

	assert.True(t, svc.Enabled(ctx, flagLegacy))
	assert.False(t, svc.Enabled(ctx, flagCheckout))
	assert.True(t, svc.Enabled(ctx, flagSearch), "percentage rollout needs no storage")
	assert.Zero(t, store.loadCount())

	_, err := svc.SetFeatureOverride(ctx, appTarget, flagCheckout, true, 0, 1)
	assert.ErrorIs(t, err, domain.ErrServiceUnavailable)
	_, err = svc.ListFlags(ctx, domain.FeatureSubject{})
	assert.ErrorIs(t, err, domain.ErrServiceUnavailable)
}

func TestListFlagsReportsDefaultsOverridesAndTheResolvedValue(t *testing.T) {
	svc, _ := newMemoryService(t)
	ctx := context.Background()
	_, err := svc.SetFeatureOverride(ctx, appTarget, flagCheckout, true, 0, 1)
	require.NoError(t, err)
	_, err = svc.SetFeatureOverride(ctx, organizationTarget(21), flagCheckout, false, 0, 1)
	require.NoError(t, err)
	_, err = svc.SetFeatureOverride(ctx, organizationTarget(22), flagLegacy, false, 0, 1)
	require.NoError(t, err)

	states, err := svc.ListFlags(ctx, domain.FeatureSubject{UserID: 11, OrganizationID: 21})
	require.NoError(t, err)
	require.Len(t, states, 3)

	checkout := states[0]
	assert.Equal(t, flagCheckout, checkout.Definition.Name)
	assert.False(t, checkout.Enabled)
	require.Len(t, checkout.Overrides, 2)
	assert.Equal(t, domain.FeatureScopeOrganization, checkout.Overrides[0].Scope)
	assert.Equal(t, domain.FeatureScopeApp, checkout.Overrides[1].Scope)

	legacy := states[2]
	assert.True(t, legacy.Enabled)
	assert.Empty(t, legacy.Overrides, "another organization's override is not listed")
}
