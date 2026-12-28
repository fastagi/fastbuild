package migrations

import (
	"gorm.io/gorm"

	"github.com/fastagi/fastbuild/api/internal/infra/migration"
)

func init() {
	register("2026_12_28_000000_create_passkey_tables", &createPasskeyTables{
		BaseMigration: migration.BaseMigration{UseTransaction: true},
	})
}

type createPasskeyTables struct {
	migration.BaseMigration
}

// Up creates the WebAuthn tables. A user handle is random and separate from the account's ID and
// address because authenticators store it and return it to anyone holding the device. A challenge
// row is one ceremony: it names its purpose and, except for sign-in, the account and session that
// started it.
func (m *createPasskeyTables) Up(db *gorm.DB) error {
	return execStatements(db,
		`CREATE TABLE passkey_user_handles (
		    user_id bigint PRIMARY KEY,
		    handle bytea NOT NULL,
		    created_at timestamptz NOT NULL
		)`,
		`CREATE UNIQUE INDEX idx_passkey_user_handles_handle ON passkey_user_handles (handle)`,

		`CREATE TABLE passkey_credentials (
		    id bigserial PRIMARY KEY,
		    user_id bigint NOT NULL,
		    credential_id bytea NOT NULL,
		    public_key bytea NOT NULL,
		    sign_count bigint NOT NULL DEFAULT 0,
		    transports varchar(120) NOT NULL DEFAULT ''::varchar,
		    aaguid varchar(36) NOT NULL DEFAULT ''::varchar,
		    backup_eligible boolean NOT NULL DEFAULT false,
		    backup_state boolean NOT NULL DEFAULT false,
		    name varchar(64) NOT NULL,
		    last_used_at timestamptz,
		    created_at timestamptz NOT NULL,
		    updated_at timestamptz NOT NULL
		)`,
		`CREATE UNIQUE INDEX idx_passkey_credentials_credential_id ON passkey_credentials (credential_id)`,
		`CREATE INDEX idx_passkey_credentials_user_id ON passkey_credentials (user_id)`,

		`CREATE TABLE passkey_challenges (
		    id varchar(32) PRIMARY KEY,
		    token_hash varchar(64) NOT NULL,
		    purpose varchar(16) NOT NULL,
		    user_id bigint,
		    session_id varchar(64),
		    session_data text NOT NULL,
		    expires_at timestamptz NOT NULL,
		    used_at timestamptz,
		    created_at timestamptz NOT NULL,
		    CONSTRAINT chk_passkey_challenges_binding CHECK (
		        (purpose = 'sign_in' AND user_id IS NULL AND session_id IS NULL)
		        OR (purpose IN ('register', 'confirm') AND user_id IS NOT NULL AND session_id IS NOT NULL)
		    )
		)`,
		`CREATE UNIQUE INDEX idx_passkey_challenges_token_hash ON passkey_challenges (token_hash)`,
		`CREATE INDEX idx_passkey_challenges_user_id ON passkey_challenges (user_id)`,
		`CREATE INDEX idx_passkey_challenges_expires_at ON passkey_challenges (expires_at)`,
	)
}

// Down drops the passkey tables. Every registered passkey is lost.
func (m *createPasskeyTables) Down(db *gorm.DB) error {
	return execStatements(db,
		`DROP TABLE IF EXISTS passkey_challenges`,
		`DROP TABLE IF EXISTS passkey_credentials`,
		`DROP TABLE IF EXISTS passkey_user_handles`,
	)
}
