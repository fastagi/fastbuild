package infra

import (
	"github.com/google/wire"

	"github.com/fastagi/fastbuild/api/internal/infra/config"
	"github.com/fastagi/fastbuild/api/internal/infra/database"
	"github.com/fastagi/fastbuild/api/internal/infra/email"
	"github.com/fastagi/fastbuild/api/internal/infra/events"
	"github.com/fastagi/fastbuild/api/internal/infra/migration"
	"github.com/fastagi/fastbuild/api/internal/infra/ratelimit"
	"github.com/fastagi/fastbuild/api/internal/infra/storage"
)

// ProviderSet aggregates all infrastructure providers for Wire DI.
// This is the single source of truth for infrastructure dependencies.
var ProviderSet = wire.NewSet(
	// Config - loaded from environment
	config.Load,
	ConfiguredProviderSet,
)

// ConfiguredProviderSet aggregates infrastructure providers that depend on an already-resolved config.
// Bootstraps and tests reuse this graph through wiring.InitApplicationWithConfig.
var ConfiguredProviderSet = wire.NewSet(
	// Database - depends on Config
	database.NewDB,

	// Email Service - depends on Config
	email.NewService,

	// Event Bus - async deliveries published inside a transaction wait for its commit
	NewEventBus,

	// Object storage - disabled, local, or private R2 from the typed config.
	storage.ProviderSet,

	// Migration - depends on Database and EventBus
	migration.ProviderSet,

	// Rate-limit stores - process-local or shared PostgreSQL, from the typed config
	ratelimit.ProvideStores,
)

// NewEventBus provides the process event bus. Asynchronous deliveries published with a
// transaction context start only after that transaction commits.
func NewEventBus() *events.EventBus {
	return events.NewEventBus(events.WithAfterCommit(database.AfterCommit))
}
