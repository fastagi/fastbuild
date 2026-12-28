package feature

import (
	"context"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/fastagi/fastbuild/api/database/migrations"
	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
	testplatform "github.com/fastagi/fastbuild/api/internal/infra/testing"
	"github.com/fastagi/fastbuild/api/internal/modules/organization"
	"github.com/fastagi/fastbuild/api/internal/modules/user"
	"github.com/fastagi/fastbuild/api/pkg/logger"
)

// TestMain keeps the warnings that Enabled logs out of a storage/logs directory in this package.
func TestMain(m *testing.M) {
	quiet := logger.DefaultConfig()
	quiet.FileEnabled = false
	quiet.StdoutPrint = false
	logger.SetDefault(logger.New(quiet))
	os.Exit(m.Run())
}

const (
	flagCheckout = "billing.new_checkout"
	flagSearch   = "search.semantic"
	flagLegacy   = "legacy.export"
)

func selectedConfig() *config.Config {
	return &config.Config{Starters: config.StarterConfig{
		Optional: []string{config.StarterOrganization, config.StarterFeature},
	}}
}

func testCatalog(t *testing.T) *Catalog {
	t.Helper()
	catalog, err := NewCatalog(
		Definition{Name: flagCheckout, Description: "New checkout flow.", Default: Off()},
		Definition{Name: flagSearch, Description: "Semantic search.", Default: Percentage(50)},
		Definition{Name: flagLegacy, Description: "Legacy export.", Default: On()},
	)
	require.NoError(t, err)
	return catalog
}

// memoryStore is the service-level double: it keeps the same compare-and-swap rules as the
// PostgreSQL repository and counts subject loads.
type memoryStore struct {
	mu    sync.Mutex
	rows  map[string]*domain.FeatureOverride
	loads int
	err   error
}

var _ overrideStore = (*memoryStore)(nil)

func newMemoryStore() *memoryStore {
	return &memoryStore{rows: make(map[string]*domain.FeatureOverride)}
}

func memoryKey(target domain.FeatureTarget, flag string) string {
	return string(target.Scope) + ":" + strconv.FormatUint(uint64(target.ScopeID), 10) + ":" + flag
}

func (m *memoryStore) ListForSubject(_ context.Context, subject domain.FeatureSubject) ([]*domain.FeatureOverride, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.loads++
	if m.err != nil {
		return nil, m.err
	}
	var result []*domain.FeatureOverride
	for _, row := range m.rows {
		switch {
		case row.Scope == domain.FeatureScopeApp,
			row.Scope == domain.FeatureScopeOrganization && row.ScopeID == subject.OrganizationID,
			row.Scope == domain.FeatureScopeUser && row.ScopeID == subject.UserID:
			copied := *row
			result = append(result, &copied)
		}
	}
	return result, nil
}

func (m *memoryStore) Set(
	_ context.Context,
	target domain.FeatureTarget,
	flag string,
	enabled bool,
	expectedVersion uint64,
	actorUserID uint,
) (*domain.FeatureOverride, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := memoryKey(target, flag)
	current := m.rows[key]
	if (current == nil && expectedVersion != 0) || (current != nil && current.Version != expectedVersion) {
		return nil, domain.ErrFeatureOverrideVersionConflict
	}
	actor := actorUserID
	stored := &domain.FeatureOverride{
		Flag: flag, Scope: target.Scope, ScopeID: target.ScopeID, Enabled: enabled,
		Version: expectedVersion + 1, UpdatedBy: &actor, UpdatedAt: time.Now().UTC(),
	}
	m.rows[key] = stored
	copied := *stored
	return &copied, nil
}

func (m *memoryStore) Delete(_ context.Context, target domain.FeatureTarget, flag string, expectedVersion uint64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := memoryKey(target, flag)
	current := m.rows[key]
	if current == nil {
		return domain.ErrFeatureOverrideNotFound
	}
	if current.Version != expectedVersion {
		return domain.ErrFeatureOverrideVersionConflict
	}
	delete(m.rows, key)
	return nil
}

func (m *memoryStore) DeleteForUser(_ context.Context, userID uint) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for key, row := range m.rows {
		if row.Scope == domain.FeatureScopeUser && row.ScopeID == userID {
			delete(m.rows, key)
		}
	}
	return nil
}

func (m *memoryStore) loadCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.loads
}

type postgresFixture struct {
	db         *gorm.DB
	repository *repository
	service    *service
	users      []*user.UserPO
	orgs       []*organization.OrganizationPO
}

// newPostgresFixture builds two users and two organizations and creates feature_overrides with
// the starter's own migration, so constraints and foreign keys are the shipped ones.
func newPostgresFixture(t *testing.T) postgresFixture {
	t.Helper()
	db := testplatform.OpenPostgres(t, nil,
		&user.UserPO{},
		&organization.OrganizationPO{},
	)
	migration, ok := migrations.All()["2026_12_26_020000_create_feature_overrides_table"]
	require.True(t, ok, "the feature override migration is registered")
	require.NoError(t, migration.Up(db))

	fixture := postgresFixture{db: db, repository: NewRepository(db)}
	for _, name := range []string{"a", "b"} {
		owner := &user.UserPO{
			Username: "feature-user-" + name,
			Email:    "feature-user-" + name + "@example.test",
			Password: "hashed-password",
			Status:   1,
		}
		require.NoError(t, db.Create(owner).Error)
		organizationPO := &organization.OrganizationPO{
			Name:      "Feature Organization " + name,
			Slug:      "feature-organization-" + name,
			CreatedBy: owner.ID,
		}
		require.NoError(t, db.Create(organizationPO).Error)
		fixture.users = append(fixture.users, owner)
		fixture.orgs = append(fixture.orgs, organizationPO)
	}
	fixture.service = NewService(testCatalog(t), fixture.repository, selectedConfig())
	return fixture
}

func organizationTarget(id uint) domain.FeatureTarget {
	return domain.FeatureTarget{Scope: domain.FeatureScopeOrganization, ScopeID: id}
}

func userTarget(id uint) domain.FeatureTarget {
	return domain.FeatureTarget{Scope: domain.FeatureScopeUser, ScopeID: id}
}

var appTarget = domain.FeatureTarget{Scope: domain.FeatureScopeApp}

func uintString(value uint) string { return strconv.FormatUint(uint64(value), 10) }
