package starter

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/internal/infra/config"
)

func TestDefaultManifestsRegisterDefaultAssets(t *testing.T) {
	registry := NewRegistry()

	manifests := DefaultManifests(nil)
	require.Len(t, manifests, 3)
	assert.Equal(t, "audit", manifests[0].Name())
	assert.Equal(t, "apikey", manifests[1].Name())
	assert.Equal(t, "user", manifests[2].Name())

	for _, manifest := range manifests {
		require.NoError(t, registry.ApplyManifest(manifest))
	}

	migrations := registry.Migrations()
	assert.Len(t, migrations, 18)
	assert.Contains(t, migrations, "2026_04_26_000000_create_audit_logs_table")
	assert.Contains(t, migrations, "2026_04_27_000002_add_business_fields_to_audit_logs")
	retentionMigration, exists := migrations["2026_07_25_000000_add_audit_retention_index"]
	require.True(t, exists)
	assert.False(t, retentionMigration.WithinTransaction())
	assert.Contains(t, migrations, "2025_06_18_000000_create_users_table")
	assert.Contains(t, migrations, "2025_06_18_000001_seed_default_users")
	assert.Contains(t, migrations, "2026_04_27_000000_create_password_reset_tokens_table")
	assert.Contains(t, migrations, "2026_04_27_000001_add_unique_index_to_users_username")
	assert.Contains(t, migrations, "2026_04_27_000003_create_authentication_sessions_table")
	assert.Contains(t, migrations, "2026_10_04_000000_add_audience_to_authentication_sessions")
	assert.Contains(t, migrations, "2026_11_24_000000_add_native_refresh_to_authentication_sessions")
	assert.Contains(t, migrations, "2026_11_24_010000_add_mfa_and_sso_tables")
	assert.Contains(t, migrations, "2026_12_28_000000_create_passkey_tables")
	assert.Contains(t, migrations, "2026_12_28_010000_add_social_identity_columns")
	assert.Contains(t, migrations, "2026_04_06_000000_create_api_keys_table")

	seeders := registry.Seeders()
	require.Len(t, seeders, 1)
	assert.Equal(t, "users", seeders[0].Name())
}

func TestConfiguredManifestsEnableOrganizationAdditively(t *testing.T) {
	cfg := &config.Config{Starters: config.StarterConfig{Optional: []string{"organization"}}}

	manifests, err := ConfiguredManifests(cfg, nil)
	require.NoError(t, err)
	require.Len(t, manifests, 4)
	assert.Equal(t, "audit", manifests[0].Name())
	assert.Equal(t, "apikey", manifests[1].Name())
	assert.Equal(t, "user", manifests[2].Name())
	assert.Equal(t, "organization", manifests[3].Name())

	migrations, err := ConfiguredMigrations(cfg)
	require.NoError(t, err)
	assert.Len(t, migrations, 27)
	assert.Contains(t, migrations, "2026_10_11_000000_create_rate_limit_buckets_table", "core migrations are selection independent")
	organizationMigration, exists := migrations["2026_07_14_000000_create_organizations_tables"]
	require.True(t, exists)
	assert.True(t, organizationMigration.WithinTransaction())
	invitationMigration, exists := migrations["2026_07_15_000000_create_organization_invitations_table"]
	require.True(t, exists)
	assert.True(t, invitationMigration.WithinTransaction())
}

func TestConfiguredManifestsEnablePermissionAfterOrganization(t *testing.T) {
	cfg := &config.Config{Starters: config.StarterConfig{Optional: []string{"permission", "organization"}}}

	manifests, err := ConfiguredManifests(cfg, nil)
	require.NoError(t, err)
	require.Len(t, manifests, 5)
	assert.Equal(t, "organization", manifests[3].Name())
	assert.Equal(t, "permission", manifests[4].Name())

	migrations, err := ConfiguredMigrations(cfg)
	require.NoError(t, err)
	assert.Len(t, migrations, 28)
	permissionMigration, exists := migrations["2026_07_15_010000_create_permission_tables"]
	require.True(t, exists)
	assert.True(t, permissionMigration.WithinTransaction())
}

func TestConfiguredManifestsRequireOrganizationForPermission(t *testing.T) {
	cfg := &config.Config{Starters: config.StarterConfig{Optional: []string{"permission"}}}

	_, err := ConfiguredManifests(cfg, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `optional starter "permission" requires "organization"`)
}

func TestConfiguredManifestsRejectUnknownOptionalStarter(t *testing.T) {
	cfg := &config.Config{Starters: config.StarterConfig{Optional: []string{"billing"}}}

	_, err := ConfiguredManifests(cfg, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown optional starter")
}

func TestConfiguredManifestsEnableNotificationWithoutOrganization(t *testing.T) {
	cfg := &config.Config{Starters: config.StarterConfig{Optional: []string{"notification"}}}

	manifests, err := ConfiguredManifests(cfg, nil)
	require.NoError(t, err)
	require.Len(t, manifests, 4)
	assert.Equal(t, "notification", manifests[3].Name())

	migrations, err := ConfiguredMigrations(cfg)
	require.NoError(t, err)
	assert.Len(t, migrations, 27)
	notificationMigration, exists := migrations["2026_07_15_020000_create_notification_tables"]
	require.True(t, exists)
	assert.True(t, notificationMigration.WithinTransaction())
}

func TestConfiguredManifestsEnableAssetWithoutOrganization(t *testing.T) {
	cfg := &config.Config{Starters: config.StarterConfig{Optional: []string{"asset"}}}

	manifests, err := ConfiguredManifests(cfg, nil)
	require.NoError(t, err)
	require.Len(t, manifests, 4)
	assert.Equal(t, "asset", manifests[3].Name())

	migrations, err := ConfiguredMigrations(cfg)
	require.NoError(t, err)
	assert.Len(t, migrations, 26)
	assetMigration, exists := migrations["2026_07_15_030000_create_assets_table"]
	require.True(t, exists)
	assert.True(t, assetMigration.WithinTransaction())
}

func TestConfiguredManifestsEnableSettingAfterOrganization(t *testing.T) {
	cfg := &config.Config{Starters: config.StarterConfig{Optional: []string{"setting", "organization"}}}

	manifests, err := ConfiguredManifests(cfg, nil)
	require.NoError(t, err)
	require.Len(t, manifests, 5)
	assert.Equal(t, "organization", manifests[3].Name())
	assert.Equal(t, "setting", manifests[4].Name())

	migrations, err := ConfiguredMigrations(cfg)
	require.NoError(t, err)
	assert.Len(t, migrations, 28)
	settingMigration, exists := migrations["2026_07_15_040000_create_settings_table"]
	require.True(t, exists)
	assert.True(t, settingMigration.WithinTransaction())
}

func TestConfiguredManifestsRequireOrganizationForSetting(t *testing.T) {
	cfg := &config.Config{Starters: config.StarterConfig{Optional: []string{"setting"}}}

	_, err := ConfiguredManifests(cfg, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `optional starter "setting" requires "organization"`)
}

func TestConfiguredManifestsEnableUsageAfterOrganization(t *testing.T) {
	cfg := &config.Config{Starters: config.StarterConfig{Optional: []string{"usage", "organization"}}}

	manifests, err := ConfiguredManifests(cfg, nil)
	require.NoError(t, err)
	require.Len(t, manifests, 5)
	assert.Equal(t, "organization", manifests[3].Name())
	assert.Equal(t, "usage", manifests[4].Name())

	migrations, err := ConfiguredMigrations(cfg)
	require.NoError(t, err)
	assert.Len(t, migrations, 28)
	usageMigration, exists := migrations["2026_07_15_050000_create_usage_tables"]
	require.True(t, exists)
	assert.True(t, usageMigration.WithinTransaction())
}

func TestConfiguredManifestsRequireOrganizationForUsage(t *testing.T) {
	cfg := &config.Config{Starters: config.StarterConfig{Optional: []string{"usage"}}}

	_, err := ConfiguredManifests(cfg, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `optional starter "usage" requires "organization"`)
}

func TestConfiguredManifestsEnableWebhookAfterOrganization(t *testing.T) {
	cfg := &config.Config{Starters: config.StarterConfig{Optional: []string{"webhook", "organization"}}}

	manifests, err := ConfiguredManifests(cfg, nil)
	require.NoError(t, err)
	require.Len(t, manifests, 5)
	assert.Equal(t, "organization", manifests[3].Name())
	assert.Equal(t, "webhook", manifests[4].Name())

	migrations, err := ConfiguredMigrations(cfg)
	require.NoError(t, err)
	assert.Len(t, migrations, 28)
	webhookMigration, exists := migrations["2026_07_15_060000_create_webhook_tables"]
	require.True(t, exists)
	assert.True(t, webhookMigration.WithinTransaction())
}

func TestConfiguredManifestsRequireOrganizationForWebhook(t *testing.T) {
	cfg := &config.Config{Starters: config.StarterConfig{Optional: []string{"webhook"}}}

	_, err := ConfiguredManifests(cfg, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `optional starter "webhook" requires "organization"`)
}
