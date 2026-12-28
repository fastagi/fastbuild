package operatorcommands

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/internal/app"
	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/internal/infra/config"
	"github.com/fastagi/fastbuild/api/internal/infra/console"
	infracommands "github.com/fastagi/fastbuild/api/internal/infra/console/commands"
)

// fakeSecretArea models a table of secrets: stale ones move to the current key, broken ones never
// decrypt. Like the real stores, a batch only returns secrets that are not on the current key.
type fakeSecretArea struct {
	stale    map[uint64]bool
	broken   map[uint64]bool
	requests []domain.SecretReencryptionRequest
}

func (f *fakeSecretArea) run(_ context.Context, request domain.SecretReencryptionRequest) (*domain.SecretReencryptionResult, error) {
	f.requests = append(f.requests, request)
	result := &domain.SecretReencryptionResult{NextAfterID: request.AfterID}
	var maxID uint64
	for id := range f.stale {
		maxID = max(maxID, id)
	}
	for id := range f.broken {
		maxID = max(maxID, id)
	}
	for id := request.AfterID + 1; id <= maxID && result.Examined < request.Batch; id++ {
		switch {
		case f.broken[id]:
			result.Failed++
		case f.stale[id]:
			result.Reencrypted++
			if !request.DryRun {
				delete(f.stale, id)
			}
		default:
			continue
		}
		result.Examined++
		result.NextAfterID = id
	}
	result.Done = result.Examined < request.Batch
	return result, nil
}

func (f *fakeSecretArea) ReencryptMFASecrets(ctx context.Context, request domain.SecretReencryptionRequest) (*domain.SecretReencryptionResult, error) {
	return f.run(ctx, request)
}

func (f *fakeSecretArea) ReencryptWebhookSecrets(ctx context.Context, request domain.SecretReencryptionRequest) (*domain.SecretReencryptionResult, error) {
	return f.run(ctx, request)
}

func TestKeysReencryptCommandIsRegistered(t *testing.T) {
	application := console.New("fastbuild", "test")
	infracommands.RegisterManifest(application, Manifest())
	assert.True(t, application.HasCommand("keys:reencrypt"))
}

func TestParseKeysReencryptArguments(t *testing.T) {
	parsed, err := parseKeysReencryptArguments(nil)
	require.NoError(t, err)
	assert.Equal(t, &keysReencryptArguments{area: "all", batch: 200}, parsed)

	parsed, err = parseKeysReencryptArguments([]string{"--area", "mfa", "--batch=50", "--dry-run"})
	require.NoError(t, err)
	assert.Equal(t, &keysReencryptArguments{area: "mfa", batch: 50, dryRun: true}, parsed)

	for name, args := range map[string][]string{
		"positional":      {"mfa"},
		"unknown flag":    {"--force"},
		"unknown area":    {"--area=sessions"},
		"missing value":   {"--area"},
		"batch too small": {"--batch=0"},
		"batch too large": {"--batch=1001"},
		"batch not a int": {"--batch=many"},
		"dry-run value":   {"--dry-run=true"},
		"duplicate flag":  {"--area=mfa", "--area=webhook"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parseKeysReencryptArguments(args)
			assert.Error(t, err)
		})
	}
}

func TestRunKeysReencryptAreaDrainsInBatchesAndIsIdempotent(t *testing.T) {
	area := &fakeSecretArea{stale: map[uint64]bool{1: true, 2: true, 4: true, 7: true, 9: true}}

	totals, err := runKeysReencryptArea(context.Background(), area.run, 2, false)
	require.NoError(t, err)
	assert.Equal(t, keysReencryptTotals{Reencrypted: 5, Batches: 3}, totals)
	assert.Equal(t, []domain.SecretReencryptionRequest{
		{AfterID: 0, Batch: 2}, {AfterID: 2, Batch: 2}, {AfterID: 7, Batch: 2},
	}, area.requests)

	again, err := runKeysReencryptArea(context.Background(), area.run, 2, false)
	require.NoError(t, err)
	assert.Equal(t, keysReencryptTotals{Batches: 1}, again, "a second run has nothing left to do")
}

func TestRunKeysReencryptAreaDryRunChangesNothing(t *testing.T) {
	area := &fakeSecretArea{stale: map[uint64]bool{1: true, 2: true, 3: true}}

	totals, err := runKeysReencryptArea(context.Background(), area.run, 2, true)
	require.NoError(t, err)
	assert.Equal(t, 3, totals.Reencrypted)
	assert.Len(t, area.stale, 3)
	for _, request := range area.requests {
		assert.True(t, request.DryRun)
	}
}

func TestRunKeysReencryptAreaPassesUndecryptableSecretsAndTerminates(t *testing.T) {
	area := &fakeSecretArea{
		stale:  map[uint64]bool{2: true, 5: true},
		broken: map[uint64]bool{1: true, 3: true, 4: true},
	}

	totals, err := runKeysReencryptArea(context.Background(), area.run, 2, false)
	require.NoError(t, err)
	assert.Equal(t, 2, totals.Reencrypted)
	assert.Equal(t, 3, totals.Failed)

	again, err := runKeysReencryptArea(context.Background(), area.run, 2, false)
	require.NoError(t, err)
	assert.Equal(t, 0, again.Reencrypted)
	assert.Equal(t, 3, again.Failed, "undecryptable secrets are reported on every run until fixed")
}

func TestRunKeysReencryptAreaStopsOnErrorCancellationAndStuckCursor(t *testing.T) {
	boom := errors.New("database unavailable")
	totals, err := runKeysReencryptArea(context.Background(),
		func(context.Context, domain.SecretReencryptionRequest) (*domain.SecretReencryptionResult, error) {
			return &domain.SecretReencryptionResult{Reencrypted: 1}, boom
		}, 10, false)
	assert.ErrorIs(t, err, boom)
	assert.Equal(t, 1, totals.Reencrypted, "work done before the failure is still reported")

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = runKeysReencryptArea(canceled, (&fakeSecretArea{}).run, 10, false)
	assert.ErrorIs(t, err, context.Canceled)

	_, err = runKeysReencryptArea(context.Background(),
		func(context.Context, domain.SecretReencryptionRequest) (*domain.SecretReencryptionResult, error) {
			return &domain.SecretReencryptionResult{}, nil
		}, 10, false)
	assert.ErrorContains(t, err, "cursor did not advance")

	_, err = runKeysReencryptArea(context.Background(), nil, 10, false)
	assert.ErrorIs(t, err, domain.ErrServiceUnavailable)
}

func TestSelectKeysReencryptAreas(t *testing.T) {
	fake := &fakeSecretArea{}
	full := &app.Application{MFASecretReencrypter: fake, WebhookSecretReencrypter: fake}
	configured := &config.Config{
		Starters:       config.StarterConfig{Optional: []string{config.StarterOrganization, config.StarterWebhook}},
		Authentication: config.AuthenticationConfig{MFAEncryptionKey: "keys-command-test-mfa-key-0123456789abcdef"},
	}
	bare := &config.Config{}

	areas, skipped, err := selectKeysReencryptAreas("all", configured, full)
	require.NoError(t, err)
	assert.Empty(t, skipped)
	require.Len(t, areas, 2)
	assert.Equal(t, "mfa", areas[0].name)
	assert.Equal(t, "webhook", areas[1].name)

	areas, skipped, err = selectKeysReencryptAreas("all", bare, full)
	require.NoError(t, err)
	assert.Empty(t, areas)
	assert.Len(t, skipped, 2)

	_, _, err = selectKeysReencryptAreas("mfa", bare, full)
	assert.ErrorContains(t, err, "AUTH_MFA_ENCRYPTION_KEY")
	_, _, err = selectKeysReencryptAreas("webhook", bare, full)
	assert.ErrorContains(t, err, "OPTIONAL_STARTERS")

	_, _, err = selectKeysReencryptAreas("all", configured, &app.Application{})
	assert.ErrorIs(t, err, domain.ErrServiceUnavailable)
	_, _, err = selectKeysReencryptAreas("all", nil, full)
	assert.ErrorIs(t, err, domain.ErrServiceUnavailable)
}

type recordingAudit struct{ entries []*domain.AuditLog }

func (r *recordingAudit) Record(ctx context.Context, entry *domain.AuditLog) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.entries = append(r.entries, entry)
	return nil
}

func TestRecordKeysReencryptAuditStoresCountsOnly(t *testing.T) {
	recorder := &recordingAudit{}
	require.NoError(t, recordKeysReencryptAudit(context.Background(), recorder, "mfa",
		keysReencryptTotals{Reencrypted: 3, Failed: 1, Conflicts: 2}))
	require.Len(t, recorder.entries, 1)
	entry := recorder.entries[0]
	assert.Equal(t, domain.AuditActorSystem, entry.ActorType)
	assert.Equal(t, "keys:reencrypt", entry.Path)
	assert.Equal(t, "mfa", entry.TargetID)
	assert.Equal(t, map[string]any{"reencrypted": 3, "failed": 1, "conflicts": 2}, entry.Metadata)

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	require.NoError(t, recordKeysReencryptAudit(canceled, recorder, "mfa", keysReencryptTotals{Reencrypted: 1}))
	assert.Len(t, recorder.entries, 2, "an interrupted run still records what it changed")

	assert.NoError(t, recordKeysReencryptAudit(context.Background(), nil, "mfa", keysReencryptTotals{}))
}
