package schedules

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/internal/capabilities/workflow"
	"github.com/fastagi/fastbuild/api/internal/capabilities/workflow/durable"
	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
)

func scheduleTestConfig(optional ...string) *config.Config {
	cfg := &config.Config{}
	cfg.Database.Enabled = true
	cfg.Queue.Driver = "sync"
	cfg.Middleware.RateLimitStore.Driver = config.RateLimitStoreMemory
	cfg.Webhook.EventRetention = config.DefaultWebhookEventRetention
	cfg.Starters.Optional = optional
	return cfg
}

func enabledNames(definitions []Definition) []string {
	var names []string
	for _, definition := range definitions {
		if definition.Enabled {
			names = append(names, definition.Name)
		}
	}
	return names
}

func TestBuiltinListsEveryBoundedPruneAndNeverAudit(t *testing.T) {
	definitions := Builtin(Dependencies{Config: scheduleTestConfig()})

	var names []string
	expressions := map[string]bool{}
	for _, definition := range definitions {
		names = append(names, definition.Name)
		assert.NotEmpty(t, definition.Owner, definition.Name)
		assert.NotEmpty(t, definition.Gate, definition.Name)
		assert.NotEmpty(t, definition.Cadence.Label, definition.Name)
		assert.NotNil(t, definition.Run, definition.Name)
		assert.False(t, expressions[definition.Cadence.Expression], "cadence %s is not staggered", definition.Cadence.Expression)
		expressions[definition.Cadence.Expression] = true
	}
	assert.Equal(t, []string{
		"ratelimit:prune",
		"auth-session:prune",
		"workflow:prune",
		"workflow:runs:recover",
		"workflow:runs:prune",
		"asset:prune",
		"webhook:prune",
		"usage:prune",
	}, names)
	assert.NotContains(t, names, "audit:prune")
	assert.Nil(t, Builtin(Dependencies{}))
}

func TestBuiltinEnablementFollowsStarterSelectionAndDrivers(t *testing.T) {
	assert.Equal(t,
		[]string{"auth-session:prune", "workflow:runs:recover", "workflow:runs:prune"},
		enabledNames(Builtin(Dependencies{Config: scheduleTestConfig()})),
	)

	selected := scheduleTestConfig(config.StarterAsset, config.StarterWebhook, config.StarterUsage)
	assert.Equal(t,
		[]string{"auth-session:prune", "workflow:runs:recover", "workflow:runs:prune", "asset:prune", "webhook:prune", "usage:prune"},
		enabledNames(Builtin(Dependencies{Config: selected})),
	)

	durable := scheduleTestConfig()
	durable.Queue.Driver = "postgres"
	durable.Middleware.RateLimitStore.Driver = config.RateLimitStorePostgres
	assert.Equal(t,
		[]string{"ratelimit:prune", "auth-session:prune", "workflow:prune", "workflow:runs:recover", "workflow:runs:prune"},
		enabledNames(Builtin(Dependencies{Config: durable})),
	)

	withoutDatabase := scheduleTestConfig(config.StarterAsset, config.StarterWebhook, config.StarterUsage)
	withoutDatabase.Database.Enabled = false
	assert.Empty(t, enabledNames(Builtin(Dependencies{Config: withoutDatabase})))
}

type fakeSessionMaintainer struct {
	batches      []int
	stateBatches []int
}

func (f *fakeSessionMaintainer) PruneAuthenticationSessions(_ context.Context, batch int) (int64, error) {
	f.batches = append(f.batches, batch)
	return 3, nil
}

func (f *fakeSessionMaintainer) PruneExpiredSignInState(_ context.Context, batch int) (int64, error) {
	f.stateBatches = append(f.stateBatches, batch)
	return 1, nil
}

type fakeWebhookMaintainer struct {
	before []time.Time
}

func (f *fakeWebhookMaintainer) ReplayWebhookDelivery(context.Context, uint, uint64, uint) (*domain.WebhookDelivery, error) {
	return nil, errors.New("not used")
}

func (f *fakeWebhookMaintainer) PruneWebhookHistory(_ context.Context, before time.Time) (*domain.WebhookPruneResult, error) {
	f.before = append(f.before, before)
	return &domain.WebhookPruneResult{Attempts: 1, Deliveries: 2, Events: 3, Secrets: 4}, nil
}

type fakeUsageMaintainer struct {
	before []time.Time
}

func (f *fakeUsageMaintainer) PruneUsageReceipts(_ context.Context, before time.Time) (int64, error) {
	f.before = append(f.before, before)
	return 7, nil
}

type fakeAssetMaintainer struct {
	limits []int
}

func (f *fakeAssetMaintainer) Prune(_ context.Context, limit int) (int, error) {
	f.limits = append(f.limits, limit)
	return limit, nil
}

type fakeAuditRecorder struct {
	mu      sync.Mutex
	entries []*domain.AuditLog
	err     error
}

func (f *fakeAuditRecorder) Record(_ context.Context, entry *domain.AuditLog) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.entries = append(f.entries, entry)
	return f.err
}

func definitionByName(t *testing.T, definitions []Definition, name string) Definition {
	t.Helper()
	for _, definition := range definitions {
		if definition.Name == name {
			return definition
		}
	}
	t.Fatalf("schedule %q is not defined", name)
	return Definition{}
}

func TestBuiltinRunsCallTheCommandOperationsWithCommandDefaults(t *testing.T) {
	sessions := &fakeSessionMaintainer{}
	assets := &fakeAssetMaintainer{}
	webhooks := &fakeWebhookMaintainer{}
	usage := &fakeUsageMaintainer{}
	audit := &fakeAuditRecorder{}
	cfg := scheduleTestConfig(config.StarterAsset, config.StarterWebhook, config.StarterUsage)
	definitions := Builtin(Dependencies{
		Config:                 cfg,
		AuthenticationSessions: sessions,
		Assets:                 assets,
		Webhooks:               webhooks,
		Usage:                  usage,
		Audit:                  audit,
	})
	ctx := context.Background()
	now := time.Now()

	require.NoError(t, definitionByName(t, definitions, "auth-session:prune").Run(ctx))
	assert.Equal(t, []int{DefaultAuthenticationSessionPruneBatch}, sessions.batches)
	assert.Equal(t, []int{DefaultAuthenticationSessionPruneBatch}, sessions.stateBatches)

	require.NoError(t, definitionByName(t, definitions, "asset:prune").Run(ctx))
	assert.Equal(t, []int{DefaultAssetPruneBatch}, assets.limits)

	require.NoError(t, definitionByName(t, definitions, "webhook:prune").Run(ctx))
	require.Len(t, webhooks.before, 1)
	assert.WithinDuration(t, now.Add(-cfg.Webhook.EventRetention), webhooks.before[0], time.Minute)

	require.NoError(t, definitionByName(t, definitions, "usage:prune").Run(ctx))
	require.Len(t, usage.before, 1)
	assert.False(t, usage.before[0].After(now.Add(-UsageReceiptRetention)), "cutoff must respect the receipt horizon")
	assert.WithinDuration(t, now.Add(-UsageReceiptRetention), usage.before[0], 2*time.Minute)

	require.Len(t, audit.entries, 2)
	assert.Equal(t, "webhook:prune", audit.entries[0].Path)
	assert.Equal(t, domain.AuditActorSystem, audit.entries[0].ActorType)
	assert.Equal(t, "usage:prune", audit.entries[1].Path)
}

func TestBuiltinRunsReportMissingRuntimeSeams(t *testing.T) {
	cfg := scheduleTestConfig(config.StarterAsset, config.StarterWebhook, config.StarterUsage)
	cfg.Queue.Driver = "postgres"
	cfg.Middleware.RateLimitStore.Driver = config.RateLimitStorePostgres
	definitions := Builtin(Dependencies{Config: cfg})
	ctx := context.Background()

	assert.ErrorIs(t, definitionByName(t, definitions, "auth-session:prune").Run(ctx), ErrAuthenticationSessionMaintainerUnavailable)
	assert.ErrorIs(t, definitionByName(t, definitions, "asset:prune").Run(ctx), ErrAssetMaintainerUnavailable)
	assert.ErrorIs(t, definitionByName(t, definitions, "webhook:prune").Run(ctx), ErrWebhookMaintainerUnavailable)
	assert.ErrorIs(t, definitionByName(t, definitions, "usage:prune").Run(ctx), ErrUsageMaintainerUnavailable)
	assert.ErrorIs(t, definitionByName(t, definitions, "workflow:prune").Run(ctx), ErrWorkflowTaskStoreUnavailable)
	assert.ErrorIs(t, definitionByName(t, definitions, "workflow:runs:recover").Run(ctx), ErrWorkflowRunStoreUnavailable)
	assert.ErrorIs(t, definitionByName(t, definitions, "workflow:runs:prune").Run(ctx), ErrWorkflowRunStoreUnavailable)
	assert.Error(t, definitionByName(t, definitions, "ratelimit:prune").Run(ctx))
}

func TestUsagePruneScheduleSucceedsWhenItsAuditEntryFails(t *testing.T) {
	usage := &fakeUsageMaintainer{}
	audit := &fakeAuditRecorder{err: errors.New("audit store down")}
	definitions := Builtin(Dependencies{Config: scheduleTestConfig(config.StarterUsage), Usage: usage, Audit: audit})

	require.NoError(t, definitionByName(t, definitions, "usage:prune").Run(context.Background()))
	assert.Len(t, usage.before, 1)
	require.Len(t, audit.entries, 1)
	assert.Equal(t, int64(7), audit.entries[0].Metadata["count"])
	assert.Error(t, RecordUsagePruneAudit(context.Background(), nil, time.Now(), 0))
}

type recordingLocker struct {
	mu     sync.Mutex
	names  []string
	refuse bool
}

func (l *recordingLocker) TryRun(ctx context.Context, name string, fn func(context.Context) error) (bool, error) {
	l.mu.Lock()
	l.names = append(l.names, name)
	refuse := l.refuse
	l.mu.Unlock()
	if refuse {
		return false, nil
	}
	return true, fn(ctx)
}

func newScheduleTestManager() *workflow.Manager {
	return workflow.NewManagerWith(nil, workflow.NewScheduler())
}

func TestRegisterAddsOnlyEnabledDefinitionsAtTheirUTCCadence(t *testing.T) {
	var hourly, daily, disabled atomic.Int32
	definitions := []Definition{
		{Name: "hourly", Cadence: HourlyAt(17), Enabled: true, Run: func(context.Context) error { hourly.Add(1); return nil }},
		{Name: "daily", Cadence: DailyAt(3, 37), Enabled: true, Run: func(context.Context) error { daily.Add(1); return nil }},
		{Name: "disabled", Cadence: HourlyAt(17), Enabled: false, Run: func(context.Context) error { disabled.Add(1); return nil }},
	}
	manager := newScheduleTestManager()
	locker := &recordingLocker{}
	registration := Register(manager, definitions, locker)
	assert.Equal(t, []string{"hourly", "daily"}, registration.Names())

	ctx := context.Background()
	require.NoError(t, manager.RunDue(ctx, time.Date(2026, 1, 2, 9, 17, 0, 0, time.UTC)))
	require.NoError(t, registration.Wait())
	assert.Equal(t, int32(1), hourly.Load())
	assert.Zero(t, daily.Load())

	require.NoError(t, manager.RunDue(ctx, time.Date(2026, 1, 2, 3, 37, 0, 0, time.UTC)))
	require.NoError(t, manager.RunDue(ctx, time.Date(2026, 1, 2, 3, 38, 0, 0, time.UTC)))
	require.NoError(t, registration.Wait())
	assert.Equal(t, int32(1), hourly.Load())
	assert.Equal(t, int32(1), daily.Load())
	assert.Zero(t, disabled.Load())
	assert.Equal(t, []string{"hourly", "daily"}, locker.names)
}

func TestRegisterSkipsTheRunWhenAnotherRunnerHoldsTheLock(t *testing.T) {
	var runs atomic.Int32
	manager := newScheduleTestManager()
	registration := Register(manager, []Definition{{
		Name: "held", Cadence: HourlyAt(5), Enabled: true,
		Run: func(context.Context) error { runs.Add(1); return nil },
	}}, &recordingLocker{refuse: true})

	require.NoError(t, manager.RunDue(context.Background(), time.Date(2026, 1, 2, 9, 5, 0, 0, time.UTC)))
	require.NoError(t, registration.Wait())
	assert.Zero(t, runs.Load())
}

func TestRegisterNeverOverlapsARunInOneProcess(t *testing.T) {
	var runs atomic.Int32
	entered := make(chan struct{})
	release := make(chan struct{})
	manager := newScheduleTestManager()
	registration := Register(manager, []Definition{{
		Name: "slow", Cadence: HourlyAt(5), Enabled: true,
		Run: func(context.Context) error {
			runs.Add(1)
			close(entered)
			<-release
			return nil
		},
	}}, nil)

	due := time.Date(2026, 1, 2, 9, 5, 0, 0, time.UTC)
	require.NoError(t, manager.RunDue(context.Background(), due))
	<-entered
	require.NoError(t, manager.RunDue(context.Background(), due))
	close(release)
	require.NoError(t, registration.Wait())
	assert.Equal(t, int32(1), runs.Load())
}

func TestRegistrationWaitReportsFailuresAndContainsPanics(t *testing.T) {
	want := errors.New("prune failed")
	manager := newScheduleTestManager()
	registration := Register(manager, []Definition{
		{Name: "failing", Cadence: HourlyAt(5), Enabled: true, Run: func(context.Context) error { return want }},
		{Name: "panicking", Cadence: HourlyAt(5), Enabled: true, Run: func(context.Context) error { panic("boom") }},
	}, nil)

	require.NoError(t, manager.RunDue(context.Background(), time.Date(2026, 1, 2, 9, 5, 0, 0, time.UTC)))
	err := registration.Wait()
	require.ErrorIs(t, err, want)
	assert.ErrorContains(t, err, `schedule "panicking" failed: panic: boom`)
	assert.NoError(t, registration.Wait(), "failures are reported once")
}

func TestRegistrationTreatsShutdownInterruptionAsClean(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	manager := newScheduleTestManager()
	registration := Register(manager, []Definition{{
		Name: "interrupted", Cadence: HourlyAt(5), Enabled: true,
		Run: func(runCtx context.Context) error {
			cancel()
			<-runCtx.Done()
			return runCtx.Err()
		},
	}}, nil)

	require.NoError(t, manager.RunDue(ctx, time.Date(2026, 1, 2, 9, 5, 0, 0, time.UTC)))
	assert.NoError(t, registration.Wait())
}

func TestAdvisoryLockKeyIsStablePerSchedule(t *testing.T) {
	assert.Equal(t, AdvisoryLockKey("webhook:prune"), AdvisoryLockKey("webhook:prune"))
	assert.NotEqual(t, AdvisoryLockKey("webhook:prune"), AdvisoryLockKey("usage:prune"))
}

func TestWorkflowRunSchedulesRecoverAndPruneThroughTheEngine(t *testing.T) {
	now := time.Now().UTC().Add(-45 * 24 * time.Hour)
	memory := durable.NewMemory(func() time.Time { return now })
	finished := durable.Register(memory.Engine, "finished", func(*durable.Run, struct{}) (string, error) { return "done", nil })
	ctx := context.Background()

	oldRun, err := finished.Start(ctx, struct{}{})
	require.NoError(t, err)
	_, err = memory.RunDue(ctx)
	require.NoError(t, err)
	// A second run is started but its wake-up never runs, as if the job had been lost.
	lost, err := finished.Start(ctx, struct{}{})
	require.NoError(t, err)

	now = time.Now().UTC()
	definitions := Builtin(Dependencies{Config: scheduleTestConfig(), Workflows: memory.Engine})
	recoverRuns := definitionByName(t, definitions, "workflow:runs:recover")
	assert.Equal(t, "* * * * *", recoverRuns.Cadence.Expression)
	require.NoError(t, recoverRuns.Run(ctx))
	require.NoError(t, definitionByName(t, definitions, "workflow:runs:prune").Run(ctx))

	_, err = memory.Get(ctx, oldRun)
	require.ErrorIs(t, err, durable.ErrRunNotFound, "a run finished 45 days ago is past the 30-day retention")
	detail, err := memory.Get(ctx, lost)
	require.NoError(t, err)
	assert.Equal(t, durable.StatusPending, detail.Status, "an unfinished run is recovered, never pruned")
	assert.Equal(t, 2, memory.Pending(), "recovery scheduled a second wake-up for the lost run")
}
