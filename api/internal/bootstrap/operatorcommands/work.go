package operatorcommands

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/fastagi/fastbuild/api/internal/bootstrap"
	"github.com/fastagi/fastbuild/api/internal/bootstrap/schedules"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
	"github.com/fastagi/fastbuild/api/internal/infra/console"
	infracommands "github.com/fastagi/fastbuild/api/internal/infra/console/commands"
	"github.com/fastagi/fastbuild/api/internal/wiring"
)

// Worker loop names accepted by `work --only`.
const (
	workLoopQueue        = "queue"
	workLoopSchedule     = "schedule"
	workLoopWebhook      = "webhook"
	workLoopNotification = "notification"

	// workShutdownMargin covers the durable driver's completion write after a job returns.
	workShutdownMargin = 15 * time.Second
)

// workLoopNames is the stable start and reporting order.
var workLoopNames = []string{workLoopQueue, workLoopSchedule, workLoopWebhook, workLoopNotification}

type workOptions struct {
	// only is nil when --only was not given.
	only []string
	// queueArgs are the workflow:work flags forwarded to the queue loop.
	queueArgs []string
}

type workLoop struct {
	name string
	run  func(context.Context) error
}

type skippedWorkLoop struct {
	name   string
	reason string
}

// WorkCommand runs every selected background loop in one process.
type WorkCommand struct {
	output *console.Output
}

func NewWorkCommand() *WorkCommand {
	return &WorkCommand{output: console.NewOutput()}
}

func (c *WorkCommand) Name() string { return "work" }
func (c *WorkCommand) Description() string {
	return "Run the queue worker, scheduler, and delivery loops in one process"
}
func (c *WorkCommand) Usage() string {
	return "work [--only=queue,schedule,webhook,notification] [--queue=default] [--concurrency=1]"
}

func (c *WorkCommand) Run(args []string) error {
	options, err := parseWorkArgs(args)
	if err != nil {
		return err
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	selected, skipped, err := planWorkLoops(cfg, options.only)
	if err != nil {
		return err
	}
	if loggerErr := bootstrap.InitLogger(cfg); loggerErr != nil {
		return loggerErr
	}
	application, err := wiring.InitApplicationWithConfig(cfg)
	if err != nil {
		return fmt.Errorf("initialize worker: %w", err)
	}
	tracerProvider := bootstrap.InitTracing(cfg, application.DB)
	defer bootstrap.ShutdownTracing(tracerProvider)

	manager, err := infracommands.BootstrapWorkflowRuntime(cfg, application.DB)
	if err != nil {
		return fmt.Errorf("initialize workflow queue: %w", err)
	}

	loops := make([]workLoop, 0, len(selected))
	for _, name := range selected {
		switch name {
		case workLoopQueue:
			workerCfg, cfgErr := infracommands.QueueWorkerConfig(cfg, options.queueArgs)
			if cfgErr != nil {
				return cfgErr
			}
			loops = append(loops, workLoop{name: name, run: func(ctx context.Context) error {
				return infracommands.RunQueueWorker(ctx, manager, workerCfg)
			}})
		case workLoopSchedule:
			registration, registerErr := schedules.RegisterBuiltin(manager, application)
			if registerErr != nil {
				return registerErr
			}
			loops = append(loops, workLoop{name: name, run: func(ctx context.Context) error {
				infracommands.RunSchedulerLoop(ctx, manager, registration)
				return ctx.Err()
			}})
		case workLoopWebhook:
			if application.WebhookDispatcher == nil {
				return errWebhookRuntimeUnavailable
			}
			loops = append(loops, workLoop{name: name, run: func(ctx context.Context) error {
				_, runErr := startWebhookWorker(ctx, application.WebhookDispatcher, webhookWorkerConfig{
					Batch: defaultWebhookWorkerBatch,
					Poll:  defaultWebhookWorkerPoll,
				})
				return runErr
			}})
		case workLoopNotification:
			if application.NotificationDispatcher == nil {
				return errors.New("notification dispatcher is unavailable")
			}
			loops = append(loops, workLoop{name: name, run: func(ctx context.Context) error {
				_, runErr := infracommands.RunNotificationDeliveryLoop(ctx, application.NotificationDispatcher)
				return runErr
			}})
		}
	}

	for _, loop := range skipped {
		slog.Info("work.loop_skipped", "loop", loop.name, "reason", loop.reason)
	}
	slog.Info("work.started", "loops", selected)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := superviseWorkLoops(ctx, loops, workShutdownGrace(cfg)); err != nil {
		return err
	}
	c.output.Success("Worker stopped")
	return nil
}

// parseWorkArgs validates the command line before any configuration or connection is opened.
func parseWorkArgs(args []string) (workOptions, error) {
	var options workOptions
	seenOnly := false
	for index := 0; index < len(args); index++ {
		argument := args[index]
		name, value, hasValue := strings.Cut(argument, "=")
		switch name {
		case "--only", "--queue", "--concurrency":
		default:
			return workOptions{}, fmt.Errorf("unknown work argument %q", argument)
		}
		if !hasValue {
			if index+1 >= len(args) {
				return workOptions{}, fmt.Errorf("%s requires a value", name)
			}
			index++
			value = args[index]
		}
		if name == "--concurrency" {
			if concurrency, convErr := strconv.Atoi(value); convErr != nil || concurrency < 1 {
				return workOptions{}, fmt.Errorf("--concurrency must be a positive integer, got %q", value)
			}
		}
		if name == "--queue" && strings.TrimSpace(value) == "" {
			return workOptions{}, errors.New("--queue requires a queue name")
		}
		if name != "--only" {
			options.queueArgs = append(options.queueArgs, name+"="+value)
			continue
		}
		if seenOnly {
			return workOptions{}, errors.New("--only may be provided only once")
		}
		seenOnly = true
		only, err := parseWorkLoopNames(value)
		if err != nil {
			return workOptions{}, err
		}
		options.only = only
	}
	return options, nil
}

func parseWorkLoopNames(value string) ([]string, error) {
	requested := map[string]bool{}
	for _, part := range strings.Split(value, ",") {
		name := strings.TrimSpace(part)
		if name == "" {
			return nil, fmt.Errorf("--only requires a comma-separated list of %s", strings.Join(workLoopNames, ", "))
		}
		if !slices.Contains(workLoopNames, name) {
			return nil, fmt.Errorf("unknown worker loop %q in --only; valid loops are %s", name, strings.Join(workLoopNames, ", "))
		}
		requested[name] = true
	}
	only := make([]string, 0, len(requested))
	for _, name := range workLoopNames {
		if requested[name] {
			only = append(only, name)
		}
	}
	return only, nil
}

// workLoopUnavailable returns why the configuration cannot run a loop, or "" when it can.
func workLoopUnavailable(cfg *config.Config, name string) string {
	switch name {
	case workLoopQueue:
		driver := strings.ToLower(strings.TrimSpace(cfg.Queue.Driver))
		if driver == "" || driver == "sync" {
			return "QUEUE_DRIVER=sync runs jobs inline in the caller and has nothing to consume"
		}
	case workLoopSchedule:
		if !cfg.Scheduler.Enabled {
			return "SCHEDULER_ENABLED=false"
		}
	case workLoopWebhook:
		if !cfg.Starters.Selected(config.StarterWebhook) {
			return "webhook starter is not selected in OPTIONAL_STARTERS"
		}
	case workLoopNotification:
		if !cfg.Starters.Selected(config.StarterNotification) {
			return "notification starter is not selected in OPTIONAL_STARTERS"
		}
	}
	return ""
}

// planWorkLoops decides which loops run. Without --only, loops the configuration cannot run are
// skipped. A loop named in --only must be runnable, so a typo or a missing starter fails fast.
func planWorkLoops(cfg *config.Config, only []string) ([]string, []skippedWorkLoop, error) {
	if cfg == nil {
		return nil, nil, errors.New("work requires a configuration snapshot")
	}
	var selected []string
	var skipped []skippedWorkLoop
	if only != nil {
		for _, name := range only {
			if reason := workLoopUnavailable(cfg, name); reason != "" {
				return nil, nil, fmt.Errorf("--only names the %s loop, but %s", name, reason)
			}
			selected = append(selected, name)
		}
		return selected, nil, nil
	}
	for _, name := range workLoopNames {
		if reason := workLoopUnavailable(cfg, name); reason != "" {
			skipped = append(skipped, skippedWorkLoop{name: name, reason: reason})
			continue
		}
		selected = append(selected, name)
	}
	if len(selected) == 0 {
		reasons := make([]string, len(skipped))
		for index, loop := range skipped {
			reasons[index] = loop.name + ": " + loop.reason
		}
		return nil, nil, fmt.Errorf("work has no loop to run (%s)", strings.Join(reasons, "; "))
	}
	return selected, skipped, nil
}

// workShutdownGrace is how long shutdown waits for in-flight work: the queue worker timeout that
// already bounds one job, plus a margin for its completion write.
func workShutdownGrace(cfg *config.Config) time.Duration {
	timeout := cfg.Queue.WorkerTimeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	return timeout + workShutdownMargin
}

type workLoopResult struct {
	name string
	err  error
}

// superviseWorkLoops runs every loop until parent is canceled or one loop stops. A loop that
// returns before shutdown, with or without an error, or panics is a failure: the remaining loops
// are canceled and the error is returned so the process exits non-zero and its supervisor
// restarts it. After cancellation the supervisor waits up to grace for in-flight work.
func superviseWorkLoops(parent context.Context, loops []workLoop, grace time.Duration) error {
	if len(loops) == 0 {
		return errors.New("work has no loop to run")
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()

	results := make(chan workLoopResult, len(loops))
	for _, loop := range loops {
		go func() {
			results <- workLoopResult{name: loop.name, err: runWorkLoop(ctx, loop)}
		}()
	}

	var failure error
	var deadline <-chan time.Time
	canceled := ctx.Done()
	for remaining := len(loops); remaining > 0; {
		select {
		case result := <-results:
			remaining--
			stopping := ctx.Err() != nil
			if err := classifyWorkLoopResult(result, stopping); err != nil {
				slog.Error("work.loop_failed", "loop", result.name, "error", err.Error())
				if failure == nil {
					failure = err
				}
			} else {
				slog.Info("work.loop_stopped", "loop", result.name)
			}
			cancel()
		case <-canceled:
			canceled = nil
			slog.Info("work.stopping", "grace", grace.String())
			timer := time.NewTimer(grace)
			defer timer.Stop()
			deadline = timer.C
		case <-deadline:
			return errors.Join(failure, fmt.Errorf("%d worker loop(s) did not stop within %s", remaining, grace))
		}
	}
	return failure
}

func classifyWorkLoopResult(result workLoopResult, stopping bool) error {
	switch {
	case result.err == nil && stopping:
		return nil
	case result.err == nil:
		return fmt.Errorf("worker loop %q stopped unexpectedly", result.name)
	case stopping && errors.Is(result.err, context.Canceled):
		return nil
	default:
		return fmt.Errorf("worker loop %q failed: %w", result.name, result.err)
	}
}

// runWorkLoop contains a panic so one loop cannot take the process down without the others
// getting their shutdown window.
func runWorkLoop(ctx context.Context, loop workLoop) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			slog.Error("work.loop_panicked", "loop", loop.name, "stack", string(debug.Stack()))
			err = fmt.Errorf("panic: %v", recovered)
		}
	}()
	return loop.run(ctx)
}
