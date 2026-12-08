package commands

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/fastagi/fastbuild/api/internal/bootstrap"
	"github.com/fastagi/fastbuild/api/internal/bootstrap/schedules"
	"github.com/fastagi/fastbuild/api/internal/capabilities/workflow"
	"github.com/fastagi/fastbuild/api/internal/capabilities/workflow/durable"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
	"github.com/fastagi/fastbuild/api/internal/infra/console"
	"github.com/fastagi/fastbuild/api/internal/wiring"
)

// workflowRunCommand is shared by the operator commands for durable workflow runs.
type workflowRunCommand struct {
	output *console.Output
}

// withWorkflowRuns wires the application, so every workflow a starter registers is known, applies
// the queue configuration, runs fn with the durable workflow engine, and closes the database.
func withWorkflowRuns(fn func(context.Context, *durable.Engine) error) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if !cfg.Database.Enabled {
		return errors.New("durable workflow commands require DB_ENABLED=true")
	}
	if loggerErr := bootstrap.InitLogger(cfg); loggerErr != nil {
		return loggerErr
	}
	application, err := wiring.InitApplicationWithConfig(cfg)
	if err != nil {
		return fmt.Errorf("initialize durable workflows: %w", err)
	}
	if application.DB != nil {
		if sqlDB, dbErr := application.DB.DB(); dbErr == nil {
			defer sqlDB.Close()
		}
	}
	if application.Workflows == nil {
		return schedules.ErrWorkflowRunStoreUnavailable
	}
	if _, err := workflow.Bootstrap(workflowQueueRuntimeConfig(cfg, application.DB)); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return fn(ctx, application.Workflows)
}

func runIDArgument(command string, args []string) (string, error) {
	if len(args) != 1 || strings.HasPrefix(args[0], "--") || strings.TrimSpace(args[0]) == "" {
		return "", fmt.Errorf("%s requires exactly one run ID", command)
	}
	return strings.TrimSpace(args[0]), nil
}

func formatOptionalTime(value *time.Time) string {
	if value == nil {
		return ""
	}
	return value.UTC().Format(time.RFC3339)
}

// workflowRunRows renders runs for the list table. Inputs and results are never printed.
func workflowRunRows(runs []durable.RunSummary) [][]string {
	rows := make([][]string, len(runs))
	for index, run := range runs {
		rows[index] = []string{
			run.ID,
			run.Workflow,
			string(run.Status),
			run.FailedStep,
			formatOptionalTime(run.WakeAt),
			run.CreatedAt.UTC().Format(time.RFC3339),
		}
	}
	return rows
}

// workflowStepRows renders the steps of one run. Results and token values are never printed.
func workflowStepRows(steps []durable.StepSummary) [][]string {
	rows := make([][]string, len(steps))
	for index, step := range steps {
		rows[index] = []string{
			step.Name,
			step.Kind,
			step.Status,
			fmt.Sprintf("%d", step.Attempts),
			formatOptionalTime(step.WakeAt),
			step.Error,
		}
	}
	return rows
}

// WorkflowRunsCommand lists durable workflow runs for diagnosis.
type WorkflowRunsCommand struct{ workflowRunCommand }

func NewWorkflowRunsCommand() *WorkflowRunsCommand {
	return &WorkflowRunsCommand{workflowRunCommand{output: console.NewOutput()}}
}

func (c *WorkflowRunsCommand) Name() string { return "workflow:runs" }
func (c *WorkflowRunsCommand) Description() string {
	return "List durable workflow runs, newest first"
}
func (c *WorkflowRunsCommand) Usage() string {
	return "workflow:runs [--workflow=name] [--status=failed] [--limit=50]"
}

func (c *WorkflowRunsCommand) Run(args []string) error {
	name, _ := flagValue(args, "workflow")
	status, _ := flagValue(args, "status")
	limit, err := intFlag(args, "limit", 50, 200)
	if err != nil {
		return err
	}
	return withWorkflowRuns(func(ctx context.Context, engine *durable.Engine) error {
		runs, listErr := engine.List(ctx, durable.ListFilter{Workflow: name, Status: durable.Status(status), Limit: limit})
		if listErr != nil {
			return listErr
		}
		c.output.Table([]string{"ID", "WORKFLOW", "STATUS", "FAILED STEP", "WAKE AT", "CREATED"}, workflowRunRows(runs))
		return nil
	})
}

// WorkflowRunsShowCommand prints one run and its steps.
type WorkflowRunsShowCommand struct{ workflowRunCommand }

func NewWorkflowRunsShowCommand() *WorkflowRunsShowCommand {
	return &WorkflowRunsShowCommand{workflowRunCommand{output: console.NewOutput()}}
}

func (c *WorkflowRunsShowCommand) Name() string { return "workflow:runs:show" }
func (c *WorkflowRunsShowCommand) Description() string {
	return "Show one durable workflow run and its steps"
}
func (c *WorkflowRunsShowCommand) Usage() string { return "workflow:runs:show <run-id>" }

func (c *WorkflowRunsShowCommand) Run(args []string) error {
	runID, err := runIDArgument("workflow:runs:show", args)
	if err != nil {
		return err
	}
	return withWorkflowRuns(func(ctx context.Context, engine *durable.Engine) error {
		detail, getErr := engine.Get(ctx, runID)
		if errors.Is(getErr, durable.ErrRunNotFound) {
			return fmt.Errorf("no run %s", runID)
		}
		if getErr != nil {
			return getErr
		}
		c.output.Table([]string{"FIELD", "VALUE"}, [][]string{
			{"id", detail.ID},
			{"workflow", detail.Workflow},
			{"queue", detail.Queue},
			{"status", string(detail.Status)},
			{"cancel requested", fmt.Sprintf("%t", detail.CancelRequested)},
			{"advances", fmt.Sprintf("%d", detail.Advances)},
			{"wake at", formatOptionalTime(detail.WakeAt)},
			{"created", detail.CreatedAt.UTC().Format(time.RFC3339)},
			{"finished", formatOptionalTime(detail.FinishedAt)},
			{"failed step", detail.FailedStep},
			{"error", detail.Error},
		})
		c.output.Table([]string{"STEP", "KIND", "STATUS", "ATTEMPTS", "WAKE AT", "ERROR"}, workflowStepRows(detail.Steps))
		return nil
	})
}

// WorkflowRunsRetryCommand returns one failed run to pending so it continues from the failed step.
type WorkflowRunsRetryCommand struct{ workflowRunCommand }

func NewWorkflowRunsRetryCommand() *WorkflowRunsRetryCommand {
	return &WorkflowRunsRetryCommand{workflowRunCommand{output: console.NewOutput()}}
}

func (c *WorkflowRunsRetryCommand) Name() string { return "workflow:runs:retry" }
func (c *WorkflowRunsRetryCommand) Description() string {
	return "Retry one failed durable workflow run from the step that failed"
}
func (c *WorkflowRunsRetryCommand) Usage() string { return "workflow:runs:retry <run-id>" }

func (c *WorkflowRunsRetryCommand) Run(args []string) error {
	runID, err := runIDArgument("workflow:runs:retry", args)
	if err != nil {
		return err
	}
	return withWorkflowRuns(func(ctx context.Context, engine *durable.Engine) error {
		switch retryErr := engine.Retry(ctx, runID); {
		case errors.Is(retryErr, durable.ErrRunNotFound):
			return fmt.Errorf("no run %s", runID)
		case errors.Is(retryErr, durable.ErrRunNotRetryable):
			return fmt.Errorf("run %s is not failed; only failed runs can be retried", runID)
		case retryErr != nil:
			return retryErr
		}
		slog.InfoContext(ctx, "workflow.run_retried", "run_id", runID)
		c.output.Success("Run %s is pending again; completed steps keep their results", runID)
		return nil
	})
}

// WorkflowRunsCancelCommand cancels one unfinished run.
type WorkflowRunsCancelCommand struct{ workflowRunCommand }

func NewWorkflowRunsCancelCommand() *WorkflowRunsCancelCommand {
	return &WorkflowRunsCancelCommand{workflowRunCommand{output: console.NewOutput()}}
}

func (c *WorkflowRunsCancelCommand) Name() string { return "workflow:runs:cancel" }
func (c *WorkflowRunsCancelCommand) Description() string {
	return "Cancel a durable workflow run, or ask a run that is being advanced to stop"
}
func (c *WorkflowRunsCancelCommand) Usage() string { return "workflow:runs:cancel <run-id>" }

func (c *WorkflowRunsCancelCommand) Run(args []string) error {
	runID, err := runIDArgument("workflow:runs:cancel", args)
	if err != nil {
		return err
	}
	return withWorkflowRuns(func(ctx context.Context, engine *durable.Engine) error {
		switch cancelErr := engine.Cancel(ctx, runID); {
		case errors.Is(cancelErr, durable.ErrRunNotFound):
			return fmt.Errorf("no run %s", runID)
		case errors.Is(cancelErr, durable.ErrRunFinished):
			return fmt.Errorf("run %s already finished", runID)
		case cancelErr != nil:
			return cancelErr
		}
		slog.InfoContext(ctx, "workflow.run_canceled", "run_id", runID)
		c.output.Success("Cancellation recorded for run %s", runID)
		return nil
	})
}

// WorkflowRunsPruneCommand deletes finished runs past the retention window in one bounded batch.
type WorkflowRunsPruneCommand struct{ workflowRunCommand }

func NewWorkflowRunsPruneCommand() *WorkflowRunsPruneCommand {
	return &WorkflowRunsPruneCommand{workflowRunCommand{output: console.NewOutput()}}
}

func (c *WorkflowRunsPruneCommand) Name() string { return "workflow:runs:prune" }
func (c *WorkflowRunsPruneCommand) Description() string {
	return "Delete completed, failed, and canceled workflow runs past the retention window"
}
func (c *WorkflowRunsPruneCommand) Usage() string {
	return "workflow:runs:prune [--older-than=720h] [--batch=1000]"
}

func (c *WorkflowRunsPruneCommand) Run(args []string) error {
	retention := schedules.DefaultWorkflowRunRetention
	if raw, ok := flagValue(args, "older-than"); ok {
		parsed, err := time.ParseDuration(raw)
		if err != nil || parsed < time.Hour {
			return fmt.Errorf("--older-than must be a duration of at least 1h")
		}
		retention = parsed
	}
	batch, err := intFlag(args, "batch", schedules.DefaultWorkflowRunPruneBatch, 10000)
	if err != nil {
		return err
	}
	return withWorkflowRuns(func(ctx context.Context, engine *durable.Engine) error {
		// The workflow:runs:prune schedule runs the same operation.
		deleted, pruneErr := schedules.PruneWorkflowRuns(ctx, engine, retention, batch)
		if pruneErr != nil {
			return pruneErr
		}
		c.output.Success("Pruned %d finished run(s) older than %s", deleted, retention)
		return nil
	})
}

// WorkflowRunsRecoverCommand re-enqueues runs whose wake-up was lost.
type WorkflowRunsRecoverCommand struct{ workflowRunCommand }

func NewWorkflowRunsRecoverCommand() *WorkflowRunsRecoverCommand {
	return &WorkflowRunsRecoverCommand{workflowRunCommand{output: console.NewOutput()}}
}

func (c *WorkflowRunsRecoverCommand) Name() string { return "workflow:runs:recover" }
func (c *WorkflowRunsRecoverCommand) Description() string {
	return "Re-enqueue durable workflow runs whose wake-up job was lost or whose worker died"
}
func (c *WorkflowRunsRecoverCommand) Usage() string { return "workflow:runs:recover [--batch=500]" }

func (c *WorkflowRunsRecoverCommand) Run(args []string) error {
	batch, err := intFlag(args, "batch", schedules.DefaultWorkflowRunRecoverBatch, 500)
	if err != nil {
		return err
	}
	return withWorkflowRuns(func(ctx context.Context, engine *durable.Engine) error {
		// The workflow:runs:recover schedule runs the same operation.
		recovered, recoverErr := schedules.RecoverWorkflowRuns(ctx, engine, batch)
		if recoverErr != nil {
			return recoverErr
		}
		c.output.Success("Re-enqueued %d run(s)", recovered)
		return nil
	})
}
