package commands

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"gorm.io/gorm"

	"github.com/fastagi/fastbuild/api/internal/bootstrap"
	"github.com/fastagi/fastbuild/api/internal/bootstrap/schedules"
	"github.com/fastagi/fastbuild/api/internal/capabilities/workflow"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
	"github.com/fastagi/fastbuild/api/internal/infra/console"
	"github.com/fastagi/fastbuild/api/internal/infra/database"
	"github.com/fastagi/fastbuild/api/internal/infra/metrics"
	"github.com/fastagi/fastbuild/api/internal/wiring"
)

// WorkflowWorkCommand runs a workflow queue worker.
type WorkflowWorkCommand struct {
	output *console.Output
}

// WorkflowScheduleRunCommand runs due scheduled workflow tasks once.
type WorkflowScheduleRunCommand struct {
	output *console.Output
}

// WorkflowScheduleWorkCommand runs the workflow scheduler loop.
type WorkflowScheduleWorkCommand struct {
	output *console.Output
}

func NewWorkflowWorkCommand() *WorkflowWorkCommand {
	return &WorkflowWorkCommand{output: console.NewOutput()}
}

func NewWorkflowScheduleRunCommand() *WorkflowScheduleRunCommand {
	return &WorkflowScheduleRunCommand{output: console.NewOutput()}
}

func NewWorkflowScheduleWorkCommand() *WorkflowScheduleWorkCommand {
	return &WorkflowScheduleWorkCommand{output: console.NewOutput()}
}

func (c *WorkflowWorkCommand) Name() string        { return "workflow:work" }
func (c *WorkflowWorkCommand) Description() string { return "Run a background workflow worker" }
func (c *WorkflowWorkCommand) Usage() string {
	return "workflow:work [--queue=default] [--concurrency=1] [--max-jobs=0]"
}

func (c *WorkflowScheduleRunCommand) Name() string        { return "workflow:schedule:run" }
func (c *WorkflowScheduleRunCommand) Description() string { return "Run due workflow schedules once" }
func (c *WorkflowScheduleRunCommand) Usage() string       { return "workflow:schedule:run" }

func (c *WorkflowScheduleWorkCommand) Name() string        { return "workflow:schedule:work" }
func (c *WorkflowScheduleWorkCommand) Description() string { return "Run the workflow scheduler loop" }
func (c *WorkflowScheduleWorkCommand) Usage() string       { return "workflow:schedule:work" }

func (c *WorkflowWorkCommand) Run(args []string) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if loggerErr := bootstrap.InitLogger(cfg); loggerErr != nil {
		return loggerErr
	}

	manager, db, err := bootstrapQueueWorkerRuntime(cfg)
	if err != nil {
		return err
	}
	if db != nil {
		sqlDB, sqlErr := db.DB()
		if sqlErr != nil {
			return sqlErr
		}
		defer sqlDB.Close()
	}

	tracerProvider := bootstrap.InitTracing(cfg, db)
	defer bootstrap.ShutdownTracing(tracerProvider)

	workerCfg, err := QueueWorkerConfig(cfg, args)
	if err != nil {
		return err
	}

	if workflow.GlobalQueue().DefaultDriverName() == "sync" {
		c.output.Warning("QUEUE_DRIVER=sync executes jobs inline; use QUEUE_DRIVER=memory for a long-running worker")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := RunQueueWorker(ctx, manager, workerCfg); err != nil {
		return err
	}
	c.output.Success("Workflow worker stopped")
	return nil
}

// bootstrapQueueWorkerRuntime wires the application and configures the workflow runtime. Wiring is
// what registers the job types that carry dependencies, such as mail delivery and durable workflow
// runs; a worker without it fails those tasks as unknown.
func bootstrapQueueWorkerRuntime(cfg *config.Config) (*workflow.Manager, *gorm.DB, error) {
	application, err := wiring.InitApplicationWithConfig(cfg)
	if err != nil {
		return nil, nil, fmt.Errorf("initialize workflow worker: %w", err)
	}
	if strings.EqualFold(cfg.Queue.Driver, "postgres") && application.DB == nil {
		return nil, nil, fmt.Errorf("QUEUE_DRIVER=postgres requires DB_ENABLED=true")
	}
	manager, err := workflow.Bootstrap(workflowQueueRuntimeConfig(cfg, application.DB))
	if err != nil {
		return nil, nil, err
	}
	return manager, application.DB, nil
}

// BootstrapWorkflowRuntime applies the startup snapshot to the process-wide workflow queue. The
// unified worker calls it once with the wired application's database.
func BootstrapWorkflowRuntime(cfg *config.Config, db *gorm.DB) (*workflow.Manager, error) {
	return workflow.Bootstrap(workflowQueueRuntimeConfig(cfg, db))
}

// QueueWorkerConfig builds the queue worker settings from configuration and the workflow:work
// flags (--queue, --concurrency, --max-jobs).
func QueueWorkerConfig(cfg *config.Config, args []string) (workflow.WorkerConfig, error) {
	workerCfg := workflow.WorkerConfig{
		Queue:             cfg.Queue.DefaultQueue,
		Concurrency:       cfg.Queue.WorkerConcurrency,
		Sleep:             cfg.Queue.WorkerSleep,
		Timeout:           cfg.Queue.WorkerTimeout,
		LeaseDuration:     cfg.Queue.LeaseDuration,
		HeartbeatInterval: cfg.Queue.HeartbeatInterval,
		ObserveQueue:      metrics.SetWorkflowQueueStats,
	}
	if applyErr := applyWorkflowWorkerArgs(args, &workerCfg); applyErr != nil {
		return workflow.WorkerConfig{}, applyErr
	}
	if strings.TrimSpace(workerCfg.Queue) == "" {
		workerCfg.Queue = "default"
	}
	return workerCfg, nil
}

// RunQueueWorker starts a queue worker on the manager's default driver and blocks until every
// worker goroutine exits. Canceling ctx stops claiming and lets in-flight jobs finish within
// their worker timeout.
func RunQueueWorker(ctx context.Context, manager *workflow.Manager, workerCfg workflow.WorkerConfig) error {
	slog.Info("workflow.worker_started", "queue", workerCfg.Queue, "driver", workflow.GlobalQueue().DefaultDriverName())
	worker, err := manager.StartWorker(ctx, workerCfg)
	if err != nil {
		return fmt.Errorf("failed to start workflow worker: %w", err)
	}
	worker.Wait()
	return nil
}

func (c *WorkflowScheduleRunCommand) Run(args []string) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if loggerErr := bootstrap.InitLogger(cfg); loggerErr != nil {
		return loggerErr
	}

	manager, registration, _, err := bootstrapScheduleRuntime(cfg)
	if err != nil {
		return err
	}

	if !cfg.Scheduler.Enabled {
		c.output.Warning("SCHEDULER_ENABLED=false; running due schedules because command was invoked explicitly")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := manager.RunDue(ctx, time.Now()); err != nil {
		return fmt.Errorf("failed to run due workflow schedules: %w", err)
	}
	// Built-in schedules run in their own goroutines; a one-shot run waits for them.
	if err := registration.Wait(); err != nil {
		return fmt.Errorf("failed to run due workflow schedules: %w", err)
	}

	c.output.Success("Workflow schedules run completed")
	return nil
}

func (c *WorkflowScheduleWorkCommand) Run(args []string) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if loggerErr := bootstrap.InitLogger(cfg); loggerErr != nil {
		return loggerErr
	}

	manager, registration, db, err := bootstrapScheduleRuntime(cfg)
	if err != nil {
		return err
	}

	tracerProvider := bootstrap.InitTracing(cfg, db)
	defer bootstrap.ShutdownTracing(tracerProvider)

	if !cfg.Scheduler.Enabled {
		c.output.Warning("SCHEDULER_ENABLED=false; starting scheduler because command was invoked explicitly")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	RunSchedulerLoop(ctx, manager, registration)
	c.output.Success("Workflow scheduler stopped")
	return nil
}

// bootstrapScheduleRuntime wires the application, configures the workflow runtime, and registers
// the built-in schedules for the schedule commands.
func bootstrapScheduleRuntime(cfg *config.Config) (*workflow.Manager, *schedules.Registration, *gorm.DB, error) {
	application, err := wiring.InitApplicationWithConfig(cfg)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("initialize workflow scheduler: %w", err)
	}
	manager, err := workflow.Bootstrap(workflowQueueRuntimeConfig(cfg, application.DB))
	if err != nil {
		return nil, nil, nil, err
	}
	registration, err := schedules.RegisterBuiltin(manager, application)
	if err != nil {
		return nil, nil, nil, err
	}
	return manager, registration, application.DB, nil
}

// RunSchedulerLoop runs the scheduler until ctx is canceled, then waits for in-flight scheduled
// runs. workflow:schedule:work and the unified worker share it.
func RunSchedulerLoop(ctx context.Context, manager *workflow.Manager, registration *schedules.Registration) {
	slog.Info("workflow.scheduler_started")
	manager.StartScheduler(ctx)
	// Failures were logged when they happened; the loop only needs the runs to finish.
	_ = registration.Wait() //nolint:errcheck
}

func applyWorkflowWorkerArgs(args []string, cfg *workflow.WorkerConfig) error {
	if cfg == nil {
		return nil
	}

	for i := 0; i < len(args); i++ {
		arg := args[i]

		switch {
		case arg == "--queue" && i+1 < len(args):
			cfg.Queue = strings.TrimSpace(args[i+1])
			i++
		case strings.HasPrefix(arg, "--queue="):
			cfg.Queue = strings.TrimSpace(strings.TrimPrefix(arg, "--queue="))

		case arg == "--concurrency" && i+1 < len(args):
			value, err := strconv.Atoi(args[i+1])
			if err != nil {
				return fmt.Errorf("invalid --concurrency value %q: %w", args[i+1], err)
			}
			cfg.Concurrency = value
			i++
		case strings.HasPrefix(arg, "--concurrency="):
			value, err := strconv.Atoi(strings.TrimPrefix(arg, "--concurrency="))
			if err != nil {
				return fmt.Errorf("invalid --concurrency value: %w", err)
			}
			cfg.Concurrency = value

		case arg == "--max-jobs" && i+1 < len(args):
			value, err := strconv.Atoi(args[i+1])
			if err != nil {
				return fmt.Errorf("invalid --max-jobs value %q: %w", args[i+1], err)
			}
			cfg.MaxJobs = value
			i++
		case strings.HasPrefix(arg, "--max-jobs="):
			value, err := strconv.Atoi(strings.TrimPrefix(arg, "--max-jobs="))
			if err != nil {
				return fmt.Errorf("invalid --max-jobs value: %w", err)
			}
			cfg.MaxJobs = value
		}
	}

	return nil
}

func workflowQueueRuntimeConfig(cfg *config.Config, db *gorm.DB) workflow.QueueRuntimeConfig {
	if cfg == nil {
		return workflow.QueueRuntimeConfig{}
	}

	return workflow.QueueRuntimeConfig{
		Driver:       cfg.Queue.Driver,
		DefaultQueue: cfg.Queue.DefaultQueue,
		BufferSize:   cfg.Queue.BufferSize,
		Database:     db,
		// Tasks pushed inside a business transaction commit or roll back with it.
		TransactionResolver: database.TransactionFromContext,
		// Process-local drivers hold a job pushed inside a transaction until it commits.
		AfterCommit: database.AfterCommit,
	}
}
