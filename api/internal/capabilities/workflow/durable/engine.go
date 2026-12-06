package durable

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/fastagi/fastbuild/api/internal/capabilities/workflow"
)

// Options configures a PostgreSQL-backed engine.
type Options struct {
	// Database holds workflow_runs and workflow_run_steps. Required.
	Database *gorm.DB
	// Queue carries the advance jobs. Required. New registers the DurableRunAdvance job on it, so
	// use one engine per queue manager.
	Queue *workflow.QueueManager
	// Transaction and RunInTransaction let Start, StartOnce, and Resume follow the caller's
	// database transaction, and make every run write atomic with the queue job it enqueues. The
	// composition root passes database.TransactionFromContext and a database.RunInSavepoint
	// closure, and gives the queue's PostgreSQL driver the same resolver. Set both or neither;
	// with neither, a queue job is not atomic with the run write and a lost job waits for recovery.
	Transaction      workflow.TransactionResolver
	RunInTransaction func(ctx context.Context, fn func(ctx context.Context) error) error
	// DefaultQueue names the queue for runs started without OnQueue. Empty means "default".
	DefaultQueue string
	// Clock replaces the system clock. Give the queue's PostgreSQL driver the same clock.
	Clock func() time.Time
	// LeaseDuration bounds how long a silent worker keeps a run. Zero means 2 minutes.
	LeaseDuration time.Duration
	// AdvanceBudget is how long one advance keeps running steps before it yields to a new job.
	// Keep it below the queue worker timeout. Zero means 30 seconds.
	AdvanceBudget time.Duration
	// RecoveryGrace is how long a due run may sit without progress before Recover re-enqueues
	// it. Zero means 2 minutes.
	RecoveryGrace time.Duration
	// Logger receives the engine's events. Nil means slog.Default().
	Logger *slog.Logger
}

// Engine runs registered workflows. Create it once at start-up, register every workflow before
// workers start, and share it. A nil *Engine is valid and reports ErrUnavailable, so a process
// without a database can still be wired.
type Engine struct {
	store        store
	clock        func() time.Time
	lease        time.Duration
	budget       time.Duration
	grace        time.Duration
	defaultQueue string
	logger       *slog.Logger

	mu        sync.RWMutex
	workflows map[string]definition
}

// definition is the type-erased side of a registered workflow.
type definition interface {
	// invoke decodes the input, calls the handler, and encodes its output.
	invoke(run *Run) (output []byte, err error)
}

// New builds an engine on PostgreSQL and the workflow queue.
func New(opts Options) (*Engine, error) {
	if opts.Database == nil {
		return nil, errors.New("durable: engine requires a database")
	}
	if opts.Queue == nil {
		return nil, errors.New("durable: engine requires a queue manager")
	}
	if (opts.Transaction == nil) != (opts.RunInTransaction == nil) {
		return nil, errors.New("durable: set Transaction and RunInTransaction together")
	}
	engine := newEngine(opts.Clock, opts.Logger)
	if opts.LeaseDuration > 0 {
		engine.lease = opts.LeaseDuration
	}
	if opts.AdvanceBudget > 0 {
		engine.budget = opts.AdvanceBudget
	}
	if opts.RecoveryGrace > 0 {
		engine.grace = opts.RecoveryGrace
	}
	if name := strings.TrimSpace(opts.DefaultQueue); name != "" {
		engine.defaultQueue = name
	}
	engine.store = newPostgresStore(opts.Database, opts.Transaction, opts.RunInTransaction, queueWaker{manager: opts.Queue})
	registerAdvanceJob(opts.Queue, engine)
	return engine, nil
}

func newEngine(clock func() time.Time, logger *slog.Logger) *Engine {
	if clock == nil {
		clock = time.Now
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Engine{
		clock:        clock,
		lease:        defaultLease,
		budget:       defaultBudget,
		grace:        defaultGrace,
		defaultQueue: defaultQueueName,
		logger:       logger,
		workflows:    map[string]definition{},
	}
}

func (e *Engine) now() time.Time { return e.clock().UTC() }

func (e *Engine) register(name string, def definition) error {
	if e == nil {
		return ErrUnavailable
	}
	name = strings.TrimSpace(name)
	if name == "" || len(name) > maxNameLength {
		return fmt.Errorf("durable: workflow name must be 1 to %d characters", maxNameLength)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, exists := e.workflows[name]; exists {
		return fmt.Errorf("durable: workflow %q is already registered", name)
	}
	e.workflows[name] = def
	return nil
}

func (e *Engine) definition(name string) (definition, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	def, ok := e.workflows[name]
	return def, ok
}

// start stores a pending run and schedules its first advance.
func (e *Engine) start(ctx context.Context, name string, input []byte, key string, opts []StartOption) (string, bool, error) {
	if e == nil {
		return "", false, ErrUnavailable
	}
	if _, ok := e.definition(name); !ok {
		return "", false, fmt.Errorf("%w: %q", ErrWorkflowNotRegistered, name)
	}
	cfg := startConfig{queue: e.defaultQueue}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	cfg.queue = strings.TrimSpace(cfg.queue)
	if cfg.queue == "" || len(cfg.queue) > maxNameLength {
		return "", false, fmt.Errorf("durable: queue name must be 1 to %d characters", maxNameLength)
	}
	now := e.now()
	run := &runPO{
		ID: uuid.NewString(), Workflow: name, Queue: cfg.queue, Status: StatusPending,
		Input: input, WakeAt: &now, CreatedAt: now, UpdatedAt: now,
	}
	if key != "" {
		run.IdempotencyKey = &key
	}
	id, created, err := e.store.insertRun(ctx, run)
	if err != nil {
		return "", false, err
	}
	if created {
		e.logger.InfoContext(ctx, "workflow.run_started", "workflow", name, "run_id", id)
	}
	return id, created, nil
}

// Advance runs one advance of a run: it takes the run's lease, calls the workflow from the top,
// and returns when the run finished or has to wait. It does nothing, and returns nil, when the
// run is finished, not due yet, or owned by another worker. The DurableRunAdvance queue job
// calls it; tests may call it directly.
//
// It returns an error only when the advance should be tried again: the workflow is not registered
// in this process, the context was canceled, or the store failed.
func (e *Engine) Advance(ctx context.Context, runID string) error {
	if e == nil {
		return ErrUnavailable
	}
	now := e.now()
	token := uuid.NewString()
	record, steps, err := e.store.claim(ctx, runID, token, now, now.Add(e.lease))
	if err != nil {
		return err
	}
	if record == nil {
		return nil
	}
	held := lease{runID: record.ID, token: token, fencing: record.FencingToken}

	def, registered := e.definition(record.Workflow)
	if !registered {
		// Another process with newer code may know this workflow; hand the run back untouched.
		e.release(ctx, held, record.Queue)
		return fmt.Errorf("%w: %q", ErrWorkflowNotRegistered, record.Workflow)
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	run := &Run{
		engine: e, ctx: runCtx, record: record, lease: held, started: now,
		steps: make(map[string]*stepPO, len(steps)), seen: map[string]struct{}{},
	}
	for index := range steps {
		run.steps[steps[index].Name] = &steps[index]
	}

	stopHeartbeat := e.heartbeat(runCtx, cancel, held)
	output, handlerErr := def.invoke(run)
	stopHeartbeat()

	return e.settle(ctx, run, output, handlerErr)
}

// settle records the outcome of one handler call.
func (e *Engine) settle(ctx context.Context, run *Run, output []byte, handlerErr error) error {
	record := run.record
	switch run.outcome {
	case outcomeSuspended:
		return nil
	case outcomeLeaseLost:
		e.logger.WarnContext(ctx, "workflow.run_lease_lost", "workflow", record.Workflow, "run_id", record.ID)
		return nil
	case outcomeCanceled:
		e.logger.InfoContext(ctx, "workflow.run_canceled", "workflow", record.Workflow, "run_id", record.ID)
		return nil
	case outcomeAborted:
		e.release(ctx, run.lease, record.Queue)
		if ctx.Err() == nil && errors.Is(run.halt, context.Canceled) {
			// Only the run's own context ended: a cancel request or a lost lease, seen by the
			// heartbeat. There is nothing for the queue to retry.
			return nil
		}
		return run.halt
	case outcomeNone, outcomeFatal:
		// The handler returned: its result, or the fatal step failure, finishes the run below.
	}

	done := completion{status: StatusCompleted, output: output, now: e.now()}
	failure := handlerErr
	if run.outcome == outcomeFatal {
		failure = run.halt
	}
	if failure != nil {
		done = completion{status: StatusFailed, errorMessage: truncateError(failure.Error()), now: e.now()}
		var stepErr *StepError
		if run.outcome != outcomeFatal && errors.As(failure, &stepErr) {
			done.failedStep = stepErr.Step
		}
	}
	// The outcome must be recorded even when the job context is already ending.
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	switch err := e.store.finish(finishCtx, run.lease, done); {
	case errors.Is(err, ErrLeaseLost):
		e.logger.WarnContext(ctx, "workflow.run_lease_lost", "workflow", record.Workflow, "run_id", record.ID)
		return nil
	case errors.Is(err, errRunCanceled):
		e.logger.InfoContext(ctx, "workflow.run_canceled", "workflow", record.Workflow, "run_id", record.ID)
		return nil
	case err != nil:
		return err
	}
	if done.status == StatusCompleted {
		e.logger.InfoContext(ctx, "workflow.run_completed", "workflow", record.Workflow, "run_id", record.ID)
	} else {
		e.logger.ErrorContext(ctx, "workflow.run_failed",
			"workflow", record.Workflow, "run_id", record.ID, "step", done.failedStep, "error", done.errorMessage)
	}
	return nil
}

// release hands a claimed run back as pending without scheduling a job: the caller returns an
// error, so the queue retries its job, and recovery covers a queue that does not.
func (e *Engine) release(ctx context.Context, held lease, queue string) {
	releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	now := e.now()
	_, _, err := e.store.suspend(releaseCtx, held, suspension{status: StatusPending, wakeAt: now, now: now, queue: queue})
	if err != nil && !errors.Is(err, ErrLeaseLost) && !errors.Is(err, errRunCanceled) {
		e.logger.WarnContext(ctx, "workflow.run_release_failed", "run_id", held.runID, "error", err.Error())
	}
}

// heartbeat keeps the lease alive while the handler runs and cancels the handler's context when
// the lease is lost or a cancel was requested. The returned function stops it and waits.
func (e *Engine) heartbeat(ctx context.Context, cancel context.CancelFunc, held lease) func() {
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(e.lease / 3)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				now := e.now()
				canceled, err := e.store.heartbeat(ctx, held, now, now.Add(e.lease))
				if canceled || errors.Is(err, ErrLeaseLost) {
					cancel()
					return
				}
			}
		}
	}()
	return func() {
		close(stop)
		<-done
	}
}

// Cancel stops a run. A run that no worker is advancing becomes canceled at once. A run that is
// being advanced gets a cancel request: its handler context is canceled at the next heartbeat,
// its next checkpoint is refused, and it then becomes canceled. A step that is already running
// may still finish its side effect. Cancel follows the caller's transaction when there is one.
func (e *Engine) Cancel(ctx context.Context, runID string) error {
	if e == nil {
		return ErrUnavailable
	}
	return e.store.cancel(ctx, runID, e.now())
}

// Retry returns a failed run to pending. The step that failed the run is cleared so it runs
// again with a fresh attempt budget; every completed step keeps its result.
func (e *Engine) Retry(ctx context.Context, runID string) error {
	if e == nil {
		return ErrUnavailable
	}
	return e.store.retry(ctx, runID, e.now())
}

// Recover re-enqueues runs whose wake-up was lost: runs that have been due, or whose lease has
// been expired, for longer than the recovery grace. It handles at most limit runs (1 to 500) and
// returns how many it re-enqueued. Running it more often than needed is safe.
func (e *Engine) Recover(ctx context.Context, limit int) (int, error) {
	if e == nil {
		return 0, ErrUnavailable
	}
	if limit < 1 || limit > maxRecoverLimit {
		return 0, fmt.Errorf("limit must be between 1 and %d", maxRecoverLimit)
	}
	now := e.now()
	return e.store.recoverLost(ctx, now, now.Add(-e.grace), limit)
}

// Prune deletes at most batch (1 to 10,000) completed, failed, or canceled runs that finished
// before the cutoff, with their steps. Unfinished runs are never pruned.
func (e *Engine) Prune(ctx context.Context, before time.Time, batch int) (int64, error) {
	if e == nil {
		return 0, ErrUnavailable
	}
	if batch < 1 || batch > maxPruneBatch {
		return 0, fmt.Errorf("batch must be between 1 and %d", maxPruneBatch)
	}
	return e.store.prune(ctx, before.UTC(), batch)
}

// Get returns one run with its steps.
func (e *Engine) Get(ctx context.Context, runID string) (RunDetail, error) {
	if e == nil {
		return RunDetail{}, ErrUnavailable
	}
	record, steps, err := e.store.get(ctx, runID)
	if err != nil {
		return RunDetail{}, err
	}
	detail := RunDetail{RunSummary: summarize(record), Steps: make([]StepSummary, len(steps))}
	for index, step := range steps {
		detail.Steps[index] = StepSummary{
			Name: step.Name, Kind: step.Kind, Status: step.Status, Attempts: step.Attempts,
			Error: step.ErrorMessage, WakeAt: step.WakeAt, UpdatedAt: step.UpdatedAt,
		}
		if step.Kind == kindWait {
			detail.Steps[index].TokenID = step.ID
		}
	}
	return detail, nil
}

// List returns runs, newest first.
func (e *Engine) List(ctx context.Context, filter ListFilter) ([]RunSummary, error) {
	if e == nil {
		return nil, ErrUnavailable
	}
	if filter.Limit == 0 {
		filter.Limit = 50
	}
	if filter.Limit < 1 || filter.Limit > maxListLimit {
		return nil, fmt.Errorf("limit must be between 1 and %d", maxListLimit)
	}
	if filter.Status != "" && !validStatus(filter.Status) {
		return nil, fmt.Errorf("unknown run status %q", filter.Status)
	}
	records, err := e.store.list(ctx, filter)
	if err != nil {
		return nil, err
	}
	summaries := make([]RunSummary, len(records))
	for index := range records {
		summaries[index] = summarize(&records[index])
	}
	return summaries, nil
}

func summarize(record *runPO) RunSummary {
	return RunSummary{
		ID: record.ID, Workflow: record.Workflow, Queue: record.Queue, Status: record.Status,
		FailedStep: record.FailedStep, Error: record.ErrorMessage, Advances: record.Advances,
		WakeAt: record.WakeAt, CancelRequested: record.CancelRequestedAt != nil,
		CreatedAt: record.CreatedAt, UpdatedAt: record.UpdatedAt, FinishedAt: record.FinishedAt,
	}
}

// Workflow is a registered workflow with typed input and output.
type Workflow[In, Out any] struct {
	engine *Engine
	name   string
	fn     func(run *Run, in In) (Out, error)
}

// Register adds a workflow to the engine and returns its typed handle. Register every workflow
// at start-up, in every process that runs queue workers. The handler is called from the top on
// every advance, so everything with an effect, and everything that may differ between two calls
// (time, random values, reads of changing data), belongs inside a step. It panics on an invalid
// or duplicate name, like other start-up wiring mistakes. On a nil engine the handle reports
// ErrUnavailable.
func Register[In, Out any](e *Engine, name string, fn func(run *Run, in In) (Out, error)) *Workflow[In, Out] {
	w := &Workflow[In, Out]{engine: e, name: strings.TrimSpace(name), fn: fn}
	if e == nil {
		return w
	}
	if fn == nil {
		panic("durable: workflow " + name + " has no handler")
	}
	if err := e.register(w.name, w); err != nil {
		panic(err.Error())
	}
	return w
}

// Name returns the registered workflow name.
func (w *Workflow[In, Out]) Name() string { return w.name }

func (w *Workflow[In, Out]) invoke(run *Run) (output []byte, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("workflow panicked: %v", recovered)
		}
	}()
	var in In
	if decodeErr := json.Unmarshal(run.record.Input, &in); decodeErr != nil {
		return nil, fmt.Errorf("%w: workflow input: %s", ErrResultDecode, decodeErr.Error())
	}
	out, err := w.fn(run, in)
	if err != nil {
		return nil, err
	}
	encoded, encodeErr := json.Marshal(out)
	if encodeErr != nil {
		return nil, fmt.Errorf("encode workflow output: %w", encodeErr)
	}
	return encoded, nil
}

// Start creates a run and schedules its first advance. Inside database.RunInTransaction the run
// and its queue job are written in that transaction: they exist only if it commits. It returns
// the run ID.
func (w *Workflow[In, Out]) Start(ctx context.Context, in In, opts ...StartOption) (string, error) {
	input, err := json.Marshal(in)
	if err != nil {
		return "", fmt.Errorf("encode workflow input: %w", err)
	}
	id, _, err := w.engine.start(ctx, w.name, input, "", opts)
	return id, err
}

// StartOnce is Start made idempotent by key, unique per workflow name. The first call creates the
// run. Every later call with the same key returns that run's ID and created=false, whatever input
// it passes, for as long as the first run has not been pruned.
func (w *Workflow[In, Out]) StartOnce(ctx context.Context, key string, in In, opts ...StartOption) (runID string, created bool, err error) {
	key = strings.TrimSpace(key)
	if key == "" || len(key) > maxNameLength {
		return "", false, fmt.Errorf("durable: idempotency key must be 1 to %d characters", maxNameLength)
	}
	input, err := json.Marshal(in)
	if err != nil {
		return "", false, fmt.Errorf("encode workflow input: %w", err)
	}
	return w.engine.start(ctx, w.name, input, key, opts)
}

// Result returns the run's status and, once it is completed, its output. A run of another
// workflow reports ErrRunNotFound. For the failure text of a failed run use Engine.Get.
func (w *Workflow[In, Out]) Result(ctx context.Context, runID string) (Out, Status, error) {
	var out Out
	if w.engine == nil {
		return out, "", ErrUnavailable
	}
	record, _, err := w.engine.store.get(ctx, runID)
	if err != nil {
		return out, "", err
	}
	if record.Workflow != w.name {
		return out, "", ErrRunNotFound
	}
	if record.Status != StatusCompleted {
		return out, record.Status, nil
	}
	if err := json.Unmarshal(record.Output, &out); err != nil {
		return out, record.Status, fmt.Errorf("%w: workflow output: %s", ErrResultDecode, err.Error())
	}
	return out, record.Status, nil
}
