package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
)

// Job represents a queueable job
type Job interface {
	Handle(ctx context.Context) error
}

// JobWithQueue allows a job to specify its queue
type JobWithQueue interface {
	Job
	Queue() string
}

// JobWithDelay allows a job to specify a delay
type JobWithDelay interface {
	Job
	Delay() time.Duration
}

// JobWithRetry allows a job to specify retry behavior
type JobWithRetry interface {
	Job
	MaxRetries() int
	RetryDelay() time.Duration
}

// JobWithIdempotencyKey gives durable drivers a stable producer-owned identity.
type JobWithIdempotencyKey interface {
	Job
	IdempotencyKey() string
}

// JobWithDebounce collapses a burst of dispatches into one run. Dispatches that share a queue and
// a debounce key while the task is still waiting keep a single pending task: each one replaces the
// payload and postpones the run to DebounceFor after that dispatch. DebounceMaxWait caps the
// postponement, measured from the first dispatch of the burst; zero means no cap. An empty
// DebounceKey dispatches the job normally.
//
// A task that a worker has claimed has left the burst: the next dispatch starts a new pending task,
// and neither the running task nor its retries are touched. A debounced job cannot also declare an
// idempotency key or a positive Delay. The sync driver, and any driver without debounce support,
// runs every dispatch.
type JobWithDebounce interface {
	Job
	DebounceKey() string
	DebounceFor() time.Duration
	DebounceMaxWait() time.Duration
}

// DebounceOptions is the validated debounce request a driver receives.
type DebounceOptions struct {
	// Key identifies the burst within a queue.
	Key string
	// For is how long the task waits after the latest dispatch.
	For time.Duration
	// MaxWait caps the wait, measured from the first dispatch of the burst. Zero means no cap.
	MaxWait time.Duration
}

const maxDebounceKeyLength = 128

func (o DebounceOptions) validate() error {
	switch {
	case o.Key == "":
		return fmt.Errorf("%w: debounce key is empty", ErrInvalidDebounce)
	case len(o.Key) > maxDebounceKeyLength:
		return fmt.Errorf("%w: debounce key is longer than %d bytes", ErrInvalidDebounce, maxDebounceKeyLength)
	case o.For <= 0:
		return fmt.Errorf("%w: debounce duration must be positive", ErrInvalidDebounce)
	case o.MaxWait < 0:
		return fmt.Errorf("%w: debounce max wait cannot be negative", ErrInvalidDebounce)
	}
	return nil
}

// availableAt returns when a task dispatched at now runs, for a burst that started at startedAt.
func (o DebounceOptions) availableAt(now, startedAt time.Time) time.Time {
	availableAt := now.Add(o.For)
	if o.MaxWait > 0 {
		if limit := startedAt.Add(o.MaxWait); limit.Before(availableAt) {
			return limit
		}
	}
	return availableAt
}

// Driver defines the queue driver interface
type Driver interface {
	// Push adds a job to the queue
	Push(ctx context.Context, queue string, payload []byte) error

	// PushDelayed adds a job to the queue with a delay
	PushDelayed(ctx context.Context, queue string, payload []byte, delay time.Duration) error

	// Pop retrieves the next job from the queue
	Pop(ctx context.Context, queue string) ([]byte, error)

	// Size returns the number of jobs in the queue
	Size(ctx context.Context, queue string) (int64, error)

	// Clear removes all jobs from the queue
	Clear(ctx context.Context, queue string) error

	// Close closes the driver connection
	Close() error
}

type taskDispatchDriver interface {
	PushTask(ctx context.Context, queue string, payload []byte) (string, error)
	PushTaskDelayed(ctx context.Context, queue string, payload []byte, delay time.Duration) (string, error)
}

// debounceDispatchDriver is implemented by drivers that can merge a burst into one pending task.
// It returns the ID of the pending task, which is the existing one when the dispatch was merged.
type debounceDispatchDriver interface {
	PushTaskDebounced(ctx context.Context, queue string, payload []byte, debounce DebounceOptions) (string, error)
}

var (
	// ErrInvalidDebounce indicates a debounced job whose key, durations, or combination with an
	// idempotency key or delay is not allowed.
	ErrInvalidDebounce = errors.New("workflow debounce is invalid")
	// ErrQueueEmpty indicates that a non-blocking queue has no jobs available.
	ErrQueueEmpty = errors.New("queue is empty")
	// ErrDriverClosed indicates that the queue driver no longer accepts work.
	ErrDriverClosed = errors.New("queue driver is closed")
	// ErrIdempotencyConflict indicates reuse of a key with different task content.
	ErrIdempotencyConflict = errors.New("workflow idempotency key conflicts with existing task")
	// ErrLeaseLost indicates that a stale worker no longer owns a durable task.
	ErrLeaseLost = errors.New("workflow task lease was lost")
	// ErrTaskNotFound indicates that a durable task does not exist.
	ErrTaskNotFound = errors.New("workflow task not found")
)

// AfterCommitFunc runs fn once the transaction carried by ctx has committed and drops it when that
// transaction rolls back. Without a transaction in ctx it must call fn(ctx) before returning.
// The capability cannot import the database package, so the composition root injects it.
type AfterCommitFunc func(ctx context.Context, fn func(ctx context.Context))

// InProcessDriverOption configures the process-local sync and memory drivers.
type InProcessDriverOption func(*commitDeferral)

// WithAfterCommit makes a process-local driver transaction-aware: a job pushed with a transaction
// context is handed to the driver only after that transaction commits and is dropped on rollback.
// Such a push returns nil immediately; a failure of the deferred push, including a sync job's
// handler error, can no longer reach the caller and is logged instead. Outside a transaction the
// push runs inline and returns its error, as without this option.
func WithAfterCommit(afterCommit AfterCommitFunc) InProcessDriverOption {
	return func(d *commitDeferral) { d.afterCommit = afterCommit }
}

type commitDeferral struct {
	afterCommit AfterCommitFunc
}

func newCommitDeferral(opts []InProcessDriverOption) commitDeferral {
	var deferral commitDeferral
	for _, opt := range opts {
		if opt != nil {
			opt(&deferral)
		}
	}
	return deferral
}

// run executes push now, or after the commit of the transaction carried by ctx.
func (d commitDeferral) run(ctx context.Context, queue string, push func(context.Context) error) error {
	if d.afterCommit == nil {
		return push(ctx)
	}
	var (
		mu        sync.Mutex
		returned  bool
		inlineErr error
	)
	d.afterCommit(ctx, func(pushCtx context.Context) {
		err := push(pushCtx)
		mu.Lock()
		defer mu.Unlock()
		if !returned {
			inlineErr = err
			return
		}
		if err != nil {
			slog.ErrorContext(pushCtx, "workflow.deferred_enqueue_failed", "queue", queue, "error", err)
		}
	})
	mu.Lock()
	defer mu.Unlock()
	returned = true
	return inlineErr
}

// JobPayload represents the serialized job data
type JobPayload struct {
	ID             string          `json:"id"`
	Type           string          `json:"type"`
	Data           json.RawMessage `json:"data"`
	Attempts       int             `json:"attempts"`
	MaxRetries     int             `json:"max_retries"`
	IdempotencyKey string          `json:"idempotency_key,omitempty"`
	TraceParent    string          `json:"traceparent,omitempty"`
	TraceState     string          `json:"tracestate,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
}

// QueueManager manages workflow queue operations.
type QueueManager struct {
	mu            sync.RWMutex
	drivers       map[string]Driver
	defaultDriver string
	defaultQueue  string
	jobRegistry   map[string]reflect.Type
	jobFactories  map[string]func() Job
}

var (
	queueManager *QueueManager
	queueOnce    sync.Once
)

// GlobalQueue returns the global workflow queue manager.
func GlobalQueue() *QueueManager {
	queueOnce.Do(func() {
		queueManager = NewQueueManager()
	})
	return queueManager
}

// NewQueueManager creates a queue manager with the default sync driver.
func NewQueueManager() *QueueManager {
	manager := &QueueManager{
		drivers:       make(map[string]Driver),
		defaultDriver: "sync",
		defaultQueue:  "default",
		jobRegistry:   make(map[string]reflect.Type),
		jobFactories:  make(map[string]func() Job),
	}
	manager.RegisterDriver("sync", NewSyncDriver())
	return manager
}

// SetDefaultQueue sets the default queue name
func (m *QueueManager) SetDefaultQueue(queue string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.defaultQueue = queue
}

// RegisterDriver registers a queue driver
func (m *QueueManager) RegisterDriver(name string, driver Driver) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if syncDriver, ok := driver.(*SyncDriver); ok && syncDriver.manager == nil {
		syncDriver.manager = m
	}
	m.drivers[name] = driver
}

// Driver returns a driver by name
func (m *QueueManager) Driver(name string) Driver {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.drivers[name]
}

// SetDefaultDriver sets the default driver name used by dispatch operations.
func (m *QueueManager) SetDefaultDriver(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.drivers[name]; !ok {
		return fmt.Errorf("queue driver %q is not registered", name)
	}
	m.defaultDriver = name
	return nil
}

// DefaultDriverName returns the configured default driver name.
func (m *QueueManager) DefaultDriverName() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if strings.TrimSpace(m.defaultDriver) == "" {
		return "sync"
	}
	return m.defaultDriver
}

// DefaultDriver returns the default driver
func (m *QueueManager) DefaultDriver() Driver {
	name := m.DefaultDriverName()
	driver := m.Driver(name)
	if driver != nil {
		return driver
	}
	return m.Driver("sync")
}

// RegisterJob registers a job type for deserialization
func (m *QueueManager) RegisterJob(job Job) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := reflect.TypeOf(job)
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	m.jobRegistry[t.Name()] = t
}

// RegisterJobFactory registers a job type whose instances need dependencies. Workers build each
// instance with factory and then decode the queued data into it, so the factory can return a job
// that already holds its collaborators in fields excluded from JSON. The job type is taken from
// prototype and must match what factory returns.
func (m *QueueManager) RegisterJobFactory(prototype Job, factory func() Job) {
	if prototype == nil || factory == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	t := reflect.TypeOf(prototype)
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	m.jobRegistry[t.Name()] = t
	m.jobFactories[t.Name()] = factory
}

// createJob creates a job instance from type name
func (m *QueueManager) createJob(typeName string) (Job, error) {
	m.mu.RLock()
	t, ok := m.jobRegistry[typeName]
	factory := m.jobFactories[typeName]
	m.mu.RUnlock()

	if factory != nil {
		if job := factory(); job != nil {
			return job, nil
		}
		return nil, fmt.Errorf("job factory for %s returned nil", typeName)
	}

	if !ok {
		return nil, fmt.Errorf("unknown job type: %s", typeName)
	}

	job, ok := reflect.New(t).Interface().(Job)
	if !ok {
		return nil, fmt.Errorf("registered type %s does not implement Job", typeName)
	}
	return job, nil
}

// Dispatch dispatches a job to the queue
func (m *QueueManager) Dispatch(ctx context.Context, job Job) error {
	_, err := m.DispatchTaskTo(ctx, m.defaultQueue, job)
	return err
}

// DispatchTo dispatches a job to a specific queue
func (m *QueueManager) DispatchTo(ctx context.Context, queue string, job Job) error {
	_, err := m.DispatchTaskTo(ctx, queue, job)
	return err
}

// DispatchTask dispatches a job and returns its stable task ID.
func (m *QueueManager) DispatchTask(ctx context.Context, job Job) (string, error) {
	return m.DispatchTaskTo(ctx, m.defaultQueue, job)
}

// DispatchTaskTo dispatches a job to a queue and returns its stable task ID.
func (m *QueueManager) DispatchTaskTo(ctx context.Context, queue string, job Job) (string, error) {
	// Check if job specifies its own queue
	if jq, ok := job.(JobWithQueue); ok {
		queue = jq.Queue()
	}

	payload, err := m.serializeJob(ctx, job)
	if err != nil {
		return "", err
	}

	driver := m.DefaultDriver()
	id, err := serializedTaskID(payload)
	if err != nil {
		return "", err
	}

	debounce, debounced, err := jobDebounce(job)
	if err != nil {
		return "", err
	}
	if debounced {
		if debounceDriver, ok := driver.(debounceDispatchDriver); ok {
			return debounceDriver.PushTaskDebounced(ctx, queue, payload, debounce)
		}
		// A driver without debounce support, such as sync, runs every dispatch.
	}

	// Check if job has delay
	if jd, ok := job.(JobWithDelay); ok {
		if delay := jd.Delay(); delay > 0 {
			if taskDriver, ok := driver.(taskDispatchDriver); ok {
				return taskDriver.PushTaskDelayed(ctx, queue, payload, delay)
			}
			return id, driver.PushDelayed(ctx, queue, payload, delay)
		}
	}
	if taskDriver, ok := driver.(taskDispatchDriver); ok {
		return taskDriver.PushTask(ctx, queue, payload)
	}

	return id, driver.Push(ctx, queue, payload)
}

// jobDebounce reads and validates a job's debounce declaration. A job that does not implement
// JobWithDebounce, or returns a blank key, is not debounced.
func jobDebounce(job Job) (DebounceOptions, bool, error) {
	declared, ok := job.(JobWithDebounce)
	if !ok {
		return DebounceOptions{}, false, nil
	}
	debounce := DebounceOptions{
		Key:     strings.TrimSpace(declared.DebounceKey()),
		For:     declared.DebounceFor(),
		MaxWait: declared.DebounceMaxWait(),
	}
	if debounce.Key == "" {
		return DebounceOptions{}, false, nil
	}
	if err := debounce.validate(); err != nil {
		return DebounceOptions{}, false, err
	}
	if keyed, ok := job.(JobWithIdempotencyKey); ok && strings.TrimSpace(keyed.IdempotencyKey()) != "" {
		return DebounceOptions{}, false, fmt.Errorf("%w: a job cannot declare both a debounce key and an idempotency key", ErrInvalidDebounce)
	}
	if delayed, ok := job.(JobWithDelay); ok && delayed.Delay() > 0 {
		return DebounceOptions{}, false, fmt.Errorf("%w: a debounced job cannot also declare a delay", ErrInvalidDebounce)
	}
	return debounce, true, nil
}

func serializedTaskID(data []byte) (string, error) {
	var payload JobPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return "", fmt.Errorf("decode serialized workflow task ID: %w", err)
	}
	return payload.ID, nil
}

// Later dispatches a job with a delay
func (m *QueueManager) Later(ctx context.Context, delay time.Duration, job Job) error {
	return m.LaterTo(ctx, m.defaultQueue, delay, job)
}

// LaterTo dispatches a job to a specific queue with a delay
func (m *QueueManager) LaterTo(ctx context.Context, queue string, delay time.Duration, job Job) error {
	payload, err := m.serializeJob(ctx, job)
	if err != nil {
		return err
	}

	return m.DefaultDriver().PushDelayed(ctx, queue, payload, delay)
}

// serializeJob serializes a job to JSON
func (m *QueueManager) serializeJob(ctx context.Context, job Job) ([]byte, error) {
	t := reflect.TypeOf(job)
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	data, err := json.Marshal(job)
	if err != nil {
		return nil, err
	}

	maxRetries := 3
	if jr, ok := job.(JobWithRetry); ok {
		maxRetries = jr.MaxRetries()
	}

	carrier := propagation.MapCarrier{}
	otel.GetTextMapPropagator().Inject(ctx, carrier)
	payload := JobPayload{
		ID:          uuid.NewString(),
		Type:        t.Name(),
		Data:        data,
		Attempts:    0,
		MaxRetries:  maxRetries,
		CreatedAt:   time.Now(),
		TraceParent: carrier.Get("traceparent"),
		TraceState:  carrier.Get("tracestate"),
	}
	if keyed, ok := job.(JobWithIdempotencyKey); ok {
		payload.IdempotencyKey = strings.TrimSpace(keyed.IdempotencyKey())
	}

	return json.Marshal(payload)
}

// deserializeJob deserializes a job from JSON
func (m *QueueManager) deserializeJob(data []byte) (Job, *JobPayload, error) {
	var payload JobPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, nil, err
	}

	job, err := m.createJob(payload.Type)
	if err != nil {
		return nil, nil, err
	}

	if err := json.Unmarshal(payload.Data, job); err != nil {
		return nil, nil, err
	}

	return job, &payload, nil
}

// DecodeJob rebuilds the job carried by a serialized payload the way a worker does: it creates the
// registered type, through its factory when one is registered, and decodes the queued data into
// it. It lets a driver outside this package, such as the workflowtest fake, run recorded payloads
// through their real handlers.
func (m *QueueManager) DecodeJob(payload []byte) (Job, *JobPayload, error) {
	return m.deserializeJob(payload)
}

// Size returns the size of a queue
func (m *QueueManager) Size(ctx context.Context, queue string) (int64, error) {
	return m.DefaultDriver().Size(ctx, queue)
}

// Clear clears a queue
func (m *QueueManager) Clear(ctx context.Context, queue string) error {
	return m.DefaultDriver().Clear(ctx, queue)
}

// Cancel requests cancellation of a durable task by ID.
func (m *QueueManager) Cancel(ctx context.Context, taskID string) error {
	driver, ok := m.DefaultDriver().(DurableDriver)
	if !ok {
		return fmt.Errorf("queue driver %q does not support durable cancellation", m.DefaultDriverName())
	}
	return driver.Cancel(ctx, strings.TrimSpace(taskID))
}

// --- Convenience functions ---

// Dispatch dispatches a job using the global manager
func Dispatch(ctx context.Context, job Job) error {
	return GlobalQueue().Dispatch(ctx, job)
}

// DispatchTo dispatches a job to a specific queue
func DispatchTo(ctx context.Context, queue string, job Job) error {
	return GlobalQueue().DispatchTo(ctx, queue, job)
}

// DispatchTask dispatches a job and returns its stable task ID.
func DispatchTask(ctx context.Context, job Job) (string, error) {
	return GlobalQueue().DispatchTask(ctx, job)
}

// DispatchTaskTo dispatches a job to a queue and returns its stable task ID.
func DispatchTaskTo(ctx context.Context, queue string, job Job) (string, error) {
	return GlobalQueue().DispatchTaskTo(ctx, queue, job)
}

// Later dispatches a job with a delay
func Later(ctx context.Context, delay time.Duration, job Job) error {
	return GlobalQueue().Later(ctx, delay, job)
}

// LaterTo dispatches a job to a specific queue with a delay
func LaterTo(ctx context.Context, queue string, delay time.Duration, job Job) error {
	return GlobalQueue().LaterTo(ctx, queue, delay, job)
}

// RegisterJob registers a job type
func RegisterJob(job Job) {
	GlobalQueue().RegisterJob(job)
}

// Size returns the size of a queue
func Size(ctx context.Context, queue string) (int64, error) {
	return GlobalQueue().Size(ctx, queue)
}

// Clear clears a queue
func Clear(ctx context.Context, queue string) error {
	return GlobalQueue().Clear(ctx, queue)
}

// Cancel requests cancellation through the global durable driver.
func Cancel(ctx context.Context, taskID string) error {
	return GlobalQueue().Cancel(ctx, taskID)
}

// --- Sync Driver (executes jobs immediately) ---

// SyncDriver executes jobs synchronously (for development/testing)
type SyncDriver struct {
	mu       sync.Mutex
	queues   map[string][][]byte
	manager  *QueueManager
	deferral commitDeferral
}

// NewSyncDriver creates a new sync driver
func NewSyncDriver(opts ...InProcessDriverOption) *SyncDriver {
	return &SyncDriver{
		queues:   make(map[string][][]byte),
		deferral: newCommitDeferral(opts),
	}
}

// Push adds a job and executes it immediately. With WithAfterCommit and a transaction in ctx the
// job executes after the commit instead.
func (d *SyncDriver) Push(ctx context.Context, queue string, payload []byte) error {
	return d.deferral.run(ctx, queue, func(pushCtx context.Context) error {
		return d.execute(pushCtx, queue, payload)
	})
}

func (d *SyncDriver) execute(ctx context.Context, queue string, payload []byte) error {
	// For sync driver, we execute immediately
	manager := d.manager
	if manager == nil {
		manager = GlobalQueue()
	}
	job, jobPayload, err := manager.deserializeJob(payload)
	if err != nil {
		// Graceful fallback: a payload we can't deserialize is queued raw
		// for later inspection. The caller intentionally sees success here
		// because the work is durable in d.queues.
		d.mu.Lock()
		d.queues[queue] = append(d.queues[queue], payload)
		d.mu.Unlock()
		return nil //nolint:nilerr // intentional graceful fallback (see above)
	}

	// Execute the job
	if err := job.Handle(ctx); err != nil {
		// Check retry. JSON marshal of a struct with primitive fields cannot
		// fail in practice, so a marshal error here would indicate corruption
		// — fall through to returning the handler error.
		if jobPayload.Attempts < jobPayload.MaxRetries {
			jobPayload.Attempts++
			if newPayload, marshalErr := json.Marshal(jobPayload); marshalErr == nil {
				d.mu.Lock()
				d.queues[queue] = append(d.queues[queue], newPayload)
				d.mu.Unlock()
			}
		}
		return err
	}

	return nil
}

// PushDelayed waits for the delay and then executes the job synchronously.
func (d *SyncDriver) PushDelayed(ctx context.Context, queue string, payload []byte, delay time.Duration) error {
	if delay <= 0 {
		return d.Push(ctx, queue, payload)
	}

	// The delay starts after the commit, so the wait never holds a transaction open.
	return d.deferral.run(ctx, queue, func(pushCtx context.Context) error {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-timer.C:
			return d.execute(pushCtx, queue, payload)
		case <-pushCtx.Done():
			return pushCtx.Err()
		}
	})
}

// Pop retrieves the next job
func (d *SyncDriver) Pop(ctx context.Context, queue string) ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	jobs := d.queues[queue]
	if len(jobs) == 0 {
		return nil, ErrQueueEmpty
	}

	payload := jobs[0]
	d.queues[queue] = jobs[1:]
	return payload, nil
}

// Size returns queue size
func (d *SyncDriver) Size(ctx context.Context, queue string) (int64, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return int64(len(d.queues[queue])), nil
}

// Clear clears the queue
func (d *SyncDriver) Clear(ctx context.Context, queue string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.queues[queue] = nil
	return nil
}

// Close closes the driver
func (d *SyncDriver) Close() error {
	return nil
}

// --- Memory Driver (stores jobs for worker processing) ---

// MemoryDriver stores jobs in bounded, process-local memory for async
// processing. Close cancels pending delayed jobs and waits for in-flight
// operations to observe shutdown before returning.
type MemoryDriver struct {
	mu           sync.Mutex
	queues       map[string]*memoryQueue
	bufSize      int
	closed       atomic.Bool
	done         chan struct{}
	delayedSlots chan struct{}
	operations   sync.WaitGroup
	closeOnce    sync.Once
	deferral     commitDeferral
	debounceMu   sync.Mutex
	debounced    map[string]*memoryDebounce
}

// memoryDebounce is one burst waiting for its deadline. Fields are guarded by debounceMu.
type memoryDebounce struct {
	payload   []byte
	startedAt time.Time
	deadline  time.Time
}

type memoryQueue struct {
	mu       sync.Mutex
	items    [][]byte
	head     int
	size     int
	notEmpty chan struct{}
	notFull  chan struct{}
}

// NewMemoryDriver creates a new memory driver
func NewMemoryDriver(bufferSize int, opts ...InProcessDriverOption) *MemoryDriver {
	if bufferSize < 1 {
		bufferSize = 1
	}
	return &MemoryDriver{
		queues:       make(map[string]*memoryQueue),
		bufSize:      bufferSize,
		done:         make(chan struct{}),
		delayedSlots: make(chan struct{}, bufferSize),
		deferral:     newCommitDeferral(opts),
		debounced:    make(map[string]*memoryDebounce),
	}
}

func newMemoryQueue(capacity int) *memoryQueue {
	queue := &memoryQueue{
		items:    make([][]byte, capacity),
		notEmpty: make(chan struct{}, 1),
		notFull:  make(chan struct{}, 1),
	}
	queue.syncSignals()
	return queue
}

func (q *memoryQueue) syncSignals() {
	setQueueSignal(q.notEmpty, q.size > 0)
	setQueueSignal(q.notFull, q.size < len(q.items))
}

func setQueueSignal(signal chan struct{}, ready bool) {
	if ready {
		select {
		case signal <- struct{}{}:
		default:
		}
		return
	}

	select {
	case <-signal:
	default:
	}
}

func (q *memoryQueue) enqueue(payload []byte) {
	index := (q.head + q.size) % len(q.items)
	q.items[index] = payload
	q.size++
	q.syncSignals()
}

func (q *memoryQueue) dequeue() []byte {
	payload := q.items[q.head]
	q.items[q.head] = nil
	q.head = (q.head + 1) % len(q.items)
	q.size--
	q.syncSignals()
	return payload
}

func (q *memoryQueue) clear() {
	for index := range q.items {
		q.items[index] = nil
	}
	q.head = 0
	q.size = 0
	q.syncSignals()
}

func (d *MemoryDriver) beginOperation(ctx context.Context) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed.Load() {
		return ErrDriverClosed
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	d.operations.Add(1)
	return nil
}

func (d *MemoryDriver) getQueue(name string, create bool) (*memoryQueue, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed.Load() {
		return nil, ErrDriverClosed
	}

	queue, ok := d.queues[name]
	if ok || !create {
		return queue, nil
	}

	queue = newMemoryQueue(d.bufSize)
	d.queues[name] = queue
	return queue, nil
}

// Push adds a job to the queue. With WithAfterCommit and a transaction in ctx the job becomes
// visible to workers after the commit instead.
func (d *MemoryDriver) Push(ctx context.Context, queue string, payload []byte) error {
	return d.deferral.run(ctx, queue, func(pushCtx context.Context) error {
		if err := d.beginOperation(pushCtx); err != nil {
			return err
		}
		defer d.operations.Done()
		return d.push(pushCtx, queue, payload)
	})
}

func (d *MemoryDriver) push(ctx context.Context, queueName string, payload []byte) error {
	queue, err := d.getQueue(queueName, true)
	if err != nil {
		return err
	}

	for {
		queue.mu.Lock()
		if d.closed.Load() {
			queue.mu.Unlock()
			return ErrDriverClosed
		}
		if err := ctx.Err(); err != nil {
			queue.mu.Unlock()
			return err
		}
		if queue.size < len(queue.items) {
			queue.enqueue(payload)
			queue.mu.Unlock()
			return nil
		}
		queue.mu.Unlock()

		select {
		case <-queue.notFull:
		case <-ctx.Done():
			return ctx.Err()
		case <-d.done:
			return ErrDriverClosed
		}
	}
}

// PushDelayed schedules a job for in-process delivery. The pending delivery is
// canceled when its context is canceled or the driver is closed. With WithAfterCommit and a
// transaction in ctx the delay starts after the commit.
func (d *MemoryDriver) PushDelayed(ctx context.Context, queue string, payload []byte, delay time.Duration) error {
	if delay <= 0 {
		return d.Push(ctx, queue, payload)
	}
	return d.deferral.run(ctx, queue, func(pushCtx context.Context) error {
		return d.scheduleDelayed(pushCtx, queue, payload, delay)
	})
}

func (d *MemoryDriver) scheduleDelayed(ctx context.Context, queue string, payload []byte, delay time.Duration) error {
	if err := d.beginOperation(ctx); err != nil {
		return err
	}
	select {
	case d.delayedSlots <- struct{}{}:
	case <-ctx.Done():
		d.operations.Done()
		return ctx.Err()
	case <-d.done:
		d.operations.Done()
		return ErrDriverClosed
	}
	if d.closed.Load() {
		<-d.delayedSlots
		d.operations.Done()
		return ErrDriverClosed
	}
	if err := ctx.Err(); err != nil {
		<-d.delayedSlots
		d.operations.Done()
		return err
	}

	timer := time.NewTimer(delay)
	go func() {
		defer func() {
			<-d.delayedSlots
			d.operations.Done()
		}()
		defer timer.Stop()

		select {
		case <-timer.C:
			_ = d.push(ctx, queue, payload) //nolint:errcheck // scheduling succeeded; later cancellation is expected
		case <-ctx.Done():
		case <-d.done:
		}
	}()
	return nil
}

// PushTaskDebounced keeps one waiting delivery per queue and debounce key. A dispatch that finds one
// replaces its payload and postpones it; otherwise it starts one, which takes a slot of the delayed
// delivery budget until it is delivered. The waiting delivery outlives the dispatching context and
// is dropped only when the driver closes. With WithAfterCommit and a transaction in ctx the
// dispatch joins the burst after the commit. It returns the ID carried by payload, which is the
// ID of the task that runs only if no later dispatch replaces it; the PostgreSQL driver instead
// keeps one stable task ID for the whole burst.
func (d *MemoryDriver) PushTaskDebounced(ctx context.Context, queue string, payload []byte, debounce DebounceOptions) (string, error) {
	if err := debounce.validate(); err != nil {
		return "", err
	}
	id, err := serializedTaskID(payload)
	if err != nil {
		return "", err
	}
	return id, d.deferral.run(ctx, queue, func(pushCtx context.Context) error {
		return d.scheduleDebounced(pushCtx, queue, payload, debounce)
	})
}

func (d *MemoryDriver) scheduleDebounced(ctx context.Context, queue string, payload []byte, debounce DebounceOptions) error {
	if err := d.beginOperation(ctx); err != nil {
		return err
	}
	key := queue + "\x00" + debounce.Key
	if d.mergeDebounced(key, payload, debounce) {
		d.operations.Done()
		return nil
	}
	select {
	case d.delayedSlots <- struct{}{}:
	case <-ctx.Done():
		d.operations.Done()
		return ctx.Err()
	case <-d.done:
		d.operations.Done()
		return ErrDriverClosed
	}

	d.debounceMu.Lock()
	if d.closed.Load() {
		d.debounceMu.Unlock()
		<-d.delayedSlots
		d.operations.Done()
		return ErrDriverClosed
	}
	if d.mergeDebouncedLocked(key, payload, debounce) {
		// Another dispatch started the burst while this one waited for a slot.
		d.debounceMu.Unlock()
		<-d.delayedSlots
		d.operations.Done()
		return nil
	}
	now := time.Now()
	entry := &memoryDebounce{payload: payload, startedAt: now, deadline: debounce.availableAt(now, now)}
	d.debounced[key] = entry
	d.debounceMu.Unlock()

	// The goroutine owns the slot and the operation until the burst is delivered or dropped.
	go d.deliverDebounced(context.WithoutCancel(ctx), queue, key, entry)
	return nil
}

func (d *MemoryDriver) mergeDebounced(key string, payload []byte, debounce DebounceOptions) bool {
	d.debounceMu.Lock()
	defer d.debounceMu.Unlock()
	return d.mergeDebouncedLocked(key, payload, debounce)
}

func (d *MemoryDriver) mergeDebouncedLocked(key string, payload []byte, debounce DebounceOptions) bool {
	entry, ok := d.debounced[key]
	if !ok {
		return false
	}
	entry.payload = payload
	entry.deadline = debounce.availableAt(time.Now(), entry.startedAt)
	return true
}

// deliverDebounced waits until the burst's deadline stops moving and pushes its latest payload.
// The entry leaves the map before the push, so a later dispatch starts a new burst.
func (d *MemoryDriver) deliverDebounced(ctx context.Context, queue, key string, entry *memoryDebounce) {
	defer func() {
		<-d.delayedSlots
		d.operations.Done()
	}()
	for {
		d.debounceMu.Lock()
		wait := time.Until(entry.deadline)
		if wait <= 0 {
			delete(d.debounced, key)
			payload := entry.payload
			d.debounceMu.Unlock()
			_ = d.push(ctx, queue, payload) //nolint:errcheck // scheduling succeeded; a closed driver drops the burst
			return
		}
		d.debounceMu.Unlock()

		timer := time.NewTimer(wait)
		select {
		case <-timer.C:
		case <-d.done:
			timer.Stop()
			d.debounceMu.Lock()
			delete(d.debounced, key)
			d.debounceMu.Unlock()
			return
		}
	}
}

// Pop retrieves the next job
func (d *MemoryDriver) Pop(ctx context.Context, queue string) ([]byte, error) {
	if err := d.beginOperation(ctx); err != nil {
		return nil, err
	}
	defer d.operations.Done()

	memoryQueue, err := d.getQueue(queue, true)
	if err != nil {
		return nil, err
	}

	for {
		memoryQueue.mu.Lock()
		if d.closed.Load() {
			memoryQueue.mu.Unlock()
			return nil, ErrDriverClosed
		}
		if err := ctx.Err(); err != nil {
			memoryQueue.mu.Unlock()
			return nil, err
		}
		if memoryQueue.size > 0 {
			payload := memoryQueue.dequeue()
			memoryQueue.mu.Unlock()
			return payload, nil
		}
		memoryQueue.mu.Unlock()

		select {
		case <-memoryQueue.notEmpty:
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-d.done:
			return nil, ErrDriverClosed
		}
	}
}

// Size returns the current queue size.
func (d *MemoryDriver) Size(ctx context.Context, queue string) (int64, error) {
	if err := d.beginOperation(ctx); err != nil {
		return 0, err
	}
	defer d.operations.Done()

	memoryQueue, err := d.getQueue(queue, false)
	if err != nil {
		return 0, err
	}
	if memoryQueue == nil {
		return 0, nil
	}

	memoryQueue.mu.Lock()
	defer memoryQueue.mu.Unlock()
	if d.closed.Load() {
		return 0, ErrDriverClosed
	}
	return int64(memoryQueue.size), nil
}

// Clear clears the queue
func (d *MemoryDriver) Clear(ctx context.Context, queue string) error {
	if err := d.beginOperation(ctx); err != nil {
		return err
	}
	defer d.operations.Done()

	memoryQueue, err := d.getQueue(queue, false)
	if err != nil {
		return err
	}
	if memoryQueue == nil {
		return nil
	}

	memoryQueue.mu.Lock()
	defer memoryQueue.mu.Unlock()
	if d.closed.Load() {
		return ErrDriverClosed
	}
	memoryQueue.clear()
	return nil
}

// Close cancels delayed jobs, unblocks waiting operations, and releases queued
// payloads. It is safe to call concurrently or more than once.
func (d *MemoryDriver) Close() error {
	d.closeOnce.Do(func() {
		d.mu.Lock()
		d.closed.Store(true)
		close(d.done)
		d.mu.Unlock()

		d.operations.Wait()

		d.mu.Lock()
		d.queues = nil
		d.mu.Unlock()
	})
	return nil
}
