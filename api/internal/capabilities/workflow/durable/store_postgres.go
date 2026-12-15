package durable

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/fastagi/fastbuild/api/internal/capabilities/workflow"
)

const nonTerminalStatuses = `('pending','running','sleeping','waiting')`

// runSummaryColumns leaves out input and output, which operator views never read.
const runSummaryColumns = `id, workflow, queue, idempotency_key, status, failed_step, error_message, wake_at,
	lease_token, lease_expires_at, fencing_token, advances, cancel_requested_at, created_at, updated_at, finished_at`

type localTransactionKey struct{}

// postgresStore keeps runs in workflow_runs and workflow_run_steps.
type postgresStore struct {
	db       *gorm.DB
	resolve  workflow.TransactionResolver
	transact func(ctx context.Context, fn func(ctx context.Context) error) error
	waker    waker
}

func newPostgresStore(
	db *gorm.DB,
	resolve workflow.TransactionResolver,
	transact func(ctx context.Context, fn func(ctx context.Context) error) error,
	wake waker,
) *postgresStore {
	s := &postgresStore{db: db, resolve: resolve, transact: transact, waker: wake}
	if s.transact == nil {
		s.transact = s.localTransaction
	}
	return s
}

// localTransaction is used when the composition root injects no transaction owner. It nests under
// a transaction it started itself, but a queue driver cannot see it, so enqueueing is then not
// atomic with the run write and relies on recovery.
func (s *postgresStore) localTransaction(ctx context.Context, fn func(ctx context.Context) error) error {
	return s.handle(ctx).Transaction(func(tx *gorm.DB) error {
		return fn(context.WithValue(ctx, localTransactionKey{}, tx))
	})
}

// handle returns the transaction bound to ctx, or the pool.
func (s *postgresStore) handle(ctx context.Context) *gorm.DB {
	if s.resolve != nil {
		if tx, ok := s.resolve(ctx); ok && tx != nil {
			return tx.WithContext(ctx)
		}
	}
	if tx, ok := ctx.Value(localTransactionKey{}).(*gorm.DB); ok && tx != nil {
		return tx.WithContext(ctx)
	}
	return s.db.WithContext(ctx)
}

func validID(id string) bool {
	_, err := uuid.Parse(id)
	return err == nil
}

func (s *postgresStore) insertRun(ctx context.Context, run *runPO) (string, bool, error) {
	id, created := run.ID, true
	err := s.transact(ctx, func(ctx context.Context) error {
		tx := s.handle(ctx)
		result := tx.Exec(`
			INSERT INTO workflow_runs (id, workflow, queue, idempotency_key, status, input, wake_at, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (workflow, idempotency_key) WHERE idempotency_key IS NOT NULL DO NOTHING`,
			run.ID, run.Workflow, run.Queue, run.IdempotencyKey, string(run.Status), run.Input, run.WakeAt, run.CreatedAt, run.UpdatedAt)
		if result.Error != nil {
			return fmt.Errorf("insert workflow run: %w", result.Error)
		}
		if result.RowsAffected == 0 {
			var existing []runPO
			if err := tx.Raw(`SELECT id FROM workflow_runs WHERE workflow = ? AND idempotency_key = ?`,
				run.Workflow, run.IdempotencyKey).Scan(&existing).Error; err != nil {
				return fmt.Errorf("find workflow run by idempotency key: %w", err)
			}
			if len(existing) != 1 {
				return errors.New("workflow run idempotency key conflict without an existing run")
			}
			id, created = existing[0].ID, false
			return nil
		}
		return s.waker.wake(ctx, run.Queue, run.ID, 0)
	})
	if err != nil {
		return "", false, err
	}
	return id, created, nil
}

func (s *postgresStore) claim(ctx context.Context, runID, token string, now, until time.Time) (*runPO, []stepPO, error) {
	if !validID(runID) {
		return nil, nil, nil
	}
	db := s.handle(ctx)
	// A cancel request that reached a run nobody owns any more is settled here.
	if err := db.Exec(`
		UPDATE workflow_runs
		SET status = 'canceled', lease_token = '', lease_expires_at = NULL, wake_at = NULL, finished_at = ?, updated_at = ?
		WHERE id = ? AND status IN `+nonTerminalStatuses+` AND cancel_requested_at IS NOT NULL
		  AND (lease_token = '' OR lease_expires_at <= ?)`,
		now, now, runID, now).Error; err != nil {
		return nil, nil, fmt.Errorf("settle canceled workflow run: %w", err)
	}
	var claimed []runPO
	if err := db.Raw(`
		UPDATE workflow_runs
		SET status = 'running', lease_token = ?, lease_expires_at = ?, fencing_token = fencing_token + 1,
		    advances = advances + 1, updated_at = ?
		WHERE id = ? AND status IN `+nonTerminalStatuses+` AND cancel_requested_at IS NULL
		  AND (status = 'running' OR wake_at IS NULL OR wake_at <= ?)
		  AND (lease_token = '' OR lease_expires_at <= ?)
		RETURNING *`,
		token, until, now, runID, now, now).Scan(&claimed).Error; err != nil {
		return nil, nil, fmt.Errorf("claim workflow run: %w", err)
	}
	if len(claimed) != 1 {
		return nil, nil, nil
	}
	steps, err := s.steps(db, runID)
	if err != nil {
		return nil, nil, err
	}
	return &claimed[0], steps, nil
}

func (s *postgresStore) steps(db *gorm.DB, runID string) ([]stepPO, error) {
	var steps []stepPO
	if err := db.Raw(`SELECT * FROM workflow_run_steps WHERE run_id = ? ORDER BY created_at ASC, name ASC`, runID).
		Scan(&steps).Error; err != nil {
		return nil, fmt.Errorf("load workflow run steps: %w", err)
	}
	return steps, nil
}

// fenced runs body in one transaction after proving the lease still owns the run. The proof is an
// UPDATE of the run row, so it also serializes with resume, cancel, and a competing claim.
func (s *postgresStore) fenced(
	ctx context.Context, l lease, now, until time.Time,
	body func(ctx context.Context, tx *gorm.DB) error,
) error {
	canceled := false
	err := s.transact(ctx, func(ctx context.Context) error {
		tx := s.handle(ctx)
		owned := tx.Exec(`
			UPDATE workflow_runs SET updated_at = ?, lease_expires_at = ?
			WHERE id = ? AND lease_token = ? AND fencing_token = ? AND status = 'running' AND cancel_requested_at IS NULL`,
			now, until, l.runID, l.token, l.fencing)
		if owned.Error != nil {
			return fmt.Errorf("check workflow run lease: %w", owned.Error)
		}
		if owned.RowsAffected == 1 {
			if body == nil {
				return nil
			}
			return body(ctx, tx)
		}
		settled := tx.Exec(`
			UPDATE workflow_runs
			SET status = 'canceled', lease_token = '', lease_expires_at = NULL, wake_at = NULL, finished_at = ?, updated_at = ?
			WHERE id = ? AND lease_token = ? AND fencing_token = ? AND status = 'running' AND cancel_requested_at IS NOT NULL`,
			now, now, l.runID, l.token, l.fencing)
		if settled.Error != nil {
			return fmt.Errorf("settle canceled workflow run: %w", settled.Error)
		}
		if settled.RowsAffected == 1 {
			canceled = true
			return nil
		}
		return ErrLeaseLost
	})
	if err == nil && canceled {
		return errRunCanceled
	}
	return err
}

func (s *postgresStore) heartbeat(ctx context.Context, l lease, now, until time.Time) (bool, error) {
	var rows []runPO
	if err := s.handle(ctx).Raw(`
		UPDATE workflow_runs SET lease_expires_at = ?, updated_at = ?
		WHERE id = ? AND lease_token = ? AND fencing_token = ? AND status = 'running'
		RETURNING cancel_requested_at`,
		until, now, l.runID, l.token, l.fencing).Scan(&rows).Error; err != nil {
		return false, fmt.Errorf("renew workflow run lease: %w", err)
	}
	if len(rows) != 1 {
		return false, ErrLeaseLost
	}
	return rows[0].CancelRequestedAt != nil, nil
}

func upsertStep(tx *gorm.DB, step *stepPO) error {
	result := tx.Exec(`
		INSERT INTO workflow_run_steps (id, run_id, name, kind, status, attempts, result, error_message, wake_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (run_id, name) DO UPDATE
		SET status = EXCLUDED.status, attempts = EXCLUDED.attempts, result = EXCLUDED.result,
		    error_message = EXCLUDED.error_message, wake_at = EXCLUDED.wake_at, updated_at = EXCLUDED.updated_at
		WHERE workflow_run_steps.kind = EXCLUDED.kind AND workflow_run_steps.status = 'pending'`,
		step.ID, step.RunID, step.Name, step.Kind, step.Status, step.Attempts, step.Result,
		step.ErrorMessage, step.WakeAt, step.CreatedAt, step.UpdatedAt)
	if result.Error != nil {
		return fmt.Errorf("save workflow run step: %w", result.Error)
	}
	if result.RowsAffected != 1 {
		return fmt.Errorf("workflow run step %q is already settled", step.Name)
	}
	return nil
}

func (s *postgresStore) saveStep(ctx context.Context, l lease, step *stepPO, now, until time.Time) error {
	return s.fenced(ctx, l, now, until, func(_ context.Context, tx *gorm.DB) error {
		return upsertStep(tx, step)
	})
}

func (s *postgresStore) suspend(ctx context.Context, l lease, sus suspension) (bool, *stepPO, error) {
	suspended := true
	var token *stepPO
	err := s.fenced(ctx, l, sus.now, sus.now, func(ctx context.Context, tx *gorm.DB) error {
		if sus.pendingTokenID != "" {
			var rows []stepPO
			if err := tx.Raw(`SELECT * FROM workflow_run_steps WHERE id = ?`, sus.pendingTokenID).Scan(&rows).Error; err != nil {
				return fmt.Errorf("load workflow token: %w", err)
			}
			if len(rows) != 1 {
				return errors.New("workflow token disappeared")
			}
			if rows[0].Status != stepPending {
				suspended, token = false, &rows[0]
				return nil
			}
		}
		if sus.step != nil {
			if err := upsertStep(tx, sus.step); err != nil {
				return err
			}
		}
		released := tx.Exec(`
			UPDATE workflow_runs SET status = ?, wake_at = ?, lease_token = '', lease_expires_at = NULL, updated_at = ?
			WHERE id = ? AND lease_token = ? AND fencing_token = ?`,
			string(sus.status), sus.wakeAt, sus.now, l.runID, l.token, l.fencing)
		if released.Error != nil {
			return fmt.Errorf("suspend workflow run: %w", released.Error)
		}
		if released.RowsAffected != 1 {
			return ErrLeaseLost
		}
		if !sus.enqueue {
			return nil
		}
		return s.waker.wake(ctx, sus.queue, l.runID, sus.wakeAt.Sub(sus.now))
	})
	if err != nil {
		return false, nil, err
	}
	return suspended, token, nil
}

func (s *postgresStore) finish(ctx context.Context, l lease, c completion) error {
	return s.fenced(ctx, l, c.now, c.now, func(_ context.Context, tx *gorm.DB) error {
		var output jsonDocument
		if c.output != nil {
			output = jsonDocument(c.output)
		}
		finished := tx.Exec(`
			UPDATE workflow_runs
			SET status = ?, output = ?, failed_step = ?, error_message = ?, wake_at = NULL,
			    lease_token = '', lease_expires_at = NULL, finished_at = ?, updated_at = ?
			WHERE id = ? AND lease_token = ? AND fencing_token = ?`,
			string(c.status), output, c.failedStep, c.errorMessage, c.now, c.now, l.runID, l.token, l.fencing)
		if finished.Error != nil {
			return fmt.Errorf("finish workflow run: %w", finished.Error)
		}
		if finished.RowsAffected != 1 {
			return ErrLeaseLost
		}
		return nil
	})
}

func (s *postgresStore) timeOutWait(ctx context.Context, l lease, stepID string, now, until time.Time) (*stepPO, error) {
	var current *stepPO
	err := s.fenced(ctx, l, now, until, func(_ context.Context, tx *gorm.DB) error {
		if err := tx.Exec(`UPDATE workflow_run_steps SET status = 'timed_out', updated_at = ? WHERE id = ? AND status = 'pending'`,
			now, stepID).Error; err != nil {
			return fmt.Errorf("time out workflow token: %w", err)
		}
		var rows []stepPO
		if err := tx.Raw(`SELECT * FROM workflow_run_steps WHERE id = ?`, stepID).Scan(&rows).Error; err != nil {
			return fmt.Errorf("load workflow token: %w", err)
		}
		if len(rows) != 1 {
			return errors.New("workflow token disappeared")
		}
		current = &rows[0]
		return nil
	})
	return current, err
}

func (s *postgresStore) resume(ctx context.Context, tokenID string, value []byte, now time.Time) (ResumeResult, error) {
	if !validID(tokenID) {
		return ResumeNotFound, nil
	}
	result := ResumeNotFound
	err := s.transact(ctx, func(ctx context.Context) error {
		tx := s.handle(ctx)
		var tokens []stepPO
		if err := tx.Raw(`SELECT id, run_id FROM workflow_run_steps WHERE id = ? AND kind = 'wait'`, tokenID).
			Scan(&tokens).Error; err != nil {
			return fmt.Errorf("load workflow token: %w", err)
		}
		if len(tokens) != 1 {
			return nil
		}
		result = ResumeClosed
		// The run row is locked before the token changes, in the same order a suspending advance
		// uses, so a resume and a suspension of the same run never interleave.
		var runs []runPO
		if err := tx.Raw(`SELECT id, queue, status FROM workflow_runs WHERE id = ? FOR UPDATE`, tokens[0].RunID).
			Scan(&runs).Error; err != nil {
			return fmt.Errorf("lock workflow run: %w", err)
		}
		if len(runs) != 1 || runs[0].Status.Terminal() {
			return nil
		}
		delivered := tx.Exec(`
			UPDATE workflow_run_steps SET status = 'completed', result = ?, updated_at = ?
			WHERE id = ? AND status = 'pending'`,
			jsonDocument(value), now, tokenID)
		if delivered.Error != nil {
			return fmt.Errorf("deliver workflow token: %w", delivered.Error)
		}
		if delivered.RowsAffected != 1 {
			return nil
		}
		result = ResumeDelivered
		if runs[0].Status != StatusWaiting {
			// The run has not reached the wait yet, or is being advanced; it reads the value there.
			return nil
		}
		if err := tx.Exec(`UPDATE workflow_runs SET wake_at = ?, updated_at = ? WHERE id = ?`, now, now, runs[0].ID).Error; err != nil {
			return fmt.Errorf("wake workflow run: %w", err)
		}
		return s.waker.wake(ctx, runs[0].Queue, runs[0].ID, 0)
	})
	if err != nil {
		return ResumeNotFound, err
	}
	return result, nil
}

func (s *postgresStore) cancel(ctx context.Context, runID string, now time.Time) error {
	if !validID(runID) {
		return ErrRunNotFound
	}
	db := s.handle(ctx)
	const idle = `(lease_token = '' OR lease_expires_at <= ?)`
	result := db.Exec(`
		UPDATE workflow_runs
		SET cancel_requested_at = COALESCE(cancel_requested_at, ?),
		    status = CASE WHEN `+idle+` THEN 'canceled' ELSE status END,
		    finished_at = CASE WHEN `+idle+` THEN ? ELSE finished_at END,
		    wake_at = CASE WHEN `+idle+` THEN NULL ELSE wake_at END,
		    lease_expires_at = CASE WHEN `+idle+` THEN NULL ELSE lease_expires_at END,
		    lease_token = CASE WHEN `+idle+` THEN '' ELSE lease_token END,
		    updated_at = ?
		WHERE id = ? AND status IN `+nonTerminalStatuses,
		now, now, now, now, now, now, now, now, runID)
	if result.Error != nil {
		return fmt.Errorf("cancel workflow run: %w", result.Error)
	}
	if result.RowsAffected == 1 {
		return nil
	}
	var count int64
	if err := db.Raw(`SELECT count(*) FROM workflow_runs WHERE id = ?`, runID).Scan(&count).Error; err != nil {
		return fmt.Errorf("find workflow run: %w", err)
	}
	if count == 0 {
		return ErrRunNotFound
	}
	return ErrRunFinished
}

func (s *postgresStore) retry(ctx context.Context, runID string, now time.Time) error {
	if !validID(runID) {
		return ErrRunNotFound
	}
	return s.transact(ctx, func(ctx context.Context) error {
		tx := s.handle(ctx)
		var runs []runPO
		if err := tx.Raw(`SELECT id, queue, status, failed_step FROM workflow_runs WHERE id = ? FOR UPDATE`, runID).
			Scan(&runs).Error; err != nil {
			return fmt.Errorf("lock workflow run: %w", err)
		}
		if len(runs) != 1 {
			return ErrRunNotFound
		}
		if runs[0].Status != StatusFailed {
			return ErrRunNotRetryable
		}
		if runs[0].FailedStep != "" {
			if err := tx.Exec(`DELETE FROM workflow_run_steps WHERE run_id = ? AND name = ? AND status = 'failed'`,
				runID, runs[0].FailedStep).Error; err != nil {
				return fmt.Errorf("clear failed workflow step: %w", err)
			}
		}
		if err := tx.Exec(`
			UPDATE workflow_runs
			SET status = 'pending', wake_at = ?, failed_step = '', error_message = '', finished_at = NULL,
			    cancel_requested_at = NULL, lease_token = '', lease_expires_at = NULL, updated_at = ?
			WHERE id = ?`, now, now, runID).Error; err != nil {
			return fmt.Errorf("retry workflow run: %w", err)
		}
		return s.waker.wake(ctx, runs[0].Queue, runID, 0)
	})
}

func (s *postgresStore) recoverLost(ctx context.Context, now, staleBefore time.Time, limit int) (int, error) {
	recovered := 0
	err := s.transact(ctx, func(ctx context.Context) error {
		tx := s.handle(ctx)
		var runs []runPO
		if err := tx.Raw(`
			SELECT id, queue FROM workflow_runs
			WHERE (status IN ('pending','sleeping','waiting') AND wake_at <= ? AND (lease_token = '' OR lease_expires_at <= ?))
			   OR (status = 'running' AND lease_expires_at <= ?)
			ORDER BY updated_at ASC, id ASC
			LIMIT ?
			FOR UPDATE SKIP LOCKED`, staleBefore, staleBefore, staleBefore, limit).Scan(&runs).Error; err != nil {
			return fmt.Errorf("find lost workflow runs: %w", err)
		}
		for _, run := range runs {
			if err := tx.Exec(`
				UPDATE workflow_runs
				SET status = 'pending', wake_at = ?, lease_token = '', lease_expires_at = NULL, updated_at = ?
				WHERE id = ?`, now, now, run.ID).Error; err != nil {
				return fmt.Errorf("recover workflow run: %w", err)
			}
			if err := s.waker.wake(ctx, run.Queue, run.ID, 0); err != nil {
				return err
			}
		}
		recovered = len(runs)
		return nil
	})
	if err != nil {
		return 0, err
	}
	return recovered, nil
}

func (s *postgresStore) prune(ctx context.Context, before time.Time, batch int) (int64, error) {
	result := s.handle(ctx).Exec(`
		DELETE FROM workflow_runs
		WHERE id IN (
			SELECT id FROM workflow_runs
			WHERE finished_at IS NOT NULL AND finished_at < ? AND status IN ('completed','failed','canceled')
			ORDER BY finished_at ASC, id ASC
			LIMIT ?
			FOR UPDATE SKIP LOCKED
		)`, before, batch)
	return result.RowsAffected, result.Error
}

func (s *postgresStore) get(ctx context.Context, runID string) (*runPO, []stepPO, error) {
	if !validID(runID) {
		return nil, nil, ErrRunNotFound
	}
	db := s.handle(ctx)
	var runs []runPO
	if err := db.Raw(`SELECT * FROM workflow_runs WHERE id = ?`, runID).Scan(&runs).Error; err != nil {
		return nil, nil, fmt.Errorf("load workflow run: %w", err)
	}
	if len(runs) != 1 {
		return nil, nil, ErrRunNotFound
	}
	steps, err := s.steps(db, runID)
	if err != nil {
		return nil, nil, err
	}
	return &runs[0], steps, nil
}

func (s *postgresStore) list(ctx context.Context, filter ListFilter) ([]runPO, error) {
	query := `SELECT ` + runSummaryColumns + ` FROM workflow_runs WHERE TRUE`
	var args []any
	if filter.Workflow != "" {
		query += ` AND workflow = ?`
		args = append(args, filter.Workflow)
	}
	if filter.Status != "" {
		query += ` AND status = ?`
		args = append(args, string(filter.Status))
	}
	query += ` ORDER BY created_at DESC, id DESC LIMIT ?`
	args = append(args, filter.Limit)
	var runs []runPO
	if err := s.handle(ctx).Raw(query, args...).Scan(&runs).Error; err != nil {
		return nil, fmt.Errorf("list workflow runs: %w", err)
	}
	return runs, nil
}
