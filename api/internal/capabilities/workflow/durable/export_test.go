package durable

import "gorm.io/gorm"

// MigrateForTest creates the run tables from the persistence structs. The frozen migration is
// the production path; internal/infra tests run the engine against it.
func MigrateForTest(db *gorm.DB) error {
	if err := db.AutoMigrate(&runPO{}, &stepPO{}); err != nil {
		return err
	}
	for _, statement := range []string{
		`CREATE UNIQUE INDEX idx_workflow_runs_workflow_idempotency ON workflow_runs (workflow, idempotency_key) WHERE idempotency_key IS NOT NULL`,
		`ALTER TABLE workflow_run_steps ADD CONSTRAINT fk_workflow_run_steps_run FOREIGN KEY (run_id) REFERENCES workflow_runs(id) ON DELETE CASCADE`,
	} {
		if err := db.Exec(statement).Error; err != nil {
			return err
		}
	}
	return nil
}
