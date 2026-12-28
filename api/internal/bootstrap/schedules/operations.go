// Package schedules owns the built-in maintenance schedules and the prune operations they share
// with the one-shot CLI commands. It sits in bootstrap because it combines starter seams from
// internal/domain with infrastructure handles; the workflow capability only sees plain task
// functions.
package schedules

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/fastagi/fastbuild/api/internal/capabilities/workflow"
	"github.com/fastagi/fastbuild/api/internal/capabilities/workflow/durable"
	"github.com/fastagi/fastbuild/api/internal/domain"
	"github.com/fastagi/fastbuild/api/internal/infra/ratelimit"
)

// Defaults shared by the prune commands and the built-in schedules.
const (
	DefaultAuthenticationSessionPruneBatch = 500
	DefaultRateLimitPruneBatch             = 1000
	DefaultRateLimitPruneMaxBatches        = 100
	DefaultAssetPruneBatch                 = 100
	DefaultWorkflowPruneBatch              = 1000
	DefaultWorkflowTaskRetention           = 30 * 24 * time.Hour
	DefaultWorkflowRunRecoverBatch         = 500
	DefaultWorkflowRunPruneBatch           = 1000
	DefaultWorkflowRunRetention            = 30 * 24 * time.Hour
	// UsageReceiptRetention is the shortest receipt horizon the usage starter accepts for pruning.
	UsageReceiptRetention = 90 * 24 * time.Hour
)

var (
	// ErrAuthenticationSessionMaintainerUnavailable reports a runtime without the session seam.
	ErrAuthenticationSessionMaintainerUnavailable = errors.New("authentication session maintainer is unavailable")
	// ErrAssetMaintainerUnavailable reports a runtime without the asset starter seam.
	ErrAssetMaintainerUnavailable = errors.New("asset maintainer is unavailable")
	// ErrWebhookMaintainerUnavailable reports a runtime without the webhook starter seam.
	ErrWebhookMaintainerUnavailable = errors.New("webhook runtime is unavailable")
	// ErrUsageMaintainerUnavailable reports a runtime without the usage starter seams.
	ErrUsageMaintainerUnavailable = errors.New("usage command service is unavailable")
	// ErrWorkflowTaskStoreUnavailable reports a runtime without the durable task ledger.
	ErrWorkflowTaskStoreUnavailable = errors.New("durable workflow task store is unavailable")
	// ErrWorkflowRunStoreUnavailable reports a runtime without the durable workflow engine.
	ErrWorkflowRunStoreUnavailable = errors.New("durable workflow engine is unavailable")
)

// AssetPruner is the part of the asset maintainer the cleanup operation needs.
type AssetPruner interface {
	Prune(ctx context.Context, limit int) (int, error)
}

// PruneAuthenticationSessions removes one bounded batch of terminal sessions beyond retention.
func PruneAuthenticationSessions(
	ctx context.Context,
	maintainer domain.AuthenticationSessionMaintainer,
	batch int,
) (int64, error) {
	if maintainer == nil {
		return 0, ErrAuthenticationSessionMaintainerUnavailable
	}
	return maintainer.PruneAuthenticationSessions(ctx, batch)
}

// PruneExpiredSignInState removes one bounded batch of expired MFA challenges and OIDC states.
func PruneExpiredSignInState(
	ctx context.Context,
	maintainer domain.AuthenticationSessionMaintainer,
	batch int,
) (int64, error) {
	if maintainer == nil {
		return 0, ErrAuthenticationSessionMaintainerUnavailable
	}
	return maintainer.PruneExpiredSignInState(ctx, batch)
}

// PruneRateLimitBuckets deletes expired shared rate-limit buckets in bounded batches.
func PruneRateLimitBuckets(ctx context.Context, db *sql.DB, batch, maxBatches int) (int64, error) {
	deleted, err := ratelimit.PruneExpiredBuckets(ctx, db, batch, maxBatches)
	if err != nil {
		return deleted, fmt.Errorf("prune rate-limit buckets after deleting %d: %w", deleted, err)
	}
	slog.InfoContext(ctx, "ratelimit.buckets_pruned", "deleted", deleted)
	return deleted, nil
}

// PruneAssets removes one bounded batch of expired staging objects and deleted assets.
func PruneAssets(ctx context.Context, maintainer AssetPruner, batch int) (int, error) {
	if maintainer == nil {
		return 0, ErrAssetMaintainerUnavailable
	}
	return maintainer.Prune(ctx, batch)
}

// WebhookHistoryCutoff returns the default prune cutoff for the configured replay horizon.
func WebhookHistoryCutoff(now time.Time, retention time.Duration) time.Time {
	return now.UTC().Add(-retention)
}

// PruneWebhookHistory removes terminal webhook history before the cutoff and records the
// system audit entry. An audit failure is logged and does not fail the prune.
func PruneWebhookHistory(
	ctx context.Context,
	maintainer domain.WebhookMaintainer,
	recorder domain.AuditLogRecorder,
	before time.Time,
) (*domain.WebhookPruneResult, error) {
	if maintainer == nil {
		return nil, ErrWebhookMaintainerUnavailable
	}
	result, err := maintainer.PruneWebhookHistory(ctx, before)
	if err != nil {
		return nil, err
	}
	if result == nil {
		result = &domain.WebhookPruneResult{}
	}
	if recorder != nil {
		auditErr := recorder.Record(ctx, &domain.AuditLog{
			ActorType:  domain.AuditActorSystem,
			Action:     "prune",
			Resource:   "webhook-endpoints",
			TargetType: "webhook_endpoint",
			Result:     domain.AuditResultSuccess,
			Method:     "CLI",
			Path:       "webhook:prune",
			StatusCode: 200,
			Metadata: map[string]any{
				"before":     before.UTC(),
				"attempts":   result.Attempts,
				"deliveries": result.Deliveries,
				"events":     result.Events,
				"secrets":    result.Secrets,
			},
		})
		if auditErr != nil {
			slog.WarnContext(ctx, "webhook.operator_audit_failed", "action", "prune")
		}
	}
	return result, nil
}

// UsageReceiptCutoff returns the newest cutoff the usage starter accepts, with a margin so a
// clock step between this call and the service check cannot reject the run.
func UsageReceiptCutoff(now time.Time) time.Time {
	return now.UTC().Add(-UsageReceiptRetention).Add(-time.Minute)
}

// PruneUsageReceipts removes finalized usage receipts before the cutoff. Callers record the
// result with RecordUsagePruneAudit.
func PruneUsageReceipts(ctx context.Context, maintainer domain.UsageMaintainer, before time.Time) (int64, error) {
	if maintainer == nil {
		return 0, ErrUsageMaintainerUnavailable
	}
	return maintainer.PruneUsageReceipts(ctx, before)
}

// RecordUsagePruneAudit stores the system audit entry for a completed usage receipt prune.
func RecordUsagePruneAudit(
	ctx context.Context,
	recorder domain.AuditLogRecorder,
	before time.Time,
	count int64,
) error {
	if recorder == nil {
		return ErrUsageMaintainerUnavailable
	}
	return recorder.Record(ctx, &domain.AuditLog{
		ActorType:  domain.AuditActorSystem,
		Action:     "usage:prune",
		Resource:   "usage_events",
		TargetType: "usage_receipts",
		TargetID:   "retention",
		Result:     domain.AuditResultSuccess,
		Method:     "CLI",
		Path:       "usage:prune",
		RouteName:  "console.usage:prune",
		StatusCode: 200,
		Metadata: map[string]any{
			"before": before.UTC().Format("2006-01-02T15:04:05Z"),
			"count":  count,
		},
	})
}

// PruneWorkflowTasks deletes one bounded batch of finished durable tasks older than retention, and
// as many job batches that finished before then. It returns the number of tasks.
func PruneWorkflowTasks(
	ctx context.Context,
	driver *workflow.PostgresDriver,
	retention time.Duration,
	batch int,
) (int64, error) {
	if driver == nil {
		return 0, ErrWorkflowTaskStoreUnavailable
	}
	cutoff := time.Now().Add(-retention)
	deleted, err := driver.PruneFinished(ctx, cutoff, batch)
	if err != nil {
		return 0, err
	}
	batches, err := driver.PruneBatches(ctx, cutoff, batch)
	if err != nil {
		return deleted, err
	}
	slog.InfoContext(ctx, "workflow.tasks_pruned", "deleted", deleted, "job_batches", batches, "retention", retention.String())
	return deleted, nil
}

// RecoverWorkflowRuns re-enqueues one bounded batch of durable workflow runs whose wake-up job was
// lost or whose worker died. It logs only when it recovered something.
func RecoverWorkflowRuns(ctx context.Context, engine *durable.Engine, batch int) (int, error) {
	if engine == nil {
		return 0, ErrWorkflowRunStoreUnavailable
	}
	recovered, err := engine.Recover(ctx, batch)
	if err != nil {
		return 0, err
	}
	if recovered > 0 {
		slog.InfoContext(ctx, "workflow.runs_recovered", "recovered", recovered)
	}
	return recovered, nil
}

// PruneWorkflowRuns deletes one bounded batch of finished durable workflow runs older than
// retention, with their steps.
func PruneWorkflowRuns(ctx context.Context, engine *durable.Engine, retention time.Duration, batch int) (int64, error) {
	if engine == nil {
		return 0, ErrWorkflowRunStoreUnavailable
	}
	deleted, err := engine.Prune(ctx, time.Now().Add(-retention), batch)
	if err != nil {
		return 0, err
	}
	slog.InfoContext(ctx, "workflow.runs_pruned", "deleted", deleted, "retention", retention.String())
	return deleted, nil
}
