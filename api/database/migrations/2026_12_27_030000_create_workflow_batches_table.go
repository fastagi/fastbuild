package migrations

import (
	"gorm.io/gorm"

	"github.com/fastagi/fastbuild/api/internal/infra/migration"
)

func init() {
	register("2026_12_27_030000_create_workflow_batches_table", &createWorkflowBatchesTable{
		BaseMigration: migration.BaseMigration{UseTransaction: true},
	})
}

type createWorkflowBatchesTable struct {
	migration.BaseMigration
}

// Up creates the job batch ledger and links tasks to it. Both task columns are nullable without a
// default, so adding them does not rewrite the table. The index build scans the table once and holds
// back enqueues for that long; the table is bounded by workflow:prune and no existing row matches
// the predicate.
func (m *createWorkflowBatchesTable) Up(db *gorm.DB) error {
	return execStatements(db,
		`CREATE TABLE workflow_batches (
		    id uuid NOT NULL,
		    name varchar(128) NOT NULL,
		    allow_failures boolean DEFAULT false NOT NULL,
		    total_jobs bigint DEFAULT 0 NOT NULL,
		    pending_jobs bigint DEFAULT 0 NOT NULL,
		    succeeded_jobs bigint DEFAULT 0 NOT NULL,
		    failed_jobs bigint DEFAULT 0 NOT NULL,
		    skipped_jobs bigint DEFAULT 0 NOT NULL,
		    completion_queue varchar(128) DEFAULT ''::varchar NOT NULL,
		    completion_payload jsonb,
		    completion_on varchar(20) NOT NULL,
		    canceled_at timestamptz,
		    finished_at timestamptz,
		    created_at timestamptz NOT NULL,
		    updated_at timestamptz NOT NULL,
		    CONSTRAINT workflow_batches_pending_check CHECK (pending_jobs >= 0),
		    CONSTRAINT workflow_batches_completion_on_check CHECK (completion_on IN ('success', 'always')),
		    CONSTRAINT workflow_batches_pkey PRIMARY KEY (id)
		)`,
		`CREATE INDEX idx_workflow_batches_finished ON workflow_batches (finished_at) WHERE (finished_at IS NOT NULL)`,
		`ALTER TABLE workflow_tasks ADD COLUMN batch_id uuid`,
		`ALTER TABLE workflow_tasks ADD COLUMN batch_settled_at timestamptz`,
		`CREATE INDEX idx_workflow_tasks_batch_open ON workflow_tasks (status, batch_id) WHERE (batch_id IS NOT NULL AND batch_settled_at IS NULL)`,
	)
}

// Down drops the batch ledger. Queued batch tasks stay queued as ordinary tasks, and completion jobs
// of unfinished batches are lost.
func (m *createWorkflowBatchesTable) Down(db *gorm.DB) error {
	return execStatements(db,
		`DROP INDEX IF EXISTS idx_workflow_tasks_batch_open`,
		`ALTER TABLE workflow_tasks DROP COLUMN IF EXISTS batch_settled_at`,
		`ALTER TABLE workflow_tasks DROP COLUMN IF EXISTS batch_id`,
		`DROP TABLE IF EXISTS workflow_batches`,
	)
}
