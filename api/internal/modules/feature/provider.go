package feature

import (
	"github.com/google/wire"

	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
	"github.com/fastagi/fastbuild/api/internal/starter/assembly"
)

// ProviderSet wires the optional feature flag starter.
var ProviderSet = wire.NewSet(
	NewDefaultCatalog,
	NewRepository,
	wire.Bind(new(overrideStore), new(*repository)),
	NewService,
	wire.Bind(new(Service), new(*service)),
	wire.Bind(new(domain.FeatureReader), new(*service)),
	wire.Bind(new(domain.FeatureOverrideWriter), new(*service)),
	NewHandler,
	NewOperatorHandler,
)

// NewStarterManifest describes feature flag routes, ownership dependencies, and persistence.
// It depends on the organization starter: organization overrides reference its table and the
// management routes use its organization_context middleware.
func NewStarterManifest(handler *Handler) assembly.StarterManifest {
	return assembly.NewStaticStarterManifest(
		config.StarterFeature,
		assembly.WithStarterSummary("Code-defined boolean feature flags with percentage rollout and app, organization, and user overrides."),
		assembly.WithStarterDependencies(config.StarterUser, config.StarterAudit, config.StarterOrganization),
		assembly.WithStarterModule(handler),
		assembly.WithStarterMigrationNames("2026_12_26_020000_create_feature_overrides_table"),
	)
}
