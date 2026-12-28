package migrations

import (
	"gorm.io/gorm"

	"github.com/fastagi/fastbuild/api/internal/infra/migration"
)

func init() {
	register("2026_12_27_000000_add_user_email_verified_at", &addUserEmailVerifiedAt{
		BaseMigration: migration.BaseMigration{UseTransaction: true},
	})
}

type addUserEmailVerifiedAt struct {
	migration.BaseMigration
}

// Up records when an account's email address was proven to belong to its holder. The column is
// nullable without a default, so adding it does not rewrite the table. Only accounts that completed
// a password reset are marked: a stored single sign-on identity does not say whether the provider
// had verified the address, so it proves nothing here.
func (m *addUserEmailVerifiedAt) Up(db *gorm.DB) error {
	return execStatements(db,
		`ALTER TABLE users ADD COLUMN email_verified_at timestamptz`,
		`UPDATE users SET email_verified_at = statement_timestamp()
		  WHERE id IN (SELECT user_id FROM password_reset_tokens WHERE used_at IS NOT NULL)`,
	)
}

// Down drops the column.
func (m *addUserEmailVerifiedAt) Down(db *gorm.DB) error {
	return execStatements(db, `ALTER TABLE users DROP COLUMN IF EXISTS email_verified_at`)
}
