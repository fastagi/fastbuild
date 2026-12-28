package feature

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/internal/domain"
)

func TestRolloutBucketIsDeterministicAndPinned(t *testing.T) {
	// Pinned values: changing the hash would silently move every running rollout.
	assert.Equal(t, 0, rolloutBucket("billing.new_checkout", 1))
	assert.Equal(t, 87, rolloutBucket("billing.new_checkout", 42))
	assert.Equal(t, 76, rolloutBucket("search.semantic", 42))

	for id := uint(1); id <= 1000; id++ {
		bucket := rolloutBucket("search.semantic", id)
		assert.Equal(t, bucket, rolloutBucket("search.semantic", id))
		assert.GreaterOrEqual(t, bucket, 0)
		assert.Less(t, bucket, 100)
	}
}

func TestRaisingThePercentageOnlyAddsSubjects(t *testing.T) {
	const population = 2000
	previous := make(map[uint]bool, population)
	for percent := 0; percent <= 100; percent++ {
		definition := Definition{Name: "search.semantic", Default: Percentage(percent)}
		for id := uint(1); id <= population; id++ {
			active := defaultEnabled(definition, domain.FeatureSubject{UserID: id})
			if previous[id] {
				require.True(t, active, "user %d lost the flag when the rollout rose to %d", id, percent)
			}
			previous[id] = active
		}
	}
}

func TestPercentageSelectsRoughlyThatShareOfSubjects(t *testing.T) {
	const population = 10000
	for _, percent := range []int{1, 10, 25, 50, 75, 90, 99} {
		definition := Definition{Name: "billing.new_checkout", Default: Percentage(percent)}
		active := 0
		for id := uint(1); id <= population; id++ {
			if defaultEnabled(definition, domain.FeatureSubject{UserID: id}) {
				active++
			}
		}
		share := float64(active) * 100 / population
		assert.InDelta(t, float64(percent), share, 3, "percentage %d selected %.2f%%", percent, share)
	}
}

func TestPercentageZeroAndHundredAreExact(t *testing.T) {
	none := Definition{Name: "billing.new_checkout", Default: Percentage(0)}
	all := Definition{Name: "billing.new_checkout", Default: Percentage(100)}
	for id := uint(1); id <= 10000; id++ {
		subject := domain.FeatureSubject{UserID: id}
		require.False(t, defaultEnabled(none, subject))
		require.True(t, defaultEnabled(all, subject))
	}
	assert.False(t, defaultEnabled(none, domain.FeatureSubject{}))
	assert.True(t, defaultEnabled(all, domain.FeatureSubject{}))
}

func TestPercentageBucketsOnTheMostSpecificKnownScope(t *testing.T) {
	definition := Definition{Name: "search.semantic", Default: Percentage(50)}
	userBucket := rolloutBucket(definition.Name, 7) < 50
	organizationBucket := rolloutBucket(definition.Name, 4) < 50
	require.NotEqual(t, userBucket, organizationBucket, "pick IDs that land on different sides")

	assert.Equal(t, userBucket, defaultEnabled(definition, domain.FeatureSubject{UserID: 7, OrganizationID: 4}))
	assert.Equal(t, organizationBucket, defaultEnabled(definition, domain.FeatureSubject{OrganizationID: 4}))
	assert.False(t, defaultEnabled(definition, domain.FeatureSubject{}), "an anonymous subject has no bucket")
}

func TestDefaultRulesOffAndOn(t *testing.T) {
	subject := domain.FeatureSubject{UserID: 3}
	assert.False(t, defaultEnabled(Definition{Name: "a.b", Default: Off()}, subject))
	assert.True(t, defaultEnabled(Definition{Name: "a.b", Default: On()}, subject))
}

func TestCatalogRejectsInvalidDefinitions(t *testing.T) {
	invalid := map[string][]Definition{
		"empty name":          {{Name: "", Default: Off()}},
		"uppercase name":      {{Name: "Billing.Checkout", Default: Off()}},
		"name with colon":     {{Name: "billing:checkout", Default: Off()}},
		"missing rule":        {{Name: "billing.checkout"}},
		"percentage too high": {{Name: "billing.checkout", Default: Percentage(101)}},
		"negative percentage": {{Name: "billing.checkout", Default: Percentage(-1)}},
		"percentage on on":    {{Name: "billing.checkout", Default: domain.FeatureRule{Kind: domain.FeatureRuleOn, Percentage: 5}}},
		"duplicate":           {{Name: "billing.checkout", Default: Off()}, {Name: "billing.checkout", Default: On()}},
	}
	for name, definitions := range invalid {
		t.Run(name, func(t *testing.T) {
			_, err := NewCatalog(definitions...)
			assert.Error(t, err)
		})
	}

	catalog, err := NewCatalog(
		Definition{Name: "billing.checkout", Description: "  New checkout.  ", Default: Percentage(10)},
		Definition{Name: "search", Default: On()},
	)
	require.NoError(t, err)
	definitions := catalog.Definitions()
	require.Len(t, definitions, 2)
	assert.Equal(t, "billing.checkout", definitions[0].Name)
	assert.Equal(t, "New checkout.", definitions[0].Description)

	shipped, err := NewDefaultCatalog()
	require.NoError(t, err)
	assert.Empty(t, shipped.Definitions(), "the scaffold ships no product flags")
}
