package migrations

import (
	"gorm.io/gorm"

	"github.com/fastagi/fastbuild/api/internal/infra/migration"
)

// LocksMigration names the shared lease-lock table migration.
const LocksMigration = "2026_12_26_000000_create_locks_table"

func init() {
	register(LocksMigration, &createLocksTable{
		BaseMigration: migration.BaseMigration{UseTransaction: true},
	})
}

type createLocksTable struct {
	migration.BaseMigration
}

// Up creates the lease-lock table and its fencing-token sequence.
//
// The table is logged on purpose: an UNLOGGED table is emptied after a crash, which would hand a
// lock to a second holder while the first still believes it owns the lease. One sequence feeds
// every lock, so a token keeps growing for a name even after its row was released and deleted.
func (m *createLocksTable) Up(db *gorm.DB) error {
	return execStatements(db,
		`CREATE SEQUENCE lock_fencing_tokens AS bigint`,
		`CREATE TABLE locks (
		    name text NOT NULL,
		    owner text NOT NULL,
		    token bigint NOT NULL,
		    expires_at timestamptz NOT NULL,
		    CONSTRAINT locks_name_check CHECK ((octet_length(name) BETWEEN 1 AND 200)),
		    CONSTRAINT locks_owner_check CHECK ((octet_length(owner) BETWEEN 1 AND 64)),
		    CONSTRAINT locks_pkey PRIMARY KEY (name)
		) WITH (fillfactor = 70)`,
		`CREATE INDEX idx_locks_expires_at ON locks (expires_at)`,
	)
}

// Down drops the lease-lock table and its sequence.
func (m *createLocksTable) Down(db *gorm.DB) error {
	return execStatements(db,
		`DROP TABLE IF EXISTS locks`,
		`DROP SEQUENCE IF EXISTS lock_fencing_tokens`,
	)
}
