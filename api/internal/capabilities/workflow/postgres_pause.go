package workflow

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// QueuePausePO marks one queue that workers must not claim from.
type QueuePausePO struct {
	Queue       string    `gorm:"size:128;primaryKey"`
	PausedAt    time.Time `gorm:"not null"`
	PausedUntil *time.Time
}

func (QueuePausePO) TableName() string { return "workflow_queue_pauses" }

var _ QueuePauser = (*PostgresDriver)(nil)

// The claim lock orders claims and pauses of one queue. A claim takes it shared before it reads the
// pause, so claims never wait for each other; a pause takes it exclusively. Both are
// transaction-scoped and work through a transaction-mode pooler.
const (
	claimLockShared    = `SELECT pg_advisory_xact_lock_shared(hashtextextended('fastbuild.workflow_queue:' || ?::text, 0))`
	claimLockExclusive = `SELECT pg_advisory_xact_lock(hashtextextended('fastbuild.workflow_queue:' || ?::text, 0))`
)

// PauseQueue stops every replica from claiming tasks of a queue. It waits for claims in flight, so
// no claim succeeds after it returned.
func (d *PostgresDriver) PauseQueue(ctx context.Context, queueName string, until time.Time) error {
	if err := d.ensureOpen(); err != nil {
		return err
	}
	queue, err := pauseQueueName(queueName)
	if err != nil {
		return err
	}
	now := d.now()
	end, err := pauseEnd(until, now)
	if err != nil {
		return err
	}
	return d.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(claimLockExclusive, queue).Error; err != nil {
			return fmt.Errorf("lock workflow queue: %w", err)
		}
		// Pausing again keeps the start of a pause that is still active.
		if err := tx.Exec(`
			INSERT INTO workflow_queue_pauses AS pause (queue, paused_at, paused_until)
			VALUES (?, ?, ?)
			ON CONFLICT (queue) DO UPDATE SET
				paused_at = CASE
					WHEN pause.paused_until IS NULL OR pause.paused_until > EXCLUDED.paused_at THEN pause.paused_at
					ELSE EXCLUDED.paused_at
				END,
				paused_until = EXCLUDED.paused_until`, queue, now, end).Error; err != nil {
			return fmt.Errorf("pause workflow queue: %w", err)
		}
		return nil
	})
}

// ResumeQueue lets every replica claim tasks of a queue again.
func (d *PostgresDriver) ResumeQueue(ctx context.Context, queueName string) (bool, error) {
	if err := d.ensureOpen(); err != nil {
		return false, err
	}
	queue, err := pauseQueueName(queueName)
	if err != nil {
		return false, err
	}
	var removed []QueuePausePO
	if err := d.db.WithContext(ctx).Clauses(clause.Returning{}).
		Where("queue = ?", queue).Delete(&removed).Error; err != nil {
		return false, fmt.Errorf("resume workflow queue: %w", err)
	}
	return len(removed) == 1 && removed[0].pause().activeAt(d.now()), nil
}

// PausedQueues lists the queues that are paused now. A pause whose end has passed is not listed.
func (d *PostgresDriver) PausedQueues(ctx context.Context) ([]QueuePause, error) {
	var rows []QueuePausePO
	if err := d.db.WithContext(ctx).Where("paused_until IS NULL OR paused_until > ?", d.now()).
		Order("queue ASC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list paused workflow queues: %w", err)
	}
	pauses := make([]QueuePause, len(rows))
	for index, row := range rows {
		pauses[index] = row.pause()
	}
	return pauses, nil
}

func (p QueuePausePO) pause() QueuePause {
	return QueuePause{Queue: p.Queue, PausedAt: p.PausedAt, Until: p.PausedUntil}
}
