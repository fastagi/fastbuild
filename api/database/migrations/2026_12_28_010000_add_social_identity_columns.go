package migrations

import (
	"gorm.io/gorm"

	"github.com/fastagi/fastbuild/api/internal/infra/migration"
)

func init() {
	register("2026_12_28_010000_add_social_identity_columns", &addSocialIdentityColumns{
		BaseMigration: migration.BaseMigration{UseTransaction: true},
	})
}

type addSocialIdentityColumns struct {
	migration.BaseMigration
}

// Up binds sign-in states to a browser and a purpose, records how each identity was linked, and
// records which accounts hold a password nobody knows.
//
// States started before the migration carry an empty browser hash, which matches no request, so
// those sign-ins start again. For existing rows the exact history is unknown and the safer reading
// is taken: an identity counts as address-proven only on an account whose address is proven, and a
// password counts as unusable on every account with a linked identity that never finished a reset.
func (m *addSocialIdentityColumns) Up(db *gorm.DB) error {
	return execStatements(db,
		`ALTER TABLE sso_oidc_states
		    ADD COLUMN purpose varchar(16) NOT NULL DEFAULT 'sign_in'::varchar,
		    ADD COLUMN browser_token_hash varchar(64) NOT NULL DEFAULT ''::varchar,
		    ADD COLUMN user_id bigint,
		    ADD COLUMN session_id varchar(64),
		    ADD CONSTRAINT chk_sso_oidc_states_binding CHECK (
		        (purpose = 'sign_in' AND user_id IS NULL AND session_id IS NULL)
		        OR (purpose = 'connect' AND user_id IS NOT NULL AND session_id IS NOT NULL)
		    )`,
		`CREATE INDEX idx_sso_oidc_states_user_id ON sso_oidc_states (user_id)`,

		`ALTER TABLE user_identities
		    ADD COLUMN link_origin varchar(16) NOT NULL DEFAULT 'unproven'::varchar,
		    ADD COLUMN label varchar(100) NOT NULL DEFAULT ''::varchar,
		    ADD COLUMN last_used_at timestamptz,
		    ADD CONSTRAINT chk_user_identities_link_origin CHECK (
		        link_origin IN ('verified_email', 'unproven', 'connected')
		    )`,
		`UPDATE user_identities SET link_origin = 'verified_email'
		    FROM users
		    WHERE users.id = user_identities.user_id AND users.email_verified_at IS NOT NULL`,

		`ALTER TABLE users ADD COLUMN password_unusable boolean NOT NULL DEFAULT false`,
		`UPDATE users SET password_unusable = true
		    WHERE EXISTS (SELECT 1 FROM user_identities WHERE user_identities.user_id = users.id)
		    AND NOT EXISTS (
		        SELECT 1 FROM password_reset_tokens
		        WHERE password_reset_tokens.user_id = users.id AND password_reset_tokens.used_at IS NOT NULL
		    )`,
	)
}

// Down drops the columns. Pending connect states are removed because the older code would accept
// them as sign-in states.
func (m *addSocialIdentityColumns) Down(db *gorm.DB) error {
	return execStatements(db,
		`ALTER TABLE users DROP COLUMN password_unusable`,
		`ALTER TABLE user_identities
		    DROP CONSTRAINT chk_user_identities_link_origin,
		    DROP COLUMN last_used_at,
		    DROP COLUMN label,
		    DROP COLUMN link_origin`,
		`DELETE FROM sso_oidc_states`,
		`DROP INDEX idx_sso_oidc_states_user_id`,
		`ALTER TABLE sso_oidc_states
		    DROP CONSTRAINT chk_sso_oidc_states_binding,
		    DROP COLUMN session_id,
		    DROP COLUMN user_id,
		    DROP COLUMN browser_token_hash,
		    DROP COLUMN purpose`,
	)
}
