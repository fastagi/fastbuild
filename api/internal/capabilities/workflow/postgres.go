package workflow

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	taskStatusPending    = "pending"
	taskStatusProcessing = "processing"
	taskStatusCompleted  = "completed"
	taskStatusFailed     = "failed"
	taskStatusCanceled   = "canceled"
)

// TaskPO is the durable execution ledger for provider-neutral workflow jobs.
type TaskPO struct {
	ID                string      `gorm:"type:uuid;primaryKey"`
	Queue             string      `gorm:"size:128;not null;index:idx_workflow_tasks_claim,priority:1"`
	IdempotencyKey    *string     `gorm:"size:128"`
	Payload           taskPayload `gorm:"type:jsonb;not null"`
	PayloadHash       string      `gorm:"size:64;not null"`
	Status            string      `gorm:"size:20;not null;index:idx_workflow_tasks_claim,priority:2;index:idx_workflow_tasks_lease,priority:1;check:workflow_tasks_status_check,status IN ('pending','processing','completed','failed','canceled')"`
	Attempts          int         `gorm:"not null;default:0"`
	MaxAttempts       int         `gorm:"not null"`
	AvailableAt       time.Time   `gorm:"not null;index:idx_workflow_tasks_claim,priority:3"`
	LeaseToken        string      `gorm:"size:64;not null;default:''"`
	LeaseExpiresAt    *time.Time  `gorm:"index:idx_workflow_tasks_lease,priority:2"`
	FencingToken      uint64      `gorm:"not null;default:0"`
	CancelRequestedAt *time.Time
	CompletedAt       *time.Time
	FailedAt          *time.Time
	LastFailureCode   string `gorm:"size:64;not null;default:''"`
	// DebounceKey is set only while a debounced task waits; a claim clears it.
	DebounceKey       *string `gorm:"size:128"`
	DebounceStartedAt *time.Time
	// BatchID names the batch the task counts toward. BatchSettledAt is set when it was counted.
	BatchID        *string `gorm:"type:uuid"`
	BatchSettledAt *time.Time
	CreatedAt      time.Time `gorm:"not null"`
	UpdatedAt      time.Time `gorm:"not null"`
}

func (TaskPO) TableName() string { return "workflow_tasks" }

// taskPayload binds the JSON envelope as text. A plain []byte is sent as bytea under the
// PostgreSQL simple protocol, the runtime default, which a jsonb column rejects.
type taskPayload []byte

func (p taskPayload) Value() (driver.Value, error) {
	if p == nil {
		return nil, nil
	}
	return string(p), nil
}

func (p *taskPayload) Scan(source any) error {
	switch value := source.(type) {
	case nil:
		*p = nil
	case []byte:
		*p = append((*p)[:0], value...)
	case string:
		*p = append((*p)[:0], value...)
	default:
		return fmt.Errorf("scan workflow task payload: unsupported type %T", source)
	}
	return nil
}

// DurableClaim identifies one fenced ownership interval for a task.
type DurableClaim struct {
	ID           string
	Payload      []byte
	LeaseToken   string
	FencingToken uint64
	Attempts     int
	// BatchID is the batch the task counts toward, or empty.
	BatchID string
}

// QueueStats is a bounded-cardinality snapshot for worker observability.
type QueueStats struct {
	Pending    int64
	Processing int64
	Failed     int64
	Lag        time.Duration
}

// DurableDriver adds acknowledgement and lease behavior to a queue driver.
type DurableDriver interface {
	Driver
	Claim(ctx context.Context, queue string, leaseDuration time.Duration) (*DurableClaim, error)
	Complete(ctx context.Context, claim *DurableClaim) error
	Retry(ctx context.Context, claim *DurableClaim, payload []byte, availableAt time.Time, cause error) error
	Fail(ctx context.Context, claim *DurableClaim, cause error) error
	Heartbeat(ctx context.Context, claim *DurableClaim, leaseDuration time.Duration) (bool, error)
	Cancel(ctx context.Context, taskID string) error
	Stats(ctx context.Context, queue string, now time.Time) (QueueStats, error)
}

// PostgresDriver provides durable, multi-replica-safe task execution.
type PostgresDriver struct {
	db          *gorm.DB
	transaction TransactionResolver
	clock       func() time.Time
	mu          sync.RWMutex
	closed      bool
	// sweptAt is the driver time, in Unix nanoseconds, of the last batch sweep.
	sweptAt atomic.Int64
}

// TransactionResolver returns the business transaction bound to ctx, if any.
type TransactionResolver func(ctx context.Context) (*gorm.DB, bool)

// PostgresDriverOption configures a PostgresDriver.
type PostgresDriverOption func(*PostgresDriver)

// WithTransactionResolver makes enqueueing join the caller's transaction: a task pushed inside a
// business transaction commits or rolls back with it. Claiming, completing, and the other worker
// operations always use the driver's own connection.
func WithTransactionResolver(resolve TransactionResolver) PostgresDriverOption {
	return func(d *PostgresDriver) { d.transaction = resolve }
}

// WithClock replaces the driver's time source. Availability, leases, and timestamps are computed
// from it, so a test can move delayed tasks into the present without sleeping. Nil keeps the
// system clock.
func WithClock(clock func() time.Time) PostgresDriverOption {
	return func(d *PostgresDriver) {
		if clock != nil {
			d.clock = clock
		}
	}
}

func (d *PostgresDriver) now() time.Time { return d.clock().UTC() }

func NewPostgresDriver(db *gorm.DB, opts ...PostgresDriverOption) (*PostgresDriver, error) {
	if db == nil {
		return nil, fmt.Errorf("postgres workflow driver requires a database")
	}
	driver := &PostgresDriver{db: db, clock: time.Now}
	for _, opt := range opts {
		if opt != nil {
			opt(driver)
		}
	}
	return driver, nil
}

// enqueueDB returns the handle an insert runs on and whether it is a caller-owned transaction.
func (d *PostgresDriver) enqueueDB(ctx context.Context) (*gorm.DB, bool) {
	if d.transaction != nil {
		if tx, ok := d.transaction(ctx); ok && tx != nil {
			return tx.WithContext(ctx), true
		}
	}
	return d.db.WithContext(ctx), false
}

func (d *PostgresDriver) Push(ctx context.Context, queue string, payload []byte) error {
	_, err := d.PushTask(ctx, queue, payload)
	return err
}

func (d *PostgresDriver) PushDelayed(ctx context.Context, queue string, payload []byte, delay time.Duration) error {
	_, err := d.PushTaskDelayed(ctx, queue, payload, delay)
	return err
}

func (d *PostgresDriver) PushTask(ctx context.Context, queue string, payload []byte) (string, error) {
	return d.insert(ctx, queue, payload, d.now())
}

func (d *PostgresDriver) PushTaskDelayed(ctx context.Context, queue string, payload []byte, delay time.Duration) (string, error) {
	if delay < 0 {
		delay = 0
	}
	return d.insert(ctx, queue, payload, d.now().Add(delay))
}

// prepareTask validates one enqueue request and returns the row every enqueue path starts from.
func (d *PostgresDriver) prepareTask(queue string, payload []byte, availableAt time.Time) (TaskPO, JobPayload, error) {
	if err := d.ensureOpen(); err != nil {
		return TaskPO{}, JobPayload{}, err
	}
	return newTaskRow(queue, payload, availableAt, d.now())
}

func newTaskRow(queue string, payload []byte, availableAt, now time.Time) (TaskPO, JobPayload, error) {
	queue = strings.TrimSpace(queue)
	if queue == "" || len(queue) > maxQueueNameLength {
		return TaskPO{}, JobPayload{}, fmt.Errorf("workflow queue name is invalid")
	}
	var envelope JobPayload
	if err := json.Unmarshal(payload, &envelope); err != nil {
		return TaskPO{}, JobPayload{}, fmt.Errorf("decode workflow payload: %w", err)
	}
	if envelope.ID == "" {
		envelope.ID = uuid.NewString()
		encoded, marshalErr := json.Marshal(envelope)
		if marshalErr != nil {
			return TaskPO{}, JobPayload{}, fmt.Errorf("encode workflow payload: %w", marshalErr)
		}
		payload = encoded
	}
	if envelope.MaxRetries < 0 {
		return TaskPO{}, JobPayload{}, fmt.Errorf("workflow max retries cannot be negative")
	}
	hash, err := taskFingerprint(envelope)
	if err != nil {
		return TaskPO{}, JobPayload{}, err
	}
	return TaskPO{
		ID: envelope.ID, Queue: queue, Payload: append([]byte(nil), payload...),
		PayloadHash: hex.EncodeToString(hash[:]), Status: taskStatusPending,
		MaxAttempts: max(1, envelope.MaxRetries), AvailableAt: availableAt,
		CreatedAt: now, UpdatedAt: now,
	}, envelope, nil
}

// debounceUpsert inserts the pending task of a burst or, when one is still waiting, replaces its
// payload and postpones it. The stored payload keeps the ID of the row it lives in. The conflict
// target is the partial unique index idx_workflow_tasks_queue_debounce, which covers only pending
// rows that still hold their debounce key, so a claimed, retried, or finished task never matches.
const debounceUpsert = `
INSERT INTO workflow_tasks
    (id, queue, payload, payload_hash, status, attempts, max_attempts, available_at,
     debounce_key, debounce_started_at, created_at, updated_at)
VALUES (?, ?, ?::jsonb, ?, 'pending', 0, ?, ?, ?, ?, ?, ?)
ON CONFLICT (queue, debounce_key) WHERE debounce_key IS NOT NULL AND status = 'pending'
DO UPDATE SET
    payload = jsonb_set(EXCLUDED.payload, '{id}', to_jsonb(workflow_tasks.id::text)),
    payload_hash = EXCLUDED.payload_hash,
    max_attempts = EXCLUDED.max_attempts,
    available_at = CASE
        WHEN ?::double precision > 0 THEN LEAST(
            EXCLUDED.updated_at + make_interval(secs => ?::double precision),
            workflow_tasks.debounce_started_at + make_interval(secs => ?::double precision))
        ELSE EXCLUDED.updated_at + make_interval(secs => ?::double precision)
    END,
    updated_at = EXCLUDED.updated_at
RETURNING id`

// PushTaskDebounced enqueues a debounced task with one atomic upsert and returns the ID of the
// pending task, which is the existing one when the dispatch was merged into a waiting burst. The
// upsert joins the caller's transaction like any other enqueue; until that transaction ends, other
// dispatches of the same queue and key wait for it.
func (d *PostgresDriver) PushTaskDebounced(ctx context.Context, queue string, payload []byte, debounce DebounceOptions) (string, error) {
	debounce.Key = strings.TrimSpace(debounce.Key)
	if err := debounce.validate(); err != nil {
		return "", err
	}
	now := d.now()
	row, envelope, err := d.prepareTask(queue, payload, debounce.availableAt(now, now))
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(envelope.IdempotencyKey) != "" {
		return "", fmt.Errorf("%w: a task cannot carry both a debounce key and an idempotency key", ErrInvalidDebounce)
	}
	db, _ := d.enqueueDB(ctx)
	wait, maxWait := debounce.For.Seconds(), debounce.MaxWait.Seconds()
	var id string
	if err := db.Raw(debounceUpsert,
		row.ID, row.Queue, row.Payload, row.PayloadHash, row.MaxAttempts, row.AvailableAt,
		debounce.Key, now, now, now,
		maxWait, wait, maxWait, wait,
	).Scan(&id).Error; err != nil {
		return "", fmt.Errorf("upsert debounced workflow task: %w", err)
	}
	if id == "" {
		return "", fmt.Errorf("upsert debounced workflow task: no task returned")
	}
	return id, nil
}

func (d *PostgresDriver) insert(ctx context.Context, queue string, payload []byte, availableAt time.Time) (string, error) {
	row, envelope, err := d.prepareTask(queue, payload, availableAt)
	if err != nil {
		return "", err
	}
	if row.IdempotencyKey, err = taskIdempotencyKey(envelope); err != nil {
		return "", err
	}
	db, joined := d.enqueueDB(ctx)
	var insertErr error
	if joined {
		// A failed statement aborts a PostgreSQL transaction, so the insert runs under a savepoint
		// and an idempotency collision leaves the caller's transaction usable.
		insertErr = db.Transaction(func(savepoint *gorm.DB) error { return savepoint.Create(&row).Error })
	} else {
		insertErr = db.Create(&row).Error
	}
	if insertErr == nil {
		return row.ID, nil
	}
	if row.IdempotencyKey == nil {
		return "", fmt.Errorf("insert workflow task: %w", insertErr)
	}
	var existing TaskPO
	findErr := db.
		Where("queue = ? AND idempotency_key = ?", row.Queue, *row.IdempotencyKey).
		Take(&existing).Error
	if findErr == nil && existing.PayloadHash == row.PayloadHash {
		return existing.ID, nil
	}
	if findErr == nil {
		return "", ErrIdempotencyConflict
	}
	return "", fmt.Errorf("insert workflow task: %w", insertErr)
}

// Pop is intentionally unsupported because durable work must be acknowledged.
func (d *PostgresDriver) Pop(context.Context, string) ([]byte, error) {
	return nil, fmt.Errorf("postgres workflow driver requires lease-aware worker claims")
}

// maxClaimRounds bounds how often one Claim starts over after it met a canceled batch.
const maxClaimRounds = 10

// Claim takes the next due task of a queue. It returns ErrQueueEmpty when none is due or the queue
// is paused.
func (d *PostgresDriver) Claim(ctx context.Context, queue string, leaseDuration time.Duration) (*DurableClaim, error) {
	if err := d.ensureOpen(); err != nil {
		return nil, err
	}
	if leaseDuration <= 0 {
		return nil, fmt.Errorf("workflow lease duration must be positive")
	}
	now := d.now()
	recovered, err := d.recoverExpired(ctx, queue, now)
	if err != nil {
		return nil, err
	}
	// A dead-lettered task can cancel its batch, so it is counted before the next task is chosen.
	d.sweepBatches(ctx, now, recovered)
	for range maxClaimRounds {
		claim, canceledBatch, err := d.claimNext(ctx, queue, leaseDuration, now)
		if err != nil {
			return nil, err
		}
		if canceledBatch == "" {
			if claim == nil {
				return nil, ErrQueueEmpty
			}
			return claim, nil
		}
		if err := d.skipCanceledBatch(ctx, canceledBatch); err != nil {
			return nil, err
		}
	}
	return nil, ErrQueueEmpty
}

// recoverExpired ends tasks whose lease expired and that must not run again: those with a recorded
// cancellation and those without attempts left. It reports whether it ended any.
func (d *PostgresDriver) recoverExpired(ctx context.Context, queue string, now time.Time) (bool, error) {
	result := d.db.WithContext(ctx).Exec(`
		UPDATE workflow_tasks
		SET status = CASE WHEN cancel_requested_at IS NOT NULL THEN 'canceled' ELSE 'failed' END,
		    failed_at = CASE WHEN cancel_requested_at IS NOT NULL THEN failed_at ELSE ?::timestamptz END,
		    last_failure_code = CASE WHEN cancel_requested_at IS NOT NULL THEN last_failure_code ELSE 'lease_expired' END,
		    lease_token = '', lease_expires_at = NULL, updated_at = ?
		WHERE queue = ? AND status = 'processing' AND lease_expires_at <= ?
		  AND (cancel_requested_at IS NOT NULL OR attempts >= max_attempts)`, now, now, queue, now)
	if result.Error != nil {
		return false, fmt.Errorf("recover expired workflow tasks: %w", result.Error)
	}
	return result.RowsAffected > 0, nil
}

// claimableTasks selects the next due task of a queue. The pause condition does not refer to the
// task, so PostgreSQL evaluates it once per query and idx_workflow_tasks_claim serves the rest.
func claimableTasks(tx *gorm.DB, queue string, now time.Time) *gorm.DB {
	return tx.Where("queue = ? AND cancel_requested_at IS NULL AND attempts < max_attempts", queue).
		Where("(status = ? AND available_at <= ?) OR (status = ? AND lease_expires_at <= ?)", taskStatusPending, now, taskStatusProcessing, now).
		Where("NOT EXISTS (SELECT 1 FROM workflow_queue_pauses AS pause WHERE pause.queue = ? AND (pause.paused_until IS NULL OR pause.paused_until > ?))", queue, now).
		Order("available_at ASC, created_at ASC, id ASC").
		Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"})
}

// errClaimedCanceledBatch rolls back a claim whose batch was canceled.
var errClaimedCanceledBatch = errors.New("workflow batch of the claimed task is canceled")

// claimNext claims one task. When the task it found belongs to a canceled batch it claims nothing
// and returns that batch.
func (d *PostgresDriver) claimNext(ctx context.Context, queue string, leaseDuration time.Duration, now time.Time) (claimed *DurableClaim, canceledBatch string, err error) {
	err = d.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// The lock is its own statement: the next one must take its snapshot after the lock is held.
		if lockErr := tx.Exec(claimLockShared, queue).Error; lockErr != nil {
			return fmt.Errorf("lock workflow queue: %w", lockErr)
		}
		var row TaskPO
		findErr := claimableTasks(tx, queue, now).Take(&row).Error
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			return nil
		}
		if findErr != nil {
			return fmt.Errorf("find claimable workflow task: %w", findErr)
		}
		batchID := ""
		if row.BatchID != nil {
			batchID = *row.BatchID
			canceled, batchErr := batchCanceled(tx, batchID, true)
			if batchErr != nil {
				return batchErr
			}
			if canceled {
				// Counting needs a stronger lock on the batch than this transaction holds, and
				// upgrading it could deadlock, so the caller skips the task in another transaction.
				canceledBatch = batchID
				return errClaimedCanceledBatch
			}
		}
		leaseToken := uuid.NewString()
		expiresAt := now.Add(leaseDuration)
		result := tx.Model(&TaskPO{}).
			Where("id = ? AND fencing_token = ?", row.ID, row.FencingToken).
			Updates(map[string]any{
				"status": taskStatusProcessing, "attempts": gorm.Expr("attempts + 1"),
				"lease_token": leaseToken, "lease_expires_at": expiresAt,
				"fencing_token": gorm.Expr("fencing_token + 1"), "updated_at": now,
				// The claimed task has left its burst: the next dispatch starts a new one.
				"debounce_key": nil,
			})
		if result.Error != nil {
			return fmt.Errorf("claim workflow task: %w", result.Error)
		}
		if result.RowsAffected != 1 {
			return ErrLeaseLost
		}
		claimed = &DurableClaim{ID: row.ID, Payload: append([]byte(nil), row.Payload...), LeaseToken: leaseToken, FencingToken: row.FencingToken + 1, Attempts: row.Attempts + 1, BatchID: batchID}
		return nil
	})
	if errors.Is(err, errClaimedCanceledBatch) {
		return nil, canceledBatch, nil
	}
	if err != nil {
		return nil, "", err
	}
	return claimed, "", nil
}

func (d *PostgresDriver) Complete(ctx context.Context, claim *DurableClaim) error {
	return d.finish(ctx, claim, taskStatusCompleted, "")
}

func (d *PostgresDriver) Fail(ctx context.Context, claim *DurableClaim, cause error) error {
	return d.finish(ctx, claim, taskStatusFailed, failureCode(cause))
}

// finish ends a claimed task. A batch task is counted in the same transaction, so its end and the
// batch's progress become visible together or not at all.
func (d *PostgresDriver) finish(ctx context.Context, claim *DurableClaim, status, failure string) error {
	if claim == nil {
		return ErrLeaseLost
	}
	now := d.now()
	updates := map[string]any{"status": status, "lease_token": "", "lease_expires_at": nil, "last_failure_code": failure, "updated_at": now}
	if status == taskStatusCompleted {
		updates["completed_at"] = now
	}
	if status == taskStatusFailed {
		updates["failed_at"] = now
	}
	db := d.db.WithContext(ctx)
	if claim.BatchID == "" {
		_, err := endClaimed(db, claim, status, updates, now)
		return err
	}
	updates["batch_settled_at"] = now
	return db.Transaction(func(tx *gorm.DB) error {
		ended, err := endClaimed(tx, claim, status, updates, now)
		if err != nil {
			return err
		}
		return finishBatchTask(tx, claim.BatchID, ended, now)
	})
}

// endClaimed writes the end of a claimed task and returns its final status, which is canceled when a
// cancellation was recorded while the task ran.
func endClaimed(db *gorm.DB, claim *DurableClaim, status string, updates map[string]any, now time.Time) (string, error) {
	result := db.Model(&TaskPO{}).
		Where("id = ? AND status = ? AND lease_token = ? AND fencing_token = ? AND cancel_requested_at IS NULL", claim.ID, taskStatusProcessing, claim.LeaseToken, claim.FencingToken).
		Updates(updates)
	if result.Error != nil {
		return "", result.Error
	}
	if result.RowsAffected == 1 {
		return status, nil
	}
	return taskStatusCanceled, finishCancellation(db, claim, now)
}

func (d *PostgresDriver) Retry(ctx context.Context, claim *DurableClaim, payload []byte, availableAt time.Time, cause error) error {
	if claim == nil {
		return ErrLeaseLost
	}
	db := d.db.WithContext(ctx)
	result := db.Model(&TaskPO{}).
		Where("id = ? AND status = ? AND lease_token = ? AND fencing_token = ? AND cancel_requested_at IS NULL", claim.ID, taskStatusProcessing, claim.LeaseToken, claim.FencingToken).
		Updates(map[string]any{"status": taskStatusPending, "payload": taskPayload(payload), "available_at": availableAt, "lease_token": "", "lease_expires_at": nil, "last_failure_code": failureCode(cause), "updated_at": d.now()})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 1 {
		if claim.BatchID == "" {
			return nil
		}
		// A canceled batch should not stay open for the retry delay. A claim makes the same check.
		canceled, err := batchCanceled(db, claim.BatchID, false)
		if err != nil || !canceled {
			return err
		}
		return d.skipCanceledBatch(ctx, claim.BatchID)
	}
	if claim.BatchID == "" {
		return finishCancellation(db, claim, d.now())
	}
	return db.Transaction(func(tx *gorm.DB) error {
		now := d.now()
		if err := finishCancellation(tx, claim, now); err != nil {
			return err
		}
		return finishBatchTask(tx, claim.BatchID, taskStatusCanceled, now)
	})
}

func (d *PostgresDriver) Heartbeat(ctx context.Context, claim *DurableClaim, leaseDuration time.Duration) (bool, error) {
	if claim == nil {
		return false, ErrLeaseLost
	}
	var row TaskPO
	err := d.db.WithContext(ctx).Model(&TaskPO{}).
		Select("cancel_requested_at").
		Where("id = ? AND status = ? AND lease_token = ? AND fencing_token = ?", claim.ID, taskStatusProcessing, claim.LeaseToken, claim.FencingToken).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, ErrLeaseLost
	}
	if err != nil {
		return false, err
	}
	if row.CancelRequestedAt != nil {
		return true, nil
	}
	result := d.db.WithContext(ctx).Model(&TaskPO{}).
		Where("id = ? AND status = ? AND lease_token = ? AND fencing_token = ?", claim.ID, taskStatusProcessing, claim.LeaseToken, claim.FencingToken).
		Updates(map[string]any{"lease_expires_at": d.now().Add(leaseDuration), "updated_at": d.now()})
	if result.Error != nil {
		return false, result.Error
	}
	if result.RowsAffected != 1 {
		return false, ErrLeaseLost
	}
	return false, nil
}

// Cancel ends a pending task or records a cancellation request for a running one. A pending batch
// task counts as skipped in the same transaction.
func (d *PostgresDriver) Cancel(ctx context.Context, taskID string) error {
	now := d.now()
	return d.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var rows []TaskPO
		if err := tx.Raw(`
			UPDATE workflow_tasks
			SET cancel_requested_at = ?,
			    batch_settled_at = CASE WHEN status = 'pending' AND batch_id IS NOT NULL THEN ?::timestamptz ELSE batch_settled_at END,
			    status = CASE WHEN status = 'pending' THEN 'canceled' ELSE status END,
			    updated_at = ?
			WHERE id = ? AND status IN ('pending', 'processing')
			RETURNING id, status, batch_id`, now, now, now, taskID).Scan(&rows).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			return ErrTaskNotFound
		}
		if rows[0].BatchID == nil || rows[0].Status != taskStatusCanceled {
			return nil
		}
		return finishBatchTask(tx, *rows[0].BatchID, taskStatusCanceled, now)
	})
}

func finishCancellation(db *gorm.DB, claim *DurableClaim, now time.Time) error {
	updates := map[string]any{"status": taskStatusCanceled, "lease_token": "", "lease_expires_at": nil, "updated_at": now}
	if claim.BatchID != "" {
		updates["batch_settled_at"] = now
	}
	result := db.Model(&TaskPO{}).
		Where("id = ? AND status = ? AND lease_token = ? AND fencing_token = ? AND cancel_requested_at IS NOT NULL", claim.ID, taskStatusProcessing, claim.LeaseToken, claim.FencingToken).
		Updates(updates)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrLeaseLost
	}
	return nil
}

func (d *PostgresDriver) Size(ctx context.Context, queue string) (int64, error) {
	var count int64
	err := d.db.WithContext(ctx).Model(&TaskPO{}).Where("queue = ? AND status IN ?", queue, []string{taskStatusPending, taskStatusProcessing}).Count(&count).Error
	return count, err
}

func (d *PostgresDriver) Stats(ctx context.Context, queue string, now time.Time) (QueueStats, error) {
	var rows []struct {
		Status string
		Count  int64
	}
	if err := d.db.WithContext(ctx).Model(&TaskPO{}).Select("status, count(*) AS count").Where("queue = ?", queue).Group("status").Scan(&rows).Error; err != nil {
		return QueueStats{}, err
	}
	stats := QueueStats{}
	for _, row := range rows {
		switch row.Status {
		case taskStatusPending:
			stats.Pending = row.Count
		case taskStatusProcessing:
			stats.Processing = row.Count
		case taskStatusFailed:
			stats.Failed = row.Count
		}
	}
	// min() over no rows is NULL; an empty queue is the common case and has no lag.
	var oldest sql.NullTime
	if err := d.db.WithContext(ctx).Model(&TaskPO{}).Select("min(available_at)").Where("queue = ? AND status = ? AND available_at <= ?", queue, taskStatusPending, now).Scan(&oldest).Error; err != nil {
		return QueueStats{}, err
	}
	if oldest.Valid && now.After(oldest.Time) {
		stats.Lag = now.Sub(oldest.Time)
	}
	return stats, nil
}

// Clear deletes every task of a queue. Batch tasks that had not ended count as skipped.
func (d *PostgresDriver) Clear(ctx context.Context, queue string) error {
	now := d.now()
	return d.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var groups []struct {
			BatchID                    string
			Succeeded, Failed, Skipped int
		}
		if err := tx.Raw(`
			WITH cleared AS (DELETE FROM workflow_tasks WHERE queue = ? RETURNING batch_id, batch_settled_at, status)
			SELECT batch_id,
			       count(*) FILTER (WHERE status = 'completed') AS succeeded,
			       count(*) FILTER (WHERE status = 'failed') AS failed,
			       count(*) FILTER (WHERE status NOT IN ('completed', 'failed')) AS skipped
			FROM cleared
			WHERE batch_id IS NOT NULL AND batch_settled_at IS NULL
			GROUP BY batch_id
			ORDER BY batch_id`, queue).Scan(&groups).Error; err != nil {
			return err
		}
		for _, group := range groups {
			outcome := batchOutcome{succeeded: group.Succeeded, failed: group.Failed, skipped: group.Skipped}
			if err := countBatchOutcome(tx, group.BatchID, outcome, now); err != nil {
				return err
			}
		}
		return nil
	})
}

func (d *PostgresDriver) Close() error { d.mu.Lock(); d.closed = true; d.mu.Unlock(); return nil }
func (d *PostgresDriver) ensureOpen() error {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.closed {
		return ErrDriverClosed
	}
	return nil
}

func failureCode(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	default:
		return "job_handler_error"
	}
}

func taskFingerprint(payload JobPayload) ([32]byte, error) {
	stable, err := json.Marshal(struct {
		Type       string          `json:"type"`
		Data       json.RawMessage `json:"data"`
		MaxRetries int             `json:"max_retries"`
	}{Type: payload.Type, Data: payload.Data, MaxRetries: payload.MaxRetries})
	if err != nil {
		return [32]byte{}, fmt.Errorf("fingerprint workflow payload: %w", err)
	}
	return sha256.Sum256(stable), nil
}
