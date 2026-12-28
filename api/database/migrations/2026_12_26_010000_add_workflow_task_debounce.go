package migrations

import (
	"gorm.io/gorm"

	"github.com/fastagi/fastbuild/api/internal/infra/migration"
)

func init() {
	register("2026_12_26_010000_add_workflow_task_debounce", &addWorkflowTaskDebounce{
		BaseMigration: migration.BaseMigration{UseTransaction: true},
	})
}

type addWorkflowTaskDebounce struct {
	migration.BaseMigration
}

// Up adds the debounce columns and the partial unique index that keeps one waiting task per queue
// and debounce key. Both columns are nullable without a default, so adding them does not rewrite
// the table. The index build scans the table once and holds back enqueues for that long; the table
// is bounded by workflow:prune and no existing row matches the predicate.
func (m *addWorkflowTaskDebounce) Up(db *gorm.DB) error {
	return execStatements(db,
		`ALTER TABLE workflow_tasks ADD COLUMN debounce_key varchar(128)`,
		`ALTER TABLE workflow_tasks ADD COLUMN debounce_started_at timestamptz`,
		`CREATE UNIQUE INDEX idx_workflow_tasks_queue_debounce ON workflow_tasks (queue, debounce_key) WHERE (debounce_key IS NOT NULL AND status = 'pending')`,
	)
}

// Down drops the debounce index and columns. Waiting debounced tasks stay queued as ordinary tasks.
func (m *addWorkflowTaskDebounce) Down(db *gorm.DB) error {
	return execStatements(db,
		`DROP INDEX IF EXISTS idx_workflow_tasks_queue_debounce`,
		`ALTER TABLE workflow_tasks DROP COLUMN IF EXISTS debounce_started_at`,
		`ALTER TABLE workflow_tasks DROP COLUMN IF EXISTS debounce_key`,
	)
}
