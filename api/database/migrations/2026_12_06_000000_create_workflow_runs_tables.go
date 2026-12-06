package migrations

import (
	"gorm.io/gorm"

	"github.com/fastagi/fastbuild/api/internal/infra/migration"
)

const workflowRunsMigration = "2026_12_06_000000_create_workflow_runs_tables"

func init() {
	register(workflowRunsMigration, &createWorkflowRunsTables{
		BaseMigration: migration.BaseMigration{UseTransaction: true},
	})
}

type createWorkflowRunsTables struct {
	migration.BaseMigration
}

// Up creates the durable workflow run ledger and its step checkpoints.
func (m *createWorkflowRunsTables) Up(db *gorm.DB) error {
	return execStatements(db,
		`CREATE TABLE workflow_runs (
		    id uuid NOT NULL,
		    workflow varchar(128) NOT NULL,
		    queue varchar(128) NOT NULL,
		    idempotency_key varchar(128),
		    status varchar(20) NOT NULL,
		    input jsonb NOT NULL,
		    output jsonb,
		    failed_step varchar(128) DEFAULT ''::varchar NOT NULL,
		    error_message varchar(2000) DEFAULT ''::varchar NOT NULL,
		    wake_at timestamptz,
		    lease_token varchar(64) DEFAULT ''::varchar NOT NULL,
		    lease_expires_at timestamptz,
		    fencing_token bigint DEFAULT 0 NOT NULL,
		    advances bigint DEFAULT 0 NOT NULL,
		    cancel_requested_at timestamptz,
		    created_at timestamptz NOT NULL,
		    updated_at timestamptz NOT NULL,
		    finished_at timestamptz,
		    CONSTRAINT workflow_runs_status_check CHECK ((status IN ('pending', 'running', 'sleeping', 'waiting', 'completed', 'failed', 'canceled'))),
		    CONSTRAINT workflow_runs_pkey PRIMARY KEY (id)
		)`,
		`CREATE UNIQUE INDEX idx_workflow_runs_workflow_idempotency ON workflow_runs (workflow, idempotency_key) WHERE (idempotency_key IS NOT NULL)`,
		`CREATE INDEX idx_workflow_runs_wake ON workflow_runs (status, wake_at)`,
		`CREATE INDEX idx_workflow_runs_finished ON workflow_runs (finished_at) WHERE (finished_at IS NOT NULL)`,
		`CREATE INDEX idx_workflow_runs_created ON workflow_runs (created_at)`,
		`CREATE TABLE workflow_run_steps (
		    id uuid NOT NULL,
		    run_id uuid NOT NULL,
		    name varchar(128) NOT NULL,
		    kind varchar(10) NOT NULL,
		    status varchar(20) NOT NULL,
		    attempts bigint DEFAULT 0 NOT NULL,
		    result jsonb,
		    error_message varchar(2000) DEFAULT ''::varchar NOT NULL,
		    wake_at timestamptz,
		    created_at timestamptz NOT NULL,
		    updated_at timestamptz NOT NULL,
		    CONSTRAINT workflow_run_steps_kind_check CHECK ((kind IN ('step', 'sleep', 'wait'))),
		    CONSTRAINT workflow_run_steps_status_check CHECK ((status IN ('pending', 'completed', 'failed', 'timed_out'))),
		    CONSTRAINT workflow_run_steps_pkey PRIMARY KEY (id)
		)`,
		`CREATE UNIQUE INDEX idx_workflow_run_steps_run_name ON workflow_run_steps (run_id, name)`,
		`ALTER TABLE workflow_run_steps ADD CONSTRAINT fk_workflow_run_steps_run FOREIGN KEY (run_id) REFERENCES workflow_runs(id) ON DELETE CASCADE`,
	)
}

// Down drops the durable workflow run tables.
func (m *createWorkflowRunsTables) Down(db *gorm.DB) error {
	return execStatements(db,
		`DROP TABLE IF EXISTS workflow_run_steps CASCADE`,
		`DROP TABLE IF EXISTS workflow_runs CASCADE`,
	)
}
