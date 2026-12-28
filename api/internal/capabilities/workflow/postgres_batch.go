package workflow

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	batchInsertSize = 500
	// batchSweepInterval is how often one process looks for ended batch tasks that nobody counted.
	batchSweepInterval = 15 * time.Second
	batchSweepLimit    = 100
)

// BatchPO is the ledger row of one job batch. Its counters change only under its row lock, in the
// transaction that ends the counted task. Lock order is task before batch; code that already holds
// the batch reaches tasks with SKIP LOCKED only.
type BatchPO struct {
	ID            string `gorm:"type:uuid;primaryKey"`
	Name          string `gorm:"size:128;not null"`
	AllowFailures bool   `gorm:"not null;default:false"`
	TotalJobs     int    `gorm:"not null;default:0"`
	PendingJobs   int    `gorm:"not null;default:0;check:workflow_batches_pending_check,pending_jobs >= 0"`
	SucceededJobs int    `gorm:"not null;default:0"`
	FailedJobs    int    `gorm:"not null;default:0"`
	SkippedJobs   int    `gorm:"not null;default:0"`
	// CompletionQueue and CompletionPayload hold the completion job until it is dispatched.
	CompletionQueue   string      `gorm:"size:128;not null;default:''"`
	CompletionPayload taskPayload `gorm:"type:jsonb"`
	CompletionOn      string      `gorm:"size:20;not null;check:workflow_batches_completion_on_check,completion_on IN ('success','always')"`
	CanceledAt        *time.Time
	FinishedAt        *time.Time `gorm:"index:idx_workflow_batches_finished,where:finished_at IS NOT NULL"`
	CreatedAt         time.Time  `gorm:"not null"`
	UpdatedAt         time.Time  `gorm:"not null"`
}

func (BatchPO) TableName() string { return "workflow_batches" }

func (b *BatchPO) snapshot() Batch {
	return Batch{
		ID: b.ID, Name: b.Name, AllowFailures: b.AllowFailures,
		Total: b.TotalJobs, Pending: b.PendingJobs, Succeeded: b.SucceededJobs,
		Failed: b.FailedJobs, Skipped: b.SkippedJobs,
		CreatedAt: b.CreatedAt, CanceledAt: b.CanceledAt, FinishedAt: b.FinishedAt,
	}
}

var _ BatchDriver = (*PostgresDriver)(nil)

// batchOutcome counts tasks of one batch that ended.
type batchOutcome struct{ succeeded, failed, skipped int }

func (o batchOutcome) total() int { return o.succeeded + o.failed + o.skipped }

func (o *batchOutcome) add(status string, count int) {
	switch status {
	case taskStatusCompleted:
		o.succeeded += count
	case taskStatusFailed:
		o.failed += count
	default:
		o.skipped += count
	}
}

// CreateBatch inserts the batch and its tasks atomically, inside the caller's transaction when ctx
// carries one.
func (d *PostgresDriver) CreateBatch(ctx context.Context, spec BatchSpec) error {
	now := d.now()
	row := BatchPO{
		ID: spec.ID, Name: spec.Name, AllowFailures: spec.AllowFailures,
		CompletionOn: string(spec.CompletionOn), CreatedAt: now, UpdatedAt: now,
	}
	if spec.Completion != nil {
		// The completion job is inserted by a worker much later; reject a bad one now.
		if _, _, err := d.prepareTask(spec.Completion.Queue, spec.Completion.Payload, now); err != nil {
			return err
		}
		row.CompletionQueue = spec.Completion.Queue
		row.CompletionPayload = spec.Completion.Payload
	}
	rows, err := d.prepareBatchTasks(spec.ID, spec.Tasks, now)
	if err != nil {
		return err
	}
	db, _ := d.enqueueDB(ctx)
	// Inside a caller's transaction this is a savepoint, so a failure leaves that transaction usable.
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&row).Error; err != nil {
			return fmt.Errorf("insert workflow batch: %w", err)
		}
		return insertBatchTasks(tx, spec.ID, rows, now)
	})
}

// AddToBatch inserts more tasks into an unfinished batch. It locks the batch row until the
// surrounding transaction ends, and the batch's jobs cannot be counted as finished meanwhile.
func (d *PostgresDriver) AddToBatch(ctx context.Context, batchID string, tasks []BatchTask) error {
	if _, err := uuid.Parse(batchID); err != nil {
		return ErrBatchNotFound
	}
	now := d.now()
	rows, err := d.prepareBatchTasks(batchID, tasks, now)
	if err != nil {
		return err
	}
	db, _ := d.enqueueDB(ctx)
	return db.Transaction(func(tx *gorm.DB) error {
		batch, err := lockBatch(tx, batchID, "NO KEY UPDATE")
		switch {
		case err != nil:
			return err
		case batch == nil:
			return ErrBatchNotFound
		case batch.FinishedAt != nil:
			return ErrBatchFinished
		case batch.CanceledAt != nil:
			return ErrBatchCanceled
		}
		return insertBatchTasks(tx, batchID, rows, now)
	})
}

func (d *PostgresDriver) prepareBatchTasks(batchID string, tasks []BatchTask, now time.Time) ([]TaskPO, error) {
	rows := make([]TaskPO, 0, len(tasks))
	for _, task := range tasks {
		row, envelope, err := d.prepareTask(task.Queue, task.Payload, now.Add(max(task.Delay, 0)))
		if err != nil {
			return nil, err
		}
		if row.IdempotencyKey, err = taskIdempotencyKey(envelope); err != nil {
			return nil, err
		}
		row.BatchID = &batchID
		rows = append(rows, row)
	}
	return rows, nil
}

// insertBatchTasks inserts the rows and counts those that are new. The caller holds the batch row.
func insertBatchTasks(tx *gorm.DB, batchID string, rows []TaskPO, now time.Time) error {
	added := 0
	var plain, keyed []TaskPO
	for _, row := range rows {
		if row.IdempotencyKey == nil {
			plain = append(plain, row)
		} else {
			keyed = append(keyed, row)
		}
	}
	if len(plain) > 0 {
		if err := tx.CreateInBatches(plain, batchInsertSize).Error; err != nil {
			return fmt.Errorf("insert workflow batch tasks: %w", err)
		}
		added += len(plain)
	}
	for start := 0; start < len(keyed); start += batchInsertSize {
		inserted, err := insertKeyedBatchTasks(tx, batchID, keyed[start:min(start+batchInsertSize, len(keyed))])
		if err != nil {
			return err
		}
		added += inserted
	}
	if added == 0 {
		// Only a batch created without jobs has nothing pending here; it ends at once.
		return settleBatch(tx, batchID, batchOutcome{}, false, now)
	}
	if err := tx.Model(&BatchPO{}).Where("id = ?", batchID).Updates(map[string]any{
		"total_jobs":   gorm.Expr("total_jobs + ?", added),
		"pending_jobs": gorm.Expr("pending_jobs + ?", added),
		"updated_at":   now,
	}).Error; err != nil {
		return fmt.Errorf("count workflow batch tasks: %w", err)
	}
	return nil
}

// insertKeyedBatchTasks inserts tasks with idempotency keys and returns how many were new. A key
// that is taken is accepted when the same batch already holds the same job.
func insertKeyedBatchTasks(tx *gorm.DB, batchID string, rows []TaskPO) (int, error) {
	result := tx.Clauses(clause.OnConflict{
		Columns:     []clause.Column{{Name: "queue"}, {Name: "idempotency_key"}},
		TargetWhere: clause.Where{Exprs: []clause.Expression{clause.Expr{SQL: "idempotency_key IS NOT NULL"}}},
		DoNothing:   true,
	}).Create(&rows)
	if result.Error != nil {
		return 0, fmt.Errorf("insert workflow batch tasks: %w", result.Error)
	}
	if int(result.RowsAffected) == len(rows) {
		return len(rows), nil
	}
	keys, queues := make([]string, 0, len(rows)), make([]string, 0, len(rows))
	for _, row := range rows {
		keys, queues = append(keys, *row.IdempotencyKey), append(queues, row.Queue)
	}
	var stored []TaskPO
	if err := tx.Select("id", "queue", "idempotency_key", "payload_hash", "batch_id").
		Where("queue IN ? AND idempotency_key IN ?", queues, keys).Find(&stored).Error; err != nil {
		return 0, fmt.Errorf("find workflow batch tasks: %w", err)
	}
	byKey := make(map[string]TaskPO, len(stored))
	for _, task := range stored {
		byKey[task.Queue+"\x00"+*task.IdempotencyKey] = task
	}
	for _, row := range rows {
		existing, ok := byKey[row.Queue+"\x00"+*row.IdempotencyKey]
		if !ok || existing.PayloadHash != row.PayloadHash || existing.BatchID == nil || *existing.BatchID != batchID {
			return 0, ErrIdempotencyConflict
		}
	}
	return int(result.RowsAffected), nil
}

// FindBatch returns the progress of a batch. Inside a caller's transaction it sees that
// transaction's own changes.
func (d *PostgresDriver) FindBatch(ctx context.Context, batchID string) (Batch, error) {
	if _, err := uuid.Parse(batchID); err != nil {
		return Batch{}, ErrBatchNotFound
	}
	db, _ := d.enqueueDB(ctx)
	var row BatchPO
	err := db.Where("id = ?", batchID).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return Batch{}, ErrBatchNotFound
	}
	if err != nil {
		return Batch{}, fmt.Errorf("find workflow batch: %w", err)
	}
	return row.snapshot(), nil
}

// CancelBatch cancels a batch and skips its waiting tasks. It waits for claims of the batch that are
// in flight, so no job of the batch starts after it returned. Like Cancel it always uses the
// driver's own connection.
func (d *PostgresDriver) CancelBatch(ctx context.Context, batchID string) error {
	if _, err := uuid.Parse(batchID); err != nil {
		return ErrBatchNotFound
	}
	now := d.now()
	return d.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		batch, err := lockBatch(tx, batchID, "UPDATE")
		switch {
		case err != nil:
			return err
		case batch == nil:
			return ErrBatchNotFound
		case batch.FinishedAt != nil && batch.CanceledAt != nil:
			return nil
		case batch.FinishedAt != nil:
			return ErrBatchFinished
		}
		return skipWaiting(tx, batchID, batchOutcome{}, now)
	})
}

// skipCanceledBatch ends the waiting tasks of a batch that was canceled while they could not be
// reached, for example because a worker held them.
func (d *PostgresDriver) skipCanceledBatch(ctx context.Context, batchID string) error {
	now := d.now()
	return d.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		batch, err := lockBatch(tx, batchID, "UPDATE")
		if err != nil || batch == nil || batch.CanceledAt == nil {
			return err
		}
		return skipWaiting(tx, batchID, batchOutcome{}, now)
	})
}

// lockBatch locks a batch row, or returns nil when it does not exist. A claim holds KEY SHARE,
// which conflicts with UPDATE, taken to cancel, and not with NO KEY UPDATE, taken to count.
func lockBatch(tx *gorm.DB, batchID, strength string) (*BatchPO, error) {
	var row BatchPO
	err := tx.Clauses(clause.Locking{Strength: strength}).Where("id = ?", batchID).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("lock workflow batch: %w", err)
	}
	return &row, nil
}

// finishBatchTask counts one task whose end was written, with batch_settled_at, in this transaction.
func finishBatchTask(tx *gorm.DB, batchID, status string, now time.Time) error {
	var outcome batchOutcome
	outcome.add(status, 1)
	return countBatchOutcome(tx, batchID, outcome, now)
}

// countBatchOutcome applies ended tasks to their batch. A failure cancels a batch that does not
// allow failures.
func countBatchOutcome(tx *gorm.DB, batchID string, outcome batchOutcome, now time.Time) error {
	if outcome.total() == 0 {
		return nil
	}
	if outcome.failed > 0 {
		batch, err := lockBatch(tx, batchID, "UPDATE")
		if err != nil || batch == nil {
			return err
		}
		if !batch.AllowFailures {
			return skipWaiting(tx, batchID, outcome, now)
		}
	}
	return settleBatch(tx, batchID, outcome, false, now)
}

// skipWaiting cancels the batch, skips its waiting tasks and those whose lease expired, and counts
// them together with outcome. The caller holds the batch row FOR UPDATE.
func skipWaiting(tx *gorm.DB, batchID string, outcome batchOutcome, now time.Time) error {
	result := tx.Exec(`
		UPDATE workflow_tasks
		SET status = 'canceled', cancel_requested_at = COALESCE(cancel_requested_at, ?), lease_token = '',
		    lease_expires_at = NULL, batch_settled_at = ?, updated_at = ?
		WHERE id IN (
			SELECT id FROM workflow_tasks
			WHERE batch_id = ? AND batch_settled_at IS NULL
			  AND (status = 'pending' OR (status = 'processing' AND lease_expires_at <= ?))
			FOR UPDATE SKIP LOCKED
		)`, now, now, now, batchID, now)
	if result.Error != nil {
		return fmt.Errorf("skip workflow batch tasks: %w", result.Error)
	}
	outcome.skipped += int(result.RowsAffected)
	return settleBatch(tx, batchID, outcome, true, now)
}

// settleBatch moves outcome from pending to the ended counters and, when nothing is pending any
// more, finishes the batch and dispatches its completion job. The row lock taken by the update
// orders concurrent callers, and a finished batch never matches again, so exactly one of them
// finishes it.
func settleBatch(tx *gorm.DB, batchID string, outcome batchOutcome, cancel bool, now time.Time) error {
	var batch BatchPO
	result := tx.Raw(`
		UPDATE workflow_batches
		SET pending_jobs = pending_jobs - ?::bigint,
		    succeeded_jobs = succeeded_jobs + ?::bigint,
		    failed_jobs = failed_jobs + ?::bigint,
		    skipped_jobs = skipped_jobs + ?::bigint,
		    canceled_at = CASE WHEN ?::boolean THEN COALESCE(canceled_at, ?::timestamptz) ELSE canceled_at END,
		    finished_at = CASE WHEN pending_jobs = ?::bigint THEN ?::timestamptz END,
		    updated_at = ?::timestamptz
		WHERE id = ? AND finished_at IS NULL
		RETURNING *`,
		outcome.total(), outcome.succeeded, outcome.failed, outcome.skipped,
		cancel, now, outcome.total(), now, now, batchID).Scan(&batch)
	if result.Error != nil {
		return fmt.Errorf("count workflow batch: %w", result.Error)
	}
	if batch.ID == "" || batch.FinishedAt == nil || batch.CompletionQueue == "" {
		return nil
	}
	if batch.CompletionOn != string(BatchAlways) && batch.SucceededJobs != batch.TotalJobs {
		return nil
	}
	completion, _, err := newTaskRow(batch.CompletionQueue, batch.CompletionPayload, now, now)
	if err != nil {
		return fmt.Errorf("prepare workflow batch completion: %w", err)
	}
	if err := tx.Create(&completion).Error; err != nil {
		return fmt.Errorf("dispatch workflow batch completion: %w", err)
	}
	return nil
}

// batchCanceled reports whether a batch was canceled. With lock it also keeps the batch from being
// canceled until the transaction ends.
func batchCanceled(tx *gorm.DB, batchID string, lock bool) (bool, error) {
	query := tx.Model(&BatchPO{}).Select("canceled_at")
	if lock {
		query = query.Clauses(clause.Locking{Strength: "KEY SHARE"})
	}
	var rows []BatchPO
	if err := query.Where("id = ?", batchID).Limit(1).Find(&rows).Error; err != nil {
		return false, fmt.Errorf("read workflow batch: %w", err)
	}
	return len(rows) == 1 && rows[0].CanceledAt != nil, nil
}

// sweepBatches counts ended batch tasks that nobody counted: those a claim dead-lettered, and those
// ended by a worker of a release that does not know batches. Unless forced it runs at most once per
// batchSweepInterval in this process.
func (d *PostgresDriver) sweepBatches(ctx context.Context, now time.Time, force bool) {
	last := d.sweptAt.Load()
	if !force && last != 0 && now.UnixNano()-last < int64(batchSweepInterval) {
		return
	}
	if !d.sweptAt.CompareAndSwap(last, now.UnixNano()) && !force {
		return
	}
	if err := d.settleStragglers(ctx, now); err != nil && ctx.Err() == nil {
		slog.WarnContext(ctx, "workflow.batch_sweep_failed", "error", err)
	}
}

func (d *PostgresDriver) settleStragglers(ctx context.Context, now time.Time) error {
	db := d.db.WithContext(ctx)
	var batchIDs []string
	if err := db.Raw(`
		SELECT DISTINCT batch_id FROM workflow_tasks
		WHERE batch_id IS NOT NULL AND batch_settled_at IS NULL AND status IN ('completed', 'failed', 'canceled')
		LIMIT ?`, batchSweepLimit).Scan(&batchIDs).Error; err != nil {
		return fmt.Errorf("find uncounted workflow batch tasks: %w", err)
	}
	for _, batchID := range batchIDs {
		// One transaction per batch keeps every transaction to a single batch lock.
		if err := db.Transaction(func(tx *gorm.DB) error {
			var statuses []string
			if err := tx.Raw(`
				UPDATE workflow_tasks SET batch_settled_at = ?
				WHERE id IN (
					SELECT id FROM workflow_tasks
					WHERE batch_id = ? AND batch_settled_at IS NULL AND status IN ('completed', 'failed', 'canceled')
					FOR UPDATE SKIP LOCKED
				)
				RETURNING status`, now, batchID).Scan(&statuses).Error; err != nil {
				return fmt.Errorf("mark workflow batch tasks counted: %w", err)
			}
			var outcome batchOutcome
			for _, status := range statuses {
				outcome.add(status, 1)
			}
			return countBatchOutcome(tx, batchID, outcome, now)
		}); err != nil {
			return err
		}
	}
	return nil
}

// reopenBatchTask puts a failed task that is about to be retried back into its batch. When the
// batch has ended or was canceled, its result stands and the task leaves it: the retry then runs on
// its own. The caller holds the task row.
func reopenBatchTask(tx *gorm.DB, task *TaskPO, now time.Time) (map[string]any, error) {
	if task.BatchID == nil || task.BatchSettledAt == nil {
		return nil, nil
	}
	result := tx.Model(&BatchPO{}).
		Where("id = ? AND finished_at IS NULL AND canceled_at IS NULL", *task.BatchID).
		Updates(map[string]any{
			"pending_jobs": gorm.Expr("pending_jobs + 1"),
			"failed_jobs":  gorm.Expr("failed_jobs - 1"),
			"updated_at":   now,
		})
	if result.Error != nil {
		return nil, fmt.Errorf("reopen workflow batch: %w", result.Error)
	}
	if result.RowsAffected == 1 {
		return map[string]any{"batch_settled_at": nil}, nil
	}
	return map[string]any{"batch_id": nil, "batch_settled_at": nil}, nil
}

// PruneBatches deletes at most batch finished batches that ended before the cutoff, oldest first.
func (d *PostgresDriver) PruneBatches(ctx context.Context, before time.Time, batch int) (int64, error) {
	if batch < 1 || batch > maxTaskPruneBatch {
		return 0, fmt.Errorf("batch must be between 1 and %d", maxTaskPruneBatch)
	}
	result := d.db.WithContext(ctx).Exec(`
		DELETE FROM workflow_batches
		WHERE id IN (
			SELECT id FROM workflow_batches
			WHERE finished_at IS NOT NULL AND finished_at < ?
			ORDER BY finished_at ASC, id ASC
			LIMIT ?
			FOR UPDATE SKIP LOCKED
		)`, before.UTC(), batch)
	return result.RowsAffected, result.Error
}

func taskIdempotencyKey(envelope JobPayload) (*string, error) {
	key := strings.TrimSpace(envelope.IdempotencyKey)
	if key == "" {
		return nil, nil
	}
	if len(key) > 128 {
		return nil, fmt.Errorf("workflow idempotency key is too long")
	}
	return &key, nil
}
