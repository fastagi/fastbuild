package commands

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/fastagi/fastbuild/api/internal/capabilities/workflow"
	"github.com/fastagi/fastbuild/api/internal/infra/console"
)

func queueArgument(command string, args []string) (string, error) {
	if len(args) != 1 || strings.HasPrefix(args[0], "--") || strings.TrimSpace(args[0]) == "" {
		return "", fmt.Errorf("%s requires exactly one queue name", command)
	}
	return strings.TrimSpace(args[0]), nil
}

// pauseArguments reads the queue name and the optional end of a pause. A zero time means no end.
func pauseArguments(args []string, now time.Time) (string, time.Time, error) {
	var (
		names []string
		until time.Time
	)
	for _, arg := range args {
		if !strings.HasPrefix(arg, "--") {
			names = append(names, arg)
			continue
		}
		name, value, _ := strings.Cut(strings.TrimPrefix(arg, "--"), "=")
		if !until.IsZero() {
			return "", time.Time{}, fmt.Errorf("use either --for or --until, once")
		}
		switch name {
		case "for":
			duration, err := time.ParseDuration(value)
			if err != nil || duration <= 0 {
				return "", time.Time{}, fmt.Errorf("--for must be a positive duration such as 30m")
			}
			until = now.Add(duration)
		case "until":
			parsed, err := time.Parse(time.RFC3339, value)
			if err != nil || !parsed.After(now) {
				return "", time.Time{}, fmt.Errorf("--until must be a future RFC 3339 time such as 2026-01-31T18:00:00Z")
			}
			until = parsed
		default:
			return "", time.Time{}, fmt.Errorf("unknown option %s", arg)
		}
	}
	queue, err := queueArgument("workflow:pause", names)
	return queue, until, err
}

// WorkflowPauseCommand stops every worker from taking tasks of one queue.
type WorkflowPauseCommand struct{ durableTaskCommand }

func NewWorkflowPauseCommand() *WorkflowPauseCommand {
	return &WorkflowPauseCommand{durableTaskCommand{output: console.NewOutput()}}
}

func (c *WorkflowPauseCommand) Name() string { return "workflow:pause" }
func (c *WorkflowPauseCommand) Description() string {
	return "Pause a workflow queue on every worker; running tasks finish"
}
func (c *WorkflowPauseCommand) Usage() string {
	return "workflow:pause <queue> [--for=30m | --until=2026-01-31T18:00:00Z]"
}

func (c *WorkflowPauseCommand) Run(args []string) error {
	queue, until, err := pauseArguments(args, time.Now())
	if err != nil {
		return err
	}
	return withDurableDriver(func(ctx context.Context, driver *workflow.PostgresDriver) error {
		if pauseErr := driver.PauseQueue(ctx, queue, until); pauseErr != nil {
			return pauseErr
		}
		end := pauseEndLabel(until)
		slog.InfoContext(ctx, "workflow.queue_paused", "queue", queue, "until", end)
		c.output.Success("Queue %s is paused until %s", queue, end)
		return nil
	})
}

// WorkflowResumeCommand lets workers take tasks of a paused queue again.
type WorkflowResumeCommand struct{ durableTaskCommand }

func NewWorkflowResumeCommand() *WorkflowResumeCommand {
	return &WorkflowResumeCommand{durableTaskCommand{output: console.NewOutput()}}
}

func (c *WorkflowResumeCommand) Name() string        { return "workflow:resume" }
func (c *WorkflowResumeCommand) Description() string { return "Resume a paused workflow queue" }
func (c *WorkflowResumeCommand) Usage() string       { return "workflow:resume <queue>" }

func (c *WorkflowResumeCommand) Run(args []string) error {
	queue, err := queueArgument("workflow:resume", args)
	if err != nil {
		return err
	}
	return withDurableDriver(func(ctx context.Context, driver *workflow.PostgresDriver) error {
		resumed, resumeErr := driver.ResumeQueue(ctx, queue)
		if resumeErr != nil {
			return resumeErr
		}
		if !resumed {
			c.output.Success("Queue %s was not paused", queue)
			return nil
		}
		slog.InfoContext(ctx, "workflow.queue_resumed", "queue", queue)
		c.output.Success("Queue %s is running again", queue)
		return nil
	})
}

// WorkflowPausedCommand lists the paused queues.
type WorkflowPausedCommand struct{ durableTaskCommand }

func NewWorkflowPausedCommand() *WorkflowPausedCommand {
	return &WorkflowPausedCommand{durableTaskCommand{output: console.NewOutput()}}
}

func (c *WorkflowPausedCommand) Name() string        { return "workflow:paused" }
func (c *WorkflowPausedCommand) Description() string { return "List paused workflow queues" }
func (c *WorkflowPausedCommand) Usage() string       { return "workflow:paused" }

func (c *WorkflowPausedCommand) Run(args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("workflow:paused takes no arguments")
	}
	return withDurableDriver(func(ctx context.Context, driver *workflow.PostgresDriver) error {
		pauses, err := driver.PausedQueues(ctx)
		if err != nil {
			return err
		}
		if len(pauses) == 0 {
			c.output.Success("No workflow queue is paused")
			return nil
		}
		c.output.Table([]string{"QUEUE", "PAUSED", "UNTIL"}, pausedQueueRows(pauses))
		return nil
	})
}

func pausedQueueRows(pauses []workflow.QueuePause) [][]string {
	rows := make([][]string, len(pauses))
	for index, pause := range pauses {
		var until time.Time
		if pause.Until != nil {
			until = *pause.Until
		}
		rows[index] = []string{pause.Queue, pause.PausedAt.UTC().Format(time.RFC3339), pauseEndLabel(until)}
	}
	return rows
}

func pauseEndLabel(until time.Time) string {
	if until.IsZero() {
		return "resumed"
	}
	return until.UTC().Format(time.RFC3339)
}
