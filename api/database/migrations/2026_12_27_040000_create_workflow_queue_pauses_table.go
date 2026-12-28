package migrations

import (
	"gorm.io/gorm"

	"github.com/fastagi/fastbuild/api/internal/infra/migration"
)

func init() {
	register("2026_12_27_040000_create_workflow_queue_pauses_table", &createWorkflowQueuePausesTable{
		BaseMigration: migration.BaseMigration{UseTransaction: true},
	})
}

type createWorkflowQueuePausesTable struct {
	migration.BaseMigration
}

// Up creates the table of paused queues, one row per queue name.
func (m *createWorkflowQueuePausesTable) Up(db *gorm.DB) error {
	return execStatements(db,
		`CREATE TABLE workflow_queue_pauses (
		    queue varchar(128) NOT NULL,
		    paused_at timestamptz NOT NULL,
		    paused_until timestamptz,
		    CONSTRAINT workflow_queue_pauses_pkey PRIMARY KEY (queue)
		)`,
	)
}

// Down drops the table, which resumes every queue.
func (m *createWorkflowQueuePausesTable) Down(db *gorm.DB) error {
	return execStatements(db,
		`DROP TABLE IF EXISTS workflow_queue_pauses`,
	)
}
