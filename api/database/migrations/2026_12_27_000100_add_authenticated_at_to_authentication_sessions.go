package migrations

import (
	"gorm.io/gorm"

	"github.com/fastagi/fastbuild/api/internal/infra/migration"
)

func init() {
	register("2026_12_27_000100_add_authenticated_at_to_authentication_sessions", &addSessionAuthenticatedAt{
		BaseMigration: migration.BaseMigration{UseTransaction: true},
	})
}

type addSessionAuthenticatedAt struct {
	migration.BaseMigration
}

// Up records when the holder of a session last signed in. The column is nullable without a
// default, so adding it does not rewrite the table. Sessions that exist already keep NULL and
// count as not recently signed in: their holders sign in again before an irreversible action.
func (m *addSessionAuthenticatedAt) Up(db *gorm.DB) error {
	return execStatements(db, `ALTER TABLE authentication_sessions ADD COLUMN authenticated_at timestamptz`)
}

// Down drops the column.
func (m *addSessionAuthenticatedAt) Down(db *gorm.DB) error {
	return execStatements(db, `ALTER TABLE authentication_sessions DROP COLUMN IF EXISTS authenticated_at`)
}
