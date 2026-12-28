package migrations

import (
	"gorm.io/gorm"

	"github.com/fastagi/fastbuild/api/internal/infra/migration"
)

func init() {
	register("2026_12_27_050000_add_device_to_authentication_sessions", &addSessionDevice{
		BaseMigration: migration.BaseMigration{UseTransaction: true},
	})
}

type addSessionDevice struct {
	migration.BaseMigration
}

// Up lets a session name the kind of device it was signed in from, such as "Chrome · macOS". The
// value is one of a few code-owned labels, never the User-Agent itself or an address. It is
// nullable without a default, so adding it does not rewrite the table, and existing sessions stay
// unnamed.
func (m *addSessionDevice) Up(db *gorm.DB) error {
	return execStatements(db, `ALTER TABLE authentication_sessions ADD COLUMN device varchar(40)`)
}

// Down drops the column.
func (m *addSessionDevice) Down(db *gorm.DB) error {
	return execStatements(db, `ALTER TABLE authentication_sessions DROP COLUMN IF EXISTS device`)
}
