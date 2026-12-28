package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
)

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

// DefaultQueue returns the queue used by a dispatch that names none.
func (m *QueueManager) DefaultQueue() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.defaultQueue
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
	payload, err := newJobPayload(ctx, job)
	if err != nil {
		return nil, err
	}
	return json.Marshal(payload)
}

// newJobPayload builds the envelope of one dispatch.
func newJobPayload(ctx context.Context, job Job) (JobPayload, error) {
	t := reflect.TypeOf(job)
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	data, err := json.Marshal(job)
	if err != nil {
		return JobPayload{}, err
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

	return payload, nil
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
