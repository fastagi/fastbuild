package schedules

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gorm.io/gorm"

	"github.com/fastagi/fastbuild/api/internal/app"
	"github.com/fastagi/fastbuild/api/internal/capabilities/workflow"
	"github.com/fastagi/fastbuild/api/internal/capabilities/workflow/durable"
	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
)

// runTimeout bounds one scheduled run so a stuck statement cannot hold its lock forever.
const runTimeout = 5 * time.Minute

// Cadence is a fixed UTC schedule. Expression is the equivalent five-field cron expression.
type Cadence struct {
	Label      string
	Expression string
	apply      func(*workflow.Event)
}

// EveryMinute runs at the start of every minute.
func EveryMinute() Cadence {
	return Cadence{
		Label:      "every minute",
		Expression: "* * * * *",
		apply:      func(event *workflow.Event) { event.EveryMinute() },
	}
}

// EveryFifteenMinutes runs at minutes 0, 15, 30, and 45.
func EveryFifteenMinutes() Cadence {
	return Cadence{
		Label:      "every 15 minutes",
		Expression: "*/15 * * * *",
		apply:      func(event *workflow.Event) { event.EveryFifteenMinutes() },
	}
}

// HourlyAt runs every hour at the given minute.
func HourlyAt(minute int) Cadence {
	return Cadence{
		Label:      fmt.Sprintf("hourly at :%02d", minute),
		Expression: fmt.Sprintf("%d * * * *", minute),
		apply:      func(event *workflow.Event) { event.HourlyAt(minute) },
	}
}

// DailyAt runs every day at the given UTC time.
func DailyAt(hour, minute int) Cadence {
	return Cadence{
		Label:      fmt.Sprintf("daily at %02d:%02d UTC", hour, minute),
		Expression: fmt.Sprintf("%d %d * * *", minute, hour),
		apply:      func(event *workflow.Event) { event.DailyAt(hour, minute) },
	}
}

// Definition describes one built-in schedule.
type Definition struct {
	// Name matches the one-shot command that performs the same operation.
	Name    string
	Cadence Cadence
	// Operation summarizes the bounded work of one run.
	Operation string
	// Owner is the starter or capability that owns the pruned data.
	Owner string
	// Gate is the configuration that enables the schedule.
	Gate string
	// Enabled reports whether Gate holds for the current startup snapshot.
	Enabled bool
	// Run performs one run. It is nil only for definitions built without runtime dependencies.
	Run func(context.Context) error
}

// Dependencies are the runtime seams the built-in schedules call.
type Dependencies struct {
	Config                 *config.Config
	Database               *gorm.DB
	AuthenticationSessions domain.AuthenticationSessionMaintainer
	Assets                 domain.AssetMaintainer
	Webhooks               domain.WebhookMaintainer
	Usage                  domain.UsageMaintainer
	Audit                  domain.AuditLogRecorder
	Workflows              *durable.Engine
}

// DependenciesFromApplication maps the wired application onto the schedule seams.
func DependenciesFromApplication(application *app.Application) Dependencies {
	if application == nil {
		return Dependencies{}
	}
	return Dependencies{
		Config:                 application.Config,
		Database:               application.DB,
		AuthenticationSessions: application.AuthenticationSessions,
		Assets:                 application.AssetMaintainer,
		Webhooks:               application.WebhookMaintainer,
		Usage:                  application.UsageMaintainer,
		Audit:                  application.AuditRecorder,
		Workflows:              application.Workflows,
	}
}

// Builtin returns every built-in schedule in a stable order, including the ones the
// current configuration disables. Audit retention is deliberately absent: its cutoff is a
// compliance decision an operator passes to audit:prune.
func Builtin(deps Dependencies) []Definition {
	cfg := deps.Config
	if cfg == nil {
		return nil
	}
	databaseEnabled := cfg.Database.Enabled
	starterEnabled := func(name string) bool {
		return databaseEnabled && cfg.Starters.Selected(name)
	}

	return []Definition{
		{
			Name:      "ratelimit:prune",
			Cadence:   HourlyAt(5),
			Operation: fmt.Sprintf("delete expired shared rate-limit buckets (up to %d batches of %d)", DefaultRateLimitPruneMaxBatches, DefaultRateLimitPruneBatch),
			Owner:     "rate-limit store",
			Gate:      "RATE_LIMIT_STORE=postgres",
			Enabled:   databaseEnabled && cfg.Middleware.RateLimitStore.Driver == config.RateLimitStorePostgres,
			Run: func(ctx context.Context) error {
				if deps.Database == nil {
					return errors.New("rate-limit prune requires a database")
				}
				sqlDB, err := deps.Database.DB()
				if err != nil {
					return err
				}
				_, err = PruneRateLimitBuckets(ctx, sqlDB, DefaultRateLimitPruneBatch, DefaultRateLimitPruneMaxBatches)
				return err
			},
		},
		{
			Name:      "auth-session:prune",
			Cadence:   HourlyAt(17),
			Operation: fmt.Sprintf("delete up to %d terminal sessions older than AUTH_SESSION_RETENTION and up to %d expired MFA challenges and OIDC states", DefaultAuthenticationSessionPruneBatch, DefaultAuthenticationSessionPruneBatch),
			Owner:     config.StarterUser,
			Gate:      "DB_ENABLED=true",
			Enabled:   databaseEnabled,
			Run: func(ctx context.Context) error {
				_, sessionErr := PruneAuthenticationSessions(ctx, deps.AuthenticationSessions, DefaultAuthenticationSessionPruneBatch)
				_, stateErr := PruneExpiredSignInState(ctx, deps.AuthenticationSessions, DefaultAuthenticationSessionPruneBatch)
				return errors.Join(sessionErr, stateErr)
			},
		},
		{
			Name:      "workflow:prune",
			Cadence:   HourlyAt(27),
			Operation: fmt.Sprintf("delete up to %d finished tasks older than %s", DefaultWorkflowPruneBatch, DefaultWorkflowTaskRetention),
			Owner:     "workflow queue",
			Gate:      "QUEUE_DRIVER=postgres",
			Enabled:   databaseEnabled && strings.EqualFold(strings.TrimSpace(cfg.Queue.Driver), "postgres"),
			Run: func(ctx context.Context) error {
				if deps.Database == nil {
					return ErrWorkflowTaskStoreUnavailable
				}
				driver, err := workflow.NewPostgresDriver(deps.Database)
				if err != nil {
					return err
				}
				_, err = PruneWorkflowTasks(ctx, driver, DefaultWorkflowTaskRetention, DefaultWorkflowPruneBatch)
				return err
			},
		},
		{
			Name:      "workflow:runs:recover",
			Cadence:   EveryMinute(),
			Operation: fmt.Sprintf("re-enqueue up to %d durable workflow runs whose wake-up was lost", DefaultWorkflowRunRecoverBatch),
			Owner:     "durable workflows",
			Gate:      "DB_ENABLED=true",
			Enabled:   databaseEnabled,
			Run: func(ctx context.Context) error {
				_, err := RecoverWorkflowRuns(ctx, deps.Workflows, DefaultWorkflowRunRecoverBatch)
				return err
			},
		},
		{
			Name:      "workflow:runs:prune",
			Cadence:   HourlyAt(37),
			Operation: fmt.Sprintf("delete up to %d finished workflow runs older than %s", DefaultWorkflowRunPruneBatch, DefaultWorkflowRunRetention),
			Owner:     "durable workflows",
			Gate:      "DB_ENABLED=true",
			Enabled:   databaseEnabled,
			Run: func(ctx context.Context) error {
				_, err := PruneWorkflowRuns(ctx, deps.Workflows, DefaultWorkflowRunRetention, DefaultWorkflowRunPruneBatch)
				return err
			},
		},
		{
			Name:      "asset:prune",
			Cadence:   EveryFifteenMinutes(),
			Operation: fmt.Sprintf("clean up to %d abandoned uploads and deleted objects", DefaultAssetPruneBatch),
			Owner:     config.StarterAsset,
			Gate:      "OPTIONAL_STARTERS includes asset",
			Enabled:   starterEnabled(config.StarterAsset),
			Run: func(ctx context.Context) error {
				_, err := PruneAssets(ctx, deps.Assets, DefaultAssetPruneBatch)
				return err
			},
		},
		{
			Name:      "webhook:prune",
			Cadence:   DailyAt(3, 37),
			Operation: "delete terminal webhook history older than WEBHOOK_EVENT_RETENTION",
			Owner:     config.StarterWebhook,
			Gate:      "OPTIONAL_STARTERS includes webhook",
			Enabled:   starterEnabled(config.StarterWebhook),
			Run: func(ctx context.Context) error {
				before := WebhookHistoryCutoff(time.Now(), cfg.Webhook.EventRetention)
				_, err := PruneWebhookHistory(ctx, deps.Webhooks, deps.Audit, before)
				return err
			},
		},
		{
			Name:      "usage:prune",
			Cadence:   DailyAt(3, 47),
			Operation: fmt.Sprintf("delete finalized usage receipts older than %s", UsageReceiptRetention),
			Owner:     config.StarterUsage,
			Gate:      "OPTIONAL_STARTERS includes usage",
			Enabled:   starterEnabled(config.StarterUsage),
			Run: func(ctx context.Context) error {
				before := UsageReceiptCutoff(time.Now())
				count, err := PruneUsageReceipts(ctx, deps.Usage, before)
				if err != nil {
					return err
				}
				// Like the command, a stored prune stays successful when its audit entry fails.
				if auditErr := RecordUsagePruneAudit(ctx, deps.Audit, before, count); auditErr != nil {
					slog.WarnContext(ctx, "usage.prune_audit_failed")
				}
				return nil
			},
		},
	}
}

// Registration tracks the schedules registered on one workflow manager and their running tasks.
type Registration struct {
	names    []string
	running  sync.WaitGroup
	mu       sync.Mutex
	failures []error
}

// Names returns the registered schedule names in registration order.
func (r *Registration) Names() []string {
	if r == nil {
		return nil
	}
	return append([]string(nil), r.names...)
}

// Wait blocks until every started run has finished and returns the failures recorded since the
// previous call. Call it after the scheduler loop or a one-shot run returns.
func (r *Registration) Wait() error {
	if r == nil {
		return nil
	}
	r.running.Wait()
	r.mu.Lock()
	defer r.mu.Unlock()
	err := errors.Join(r.failures...)
	r.failures = nil
	return err
}

func (r *Registration) recordFailure(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.failures = append(r.failures, err)
}

// Register adds every enabled definition to the manager's scheduler. Each run starts in its own
// goroutine so a slow prune cannot delay other schedules, never overlaps itself in this process,
// and holds the locker's single-runner lock when locker is non-nil.
func Register(manager *workflow.Manager, definitions []Definition, locker Locker) *Registration {
	registration := &Registration{}
	if manager == nil {
		return registration
	}
	for _, definition := range definitions {
		if !definition.Enabled || definition.Run == nil {
			continue
		}
		plan := manager.Schedule(definition.Name, registration.task(definition, locker)).Timezone("UTC")
		definition.Cadence.apply(plan.Event())
		plan.Register()
		registration.names = append(registration.names, definition.Name)
	}
	return registration
}

// RegisterBuiltin is the one place the built-in maintenance schedules join a workflow manager.
// The unified worker and the workflow:schedule commands both call it. Schedules hold a lease
// from the lock capability whenever the application has a database.
func RegisterBuiltin(manager *workflow.Manager, application *app.Application) (*Registration, error) {
	deps := DependenciesFromApplication(application)
	var locker Locker
	if deps.Database != nil {
		sqlDB, err := deps.Database.DB()
		if err != nil {
			return nil, fmt.Errorf("resolve schedule lock database: %w", err)
		}
		leaseLocker, err := NewPostgresLeaseLocker(sqlDB)
		if err != nil {
			return nil, err
		}
		locker = leaseLocker
	}
	registration := Register(manager, Builtin(deps), locker)
	slog.Info("schedule.registered", "schedules", registration.Names())
	return registration, nil
}

func (r *Registration) task(definition Definition, locker Locker) workflow.TaskFunc {
	var active atomic.Bool
	return func(ctx context.Context) error {
		if !active.CompareAndSwap(false, true) {
			slog.DebugContext(ctx, "schedule.run_skipped", "schedule", definition.Name, "reason", "still running")
			return nil
		}
		r.running.Add(1)
		go func() {
			defer r.running.Done()
			defer active.Store(false)
			if err := runDefinition(ctx, definition, locker); err != nil {
				r.recordFailure(fmt.Errorf("schedule %q failed: %w", definition.Name, err))
			}
		}()
		return nil
	}
}

func runDefinition(ctx context.Context, definition Definition, locker Locker) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			slog.ErrorContext(ctx, "schedule.run_panicked", "schedule", definition.Name, "stack", string(debug.Stack()))
			err = fmt.Errorf("panic: %v", recovered)
		}
	}()

	runCtx, cancel := context.WithTimeout(ctx, runTimeout)
	defer cancel()

	started := time.Now()
	ran := true
	if locker != nil {
		ran, err = locker.TryRun(runCtx, definition.Name, definition.Run)
	} else {
		err = definition.Run(runCtx)
	}
	switch {
	case err != nil && ctx.Err() != nil:
		// Shutdown interrupted the run; the next due time retries the same bounded batch.
		slog.InfoContext(ctx, "schedule.run_interrupted", "schedule", definition.Name)
		return nil
	case err != nil:
		slog.ErrorContext(ctx, "schedule.run_failed", "schedule", definition.Name, "error", err.Error())
	case !ran:
		slog.DebugContext(ctx, "schedule.run_skipped", "schedule", definition.Name, "reason", "lock held by another runner")
	default:
		slog.InfoContext(ctx, "schedule.run_completed", "schedule", definition.Name, "duration_ms", time.Since(started).Milliseconds())
	}
	return err
}
