package workflow

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// debounceTestJob is a debounced job whose handled values are collected by its recorder.
type debounceTestJob struct {
	Value          int           `json:"value"`
	Key            string        `json:"-"`
	Wait           time.Duration `json:"-"`
	MaxWait        time.Duration `json:"-"`
	Idempotency    string        `json:"-"`
	DelayFor       time.Duration `json:"-"`
	recorder       *debounceRecorder
	failuresBefore int
}

type debounceRecorder struct {
	mu     sync.Mutex
	values []int
}

func (r *debounceRecorder) record(value int) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.values = append(r.values, value)
	return len(r.values)
}

func (r *debounceRecorder) handled() []int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]int(nil), r.values...)
}

func (j *debounceTestJob) Handle(context.Context) error {
	if j.recorder == nil {
		return nil
	}
	if j.recorder.record(j.Value) <= j.failuresBefore {
		return assert.AnError
	}
	return nil
}

func (j *debounceTestJob) DebounceKey() string            { return j.Key }
func (j *debounceTestJob) DebounceFor() time.Duration     { return j.Wait }
func (j *debounceTestJob) DebounceMaxWait() time.Duration { return j.MaxWait }
func (j *debounceTestJob) IdempotencyKey() string         { return j.Idempotency }
func (j *debounceTestJob) Delay() time.Duration           { return j.DelayFor }
func (j *debounceTestJob) MaxRetries() int                { return 3 }
func (j *debounceTestJob) RetryDelay() time.Duration      { return time.Millisecond }

func debounceTestManager(driver Driver, recorder *debounceRecorder, failuresBefore int) *QueueManager {
	manager := NewQueueManager()
	manager.RegisterDriver("test", driver)
	if err := manager.SetDefaultDriver("test"); err != nil {
		panic(err)
	}
	manager.RegisterJobFactory(&debounceTestJob{}, func() Job {
		return &debounceTestJob{recorder: recorder, failuresBefore: failuresBefore}
	})
	return manager
}

func debounceValue(t *testing.T, payload []byte) int {
	t.Helper()
	var envelope JobPayload
	require.NoError(t, json.Unmarshal(payload, &envelope))
	var data struct {
		Value int `json:"value"`
	}
	require.NoError(t, json.Unmarshal(envelope.Data, &data))
	return data.Value
}

func TestDispatchRejectsInvalidDebounce(t *testing.T) {
	manager := debounceTestManager(NewMemoryDriver(4), nil, 0)
	t.Cleanup(func() { _ = manager.DefaultDriver().Close() })
	ctx := context.Background()

	cases := map[string]*debounceTestJob{
		"with idempotency key": {Key: "k", Wait: time.Second, Idempotency: "invoice:1"},
		"with delay":           {Key: "k", Wait: time.Second, DelayFor: time.Second},
		"zero duration":        {Key: "k"},
		"negative duration":    {Key: "k", Wait: -time.Second},
		"negative max wait":    {Key: "k", Wait: time.Second, MaxWait: -time.Second},
		"key too long":         {Key: strings.Repeat("k", 129), Wait: time.Second},
	}
	for name, job := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := manager.DispatchTask(ctx, job)
			require.ErrorIs(t, err, ErrInvalidDebounce)
		})
	}
	size, err := manager.Size(ctx, "default")
	require.NoError(t, err)
	assert.Zero(t, size, "a rejected dispatch must not enqueue anything")
}

func TestDispatchWithBlankDebounceKeyIsNotDebounced(t *testing.T) {
	driver := NewMemoryDriver(4)
	manager := debounceTestManager(driver, nil, 0)
	t.Cleanup(func() { _ = driver.Close() })
	ctx := context.Background()

	// A blank key opts out, so the other debounce values are not read and the idempotency key is allowed.
	require.NoError(t, manager.Dispatch(ctx, &debounceTestJob{Value: 1, Key: "  ", Idempotency: "invoice:1"}))
	require.NoError(t, manager.Dispatch(ctx, &debounceTestJob{Value: 2}))
	size, err := driver.Size(ctx, "default")
	require.NoError(t, err)
	assert.EqualValues(t, 2, size)
}

func TestSyncDriverRunsEveryDebouncedDispatch(t *testing.T) {
	recorder := &debounceRecorder{}
	manager := debounceTestManager(NewSyncDriver(), recorder, 0)
	ctx := context.Background()

	started := time.Now()
	for value := 1; value <= 3; value++ {
		require.NoError(t, manager.Dispatch(ctx, &debounceTestJob{Value: value, Key: "k", Wait: time.Hour}))
	}
	assert.Equal(t, []int{1, 2, 3}, recorder.handled())
	assert.Less(t, time.Since(started), time.Minute, "the sync driver must not wait for the debounce window")
}

func TestMemoryDriverDebounceKeepsLatestPayload(t *testing.T) {
	driver := NewMemoryDriver(4)
	manager := debounceTestManager(driver, nil, 0)
	t.Cleanup(func() { _ = driver.Close() })
	ctx := context.Background()

	var wait sync.WaitGroup
	for value := 1; value <= 50; value++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			assert.NoError(t, manager.Dispatch(ctx, &debounceTestJob{Value: value, Key: "report:1", Wait: 150 * time.Millisecond}))
		}()
	}
	wait.Wait()
	require.NoError(t, manager.Dispatch(ctx, &debounceTestJob{Value: 999, Key: "report:1", Wait: 150 * time.Millisecond}))
	require.NoError(t, manager.Dispatch(ctx, &debounceTestJob{Value: 7, Key: "report:2", Wait: 150 * time.Millisecond}))

	size, err := driver.Size(ctx, "default")
	require.NoError(t, err)
	assert.Zero(t, size, "nothing is delivered inside the debounce window")

	popCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	delivered := make([]int, 0, 2)
	for range 2 {
		payload, popErr := driver.Pop(popCtx, "default")
		require.NoError(t, popErr)
		delivered = append(delivered, debounceValue(t, payload))
	}
	assert.ElementsMatch(t, []int{999, 7}, delivered, "each key delivers once with its latest payload")

	time.Sleep(300 * time.Millisecond)
	size, err = driver.Size(ctx, "default")
	require.NoError(t, err)
	assert.Zero(t, size, "a burst is delivered exactly once")

	// The delivered burst is over: the next dispatch starts a new one.
	require.NoError(t, manager.Dispatch(ctx, &debounceTestJob{Value: 1000, Key: "report:1", Wait: 20 * time.Millisecond}))
	payload, err := driver.Pop(popCtx, "default")
	require.NoError(t, err)
	assert.Equal(t, 1000, debounceValue(t, payload))
}

func TestMemoryDriverDebounceMaxWaitCapsPostponement(t *testing.T) {
	driver := NewMemoryDriver(4)
	manager := debounceTestManager(driver, nil, 0)
	t.Cleanup(func() { _ = driver.Close() })
	ctx := context.Background()

	// Every dispatch would postpone the delivery by 10s; the cap delivers 200ms after the first.
	started := time.Now()
	stop := make(chan struct{})
	var wait sync.WaitGroup
	wait.Add(1)
	go func() {
		defer wait.Done()
		for value := 1; ; value++ {
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
				_ = manager.Dispatch(ctx, &debounceTestJob{Value: value, Key: "k", Wait: 10 * time.Second, MaxWait: 200 * time.Millisecond})
			}
		}
	}()
	popCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err := driver.Pop(popCtx, "default")
	close(stop)
	wait.Wait()
	require.NoError(t, err)
	assert.GreaterOrEqual(t, time.Since(started), 200*time.Millisecond)
}

func TestMemoryDriverCloseDropsWaitingDebounce(t *testing.T) {
	driver := NewMemoryDriver(1)
	manager := debounceTestManager(driver, nil, 0)
	require.NoError(t, manager.Dispatch(context.Background(), &debounceTestJob{Value: 1, Key: "k", Wait: time.Hour}))

	closed := make(chan struct{})
	go func() { _ = driver.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not release the waiting debounced delivery")
	}
	_, err := manager.DispatchTask(context.Background(), &debounceTestJob{Value: 2, Key: "k", Wait: time.Hour})
	require.ErrorIs(t, err, ErrDriverClosed)
}

func TestDebounceOptionsAvailableAt(t *testing.T) {
	started := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	uncapped := DebounceOptions{Key: "k", For: time.Minute}
	assert.Equal(t, started.Add(11*time.Minute), uncapped.availableAt(started.Add(10*time.Minute), started))

	capped := DebounceOptions{Key: "k", For: time.Minute, MaxWait: 5 * time.Minute}
	assert.Equal(t, started.Add(3*time.Minute), capped.availableAt(started.Add(2*time.Minute), started))
	assert.Equal(t, started.Add(5*time.Minute), capped.availableAt(started.Add(270*time.Second), started))
	assert.Equal(t, started.Add(5*time.Minute), capped.availableAt(started.Add(time.Hour), started))
}
