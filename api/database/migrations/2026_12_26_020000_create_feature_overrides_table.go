package migrations

import (
	"gorm.io/gorm"

	"github.com/fastagi/fastbuild/api/internal/infra/migration"
)

func init() {
	register("2026_12_26_020000_create_feature_overrides_table", &createFeatureOverridesTable{
		BaseMigration: migration.BaseMigration{UseTransaction: true},
	})
}

type createFeatureOverridesTable struct {
	migration.BaseMigration
}

// Up creates stored feature flag overrides after the user and organization ownership tables.
// Default rules stay in code, so this table holds only explicit app, organization, and user
// overrides.
func (m *createFeatureOverridesTable) Up(db *gorm.DB) error {
	return execStatements(db,
		`CREATE TABLE feature_overrides (
		    id bigserial NOT NULL,
		    flag varchar(96) NOT NULL,
		    scope_type varchar(24) NOT NULL,
		    scope_id bigint NOT NULL,
		    organization_id bigint,
		    user_id bigint,
		    enabled boolean NOT NULL,
		    version bigint NOT NULL,
		    updated_by bigint,
		    created_at timestamptz NOT NULL,
		    updated_at timestamptz NOT NULL,
		    CONSTRAINT feature_overrides_pkey PRIMARY KEY (id),
		    CONSTRAINT feature_overrides_flag_check CHECK (length(flag) BETWEEN 1 AND 96),
		    CONSTRAINT feature_overrides_scope_type_check CHECK (scope_type IN ('app', 'organization', 'user')),
		    CONSTRAINT feature_overrides_scope_owner_check CHECK (
		        (scope_type = 'app' AND scope_id = 0 AND organization_id IS NULL AND user_id IS NULL)
		        OR (scope_type = 'organization' AND organization_id IS NOT NULL AND scope_id = organization_id AND user_id IS NULL)
		        OR (scope_type = 'user' AND user_id IS NOT NULL AND scope_id = user_id AND organization_id IS NULL)
		    ),
		    CONSTRAINT feature_overrides_version_check CHECK (version > 0),
		    CONSTRAINT fk_feature_overrides_organization FOREIGN KEY (organization_id)
		        REFERENCES organizations (id) ON DELETE CASCADE,
		    CONSTRAINT fk_feature_overrides_user FOREIGN KEY (user_id)
		        REFERENCES users (id) ON DELETE CASCADE
		)`,
		`CREATE UNIQUE INDEX idx_feature_overrides_flag_scope ON feature_overrides (flag, scope_type, scope_id)`,
		`CREATE INDEX idx_feature_overrides_scope ON feature_overrides (scope_type, scope_id)`,
		`CREATE INDEX idx_feature_overrides_organization ON feature_overrides (organization_id) WHERE organization_id IS NOT NULL`,
		`CREATE INDEX idx_feature_overrides_user ON feature_overrides (user_id) WHERE user_id IS NOT NULL`,
	)
}

// Down removes every stored override; flags then resolve from their code-defined rules.
func (m *createFeatureOverridesTable) Down(db *gorm.DB) error {
	return execStatements(db, `DROP TABLE IF EXISTS feature_overrides`)
}
