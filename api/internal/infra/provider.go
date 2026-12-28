package infra

import (
	"context"

	"github.com/google/wire"
	"gorm.io/gorm"

	"github.com/fastagi/fastbuild/api/internal/capabilities/ai"
	realtimecapability "github.com/fastagi/fastbuild/api/internal/capabilities/realtime"
	"github.com/fastagi/fastbuild/api/internal/capabilities/workflow"
	"github.com/fastagi/fastbuild/api/internal/capabilities/workflow/durable"

	"github.com/fastagi/fastbuild/api/internal/infra/config"
	"github.com/fastagi/fastbuild/api/internal/infra/database"
	"github.com/fastagi/fastbuild/api/internal/infra/email"
	"github.com/fastagi/fastbuild/api/internal/infra/events"
	"github.com/fastagi/fastbuild/api/internal/infra/migration"
	"github.com/fastagi/fastbuild/api/internal/infra/ratelimit"
	"github.com/fastagi/fastbuild/api/internal/infra/realtime"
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

	// Realtime hints - PostgreSQL LISTEN/NOTIFY, process-local, or disabled, from the typed config
	realtime.ProvideBroker,
	wire.Bind(new(realtimecapability.Publisher), new(realtimecapability.Broker)),
	wire.Bind(new(realtimecapability.Subscriber), new(realtimecapability.Broker)),

	// Durable workflows - PostgreSQL run ledger on the workflow queue; nil without a database
	NewDurableWorkflows,

	// AI capability - provider manager from the typed config; reports ai.ErrDisabled when off
	NewAIManager,
)

// NewEventBus provides the process event bus. Asynchronous deliveries published with a
// transaction context start only after that transaction commits.
func NewEventBus() *events.EventBus {
	return events.NewEventBus(events.WithAfterCommit(database.AfterCommit))
}

// NewAIManager provides the AI capability manager for modules that inject it. It is always
// constructed: with AI_ENABLED=false every call returns ai.ErrDisabled, and a provider without
// a secret is not registered.
func NewAIManager(cfg *config.Config) *ai.Manager {
	return ai.NewManager(ai.Config{
		Enabled:         cfg.AI.Enabled,
		DefaultProvider: cfg.AI.DefaultProvider,
		DefaultModel:    cfg.AI.DefaultModel,
		RequestTimeout:  cfg.AI.RequestTimeout,
		Fallbacks:       AIFallbackTargets(cfg.AI.Fallbacks),
		FailoverTimeout: cfg.AI.FailoverTimeout,
		Limits: ai.RequestLimits{
			MaxInputBytes:       cfg.AI.MaxInputBytes,
			MaxResponseBytes:    cfg.AI.MaxResponseBytes,
			MaxStreamEventBytes: cfg.AI.MaxStreamEventBytes,
		},
		OpenAI: ai.ProviderConfig{
			APIKey:  cfg.AI.OpenAI.APIKey,
			BaseURL: cfg.AI.OpenAI.BaseURL,
		},
		Anthropic: ai.ProviderConfig{
			APIKey:  cfg.AI.Anthropic.APIKey,
			BaseURL: cfg.AI.Anthropic.BaseURL,
		},
	})
}

// AIFallbackTargets converts the configured fallbacks for the AI capability.
func AIFallbackTargets(fallbacks []config.AIFallback) []ai.Target {
	targets := make([]ai.Target, 0, len(fallbacks))
	for _, fallback := range fallbacks {
		targets = append(targets, ai.Target{Provider: fallback.Provider, Model: fallback.Model})
	}
	return targets
}

// NewDurableWorkflows provides the durable workflow engine on the process workflow queue. Runs
// started or resumed inside database.RunInTransaction commit or roll back with it, together with
// the queue job that advances them. Without a database it returns a nil engine, whose methods
// report durable.ErrUnavailable.
func NewDurableWorkflows(cfg *config.Config, db *gorm.DB) (*durable.Engine, error) {
	if db == nil {
		return nil, nil
	}
	return durable.New(durable.Options{
		Database:    db,
		Queue:       workflow.GlobalQueue(),
		Transaction: database.TransactionFromContext,
		RunInTransaction: func(ctx context.Context, fn func(ctx context.Context) error) error {
			return database.RunInSavepoint(ctx, db, fn)
		},
		DefaultQueue:  cfg.Queue.DefaultQueue,
		LeaseDuration: cfg.Queue.LeaseDuration,
		// One advance must end well inside the queue worker's job timeout.
		AdvanceBudget: cfg.Queue.WorkerTimeout / 2,
	})
}
